package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/akunbeben/ssht/internal/config"
	"github.com/akunbeben/ssht/internal/ssh"
	"github.com/akunbeben/ssht/internal/tui"
	"github.com/akunbeben/ssht/internal/vpn"
)

var profileFlag string

var rootCmd = &cobra.Command{
	Use:   "ssht",
	Short: "Fast SSH launcher and server manager",
	// main prints the error once. Usage text would bury it, and it must stay
	// out of ssh output when vpn-dial fails.
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		profileName, err := resolveProfile(cfg, profileFlag)
		if err != nil {
			return err
		}
		offerHistoryImport(cmd, cfg, profileName)

		selectID := ""
		for {
			action, err := tui.Run(cfg, profileName, selectID)
			if err != nil {
				return err
			}
			// The profile may have been switched in the TUI.
			profileName = action.ProfileName
			if action.Server != nil {
				selectID = action.Server.ID
			}
			if action.Type == tui.ActionNone {
				return nil
			}
			pauseOnError(runAction(cfg, action))
		}
	},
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

// offerHistoryImport asks to import SSH targets found in shell history that
// the profile does not have yet.
func offerHistoryImport(cmd *cobra.Command, cfg *config.Config, profileName string) {
	profile := cfg.Profiles[profileName]
	candidates := newCandidates(profile, readHistoryEntries())
	if len(candidates) == 0 {
		return
	}
	out := cmd.ErrOrStderr()
	fmt.Fprintf(out, "Found %d new server(s) in shell history.\n", len(candidates))

	switch {
	case importHistoryPrompt(fmt.Sprintf("Import them to profile %q? [y/N] ", profileName)):
		merged, summary := mergeImportedServers(profile, candidates, uuid.NewString)
		cfg.Profiles[profileName] = merged
		if err := config.Save(cfg); err != nil {
			cfg.Profiles[profileName] = profile
			fmt.Fprintf(out, "Couldn't save the import: %v\n", err)
			return
		}
		fmt.Fprintf(out, "✓ imported %d server(s)\n", summary.Added)
	case importHistoryPrompt("Skip these permanently? [y/N] "):
		cfg.Profiles[profileName] = addImportExceptions(profile, candidates)
		if err := config.Save(cfg); err != nil {
			cfg.Profiles[profileName] = profile
			fmt.Fprintf(out, "Couldn't save the skip list: %v\n", err)
			return
		}
		fmt.Fprintln(out, "✓ servers added to skip list")
	}
}

// runAction carries out what the user chose in the TUI.
func runAction(cfg *config.Config, action tui.Action) error {
	profile := cfg.Profiles[action.ProfileName]
	if action.Type == tui.ActionToggleVPN {
		return toggleVPN(profile)
	}
	if action.Server == nil {
		return errors.New("no server selected")
	}
	switch action.Type {
	case tui.ActionConnect:
		return ssh.Connect(*action.Server, profile.VPN, cfg.PrivacyMode)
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

func importHistoryPrompt(label string) bool {
	fmt.Fprintf(os.Stderr, "%s", label)
	reader := bufio.NewReader(os.Stdin)
	ans, _ := reader.ReadString('\n')
	ans = strings.ToLower(strings.TrimSpace(ans))
	return ans == "y" || ans == "yes"
}
