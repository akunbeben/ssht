package vpn

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
	"golang.org/x/crypto/hkdf"
)

// ShadowSocks AEAD Dialer implementation without external dependencies
// Supports: aes-128-gcm, aes-256-gcm, chacha20-ietf-poly1305

type ssConfig struct {
	Method   string
	Password string
	Server   string
}

// parseSSUri accepts ss://method:password@host:port and the SIP002 form,
// where method:password is base64 encoded.
func parseSSUri(uri string) (*ssConfig, error) {
	if !strings.HasPrefix(uri, "ss://") {
		return nil, fmt.Errorf("invalid shadowsocks uri")
	}

	u, err := url.Parse(uri)
	if err != nil {
		return nil, fmt.Errorf("invalid shadowsocks uri") // url errors repeat the password
	}
	if u.Hostname() == "" || u.Port() == "" {
		return nil, fmt.Errorf("shadowsocks uri needs a server host and port")
	}
	cfg := &ssConfig{Server: u.Host}

	if password, ok := u.User.Password(); ok {
		cfg.Method, cfg.Password = u.User.Username(), password
		return cfg, nil
	}

	userInfo := u.User.Username()
	if userInfo == "" {
		return nil, fmt.Errorf("missing user info in shadowsocks uri")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(userInfo, "="))
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(userInfo, "="))
	}
	method, password, ok := strings.Cut(string(decoded), ":")
	if err != nil || !ok {
		return nil, fmt.Errorf("invalid user info in shadowsocks uri")
	}
	cfg.Method, cfg.Password = method, password
	return cfg, nil
}

func DialShadowsocks(confPath, host string, port int) (net.Conn, error) {
	cfg, err := parseSSUri(confPath)
	if err != nil {
		return nil, err
	}
	req, err := socksAddr(host, port)
	if err != nil {
		return nil, err
	}

	c, err := net.DialTimeout("tcp", cfg.Server, dialTimeout)
	if err != nil {
		return nil, fmt.Errorf("connect to shadowsocks server: %w", err)
	}

	ssConn, err := newSSConn(c, cfg.Method, cfg.Password)
	if err != nil {
		c.Close()
		return nil, err
	}

	// The stream starts with the target address.
	if _, err := ssConn.Write(req); err != nil {
		ssConn.Close()
		return nil, err
	}

	return ssConn, nil
}

func newSSConn(c net.Conn, method, password string) (net.Conn, error) {
	keyLen := 0
	switch strings.ToLower(method) {
	case "aes-128-gcm":
		keyLen = 16
	case "aes-256-gcm":
		keyLen = 32
	case "chacha20-ietf-poly1305":
		keyLen = 32
	default:
		return nil, fmt.Errorf("unsupported shadowsocks method: %s", method)
	}

	key := evpBytesToKey(password, keyLen)
	return &ssAEADConn{
		Conn:    c,
		method:  method,
		key:     key,
		readIV:  nil,
		writeIV: nil,
		reader:  nil,
		writer:  nil,
	}, nil
}

func evpBytesToKey(password string, keyLen int) []byte {
	var m []byte
	prev := []byte{}
	for len(m) < keyLen {
		h := sha1.New()
		h.Write(prev)
		h.Write([]byte(password))
		prev = h.Sum(nil)
		m = append(m, prev...)
	}
	return m[:keyLen]
}

type ssAEADConn struct {
	net.Conn
	method  string
	key     []byte
	readIV  []byte
	writeIV []byte
	reader  *aeadReader
	writer  *aeadWriter
}

func (c *ssAEADConn) Read(b []byte) (int, error) {
	if c.reader == nil {
		salt := make([]byte, len(c.key))
		if _, err := io.ReadFull(c.Conn, salt); err != nil {
			return 0, err
		}
		c.readIV = salt
		aead, err := c.createAEAD(salt)
		if err != nil {
			return 0, err
		}
		c.reader = &aeadReader{conn: c.Conn, aead: aead}
	}
	return c.reader.Read(b)
}

func (c *ssAEADConn) Write(b []byte) (int, error) {
	if c.writer == nil {
		salt := make([]byte, len(c.key))
		if _, err := io.ReadFull(rand.Reader, salt); err != nil {
			return 0, err
		}
		if _, err := c.Conn.Write(salt); err != nil {
			return 0, err
		}
		c.writeIV = salt
		aead, err := c.createAEAD(salt)
		if err != nil {
			return 0, err
		}
		c.writer = &aeadWriter{conn: c.Conn, aead: aead}
	}
	return c.writer.Write(b)
}

func (c *ssAEADConn) createAEAD(salt []byte) (cipher.AEAD, error) {
	subKey := make([]byte, len(c.key))
	info := []byte("ss-subkey")
	r := hkdf.New(sha1.New, c.key, salt, info)
	if _, err := io.ReadFull(r, subKey); err != nil {
		return nil, err
	}

	switch strings.ToLower(c.method) {
	case "aes-128-gcm", "aes-256-gcm":
		block, err := aes.NewCipher(subKey)
		if err != nil {
			return nil, err
		}
		return cipher.NewGCM(block)
	case "chacha20-ietf-poly1305":
		return chacha20poly1305.New(subKey)
	}
	return nil, fmt.Errorf("unsupported method")
}

type aeadReader struct {
	conn     net.Conn
	aead     cipher.AEAD
	nonce    []byte
	buf      []byte
	leftover []byte
}

func (r *aeadReader) Read(b []byte) (int, error) {
	if len(r.leftover) > 0 {
		n := copy(b, r.leftover)
		r.leftover = r.leftover[n:]
		return n, nil
	}

	if r.nonce == nil {
		r.nonce = make([]byte, r.aead.NonceSize())
	}

	// Read 2-byte length
	lenBuf := make([]byte, 2+r.aead.Overhead())
	if _, err := io.ReadFull(r.conn, lenBuf); err != nil {
		return 0, err
	}

	payloadLenBuf, err := r.aead.Open(nil, r.nonce, lenBuf, nil)
	if err != nil {
		return 0, err
	}
	incrementNonce(r.nonce)

	payloadLen := int(payloadLenBuf[0])<<8 | int(payloadLenBuf[1])
	payload := make([]byte, payloadLen+r.aead.Overhead())
	if _, err := io.ReadFull(r.conn, payload); err != nil {
		return 0, err
	}

	decrypted, err := r.aead.Open(nil, r.nonce, payload, nil)
	if err != nil {
		return 0, err
	}
	incrementNonce(r.nonce)

	n := copy(b, decrypted)
	if n < len(decrypted) {
		r.leftover = decrypted[n:]
	}
	return n, nil
}

type aeadWriter struct {
	conn  net.Conn
	aead  cipher.AEAD
	nonce []byte
}

func (r *aeadWriter) Write(b []byte) (int, error) {
	if r.nonce == nil {
		r.nonce = make([]byte, r.aead.NonceSize())
	}

	written := 0
	for written < len(b) {
		payloadLen := len(b) - written
		if payloadLen > 0x3FFF {
			payloadLen = 0x3FFF
		}

		// Sealed length, then sealed payload, sent as one packet.
		lenBuf := []byte{byte(payloadLen >> 8), byte(payloadLen)}
		frame := r.aead.Seal(make([]byte, 0, 2+payloadLen+2*r.aead.Overhead()), r.nonce, lenBuf, nil)
		incrementNonce(r.nonce)
		frame = r.aead.Seal(frame, r.nonce, b[written:written+payloadLen], nil)
		incrementNonce(r.nonce)
		if _, err := r.conn.Write(frame); err != nil {
			return written, err
		}
		written += payloadLen
	}

	return written, nil
}

func incrementNonce(nonce []byte) {
	for i := range nonce {
		nonce[i]++
		if nonce[i] != 0 {
			break
		}
	}
}
