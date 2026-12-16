package stub

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/speech"
)

type Provider struct {
	timeout config.Duration
	delay   config.Duration
}

func New(cfg config.Provider) *Provider {
	return &Provider{timeout: cfg.Timeout, delay: cfg.Delay}
}

func (p *Provider) Trascribe(ctx context.Context, file speech.File) (speech.Transcript, error) {
	ctx, cancel := p.withTimeout(ctx)
	defer cancel()
	if err := p.wait(ctx); err != nil {
		return speech.Transcript{}, toError(err)
	}
	return speech.Transcript{
		Text:     fmt.Sprintf("Стаб транскрипт для файла %s фрагмент из позиции %d", file.Name, file.Position),
		Provider: "stub",
	}, nil
}

func (p *Provider) Stop(ctx context.Context) error {
	return nil
}

func (p *Provider) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if p.timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, p.timeout.Std())
}

func (p *Provider) wait(ctx context.Context) error {
	if p.delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(p.delay.Std())
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func toError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &api.Fault{Code: "provider_timeout", Message: err.Error()}
	}
	return err
}
