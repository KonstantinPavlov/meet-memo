package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkerClient_Ask(t *testing.T) {
	id := identity.Identity{
		Source:     "tg",
		ExternalID: "42",
	}

	t.Run("success", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/chat", r.URL.Path)
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			assert.Equal(t, "worker-secret", r.Header.Get(api.HeaderToken))
			assert.Equal(t, "tg", r.Header.Get(api.HeaderUserSource))
			assert.Equal(t, "42", r.Header.Get(api.HeaderUserID))

			var req api.ChatRequest
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			assert.Equal(t, "m-123", req.MeetingID)
			assert.Equal(t, "Какие главные итоги?", req.Question)

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(api.Answer{
				Answer:  "Договорились о релизе в пятницу.",
				Sources: []string{"m-123"},
			})
		}))
		defer srv.Close()

		// Передаем timeout <= 0, чтобы проверить установку дефолтного таймаута
		wc := NewWorkerClient(srv.URL, "worker-secret", 0)
		ans, err := wc.Ask(context.Background(), id, "m-123", "Какие главные итоги?")

		require.NoError(t, err)
		assert.Equal(t, "Договорились о релизе в пятницу.", ans.Answer)
		assert.Equal(t, []string{"m-123"}, ans.Sources)
	})

	t.Run("structured api error from worker", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(api.ErrorBody{
				Error: api.ErrorDetail{
					Code:    "invalid_argument",
					Message: "empty question",
				},
			})
		}))
		defer srv.Close()

		wc := NewWorkerClient(srv.URL, "worker-secret", 5*time.Second)
		_, err := wc.Ask(context.Background(), id, "m-123", "")

		var apiErr *Error
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusBadRequest, apiErr.Status)
		assert.Equal(t, "invalid_argument", apiErr.Detail.Code)
		assert.Equal(t, "empty question", apiErr.Detail.Message)
	})

	t.Run("non-json error fallback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("service unavailable"))
		}))
		defer srv.Close()

		wc := NewWorkerClient(srv.URL, "worker-secret", 5*time.Second)
		_, err := wc.Ask(context.Background(), id, "m-123", "Hi?")

		var apiErr *Error
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusServiceUnavailable, apiErr.Status)
		assert.Equal(t, "invalid_response", apiErr.Detail.Code)
	})

	t.Run("invalid json in 200 OK response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{broken-json"))
		}))
		defer srv.Close()

		wc := NewWorkerClient(srv.URL, "worker-secret", 5*time.Second)
		_, err := wc.Ask(context.Background(), id, "m-123", "Hi?")

		require.Error(t, err)
	})

	t.Run("request fails on unreachable server or cancelled context", func(t *testing.T) {
		wc := NewWorkerClient("http://127.0.0.1:0", "worker-secret", 100*time.Millisecond)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := wc.Ask(ctx, id, "m-123", "Hi?")
		require.Error(t, err)
	})
}