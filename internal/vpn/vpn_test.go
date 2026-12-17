package vpn

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=" // 32 bytes

func TestParseSSUriPlainUserInfo(t *testing.T) {
	cfg, err := parseSSUri("ss://aes-256-gcm:p%40ss%3Aword@example.com:8388")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Method != "aes-256-gcm" || cfg.Password != "p@ss:word" || cfg.Server != "example.com:8388" {
		t.Fatalf("cfg = %+v", cfg)
	}
	for _, bad := range []string{"ss://example.com:8388", "ss://aes-256-gcm:pw@example.com", "ss://!!!@example.com:1"} {
		if _, err := parseSSUri(bad); err == nil {
			t.Errorf("%s: expected an error", bad)
		}
	}
}

func TestSocksAddr(t *testing.T) {
	got, err := socksAddr("10.0.0.1", 2222)
	if err != nil || !bytes.Equal(got, []byte{1, 10, 0, 0, 1, 0x08, 0xAE}) {
		t.Fatalf("ipv4 = %v, %v", got, err)
	}
	got, _ = socksAddr("db", 22)
	if !bytes.Equal(got, []byte{3, 2, 'd', 'b', 0, 22}) {
		t.Fatalf("domain = %v", got)
	}
	if _, err := socksAddr(strings.Repeat("a", 256), 22); err == nil {
		t.Fatal("a host longer than 255 bytes must be rejected")
	}
}

func TestShadowsocksStreamRoundTrip(t *testing.T) {
	for _, method := range []string{"aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305"} {
		a, b := net.Pipe()
		client, _ := newSSConn(a, method, "secret")
		server, _ := newSSConn(b, method, "secret")

		want := bytes.Repeat([]byte("ssht"), 10000) // spans several frames
		go func() {
			client.Write(want[:5])
			client.Write(want[5:])
			client.Close()
		}()
		got, err := io.ReadAll(server)
		if err != nil {
			t.Fatalf("%s: read: %v", method, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s: got %d bytes, want %d", method, len(got), len(want))
		}
	}
}

func TestParseConfigAndBuildUAPI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wg0.conf")
	os.WriteFile(path, []byte(`[Interface]
PrivateKey = `+testKey+`
Address = 10.0.0.2/32, fd00::2/128
DNS = 1.1.1.1

[Peer]
PublicKey = `+testKey+`
PresharedKey = `+testKey+`
Endpoint = vpn.example.com:51820
AllowedIPs = 10.0.0.0/8
PersistentKeepalive = 25
`), 0o600)

	cfg, err := ParseConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	uapi, err := buildUAPI(cfg, func(e string) (string, error) {
		if e != "vpn.example.com:51820" {
			t.Errorf("resolve called with %q", e)
		}
		return "203.0.113.7:51820", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	hex := "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	want := "private_key=" + hex + "\npublic_key=" + hex + "\npreshared_key=" + hex +
		"\nendpoint=203.0.113.7:51820\npersistent_keepalive_interval=25\nallowed_ip=10.0.0.0/8\n"
	if uapi != want {
		t.Fatalf("uapi =\n%s\nwant\n%s", uapi, want)
	}

	cfg.Peers[0].PublicKey = "not-a-key"
	if _, err := buildUAPI(cfg, resolveEndpoint); err == nil {
		t.Fatal("a bad peer key must be an error, not a silent skip")
	}
	cfg.Peers = nil
	if _, err := buildUAPI(cfg, resolveEndpoint); err == nil {
		t.Fatal("a config without peers must be an error")
	}
}

func TestResolveEndpointKeepsIPLiterals(t *testing.T) {
	for _, e := range []string{"203.0.113.7:51820", "[2001:db8::1]:51820"} {
		if got, err := resolveEndpoint(e); err != nil || got != e {
			t.Errorf("resolveEndpoint(%q) = %q, %v", e, got, err)
		}
	}
}

func TestEndpointStringUnmapsIPv4(t *testing.T) {
	for in, want := range map[string]string{
		"[::ffff:203.0.113.7]:51820": "203.0.113.7:51820",
		"203.0.113.7:51820":          "203.0.113.7:51820",
		"[2001:db8::1]:51820":        "[2001:db8::1]:51820",
	} {
		if got := endpointString(netip.MustParseAddrPort(in)); got != want {
			t.Errorf("endpointString(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestDialHubReportsMissingHub(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	if _, err := dialWireguardHub("/nowhere/wg0.conf", "10.0.0.1", 22); !errors.Is(err, errHubUnreachable) {
		t.Fatalf("err = %v, want errHubUnreachable", err)
	}
	_, err := DialSharedWireguard("/nowhere/wg0.conf", "10.0.0.1", 22)
	if err == nil || !strings.Contains(err.Error(), "WireGuard config") {
		t.Fatalf("err = %v, want a config error without waiting for the hub", err)
	}
}
