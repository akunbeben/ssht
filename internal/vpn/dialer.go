package vpn

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/akunbeben/ssht/internal/config"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// defaultWireguardMTU is what wg-quick uses when the config sets none.
const defaultWireguardMTU = 1420

func keyToHex(key string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		return "", err
	}
	if len(b) != 32 {
		return "", fmt.Errorf("key must be 32 bytes, got %d", len(b))
	}
	return hex.EncodeToString(b), nil
}

func Dial(vpnType, confPath, host string, port int) (net.Conn, error) {
	switch strings.ToLower(vpnType) {
	case "wireguard", "wg", "":
		return DialSharedWireguard(confPath, host, port)
	case "shadowsocks", "ss":
		return DialShadowsocks(confPath, host, port)
	case "trojan":
		return DialTrojan(confPath, host, port)
	case "openvpn", "ovpn":
		return DialOpenVPN(confPath, host, port)
	default:
		return nil, fmt.Errorf("unsupported vpn type: %s", vpnType)
	}
}

func newWireguardNet(confPath string) (*device.Device, *netstack.Net, error) {
	confPath, err := config.ExpandHome(confPath)
	if err != nil {
		return nil, nil, fmt.Errorf("expand home: %w", err)
	}

	cfg, err := ParseConfig(confPath)
	if err != nil {
		return nil, nil, fmt.Errorf("parse config: %w", err)
	}

	localIPs := parseAddresses(cfg.Address, true)
	if len(localIPs) == 0 {
		return nil, nil, fmt.Errorf("no valid Address in [Interface]")
	}
	dnsIPs := parseAddresses(cfg.DNS, false)

	mtu := cfg.MTU
	if mtu <= 0 {
		mtu = defaultWireguardMTU
	}
	tun, tnet, err := netstack.CreateNetTUN(localIPs, dnsIPs, mtu)
	if err != nil {
		return nil, nil, fmt.Errorf("create netstack: %w", err)
	}

	dev := device.NewDevice(tun, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))

	uapi, err := buildUAPI(cfg, resolveEndpoint)
	if err != nil {
		dev.Close()
		return nil, nil, err
	}

	if err := dev.IpcSet(uapi); err != nil {
		dev.Close()
		return nil, nil, fmt.Errorf("configure device: %w", err)
	}

	if err := dev.Up(); err != nil {
		dev.Close()
		return nil, nil, fmt.Errorf("bring up device: %w", err)
	}

	return dev, tnet, nil
}

func parseAddresses(addrs []string, stripMask bool) []netip.Addr {
	res := make([]netip.Addr, 0, len(addrs))
	for _, addr := range addrs {
		if stripMask {
			if idx := strings.Index(addr, "/"); idx != -1 {
				addr = addr[:idx]
			}
		}
		if ip, err := netip.ParseAddr(addr); err == nil {
			res = append(res, ip)
		}
	}
	return res
}

// resolveEndpoint turns host:port into ip:port, which is all WireGuard accepts.
func resolveEndpoint(endpoint string) (string, error) {
	if _, err := netip.ParseAddrPort(endpoint); err == nil {
		return endpoint, nil
	}
	addr, err := net.ResolveUDPAddr("udp", endpoint)
	if err != nil {
		return "", err
	}
	return endpointString(addr.AddrPort()), nil
}

// endpointString writes an IPv4 address in its plain form. The resolver can
// return it IPv4-mapped (::ffff:a.b.c.d), which Linux rejects on the IPv6
// socket WireGuard would then use.
func endpointString(ap netip.AddrPort) string {
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()).String()
}

func buildUAPI(cfg *Config, resolve func(endpoint string) (string, error)) (string, error) {
	privHex, err := keyToHex(cfg.PrivateKey)
	if err != nil {
		return "", fmt.Errorf("invalid PrivateKey: %w", err)
	}
	if len(cfg.Peers) == 0 {
		return "", fmt.Errorf("no [Peer] section")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "private_key=%s\n", privHex)
	for _, p := range cfg.Peers {
		pubHex, err := keyToHex(p.PublicKey)
		if err != nil {
			return "", fmt.Errorf("invalid peer PublicKey %q: %w", p.PublicKey, err)
		}
		fmt.Fprintf(&b, "public_key=%s\n", pubHex)
		if p.PresharedKey != "" {
			pskHex, err := keyToHex(p.PresharedKey)
			if err != nil {
				return "", fmt.Errorf("invalid peer PresharedKey: %w", err)
			}
			fmt.Fprintf(&b, "preshared_key=%s\n", pskHex)
		}
		if p.Endpoint != "" {
			endpoint, err := resolve(p.Endpoint)
			if err != nil {
				return "", fmt.Errorf("resolve Endpoint %q: %w", p.Endpoint, err)
			}
			fmt.Fprintf(&b, "endpoint=%s\n", endpoint)
		}
		if p.PersistentKeepalive > 0 {
			fmt.Fprintf(&b, "persistent_keepalive_interval=%d\n", p.PersistentKeepalive)
		}
		for _, a := range p.AllowedIPs {
			fmt.Fprintf(&b, "allowed_ip=%s\n", a)
		}
	}
	return b.String(), nil
}

// dialTimeout bounds how long a proxy server may take to accept a connection.
const dialTimeout = 30 * time.Second

// socksAddr encodes host:port in the SOCKS5 address form that ShadowSocks and
// Trojan both use.
func socksAddr(host string, port int) ([]byte, error) {
	var addr []byte
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			addr = append([]byte{1}, ip4...)
		} else {
			addr = append([]byte{4}, ip.To16()...)
		}
	} else {
		if len(host) == 0 || len(host) > 255 {
			return nil, fmt.Errorf("host name must be 1-255 bytes")
		}
		addr = append([]byte{3, byte(len(host))}, host...)
	}
	return append(addr, byte(port>>8), byte(port)), nil
}
