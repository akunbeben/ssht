package cmd

import (
	"context"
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

// usesConfig reports whether cmd reads or changes servers and profiles. Only
// those commands sync: the TUI, "profile", and "server".
func usesConfig(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c == profileCmd || c == serverCmd {
			return true
		}
	}
	return cmd == rootCmd
}

// syncDir returns the config dir when auto sync is on, or "" when it is off.
func syncDir(cmd *cobra.Command) string {
	if !usesConfig(cmd) {
		return ""
	}
	cfg, err := config.Load()
	if err != nil || !cfg.SyncEnabled {
		return "" // the command itself reports a config error
	}
	dir, err := config.ConfigDir()
	if err != nil {
		return ""
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return ""
	}
	return dir
}

func autoPull(cmd *cobra.Command, _ []string) {
	dir := syncDir(cmd)
	if dir == "" {
		return
	}
	// Commit first so the rebase never has to merge uncommitted files.
	if _, err := commitLocal(dir, "auto sync"); err != nil {
		syncWarn("commit", err)
		return
	}
	if out, err := gitQuiet(dir, "pull", "--rebase", "origin", "HEAD"); err != nil {
		_, _ = gitQuiet(dir, "rebase", "--abort")
		syncWarn("pull", fmt.Errorf("%s", lastOutputLine(out, err)))
	}
}

func autoPush(cmd *cobra.Command, _ []string) {
	dir := syncDir(cmd)
	if dir == "" {
		return
	}
	committed, err := commitLocal(dir, "auto sync")
	if err != nil {
		syncWarn("commit", err)
		return
	}
	if !committed {
		return
	}
	if out, err := gitQuiet(dir, "push", "origin", "HEAD"); err != nil {
		syncWarn("push", fmt.Errorf("%s", lastOutputLine(out, err)))
	}
}

// commitLocal commits every change in dir and reports whether it made a commit.
func commitLocal(dir, what string) (bool, error) {
	if out, err := gitQuiet(dir, "add", "-A"); err != nil {
		return false, fmt.Errorf("%s", lastOutputLine(out, err))
	}
	status, err := gitQuiet(dir, "status", "--porcelain")
	if err != nil {
		return false, fmt.Errorf("%s", lastOutputLine(status, err))
	}
	if strings.TrimSpace(status) == "" {
		return false, nil
	}
	if out, err := gitQuiet(dir, "commit", "-m", syncCommitMessage(what, time.Now())); err != nil {
		return false, fmt.Errorf("%s", lastOutputLine(out, err))
	}
	return true, nil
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
