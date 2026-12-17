package tui

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/akunbeben/ssht/internal/config"
)

// vpnTypes are the VPNs ssht can tunnel a connection through. OpenVPN is not
// one of them, so it is not offered. A saved openvpn config still shows.
var vpnTypes = []string{"wireguard", "shadowsocks", "trojan"}

func port(s config.Server) int {
	if s.Port == 0 {
		return 22
	}
	return s.Port
}

func mask(s string, masked bool) string {
	if !masked || s == "" {
		return s
	}
	return strings.Repeat("•", min(len([]rune(s)), 8))
}

func address(s config.Server, masked bool) string {
	addr := mask(s.User, masked) + "@" + mask(s.Host, masked)
	if p := port(s); p != 22 {
		addr += ":" + mask(strconv.Itoa(p), masked)
	}
	return addr
}

func sshCommand(s config.Server, masked bool) string {
	parts := []string{"ssh"}
	if s.KeyPath != "" {
		parts = append(parts, "-i", mask(s.KeyPath, masked))
	}
	if p := port(s); p != 22 {
		parts = append(parts, "-p", mask(strconv.Itoa(p), masked))
	}
	parts = append(parts, mask(s.User, masked)+"@"+mask(s.Host, masked))
	return strings.Join(parts, " ")
}

// normalizeVPNType maps config aliases to the names shown in the TUI.
func normalizeVPNType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "", "wg", "wireguard":
		return "wireguard"
	case "ss", "shadowsocks":
		return "shadowsocks"
	case "ovpn", "openvpn":
		return "openvpn"
	}
	return t
}

// effectiveVPN returns the VPN a connection uses and where it comes from.
func effectiveVPN(s config.Server, profile *config.VPNConf) (string, string) {
	switch {
	case s.VPN != nil:
		return normalizeVPNType(s.VPN.Type), "server"
	case profile != nil:
		return normalizeVPNType(profile.Type), "profile"
	}
	return "", ""
}

func shortPath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, home) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

// fit truncates s to width cells and pads it with spaces to exactly width.
func fit(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = ansi.Truncate(s, width, "…")
	return s + strings.Repeat(" ", max(width-ansi.StringWidth(s), 0))
}

// ago describes how long before now the unix time t was.
func ago(now time.Time, t int64) string {
	d := now.Sub(time.Unix(t, 0))
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
	return time.Unix(t, 0).Format("2006-01-02")
}

// splitTarget takes what a user may paste into the host field, such as
// "ssh deploy@example.com:2222", and returns its parts. user is empty and
// port is 0 when the text does not carry them.
func splitTarget(text string) (user, host string, port int) {
	host = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "ssh "))
	if at := strings.LastIndex(host, "@"); at > 0 {
		user, host = host[:at], host[at+1:]
	}
	// A bare IPv6 address has several colons and no port.
	if strings.HasPrefix(host, "[") || strings.Count(host, ":") == 1 {
		if h, p, err := net.SplitHostPort(host); err == nil {
			if n, err := strconv.Atoi(p); err == nil {
				host, port = h, n
			}
		}
	}
	return user, strings.Trim(host, "[]"), port
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}
