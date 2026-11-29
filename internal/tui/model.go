package tui

import (
	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/client"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

type paneFocus int

const (
	focusList paneFocus = iota
	focusDetails
)

type detailTab int

const (
	tabSummary detailTab = iota
	tabTranscript
	tabFiles
)

type modalMode int

const (
	modalNone modalMode = iota
	modalCreate
	modalAddFile
)

type Model struct {
	client *client.Client

	width  int
	height int

	focus      paneFocus
	activeTab  detailTab
	modal      modalMode
	modalFocus int

	searching  bool
	loading    bool
	statusLine string

	user        *api.User
	userErr     string
	meetings    []api.ListItem
	foundItems  []api.Found
	searchQuery string
	cursor      int

	selectedCard *api.MeetingCard
	transcript   string

	searchInput textinput.Model
	titleInput  textinput.Model
	fileInput   textinput.Model
	viewport    viewport.Model
	spinner     spinner.Model
}

func NewModel(c *client.Client) Model {
	ti := textinput.New()
	ti.Placeholder = "Search meetings..."
	ti.CharLimit = 128

	titleIn := textinput.New()
	titleIn.Placeholder = "Weekly sync..."
	titleIn.CharLimit = 128

	fileIn := textinput.New()
	fileIn.Placeholder = "/path/to/audio.mp3 or ~/Downloads/call.m4a"
	fileIn.CharLimit = 512

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	return Model{
		client:      c,
		focus:       focusList,
		activeTab:   tabSummary,
		loading:     true,
		searchInput: ti,
		titleInput:  titleIn,
		fileInput:   fileIn,
		viewport:    viewport.New(0, 0),
		spinner:     sp,
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(
		m.spinner.Tick,
		cmdLoadMe(m.client),
		cmdLoadList(m.client, 50, 0),
	)
}

func (m Model) currentListLen() int {
	if m.searchQuery != "" {
		return len(m.foundItems)
	}
	return len(m.meetings)
}

func (m Model) selectedMeetingID() string {
	if m.searchQuery != "" {
		if m.cursor >= 0 && m.cursor < len(m.foundItems) {
			return m.foundItems[m.cursor].MeetingID
		}
		return ""
	}
	if m.cursor >= 0 && m.cursor < len(m.meetings) {
		return m.meetings[m.cursor].MeetingID
	}
	return ""
}