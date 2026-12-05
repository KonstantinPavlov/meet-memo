package catalog

import (
	"context"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/google/uuid"
)

type MemoryMeetingService struct {
	mu       sync.RWMutex
	users    map[string]domain.User
	meetings map[uuid.UUID]domain.Meeting
	owners   map[uuid.UUID]string
}

func NewMemoryMeetingService() *MemoryMeetingService {
	return &MemoryMeetingService{
		users:    make(map[string]domain.User),
		meetings: make(map[uuid.UUID]domain.Meeting),
		owners:   make(map[uuid.UUID]string),
	}
}

func ownerKey(id identity.Identity) string {
	return id.Source + ":" + id.ExternalID
}

func (s *MemoryMeetingService) Me(ctx context.Context, id identity.Identity) (domain.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := ownerKey(id)
	if u, ok := s.users[key]; ok {
		return u, nil
	}

	u := domain.User{
		ID:          uuid.New(),
		Source:      id.Source,
		ExtrnalID:   id.ExternalID,
		DisplayName: "Mock User (" + id.ExternalID + ")",
		CreatedAt:   time.Now().UTC(),
	}
	s.users[key] = u
	return u, nil
}

func (s *MemoryMeetingService) List(ctx context.Context, id identity.Identity, page Page) ([]domain.Meeting, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	key := ownerKey(id)
	var list []domain.Meeting
	for mID, m := range s.meetings {
		if s.owners[mID] == key {
			list = append(list, m)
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
	return m, nil
}

func (s *MemoryMeetingService) Create(ctx context.Context, id identity.Identity, upload Upload) (domain.Meeting, error) {
	if upload.Body != nil {
		_, _ = io.Copy(io.Discard, upload.Body)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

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
		ID:         uuid.New(),
		Title:      title,
		Status:     "ready",
		Summary:    "Краткое содержание встречи «" + title + "» (сгенерировано заглушкой).",
		Transcript: "[00:00] Участник 1: Всем привет, начинаем.\n[00:15] Участник 2: Обсуждаем задачи.",
		CreatedAt:  now,
		Files: []domain.MeetingFile{
			{
				ID:               uuid.New(),
				Position:         pos,
				OriginalFileName: upload.Filename,
				Checksum:         upload.Checksum,
				SizeBytes:        upload.Size,
			},
		},
	}

	s.meetings[m.ID] = m
	s.owners[m.ID] = ownerKey(id)
	return m, nil
}

func (s *MemoryMeetingService) Add(ctx context.Context, id identity.Identity, meetingID uuid.UUID, upload Upload) (domain.Meeting, error) {
	if upload.Body != nil {
		_, _ = io.Copy(io.Discard, upload.Body)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	m, ok := s.meetings[meetingID]
	if !ok || s.owners[meetingID] != ownerKey(id) {
		return domain.Meeting{}, notFound()
	}

	pos := upload.Part
	if pos == -1 {
		pos = len(m.Files)
	}

	for _, f := range m.Files {
		if upload.Checksum != "" && f.Checksum == upload.Checksum {
			return domain.Meeting{}, &Fault{Code: "duplicate_file", Message: "file already exists"}
		}
		if f.Position == pos {
			return domain.Meeting{}, &Fault{Code: "position_taken", Message: "position is already taken"}
		}
	}

	m.Files = append(m.Files, domain.MeetingFile{
		ID:               uuid.New(),
		Position:         pos,
		OriginalFileName: upload.Filename,
		Checksum:         upload.Checksum,
		SizeBytes:        upload.Size,
	})
	s.meetings[meetingID] = m
	return m, nil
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
	defer s.mu.Unlock()

	if _, ok := s.meetings[meetingID]; !ok || s.owners[meetingID] != ownerKey(id) {
		return notFound()
	}

	delete(s.meetings, meetingID)
	delete(s.owners, meetingID)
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
			found = append(found, m)
		}
	}

	if limit != 0 && len(found) > limit {
		found = found[:limit]
	}
	return found, nil
}