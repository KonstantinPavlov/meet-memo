package catalog

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
)

type mockRow struct {
	values []any
	err    error
}

func (r *mockRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	for i := range dest {
		if i >= len(r.values) {
			break
		}
		if r.values[i] == nil {
			continue
		}
		dv := reflect.ValueOf(dest[i])
		if dv.Kind() != reflect.Ptr {
			return errors.New("dest must be pointer")
		}
		sv := reflect.ValueOf(r.values[i])
		dv.Elem().Set(sv)
	}
	return nil
}

type mockRows struct {
	pgx.Rows
	data [][]any
	idx  int
	err  error
}

func (r *mockRows) Close()                                       {}
func (r *mockRows) Err() error                                   { return r.err }
func (r *mockRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *mockRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *mockRows) Next() bool {
	if r.idx < len(r.data) {
		r.idx++
		return true
	}
	return false
}
func (r *mockRows) Scan(dest ...any) error {
	row := &mockRow{values: r.data[r.idx-1]}
	return row.Scan(dest...)
}
func (r *mockRows) Values() ([]any, error) { return r.data[r.idx-1], nil }
func (r *mockRows) RawValues() [][]byte    { return nil }
func (r *mockRows) Conn() *pgx.Conn        { return nil }

type mockPgClient struct {
	queryRowFn func(sql string, args ...any) pgx.Row
	queryFn    func(sql string, args ...any) (pgx.Rows, error)
	execFn     func(sql string, args ...any) (pgconn.CommandTag, error)
	txErr      error
	committed  bool
	rolledBack bool
}

func (m *mockPgClient) Begin(_ context.Context) (pgx.Tx, error) {
	if m.txErr != nil {
		return nil, m.txErr
	}
	return &mockTx{client: m}, nil
}

func (m *mockPgClient) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if m.execFn != nil {
		return m.execFn(sql, args...)
	}
	return pgconn.NewCommandTag("OK 1"), nil
}

func (m *mockPgClient) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	if m.queryFn != nil {
		return m.queryFn(sql, args...)
	}
	return &mockRows{}, nil
}

func (m *mockPgClient) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	if m.queryRowFn != nil {
		return m.queryRowFn(sql, args...)
	}
	return &mockRow{err: pgx.ErrNoRows}
}

func (m *mockPgClient) WithTx(ctx context.Context, fn func(pgx.Tx) error) error {
	if m.txErr != nil {
		return m.txErr
	}
	tx := &mockTx{client: m}
	if err := fn(tx); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}
	return tx.Commit(ctx)
}

type mockTx struct {
	pgx.Tx
	client *mockPgClient
}

func (t *mockTx) Commit(_ context.Context) error {
	t.client.committed = true
	return nil
}

func (t *mockTx) Rollback(_ context.Context) error {
	t.client.rolledBack = true
	return nil
}

func (t *mockTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return t.client.Exec(ctx, sql, args...)
}

func (t *mockTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return t.client.Query(ctx, sql, args...)
}

func (t *mockTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return t.client.QueryRow(ctx, sql, args...)
}

// --- Вспомогательный хелпер для ответа UsersRepo.Ensure ---

func defaultUserQueryRow(userID uuid.UUID, id identity.Identity) pgx.Row {
	now := time.Now().UTC()
	displayName := "Test User"
	return &mockRow{
		values: []any{userID, id.Source, id.ExternalID, &displayName, now},
	}
}

// --- Юнит-тесты PgMeetingService ---
func TestPgMeetingService_Me(t *testing.T) {
	ctx := context.Background()
	userID := uuid.New()
	id := identity.Identity{Source: "telegram", ExternalID: "999"}

	pgMock := &mockPgClient{
		queryRowFn: func(sql string, args ...any) pgx.Row {
			assert.Contains(t, sql, "INSERT INTO meet_memo.users")
			assert.Equal(t, []any{"telegram", "999"}, args)
			return defaultUserQueryRow(userID, id)
		},
	}

	svc := NewPgMeetingService(newMemoryFileStore(), pgMock, logger.New())
	user, err := svc.Me(ctx, id)

	assert.NoError(t, err)
	assert.Equal(t, userID, user.ID)
	assert.Equal(t, "telegram", user.Source)
	assert.Equal(t, "999", user.ExternalID)
	assert.Equal(t, "Test User", user.DisplayName)
}

func TestPgMeetingService_Create(t *testing.T) {
	ctx := context.Background()
	userID := uuid.New()
	id := identity.Identity{Source: "tg", ExternalID: "u1"}

	t.Run("creates meeting, stores file and commits tx", func(t *testing.T) {
		store := newMemoryFileStore()
		now := time.Now().UTC()
		jobID := uuid.New()

		pgMock := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch {
				case strings.Contains(sql, "INSERT INTO meet_memo.users"):
					return defaultUserQueryRow(userID, id)
				case strings.Contains(sql, "INSERT INTO meet_memo.meetings"):
					mID := args[0].(uuid.UUID)
					return &mockRow{values: []any{mID, userID, args[2].(string), now}}
				case strings.Contains(sql, "INSERT INTO meet_memo.meeting_files"):
					fID := args[0].(uuid.UUID)
					pos := args[2].(int)
					return &mockRow{values: []any{fID, pos, now}}
				case strings.Contains(sql, "INSERT INTO meet_memo.processing_jobs"):
					return &mockRow{values: []any{jobID}}
				default:
					return &mockRow{err: errors.New("unexpected query: " + sql)}
				}
			},
		}

		svc := NewPgMeetingService(store, pgMock, logger.New())
		payload := []byte("audio content")

		m, err := svc.Create(ctx, id, Upload{
			Filename:    "voice.ogg",
			Title:       "", // должен подставиться Filename
			ContentType: "audio/ogg",
			Part:        -1, // должен стать 0
			Body:        bytes.NewReader(payload),
		})

		assert.NoError(t, err)
		assert.Equal(t, "voice.ogg", m.Title)
		assert.Equal(t, string(domain.StatusCreated), m.Status)
		assert.True(t, pgMock.committed)
		assert.Len(t, store.objects, 1)
	})

	t.Run("rolls back file from store if db create fails", func(t *testing.T) {
		store := newMemoryFileStore()

		pgMock := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				if strings.Contains(sql, "INSERT INTO meet_memo.users") {
					return defaultUserQueryRow(userID, id)
				}
				return &mockRow{err: errors.New("db insert error")}
			},
		}

		svc := NewPgMeetingService(store, pgMock, logger.New())
		_, err := svc.Create(ctx, id, Upload{
			Filename: "voice.ogg",
			Body:     bytes.NewReader([]byte("audio")),
		})

		assert.Error(t, err)
		assert.True(t, pgMock.rolledBack)
		assert.Empty(t, store.objects, "файл должен быть удален из filestore при ошибке БД")
		assert.Len(t, store.deleted, 1)
	})
}

func TestPgMeetingService_Add(t *testing.T) {
	ctx := context.Background()
	userID := uuid.New()
	meetingID := uuid.New()
	jobID := uuid.New()
	id := identity.Identity{Source: "tg", ExternalID: "u1"}
	now := time.Now().UTC()

	t.Run("rejects duplicate checksum before saving file", func(t *testing.T) {
		store := newMemoryFileStore()
		pgMock := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch {
				case strings.Contains(sql, "INSERT INTO meet_memo.users"):
					return defaultUserQueryRow(userID, id)
				case strings.Contains(sql, "FROM meet_memo.meetings m"):
					return &mockRow{values: []any{meetingID, userID, "Meeting", now}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
			queryFn: func(sql string, args ...any) (pgx.Rows, error) {
				// Возвращаем уже существующий файл с таким же checksum
				return &mockRows{
					data: [][]any{
						{uuid.New(), 0, "1.mp3", "audio/mp3", int64(10), "same-hash", "key1", now},
					},
				}, nil
			},
		}

		svc := NewPgMeetingService(store, pgMock, logger.New())
		_, _, err := svc.Add(ctx, id, meetingID, Upload{
			Filename: "copy.mp3",
			Checksum: "same-hash",
			Part:     1,
			Body:     bytes.NewReader([]byte("data")),
		})

		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, "duplicate_file", fault.Code)
		assert.Empty(t, store.objects, "файл не должен даже загружаться в filestore")
	})

	t.Run("adds file and returns updated meeting", func(t *testing.T) {
		store := newMemoryFileStore()
		pgMock := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch {
				case strings.Contains(sql, "INSERT INTO meet_memo.users"):
					return defaultUserQueryRow(userID, id)
				case strings.Contains(sql, "FOR UPDATE OF j"):
					return &mockRow{values: []any{jobID, string(domain.StatusCreated)}}
				case strings.Contains(sql, "FROM meet_memo.meeting_files") && strings.Contains(sql, "checksum_sha256"):
					return &mockRow{err: pgx.ErrNoRows}
				case strings.Contains(sql, "INSERT INTO meet_memo.meeting_files"):
					return &mockRow{values: []any{args[0].(uuid.UUID), 1, now}}
				case strings.Contains(sql, "FROM meet_memo.meetings m"):
					return &mockRow{values: []any{meetingID, userID, "Daily", now}}
				case strings.Contains(sql, "FROM meet_memo.processing_jobs j"):
					return &mockRow{values: []any{meetingID.String(), string(domain.StatusCreated), now, now, "", ""}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
		}

		svc := NewPgMeetingService(store, pgMock, logger.New())
		m, added, err := svc.Add(ctx, id, meetingID, Upload{
			Filename: "part2.mp3",
			Part:     1,
			Body:     bytes.NewReader([]byte("part 2 bytes")),
		})

		assert.NoError(t, err)
		assert.Equal(t, meetingID, m.ID)
		assert.Equal(t, 1, added.Position)
		assert.Equal(t, string(domain.StatusCreated), m.Status)
		assert.Len(t, store.objects, 1)
	})
}

func TestPgMeetingService_Delete(t *testing.T) {
	ctx := context.Background()
	userID := uuid.New()
	meetingID := uuid.New()
	jobID := uuid.New()
	id := identity.Identity{Source: "tg", ExternalID: "u1"}
	store := newMemoryFileStore()
	store.objects["key-1.ogg"] = []byte("1")
	store.objects["key-2.ogg"] = []byte("2")
	pgMock := &mockPgClient{
		queryRowFn: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "INSERT INTO meet_memo.users"):
				return defaultUserQueryRow(userID, id)
			case strings.Contains(sql, "FOR UPDATE OF j"):
				return &mockRow{values: []any{jobID, string(domain.StatusCreated)}}
			default:
				return &mockRow{err: pgx.ErrNoRows}
			}
		},
		queryFn: func(sql string, args ...any) (pgx.Rows, error) {
			if strings.Contains(sql, "SELECT storage_key") {
				return &mockRows{
					data: [][]any{{"key-1.ogg"}, {"key-2.ogg"}},
				}, nil
			}
			return &mockRows{}, nil
		},
		execFn: func(sql string, args ...any) (pgconn.CommandTag, error) {
			if strings.Contains(sql, "DELETE FROM meet_memo.meetings") {
				return pgconn.NewCommandTag("DELETE 1"), nil
			}
			return pgconn.NewCommandTag("OK 1"), nil
		},
	}
	svc := NewPgMeetingService(store, pgMock, logger.New())
	err := svc.Delete(ctx, id, meetingID)
	assert.NoError(t, err)
	assert.Empty(t, store.objects, "все файлы встречи должны быть удалены из filestore")
	assert.ElementsMatch(t, []string{"key-1.ogg", "key-2.ogg"}, store.deleted)
}
func TestPgMeetingService_ListAndFind(t *testing.T) {
	ctx := context.Background()
	userID := uuid.New()
	m1ID := uuid.New()
	id := identity.Identity{Source: "tg", ExternalID: "u1"}
	now := time.Now().UTC()
	t.Run("List uses default limit 50 when <= 0", func(t *testing.T) {
		var capturedLimit int
		pgMock := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return defaultUserQueryRow(userID, id)
			},
			queryFn: func(sql string, args ...any) (pgx.Rows, error) {
				capturedLimit = args[1].(int)
				return &mockRows{
					data: [][]any{
						{m1ID.String(), "Созвон", now, "ready", "Краткое саммари"},
					},
				}, nil
			},
		}
		svc := NewPgMeetingService(newMemoryFileStore(), pgMock, logger.New())
		items, err := svc.List(ctx, id, Page{Limit: 0, Offset: 10})
		assert.NoError(t, err)
		assert.Equal(t, 50, capturedLimit)
		assert.Len(t, items, 1)
		assert.Equal(t, m1ID, items[0].ID)
		assert.Equal(t, "Краткое саммари", items[0].Summary)
	})
	t.Run("Find calls Recent on empty query and Find on non-empty", func(t *testing.T) {
		var usedRecent bool
		pgMock := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return defaultUserQueryRow(userID, id)
			},
			queryFn: func(sql string, args ...any) (pgx.Rows, error) {
				usedRecent = strings.Contains(sql, "cardinality($2::text[]) = 0")
				return &mockRows{
					data: [][]any{
						{m1ID.String(), "Ретро", now, "ready", "Сниппет"},
					},
				}, nil
			},
		}
		svc := NewPgMeetingService(newMemoryFileStore(), pgMock, logger.New())
		// Пустой запрос -> Recent
		res, err := svc.Find(ctx, id, "   ", 0)
		assert.NoError(t, err)
		assert.True(t, usedRecent)
		assert.Len(t, res, 1)
		// Непустой запрос -> Find
		res, err = svc.Find(ctx, id, "Ретро", 5)
		assert.NoError(t, err)
		assert.False(t, usedRecent)
		assert.Len(t, res, 1)
	})
}
func TestPgMeetingService_Retry(t *testing.T) {
	ctx := context.Background()
	userID := uuid.New()
	meetingID := uuid.New()
	jobID := uuid.New()
	id := identity.Identity{Source: "tg", ExternalID: "u1"}
	pgMock := &mockPgClient{
		queryRowFn: func(sql string, args ...any) pgx.Row {
			switch {
			case strings.Contains(sql, "INSERT INTO meet_memo.users"):
				return defaultUserQueryRow(userID, id)
			case strings.Contains(sql, "FOR UPDATE OF j"):
				// Retry разрешен только для StatusFailed
				return &mockRow{values: []any{jobID, string(domain.StatusFailed)}}
			default:
				return &mockRow{err: pgx.ErrNoRows}
			}
		},
	}
	svc := NewPgMeetingService(newMemoryFileStore(), pgMock, logger.New())
	err := svc.Retry(ctx, id, meetingID)
	assert.NoError(t, err)
	assert.True(t, pgMock.committed)
}
