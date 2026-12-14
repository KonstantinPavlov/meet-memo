package catalog

import (
	"github.com/KonstantinPavlov/meet-memo/internal/auth"
	"github.com/KonstantinPavlov/meet-memo/internal/client"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/labstack/echo/v5"
)

func Routes(e *echo.Echo, service MeetingService, worker *client.WorkerClient, a auth.Authenticator, l *logger.Logger, limit Limits) {
	handler := handler{service: service, worker: worker, log: l, limits: limit}
	group := e.Group("", authMiddleware(a))
	group.GET("/me", handler.me)
	group.GET("/meetings", handler.list)
	group.GET("/meetings/:id", handler.get)
	group.GET("/meetings/:id/status", handler.status)
	group.GET("/meetings/:id/transcript", handler.transcript)
	group.GET("/meetings/:id/summary", handler.summary)
	group.POST("/meetings", handler.create)
	group.POST("/meetings/:id/files", handler.add)
	group.POST("/meetings/:id/retry", handler.retry)
	group.DELETE("/meetings/:id", handler.delete)
	group.GET("/search", handler.search)
	group.POST("/chat", handler.chat)
}

func authMiddleware(a auth.Authenticator) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			id, err := a.Authenticate(c.Request())
			if err != nil {
				return writeError(c, err)
			}
			c.SetRequest(c.Request().WithContext(identity.With(c.Request().Context(), id)))
			return next(c)
		}
	}
}
