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

type TokenAuthenticator struct {
	Tokens map[string]string // tokemn -> source vk cli tg
}

func (a TokenAuthenticator) Authenticate(r *http.Request) (identity.Identity, error) {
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
