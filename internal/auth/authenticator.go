package auth

import (
	"errors"
	"net/http"
	"strings"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
)

var (
	ErrUnautorized    = errors.New("unautorized")
	ErrUserIDRequired = errors.New("X-User-Id is required")
)

type GatewayAuthenticator struct {
	Tokens map[string]string // token -> source vk cli tg
}

func (a GatewayAuthenticator) Authenticate(r *http.Request) (identity.Identity, error) {
	const prefix = "Bearer "
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, prefix) {
		return identity.Identity{}, ErrUnautorized
	}
	source, ok := a.Tokens[strings.TrimPrefix(header, prefix)]
	if !ok {
		return identity.Identity{}, ErrUnautorized
	}

	externalID := r.Header.Get(api.HeaderUserID)
	if externalID == "" {
		return identity.Identity{}, ErrUserIDRequired
	}
	return identity.Identity{Source: source, ExternalID: externalID}, nil
}

type InternalAuthenticator struct {
	Token string
}

func (a InternalAuthenticator) Authenticate(r *http.Request) (identity.Identity, error) {
	if r.Header.Get(api.HeaderToken) != a.Token {
		return identity.Identity{}, ErrUnautorized
	}

	source := r.Header.Get(api.HeaderUserSource)
	if !identity.ValidSource(source) {
		return identity.Identity{}, ErrUnautorized
	}
	externalID := r.Header.Get(api.HeaderUserID)
	if externalID == "" {
		return identity.Identity{}, ErrUserIDRequired
	}
	return identity.Identity{Source: source, ExternalID: externalID}, nil
}
