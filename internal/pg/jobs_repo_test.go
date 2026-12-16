package pg

import (
	"context"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
)

func TestJobsRepo_Claim(t *testing.T) {
	ctx := context.Background()
	cfg := JobsRepoConfig{Lease: 5 * time.Minute, StartDelay: 10 * time.Second}

	t.Run("claims available job and records event", func(t *testing.T) {
		jobID := uuid.New()
		meetingID := uuid.New()
		ownerID := uuid.New()
		var eventRecorded bool

		client := &mockPgClient{
			queryFn: func(sql string, args ...any) (pgx.Rows, error) {
				assert.Equal(t, expiredJobSQL, sql)
				return &mockRows{}, nil
			},
			queryRowFn: func(sql string, args ...any) pgx.Row {
				assert.Equal(t, takeJobSQL, sql)
				assert.Equal(t, "worker-1", args[0])
				assert.Equal(t, cfg.Lease, args[1])
				assert.Equal(t, cfg.StartDelay, args[2])
				return &mockRow{values: []any{jobID, meetingID, domain.StageTranscribe, 1, 3, ownerID}}
			},
			execFn: func(sql string, args ...any) (pgconn.CommandTag, error) {
				if sql == jobEventSQL {
					eventRecorded = true
					assert.Equal(t, jobID, args[0])
					assert.Equal(t, string(domain.StatusCreated), args[1])
					assert.Equal(t, string(domain.StatusProcessing), args[2])
					assert.Equal(t, "claimed", args[3])
				}
				return pgconn.NewCommandTag("INSERT 1"), nil
			},
		}

		repo := NewJobsRepo(client, cfg)
		job, ok, err := repo.Claim(ctx, "worker-1")

		assert.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, jobID, job.ID)
		assert.Equal(t, meetingID, job.MeetingID)
		assert.Equal(t, ownerID, job.OwnerID)
		assert.Equal(t, domain.StageTranscribe, job.Stage)
		assert.True(t, eventRecorded)
		assert.True(t, client.committed)
	})

	t.Run("returns false when no jobs available", func(t *testing.T) {
		client := &mockPgClient{
			queryFn: func(sql string, args ...any) (pgx.Rows, error) {
				return &mockRows{}, nil
			},
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return &mockRow{err: pgx.ErrNoRows}
			},
		}

		repo := NewJobsRepo(client, cfg)
		job, ok, err := repo.Claim(ctx, "worker-1")

		assert.NoError(t, err)
		assert.False(t, ok)
		assert.Equal(t, domain.Job{}, job)
		assert.True(t, client.committed)
	})

	t.Run("expires stale leases before claiming", func(t *testing.T) {
		expiredFailID := uuid.New()
		expiredRequeueID := uuid.New()
		var failedExec, requeuedExec bool

		client := &mockPgClient{
			queryFn: func(sql string, args ...any) (pgx.Rows, error) {
				assert.Equal(t, expiredJobSQL, sql)
				return &mockRows{
					data: [][]any{
						{expiredFailID, domain.StageTranscribe, 3, 3},     // attempts >= maxAttempts -> fail
						{expiredRequeueID, domain.StageSummarize, 1, 3},   // attempts < maxAttempts -> requeue
					},
				}, nil
			},
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return &mockRow{err: pgx.ErrNoRows}
			},
			execFn: func(sql string, args ...any) (pgconn.CommandTag, error) {
				switch sql {
				case failExpiredSQL:
					failedExec = true
					assert.Equal(t, expiredFailID, args[0])
				case requeueExpiredSQL:
					requeuedExec = true
					assert.Equal(t, expiredRequeueID, args[0])
					assert.Equal(t, string(domain.StatusTranscribed), args[1])
				}
				return pgconn.NewCommandTag("UPDATE 1"), nil
			},
		}

		repo := NewJobsRepo(client, cfg)
		_, ok, err := repo.Claim(ctx, "worker-1")

		assert.NoError(t, err)
		assert.False(t, ok)
		assert.True(t, failedExec)
		assert.True(t, requeuedExec)
		assert.True(t, client.committed)
	})
}

func TestJobsRepo_SaveResults(t *testing.T) {
	ctx := context.Background()

	t.Run("SaveTranscribed executes upsert", func(t *testing.T) {
		fileID := uuid.New()
		meetingID := uuid.New()
		var called bool

		client := &mockPgClient{
			execFn: func(sql string, args ...any) (pgconn.CommandTag, error) {
				called = true
				assert.Equal(t, saveTranscribedSQL, sql)
				assert.Equal(t, []any{fileID, meetingID, 0, "текст", "ru", "whisper"}, args)
				return pgconn.NewCommandTag("INSERT 1"), nil
			},
		}

		repo := NewJobsRepo(client, JobsRepoConfig{})
		err := repo.SaveTranscribed(ctx, domain.Transcription{
			FileID:    fileID,
			MeetingID: meetingID,
			Position:  0,
			Text:      "текст",
			Language:  "ru",
			Provider:  "whisper",
		})

		assert.NoError(t, err)
		assert.True(t, called)
		assert.True(t, client.committed)
	})

	t.Run("SaveSummarized executes upsert", func(t *testing.T) {
		meetingID := uuid.New()
		var called bool

		client := &mockPgClient{
			execFn: func(sql string, args ...any) (pgconn.CommandTag, error) {
				called = true
				assert.Equal(t, saveSummrizedSQL, sql)
				assert.Equal(t, []any{meetingID, "саммари", "openai", "gpt-4o"}, args)
				return pgconn.NewCommandTag("INSERT 1"), nil
			},
		}

		repo := NewJobsRepo(client, JobsRepoConfig{})
		err := repo.SaveSummarized(ctx, domain.Summary{
			MeetingID: meetingID,
			Text:      "саммари",
			Provider:  "openai",
			Model:     "gpt-4o",
		})

		assert.NoError(t, err)
		assert.True(t, called)
		assert.True(t, client.committed)
	})
}

func TestJobsRepo_Advance(t *testing.T) {
	ctx := context.Background()
	jobID := uuid.New()

	t.Run("transitions transcribe -> summarize", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case lockedStageSQL:
					return &mockRow{values: []any{domain.StageTranscribe}}
				case advanceSQL:
					assert.Equal(t, domain.StageSummarize, args[2])
					assert.Equal(t, string(domain.StatusTranscribed), args[3])
					assert.Nil(t, args[4]) // completedAt is nil
					return &mockRow{values: []any{string(domain.StatusTranscribed)}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
		}

		repo := NewJobsRepo(client, JobsRepoConfig{})
		err := repo.Advance(ctx, jobID, "worker-1")

		assert.NoError(t, err)
		assert.True(t, client.committed)
	})

	t.Run("transitions close -> completed with completedAt timestamp", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case lockedStageSQL:
					return &mockRow{values: []any{domain.StageClose}}
				case advanceSQL:
					assert.Equal(t, domain.StageClose, args[2])
					assert.Equal(t, string(domain.StatusCompleted), args[3])
					assert.NotNil(t, args[4]) // completedAt != nil
					return &mockRow{values: []any{string(domain.StatusCompleted)}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
		}

		repo := NewJobsRepo(client, JobsRepoConfig{})
		err := repo.Advance(ctx, jobID, "worker-1")

		assert.NoError(t, err)
		assert.True(t, client.committed)
	})

	t.Run("returns ErrLeaseLost when job is not locked by worker", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return &mockRow{err: pgx.ErrNoRows}
			},
		}

		repo := NewJobsRepo(client, JobsRepoConfig{})
		err := repo.Advance(ctx, jobID, "worker-1")

		assert.ErrorIs(t, err, domain.ErrLeaseLost)
		assert.True(t, client.rolledBack)
	})
}

func TestJobsRepo_FailAndRelease(t *testing.T) {
	ctx := context.Background()
	jobID := uuid.New()

	t.Run("Fail marks job failed with error code and text", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				assert.Equal(t, failSQL, sql)
				assert.Equal(t, []any{jobID, "worker-1", "provider_failed", "timeout"}, args)
				return &mockRow{values: []any{string(domain.StatusFailed)}}
			},
		}

		repo := NewJobsRepo(client, JobsRepoConfig{})
		err := repo.Fail(ctx, jobID, "worker-1", "provider_failed", "timeout")

		assert.NoError(t, err)
		assert.True(t, client.committed)
	})

	t.Run("Fail returns ErrLeaseLost on ErrNoRows", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return &mockRow{err: pgx.ErrNoRows}
			},
		}

		repo := NewJobsRepo(client, JobsRepoConfig{})
		err := repo.Fail(ctx, jobID, "worker-1", "err", "msg")

		assert.ErrorIs(t, err, domain.ErrLeaseLost)
	})

	t.Run("Release returns job to waiting status for current stage", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case lockedStageSQL:
					return &mockRow{values: []any{domain.StageSummarize}}
				case releaseSQL:
					assert.Equal(t, string(domain.StatusTranscribed), args[2])
					return &mockRow{values: []any{string(domain.StatusTranscribed)}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
		}

		repo := NewJobsRepo(client, JobsRepoConfig{})
		err := repo.Release(ctx, jobID, "worker-1")

		assert.NoError(t, err)
		assert.True(t, client.committed)
	})
}