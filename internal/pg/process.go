package pg

import (
	"context"
	"errors"
	"fmt"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	createMeetingSQL = `
		INSERT INTO meet_memo.meetings (id, owner_id, title)
		VALUES ($1, $2, $3)
		RETURNING id, owner_id, title, created_at`

	insertFileSQL = `
		INSERT INTO meet_memo.meeting_files (id, meeting_id, position, original_filename, content_type, size_bytes, checksum_sha256, storage_key)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, position, created_at`

	insertJobSQL = `
		INSERT INTO meet_memo.processing_jobs (meeting_id, status, stage, max_attempts)
		VALUES ($1, 'created', 'transcribe', $2)
		RETURNING id`

	lockMeetingSQL = `
		SELECT j.id, j.status
		FROM meet_memo.meetings m
		JOIN meet_memo.processing_jobs j ON j.meeting_id = m.id
		WHERE m.id = $1 AND m.owner_id = $2
		FOR UPDATE OF j`

	findChecksumSQL = `
		SELECT id FROM meet_memo.meeting_files 
		WHERE meeting_id = $1 AND checksum_sha256 = $2`

	nextPositionSQL = `
		SELECT coalesce(max(position) + 1, 0)
		FROM meet_memo.meeting_files
		WHERE meeting_id = $1`

	resetJobSQL = `
		UPDATE meet_memo.processing_jobs
		SET status = 'created', stage = 'transcribe', attempts = 0,
			locked_by = NULL, locked_until = NULL, completed_at = NULL,
			last_error_code = NULL, last_error_text = NULL,
			status_changed_at = now(), updated_at = now()
		WHERE meeting_id = $1`

	deleteTranscriptionSQL = `DELETE FROM meet_memo.transcriptions WHERE meeting_id = $1`

	deleteSummariesSQL = `DELETE FROM meet_memo.summaries WHERE meeting_id = $1`

	selectStorageKeysSQL = `SELECT storage_key FROM meet_memo.meeting_files WHERE meeting_id = $1`

	deleteMeetingSQL = `DELETE FROM meet_memo.meetings WHERE id = $1 AND owner_id = $2`

	existMeetingSQL = `SELECT EXISTS (SELECT 1 FROM meet_memo.meetings WHERE id = $1 AND owner_id = $2)`

	fileByIDSQL = `
		SELECT id, position, original_filename, content_type, size_bytes, 
			checksum_sha256, storage_key, created_at
		FROM meet_memo.meeting_files 
		WHERE id = $1 AND meeting_id = $2`

	jobStatusSQL = `SELECT status FROM meet_memo.processing_jobs WHERE meeting_id = $1`
)

func (r *MeetingsRepo) Create(ctx context.Context, new domain.NewMeeting) (domain.Meeting, error) {
	var meeting domain.Meeting
	err := r.client.WithTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, createMeetingSQL, new.ID, new.OwnerID, new.Title).
			Scan(&meeting.ID, &meeting.OwnerID, &meeting.Title, &meeting.CreatedAt)
		if err != nil {
			return fmt.Errorf("create meeting: %w", err)
		}
		file, err := insertFile(ctx, tx, meeting.ID, new.File)
		if err != nil {
			return err
		}
		meeting.Files = []domain.MeetingFile{file}
		var jobID uuid.UUID
		if err := tx.QueryRow(ctx, insertJobSQL, meeting.ID, new.MaxAttempts).Scan(&jobID); err != nil {
			return fmt.Errorf("create job: %w", err)
		}
		return InsertJobEvent(ctx, tx, jobID, "", string(domain.StatusCreated), "job created")
	})
	if IsCommitOutcomeUnknown(err) {
		commited, checkErr := r.existMeeting(ctx, new.OwnerID, new.ID)
		if checkErr != nil {
			return domain.Meeting{}, checkErr
		}
		if commited {
			r.log.Info("meeting create: commit aanswer lost, transaction appplied", "meeting_id", new.ID)
			return r.Get(ctx, new.OwnerID, new.ID)
		}
		return domain.Meeting{}, err
	}
	if err != nil {
		return domain.Meeting{}, err
	}
	return meeting, nil
}

func (r *MeetingsRepo) AddFile(ctx context.Context, ownerID, meetingID uuid.UUID, f domain.NewFile) (domain.MeetingFile, error) {
	var file domain.MeetingFile
	err := r.client.WithTx(ctx, func(tx pgx.Tx) error {
		jobID, status, err := lockMeeting(ctx, tx, ownerID, meetingID)
		if err != nil {
			return err
		}
		if domain.Status(status) == domain.StatusFailed {
			return api.Conflict("meeting_failed", "meeting in status failed - you need first retry it", nil)
		}
		if f.Checksum != "" {
			var existingID uuid.UUID
			err := tx.QueryRow(ctx, findChecksumSQL, meetingID, f.Checksum).Scan(&existingID)
			switch {
			case err == nil:
				return api.Conflict("duplicate_file", "file already uploaded", map[string]any{
					"meeting_id": meetingID.String(),
					"file_id":    existingID.String(),
				})
			case !errors.Is(err, pgx.ErrNoRows):
				return fmt.Errorf("find checksum: %w", err)
			}
		}
		if f.Position < 0 {
			if err := tx.QueryRow(ctx, nextPositionSQL, meetingID).Scan(&f.Position); err != nil {
				return fmt.Errorf("next position: %w", err)
			}
		}

		file, err = insertFile(ctx, tx, meetingID, f)
		if err != nil {
			if isPositionConflict(err) {
				return api.Conflict("position_taken", "position is already taken", nil)
			}
			return err
		}
		return resetProcessing(ctx, tx, jobID, meetingID, status, "new file added")
	})
	if IsCommitOutcomeUnknown(err) {
		if _, checkErr := r.fileByID(ctx, meetingID, f.ID); checkErr == nil {
			r.log.Info("add file: commit answer lost, transaction applied", "meeting_id", meetingID, "file_id", f.ID)
			return file, nil
		}
		return domain.MeetingFile{}, err
	}
	if err != nil {
		return domain.MeetingFile{}, err
	}
	return file, nil
}

func (r *MeetingsRepo) Retry(ctx context.Context, ownerID, meetingID uuid.UUID) error {
	err := r.client.WithTx(ctx, func(tx pgx.Tx) error {
		jobID, status, err := lockMeeting(ctx, tx, ownerID, meetingID)
		if err != nil {
			return err
		}
		if domain.Status(status) != domain.StatusFailed {
			return api.Conflict("retry_not_allowed", "only failed meeting can be retried", nil)
		}
		return resetProcessing(ctx, tx, jobID, meetingID, status, "manual retry")
	})
	if IsCommitOutcomeUnknown(err) {
		status, checkErr := r.jobStatus(ctx, meetingID)
		if checkErr == nil && status != string(domain.StatusFailed) {
			r.log.Info("retry: commit answer lost, transaction applied", "meeting_id", meetingID)
			return nil
		}
		return err
	}
	return err
}

func (r *MeetingsRepo) Delete(ctx context.Context, ownerID, meetingID uuid.UUID) ([]string, error) {
	var keys []string
	err := r.client.WithTx(ctx, func(tx pgx.Tx) error {
		if _, _, err := lockMeeting(ctx, tx, ownerID, meetingID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, selectStorageKeysSQL, meetingID)
		if err != nil {
			return fmt.Errorf("select storage keys: %w", err)
		}
		defer rows.Close()
		keys = keys[:0]
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				return fmt.Errorf("scan storage key: %w", err)
			}
			keys = append(keys, key)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate storage keys: %w", err)
		}
		tag, err := tx.Exec(ctx, deleteMeetingSQL, meetingID, ownerID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return api.NotFound()
		}
		return nil
	})
	if IsCommitOutcomeUnknown(err) {
		commited, checkErr := r.existMeeting(ctx, ownerID, meetingID)
		if checkErr != nil {
			return nil, checkErr
		}
		if !commited {
			r.log.Info("meeting delete: commit answer lost, transaction applied", "meeting_id", meetingID)
			return keys, nil
		}
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	return keys, nil
}

func insertFile(ctx context.Context, tx pgx.Tx, meetingID uuid.UUID, f domain.NewFile) (domain.MeetingFile, error) {
	file := domain.MeetingFile{
		MeetingID:        meetingID,
		OriginalFileName: f.OriginalFileName,
		ContentType:      f.ContentType,
		SizeBytes:        f.SizeBytes,
		Checksum:         f.Checksum,
		StorageKey:       f.StorageKey,
		Position:         f.Position,
	}

	err := tx.QueryRow(ctx, insertFileSQL, f.ID, meetingID, f.Position, f.OriginalFileName, f.ContentType, f.SizeBytes, f.Checksum, f.StorageKey).
		Scan(&file.ID, &file.Position, &file.CreatedAt)
	if err != nil {
		return domain.MeetingFile{}, err
	}
	return file, err
}

func isPositionConflict(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) &&
		pgErr.Code == pgerrcode.UniqueViolation &&
		pgErr.ConstraintName == "meeting_files_meeting_position_key"
}

func lockMeeting(ctx context.Context, tx pgx.Tx, ownerID, meetingID uuid.UUID) (uuid.UUID, string, error) {
	var (
		jobID  uuid.UUID
		status string
	)
	err := tx.QueryRow(ctx, lockMeetingSQL, meetingID, ownerID).Scan(&jobID, &status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return uuid.Nil, "", api.NotFound()
	case err != nil:
		return uuid.Nil, "", fmt.Errorf("lock meeting: %w", err)
	}
	return jobID, status, nil
}

func resetProcessing(ctx context.Context, tx pgx.Tx, jobID, meetingID uuid.UUID, from, reason string) error {
	if _, err := tx.Exec(ctx, resetJobSQL, meetingID); err != nil {
		return fmt.Errorf("reset job: %w", err)
	}
	if _, err := tx.Exec(ctx, deleteTranscriptionSQL, meetingID); err != nil {
		return fmt.Errorf("delete transcription : %w", err)
	}
	if _, err := tx.Exec(ctx, deleteSummariesSQL, meetingID); err != nil {
		return fmt.Errorf("delete summaries : %w", err)
	}
	return InsertJobEvent(ctx, tx, jobID, from, string(domain.StatusCreated), reason)
}

func (r *MeetingsRepo) existMeeting(ctx context.Context, ownerID uuid.UUID, meetingID uuid.UUID) (bool, error) {
	var exists bool
	err := r.client.QueryRow(ctx, existMeetingSQL, meetingID, ownerID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check meeting exists: %w", err)
	}
	return exists, nil
}

func (r *MeetingsRepo) fileByID(ctx context.Context, meetingID uuid.UUID, fileID uuid.UUID) (domain.MeetingFile, error) {
	var file domain.MeetingFile
	err := r.client.QueryRow(ctx, fileByIDSQL, fileID, meetingID).
		Scan(&file.ID, &file.Position, &file.OriginalFileName, &file.ContentType,
			&file.SizeBytes, &file.Checksum, &file.StorageKey, &file.CreatedAt)
	if err != nil {
		return domain.MeetingFile{}, fmt.Errorf("check file exists: %w", err)
	}
	file.MeetingID = meetingID
	return file, nil
}

func (r *MeetingsRepo) jobStatus(ctx context.Context, meetingID uuid.UUID) (string, error) {
	var status string
	err := r.client.QueryRow(ctx, jobStatusSQL, meetingID).Scan(&status)
	if err != nil {
		return "", fmt.Errorf("check job status: %w", err)
	}
	return status, nil
}
