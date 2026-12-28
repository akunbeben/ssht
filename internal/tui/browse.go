package tui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/akunbeben/ssht/internal/config"
	"github.com/akunbeben/ssht/internal/vpn"
)

// command is a browse action. The same list drives key handling and the palette.
type command struct {
	binding     key.Binding
	name        string
	needsServer bool
	run         func(m *model) tea.Cmd
}

func (m *model) commands() []command {
	return []command{
		{keys.Connect, "Connect", true, (*model).connect},
		{keys.SCP, "Transfer files (SCP)", true, (*model).openSCP},
		{keys.Details, "Server details", true, (*model).openDetails},
		{keys.Add, "Add server", false, (*model).openAdd},
		{keys.Edit, "Edit server", true, (*model).openEdit},
		{keys.Copy, "Duplicate server", true, (*model).openCopy},
		{keys.Move, "Move server to profile", true, (*model).openMove},
		{keys.Delete, "Delete server", true, (*model).openDelete},
		{keys.CopyCmd, "Copy ssh command", true, (*model).copyCommand},
		{keys.Install, "Install SSH key on server", true, (*model).openInstallKey},
		{keys.AgentAccess, "Agent access", true, (*model).openAgentAccess},
		{keys.Profiles, "Switch profile", false, (*model).openProfiles},
		{keys.RenameProfile, "Rename profile", false, (*model).openRenameProfile},
		{keys.DeleteProfile, "Delete profile", false, (*model).openDeleteProfile},
		{keys.VPN, "Profile VPN settings", false, (*model).openVPN},
		{keys.VPNToggle, "Toggle system VPN", false, (*model).toggleSystemVPN},
		{keys.History, "Import servers from history", false, (*model).openImport},
		{keys.Search, "Search", false, (*model).focusSearch},
		{keys.Sort, "Change sort", false, (*model).cycleSort},
		{keys.SortDir, "Reverse sort", false, (*model).reverseSort},
		{keys.Privacy, "Mask sensitive details", false, (*model).togglePrivacy},
		{keys.Keys, "SSH public keys", false, (*model).openKeys},
		{keys.Help, "Keyboard shortcuts", false, (*model).openHelp},
	}
}

func (m *model) run(c command) tea.Cmd {
	if c.needsServer && len(m.filtered) == 0 {
		return m.setStatus(statusInfo, "No server selected")
	}
	return c.run(m)
}

func (m *model) updateBrowse(msg tea.KeyMsg) tea.Cmd {
	if m.filter.Focused() {
		return m.updateFilter(msg)
	}
	switch {
	case key.Matches(msg, keys.Clear):
		if m.filter.Value() != "" {
			m.filter.SetValue("")
			m.applyFilter()
			return nil
		}
		// Esc closes things everywhere else, so it must not close the app.
		return m.setStatus(statusInfo, "Press q to quit")
	case key.Matches(msg, keys.Quit):
		return tea.Quit
	case key.Matches(msg, keys.Actions):
		return m.openPalette()
	case key.Matches(msg, keys.Up):
		m.moveCursor(-1)
	case key.Matches(msg, keys.Down):
		m.moveCursor(1)
	case key.Matches(msg, keys.PageUp):
		m.moveCursor(-m.listRows())
	case key.Matches(msg, keys.PageDown):
		m.moveCursor(m.listRows())
	case key.Matches(msg, keys.Top):
		m.moveCursor(-len(m.filtered))
	case key.Matches(msg, keys.Bottom):
		m.moveCursor(len(m.filtered))
	default:
		for _, c := range m.commands() {
			if key.Matches(msg, c.binding) {
				return m.run(c)
			}
		}
	}
	return nil
}

func (m *model) updateFilter(msg tea.KeyMsg) tea.Cmd {
	switch {
	case key.Matches(msg, keys.Clear):
		m.filter.SetValue("")
		m.filter.Blur()
		m.applyFilter()
		return nil
	case key.Matches(msg, keys.KeepFilter):
		m.filter.Blur()
		return nil
	case key.Matches(msg, keys.Connect):
		m.filter.Blur()
		return m.run(m.commands()[0])
	case key.Matches(msg, keyListUp):
		m.moveCursor(-1)
		return nil
	case key.Matches(msg, keyListDn):
		m.moveCursor(1)
		return nil
	}
	before := m.filter.Value()
	var cmd tea.Cmd
	m.filter, cmd = m.filter.Update(msg)
	if m.filter.Value() != before {
		m.cursor = 0
		m.applyFilter()
		m.cursor, m.offset = 0, 0
	}
	return cmd
}

func (m *model) connect() tea.Cmd {
	s, _ := m.selected()
	m.action = Action{Type: ActionConnect, Server: &s}
	return tea.Quit
}

func (m *model) focusSearch() tea.Cmd {
	return m.filter.Focus()
}

func (m *model) togglePrivacy() tea.Cmd {
	m.masked = !m.masked
	m.cfg.PrivacyMode = m.masked
	if m.masked {
		return m.save("Sensitive details masked")
	}
	return m.save("Sensitive details visible")
}

func (m *model) toggleSystemVPN() tea.Cmd {
	if m.profile().VPN == nil {
		return m.setStatus(statusInfo, "This profile has no VPN. Press v to set one.")
	}
	if t := normalizeVPNType(m.profile().VPN.Type); t != "wireguard" {
		return m.setStatus(statusInfo, "System VPN needs a WireGuard profile. SSH already goes through "+t+".")
	}
	if !vpn.HasWgQuick() {
		return m.setStatus(statusErr, "wg-quick not found. Install wireguard-tools first.")
	}
	m.action = Action{Type: ActionToggleVPN}
	return tea.Quit
}

// Layout, top to bottom: profiles, search, server list, a few lines about
// the selected server, status, key hints. A dialog takes the place of the
// lines about the server and grows upward from the bottom.
const margin = 2

func (m *model) viewWidth() int { return max(m.width, 20) }

// roomy reports whether there is height to spare for blank lines between
// the parts of the screen.
func (m *model) roomy() bool { return m.height >= 16 }

func (m *model) bodyHeight() int {
	chrome := 4 // profiles, search, status, hints
	if m.roomy() {
		chrome += 2
	}
	return max(m.height-chrome, 2)
}

// aboutLines is the height of the lines about the selected server,
// including the blank line above them. It must not depend on which server is
// selected, or the list would grow and shrink as the cursor moves.
func (m *model) aboutLines() int {
	switch {
	case len(m.filtered) == 0:
		return 0
	case !m.roomy():
		return 1
	}
	return 3
}

func (m *model) listRows() int {
	return max(m.bodyHeight()-m.aboutLines(), 1)
}

func (m *model) browseView() string {
	w := m.viewWidth()
	lines := []string{m.profilesView(w)}
	if m.roomy() {
		lines = append(lines, "")
	}
	lines = append(lines, m.searchView(w))
	if m.roomy() {
		lines = append(lines, "")
	}
	lines = append(lines, m.bodyView(w, m.bodyHeight()), m.statusView(w), m.hintsView(w))
	return strings.Join(lines, "\n")
}

// profilesView lists the profiles with the current one marked, and the state
// of that profile at the far end.
func (m *model) profilesView(w int) string {
	var state []string
	if v := m.profile().VPN; v != nil {
		state = append(state, mutedStyle.Render("vpn "+normalizeVPNType(v.Type)))
	}
	if m.masked {
		state = append(state, mutedStyle.Render("masked"))
	}
	if n := len(m.pendingImports()); n > 0 {
		state = append(state, accentStyle.Render(fmt.Sprintf("%d new in history, press H", n)))
	}
	if m.cfg.SyncEnabled {
		switch {
		case m.syncing:
			state = append(state, mutedStyle.Render("syncing"))
		case m.session.Sync != nil && m.session.Sync.Err != "":
			state = append(state, badStyle.Render("sync failed"))
		default:
			state = append(state, mutedStyle.Render("synced"))
		}
	}
	right := strings.Join(state, faintStyle.Render(" · "))

	left := strings.Repeat(" ", margin) + m.tabs(w-2*margin-lipgloss.Width(right)-3)
	gap := w - margin - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 2 {
		return ansi.Truncate(left, w, "")
	}
	return left + strings.Repeat(" ", gap) + right
}

// tabs renders the profile names within room cells. The current profile is
// always shown. Profiles that do not fit are counted at the end.
func (m *model) tabs(room int) string {
	names := m.profileNames()
	shown := names
	for len(shown) > 1 && tabsWidth(shown, len(names)-len(shown)) > room {
		// Drop the last tab that is not the current profile.
		i := len(shown) - 1
		if shown[i] == m.profileName {
			i--
		}
		shown = slices.Delete(slices.Clone(shown), i, i+1)
	}
	parts := make([]string, 0, len(shown)+1)
	for _, n := range shown {
		if n == m.profileName {
			parts = append(parts, accentStyle.Render(n))
		} else {
			parts = append(parts, faintStyle.Render(n))
		}
	}
	if hidden := len(names) - len(shown); hidden > 0 {
		parts = append(parts, faintStyle.Render(fmt.Sprintf("+%d", hidden)))
	}
	return strings.Join(parts, "   ")
}

func tabsWidth(names []string, hidden int) int {
	w := 3 * (len(names) - 1)
	for _, n := range names {
		w += ansi.StringWidth(n)
	}
	if hidden > 0 {
		w += len(fmt.Sprint(hidden)) + 4
	}
	return w
}

func (m *model) searchView(w int) string {
	total := len(m.profile().Servers)
	count := plural(total, "server")
	if m.filter.Value() != "" && total > 0 {
		count = fmt.Sprintf("%d of %d", len(m.filtered), total)
	}
	// A list longer than the screen shows where the cursor is in it.
	if m.filter.Value() == "" && len(m.filtered) > m.listRows() {
		count = fmt.Sprintf("%d of %s", m.cursor+1, count)
	}
	// The list order is otherwise invisible once its status message is gone.
	if m.filter.Value() == "" && (m.cfg.SortBy != sortAdded || m.cfg.SortDesc) {
		count = "by " + sortLabel(m.cfg.SortBy, m.cfg.SortDesc) + " · " + count
	}

	pad := strings.Repeat(" ", margin)
	var left string
	switch {
	case m.filter.Focused():
		left = pad + accentStyle.Render("/ ") + inputView(m.filter, max(w-2*margin-2-len(count)-2, 4), true)
	case m.filter.Value() != "":
		left = pad + mutedStyle.Render("/ ") + textStyle.Render(m.filter.Value()) + faintStyle.Render("   esc clears")
	case len(m.filtered) == 0 && m.dialog == nil:
		left = pad + caretMark + faintStyle.Render("/ search") // nothing to point at in the list
	default:
		left = pad + faintStyle.Render("/ search")
	}
	gap := w - margin - lipgloss.Width(left) - len(count)
	if gap < 2 {
		return ansi.Truncate(left, w, "")
	}
	return left + strings.Repeat(" ", gap) + faintStyle.Render(count)
}

func (m *model) bodyView(w, h int) string {
	if m.dialog != nil {
		return m.dialogBody(w, h)
	}
	if len(m.filtered) == 0 {
		return block(lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, m.emptyView()), w, h)
	}
	// The lines about the server follow the list directly, so they read as
	// part of the selection and not as a footer.
	n := m.aboutLines()
	rows := min(len(m.filtered), h-n)
	return block(m.tableView(w, rows, false)+"\n"+m.aboutView(w, n), w, h)
}

func (m *model) emptyView() string {
	if q := m.filter.Value(); q != "" && len(m.profile().Servers) > 0 {
		return lipgloss.JoinVertical(lipgloss.Center,
			textStyle.Render(fmt.Sprintf("Nothing matches %q", q)),
			faintStyle.Render("esc clears the search"),
		)
	}
	return lipgloss.JoinVertical(lipgloss.Center,
		textStyle.Render("No servers in "+m.profileName+" yet"),
		"",
		hint(keys.Add)+"     "+hint(keys.Profiles),
	)
}

// block returns s as exactly h lines, each exactly w cells wide.
func block(s string, w, h int) string {
	lines := strings.Split(s, "\n")
	out := make([]string, max(h, 0))
	for i := range out {
		line := ""
		if i < len(lines) {
			line = lines[i]
		}
		out[i] = fit(line, w)
	}
	return strings.Join(out, "\n")
}

type columns struct{ name, addr, tags int }

func (c columns) total() int { return c.name + c.addr + c.tags }

// layoutColumns fits the wanted column widths into avail cells. It trims the
// columns a reader can best do without first, so one long address or name
// does not squeeze the others out.
func layoutColumns(avail int, want columns) columns {
	c := want
	shrink := func(col *int, floor int) {
		if over := c.total() - avail; over > 0 && *col > floor {
			*col -= min(over, *col-floor)
		}
	}
	shrink(&c.addr, 26)
	shrink(&c.tags, 12)
	shrink(&c.name, 18)
	shrink(&c.addr, 18)
	shrink(&c.tags, 0)
	shrink(&c.name, 12)
	if c.total() > avail {
		c.name = min(c.name, max(avail/2, 8))
		c.addr = max(avail-c.name, 0)
	}
	// Spare room goes to the tags, which are the only open-ended column.
	if spare := avail - c.total(); spare > 0 && c.tags > 0 {
		c.tags += spare
	}
	return c
}

func (m *model) columns(w int) columns {
	want := columns{name: 4, addr: 7}
	for _, s := range m.filtered {
		want.name = max(want.name, ansi.StringWidth(mask(s.Name, m.masked)))
		want.addr = max(want.addr, ansi.StringWidth(address(s, m.masked)))
		want.tags = max(want.tags, ansi.StringWidth(strings.Join(s.Tags, "  ")))
	}
	want.name = min(want.name, 28) + 4
	want.addr = min(want.addr, 40) + 4
	return layoutColumns(w-2*margin, want)
}

// cell fits text into a column and keeps a gap before the next one, also
// when the text is cut short.
func cell(text string, width int) string {
	if width <= 2 {
		return fit(text, width)
	}
	return fit(text, width-2) + "  "
}

// tableView draws h rows of servers. It scrolls on its own so the cursor
// stays visible when a dialog takes part of the height. dim renders every
// row but the selected one faint, which hands the focus to a dialog.
func (m *model) tableView(w, h int, dim bool) string {
	if h < 1 {
		return ""
	}
	c := m.columns(w)
	start := m.offset
	if m.cursor >= start+h {
		start = m.cursor - h + 1
	}
	start = max(min(start, m.cursor), 0)
	var lines []string
	for i := start; i < min(start+h, len(m.filtered)); i++ {
		lines = append(lines, m.rowView(m.filtered[i], c, w, i == m.cursor, dim))
	}
	return block(strings.Join(lines, "\n"), w, h)
}

func (m *model) rowView(s config.Server, c columns, w int, selected, dim bool) string {
	name, addr := cell(mask(s.Name, m.masked), c.name), cell(address(s, m.masked), c.addr)
	switch {
	case selected:
		// The terminal's own cursor points at the selected row. ssht draws
		// no pointer of its own.
		sel := selectedStyle
		pointer := ""
		if m.dialog == nil && !m.filter.Focused() {
			pointer = caretMark
		}
		row := pointer + sel.Render("  ") + sel.Bold(true).Render(name) + sel.Foreground(colorMuted).Render(addr) + m.tagsCell(s.Tags, c.tags, sel)
		return row + sel.Render(strings.Repeat(" ", max(w-lipgloss.Width(row), 0)))
	case dim:
		return strings.Repeat(" ", margin) + faintStyle.Render(name+addr+fit(strings.Join(s.Tags, "  "), c.tags))
	}
	return strings.Repeat(" ", margin) + textStyle.Render(name) + mutedStyle.Render(addr) + m.tagsCell(s.Tags, c.tags, lipgloss.NewStyle())
}

// tagsCell renders tags, each in its own color, within width cells. base
// carries the row background.
func (m *model) tagsCell(tags []string, width int, base lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	palette := tagPalette(m.profile().Servers)
	var b strings.Builder
	used := 0
	for i, tag := range tags {
		need := ansi.StringWidth(tag)
		if i > 0 {
			need += 2
		}
		if used+need > width {
			if used < width {
				b.WriteString(base.Foreground(colorFaint).Render("…"))
				used++
			}
			break
		}
		if i > 0 {
			b.WriteString(base.Render("  "))
		}
		b.WriteString(base.Foreground(palette[tag]).Render(tag))
		used += need
	}
	return b.String() + base.Render(strings.Repeat(" ", max(width-used, 0)))
}

// aboutView is n lines about the selected server under the list: a blank
// line, a line of facts followed by its note, and the command ssht runs.
// Press i for everything.
func (m *model) aboutView(w, n int) string {
	s, _ := m.selected()
	pad := strings.Repeat(" ", margin)
	room := w - 2*margin
	command := pad + faintStyle.Render(ansi.Truncate(sshCommand(s, m.masked), room, "…"))
	if n < 2 {
		return fit(command, w)
	}

	var facts []string
	if label := accessLabel(m.access, s, m.now()); label != "" {
		facts = append(facts, "open to agents, "+label)
	}
	switch name, source := effectiveVPN(s, m.profile().VPN); source {
	case "server":
		facts = append(facts, "through its own "+name)
	case "profile":
		facts = append(facts, "through "+name)
	}
	if s.KeyPath != "" && !m.masked {
		facts = append(facts, "key "+filepath.Base(s.KeyPath))
	}
	if t := m.session.LastUsed[s.ID]; t > 0 {
		facts = append(facts, "used "+ago(m.now(), t))
	} else {
		facts = append(facts, "never used")
	}

	summary := mutedStyle.Render(strings.Join(facts, " · "))
	if s.Note != "" && !m.masked {
		summary += faintStyle.Render(" · ") + textStyle.Render(s.Note)
	}
	return block("\n"+pad+ansi.Truncate(summary, room, "…")+"\n"+command, w, n)
}

// detailLines is everything ssht knows about a server, wrapped to width.
func (m *model) detailLines(s config.Server, width int) []string {
	row := func(label, value string) string {
		return lipgloss.JoinHorizontal(lipgloss.Top, labelStyle.Render(fit(label, 10)), lipgloss.NewStyle().Width(max(width-10, 1)).Render(value))
	}

	vpnText := "none"
	if name, source := effectiveVPN(s, m.profile().VPN); name != "" {
		vpnText = name + faintStyle.Render(" from the "+source)
	}
	keyText := "default identity"
	if s.KeyPath != "" {
		keyText = mask(s.KeyPath, m.masked)
	}

	blocks := []string{
		row("Name", textStyle.Render(mask(s.Name, m.masked))),
		row("Address", textStyle.Render(address(s, m.masked))),
		row("VPN", textStyle.Render(vpnText)),
		row("Key", textStyle.Render(keyText)),
	}
	if len(s.Tags) > 0 {
		blocks = append(blocks, row("Tags", m.tagsCell(s.Tags, max(width-10, 1), lipgloss.NewStyle())))
	}
	if s.Note != "" && !m.masked {
		blocks = append(blocks, row("Note", textStyle.Render(s.Note)))
	}
	if t := m.session.LastUsed[s.ID]; t > 0 {
		blocks = append(blocks, row("Last used", textStyle.Render(ago(m.now(), t))))
	}
	agents := "closed"
	if label := accessLabel(m.access, s, m.now()); label != "" {
		agents = label
	}
	blocks = append(blocks, row("Agents", textStyle.Render(agents)))
	blocks = append(blocks, row("Command", mutedStyle.Render(sshCommand(s, m.masked))))
	return strings.Split(strings.Join(blocks, "\n"), "\n")
}

// statusView is the line for messages. Key hints stay visible under it.
func (m *model) statusView(w int) string {
	if m.status == "" {
		return ""
	}
	style := map[statusKind]lipgloss.Style{statusInfo: mutedStyle, statusOK: goodStyle, statusErr: badStyle}[m.statusKind]
	return strings.Repeat(" ", margin) + style.Render(ansi.Truncate(m.status, w-2*margin, "…"))
}

// hint draws one key hint: the key, then what it does.
func hint(b key.Binding) string {
	return textStyle.Render(b.Help().Key) + faintStyle.Render(" "+b.Help().Desc)
}

func (m *model) hintsView(w int) string {
	// A long error borrows this line, so it can be read in full.
	if room := w - 2*margin; m.statusKind == statusErr && ansi.StringWidth(m.status) > room {
		rest := strings.TrimSpace(ansi.Cut(m.status, room-1, 3*room))
		return strings.Repeat(" ", margin) + badStyle.Render(ansi.Truncate(rest, room, "…"))
	}
	switch {
	case m.dialog != nil:
		return m.fitHints(w, 1, m.dialog.bindings()...)
	case m.filter.Focused() && len(m.filtered) == 0:
		return m.fitHints(w, 1, keys.Clear)
	case m.filter.Focused():
		return m.fitHints(w, 1, keys.Connect, keyListUp, keyListDn, keys.KeepFilter, keys.Clear)
	case len(m.filtered) == 0:
		return m.fitHints(w, 2, keys.Add, keys.Profiles, keys.Actions, keys.Help, keys.Quit)
	}
	return m.fitHints(w, 2, keys.Connect, keys.Search, keys.Add, keys.Edit, keys.Actions, keys.Help, keys.Quit)
}

// fitHints renders one line of key hints within w. When they do not fit it
// drops hints from the middle. The first hint and the last keepTail hints,
// such as help and quit, always stay.
func (m *model) fitHints(w, keepTail int, bindings ...key.Binding) string {
	for {
		parts := make([]string, len(bindings))
		for i, b := range bindings {
			parts[i] = hint(b)
		}
		line := strings.Repeat(" ", margin) + strings.Join(parts, "    ")
		drop := len(bindings) - keepTail - 1
		if lipgloss.Width(line) <= w-margin || drop < 1 {
			return ansi.Truncate(line, w, "")
		}
		bindings = slices.Delete(slices.Clone(bindings), drop, drop+1)
	}
}
