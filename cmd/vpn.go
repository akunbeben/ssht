package cmd

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/akunbeben/ssht/internal/vpn"
)

var vpnDialCmd = &cobra.Command{
	Use:    "vpn-dial",
	Short:  "Establish a tunneled connection for SSH ProxyCommand",
	Hidden: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		conf, _ := cmd.Flags().GetString("conf")
		host, _ := cmd.Flags().GetString("host")
		portStr, _ := cmd.Flags().GetString("port")
		port, err := strconv.Atoi(portStr)
		if err != nil || port <= 0 || port > 65535 {
			return fmt.Errorf("port must be 1-65535")
		}
		vpnType, _ := cmd.Flags().GetString("type")

		if conf == "" || host == "" {
			return fmt.Errorf("missing required flags")
		}

		// ssh passes a bare address, but a saved host may carry IPv6 brackets.
		conn, err := vpn.Dial(vpnType, conf, strings.Trim(host, "[]"), port)
		if err != nil {
			return err
		}
		defer conn.Close()

		copyErr := make(chan error, 2)
		go func() {
			_, err := io.Copy(conn, os.Stdin)
			copyErr <- err
		}()
		go func() {
			_, err := io.Copy(os.Stdout, conn)
			copyErr <- err
		}()

		return <-copyErr
	},
}

var vpnHubCmd = &cobra.Command{
	Use:    "vpn-hub",
	Short:  "Run a shared userspace VPN hub",
	Hidden: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		conf, _ := cmd.Flags().GetString("conf")
		vpnType, _ := cmd.Flags().GetString("type")
		if conf == "" {
			return fmt.Errorf("missing required flags")
		}
		if vpnType != "" && vpnType != "wireguard" && vpnType != "wg" {
			return fmt.Errorf("vpn-hub only supports wireguard")
		}
		return vpn.RunWireguardHub(conf)
	},
}

func init() {
	rootCmd.AddCommand(vpnDialCmd)
	rootCmd.AddCommand(vpnHubCmd)
	vpnDialCmd.Flags().String("conf", "", "VPN config path or URI")
	vpnDialCmd.Flags().String("host", "", "Target host")
	vpnDialCmd.Flags().String("port", "22", "Target port")
	vpnDialCmd.Flags().String("type", "wireguard", "VPN type (wireguard, shadowsocks, trojan, openvpn)")
	vpnHubCmd.Flags().String("conf", "", "VPN config path")
	vpnHubCmd.Flags().String("type", "wireguard", "VPN type")
}
