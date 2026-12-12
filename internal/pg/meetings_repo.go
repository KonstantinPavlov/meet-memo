package pg

import (
	"context"
	"errors"
	"fmt"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type MeetingsRepo struct {
	client PgClient
	log    *logger.Logger
}

const (
	listSQL = `
		SELECT m.id, m.title, m.created_at, j.status, coalesce(s.text, '')
		FROM meet_memo.meetings m 
		JOIN meet_memo.processing_jobs j ON j.meeting_id = m.id
		LEFT JOIN meet_memo.summaries s ON s.meeting_id = m.id
		WHERE m.owner_id = $1
		ORDER BY m.created_at DESC, m.id
		LIMIT $2 OFFSET $3`

	getMeetingSQL = `
		SELECT m.id, m.owner_id, m.title, m.created_at 
		FROM meet_memo.meetings m 
		WHERE m.id = $1 AND m.owner_id = $2`

	getFilesSQL = `
		SELECT id, position, original_filename, content_type, size_bytes,
			checksum_sha256, storage_key, created_at
		FROM meet_memo.meeting_files
		WHERE meeting_id = $1
		ORDER BY position`

	statusSQL = `
		SELECT j.meeting_id, j.status, j.created_at, j.status_changed_at,
			coalesce(j.last_error_code, ''), coalesce(j.last_error_text, '')
		FROM meet_memo.processing_jobs j
		JOIN meet_memo.meetings m ON m.id = j.meeting_id 
		WHERE m.id = $1 AND m.owner_id = $2`

	transcriptSQL = `
		SELECT t.meeting_id, coalesce(string_agg(t.text, E'\n\n' ORDER BY t.position), '')
		FROM meet_memo.transcriptions t
		JOIN meet_memo.meetings m ON m.id = t.meeting_id 
		WHERE t.meeting_id = $1 AND m.owner_id = $2
		GROUP BY t.meeting_id`

	summarySQL = `
		SELECT s.meeting_id, s.text
		FROM meet_memo.summaries s
		JOIN meet_memo.meetings m ON m.id = s.meeting_id 
		WHERE s.meeting_id = $1 AND m.owner_id = $2`

	transcribedFileIDsSQL = `
		SELECT file_id 
		FROM meet_memo.transcriptions 
		WHERE meeting_id = $1`

	recentSQL = `
		SELECT m.id, m.title, m.created_at, j.status, left(coalesce(s.text, ''), 400)
		FROM meet_memo.meetings m
		JOIN meet_memo.processing_jobs j ON j.meeting_id = m.id
		LEFT JOIN meet_memo.summaries s ON s.meeting_id = m.id
		WHERE m.owner_id = $1 AND (cardinality($2::text[]) = 0 OR j.status = ANY($2))
		ORDER BY m.created_at DESC, m.id
		LIMIT $3`

	findSQL = `
		WITH q AS (SELECT websearch_to_tsquery('russian', $2) AS query),
		sources AS (
			SELECT m.id AS meeting_id, m.created_at,
				to_tsvector('russian', replace(replace(m.title, '_', ' '), '.', ' ')) AS vector,
				m.title AS text,
				m.title ILIKE '%' || $2 || '%' AS title_match
			FROM meet_memo.meetings m WHERE m.owner_id = $1
			UNION ALL
			SELECT t.meeting_id, NULL::timestamptz, t.search_vector, t.text, false
			FROM meet_memo.transcriptions t
			JOIN meet_memo.meetings m ON m.id = t.meeting_id WHERE m.owner_id = $1
			UNION ALL 
			SELECT s.meeting_id, NULL::timestamptz, s.search_vector, s.text, false
			FROM meet_memo.summaries s
			JOIN meet_memo.meetings m ON m.id = s.meeting_id WHERE m.owner_id = $1
		),
		hits AS (
			SELECT m.id, m.title, m.created_at, j.status,
				CASE WHEN src.title_match THEN 1.0 ELSE ts_rank(src.vector, q.query) END AS rank,
				CASE 
					WHEN src.title_match THEN coalesce(left(sm.text, 200), m.title)
					ELSE ts_headline('russian', src.text, q.query, 'StartSel="",StopSel="",MaxFragments=1,MaxWords=25,MinWords=1')
				END AS snippet
			FROM sources src 
			JOIN meet_memo.meetings m ON m.id = src.meeting_id
			JOIN meet_memo.processing_jobs j ON j.meeting_id = m.id
			LEFT JOIN meet_memo.summaries sm ON sm.meeting_id = m.id
			CROSS JOIN q
			WHERE src.title_match OR (src.vector @@ q.query)
		),
		best AS (
			SELECT DISTINCT ON (id) id, title, created_at, status, snippet, rank
			FROM hits ORDER BY id, rank DESC
		)
		SELECT id, title, created_at, status, snippet FROM best
		ORDER BY rank DESC, created_at DESC, id 
		LIMIT $3`
)

func NewMeetingsRepo(client PgClient, l *logger.Logger) *MeetingsRepo {
	return &MeetingsRepo{client: client, log: l}
}

func (r *MeetingsRepo) List(ctx context.Context, ownerID uuid.UUID, limit, offset int) ([]api.ListItem, error) {
	return retryRead(ctx, r.log, func(ctx context.Context) ([]api.ListItem, error) {
		rows, err := r.client.Query(ctx, listSQL, ownerID, limit, offset)
		if err != nil {
			return nil, fmt.Errorf("list meetings: %w", err)
		}
		defer rows.Close()
		items := make([]api.ListItem, 0)
		for rows.Next() {
			var item api.ListItem
			if err := rows.Scan(&item.MeetingID, &item.Title, &item.CreatedAt, &item.Status, &item.Summary); err != nil {
				return nil, fmt.Errorf("scan meeting: %w", err)
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate meetings: %w", err)
		}
		return items, nil
	})
}

func (r *MeetingsRepo) Get(ctx context.Context, ownerID, meetingID uuid.UUID) (domain.Meeting, error) {
	return retryRead(ctx, r.log, func(ctx context.Context) (domain.Meeting, error) {
		var meeting domain.Meeting
		err := r.client.QueryRow(ctx, getMeetingSQL, meetingID, ownerID).
			Scan(&meeting.ID, &meeting.OwnerID, &meeting.Title, &meeting.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Meeting{}, api.NotFound()
		}
		if err != nil {
			return domain.Meeting{}, fmt.Errorf("get meeting: %w", err)
		}

		rows, err := r.client.Query(ctx, getFilesSQL, meetingID)
		if err != nil {
			return domain.Meeting{}, fmt.Errorf("get files: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var file domain.MeetingFile
			err := rows.Scan(&file.ID, &file.Position, &file.OriginalFileName, &file.ContentType,
				&file.SizeBytes, &file.Checksum, &file.StorageKey, &file.CreatedAt)
			if err != nil {
				return domain.Meeting{}, fmt.Errorf("scan files: %w", err)
			}
			file.MeetingID = meetingID
			meeting.Files = append(meeting.Files, file)
		}
		if err := rows.Err(); err != nil {
			return domain.Meeting{}, fmt.Errorf("iterate files: %w", err)
		}
		return meeting, nil
	})
}

func (r *MeetingsRepo) Status(ctx context.Context, ownerID, meetingID uuid.UUID) (api.StatusView, error) {
	return retryRead(ctx, r.log, func(ctx context.Context) (api.StatusView, error) {
		var view api.StatusView
		err := r.client.QueryRow(ctx, statusSQL, meetingID, ownerID).
			Scan(&view.MeetingID, &view.Status, &view.CreatedAt, &view.StatusChangedAt, &view.ErrorCode, &view.ErrorText)
		if errors.Is(err, pgx.ErrNoRows) {
			return api.StatusView{}, api.NotFound()
		}
		if err != nil {
			return api.StatusView{}, fmt.Errorf("get status: %w", err)
		}
		return view, nil
	})
}

func (r *MeetingsRepo) Transcript(ctx context.Context, ownerID, meetingID uuid.UUID) (api.TextResponse, error) {
	var resp api.TextResponse
	err := r.client.QueryRow(ctx, transcriptSQL, meetingID, ownerID).
		Scan(&resp.MeetingID, &resp.Text)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.TextResponse{}, api.NotFound()
	}
	if err != nil {
		return api.TextResponse{}, fmt.Errorf("get transcript: %w", err)
	}
	return resp, nil
}

func (r *MeetingsRepo) Summary(ctx context.Context, ownerID, meetingID uuid.UUID) (api.TextResponse, error) {
	var resp api.TextResponse
	err := r.client.QueryRow(ctx, summarySQL, meetingID, ownerID).
		Scan(&resp.MeetingID, &resp.Text)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.TextResponse{}, api.NotFound()
	}
	if err != nil {
		return api.TextResponse{}, fmt.Errorf("get summary: %w", err)
	}
	return resp, nil
}

func (r *MeetingsRepo) TranscribedFileIDs(ctx context.Context, meetingID uuid.UUID) (map[uuid.UUID]struct{}, error) {
	return retryRead(ctx, r.log, func(ctx context.Context) (map[uuid.UUID]struct{}, error) {
		rows, err := r.client.Query(ctx, transcribedFileIDsSQL, meetingID)
		if err != nil {
			return nil, fmt.Errorf("transcribed file ids: %w", err)
		}
		defer rows.Close()
		ids := make(map[uuid.UUID]struct{})
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return nil, fmt.Errorf("scan transcribed file ids: %w", err)
			}
			ids[id] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate transcribed file ids: %w", err)
		}
		return ids, nil
	})
}

func (r *MeetingsRepo) Recent(ctx context.Context, ownerID uuid.UUID, statuses []domain.Status, limit int) ([]api.Found, error) {
	raw := make([]string, 0, len(statuses))
	for _, status := range statuses {
		raw = append(raw, string(status))
	}
	return retryRead(ctx, r.log, func(ctx context.Context) ([]api.Found, error) {
		rows, err := r.client.Query(ctx, recentSQL, ownerID, raw, limit)
		if err != nil {
			return nil, fmt.Errorf("recent meetings: %w", err)
		}
		defer rows.Close()
		found := make([]api.Found, 0)
		for rows.Next() {
			var item api.Found
			if err := rows.Scan(&item.MeetingID, &item.Title, &item.CreatedAt, &item.Status, &item.Snippet); err != nil {
				return nil, fmt.Errorf("scan recent meeting: %w", err)
			}
			found = append(found, item)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate recent meetings: %w", err)
		}
		return found, nil
	})
}

func (r *MeetingsRepo) Find(ctx context.Context, ownerID uuid.UUID, query string, limit int) ([]api.Found, error) {
	return retryRead(ctx, r.log, func(ctx context.Context) ([]api.Found, error) {
		rows, err := r.client.Query(ctx, findSQL, ownerID, query, limit)
		if err != nil {
			return nil, fmt.Errorf("find meetings: %w", err)
		}
		defer rows.Close()
		found := make([]api.Found, 0)
		for rows.Next() {
			var item api.Found
			if err := rows.Scan(&item.MeetingID, &item.Title, &item.CreatedAt, &item.Status, &item.Snippet); err != nil {
				return nil, fmt.Errorf("scan found meeting: %w", err)
			}
			found = append(found, item)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate found meetings: %w", err)
		}
		return found, nil
	})
}
