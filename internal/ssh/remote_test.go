package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/akunbeben/ssht/internal/config"
)

type sshLab struct {
	dir, known, log string
	server          config.Server
	wrongKey        string
}

// startSSHD runs an unprivileged sshd on a free port and puts ssh and scp
// wrappers in PATH that ignore the user's ssh settings. The directory is in
// /tmp because a socket path must stay short.
func startSSHD(t *testing.T) *sshLab {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a unix sshd")
	}
	sshd, err := exec.LookPath("sshd")
	if err != nil {
		sshd, err = exec.LookPath("/usr/sbin/sshd")
	}
	if err != nil {
		t.Skip("sshd not installed")
	}
	sshd, _ = filepath.Abs(sshd)
	bins := map[string]string{}
	for _, name := range []string{"ssh", "scp", "ssh-keygen"} {
		if bins[name], err = exec.LookPath(name); err != nil {
			t.Skipf("%s not installed", name)
		}
	}

	dir, err := os.MkdirTemp("/tmp", "ssht-t")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := func(name string) string { return filepath.Join(dir, name) }
	write := func(name, text string, mode os.FileMode) {
		if err := os.WriteFile(path(name), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"host", "user", "wrong"} {
		if out, err := exec.Command(bins["ssh-keygen"], "-q", "-t", "ed25519", "-N", "", "-f", path(key)).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v: %s", err, out)
		}
	}
	pub := func(name string) string {
		data, err := os.ReadFile(path(name + ".pub"))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write("auth", pub("user"), 0o600)
	port := freePort(t)
	write("known", fmt.Sprintf("[127.0.0.1]:%d %s", port, pub("host")), 0o600)
	write("sshconfig", fmt.Sprintf("Host *\n UserKnownHostsFile %s\n GlobalKnownHostsFile /dev/null\n IdentitiesOnly yes\n IdentityAgent none\n UpdateHostKeys no\n", path("known")), 0o600)
	write("conf", fmt.Sprintf("Port %d\nListenAddress 127.0.0.1\nHostKey %s\nAuthorizedKeysFile %s\nStrictModes no\nUsePAM no\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nPidFile %s\nSubsystem sftp internal-sftp\n",
		port, path("host"), path("auth"), path("pid")), 0o600)
	if err := os.Mkdir(path("bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ssh", "scp"} {
		write("bin/"+name, fmt.Sprintf("#!/bin/sh\nexec '%s' -F '%s' \"$@\"\n", bins[name], path("sshconfig")), 0o700)
	}

	args := []string{"-D", "-f", path("conf"), "-E", path("log")}
	// Newer versions block an address after failed logins, which tests make.
	if exec.Command(sshd, "-t", "-f", path("conf"), "-o", "PerSourcePenalties=no").Run() == nil {
		args = append(args, "-o", "PerSourcePenalties=no")
	}
	daemon := exec.Command(sshd, args...)
	if err := daemon.Start(); err != nil {
		t.Fatalf("start sshd: %v", err)
	}
	exited := make(chan struct{})
	go func() { _ = daemon.Wait(); close(exited) }()
	t.Cleanup(func() { _ = daemon.Process.Kill(); <-exited })
	// Runs before sshd stops: ends every ssh that still uses this directory.
	t.Cleanup(func() { _ = exec.Command("pkill", "-f", dir+"/").Run() })

	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			c.Close()
			break
		}
		select {
		case <-exited:
		default:
			if time.Now().Before(deadline) {
				continue
			}
		}
		log, _ := os.ReadFile(path("log"))
		if strings.Contains(string(log), "privilege separation") {
			t.Skipf("sshd cannot run here: %s", log)
		}
		t.Fatalf("sshd did not start: %s", log)
	}

	t.Setenv("PATH", path("bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	return &sshLab{
		dir: dir, known: path("known"), log: path("log"), wrongKey: path("wrong"),
		server: config.Server{ID: "1", Name: "lab", Host: "127.0.0.1", Port: port, User: currentUser(t), KeyPath: path("user")},
	}
}

func currentUser(t *testing.T) string {
	out, err := exec.Command("id", "-un").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// dial connects with its own socket directory and closes the shared
// connection when the test ends.
func (lab *sshLab) dial(t *testing.T) *Remote {
	t.Helper()
	sockets, err := os.MkdirTemp(lab.dir, "s")
	if err != nil {
		t.Fatal(err)
	}
	r, err := Dial(context.Background(), lab.server, nil, sockets)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	if r.control == "" {
		t.Fatalf("no shared connection, socket directory %s", sockets)
	}
	closeShared(t, r)
	return r
}

func closeShared(t *testing.T, r *Remote) {
	t.Cleanup(func() {
		_ = exec.Command("ssh", append([]string{"-O", "exit"}, r.sshArgs("")...)...).Run()
	})
}

func masterPID(t *testing.T, r *Remote) int {
	t.Helper()
	out, err := exec.Command("ssh", append([]string{"-O", "check"}, r.sshArgs("")...)...).CombinedOutput()
	m := regexp.MustCompile(`pid=(\d+)`).FindSubmatch(out)
	if err != nil || m == nil {
		t.Fatalf("no shared connection: %v: %s", err, out)
	}
	pid, _ := strconv.Atoi(string(m[1]))
	return pid
}

// sleeper is a remote command that records its process, so the test can end
// what outlives the connection.
func (lab *sshLab) sleeper(t *testing.T) (command, pidFile string) {
	pidFile = filepath.Join(t.TempDir(), "pid")
	t.Cleanup(func() {
		data, _ := os.ReadFile(pidFile)
		if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
			_ = killPID(pid)
		}
	})
	return fmt.Sprintf(`sh -c 'echo $$ > "%s"; exec sleep 8'`, pidFile), pidFile
}

func waitForFile(path string) {
	for range 250 {
		if data, _ := os.ReadFile(path); len(data) > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func run(t *testing.T, r *Remote, command string, stdin io.Reader) (int, string, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out, errOut bytes.Buffer
	code, err := r.Run(ctx, command, stdin, &out, &errOut)
	return code, out.String(), errOut.String(), err
}

func TestRemoteAgainstSSHD(t *testing.T) {
	lab := startSSHD(t)

	t.Run("output and status pass through", func(t *testing.T) {
		r := lab.dial(t)
		code, out, errOut, err := run(t, r, `sh -c 'echo out; echo err >&2; exit 7'`, nil)
		if err != nil || code != 7 || out != "out\n" || errOut != "err\n" {
			t.Errorf("code=%d out=%q err=%q %v", code, out, errOut, err)
		}
		if code, out, _, err = run(t, r, "cat", strings.NewReader("piped\n")); err != nil || code != 0 || out != "piped\n" {
			t.Errorf("stdin: code=%d out=%q %v", code, out, err)
		}
		if code, _, _, err = run(t, r, `sh -c 'exit 255'`, nil); err != nil || code != 255 {
			t.Errorf("a real exit 255: code=%d %v", code, err)
		}
	})

	t.Run("open stdin does not hold up the end", func(t *testing.T) {
		r := lab.dial(t)
		in, w := io.Pipe()
		defer w.Close()
		start := time.Now()
		code, out, _, err := run(t, r, "echo done", in)
		if err != nil || code != 0 || out != "done\n" || time.Since(start) > 5*time.Second {
			t.Errorf("code=%d out=%q %v after %s", code, out, err, time.Since(start))
		}
	})

	t.Run("deadline", func(t *testing.T) {
		r := lab.dial(t)
		command, pidFile := lab.sleeper(t)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		start := time.Now()
		_, err := r.Run(ctx, command, nil, io.Discard, io.Discard)
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
			t.Errorf("err = %v after %s", err, time.Since(start))
		}
		waitForFile(pidFile)
	})

	t.Run("killed shared connection is lost", func(t *testing.T) {
		r := lab.dial(t)
		pid := masterPID(t, r)
		command, pidFile := lab.sleeper(t)
		done := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, err := r.Run(ctx, command, nil, io.Discard, io.Discard)
			done <- err
		}()
		waitForFile(pidFile)
		if err := killPID(pid); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, ErrLost) {
			t.Errorf("err = %v, want ErrLost", err)
		}
	})

	t.Run("a dead socket is replaced", func(t *testing.T) {
		r := lab.dial(t)
		if err := killPID(masterPID(t, r)); err != nil {
			t.Fatal(err)
		}
		for range 250 { // until ssh is gone
			if !r.alive() {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if _, err := os.Stat(r.control); err != nil {
			t.Fatalf("the kill left no socket, so this tests nothing: %v", err)
		}
		again, err := Dial(context.Background(), lab.server, nil, filepath.Dir(r.control))
		if err != nil || !again.alive() {
			t.Errorf("no shared connection after a dead one: %v", err)
		}
	})

	t.Run("failed connections", func(t *testing.T) {
		before, err := os.ReadFile(lab.known)
		if err != nil {
			t.Fatal(err)
		}
		wrongKey, closed, unknown := lab.server, lab.server, lab.server
		wrongKey.KeyPath = lab.wrongKey
		closed.Port = freePort(t)
		unknown.Host = "localhost"
		for name, c := range map[string]struct {
			server config.Server
			text   string
		}{
			"wrong key":        {wrongKey, "Permission denied"},
			"closed port":      {closed, "refused"},
			"unknown host key": {unknown, "Host key verification failed"},
		} {
			sockets, _ := os.MkdirTemp(lab.dir, "s")
			_, err := Dial(context.Background(), c.server, nil, sockets)
			var refused *ConnectError
			if !errors.As(err, &refused) || !strings.Contains(refused.Stderr, c.text) {
				t.Errorf("%s: err = %v", name, err)
			}
		}
		if after, _ := os.ReadFile(lab.known); !bytes.Equal(before, after) {
			t.Errorf("known_hosts changed:\n%s", after)
		}
	})

	t.Run("parallel dials share one connection", func(t *testing.T) {
		sockets, _ := os.MkdirTemp(lab.dir, "s")
		logins := func() int {
			log, _ := os.ReadFile(lab.log)
			return strings.Count(string(log), "Accepted publickey")
		}
		before := logins()
		var remotes [2]*Remote
		var errs [2]error
		var wg sync.WaitGroup
		for i := range remotes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				remotes[i], errs[i] = Dial(context.Background(), lab.server, nil, sockets)
			}()
		}
		wg.Wait()
		for i := range remotes {
			if errs[i] != nil {
				t.Fatal(errs[i])
			}
		}
		closeShared(t, remotes[0])
		if remotes[0].control != remotes[1].control {
			t.Errorf("sockets differ: %s, %s", remotes[0].control, remotes[1].control)
		}
		if got := logins() - before; got != 1 {
			t.Errorf("logins = %d, want 1", got)
		}
	})

	t.Run("copy both ways", func(t *testing.T) {
		r := lab.dial(t)
		local, remote := t.TempDir(), t.TempDir()
		t.Chdir(local)
		if err := os.WriteFile("a:b.txt", []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			remote, local string
			upload        bool
		}{
			{remote + "/up.txt", "a:b.txt", true},
			{remote + "/up.txt", "c:d.txt", false},
		} {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			var out bytes.Buffer
			code, err := r.Copy(ctx, c.remote, c.local, c.upload, io.Discard, &out)
			cancel()
			if err != nil || code != 0 {
				t.Fatalf("copy upload=%v: code=%d %v: %s", c.upload, code, err, &out)
			}
		}
		if got, err := os.ReadFile("c:d.txt"); err != nil || string(got) != "data" {
			t.Errorf("downloaded %q, %v", got, err)
		}
	})

	t.Run("without a shared connection", func(t *testing.T) {
		r, err := newRemote(lab.server, nil, lab.dir, false)
		if err != nil {
			t.Fatal(err)
		}
		code, out, errOut, err := run(t, r, `sh -c 'echo alone; exit 4'`, nil)
		if r.control != "" || err != nil || code != 4 || out != "alone\n" {
			t.Errorf("code=%d out=%q err=%q %v", code, out, errOut, err)
		}
	})
}

func killPID(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
