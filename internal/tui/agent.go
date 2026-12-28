package tui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/akunbeben/ssht/internal/agent"
	"github.com/akunbeben/ssht/internal/config"
)

// accessChoice is one row of the agent access picker.
type accessChoice struct {
	title  string
	length time.Duration // zero means until it is turned off
	off    bool
}

// accessChoices offers "Turn off" only for a server that is open now.
func accessChoices(open bool) []accessChoice {
	choices := []accessChoice{
		{title: "For 1 hour", length: time.Hour},
		{title: "For 8 hours", length: 8 * time.Hour},
		{title: "Until I turn it off"},
	}
	if open {
		choices = append(choices, accessChoice{title: "Turn off", off: true})
	}
	return choices
}

// apply returns the grants after c is picked for s.
func (c accessChoice) apply(a agent.Access, s config.Server, now time.Time) agent.Access {
	if c.off {
		return a.Deny(s)
	}
	return a.Allow(s, now, c.length)
}

// accessLabel says how long s stays open to agents. It is empty when s is
// closed.
func accessLabel(a agent.Access, s config.Server, now time.Time) string {
	g, open := a.Find(s, now)
	if !open {
		return ""
	}
	return g.Label(now)
}

func (m *model) openAgentAccess() tea.Cmd {
	s, _ := m.selected()
	choices := accessChoices(accessLabel(m.access, s, m.now()) != "")
	items := make([]pickItem, len(choices))
	for i, c := range choices {
		items[i] = pickItem{title: c.title}
	}
	p := newPicker("Agent access to "+mask(s.Name, m.masked), items, func(m *model, i int) (dialog, tea.Cmd) {
		return nil, m.setAccess(s, choices[i])
	})
	p.note = "Agents can run any command on this server as its user. ssht agent log shows what they ran."
	m.dialog = p
	return nil
}

// loadAccess reads the grants from disk. On failure every server counts as
// closed, which is how agents see it too.
func (m *model) loadAccess() error {
	access, err := agent.LoadAccess()
	m.access, m.accessErr = access, err
	return err
}

// setAccess applies c to the grants on disk, which may have changed since
// the TUI started. A file that cannot be read is left as it is.
func (m *model) setAccess(s config.Server, c accessChoice) tea.Cmd {
	if s.ID == "" {
		return m.setStatus(statusErr, "This server has no ID. Edit and save it once, then try again.")
	}
	if err := m.loadAccess(); err != nil {
		return m.setStatus(statusErr, "Couldn't change agent access: "+err.Error())
	}
	now := m.now()
	next := c.apply(m.access, s, now)
	if err := agent.SaveAccess(next); err != nil {
		return m.setStatus(statusErr, "Couldn't save agent access: "+err.Error())
	}
	m.access = next
	name := mask(s.Name, m.masked)
	if c.off {
		return m.setStatus(statusOK, name+" is closed to agents")
	}
	return m.setStatus(statusOK, name+" is open to agents, "+accessLabel(next, s, now))
}
