package stub

import (
	"context"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/llm"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func TestLLMStubProvider_Summarize(t *testing.T) {
	t.Run("extracts first 3 non-empty trimmed lines", func(t *testing.T) {
		p := New(config.Provider{})
		defer func() { _ = p.Stop(context.Background()) }()

		meetingID := uuid.New()
		transcript := "\n  Первая строка  \n\n\tВторая строка\nТретья строка\nЧетвертая строка"

		sum, err := p.Summarize(context.Background(), llm.Material{
			MeetingID:  meetingID,
			Transcript: transcript,
		})

		assert.NoError(t, err)
		assert.Equal(t, meetingID, sum.MeetingID)
		assert.Equal(t, "stub", sum.Provider)
		assert.Equal(t, "stib", sum.Model) // соответствует значению в коде провайдера
		assert.Equal(t, "Первая строка\nВторая строка\nТретья строка", sum.Text)
	})

	t.Run("returns provider_timeout fault on timeout", func(t *testing.T) {
		p := New(config.Provider{
			Timeout: config.Duration(20 * time.Millisecond),
			Delay:   config.Duration(200 * time.Millisecond),
		})

		_, err := p.Summarize(context.Background(), llm.Material{Transcript: "текст"})

		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, "provider_timeout", fault.Code)
	})
}

func TestLLMStubProvider_Answer(t *testing.T) {
	p := New(config.Provider{})

	t.Run("echoes question when no materials provided", func(t *testing.T) {
		ans, err := p.Answer(context.Background(), "О чем говорили?", nil, nil)

		assert.NoError(t, err)
		assert.Equal(t, "О чем говорили?", ans.Text)
		assert.Empty(t, ans.Sources)
	})

	t.Run("formats material titles and filters non-nil meeting IDs for sources", func(t *testing.T) {
		id1 := uuid.New()
		id2 := uuid.New()

		materials := []llm.Material{
			{MeetingID: id1, Title: "Дейлик"},
			{MeetingID: uuid.Nil, Title: "Без ID"},
			{MeetingID: id2, Title: "Ретро"},
		}

		ans, err := p.Answer(context.Background(), "Итоги?", materials, nil)

		assert.NoError(t, err)
		assert.Equal(t, "\nСтаб материалы: Дейлик, Без ID, Ретро", ans.Text)
		assert.Equal(t, []string{id1.String(), id2.String()}, ans.Sources)
	})

	t.Run("propagates context cancellation during delay", func(t *testing.T) {
		pSlow := New(config.Provider{
			Delay: config.Duration(200 * time.Millisecond),
		})

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := pSlow.Answer(ctx, "Вопрос", nil, nil)

		assert.ErrorIs(t, err, context.Canceled)
	})
}
