---
name: lw-vault-health
description: >-
  Check and repair the user's lw (llmwiki) vault and keep it synced between PCs. Use when the user says "is my
  vault ok", "check my vault", "lw doctor", "something is broken in lw", "lw says the vault is locked", "search
  can't find a page I know exists", "fix the lint warnings", "clean up my wiki", "what does this lint warning
  mean", "vault stats", "how big is my wiki", "is my vault synced", "sync my vault now", "set up sync on my
  Mac/new PC", "copy my vault to this PC", or "the sync watcher stopped". Covers lw doctor (and --unlock,
  --rebuild-index), lw lint, fixing lint warnings through a reviewed changeset, lw stats, lw sync, lw sync status,
  lw sync watch/install and lw sync clone. Phone sync and the hub are lw-phone-sync; committing or throwing away a
  changeset is lw-review. Works in any agent with a shell (Claude Code, Codex, Antigravity).
---

# lw-vault-health: check, repair and sync an lw vault

## Rules you must not break

1. **Never edit, move or delete files under the vault** with the shell. Page fixes go through
   `lw tool stage.*` into a changeset that the user reviews (Job 4). Never touch `.llmwiki/` or `.git/` by hand.
2. **Never run `lw commit`.** Fixes end as an open changeset; committing belongs to `lw-review` and the user.
3. **`lw doctor --unlock` only when doctor says `stale lock`.** It removes the lock file even if its owner is still
   running, and two writers at once can damage the vault. lw already clears a lock whose process has died.
4. **Never `lw sync --take-remote`** without the user's yes in this conversation, after you explained that this PC's
   own commits move to a branch `lw-diverged-<time>` and disappear from the files they see.
5. **Never `lw config set`** unless the user asked for that exact setting. Never print or copy an API key.
6. **One PC runs the daily ledger collect.** Install the watcher with `--collect` only where the user says
   bookkeeping is collected (today that is the Linux PC); every other PC gets the watcher without it.

## Step 0: find lw and the vault

```bash
for c in "$(command -v lw)" "$HOME/go/bin/lw" "$HOME/.local/bin/lw" /usr/local/bin/lw; do
  [ -x "$c" ] && echo "$(readlink -f "$c"): $("$c" version)"; done; true
```

Use the newest one as `LW`. Vault path (`VAULT`): the user names it, or `LW config 2>&1 | grep '^vault.path'`. Every
command below takes `--vault "$VAULT"`; it is left out here to keep lines short.

## Job 1: "is my vault OK?"

Run the three read-only checks and report them together:

```bash
LW doctor          # engine health: index, journal, lock, git, config, provider
LW lint            # page quality: one line per problem, ends "N errors, N warnings, N info"
LW sync status     # ahead/behind the remote, and whether the sync watcher runs
```

`lw doctor` prints one line per check (`✓` fine, `!` warning, `✗` failed, `-` skipped) and exits 1 when any check
failed. Several failures are normal on the user's PCs; do not alarm them:

| Line | Meaning | What to tell the user |
|---|---|---|
| `✗ hub  port 8779, no [hub] users configured` | this PC is not the phone hub | expected on every PC except the hub host (vostro); ignore |
| `! web  provider tavily, env:TAVILY_API_KEY (missing)` | lw's own web search has no key in this shell | only matters for web ingest inside lw's TUI; ignore otherwise |
| `✗ config  api_key … (missing)` or `- provider skipped` | lw's own agent has no API key here | only matters for the TUI ask, `lw query` and `lw lint --fix`; external agents do not need it |
| `✓ config  api_key literal (set) … prefer env:NAME` | the key is written in config.toml | suggest moving it to an environment variable; do not do it unasked |
| `✓ originals 58 of 63 … (5 without; backfill with lw ingest --attach <file>)` | 5 raw sources lack their original file | fine; backfill only if the user has those files |
| `✗ lock  stale lock: …` | a crashed lw left its lock | Job 2 |
| `✗ index …` or search misses a page that exists | the search index is out of date | Job 2 |
| `✗ journal`, `✗ objects`, `✗ recovery` | engine state is damaged or an apply was cut short | stop; show the user the line and its `fix:` line; do not try repairs yourself |

Report: one line for "healthy / N real problems", then each real problem with its `fix:` text. Use the `lw lint`
summary line as is. For lint details go to Job 3; for sync, Job 5.

## Job 2: the two safe repairs

```bash
LW doctor --rebuild-index    # search results miss pages, or doctor flags the index; safe at any time
LW doctor --unlock           # ONLY when doctor printed "stale lock" (rule 3)
```

If the user says lw "is locked" but doctor shows `✓ lock no lock held` or a lock held by a **live** process, the
holder is running: usually `lw tui` in another terminal or the sync watcher in the middle of a cycle. Find it with
`pgrep -af 'lw '`, tell the user which one, and wait or ask them to close it. Do not unlock.

To throw away an open changeset (`lw doctor --discard-changeset`), use lw-review, Job 3.

## Job 3: lint warnings, explained

```bash
LW lint                         # all checks
LW lint --json                  # the same, as JSON, for counting or grouping
LW lint --checks link-orphan    # one check (comma-separated ids)
```

A line looks like `wiki/concepts/llm-wiki.md:0: warn: no inbound links; … (link-orphan)`. The id at the end says
which check:

| Check id | What is wrong | The usual fix |
|---|---|---|
| `src-provenance` | the page lists a source in `sources:` but never cites it with `^[raw/…]` | add the marker after the sentence that uses it, or drop the source |
| `link-orphan` | no other page links to this one | add a `[[link]]` to it from a related page |
| `link-min-out` | the page links to fewer than 2 other pages | add links to related pages |
| `link-broken` | a `[[link]]` points at no page | fix the name, or remove the link |
| `page-abstract` | no `## Abstract` section | open the page with a 2–4 sentence summary |
| `src-stale` | the page is much older than a source ingested after it | reread the page against that source |
| `fm-required`, `fm-dates`, `fm-taxonomy`, `fm-quality` | front matter is missing a field, has a bad date, or uses a tag not in SCHEMA.md | fix that field |
| `src-integrity` | a raw source's bytes do not match its recorded hash | stop and tell the user; do not "fix" a raw source |

Errors block a commit; warnings and info do not. Group the report by check, most common first, with the page names,
and ask which ones the user wants fixed.

## Job 4: fix pages through a reviewed changeset

**You are the agent, so do not run `lw lint --fix`.** It starts lw's own LLM agent with the provider in lw's config,
a different route from this one; run it only when the user asks for lw's own agent by name. Use the same review
path as an ingest:

1. **Nothing may be open:** `LW status` must say `no open changeset`; otherwise ask the user to commit or discard
   it first (lw-review).
2. **Open a changeset on a source the page cites** (`sources:` in its front matter). This opens the changeset
   without changing the source:

   ```bash
   LW ingest --prepare --agent <you>:<model> --recompile raw/articles/<source>.md \
     --instruction "fix lint only: <the warnings you will fix>"
   ```

   Read the brief it prints. Then read each page with `LW tool wiki.get '{"page":"wiki/concepts/x.md"}'`.
3. **Patch only what the warning names**, one `stage.patch_page` call per fix. `find` must be copied exactly from
   the page and must occur once in that section:

   ```bash
   LW tool stage.patch_page '{"path":"wiki/concepts/x.md","section":"## Abstract","op":"replace_text",
     "find":"exact old text","content":"new text","rationale":"lint link-min-out: link related pages"}'
   ```

   Other ops: `append_section` (add a line to the end of a section), `insert_before` with `"section":"## …"` (a
   new `## Abstract` before the first section), `sync_sources` (fill `sources:` from the cites; `section` and
   `content` both `""`). `LW tool --list` prints every schema. A refused call exits 1 and says what to change. Exit 1 with
   `no change: this patch leaves … exactly as it already reads` means the page already says that: move on.
4. **Close and hand over:** `LW tool stage.close '{}'`. It refuses once while the recompiled source is unread;
   either read it with `raw.get`, or call `stage.close` again to close anyway. Then show `LW diff --stat` and
   `LW lint`, and tell the user how to review (`lw tui` → Review, or lw-review). Do not commit.

**Every sentence you add that states a fact ends with a citation** `^[raw/<path>.md]` to a source you read with
`raw.get` in this changeset (lint does not catch a missing one, the user's trust does). A new Abstract, for example:

```text
## Abstract

A SYN flood sends many SYN packets and never answers the SYN-ACK, so the half-open connections fill the
server's queue ^[raw/articles/tcp-three-way-handshake.md].
```

Do not invent content to silence a warning, and add a link only where the pages really relate. If a fix needs a
fact that no source holds, leave that warning and say why in your report.

## Job 5: sync between PCs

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
| `lw sync` refuses with a conflict / diverged | both sides changed the same thing; use the lw-sync-diverge skill, or rule 4 |
| `held` because many files are deleted | the watcher stops when more than 20 files and a quarter of the vault are deleted; ask the user whether that was on purpose, then plain `LW sync` confirms it |

**Install the watcher** on a PC (it syncs whenever files change or the remote moves):

```bash
LW sync install --print            # add --collect only on the bookkeeping PC (rule 6)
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

## Job 6: "how big is my wiki?"

```bash
LW stats                 # pages by type, raw sources, tags, sourcing, links, freshness
LW stats --stale-days 60 # call pages older than 60 days stale (default 90)
```

Give the user the few numbers that matter: total pages and raw sources, `uncited raws` (sources no page cites),
`orphans`, `broken` links, and the stale pages list. Each one points to a job above: orphans and broken links →
Job 3, uncited raws → recompile them with lw-ingest-router.

## Which skill does what

| The user wants | Skill |
|---|---|
| commit, discard, undo, history | lw-review |
| put a source or notes into the vault | lw-ingest-router |
| phone sync, the hub, approving a phone | lw-phone-sync |
| a diverged sync | lw-sync-diverge |
| what the wiki learned this week | lw-digest |
