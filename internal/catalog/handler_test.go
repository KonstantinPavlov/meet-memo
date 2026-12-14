package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/client"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
)

// stubService — легкий мок интерфейса MeetingService на функциях
type stubService struct {
	meFn     func(ctx context.Context, id identity.Identity) (domain.User, error)
	listFn   func(ctx context.Context, id identity.Identity, page Page) ([]domain.Meeting, error)
	getFn    func(ctx context.Context, id identity.Identity, meetingID uuid.UUID) (domain.Meeting, error)
	createFn func(ctx context.Context, id identity.Identity, upload Upload) (domain.Meeting, error)
	addFn    func(ctx context.Context, id identity.Identity, meetingID uuid.UUID, upload Upload) (domain.Meeting, error)
	retryFn  func(ctx context.Context, id identity.Identity, meetingID uuid.UUID) error
	deleteFn func(ctx context.Context, id identity.Identity, meetingID uuid.UUID) error
	findFn   func(ctx context.Context, id identity.Identity, query string, limit int) ([]domain.Meeting, error)
}

func (s *stubService) Me(ctx context.Context, id identity.Identity) (domain.User, error) {
	return s.meFn(ctx, id)
}
func (s *stubService) List(ctx context.Context, id identity.Identity, page Page) ([]domain.Meeting, error) {
	return s.listFn(ctx, id, page)
}
func (s *stubService) Get(ctx context.Context, id identity.Identity, meetingID uuid.UUID) (domain.Meeting, error) {
	return s.getFn(ctx, id, meetingID)
}
func (s *stubService) Create(ctx context.Context, id identity.Identity, upload Upload) (domain.Meeting, error) {
	return s.createFn(ctx, id, upload)
}
func (s *stubService) Add(ctx context.Context, id identity.Identity, meetingID uuid.UUID, upload Upload) (domain.Meeting, error) {
	return s.addFn(ctx, id, meetingID, upload)
}
func (s *stubService) Retry(ctx context.Context, id identity.Identity, meetingID uuid.UUID) error {
	return s.retryFn(ctx, id, meetingID)
}
func (s *stubService) Delete(ctx context.Context, id identity.Identity, meetingID uuid.UUID) error {
	return s.deleteFn(ctx, id, meetingID)
}
func (s *stubService) Find(ctx context.Context, id identity.Identity, query string, limit int) ([]domain.Meeting, error) {
	return s.findFn(ctx, id, query, limit)
}

// helper для создания контекста Echo с авторизованным пользователем
func newAuthContext(e *echo.Echo, method, target string, body []byte, withAuth bool) (*echo.Context, *httptest.ResponseRecorder) {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if withAuth {
		ctx := identity.With(req.Context(), identity.Identity{Source: "tg", ExternalID: "42"})
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	return e.NewContext(req, rec), rec
}

func TestHandler_Me(t *testing.T) {
	e := echo.New()
	uid := uuid.New()

	h := handler{
		service: &stubService{
			meFn: func(ctx context.Context, id identity.Identity) (domain.User, error) {
				return domain.User{
					ID:          uid,
					Source:      id.Source,
					ExternalID:  id.ExternalID,
					DisplayName: "Ivan",
					CreatedAt:   time.Now(),
				}, nil
			},
		},
	}

	t.Run("success", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodGet, "/me", nil, true)
		assert.NoError(t, h.me(c))
		assert.Equal(t, http.StatusOK, rec.Code)

		var resp api.User
		assert.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, uid.String(), resp.UserID)
		assert.Equal(t, "Ivan", resp.DisplayName)
	})

	t.Run("no identity in context", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodGet, "/me", nil, false)
		assert.NoError(t, h.me(c))
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("service error is not reported as unauthorized", func(t *testing.T) {
		broken := handler{
			service: &stubService{
				meFn: func(ctx context.Context, id identity.Identity) (domain.User, error) {
					return domain.User{}, errors.New("db is down")
				},
			},
		}
		c, rec := newAuthContext(e, http.MethodGet, "/me", nil, true)
		assert.NoError(t, broken.me(c))
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	})
}

func TestHandler_List(t *testing.T) {
	e := echo.New()
	mID := uuid.New()

	h := handler{
		service: &stubService{
			listFn: func(ctx context.Context, id identity.Identity, page Page) ([]domain.Meeting, error) {
				// Проверяем, что лимит обрезался до maxListLimit (100)
				assert.Equal(t, maxListLimit, page.Limit)
				assert.Equal(t, 5, page.Offset)
				return []domain.Meeting{
					{ID: mID, Title: "Sync", Status: "ready"},
				}, nil
			},
		},
	}

	t.Run("success with limit cap", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodGet, "/meetings?limit=999&offset=5", nil, true)
		assert.NoError(t, h.list(c))
		assert.Equal(t, http.StatusOK, rec.Code)

		var resp api.ListResponse
		assert.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Len(t, resp.Items, 1)
		assert.Equal(t, mID.String(), resp.Items[0].MeetingID)
	})

	t.Run("bad limit param", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodGet, "/meetings?limit=-10", nil, true)
		assert.NoError(t, h.list(c))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
}

func TestHandler_GetAndViews(t *testing.T) {
	e := echo.New()
	mID := uuid.New()
	changedAt := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	h := handler{
		service: &stubService{
			getFn: func(ctx context.Context, id identity.Identity, meetingID uuid.UUID) (domain.Meeting, error) {
				if meetingID != mID {
					return domain.Meeting{}, api.NotFound()
				}
				return domain.Meeting{
					ID:              mID,
					Title:           "Demo",
					Status:          "ready",
					StatusChangedAt: changedAt,
					ErrorCode:       "transcribe_failed",
					ErrorText:       "provider timeout",
					Transcript:      "full transcript text",
					Summary:         "short summary",
				}, nil
			},
		},
	}

	t.Run("get card", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodGet, "/meetings/"+mID.String(), nil, true)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: mID.String()}})

		assert.NoError(t, h.get(c))
		assert.Equal(t, http.StatusOK, rec.Code)

		var card api.MeetingCard
		assert.NoError(t, json.Unmarshal(rec.Body.Bytes(), &card))
		assert.Equal(t, "Demo", card.Title)
	})

	t.Run("transcript", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodGet, "/meetings/"+mID.String()+"/transcript", nil, true)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: mID.String()}})

		assert.NoError(t, h.transcript(c))
		assert.Equal(t, http.StatusOK, rec.Code)

		var txt api.TextResponse
		assert.NoError(t, json.Unmarshal(rec.Body.Bytes(), &txt))
		assert.Equal(t, "full transcript text", txt.Text)
	})

	t.Run("status view keeps change time and job error", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodGet, "/meetings/"+mID.String()+"/status", nil, true)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: mID.String()}})

		assert.NoError(t, h.status(c))
		assert.Equal(t, http.StatusOK, rec.Code)

		var view api.StatusView
		assert.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
		assert.True(t, changedAt.Equal(view.StatusChangedAt))
		assert.Equal(t, "transcribe_failed", view.ErrorCode)
		assert.Equal(t, "provider timeout", view.ErrorText)
	})

	t.Run("not found from service", func(t *testing.T) {
		otherID := uuid.New().String()
		c, rec := newAuthContext(e, http.MethodGet, "/meetings/"+otherID, nil, true)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: otherID}})

		assert.NoError(t, h.get(c))
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})
}

func TestHandler_Create(t *testing.T) {
	e := echo.New()
	mID := uuid.New()
	fID := uuid.New()

	h := handler{
		limits: Limits{MaxUploadBytes: 1024},
		log:    logger.New(),
		service: &stubService{
			createFn: func(ctx context.Context, id identity.Identity, upload Upload) (domain.Meeting, error) {
				assert.Equal(t, "call.mp3", upload.Filename)
				assert.Equal(t, "Weekly", upload.Title)
				return domain.Meeting{
					ID:     mID,
					Status: "processing",
					Files:  []domain.MeetingFile{{ID: fID, Position: 0}},
				}, nil
			},
		},
	}

	t.Run("success", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodPost, "/meetings", []byte("audio"), true)
		c.Request().Header.Set("Content-Type", "audio/mpeg")
		c.Request().Header.Set(api.HeaderFilename, "call.mp3")
		c.Request().Header.Set(api.HeaderTitle, "Weekly")

		assert.NoError(t, h.create(c))
		assert.Equal(t, http.StatusCreated, rec.Code)

		var resp api.CreatedResponse
		assert.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, mID.String(), resp.MeetingID)
		assert.Equal(t, fID.String(), resp.FileID)
	})

	t.Run("validation fail - empty filename", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodPost, "/meetings", []byte("audio"), true)
		c.Request().Header.Set("Content-Type", "audio/mpeg")

		assert.NoError(t, h.create(c))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("validation fail - title > 200", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodPost, "/meetings", []byte("audio"), true)
		c.Request().Header.Set("Content-Type", "audio/mpeg")
		c.Request().Header.Set(api.HeaderFilename, "call.mp3")
		c.Request().Header.Set(api.HeaderTitle, strings.Repeat("x", 201))

		assert.NoError(t, h.create(c))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
}

func TestHandler_Search(t *testing.T) {
	e := echo.New()
	mID := uuid.New()

	h := handler{
		service: &stubService{
			findFn: func(ctx context.Context, id identity.Identity, query string, limit int) ([]domain.Meeting, error) {
				assert.Equal(t, "budget", query)
				return []domain.Meeting{{ID: mID, Title: "Q4 Budget", Status: "ready", Summary: "...budget 20206..."}}, nil
			},
		},
	}

	c, rec := newAuthContext(e, http.MethodGet, "/search?q=budget", nil, true)
	assert.NoError(t, h.search(c))
	assert.Equal(t, http.StatusOK, rec.Code)

	var resp api.FindResponse
	assert.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Len(t, resp.Items, 1)
	assert.Equal(t, "Q4 Budget", resp.Items[0].Title)
	assert.Equal(t, "...budget 20206...", resp.Items[0].Snippet)
}

func TestWriteFaultHandler(t *testing.T) {
	t.Run("conflict fault", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeFault(rec, &api.Fault{Code: "duplicate_file", Message: "exists"})
		assert.Equal(t, http.StatusConflict, rec.Code)
	})

	t.Run("unknown error -> 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeFault(rec, errors.New("db connection lost"))
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
	})
}

func TestHandler_add(t *testing.T) {
	e := echo.New()
	mID := uuid.New()
	oldFileID := uuid.New()
	newFileID := uuid.New()
	now := time.Now().UTC()

	h := handler{
		limits: Limits{MaxUploadBytes: 1024},
		log:    logger.New(),
		service: &stubService{
			addFn: func(ctx context.Context, id identity.Identity, meetingID uuid.UUID, upload Upload) (domain.Meeting, error) {
				return domain.Meeting{
					ID: mID,
					Files: []domain.MeetingFile{
						{ID: oldFileID, Position: 0, CreatedAt: now.Add(-time.Hour)},
						{ID: newFileID, Position: 1, CreatedAt: now},
					},
				}, nil
			},
		},
	}

	t.Run("returns id of just added file without client checksum", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodPost, "/meetings/"+mID.String()+"/files", []byte("audio"), true)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: mID.String()}})
		c.Request().Header.Set("Content-Type", "audio/mpeg")
		c.Request().Header.Set(api.HeaderFilename, "part2.mp3")

		assert.NoError(t, h.add(c))
		assert.Equal(t, http.StatusCreated, rec.Code)

		var resp api.AddFileResponse
		assert.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, newFileID.String(), resp.FileID)
		assert.Equal(t, 1, resp.Position)
	})

	t.Run("invalid uuid returns 404", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodPost, "/meetings/bad-id/files", []byte("audio"), true)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: "bad-id"}})
		c.Request().Header.Set("Content-Type", "audio/mpeg")
		c.Request().Header.Set(api.HeaderFilename, "part2.mp3")

		assert.NoError(t, h.add(c))
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})
}

func TestHandler_Retry(t *testing.T) {
	e := echo.New()
	mID := uuid.New()

	h := handler{
		log: logger.New(),
		service: &stubService{
			retryFn: func(ctx context.Context, id identity.Identity, meetingID uuid.UUID) error {
				if meetingID != mID {
					return api.NotFound()
				}
				return nil
			},
		},
	}

	t.Run("success", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodPost, "/meetings/"+mID.String()+"/retry", nil, true)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: mID.String()}})

		assert.NoError(t, h.retry(c))
		assert.Equal(t, http.StatusAccepted, rec.Code)
	})

	t.Run("unauthorized", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodPost, "/meetings/"+mID.String()+"/retry", nil, false)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: mID.String()}})

		assert.NoError(t, h.retry(c))
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("invalid uuid returns 404", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodPost, "/meetings/bad-id/retry", nil, true)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: "bad-id"}})

		assert.NoError(t, h.retry(c))
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})

	t.Run("service error", func(t *testing.T) {
		otherID := uuid.New()
		c, rec := newAuthContext(e, http.MethodPost, "/meetings/"+otherID.String()+"/retry", nil, true)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: otherID.String()}})

		assert.NoError(t, h.retry(c))
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})
}

func TestHandler_Delete(t *testing.T) {
	e := echo.New()
	mID := uuid.New()

	h := handler{
		log: logger.New(),
		service: &stubService{
			deleteFn: func(ctx context.Context, id identity.Identity, meetingID uuid.UUID) error {
				if meetingID != mID {
					return errors.New("delete failed")
				}
				return nil
			},
		},
	}

	t.Run("success", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodDelete, "/meetings/"+mID.String(), nil, true)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: mID.String()}})

		assert.NoError(t, h.delete(c))
		assert.Equal(t, http.StatusAccepted, rec.Code)
	})

	t.Run("unauthorized", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodDelete, "/meetings/"+mID.String(), nil, false)
		assert.NoError(t, h.delete(c))
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("invalid uuid returns 404", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodDelete, "/meetings/bad-id", nil, true)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: "bad-id"}})

		assert.NoError(t, h.delete(c))
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})

	t.Run("service error", func(t *testing.T) {
		otherID := uuid.New()
		c, rec := newAuthContext(e, http.MethodDelete, "/meetings/"+otherID.String(), nil, true)
		c.SetPathValues(echo.PathValues{{Name: "id", Value: otherID.String()}})

		assert.NoError(t, h.delete(c))
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
	})
}

func TestHandler_Chat_ValidationAndStatus(t *testing.T) {
	e := echo.New()
	mID := uuid.New()

	h := handler{
		limits: Limits{MaxUploadBytes: 1024, MaxChatBodyBytes: 1024},
		log:    logger.New(),
		service: &stubService{
			getFn: func(ctx context.Context, id identity.Identity, meetingID uuid.UUID) (domain.Meeting, error) {
				return domain.Meeting{
					ID:     mID,
					Status: "processing", // еще не completed
				}, nil
			},
		},
	}

	t.Run("unauthorized", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodPost, "/chat", nil, false)
		assert.NoError(t, h.chat(c))
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})

	t.Run("invalid json body", func(t *testing.T) {
		c, rec := newAuthContext(e, http.MethodPost, "/chat", []byte("{bad-json"), true)
		assert.NoError(t, h.chat(c))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("missing or invalid meeting_id", func(t *testing.T) {
		body, _ := json.Marshal(api.ChatRequest{MeetingID: "invalid", Question: "Hi?"})
		c, rec := newAuthContext(e, http.MethodPost, "/chat", body, true)
		assert.NoError(t, h.chat(c))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("empty question after trim", func(t *testing.T) {
		body, _ := json.Marshal(api.ChatRequest{MeetingID: mID.String(), Question: "   \t\n  "})
		c, rec := newAuthContext(e, http.MethodPost, "/chat", body, true)
		assert.NoError(t, h.chat(c))
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("meeting not completed returns 409 conflict", func(t *testing.T) {
		body, _ := json.Marshal(api.ChatRequest{MeetingID: mID.String(), Question: "What happened?"})
		c, rec := newAuthContext(e, http.MethodPost, "/chat", body, true)
		assert.NoError(t, h.chat(c))
		assert.Equal(t, http.StatusConflict, rec.Code)
	})

	t.Run("success calls worker and returns answer", func(t *testing.T) {
		workerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(api.Answer{
				Answer:  "Ответ от воркера",
				Sources: []string{mID.String()},
			})
		}))
		defer workerSrv.Close()

		hWithWorker := handler{
			limits: Limits{MaxUploadBytes: 1024, MaxChatBodyBytes: 1024},
			log:    logger.New(),
			worker: client.NewWorkerClient(workerSrv.URL, "tok", time.Second),
			service: &stubService{
				getFn: func(ctx context.Context, id identity.Identity, meetingID uuid.UUID) (domain.Meeting, error) {
					return domain.Meeting{ID: mID, Status: string(domain.StatusCompleted)}, nil
				},
			},
		}

		body, _ := json.Marshal(api.ChatRequest{MeetingID: mID.String(), Question: "Что решили?"})
		c, rec := newAuthContext(e, http.MethodPost, "/chat", body, true)

		assert.NoError(t, hWithWorker.chat(c))
		assert.Equal(t, http.StatusOK, rec.Code)

		var ans api.Answer
		assert.NoError(t, json.Unmarshal(rec.Body.Bytes(), &ans))
		assert.Equal(t, "Ответ от воркера", ans.Answer)
	})
}
