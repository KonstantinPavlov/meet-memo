package auth

import (
	"net/http"

	"github.com/KonstantinPavlov/meet-memo/internal/identity"
)

type Authenticator interface {
	Authenticate(r *http.Request) (identity.Identity, error)
}
