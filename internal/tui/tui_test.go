package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/akunbeben/ssht/internal/config"
)

func testModel(t *testing.T) *model {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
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
	for _, open := range [][]string{nil, {"/", "a"}, {"e"}, {"a"}, {"v"}, {"S"}, {"d"}, {"m"}, {"p"}, {"?"}, {":"}, {"K"}, {"H"}, {"I"}} {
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

func TestVPNColumnOnlyForOverrides(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	if strings.Contains(ansi.Strip(m.View()), "ADDRESS") && strings.Contains(strings.Split(ansi.Strip(m.View()), "\n")[3], "VPN") {
		t.Fatal("VPN column shown although every server uses the profile VPN")
	}
	p := m.profile()
	p.Servers[1].VPN = &config.VPNConf{Type: "trojan", ConfPath: "trojan://pw@h:443"}
	m.cfg.Profiles["work"] = p
	m.applyFilter()
	head := strings.Split(ansi.Strip(m.View()), "\n")[3]
	if !strings.Contains(head, "VPN") {
		t.Fatalf("VPN column missing with an override: %q", head)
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
