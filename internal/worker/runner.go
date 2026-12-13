package worker

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
)

const (
	defaultStorageFailCode = "storage_failed"
	releaseTimeout         = 5 * time.Second
)

type Runner struct {
	JobsSource   JobSource
	Processor    *Processor
	WorkerID     string
	Concurrency  int
	PollInterval time.Duration
	Log          *logger.Logger
	loops        sync.WaitGroup
}

func (r *Runner) Run(ctx context.Context) {
	workers := r.Concurrency
	if workers < 1 {
		workers = 1
	}
	for i := 0; i < workers; i++ {
		r.loops.Add(1)
		go func(id string) {
			defer r.loops.Done()
			r.loop(ctx, id)
		}(fmt.Sprintf("%s-%d", r.workerID(), i))
	}
	r.loops.Wait()
}

func (r *Runner) Shutdown(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		r.loops.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runner) workerID() string {
	if r.WorkerID == "" {
		return "worker"
	}
	return r.WorkerID
}

func (r *Runner) loop(ctx context.Context, workerID string) {
	for {
		if ctx.Err() != nil {
			return
		}
		job, ok, err := r.JobsSource.Claim(ctx, workerID)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			r.Log.Error("claim failed", "worker", workerID, "err", err)
			if !sleep(ctx, r.PollInterval) {
				return
			}
			continue
		}
		if !ok {
			if !sleep(ctx, r.PollInterval) {
				return
			}
			continue
		}
		r.Log.Info("job claimed", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "stage", job.Stage, "attempts", job.Attempts)
		r.handle(ctx, workerID, job)
	}
}

func (r *Runner) handle(ctx context.Context, workerID string, job domain.Job) {
	r.Log.Info("stage started", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "stage", job.Stage)
	err := r.Processor.Process(ctx, workerID, job)
	switch {
	case err == nil:
		r.Log.Info("stage finished", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "stage", job.Stage)
		r.Log.Info("status changed", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "stage", job.Stage, "to", "advanced")
	case errors.Is(err, domain.ErrLeaseLost):
		r.Log.Warn("lease lost", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "stage", job.Stage)
	case ctx.Err() != nil:
		r.release(ctx, workerID, job)
	default:
		code := failCode(err)
		text := failText(err)
		r.Log.Info("stage failed", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "stage", job.Stage, "attempts", job.Attempts, "code", code, "err", err)
		if failErr := r.JobsSource.Fail(ctx, job.ID, workerID, code, text); failErr != nil {
			r.Log.Error("fail job", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "stage", job.Stage, "err", failErr)
		} else {
			r.Log.Error("status changed", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "stage", job.Stage, "to", "failed", "code", code)
		}
	}
}

func (r *Runner) release(ctx context.Context, workerID string, job domain.Job) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
	defer cancel()
	if err := r.JobsSource.Release(releaseCtx, job.ID, workerID); err != nil {
		r.Log.Error("release job", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "stage", job.Stage, "err", err)
	}
}

func failCode(err error) string {
	var fault *api.Fault
	if errors.As(err, &fault) && fault.Code != "" {
		return fault.Code
	}
	return defaultStorageFailCode
}

func failText(err error) string {
	var fault *api.Fault
	if errors.As(err, &fault) && fault.Message != "" {
		return fault.Message
	}
	return "internal error"
}

func sleep(ctx context.Context, d time.Duration) bool {
	if d == 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
