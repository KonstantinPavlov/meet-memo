package demo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/llm"
	"github.com/google/uuid"
)

const (
	payloadPrefix = "<!--DEMO_PAYLOAD:"
	payloadSuffix = "-->"
)

type Payload struct {
	Summary string            `json:"summary"`
	QA      map[string]string `json:"qa"`
}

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

	_, payload := extractPayload(material.Transcript)

	summaryText := payload.Summary
	if summaryText == "" {
		summaryText = "### Краткое резюме встречи\n* Встреча успешно обработана демо-провайдером."
	}

	return domain.Summary{
		MeetingID: material.MeetingID,
		Text:      summaryText,
		Provider:  "demo",
		Model:     "gpt-4o-demo",
	}, nil
}

func (p *Provider) Answer(ctx context.Context, question string, materials []llm.Material, history []llm.Message) (llm.Answer, error) {
	ctx, cancel := p.withTimeout(ctx)
	defer cancel()

	if err := p.wait(ctx); err != nil {
		return llm.Answer{}, toError(err)
	}

	qLower := strings.ToLower(strings.TrimSpace(question))
	sources := make([]string, 0, len(materials))
	var matchedAnswer string

	for _, m := range materials {
		if m.MeetingID != uuid.Nil {
			sources = append(sources, m.MeetingID.String())
		}
		if matchedAnswer != "" {
			continue
		}
		_, payload := extractPayload(m.Transcript)
		for keyword, ans := range payload.QA {
			if strings.Contains(qLower, keyword) {
				matchedAnswer = ans
				break
			}
		}
	}

	if matchedAnswer != "" {
		return llm.Answer{
			Text:    matchedAnswer,
			Sources: sources,
		}, nil
	}

	return llm.Answer{
		Text:    "На основе материалов встречи: участники согласовали текущие задачи и зафиксировали следующие шаги.",
		Sources: sources,
	}, nil
}

func extractPayload(transcript string) (string, Payload) {
	startIdx := strings.Index(transcript, payloadPrefix)
	if startIdx == -1 {
		return transcript, Payload{}
	}

	rest := transcript[startIdx+len(payloadPrefix):]
	endIdx := strings.Index(rest, payloadSuffix)
	if endIdx == -1 {
		return transcript, Payload{}
	}

	b64 := rest[:endIdx]
	cleanText := strings.TrimSpace(transcript[:startIdx])

	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return cleanText, Payload{}
	}

	var payload Payload
	if err := json.Unmarshal(decoded, &payload); err != nil {
		return cleanText, Payload{}
	}

	return cleanText, payload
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