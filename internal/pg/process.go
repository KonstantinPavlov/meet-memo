package pg

import (
	"context"
	"errors"
	"fmt"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
			return err
		}
		return resetProcessing(ctx, tx, jobID, meetingID, status, "new file added")
	})
	if err != nil {
		return domain.MeetingFile{}, err
	}
	return file, nil
}

func (r *MeetingsRepo) Retry(ctx context.Context, ownerID, meetingID uuid.UUID) error {
	return r.client.WithTx(ctx, func(tx pgx.Tx) error {
		jobID, status, err := lockMeeting(ctx, tx, ownerID, meetingID)
		if err != nil {
			return err
		}
		if domain.Status(status) != domain.StatusFailed {
			return api.Conflict("retry_not_allowed", "only failed meeting can be retried", nil)
		}
		return resetProcessing(ctx, tx, jobID, meetingID, status, "manual retry")
	})
}

func (r *MeetingsRepo) Delete(ctx context.Context, ownerID, meetingID uuid.UUID) ([]string, error) {
	var keys []string
	err := r.client.WithTx(ctx, func(tx pgx.Tx) error {
		if _, _, err := lockMeeting(ctx, tx, ownerID, meetingID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, selectStorageKeysSQL, meetingID, ownerID)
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
