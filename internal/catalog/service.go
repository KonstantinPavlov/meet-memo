package catalog

import (
	"context"
	"io"

	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/google/uuid"
)

type Page struct {
	Limit  int
	Offset int
}

type Upload struct {
	Filename    string
	Title       string
	ContentType string
	Size        int64
	Checksum    string
	Part        int
	Body        io.Reader
}

type MeetingService interface {
	Me(ctx context.Context, identity identity.Identity) (domain.User, error)
	List(ctx context.Context, identity identity.Identity, page Page) ([]domain.Meeting, error)
	Get(ctx context.Context, identity identity.Identity, meetingID uuid.UUID) (domain.Meeting, error)
	Create(ctx context.Context, identity identity.Identity, upload Upload) (domain.Meeting, error)
	Add(ctx context.Context, identity identity.Identity, meetingID uuid.UUID, upload Upload) (domain.Meeting, domain.MeetingFile, error)
	Retry(ctx context.Context, identity identity.Identity, meetingID uuid.UUID) error
	Delete(ctx context.Context, identity identity.Identity, meetingID uuid.UUID) error
	Find(ctx context.Context, identity identity.Identity, query string, limit int) ([]domain.Meeting, error)
}
