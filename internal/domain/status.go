package domain

type Status string

const (
	StatusCreated     Status = "created"
	StatusProcessing  Status = "processing"
	StatusTranscribed Status = "trasncribed"
	StatusSummarized  Status = "summarized"
	StatusCompleted   Status = "completed"
	StatusFailed      Status = "failed"
)

type Stage string

const (
	StageTranscribe string = "transcribe"
	StageSummarize  string = "summarize"
	StageClose      string = "close"
)