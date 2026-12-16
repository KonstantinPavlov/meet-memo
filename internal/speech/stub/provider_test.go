package stub

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/speech"
	"github.com/stretchr/testify/assert"
)

func TestSpeechStubProvider_Transcribe(t *testing.T) {
	t.Run("returns formatted stub transcript without delay", func(t *testing.T) {
		p := New(config.Provider{})
		defer func() { _ = p.Stop(context.Background()) }()

		res, err := p.Trascribe(context.Background(), speech.File{
			Name:     "meeting_part1.ogg",
			Position: 2,
			Body:     strings.NewReader("fake audio"),
		})

		assert.NoError(t, err)
		assert.Equal(t, "stub", res.Provider)
		assert.Equal(t, "Стаб транскрипт для файла meeting_part1.ogg фрагмент из позиции 2", res.Text)
	})

	t.Run("succeeds when delay is less than timeout", func(t *testing.T) {
		p := New(config.Provider{
			Timeout: config.Duration(200 * time.Millisecond),
			Delay:   config.Duration(20 * time.Millisecond),
		})

		res, err := p.Trascribe(context.Background(), speech.File{Name: "fast.mp3", Position: 0})

		assert.NoError(t, err)
		assert.Contains(t, res.Text, "fast.mp3")
	})

	t.Run("returns provider_timeout fault when delay exceeds timeout", func(t *testing.T) {
		p := New(config.Provider{
			Timeout: config.Duration(20 * time.Millisecond),
			Delay:   config.Duration(200 * time.Millisecond),
		})

		_, err := p.Trascribe(context.Background(), speech.File{Name: "slow.mp3"})

		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, "provider_timeout", fault.Code)
	})

	t.Run("propagates parent context cancellation", func(t *testing.T) {
		p := New(config.Provider{
			Delay: config.Duration(200 * time.Millisecond),
		})

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := p.Trascribe(ctx, speech.File{Name: "canceled.mp3"})

		assert.ErrorIs(t, err, context.Canceled)
	})
}
