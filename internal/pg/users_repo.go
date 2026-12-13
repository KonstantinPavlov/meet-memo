package pg

import (
	"context"
	"fmt"

	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
)

type UsersRepo struct {
	client PgClient
	log    *logger.Logger
}

func NewUsersRepo(client PgClient, l *logger.Logger) *UsersRepo {
	return &UsersRepo{client: client, log: l}
}

const ensureSQL = `
	INSERT INTO meet_memo.users (source, external_id)
	VALUES ($1, $2)
	ON CONFLICT (source, external_id) DO UPDATE SET source = EXCLUDED.source
	RETURNING id, source, external_id, display_name, created_at`

func (r *UsersRepo) Ensure(ctx context.Context, id identity.Identity) (domain.User, error) {
	user, err := retryRead(ctx, r.log, func(ctx context.Context) (domain.User, error) {
		var user domain.User
		var displayName *string
		err := r.client.QueryRow(ctx, ensureSQL, id.Source, id.ExternalID).
			Scan(&user.ID, &user.Source, &user.ExternalID, &displayName, &user.CreatedAt)
		if err != nil {
			return domain.User{}, fmt.Errorf("ensure user: %w", err)
		}
		if displayName != nil {
			user.DisplayName = *displayName
		}
		return user, nil
	})
	if err != nil {
		return domain.User{}, err
	}
	r.log.Info("user ensured", "user_id", user.ID, "source", user.Source, "external_id", user.ExternalID)
	return user, nil
}
