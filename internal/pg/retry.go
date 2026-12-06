package pg

import (
	"context"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/logger"
)

func retryRead[T any](ctx context.Context, l *logger.Logger, op func(context.Context) (T, error)) (T, error) {
	var out T
	err := executeWithRetry(ctx, l, func(context.Context) error {
		value, err := op(ctx)
		if err != nil {
			return err
		}
		out = value
		return nil
	})
	return out, err
}

func executeWithRetry(ctx context.Context, logger *logger.Logger, operation func(context.Context) error) error {
	retryDelay := 1 * time.Second
	maxAttempts := 4

	classifier := NewPostgresErrorClassifier()

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}

		err := operation(ctx)
		if err == nil {
			return nil
		}
		classification := classifier.Classify(err)

		if attempt == maxAttempts || classification == NonRetriable {
			return err
		}

		currentDelay := retryDelay
		logger.Warn("database transport error occurred, retrying...",
			"attempt", attempt,
			"wait_time", currentDelay,
			"err", err,
		)

		select {
		case <-time.After(currentDelay):
			retryDelay += 2 * time.Second
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
