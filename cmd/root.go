package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/akunbeben/ssht/internal/config"
	"github.com/akunbeben/ssht/internal/ssh"
	"github.com/akunbeben/ssht/internal/tui"
	"github.com/akunbeben/ssht/internal/vpn"
)

var profileFlag string

var rootCmd = &cobra.Command{
	Use:   "ssht [server]",
	Short: "Fast SSH launcher and server manager",
	Long: `Fast SSH launcher and server manager.

Run ssht to pick a server from the list. Run "ssht <server>" to connect
straight away when the name matches one server. Otherwise the list opens
with that search filled in.`,
	// main prints the error once. Usage text would bury it, and it must stay
	// out of ssh output when vpn-dial fails.
	SilenceUsage:      true,
	SilenceErrors:     true,
	Args:              cobra.ArbitraryArgs,
	ValidArgsFunction: completeServerNames,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := needTerminal(); err != nil {
			return err
		}
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		profileName, err := resolveProfile(cfg, profileFlag)
		if err != nil {
			return err
		}

		session := &tui.Session{LastUsed: config.LoadUsage()}
		if query := strings.Join(args, " "); query != "" {
			if server, ok := matchServer(cfg.Profiles[profileName].Servers, query); ok {
				return connect(cfg, profileName, server)
			}
			session.Filter = query
		}

		profile := cfg.Profiles[profileName]
		found := newCandidates(profile, readHistoryEntries())
		merged, _ := mergeImportedServers(profile, found, uuid.NewString)
		session.Imports = merged.Servers[len(profile.Servers):]
		session.ImportProfile = profileName

		repo := openSyncRepo(cfg)
		if repo != nil {
			session.Sync = &tui.Sync{Fetch: repo.fetch, Integrate: repo.integrate, Err: readSyncError()}
			defer startBackgroundPush()
		}

		for {
			action, err := tui.Run(cfg, profileName, session)
			if err != nil {
				return err
			}
			// The profile may have been switched in the TUI.
			profileName = action.ProfileName
			if action.Server != nil {
				session.SelectID = action.Server.ID
			}
			if action.Type == tui.ActionNone {
				return nil
			}
			err = runAction(cfg, action, session)
			if err == nil && action.Type == tui.ActionSCP {
				session.Notice = "Transfer finished"
			}
			pauseOnError(err)
		}
	},
}

var connectCmd = &cobra.Command{
	Use:               "connect <server>",
	Short:             "Connect to a server by name without opening the list",
	Args:              cobra.MinimumNArgs(1),
	ValidArgsFunction: completeServerNames,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := needTerminal(); err != nil {
			return err
		}
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		profileName, err := resolveProfile(cfg, profileFlag)
		if err != nil {
			return err
		}
		query := strings.Join(args, " ")
		server, ok := matchServer(cfg.Profiles[profileName].Servers, query)
		if !ok {
			return fmt.Errorf("no single server in profile %q matches %q", profileName, query)
		}
		return connect(cfg, profileName, server)
	},
}

// needTerminal keeps the interactive commands from running where nobody can
// see or answer them. It points agents, which often have no terminal, to the
// commands made for them.
func needTerminal() error {
	if term.IsTerminal(os.Stdin.Fd()) || term.IsTerminal(os.Stdout.Fd()) {
		return nil
	}
	return errors.New("this command needs a terminal. Agents and scripts can run: ssht agent")
}

// matchServer finds the server a typed name means: the one with that exact
// name, or else the only one whose name contains it. Case does not matter.
func matchServer(servers []config.Server, query string) (config.Server, bool) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return config.Server{}, false
	}
	var partial []config.Server
	for _, s := range servers {
		name := strings.ToLower(s.Name)
		if name == q {
			return s, true
		}
		if strings.Contains(name, q) {
			partial = append(partial, s)
		}
	}
	if len(partial) == 1 {
		return partial[0], true
	}
	return config.Server{}, false
}

func completeServerNames(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
	cfg, err := config.Load()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	profileName, err := resolveProfile(cfg, profileFlag)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var names []string
	for _, s := range cfg.Profiles[profileName].Servers {
		names = append(names, s.Name)
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}

// connectingLine tells the user what is happening while ssh and the VPN set
// up, which can take a few seconds with nothing else on screen.
func connectingLine(s config.Server, profileVPN *config.VPNConf, privacy bool) string {
	line := "Connecting"
	if !privacy {
		line += " to " + s.Name
	}
	vpnConf := profileVPN
	if s.VPN != nil {
		vpnConf = s.VPN
	}
	if vpnConf != nil {
		vpnType := vpnConf.Type
		if vpnType == "" {
			vpnType = "wireguard"
		}
		line += " via " + vpnType
	}
	return line + "…"
}

// connect opens an ssh session and remembers that the server was used.
func connect(cfg *config.Config, profileName string, s config.Server) error {
	vpnConf := cfg.Profiles[profileName].VPN
	fmt.Fprintln(os.Stderr, connectingLine(s, vpnConf, cfg.PrivacyMode))
	_, _ = config.RecordUse(s.ID, time.Now())
	return ssh.Connect(s, vpnConf, cfg.PrivacyMode)
}

// resolveProfile picks the profile named by the flag, or the last used one.
func resolveProfile(cfg *config.Config, flag string) (string, error) {
	name := flag
	if name == "" {
		name = cfg.LastProfile
	}
	if _, ok := cfg.Profiles[name]; !ok {
		return "", fmt.Errorf("profile %q not found", name)
	}
	return name, nil
}

// runAction carries out what the user chose in the TUI.
func runAction(cfg *config.Config, action tui.Action, session *tui.Session) error {
	profile := cfg.Profiles[action.ProfileName]
	if action.Type == tui.ActionToggleVPN {
		return toggleVPN(profile)
	}
	if action.Server == nil {
		return errors.New("no server selected")
	}
	switch action.Type {
	case tui.ActionConnect:
		err := connect(cfg, action.ProfileName, *action.Server)
		session.LastUsed = config.LoadUsage()
		return err
	case tui.ActionSCP:
		return ssh.Copy(*action.Server, profile.VPN, action.RemotePath, action.LocalPath, action.Direction == tui.SCPUpload)
	}
	return fmt.Errorf("unknown action %q", action.Type)
}

// pauseOnError keeps a failure on screen until the user has read it, because
// the TUI redraws over it.
func pauseOnError(err error) {
	if err == nil {
		return
	}
	fmt.Fprintf(os.Stderr, "Error: %v\n", err)
	fmt.Fprintf(os.Stderr, "Press Enter to continue...")
	bufio.NewReader(os.Stdin).ReadString('\n')
}

// exitError ends ssht with a chosen exit status. The text may be empty when
// everything was already printed.
type exitError struct {
	code int
	text string
}

func (e exitError) Error() string { return e.text }

// ExitCode is the status ssht ends with after err.
func ExitCode(err error) int {
	var exit exitError
	if errors.As(err, &exit) {
		return exit.code
	}
	return 1
}

// Execute runs the root cobra command.
func Execute() error {
	return rootCmd.Execute()
}

func init() {
	rootCmd.PersistentPreRun = autoPull
	rootCmd.PersistentPostRun = autoPush
	rootCmd.PersistentFlags().StringVarP(&profileFlag, "profile", "p", "", "profile to use")
	rootCmd.AddCommand(profileCmd)
	rootCmd.AddCommand(serverCmd)
	rootCmd.AddCommand(keyCmd)
	rootCmd.AddCommand(connectCmd)
	rootCmd.AddCommand(agentCmd)
}

func toggleVPN(profile config.Profile) error {
	if profile.VPN == nil {
		return errors.New("vpn is not configured for this profile")
	}
	iface := vpn.InterfaceName(profile.VPN.ConfPath)
	if vpn.IsActive(iface) {
		fmt.Fprintf(os.Stderr, "Stopping VPN (%s)...\n", iface)
		return vpn.Down(profile.VPN.ConfPath)
	}
	fmt.Fprintf(os.Stderr, "Starting SYSTEM VPN (global)...\n")
	fmt.Fprintf(os.Stderr, "Tip: To use an isolated VPN just for this SSH session (no sudo/global impact), just press Enter in the TUI.\n")
	return vpn.Up(profile.VPN.ConfPath)
}

func sortedProfileNames(cfg *config.Config) []string {
	names := make([]string, 0, len(cfg.Profiles))
	for name := range cfg.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
