---
name: archive
description: >-
  Move notes the user will not finish into notes/archived/ in their lw (llmwiki) vault, together with the images only
  those notes embed. Use when the user says "archive this note", "archive my X notes", "archive the notes tagged #X",
  "move X to archived", "I won't finish these notes", "I passed the exam, put its notes away", or "what is in my
  archive". Archived notes still sync and can be searched, but are no longer ingested, listed as pending or made into
  flashcards. Not for finished notes (lw:ingest) and not for day notes (lw:bookkeeping). Works in any agent with a
  shell (Claude Code, Codex, Antigravity).
---

# lw:archive: put away notes that will not be finished

`notes/archived/` holds notes the user started and does not intend to finish, for example for an exam already passed.
The script beside this file does the moving; you choose the notes with the user and report.

## Rules you must not break

1. **Archive only what the user named**, by note name or by tag. Never pick notes because they look old, short or
   abandoned. If the request is vague ("archive the old ones"), list candidates with `LW note list --pending` and ask.
2. **Move only with the script**, never `mv`, `cp` or `rm`. It never overwrites and never changes a file's text.
3. **Always run the plan first**, without `--apply`. The sync watcher sends a move to every device within seconds.
4. **Delete nothing**, including images no note uses.

## Step 0: find lw and the vault

```bash
for c in "$(command -v lw)" "$HOME/go/bin/lw" "$HOME/.local/bin/lw" /usr/local/bin/lw; do
  [ -x "$c" ] && echo "$(readlink -f "$c"): $("$c" version)"; done; true
```

Use the newest one as `LW`. Vault path (`VAULT`): the user names it, or `LW config 2>&1 | grep '^vault.path'`.
`SKILL_DIR` is the folder holding this file.

## Step 1: plan

By name (quote each one; names contain spaces and commas), or by tag:

```bash
python3 -I SKILL_DIR/scripts/archive_notes.py "$VAULT" "WPA 2 cracking" "port 161,162"
python3 -I SKILL_DIR/scripts/archive_notes.py "$VAULT" --tag security-plus
```

A tag matches exactly (`#security-plus` does not match `#security-plus-2`), in notes directly in `notes/` or at the
vault root.

| Line | Meaning | Do |
|---|---|---|
| `MOVE` | this file will move | nothing |
| `KEEP` | this image stays because another note needs it, or it is not clearly this note's own | mention it in the report |
| `WARN` | the note is tagged `#finished`, an image is missing, or a link or embed that uses a file path would break | show the user the line and ask before Step 2 |
| `BLOCK` | not archived: no such note, a name already taken in `notes/archived/`, or a file that is not a plain note (CCTV, day notes, wiki, raw) | report it; do not work around it |

## Step 2: move

No `WARN`: go ahead, the request was the go-ahead. Run the same command with `--apply`. A blocked note does not stop
the others. To leave out a note the user decided against, pass the remaining notes by name instead of `--tag`.

Exit 2 means a move failed part-way: stop and report the `MOVED` and `FAILED` lines.

## Step 3: check and report

```bash
LW note list --vault "$VAULT" --pending    # the archived notes are gone from this list
LW sync status                             # ahead 0, behind 0 once the watcher has pushed
```

Tell the user which notes and images moved, what stayed and why. Say "synced" only if `ahead` is 0. If a note's only
content is a link (a chat URL, for example), say so: the archive keeps the link, not what is behind it.

## Other requests

- **"What is in my archive":** `ls "$VAULT/notes/archived"`. `lw note list` does not show this folder.
- **Finish an archived note after all:** the user drags it back to `notes/` in Obsidian, or names it to **lw:ingest**,
  which moves it back with its images before ingesting.

| The user wants | Skill |
|---|---|
| turn a finished note into wiki pages | lw:ingest |
| find something, archived notes included | lw:find |
| tidy notes scattered at the vault root | lw:sync |
