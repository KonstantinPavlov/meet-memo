package identity

import "context"

type Identity struct {
	Source     string
	ExternalID string
}

func ValidSource(source string) bool {
	switch source {
	case "cli", "vk", "tg":
		return true
	default:
		return false
	}
}

type contextKey struct{}

func With(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, contextKey{}, id)
}

func From(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(contextKey{}).(Identity)
	return id, ok
}
