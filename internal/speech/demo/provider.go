package demo

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/speech"
)

const (
	sectionTranscript = "=== TRANSCRIPT ==="
	sectionSummary    = "=== SUMMARY ==="
	sectionQA         = "=== QA ==="
	sectionFail       = "=== FAIL ==="
	payloadPrefix     = "\n\n<!--DEMO_PAYLOAD:"
	payloadSuffix     = "-->"
)

type Payload struct {
	Summary string            `json:"summary"`
	QA      map[string]string `json:"qa"`
}

type Provider struct {
	timeout config.Duration
	delay   config.Duration

	mu       sync.Mutex
	attempts map[string]int
}

func New(cfg config.Provider) *Provider {
	return &Provider{
		timeout:  cfg.Timeout,
		delay:    cfg.Delay,
		attempts: make(map[string]int),
	}
}

func (p *Provider) Trascribe(ctx context.Context, file speech.File) (speech.Transcript, error) {
	ctx, cancel := p.withTimeout(ctx)
	defer cancel()

	if err := p.wait(ctx); err != nil {
		return speech.Transcript{}, toError(err)
	}

	if file.Body == nil {
		return speech.Transcript{}, errors.New("demo speech: empty file body")
	}

	rawBytes, err := io.ReadAll(file.Body)
	if err != nil {
		return speech.Transcript{}, fmt.Errorf("demo speech: read body: %w", err)
	}

	transcript, payload, failTimes := parseDemoFile(string(rawBytes))

	if failTimes > 0 {
		attempt := p.nextAttempt(file.Name)
		if attempt <= failTimes {
			return speech.Transcript{}, &api.Fault{
				Code:    "provider_timeout",
				Message: fmt.Sprintf("demo simulated failure (attempt %d of %d)", attempt, failTimes),
			}
		}
	}

	if payload.Summary != "" || len(payload.QA) > 0 {
		if encoded, err := json.Marshal(payload); err == nil {
			b64 := base64.StdEncoding.EncodeToString(encoded)
			transcript = transcript + payloadPrefix + b64 + payloadSuffix
		}
	}

	return speech.Transcript{
		Text:     transcript,
		Langugae: "ru",
		Provider: "demo",
	}, nil
}

func (p *Provider) nextAttempt(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.attempts[key]++
	return p.attempts[key]
}

func parseDemoFile(content string) (string, Payload, int) {
	content = strings.ReplaceAll(content, "\r\n", "\n")

	failTimes := 0
	if strings.Contains(content, sectionFail) {
		parts := strings.SplitN(content, sectionFail, 2)
		content = parts[0]
		rawFail := strings.TrimSpace(parts[1])
		// Берём первую строку после === FAIL === (число падений, по умолчанию 1)
		firstLine := strings.TrimSpace(strings.SplitN(rawFail, "\n", 2)[0])
		if n, err := strconv.Atoi(firstLine); err == nil && n > 0 {
			failTimes = n
		} else {
			failTimes = 1
		}
	}

	if !strings.Contains(content, sectionTranscript) {
		return strings.TrimSpace(content), Payload{}, failTimes
	}

	var transcript, summaryBlock, qaBlock string

	afterTranscript := strings.SplitN(content, sectionTranscript, 2)[1]
	if strings.Contains(afterTranscript, sectionSummary) {
		parts := strings.SplitN(afterTranscript, sectionSummary, 2)
		transcript = strings.TrimSpace(parts[0])
		rest := parts[1]

		if strings.Contains(rest, sectionQA) {
			qaParts := strings.SplitN(rest, sectionQA, 2)
			summaryBlock = strings.TrimSpace(qaParts[0])
			qaBlock = strings.TrimSpace(qaParts[1])
		} else {
			summaryBlock = strings.TrimSpace(rest)
		}
	} else {
		transcript = strings.TrimSpace(afterTranscript)
	}

	qaMap := make(map[string]string)
	for _, line := range strings.Split(qaBlock, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, "|") {
			continue
		}
		kv := strings.SplitN(line, "|", 2)
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val := strings.TrimSpace(kv[1])
		if key != "" && val != "" {
			qaMap[key] = val
		}
	}

	return transcript, Payload{
		Summary: summaryBlock,
		QA:      qaMap,
	}, failTimes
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
