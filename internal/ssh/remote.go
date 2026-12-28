package ssh

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/akunbeben/ssht/internal/config"
)

const (
	connectLimit = time.Minute
	keepOpen     = "5m"
	// A unix socket path holds about 104 bytes, and ssh adds 17 while it
	// creates one.
	maxControlPath = 86
)

// ErrLost means the connection broke while something ran, so its effect on
// the server is unknown.
var ErrLost = errors.New("connection lost")

// ConnectError means no connection was made, so nothing ran on the server.
type ConnectError struct{ Stderr string }

func (e *ConnectError) Error() string {
	if e.Stderr == "" {
		return "ssh could not connect"
	}
	return e.Stderr
}

// Remote is an open connection for commands without a terminal. It never
// prompts and never changes known_hosts. Later calls reuse the connection for
// a few minutes, except on Windows, where ssh cannot share one.
type Remote struct {
	server  config.Server
	options []string
	control string // socket of the shared connection, or empty
}

// Dial connects to s. A failure is a *ConnectError unless ssh cannot start.
func Dial(ctx context.Context, s config.Server, vpn *config.VPNConf, socketDir string) (*Remote, error) {
	r, err := newRemote(s, vpn, socketDir, runtime.GOOS != "windows")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, connectLimit)
	defer cancel()
	if r.control == "" {
		// Connect once for nothing, to tell "could not connect" from "broke
		// while running" later.
		return r, r.connect(ctx, r.sshArgs("true"))
	}

	// Two calls at once must not both open the shared connection.
	unlock, err := lockFile(r.control + ".lock")
	if err != nil {
		return nil, err
	}
	defer unlock()
	if r.alive() {
		return r, nil
	}
	// A crash or reboot leaves a dead socket behind. ssh would keep it and
	// open a connection that nothing can use or close.
	if err := os.Remove(r.control); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return r, r.connect(ctx, append([]string{"-MNf", "-o", "ControlPersist=" + keepOpen}, r.sshArgs("")...))
}

func newRemote(s config.Server, vpn *config.VPNConf, socketDir string, share bool) (*Remote, error) {
	proxy, err := buildVPNProxyArgs(s, vpn)
	if err != nil {
		return nil, err
	}
	r := &Remote{server: s, options: append([]string{
		"-o", "BatchMode=yes",
		"-o", "LogLevel=ERROR",
		"-o", "ConnectTimeout=20",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "ForwardAgent=no",
		"-o", "ForwardX11=no",
		"-o", "ClearAllForwardings=yes",
		"-o", "RemoteCommand=none",
		"-o", "ControlMaster=no",
	}, proxy...)}

	if share {
		login, err := appendIdentityAndPort(append([]string{target(s)}, r.options...), s, "-p")
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256([]byte(strings.Join(login, "\x00")))
		if path := filepath.Join(socketDir, fmt.Sprintf("%x", sum[:6])); len(path) <= maxControlPath {
			r.control = path
			// ssh expands % tokens in the path.
			r.options = append(r.options, "-o", `ControlPath="`+strings.ReplaceAll(path, "%", "%%")+`"`)
		}
	}
	if r.control == "" {
		r.options = append(r.options, "-o", "ControlPath=none")
	}
	return r, nil
}

// sshArgs are the arguments that run command, or that only name the server
// when command is empty.
func (r *Remote) sshArgs(command string) []string {
	// newRemote already resolved the key path, so this cannot fail here.
	args, _ := appendIdentityAndPort(append([]string{"-T"}, r.options...), r.server, "-p")
	args = append(args, "--", target(r.server))
	if command != "" {
		args = append(args, command)
	}
	return args
}

// connect runs ssh until it is connected and has gone to the background, or
// has failed.
func (r *Remote) connect(ctx context.Context, args []string) error {
	// A file, because the ssh that stays in the background would hold a pipe
	// open.
	stderr, err := os.CreateTemp("", "ssht-connect-*")
	if err != nil {
		return err
	}
	defer os.Remove(stderr.Name())
	defer stderr.Close()

	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Stderr = stderr
	err = cmd.Run()
	if err == nil {
		return nil
	}
	if cmd.ProcessState == nil {
		return fmt.Errorf("start ssh: %w", err)
	}
	if ctx.Err() == context.DeadlineExceeded {
		return &ConnectError{Stderr: fmt.Sprintf("no connection after %s", connectLimit)}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	text, _ := os.ReadFile(stderr.Name())
	return &ConnectError{Stderr: strings.TrimSpace(string(text))}
}

func (r *Remote) alive() bool {
	if r.control == "" {
		return false
	}
	args := append([]string{"-O", "check"}, r.sshArgs("")...)
	return exec.Command("ssh", args...).Run() == nil
}

// Run runs command in the login shell of the server and returns its exit
// status. stdin may be nil.
func (r *Remote) Run(ctx context.Context, command string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	cmd := exec.CommandContext(ctx, "ssh", r.sshArgs(command)...)
	if stdin != nil {
		pipe, err := cmd.StdinPipe()
		if err != nil {
			return 0, err
		}
		// Nothing waits for this copy, so input that stays open does not
		// hold up a command that has ended.
		go func() {
			_, _ = io.Copy(pipe, stdin)
			_ = pipe.Close()
		}()
	}
	return r.run(ctx, cmd, stdout, stderr)
}

// Copy transfers a file or directory with scp and returns its exit status.
func (r *Remote) Copy(ctx context.Context, remotePath, localPath string, upload bool, stdout, stderr io.Writer) (int, error) {
	args, err := r.scpArgs(remotePath, localPath, upload)
	if err != nil {
		return 0, err
	}
	cmd := exec.CommandContext(ctx, "scp", args...)
	return r.run(ctx, cmd, stdout, stderr)
}

func (r *Remote) scpArgs(remotePath, localPath string, upload bool) ([]string, error) {
	localPath, err := config.ExpandHome(localPath)
	if err != nil {
		return nil, err
	}
	// scp takes text before a colon as a host name unless a slash comes first.
	if runtime.GOOS != "windows" && !filepath.IsAbs(localPath) {
		localPath = "./" + localPath
	}
	args, err := appendIdentityAndPort(append([]string{"-r"}, r.options...), r.server, "-P")
	if err != nil {
		return nil, err
	}
	host := r.server.Host
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	remote := fmt.Sprintf("%s@%s:%s", r.server.User, host, remotePath)
	if upload {
		return append(args, "--", localPath, remote), nil
	}
	return append(args, "--", remote, localPath), nil
}

// run runs cmd and tells the command's own exit status from a broken
// connection. ssh uses 255 for both, and without a shared connection to ask,
// 255 always counts as broken.
func (r *Remote) run(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) (int, error) {
	outDone, closeOut, err := relay(&cmd.Stdout, stdout)
	if err != nil {
		return 0, err
	}
	errDone, closeErr, err := relay(&cmd.Stderr, stderr)
	if err != nil {
		closeOut()
		return 0, err
	}
	err = cmd.Start()
	closeOut()
	closeErr()
	if err != nil {
		return 0, err
	}
	_ = cmd.Wait() // the status is read below
	for _, done := range []<-chan struct{}{outDone, errDone} {
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	code := cmd.ProcessState.ExitCode()
	if code < 0 || code == 255 && !r.alive() {
		return 0, ErrLost
	}
	return code, nil
}

// relay points slot at a pipe that is copied to w. The shared connection keeps
// the files it is given open until the remote command ends, which may be long
// after a timeout. With a pipe in between it never holds the caller's own.
func relay(slot *io.Writer, w io.Writer) (done <-chan struct{}, closeInput func(), err error) {
	from, to, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	*slot = to
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		defer from.Close()
		_, _ = io.Copy(w, from)
	}()
	return copied, func() { to.Close() }, nil
}
