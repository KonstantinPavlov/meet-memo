package catalog

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/auth"
	"github.com/KonstantinPavlov/meet-memo/internal/client"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
)

type Limits struct {
	MaxUploadBytes   int64
	MaxChatBodyBytes int64
}

const (
	defaultListLimit = 20
	maxListLimit     = 100
)

type handler struct {
	service MeetingService
	worker  *client.WorkerClient
	log     *logger.Logger
	limits  Limits
}

func identityFrom(c *echo.Context) (identity.Identity, bool) {
	return identity.From(c.Request().Context())
}

func intParam(c *echo.Context, name string, fallback int) (int, error) {
	raw := c.QueryParam(name)
	if raw == "" {
		return fallback, nil
	}
	value, errr := strconv.Atoi(raw)
	if errr != nil || value < 0 {
		return 0, &client.Error{Status: 400, Detail: api.ErrorDetail{Code: "invalid_argument", Message: "invalud parameter " + name}}
	}
	return value, nil
}

func meetingIDFrom(c *echo.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return uuid.Nil, api.NotFound()
	}
	return id, nil
}

func (h *handler) me(c *echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return writeError(c, auth.ErrUnautorized)
	}
	user, err := h.service.Me(c.Request().Context(), identity)
	if err != nil {
		return writeError(c, err)
	}

	return c.JSON(http.StatusOK, api.User{
		UserID:      user.ID.String(),
		Source:      user.Source,
		ExternalID:  user.ExternalID,
		DisplayName: user.DisplayName,
		CreatedAt:   user.CreatedAt,
	})
}

func (h *handler) list(c *echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return writeError(c, auth.ErrUnautorized)
	}
	limit, err := intParam(c, "limit", defaultListLimit)
	if err != nil {
		return writeError(c, err)
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	offset, err := intParam(c, "offset", 0)
	if err != nil {
		return writeError(c, err)
	}
	items, err := h.service.List(c.Request().Context(), identity, Page{Limit: limit, Offset: offset})
	if err != nil {
		return writeError(c, err)
	}

	out := make([]api.ListItem, 0, len(items))
	for _, item := range items {
		out = append(out, api.ListItem{
			MeetingID: item.ID.String(),
			Title:     item.Title,
			Status:    item.Status,
			Summary:   item.Summary,
			CreatedAt: item.CreatedAt,
		})
	}
	return c.JSON(http.StatusOK, api.ListResponse{Items: out})
}

func (h *handler) getMeeting(c *echo.Context) (*domain.Meeting, error) {
	identity, ok := identityFrom(c)
	if !ok {
		return nil, auth.ErrUnautorized
	}
	meetingID, err := meetingIDFrom(c)
	if err != nil {
		return nil, err
	}
	meeting, err := h.service.Get(c.Request().Context(), identity, meetingID)
	if err != nil {
		return nil, err
	}
	return &meeting, nil
}

func (h *handler) get(c *echo.Context) error {
	meeting, err := h.getMeeting(c)
	if err != nil {
		return writeError(c, err)
	}

	files := make([]api.MeetingFile, 0, len(meeting.Files))
	for _, file := range meeting.Files {
		files = append(files,
			api.MeetingFile{
				FileID:    file.ID.String(),
				Position:  file.Position,
				Filename:  file.OriginalFileName,
				SizeBytes: file.SizeBytes,
			})
	}
	return c.JSON(http.StatusOK, api.MeetingCard{
		MeetingID: meeting.ID.String(),
		Title:     meeting.Title,
		Status:    meeting.Status,
		CreatedAt: meeting.CreatedAt,
		Files:     files,
		Summary:   &meeting.Summary,
	})
}

func (h *handler) status(c *echo.Context) error {
	meeting, err := h.getMeeting(c)
	if err != nil {
		return writeError(c, err)
	}
	return c.JSON(http.StatusOK, api.StatusView{
		MeetingID:       meeting.ID.String(),
		Status:          meeting.Status,
		CreatedAt:       meeting.CreatedAt,
		StatusChangedAt: meeting.StatusChangedAt,
		ErrorCode:       meeting.ErrorCode,
		ErrorText:       meeting.ErrorText,
	})
}

func (h *handler) transcript(c *echo.Context) error {
	meeting, err := h.getMeeting(c)
	if err != nil {
		return writeError(c, err)
	}

	return c.JSON(http.StatusOK, api.TextResponse{
		MeetingID: meeting.ID.String(),
		Text:      meeting.Transcript,
	})
}

func (h *handler) summary(c *echo.Context) error {
	meeting, err := h.getMeeting(c)
	if err != nil {
		return writeError(c, err)
	}
	return c.JSON(http.StatusOK, api.TextResponse{
		MeetingID: meeting.ID.String(),
		Text:      meeting.Summary,
	})
}

func (h *handler) create(c *echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return writeError(c, auth.ErrUnautorized)
	}
	r := c.Request()
	r.Body = http.MaxBytesReader(c.Response(), r.Body, h.limits.MaxUploadBytes)

	upload, err := createUpload(r, h.limits.MaxUploadBytes)
	if err != nil {
		return writeError(c, err)
	}
	meeting, err := h.service.Create(c.Request().Context(), identity, upload)
	if err != nil {
		return writeError(c, err)
	}

	resp := api.CreatedResponse{
		MeetingID: meeting.ID.String(),
		Status:    meeting.Status,
	}
	if len(meeting.Files) > 0 {
		file := meeting.Files[0]
		resp.FileID = file.ID.String()
		resp.Position = file.Position
		h.log.Info("meeting created", "meeting_id", resp.MeetingID, "file_id", resp.FileID, "file", file.OriginalFileName, "size_bytes", file.SizeBytes)
	} else {
		h.log.Info("meeting created", "meeting_id", resp.MeetingID)
	}
	return c.JSON(http.StatusCreated, resp)
}

func (h *handler) add(c *echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return writeError(c, auth.ErrUnautorized)
	}
	r := c.Request()
	r.Body = http.MaxBytesReader(c.Response(), r.Body, h.limits.MaxUploadBytes)

	upload, err := createUpload(r, h.limits.MaxUploadBytes)
	if err != nil {
		return writeError(c, err)
	}
	meetingID, err := meetingIDFrom(c)
	if err != nil {
		return writeError(c, err)
	}
	meeting, err := h.service.Add(c.Request().Context(), identity, meetingID, upload)
	if err != nil {
		return writeError(c, err)
	}

	resp := api.AddFileResponse{
		MeetingID: meeting.ID.String(),
	}
	var added *domain.MeetingFile
	for i := range meeting.Files {
		file := meeting.Files[i]
		if added == nil || file.CreatedAt.After(added.CreatedAt) {
			added = &file
		}
	}
	if added != nil {
		resp.FileID = added.ID.String()
		resp.Position = added.Position
		h.log.Info("file added", "meeting_id", resp.MeetingID, "file_id", resp.FileID, "file", added.OriginalFileName, "size_bytes", added.SizeBytes)
	} else {
		h.log.Info("file added", "meeting_id", resp.MeetingID)
	}
	return c.JSON(http.StatusCreated, resp)
}

func (h *handler) retry(c *echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return writeError(c, auth.ErrUnautorized)
	}
	meetingID, err := meetingIDFrom(c)
	if err != nil {
		return writeError(c, err)
	}
	err = h.service.Retry(c.Request().Context(), identity, meetingID)
	if err != nil {
		return writeError(c, err)
	}
	h.log.Info("meeting retry", "meeting_id", meetingID)
	return c.NoContent(http.StatusAccepted)
}

func (h *handler) delete(c *echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return writeError(c, auth.ErrUnautorized)
	}
	meetingID, err := meetingIDFrom(c)
	if err != nil {
		return writeError(c, err)
	}
	err = h.service.Delete(c.Request().Context(), identity, meetingID)
	if err != nil {
		return writeError(c, err)
	}
	h.log.Info("meeting deleted", "meeting_id", meetingID)
	return c.NoContent(http.StatusAccepted)
}

func (h *handler) search(c *echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return writeError(c, auth.ErrUnautorized)
	}
	query := c.QueryParam("q")
	meetings, err := h.service.Find(c.Request().Context(), identity, query, 0)
	if err != nil {
		return writeError(c, err)
	}

	found := make([]api.Found, 0, len(meetings))
	for _, meeting := range meetings {
		found = append(found, api.Found{
			MeetingID: meeting.ID.String(),
			Title:     meeting.Title,
			Status:    meeting.Status,
			CreatedAt: meeting.CreatedAt,
			Snippet:   meeting.Summary,
		})
	}
	resp := api.FindResponse{Items: found}
	return c.JSON(http.StatusOK, resp)
}

func (h *handler) chat(c *echo.Context) error {
	identity, ok := identityFrom(c)
	if !ok {
		return writeError(c, auth.ErrUnautorized)
	}
	r := c.Request()
	r.Body = http.MaxBytesReader(c.Response(), r.Body, h.limits.MaxChatBodyBytes)
	var request api.ChatRequest

	if err := json.NewDecoder(c.Request().Body).Decode(&request); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return writeError(c, &client.Error{Status: http.StatusRequestEntityTooLarge, Detail: api.ErrorDetail{Code: "payload_too_large", Message: "chat body too large"}})
		}
		return writeError(c, &api.Fault{Code: "invalid_argument", Message: "invalid request body"})
	}
	meetingID, err := uuid.Parse(request.MeetingID)
	if err != nil {
		return writeError(c, &api.Fault{Code: "invalid_argument", Message: "meeting_id is required"})
	}
	question := strings.TrimSpace(request.Question)
	if question == "" {
		return writeError(c, &api.Fault{Code: "invalid_argument", Message: "question is required"})
	}

	meeting, err := h.service.Get(c.Request().Context(), identity, meetingID)
	if err != nil {
		return writeError(c, err)
	}

	if meeting.Status != string(domain.StatusCompleted) {
		return writeError(c, api.Conflict("not_ready", "meeting is not processed yet", nil))
	}

	answer, err := h.worker.Ask(c.Request().Context(), identity, meetingID.String(), question)
	if err != nil {
		return writeError(c, err)
	}
	h.log.Info("chat answered", "meeting_id", meetingID)
	return c.JSON(http.StatusOK, answer)
}
