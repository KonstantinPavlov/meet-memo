package catalog

import (
	"context"
	"errors"
	"strings"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/KonstantinPavlov/meet-memo/internal/pg"
	"github.com/google/uuid"
)

const defaultMaxAttempts = 3

type PgMeetingService struct {
	store        filestore.Store
	usersRepo    *pg.UsersRepo
	meetingsRepo *pg.MeetingsRepo
	log          *logger.Logger
	maxAttempts  int
}

func NewPgMeetingService(
	store filestore.Store,
	client pg.PgClient,
	log *logger.Logger,
) *PgMeetingService {

	return &PgMeetingService{
		store:        store,
		usersRepo:    pg.NewUsersRepo(client, log),
		meetingsRepo: pg.NewMeetingsRepo(client, log),
		log:          log,
		maxAttempts:  defaultMaxAttempts,
	}
}

func (s *PgMeetingService) Me(ctx context.Context, id identity.Identity) (domain.User, error) {
	return s.usersRepo.Ensure(ctx, id)
}

func (s *PgMeetingService) List(ctx context.Context, id identity.Identity, page Page) ([]domain.Meeting, error) {
	user, err := s.usersRepo.Ensure(ctx, id)
	if err != nil {
		return nil, err
	}

	limit := page.Limit
	if limit <= 0 {
		limit = 50
	}

	items, err := s.meetingsRepo.List(ctx, user.ID, limit, page.Offset)
	if err != nil {
		return nil, err
	}

	res := make([]domain.Meeting, 0, len(items))
	for _, item := range items {
		meetingID, err := uuid.Parse(item.MeetingID)
		if err != nil {
			return nil, err
		}
		res = append(res, domain.Meeting{
			ID:        meetingID,
			OwnerID:   user.ID,
			Title:     item.Title,
			Status:    item.Status,
			Summary:   item.Summary,
			CreatedAt: item.CreatedAt,
		})
	}
	return res, nil
}

func (s *PgMeetingService) Get(ctx context.Context, id identity.Identity, meetingID uuid.UUID) (domain.Meeting, error) {
	user, err := s.usersRepo.Ensure(ctx, id)
	if err != nil {
		return domain.Meeting{}, err
	}

	meeting, err := s.meetingsRepo.Get(ctx, user.ID, meetingID)
	if err != nil {
		return domain.Meeting{}, err
	}

	if statusView, err := s.meetingsRepo.Status(ctx, user.ID, meetingID); err == nil {
		meeting.Status = statusView.Status
		meeting.StatusChangedAt = statusView.StatusChangedAt
		meeting.ErrorCode = statusView.ErrorCode
		meeting.ErrorText = statusView.ErrorText
	} else if !isNotFound(err) {
		return domain.Meeting{}, err
	}
	if summaryResp, err := s.meetingsRepo.Summary(ctx, user.ID, meetingID); err == nil {
		meeting.Summary = summaryResp.Text
	} else if !isNotFound(err) {
		return domain.Meeting{}, err
	}
	if transcriptResp, err := s.meetingsRepo.Transcript(ctx, user.ID, meetingID); err == nil {
		meeting.Transcript = transcriptResp.Text
	} else if !isNotFound(err) {
		return domain.Meeting{}, err
	}

	return meeting, nil
}

func isNotFound(err error) bool {
	var fault *api.Fault
	return errors.As(err, &fault) && fault.Code == "not_found"
}

func (s *PgMeetingService) Create(ctx context.Context, id identity.Identity, upload Upload) (domain.Meeting, error) {
	user, err := s.usersRepo.Ensure(ctx, id)
	if err != nil {
		return domain.Meeting{}, err
	}

	meetingID := uuid.New()
	fileID := uuid.New()
	storageKey := buildStorageKey(fileID, upload.Filename)

	checksum, writtenSize, err := saveFileToStore(ctx, s.store, storageKey, upload)
	if err != nil {
		return domain.Meeting{}, err
	}

	title := upload.Title
	if title == "" {
		title = upload.Filename
	}

	pos := upload.Part
	if pos < 0 {
		pos = 0
	}

	newMeeting := domain.NewMeeting{
		ID:          meetingID,
		OwnerID:     user.ID,
		Title:       title,
		MaxAttempts: s.maxAttempts,
		File: domain.NewFile{
			ID:               fileID,
			Position:         pos,
			OriginalFileName: upload.Filename,
			ContentType:      upload.ContentType,
			SizeBytes:        writtenSize,
			Checksum:         checksum,
			StorageKey:       storageKey,
		},
	}

	meeting, err := s.meetingsRepo.Create(ctx, newMeeting)
	if err != nil {
		compensateDelete(ctx, s.store, s.log, storageKey)
		return domain.Meeting{}, err
	}

	meeting.Status = string(domain.StatusCreated)
	return meeting, nil
}

func (s *PgMeetingService) Add(ctx context.Context, id identity.Identity, meetingID uuid.UUID, upload Upload) (domain.Meeting, domain.MeetingFile, error) {
	user, err := s.usersRepo.Ensure(ctx, id)
	if err != nil {
		return domain.Meeting{}, domain.MeetingFile{}, err
	}

	existing, err := s.meetingsRepo.Get(ctx, user.ID, meetingID)
	if err != nil {
		return domain.Meeting{}, domain.MeetingFile{}, err
	}
	if err := validateUploadConstraints(existing.Files, upload.Checksum, upload.Part); err != nil {
		return domain.Meeting{}, domain.MeetingFile{}, err
	}

	fileID := uuid.New()
	storageKey := buildStorageKey(fileID, upload.Filename)

	checksum, writtenSize, err := saveFileToStore(ctx, s.store, storageKey, upload)
	if err != nil {
		return domain.Meeting{}, domain.MeetingFile{}, err
	}

	newFile := domain.NewFile{
		ID:               fileID,
		Position:         upload.Part,
		OriginalFileName: upload.Filename,
		ContentType:      upload.ContentType,
		SizeBytes:        writtenSize,
		Checksum:         checksum,
		StorageKey:       storageKey,
	}

	added, err := s.meetingsRepo.AddFile(ctx, user.ID, meetingID, newFile)
	if err != nil {
		compensateDelete(ctx, s.store, s.log, storageKey)
		return domain.Meeting{}, domain.MeetingFile{}, err
	}
	meeting, err := s.Get(ctx, id, meetingID)
	if err != nil {
		return domain.Meeting{}, domain.MeetingFile{}, err
	}

	return meeting, added, nil
}

func (s *PgMeetingService) Retry(ctx context.Context, id identity.Identity, meetingID uuid.UUID) error {
	user, err := s.usersRepo.Ensure(ctx, id)
	if err != nil {
		return err
	}
	return s.meetingsRepo.Retry(ctx, user.ID, meetingID)
}

func (s *PgMeetingService) Delete(ctx context.Context, id identity.Identity, meetingID uuid.UUID) error {
	user, err := s.usersRepo.Ensure(ctx, id)
	if err != nil {
		return err
	}

	keys, err := s.meetingsRepo.Delete(ctx, user.ID, meetingID)
	if err != nil {
		return err
	}

	for _, key := range keys {
		compensateDelete(ctx, s.store, s.log, key)
	}
	return nil
}

func (s *PgMeetingService) Find(ctx context.Context, id identity.Identity, query string, limit int) ([]domain.Meeting, error) {
	user, err := s.usersRepo.Ensure(ctx, id)
	if err != nil {
		return nil, err
	}

	if limit <= 0 {
		limit = 50
	}

	q := strings.TrimSpace(query)
	var items []api.Found
	if q == "" {
		items, err = s.meetingsRepo.Recent(ctx, user.ID, nil, limit)
	} else {
		items, err = s.meetingsRepo.Find(ctx, user.ID, q, limit)
	}
	if err != nil {
		return nil, err
	}

	res := make([]domain.Meeting, 0, len(items))
	for _, item := range items {
		meetingID, err := uuid.Parse(item.MeetingID)
		if err != nil {
			return nil, err
		}
		res = append(res, domain.Meeting{
			ID:        meetingID,
			OwnerID:   user.ID,
			Title:     item.Title,
			Status:    item.Status,
			Summary:   item.Snippet,
			CreatedAt: item.CreatedAt,
		})
	}
	return res, nil
}
