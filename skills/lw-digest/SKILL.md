---
name: lw-digest
description: >-
  Tell the user what their lw (llmwiki) vault learned over a period, and make an offline HTML copy of the wiki. Use
  when the user says "what did I learn this week", "weekly digest", "what's new in my wiki", "what changed in my
  wiki since Monday", "summary of this month's pages", "digest as HTML", "export my wiki", "make a website of my
  wiki", "an offline copy I can open on my Mac/phone", or "share my wiki as HTML". Covers lw digest (md or html,
  any date window) and lw export html. Read-only for the vault. For the history of single commits use lw-review;
  for morning revision cards use lw-flashcards. Works in any agent with a shell (Claude Code, Codex, Antigravity).
---

# lw-digest: what the wiki learned, and an HTML copy of it

`lw digest` reads the journal and the committed pages and prints, for a date window: how many commits, new pages,
updated pages and new sources there were, each new page with its title, path, the first lines of its abstract and
its tags, the updated pages, the top tags and the list of commits. No LLM is involved; it reads only what was
committed.

`lw export html` writes a static website of the committed wiki (pages, raw sources, search, backlinks) that opens
from disk with no server.

## Rules you must not break

1. **Never write output inside the vault.** The sync watcher commits and pushes anything new in the vault within
   seconds. Write digests and exports to a folder outside it (default below), or to the folder the user names, and
   check that it is not under `VAULT`.
2. **Never `lw export html --force`** on a folder you did not create in this task. It replaces what is there. If the
   target is not empty, ask, or pick a new folder.
3. **Report from the digest, do not invent.** The page gists come from the pages' own abstracts. Do not add claims,
   and do not describe pages you did not see in the output.
4. **Do not run commands that write to the vault** (`lw commit`, `lw sync`, `lw ingest`, …). This skill only reads.

## Step 0: find lw and the vault

```bash
for c in "$(command -v lw)" "$HOME/go/bin/lw" "$HOME/.local/bin/lw" /usr/local/bin/lw; do
  [ -x "$c" ] && echo "$(readlink -f "$c"): $("$c" version)"; done; true
```

Use the newest one as `LW`. Vault path (`VAULT`): the user names it, or `LW config 2>&1 | grep '^vault.path'`.
Output folder (`OUT`) when the user names none: `$HOME/lw-out` (create it with `mkdir -p`).

## Job 1: "what did I learn this week?"

```bash
LW digest --vault "$VAULT" --since 7d                        # the last 7 days (the default)
LW digest --vault "$VAULT" --since 2026-12-01                # from a date
LW digest --vault "$VAULT" --since 2026-11-01 --until 2026-12-01   # a closed window (--until is exclusive)
```

`--since` takes `Nd` (1 to 3650 days) or a `YYYY-MM-DD` date. Turn a request into a window: "this week" = `7d`,
"this month" = the 1st of this month, "since Monday" = Monday's date. Real output starts like this:

```text
# Wiki digest 2026-12-08 .. 2026-12-15
7 commits - 14 new pages - 14 updated - 6 new sources

## New pages

### Concepts
- **Mixed Precision Training** (`wiki/concepts/mixed-precision-training.md`) - Mixed precision training runs the heavy matrix work … *basics, methods*
```

Then `## Updated pages` (with `x2` when a page changed twice), `## New sources`, `## Top tags` and `## Commits`. The
count line can also say `N reverted` and `N rejected`.

**How to report it.** Do not paste the whole digest unless asked. Give:

1. the count line, as is;
2. the new pages grouped by **topic** (read the titles and tags; for example "Security+: 9 pages, ML training: 2
   pages"), with one short line per page taken from its gist;
3. the updated pages in one line;
4. anything unusual: reverts, rejections, or a week with zero commits.

If the window has no commits, say so plainly and give the date of the last commit (`LW log --limit 1`).

## Job 2: the digest as a file

```bash
mkdir -p "$OUT"
LW digest --vault "$VAULT" --since 7d --format html -o "$OUT/digest-$(date +%F).html"
LW digest --vault "$VAULT" --since 7d -o "$OUT/digest-$(date +%F).md"      # markdown
```

Both print nothing on success: check that the file exists and is not empty (`ls -la`), then give the user its full
path. To open it on another device (Mac, phone), use the `tailscale-preview` skill if it is installed.

## Job 3: an offline HTML copy of the whole wiki

```bash
LW export html --vault "$VAULT" --title "My wiki" "$OUT/site-$(date +%F)"
```

It prints `exported N pages, N raw sources, N assets to <dir>` and then `open <dir>/index.html`. The folder holds
`index.html`, `app.js`, `search.js`, the pages and `raw/`. It is a snapshot of the **committed** wiki: an open
changeset is not in it. Give the user the `index.html` path; for another device, the same `tailscale-preview` skill.

| You see | Meaning | Do this |
|---|---|---|
| `output directory … exists and is not empty (use --force to overwrite)` | the folder already holds files | use a new dated folder; `--force` only under rule 2 |
| `exported 0 pages` | nothing is committed yet | say so; an ingest must be committed first |

## Which skill does what

| The user wants | Skill |
|---|---|
| history of one page or commit, undo | lw-review |
| revision cards from yesterday's changes | lw-flashcards |
| vault size, stale pages, orphans | lw-vault-health (`lw stats`) |
| a cited answer to a question | lw-ask |
