package worker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunner_HandleOutcomes(t *testing.T) {
	jobID := uuid.New()
	job := domain.Job{
		ID:        jobID,
		MeetingID: uuid.New(),
		OwnerID:   uuid.New(),
		Stage:     domain.StageClose,
	}

	t.Run("calls Fail with fault code and message on processing fault", func(t *testing.T) {
		jobs := &mockJobSource{}
		runner := &Runner{
			JobsSource: jobs,
			Log:        logger.New(),
			Processor: &Processor{
				Log: logger.New(),
				MeetingSource: &mockMeetingSource{
					transcriptFn: func(_ context.Context, _, _ uuid.UUID) (api.TextResponse, error) {
						return api.TextResponse{}, api.NotFound()
					},
				},
			},
		}

		runner.handle(context.Background(), "w-0", job)

		require.Len(t, jobs.failed, 1)
		assert.Equal(t, jobID, jobs.failed[0].jobID)
		assert.Equal(t, codeNoTranscript, jobs.failed[0].code)
		assert.Equal(t, "meeting result is missing", jobs.failed[0].text)
		assert.Empty(t, jobs.released)
	})

	t.Run("calls Fail with default storage_failed on generic error", func(t *testing.T) {
		jobs := &mockJobSource{}
		runner := &Runner{
			JobsSource: jobs,
			Log:        logger.New(),
			Processor: &Processor{
				Log: logger.New(),
				MeetingSource: &mockMeetingSource{
					transcriptFn: func(_ context.Context, _, _ uuid.UUID) (api.TextResponse, error) {
						return api.TextResponse{}, errors.New("raw db connection dropped")
					},
				},
			},
		}

		runner.handle(context.Background(), "w-0", job)

		require.Len(t, jobs.failed, 1)
		assert.Equal(t, defaultStorageFailCode, jobs.failed[0].code)
		assert.Equal(t, "internal error", jobs.failed[0].text)
	})

	t.Run("does neither Fail nor Release when ErrLeaseLost", func(t *testing.T) {
		jobs := &mockJobSource{
			advanceEr: domain.ErrLeaseLost,
		}
		runner := &Runner{
			JobsSource: jobs,
			Log:        logger.New(),
			Processor: &Processor{
				Log:           logger.New(),
				JobSource:     jobs,
				MeetingSource: &mockMeetingSource{},
			},
		}

		runner.handle(context.Background(), "w-0", job)

		assert.Empty(t, jobs.failed)
		assert.Empty(t, jobs.released)
	})

	t.Run("calls Release instead of Fail when context is cancelled during processing", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		jobs := &mockJobSource{}

		runner := &Runner{
			JobsSource: jobs,
			Log:        logger.New(),
			Processor: &Processor{
				Log:       logger.New(),
				JobSource: jobs,
				MeetingSource: &mockMeetingSource{
					transcriptFn: func(_ context.Context, _, _ uuid.UUID) (api.TextResponse, error) {
						cancel() // имитируем shutdown во время работы
						return api.TextResponse{}, context.Canceled
					},
				},
			},
		}

		runner.handle(ctx, "w-0", job)

		assert.Empty(t, jobs.failed)
		assert.Equal(t, []uuid.UUID{jobID}, jobs.released)
	})
}

func TestRunner_RunAndShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	jobID := uuid.New()
	var claimed atomic.Int32

	jobs := &mockJobSource{
		claimFn: func(_ context.Context, _ string) (domain.Job, bool, error) {
			if claimed.Add(1) == 1 {
				return domain.Job{
					ID:        jobID,
					MeetingID: uuid.New(),
					OwnerID:   uuid.New(),
					Stage:     domain.StageClose,
				}, true, nil
			}
			return domain.Job{}, false, nil
		},
	}

	runner := &Runner{
		JobsSource:   jobs,
		WorkerID:     "test-worker",
		Concurrency:  2,
		PollInterval: 10 * time.Millisecond,
		Log:          logger.New(),
		Processor: &Processor{
			Log:           logger.New(),
			JobSource:     jobs,
			MeetingSource: &mockMeetingSource{},
		},
	}

	done := make(chan struct{})
	go func() {
		runner.Run(ctx)
		close(done)
	}()

	// Ждем, пока задача выполнится
	require.Eventually(t, func() bool {
		jobs.mu.Lock()
		defer jobs.mu.Unlock()
		return len(jobs.advanced) == 1 && jobs.advanced[0] == jobID
	}, time.Second, 10*time.Millisecond)

	// Останавливаем воркеры и проверяем Shutdown
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), time.Second)
	defer shutdownCancel()

	require.NoError(t, runner.Shutdown(shutdownCtx))
	<-done
}