package tui

import (
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/help"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/akunbeben/ssht/internal/config"
)

type ActionType string

const (
	ActionNone      ActionType = "none"
	ActionConnect   ActionType = "connect"
	ActionSCP       ActionType = "scp"
	ActionToggleVPN ActionType = "toggle_vpn"
)

type SCPDirection string

const (
	SCPDownload SCPDirection = "download"
	SCPUpload   SCPDirection = "upload"
)

// Action is what the caller should do after the TUI exits.
type Action struct {
	Type        ActionType
	Server      *config.Server
	ProfileName string
	Direction   SCPDirection
	RemotePath  string
	LocalPath   string
}

// Session is the state that outlives one run of the TUI. The caller keeps it
// between runs. The TUI reads it and updates it.
type Session struct {
	SelectID      string           // server to put the cursor on
	Filter        string           // search text to start with
	Notice        string           // shown once in the status line
	LastUsed      map[string]int64 // server ID to unix seconds of the last connection
	Imports       []config.Server  // servers found in shell history that the profile lacks
	ImportProfile string           // profile the imports were found for
	Sync          *Sync            // nil when sync is off
}

// Sync lets the TUI pull in the background instead of before it opens.
type Sync struct {
	Fetch     func() error         // slow network download; the TUI clears it once started
	Integrate func() (bool, error) // fast local step; reports whether config files changed
	Err       string               // last sync failure, empty when healthy
}

type syncFetchedMsg struct{ err error }

type statusKind int

const (
	statusInfo statusKind = iota
	statusOK
	statusErr
)

type clearStatusMsg int

type model struct {
	cfg         *config.Config
	profileName string
	filtered    []config.Server
	cursor      int
	offset      int
	filter      textinput.Model
	dialog      dialog
	help        help.Model
	masked      bool
	action      Action
	session     *Session
	syncing     bool
	now         func() time.Time

	status     string
	statusKind statusKind
	statusSeq  int

	width, height int
}

// Run starts the TUI on the given profile and returns the chosen action.
func Run(cfg *config.Config, profileName string, session *Session) (Action, error) {
	m := newModel(cfg, profileName)
	m.session = session
	m.filter.SetValue(session.Filter)
	m.applyFilter()
	m.selectID(session.SelectID)
	session.Filter = ""
	if _, err := tea.NewProgram(m, tea.WithAltScreen()).Run(); err != nil {
		return Action{}, err
	}
	m.action.ProfileName = m.profileName
	return m.action, nil
}

func newModel(cfg *config.Config, profileName string) *model {
	m := &model{
		cfg:         cfg,
		profileName: profileName,
		filter:      newInput("name, address, tag, note", ""),
		help:        newHelp(),
		masked:      cfg.PrivacyMode,
		action:      Action{Type: ActionNone},
		session:     &Session{},
		now:         time.Now,
	}
	m.applyFilter()
	return m
}

func newInput(placeholder, value string) textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = placeholder
	ti.CharLimit = 4096
	ti.TextStyle = textStyle
	ti.PlaceholderStyle = faintStyle
	ti.Cursor.Style = accentStyle
	ti.Cursor.SetMode(cursor.CursorStatic)
	ti.SetValue(value)
	return ti
}

func newHelp() help.Model {
	h := help.New()
	h.ShortSeparator = faintStyle.Render(" · ")
	h.Styles.ShortKey = textStyle
	h.Styles.ShortDesc = mutedStyle
	h.Styles.FullKey = textStyle
	h.Styles.FullDesc = mutedStyle
	h.Styles.Ellipsis = faintStyle
	return h
}

// Init shows what the caller left in the session and starts the background
// pull. The list is usable while the pull runs.
func (m *model) Init() tea.Cmd {
	var cmds []tea.Cmd
	s := m.session
	switch {
	case s.Notice != "":
		cmds = append(cmds, m.setStatus(statusOK, s.Notice))
		s.Notice = ""
	case s.Sync != nil && s.Sync.Err != "":
		cmds = append(cmds, m.setStatus(statusErr, "Last sync failed: "+s.Sync.Err))
	}
	if s.Sync != nil && s.Sync.Fetch != nil {
		fetch := s.Sync.Fetch
		s.Sync.Fetch = nil
		m.syncing = true
		cmds = append(cmds, func() tea.Msg { return syncFetchedMsg{err: fetch()} })
	}
	return tea.Batch(cmds...)
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.clampScroll()
	case clearStatusMsg:
		if int(msg) == m.statusSeq {
			m.status = ""
		}
	case syncFetchedMsg:
		return m, m.syncFetched(msg.err)
	case keyGeneratedMsg:
		if msg.err != nil {
			return m, m.setStatus(statusErr, msg.err.Error())
		}
		if msg.install != nil {
			return m, m.installKey(*msg.install, msg.path)
		}
		return m, m.setStatus(statusOK, "Created "+shortPath(msg.path)+".pub")
	case keyInstalledMsg:
		return m, m.keyInstalled(msg)
	case keyVerifiedMsg:
		return m, m.keyVerified(msg)
	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if m.dialog != nil {
			var cmd tea.Cmd
			m.dialog, cmd = m.dialog.update(m, msg)
			return m, cmd
		}
		return m, m.updateBrowse(msg)
	}
	return m, nil
}

func (m *model) View() string {
	if m.width == 0 {
		return ""
	}
	base := m.browseView()
	if m.dialog == nil {
		return base
	}
	return overlay(dim(base), m.dialogView(), m.width)
}

func (m *model) setStatus(kind statusKind, text string) tea.Cmd {
	m.status, m.statusKind = text, kind
	m.statusSeq++
	seq := m.statusSeq
	wait := 3 * time.Second
	if kind == statusErr {
		wait = 8 * time.Second
	}
	return tea.Tick(wait, func(time.Time) tea.Msg { return clearStatusMsg(seq) })
}
