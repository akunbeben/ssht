# ssht

[![Go Report Card](https://goreportcard.com/badge/github.com/akunbeben/ssht)](https://goreportcard.com/report/github.com/akunbeben/ssht)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

![ssht Banner](assets/banner.jpeg)

ssht is a fast SSH launcher. Save your servers once, then find one with fuzzy search and press Enter to connect. You never need to remember hosts, users, ports, or keys again.

Need a VPN to reach a server? ssht can tunnel just that SSH connection through WireGuard, ShadowSocks, or Trojan, without touching your system network.

## Key Features

### Quick Connect
- **Fuzzy search**: Find servers by name, host, user, tag, or note. Name matches come first. Press Enter to connect to the top match.
- **Direct connect**: `ssht api-prod` connects straight away when the name matches one server. Tab completion lists your servers.
- **Persistent TUI**: Returns to the server list after an SSH session exits.
- **Auto-import**: Scans your shell history (zsh, bash, fish) for servers you already use. Press `H` in the list to import them.
- **Host-key auto-repair**: Detects `REMOTE HOST IDENTIFICATION HAS CHANGED`, removes the stale host key, and retries once.

### Organize Servers
- **Profiles**: Group servers into contexts like `production`, `development`, or `personal`.
- **Move/migrate**: Move servers between profiles from the TUI.
- **Sorting**: Sort by date added, name, address, or last used.

### Multi-Device Sync (Git-based)
- **Git backend**: Sync your profiles across devices using any Git remote (GitHub, GitLab, etc.).
- **Modular config**: Each profile is stored in its own file to minimize merge conflicts.
- **Auto-sync**: Pulls in the background after the list opens and pushes in the background when you quit, so sync never slows you down.
- **Private by design**: Use a private repository to keep your host data safe.

### Isolated VPN per Connection (optional)
Only the SSH connections started by ssht go through the VPN. The rest of your system stays on its normal network.
- **WireGuard without sudo**: Runs in userspace using gVisor netstack. No system tunnel interface or global route changes.
- **Shared WireGuard hub**: Multiple `ssht` instances using the same WireGuard config share one local tunnel, so concurrent tmux panes keep working.
- **Other protocols**: ShadowSocks and Trojan are supported as per-connection proxy dialers.
- **Per-server override**: Set a VPN for one server to override the profile-level VPN.

### More Tools
- **SCP transfers**: Press `S` to copy files or directories to and from the selected server, through its VPN when one is set.
- **Key manager**: Generate, list, and copy public keys with `K`.
- **Privacy masking**: Press `*` to hide hostnames, usernames, and VPN configs while streaming or recording. The setting is saved.

## Installation

### Shell One-liner (macOS/Linux)
```bash
curl -fsSL https://raw.githubusercontent.com/akunbeben/ssht/main/install.sh | sh
```
The script verifies the download against the release checksums. Set `SSHT_INSTALL_DIR` to choose the install directory.

### Go Installer
```bash
go install github.com/akunbeben/ssht@latest
```

### Quick Build
```bash
make build
make install # Adds ssht to /usr/local/bin
```

### Download Binaries
Download the raw binary for your platform from the [Latest Releases](https://github.com/akunbeben/ssht/releases) page.
- macOS/Linux: chmod +x ssht && mv ssht /usr/local/bin/
- Windows: Add ssht.exe to your PATH.

## TUI Keybindings

| Key | Action |
|---|---|
| j/k, arrows | Navigate list |
| / | Fuzzy search (Enter connects to the top match) |
| Enter | Connect to server |
| Ctrl+K or : | Action palette |
| i | Server details (the lines under the list show the main ones) |
| S | SCP transfer to/from server |
| * | Toggle privacy masking |
| o / O | Change sort (date added, name, address, last used) / Reverse sort |
| p | Switch Profile |
| a / c / e / d | Add / Copy / Edit / Delete server |
| m | Move server between profiles |
| v | Configure profile VPN |
| V | Toggle system-wide VPN |
| y | Copy the ssh command |
| H | Import servers found in shell history |
| K | Pubkey Manager |
| I | Install SSH key on server (enter the password once) |
| ? | Help Overlay |
| q | Quit |

Rename or delete the current profile from the action palette.

ssht uses your terminal's own text cursor and does not capture the mouse, so the cursor shape, the pointer, and text selection stay as you set them up. The wheel moves through the list in terminals that send arrow keys for it.

## Configuration & Sync

Settings are stored in `~/.ssht/`. Global settings live in `config.json`; each profile is stored separately in `profiles/{name}.json` to reduce Git merge conflicts.

### Multi-Device Synchronization
1. **Setup**: Create a private Git repository and link it:
   ```bash
   ssht sync setup git@github.com:username/my-ssht-config.git
   ```
2. **Push/Pull**: 
   ```bash
   ssht sync push  # Manual push
   ssht sync pull  # Manual pull
   ```
   Note: ssht pulls and pushes automatically in the background when sync is enabled. A failed sync shows as `● sync failed` in the list header.

### VPN Configurations
ssht supports profile-level VPN config and per-server overrides. Press `v` in the TUI to configure the profile VPN, or set a server-specific VPN while adding/editing a server.

#### Supported VPN config values
- **WireGuard**: path to a `.conf` file, for example `~/vpn/wg0.conf`. Concurrent sessions using the same config share one local userspace hub.
- **ShadowSocks**: `ss://method:password@host:port`
- **Trojan**: `trojan://password@host:port?sni=server_name&allowInsecure=1`

#### How isolated WireGuard works
When you connect to a server with a WireGuard VPN configured, ssht launches `ssh` with a hidden `ProxyCommand`. That proxy talks to a local hidden `ssht vpn-hub` process for the WireGuard config. The hub owns one userspace WireGuard device and opens TCP streams through it for each SSH session. System traffic is unaffected.

### SCP Transfers
Select a server and press `S`. Choose `Download` or `Upload`, then enter the remote and local paths. SCP uses the selected server's key, port, and isolated profile/server VPN automatically; the system-wide VPN does not need to be enabled.

### Other Commands
```bash
# Check version and build info
ssht version

# Use a specific profile
ssht -p work

# Connect without opening the list
ssht api-prod
ssht connect api-prod

# Enable tab completion (zsh shown; bash and fish work the same way)
ssht completion zsh > "${fpath[1]}/_ssht"

# Import manual history file
ssht server import-history --file ~/.zsh_history
```

## Development

```bash
make build   # Build with symbols stripped for small binary size
make run     # Build and launch immediately
make test    # Run the tests
make fmt     # Format source code
```

## Platform Support
- macOS: Native (Apple Silicon & Intel)
- Linux: Native
- Windows: Full support (uses Windows OpenSSH)

## License
This project is licensed under the [MIT License](LICENSE).

---
Built using Bubbletea, gVisor, and WireGuard.
