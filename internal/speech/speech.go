package speech

import (
	"context"
	"io"
)

type File struct {
	Name        string
	ContentType string
	Position    int
	Body        io.Reader
}

type Transcript struct {
	Text     string
	Langugae string
	Provider string
}

type Speech interface {
	Trascribe(ctx context.Context, file File) (Transcript, error)
	Stop(ctx context.Context) error
}
