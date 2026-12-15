---
name: lw-review
description: >-
  Review, commit, throw away or undo changes in the user's lw (llmwiki) vault, and show what changed when. Use when
  the user says "what is staged", "what's open", "show me the diff", "review the changeset", "commit it", "commit
  with message X", "throw this changeset away", "discard it", "reject it", "undo the last ingest", "revert commit
  000037", "what changed this week", "what did the agent do", "history of page X", "show the session/transcript of
  that ingest", or "why did the agent write this". Covers lw status, lw diff, lw commit, lw doctor
  --discard-changeset, lw log, lw revert, lw session and lw trace. It does not stage new pages (that is
  lw-ingest-router) and does not search content (lw-search). Works in any agent with a shell (Claude Code, Codex,
  Antigravity).
---

# lw-review: look at, commit, discard and undo vault changes

Every change to an lw vault goes through a **changeset**: a set of proposed edits (each one is an **op**) that sits
under `.llmwiki/changesets/open/` until someone commits it or throws it away. At most **one** changeset is open at a
time. A commit gets a six-digit id (`000038`) and is recorded in the journal; `lw log` reads that journal.

This skill helps the user decide what happens to the open changeset, and lets them look back at, or undo, what
already landed.

## Rules you must not break

1. **Show before you commit.** Before `lw commit`, run `lw diff --stat` and tell the user what will land (files,
   lines added and removed, how many ops). Commit only when the user, in this conversation, said to commit **after**
   seeing that summary or after reviewing in `lw tui`. "Ingest X" is not a request to commit.
2. **Never `lw commit --force`** unless the user asks for `--force` by name. It skips the lint gate.
3. **Throwing a changeset away and undoing a commit happen only when the user asks for that action.**
   `lw doctor --discard-changeset` and `lw revert` change state; never run them "to clean up".
4. **Never edit, move or delete files under the vault** with the shell (`sed -i`, `>`, `mv`, `rm`). The only writers
   are lw commands.
5. **Do not read `.llmwiki/` internals** (journal, objects, changesets). Use `lw log`, `lw status`, `lw diff`,
   `lw session` and `lw trace`, which read them safely.
6. **Hand-written notes are a different route.** The notes route of `lw-ingest-router` commits by itself; do not
   apply rule 1 to it, and do not extend its auto-commit to anything else.

## Step 0: find lw and the vault

```bash
for c in "$(command -v lw)" "$HOME/go/bin/lw" "$HOME/.local/bin/lw" /usr/local/bin/lw; do
  [ -x "$c" ] && echo "$(readlink -f "$c"): $("$c" version)"; done; true
```

Use the newest one as `LW`. Vault path (`VAULT`): the user names it, or `LW config 2>&1 | grep '^vault.path'`. Every
command below takes `--vault "$VAULT"`; it is left out here to keep lines short.

## Job 1: "what is open?" and "show me the diff"

```bash
LW status            # one line per vault, then the open changeset (or "no open changeset")
LW diff --stat       # one line per file: wiki/concepts/syn-flood.md | +1 -1
LW diff              # the full unified diff of everything the changeset would change
LW diff --op op3     # only the file(s) one op touches (op ids come from lw status / the ingest output)
LW diff --render     # each changed page as it will read after commit
```

Real `lw status` output with a changeset open:

```text
open changeset cs-0a99837121b751b9: revert of 000002 (skipped: index.md) (3 op(s), 0 stale; schema=pass lint=pass orphans=3 broken_links=0)
```

How to read the end of that line, and what to tell the user:

| Field | Meaning | Say this if it is not clean |
|---|---|---|
| `N stale` | ops written against a page that changed since | "N edits were made against an older page; review them in `lw tui`" |
| `schema=fail` | a page breaks SCHEMA.md (bad tag, missing field) | commit is refused until it is fixed |
| `lint=fail` | the changeset makes lint worse than the last commit | commit is refused; fix, or the user decides on `--force` |
| `orphans=N` | N pages would have no inbound link | normal after a revert that deletes pages; otherwise worth a link |
| `broken_links=N` | N `[[links]]` would point at nothing | name them from `lw diff` |

**Summarise for the user** in a few lines: the changeset's intent (the text after its id), how many pages are new,
changed and deleted (from `lw diff --stat`), and anything not clean from the table. Do not paste a long diff unless
they ask; offer `lw tui` (Review screen: `y`/`n` per hunk, `C` commits) for a hunk-by-hunk review.

## Job 2: commit

After rule 1 is met:

```bash
LW commit -m "<what this changeset does, in the user's words>"
```

It prints `committed 000039`. A warning such as `0 pages proposed — committing raw source(s) only` is worth
repeating: only the source landed, no wiki pages. If the commit is refused, show the refusal text as it is: it says
what failed (lint regression, schema) and how to fix it.

The user may want to keep only some ops. lw has no CLI command that drops a single op: send them to `lw tui` →
Review, where `n` drops a hunk. Do not try to remove ops by editing files.

## Job 3: throw the open changeset away

Only when the user asks ("discard", "reject", "throw it away", "start over"):

```bash
LW doctor --discard-changeset
```

Its first lines are `discarded open changeset cs-… (.llmwiki/changesets/open -> .llmwiki/changesets/rejected)`.
Nothing is deleted: the changeset moves to `rejected/` and `lw log --rejected` lists it. The rest of the output is
the normal `lw doctor` report; a `✗ config` or `✗ hub` line there is about something else, and the command exits 1
when any check fails, even though the discard worked. Read the first line, not the exit code.

## Job 4: what changed, and when

```bash
LW log --limit 20                          # the latest 20 events
LW log --since 2026-12-08                  # everything since a date (or an RFC3339 time)
LW log --page wiki/concepts/syn-flood.md   # every event that touched one page
LW log --rejected                          # only changesets that were thrown away
LW log --agent                             # only events written by an agent
```

Each line is one event:

```text
2026-12-15T04:48:28Z commit_end changeset=cs-662fca1ef7c09782 commit=000001 actor=agent message="ingest tcp handshake" data={"lint_errors":0,"lint_warns":0}
```

The events that matter to a person: `changeset_opened` (work started, with its intent), `op_proposed` (one edit;
`paths=` names the files), `commit_begin` / `commit_end` (it landed; `commit=` is the id you need for a revert;
`commit_begin` also lists the files), and
`changeset_rejected` (thrown away). `actor=` says who did it: `agent` with a `model` (for example
`claude-code:claude-opus-5-5`) or `human`. Turn the lines into a short dated list for the user; do not paste the raw
log. For "what did the wiki learn this week" in prose, hand off to `lw-digest`.

## Job 5: undo a commit

1. Find the commit id with `LW log --page <path>` or `LW log --since <date>` (the `commit=` field of the `commit_begin` line; with `--page`, only that line names the commit).
   Tell the user which commit you found (date, message, files) and confirm it is the one they mean.
2. A changeset must not be open: check `LW status`. If one is open, ask the user whether to commit or discard it
   first (Jobs 2 and 3). Do not choose for them.
3. Open the reverse changeset:

   ```bash
   LW revert 000037
   ```

   It prints `opened cs-…: revert of 000037`. A `skipped: index.md` line is normal: lw rebuilds `index.md` itself.
   A revert **opens a changeset; it does not change the vault yet.** What it proposes:
   - an edit the commit made is reversed;
   - a page the commit **created is retracted, not deleted**: the file stays, its body becomes
     `> **Retracted.** revert of commit 000037`, and its front matter gets `retracted: <date>` (its `sources:` line is
     removed). Links to it keep working. Tell the user this before they commit, because "undo" sounds like "delete".
4. Go to Job 1: show `LW diff --stat` and the `orphans=` count (a revert that deletes pages often orphans others),
   and commit only under rule 1. If the user changes their mind, Job 3 throws the revert away.

`lw revert` refuses a commit that moved a raw source (`lw raw mv`); say so and stop.

## Job 6: "what did the agent do in that ingest?"

```bash
LW session list                 # one row per changeset that recorded an agent session
LW session show cs-662fca       # the transcript of one session (a unique prefix of its id is enough)
LW session show cs-662fca --plain
LW trace                        # turns of lw's own agent (TUI ask, lw query, lw lint --fix), if any
LW trace show <ref>
```

`lw session list` prints `ID STATE STARTED RECORDS BYTES`. External agents that work through `lw ingest --prepare`
(Claude Code, Codex, Antigravity) leave a session but no trace; `lw trace` saying `no traces yet` is normal for them.
To answer "why did it write this", find the session of the commit that touched the page (`lw log --page`), then look
in `lw session show` for the op on that path and its `rationale`.

## When things go wrong

| You see | Meaning | Do this |
|---|---|---|
| `no open changeset` | nothing staged | say so; nothing to commit or discard |
| `lw: tool: no open changeset — start with lw ingest --prepare <source>` | a `lw tool stage.*` call with nothing open | not this skill's job: see lw-vault-health (fixing pages) or lw-ingest-router |
| commit refused: lint regresses | the changeset adds lint errors | show the lines from `lw lint`; the user fixes them or asks for `--force` |
| `lock held` / a command hangs on the lock | another lw process (TUI, sync watcher) holds the vault | see lw-vault-health, Job 3 |
| revert lists many `orphans` | pages that linked only to deleted pages | report them; the user may still commit |

## Which skill does what

| The user wants | Skill |
|---|---|
| put a source or their notes into the vault | lw-ingest-router |
| find something in the vault | lw-search |
| a cited answer from the wiki | lw-ask |
| what the wiki learned this week, an HTML copy of the wiki | lw-digest |
| vault health, lint warnings, locks, PC sync | lw-vault-health |
| phone sync and the hub | lw-phone-sync |
