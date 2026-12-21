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
	statusFunc     func(ctx context.Context, id string) (api.StatusView, error)
	createFunc     func(ctx context.Context, path, title string) (api.CreatedResponse, error)
	addFileFunc    func(ctx context.Context, meetingID, path string, part int) (api.AddFileResponse, error)
	transcriptFunc func(ctx context.Context, id string) (string, error)
	findFunc       func(ctx context.Context, keyword string) ([]api.Found, error)
	chatFunc       func(ctx context.Context, meetingID, question string) (api.Answer, error)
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

func (m *mockClient) Status(ctx context.Context, id string) (api.StatusView, error) {
	if m.statusFunc != nil {
		return m.statusFunc(ctx, id)
	}
	return api.StatusView{}, nil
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
	if m.retryFunc != nil {
		return m.retryFunc(ctx, meetingID)
	}
	return nil
}

func (m *mockClient) Delete(ctx context.Context, meetingID string) error {
	if m.deleteFunc != nil {
		return m.deleteFunc(ctx, meetingID)
	}
	return nil
}

func (m *mockClient) Chat(ctx context.Context, meetingID, question string) (api.Answer, error) {
	if m.chatFunc != nil {
		return m.chatFunc(ctx, meetingID, question)
	}
	return api.Answer{}, nil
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

	t.Run("cmdRetry_SuccessAndError", func(t *testing.T) {
		var gotID string
		okStub := &mockClient{
			retryFunc: func(_ context.Context, id string) error {
				gotID = id
				return nil
			},
		}
		res, ok := cmdRetry(okStub, "m-10")().(retriedMsg)
		if !ok || res.meetingID != "m-10" || gotID != "m-10" {
			t.Fatalf("unexpected retry result: %#v (id=%q)", res, gotID)
		}

		errStub := &mockClient{
			retryFunc: func(context.Context, string) error {
				return errors.New("retry failed")
			},
		}
		if _, ok := cmdRetry(errStub, "m-10")().(errMsg); !ok {
			t.Fatal("expected errMsg on retry error")
		}
	})

	t.Run("cmdDelete_SuccessAndError", func(t *testing.T) {
		var gotID string
		okStub := &mockClient{
			deleteFunc: func(_ context.Context, id string) error {
				gotID = id
				return nil
			},
		}
		res, ok := cmdDelete(okStub, "m-11")().(deletedMsg)
		if !ok || res.meetingID != "m-11" || gotID != "m-11" {
			t.Fatalf("unexpected delete result: %#v (id=%q)", res, gotID)
		}

		errStub := &mockClient{
			deleteFunc: func(context.Context, string) error {
				return errors.New("delete failed")
			},
		}
		if _, ok := cmdDelete(errStub, "m-11")().(errMsg); !ok {
			t.Fatal("expected errMsg on delete error")
		}
	})

	t.Run("cmdChat_SuccessAndError", func(t *testing.T) {
		var gotID, gotQuestion string
		okStub := &mockClient{
			chatFunc: func(_ context.Context, meetingID, question string) (api.Answer, error) {
				gotID, gotQuestion = meetingID, question
				return api.Answer{Answer: "Релиз в пятницу"}, nil
			},
		}
		res, ok := cmdChat(okStub, "m-42", "Когда релиз?")().(answerMsg)
		if !ok || res.meetingID != "m-42" || res.answer != "Релиз в пятницу" || gotID != "m-42" || gotQuestion != "Когда релиз?" {
			t.Fatalf("unexpected chat result: %#v (id=%q, q=%q)", res, gotID, gotQuestion)
		}

		errStub := &mockClient{
			chatFunc: func(context.Context, string, string) (api.Answer, error) {
				return api.Answer{}, errors.New("chat failed")
			},
		}
		if _, ok := cmdChat(errStub, "m-42", "Когда релиз?")().(errMsg); !ok {
			t.Fatal("expected errMsg on chat error")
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

func TestModel_RetryAndDelete_Unit(t *testing.T) {
	now := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)

	t.Run("Retry_NoSelectionAndSuccess", func(t *testing.T) {
		m := NewModel(&mockClient{})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
		m = next.(Model)

		// Нажатие r при пустом списке
		next, cmd := m.Update(keyMsg("r"))
		m = next.(Model)
		if cmd != nil || !strings.Contains(m.statusLine, "Select a meeting first to retry") {
			t.Fatalf("unexpected behavior on empty retry: status=%q cmd=%v", m.statusLine, cmd)
		}

		// Загружаем встречу и нажимаем r
		next, _ = m.Update(listLoadedMsg{items: []api.ListItem{
			{MeetingID: "m-1", Title: "Failed Meeting", Status: "failed", CreatedAt: now},
		}})
		m = next.(Model)

		next, cmd = m.Update(keyMsg("r"))
		m = next.(Model)
		if !m.loading || cmd == nil || m.statusLine != "Requesting retry..." {
			t.Fatalf("expected retry command and loading state, got status=%q loading=%v", m.statusLine, m.loading)
		}

		// Обработка ответа retriedMsg
		next, reloadCmd := m.Update(retriedMsg{meetingID: "m-1"})
		m = next.(Model)
		if !m.loading || reloadCmd == nil || m.statusLine != "Retry started for m-1" {
			t.Fatalf("unexpected state after retriedMsg: status=%q loading=%v", m.statusLine, m.loading)
		}
	})

	t.Run("Delete_NoSelectionCancelAndConfirm", func(t *testing.T) {
		m := NewModel(&mockClient{})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
		m = next.(Model)

		// Нажатие d при пустом списке
		next, cmd := m.Update(keyMsg("d"))
		m = next.(Model)
		if cmd != nil || !strings.Contains(m.statusLine, "Select a meeting first to delete") {
			t.Fatalf("unexpected behavior on empty delete: status=%q cmd=%v", m.statusLine, cmd)
		}

		// Загружаем встречу и карточку
		next, _ = m.Update(listLoadedMsg{items: []api.ListItem{
			{MeetingID: "m-2", Title: "Meeting To Delete", Status: "ready", CreatedAt: now},
		}})
		m = next.(Model)
		next, _ = m.Update(cardLoadedMsg{
			card: api.MeetingCard{MeetingID: "m-2", Title: "Meeting To Delete", Status: "ready", CreatedAt: now},
		})
		m = next.(Model)

		// Открываем модалку подтверждения (d) и отменяем (n)
		next, _ = m.Update(keyMsg("d"))
		m = next.(Model)
		if m.modal != modalConfirmDelete {
			t.Fatalf("expected modalConfirmDelete, got %v", m.modal)
		}
		if !strings.Contains(m.View(), "DELETE MEETING") || !strings.Contains(m.View(), "Meeting To Delete") {
			t.Error("expected delete confirmation modal content in View()")
		}

		next, _ = m.Update(keyMsg("n"))
		m = next.(Model)
		if m.modal != modalNone || m.statusLine != "Delete canceled" {
			t.Fatalf("expected canceled delete, got modal=%v status=%q", m.modal, m.statusLine)
		}

		// Открываем модалку снова (d) и подтверждаем (y)
		next, _ = m.Update(keyMsg("d"))
		m = next.(Model)
		next, delCmd := m.Update(keyMsg("y"))
		m = next.(Model)
		if m.modal != modalNone || !m.loading || delCmd == nil || m.statusLine != "Deleting meeting..." {
			t.Fatalf("expected delete execution, got modal=%v loading=%v status=%q", m.modal, m.loading, m.statusLine)
		}

		// Обработка ответа deletedMsg: сброс карточки, курсора и перезагрузка списка
		next, reloadCmd := m.Update(deletedMsg{meetingID: "m-2"})
		m = next.(Model)
		if m.selectedCard != nil || m.transcript != "" || m.cursor != 0 || reloadCmd == nil {
			t.Fatalf("expected state reset and reload after deletedMsg, got card=%v cursor=%d", m.selectedCard, m.cursor)
		}
		if m.statusLine != "Deleted meeting m-2" {
			t.Errorf("unexpected statusLine: %q", m.statusLine)
		}
	})
}

func TestModel_Chat_Unit(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

	t.Run("Chat_NoSelection", func(t *testing.T) {
		m := NewModel(&mockClient{})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
		m = next.(Model)

		next, cmd := m.Update(keyMsg("c"))
		m = next.(Model)
		if cmd != nil || m.modal != modalNone || !strings.Contains(m.statusLine, "Select a meeting first to ask") {
			t.Fatalf("unexpected behavior on empty chat: modal=%v status=%q cmd=%v", m.modal, m.statusLine, cmd)
		}
	})

	t.Run("Chat_And_Events_ModalFlow", func(t *testing.T) {
		m := NewModel(&mockClient{})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 35})
		m = next.(Model)

		next, _ = m.Update(listLoadedMsg{items: []api.ListItem{
			{MeetingID: "m-1", Title: "Architecture Sync", Status: "completed", CreatedAt: now},
			{MeetingID: "m-2", Title: "Other Sync", Status: "completed", CreatedAt: now},
		}})
		m = next.(Model)

		next, _ = m.Update(cardLoadedMsg{
			card: api.MeetingCard{MeetingID: "m-1", Title: "Architecture Sync", Status: "completed", CreatedAt: now},
		})
		m = next.(Model)

		// 1. Открываем модалку чата (c) и закрываем по Esc
		next, _ = m.Update(keyMsg("c"))
		m = next.(Model)
		if m.modal != modalChat {
			t.Fatalf("expected modalChat, got %v", m.modal)
		}
		if !strings.Contains(m.View(), "CHAT: Architecture Sync") {
			t.Error("expected chat modal header in View()")
		}

		next, _ = m.Update(keyMsg("esc"))
		m = next.(Model)
		if m.modal != modalNone {
			t.Fatalf("expected modalNone after Esc, got %v", m.modal)
		}

		// 2. Открываем снова, пустой ввод (пробелы) по Enter не отправляет запрос
		next, _ = m.Update(keyMsg("c"))
		m = next.(Model)
		next, _ = m.Update(keyMsg("   "))
		m = next.(Model)
		next, emptyCmd := m.Update(keyMsg("enter"))
		m = next.(Model)
		if m.modal != modalChat || emptyCmd != nil {
			t.Fatalf("expected modalChat to stay open on empty question, got modal=%v cmd=%v", m.modal, emptyCmd)
		}

		// 3. Вводим вопрос и нажимаем Enter -> модалка остаётся открытой, вопрос добавляется в историю
		next, _ = m.Update(keyMsg("What DB?"))
		m = next.(Model)
		next, askCmd := m.Update(keyMsg("enter"))
		m = next.(Model)
		if m.modal != modalChat || !m.loading || askCmd == nil || m.statusLine != "Asking..." {
			t.Fatalf("expected chat command and modalChat open, got modal=%v loading=%v status=%q", m.modal, m.loading, m.statusLine)
		}
		if len(m.chatHistory["m-1"]) != 1 || m.chatHistory["m-1"][0].Text != "What DB?" {
			t.Fatalf("expected user question in chatHistory, got %#v", m.chatHistory["m-1"])
		}

		// 4. Приходит ответ answerMsg -> отображается прямо в модалке чата
		next, _ = m.Update(answerMsg{meetingID: "m-1", answer: "We chose PostgreSQL."})
		m = next.(Model)
		if m.loading || len(m.chatHistory["m-1"]) != 2 || m.chatHistory["m-1"][1].Text != "We chose PostgreSQL." {
			t.Fatalf("unexpected state after answerMsg: loading=%v history=%#v", m.loading, m.chatHistory["m-1"])
		}
		chatView := m.View()
		if !strings.Contains(chatView, "What DB?") || !strings.Contains(chatView, "We chose PostgreSQL.") {
			t.Error("expected both question and answer in chat modal View()")
		}

		// Закрываем модалку чата и проверяем модалку событий (e)
		next, _ = m.Update(keyMsg("esc"))
		m = next.(Model)
		next, _ = m.Update(keyMsg("e"))
		m = next.(Model)
		if m.modal != modalEvents {
			t.Fatalf("expected modalEvents, got %v", m.modal)
		}
		eventsView := m.View()
		if !strings.Contains(eventsView, "EVENTS [completed]: Architecture Sync") || !strings.Contains(eventsView, "Получен ответ от LLM в чате") {
			t.Error("expected events modal content in View()")
		}
	})
}