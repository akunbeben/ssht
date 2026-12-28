# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Commands

```bash
make build            # Build binary (strips symbols, injects version/commit/date via LDFLAGS)
make run              # Build and run immediately
make test             # Run all tests (go test ./...)
make vet              # go vet
make fmt              # Format source (go fmt)
make tidy             # Tidy go.mod/go.sum
make clean            # Remove binary and temp files
make install          # Install to /usr/local/bin (requires sudo)
make release-snapshot # Dry-run GoReleaser release build
```

Run tests with `go test ./...`, or a single test with `go test ./internal/tui/ -run TestName`.

## Architecture

**ssht** is a Go SSH & VPN manager with a Bubbletea TUI and Cobra CLI.

### Layers

- **`main.go`** — Entry point. Delegates to `cmd.Execute()` and prints the error.
- **`cmd/`** — Cobra commands. `root.go` launches the TUI by default. `ssht <name>` and `connect` skip the TUI when the name matches one server. `autosync.go` holds git sync: the TUI fetches in the background and applies the result inside `Update` (`tui.Sync`), and a detached `sync auto-push` process pushes after it closes; `profile` and `server` commands pull before and push after synchronously. `vpn.go` exposes a hidden `vpn-dial` subcommand used as an SSH `ProxyCommand` for isolated per-session VPN tunneling. `server_import.go` parses zsh/bash/fish history to auto-populate server lists.
- **`internal/config/`** — JSON config stored in `~/.ssht/`. Global state in `config.json`; each profile is a separate file in `profiles/{name}.json` (intentional: reduces Git merge conflicts during sync). `Save` writes atomically and only the files that changed since load, so concurrent ssht processes do not overwrite each other's profiles. `Load` fails on an unparsable profile file instead of skipping it. `usage.go` keeps per-device state (`state.json`, last-used times); `LocalFiles` lists what sync must exclude.
- **`internal/tui/`** — Bubbletea model in `tui.go`. `browse.go` renders the server list; `commands()` drives both shortcuts and the action palette. Dialogs implement the `dialog` interface (`form`, `picker`, `confirmDialog`, `helpDialog`, `detailsDialog`). The screen is one layout at every width: profiles line, search line, server list, a few lines about the selected server, status line, key hints. Dialogs are not centered modals: `dialogBody` draws them under the list in place of those lines, and their key hints go in the footer. The look is deliberately plain: one accent color, no boxes, bars, or badges; the selected row is the only background. Colors live in `theme.go` as light/dark pairs. The app does not capture the mouse and draws no cursor of its own: inputs render through `inputView`, which leaves `caretMark` where the terminal's cursor belongs, and `caretWriter` moves the real cursor there after each frame. Data changes go through `ops.go`. `Session` carries state between runs of the TUI (cursor, last-used times, pending history imports, sync).
- **`internal/vpn/`** — Multi-protocol VPN dialers: WireGuard (via gVisor userspace netstack), ShadowSocks, Trojan, OpenVPN. The WireGuard dialer runs entirely in userspace — no root required, no system-level tunnel interface. `dialer.go` selects protocol based on `VPNConf.Type`.
- **`internal/ssh/`** — Builds `ssh` args and `exec`s the system `ssh` binary. Injects a `ProxyCommand` pointing to `ssht vpn-dial` when a VPN is configured. Server-level VPN overrides profile-level VPN. Also handles host key mismatch auto-repair.
- **`internal/agent/`** — Rules for `ssht agent`, the commands AI agents use. Pure: grants per server (`access.go`), finding targets and quoting (`request.go`), the run log (`log.go`). Files live in `~/.ssht/agent/` through `store.go` and are never synced. `cmd/agent.go` is the shell around it, and `internal/ssh/remote.go` runs commands without a terminal over a shared connection. Agent commands must never prompt, guess a server name, change `known_hosts`, or print a VPN config, which can hold a password. `cmd/agent_guide.md` is what agents read, so update it when their commands change.
- **`internal/key/`** — Scans `~/.ssh/` for public keys, generates ed25519 keys, copies to clipboard.

### VPN Isolation Flow

```
TUI: Connect with VPN
  → ssh.Connect() builds: ssh -o ProxyCommand="ssht vpn-dial ..." host
  → system ssh calls ProxyCommand
  → vpn-dial: vpn.Dial() opens TCP through gVisor netstack (WireGuard/ShadowSocks/Trojan)
  → forwards stdin/stdout over that tunnel
  → ssh traffic travels inside VPN, rest of system is unaffected
```

### Config Schema

`~/.ssht/config.json` — global (last profile, privacy mode, sync settings).
`~/.ssht/profiles/{name}.json` — per profile with `servers[]`, `vpn{}`, and `import_exceptions[]`.

### Key TUI Keybindings

`/` search, `Enter` connect, `i` details, `y` copy ssh command, `H` import history, `a/c/e/d` add/copy/edit/delete, `m` move, `p` profile switch, `v` VPN toggle, `K` pubkey manager, `I` install key on server, `A` agent access, `*` privacy mask, `?` help.

## Release

GoReleaser (`.goreleaser.yaml`) builds for Linux/Darwin/Windows on amd64/arm64. The build injects `version`, `commit`, `date`, and `builder` via `ldflags`.
