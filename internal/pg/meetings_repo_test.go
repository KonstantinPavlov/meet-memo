package pg

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
)

func TestMeetingsRepo_Create(t *testing.T) {
	ctx := context.Background()
	ownerID := uuid.New()
	meetingID := uuid.New()
	fileID := uuid.New()
	jobID := uuid.New()
	now := time.Now().UTC()

	var executedEvent bool
	client := &mockPgClient{
		queryRowFn: func(sql string, args ...any) pgx.Row {
			switch sql {
			case createMeetingSQL:
				return &mockRow{values: []any{meetingID, ownerID, "Синк", now}}
			case insertFileSQL:
				return &mockRow{values: []any{fileID, 0, now}}
			case insertJobSQL:
				return &mockRow{values: []any{jobID}}
			default:
				return &mockRow{err: pgx.ErrNoRows}
			}
		},
		execFn: func(sql string, args ...any) (pgconn.CommandTag, error) {
			if sql == jobEventSQL {
				executedEvent = true
				assert.Equal(t, jobID, args[0])
				assert.Equal(t, "", args[1])
				assert.Equal(t, string(domain.StatusCreated), args[2])
			}
			return pgconn.NewCommandTag("INSERT 1"), nil
		},
		queryFn: func(sql string, args ...any) (pgx.Rows, error) {
			panic("TODO")
		},
		txErr:      nil,
		committed:  false,
		rolledBack: false,
	}

	repo := NewMeetingsRepo(client, logger.New())
	m, err := repo.Create(ctx, domain.NewMeeting{
		ID:          meetingID,
		OwnerID:     ownerID,
		Title:       "Синк",
		MaxAttempts: 3,
		File: domain.NewFile{
			ID:               fileID,
			Position:         0,
			OriginalFileName: "audio.ogg",
			ContentType:      "audio/ogg",
			SizeBytes:        1024,
			Checksum:         "hash",
			StorageKey:       "key.ogg",
		},
	})

	assert.NoError(t, err)
	assert.Equal(t, meetingID, m.ID)
	assert.Len(t, m.Files, 1)
	assert.True(t, executedEvent)
	assert.True(t, client.committed)
}

func TestMeetingsRepo_AddFile(t *testing.T) {
	ctx := context.Background()
	ownerID := uuid.New()
	meetingID := uuid.New()
	jobID := uuid.New()
	now := time.Now().UTC()

	t.Run("rejects when meeting is in failed status", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				if sql == lockMeetingSQL {
					return &mockRow{values: []any{jobID, string(domain.StatusFailed)}}
				}
				return &mockRow{err: pgx.ErrNoRows}
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		_, err := repo.AddFile(ctx, ownerID, meetingID, domain.NewFile{Checksum: "abc"})

		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, "meeting_failed", fault.Code)
		assert.True(t, client.rolledBack)
	})

	t.Run("rejects duplicate checksum in db", func(t *testing.T) {
		existingFileID := uuid.New()
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case lockMeetingSQL:
					return &mockRow{values: []any{jobID, string(domain.StatusCompleted)}}
				case findChecksumSQL:
					return &mockRow{values: []any{existingFileID}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		_, err := repo.AddFile(ctx, ownerID, meetingID, domain.NewFile{Checksum: "dup-hash"})

		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, "duplicate_file", fault.Code)
		assert.True(t, client.rolledBack)
	})

	t.Run("calculates next position when position < 0 and resets processing", func(t *testing.T) {
		newFileID := uuid.New()
		var execCalls []string

		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case lockMeetingSQL:
					return &mockRow{values: []any{jobID, string(domain.StatusCreated)}}
				case findChecksumSQL:
					return &mockRow{err: pgx.ErrNoRows}
				case nextPositionSQL:
					return &mockRow{values: []any{3}}
				case insertFileSQL:
					assert.Equal(t, 3, args[2]) // вычисленная позиция 3 передана в INSERT
					return &mockRow{values: []any{newFileID, 3, now}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
			execFn: func(sql string, args ...any) (pgconn.CommandTag, error) {
				execCalls = append(execCalls, strings.TrimSpace(sql))
				return pgconn.NewCommandTag("OK 1"), nil
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		f, err := repo.AddFile(ctx, ownerID, meetingID, domain.NewFile{
			ID:       newFileID,
			Position: -1,
			Checksum: "unique-hash",
		})

		assert.NoError(t, err)
		assert.Equal(t, 3, f.Position)
		assert.True(t, client.committed)
		assert.Len(t, execCalls, 4) // resetJobSQL, deleteTranscriptionSQL, deleteSummariesSQL, jobEventSQL
	})

	t.Run("returns position_taken when concurrent insert wins the positions", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case lockMeetingSQL:
					return &mockRow{values: []any{jobID, string(domain.StatusCreated)}}
				case findChecksumSQL:
					return &mockRow{err: pgx.ErrNoRows}
				case insertFileSQL:
					return &mockRow{err: &pgconn.PgError{
						Code:           pgerrcode.UniqueViolation,
						ConstraintName: "meeting_files_meeting_position_key",
					}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
		}
		repo := NewMeetingsRepo(client, logger.New())
		_, err := repo.AddFile(ctx, ownerID, meetingID, domain.NewFile{
			ID:       uuid.New(),
			Position: 2,
			Checksum: "checksum",
		})
		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, "position_taken", fault.Code)
		assert.Equal(t, 409, fault.Status())
	})
}

func TestMeetingsRepo_Retry(t *testing.T) {
	ctx := context.Background()
	ownerID := uuid.New()
	meetingID := uuid.New()
	jobID := uuid.New()

	t.Run("returns conflict if status is not failed", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return &mockRow{values: []any{jobID, string(domain.StatusCompleted)}}
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		err := repo.Retry(ctx, ownerID, meetingID)

		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, "retry_not_allowed", fault.Code)
	})

	t.Run("resets failed meeting job", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return &mockRow{values: []any{jobID, string(domain.StatusFailed)}}
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		err := repo.Retry(ctx, ownerID, meetingID)

		assert.NoError(t, err)
		assert.True(t, client.committed)
	})
}

func TestMeetingsRepo_Delete(t *testing.T) {
	ctx := context.Background()
	ownerID := uuid.New()
	meetingID := uuid.New()
	jobID := uuid.New()

	t.Run("returns storage keys and deletes meeting", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return &mockRow{values: []any{jobID, string(domain.StatusCompleted)}}
			},
			queryFn: func(sql string, args ...any) (pgx.Rows, error) {
				assert.Equal(t, selectStorageKeysSQL, sql)
				assert.Len(t, args, 1)
				assert.Equal(t, meetingID, args[0])
				return &mockRows{data: [][]any{{"f1.ogg"}, {"f2.ogg"}}}, nil
			},
			execFn: func(sql string, args ...any) (pgconn.CommandTag, error) {
				return pgconn.NewCommandTag("DELETE 1"), nil
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		keys, err := repo.Delete(ctx, ownerID, meetingID)

		assert.NoError(t, err)
		assert.Equal(t, []string{"f1.ogg", "f2.ogg"}, keys)
		assert.True(t, client.committed)
	})

	t.Run("returns NotFound when meeting does not exist", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return &mockRow{err: pgx.ErrNoRows}
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		_, err := repo.Delete(ctx, ownerID, meetingID)

		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, api.NotFound().Code, fault.Code)
	})
}

func TestMeetingsRepo_ReadMethods(t *testing.T) {
	ctx := context.Background()
	ownerID := uuid.New()
	meetingID := uuid.New()
	now := time.Now().UTC()

	t.Run("Get returns meeting with files", func(t *testing.T) {
		fileID := uuid.New()
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return &mockRow{values: []any{meetingID, ownerID, "Планерка", now}}
			},
			queryFn: func(sql string, args ...any) (pgx.Rows, error) {
				return &mockRows{
					data: [][]any{
						{fileID, 0, "1.ogg", "audio/ogg", int64(500), "sum1", "key1.ogg", now},
					},
				}, nil
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		m, err := repo.Get(ctx, ownerID, meetingID)

		assert.NoError(t, err)
		assert.Equal(t, meetingID, m.ID)
		assert.Len(t, m.Files, 1)
		assert.Equal(t, fileID, m.Files[0].ID)
		assert.Equal(t, meetingID, m.Files[0].MeetingID)
	})

	t.Run("Status, Transcript, Summary return NotFound on ErrNoRows", func(t *testing.T) {
		client := &mockPgClient{
			queryRowFn: func(sql string, args ...any) pgx.Row {
				return &mockRow{err: pgx.ErrNoRows}
			},
		}
		repo := NewMeetingsRepo(client, logger.New())

		_, err := repo.Status(ctx, ownerID, meetingID)
		var fault *api.Fault
		assert.ErrorAs(t, err, &fault)
		assert.Equal(t, api.NotFound().Code, fault.Code)

		_, err = repo.Transcript(ctx, ownerID, meetingID)
		assert.ErrorAs(t, err, &fault)

		_, err = repo.Summary(ctx, ownerID, meetingID)
		assert.ErrorAs(t, err, &fault)
	})

	t.Run("List, Recent, Find return items", func(t *testing.T) {
		client := &mockPgClient{
			queryFn: func(sql string, args ...any) (pgx.Rows, error) {
				return &mockRows{
					data: [][]any{
						{meetingID.String(), "Встреча", now, "ready", "Текст"},
					},
				}, nil
			},
		}
		repo := NewMeetingsRepo(client, logger.New())

		listItems, err := repo.List(ctx, ownerID, 10, 0)
		assert.NoError(t, err)
		assert.Len(t, listItems, 1)
		assert.Equal(t, meetingID.String(), listItems[0].MeetingID)

		recentItems, err := repo.Recent(ctx, ownerID, []domain.Status{domain.StatusCompleted}, 5)
		assert.NoError(t, err)
		assert.Len(t, recentItems, 1)

		foundItems, err := repo.Find(ctx, ownerID, "Встреча", 5)
		assert.NoError(t, err)
		assert.Len(t, foundItems, 1)
	})

	t.Run("recovers when ErrCommitOutcomeUnkwnown and meeting exists", func(t *testing.T) {
		fileID := uuid.New()
		client := &mockPgClient{
			commitErr: ErrCommitOutcomeUnknown,
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case createMeetingSQL:
					return &mockRow{values: []any{meetingID, ownerID, "Синк", now}}
				case insertFileSQL:
					return &mockRow{values: []any{fileID, 0, now}}
				case insertJobSQL:
					return &mockRow{values: []any{uuid.New()}}
				case existMeetingSQL:
					return &mockRow{values: []any{true}}
				case getMeetingSQL:
					return &mockRow{values: []any{meetingID, ownerID, "Синк", now}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
			queryFn: func(sql string, args ...any) (pgx.Rows, error) {
				return &mockRows{
					data: [][]any{
						{fileID, 0, "audio.ogg", "audio/ogg", int64(1024), "hash", "key.ogg", now},
					},
				}, nil
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		m, err := repo.Create(ctx, domain.NewMeeting{ID: meetingID, OwnerID: ownerID, Title: "Синк"})

		assert.NoError(t, err)
		assert.Equal(t, meetingID, m.ID)
		assert.Len(t, m.Files, 1)
	})

	t.Run("returns ErrCommitOutcomeUnkwnown when meeting was not committed", func(t *testing.T) {
		client := &mockPgClient{
			commitErr: ErrCommitOutcomeUnknown,
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case createMeetingSQL:
					return &mockRow{values: []any{meetingID, ownerID, "Синк", now}}
				case insertFileSQL:
					return &mockRow{values: []any{uuid.New(), 0, now}}
				case insertJobSQL:
					return &mockRow{values: []any{uuid.New()}}
				case existMeetingSQL:
					return &mockRow{values: []any{false}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		_, err := repo.Create(ctx, domain.NewMeeting{ID: meetingID, OwnerID: ownerID})

		assert.ErrorIs(t, err, ErrCommitOutcomeUnknown)
	})

	t.Run("recovers when ErrCommitOutcomeUnkwnown and file exists", func(t *testing.T) {
		newFileID := uuid.New()
		client := &mockPgClient{
			commitErr: ErrCommitOutcomeUnknown,
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case lockMeetingSQL:
					return &mockRow{values: []any{uuid.New(), string(domain.StatusCompleted)}}
				case insertFileSQL:
					return &mockRow{values: []any{newFileID, 1, now}}
				case fileByIDSQL:
					return &mockRow{values: []any{newFileID, 1, "part2.ogg", "audio/ogg", int64(512), "sum", "key2", now}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		_, err := repo.AddFile(ctx, ownerID, meetingID, domain.NewFile{ID: newFileID, Position: 1})

		assert.NoError(t, err)
	})

	t.Run("returns ErrCommitOutcomeUnkwnown when file was not saved", func(t *testing.T) {
		newFileID := uuid.New()
		client := &mockPgClient{
			commitErr: ErrCommitOutcomeUnknown,
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case lockMeetingSQL:
					return &mockRow{values: []any{uuid.New(), string(domain.StatusCompleted)}}
				case insertFileSQL:
					return &mockRow{values: []any{newFileID, 1, now}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		_, err := repo.AddFile(ctx, ownerID, meetingID, domain.NewFile{ID: newFileID})

		assert.ErrorIs(t, err, ErrCommitOutcomeUnknown)
	})

	t.Run("recovers when ErrCommitOutcomeUnkwnown and job status is no longer failed", func(t *testing.T) {
		client := &mockPgClient{
			commitErr: ErrCommitOutcomeUnknown,
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case lockMeetingSQL:
					return &mockRow{values: []any{uuid.New(), string(domain.StatusFailed)}}
				case jobStatusSQL:
					return &mockRow{values: []any{string(domain.StatusCreated)}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		err := repo.Retry(ctx, ownerID, meetingID)

		assert.NoError(t, err)
	})

	t.Run("returns ErrCommitOutcomeUnkwnown when job status is still failed", func(t *testing.T) {
		client := &mockPgClient{
			commitErr: ErrCommitOutcomeUnknown,
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case lockMeetingSQL:
					return &mockRow{values: []any{uuid.New(), string(domain.StatusFailed)}}
				case jobStatusSQL:
					return &mockRow{values: []any{string(domain.StatusFailed)}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		err := repo.Retry(ctx, ownerID, meetingID)

		assert.ErrorIs(t, err, ErrCommitOutcomeUnknown)
	})

	t.Run("recovers when ErrCommitOutcomeUnkwnown and meeting no longer exists", func(t *testing.T) {
		client := &mockPgClient{
			commitErr: ErrCommitOutcomeUnknown,
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case lockMeetingSQL:
					return &mockRow{values: []any{uuid.New(), string(domain.StatusFailed)}}
				case existMeetingSQL:
					return &mockRow{values: []any{false}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		_, err := repo.Delete(ctx, ownerID, meetingID)

		assert.NoError(t, err)
	})

	t.Run("returns ErrCommitOutcomeUnkwnown when meeting still exists", func(t *testing.T) {
		client := &mockPgClient{
			commitErr: ErrCommitOutcomeUnknown,
			queryRowFn: func(sql string, args ...any) pgx.Row {
				switch sql {
				case lockMeetingSQL:
					return &mockRow{values: []any{uuid.New(), string(domain.StatusFailed)}}
				case existMeetingSQL:
					return &mockRow{values: []any{true}}
				default:
					return &mockRow{err: pgx.ErrNoRows}
				}
			},
		}

		repo := NewMeetingsRepo(client, logger.New())
		_, err := repo.Delete(ctx, ownerID, meetingID)

		assert.ErrorIs(t, err, ErrCommitOutcomeUnknown)
	})
}
