package domain

import (
	"time"

	"github.com/google/uuid"
)

type User struct {
	ID          uuid.UUID
	Source      string
	ExternalID  string
	DisplayName string
	CreatedAt   time.Time
}

type Meeting struct {
	ID              uuid.UUID
	OwnerID         uuid.UUID
	Title           string
	Status          string
	StatusChangedAt time.Time
	ErrorCode       string
	ErrorText       string
	Files           []MeetingFile
	Summary         string
	Transcript      string
	CreatedAt       time.Time
}

type NewMeeting struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	Title       string
	File        NewFile
	MaxAttempts int
}

type MeetingFile struct {
	ID               uuid.UUID
	MeetingID        uuid.UUID
	Position         int
	OriginalFileName string
	ContentType      string
	SizeBytes        int64
	Checksum         string
	StorageKey       string
	CreatedAt        time.Time
}

type NewFile struct {
	ID               uuid.UUID
	Position         int
	OriginalFileName string
	ContentType      string
	SizeBytes        int64
	Checksum         string
	StorageKey       string
}
