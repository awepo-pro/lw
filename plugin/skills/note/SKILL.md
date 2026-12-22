---
name: note
description: >-
  Save a quick thought into the user's lw (llmwiki) vault as a raw note, and list the notes waiting to be ingested.
  Use when the user says "note this down", "note: …", "jot this", "save this thought", "remember this in my
  vault", "lw note …", "put this in my inbox", "what notes are waiting", "which notes haven't I ingested", or "list
  my notes". Covers lw note -m, lw note -F and lw note list (--pending). Saving makes no LLM call and needs no
  review; turning notes into wiki pages is lw:ingest. Works in any agent with a shell (Claude Code, Codex,
  Antigravity).
---

# lw:note: a quick inbox inside the vault

`lw note` writes one markdown file to `notes/<yyyymmdd-hhmmss>-<slug>.md` in the vault, straight away: no LLM, no
changeset, no review. Notes stay out of the wiki: search, lint and the agent's read tools never see `notes/`, so a
half-formed thought cannot leak into an answer. Later, the user can turn chosen notes into wiki pages with
lw:ingest (its notes route).

The sync watcher commits and pushes a new note within seconds, so it reaches the user's other PCs and their phone's
Obsidian vault.

## Rules you must not break

1. **Save the user's words, not yours.** Fix nothing, summarise nothing, add no title they did not write. If they
   dictate a list, keep it as a list.
2. **One `lw note` call per note.** Never write into `notes/` with the shell (`>`, an editor, `cp`): `lw note`
   names the file and writes its front matter.
3. **Never save a secret** (password, API key, card number, one-time code). The note is synced to the remote, every
   PC and the phone. Say why you did not save it.
4. **lw does not remind anyone.** If the note has a deadline ("reply to the vendor by Friday 7 PM"), save it if
   asked, then tell the user in one line that lw has no alarm and the time is plain text; offer to put it in their
   calendar or todo app if you have a tool for that.
5. **Never run the editor form** (`lw note` with no arguments): it opens `$EDITOR` and waits for a person.

## Step 0: find lw and the vault

```bash
for c in "$(command -v lw)" "$HOME/go/bin/lw" "$HOME/.local/bin/lw" /usr/local/bin/lw; do
  [ -x "$c" ] && echo "$(readlink -f "$c"): $("$c" version)"; done; true
```

Use the newest one as `LW`. Vault path (`VAULT`): the user names it, or `LW config 2>&1 | grep '^vault.path'`.

## Job 1: save a note

One line:

```bash
LW note --vault "$VAULT" -m "reply to the router vendor by Friday"
```

Several lines (a list, a pasted paragraph) go through stdin with a quoted heredoc, so the shell changes nothing:

```bash
LW note --vault "$VAULT" -F - <<'EOF'
Router vendor call

- ask about firmware 4.2
- warranty ends March
EOF
```

Success prints one line: `noted notes/20261215-125217-router-vendor-call.md`. Tell the user that path. The file
starts with front matter that lw writes (`created:` and `summarized: null`), then the text.

| You see | Meaning | Do this |
|---|---|---|
| `empty note; nothing saved` (exit 1) | the text was empty | ask the user what to save |
| `unknown subcommand "…" (free text goes in -m)` (exit 2) | the text was passed without `-m` | call again with `-m "…"` |
| `-m given more than once` / `-m and -F cannot be combined` | two inputs in one call | one note per call |

## Job 2: list notes

```bash
LW note list --vault "$VAULT"              # all notes, newest first
LW note list --vault "$VAULT" -n 10        # the newest 10
LW note list --vault "$VAULT" --pending    # only notes no committed raw source was ingested from yet
```

One row per note: its id, its age and its first line:

```text
20261215-125217-router-vendor-call  just now  Router vendor call
20261215-124901-reply-to-the-router-vendor-by  3m ago  reply to the router vendor by Friday
```

A note that was already ingested ends with `✓ <raw name>`, the raw source made from it. `--pending` leaves those
out, so it answers "what is still waiting".

**Notes written in Obsidian are notes too.** The user mostly writes in Obsidian, straight into `notes/`; those files
appear in this list as well, with their file name as the id.

## Job 3: "turn my notes into wiki pages"

Not this skill. Hand off to **lw:ingest** and pass it the note ids or paths the user chose (from
`lw note list --pending`). Its notes route ingests exactly the notes the request names and commits them by itself.

## Which skill does what

| The user wants | Skill |
|---|---|
| ingest notes into the wiki | lw:ingest |
| find something they wrote | lw:find |
| put away notes they will not finish | lw:archive |
| bookkeeping lines (money) | lw:bookkeeping |
| CCTV job logs and site notes | cctv:service |
| tidy notes written on the phone | lw:sync |
