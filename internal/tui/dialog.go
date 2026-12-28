package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/akunbeben/ssht/internal/config"
)

// dialog is a modal drawn over the server list. update returns the next
// dialog to show, or nil to close it.
type dialog interface {
	title() string
	update(m *model, msg tea.KeyMsg) (dialog, tea.Cmd)
	view(m *model, width, height int) string
	bindings() []key.Binding
}

// dialogBody draws the open dialog at the bottom of the body, where the
// lines about the selected server were. It is as tall as its content needs.
// The list above it goes faint except for the selected row, which stays in
// view. Key hints for the dialog show in the footer, where hints always are.
func (m *model) dialogBody(w, h int) string {
	title := accentStyle
	if c, ok := m.dialog.(*confirmDialog); ok && c.danger {
		title = badStyle.Bold(true)
	}
	pad := strings.Repeat(" ", margin)

	// Keep a few rows of the list when there is room for them.
	listMin := 0
	if _, whole := m.dialog.(*helpDialog); !whole && len(m.filtered) > 0 && h >= 12 {
		listMin = 3
	}
	room := max(h-3-listMin, 1) // blank, title, blank
	content := strings.Split(m.dialog.view(m, w-2*margin, room), "\n")
	sheet := min(len(content), room)

	var out []string
	if listMin > 0 {
		out = append(out, m.tableView(w, min(len(m.filtered), h-3-sheet), true))
	} else {
		sheet = room
	}
	for i := range content {
		content[i] = pad + content[i]
	}
	// The terminal's cursor is always somewhere. A dialog without an input
	// or a list of its own gets it at its title.
	heading := pad + title.Render(m.dialog.title())
	if !strings.Contains(strings.Join(content[:min(sheet, len(content))], ""), caretMark) {
		heading = caretMark + heading
	}
	out = append(out, "", heading, "", block(strings.Join(content, "\n"), w, sheet))
	return block(strings.Join(out, "\n"), w, h)
}

type confirmDialog struct {
	heading string
	body    string
	danger  bool
	onYes   func(m *model) (dialog, tea.Cmd)
	onNo    func(m *model) dialog
}

func (d *confirmDialog) title() string { return d.heading }

func (d *confirmDialog) update(m *model, msg tea.KeyMsg) (dialog, tea.Cmd) {
	switch {
	case key.Matches(msg, keyYes):
		return d.onYes(m)
	case key.Matches(msg, keyNo):
		if d.onNo != nil {
			return d.onNo(m), nil
		}
		return nil, nil
	}
	return d, nil
}

func (d *confirmDialog) view(m *model, w, _ int) string {
	return textStyle.Width(w).Render(d.body)
}

func (d *confirmDialog) bindings() []key.Binding { return []key.Binding{keyYes, keyNo} }

// helpDialog lists every key, grouped by what it acts on. It scrolls when
// the terminal is too short.
type helpDialog struct{ offset int }

func (m *model) openHelp() tea.Cmd {
	m.dialog = &helpDialog{}
	return nil
}

func (d *helpDialog) title() string { return "Keyboard shortcuts" }

func (d *helpDialog) update(m *model, msg tea.KeyMsg) (dialog, tea.Cmd) {
	switch {
	case key.Matches(msg, keyClose, keys.Help, keys.Quit):
		return nil, nil
	case key.Matches(msg, keys.Down):
		d.offset++
	case key.Matches(msg, keys.Up):
		d.offset = max(d.offset-1, 0)
	}
	return d, nil
}

type helpGroup struct {
	title    string
	bindings []key.Binding
}

func helpGroups() []helpGroup {
	return []helpGroup{
		{"Move around", []key.Binding{keys.Up, keys.Down, keys.Top, keys.Bottom, keys.PageUp, keys.PageDown, keys.Search, keys.Clear}},
		{"Server", []key.Binding{keys.Connect, keys.SCP, keys.Details, keys.Add, keys.Edit, keys.Copy, keys.Move, keys.Delete, keys.CopyCmd, keys.Install, keys.AgentAccess}},
		{"Profile and app", []key.Binding{keys.Profiles, keys.VPN, keys.VPNToggle, keys.History, keys.Keys, keys.Sort, keys.SortDir, keys.Privacy, keys.Actions, keys.Quit}},
	}
}

// column renders one group as a heading and aligned key and action pairs.
func (g helpGroup) column() []string {
	keyW := 0
	for _, b := range g.bindings {
		keyW = max(keyW, ansi.StringWidth(b.Help().Key))
	}
	lines := []string{boldStyle.Render(g.title)}
	for _, b := range g.bindings {
		lines = append(lines, textStyle.Render(fit(b.Help().Key, keyW+2))+mutedStyle.Render(b.Help().Desc))
	}
	return lines
}

func (d *helpDialog) view(m *model, w, h int) string {
	var cols [][]string
	total, tallest := 0, 0
	for _, g := range helpGroups() {
		col := g.column()
		cols = append(cols, col)
		total += lipgloss.Width(strings.Join(col, "\n")) + 4
		tallest = max(tallest, len(col))
	}

	var lines []string
	if total-4 <= w {
		// Side by side.
		for row := 0; row < tallest; row++ {
			line := ""
			for _, col := range cols {
				text := ""
				if row < len(col) {
					text = col[row]
				}
				line += fit(text, lipgloss.Width(strings.Join(col, "\n"))+4)
			}
			lines = append(lines, line)
		}
	} else {
		for i, col := range cols {
			if i > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, col...)
		}
	}

	if len(lines) <= h {
		d.offset = 0
		return strings.Join(lines, "\n")
	}
	d.offset = min(d.offset, len(lines)-h+1)
	visible := lines[d.offset:min(d.offset+h-1, len(lines))]
	return strings.Join(visible, "\n") + "\n" + faintStyle.Render(fmt.Sprintf("%d of %d lines · ↑/↓ scroll", min(d.offset+h-1, len(lines)), len(lines)))
}

func (d *helpDialog) bindings() []key.Binding {
	return []key.Binding{bind("↑/↓", "scroll", "up", "down"), bind("esc", "close", "esc")}
}

// detailsDialog shows everything about the selected server. Narrow
// terminals have no side panel, so this is where the full details live.
type detailsDialog struct{ server config.Server }

func (m *model) openDetails() tea.Cmd {
	s, _ := m.selected()
	m.dialog = &detailsDialog{server: s}
	return nil
}

func (d *detailsDialog) title() string { return "Server details" }

func (d *detailsDialog) update(m *model, msg tea.KeyMsg) (dialog, tea.Cmd) {
	switch {
	case key.Matches(msg, keyClose, keys.Details, keys.Quit):
		return nil, nil
	case key.Matches(msg, keys.Connect):
		return nil, m.connect()
	case key.Matches(msg, keys.CopyCmd):
		return nil, m.copyCommand()
	case key.Matches(msg, keys.Edit):
		return nil, m.openEdit()
	}
	return d, nil
}

func (d *detailsDialog) view(m *model, w, _ int) string {
	return strings.Join(m.detailLines(d.server, w), "\n")
}

func (d *detailsDialog) bindings() []key.Binding {
	return []key.Binding{keys.Connect, keys.Edit, keys.CopyCmd, bind("esc", "close", "esc")}
}
