package agent

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/akunbeben/ssht/internal/config"
)

var (
	now = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	api = config.Server{ID: "1", Name: "api", Host: "10.0.0.1", User: "ops"}
)

func TestAccessFind(t *testing.T) {
	timed := Access{}.Allow(api, now, time.Hour)
	always := Access{}.Allow(api, now, 0)
	moved, port22, port2222, noID := api, api, api, api
	moved.Host = "10.0.0.2"
	port22.Port = 22
	port2222.Port = 2222
	noID.ID = ""
	for name, c := range map[string]struct {
		access Access
		server config.Server
		at     time.Time
		want   bool
	}{
		"no grant":            {Access{}, api, now, false},
		"nil access":          {nil, api, now, false},
		"one second left":     {timed, api, now.Add(time.Hour - time.Second), true},
		"the exact end":       {timed, api, now.Add(time.Hour), false},
		"always":              {always, api, now.AddDate(10, 0, 0), true},
		"host changed":        {always, moved, now, false},
		"port changed":        {always, port2222, now, false},
		"port 0 equals 22":    {always, port22, now, true},
		"empty ID":            {Access{"": {Endpoint: Endpoint(noID)}}, noID, now, false},
		"another server's ID": {always, config.Server{ID: "2", Host: api.Host, User: api.User}, now, false},
	} {
		if _, got := c.access.Find(c.server, c.at); got != c.want {
			t.Errorf("%s: open = %v, want %v", name, got, c.want)
		}
	}
}

func TestAccessChangesReturnCopies(t *testing.T) {
	before := Access{}.Allow(api, now, 0)
	other := config.Server{ID: "2", Host: "h", User: "u"}
	if after := before.Allow(other, now, time.Hour); len(before) != 1 || len(after) != 2 {
		t.Errorf("Allow: before %v, after %v", before, after)
	}
	if after := before.Deny(api); len(before) != 1 || len(after) != 0 {
		t.Errorf("Deny: before %v, after %v", before, after)
	}

	targets := []Target{{Server: other}, {Server: config.Server{Name: "old"}}}
	if got, err := before.AllowAll(targets, now, 0); err == nil || got != nil || !strings.Contains(err.Error(), "old has no ID") {
		t.Errorf("AllowAll without ID = %v, %v", got, err)
	}
	if len(before) != 1 {
		t.Errorf("a failed AllowAll changed its receiver: %v", before)
	}
}

func targetsOf(pairs ...string) []Target {
	var out []Target
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, Target{Profile: pairs[i], Server: config.Server{Name: pairs[i+1]}})
	}
	return out
}

func TestFindAndPickTargets(t *testing.T) {
	targets := targetsOf("home", "db", "work", "DB", "work", "api-prod", "work", "Web")
	for name, want := range map[string]string{"web": "Web", "API-PROD": "api-prod"} {
		if got, err := FindTarget(targets, name); err != nil || got.Server.Name != want {
			t.Errorf("FindTarget(%q) = %q, %v", name, got.Server.Name, err)
		}
	}
	for name, message := range map[string]string{
		"db":   "profiles home, work",
		"api":  "Similar names: api-prod",
		"nope": "no server is named",
		"":     "no server is named",
	} {
		if got, err := FindTarget(targets, name); err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("FindTarget(%q) = %q, %v, want error with %q", name, got.Server.Name, err, message)
		}
	}

	for name, c := range map[string]struct {
		names []string
		all   bool
		want  int // -1 is an error
	}{
		"all":          {nil, true, 4},
		"named":        {[]string{"web", "api-prod"}, false, 2},
		"neither":      {nil, false, -1},
		"both":         {[]string{"web"}, true, -1},
		"one is wrong": {[]string{"web", "nope"}, false, -1},
	} {
		got, err := PickTargets(targets, c.names, c.all)
		if (err != nil) != (c.want < 0) || err == nil && len(got) != c.want {
			t.Errorf("%s: PickTargets = %v, %v", name, got, err)
		}
	}
}

func TestCommandLineRoundTrip(t *testing.T) {
	if got := CommandLine([]string{"cd /srv && ls | wc -l"}); got != "cd /srv && ls | wc -l" {
		t.Errorf("one argument must stay shell text: %q", got)
	}
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	args := []string{
		"a b", `it's "x"`, "$HOME", "`id`", "$(id)", "", "line1\nline2", "-n", "--", "*", "?", "[a]",
		"~", "a;b|c&d", `back\slash`, `end\`, "#x", "tab\there", "é", "a=b", "100%", "=ls", "%self", `a\\b`, `\'`,
	}
	line := CommandLine(append([]string{"printf", `%s\0`}, args...))
	for _, shell := range []string{"sh", "bash", "zsh", "fish"} { // login shells a server may use
		if _, err := exec.LookPath(shell); err != nil {
			continue
		}
		out, err := exec.Command(shell, "-c", line).Output()
		if err != nil {
			t.Errorf("%s: %v", shell, err)
			continue
		}
		if got := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"); !slices.Equal(got, args) {
			t.Errorf("%s:\n got %q\nwant %q\nline %s", shell, got, args, line)
		}
	}
}

func TestParseCopy(t *testing.T) {
	targets := targetsOf("p", "api", "p", "my box", "p", "db")
	for name, c := range map[string]struct {
		from, to string
		want     Copy
		bad      bool
	}{
		"download":                {"api:/var/log/a", "./a", Copy{Server: "api", Remote: "/var/log/a", Local: "./a"}, false},
		"upload":                  {"./a", "API:/tmp/a", Copy{Server: "API", Remote: "/tmp/a", Local: "./a", Upload: true}, false},
		"local colons":            {"10:30:00.log", "db:/tmp/x", Copy{Server: "db", Remote: "/tmp/x", Local: "10:30:00.log", Upload: true}, false},
		"remote colons":           {"db:/tmp/10:30", "x", Copy{Server: "db", Remote: "/tmp/10:30", Local: "x"}, false},
		"name with space":         {"my box:f", "f", Copy{Server: "my box", Remote: "f", Local: "f"}, false},
		"both remote":             {"api:/a", "db:/b", Copy{}, true},
		"none remote":             {"a", "b", Copy{}, true},
		"unknown server":          {"nope:/a", "b", Copy{}, true},
		"empty remote path":       {"api:", "b", Copy{}, true},
		"empty local target":      {"api:/a", "", Copy{}, true},
		"empty local source":      {"", "api:/a", Copy{}, true},
		"empty remote for upload": {"a", "api:", Copy{}, true},
	} {
		got, err := ParseCopy(targets, c.from, c.to)
		if (err != nil) != c.bad || got != c.want {
			t.Errorf("%s: ParseCopy(%q, %q) = %+v, %v", name, c.from, c.to, got, err)
		}
	}
}

func TestConnectAdvice(t *testing.T) {
	for stderr, want := range map[string]string{
		"@    WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!     @\nHost key verification failed.":                  "host key changed",
		"No ED25519 host key is known for box and you have requested strict checking.\nHost key verification failed.": "ssht connect 'my box'",
		"Host key verification failed.":                                                 "ssht connect 'my box'",
		"ops@box: Permission denied (publickey,password).":                              "ssh-add",
		"Received disconnect from 10.0.0.1 port 22:2: Too many authentication failures": "ssh-add",
		"ssh: connect to host box port 22: Connection refused":                          "could not be reached",
		"ssh: Could not resolve hostname box: nodename nor servname provided":           "could not be reached",
		"": "could not be reached",
	} {
		if got := ConnectAdvice(stderr, "my box"); !strings.Contains(got, want) {
			t.Errorf("ConnectAdvice(%q) = %q, want %q", stderr, got, want)
		}
	}
}

func TestLogDecisions(t *testing.T) {
	parsed := parseLog([]byte(`{"id":"a","server":"api","profile":"p","result":"started"}` + "\n" +
		"garbage\n{}\n\n" +
		`{"id":"b","server":"db","profile":"q","result":"started"}` + "\n" +
		`{"id":"a","server":"api","profile":"p","result":"finished","exit":0}` + "\n" +
		`{"id":"c","server":"ap`))
	if len(parsed) != 3 {
		t.Fatalf("parsed = %+v", parsed)
	}
	runs := mergeRuns(parsed)
	if len(runs) != 2 || runs[0].ID != "a" || runs[0].Result != Finished || runs[0].Exit == nil || runs[1].ID != "b" {
		t.Fatalf("merged = %+v", runs)
	}

	ids := func(r []Run) (s string) {
		for _, x := range r {
			s += x.ID
		}
		return s
	}
	for name, c := range map[string]struct {
		server, profile string
		count           int
		want            string
	}{
		"all":            {"", "", 0, "ab"},
		"newest":         {"", "", 1, "b"},
		"more than held": {"", "", 9, "ab"},
		"server":         {"API", "", 0, "a"},
		"profile":        {"", "q", 0, "b"},
		"no match":       {"api", "q", 0, ""},
	} {
		got := SelectRuns(runs, c.server, c.profile, c.count)
		if got == nil || ids(got) != c.want {
			t.Errorf("%s: SelectRuns = %q (nil=%v), want %q", name, ids(got), got == nil, c.want)
		}
	}
}

func TestName(t *testing.T) {
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"person": {nil, ""},
		"claude": {map[string]string{"CLAUDECODE": "1"}, "claude"},
		"codex":  {map[string]string{"CODEX_SANDBOX": "seatbelt"}, "codex"},
		"own":    {map[string]string{"SSHT_AGENT": "bot", "CLAUDECODE": "1"}, "bot"},
	} {
		if got := Name(func(k string) string { return c.env[k] }); got != c.want {
			t.Errorf("%s: Name = %q, want %q", name, got, c.want)
		}
	}
}

func TestStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	if a, err := LoadAccess(); err != nil || a == nil || len(a) != 0 {
		t.Fatalf("missing file: %v, %v", a, err)
	}
	if err := SaveAccess(Access{}.Allow(api, now, 0)); err != nil {
		t.Fatal(err)
	}
	if err := SaveAccess(Access{"2": {Endpoint: "u@h:22"}}); err != nil {
		t.Fatal(err)
	}
	if a, err := LoadAccess(); err != nil || !reflect.DeepEqual(a, Access{"2": {Endpoint: "u@h:22"}}) {
		t.Fatalf("access.json was not replaced: %v, %v", a, err)
	}

	for _, r := range []Run{
		{ID: "b", Time: now.AddDate(0, 1, 0), Result: Started},
		{ID: "a", Time: now, Result: Started},
		{ID: "a", Time: now, Result: Finished},
	} {
		if err := Record(r); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := LoadRuns()
	if err != nil || len(runs) != 2 || runs[0].ID != "a" || runs[0].Result != Finished || runs[1].ID != "b" {
		t.Fatalf("runs = %+v, %v", runs, err)
	}

	dir := filepath.Join(home, ".ssht", "agent")
	files, _ := os.ReadDir(dir)
	if len(files) != 3 {
		t.Errorf("want access.json and two logs without temp files, got %v", files)
	}
	for _, f := range files {
		info, err := f.Info()
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v", f.Name(), info.Mode().Perm())
		}
	}

	os.WriteFile(filepath.Join(dir, "access.json"), []byte(`{"1":`), 0o600)
	if a, err := LoadAccess(); err == nil || a != nil {
		t.Errorf("damaged file: %v, %v", a, err)
	}
}

func TestRecordSurvivesACutOffLine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	if err := Record(Run{ID: "1", Time: at}); err != nil {
		t.Fatal(err)
	}
	dir, _ := Dir()
	f, err := os.OpenFile(filepath.Join(dir, logName(at)), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("\n{\"id\":\"cut")
	f.Close()
	if err := Record(Run{ID: "2", Time: at}); err != nil {
		t.Fatal(err)
	}
	runs, err := LoadRuns()
	if err != nil || len(runs) != 2 || runs[1].ID != "2" {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
}
