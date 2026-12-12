package worker

import (
	"context"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/google/uuid"
)

type MeetingSource interface {
	Get(ctx context.Context, ownerID, meetingID uuid.UUID) (domain.Meeting, error)
	Transcript(ctx context.Context, ownerID, meetingID uuid.UUID) (api.TextResponse, error)
	Summary(ctx context.Context, ownerID, meetingID uuid.UUID) (api.TextResponse, error)
	TranscribedFileIDs(ctx context.Context, meetingID uuid.UUID) (map[uuid.UUID]struct{}, error)
}

type JobSource interface {
	Claim(ctx context.Context, workerID string) (domain.Job, bool, error)
	SaveTranscribed(ctx context.Context, t domain.Transcription) error
	SaveSummarized(ctx context.Context, s domain.Summary) error
	Advance(ctx context.Context, jobID uuid.UUID, workerID string) error
	Fail(ctx context.Context, jobID uuid.UUID, workerID, code, text string) error
	Release(ctx context.Context, jobID uuid.UUID, workerID string) error
}
