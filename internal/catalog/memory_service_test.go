package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

type memoryFileStore struct {
	mu           sync.Mutex
	objects      map[string][]byte
	meta         map[string]filestore.Object
	deleted      []string
	failOnPut    error
	failOnDelete error
}

func newMemoryFileStore() *memoryFileStore {
	return &memoryFileStore{
		objects: make(map[string][]byte),
		meta:    make(map[string]filestore.Object),
	}
}

func (s *memoryFileStore) Put(_ context.Context, obj filestore.Object, r io.Reader) error {
	if s.failOnPut != nil {
		return s.failOnPut
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[obj.Key] = data
	s.meta[obj.Key] = obj
	return nil
}

func (s *memoryFileStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.objects[key]
	if !ok {
		return nil, errors.New("not found")
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (s *memoryFileStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failOnDelete != nil {
		return s.failOnDelete
	}
	delete(s.objects, key)
	delete(s.meta, key)
	s.deleted = append(s.deleted, key)
	return nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestMemoryMeetingService_Me(t *testing.T) {
	ctx := context.Background()
	svc := NewMemoryMeetingService(newMemoryFileStore(), logger.New())
	id := identity.Identity{Source: "telegram", ExternalID: "12345"}

	u1, err := svc.Me(ctx, id)
	assert.NoError(t, err)
	assert.NotEqual(t, uuid.Nil, u1.ID)
	assert.Equal(t, "telegram", u1.Source)
	assert.Equal(t, "12345", u1.ExternalID)

	// Повторный вызов возвращает того же пользователя с тем же ID
	u2, err := svc.Me(ctx, id)
	assert.NoError(t, err)
	assert.Equal(t, u1.ID, u2.ID)
}

func TestMemoryMeetingService_Create(t *testing.T) {
	ctx := context.Background()
	id := identity.Identity{Source: "tg", ExternalID: "user-1"}

	t.Run("creates meeting and stores file with calculated sha256", func(t *testing.T) {
		store := newMemoryFileStore()
		svc := NewMemoryMeetingService(store, logger.New())

		payload := []byte("audio stream bytes")
		m, err := svc.Create(ctx, id, Upload{
			Filename:    "call.ogg",
			Title:       "Дейлик команды",
			ContentType: "audio/ogg",
			Part:        -1, // должен превратиться в 0
			Body:        bytes.NewReader(payload),
		})

		assert.NoError(t, err)
		assert.NotEqual(t, uuid.Nil, m.ID)
		assert.Equal(t, "Дейлик команды", m.Title)
		assert.Equal(t, string(domain.StatusCreated), m.Status)
		assert.Len(t, m.Files, 1)

		f := m.Files[0]
		assert.NotEqual(t, uuid.Nil, f.ID)
		assert.Equal(t, m.ID, f.MeetingID)
		assert.Equal(t, 0, f.Position)
		assert.Equal(t, "call.ogg", f.OriginalFileName)
		assert.Equal(t, "audio/ogg", f.ContentType)
		assert.Equal(t, int64(len(payload)), f.SizeBytes)
		assert.Equal(t, sha256Hex(payload), f.Checksum)
		assert.True(t, strings.HasSuffix(f.StorageKey, ".ogg"))

		// Проверяем, что файл реально попал в filestore
		assert.Equal(t, payload, store.objects[f.StorageKey])
		assert.Equal(t, "audio/ogg", store.meta[f.StorageKey].ContentType)
	})

	t.Run("fails and cleans up store on checksum mismatch", func(t *testing.T) {
		store := newMemoryFileStore()
		svc := NewMemoryMeetingService(store, logger.New())

		_, err := svc.Create(ctx, id, Upload{
			Filename: "bad.mp3",
			Checksum: "0000000000000000000000000000000000000000000000000000000000000000",
			Body:     bytes.NewReader([]byte("real content")),
		})

		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, "checksum_mismatch", fault.Code)
		assert.Empty(t, store.objects, "битый файл должен быть удален из хранилища")
		assert.Len(t, store.deleted, 1)
	})

	t.Run("propagates storage error", func(t *testing.T) {
		store := newMemoryFileStore()
		store.failOnPut = errors.New("disk full")
		svc := NewMemoryMeetingService(store, logger.New())

		_, err := svc.Create(ctx, id, Upload{
			Filename: "call.mp3",
			Body:     bytes.NewReader([]byte("data")),
		})
		assert.Error(t, err)
		assert.ErrorContains(t, err, "failed to store file")
	})
}

func TestMemoryMeetingService_Add_And_Duplicates(t *testing.T) {
	ctx := context.Background()
	store := newMemoryFileStore()
	svc := NewMemoryMeetingService(store, logger.New())
	id := identity.Identity{Source: "tg", ExternalID: "user-1"}

	part1 := []byte("part one audio")
	part2 := []byte("part two audio")

	m, err := svc.Create(ctx, id, Upload{
		Filename: "part1.mp3",
		Part:     0,
		Body:     bytes.NewReader(part1),
	})
	assert.NoError(t, err)

	t.Run("adds second part successfully", func(t *testing.T) {
		updated, added, err := svc.Add(ctx, id, m.ID, Upload{
			Filename: "part2.mp3",
			Part:     -1, // автопозиция -> 1
			Body:     bytes.NewReader(part2),
		})
		assert.NoError(t, err)
		assert.Len(t, updated.Files, 2)
		assert.Equal(t, updated.Files[1].ID, added.ID)
		assert.Equal(t, 1, updated.Files[1].Position)
		assert.Equal(t, sha256Hex(part2), updated.Files[1].Checksum)
		assert.Len(t, store.objects, 2)
	})

	t.Run("rejects duplicate file by sha256", func(t *testing.T) {
		// Даже если Checksum в Upload не передан, сервис посчитает его при чтении и сделает откат
		_, _, err := svc.Add(ctx, id, m.ID, Upload{
			Filename: "part1_copy.mp3",
			Part:     5,
			Body:     bytes.NewReader(part1),
		})
		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, "duplicate_file", fault.Code)
		assert.Len(t, store.objects, 2, "дубликат не должен остаться в хранилище")
	})

	t.Run("rejects taken position", func(t *testing.T) {
		_, _, err := svc.Add(ctx, id, m.ID, Upload{
			Filename: "part3.mp3",
			Part:     0, // позиция 0 уже занята
			Body:     bytes.NewReader([]byte("unique third audio")),
		})
		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, "position_taken", fault.Code)
		assert.Len(t, store.objects, 2)
	})
}

func TestMemoryMeetingService_Delete(t *testing.T) {
	ctx := context.Background()
	store := newMemoryFileStore()
	svc := NewMemoryMeetingService(store, logger.New())
	owner := identity.Identity{Source: "tg", ExternalID: "owner"}
	stranger := identity.Identity{Source: "tg", ExternalID: "stranger"}

	m, err := svc.Create(ctx, owner, Upload{
		Filename: "1.mp3",
		Body:     bytes.NewReader([]byte("file-1")),
	})
	assert.NoError(t, err)

	m, _, err = svc.Add(ctx, owner, m.ID, Upload{
		Filename: "2.mp3",
		Part:     1,
		Body:     bytes.NewReader([]byte("file-2")),
	})
	assert.NoError(t, err)
	assert.Len(t, store.objects, 2)

	// Чужой пользователь не может удалить встречу
	err = svc.Delete(ctx, stranger, m.ID)
	assert.Error(t, err)
	assert.Len(t, store.objects, 2)

	// Владелец удаляет встречу -> удаляются и оба файла из filestore
	err = svc.Delete(ctx, owner, m.ID)
	assert.NoError(t, err)
	assert.Empty(t, store.objects)
	assert.Len(t, store.deleted, 2)

	_, err = svc.Get(ctx, owner, m.ID)
	assert.Error(t, err)
}

func TestMemoryMeetingService_ListAndFind(t *testing.T) {
	ctx := context.Background()
	svc := NewMemoryMeetingService(newMemoryFileStore(), logger.New())
	id := identity.Identity{Source: "tg", ExternalID: "user-1"}

	_, err := svc.Create(ctx, id, Upload{Title: "Архитектура БД", Filename: "1.mp3", Body: bytes.NewReader([]byte("a"))})
	assert.NoError(t, err)
	_, err = svc.Create(ctx, id, Upload{Title: "Планирование спринта", Filename: "2.mp3", Body: bytes.NewReader([]byte("b"))})
	assert.NoError(t, err)

	list, err := svc.List(ctx, id, Page{Limit: 10, Offset: 0})
	assert.NoError(t, err)
	assert.Len(t, list, 2)

	found, err := svc.Find(ctx, id, "спринт", 10)
	assert.NoError(t, err)
	assert.Len(t, found, 1)
	assert.Equal(t, "Планирование спринта", found[0].Title)
}

func TestMemoryMeetingService_FilesSliceIsolation(t *testing.T) {
	ctx := context.Background()
	svc := NewMemoryMeetingService(newMemoryFileStore(), logger.New())
	id := identity.Identity{Source: "tg", ExternalID: "user-1"}

	created, err := svc.Create(ctx, id, Upload{
		Filename: "original.mp3",
		Body:     bytes.NewReader([]byte("content")),
	})
	assert.NoError(t, err)

	// Мутируем слайс Files в структуре, возвращенной из Create
	created.Files[0].OriginalFileName = "HACKED_FROM_CREATE"
	created.Files[0].StorageKey = "HACKED_KEY"

	// Проверяем через Get, что внутреннее состояние сервиса не пострадало
	got, err := svc.Get(ctx, id, created.ID)
	assert.NoError(t, err)
	assert.Equal(t, "original.mp3", got.Files[0].OriginalFileName)
	assert.NotEqual(t, "HACKED_KEY", got.Files[0].StorageKey)

	// Мутируем слайс Files в структуре, возвращенной из Get, List и Find
	got.Files[0].OriginalFileName = "HACKED_FROM_GET"

	listed, err := svc.List(ctx, id, Page{Limit: 10})
	assert.NoError(t, err)
	assert.Equal(t, "original.mp3", listed[0].Files[0].OriginalFileName)
	listed[0].Files[0].OriginalFileName = "HACKED_FROM_LIST"

	found, err := svc.Find(ctx, id, "original", 10)
	assert.NoError(t, err)
	assert.Equal(t, "original.mp3", found[0].Files[0].OriginalFileName)
}
