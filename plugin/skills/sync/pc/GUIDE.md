> Part of the **lw:sync** skill (`../SKILL.md` decides when this guide applies). Route: sync between PCs.

# Sync between PCs

## Rules you must not break

1. **Never `lw sync --take-remote`** without the user's yes in this conversation, after you explained that this PC's
   own commits move to a branch `lw-diverged-<time>` and disappear from the files they see.
2. **One PC runs the daily ledger collect.** Install the watcher with `--collect` only where the user says
   bookkeeping is collected (today that is the Linux PC); every other PC gets the watcher without it.
3. **Never edit, move or delete files under the vault** with the shell, and never touch `.llmwiki/` or `.git/` by hand.

## Step 0: find lw and the vault

```bash
for c in "$(command -v lw)" "$HOME/go/bin/lw" "$HOME/.local/bin/lw" /usr/local/bin/lw; do
  [ -x "$c" ] && echo "$(readlink -f "$c"): $("$c" version)"; done; true
```

Use the newest one as `LW`. Vault path (`VAULT`): the user names it, or `LW config 2>&1 | grep '^vault.path'`. Every
command below takes `--vault "$VAULT"`; it is left out here to keep lines short.

## Check, then act

Read-only first:

```bash
LW sync status
```

```text
remote   home-remote:lw-vault
ahead    0          # commits on this PC that the remote lacks
behind   0          # commits on the remote that this PC lacks
format   5 (this lw: 5)
last     2026-12-15T03:49:07Z
watch    running (pid 2650)
```

| You see | Do this |
|---|---|
| `ahead`/`behind` not 0 and `watch running` | wait a minute and check again; the watcher syncs by itself |
| no `watch running` line | the watcher is not installed or has stopped: run `LW sync` once (pull then push), then install it (below) |
| `format N (this lw: M)` with N bigger than M | another PC runs a newer lw; upgrade lw on this PC before it can sync (and upgrade the hub with every PC) |
| `lw: sync: no [sync] remotes in config` | this vault is not synced; `lw sync init <host:path>` sets it up (ask first) |
| `lw sync` refuses with a conflict / diverged | both sides changed the same thing; use the lw-sync-diverge skill, or rule 1 |
| `held` because many files are deleted | the watcher stops when more than 20 files and a quarter of the vault are deleted; ask the user whether that was on purpose, then plain `LW sync` confirms it |

**Install the watcher** on a PC (it syncs whenever files change or the remote moves):

```bash
LW sync install --print            # add --collect only on the bookkeeping PC (rule 2)
```

On Linux it prints a systemd user unit for `~/.config/systemd/user/lw-sync.service` and then the commands
`systemctl --user daemon-reload` and `systemctl --user enable --now lw-sync.service`. On macOS it prints a plist for
`~/Library/LaunchAgents/pro.awepo.lw-sync.plist` and `launchctl load -w …`. Before you write the file:

- check the `ExecStart`/`ProgramArguments` path is the same `lw` as `LW` and the vault path is right;
- check the `PATH` line: the unit copies the PATH of the shell you ran it from. If it holds sandbox or temporary
  folders (anything under `/tmp`, `.claude/`, a VPN or tool wrapper), replace it with the user's normal PATH;
- show the user the file and the commands, and run them only when they agree.

After it starts, `LW sync status` must show `watch running (pid N)`. On Linux,
`journalctl --user -u lw-sync -n 20` shows its log. Since v2.69.0 the watcher sends a desktop notification when
sync stops and again when it recovers (`--no-notify` turns that off).

**A new PC:** `LW sync clone <remote> <dir>` copies the vault (the remote is in `LW sync status` on a synced PC,
for example `home-remote:lw-vault`). Then install the watcher.
