package worker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore"
	"github.com/KonstantinPavlov/meet-memo/internal/llm"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/KonstantinPavlov/meet-memo/internal/speech"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

// --- Моки зависимостей ---

type mockMeetingSource struct {
	getFn        func(ctx context.Context, ownerID, meetingID uuid.UUID) (domain.Meeting, error)
	transcriptFn func(ctx context.Context, ownerID, meetingID uuid.UUID) (api.TextResponse, error)
	summaryFn    func(ctx context.Context, ownerID, meetingID uuid.UUID) (api.TextResponse, error)
	doneFilesFn  func(ctx context.Context, meetingID uuid.UUID) (map[uuid.UUID]struct{}, error)
}

func (m *mockMeetingSource) Get(ctx context.Context, ownerID, meetingID uuid.UUID) (domain.Meeting, error) {
	if m.getFn != nil {
		return m.getFn(ctx, ownerID, meetingID)
	}
	return domain.Meeting{}, nil
}

func (m *mockMeetingSource) Transcript(ctx context.Context, ownerID, meetingID uuid.UUID) (api.TextResponse, error) {
	if m.transcriptFn != nil {
		return m.transcriptFn(ctx, ownerID, meetingID)
	}
	return api.TextResponse{}, nil
}

func (m *mockMeetingSource) Summary(ctx context.Context, ownerID, meetingID uuid.UUID) (api.TextResponse, error) {
	if m.summaryFn != nil {
		return m.summaryFn(ctx, ownerID, meetingID)
	}
	return api.TextResponse{}, nil
}

func (m *mockMeetingSource) TranscribedFileIDs(ctx context.Context, meetingID uuid.UUID) (map[uuid.UUID]struct{}, error) {
	if m.doneFilesFn != nil {
		return m.doneFilesFn(ctx, meetingID)
	}
	return nil, nil
}

type mockJobSource struct {
	mu          sync.Mutex
	claimFn     func(ctx context.Context, workerID string) (domain.Job, bool, error)
	transcribed []domain.Transcription
	summarized  []domain.Summary
	advanced    []uuid.UUID
	failed      []struct {
		jobID uuid.UUID
		code  string
		text  string
	}
	released    []uuid.UUID
	saveTransEr error
	saveSumEr   error
	advanceEr   error
	failEr      error
	releaseEr   error
}

func (m *mockJobSource) Claim(ctx context.Context, workerID string) (domain.Job, bool, error) {
	if m.claimFn != nil {
		return m.claimFn(ctx, workerID)
	}
	return domain.Job{}, false, nil
}

func (m *mockJobSource) SaveTranscribed(_ context.Context, t domain.Transcription) error {
	if m.saveTransEr != nil {
		return m.saveTransEr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.transcribed = append(m.transcribed, t)
	return nil
}

func (m *mockJobSource) SaveSummarized(_ context.Context, s domain.Summary) error {
	if m.saveSumEr != nil {
		return m.saveSumEr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.summarized = append(m.summarized, s)
	return nil
}

func (m *mockJobSource) Advance(_ context.Context, jobID uuid.UUID, _ string) error {
	if m.advanceEr != nil {
		return m.advanceEr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.advanced = append(m.advanced, jobID)
	return nil
}

func (m *mockJobSource) Fail(_ context.Context, jobID uuid.UUID, _, code, text string) error {
	if m.failEr != nil {
		return m.failEr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failed = append(m.failed, struct {
		jobID uuid.UUID
		code  string
		text  string
	}{jobID: jobID, code: code, text: text})
	return nil
}

func (m *mockJobSource) Release(_ context.Context, jobID uuid.UUID, _ string) error {
	if m.releaseEr != nil {
		return m.releaseEr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.released = append(m.released, jobID)
	return nil
}

type trackingReadCloser struct {
	io.Reader
	closed bool
}

func (t *trackingReadCloser) Close() error {
	t.closed = true
	return nil
}

type mockStore struct {
	openFn func(ctx context.Context, key string) (io.ReadCloser, error)
}

func (m *mockStore) Put(context.Context, filestore.Object, io.Reader) error { return nil }
func (m *mockStore) Delete(context.Context, string) error                   { return nil }
func (m *mockStore) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	if m.openFn != nil {
		return m.openFn(ctx, key)
	}
	return nil, errors.New("not found")
}

type mockSpeech struct {
	transcribeFn func(ctx context.Context, f speech.File) (speech.Transcript, error)
}

func (m *mockSpeech) Trascribe(ctx context.Context, f speech.File) (speech.Transcript, error) {
	if m.transcribeFn != nil {
		return m.transcribeFn(ctx, f)
	}
	return speech.Transcript{}, nil
}

func (m *mockSpeech) Stop(ctx context.Context) error {
	return nil
}

type mockLLM struct {
	summarizeFn func(ctx context.Context, mat llm.Material) (domain.Summary, error)
	answerFn    func(ctx context.Context, question string, materials []llm.Material, history []llm.Message) (llm.Answer, error)
}

func (m *mockLLM) Stop(ctx context.Context) error {
	return nil
}

func (m *mockLLM) Summarize(ctx context.Context, mat llm.Material) (domain.Summary, error) {
	if m.summarizeFn != nil {
		return m.summarizeFn(ctx, mat)
	}
	return domain.Summary{}, nil
}

func (m *mockLLM) Answer(ctx context.Context, question string, materials []llm.Material, history []llm.Message) (llm.Answer, error) {
	if m.answerFn != nil {
		return m.answerFn(ctx, question, materials, history)
	}
	return llm.Answer{}, nil
}

// --- Тесты Processor ---

func TestProcessor_UnknownStage(t *testing.T) {
	p := &Processor{Log: logger.New()}
	err := p.Process(context.Background(), "w-1", domain.Job{Stage: "invalid_stage"})
	assert.Error(t, err)
	assert.ErrorContains(t, err, `unknown stage "invalid_stage"`)
}

func TestProcessor_Transcribe(t *testing.T) {
	ctx := context.Background()
	ownerID := uuid.New()
	meetingID := uuid.New()
	jobID := uuid.New()
	fileDoneID := uuid.New()
	fileNewID := uuid.New()

	job := domain.Job{
		ID:        jobID,
		MeetingID: meetingID,
		OwnerID:   ownerID,
		Stage:     domain.StageTranscribe,
	}

	t.Run("skips already transcribed files, transcribes remaining, closes body and advances", func(t *testing.T) {
		rc := &trackingReadCloser{Reader: bytes.NewReader([]byte("audio bytes"))}
		jobs := &mockJobSource{}

		p := &Processor{
			Log:       logger.New(),
			JobSource: jobs,
			MeetingSource: &mockMeetingSource{
				getFn: func(_ context.Context, _, _ uuid.UUID) (domain.Meeting, error) {
					return domain.Meeting{
						ID: meetingID,
						Files: []domain.MeetingFile{
							{ID: fileDoneID, Position: 0, StorageKey: "done.ogg"},
							{ID: fileNewID, Position: 1, OriginalFileName: "part2.ogg", ContentType: "audio/ogg", StorageKey: "new.ogg"},
						},
					}, nil
				},
				doneFilesFn: func(_ context.Context, _ uuid.UUID) (map[uuid.UUID]struct{}, error) {
					return map[uuid.UUID]struct{}{fileDoneID: {}}, nil
				},
			},
			Store: &mockStore{
				openFn: func(_ context.Context, key string) (io.ReadCloser, error) {
					assert.Equal(t, "new.ogg", key)
					return rc, nil
				},
			},
			Speech: &mockSpeech{
				transcribeFn: func(_ context.Context, f speech.File) (speech.Transcript, error) {
					assert.Equal(t, "part2.ogg", f.Name)
					assert.Equal(t, 1, f.Position)
					data, _ := io.ReadAll(f.Body)
					assert.Equal(t, "audio bytes", string(data))
					return speech.Transcript{
						Text:     "Привет, коллеги",
						Langugae: "ru",
						Provider: "whisper",
					}, nil
				},
			},
		}

		err := p.Process(ctx, "w-1", job)
		assert.NoError(t, err)
		assert.True(t, rc.closed, "файл из filestore должен быть закрыт")

		assert.Len(t, jobs.transcribed, 1)
		assert.Equal(t, fileNewID, jobs.transcribed[0].FileID)
		assert.Equal(t, "Привет, коллеги", jobs.transcribed[0].Text)
		assert.Equal(t, "ru", jobs.transcribed[0].Language)
		assert.Equal(t, []uuid.UUID{jobID}, jobs.advanced)
	})

	t.Run("wraps non-fault speech error as provider_failed", func(t *testing.T) {
		rc := &trackingReadCloser{Reader: bytes.NewReader([]byte("audio"))}
		p := &Processor{
			Log: logger.New(),
			MeetingSource: &mockMeetingSource{
				getFn: func(_ context.Context, _, _ uuid.UUID) (domain.Meeting, error) {
					return domain.Meeting{
						Files: []domain.MeetingFile{{ID: fileNewID, StorageKey: "new.ogg"}},
					}, nil
				},
			},
			Store: &mockStore{
				openFn: func(_ context.Context, _ string) (io.ReadCloser, error) { return rc, nil },
			},
			Speech: &mockSpeech{
				transcribeFn: func(_ context.Context, _ speech.File) (speech.Transcript, error) {
					return speech.Transcript{}, errors.New("upstream timeout")
				},
			},
		}

		err := p.Process(ctx, "w-1", job)
		assert.True(t, rc.closed)
		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, codeProviderFailed, fault.Code)
	})
}

func TestProcessor_Summarize(t *testing.T) {
	ctx := context.Background()
	ownerID := uuid.New()
	meetingID := uuid.New()
	jobID := uuid.New()

	job := domain.Job{
		ID:        jobID,
		MeetingID: meetingID,
		OwnerID:   ownerID,
		Stage:     domain.StageSummarize,
	}

	t.Run("summarizes transcript and advances job", func(t *testing.T) {
		jobs := &mockJobSource{}
		p := &Processor{
			Log:       logger.New(),
			JobSource: jobs,
			MeetingSource: &mockMeetingSource{
				transcriptFn: func(_ context.Context, _, _ uuid.UUID) (api.TextResponse, error) {
					return api.TextResponse{MeetingID: meetingID.String(), Text: "Полный текст встречи"}, nil
				},
			},
			LLM: &mockLLM{
				summarizeFn: func(_ context.Context, mat llm.Material) (domain.Summary, error) {
					assert.Equal(t, meetingID, mat.MeetingID)
					assert.Equal(t, "Полный текст встречи", mat.Transcript)
					return domain.Summary{
						MeetingID: meetingID,
						Text:      "Краткое резюме",
						Provider:  "openai",
						Model:     "gpt-4o",
					}, nil
				},
			},
		}

		err := p.Process(ctx, "w-1", job)
		assert.NoError(t, err)
		assert.Len(t, jobs.summarized, 1)
		assert.Equal(t, "Краткое резюме", jobs.summarized[0].Text)
		assert.Equal(t, []uuid.UUID{jobID}, jobs.advanced)
	})

	t.Run("returns no_transcript fault when transcript is empty or not_found", func(t *testing.T) {
		pEmpty := &Processor{
			Log: logger.New(),
			MeetingSource: &mockMeetingSource{
				transcriptFn: func(_ context.Context, _, _ uuid.UUID) (api.TextResponse, error) {
					return api.TextResponse{Text: "   \n\t  "}, nil
				},
			},
		}
		err := pEmpty.Process(ctx, "w-1", job)
		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, codeNoTranscript, fault.Code)

		pNotFound := &Processor{
			Log: logger.New(),
			MeetingSource: &mockMeetingSource{
				transcriptFn: func(_ context.Context, _, _ uuid.UUID) (api.TextResponse, error) {
					return api.TextResponse{}, api.NotFound()
				},
			},
		}
		err = pNotFound.Process(ctx, "w-1", job)
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, codeNoTranscript, fault.Code)
	})
}

func TestProcessor_Close(t *testing.T) {
	ctx := context.Background()
	jobID := uuid.New()
	job := domain.Job{
		ID:        jobID,
		MeetingID: uuid.New(),
		OwnerID:   uuid.New(),
		Stage:     domain.StageClose,
	}

	t.Run("advances when both transcript and summary exist", func(t *testing.T) {
		jobs := &mockJobSource{}
		p := &Processor{
			Log:       logger.New(),
			JobSource: jobs,
			MeetingSource: &mockMeetingSource{
				transcriptFn: func(_ context.Context, _, _ uuid.UUID) (api.TextResponse, error) {
					return api.TextResponse{Text: "ok"}, nil
				},
				summaryFn: func(_ context.Context, _, _ uuid.UUID) (api.TextResponse, error) {
					return api.TextResponse{Text: "ok"}, nil
				},
			},
		}

		err := p.Process(ctx, "w-1", job)
		assert.NoError(t, err)
		assert.Equal(t, []uuid.UUID{jobID}, jobs.advanced)
	})

	t.Run("returns missing_result if summary is not_found", func(t *testing.T) {
		p := &Processor{
			Log: logger.New(),
			MeetingSource: &mockMeetingSource{
				transcriptFn: func(_ context.Context, _, _ uuid.UUID) (api.TextResponse, error) {
					return api.TextResponse{Text: "ok"}, nil
				},
				summaryFn: func(_ context.Context, _, _ uuid.UUID) (api.TextResponse, error) {
					return api.TextResponse{}, api.NotFound()
				},
			},
		}

		err := p.Process(ctx, "w-1", job)
		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, codeMissingResult, fault.Code)
	})
}
