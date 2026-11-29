package api

import (
	"path/filepath"
	"strings"
	"time"
)

const (
	HeaderUserID   = "X-User-ID"
	HeaderFilename = "X-Filename"
	HeaderTitle    = "X-Title"
	HeaderPart     = "X-Part"
	HeaderChecksum = "X-Content-SHA256"

	HeaderToken      = "X-Token"
	HeaderUserSource = "X-User-Source"
)

var contentTypeByExt = map[string]string{
	".mp3":  "audio/mpeg",
	".m4a":  "audio/mp4",
	".wav":  "audio/wav",
	".ogg":  "audio/ogg",
	".flac": "audio/flac",
	".aac":  "audio/aac",
	".mp4":  "video/mp4",
	".txt":  "text/plain",
}

func ContentTypeForFilename(path string) string {
	if contentType, ok := contentTypeByExt[strings.ToLower(filepath.Ext(path))]; ok {
		return contentType
	}
	return "application/octet-stream"
}

func AllowedMediaType(contentType string) bool {
	contentType = strings.ToLower(strings.TrimSpace(contentType))
	for _, allowed := range contentTypeByExt {
		if contentType == allowed {
			return true
		}
	}
	return false
}

type ErrorBody struct {
	Error ErrorDetail `json:"error"`
}

type ErrorDetail struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

// Main domain
type User struct {
	UserID      string    `json:"user_id"`
	Source      string    `json:"source"`
	ExternalID  string    `json:"external_id"`
	DisplayName string    `json:"display_name"`
	CreatedAt   time.Time `json:"created_at"`
}

type ListResponse struct {
	Items []ListItem `json:"items"`
}

type ListItem struct {
	MeetingID string    `json:"meeting_id"`
	Title     string    `json:"title"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	Summary   string    `json:"summary"`
}

type MeetingFile struct {
	FileID    string `json:"meeting_id"`
	Position  int    `json:"position"`
	Filename  string `json:"filename"`
	SizeBytes int64  `json:"size_bytes"`
}

type MeetingCard struct {
	MeetingID string        `json:"meeting_id"`
	Title     string        `json:"title"`
	Status    string        `json:"status"`
	CreatedAt time.Time     `json:"created_at"`
	Files     []MeetingFile `json:"files"`
	Summary   *string       `json:"summary"`
}

type StatusView struct {
	MeetingID       string    `json:"meeting_id"`
	Status          string    `json:"status"`
	CreatedAt       time.Time `json:"created_at"`
	StatusChangedAt time.Time `json:"status_changed_at"`
	ErrorCode       string    `json:"error_code,omitempty"`
	ErrorText       string    `json:"error_text,omitempty"`
}

type CreatedResponse struct {
	MeetingID string `json:"meeting_id"`
	FileID    string `json:"file_id"`
	Position  int    `json:"position"`
	Status    string `json:"status"`
}

type AddFileResponse struct {
	MeetingID string `json:"meeting_id"`
	FileID    string `json:"file_id"`
	Position  int    `json:"position"`
}

type TextResponse struct {
	MeetingID string `json:"meeting_id"`
	Text      string `json:"text"`
}

type FindResponse struct {
	Items []Found `json:"items"`
}

type Found struct {
	MeetingID string    `json:"meeting_id"`
	Title     string    `json:"title"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	Snippet   string    `json:"snippet"`
}

type ChatRequest struct {
	Question  string `json:"question"`
	MeetingID string `json:"meeting_id,omitempty"`
}

type Answer struct {
	Answer  string   `json:"answer"`
	Sources []string `json:"sources"`
}
