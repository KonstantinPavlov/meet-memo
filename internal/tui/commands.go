package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"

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
		transcript string
	}
	foundLoadedMsg struct {
		query string
		items []api.Found
	}
	meetingCreatedMsg struct{ resp api.CreatedResponse }
	fileAddedMsg      struct{ resp api.AddFileResponse }
	errMsg            struct{ err error }
)

func cmdLoadMe(c *client.Client) tea.Cmd {
	return func() tea.Msg {
		u, err := c.Me(context.Background())
		if err != nil {
			return userErrMsg{err: err}
		}
		return userLoadedMsg{user: u}
	}
}

func cmdLoadList(c *client.Client, limit, offset int) tea.Cmd {
	return func() tea.Msg {
		items, err := c.List(context.Background(), limit, offset)
		if err != nil {
			return errMsg{err: err}
		}
		return listLoadedMsg{items: items}
	}
}

func cmdLoadDetails(c *client.Client, id string) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		card, err := c.Get(ctx, id)
		if err != nil {
			return errMsg{err: err}
		}
		transcript, err := c.Transcript(ctx, id)
		if err != nil {
			transcript = ""
		}
		return cardLoadedMsg{card: card, transcript: transcript}
	}
}

func cmdFind(c *client.Client, query string) tea.Cmd {
	return func() tea.Msg {
		items, err := c.Find(context.Background(), query)
		if err != nil {
			return errMsg{err: err}
		}
		return foundLoadedMsg{query: query, items: items}
	}
}

func cmdCreateMeeting(c *client.Client, filePath, title string) tea.Cmd {
	return func() tea.Msg {
		resolved := expandHome(filePath)
		resp, err := c.Create(context.Background(), resolved, title)
		if err != nil {
			return errMsg{err: err}
		}
		return meetingCreatedMsg{resp: resp}
	}
}

func cmdAddFile(c *client.Client, meetingID, filePath string, part int) tea.Cmd {
	return func() tea.Msg {
		resolved := expandHome(filePath)
		resp, err := c.AddFile(context.Background(), meetingID, resolved, part)
		if err != nil {
			return errMsg{err: err}
		}
		return fileAddedMsg{resp: resp}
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