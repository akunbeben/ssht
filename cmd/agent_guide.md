---
name: ssht
description: Run commands and copy files on the user's SSH servers with the ssht CLI. Use when a task needs a remote server, SSH, scp, server logs, or a deploy check on a server the user saved in ssht.
---

# Servers through ssht

ssht knows the user's servers with their login, key, and VPN. Use its `agent` commands in place of raw `ssh`, `scp`, `sftp`, or `rsync`.

```sh
ssht agent list                                    # every server, and whether you may use it
ssht agent list prod api                           # only servers that match every word
ssht agent exec api-prod -- df -h                  # one program, arguments arrive unchanged
ssht agent exec api-prod -- 'cd /srv && ls | wc -l'  # one quoted argument is shell text
ssht agent exec api-prod --stdin -- bash -s < fix.sh  # a script, without quoting trouble
ssht agent copy api-prod:/var/log/app.log ./app.log   # download, also for directories
ssht agent copy ./app.conf api-prod:/tmp/app.conf     # upload, replaces an existing file
```

## Access

- The user opens each server to agents. The ACCESS column shows `off` for a closed one.
- When a server is closed, stop and ask the user to run `ssht agent allow <server>`. Do not run it yourself, and do not reach the server another way.
- The user can see every command and piped script in `ssht agent log`. Keep secrets out of them.

## How it behaves

- Use the exact server name. Add `-p <profile>` when a name is in more than one profile.
- Nothing can prompt. There is no terminal, so use flags such as `-y`, `--no-pager`, or `sudo -n`.
- Each call starts a new shell in the home directory. The connection stays open for 5 minutes, so more calls are fast.
- The login shell of the server's user runs shell text, and it may not be bash. Send anything longer than a line as a script with `--stdin -- bash -s`.
- Limit a command that may never end on the server itself: `-- timeout 30 tail -f app.log`. The `--timeout 30s` option only stops waiting, and the remote process stays alive.

## Exit status

stdout, stderr, and the exit status are the remote command's own. When ssht itself fails, stderr ends with a line that starts with `Error:` and the status is:

| Status | Meaning | Next step |
| --- | --- | --- |
| 125 | Nothing ran on the server: closed, unknown name, or no connection | Do what the message says |
| 124 | The timeout passed. The command may still be running | Check the server before you retry |
| 255 | The connection broke. The command may have finished | Check the server before you retry |
