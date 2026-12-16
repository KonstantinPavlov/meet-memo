package catalog

import (
	"context"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/google/uuid"
)

type MemoryMeetingService struct {
	mu       sync.RWMutex
	store    filestore.Store
	log      *logger.Logger
	users    map[string]domain.User
	meetings map[uuid.UUID]domain.Meeting
	owners   map[uuid.UUID]string
}

func NewMemoryMeetingService(store filestore.Store, log *logger.Logger) *MemoryMeetingService {
	return &MemoryMeetingService{
		store:    store,
		log:      log,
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
		ExternalID:  id.ExternalID,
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
		return domain.Meeting{}, api.NotFound()
	}
	return cloneMeeting(m), nil
}

func (s *MemoryMeetingService) Create(ctx context.Context, id identity.Identity, upload Upload) (domain.Meeting, error) {
	user := s.getOrCreateUser(id)
	meetingID := uuid.New()
	fileID := uuid.New()

	storageKey := buildStorageKey(fileID, upload.Filename)
	checksum, writtenSize, err := saveFileToStore(ctx, s.store, storageKey, upload)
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
		Status:     string(domain.StatusCreated),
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

func (s *MemoryMeetingService) Add(ctx context.Context, id identity.Identity, meetingID uuid.UUID, upload Upload) (domain.Meeting, domain.MeetingFile, error) {
	s.mu.RLock()
	m, ok := s.meetings[meetingID]
	if !ok || s.owners[meetingID] != ownerKey(id) {
		s.mu.RUnlock()
		return domain.Meeting{}, domain.MeetingFile{}, api.NotFound()
	}
	if err := validateUploadConstraints(m.Files, upload.Checksum, upload.Part); err != nil {
		s.mu.RUnlock()
		return domain.Meeting{}, domain.MeetingFile{}, err
	}
	s.mu.RUnlock()

	fileID := uuid.New()
	storageKey := buildStorageKey(fileID, upload.Filename)
	checksum, writtenSize, err := saveFileToStore(ctx, s.store, storageKey, upload)
	if err != nil {
		return domain.Meeting{}, domain.MeetingFile{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	m, ok = s.meetings[meetingID]
	if !ok || s.owners[meetingID] != ownerKey(id) {
		compensateDelete(ctx, s.store, s.log, storageKey)
		return domain.Meeting{}, domain.MeetingFile{}, api.NotFound()
	}

	pos := upload.Part
	if pos == -1 {
		pos = nextPosition(m.Files)
	}

	if err := validateUploadConstraints(m.Files, checksum, pos); err != nil {
		compensateDelete(ctx, s.store, s.log, storageKey)
		return domain.Meeting{}, domain.MeetingFile{}, err
	}
	added := domain.MeetingFile{
		ID:               fileID,
		MeetingID:        meetingID,
		Position:         pos,
		OriginalFileName: upload.Filename,
		ContentType:      upload.ContentType,
		SizeBytes:        writtenSize,
		Checksum:         checksum,
		StorageKey:       storageKey,
		CreatedAt:        time.Now().UTC(),
	}

	m.Files = append(slices.Clone(m.Files), added)
	s.meetings[meetingID] = m
	return cloneMeeting(m), added, nil
}

func (s *MemoryMeetingService) Retry(ctx context.Context, id identity.Identity, meetingID uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	m, ok := s.meetings[meetingID]
	if !ok || s.owners[meetingID] != ownerKey(id) {
		return api.NotFound()
	}
	if m.Status != string(domain.StatusFailed) {
		return api.Conflict("retry_not_allowed", "only failed meeting can be retried", nil)
	}
	m.Status = string(domain.StatusCreated)
	s.meetings[meetingID] = m
	return nil
}

func (s *MemoryMeetingService) Delete(ctx context.Context, id identity.Identity, meetingID uuid.UUID) error {
	s.mu.Lock()
	m, ok := s.meetings[meetingID]
	if !ok || s.owners[meetingID] != ownerKey(id) {
		s.mu.Unlock()
		return api.NotFound()
	}

	files := slices.Clone(m.Files)
	delete(s.meetings, meetingID)
	delete(s.owners, meetingID)
	s.mu.Unlock()

	for _, f := range files {
		compensateDelete(ctx, s.store, s.log, f.StorageKey)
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
