//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/auth"
	"github.com/KonstantinPavlov/meet-memo/internal/catalog"
	"github.com/KonstantinPavlov/meet-memo/internal/client"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore/local"
	"github.com/KonstantinPavlov/meet-memo/internal/gateway"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type pipelineHarness struct {
	cliToken      string
	tgToken       string
	internalToken string
	gatewayURL    string
	chatCalls     *atomic.Int32
}

func (h pipelineHarness) clientFor(token, userID string) *client.Client {
	return client.New(h.gatewayURL, "/v1", token, userID, 5*time.Second)
}

func setupPipeline(t *testing.T, maxUpload, maxChat int64) pipelineHarness {
	t.Helper()

	const (
		cliToken      = "cli-test-token"
		tgToken       = "tg-test-token"
		internalToken = "internal-secret"
	)

	if maxUpload <= 0 {
		maxUpload = 10 << 20
	}
	if maxChat <= 0 {
		maxChat = 1 << 20
	}

	log := logger.NewWithLevel(logger.StrLevel("error").Level())
	var chatCalls atomic.Int32

	// 1. Заглушка Worker для проверки сквозного маршрута /v1/chat -> /chat
	workerMux := http.NewServeMux()
	workerMux.HandleFunc("/chat", func(w http.ResponseWriter, r *http.Request) {
		chatCalls.Add(1)
		if r.Header.Get(api.HeaderToken) != internalToken ||
			r.Header.Get(api.HeaderUserSource) == "" ||
			r.Header.Get(api.HeaderUserID) == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		var req api.ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.Answer{
			Answer:  "Ответ на: " + req.Question,
			Sources: []string{req.MeetingID},
		})
	})
	workerSrv := httptest.NewServer(workerMux)
	t.Cleanup(workerSrv.Close)

	// 2. Catalog (LocalStore + MemoryMeetingService + Echo + httptest.Server)
	store, err := local.New(t.TempDir())
	require.NoError(t, err)

	svc := catalog.NewMemoryMeetingService(store, log)
	workerClient := client.NewWorkerClient(workerSrv.URL, internalToken, 3*time.Second)

	catalogEcho := echo.New()
	catalog.Routes(
		catalogEcho,
		svc,
		workerClient,
		auth.InternalAuthenticator{Token: internalToken},
		log,
		catalog.Limits{
			MaxUploadBytes:   maxUpload,
			MaxChatBodyBytes: maxChat,
		},
	)
	catalogSrv := httptest.NewServer(catalogEcho)
	t.Cleanup(catalogSrv.Close)

	// 3. Gateway (GatewayAuthenticator + ReverseProxy + Echo + httptest.Server)
	routes, err := gateway.ParseRoutes([]gateway.RouteConfig{
		{Path: "/v1", Upstream: catalogSrv.URL},
	})
	require.NoError(t, err)

	proxy := gateway.New(gateway.Config{
		Routes:  routes,
		Token:   internalToken,
		Timeout: 5 * time.Second,
	}, log)

	gatewayEcho := echo.New()
	proxy.Register(gatewayEcho, gateway.Middleware(auth.GatewayAuthenticator{
		Tokens: map[string]string{
			cliToken: "cli",
			tgToken:  "tg",
		},
	}))

	gatewaySrv := httptest.NewServer(gatewayEcho)
	t.Cleanup(gatewaySrv.Close)

	return pipelineHarness{
		cliToken:      cliToken,
		tgToken:       tgToken,
		internalToken: internalToken,
		gatewayURL:    gatewaySrv.URL,
		chatCalls:     &chatCalls,
	}
}

func tempAudio(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

type pipelineCase struct {
	name string
	run  func(t *testing.T, h pipelineHarness)
}

var pipelineCases = []pipelineCase{
	{
		name: "Me resolves source from gateway token and returns same user",
		run: func(t *testing.T, h pipelineHarness) {
			ctx := t.Context()
			cli := h.clientFor(h.cliToken, t.Name())

			u1, err := cli.Me(ctx)
			require.NoError(t, err)
			assert.Equal(t, "cli", u1.Source)
			assert.Equal(t, t.Name(), u1.ExternalID)

			u2, err := cli.Me(ctx)
			require.NoError(t, err)
			assert.Equal(t, u1.UserID, u2.UserID)
		},
	},
	{
		name: "Create uses filename as title when title is empty and sets position 0",
		run: func(t *testing.T, h pipelineHarness) {
			ctx := t.Context()
			cli := h.clientFor(h.cliToken, t.Name())

			created, err := cli.Create(ctx, tempAudio(t, "standup.ogg", "audio-0"), "")
			require.NoError(t, err)
			assert.Equal(t, 0, created.Position)

			card, err := cli.Get(ctx, created.MeetingID)
			require.NoError(t, err)
			assert.Equal(t, "standup.ogg", card.Title)
			require.Len(t, card.Files, 1)
			assert.Equal(t, 0, card.Files[0].Position)
		},
	},
	{
		name: "AddFile assigns explicit and auto-incremented positions",
		run: func(t *testing.T, h pipelineHarness) {
			ctx := t.Context()
			cli := h.clientFor(h.cliToken, t.Name())

			created, err := cli.Create(ctx, tempAudio(t, "part0.ogg", "p0"), "Sync")
			require.NoError(t, err)

			added2, err := cli.AddFile(ctx, created.MeetingID, tempAudio(t, "part2.ogg", "p2"), 2)
			require.NoError(t, err)
			assert.Equal(t, 2, added2.Position)

			added3, err := cli.AddFile(ctx, created.MeetingID, tempAudio(t, "part3.ogg", "p3"), -1)
			require.NoError(t, err)
			assert.Equal(t, 3, added3.Position)

			card, err := cli.Get(ctx, created.MeetingID)
			require.NoError(t, err)
			require.Len(t, card.Files, 3)
		},
	},
	{
		name: "AddFile rejects duplicate checksum with 409 duplicate_file",
		run: func(t *testing.T, h pipelineHarness) {
			ctx := t.Context()
			cli := h.clientFor(h.cliToken, t.Name())

			f := tempAudio(t, "part0.ogg", "same-bytes")
			created, err := cli.Create(ctx, f, "Dup Check")
			require.NoError(t, err)

			_, err = cli.AddFile(ctx, created.MeetingID, f, 1)
			var apiErr *client.Error
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusConflict, apiErr.Status)
			assert.Equal(t, "duplicate_file", apiErr.Detail.Code)
		},
	},
	{
		name: "AddFile rejects occupied position with 409 position_taken",
		run: func(t *testing.T, h pipelineHarness) {
			ctx := t.Context()
			cli := h.clientFor(h.cliToken, t.Name())

			created, err := cli.Create(ctx, tempAudio(t, "part0.ogg", "bytes-0"), "Pos Check")
			require.NoError(t, err)

			_, err = cli.AddFile(ctx, created.MeetingID, tempAudio(t, "part1.ogg", "bytes-1"), 0)
			var apiErr *client.Error
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusConflict, apiErr.Status)
			assert.Equal(t, "position_taken", apiErr.Detail.Code)
		},
	},
	{
		name: "List, Status, Transcript, Summary, Find and Chat work end-to-end",
		run: func(t *testing.T, h pipelineHarness) {
			ctx := t.Context()
			cli := h.clientFor(h.cliToken, t.Name())

			m1, err := cli.Create(ctx, tempAudio(t, "a.ogg", "audio-a"), "Architecture Review")
			require.NoError(t, err)
			_, err = cli.Create(ctx, tempAudio(t, "b.ogg", "audio-b"), "Budget Planning")
			require.NoError(t, err)

			items, err := cli.List(ctx, 1, 0)
			require.NoError(t, err)
			require.Len(t, items, 1)

			st, err := cli.Status(ctx, m1.MeetingID)
			require.NoError(t, err)
			assert.Equal(t, m1.Status, st.Status)

			tr, err := cli.Transcript(ctx, m1.MeetingID)
			require.NoError(t, err)
			assert.NotEmpty(t, tr)

			sum, err := cli.Summary(ctx, m1.MeetingID)
			require.NoError(t, err)
			assert.Contains(t, sum, "Architecture Review")

			found, err := cli.Find(ctx, "Architecture")
			require.NoError(t, err)
			require.Len(t, found, 1)
			assert.Equal(t, m1.MeetingID, found[0].MeetingID)

			// 1. Чат без meeting_id отклоняется каталогом с 400 invalid_argument
			before := h.chatCalls.Load()
			var apiErr *client.Error
			_, err = cli.Chat(ctx, "", "Общий вопрос")
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusBadRequest, apiErr.Status)
			assert.Equal(t, "invalid_argument", apiErr.Detail.Code)
			assert.Equal(t, before, h.chatCalls.Load(), "no calls to worker with empty meeting_id")

			// 2. Чат по встрече в статусе created отклоняется каталогом с 409 not_ready
			_, err = cli.Chat(ctx, m1.MeetingID, "Какие задачи взяли в спринт?")
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusConflict, apiErr.Status)
			assert.Equal(t, "not_ready", apiErr.Detail.Code)
			assert.Equal(t, before, h.chatCalls.Load(), "no calls to worker if meeting is not ready")
		},
	},
	{
		name: "Users are isolated across different external IDs and sources",
		run: func(t *testing.T, h pipelineHarness) {
			ctx := t.Context()
			cliOwner := h.clientFor(h.cliToken, "shared-user")
			cliStranger := h.clientFor(h.cliToken, "stranger-user")
			tgSameExternalID := h.clientFor(h.tgToken, "shared-user")

			created, err := cliOwner.Create(ctx, tempAudio(t, "secret.ogg", "secret"), "Private")
			require.NoError(t, err)

			for _, other := range []*client.Client{cliStranger, tgSameExternalID} {
				_, err := other.Get(ctx, created.MeetingID)
				var apiErr *client.Error
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, http.StatusNotFound, apiErr.Status)
				assert.Equal(t, "not_found", apiErr.Detail.Code)
			}
		},
	},
	{
		name: "Retry on non-failed meeting returns 409 retry_not_allowed",
		run: func(t *testing.T, h pipelineHarness) {
			ctx := t.Context()
			cli := h.clientFor(h.cliToken, t.Name())

			created, err := cli.Create(ctx, tempAudio(t, "call.ogg", "audio"), "Retry Check")
			require.NoError(t, err)

			err = cli.Retry(ctx, created.MeetingID)
			var apiErr *client.Error
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusConflict, apiErr.Status)
			assert.Equal(t, "retry_not_allowed", apiErr.Detail.Code)
		},
	},
	{
		name: "Delete removes meeting so subsequent Get returns 404",
		run: func(t *testing.T, h pipelineHarness) {
			ctx := t.Context()
			cli := h.clientFor(h.cliToken, t.Name())

			created, err := cli.Create(ctx, tempAudio(t, "del.ogg", "audio"), "To Delete")
			require.NoError(t, err)

			require.NoError(t, cli.Delete(ctx, created.MeetingID))

			_, err = cli.Get(ctx, created.MeetingID)
			var apiErr *client.Error
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, http.StatusNotFound, apiErr.Status)
		},
	},
}

func TestContract_ClientGatewayCatalog_Memory(t *testing.T) {
	h := setupPipeline(t, 0, 0)
	for _, tc := range pipelineCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.run(t, h)
		})
	}
}

func TestIntegration_ClientGatewayCatalog_RoutingAndTransportErrors(t *testing.T) {
	h := setupPipeline(t, 64, 64)
	ctx := t.Context()

	var apiErr *client.Error

	t.Run("invalid bearer token returns 401 unauthorized", func(t *testing.T) {
		c := h.clientFor("bad-token", "u1")
		_, err := c.Me(ctx)
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusUnauthorized, apiErr.Status)
		assert.Equal(t, "unauthorized", apiErr.Detail.Code)
	})

	t.Run("missing X-User-ID returns 401 invalid_argument", func(t *testing.T) {
		c := h.clientFor(h.cliToken, "")
		_, err := c.Me(ctx)
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusUnauthorized, apiErr.Status)
		assert.Equal(t, "invalid_argument", apiErr.Detail.Code)
	})

	t.Run("unmatched gateway prefix returns 404 not_found", func(t *testing.T) {
		c := client.New(h.gatewayURL, "/v2", h.cliToken, "u1", 5*time.Second)
		_, err := c.Me(ctx)
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusNotFound, apiErr.Status)
		assert.Equal(t, "not_found", apiErr.Detail.Code)
	})

	t.Run("invalid meeting UUID returns 404 not_found", func(t *testing.T) {
		c := h.clientFor(h.cliToken, "u1")
		_, err := c.Get(ctx, "not-a-uuid")
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusNotFound, apiErr.Status)
		assert.Equal(t, "not_found", apiErr.Detail.Code)
	})

	t.Run("upload exceeding MaxUploadBytes is rejected", func(t *testing.T) {
		c := h.clientFor(h.cliToken, "u1")
		_, err := c.Create(ctx, tempAudio(t, "huge.ogg", string(make([]byte, 256))), "Big")
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusRequestEntityTooLarge, apiErr.Status)
		assert.Equal(t, "file_too_large", apiErr.Detail.Code)
	})

	t.Run("chat exceeding MaxChatBodyBytes is rejected", func(t *testing.T) {
		c := h.clientFor(h.cliToken, "u1")
		_, err := c.Chat(ctx, "", string(make([]byte, 256)))
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusRequestEntityTooLarge, apiErr.Status)
		assert.Equal(t, "payload_too_large", apiErr.Detail.Code)
	})

	t.Run("unavailable upstream returns 502 bad_gateway", func(t *testing.T) {
		deadUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		deadURL := deadUpstream.URL
		deadUpstream.Close()

		log := logger.NewWithLevel(logger.StrLevel("error").Level())
		routes, err := gateway.ParseRoutes([]gateway.RouteConfig{
			{Path: "/v1", Upstream: deadURL},
		})
		require.NoError(t, err)

		proxy := gateway.New(gateway.Config{
			Routes:  routes,
			Token:   "internal",
			Timeout: time.Second,
		}, log)

		e := echo.New()
		proxy.Register(e, gateway.Middleware(auth.GatewayAuthenticator{
			Tokens: map[string]string{"tok": "cli"},
		}))
		gw := httptest.NewServer(e)
		t.Cleanup(gw.Close)

		c := client.New(gw.URL, "/v1", "tok", "u1", 2*time.Second)
		_, err = c.Me(ctx)
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusBadGateway, apiErr.Status)
		assert.Equal(t, "bad_gateway", apiErr.Detail.Code)
	})

	t.Run("slow upstream returns 504 gateway_timeout", func(t *testing.T) {
		slowUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(200 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(slowUpstream.Close)

		log := logger.NewWithLevel(logger.StrLevel("error").Level())
		routes, err := gateway.ParseRoutes([]gateway.RouteConfig{
			{Path: "/v1", Upstream: slowUpstream.URL},
		})
		require.NoError(t, err)

		proxy := gateway.New(gateway.Config{
			Routes:  routes,
			Token:   "internal",
			Timeout: 50 * time.Millisecond,
		}, log)

		e := echo.New()
		proxy.Register(e, gateway.Middleware(auth.GatewayAuthenticator{
			Tokens: map[string]string{"tok": "cli"},
		}))
		gw := httptest.NewServer(e)
		t.Cleanup(gw.Close)

		c := client.New(gw.URL, "/v1", "tok", "u1", 2*time.Second)
		_, err = c.Me(ctx)
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusGatewayTimeout, apiErr.Status)
		assert.Equal(t, "gateway_timeout", apiErr.Detail.Code)
	})
}
