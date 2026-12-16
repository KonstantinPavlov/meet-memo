package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/llm"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/KonstantinPavlov/meet-memo/internal/pg"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Минимальный мок pg.PgClient для UsersRepo и ChatRepo
type stubPgClient struct {
	queryRowFn func(ctx context.Context, sql string, args ...any) pgx.Row
	queryFn    func(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	execFn     func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func (s *stubPgClient) Begin(ctx context.Context) (pgx.Tx, error)             { return nil, nil }
func (s *stubPgClient) WithTx(ctx context.Context, fn func(pgx.Tx) error) error { return nil }
func (s *stubPgClient) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if s.execFn != nil {
		return s.execFn(ctx, sql, args...)
	}
	return pgconn.NewCommandTag("INSERT 1"), nil
}
func (s *stubPgClient) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if s.queryFn != nil {
		return s.queryFn(ctx, sql, args...)
	}
	return &emptyRows{}, nil
}
func (s *stubPgClient) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return s.queryRowFn(ctx, sql, args...)
}

type fakeRow struct {
	scanFn func(dest ...any) error
}

func (r *fakeRow) Scan(dest ...any) error { return r.scanFn(dest...) }

type emptyRows struct {
	pgx.Rows
	idx  int
	data [][]any
}

func (r *emptyRows) Close()     {}
func (r *emptyRows) Err() error { return nil }
func (r *emptyRows) Next() bool {
	if r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}
func (r *emptyRows) Scan(dest ...any) error {
	row := r.data[r.idx-1]
	for i := range dest {
		*(dest[i].(*string)) = row[i].(string)
	}
	return nil
}

// --- Хелпер контекста ---

func newChatContext(e *echo.Echo, body []byte, withAuth bool) (*echo.Context, *httptest.ResponseRecorder) {
	req := httptest.NewRequest(http.MethodPost, "/chat", bytes.NewReader(body))
	if withAuth {
		ctx := identity.With(req.Context(), identity.Identity{Source: "tg", ExternalID: "42"})
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	return e.NewContext(req, rec), rec
}

// --- Тесты ---

func TestChatter_Chat_Validation(t *testing.T) {
	e := echo.New()
	mID := uuid.New()
	h := &Chatter{Log: logger.New()}

	t.Run("no identity -> 401", func(t *testing.T) {
		c, rec := newChatContext(e, nil, false)
		assert.NoError(t, h.Chat(c))
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("invalid json -> 400", func(t *testing.T) {
		c, rec := newChatContext(e, []byte("{broken"), true)
		assert.NoError(t, h.Chat(c))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("invalid meeting_id -> 400", func(t *testing.T) {
		body, _ := json.Marshal(api.ChatRequest{MeetingID: "bad-uuid", Question: "Hi?"})
		c, rec := newChatContext(e, body, true)
		assert.NoError(t, h.Chat(c))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("empty question -> 400", func(t *testing.T) {
		body, _ := json.Marshal(api.ChatRequest{MeetingID: mID.String(), Question: ""})
		c, rec := newChatContext(e, body, true)
		assert.NoError(t, h.Chat(c))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
}

func TestChatter_Chat_SuccessAndErrors(t *testing.T) {
	e := echo.New()
	log := logger.New()
	userID := uuid.New()
	meetingID := uuid.New()

	basePgClient := func(saved *[]string, execErr error) *stubPgClient {
		return &stubPgClient{
			queryRowFn: func(ctx context.Context, sql string, args ...any) pgx.Row {
				return &fakeRow{scanFn: func(dest ...any) error {
					if idPtr, ok := dest[0].(*uuid.UUID); ok {
						*idPtr = userID
					}
					return nil
				}}
			},
			queryFn: func(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
				return &emptyRows{
					data: [][]any{
						{"user", "Предыдущий вопрос"},
						{"assistant", "Предыдущий ответ"},
					},
				}, nil
			},
			execFn: func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
				if execErr != nil {
					return pgconn.CommandTag{}, execErr
				}
				if saved != nil && len(args) >= 4 {
					*saved = append(*saved, args[2].(string)+":"+args[3].(string))
				}
				return pgconn.NewCommandTag("INSERT 1"), nil
			},
		}
	}

	t.Run("happy path: fetches material, calls LLM, saves both messages", func(t *testing.T) {
		var savedMessages []string
		pgMock := basePgClient(&savedMessages, nil)

		h := &Chatter{
			Users: pg.NewUsersRepo(pgMock, log),
			Chats: pg.NewChatRepo(pgMock, log),
			Log:   log,
			Meetings: &mockMeetingSource{
				transcriptFn: func(ctx context.Context, ownerID, mID uuid.UUID) (api.TextResponse, error) {
					return api.TextResponse{Text: "Полный текст встречи"}, nil
				},
				summaryFn: func(ctx context.Context, ownerID, mID uuid.UUID) (api.TextResponse, error) {
					return api.TextResponse{Text: "Краткое резюме"}, nil
				},
				getFn: func(ctx context.Context, ownerID, mID uuid.UUID) (domain.Meeting, error) {
					return domain.Meeting{ID: meetingID, Title: "Планерка"}, nil
				},
			},
			LLM: &mockLLM{
				answerFn: func(ctx context.Context, q string, materials []llm.Material, history []llm.Message) (llm.Answer, error) {
					assert.Equal(t, "Какие задачи?", q)
					require.Len(t, materials, 1)
					assert.Equal(t, "Планерка", materials[0].Title)
					assert.Equal(t, "Полный текст встречи", materials[0].Transcript)
					assert.Equal(t, "Краткое резюме", materials[0].Summary)
					require.Len(t, history, 2)

					return llm.Answer{Text: "Запустить тесты."}, nil
				},
			},
		}

		body, _ := json.Marshal(api.ChatRequest{MeetingID: meetingID.String(), Question: "Какие задачи?"})
		c, rec := newChatContext(e, body, true)

		require.NoError(t, h.Chat(c))
		assert.Equal(t, http.StatusOK, rec.Code)

		var resp api.Answer
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, "Запустить тесты.", resp.Answer)
		assert.Equal(t, []string{meetingID.String()}, resp.Sources)

		assert.Equal(t, []string{
			"user:Какие задачи?",
			"assistant:Запустить тесты.",
		}, savedMessages)
	})

	t.Run("meeting not found fault -> 404", func(t *testing.T) {
		pgMock := basePgClient(nil, nil)
		h := &Chatter{
			Users: pg.NewUsersRepo(pgMock, log),
			Chats: pg.NewChatRepo(pgMock, log),
			Log:   log,
			Meetings: &mockMeetingSource{
				transcriptFn: func(ctx context.Context, ownerID, mID uuid.UUID) (api.TextResponse, error) {
					return api.TextResponse{}, api.NotFound()
				},
			},
		}

		body, _ := json.Marshal(api.ChatRequest{MeetingID: meetingID.String(), Question: "Кто был?"})
		c, rec := newChatContext(e, body, true)

		require.NoError(t, h.Chat(c))
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})

	t.Run("LLM error -> 500", func(t *testing.T) {
		pgMock := basePgClient(nil, nil)
		h := &Chatter{
			Users:    pg.NewUsersRepo(pgMock, log),
			Chats:    pg.NewChatRepo(pgMock, log),
			Log:      log,
			Meetings: &mockMeetingSource{},
			LLM: &mockLLM{
				answerFn: func(ctx context.Context, q string, materials []llm.Material, history []llm.Message) (llm.Answer, error) {
					return llm.Answer{}, errors.New("llm timeout")
				},
			},
		}

		body, _ := json.Marshal(api.ChatRequest{MeetingID: meetingID.String(), Question: "Кто был?"})
		c, rec := newChatContext(e, body, true)

		require.NoError(t, h.Chat(c))
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
	})

	t.Run("chat save error -> 500", func(t *testing.T) {
		pgMock := basePgClient(nil, errors.New("db write error"))
		h := &Chatter{
			Users:    pg.NewUsersRepo(pgMock, log),
			Chats:    pg.NewChatRepo(pgMock, log),
			Log:      log,
			Meetings: &mockMeetingSource{},
			LLM: &mockLLM{
				answerFn: func(ctx context.Context, q string, materials []llm.Material, history []llm.Message) (llm.Answer, error) {
					return llm.Answer{Text: "Ответ"}, nil
				},
			},
		}

		body, _ := json.Marshal(api.ChatRequest{MeetingID: meetingID.String(), Question: "Кто был?"})
		c, rec := newChatContext(e, body, true)

		require.NoError(t, h.Chat(c))
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
	})
}