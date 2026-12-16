package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore"
	"github.com/KonstantinPavlov/meet-memo/internal/llm"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/KonstantinPavlov/meet-memo/internal/speech"
)

const (
	codeNoTranscript   = "no_transcript"
	codeMissingResult  = "missing_result"
	codeProviderFailed = "provider_failed"
)

type Processor struct {
	JobSource     JobSource
	MeetingSource MeetingSource
	Store         filestore.Store
	Speech        speech.Speech
	LLM           llm.LLM
	Log           *logger.Logger
}

func (p *Processor) Process(ctx context.Context, workerID string, job domain.Job) error {
	switch job.Stage {
	case domain.StageTranscribe:
		return p.transcribe(ctx, workerID, job)
	case domain.StageSummarize:
		return p.summarize(ctx, workerID, job)
	case domain.StageClose:
		return p.close(ctx, workerID, job)
	default:
		return fmt.Errorf("unknown stage %q", job.Stage)
	}
}

func (p *Processor) transcribe(ctx context.Context, workerID string, job domain.Job) error {
	meeting, err := p.MeetingSource.Get(ctx, job.OwnerID, job.MeetingID)
	if err != nil {
		return err
	}

	done, err := p.MeetingSource.TranscribedFileIDs(ctx, job.MeetingID)
	if err != nil {
		return err
	}

	for _, file := range meeting.Files {
		if _, ok := done[file.ID]; ok {
			p.Log.Debug("file already trancribed", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "file_id", file.ID, "position", file.Position)
			continue
		}
		body, err := p.Store.Open(ctx, file.StorageKey)
		if err != nil {
			return fmt.Errorf("open meeting file: %w", err)
		}

		p.Log.Info("speech request", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "file_id", file.ID, "position", file.Position,
			"file", file.OriginalFileName, "content_type", file.ContentType)
		transcript, err := p.Speech.Trascribe(ctx, speech.File{
			Name:        file.OriginalFileName,
			ContentType: file.ContentType,
			Position:    file.Position,
			Body:        body,
		})
		body.Close()
		if err != nil {
			p.Log.Error("speech failed", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "file_id", file.ID, "err", err)
			return providerFault(err)
		}
		p.Log.Info("speech response", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "file_id", file.ID,
			"provider", transcript.Provider, "chars", utf8.RuneCountInString(transcript.Text))

		if err := p.JobSource.SaveTranscribed(ctx, domain.Transcription{
			FileID:    file.ID,
			MeetingID: job.MeetingID,
			Position:  file.Position,
			Text:      transcript.Text,
			Language:  transcript.Langugae,
			Provider:  transcript.Provider,
		}); err != nil {
			return err
		}

	}
	return p.JobSource.Advance(ctx, job.ID, workerID)
}

func (p *Processor) summarize(ctx context.Context, workerID string, job domain.Job) error {
	transcript, err := p.MeetingSource.Transcript(ctx, job.OwnerID, job.MeetingID)
	if err != nil {
		return missingResult(err, codeNoTranscript)
	}
	if strings.TrimSpace(transcript.Text) == "" {
		return &api.Fault{Code: codeNoTranscript, Message: "meeting has no transcript"}
	}

	p.Log.Info("llm request", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID,
		"chars", utf8.RuneCountInString(transcript.Text))
	summary, err := p.LLM.Summarize(ctx, llm.Material{
		MeetingID:  job.MeetingID,
		Transcript: transcript.Text,
	})
	if err != nil {
		p.Log.Error("llm failed", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "err", err)
		return providerFault(err)
	}
	p.Log.Info("llm response", "worker", workerID, "job_id", job.ID, "meeting_id", job.MeetingID, "model", summary.Model,
		"provider", summary.Provider, "chars", utf8.RuneCountInString(summary.Text))
	if err := p.JobSource.SaveSummarized(ctx, summary); err != nil {
		return err
	}
	return p.JobSource.Advance(ctx, job.ID, workerID)
}

func (p *Processor) close(ctx context.Context, workerID string, job domain.Job) error {
	if _, err := p.MeetingSource.Transcript(ctx, job.OwnerID, job.MeetingID); err != nil {
		return missingResult(err, codeNoTranscript)
	}
	if _, err := p.MeetingSource.Summary(ctx, job.OwnerID, job.MeetingID); err != nil {
		return missingResult(err, codeMissingResult)
	}
	return p.JobSource.Advance(ctx, job.ID, workerID)
}

func providerFault(err error) error {
	var fault *api.Fault
	if errors.As(err, &fault) {
		return err
	}
	return fmt.Errorf("%w: %w", &api.Fault{Code: codeProviderFailed, Message: "provider error"}, err)
}

func missingResult(err error, code string) error {
	var fault *api.Fault
	if errors.As(err, &fault) && fault.Code == "not_found" {
		return &api.Fault{Code: code, Message: "meeting result is missing"}
	}
	return err
}
