package proxy_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/gateway/auth"
	"github.com/KonstantinPavlov/meet-memo/internal/gateway/proxy"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
)

type mockAuthenticator struct {
	id  identity.Identity
	err error
}

func (m mockAuthenticator) Authenticate(r *http.Request) (identity.Identity, error) {
	return m.id, m.err
}

func TestMiddleware(t *testing.T) {
	expectedIdentity := identity.Identity{Source: "cli", ExternalID: "user-99"}

	tests := []struct {
		name           string
		authMock       mockAuthenticator
		wantStatus     int
		wantErrCode    string
		wantErrMessage string
		expectNextCall bool
	}{
		{
			name:           "success sets identity in context and calls next",
			authMock:       mockAuthenticator{id: expectedIdentity, err: nil},
			wantStatus:     http.StatusOK,
			expectNextCall: true,
		},
		{
			name:           "unauthorized error",
			authMock:       mockAuthenticator{err: auth.ErrUnautorized},
			wantStatus:     http.StatusUnauthorized,
			wantErrCode:    "unauthorized",
			wantErrMessage: "permissions denied: check token cfg",
			expectNextCall: false,
		},
		{
			name:           "user id required error",
			authMock:       mockAuthenticator{err: auth.ErrUserIDRequired},
			wantStatus:     http.StatusUnauthorized,
			wantErrCode:    "invalid_argument",
			wantErrMessage: "user not specified",
			expectNextCall: false,
		},
		{
			name:           "unexpected internal error",
			authMock:       mockAuthenticator{err: errors.New("db connection failed")},
			wantStatus:     http.StatusInternalServerError,
			wantErrCode:    "internal",
			wantErrMessage: "internal server error",
			expectNextCall: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := echo.New()
			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			rec := httptest.NewRecorder()
			c := e.NewContext(req, rec)

			nextCalled := false
			nextHandler := func(c *echo.Context) error {
				nextCalled = true				
				gotID, ok := identity.From(c.Request().Context())
				assert.True(t, ok)
				assert.Equal(t, expectedIdentity, gotID)
				return c.NoContent(http.StatusOK)
			}

			mw := proxy.Middleware(tt.authMock)
			err := mw(nextHandler)(c)

			assert.NoError(t, err)
			assert.Equal(t, tt.expectNextCall, nextCalled)
			assert.Equal(t, tt.wantStatus, rec.Code)

			if !tt.expectNextCall {
				var body api.ErrorBody
				assert.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
				assert.Equal(t, tt.wantErrCode, body.Error.Code)
				assert.Equal(t, tt.wantErrMessage, body.Error.Message)
			}
		})
	}
}
