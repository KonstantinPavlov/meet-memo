//go:build integration

package worker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/catalog"
	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/llm"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/KonstantinPavlov/meet-memo/internal/pg"
	"github.com/KonstantinPavlov/meet-memo/internal/speech"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testDSN() string {
	if dsn := os.Getenv("TEST_PG_DSN"); dsn != "" {
		return dsn
	}
	return "postgres://admin:admin123@127.0.0.1:5432/meetmemo?sslmode=disable"
}

func setupIntegrationEnv(t *testing.T) (*pg.Client, *memStore, catalog.MeetingService, *pg.JobsRepo, *pg.MeetingsRepo) {
	t.Helper()
	ctx := t.Context()
	log := logger.New()

	client := pg.New(config.PgConfig{DSN: testDSN()}, log)
	require.NoError(t, client.Start(ctx))
	t.Cleanup(func() { _ = client.Stop(context.Background()) })
	require.NoError(t, client.Migrate(ctx, os.DirFS("../../migrations")))

	// Очищаем таблицы перед каждым тестом, чтобы очередь воркера была чистой
	_, err := client.Exec(ctx, `
		TRUNCATE TABLE 
			meet_memo.job_events,
			meet_memo.summaries,
			meet_memo.transcriptions,
			meet_memo.meeting_files,
			meet_memo.processing_jobs,
			meet_memo.meetings,
			meet_memo.users
		CASCADE`)
	require.NoError(t, err)

	store := newMemStore()
	svc := catalog.NewPgMeetingService(store, client, log)
	jobsRepo := pg.NewJobsRepo(client, pg.JobsRepoConfig{
		Lease:      10 * time.Second,
		StartDelay: 0,
	})
	meetingsRepo := pg.NewMeetingsRepo(client, log)

	return client, store, svc, jobsRepo, meetingsRepo
}

// --- In-memory filestore для интеграционного теста ---

type memStore struct {
	mu    sync.RWMutex
	files map[string][]byte
}

func newMemStore() *memStore {
	return &memStore{files: make(map[string][]byte)}
}

func (s *memStore) Put(_ context.Context, obj filestore.Object, r io.Reader) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[obj.Key] = data
	return nil
}

func (s *memStore) Open(_ context.Context, key string) (io.ReadCloser, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	data, ok := s.files[key]
	if !ok {
		return nil, errors.New("file not found in memStore")
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (s *memStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.files, key)
	return nil
}

// --- Тесты ---

func TestIntegration_Worker_FullPipeline(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	_, store, svc, jobsRepo, meetingsRepo := setupIntegrationEnv(t)
	log := logger.New()
	owner := identity.Identity{Source: "cli", ExternalID: "worker-int-user"}

	// Создаем встречу с двумя аудиофайлами через реальный сервис
	card, err := svc.Create(ctx, owner, catalog.Upload{
		Title:    "Интеграционный синк",
		Filename: "part0.ogg",
		Part:     -1,
		Body:     bytes.NewReader([]byte("audio-chunk-0")),
	})
	require.NoError(t, err)

	_, err = svc.Add(ctx, owner, card.ID, catalog.Upload{
		Filename: "part1.ogg",
		Part:     -1,
		Body:     bytes.NewReader([]byte("audio-chunk-1")),
	})
	require.NoError(t, err)

	// Настраиваем стабы провайдеров (Speech и LLM)
	sp := &mockSpeech{
		transcribeFn: func(_ context.Context, f speech.File) (speech.Transcript, error) {
			raw, err := io.ReadAll(f.Body)
			require.NoError(t, err)
			return speech.Transcript{
				Text:     "Текст из " + string(raw),
				Langugae: "ru",
				Provider: "test-speech",
			}, nil
		},
	}
	ai := &mockLLM{
		summarizeFn: func(_ context.Context, mat llm.Material) (domain.Summary, error) {
			return domain.Summary{
				MeetingID: mat.MeetingID,
				Text:      "Саммари по тексту:\n" + mat.Transcript,
				Provider:  "test-llm",
				Model:     "gpt-test",
			}, nil
		},
	}

	runner := &Runner{
		JobsSource:   jobsRepo,
		WorkerID:     "int-worker",
		Concurrency:  2,
		PollInterval: 20 * time.Millisecond,
		Log:          log,
		Processor: &Processor{
			JobSource:     jobsRepo,
			MeetingSource: meetingsRepo,
			Store:         store,
			Speech:        sp,
			LLM:           ai,
			Log:           log,
		},
	}

	done := make(chan struct{})
	go func() {
		runner.Run(ctx)
		close(done)
	}()

	// Ждем, пока воркер прогонит все 3 стадии (transcribe -> summarize -> close)
	require.Eventually(t, func() bool {
		m, err := svc.Get(context.Background(), owner, card.ID)
		return err == nil && m.Status == string(domain.StatusCompleted)
	}, 5*time.Second, 30*time.Millisecond)

	// Проверяем итоговую карточку встречи в БД
	finalCard, err := svc.Get(ctx, owner, card.ID)
	require.NoError(t, err)
	require.NotNil(t, finalCard.Summary)
	assert.Contains(t, finalCard.Summary, "Текст из audio-chunk-0")
	assert.Contains(t, finalCard.Summary, "Текст из audio-chunk-1")

	user, err := svc.Me(ctx, owner)
	require.NoError(t, err)

	tr, err := meetingsRepo.Transcript(ctx, user.ID, card.ID)
	require.NoError(t, err)
	assert.Equal(t, "Текст из audio-chunk-0\n\nТекст из audio-chunk-1", tr.Text)

	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()
	require.NoError(t, runner.Shutdown(shutdownCtx))
	<-done
}

func TestIntegration_Worker_FailAndManualRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	_, store, svc, jobsRepo, meetingsRepo := setupIntegrationEnv(t)
	log := logger.New()
	owner := identity.Identity{Source: "cli", ExternalID: "worker-retry-user"}

	card, err := svc.Create(ctx, owner, catalog.Upload{
		Title:    "Встреча с ошибкой",
		Filename: "call.ogg",
		Part:     -1,
		Body:     bytes.NewReader([]byte("audio-data")),
	})
	require.NoError(t, err)

	// Первый вызов Speech падает с ошибкой, второй — проходит успешно
	var speechCalls atomic.Int32
	sp := &mockSpeech{
		transcribeFn: func(_ context.Context, _ speech.File) (speech.Transcript, error) {
			if speechCalls.Add(1) == 1 {
				return speech.Transcript{}, errors.New("temporary speech outage")
			}
			return speech.Transcript{
				Text:     "Восстановленный транскрипт",
				Langugae: "ru",
				Provider: "test-speech",
			}, nil
		},
	}
	ai := &mockLLM{
		summarizeFn: func(_ context.Context, mat llm.Material) (domain.Summary, error) {
			return domain.Summary{
				MeetingID: mat.MeetingID,
				Text:      "Готовое саммари",
				Provider:  "test-llm",
				Model:     "gpt-test",
			}, nil
		},
	}

	runner := &Runner{
		JobsSource:   jobsRepo,
		WorkerID:     "int-worker-retry",
		Concurrency:  1,
		PollInterval: 20 * time.Millisecond,
		Log:          log,
		Processor: &Processor{
			JobSource:     jobsRepo,
			MeetingSource: meetingsRepo,
			Store:         store,
			Speech:        sp,
			LLM:           ai,
			Log:           log,
		},
	}

	done := make(chan struct{})
	go func() {
		runner.Run(ctx)
		close(done)
	}()

	// 1. Ждем, пока задача перейдет в статус failed с кодом provider_failed
	require.Eventually(t, func() bool {
		m, err := svc.Get(context.Background(), owner, card.ID)
		return err == nil && m.Status == string(domain.StatusFailed)
	}, 5*time.Second, 30*time.Millisecond)

	failedCard, err := svc.Get(ctx, owner, card.ID)
	require.NoError(t, err)
	assert.Equal(t, codeProviderFailed, failedCard.ErrorCode)

	// 2. Запускаем Retry через сервис — воркер должен подхватить задачу и довести до completed
	require.NoError(t, svc.Retry(ctx, owner, card.ID))

	require.Eventually(t, func() bool {
		m, err := svc.Get(context.Background(), owner, card.ID)
		return err == nil && m.Status == string(domain.StatusCompleted)
	}, 5*time.Second, 30*time.Millisecond)

	completedCard, err := svc.Get(ctx, owner, card.ID)
	require.NoError(t, err)
	require.NotNil(t, completedCard.Summary)
	assert.Equal(t, "Готовое саммари", completedCard.Summary)

	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()
	require.NoError(t, runner.Shutdown(shutdownCtx))
	<-done
}

func TestIntegration_Worker_GracefulShutdownReleasesJob(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	_, store, svc, jobsRepo, meetingsRepo := setupIntegrationEnv(t)
	log := logger.New()
	owner := identity.Identity{Source: "cli", ExternalID: "worker-shutdown-user"}

	card, err := svc.Create(ctx, owner, catalog.Upload{
		Title:    "Прерванная встреча",
		Filename: "call.ogg",
		Part:     -1,
		Body:     bytes.NewReader([]byte("audio-data")),
	})
	require.NoError(t, err)

	started := make(chan struct{})
	sp := &mockSpeech{
		transcribeFn: func(ctx context.Context, _ speech.File) (speech.Transcript, error) {
			close(started)
			<-ctx.Done() // Ждем отмены контекста при остановке воркера
			return speech.Transcript{}, ctx.Err()
		},
	}

	runner := &Runner{
		JobsSource:   jobsRepo,
		WorkerID:     "int-worker-stop",
		Concurrency:  1,
		PollInterval: 20 * time.Millisecond,
		Log:          log,
		Processor: &Processor{
			JobSource:     jobsRepo,
			MeetingSource: meetingsRepo,
			Store:         store,
			Speech:        sp,
			LLM:           &mockLLM{},
			Log:           log,
		},
	}

	done := make(chan struct{})
	go func() {
		runner.Run(ctx)
		close(done)
	}()

	// Ждем начала транскрибации и инициируем остановку
	<-started
	cancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()
	require.NoError(t, runner.Shutdown(shutdownCtx))
	<-done

	// Задача должна вернуться в статус created (Release) и не уйти в failed
	m, err := svc.Get(context.Background(), owner, card.ID)
	require.NoError(t, err)
	assert.Equal(t, string(domain.StatusCreated), m.Status)
}

func TestIntegration_Worker_IdempotentPartialTranscribe(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	_, store, svc, jobsRepo, meetingsRepo := setupIntegrationEnv(t)
	log := logger.New()
	owner := identity.Identity{Source: "cli", ExternalID: "worker-partial-user"}

	// 1. Сначала создаем встречу и добавляем второй файл ДО запуска воркера,
	// чтобы воркер не успел обработать part0 до добавления part1.
	card, err := svc.Create(ctx, owner, catalog.Upload{
		Title:    "Частичный сбой транскрибации",
		Filename: "part0.ogg",
		Part:     -1,
		Body:     bytes.NewReader([]byte("chunk-0")),
	})
	require.NoError(t, err)

	_, err = svc.Add(ctx, owner, card.ID, catalog.Upload{
		Filename: "part1.ogg",
		Part:     -1,
		Body:     bytes.NewReader([]byte("chunk-1")),
	})
	require.NoError(t, err)

	// 2. Настраиваем моки: part1 падает ровно один раз
	var mu sync.Mutex
	callsByFile := make(map[string]int)
	var failSecondOnce atomic.Bool
	failSecondOnce.Store(true)

	sp := &mockSpeech{
		transcribeFn: func(_ context.Context, f speech.File) (speech.Transcript, error) {
			mu.Lock()
			callsByFile[f.Name]++
			mu.Unlock()

			if f.Name == "part1.ogg" && failSecondOnce.Swap(false) {
				return speech.Transcript{}, errors.New("speech timeout on part1")
			}

			raw, err := io.ReadAll(f.Body)
			require.NoError(t, err)
			return speech.Transcript{
				Text:     "Расшифровка " + string(raw),
				Langugae: "ru",
				Provider: "test-speech",
			}, nil
		},
	}

	ai := &mockLLM{
		summarizeFn: func(_ context.Context, mat llm.Material) (domain.Summary, error) {
			return domain.Summary{
				MeetingID: mat.MeetingID,
				Text:      "Итог: " + mat.Transcript,
				Provider:  "test-llm",
				Model:     "gpt-test",
			}, nil
		},
	}

	runner := &Runner{
		JobsSource:   jobsRepo,
		WorkerID:     "int-worker-partial",
		Concurrency:  1,
		PollInterval: 20 * time.Millisecond,
		Log:          log,
		Processor: &Processor{
			JobSource:     jobsRepo,
			MeetingSource: meetingsRepo,
			Store:         store,
			Speech:        sp,
			LLM:           ai,
			Log:           log,
		},
	}

	// 3. Запускаем воркер только после того, как оба файла загружены
	done := make(chan struct{})
	go func() {
		runner.Run(ctx)
		close(done)
	}()

	// Ждем падения задачи на втором файле
	require.Eventually(t, func() bool {
		m, err := svc.Get(context.Background(), owner, card.ID)
		return err == nil && m.Status == string(domain.StatusFailed)
	}, 5*time.Second, 30*time.Millisecond)

	// Проверяем, что первый файл сохранился в БД
	doneIDs, err := meetingsRepo.TranscribedFileIDs(ctx, card.ID)
	require.NoError(t, err)
	assert.Len(t, doneIDs, 1)

	// 4. Запускаем Retry и ждем завершения
	require.NoError(t, svc.Retry(ctx, owner, card.ID))

	require.Eventually(t, func() bool {
		m, err := svc.Get(context.Background(), owner, card.ID)
		return err == nil && m.Status == string(domain.StatusCompleted)
	}, 5*time.Second, 30*time.Millisecond)

	// Проверяем счетчики вызовов Speech
	mu.Lock()
	assert.Equal(t, 1, callsByFile["part0.ogg"], "первый файл не должен транскрибироваться повторно")
	assert.Equal(t, 2, callsByFile["part1.ogg"], "второй файл должен быть обработан повторно после Retry")
	mu.Unlock()

	// Проверяем итоговый склеенный транскрипт
	user, err := svc.Me(ctx, owner)
	require.NoError(t, err)

	tr, err := meetingsRepo.Transcript(ctx, user.ID, card.ID)
	require.NoError(t, err)
	assert.Equal(t, "Расшифровка chunk-0\n\nРасшифровка chunk-1", tr.Text)

	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()
	require.NoError(t, runner.Shutdown(shutdownCtx))
	<-done
}