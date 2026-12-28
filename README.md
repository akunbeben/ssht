# ssht

[![Go Report Card](https://goreportcard.com/badge/github.com/akunbeben/ssht)](https://goreportcard.com/report/github.com/akunbeben/ssht)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

![ssht](assets/banner.jpeg)

ssht remembers your SSH servers, so you don't have to. Type part of a name, press Enter, and you are in. Your AI agents can use the same servers, but only the ones you open to them.

- **Fast**: `ssht api-prod` connects straight away. `ssht` alone opens a searchable list.
- **VPN for one connection**: Reach a server through WireGuard, ShadowSocks, or Trojan. The rest of your system stays on its normal network, and you don't need sudo.
- **Ready for AI agents**: Agents run commands and copy files without prompts. You choose the servers, and everything they run is logged.
- **Synced**: Keep your servers the same on every device with a private Git repository.

## Install

macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/akunbeben/ssht/main/install.sh | sh
```

The script checks the download against the release checksums. Set `SSHT_INSTALL_DIR` to choose where it goes.

With Go:

```bash
go install github.com/akunbeben/ssht@latest
```

Windows: download the `.exe` from the [latest release](https://github.com/akunbeben/ssht/releases/latest), rename it to `ssht.exe`, and add its folder to your PATH. ssht uses the OpenSSH that comes with Windows.

## Quick start

1. Run `ssht`.
2. Press `H` to import servers from your shell history, or `a` to add one.
3. Press `/`, type part of a name, and press Enter to connect.

When the SSH session ends, you are back in the list. Next time you can skip the list:

```bash
ssht api-prod
```

Part of the name is enough when it matches only one server. For tab completion, see `ssht completion --help`.

## Set up your AI agent

Copy this prompt and paste it into your agent, such as Claude Code, Codex, or Cursor:

```text
Set up ssht so you can work on my SSH servers.

1. Run `ssht agent guide`. If it fails, stop and tell me to install or update ssht from https://github.com/akunbeben/ssht
2. Save the output, unchanged, as a global skill named "ssht":
   - Claude Code: ~/.claude/skills/ssht/SKILL.md
   - Other agents: the SKILL.md path in your own global skills folder
   If you have no skills folder, add this line to your global instructions file and keep the rest of that file as it is:
   "To work on my SSH servers, run `ssht agent guide` first and follow it."
3. Run `ssht agent list` and tell me which servers are open to you.
4. Do not open servers yourself. Show me the `ssht agent allow` command to run for one.
```

Or save the skill yourself. For Claude Code:

```bash
mkdir -p ~/.claude/skills/ssht
ssht agent guide > ~/.claude/skills/ssht/SKILL.md
```

Repeat this after you update ssht, so the agent has the current guide.

### Choose what agents can reach

Every server is closed to agents until you open it. Press `A` on a server in the list, or use your terminal:

```bash
ssht agent allow api-staging            # for 8 hours
ssht agent allow api-staging --for 1h
ssht agent allow api-staging --always   # until you close it
ssht agent deny api-staging             # close it now
```

Then just ask your agent, for example: "Check the disk space on api-staging."

### See what they did

```bash
ssht agent log
```

The log keeps the commands and the scripts agents send, so they should not contain secrets. Access and logs stay on this device and are never synced.

> [!IMPORTANT]
> Access guards against mistakes. It does not stop a program that runs as you and can read your SSH keys. An agent can run any command on an open server that its SSH user can.

### Commands for agents and scripts

```bash
ssht agent list
ssht agent exec api-staging -- df -h
ssht agent exec api-staging --stdin -- bash -s < check.sh
ssht agent copy api-staging:/var/log/app.log ./app.log
```

Output and exit statuses come straight from the server. `ssht agent exec --help` explains the few that ssht adds.

## Keys

Press `?` in the list to see every key. These are the ones you will use most:

| Key | Action |
|---|---|
| `/` | Search by name, address, tag, or note |
| `Enter` | Connect |
| `a` `e` `c` `d` | Add, edit, duplicate, or delete a server |
| `i` | Show details |
| `y` | Copy the ssh command |
| `S` | Copy files to or from the server |
| `I` | Install your SSH key on the server |
| `A` | Open or close the server to AI agents |
| `p` | Switch profile |
| `m` | Move the server to another profile |
| `v` | Set the VPN of the profile |
| `*` | Hide names and addresses while you share your screen |
| `Ctrl+K` | Find any action |

Profiles keep groups of servers apart, such as `work` and `personal`. Start in one with `ssht -p work`.

## Connect through a VPN

Press `v` to set a VPN for the whole profile, or edit a server to give it its own. A server's own VPN wins.

| Type | Value |
|---|---|
| WireGuard | Path to a config file, such as `~/vpn/wg0.conf` |
| ShadowSocks | `ss://method:password@host:port` |
| Trojan | `trojan://password@host:port?sni=server_name` |

Only SSH connections and file copies started by ssht go through it. Sessions that use the same WireGuard config share one tunnel.

## Sync between devices

Create an **empty, private** Git repository, then connect it on your first device:

```bash
ssht sync setup git@github.com:you/ssht-config.git
ssht sync push
```

On every other device:

```bash
ssht sync setup git@github.com:you/ssht-config.git
ssht sync pull --force   # replaces the servers saved on this device
```

From then on, ssht syncs in the background when you open and close the list. If the list says `sync failed`, run `ssht sync pull` to see why.

Your private keys and WireGuard files are not synced, only the paths to them. ShadowSocks and Trojan URLs are synced with their passwords.

## Good to know

- Settings are in `~/.ssht/`, with one JSON file per profile in `~/.ssht/profiles/`.
- When a server's host key has changed, connecting from the list or with `ssht <server>` removes the old key and tries again. If you did not expect the change, check the new key before you accept it. Agent commands stop instead and tell you.
- ssht runs your system's own `ssh`, so your `~/.ssh/config` still applies.

## Development

You need the Go version in [go.mod](go.mod).

```bash
make build   # build ./ssht
make run     # build and start it
make test    # run the tests
```

## License

[MIT](LICENSE)
