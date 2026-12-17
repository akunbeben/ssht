package ssh

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"

	"github.com/akunbeben/ssht/internal/config"
)

func BuildArgs(s config.Server, vpn *config.VPNConf, privacyMode bool) ([]string, error) {
	args := []string{"ssh"}
	if privacyMode {
		args = append(args, "-o", "LogLevel=ERROR", "-t")
	}

	proxyArgs, err := buildVPNProxyArgs(s, vpn)
	if err != nil {
		return nil, err
	}
	args = append(args, proxyArgs...)

	args, err = appendIdentityAndPort(args, s, "-p")
	if err != nil {
		return nil, err
	}

	args = append(args, "--", fmt.Sprintf("%s@%s", s.User, s.Host))
	if privacyMode {
		args = append(args, "clear; exec $SHELL -l")
	}
	return args, nil
}

// BuildSCPArgs builds a system scp command using the same per-session VPN
// proxy and SSH identity settings as BuildArgs.
func BuildSCPArgs(s config.Server, vpn *config.VPNConf, remotePath, localPath string, upload bool) ([]string, error) {
	remotePath = strings.TrimSpace(remotePath)
	if remotePath == "" {
		return nil, fmt.Errorf("remote path is required")
	}
	localPath = strings.TrimSpace(localPath)
	if localPath == "" {
		return nil, fmt.Errorf("local path is required")
	}

	localPath, err := config.ExpandHome(localPath)
	if err != nil {
		return nil, err
	}

	args := []string{"scp", "-r"}
	proxyArgs, err := buildVPNProxyArgs(s, vpn)
	if err != nil {
		return nil, err
	}
	args = append(args, proxyArgs...)

	args, err = appendIdentityAndPort(args, s, "-P")
	if err != nil {
		return nil, err
	}
	args = append(args, "--")

	remote := fmt.Sprintf("%s@%s:%s", s.User, s.Host, remotePath)
	if upload {
		return append(args, localPath, remote), nil
	}
	return append(args, remote, localPath), nil
}

// Connect runs an interactive ssh session. A remote shell that ends with a
// non-zero status is not a connection failure.
func Connect(s config.Server, vpn *config.VPNConf, privacyMode bool) error {
	err := runWithHostKeyRetry(s, "connection", func() ([]string, error) { return BuildArgs(s, vpn, privacyMode) })
	if !sshFailed(err) {
		return nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		// ssh has already printed the reason.
		return errors.New("ssh could not connect")
	}
	return err
}

// Copy transfers files with scp while keeping the TUI's terminal attached.
func Copy(s config.Server, vpn *config.VPNConf, remotePath, localPath string, upload bool) error {
	return runWithHostKeyRetry(s, "file transfer", func() ([]string, error) {
		return BuildSCPArgs(s, vpn, remotePath, localPath, upload)
	})
}

// sshFailed reports whether err means ssh itself failed. ssh exits with 255
// for its own errors and passes any other status through from the remote shell.
func sshFailed(err error) bool {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode() == 255 || exit.ExitCode() < 0
	}
	return err != nil
}

// knownHostsName is the name ssh stores a host key under.
func knownHostsName(s config.Server) string {
	if s.Port != 0 && s.Port != 22 {
		return fmt.Sprintf("[%s]:%d", s.Host, s.Port)
	}
	return s.Host
}

// runWithHostKeyRetry runs the command from build on the terminal. When ssh
// rejects a changed host key, it drops the stale key and tries once more.
func runWithHostKeyRetry(s config.Server, what string, build func() ([]string, error)) error {
	args, err := build()
	if err != nil {
		return err
	}
	bin, err := exec.LookPath(args[0])
	if err != nil {
		return fmt.Errorf("%s not found in PATH: %w", args[0], err)
	}

	for attempt := 0; ; attempt++ {
		cmd := exec.Command(bin, args[1:]...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		var stderr bytes.Buffer
		cmd.Stderr = io.MultiWriter(os.Stderr, &stderr)

		err = cmd.Run()
		if err == nil || attempt > 0 || !strings.Contains(stderr.String(), "REMOTE HOST IDENTIFICATION HAS CHANGED") {
			return err
		}
		name := knownHostsName(s)
		fmt.Fprintf(os.Stderr, "\n[ssht] Notice: Host key for %s changed. Cleaning known_hosts...\n", name)
		_ = exec.Command("ssh-keygen", "-R", name).Run()
		fmt.Fprintf(os.Stderr, "[ssht] Retrying %s...\n\n", what)
	}
}

func buildVPNProxyArgs(s config.Server, vpn *config.VPNConf) ([]string, error) {
	// Prioritize server-level VPN override.
	activeVPN := vpn
	if s.VPN != nil {
		activeVPN = s.VPN
	}
	if activeVPN == nil {
		return nil, nil
	}

	if !isSafeProxyHost(s.Host) {
		return nil, fmt.Errorf("host %q contains characters that are unsafe for ProxyCommand", s.Host)
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve ssht executable for VPN proxy: %w", err)
	}

	// On Windows, paths in ProxyCommand need care with backslashes and quotes.
	confPath := activeVPN.ConfPath
	if runtime.GOOS == "windows" {
		confPath = strings.ReplaceAll(confPath, "\\", "/")
	}

	vpnType := activeVPN.Type
	if vpnType == "" {
		vpnType = "wireguard"
	}

	// ssh expands % tokens in ProxyCommand, so a literal % must be doubled.
	literal := func(arg string) string { return proxyCommandQuote(strings.ReplaceAll(arg, "%", "%%")) }
	proxyCmd := fmt.Sprintf("%s vpn-dial --type %s --conf %s --host %s --port %s",
		literal(executable),
		literal(vpnType),
		literal(confPath),
		proxyCommandQuote("%h"),
		proxyCommandQuote("%p"),
	)

	return []string{"-o", fmt.Sprintf("ProxyCommand=%s", proxyCmd)}, nil
}

func appendIdentityAndPort(args []string, s config.Server, portFlag string) ([]string, error) {
	if s.KeyPath != "" {
		keyPath, err := config.ExpandHome(s.KeyPath)
		if err != nil {
			return nil, err
		}
		args = append(args, "-i", keyPath)
	}

	port := s.Port
	if port == 0 {
		port = 22
	}
	if port != 22 {
		args = append(args, portFlag, strconv.Itoa(port))
	}
	return args, nil
}

func proxyCommandQuote(arg string) string {
	if runtime.GOOS == "windows" {
		arg = strings.ReplaceAll(arg, `\`, `\\`)
		arg = strings.ReplaceAll(arg, `"`, `\"`)
		return `"` + arg + `"`
	}
	return `'` + strings.ReplaceAll(arg, `'`, `'\''`) + `'`
}

func isSafeProxyHost(host string) bool {
	if host == "" {
		return false
	}
	for _, r := range host {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.' || r == '-' || r == '_' || r == ':' || r == '[' || r == ']':
		default:
			return false
		}
	}
	return true
}
