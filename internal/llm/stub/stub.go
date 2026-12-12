package stub

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/llm"
	"github.com/google/uuid"
)

type Provider struct {
	timeout config.Duration
	delay   config.Duration
}

func New(cfg config.Provider) *Provider {
	return &Provider{timeout: cfg.Timeout, delay: cfg.Delay}
}

func (p *Provider) Summarize(ctx context.Context, material llm.Material) (domain.Summary, error) {
	ctx, cancel := p.withTimeout(ctx)
	defer cancel()

	if err := p.wait(ctx); err != nil {
		return domain.Summary{}, toError(err)
	}

	return domain.Summary{
		MeetingID: material.MeetingID,
		Text:      firstLines(material.Transcript, 3),
		Provider:  "stub",
		Model:     "stib",
	}, nil
}

func (p *Provider) Answer(ctx context.Context, question string, materials []llm.Material, history []llm.Message) (llm.Answer, error) {
	ctx, cancel := p.withTimeout(ctx)
	defer cancel()

	if err := p.wait(ctx); err != nil {
		return llm.Answer{}, toError(err)
	}

	titles := make([]string, 0, len(materials))
	sources := make([]string, 0, len(materials))
	for _, material := range materials {
		titles = append(titles, material.Title)
		if material.MeetingID != uuid.Nil {
			sources = append(sources, material.MeetingID.String())
		}
	}
	text := question
	if len(titles) > 0 {
		text = "\n" + "Стаб материалы: " + strings.Join(titles, ", ")
	}

	return llm.Answer{Text: text, Sources: sources}, nil
}

func (p *Provider) Stop(ctx context.Context) error {
	return nil
}

func firstLines(text string, limit int) string {
	lines := make([]string, 0, limit)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lines = append(lines, line)
		if len(lines) == limit {
			break
		}
	}
	return strings.Join(lines, "\n")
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
