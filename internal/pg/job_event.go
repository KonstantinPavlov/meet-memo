package pg

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	jobEventSQL = `
		INSERT INTO meet_memo.job_events (job_id, from_Status, to_status, reason)
		VALUES ($1, NULLIF($2, ''), $3, $4)`
)

func InsertJobEvent(ctx context.Context, tx pgx.Tx, jobID uuid.UUID, from, to, reason string) error {
	if _, err := tx.Exec(ctx, jobEventSQL, jobID, from, to, reason); err != nil {
		return fmt.Errorf("insert job event: %w", err)
	}
	return nil
}
