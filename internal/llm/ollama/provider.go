package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/llm"
	"github.com/google/uuid"
)

const (
	defaultBaseURL = "http://localhost:11434/v1"
	defaultModel   = "qwen2.5:3b"
)

type Provider struct {
	client  *http.Client
	baseURL string
	model   string
	timeout config.Duration
}

// New создаёт клиент для локальной Ollama (OpenAI-compatible API).
// Можно передавать BaseURL и Model из config.Provider или использовать значения по умолчанию.
func New(cfg config.Provider) *Provider {
	var baseURL = cfg.BaseURL
	if strings.TrimSpace(cfg.BaseURL) == "" {
		baseURL = defaultBaseURL
	}
	var model = cfg.Model
	if strings.TrimSpace(model) == "" {
		model = defaultModel
	}

	return &Provider{
		client:  &http.Client{},
		baseURL: strings.TrimRight(baseURL, "/"),
		model:   model,
		timeout: cfg.Timeout,
	}
}

type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (p *Provider) Summarize(ctx context.Context, material llm.Material) (domain.Summary, error) {
	ctx, cancel := p.withTimeout(ctx)
	defer cancel()

	transcript := stripDemoPayload(material.Transcript)

	messages := []chatMessage{
		{
			Role: "system",
			Content: "Ты — профессиональный ассистент для анализа рабочих встреч. " +
				"Составь структурированное резюме встречи на русском языке в формате Markdown. " +
				"Выдели 3 блока: 1) Ключевые итоги, 2) Проблемы и риски (если есть), 3) Задачи и ответственные. " +
				"Пиши чётко, по делу и опирайся только на текст транскрипта.",
		},
		{
			Role:    "user",
			Content: fmt.Sprintf("Название встречи: %s\n\nТранскрипт:\n%s", material.Title, transcript),
		},
	}

	reply, err := p.complete(ctx, messages)
	if err != nil {
		return domain.Summary{}, toError(err)
	}

	return domain.Summary{
		MeetingID: material.MeetingID,
		Text:      strings.TrimSpace(reply),
		Provider:  "ollama",
		Model:     p.model,
	}, nil
}

func (p *Provider) Answer(ctx context.Context, question string, materials []llm.Material, history []llm.Message) (llm.Answer, error) {
	ctx, cancel := p.withTimeout(ctx)
	defer cancel()

	var contextBuilder strings.Builder
	sources := make([]string, 0, len(materials))

	for i, m := range materials {
		if m.MeetingID != uuid.Nil {
			sources = append(sources, m.MeetingID.String())
		}
		fmt.Fprintf(&contextBuilder, "--- Встреча %d: %s ---\n", i+1, m.Title)
		if m.Summary != "" {
			fmt.Fprintf(&contextBuilder, "Резюме:\n%s\n\n", m.Summary)
		}
		if m.Transcript != "" {
			fmt.Fprintf(&contextBuilder, "Транскрипт:\n%s\n\n", stripDemoPayload(m.Transcript))
		}
	}

	messages := make([]chatMessage, 0, len(history)+2)
	messages = append(messages, chatMessage{
		Role: "system",
		Content: "Ты — ассистент, отвечающий на вопросы по материалам рабочих встреч. " +
			"Отвечай на русском языке строго на основе приведённого ниже контекста встреч. " +
			"Если в материалах нет ответа на вопрос, честно скажи об этом и не придумывай факты.\n\n" +
			"Материалы встреч:\n" + contextBuilder.String(),
	})

	for _, h := range history {
		messages = append(messages, chatMessage{
			Role:    h.Role,
			Content: h.Content,
		})
	}

	messages = append(messages, chatMessage{
		Role:    "user",
		Content: question,
	})

	reply, err := p.complete(ctx, messages)
	if err != nil {
		return llm.Answer{}, toError(err)
	}

	return llm.Answer{
		Text:    strings.TrimSpace(reply),
		Sources: sources,
	}, nil
}

func (p *Provider) complete(ctx context.Context, messages []chatMessage) (string, error) {
	reqBody := chatRequest{
		Model:       p.model,
		Messages:    messages,
		Temperature: 0.2,
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("marshal ollama request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("build ollama request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read ollama response: %w", err)
	}

	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("ollama HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	var parsed chatResponse
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		return "", fmt.Errorf("unmarshal ollama response: %w", err)
	}
	if parsed.Error != nil {
		return "", fmt.Errorf("ollama api error: %s", parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("ollama returned empty choices")
	}

	return parsed.Choices[0].Message.Content, nil
}

func (p *Provider) Stop(ctx context.Context) error {
	p.client.CloseIdleConnections()
	return nil
}

func (p *Provider) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if p.timeout <= 0 {
		// Локальной LLM на CPU может понадобиться 30–60 секунд на генерацию саммари
		return context.WithTimeout(ctx, 60*time.Second)
	}
	return context.WithTimeout(ctx, p.timeout.Std())
}

func toError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &api.Fault{Code: "provider_timeout", Message: err.Error()}
	}
	return err
}

func stripDemoPayload(text string) string {
	if idx := strings.Index(text, "<!--DEMO_PAYLOAD:"); idx != -1 {
		return strings.TrimSpace(text[:idx])
	}
	return text
}
