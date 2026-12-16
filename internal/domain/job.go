package domain

import (
	"errors"

	"github.com/google/uuid"
)

type Job struct {
	ID          uuid.UUID
	MeetingID   uuid.UUID
	OwnerID     uuid.UUID
	Stage       string
	Attempts    int
	MaxAttempts int
}

type Transcription struct {
	FileID    uuid.UUID
	MeetingID uuid.UUID
	Position  int
	Text      string
	Language  string
	Provider  string
}

type Summary struct {
	MeetingID uuid.UUID
	Text      string
	Provider  string
	Model     string
}

var ErrLeaseLost = errors.New("lease lost")
