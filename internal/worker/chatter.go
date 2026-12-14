package worker

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/auth"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/llm"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/KonstantinPavlov/meet-memo/internal/pg"
	"github.com/google/uuid"
	"github.com/labstack/echo/v5"
)

const chatHistoryLimit = 10

type Chatter struct {
	Users    *pg.UsersRepo
	Chats    *pg.ChatRepo
	Meetings MeetingSource
	LLM      llm.LLM
	Log      *logger.Logger
}

func (h *Chatter) Chat(c *echo.Context) error {
	id, ok := identity.From(c.Request().Context())
	if !ok {
		return h.writeError(c, auth.ErrUnautorized)
	}

	var request api.ChatRequest
	if err := json.NewDecoder(c.Request().Body).Decode(&request); err != nil {
		return h.writeError(c, &api.Fault{Code: "invalid_argument", Message: "invalid request body"})
	}
	meetingID, err := uuid.Parse(request.MeetingID)
	if err != nil {
		return h.writeError(c, &api.Fault{Code: "invalid_argument", Message: "meeting_id is required"})
	}
	question := strings.TrimSpace(request.Question)
	if question == "" {
		return h.writeError(c, &api.Fault{Code: "invalid_argument", Message: "question is required"})
	}
	ctx := c.Request().Context()
	user, err := h.Users.Ensure(ctx, id)
	if err != nil {
		return h.writeError(c, err)
	}

	transcript, err := h.Meetings.Transcript(ctx, user.ID, meetingID)
	if err != nil {
		return h.writeError(c, err)
	}

	summary, err := h.Meetings.Summary(ctx, user.ID, meetingID)
	if err != nil {
		return h.writeError(c, err)
	}

	meeting, err := h.Meetings.Get(ctx, user.ID, meetingID)
	if err != nil {
		return h.writeError(c, err)
	}

	material := llm.Material{
		MeetingID:  meetingID,
		Title:      meeting.Title,
		Transcript: transcript.Text,
		Summary:    summary.Text,
	}

	history, err := h.Chats.History(ctx, user.ID, meetingID, chatHistoryLimit)
	if err != nil {
		return h.writeError(c, err)
	}
	messages := make([]llm.Message, 0, len(history))
	for i := len(history) - 1; i >= 0; i-- {
		messages = append(messages, llm.Message{Role: history[i].Role, Content: history[i].Content})
	}

	h.Log.Info("chat request", "meeting_id", meetingID, "user_id", user.ID, "chars", len(question), "history", len(messages))
	answer, err := h.LLM.Answer(ctx, question, []llm.Material{material}, messages)
	if err != nil {
		h.Log.Error("chat failed", "meeting_id", meetingID, "user_id", user.ID, "err", err)
		return h.writeError(c, err)
	}
	h.Log.Info("chat response", "meeting_id", meetingID, "user_id", user.ID, "chars", len(answer.Text))

	if err := h.Chats.Save(ctx, user.ID, meetingID, "user", question); err != nil {
		return h.writeError(c, err)
	}
	if err := h.Chats.Save(ctx, user.ID, meetingID, "assistant", answer.Text); err != nil {
		return h.writeError(c, err)
	}

	return c.JSON(http.StatusOK, api.Answer{
		Answer:  answer.Text,
		Sources: []string{meetingID.String()},
	})
}

func (h *Chatter) writeError(c *echo.Context, err error) error {
	var fault *api.Fault
	status, code, message := http.StatusInternalServerError, "internal", "internal error"
	switch {
	case errors.As(err, &fault):
		status, code, message = fault.Status(), fault.Code, fault.Message
	case errors.Is(err, auth.ErrUnautorized):
		status, code, message = http.StatusUnauthorized, "unauthorized", "not authorized"
	default:
		h.Log.Error("chat error", "err", err)
	}
	c.Response().Header().Set("Content-Type", "application/json")
	return c.JSON(status, api.ErrorBody{
		Error: api.ErrorDetail{Code: code, Message: message},
	})
}
