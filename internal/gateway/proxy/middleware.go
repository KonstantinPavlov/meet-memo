package proxy

import (
	"errors"
	"net/http"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/gateway/auth"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/labstack/echo/v5"
)

func Middleware(a auth.Authenticator) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			id, err := a.Authenticate(c.Request())

			switch {
			case err == nil:
				c.SetRequest(c.Request().WithContext(identity.With(c.Request().Context(), id)))
				return next(c)
			case errors.Is(err, auth.ErrUnautorized):
				return writeJSON(c, http.StatusUnauthorized, "unauthorized", "permissions denied: check token cfg")
			case errors.Is(err, auth.ErrUserIDRequired):
				return writeJSON(c, http.StatusUnauthorized, "invalid_argument", "user not specified")
			default:
				return writeJSON(c, http.StatusInternalServerError, "internal", "internal server error")
			}
		}
	}
}

func writeJSON(c *echo.Context, status int, code, message string) error {
	return c.JSON(status, api.ErrorBody{
		Error: api.ErrorDetail{Code: code, Message: message},
	})
}
