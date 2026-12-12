package pg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type JobsRepoConfig struct {
	Lease      time.Duration
	StartDelay time.Duration
}

type JobsRepo struct {
	client PgClient
	cfg    JobsRepoConfig
}

func NewJobsRepo(client PgClient, cfg JobsRepoConfig) *JobsRepo {
	return &JobsRepo{
		client: client,
		cfg:    cfg,
	}
}

const (
	takeJobSQL = `
		UPDATE meet_memo.processing_jobs
		SET status = 'processing',
			locked_by = $1,
			locked_until = now() + $2::interval,
			attempts = attempts + 1,
			status_changed_at = now(),
			updated_at = now()
		WHERE id = (
			SELECT id
			FROM meet_memo.processing_jobs
			WHERE status IN ('created','transcribed','summarized')
				AND attempts < max_attempts
				AND (status <> 'created' OR status_changed_at <= now() - $3::interval)
			ORDER BY created_at
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		) 
		RETURNING id, meeting_id, stage, attempts, max_attempts, 
			(SELECT owner_id FROM meet_memo.meetings WHERE id = meeting_id)`

	expiredJobSQL = `
		SELECT id, stage, attempts, max_attempts
		FROM meet_memo.processing_jobs 
		WHERE status = 'processing' AND locked_until < now()
		FOR UPDATE SKIP LOCKED`

	failExpiredSQL = `
		UPDATE meet_memo.processing_jobs
		SET status = 'failed',
			last_error_code = 'lease_expired',
			last_error_test = 'lease_expired',
			completed_at = now(),
			locked_by = NULL,
			locked_until = NULL,
			status_changed_at = now(),
			updated_at = now()
		WHERE id = $1 AND status = 'processing' AND locked_until < now()`

	requeueExpiredSQL = `
		UPDATE meet_memo.processing_jobs
		SET status = $2,			
			locked_by = NULL,
			locked_until = NULL,
			status_changed_at = now(),
			updated_at = now()
		WHERE id = $1 AND status = 'processing' AND locked_until < now()`

	lockedStageSQL = `
		SELECT stage 
		FROM meet_memo.processing_jobs
		WHERE id = $1 AND locked_by = $2 AND status = 'processing'`

	advanceSQL = `
		UPDATE meet_memo.processing_jobs
		SET stage = $3,
			status = $4,
			attempts = 0,
			completed_at = $5,
			locked_by = NULL,
			locked_until = NULL,
			status_changed_at = now(),
			updated_at = now()
		WHERE id = $1 AND locked_by = $2 AND status = 'processing'
		RETURNING status`

	failSQL = `
		UPDATE meet_memo.processing_jobs
		SET status = 'failed',
			last_error_code = $3,
			last_error_text = $4,
			locked_by = NULL,
			locked_until = NULL,
			status_changed_at = now(),
			updated_at = now()
		WHERE id = $1 AND locked_by = $2 AND status = 'processing'
		RETURNING status`

	releaseSQL = `
		UPDATE meet_memo.processing_jobs
		SET status = $3,
			attempts = greatest(attempts - 1, 0),
			locked_by = NULL,
			locked_until = NULL,
			status_changed_at = now(),
			updated_at = now()
		WHERE id = $1 AND locked_by = $2 AND status = 'processing'
		RETURNING status`

	saveTranscribedSQL = `
		INSERT INTO meet_memo.transcriptions (file_id, meeting_id, position, text, language, provider)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6)
		ON CONFLICT (file_id) DO UPDATE 
		SET position = EXCLUDED.position,
			text = EXCLUDED.text,
			language = EXCLUDED.language,
			provider = EXCLUDED.provider`

	saveSummrizedSQL = `
		INSERT INTO meet_memo.summaries (meeting_id, text, provider, model)
		VALUES ($1, $2, $3, NULLIF($4, ''))
		ON CONFLICT (meeting_id) DO UPDATE
		SET text = EXCLUDED.text, 
			provider = EXCLUDED.provider,
			model = EXCLUDED.model`
)

func (r *JobsRepo) Claim(ctx context.Context, workerID string) (domain.Job, bool, error) {
	var (
		job domain.Job
		ok  bool
	)
	err := r.client.WithTx(ctx, func(tx pgx.Tx) error {
		job, ok = domain.Job{}, false
		if err := r.expireLeases(ctx, tx); err != nil {
			return err
		}

		err := tx.QueryRow(ctx, takeJobSQL, workerID, r.cfg.Lease, r.cfg.StartDelay).
			Scan(&job.ID, &job.MeetingID, &job.Stage, &job.Attempts, &job.MaxAttempts, &job.OwnerID)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return nil
		case err != nil:
			return fmt.Errorf("claim job: %w", err)
		}
		ok = true
		return InsertJobEvent(ctx, tx, job.ID, waitingStatus(job.Stage), string(domain.StatusProcessing), "claimed")
	})
	if err != nil {
		return domain.Job{}, false, err
	}
	return job, ok, nil
}

func (r *JobsRepo) SaveTranscribed(ctx context.Context, t domain.Transcription) error {
	return r.client.WithTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, saveTranscribedSQL,
			t.FileID, t.MeetingID, t.Position, t.Text, t.Language, t.Provider); err != nil {
			return fmt.Errorf("save transcription: %w", err)
		}
		return nil
	})
}

func (r *JobsRepo) SaveSummarized(ctx context.Context, s domain.Summary) error {
	return r.client.WithTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, saveSummrizedSQL,
			s.MeetingID, s.Text, s.Provider, s.Model); err != nil {
			return fmt.Errorf("save summary: %w", err)
		}
		return nil
	})
}

func (r *JobsRepo) Advance(ctx context.Context, jobID uuid.UUID, workerID string) error {
	return r.client.WithTx(ctx, func(tx pgx.Tx) error {
		stage, err := lockedStage(ctx, tx, jobID, workerID)
		if err != nil {
			return err
		}
		nextStage, nextStatus := nextStep(stage)
		var completedAt *time.Time
		if nextStatus == string(domain.StatusCompleted) {
			now := time.Now()
			completedAt = &now
		}
		return r.applyStatus(ctx, tx, jobID, advanceSQL, "", workerID, nextStage, nextStatus, completedAt)
	})
}

func (r *JobsRepo) Fail(ctx context.Context, jobID uuid.UUID, workerID, code, text string) error {
	return r.client.WithTx(ctx, func(tx pgx.Tx) error {
		return r.applyStatus(ctx, tx, jobID, failSQL, "failed", workerID, code, text)
	})
}

func (r *JobsRepo) Release(ctx context.Context, jobID uuid.UUID, workerID string) error {
	return r.client.WithTx(ctx, func(tx pgx.Tx) error {
		stage, err := lockedStage(ctx, tx, jobID, workerID)
		if err != nil {
			return err
		}
		return r.applyStatus(ctx, tx, jobID, releaseSQL, "released", workerID, waitingStatus(stage))
	})
}

type expired struct {
	id           uuid.UUID
	stage        string
	attempts     int
	maxAtttempts int
}

func (r *JobsRepo) expireLeases(ctx context.Context, tx pgx.Tx) error {
	rows, err := tx.Query(ctx, expiredJobSQL)
	if err != nil {
		return fmt.Errorf("select expired jobs: %w", err)
	}
	var jobs []expired
	for rows.Next() {
		var e expired
		if err := rows.Scan(&e.id, &e.stage, &e.attempts, &e.maxAtttempts); err != nil {
			rows.Close()
			return fmt.Errorf("scan expired jobs: %w", err)
		}
		jobs = append(jobs, e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fmt.Errorf("iterate expired jobs: %w", err)
	}

	for _, e := range jobs {
		if e.attempts >= e.maxAtttempts {
			if _, err := tx.Exec(ctx, failExpiredSQL, e.id); err != nil {
				return fmt.Errorf("fail expired job: %w", err)
			}
			if err := InsertJobEvent(ctx, tx, e.id,
				string(domain.StatusProcessing), string(domain.StatusFailed), "lease_expired"); err != nil {
				return err
			}
			continue
		}
		status := waitingStatus(e.stage)
		if _, err := tx.Exec(ctx, requeueExpiredSQL, e.id, status); err != nil {
			return fmt.Errorf("requeue expired job: %w", err)
		}
		if err := InsertJobEvent(ctx, tx, e.id,
			string(domain.StatusProcessing), status, "lease_expired"); err != nil {
			return err
		}
	}
	return nil
}

func (r *JobsRepo) applyStatus(
	ctx context.Context,
	tx pgx.Tx,
	jobID uuid.UUID,
	query string,
	reason string,
	args ...any) error {
	var status string
	err := tx.QueryRow(ctx, query, append([]any{jobID}, args...)...).Scan(&status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return domain.ErrLeaseLost
	case err != nil:
		return fmt.Errorf("update job status: %w", err)
	}
	if reason == "" {
		reason = status
	}
	return InsertJobEvent(ctx, tx, jobID, string(domain.StatusProcessing), status, reason)
}

func waitingStatus(stage string) string {
	switch stage {
	case domain.StageTranscribe:
		return string(domain.StatusCreated)
	case domain.StageSummarize:
		return string(domain.StatusTranscribed)
	case domain.StageClose:
		return string(domain.StatusSummarized)
	default:
		return ""
	}
}

func nextStep(stage string) (nestStage, nextStatus string) {
	switch stage {
	case domain.StageTranscribe:
		return domain.StageSummarize, string(domain.StatusTranscribed)
	case domain.StageSummarize:
		return domain.StageClose, string(domain.StatusSummarized)
	default:
		return stage, string(domain.StatusCompleted)
	}
}

func lockedStage(ctx context.Context, tx pgx.Tx, jobID uuid.UUID, workerID string) (string, error) {
	var stage string
	err := tx.QueryRow(ctx, lockedStageSQL, jobID, workerID).Scan(&stage)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return "", domain.ErrLeaseLost
	case err != nil:
		return "", fmt.Errorf("read job stage: %w", err)
	}
	return stage, nil
}
