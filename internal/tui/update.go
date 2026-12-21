package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/client"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/charmbracelet/bubbles/spinner"
)

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.resizeComponents()
		return m, nil

	case pollTickMsg:
		cmds = append(cmds, cmdPollTick())
		if m.selectedCard != nil && isProcessingStatus(m.selectedCard.Status) {
			cmds = append(cmds, cmdPollDetails(m.client, m.selectedCard.MeetingID))
		}

	case spinner.TickMsg:
		if m.loading {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			cmds = append(cmds, cmd)
			if m.modal == modalChat {
				m.syncChatViewport()
			}
		}

	case userLoadedMsg:
		m.user = &msg.user
		m.userErr = ""

	case userErrMsg:
		m.userErr = client.Describe(msg.err)

	case listLoadedMsg:
		m.loading = false
		m.meetings = msg.items
		m.searchQuery = ""
		m.foundItems = nil
		if m.cursor >= len(msg.items) {
			m.cursor = 0
		}
		m.statusLine = fmt.Sprintf("Loaded meetings: %d", len(msg.items))
		if id := m.selectedMeetingID(); id != "" {
			m.loading = true
			cmds = append(cmds, m.spinner.Tick, cmdLoadDetails(m.client, id))
		}

	case foundLoadedMsg:
		m.loading = false
		m.searchQuery = msg.query
		m.foundItems = msg.items
		m.cursor = 0
		m.statusLine = fmt.Sprintf("Found for %q: %d", msg.query, len(msg.items))
		if id := m.selectedMeetingID(); id != "" {
			m.loading = true
			cmds = append(cmds, m.spinner.Tick, cmdLoadDetails(m.client, id))
		} else {
			m.selectedCard = nil
			m.transcript = ""
			m.syncViewportContent()
		}

	case cardLoadedMsg:
		if !msg.silent {
			m.loading = false
		}
		id := msg.card.MeetingID

		prevStatus, seen := m.lastStatus[id]
		if !seen {
			m.recordEvent(id, fmt.Sprintf("Статус встречи: [%s]", msg.card.Status))
		} else if prevStatus != msg.card.Status {
			m.recordEvent(id, fmt.Sprintf("Статус изменился: [%s] -> [%s]", prevStatus, msg.card.Status))
		}
		m.lastStatus[id] = msg.card.Status

		if msg.status != nil && msg.status.ErrorCode != "" {
			errKey := msg.status.ErrorCode + ":" + msg.status.ErrorText
			if m.lastError[id] != errKey {
				m.recordEvent(id, fmt.Sprintf("Ошибка [%s]: %s", msg.status.ErrorCode, msg.status.ErrorText))
				m.lastError[id] = errKey
			}
		}

		for i := range m.meetings {
			if m.meetings[i].MeetingID == id {
				m.meetings[i].Status = msg.card.Status
				break
			}
		}

		m.selectedCard = &msg.card
		m.transcript = msg.transcript
		m.syncViewportContent()
		if m.modal == modalEvents {
			m.syncEventsViewport()
		}

	case meetingCreatedMsg:
		m.loading = false
		m.recordEvent(msg.resp.MeetingID, fmt.Sprintf("Встреча создана (статус: %s)", msg.resp.Status))
		m.statusLine = fmt.Sprintf("Created meeting %s [%s]", msg.resp.MeetingID, msg.resp.Status)
		m.cursor = 0
		m.loading = true
		cmds = append(cmds, m.spinner.Tick, cmdLoadList(m.client, 50, 0))

	case fileAddedMsg:
		m.loading = false
		m.recordEvent(msg.resp.MeetingID, fmt.Sprintf("Добавлен файл (часть #%d)", msg.resp.Position))
		m.statusLine = fmt.Sprintf("Added file part #%d to %s", msg.resp.Position, msg.resp.MeetingID)
		m.loading = true
		cmds = append(cmds, m.spinner.Tick, cmdLoadDetails(m.client, msg.resp.MeetingID))

	case retriedMsg:
		m.loading = false
		delete(m.lastError, msg.meetingID)
		m.recordEvent(msg.meetingID, "Запущен ручной перезапуск обработки (Retry)")
		m.statusLine = fmt.Sprintf("Retry started for %s", msg.meetingID)
		m.loading = true
		cmds = append(cmds, m.spinner.Tick, cmdLoadDetails(m.client, msg.meetingID))

	case answerMsg:
		m.loading = false
		m.chatHistory[msg.meetingID] = append(m.chatHistory[msg.meetingID], chatEntry{
			Role: "assistant",
			Text: msg.answer,
			At:   time.Now(),
		})
		m.recordEvent(msg.meetingID, "Получен ответ от LLM в чате")
		m.statusLine = "Answer received"
		m.syncChatViewport()

	case deletedMsg:
		m.loading = false
		m.statusLine = fmt.Sprintf("Deleted meeting %s", msg.meetingID)
		delete(m.chatHistory, msg.meetingID)
		delete(m.eventHistory, msg.meetingID)
		delete(m.lastStatus, msg.meetingID)
		delete(m.lastError, msg.meetingID)
		m.selectedCard = nil
		m.transcript = ""
		m.cursor = 0
		m.loading = true
		cmds = append(cmds, m.spinner.Tick, cmdLoadList(m.client, 50, 0))

	case errMsg:
		m.loading = false
		errText := client.Describe(msg.err)
		if id := m.selectedMeetingID(); id != "" {
			m.recordEvent(id, "Ошибка запроса: "+errText)
			if m.modal == modalChat {
				m.chatHistory[id] = append(m.chatHistory[id], chatEntry{
					Role: "error",
					Text: errText,
					At:   time.Now(),
				})
				m.syncChatViewport()
			}
			if m.modal == modalEvents {
				m.syncEventsViewport()
			}
		}
		m.statusLine = "Error: " + errText

	case tea.KeyMsg:
		if m.modal != modalNone {
			return m.handleModalKeys(msg)
		}
		if m.searching {
			return m.handleSearchKeys(msg)
		}
		return m.handleMainKeys(msg)
	}

	if m.modal == modalPickFileCreate || m.modal == modalPickFileAdd {
		var cmd tea.Cmd
		m.filepicker, cmd = m.filepicker.Update(msg)
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
	}

	return m, tea.Batch(cmds...)
}

func (m Model) handleModalKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}

	if m.modal == modalChat {
		switch msg.String() {
		case "esc":
			m.modal = modalNone
			m.chatInput.Blur()
			return m, nil
		case "up", "pgup":
			m.chatViewport.LineUp(3)
			return m, nil
		case "down", "pgdown":
			m.chatViewport.LineDown(3)
			return m, nil
		case "enter":
			question := strings.TrimSpace(m.chatInput.Value())
			if question == "" {
				return m, nil
			}
			id := m.selectedMeetingID()
			m.chatInput.SetValue("")
			if id == "" {
				return m, nil
			}
			m.chatHistory[id] = append(m.chatHistory[id], chatEntry{
				Role: "user",
				Text: question,
				At:   time.Now(),
			})
			m.recordEvent(id, fmt.Sprintf("Вопрос в чат: %q", truncate(question, 60)))
			m.loading = true
			m.statusLine = "Asking..."
			m.syncChatViewport()
			return m, tea.Batch(m.spinner.Tick, cmdChat(m.client, id, question))
		}
		var cmd tea.Cmd
		m.chatInput, cmd = m.chatInput.Update(msg)
		return m, cmd
	}

	if m.modal == modalEvents {
		switch msg.String() {
		case "esc", "e", "q":
			m.modal = modalNone
			return m, nil
		case "r":
			if id := m.selectedMeetingID(); id != "" {
				m.loading = true
				m.statusLine = "Requesting retry..."
				return m, tea.Batch(m.spinner.Tick, cmdRetry(m.client, id))
			}
			return m, nil
		}
		var cmd tea.Cmd
		m.eventsViewport, cmd = m.eventsViewport.Update(msg)
		return m, cmd
	}

	if m.modal == modalConfirmDelete {
		switch msg.String() {
		case "esc", "n":
			m.modal = modalNone
			m.statusLine = "Delete canceled"
			return m, nil
		case "y":
			id := m.selectedMeetingID()
			m.modal = modalNone
			if id == "" {
				return m, nil
			}
			m.loading = true
			m.statusLine = "Deleting meeting..."
			return m, tea.Batch(m.spinner.Tick, cmdDelete(m.client, id))
		}
		return m, nil
	}

	if m.modal == modalEnterTitle {
		switch msg.String() {
		case "esc":
			m.modal = modalNone
			m.titleInput.Blur()
			return m, nil
		case "enter":
			title := strings.TrimSpace(m.titleInput.Value())
			m.modal = modalNone
			m.titleInput.Blur()
			m.loading = true
			m.statusLine = "Uploading new meeting..."
			return m, tea.Batch(m.spinner.Tick, cmdCreateMeeting(m.client, m.pickedFile, title))
		}
		var cmd tea.Cmd
		m.titleInput, cmd = m.titleInput.Update(msg)
		return m, cmd
	}

	if msg.String() == "esc" {
		m.modal = modalNone
		return m, nil
	}

	var cmd tea.Cmd
	m.filepicker, cmd = m.filepicker.Update(msg)

	if didSelect, path := m.filepicker.DidSelectFile(msg); didSelect {
		m.pickedFile = path
		if m.modal == modalPickFileCreate {
			base := filepath.Base(path)
			defaultTitle := strings.TrimSuffix(base, filepath.Ext(base))
			m.modal = modalEnterTitle
			m.titleInput.SetValue(defaultTitle)
			m.titleInput.Focus()
			return m, nil
		}

		if m.modal == modalPickFileAdd {
			id := m.selectedMeetingID()
			m.modal = modalNone
			if id == "" {
				return m, nil
			}
			nextPart := -1
			m.loading = true
			m.statusLine = "Uploading file..."
			return m, tea.Batch(m.spinner.Tick, cmdAddFile(m.client, id, path, nextPart))
		}
	}

	if didSelect, path := m.filepicker.DidSelectDisabledFile(msg); didSelect {
		m.statusLine = fmt.Sprintf("Unsupported file type: %s", filepath.Base(path))
	}

	return m, cmd
}

func (m Model) handleSearchKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.searching = false
		m.searchInput.Blur()
		return m, nil
	case "enter":
		q := strings.TrimSpace(m.searchInput.Value())
		m.searching = false
		m.searchInput.Blur()
		if q == "" {
			m.loading = true
			return m, tea.Batch(m.spinner.Tick, cmdLoadList(m.client, 50, 0))
		}
		m.loading = true
		return m, tea.Batch(m.spinner.Tick, cmdFind(m.client, q))
	}

	var cmd tea.Cmd
	m.searchInput, cmd = m.searchInput.Update(msg)
	return m, cmd
}

func (m Model) handleMainKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit

	case "n":
		m.modal = modalPickFileCreate
		m.pickedFile = ""
		m.resizeComponents()
		return m, m.filepicker.Init()

	case "a":
		if m.selectedMeetingID() == "" {
			m.statusLine = "Select a meeting first to add a file"
			return m, nil
		}
		m.modal = modalPickFileAdd
		m.pickedFile = ""
		m.resizeComponents()
		return m, m.filepicker.Init()

	case "tab":
		if m.focus == focusList {
			m.focus = focusDetails
		} else {
			m.focus = focusList
		}
		return m, nil

	case "/":
		m.searching = true
		m.searchInput.Focus()
		return m, nil

	case "esc":
		if m.searchQuery != "" {
			m.searchInput.SetValue("")
			m.loading = true
			return m, tea.Batch(m.spinner.Tick, cmdLoadList(m.client, 50, 0))
		}

	case "u":
		m.loading = true
		return m, tea.Batch(m.spinner.Tick, cmdLoadList(m.client, 50, 0))
	case "r":
		id := m.selectedMeetingID()
		if id == "" {
			m.statusLine = "Select a meeting first to retry"
			return m, nil
		}
		m.loading = true
		m.statusLine = "Requesting retry..."
		return m, tea.Batch(m.spinner.Tick, cmdRetry(m.client, id))
	case "c":
		id := m.selectedMeetingID()
		if id == "" {
			m.statusLine = "Select a meeting first to ask"
			return m, nil
		}
		m.modal = modalChat
		m.chatInput.SetValue("")
		m.chatInput.Focus()
		m.resizeComponents()
		m.syncChatViewport()
		return m, nil
	case "e":
		id := m.selectedMeetingID()
		if id == "" {
			m.statusLine = "Select a meeting first to view events"
			return m, nil
		}
		m.modal = modalEvents
		m.resizeComponents()
		m.syncEventsViewport()
		return m, nil
	case "d":
		if m.selectedMeetingID() == "" {
			m.statusLine = "Select a meeting first to delete"
			return m, nil
		}
		m.modal = modalConfirmDelete
		return m, nil
	}
	if m.focus == focusList {
		return m.handleListNav(msg)
	}
	var cmd tea.Cmd
	m.viewport, cmd = m.viewport.Update(msg)
	return m, cmd
}

func (m Model) handleListNav(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	total := m.currentListLen()
	if total == 0 {
		return m, nil
	}
	moved := false
	switch msg.String() {
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
			moved = true
		}
	case "down", "j":
		if m.cursor < total-1 {
			m.cursor++
			moved = true
		}
	case "enter":
		moved = true
	}
	if moved {
		if id := m.selectedMeetingID(); id != "" {
			m.loading = true
			return m, tea.Batch(m.spinner.Tick, cmdLoadDetails(m.client, id))
		}
	}
	return m, nil
}
func (m *Model) resizeComponents() {
	bodyHeight := max(m.height-6, 6)
	rightWidth := max(m.width-(m.width/3)-6, 20)
	m.viewport.Width = rightWidth
	m.viewport.Height = max(bodyHeight-4, 3)
	modalInnerW := min(max(m.width-12, 42), 92)
	modalInnerH := max(bodyHeight-6, 8)
	m.chatViewport.Width = modalInnerW
	m.chatViewport.Height = max(modalInnerH-6, 4)
	m.chatInput.Width = max(modalInnerW-4, 20)
	m.eventsViewport.Width = modalInnerW
	m.eventsViewport.Height = max(modalInnerH-3, 5)
	m.titleInput.Width = min(max(m.width-20, 30), 70)
	m.filepicker.SetHeight(max(bodyHeight-8, 5))
	m.syncViewportContent()
	if m.modal == modalChat {
		m.syncChatViewport()
	}
	if m.modal == modalEvents {
		m.syncEventsViewport()
	}
}
func (m *Model) syncViewportContent() {
	if m.selectedCard == nil {
		m.viewport.SetContent("Select a meeting from the list on the left.")
		return
	}
	c := m.selectedCard
	var b strings.Builder
	fmt.Fprintf(&b, "=== FILES (%d) ===\n", len(c.Files))
	if len(c.Files) == 0 {
		b.WriteString("(No files attached)\n")
	} else {
		for _, f := range c.Files {
			fmt.Fprintf(&b, "  #%d | %s (%s)\n", f.Position, f.Filename, formatBytes(f.SizeBytes))
		}
	}
	b.WriteString("\n=== SUMMARY ===\n")
	if c.Summary != nil && *c.Summary != "" {
		b.WriteString(*c.Summary)
		b.WriteByte('\n')
	} else {
		b.WriteString("(Summary is not available yet)\n")
	}
	b.WriteString("\n=== TRANSCRIPT ===\n")
	cleanTranscript := stripDemoComment(m.transcript)
	if cleanTranscript != "" {
		b.WriteString(cleanTranscript)
		b.WriteByte('\n')
	} else {
		b.WriteString("(Transcript is not available yet)\n")
	}
	text := b.String()
	if m.viewport.Width > 0 {
		text = lipgloss.NewStyle().Width(m.viewport.Width).Render(text)
	}
	m.viewport.SetContent(text)
	m.viewport.GotoTop()
}
func (m *Model) syncChatViewport() {
	id := m.selectedMeetingID()
	history := m.chatHistory[id]
	var b strings.Builder
	if len(history) == 0 {
		b.WriteString("История диалога пуста.\nЗадайте первый вопрос по этой встрече в поле ниже и нажмите Enter.")
	} else {
		for i, entry := range history {
			if i > 0 {
				b.WriteString("\n\n")
			}
			ts := entry.At.Format("15:04:05")
			switch entry.Role {
			case "user":
				fmt.Fprintf(&b, "[%s] Вы:\n%s", ts, entry.Text)
			case "assistant":
				fmt.Fprintf(&b, "[%s] AI:\n%s", ts, entry.Text)
			default:
				fmt.Fprintf(&b, "[%s] Ошибка:\n%s", ts, entry.Text)
			}
		}
	}
	if m.loading {
		b.WriteString("\n\n" + m.spinner.View() + " AI формирует ответ...")
	}
	text := b.String()
	if m.chatViewport.Width > 0 {
		text = lipgloss.NewStyle().Width(m.chatViewport.Width).Render(text)
	}
	m.chatViewport.SetContent(text)
	m.chatViewport.GotoBottom()
}
func (m *Model) syncEventsViewport() {
	id := m.selectedMeetingID()
	events := m.eventHistory[id]
	var b strings.Builder
	if len(events) == 0 {
		b.WriteString("Событий по этой встрече пока не зафиксировано.")
	} else {
		for _, ev := range events {
			fmt.Fprintf(&b, "[%s] %s\n", ev.At.Format("15:04:05"), ev.Text)
		}
	}
	text := b.String()
	if m.eventsViewport.Width > 0 {
		text = lipgloss.NewStyle().Width(m.eventsViewport.Width).Render(text)
	}
	m.eventsViewport.SetContent(text)
	m.eventsViewport.GotoBottom()
}

func stripDemoComment(text string) string {
	prefix := "<" + "!--DEMO_PAYLOAD:"
	suffix := "-->"
	for {
		start := strings.Index(text, prefix)
		if start == -1 {
			break
		}
		endRel := strings.Index(text[start:], suffix)
		if endRel == -1 {
			text = strings.TrimSpace(text[:start])
			break
		}
		text = strings.TrimSpace(text[:start] + text[start+endRel+len(suffix):])
	}
	return text
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}
