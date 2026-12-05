package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/google/uuid"
)

type MemoryMeetingService struct {
	mu       sync.RWMutex
	store    filestore.Store
	users    map[string]domain.User
	meetings map[uuid.UUID]domain.Meeting
	owners   map[uuid.UUID]string
}

func NewMemoryMeetingService(store filestore.Store) *MemoryMeetingService {
	return &MemoryMeetingService{
		store:    store,
		users:    make(map[string]domain.User),
		meetings: make(map[uuid.UUID]domain.Meeting),
		owners:   make(map[uuid.UUID]string),
	}
}

func cloneMeeting(m domain.Meeting) domain.Meeting {
	m.Files = slices.Clone(m.Files)
	return m
}

func ownerKey(id identity.Identity) string {
	return id.Source + ":" + id.ExternalID
}

func (s *MemoryMeetingService) getOrCreateUser(id identity.Identity) domain.User {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := ownerKey(id)
	if u, ok := s.users[key]; ok {
		return u
	}

	u := domain.User{
		ID:          uuid.New(),
		Source:      id.Source,
		ExtrnalID:   id.ExternalID,
		DisplayName: "Mock User (" + id.ExternalID + ")",
		CreatedAt:   time.Now().UTC(),
	}
	s.users[key] = u
	return u
}

func (s *MemoryMeetingService) Me(ctx context.Context, id identity.Identity) (domain.User, error) {
	return s.getOrCreateUser(id), nil
}

func (s *MemoryMeetingService) List(ctx context.Context, id identity.Identity, page Page) ([]domain.Meeting, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	key := ownerKey(id)
	var list []domain.Meeting
	for mID, m := range s.meetings {
		if s.owners[mID] == key {
			list = append(list, cloneMeeting(m))
		}
	}

	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt.After(list[j].CreatedAt)
	})

	if page.Offset >= len(list) {
		return []domain.Meeting{}, nil
	}
	end := page.Offset + page.Limit
	if page.Limit == 0 || end > len(list) {
		end = len(list)
	}
	return list[page.Offset:end], nil
}

func (s *MemoryMeetingService) Get(ctx context.Context, id identity.Identity, meetingID uuid.UUID) (domain.Meeting, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	m, ok := s.meetings[meetingID]
	if !ok || s.owners[meetingID] != ownerKey(id) {
		return domain.Meeting{}, notFound()
	}
	return cloneMeeting(m), nil
}

func (s *MemoryMeetingService) Create(ctx context.Context, id identity.Identity, upload Upload) (domain.Meeting, error) {
	user := s.getOrCreateUser(id)
	meetingID := uuid.New()
	fileID := uuid.New()

	storageKey := buildStorageKey(user.ID, meetingID, fileID, upload.Filename)
	checksum, writtenSize, err := s.saveFile(ctx, storageKey, upload)
	if err != nil {
		return domain.Meeting{}, err
	}

	title := upload.Title
	if title == "" {
		title = upload.Filename
	}

	pos := upload.Part
	if pos == -1 {
		pos = 0
	}

	now := time.Now().UTC()
	m := domain.Meeting{
		ID:         meetingID,
		OwnerID:    user.ID,
		Title:      title,
		Status:     "ready",
		Summary:    "Краткое содержание встречи «" + title + "» (сгенерировано заглушкой).",
		Transcript: "[00:00] Участник 1: Всем привет, начинаем.\n[00:15] Участник 2: Обсуждаем задачи.",
		CreatedAt:  now,
		Files: []domain.MeetingFile{
			{
				ID:               fileID,
				MeetingID:        meetingID,
				Position:         pos,
				OriginalFileName: upload.Filename,
				ContentType:      upload.ContentType,
				SizeBytes:        writtenSize,
				Checksum:         checksum,
				StorageKey:       storageKey,
				CreatedAt:        now,
			},
		},
	}

	s.mu.Lock()
	s.meetings[m.ID] = m
	s.owners[m.ID] = ownerKey(id)
	res := cloneMeeting(m)
	s.mu.Unlock()

	return res, nil
}

func (s *MemoryMeetingService) Add(ctx context.Context, id identity.Identity, meetingID uuid.UUID, upload Upload) (domain.Meeting, error) {
	user := s.getOrCreateUser(id)

	s.mu.RLock()
	m, ok := s.meetings[meetingID]
	if !ok || s.owners[meetingID] != ownerKey(id) {
		s.mu.RUnlock()
		return domain.Meeting{}, notFound()
	}
	if err := validateUploadConstraints(m.Files, upload.Checksum, upload.Part); err != nil {
		s.mu.RUnlock()
		return domain.Meeting{}, err
	}
	s.mu.RUnlock()

	fileID := uuid.New()
	storageKey := buildStorageKey(user.ID, meetingID, fileID, upload.Filename)
	checksum, writtenSize, err := s.saveFile(ctx, storageKey, upload)
	if err != nil {
		return domain.Meeting{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	m, ok = s.meetings[meetingID]
	if !ok || s.owners[meetingID] != ownerKey(id) {
		_ = s.deleteFromStore(ctx, storageKey)
		return domain.Meeting{}, notFound()
	}

	pos := upload.Part
	if pos == -1 {
		pos = len(m.Files)
	}

	if err := validateUploadConstraints(m.Files, checksum, pos); err != nil {
		_ = s.deleteFromStore(ctx, storageKey)
		return domain.Meeting{}, err
	}

	m.Files = append(slices.Clone(m.Files), domain.MeetingFile{
		ID:               fileID,
		MeetingID:        meetingID,
		Position:         pos,
		OriginalFileName: upload.Filename,
		ContentType:      upload.ContentType,
		SizeBytes:        writtenSize,
		Checksum:         checksum,
		StorageKey:       storageKey,
		CreatedAt:        time.Now().UTC(),
	})
	s.meetings[meetingID] = m
	return cloneMeeting(m), nil
}

func (s *MemoryMeetingService) Retry(ctx context.Context, id identity.Identity, meetingID uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	m, ok := s.meetings[meetingID]
	if !ok || s.owners[meetingID] != ownerKey(id) {
		return notFound()
	}

	m.Status = "ready"
	s.meetings[meetingID] = m
	return nil
}

func (s *MemoryMeetingService) Delete(ctx context.Context, id identity.Identity, meetingID uuid.UUID) error {
	s.mu.Lock()
	m, ok := s.meetings[meetingID]
	if !ok || s.owners[meetingID] != ownerKey(id) {
		s.mu.Unlock()
		return notFound()
	}

	files := slices.Clone(m.Files)
	delete(s.meetings, meetingID)
	delete(s.owners, meetingID)
	s.mu.Unlock()

	for _, f := range files {
		_ = s.deleteFromStore(ctx, f.StorageKey)
	}
	return nil
}

func (s *MemoryMeetingService) Find(ctx context.Context, id identity.Identity, query string, limit int) ([]domain.Meeting, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	key := ownerKey(id)
	q := strings.ToLower(strings.TrimSpace(query))

	var found []domain.Meeting
	for mID, m := range s.meetings {
		if s.owners[mID] != key {
			continue
		}
		if q == "" ||
			strings.Contains(strings.ToLower(m.Title), q) ||
			strings.Contains(strings.ToLower(m.Summary), q) ||
			strings.Contains(strings.ToLower(m.Transcript), q) {
			found = append(found, cloneMeeting(m))
		}
	}

	if limit != 0 && len(found) > limit {
		found = found[:limit]
	}
	return found, nil
}

func buildStorageKey(userID, meetingID, fileID uuid.UUID, filename string) string {
	ext := filepath.Ext(filename)
	return fmt.Sprintf("%s/%s/%s%s", userID.String(), meetingID.String(), fileID.String(), ext)
}

func validateUploadConstraints(existing []domain.MeetingFile, checksum string, pos int) error {
	for _, f := range existing {
		if checksum != "" && strings.EqualFold(f.Checksum, checksum) {
			return &Fault{Code: "duplicate_file", Message: "file already exists"}
		}
		if pos != -1 && f.Position == pos {
			return &Fault{Code: "position_taken", Message: "position is already taken"}
		}
	}
	return nil
}

func (s *MemoryMeetingService) saveFile(ctx context.Context, key string, upload Upload) (string, int64, error) {
	body := upload.Body
	if body == nil {
		body = strings.NewReader("")
	}

	hasher := sha256.New()
	cw := &countingWriter{}
	reader := io.TeeReader(body, io.MultiWriter(hasher, cw))

	if s.store != nil {
		obj := filestore.Object{
			Key:         key,
			Size:        upload.Size,
			ContentType: upload.ContentType,
		}
		if err := s.store.Put(ctx, obj, reader); err != nil {
			return "", 0, fmt.Errorf("failed to store file: %w", err)
		}
	} else {
		if _, err := io.Copy(io.Discard, reader); err != nil {
			return "", 0, fmt.Errorf("failed to read file: %w", err)
		}
	}

	calculatedSum := hex.EncodeToString(hasher.Sum(nil))
	if upload.Checksum != "" && !strings.EqualFold(upload.Checksum, calculatedSum) {
		_ = s.deleteFromStore(ctx, key)
		return "", 0, &Fault{Code: "checksum_mismatch", Message: "sha256 checksum mismatch"}
	}

	size := cw.n
	if upload.Size > 0 {
		size = upload.Size
	}
	return calculatedSum, size, nil
}

func (s *MemoryMeetingService) deleteFromStore(ctx context.Context, key string) error {
	if s.store == nil || key == "" {
		return nil
	}
	return s.store.Delete(ctx, key)
}

type countingWriter struct {
	n int64
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.n += int64(len(p))
	return len(p), nil
}