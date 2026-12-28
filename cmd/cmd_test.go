package cmd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akunbeben/ssht/internal/agent"
	"github.com/akunbeben/ssht/internal/config"
)

func TestParseSSHCommand(t *testing.T) {
	cases := map[string]importedServer{
		"ssh deploy@example.com":                                  {Host: "example.com", User: "deploy", Port: 22},
		"ssh -p 2222 -i ~/.ssh/work root@10.0.0.1":                {Host: "10.0.0.1", User: "root", Port: 2222, KeyPath: "~/.ssh/work"},
		"sudo ssh -p2200 ops@db":                                  {Host: "db", User: "ops", Port: 2200},
		"TERM=xterm ssh -o StrictHostKeyChecking=no -l admin box": {Host: "box", User: "admin", Port: 22},
		": 1700000000:0;ssh git@[2001:db8::1]:2022":               {Host: "2001:db8::1", User: "git", Port: 2022},
		"- cmd: ssh deploy@fish.example.com":                      {Host: "fish.example.com", User: "deploy", Port: 22},
	}
	for line, want := range cases {
		got, ok := parseSSHCommand(normalizeHistoryLine(line))
		if !ok || got != want {
			t.Errorf("%q = %+v (ok=%v), want %+v", line, got, ok, want)
		}
	}
	for _, line := range []string{"ls", "ssh", "ssh -N -L 8080:localhost:80 tunnel@host", "ssh -p 99999 a@b", "sshuttle -r a@b 0/0"} {
		if got, ok := parseSSHCommand(line); ok {
			t.Errorf("%q must be skipped, got %+v", line, got)
		}
	}
}

func TestParseHistoryReadsVeryLongLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	long := "echo " + strings.Repeat("x", 200*1024)
	os.WriteFile(path, []byte("ssh a@old\n"+long+"\nssh b@new\n"), 0o600)

	got, err := parseHistorySSH(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Host != "new" || got[1].Host != "old" {
		t.Fatalf("got %+v, want new then old", got)
	}
}

func TestOnlyProfileAndServerCommandsSyncAroundTheirRun(t *testing.T) {
	for c, want := range map[string]bool{
		"ssht server list": true, "ssht profile new": true,
		"ssht": false, "ssht connect": false, "ssht version": false, "ssht sync pull": false, "ssht vpn-dial": false,
	} {
		cmd, _, err := rootCmd.Find(strings.Fields(c)[1:])
		if err != nil {
			t.Fatal(err)
		}
		if got := syncsAround(cmd); got != want {
			t.Errorf("syncsAround(%q) = %v, want %v", c, got, want)
		}
	}
}

func TestMatchServer(t *testing.T) {
	servers := []config.Server{{ID: "1", Name: "api-prod"}, {ID: "2", Name: "api-staging"}, {ID: "3", Name: "DB"}, {ID: "4", Name: "api"}}
	for query, want := range map[string]string{"db": "3", "API": "4", "staging": "2", "api-prod": "1", "prod": "1"} {
		if got, ok := matchServer(servers, query); !ok || got.ID != want {
			t.Errorf("matchServer(%q) = %q (ok=%v), want %q", query, got.ID, ok, want)
		}
	}
	for _, query := range []string{"", "api-", "nope"} {
		if got, ok := matchServer(servers, query); ok {
			t.Errorf("matchServer(%q) = %q, want no single match", query, got.Name)
		}
	}
}

func TestConnectingLine(t *testing.T) {
	s := config.Server{Name: "api"}
	wg := &config.VPNConf{ConfPath: "~/wg0.conf"}
	if got := connectingLine(s, nil, false); got != "Connecting to api…" {
		t.Errorf("plain: %q", got)
	}
	if got := connectingLine(s, wg, false); got != "Connecting to api via wireguard…" {
		t.Errorf("profile vpn: %q", got)
	}
	s.VPN = &config.VPNConf{Type: "trojan"}
	if got := connectingLine(s, wg, true); got != "Connecting via trojan…" {
		t.Errorf("masked with override: %q", got)
	}
}

func TestMissingLines(t *testing.T) {
	got := missingLines("# comment\n/state.json\n", []string{"/state.json", "/sessions/"})
	if !slices.Equal(got, []string{"/sessions/"}) {
		t.Fatalf("missing = %v", got)
	}
}

// Two devices share one remote. Device B changes a profile while device A
// has an uncommitted change to the same file.
func TestAutoSyncKeepsLocalConfigOnConflict(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(root, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := gitQuiet(dir, args...); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git(root, "config", "--global", "user.email", "t@example.com")
	git(root, "config", "--global", "user.name", "t")
	git(root, "config", "--global", "init.defaultBranch", "main")

	remote := filepath.Join(root, "remote.git")
	git(root, "init", "--bare", remote)

	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.SyncEnabled = true
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}
	dir, _ := config.ConfigDir()
	git(dir, "init")
	git(dir, "remote", "add", "origin", remote)
	autoPush(serverListCmd, nil)

	other := filepath.Join(root, "other")
	git(root, "clone", remote, other)
	profile := filepath.Join("profiles", "default.json")
	theirs := `{"name":"default","servers":[{"id":"b","name":"theirs","host":"h","user":"u"}]}`
	os.WriteFile(filepath.Join(other, profile), []byte(theirs), 0o600)
	git(other, "commit", "-am", "device b")
	git(other, "push", "origin", "HEAD")

	// No conflict: device A picks up the change.
	autoPull(serverListCmd, nil)
	cfg, err = config.Load()
	if err != nil || len(cfg.Profiles["default"].Servers) != 1 {
		t.Fatalf("pull did not apply the remote change: %v %+v", err, cfg)
	}

	// Conflict: both sides rewrite the same line.
	os.WriteFile(filepath.Join(other, profile), []byte(strings.Replace(theirs, "theirs", "theirs2", 1)), 0o600)
	git(other, "commit", "-am", "device b again")
	git(other, "push", "origin", "HEAD")
	p := cfg.Profiles["default"]
	p.Servers[0].Name = "mine"
	cfg.Profiles["default"] = p
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}

	autoPull(serverListCmd, nil)
	cfg, err = config.Load()
	if err != nil {
		t.Fatalf("a failed pull left an unreadable config: %v", err)
	}
	if got := cfg.Profiles["default"].Servers[0].Name; got != "mine" {
		t.Fatalf("local change lost: server name = %q", got)
	}
	if out, _ := gitQuiet(dir, "status"); strings.Contains(out, "rebase in progress") {
		t.Fatalf("repo left mid-rebase:\n%s", out)
	}

	// Per-device files stay out of the repository.
	if _, err := config.RecordUse("b", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := agent.SaveAccess(agent.Access{"b": {}}); err != nil {
		t.Fatal(err)
	}
	writeSyncError(errors.New("offline"))
	repo := openSyncRepo(cfg)
	if committed, err := repo.commit("test"); err != nil || committed {
		t.Fatalf("local state was committed: committed=%v err=%v", committed, err)
	}
	if readSyncError() != "offline" {
		t.Fatal("sync error was not stored")
	}
	writeSyncError(nil)
	if readSyncError() != "" {
		t.Fatal("sync error was not cleared")
	}
}

func TestHistoryImportDecisions(t *testing.T) {
	profile := config.Profile{
		Name:             "work",
		Servers:          []config.Server{{ID: "1", Name: "db", Host: "db", User: "ops"}},
		ImportExceptions: []string{"root@skipped:22"},
	}
	entries := []importedServer{
		{Host: "db", User: "ops", Port: 22},       // already a server (port 0 means 22)
		{Host: "skipped", User: "root", Port: 22}, // on the skip list
		{Host: "db", User: "admin", Port: 22},     // new, and its name clashes with "db"
		{Host: "10.0.0.9", User: "root", Port: 2222},
	}

	candidates := newCandidates(profile, entries)
	if len(candidates) != 2 || candidates[0].User != "admin" || candidates[1].Host != "10.0.0.9" {
		t.Fatalf("candidates = %+v", candidates)
	}

	n := 0
	merged, summary := mergeImportedServers(profile, entries, func() string { n++; return fmt.Sprint("id", n) })
	if summary != (historyImportSummary{Parsed: 4, Added: 2, Skipped: 2}) {
		t.Fatalf("summary = %+v", summary)
	}
	if len(merged.Servers) != 3 || merged.Servers[1].Name != "db-2" || merged.Servers[1].ID != "id1" || merged.Servers[2].Name != "imported-server" {
		t.Fatalf("merged servers = %+v", merged.Servers)
	}

	skipped := addImportExceptions(profile, append(candidates, entries[1]))
	if want := []string{"root@skipped:22", "admin@db:22", "root@10.0.0.9:2222"}; !slices.Equal(skipped.ImportExceptions, want) {
		t.Fatalf("exceptions = %v, want %v", skipped.ImportExceptions, want)
	}
	if len(profile.Servers) != 1 || len(profile.ImportExceptions) != 1 {
		t.Fatalf("the input profile was changed: %+v", profile)
	}
}

func TestResolveProfile(t *testing.T) {
	cfg := &config.Config{LastProfile: "work", Profiles: map[string]config.Profile{"work": {}, "home": {}}}
	if got, err := resolveProfile(cfg, ""); err != nil || got != "work" {
		t.Errorf("no flag: %q, %v", got, err)
	}
	if got, err := resolveProfile(cfg, "home"); err != nil || got != "home" {
		t.Errorf("flag: %q, %v", got, err)
	}
	if _, err := resolveProfile(cfg, "nope"); err == nil {
		t.Error("an unknown profile must be an error")
	}
}
