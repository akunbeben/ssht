package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/akunbeben/ssht/internal/config"
)

// autoSyncTimeout keeps a slow or unreachable remote from blocking ssht.
const autoSyncTimeout = 20 * time.Second

// syncRepo is the config dir as a git repository with sync turned on.
type syncRepo struct{ dir string }

// openSyncRepo returns nil when sync is off or not set up.
func openSyncRepo(cfg *config.Config) *syncRepo {
	if cfg == nil || !cfg.SyncEnabled {
		return nil
	}
	dir, err := config.ConfigDir()
	if err != nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return nil
	}
	return &syncRepo{dir: dir}
}

// fetch downloads the remote state. It is the slow, network part of a pull
// and does not touch the config files.
func (r *syncRepo) fetch() error {
	out, err := gitQuiet(r.dir, "fetch", "origin", "HEAD")
	if err != nil && strings.Contains(out, "couldn't find remote ref") {
		return nil // nothing pushed yet
	}
	if err != nil {
		return errors.New(lastOutputLine(out, err))
	}
	return nil
}

// integrate applies what fetch downloaded. It is local and fast. It commits
// first so the rebase never has to merge uncommitted files, and it undoes a
// conflicting rebase so the local config stays as it was.
func (r *syncRepo) integrate() (changed bool, err error) {
	if _, err := r.commit("auto sync"); err != nil {
		return false, err
	}
	if _, err := gitQuiet(r.dir, "rev-parse", "-q", "--verify", "FETCH_HEAD"); err != nil {
		return false, nil
	}
	before, _ := gitQuiet(r.dir, "rev-parse", "HEAD^{tree}")
	if _, err := gitQuiet(r.dir, "rebase", "FETCH_HEAD"); err != nil {
		_, _ = gitQuiet(r.dir, "rebase", "--abort")
		return false, errors.New("this device and the remote changed the same profile")
	}
	after, _ := gitQuiet(r.dir, "rev-parse", "HEAD^{tree}")
	return before != after, nil
}

// commit records every change in the config dir and reports whether there
// was anything to record.
func (r *syncRepo) commit(what string) (bool, error) {
	if err := excludeLocalFiles(r.dir); err != nil {
		return false, err
	}
	if out, err := gitQuiet(r.dir, "add", "-A"); err != nil {
		return false, errors.New(lastOutputLine(out, err))
	}
	status, err := gitQuiet(r.dir, "status", "--porcelain")
	if err != nil {
		return false, errors.New(lastOutputLine(status, err))
	}
	if strings.TrimSpace(status) == "" {
		return false, nil
	}
	if out, err := gitQuiet(r.dir, "commit", "-m", syncCommitMessage(what, time.Now())); err != nil {
		return false, errors.New(lastOutputLine(out, err))
	}
	return true, nil
}

// unpushed reports whether the remote lacks local commits, as far as the
// last push or fetch of this branch knows.
func (r *syncRepo) unpushed() bool {
	branch, err := gitQuiet(r.dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return true
	}
	count, err := gitQuiet(r.dir, "rev-list", "--count", "refs/remotes/origin/"+strings.TrimSpace(branch)+"..HEAD")
	return err != nil || strings.TrimSpace(count) != "0"
}

func (r *syncRepo) push() error {
	if out, err := gitQuiet(r.dir, "push", "origin", "HEAD"); err != nil {
		return errors.New(lastOutputLine(out, err))
	}
	return nil
}

// commitAndPush sends local changes to the remote. It skips the network when
// there is nothing new.
func (r *syncRepo) commitAndPush() error {
	committed, err := r.commit("auto sync")
	if err != nil {
		return err
	}
	if !committed && !r.unpushed() {
		return nil
	}
	return r.push()
}

// excludeLocalFiles keeps per-device files out of the sync repository. It
// uses the repository's own exclude file, so nothing new gets synced.
func excludeLocalFiles(dir string) error {
	path := filepath.Join(dir, ".git", "info", "exclude")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	missing := missingLines(string(data), config.LocalFiles)
	if len(missing) == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	text := string(data)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return os.WriteFile(path, []byte(text+strings.Join(missing, "\n")+"\n"), 0o600)
}

// missingLines returns the wanted lines that text does not have yet.
func missingLines(text string, want []string) []string {
	have := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		have[strings.TrimSpace(line)] = true
	}
	var missing []string
	for _, w := range want {
		if !have[w] {
			missing = append(missing, w)
		}
	}
	return missing
}

// syncsAround reports whether cmd is a "profile" or "server" command. Those
// pull before and push after they run. The TUI syncs in the background.
func syncsAround(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c == profileCmd || c == serverCmd {
			return true
		}
	}
	return false
}

func repoFor(cmd *cobra.Command) *syncRepo {
	if !syncsAround(cmd) {
		return nil
	}
	cfg, err := config.Load()
	if err != nil {
		return nil // the command itself reports a config error
	}
	return openSyncRepo(cfg)
}

func autoPull(cmd *cobra.Command, _ []string) {
	repo := repoFor(cmd)
	if repo == nil {
		return
	}
	err := repo.fetch()
	if err == nil {
		_, err = repo.integrate()
	}
	if err != nil {
		syncWarn("pull", err)
	}
}

func autoPush(cmd *cobra.Command, _ []string) {
	repo := repoFor(cmd)
	if repo == nil {
		return
	}
	if err := repo.commitAndPush(); err != nil {
		syncWarn("push", err)
	}
}

// startBackgroundPush pushes in a separate process so quitting never waits
// for the network. The process leaves its error where the next start finds it.
func startBackgroundPush() {
	executable, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(executable, "sync", "auto-push")
	detach(cmd)
	if err := cmd.Start(); err == nil {
		_ = cmd.Process.Release()
	}
}

func syncErrorPath() string {
	dir, err := config.ConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "sync-error")
}

// readSyncError returns the error of the last background push, or "".
func readSyncError() string {
	data, _ := os.ReadFile(syncErrorPath())
	return strings.TrimSpace(string(data))
}

func writeSyncError(err error) {
	path := syncErrorPath()
	if path == "" {
		return
	}
	if err == nil {
		_ = os.Remove(path)
		return
	}
	_ = os.WriteFile(path, []byte(err.Error()+"\n"), 0o600)
}

func syncCommitMessage(what string, now time.Time) string {
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "unknown-device"
	}
	return fmt.Sprintf("ssht: %s from %s at %s", what, hostname, now.Format("2006-01-02 15:04:05"))
}

// gitQuiet runs git without a terminal and returns its combined output.
func gitQuiet(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), autoSyncTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return "", fmt.Errorf("timed out after %s", autoSyncTimeout)
	}
	return string(out), err
}

func lastOutputLine(out string, err error) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return err.Error()
}

func syncWarn(step string, err error) {
	fmt.Fprintf(os.Stderr, "ssht: sync %s failed: %v\n", step, err)
	fmt.Fprintln(os.Stderr, "ssht: your local config is unchanged. Run 'ssht sync pull' or 'ssht sync push' to see the details.")
}
