package tui

import (
	"context"
	"errors"

	"strings"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/client"
	tea "github.com/charmbracelet/bubbletea"
)

type mockClient struct {
	client.API

	meFunc         func(ctx context.Context) (api.User, error)
	listFunc       func(ctx context.Context, limit, offset int) ([]api.ListItem, error)
	getFunc        func(ctx context.Context, id string) (api.MeetingCard, error)
	createFunc     func(ctx context.Context, path, title string) (api.CreatedResponse, error)
	addFileFunc    func(ctx context.Context, meetingID, path string, part int) (api.AddFileResponse, error)
	transcriptFunc func(ctx context.Context, id string) (string, error)
	findFunc       func(ctx context.Context, keyword string) ([]api.Found, error)
	retryFunc      func(ctx context.Context, meetingID string) error
	deleteFunc     func(ctx context.Context, meetingID string) error
}

func (m *mockClient) Me(ctx context.Context) (api.User, error) {
	if m.meFunc != nil {
		return m.meFunc(ctx)
	}
	return api.User{}, nil
}

func (m *mockClient) List(ctx context.Context, limit, offset int) ([]api.ListItem, error) {
	if m.listFunc != nil {
		return m.listFunc(ctx, limit, offset)
	}
	return nil, nil
}

func (m *mockClient) Get(ctx context.Context, id string) (api.MeetingCard, error) {
	if m.getFunc != nil {
		return m.getFunc(ctx, id)
	}
	return api.MeetingCard{}, nil
}

func (m *mockClient) Create(ctx context.Context, path, title string) (api.CreatedResponse, error) {
	if m.createFunc != nil {
		return m.createFunc(ctx, path, title)
	}
	return api.CreatedResponse{}, nil
}

func (m *mockClient) AddFile(ctx context.Context, meetingID, path string, part int) (api.AddFileResponse, error) {
	if m.addFileFunc != nil {
		return m.addFileFunc(ctx, meetingID, path, part)
	}
	return api.AddFileResponse{}, nil
}

func (m *mockClient) Transcript(ctx context.Context, id string) (string, error) {
	if m.transcriptFunc != nil {
		return m.transcriptFunc(ctx, id)
	}
	return "", nil
}

func (m *mockClient) Find(ctx context.Context, keyword string) ([]api.Found, error) {
	if m.findFunc != nil {
		return m.findFunc(ctx, keyword)
	}
	return nil, nil
}

func (m *mockClient) Retry(ctx context.Context, meetingID string) error {
	if m.findFunc != nil {
		return m.retryFunc(ctx, meetingID)
	}
	return nil
}

func (m *mockClient) Delete(ctx context.Context, meetingID string) error {
	if m.findFunc != nil {
		return m.deleteFunc(ctx, meetingID)
	}
	return nil
}

func keyMsg(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
	}
}

func TestCommands_Unit(t *testing.T) {
	t.Run("cmdLoadMe_SuccessAndError", func(t *testing.T) {
		okStub := &mockClient{
			meFunc: func(context.Context) (api.User, error) {
				return api.User{DisplayName: "Alice", Source: "cli", ExternalID: "42"}, nil
			},
		}
		if res, ok := cmdLoadMe(okStub)().(userLoadedMsg); !ok || res.user.DisplayName != "Alice" {
			t.Fatalf("unexpected msg: %#v", res)
		}

		errStub := &mockClient{
			meFunc: func(context.Context) (api.User, error) {
				return api.User{}, errors.New("unauthorized")
			},
		}
		if _, ok := cmdLoadMe(errStub)().(userErrMsg); !ok {
			t.Fatal("expected userErrMsg on error")
		}
	})

	t.Run("cmdLoadList_SuccessAndError", func(t *testing.T) {
		okStub := &mockClient{
			listFunc: func(_ context.Context, limit, offset int) ([]api.ListItem, error) {
				if limit != 50 || offset != 0 {
					t.Errorf("unexpected pagination: limit=%d offset=%d", limit, offset)
				}
				return []api.ListItem{{MeetingID: "m-1", Title: "Sync"}}, nil
			},
		}
		res, ok := cmdLoadList(okStub, 50, 0)().(listLoadedMsg)
		if !ok || len(res.items) != 1 || res.items[0].MeetingID != "m-1" {
			t.Fatalf("unexpected list msg: %#v", res)
		}

		errStub := &mockClient{
			listFunc: func(context.Context, int, int) ([]api.ListItem, error) {
				return nil, errors.New("network failure")
			},
		}
		if _, ok := cmdLoadList(errStub, 50, 0)().(errMsg); !ok {
			t.Fatal("expected errMsg on list error")
		}
	})

	t.Run("cmdLoadDetails_IgnoresMissingTranscript", func(t *testing.T) {
		stub := &mockClient{
			getFunc: func(_ context.Context, id string) (api.MeetingCard, error) {
				return api.MeetingCard{MeetingID: id, Title: "Sync"}, nil
			},
			transcriptFunc: func(context.Context, string) (string, error) {
				return "", errors.New("not ready yet")
			},
		}
		res, ok := cmdLoadDetails(stub, "m-1")().(cardLoadedMsg)
		if !ok {
			t.Fatalf("expected cardLoadedMsg, got %T", res)
		}
		if res.card.MeetingID != "m-1" || res.transcript != "" {
			t.Errorf("unexpected card details: %#v", res)
		}
	})

	t.Run("cmdFind_Success", func(t *testing.T) {
		stub := &mockClient{
			findFunc: func(_ context.Context, kw string) ([]api.Found, error) {
				return []api.Found{{MeetingID: "m-5", Title: "Found " + kw}}, nil
			},
		}
		res, ok := cmdFind(stub, "roadmap")().(foundLoadedMsg)
		if !ok || res.query != "roadmap" || len(res.items) != 1 || res.items[0].MeetingID != "m-5" {
			t.Fatalf("unexpected find result: %#v", res)
		}
	})

	t.Run("cmdCreateMeeting_And_cmdAddFile", func(t *testing.T) {
		var gotPath, gotTitle string
		var gotPart int
		stub := &mockClient{
			createFunc: func(_ context.Context, path, title string) (api.CreatedResponse, error) {
				gotPath, gotTitle = path, title
				return api.CreatedResponse{MeetingID: "m-9", Status: "queued"}, nil
			},
			addFileFunc: func(_ context.Context, meetingID, path string, part int) (api.AddFileResponse, error) {
				gotPart = part
				return api.AddFileResponse{MeetingID: meetingID, Position: part}, nil
			},
		}

		resCreate, ok := cmdCreateMeeting(stub, "/fake/audio.mp3", "Demo")().(meetingCreatedMsg)
		if !ok || resCreate.resp.MeetingID != "m-9" || gotPath != "/fake/audio.mp3" || gotTitle != "Demo" {
			t.Fatalf("unexpected create result: %#v (path=%q, title=%q)", resCreate, gotPath, gotTitle)
		}

		resAdd, ok := cmdAddFile(stub, "m-9", "/fake/part2.mp3", 2)().(fileAddedMsg)
		if !ok || resAdd.resp.Position != 2 || gotPart != 2 {
			t.Fatalf("unexpected add file result: %#v (part=%d)", resAdd, gotPart)
		}
	})
}

func TestModel_UpdateAndView_Unit(t *testing.T) {
	m := NewModel(&mockClient{})

	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 35})
	m = next.(Model)

	next, _ = m.Update(userLoadedMsg{user: api.User{
		DisplayName: "Bob",
		Source:      "cli",
		ExternalID:  "usr",
	}})
	m = next.(Model)

	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	next, _ = m.Update(listLoadedMsg{items: []api.ListItem{
		{MeetingID: "m-1", Title: "First Meeting", Status: "ready", CreatedAt: now},
		{MeetingID: "m-2", Title: "Second Meeting", Status: "processing", CreatedAt: now},
	}})
	m = next.(Model)

	// Навигация вниз по списку (j)
	next, cmd := m.Update(keyMsg("j"))
	m = next.(Model)
	if m.cursor != 1 || cmd == nil {
		t.Fatalf("expected cursor=1 and details cmd, got cursor=%d cmd=%v", m.cursor, cmd)
	}

	// Отрисовка карточки с файлами, саммари и транскриптом
	sum := "Key decisions made."
	next, _ = m.Update(cardLoadedMsg{
		card: api.MeetingCard{
			MeetingID: "m-2",
			Title:     "Second Meeting",
			Status:    "ready",
			CreatedAt: now,
			Summary:   &sum,
			Files: []api.MeetingFile{
				{FileID: "f-1", Position: 1, Filename: "part1.m4a", SizeBytes: 1536},
			},
		},
		transcript: "Hello world transcript",
	})
	m = next.(Model)

	view := m.View()
	for _, want := range []string{
		"Bob (cli:usr)",
		"First Meeting",
		"Second Meeting",
		"=== FILES (1) ===",
		"part1.m4a (1.5 KB)",
		"=== SUMMARY ===",
		"Key decisions made.",
		"=== TRANSCRIPT ===",
		"Hello world transcript",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("expected View() to contain %q", want)
		}
	}

	// Поиск: ввод запроса -> отправка -> отображение результатов -> сброс по Esc
	next, _ = m.Update(keyMsg("/"))
	m = next.(Model)
	if !m.searching {
		t.Fatal("expected searching=true")
	}
	next, _ = m.Update(keyMsg("budget"))
	m = next.(Model)
	next, searchCmd := m.Update(keyMsg("enter"))
	m = next.(Model)
	if m.searching || searchCmd == nil {
		t.Fatal("expected search command on enter")
	}

	next, _ = m.Update(foundLoadedMsg{
		query: "budget",
		items: []api.Found{
			{MeetingID: "m-1", Title: "First Meeting", Status: "ready", CreatedAt: now},
		},
	})
	m = next.(Model)
	if !strings.Contains(m.View(), "[Search: budget]") {
		t.Error("expected search header in View()")
	}

	next, resetCmd := m.Update(keyMsg("esc"))
	m = next.(Model)
	if resetCmd == nil {
		t.Fatal("expected list reload command on Esc from search")
	}

	// Переключение фокуса (Tab)
	next, _ = m.Update(keyMsg("tab"))
	m = next.(Model)
	if m.focus != focusDetails {
		t.Errorf("expected focusDetails, got %v", m.focus)
	}

	// Модалка создания встречи (n -> Esc)
	next, _ = m.Update(keyMsg("n"))
	m = next.(Model)
	if m.modal != modalPickFileCreate {
		t.Fatalf("expected modalPickFileCreate, got %v", m.modal)
	}
	if !strings.Contains(m.View(), "NEW MEETING — SELECT FILE") {
		t.Error("expected file picker modal title in View()")
	}
	next, _ = m.Update(keyMsg("esc"))
	m = next.(Model)
	if m.modal != modalNone {
		t.Fatalf("expected modalNone, got %v", m.modal)
	}

	// Модалка добавления файла в текущую встречу (a -> Esc)
	next, _ = m.Update(keyMsg("a"))
	m = next.(Model)
	if m.modal != modalPickFileAdd {
		t.Fatalf("expected modalPickFileAdd, got %v", m.modal)
	}
	next, _ = m.Update(keyMsg("esc"))
	m = next.(Model)
	if m.modal != modalNone {
		t.Fatalf("expected modalNone, got %v", m.modal)
	}
}

func TestHelpers(t *testing.T) {
	if got := formatBytes(500); got != "500 B" {
		t.Errorf("formatBytes(500) = %q", got)
	}
	if got := formatBytes(1536); got != "1.5 KB" {
		t.Errorf("formatBytes(1536) = %q", got)
	}
	if got := truncate("abcdefgh", 6); got != "abc..." {
		t.Errorf("truncate = %q", got)
	}
	if got := truncate("abc", 6); got != "abc" {
		t.Errorf("truncate short = %q", got)
	}
}
