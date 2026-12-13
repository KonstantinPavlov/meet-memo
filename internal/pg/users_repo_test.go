package pg

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
)

func TestUsersRepo_Ensure(t *testing.T) {
	ctx := context.Background()
	userID := uuid.New()
	now := time.Now().UTC()
	id := identity.Identity{Source: "telegram", ExternalID: "42"}

	t.Run("returns user with display name", func(t *testing.T) {
		name := "Иван Иванов"
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				assert.Equal(t, ensureSQL, sql)
				assert.Equal(t, []any{"telegram", "42"}, args)
				return &mockRow{values: []any{userID, "telegram", "42", &name, now}}
			},
		}

		repo := NewUsersRepo(client, logger.New())
		u, err := repo.Ensure(ctx, id)

		assert.NoError(t, err)
		assert.Equal(t, userID, u.ID)
		assert.Equal(t, "telegram", u.Source)
		assert.Equal(t, "42", u.ExternalID)
		assert.Equal(t, "Иван Иванов", u.DisplayName)
		assert.Equal(t, now, u.CreatedAt)
	})

	t.Run("handles nil display name", func(t *testing.T) {
		var nilName *string
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return &mockRow{values: []any{userID, "telegram", "42", nilName, now}}
			},
		}

		repo := NewUsersRepo(client, logger.New())
		u, err := repo.Ensure(ctx, id)

		assert.NoError(t, err)
		assert.Empty(t, u.DisplayName)
	})

	t.Run("wraps db error", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return &mockRow{err: errors.New("connection refused")}
			},
		}

		repo := NewUsersRepo(client, logger.New())
		_, err := repo.Ensure(ctx, id)

		assert.Error(t, err)
		assert.ErrorContains(t, err, "ensure user")
	})
}
