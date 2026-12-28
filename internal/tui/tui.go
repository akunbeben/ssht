package tui

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/akunbeben/ssht/internal/agent"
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
	masked      bool
	action      Action
	session     *Session
	syncing     bool
	access      agent.Access // servers open to agents, as last read from disk
	accessErr   error        // why they could not be read
	now         func() time.Time
	caret       *atomic.Int64 // where the text cursor is, for caretWriter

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
	_ = m.loadAccess() // Init reports a failure
	// Ask the terminal to turn the wheel into arrow keys on this screen. The
	// app does not capture the mouse, so the pointer and text selection stay
	// the terminal's own.
	fmt.Fprint(os.Stdout, "\x1b[?1007h")
	out := &caretWriter{File: os.Stdout, caret: m.caret}
	if _, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithOutput(out)).Run(); err != nil {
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
		masked:      cfg.PrivacyMode,
		action:      Action{Type: ActionNone},
		session:     &Session{},
		now:         time.Now,
		caret:       new(atomic.Int64),
	}
	m.applyFilter()
	return m
}

func newInput(placeholder, value string) textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = placeholder
	ti.CharLimit = 4096
	ti.SetValue(value)
	return ti
}

// caretMark marks where the text cursor belongs in a rendered view. It is an
// escape sequence that draws nothing, so it takes no room, and it makes a
// frame differ when only the cursor moved.
const caretMark = "\x1b[0;0m"

// inputView renders a text input within w cells. A focused input carries
// caretMark, and the terminal's cursor is placed there.
func inputView(ti textinput.Model, w int, focused bool) string {
	value := []rune(ti.Value())
	if len(value) == 0 {
		placeholder := faintStyle.Render(ansi.Truncate(ti.Placeholder, w, "…"))
		if focused {
			return caretMark + placeholder
		}
		return placeholder
	}
	if !focused {
		return textStyle.Render(ansi.Truncate(string(value), w, "…"))
	}
	// Scroll so the cursor, which may sit one past the end, stays in view.
	pos := min(ti.Position(), len(value))
	start := max(pos-(w-1), 0)
	end := min(start+w, len(value))
	return textStyle.Render(string(value[start:pos])) + caretMark + textStyle.Render(string(value[pos:end]))
}

// locateCaret finds caretMark in a view. It returns 0 when there is none,
// and otherwise packs the row and column for caretWriter.
func locateCaret(view string) int64 {
	for row, line := range strings.Split(view, "\n") {
		if i := strings.Index(line, caretMark); i >= 0 {
			return 1<<40 | int64(row)<<20 | int64(ansi.StringWidth(line[:i]))
		}
	}
	return 0
}

// caretWriter is the program's output. After each frame it puts the
// terminal's own cursor where the view marked it: in the focused input, or
// else on the selected row. ssht never hides the cursor or draws one itself,
// so it keeps the shape and blink the user set up in their terminal.
type caretWriter struct {
	*os.File
	caret *atomic.Int64
}

func (c *caretWriter) Write(p []byte) (int, error) {
	n, err := c.File.Write(p)
	// Frames start by homing the cursor. Other writes, such as leaving the
	// alternate screen, must be left alone.
	if err == nil && bytes.HasPrefix(p, []byte(ansi.CursorHomePosition)) {
		if v := c.caret.Load(); v != 0 {
			fmt.Fprintf(c.File, "\x1b[%d;%dH", (v>>20)&0xFFFFF+1, v&0xFFFFF+1)
		}
		fmt.Fprint(c.File, "\x1b[?25h")
	}
	return n, err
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
	if m.accessErr != nil {
		cmds = append(cmds, m.setStatus(statusErr, "Couldn't load agent access: "+m.accessErr.Error()))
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
	view := m.browseView()
	m.caret.Store(locateCaret(view))
	return view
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
