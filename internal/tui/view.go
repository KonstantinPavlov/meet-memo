package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

var (
	baseBox = lipgloss.NewStyle().
		Border(lipgloss.NormalBorder()).
		Padding(0, 1)

	activeBox = lipgloss.NewStyle().
			Border(lipgloss.DoubleBorder()).
			Padding(0, 1)

	modalBox = lipgloss.NewStyle().
			Border(lipgloss.DoubleBorder()).
			Padding(1, 2)
)

func (m Model) View() string {
	if m.width == 0 {
		return "Initializing..."
	}

	header := m.renderHeader()
	var body string
	if m.modal != modalNone {
		body = m.renderModal()
	} else {
		body = m.renderBody()
	}
	status := m.renderStatus()
	footer := m.renderFooter()

	return lipgloss.JoinVertical(lipgloss.Left, header, body, status, footer)
}

func (m Model) renderHeader() string {
	var userStr string
	switch {
	case m.user != nil:
		userStr = fmt.Sprintf("User: %s (%s:%s)", m.user.DisplayName, m.user.Source, m.user.ExternalID)
	case m.userErr != "":
		userStr = "User: " + m.userErr
	default:
		userStr = "User: loading..."
	}

	spin := ""
	if m.loading {
		spin = " " + m.spinner.View()
	}
	line := fmt.Sprintf(" MEET-MEMO TUI | %s%s", userStr, spin)
	return truncate(line, max(m.width-1, 10))
}

func (m Model) renderModal() string {
	bodyHeight := max(m.height-6, 10)
	modalWidth := min(max(m.width-6, 48), 98)
	var b strings.Builder

	switch m.modal {
	case modalEnterTitle:
		b.WriteString("NEW MEETING — ENTER TITLE\n")
		b.WriteString("────────────────────────────────────────\n\n")
		fmt.Fprintf(&b, "Selected file: %s\n\n", filepath.Base(m.pickedFile))
		b.WriteString("Title (press Enter to use default):\n")
		b.WriteString(m.titleInput.View())
		b.WriteString("\n\n[Enter] upload | [Esc] cancel")

	case modalPickFileCreate:
		b.WriteString("NEW MEETING — SELECT FILE\n")
		fmt.Fprintf(&b, "Dir: %s\n", truncate(m.filepicker.CurrentDirectory, modalWidth-10))
		b.WriteString("────────────────────────────────────────\n")
		b.WriteString(m.filepicker.View())
		b.WriteString("\n[↑/↓] move | [Enter/→] open/select | [←/Backspace] up | [Esc] cancel")

	case modalPickFileAdd:
		title := m.selectedMeetingID()
		if m.selectedCard != nil {
			title = m.selectedCard.Title
		}
		fmt.Fprintf(&b, "ADD FILE TO: %s\n", truncate(title, modalWidth-18))
		fmt.Fprintf(&b, "Dir: %s\n", truncate(m.filepicker.CurrentDirectory, modalWidth-10))
		b.WriteString("────────────────────────────────────────\n")
		b.WriteString(m.filepicker.View())
		b.WriteString("\n[↑/↓] move | [Enter/→] open/select | [←/Backspace] up | [Esc] cancel")

	case modalConfirmDelete:
		title := m.selectedMeetingID()
		if m.selectedCard != nil {
			title = m.selectedCard.Title
		}
		b.WriteString("DELETE MEETING\n")
		fmt.Fprintf(&b, "%s\n", truncate(title, modalWidth-4))
		b.WriteString("────────────────────────────────────────\n")
		b.WriteString("Files, transcript and summary will be removed.\n")
		b.WriteString("[y] delete | [n/Esc] cancel")

	case modalChat:
		title := m.selectedMeetingID()
		if m.selectedCard != nil {
			title = m.selectedCard.Title
		}
		fmt.Fprintf(&b, "CHAT: %s\n", truncate(title, modalWidth-12))
		b.WriteString(strings.Repeat("─", max(modalWidth-6, 10)))
		b.WriteByte('\n')
		b.WriteString(m.chatViewport.View())
		b.WriteByte('\n')
		b.WriteString(strings.Repeat("─", max(modalWidth-6, 10)))
		b.WriteByte('\n')
		b.WriteString(m.chatInput.View())
		b.WriteString("\n[Enter] send | [↑/↓] scroll | [Esc] close")

	case modalEvents:
		title := m.selectedMeetingID()
		status := ""
		if m.selectedCard != nil {
			title = m.selectedCard.Title
			status = " [" + m.selectedCard.Status + "]"
		}
		fmt.Fprintf(&b, "EVENTS%s: %s\n", status, truncate(title, modalWidth-22))
		b.WriteString(strings.Repeat("─", max(modalWidth-6, 10)))
		b.WriteByte('\n')
		b.WriteString(m.eventsViewport.View())
		b.WriteByte('\n')
		b.WriteString(strings.Repeat("─", max(modalWidth-6, 10)))
		b.WriteString("\n[↑/↓] scroll | [r] retry | [Esc] close")
	}

	box := modalBox.Width(modalWidth).Render(b.String())
	return lipgloss.Place(m.width, bodyHeight+2, lipgloss.Center, lipgloss.Center, box)
}

func (m Model) renderBody() string {
	leftWidth := max(m.width/3, 28)
	rightWidth := max(m.width-leftWidth-4, 30)
	bodyHeight := max(m.height-6, 6)

	leftStyle := baseBox.Width(leftWidth - 2).Height(bodyHeight)
	rightStyle := baseBox.Width(rightWidth - 2).Height(bodyHeight)

	if m.focus == focusList {
		leftStyle = activeBox.Width(leftWidth - 2).Height(bodyHeight)
	} else {
		rightStyle = activeBox.Width(rightWidth - 2).Height(bodyHeight)
	}

	leftContent := m.renderLeftPane(leftWidth-4, bodyHeight-2)
	rightContent := m.renderRightPane(rightWidth - 4)

	return lipgloss.JoinHorizontal(
		lipgloss.Top,
		leftStyle.Render(leftContent),
		rightStyle.Render(rightContent),
	)
}

func (m Model) renderLeftPane(width, height int) string {
	var b strings.Builder

	if m.searching {
		b.WriteString(m.searchInput.View())
		b.WriteByte('\n')
	} else if m.searchQuery != "" {
		fmt.Fprintf(&b, "[Search: %s] (Esc to clear)\n", m.searchQuery)
	} else {
		b.WriteString("MEETINGS (/ to search)\n")
	}

	b.WriteString(strings.Repeat("─", max(width, 5)))
	b.WriteByte('\n')

	if m.searchQuery != "" {
		if len(m.foundItems) == 0 {
			b.WriteString("No results found")
			return b.String()
		}
		for i, item := range m.foundItems {
			if i >= height-3 {
				break
			}
			prefix := "  "
			if i == m.cursor {
				prefix = "> "
			}
			line := fmt.Sprintf("%s[%s] %s", prefix, item.Status, item.Title)
			b.WriteString(truncate(line, width))
			b.WriteByte('\n')
		}
		return b.String()
	}

	if len(m.meetings) == 0 {
		b.WriteString("No meetings found")
		return b.String()
	}

	for i, item := range m.meetings {
		if i >= height-3 {
			break
		}
		prefix := "  "
		if i == m.cursor {
			prefix = "> "
		}
		date := item.CreatedAt.Format("02.01 15:04")
		line := fmt.Sprintf("%s%s | [%s] %s", prefix, date, item.Status, item.Title)
		b.WriteString(truncate(line, width))
		b.WriteByte('\n')
	}

	return b.String()
}

func (m Model) renderRightPane(width int) string {
	if m.selectedCard == nil {
		return "No meeting selected"
	}

	c := m.selectedCard
	var b strings.Builder

	titleLine := fmt.Sprintf("%s [%s] | %s", c.Title, c.Status, c.CreatedAt.Format("02.01 15:04"))
	b.WriteString(truncate(titleLine, width))
	b.WriteByte('\n')

	b.WriteString(strings.Repeat("─", max(width, 5)))
	b.WriteByte('\n')
	b.WriteString(m.viewport.View())

	return b.String()
}

func (m Model) renderStatus() string {
	if m.statusLine == "" {
		return " "
	}
	return truncate(" "+m.statusLine, max(m.width-1, 10))
}

func (m Model) renderFooter() string {
	line := " [n] new | [a] add | [r] retry | [d] del | [c] chat | [e] events | [Tab] scroll/list | [/] search | [u] refresh | [q] quit"
	return truncate(line, max(m.width-1, 10))
}

func truncate(s string, maxRunes int) string {
	if maxRunes <= 3 {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes-3]) + "..."
}
