package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/client"
	tea "github.com/charmbracelet/bubbletea"
)

type (
	userLoadedMsg struct{ user api.User }
	userErrMsg    struct{ err error }
	listLoadedMsg struct{ items []api.ListItem }
	cardLoadedMsg struct {
		card       api.MeetingCard
		status     *api.StatusView
		transcript string
		silent     bool
	}
	foundLoadedMsg struct {
		query string
		items []api.Found
	}
	meetingCreatedMsg struct{ resp api.CreatedResponse }
	fileAddedMsg      struct{ resp api.AddFileResponse }
	retriedMsg        struct{ meetingID string }
	deletedMsg        struct{ meetingID string }
	answerMsg         struct {
		meetingID string
		answer    string
	}
	pollTickMsg struct{}
	errMsg      struct{ err error }
)

func cmdPollTick() tea.Cmd {
	return tea.Tick(1500*time.Millisecond, func(time.Time) tea.Msg {
		return pollTickMsg{}
	})
}

func cmdLoadMe(c client.API) tea.Cmd {
	return func() tea.Msg {
		u, err := c.Me(context.Background())
		if err != nil {
			return userErrMsg{err: err}
		}
		return userLoadedMsg{user: u}
	}
}

func cmdLoadList(c client.API, limit, offset int) tea.Cmd {
	return func() tea.Msg {
		items, err := c.List(context.Background(), limit, offset)
		if err != nil {
			return errMsg{err: err}
		}
		return listLoadedMsg{items: items}
	}
}

func cmdLoadDetails(c client.API, id string) tea.Cmd {
	return loadDetails(c, id, false)
}

func cmdPollDetails(c client.API, id string) tea.Cmd {
	return loadDetails(c, id, true)
}

func loadDetails(c client.API, id string, silent bool) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		card, err := c.Get(ctx, id)
		if err != nil {
			if silent {
				return nil
			}
			return errMsg{err: err}
		}
		var stPtr *api.StatusView
		if st, err := c.Status(ctx, id); err == nil {
			stPtr = &st
		}
		transcript, err := c.Transcript(ctx, id)
		if err != nil {
			transcript = ""
		}
		return cardLoadedMsg{
			card:       card,
			status:     stPtr,
			transcript: transcript,
			silent:     silent,
		}
	}
}

func cmdFind(c client.API, query string) tea.Cmd {
	return func() tea.Msg {
		items, err := c.Find(context.Background(), query)
		if err != nil {
			return errMsg{err: err}
		}
		return foundLoadedMsg{query: query, items: items}
	}
}

func cmdCreateMeeting(c client.API, filePath, title string) tea.Cmd {
	return func() tea.Msg {
		resolved := expandHome(filePath)
		resp, err := c.Create(context.Background(), resolved, title)
		if err != nil {
			return errMsg{err: err}
		}
		return meetingCreatedMsg{resp: resp}
	}
}

func cmdAddFile(c client.API, meetingID, filePath string, part int) tea.Cmd {
	return func() tea.Msg {
		resolved := expandHome(filePath)
		resp, err := c.AddFile(context.Background(), meetingID, resolved, part)
		if err != nil {
			return errMsg{err: err}
		}
		return fileAddedMsg{resp: resp}
	}
}

func cmdRetry(c client.API, meetingID string) tea.Cmd {
	return func() tea.Msg {
		if err := c.Retry(context.Background(), meetingID); err != nil {
			return errMsg{err: err}
		}
		return retriedMsg{meetingID: meetingID}
	}
}

func cmdDelete(c client.API, meetingID string) tea.Cmd {
	return func() tea.Msg {
		if err := c.Delete(context.Background(), meetingID); err != nil {
			return errMsg{err: err}
		}
		return deletedMsg{meetingID: meetingID}
	}
}

func cmdChat(c client.API, meetingID, question string) tea.Cmd {
	return func() tea.Msg {
		answer, err := c.Chat(context.Background(), meetingID, question)
		if err != nil {
			return errMsg{err: err}
		}
		return answerMsg{meetingID: meetingID, answer: answer.Answer}
	}
}

func expandHome(path string) string {
	path = strings.TrimSpace(path)
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}
