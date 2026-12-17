package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setup(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return filepath.Join(home, ".ssht", "profiles")
}

func TestLoadCreatesDefaultProfile(t *testing.T) {
	dir := setup(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LastProfile != "default" || len(cfg.Profiles) != 1 {
		t.Fatalf("cfg = %+v", cfg)
	}
	if _, err := os.Stat(filepath.Join(dir, "default.json")); err != nil {
		t.Fatal(err)
	}
}

func TestLoadKeepsProfilesWhenGlobalConfigIsMissing(t *testing.T) {
	dir := setup(t)
	os.MkdirAll(dir, 0o700)
	work := `{"name":"work","servers":[{"id":"1","name":"api","host":"h","user":"u"}]}`
	os.WriteFile(filepath.Join(dir, "work.json"), []byte(work), 0o600)

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Profiles) != 1 || len(cfg.Profiles["work"].Servers) != 1 || cfg.LastProfile != "work" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "work.json")); string(got) != work {
		t.Fatalf("unchanged profile was rewritten: %s", got)
	}
}

func TestLoadRejectsBrokenProfileAndKeepsTheFile(t *testing.T) {
	dir := setup(t)
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
	broken := "<<<<<<< HEAD\n{}\n"
	path := filepath.Join(dir, "work.json")
	os.WriteFile(path, []byte(broken), 0o600)

	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "work.json") {
		t.Fatalf("err = %v, want a parse error naming work.json", err)
	}
	if got, _ := os.ReadFile(path); string(got) != broken {
		t.Fatalf("broken profile was changed: %q", got)
	}
}

// Two ssht processes run at once. Each one must only write what it changed.
func TestSaveKeepsChangesFromAnotherProcess(t *testing.T) {
	dir := setup(t)
	a, _ := Load()
	a.Profiles["home"] = Profile{Name: "home"}
	if err := Save(a); err != nil {
		t.Fatal(err)
	}
	a, _ = Load()
	b, _ := Load()

	p := a.Profiles["default"]
	p.Servers = append(p.Servers, Server{ID: "1", Name: "api", Host: "h", User: "u"})
	a.Profiles["default"] = p
	a.Profiles["new"] = Profile{Name: "new"}
	if err := Save(a); err != nil {
		t.Fatal(err)
	}

	b.PrivacyMode = true
	delete(b.Profiles, "home")
	if err := Save(b); err != nil {
		t.Fatal(err)
	}

	got, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Profiles["default"].Servers) != 1 {
		t.Fatal("server added by the other process was lost")
	}
	if _, ok := got.Profiles["new"]; !ok {
		t.Fatal("profile created by the other process was deleted")
	}
	if _, ok := got.Profiles["home"]; ok {
		t.Fatal("deleted profile is still on disk")
	}
	if !got.PrivacyMode {
		t.Fatal("global setting was not saved")
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".*"))
	if len(left) != 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}

func TestExpandHome(t *testing.T) {
	setup(t)
	home, _ := os.UserHomeDir()
	for in, want := range map[string]string{"~": home, "~/a/b": filepath.Join(home, "a", "b"), "/x/~": "/x/~", "~user/x": "~user/x"} {
		if got, _ := ExpandHome(in); got != want {
			t.Errorf("ExpandHome(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPlanSaveListsOnlyTheDifference(t *testing.T) {
	work := []byte(`{"name":"work","servers":[]}`)
	cfg, err := assemble([]byte(`{"last_profile":"work"}`), map[string][]byte{"work": work, "home": []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}

	plan, err := planSave(cfg)
	if err != nil || plan.global != nil || len(plan.profiles) != 0 || len(plan.deleted) != 0 {
		t.Fatalf("a freshly loaded config must need no writes: %+v, %v", plan, err)
	}

	p := cfg.Profiles["work"]
	p.Servers = append(p.Servers, Server{ID: "1", Name: "api"})
	cfg.Profiles["work"] = p
	cfg.Profiles["new"] = Profile{Name: "new", Servers: []Server{}}
	delete(cfg.Profiles, "home")

	plan, err = planSave(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if plan.global != nil {
		t.Error("config.json did not change")
	}
	if len(plan.profiles) != 2 || plan.profiles["work"] == nil || plan.profiles["new"] == nil {
		t.Errorf("profiles to write = %v", plan.profiles)
	}
	if len(plan.deleted) != 1 || plan.deleted[0] != "home" {
		t.Errorf("deleted = %v", plan.deleted)
	}

	cfg.Profiles["bad name"] = Profile{}
	if _, err := planSave(cfg); err == nil {
		t.Error("an invalid profile name must fail the plan")
	}
}

func TestAssembleMovesLegacyInlineProfilesToFiles(t *testing.T) {
	cfg, err := assemble([]byte(`{"last_profile":"old","profiles":{"old":{"name":"old","servers":[]}}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planSave(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if plan.profiles["old"] == nil || plan.global == nil || strings.Contains(string(plan.global), "profiles") {
		t.Fatalf("plan = global %s, profiles %v", plan.global, plan.profiles)
	}
}
