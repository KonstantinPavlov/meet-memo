package pg

import (
	"context"
	"errors"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChatRepo_Save(t *testing.T) {
	ctx := context.Background()
	ownerID := uuid.New()
	meetingID := uuid.New()
	log := logger.New()

	t.Run("saves chat message", func(t *testing.T) {
		var called bool
		client := &mockPgClient{
			execFn: func(sql string, args ...any) (pgconn.CommandTag, error) {
				called = true
				assert.Equal(t, saveChatMessageSQL, sql)
				assert.Equal(t, []any{ownerID, meetingID, "user", "Что решили по срокам?"}, args)
				return pgconn.NewCommandTag("INSERT 1"), nil
			},
		}

		repo := NewChatRepo(client, log)
		err := repo.Save(ctx, ownerID, meetingID, "user", "Что решили по срокам?")

		assert.NoError(t, err)
		assert.True(t, called)
	})

	t.Run("returns wrapped error on exec failure", func(t *testing.T) {
		dbErr := errors.New("connection refused")
		client := &mockPgClient{
			execFn: func(sql string, args ...any) (pgconn.CommandTag, error) {
				return pgconn.CommandTag{}, dbErr
			},
		}

		repo := NewChatRepo(client, log)
		err := repo.Save(ctx, ownerID, meetingID, "assistant", "Решили запустить в пятницу.")

		require.Error(t, err)
		assert.ErrorIs(t, err, dbErr)
		assert.ErrorContains(t, err, "save chat message")
	})
}

func TestChatRepo_History(t *testing.T) {
	ctx := context.Background()
	ownerID := uuid.New()
	meetingID := uuid.New()
	log := logger.New()

	t.Run("returns chat history messages", func(t *testing.T) {
		client := &mockPgClient{
			queryFn: func(sql string, args ...any) (pgx.Rows, error) {
				assert.Equal(t, chatHistorySQL, sql)
				assert.Equal(t, []any{ownerID, meetingID, 10}, args)
				return &mockRows{
					data: [][]any{
						{"assistant", "Итоги встречи подведены."},
						{"user", "Сделай краткое саммари"},
					},
				}, nil
			},
		}

		repo := NewChatRepo(client, log)
		msgs, err := repo.History(ctx, ownerID, meetingID, 10)

		require.NoError(t, err)
		assert.Equal(t, []Messages{
			{Role: "assistant", Content: "Итоги встречи подведены."},
			{Role: "user", Content: "Сделай краткое саммари"},
		}, msgs)
	})

	t.Run("returns empty slice when no messages found", func(t *testing.T) {
		client := &mockPgClient{
			queryFn: func(sql string, args ...any) (pgx.Rows, error) {
				return &mockRows{}, nil
			},
		}

		repo := NewChatRepo(client, log)
		msgs, err := repo.History(ctx, ownerID, meetingID, 5)

		require.NoError(t, err)
		assert.Empty(t, msgs)
		assert.NotNil(t, msgs)
	})

	t.Run("returns error when query fails", func(t *testing.T) {
		dbErr := errors.New("query timeout")
		client := &mockPgClient{
			queryFn: func(sql string, args ...any) (pgx.Rows, error) {
				return nil, dbErr
			},
		}

		repo := NewChatRepo(client, log)
		msgs, err := repo.History(ctx, ownerID, meetingID, 10)

		require.Error(t, err)
		assert.Nil(t, msgs)
		assert.ErrorIs(t, err, dbErr)
		assert.ErrorContains(t, err, "chat history")
	})
}
