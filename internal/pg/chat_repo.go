package pg

import (
	"context"
	"fmt"

	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/google/uuid"
)

type ChatRepo struct {
	client PgClient
	log    *logger.Logger
}

type Messages struct {
	Role    string
	Content string
}

func NewChatRepo(clint PgClient, log *logger.Logger) *ChatRepo {
	return &ChatRepo{client: clint, log: log}
}

const (
	saveChatMessageSQL = `
		INSERT INTO meet_memo.chat_messages (user_id, meeting_id, role, content)
		VALUES ($1, $2, $3, $4)`

	chatHistorySQL = `
		SELECT role, content
		FROM meet_memo.chat_messages
		WHERE user_id = $1 and meeting_id = $2
		ORDER BY created_at DESC
		LIMIT $3`
)

func (r *ChatRepo) Save(ctx context.Context, ownerID, meetingID uuid.UUID, role, content string) error {
	_, err := retryRead(ctx, r.log, func(ctx context.Context) (struct{}, error) {
		_, err := r.client.Exec(ctx, saveChatMessageSQL, ownerID, meetingID, role, content)
		if err != nil {
			return struct{}{}, fmt.Errorf("save chat message: %w", err)
		}
		return struct{}{}, nil
	})
	return err
}

func (r ChatRepo) History(ctx context.Context, ownerID, meetingID uuid.UUID, limit int) ([]Messages, error) {
	return retryRead(ctx, r.log, func(ctx context.Context) ([]Messages, error) {
		rows, err := r.client.Query(ctx, chatHistorySQL, ownerID, meetingID, limit)
		if err != nil {
			return nil, fmt.Errorf("chat history: %w", err)
		}
		defer rows.Close()
		messages := make([]Messages, 0, limit)
		for rows.Next() {
			var m Messages
			if err := rows.Scan(&m.Role, &m.Content); err != nil {
				return nil, fmt.Errorf("scan chat message: %w", err)
			}
			messages = append(messages, m)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate chat history: %w", err)
		}
		return messages, nil
	})
}
