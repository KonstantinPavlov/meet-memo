package tui

import (
	"os"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/client"
	"github.com/charmbracelet/bubbles/filepicker"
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
	modalPickFileCreate
	modalEnterTitle
	modalPickFileAdd
	modalConfirmDelete
	modalChat
	modalEvents
)

type chatEntry struct {
	Role string
	Text string
	At   time.Time
}

type eventEntry struct {
	At   time.Time
	Text string
}

type Model struct {
	client client.API

	width  int
	height int

	focus     paneFocus
	activeTab detailTab
	modal     modalMode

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
	pickedFile   string

	// История переписки и событий по каждой встрече (ключ — meetingID)
	chatHistory  map[string][]chatEntry
	eventHistory map[string][]eventEntry
	lastStatus   map[string]string
	lastError    map[string]string

	searchInput    textinput.Model
	titleInput     textinput.Model
	chatInput      textinput.Model
	filepicker     filepicker.Model
	viewport       viewport.Model
	chatViewport   viewport.Model
	eventsViewport viewport.Model
	spinner        spinner.Model
}

func NewModel(c client.API) Model {
	ti := textinput.New()
	ti.Placeholder = "Search meetings..."
	ti.CharLimit = 128

	titleIn := textinput.New()
	titleIn.Placeholder = "Meeting title..."
	titleIn.CharLimit = 128

	chatIn := textinput.New()
	chatIn.Placeholder = "Ask about this meeting..."
	chatIn.CharLimit = 1024

	fp := filepicker.New()
	fp.AllowedTypes = []string{".mp3", ".m4a", ".wav", ".ogg", ".flac", ".aac", ".mp4", ".txt"}
	fp.ShowHidden = false
	fp.ShowSize = true
	fp.ShowPermissions = false
	if dir, err := os.Getwd(); err == nil {
		fp.CurrentDirectory = dir
	} else if home, err := os.UserHomeDir(); err == nil {
		fp.CurrentDirectory = home
	}

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	return Model{
		client:         c,
		focus:          focusList,
		activeTab:      tabSummary,
		loading:        true,
		chatHistory:    make(map[string][]chatEntry),
		eventHistory:   make(map[string][]eventEntry),
		lastStatus:     make(map[string]string),
		lastError:      make(map[string]string),
		searchInput:    ti,
		titleInput:     titleIn,
		chatInput:      chatIn,
		filepicker:     fp,
		viewport:       viewport.New(0, 0),
		chatViewport:   viewport.New(0, 0),
		eventsViewport: viewport.New(0, 0),
		spinner:        sp,
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(
		m.spinner.Tick,
		m.filepicker.Init(),
		cmdLoadMe(m.client),
		cmdLoadList(m.client, 50, 0),
		cmdPollTick(),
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

func (m *Model) recordEvent(meetingID, text string) {
	if meetingID == "" || text == "" {
		return
	}
	m.eventHistory[meetingID] = append(m.eventHistory[meetingID], eventEntry{
		At:   time.Now(),
		Text: text,
	})
}

func isProcessingStatus(status string) bool {
	switch status {
	case "created", "processing", "transcribed", "summarized", "queued":
		return true
	default:
		return false
	}
}