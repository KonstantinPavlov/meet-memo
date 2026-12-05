package identity_test

import (
	"context"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/stretchr/testify/assert"
)

func TestValidSource(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   bool
	}{
		{name: "valid cli", source: "cli", want: true},
		{name: "valid vk", source: "vk", want: true},
		{name: "valid tg", source: "tg", want: true},
		{name: "empty string", source: "", want: false},
		{name: "uppercase TG", source: "TG", want: false},
		{name: "unknown source", source: "web", want: false},
		{name: "source with spaces", source: " tg ", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, identity.ValidSource(tt.source))
		})
	}
}

func TestContextWithAndFrom(t *testing.T) {
	t.Run("returns stored identity", func(t *testing.T) {
		expected := identity.Identity{
			Source:     "tg",
			ExternalID: "987654321",
		}

		ctx := identity.With(context.Background(), expected)
		got, ok := identity.From(ctx)

		assert.True(t, ok)
		assert.Equal(t, expected, got)
	})

	t.Run("returns false when identity is absent", func(t *testing.T) {
		got, ok := identity.From(context.Background())

		assert.False(t, ok)
		assert.Empty(t, got)
	})

	t.Run("overwrites previous identity in child context", func(t *testing.T) {
		first := identity.Identity{Source: "cli", ExternalID: "1"}
		second := identity.Identity{Source: "vk", ExternalID: "2"}

		ctx1 := identity.With(context.Background(), first)
		ctx2 := identity.With(ctx1, second)

		got2, ok2 := identity.From(ctx2)
		assert.True(t, ok2)
		assert.Equal(t, second, got2)

		got1, ok1 := identity.From(ctx1)
		assert.True(t, ok1)
		assert.Equal(t, first, got1)
	})
}
