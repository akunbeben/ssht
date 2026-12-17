package vpn

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/curve25519"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

func newKeyPair(t *testing.T) (priv, pub []byte) {
	t.Helper()
	priv = make([]byte, 32)
	if _, err := rand.Read(priv); err != nil {
		t.Fatal(err)
	}
	pub, err := curve25519.X25519(priv, curve25519.Basepoint)
	if err != nil {
		t.Fatal(err)
	}
	return priv, pub
}

// startWireguardPeer runs a WireGuard peer on localhost with an echo server
// at 10.9.0.1:2222 inside the tunnel. It returns a client config for it.
func startWireguardPeer(t *testing.T) string {
	t.Helper()
	serverPriv, serverPub := newKeyPair(t)
	clientPriv, clientPub := newKeyPair(t)
	psk := make([]byte, 32)
	rand.Read(psk)

	tun, tnet, err := netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr("10.9.0.1")}, nil, 1420)
	if err != nil {
		t.Fatal(err)
	}
	dev := device.NewDevice(tun, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	t.Cleanup(dev.Close)

	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := udp.LocalAddr().(*net.UDPAddr).Port
	udp.Close()

	uapi := fmt.Sprintf("private_key=%s\nlisten_port=%d\npublic_key=%s\npreshared_key=%s\nallowed_ip=10.9.0.2/32\n",
		hex.EncodeToString(serverPriv), port, hex.EncodeToString(clientPub), hex.EncodeToString(psk))
	if err := dev.IpcSet(uapi); err != nil {
		t.Fatal(err)
	}
	if err := dev.Up(); err != nil {
		t.Fatal(err)
	}

	listener, err := tnet.ListenTCP(&net.TCPAddr{IP: net.ParseIP("10.9.0.1"), Port: 2222})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()

	b64 := base64.StdEncoding.EncodeToString
	// No MTU, a host name endpoint, and a preshared key: the usual client file.
	conf := fmt.Sprintf("[Interface]\nPrivateKey = %s\nAddress = 10.9.0.2/32\n\n[Peer]\nPublicKey = %s\nPresharedKey = %s\nEndpoint = localhost:%d\nAllowedIPs = 10.9.0.0/24\n",
		b64(clientPriv), b64(serverPub), b64(psk), port)
	path := filepath.Join(t.TempDir(), "wg0.conf")
	if err := os.WriteFile(path, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func echo(t *testing.T, c net.Conn) {
	t.Helper()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo = %q, %v", buf, err)
	}
}

func TestWireguardTunnelFromClientConfig(t *testing.T) {
	conf := startWireguardPeer(t)

	dev, tnet, err := newWireguardNet(conf)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := tnet.DialContext(ctx, "tcp", "10.9.0.1:2222")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	echo(t, c)
}

func TestWireguardHubServesSessionsAndReportsTargetErrors(t *testing.T) {
	conf := startWireguardPeer(t)

	// Unix socket paths are limited to about 100 bytes, so HOME must be short.
	home, err := os.MkdirTemp("/tmp", "ssht")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)

	hubErr := make(chan error, 1)
	go func() { hubErr <- RunWireguardHub(conf) }()

	var c net.Conn
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		c, err = dialWireguardHub(conf, "10.9.0.1", 2222)
		if !errors.Is(err, errHubUnreachable) {
			break
		}
		select {
		case err := <-hubErr:
			t.Fatalf("hub stopped: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("hub never came up: %v", err)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	echo(t, c)

	// A second session shares the hub. A closed port is the target's error.
	c2, err := dialWireguardHub(conf, "10.9.0.1", 2222)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	echo(t, c2)

	_, err = dialWireguardHub(conf, "10.9.0.1", 9)
	if err == nil || errors.Is(err, errHubUnreachable) {
		t.Fatalf("err = %v, want the target's dial error", err)
	}
}
