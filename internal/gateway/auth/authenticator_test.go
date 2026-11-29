package auth_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/gateway/auth"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/stretchr/testify/assert"
)

func TestTokenAuthenticator_Authenticate(t *testing.T) {
	authenticator := auth.TokenAuthenticator{
		Tokens: map[string]string{
			"valid-tg-token": "tg",
			"valid-vk-token": "vk",
		},
	}

	tests := []struct {
		name       string
		authHeader string
		userID     string
		wantID     identity.Identity
		wantErr    error
	}{
		{
			name:       "success",
			authHeader: "Bearer valid-tg-token",
			userID:     "12345",
			wantID:     identity.Identity{Source: "tg", ExternalID: "12345"},
			wantErr:    nil,
		},
		{
			name:       "missing authorization header",
			authHeader: "",
			userID:     "12345",
			wantID:     identity.Identity{},
			wantErr:    auth.ErrUnautorized,
		},
		{
			name:       "invalid auth prefix",
			authHeader: "Basic valid-tg-token",
			userID:     "12345",
			wantID:     identity.Identity{},
			wantErr:    auth.ErrUnautorized,
		},
		{
			name:       "unknown token",
			authHeader: "Bearer wrong-token",
			userID:     "12345",
			wantID:     identity.Identity{},
			wantErr:    auth.ErrUnautorized,
		},
		{
			name:       "missing user id header",
			authHeader: "Bearer valid-vk-token",
			userID:     "",
			wantID:     identity.Identity{},
			wantErr:    auth.ErrUserIDRequired,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if tt.authHeader != "" {
				req.Header.Set("Authorization", tt.authHeader)
			}
			if tt.userID != "" {
				req.Header.Set(api.HeaderUserID, tt.userID)
			}

			gotID, gotErr := authenticator.Authenticate(req)
			if tt.wantErr != nil {
				assert.ErrorIs(t, gotErr, tt.wantErr)
				assert.Empty(t, gotID)
				return
			}

			assert.NoError(t, gotErr)
			assert.Equal(t, tt.wantID, gotID)
		})
	}
}
