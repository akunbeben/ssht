package vpn

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
)

// Trojan Dialer implementation without external dependencies
// Protocol: hash(password) + CRLF + type + address + port + CRLF + payload

func DialTrojan(confPath, host string, port int) (net.Conn, error) {
	// For now, confPath is the URI directly
	u, err := url.Parse(confPath)
	if err != nil {
		return nil, fmt.Errorf("invalid trojan uri") // url errors repeat the password
	}

	if u.Scheme != "trojan" || u.Hostname() == "" || u.User.Username() == "" {
		return nil, fmt.Errorf("trojan config must look like trojan://password@host:port")
	}

	password := u.User.Username()
	serverHost := u.Hostname()
	serverPort := u.Port()
	if serverPort == "" {
		serverPort = "443"
	}

	// Trojan usually runs over TLS
	tlsConfig := &tls.Config{
		InsecureSkipVerify: u.Query().Get("allowInsecure") == "1",
		ServerName:         u.Query().Get("sni"),
	}
	if tlsConfig.ServerName == "" {
		tlsConfig.ServerName = serverHost
	}

	addr, err := socksAddr(host, port)
	if err != nil {
		return nil, err
	}

	c, err := tls.DialWithDialer(&net.Dialer{Timeout: dialTimeout}, "tcp", net.JoinHostPort(serverHost, serverPort), tlsConfig)
	if err != nil {
		return nil, fmt.Errorf("connect to trojan server: %w", err)
	}

	h := sha256.New()
	h.Write([]byte(password))
	passwordHash := hex.EncodeToString(h.Sum(nil))

	header := make([]byte, 0, 56+2+1+len(addr)+2)
	header = append(header, []byte(passwordHash)...)
	header = append(header, '\r', '\n')
	header = append(header, 1) // Command: Connect
	header = append(header, addr...)
	header = append(header, '\r', '\n')

	if _, err := c.Write(header); err != nil {
		c.Close()
		return nil, err
	}

	return c, nil
}
