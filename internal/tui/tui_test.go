package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/akunbeben/ssht/internal/agent"
	"github.com/akunbeben/ssht/internal/config"
)

func testModel(t *testing.T) *model {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg := &config.Config{LastProfile: "work", Profiles: map[string]config.Profile{
		"work": {Name: "work", VPN: &config.VPNConf{Type: "wg", ConfPath: "~/wg0.conf"}, Servers: []config.Server{
			{ID: "1", Name: "api-prod", Host: "10.0.1.12", User: "deploy", Tags: []string{"prod"}, Note: "Main API box with a long note that has to wrap."},
			{ID: "2", Name: "db", Host: "db.internal.example.com", Port: 2222, User: "postgres", KeyPath: "~/.ssh/db"},
		}},
		"home": {Name: "home", Servers: []config.Server{{ID: "9", Name: "db", Host: "old", User: "root"}}},
	}}
	return newModel(cfg, "work")
}

func press(m *model, keys ...string) {
	for _, k := range keys {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "tab":
			msg = tea.KeyMsg{Type: tea.KeyTab}
		case "ctrl+s":
			msg = tea.KeyMsg{Type: tea.KeyCtrlS}
		}
		m.Update(msg)
	}
}

func TestViewsFitTerminal(t *testing.T) {
	m := testModel(t)
	for _, open := range [][]string{nil, {"/", "a"}, {"e"}, {"a"}, {"v"}, {"S"}, {"d"}, {"m"}, {"p"}, {"?"}, {":"}, {"K"}, {"H"}, {"I"}, {"A"}, {"i"}} {
		for _, size := range [][2]int{{140, 30}, {80, 24}, {40, 12}} {
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			press(m, open...)
			m.session.Imports, m.session.ImportProfile = []config.Server{{ID: "h", Name: "new", Host: "new.example.com", User: "ops"}}, "work"
			m.session.LastUsed = map[string]int64{"1": m.now().Unix() - 7200}
			lines := strings.Split(m.View(), "\n")
			if len(lines) != size[1] {
				t.Errorf("%v at %v: %d lines", open, size, len(lines))
			}
			for _, l := range lines {
				if w := ansi.StringWidth(l); w > size[0] {
					t.Errorf("%v at %v: line width %d", open, size, w)
				}
			}
			press(m, "esc")
			m.filter.SetValue("")
			m.applyFilter()
		}
	}
}

func TestDeleteSkipsFutureImport(t *testing.T) {
	m := testModel(t)
	press(m, "d", "y")
	p := m.profile()
	if len(p.Servers) != 1 || !slices.Contains(p.ImportExceptions, "deploy@10.0.1.12:22") {
		t.Fatalf("servers=%v exceptions=%v", p.Servers, p.ImportExceptions)
	}
}

func TestMoveReplacesSameNameAfterConfirm(t *testing.T) {
	m := testModel(t)
	press(m, "j", "m", "enter")
	if _, ok := m.dialog.(*confirmDialog); !ok {
		t.Fatalf("expected replace confirmation, got %T", m.dialog)
	}
	press(m, "y")
	home := m.cfg.Profiles["home"]
	if len(home.Servers) != 1 || home.Servers[0].ID != "2" {
		t.Fatalf("home servers = %v", home.Servers)
	}
	if len(m.profile().Servers) != 1 {
		t.Fatalf("work servers = %v", m.profile().Servers)
	}
}

func TestAddServerValidatesAndSaves(t *testing.T) {
	m := testModel(t)
	m.profile() // ensure profile exists
	p := m.profile()
	p.ImportExceptions = []string{"ops@new:22"}
	m.cfg.Profiles["work"] = p

	press(m, "a", "api-prod", "tab", "new", "tab", "ops", "ctrl+s")
	if f, ok := m.dialog.(*form); !ok || f.err == nil {
		t.Fatalf("expected duplicate name error, got %T", m.dialog)
	}
	f := m.dialog.(*form)
	f.fields[0].input.SetValue("new")
	press(m, "ctrl+s")
	if m.dialog != nil {
		t.Fatalf("form still open: %v", f.err)
	}
	p = m.profile()
	if len(p.Servers) != 3 || len(p.ImportExceptions) != 0 {
		t.Fatalf("servers=%d exceptions=%v", len(p.Servers), p.ImportExceptions)
	}
	if s, _ := m.selected(); s.Name != "new" || s.Port != 22 {
		t.Fatalf("selected %+v", s)
	}
}

func TestSearchEnterConnectsTopMatch(t *testing.T) {
	m := testModel(t)
	press(m, "/", "d", "b", "enter")
	if m.action.Type != ActionConnect || m.action.Server.ID != "2" {
		t.Fatalf("action = %+v", m.action)
	}
}

func TestVimKeysOnChoiceField(t *testing.T) {
	m := testModel(t)
	press(m, "S", "l")
	f := m.dialog.(*form)
	if f.value("Direction") != "upload" {
		t.Fatalf("l: direction = %s", f.value("Direction"))
	}
	press(m, "h")
	if f.value("Direction") != "download" {
		t.Fatalf("h: direction = %s", f.value("Direction"))
	}
	press(m, "j")
	if f.focus != 1 {
		t.Fatalf("j: focus = %d", f.focus)
	}
	press(m, "x", "k")
	if f.focus != 1 || f.value("Remote path") != "xk" {
		t.Fatalf("text field must keep j/k as input: focus=%d value=%q", f.focus, f.value("Remote path"))
	}
}

func TestCtrlJKMovesFilteredLists(t *testing.T) {
	m := testModel(t)
	press(m, "/")
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlJ})
	if m.cursor != 1 || !m.filter.Focused() {
		t.Fatalf("ctrl+j in search: cursor=%d", m.cursor)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	if m.cursor != 0 || m.dialog != nil {
		t.Fatalf("ctrl+k in search: cursor=%d dialog=%T", m.cursor, m.dialog)
	}
	press(m, "esc", ":")
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlJ})
	if p := m.dialog.(*picker); p.cursor != 1 {
		t.Fatalf("ctrl+j in palette: cursor=%d", p.cursor)
	}
}

func TestSortCyclesAndPersists(t *testing.T) {
	m := testModel(t)
	p := m.profile()
	p.Servers = append(p.Servers, config.Server{ID: "3", Name: "Cache", Host: "a.example.com", User: "ops"})
	m.cfg.Profiles["work"] = p
	m.applyFilter()

	names := func() string {
		var out []string
		for _, s := range m.filtered {
			out = append(out, s.Name)
		}
		return strings.Join(out, ",")
	}
	if got := names(); got != "api-prod,db,Cache" {
		t.Fatalf("added order = %s", got)
	}
	press(m, "o")
	if got := names(); got != "api-prod,Cache,db" || m.cfg.SortBy != sortName {
		t.Fatalf("name sort = %s", got)
	}
	press(m, "O")
	if got := names(); got != "db,Cache,api-prod" {
		t.Fatalf("name desc = %s", got)
	}
	press(m, "o")
	if got := names(); got != "db,Cache,api-prod" || m.cfg.SortBy != sortAddress {
		t.Fatalf("address desc = %s", got)
	}
	if p := m.profile(); p.Servers[0].Name != "api-prod" {
		t.Fatalf("sorting must not reorder stored servers: %v", p.Servers)
	}
	loaded, err := config.Load()
	if err != nil || loaded.SortBy != sortAddress || !loaded.SortDesc {
		t.Fatalf("persisted sort = %q desc=%v err=%v", loaded.SortBy, loaded.SortDesc, err)
	}
}

func TestKeyInstallSavesKeyOnlyAfterVerify(t *testing.T) {
	m := testModel(t)
	job := keyJob{profile: "work", server: m.profile().Servers[0], keyPath: "/keys/id_ed25519"}

	m.Update(keyInstalledMsg{job: job, err: "Permission denied"})
	m.Update(keyVerifiedMsg{job: job, err: "Permission denied (publickey)"})
	if got := m.profile().Servers[0].KeyPath; got != "" {
		t.Fatalf("KeyPath = %q after failure, want empty", got)
	}

	m.profileName = "home" // user switched profile while the check ran
	m.Update(keyVerifiedMsg{job: job})
	if got := m.cfg.Profiles["work"].Servers[0].KeyPath; got != "/keys/id_ed25519" {
		t.Fatalf("KeyPath = %q, want /keys/id_ed25519", got)
	}
}

func TestSystemVPNToggleNeedsWireGuard(t *testing.T) {
	m := testModel(t)
	p := m.profile()
	p.VPN = &config.VPNConf{Type: "ss", ConfPath: "ss://aes-256-gcm:pw@1.2.3.4:8388"}
	m.cfg.Profiles["work"] = p

	press(m, "V")
	if m.action.Type != ActionNone || m.statusKind != statusInfo || !strings.Contains(m.status, "shadowsocks") {
		t.Fatalf("action=%v status=%q", m.action.Type, m.status)
	}
}

func TestSelectIDRestoresCursor(t *testing.T) {
	m := testModel(t)
	m.selectID("2")
	if s, _ := m.selected(); s.ID != "2" {
		t.Fatalf("selected %+v", s)
	}
	m.selectID("gone")
	if s, ok := m.selected(); !ok || s.ID != "2" {
		t.Fatalf("an unknown id must keep a valid cursor, got %+v", s)
	}
}

func TestHelpListsEveryCommand(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	press(m, "?")
	view := ansi.Strip(m.View())
	for _, c := range m.commands() {
		if c.binding.Help().Desc == keys.Help.Help().Desc || len(c.binding.Keys()) == 0 {
			continue // palette-only commands have no key to list
		}
		if !strings.Contains(view, c.binding.Help().Desc) {
			t.Errorf("help does not list %q (%s)", c.name, c.binding.Help().Desc)
		}
	}
}

func TestSearchRanksNameMatchesFirst(t *testing.T) {
	servers := []config.Server{
		{ID: "1", Name: "db", Host: "db.internal", User: "postgres"},
		{ID: "2", Name: "api-prod", Host: "10.0.1.12", User: "deploy"},
		{ID: "3", Name: "cache", Host: "prod-cache.internal", User: "ops", Tags: []string{"prod"}},
		{ID: "4", Name: "prod-web", Host: "web", User: "www"},
	}
	ids := func(q string) string {
		var out []string
		for _, s := range filterServers(servers, q) {
			out = append(out, s.ID)
		}
		return strings.Join(out, "")
	}
	// Name prefix, then name contains, then other fields. "db" has neither.
	if got := ids("prod"); got != "423" {
		t.Errorf(`"prod" = %s, want 423`, got)
	}
	// "pr" is in two names. It only fuzzy matches the user "postgres".
	if got := ids("pr"); !strings.HasPrefix(got, "42") || !strings.HasSuffix(got, "1") {
		t.Errorf(`"pr" = %s, want names first and db last`, got)
	}
	if got := ids("zzz"); got != "" {
		t.Errorf(`"zzz" = %s, want nothing`, got)
	}
}

func TestSortByLastUsed(t *testing.T) {
	servers := []config.Server{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}
	used := map[string]int64{"c": 300, "a": 100}
	var got []string
	for _, s := range sortServers(servers, sortRecent, false, used) {
		got = append(got, s.ID)
	}
	if strings.Join(got, "") != "cabd" {
		t.Fatalf("recent = %v, want c a b d", got)
	}
}

func TestSplitTarget(t *testing.T) {
	type want struct {
		user, host string
		port       int
	}
	for in, w := range map[string]want{
		"example.com":               {"", "example.com", 0},
		"deploy@example.com":        {"deploy", "example.com", 0},
		"ssh deploy@10.0.0.1:2222":  {"deploy", "10.0.0.1", 2222},
		"  root@[2001:db8::1]:22  ": {"root", "2001:db8::1", 22},
		"2001:db8::1":               {"", "2001:db8::1", 0},
		"[2001:db8::1]":             {"", "2001:db8::1", 0},
	} {
		user, host, port := splitTarget(in)
		if (want{user, host, port}) != w {
			t.Errorf("splitTarget(%q) = %q %q %d, want %+v", in, user, host, port, w)
		}
	}
}

func TestAddServerFromPastedTarget(t *testing.T) {
	m := testModel(t)
	press(m, "a", "box", "tab", "ssh ops@box.example.com:2200", "ctrl+s")
	if m.dialog != nil {
		t.Fatalf("form still open: %v", m.dialog.(*form).err)
	}
	s, _ := m.selected()
	if s.Host != "box.example.com" || s.User != "ops" || s.Port != 2200 {
		t.Fatalf("server = %+v", s)
	}
}

func TestKeyFieldCyclesThroughKeys(t *testing.T) {
	if got := cycleValue([]string{"a", "b"}, "", 1); got != "a" {
		t.Errorf("first next = %q", got)
	}
	if got := cycleValue([]string{"a", "b"}, "b", 1); got != "a" {
		t.Errorf("wraps forward = %q", got)
	}
	if got := cycleValue([]string{"a", "b"}, "typed", -1); got != "b" {
		t.Errorf("first previous = %q", got)
	}
}

func TestEscDoesNotQuit(t *testing.T) {
	m := testModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.statusKind != statusInfo || !strings.Contains(m.status, "q to quit") {
		t.Fatalf("esc must hint at q instead of quitting, status = %q", m.status)
	}
}

func TestHistoryImportFromTheList(t *testing.T) {
	found := []config.Server{
		{ID: "h1", Name: "db", Host: "db2.example.com", User: "ops", Port: 22},
		{ID: "h2", Name: "api-prod", Host: "10.0.1.12", User: "deploy", Port: 22}, // already saved
	}
	m := testModel(t)
	m.session.Imports, m.session.ImportProfile = found, "work"
	if n := len(m.pendingImports()); n != 1 {
		t.Fatalf("pending = %d, want 1", n)
	}
	press(m, "H", "enter")
	p := m.profile()
	if len(p.Servers) != 3 || p.Servers[2].Name != "db-2" || len(m.pendingImports()) != 0 {
		t.Fatalf("servers = %+v", p.Servers)
	}

	m = testModel(t)
	m.session.Imports, m.session.ImportProfile = found, "work"
	press(m, "H", "j", "enter")
	p = m.profile()
	if len(p.Servers) != 2 || !slices.Contains(p.ImportExceptions, "ops@db2.example.com:22") {
		t.Fatalf("servers=%d exceptions=%v", len(p.Servers), p.ImportExceptions)
	}
}

func TestRenameAndDeleteProfile(t *testing.T) {
	m := testModel(t)
	if _, err := m.renameProfile("home"); err == nil {
		t.Fatal("renaming onto an existing profile must fail")
	}
	if _, err := m.renameProfile("office"); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, old := loaded.Profiles["work"]; old || len(loaded.Profiles["office"].Servers) != 2 || loaded.LastProfile != "office" {
		t.Fatalf("after rename: %+v", loaded.Profiles)
	}

	m.openDeleteProfile()
	press(m, "y")
	loaded, _ = config.Load()
	if _, ok := loaded.Profiles["office"]; ok || m.profileName != "home" || loaded.LastProfile != "home" {
		t.Fatalf("after delete: profile=%s profiles=%v", m.profileName, loaded.Profiles)
	}
	m.openDeleteProfile()
	if m.dialog != nil {
		t.Fatal("the only profile must not be deletable")
	}
}

func TestBackgroundSyncReloadsOrKeepsConfig(t *testing.T) {
	m := testModel(t)
	if err := config.Save(m.cfg); err != nil {
		t.Fatal(err)
	}
	integrate := func() (bool, error) {
		// Another device added a server and the rebase wrote it to disk.
		other, _ := config.Load()
		p := other.Profiles["work"]
		p.Servers = append(p.Servers, config.Server{ID: "r", Name: "remote", Host: "r", User: "u"})
		other.Profiles["work"] = p
		return true, config.Save(other)
	}
	m.session.Sync = &Sync{Fetch: func() error { return nil }, Integrate: integrate}
	cmd := m.Init()
	if !m.syncing || m.session.Sync.Fetch != nil || cmd == nil {
		t.Fatal("Init must start the fetch once")
	}
	m.Update(syncFetchedMsg{})
	if m.syncing || len(m.profile().Servers) != 3 || len(m.filtered) != 3 {
		t.Fatalf("remote change not shown: %d servers", len(m.profile().Servers))
	}

	m.Update(syncFetchedMsg{err: errors.New("offline")})
	if m.session.Sync.Err != "offline" || m.statusKind != statusErr || len(m.profile().Servers) != 3 {
		t.Fatalf("failed sync: err=%q status=%q", m.session.Sync.Err, m.status)
	}
}

func TestAgo(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	for secs, want := range map[int64]string{10: "just now", 300: "5m ago", 7200: "2h ago", 3 * 86400: "3d ago"} {
		if got := ago(now, now.Unix()-secs); got != want {
			t.Errorf("%ds = %q, want %q", secs, got, want)
		}
	}
}

func view(m *model) []string { return strings.Split(ansi.Strip(m.View()), "\n") }

func sized(t *testing.T, w, h int) *model {
	t.Helper()
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return m
}

func TestHelpScrollsOnShortTerminals(t *testing.T) {
	m := sized(t, 40, 12)
	press(m, "?")
	before := strings.Join(view(m), "\n")
	if !strings.Contains(before, "Move around") || !strings.Contains(before, "scroll") {
		t.Fatalf("help:\n%s", before)
	}
	for range 40 {
		press(m, "j")
	}
	if after := strings.Join(view(m), "\n"); !strings.Contains(after, "quit") {
		t.Fatalf("the last shortcut must be reachable:\n%s", after)
	}
}

func lineWith(lines []string, text string) string {
	for _, l := range lines {
		if strings.Contains(l, text) {
			return l
		}
	}
	return ""
}

func TestLongNameKeepsAGapBeforeTheAddress(t *testing.T) {
	m := sized(t, 120, 20)
	p := m.profile()
	p.Servers[0].Name = "a-very-long-server-name-that-cannot-fit-the-column"
	m.cfg.Profiles["work"] = p
	m.applyFilter()
	if row := lineWith(view(m), "a-very-long"); !strings.Contains(row, "…  deploy@10.0.1.12") {
		t.Fatalf("row = %q", row)
	}
}

func TestHintsKeepHelpAndQuitWhenNarrow(t *testing.T) {
	for _, w := range []int{120, 80, 50, 40} {
		m := sized(t, w, 24)
		hints := view(m)[23]
		if !strings.Contains(hints, "connect") || !strings.Contains(hints, "help") || !strings.Contains(hints, "quit") {
			t.Errorf("width %d: %q", w, hints)
		}
	}
	m := sized(t, 80, 24)
	press(m, "/", "z", "z", "z")
	if hints := view(m)[23]; strings.Contains(hints, "connect") {
		t.Errorf("no result to connect to, but hints say: %q", hints)
	}
}

func TestLayoutColumnsSharesTheWidth(t *testing.T) {
	want := columns{name: 30, addr: 42, tags: 20}
	if got := layoutColumns(120, want); got != (columns{name: 30, addr: 42, tags: 48}) {
		t.Errorf("roomy: %+v, spare width must go to tags", got)
	}
	got := layoutColumns(70, want)
	if got.total() != 70 || got.tags < 12 || got.name < 18 || got.addr < 18 {
		t.Errorf("tight: %+v, every column must keep a usable width", got)
	}
	got = layoutColumns(24, want)
	if got.total() > 24 || got.tags != 0 || got.name == 0 || got.addr == 0 {
		t.Errorf("tiny: %+v, name and address must survive", got)
	}
}

func TestProfilesLineMarksTheCurrentOne(t *testing.T) {
	m := sized(t, 100, 20)
	top := view(m)[0]
	if !strings.Contains(top, "home") || !strings.Contains(top, "work") || !strings.Contains(top, "vpn wireguard") {
		t.Fatalf("profiles line = %q", top)
	}
	for _, n := range []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta"} {
		m.cfg.Profiles[n] = config.Profile{Name: n}
	}
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 20})
	if top = view(m)[0]; !strings.Contains(top, "work") || !strings.Contains(top, "+") {
		t.Fatalf("a crowded line must keep the current profile and count the rest: %q", top)
	}
}

func TestSearchLineShowsCountPositionAndOrder(t *testing.T) {
	m := sized(t, 120, 20)
	if line := lineWith(view(m), "/ search"); !strings.Contains(line, "2 servers") || strings.Contains(line, " of ") {
		t.Fatalf("search line = %q", line)
	}
	press(m, "o")
	if line := lineWith(view(m), "/ search"); !strings.Contains(line, "by name") {
		t.Fatalf("the sort order must stay visible: %q", line)
	}
	p := m.profile()
	for i := range 30 {
		p.Servers = append(p.Servers, config.Server{ID: "x" + string(rune('A'+i)), Name: "node", Host: "h", User: "u"})
	}
	m.cfg.Profiles["work"] = p
	m.applyFilter()
	press(m, "j", "j")
	if line := lineWith(view(m), "/ search"); !strings.Contains(line, "3 of 32 servers") {
		t.Fatalf("a long list must show the cursor position: %q", line)
	}
}

func TestAboutLinesDescribeTheSelectedServer(t *testing.T) {
	for _, size := range [][2]int{{120, 30}, {80, 24}, {64, 18}} {
		m := sized(t, size[0], size[1])
		m.session.LastUsed = map[string]int64{"1": m.now().Unix() - 7200}
		all := strings.Join(view(m), "\n")
		for _, want := range []string{"through wireguard", "used 2h ago", "ssh deploy@10.0.1.12"} {
			if !strings.Contains(all, want) {
				t.Errorf("%v: lacks %q", size, want)
			}
		}
	}
	m := sized(t, 100, 24)
	p := m.profile()
	p.Servers[0].VPN = &config.VPNConf{Type: "trojan", ConfPath: "trojan://pw@h:443"}
	m.cfg.Profiles["work"] = p
	m.applyFilter()
	if all := strings.Join(view(m), "\n"); !strings.Contains(all, "through its own trojan") || !strings.Contains(all, "has to wrap.") {
		t.Fatalf("override and note:\n%s", all)
	}
	press(m, "i")
	if all := strings.Join(view(m), "\n"); !strings.Contains(all, "Server details") || !strings.Contains(all, "Command") {
		t.Fatalf("details dialog:\n%s", all)
	}
}

func TestDialogOpensUnderTheListAndKeepsTheRow(t *testing.T) {
	for _, size := range [][2]int{{120, 24}, {80, 24}} {
		m := sized(t, size[0], size[1])
		press(m, "j", "e")
		lines := view(m)
		row, title := -1, -1
		for i, l := range lines {
			if strings.Contains(l, "postgres@db.internal") && row < 0 {
				row = i
			}
			if strings.Contains(l, "Edit server") {
				title = i
			}
		}
		if row < 0 || title < 0 || row > title {
			t.Fatalf("%v: the edited row must stay visible above the form (row %d, title %d)", size, row, title)
		}
		if hints := lines[len(lines)-1]; !strings.Contains(hints, "save") || !strings.Contains(hints, "cancel") {
			t.Fatalf("%v: dialog hints = %q", size, hints)
		}
	}
}

func TestFormErrorFocusesItsField(t *testing.T) {
	m := sized(t, 100, 30)
	press(m, "a", "new", "tab", "tab", "tab", "tab", "tab", "tab", "ctrl+s") // submit from the Note field
	f := m.dialog.(*form)
	if f.fields[f.focus].label != "Host" {
		t.Fatalf("focus = %s, want the field with the error", f.fields[f.focus].label)
	}
	lines := view(m)
	host := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "Host *") })
	if host < 0 || !strings.Contains(lines[host+1], "Host is required") {
		t.Fatalf("error not under Host:\n%s", strings.Join(lines, "\n"))
	}
	press(m, "x")
	if f.err != nil {
		t.Fatal("typing in the field must clear its error")
	}
}

func TestStatusKeepsTheKeyHints(t *testing.T) {
	m := sized(t, 120, 20)
	press(m, "o")
	lines := view(m)
	n := len(lines)
	if !strings.Contains(lines[n-2], "Sorted by name") || !strings.Contains(lines[n-1], "connect") {
		t.Fatalf("status and hints:\n%s\n%s", lines[n-2], lines[n-1])
	}
}

func TestPaletteShowsShortcuts(t *testing.T) {
	m := sized(t, 120, 24)
	press(m, ":")
	if line := lineWith(view(m), "Connect"); !strings.Contains(line, "enter") {
		t.Fatalf("palette row = %q", line)
	}
}

// ssht draws no cursor or pointer of its own. The terminal's cursor is
// always shown: on the selected row, or in the input that has focus.
func TestTerminalCursorPointsAtTheSelection(t *testing.T) {
	at := func(m *model) (string, int) {
		lines := strings.Split(m.View(), "\n")
		v := m.caret.Load()
		if v == 0 {
			t.Fatal("the cursor has no place in this view")
		}
		return ansi.Strip(lines[int(v>>20)&0xFFFFF]), int(v & 0xFFFFF)
	}

	m := sized(t, 100, 24)
	if line, col := at(m); !strings.Contains(line, "api-prod") || col != 0 {
		t.Fatalf("browse: cursor at col %d of %q, want the start of the selected row", col, line)
	}
	press(m, "j")
	if line, _ := at(m); !strings.Contains(line, "db.internal") {
		t.Fatalf("after j: cursor on %q", line)
	}
	if strings.Contains(ansi.Strip(m.View()), "▌") {
		t.Fatal("ssht must not draw its own pointer")
	}

	press(m, "/", "a", "b")
	line, col := at(m)
	if want := strings.Index(line, "ab") + 2; !strings.Contains(line, "/ ab") || col != want {
		t.Fatalf("search: cursor at col %d of %q, want %d", col, line, want)
	}

	press(m, "esc", "e")
	if line, _ := at(m); !strings.Contains(line, "Name *") {
		t.Fatalf("form: cursor on %q, want the focused field", line)
	}
	press(m, "esc", "p")
	if line, _ := at(m); !strings.Contains(line, "work") || !strings.Contains(line, "current") {
		t.Fatalf("picker: cursor on %q, want the selected item", line)
	}
	press(m, "esc", ":")
	if line, _ := at(m); !strings.Contains(line, "type to filter") {
		t.Fatalf("palette: cursor on %q, want its input", line)
	}
	press(m, "esc", "d")
	if line, _ := at(m); !strings.Contains(line, "Delete server") {
		t.Fatalf("confirm: cursor on %q, want the dialog", line)
	}
}

func TestInputViewScrollsToTheCaret(t *testing.T) {
	ti := newInput("example", "")
	if got := inputView(ti, 20, true); !strings.HasPrefix(got, caretMark) || !strings.Contains(got, "example") {
		t.Fatalf("empty focused input = %q", got)
	}
	ti.SetValue("abcdefghijklmnopqrstuvwxyz")
	ti.CursorEnd()
	got := inputView(ti, 10, true)
	if text := ansi.Strip(got); text != "rstuvwxyz" || !strings.HasSuffix(got, caretMark) && !strings.Contains(got, caretMark) {
		t.Fatalf("scrolled input = %q", text)
	}
	if text := ansi.Strip(inputView(ti, 10, false)); text != "abcdefghi…" {
		t.Fatalf("unfocused input = %q", text)
	}
}

func TestTagsGetDistinctColorsAndFitTheColumn(t *testing.T) {
	servers := []config.Server{{Tags: []string{"prod", "api"}}, {Tags: []string{"staging", "api"}}, {Tags: []string{"db"}}}
	palette := tagPalette(servers)
	seen := map[lipgloss.AdaptiveColor]string{}
	for _, tag := range []string{"prod", "api", "staging", "db"} {
		if other, dup := seen[palette[tag]]; dup {
			t.Errorf("%s and %s share a color although colors are left", tag, other)
		}
		seen[palette[tag]] = tag
	}

	m := testModel(t)
	for _, w := range []int{0, 3, 8, 30} {
		if got := ansi.StringWidth(m.tagsCell([]string{"prod", "api", "eu-west"}, w, lipgloss.NewStyle())); got != w {
			t.Errorf("width %d: cell is %d wide", w, got)
		}
	}
	if cell := ansi.Strip(m.tagsCell([]string{"prod", "api", "eu-west"}, 12, lipgloss.NewStyle())); !strings.HasPrefix(cell, "prod  api…") {
		t.Errorf("cut cell = %q", cell)
	}
}

// The list must keep its height while the cursor moves. A server with a note
// used to take one more line under the list, which made the last row vanish.
func TestListHeightDoesNotDependOnTheSelectedServer(t *testing.T) {
	m := sized(t, 100, 30)
	p := m.profile()
	for i := range 40 {
		note := ""
		if i%2 == 0 {
			note = "has a note"
		}
		p.Servers = append(p.Servers, config.Server{ID: fmt.Sprint("n", i), Name: fmt.Sprint("node-", i), Host: "h", User: "u", Note: note})
	}
	m.cfg.Profiles["work"] = p
	m.applyFilter()

	rows := m.listRows()
	lastRow := func() string {
		lines := view(m)
		for i := len(lines) - 1; i >= 0; i-- {
			if f := strings.Fields(lines[i]); len(f) > 0 && strings.HasPrefix(f[0], "node-") {
				return f[0]
			}
		}
		return ""
	}
	want := lastRow()
	for i := 0; i < rows-1; i++ {
		press(m, "j")
		if m.listRows() != rows {
			t.Fatalf("list height changed to %d on %q", m.listRows(), m.filtered[m.cursor].Name)
		}
		if got := lastRow(); got != want {
			t.Fatalf("last visible row changed from %s to %s without scrolling", want, got)
		}
	}
}

func agentModel(t *testing.T) *model {
	t.Helper()
	m := testModel(t)
	m.now = func() time.Time { return time.Date(2026, 12, 28, 10, 30, 0, 0, time.Local) }
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	return m
}

func TestAgentAccessOpensAndTurnsOff(t *testing.T) {
	m := agentModel(t)
	press(m, "A")
	p := m.dialog.(*picker)
	if len(p.items) != 3 {
		t.Fatalf("closed server offers %v", p.items)
	}
	press(m, "j", "enter") // for 8 hours
	if m.statusKind != statusOK || lineWith(view(m), "open to agents, until 18:30 · through") == "" {
		t.Fatalf("status %q\n%s", m.status, strings.Join(view(m), "\n"))
	}
	saved, err := agent.LoadAccess()
	if err != nil || saved["1"].Until != m.now().Add(8*time.Hour).Unix() {
		t.Fatalf("saved %v, %v", saved, err)
	}

	press(m, "A", "j", "j", "j", "enter") // turn off
	if saved, err = agent.LoadAccess(); err != nil || len(saved) != 0 {
		t.Fatalf("after turn off: %v, %v", saved, err)
	}
	if lineWith(view(m), "open to agents") != "" {
		t.Fatal("closed server still shows as open")
	}
	press(m, "i")
	if l := lineWith(view(m), "Agents"); !strings.Contains(l, "closed") {
		t.Fatalf("details row = %q", l)
	}
}

func TestAgentAccessKeepsGrantsMadeElsewhere(t *testing.T) {
	m := agentModel(t)
	other := m.profile().Servers[1]
	if err := agent.SaveAccess(agent.Access{}.Allow(other, m.now(), 0)); err != nil {
		t.Fatal(err)
	}
	press(m, "A", "j", "j", "enter") // until turned off
	saved, err := agent.LoadAccess()
	if err != nil || len(saved) != 2 {
		t.Fatalf("saved %v, %v", saved, err)
	}
	if lineWith(view(m), "open to agents, always") == "" {
		t.Fatal(strings.Join(view(m), "\n"))
	}
}

func TestAgentAccessExpires(t *testing.T) {
	m := agentModel(t)
	press(m, "A", "enter") // for 1 hour
	start := m.now()
	m.now = func() time.Time { return start.Add(time.Hour) }
	m.status = ""
	if lineWith(view(m), "open to agents") != "" {
		t.Fatal("expired grant shows as open")
	}
	press(m, "A")
	if p := m.dialog.(*picker); len(p.items) != 3 {
		t.Fatalf("expired server offers %v", p.items)
	}
}

func TestAgentAccessMasksTheName(t *testing.T) {
	m := agentModel(t)
	press(m, "*", "A")
	if out := strings.Join(view(m), "\n"); strings.Contains(out, "api-prod") {
		t.Fatal(out)
	}
	press(m, "enter")
	if strings.Contains(m.status, "api-prod") || !strings.Contains(m.status, "open to agents") {
		t.Fatalf("status = %q", m.status)
	}
}

func TestAgentAccessNeedsAnID(t *testing.T) {
	m := agentModel(t)
	p := m.profile()
	p.Servers = []config.Server{{Name: "bare", Host: "bare", User: "ops"}}
	m.cfg.Profiles["work"] = p
	m.applyFilter()
	press(m, "A", "enter")
	saved, err := agent.LoadAccess()
	if m.statusKind != statusErr || err != nil || len(saved) != 0 {
		t.Fatalf("status %q, saved %v, %v", m.status, saved, err)
	}
}

func TestDamagedAgentAccessIsReportedAndKept(t *testing.T) {
	m := agentModel(t)
	dir, err := agent.Dir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "access.json")
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.loadAccess(); err == nil {
		t.Fatal("expected a load error")
	}
	m.Init()
	if m.statusKind != statusErr || !strings.Contains(m.status, "parse agent access") {
		t.Fatalf("status at start = %q", m.status)
	}
	m.status = ""
	press(m, "A", "enter")
	if m.statusKind != statusErr || !strings.Contains(m.status, "parse agent access") {
		t.Fatalf("status on pick = %q", m.status)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{broken" {
		t.Fatalf("file changed: %q, %v", data, err)
	}
}
