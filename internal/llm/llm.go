package llm

import (
	"context"

	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/google/uuid"
)

type Material struct {
	MeetingID  uuid.UUID
	Title      string
	Transcript string
	Summary    string
}

type Message struct {
	Role    string
	Content string
}

type Answer struct {
	Text    string
	Sources []string
}

type LLM interface {
	Summarize(ctx context.Context, material Material) (domain.Summary, error)
	Answer(ctx context.Context, question string, materials []Material, history []Message) (Answer, error)
	Stop(ctx context.Context) error
}
