package client_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/client"
	"github.com/stretchr/testify/assert"
)

func TestClient_NewAndWithUser(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/me", r.URL.Path)
		assert.Equal(t, "Bearer secret-tok", r.Header.Get("Authorization"))
		assert.Equal(t, "application/json", r.Header.Get("Accept"))
		assert.Equal(t, "user-2", r.Header.Get(api.HeaderUserID))

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.User{UserID: "u2", ExternalID: "user-2"})
	}))
	defer srv.Close()

	// Проверяем нормализацию слэшей и дефолтный basePath ("/v1")
	c1 := client.New(srv.URL+"/", "  ", "secret-tok", "user-1", 0)
	c2 := c1.WithUser("user-2")

	user, err := c2.Me(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, "u2", user.UserID)
}

func TestClient_ReadMethods(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/custom/me":
			_ = json.NewEncoder(w).Encode(api.User{
				UserID:      "u-1",
				Source:      "tg",
				ExternalID:  "42",
				DisplayName: "Alice",
				CreatedAt:   now,
			})

		case r.Method == http.MethodGet && r.URL.Path == "/custom/meetings":
			assert.Equal(t, "10", r.URL.Query().Get("limit"))
			assert.Equal(t, "20", r.URL.Query().Get("offset"))
			_ = json.NewEncoder(w).Encode(api.ListResponse{
				Items: []api.ListItem{{MeetingID: "m-1", Title: "Sync"}},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/custom/meetings/m-1":
			_ = json.NewEncoder(w).Encode(api.MeetingCard{
				MeetingID: "m-1",
				Title:     "Sync",
				Status:    "done",
			})

		case r.Method == http.MethodGet && r.URL.Path == "/custom/meetings/m-1/status":
			_ = json.NewEncoder(w).Encode(api.StatusView{
				MeetingID: "m-1",
				Status:    "processing",
			})

		case r.Method == http.MethodGet && r.URL.Path == "/custom/meetings/m-1/transcript":
			_ = json.NewEncoder(w).Encode(api.TextResponse{
				MeetingID: "m-1",
				Text:      "hello world",
			})

		case r.Method == http.MethodGet && r.URL.Path == "/custom/meetings/m-1/summary":
			_ = json.NewEncoder(w).Encode(api.TextResponse{
				MeetingID: "m-1",
				Text:      "short summary",
			})

		case r.Method == http.MethodGet && r.URL.Path == "/custom/search":
			assert.Equal(t, "budget 2026", r.URL.Query().Get("q"))
			_ = json.NewEncoder(w).Encode(api.FindResponse{
				Items: []api.Found{{MeetingID: "m-1", Snippet: "...budget 2026..."}},
			})

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := client.New(srv.URL, "/custom/", "tok", "", 5*time.Second)
	ctx := context.Background()

	t.Run("Me", func(t *testing.T) {
		u, err := c.Me(ctx)
		assert.NoError(t, err)
		assert.Equal(t, "Alice", u.DisplayName)
	})

	t.Run("List", func(t *testing.T) {
		items, err := c.List(ctx, 10, 20)
		assert.NoError(t, err)
		assert.Len(t, items, 1)
		assert.Equal(t, "m-1", items[0].MeetingID)
	})

	t.Run("Get", func(t *testing.T) {
		card, err := c.Get(ctx, "m-1")
		assert.NoError(t, err)
		assert.Equal(t, "done", card.Status)
	})

	t.Run("Status", func(t *testing.T) {
		st, err := c.Status(ctx, "m-1")
		assert.NoError(t, err)
		assert.Equal(t, "processing", st.Status)
	})

	t.Run("Transcript", func(t *testing.T) {
		txt, err := c.Transcript(ctx, "m-1")
		assert.NoError(t, err)
		assert.Equal(t, "hello world", txt)
	})

	t.Run("Summary", func(t *testing.T) {
		txt, err := c.Summary(ctx, "m-1")
		assert.NoError(t, err)
		assert.Equal(t, "short summary", txt)
	})

	t.Run("Find", func(t *testing.T) {
		found, err := c.Find(ctx, "budget 2026")
		assert.NoError(t, err)
		assert.Len(t, found, 1)
		assert.Equal(t, "...budget 2026...", found[0].Snippet)
	})
}

func TestClient_MutationsAndChat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/chat":			
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			var req api.ChatRequest
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			assert.Equal(t, "What was decided?", req.Question)
			assert.Equal(t, "m-42", req.MeetingID)

			_ = json.NewEncoder(w).Encode(api.Answer{
				Answer:  "Release on Friday",
				Sources: []string{"m-42"},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/v1/meetings/m-42/retry":
			w.WriteHeader(http.StatusAccepted)

		case r.Method == http.MethodDelete && r.URL.Path == "/v1/meetings/m-42":
			w.WriteHeader(http.StatusNoContent)

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := client.New(srv.URL, "", "tok", "u-1", 5*time.Second)
	ctx := context.Background()

	t.Run("Chat", func(t *testing.T) {
		ans, err := c.Chat(ctx, "m-42", "What was decided?")
		assert.NoError(t, err)
		assert.Equal(t, "Release on Friday", ans.Answer)
		assert.Equal(t, []string{"m-42"}, ans.Sources)
	})

	t.Run("Retry", func(t *testing.T) {
		assert.NoError(t, c.Retry(ctx, "m-42"))
	})

	t.Run("Delete", func(t *testing.T) {
		assert.NoError(t, c.Delete(ctx, "m-42"))
	})
}

func TestClient_UploadMethods(t *testing.T) {
	tmpDir := t.TempDir()
	audioPath := filepath.Join(tmpDir, "call.mp3")
	content := []byte("fake-mp3-binary-payload")
	assert.NoError(t, os.WriteFile(audioPath, content, 0o600))

	sum := sha256.Sum256(content)
	expectedSHA := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, content, body)
		assert.Equal(t, int64(len(content)), r.ContentLength)
		assert.Equal(t, "call.mp3", r.Header.Get(api.HeaderFilename))
		assert.Equal(t, expectedSHA, r.Header.Get(api.HeaderChecksum))
		assert.Equal(t, "audio/mpeg", r.Header.Get("Content-Type"))

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/meetings":
			assert.Equal(t, "Weekly Standup", r.Header.Get(api.HeaderTitle))
			assert.Empty(t, r.Header.Get(api.HeaderPart))

			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.CreatedResponse{
				MeetingID: "m-100",
				FileID:    "f-1",
				Position:  0,
				Status:    "queued",
			})

		case r.Method == http.MethodPost && r.URL.Path == "/v1/meetings/m-100/files":
			assert.Empty(t, r.Header.Get(api.HeaderTitle))
			assert.Equal(t, "2", r.Header.Get(api.HeaderPart))

			_ = json.NewEncoder(w).Encode(api.AddFileResponse{
				MeetingID: "m-100",
				FileID:    "f-2",
				Position:  2,
			})

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := client.New(srv.URL, "", "tok", "u-1", 5*time.Second)
	ctx := context.Background()

	t.Run("Create", func(t *testing.T) {
		resp, err := c.Create(ctx, audioPath, "Weekly Standup")
		assert.NoError(t, err)
		assert.Equal(t, "m-100", resp.MeetingID)
		assert.Equal(t, "f-1", resp.FileID)
	})

	t.Run("AddFile", func(t *testing.T) {
		resp, err := c.AddFile(ctx, "m-100", audioPath, 2)
		assert.NoError(t, err)
		assert.Equal(t, "f-2", resp.FileID)
		assert.Equal(t, 2, resp.Position)
	})

	t.Run("Create file not found", func(t *testing.T) {
		_, err := c.Create(ctx, filepath.Join(tmpDir, "missing.mp3"), "Title")
		assert.Error(t, err)
	})
}

func TestClient_ErrorResponses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/meetings/json-error":
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(api.ErrorBody{
				Error: api.ErrorDetail{
					Code:    "invalid_argument",
					Message: "limit must be positive",
				},
			})

		case "/v1/meetings/plain-error":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("<html>502 Bad Gateway</html>"))

		case "/v1/meetings/empty-code-error":
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":{"message":"no code"}}`))

		default:
			t.Fatalf("unexpected request path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	c := client.New(srv.URL, "", "tok", "u-1", 5*time.Second)
	ctx := context.Background()

	t.Run("structured api error", func(t *testing.T) {
		_, err := c.Get(ctx, "json-error")
		var apiErr *client.Error
		assert.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusBadRequest, apiErr.Status)
		assert.Equal(t, "invalid_argument", apiErr.Detail.Code)
		assert.Equal(t, "limit must be positive", apiErr.Detail.Message)
	})

	t.Run("non-json error fallback", func(t *testing.T) {
		_, err := c.Get(ctx, "plain-error")
		var apiErr *client.Error
		assert.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusBadGateway, apiErr.Status)
		assert.Equal(t, "invalid_response", apiErr.Detail.Code)
		assert.Equal(t, "gateway reponse 502", apiErr.Detail.Message)
	})

	t.Run("json error without code fallback", func(t *testing.T) {
		_, err := c.Get(ctx, "empty-code-error")
		var apiErr *client.Error
		assert.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusUnprocessableEntity, apiErr.Status)
		assert.Equal(t, "invalid_response", apiErr.Detail.Code)
	})
}