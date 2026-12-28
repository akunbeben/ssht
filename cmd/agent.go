package cmd

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/akunbeben/ssht/internal/agent"
	"github.com/akunbeben/ssht/internal/config"
	"github.com/akunbeben/ssht/internal/ssh"
)

// Exit statuses of ssht itself. Other statuses come from the remote command.
const (
	exitTimeout = 124
	exitNotRun  = 125
	exitStopped = 130
	exitLost    = 255
)

// loggedStdin is how much of a piped script the log keeps.
const loggedStdin = 64 << 10

//go:embed agent_guide.md
var agentGuide string

var agentCmd = &cobra.Command{
	Use:   "agent",
	Short: "Let AI agents work on servers you open to them",
	Long: `Let AI agents work on servers you open to them.

You open a server with "ssht agent allow", or with A in the server list.
Agents then use "list", "exec", and "copy". Everything they run is in
"ssht agent log".

Teach your agent about it once by saving the guide as a skill:
  mkdir -p ~/.claude/skills/ssht
  ssht agent guide > ~/.claude/skills/ssht/SKILL.md

This guards against mistakes. It does not lock out a program that runs as you
and can read your SSH keys.`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			return exitError{exitNotRun, fmt.Sprintf("unknown command %q. See: ssht agent --help", args[0])}
		}
		return cmd.Help()
	},
}

var agentGuideCmd = &cobra.Command{
	Use:   "guide",
	Short: "Print instructions for agents, in the form of a skill",
	Args:  cobra.NoArgs,
	Run:   func(cmd *cobra.Command, _ []string) { fmt.Fprint(cmd.OutOrStdout(), agentGuide) },
}

// listedServer is what agents see of a server. VPN settings can hold a
// password, so only the type is shown.
type listedServer struct {
	Name    string   `json:"name"`
	Profile string   `json:"profile"`
	Access  string   `json:"access"` // "off", "always", or "until …"
	Address string   `json:"address,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	Note    string   `json:"note,omitempty"`
	VPN     string   `json:"vpn,omitempty"`
}

// listServer describes t. The note stays hidden while the server is closed,
// and privacy mode hides the address and the note.
func listServer(t agent.Target, profileVPN *config.VPNConf, access agent.Access, privacy bool, now time.Time) listedServer {
	s := t.Server
	out := listedServer{Name: s.Name, Profile: t.Profile, Access: "off", Tags: s.Tags}
	grant, open := access.Find(s, now)
	if open {
		out.Access = grant.Label(now)
	}
	if !privacy {
		out.Address = agent.Endpoint(s)
		if open {
			out.Note = s.Note
		}
	}
	if vpn := activeVPN(s.VPN, profileVPN); vpn != nil {
		out.VPN = vpn.Type
		if out.VPN == "" {
			out.VPN = "wireguard"
		}
	}
	return out
}

// activeVPN returns the VPN of the server, or else that of its profile.
func activeVPN(server, profile *config.VPNConf) *config.VPNConf {
	if server != nil {
		return server
	}
	return profile
}

var agentListCmd = &cobra.Command{
	Use:   "list [words]",
	Short: "List servers and whether agents may use them",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, targets, access, err := loadAgent()
		if err != nil {
			return err
		}
		servers := []listedServer{}
		for _, t := range targets {
			if t.Matches(strings.Join(args, " ")) {
				servers = append(servers, listServer(t, cfg.Profiles[t.Profile].VPN, access, cfg.PrivacyMode, time.Now()))
			}
		}
		if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
			return writeJSON(cmd.OutOrStdout(), servers)
		}
		rows := [][]string{{"NAME", "PROFILE", "ACCESS", "ADDRESS", "TAGS", "NOTE"}}
		for _, s := range servers {
			rows = append(rows, []string{s.Name, s.Profile, s.Access, s.Address, strings.Join(s.Tags, ","), s.Note})
		}
		return writeTable(cmd.OutOrStdout(), rows)
	},
}

var agentExecCmd = &cobra.Command{
	Use:   "exec <server> -- <command>",
	Short: "Run a command on a server",
	Long: `Run a command on a server without a terminal.

One argument after -- is shell text. Several arguments are one program with
its arguments, and they arrive unchanged. The login shell of the server's user
runs it, which may not be bash. Send a script with --stdin -- bash -s.

The output and exit status are the command's own. ssht itself ends with 125
when nothing ran, 124 after --timeout, and 255 when the connection broke.`,
	Example: `  ssht agent exec api-prod -- df -h
  ssht agent exec api-prod -- 'cd /srv && ls | wc -l'
  ssht agent exec api-prod --stdin -- bash -s < fix.sh`,
	Args: func(cmd *cobra.Command, args []string) error {
		if cmd.ArgsLenAtDash() != 1 || len(args) < 2 || strings.TrimSpace(strings.Join(args[1:], "")) == "" {
			return exitError{exitNotRun, "write it as: ssht agent exec <server> -- <command>"}
		}
		return nil
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		command := agent.CommandLine(args[1:])
		limit, _ := cmd.Flags().GetDuration("timeout")
		useStdin, _ := cmd.Flags().GetBool("stdin")
		return runAsAgent(args[0], command, limit, func(ctx context.Context, r *ssh.Remote, run *agent.Run) (int, error) {
			if !useStdin {
				return r.Run(ctx, command, nil, os.Stdout, os.Stderr)
			}
			kept := &headWriter{room: loggedStdin}
			code, err := r.Run(ctx, command, io.TeeReader(os.Stdin, kept), os.Stdout, os.Stderr)
			run.Stdin = kept.String()
			return code, err
		})
	},
}

var agentCopyCmd = &cobra.Command{
	Use:   "copy <from> <to>",
	Short: "Copy a file or directory to or from a server",
	Long: `Copy a file or directory to or from a server. Write the remote side as
server:path. An existing file at the destination is replaced. A directory is
copied into the destination when that is an existing directory.`,
	Example: `  ssht agent copy api-prod:/var/log/app.log ./app.log
  ssht agent copy ./app.conf api-prod:/tmp/app.conf`,
	Args: func(_ *cobra.Command, args []string) error {
		if len(args) != 2 {
			return exitError{exitNotRun, "write it as: ssht agent copy <from> <to>"}
		}
		return nil
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		_, targets, _, err := loadAgent()
		if err != nil {
			return exitError{exitNotRun, err.Error()}
		}
		c, err := agent.ParseCopy(targets, args[0], args[1])
		if err != nil {
			return exitError{exitNotRun, err.Error()}
		}
		limit, _ := cmd.Flags().GetDuration("timeout")
		return runAsAgent(c.Server, "copy "+agent.CommandLine(args), limit, func(ctx context.Context, r *ssh.Remote, _ *agent.Run) (int, error) {
			return r.Copy(ctx, c.Remote, c.Local, c.Upload, os.Stdout, os.Stderr)
		})
	},
}

// runAsAgent checks access, connects, and runs do. It logs the start before
// anything can happen on the server, and the result after.
func runAsAgent(name, command string, limit time.Duration, do func(context.Context, *ssh.Remote, *agent.Run) (int, error)) error {
	notRun := func(text string) error { return exitError{exitNotRun, text} }
	cfg, targets, access, err := loadAgent()
	if err != nil {
		return notRun(err.Error())
	}
	t, err := agent.FindTarget(targets, name)
	if err != nil {
		return notRun(err.Error())
	}

	cwd, _ := os.Getwd()
	run := agent.Run{
		ID: uuid.NewString(), Time: time.Now(), Agent: agent.Name(os.Getenv), Dir: cwd,
		Profile: t.Profile, Server: t.Server.Name, Command: command, Result: agent.Started,
	}
	if _, open := access.Find(t.Server, run.Time); !open {
		run.Result = agent.Refused
		_ = agent.Record(run) // nothing ran, so a missing line is harmless
		return notRun(fmt.Sprintf("%s is closed to agents, so nothing ran. Ask the user to run: ssht agent allow %s -p %s",
			t.Server.Name, agent.Quote(t.Server.Name), t.Profile))
	}
	if err := agent.Record(run); err != nil {
		return notRun("nothing ran, because the log cannot be written: " + err.Error())
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	// When the reader of our output leaves, as in "| head", keep going long
	// enough to log the result.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	dir, err := agent.Dir()
	if err != nil {
		return notRun(err.Error())
	}
	remote, err := ssh.Dial(ctx, t.Server, cfg.Profiles[t.Profile].VPN, dir)
	code := 0
	connected := err == nil
	if connected {
		runCtx := ctx
		if limit > 0 {
			var cancel context.CancelFunc
			runCtx, cancel = context.WithTimeout(ctx, limit)
			defer cancel()
		}
		code, err = do(runCtx, remote, &run)
	}

	run.Millis = time.Since(run.Time).Milliseconds()
	result, failure := outcome(t.Server.Name, connected, code, err, limit)
	run.Result = result
	if result == agent.Finished {
		run.Exit = &code
	}
	if err := agent.Record(run); err != nil {
		fmt.Fprintf(os.Stderr, "ssht: the result is missing from the log: %v\n", err)
	}
	return failure
}

// outcome turns how a run ended into what the log says and what ssht returns.
func outcome(server string, connected bool, code int, err error, limit time.Duration) (string, error) {
	var refused *ssh.ConnectError
	switch {
	case err == nil && code == 0:
		return agent.Finished, nil
	case err == nil:
		return agent.Finished, exitError{code: code}
	case errors.As(err, &refused):
		return agent.NotRun, exitError{exitNotRun, fmt.Sprintf("%v\nError: nothing ran. %s", refused, agent.ConnectAdvice(refused.Stderr, server))}
	case !connected && errors.Is(err, context.Canceled):
		return agent.NotRun, exitError{exitStopped, "stopped before the connection was ready, so nothing ran"}
	case errors.Is(err, context.Canceled):
		return agent.Interrupted, exitError{exitStopped, "stopped. The command may still be running on the server"}
	case errors.Is(err, context.DeadlineExceeded):
		return agent.TimedOut, exitError{exitTimeout, fmt.Sprintf("no result after %s. The command may still be running on the server, so check before you retry", limit)}
	case errors.Is(err, ssh.ErrLost):
		return agent.Lost, exitError{exitLost, "the connection broke. The command may have finished, so check the server before you retry"}
	}
	return agent.NotRun, exitError{exitNotRun, "nothing ran: " + err.Error()}
}

var agentAllowCmd = &cobra.Command{
	Use:   "allow <server>...",
	Short: "Open servers to agents for a while",
	Example: `  ssht agent allow api-staging
  ssht agent allow api-staging --for 1h
  ssht agent allow --all -p dev --always`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if agent.Name(os.Getenv) != "" || !term.IsTerminal(os.Stdin.Fd()) {
			return errors.New("only the user can open a server. Ask them to run this in their own terminal")
		}
		length, _ := cmd.Flags().GetDuration("for")
		if length <= 0 {
			return errors.New("--for must be longer than zero, such as 1h")
		}
		if always, _ := cmd.Flags().GetBool("always"); always {
			length = 0
		}
		now := time.Now()
		return changeAccess(cmd, args, func(a agent.Access, picked []agent.Target) (agent.Access, error) {
			return a.AllowAll(picked, now, length)
		})
	},
}

var agentDenyCmd = &cobra.Command{
	Use:   "deny <server>...",
	Short: "Close servers to agents",
	RunE: func(cmd *cobra.Command, args []string) error {
		return changeAccess(cmd, args, func(a agent.Access, picked []agent.Target) (agent.Access, error) {
			return a.DenyAll(picked), nil
		})
	},
}

// changeAccess loads the grants, applies change to the picked servers, saves,
// and reports the new state.
func changeAccess(cmd *cobra.Command, names []string, change func(agent.Access, []agent.Target) (agent.Access, error)) error {
	_, targets, access, err := loadAgent()
	if err != nil {
		return err
	}
	all, _ := cmd.Flags().GetBool("all")
	picked, err := agent.PickTargets(targets, names, all)
	if err != nil {
		return err
	}
	access, err = change(access, picked)
	if err != nil {
		return err
	}
	if err := agent.SaveAccess(access); err != nil {
		return err
	}
	for _, t := range picked {
		fmt.Fprintln(cmd.OutOrStdout(), accessLine(t, access, time.Now()))
	}
	return nil
}

func accessLine(t agent.Target, access agent.Access, now time.Time) string {
	if grant, open := access.Find(t.Server, now); open {
		return fmt.Sprintf("%s (%s): open to agents, %s", t.Server.Name, t.Profile, grant.Label(now))
	}
	return fmt.Sprintf("%s (%s): closed to agents", t.Server.Name, t.Profile)
}

var agentLogCmd = &cobra.Command{
	Use:   "log [server]",
	Short: "Show what agents ran",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		runs, err := agent.LoadRuns()
		if err != nil {
			return err
		}
		count, _ := cmd.Flags().GetInt("lines")
		shown := agent.SelectRuns(runs, strings.Join(args, ""), profileFlag, count)
		if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
			return writeJSON(cmd.OutOrStdout(), shown)
		}
		rows := [][]string{{"TIME", "AGENT", "PROFILE", "SERVER", "RESULT", "TOOK", "COMMAND"}}
		for _, r := range shown {
			rows = append(rows, logRow(r))
		}
		return writeTable(cmd.OutOrStdout(), rows)
	},
}

func logRow(r agent.Run) []string {
	result, took := r.Result, ""
	if r.Exit != nil {
		result = fmt.Sprintf("exit %d", *r.Exit)
	}
	if r.Millis > 0 {
		took = (time.Duration(r.Millis) * time.Millisecond).Round(10 * time.Millisecond).String()
	}
	name := r.Agent
	if name == "" {
		name = "unknown"
	}
	command := oneLine(r.Command)
	if r.Stdin != "" {
		command += fmt.Sprintf(" (script, %d lines)", strings.Count(strings.TrimSpace(r.Stdin), "\n")+1)
	}
	return []string{r.Time.Local().Format("Jan 02 15:04:05"), name, r.Profile, r.Server, result, took, command}
}

// oneLine shows control characters as text, such as \n. A logged command then
// stays on its row and cannot send escape codes to the user's terminal.
func oneLine(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strconv.IsPrint(r) {
			b.WriteRune(r)
		} else {
			b.WriteString(strings.Trim(strconv.QuoteRune(r), "'"))
		}
	}
	return b.String()
}

// headWriter keeps the first room bytes and drops the rest. Input may still
// arrive while the kept part is read.
type headWriter struct {
	mu   sync.Mutex
	kept []byte
	room int
}

func (w *headWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.kept = append(w.kept, p[:min(len(p), w.room-len(w.kept))]...)
	return len(p), nil
}

func (w *headWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.kept)
}

// loadAgent reads the config, the servers --profile selects, and the grants.
func loadAgent() (*config.Config, []agent.Target, agent.Access, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, nil, err
	}
	targets, err := agent.Targets(cfg, profileFlag)
	if err != nil {
		return nil, nil, nil, err
	}
	access, err := agent.LoadAccess()
	return cfg, targets, access, err
}

func writeJSON(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(value)
}

func writeTable(w io.Writer, rows [][]string) error {
	table := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, row := range rows {
		fmt.Fprintln(table, strings.Join(row, "\t"))
	}
	return table.Flush()
}

func init() {
	agentCmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return exitError{exitNotRun, fmt.Sprintf("%v. See: %s --help", err, cmd.CommandPath())}
	})
	agentCmd.AddCommand(agentListCmd, agentExecCmd, agentCopyCmd, agentAllowCmd, agentDenyCmd, agentLogCmd, agentGuideCmd)
	agentListCmd.Flags().Bool("json", false, "print JSON")
	agentLogCmd.Flags().Bool("json", false, "print JSON, with full commands and scripts")
	agentLogCmd.Flags().IntP("lines", "n", 20, "how many to show, or 0 for all")
	agentExecCmd.Flags().Bool("stdin", false, "send stdin to the command")
	agentExecCmd.Flags().Duration("timeout", 0, "stop waiting after this time, such as 30s")
	agentCopyCmd.Flags().Duration("timeout", 0, "stop waiting after this time, such as 5m")
	agentAllowCmd.Flags().Duration("for", 8*time.Hour, "how long the server stays open")
	agentAllowCmd.Flags().Bool("always", false, "keep it open until you close it")
	agentAllowCmd.Flags().Bool("all", false, "every server, or every one in --profile")
	agentDenyCmd.Flags().Bool("all", false, "every server, or every one in --profile")
}
