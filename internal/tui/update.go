package tui

import (
	"fmt"
	"strings"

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

	case spinner.TickMsg:
		if m.loading {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			cmds = append(cmds, cmd)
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
		m.loading = false
		m.selectedCard = &msg.card
		m.transcript = msg.transcript
		m.syncViewportContent()

	case meetingCreatedMsg:
		m.loading = false
		m.statusLine = fmt.Sprintf("Created meeting %s [%s]", msg.resp.MeetingID, msg.resp.Status)
		m.cursor = 0
		m.loading = true
		cmds = append(cmds, m.spinner.Tick, cmdLoadList(m.client, 50, 0))

	case fileAddedMsg:
		m.loading = false
		m.statusLine = fmt.Sprintf("Added file part #%d to %s", msg.resp.Position, msg.resp.MeetingID)
		m.loading = true
		cmds = append(cmds, m.spinner.Tick, cmdLoadDetails(m.client, msg.resp.MeetingID))

	case errMsg:
		m.loading = false
		m.statusLine = "Error: " + client.Describe(msg.err)

	case tea.KeyMsg:
		if m.modal != modalNone {
			return m.handleModalKeys(msg)
		}
		if m.searching {
			return m.handleSearchKeys(msg)
		}
		return m.handleMainKeys(msg)
	}

	return m, tea.Batch(cmds...)
}

func (m Model) handleModalKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.modal = modalNone
		m.titleInput.Blur()
		m.fileInput.Blur()
		return m, nil

	case "tab", "shift+tab":
		if m.modal == modalCreate {
			if m.modalFocus == 0 {
				m.modalFocus = 1
				m.titleInput.Blur()
				m.fileInput.Focus()
			} else {
				m.modalFocus = 0
				m.fileInput.Blur()
				m.titleInput.Focus()
			}
		}
		return m, nil

	case "enter":
		filePath := strings.TrimSpace(m.fileInput.Value())
		if filePath == "" {
			m.statusLine = "Error: file path is required"
			return m, nil
		}

		if m.modal == modalCreate {
			title := strings.TrimSpace(m.titleInput.Value())
			m.modal = modalNone
			m.titleInput.Blur()
			m.fileInput.Blur()
			m.loading = true
			m.statusLine = "Uploading new meeting..."
			return m, tea.Batch(m.spinner.Tick, cmdCreateMeeting(m.client, filePath, title))
		}

		if m.modal == modalAddFile {
			id := m.selectedMeetingID()
			if id == "" {
				m.modal = modalNone
				return m, nil
			}
			nextPart := 1
			if m.selectedCard != nil {
				nextPart = len(m.selectedCard.Files) + 1
			}
			m.modal = modalNone
			m.fileInput.Blur()
			m.loading = true
			m.statusLine = fmt.Sprintf("Uploading file part #%d...", nextPart)
			return m, tea.Batch(m.spinner.Tick, cmdAddFile(m.client, id, filePath, nextPart))
		}
	}

	var cmd tea.Cmd
	if m.modal == modalCreate && m.modalFocus == 0 {
		m.titleInput, cmd = m.titleInput.Update(msg)
	} else {
		m.fileInput, cmd = m.fileInput.Update(msg)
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
		m.modal = modalCreate
		m.modalFocus = 0
		m.titleInput.SetValue("")
		m.fileInput.SetValue("")
		m.titleInput.Focus()
		m.fileInput.Blur()
		return m, nil

	case "a":
		if m.selectedMeetingID() == "" {
			m.statusLine = "Select a meeting first to add a file"
			return m, nil
		}
		m.modal = modalAddFile
		m.modalFocus = 1
		m.fileInput.SetValue("")
		m.titleInput.Blur()
		m.fileInput.Focus()
		return m, nil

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

	case "r":
		m.loading = true
		return m, tea.Batch(m.spinner.Tick, cmdLoadList(m.client, 50, 0))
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
	m.titleInput.Width = min(max(m.width-20, 30), 70)
	m.fileInput.Width = min(max(m.width-20, 30), 70)
	m.syncViewportContent()
}

func (m *Model) syncViewportContent() {
	if m.selectedCard == nil {
		m.viewport.SetContent("Select a meeting from the list on the left.")
		return
	}

	c := m.selectedCard
	var b strings.Builder

	// 1. Блок файлов
	fmt.Fprintf(&b, "=== FILES (%d) ===\n", len(c.Files))
	if len(c.Files) == 0 {
		b.WriteString("(No files attached)\n")
	} else {
		for _, f := range c.Files {
			fmt.Fprintf(&b, "  #%d | %s (%s)\n", f.Position, f.Filename, formatBytes(f.SizeBytes))
		}
	}

	// 2. Блок саммари
	b.WriteString("\n=== SUMMARY ===\n")
	if c.Summary != nil && *c.Summary != "" {
		b.WriteString(*c.Summary)
		b.WriteByte('\n')
	} else {
		b.WriteString("(Summary is not available yet)\n")
	}

	// 3. Блок транскрипта
	b.WriteString("\n=== TRANSCRIPT ===\n")
	if m.transcript != "" {
		b.WriteString(m.transcript)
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