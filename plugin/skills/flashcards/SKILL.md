---
name: flashcards
description: >-
  Make flashcards for a quick morning revision from what the user studied yesterday in their lw (llmwiki) vault:
  notes they wrote or edited (ingested or not) and wiki pages that were added or updated. Use when the user says
  "make flashcards", "flash cards from yesterday", "revision cards", "quiz me on what I learned yesterday", "morning
  revision", or names a day ("flashcards for 2026-12-06", "flashcards for the last 3 days"). Read only on the vault;
  the cards go to ~/lw-flashcards/ and into your reply. Works in any agent with a shell (Claude Code, Codex,
  Antigravity, Grok).
---

# lw:flashcards: yesterday's vault changes as flashcards

The user studies in the evening and revises the next morning. Your job: find what changed in the vault on the study
day, turn the new material into 10 to 25 short question/answer cards, save them, and show them. The user should be
able to finish the cards in 5 to 10 minutes.

## Rules you must not break

1. **The vault is read only.** Never create, edit, move or delete anything under the vault. The only files you
   write are under `~/lw-flashcards/`.
2. **Never run an lw command that writes:** `lw ingest`, `lw commit`, `lw sync`, `lw note -m`, `lw ledger collect`,
   `lw ledger import`, `lw storage add|rm`, `lw config set`, `lw lint --fix`, `lw doctor --unlock|--rebuild-index|
   --discard-changeset`, `lw revert`, or `lw tool` without `--ask`. Git: only `log`, `diff`, `show`, `rev-list`.
3. **Cards come only from the vault text.** Add no fact the files do not state. Copy commands, ports, error
   messages and config lines exactly.
4. **Notes are unreviewed.** If a note states something you are confident is wrong, do not write a card that
   teaches it. Write a correction card instead (format in Step 4) so the user sees what to fix.
5. **No money.** Skip the ledger, `bookkeeping.md`, day notes and anything about spending.
6. **No archived notes.** Skip `notes/archived/`: unfinished notes the user has given up on (the exam is over, for
   example). Moving a note there makes it look new in git history; it is not something they studied that day.

## Step 0: find lw and the vault

```bash
for c in "$(command -v lw)" "$HOME/go/bin/lw" "$HOME/.local/bin/lw" /usr/local/bin/lw; do
  [ -x "$c" ] && echo "$(readlink -f "$c"): $("$c" version)"; done; true
```

Use the newest one as `LW`. Vault path (`VAULT`): the user names it, or

```bash
LW config 2>&1 | grep '^vault.path'
```

If lw is missing and the user did not name the vault, ask for the path. The rest of this skill needs only git.

## Step 1: the study day

Default: yesterday, in local time. If the user names a day or a range, use that instead.

```bash
DAY=$(date -d yesterday +%F)            # macOS: date -v-1d +%F
NEXT=$(date -d "$DAY +1 day" +%F)       # macOS: date -j -v+1d -f %F "$DAY" +%F
```

For "the last N days" set `DAY` to the first day and `NEXT` to today.

## Step 2: list what changed

The vault is a git repository: every lw commit and every sync is a git commit, so git history in local time is the
complete record, including notes that were never ingested.

```bash
git -C "$VAULT" log --since="$DAY 00:00" --until="$NEXT 00:00" --name-only --format= \
  | sort -u | grep -E '\.md$' \
  | grep -v -E '^(ledger|storage|notes/archived|\.obsidian|\.llmwiki|\.trash)/' \
  | grep -v -E '^(bookkeeping|index|wikilinks|log|SCHEMA|curator-memory)\.md$' \
  | grep -v -E '^[0-9]{4}-[0-9]{2}(-[0-9]{2})?\.md$' \
  | grep -v -E '\.conflict-|\.orig$' \
  | while IFS= read -r f; do [ -f "$VAULT/$f" ] && echo "$f"; done
```

That leaves the study material: `notes/`, notes at the vault root, `wiki/` and `raw/`. File names often contain
spaces: always quote them.

If the list is empty, nothing was studied that day. Find the last day that has study changes, tell the user, and
offer to make cards for it. Do not switch days on your own:

```bash
git -C "$VAULT" log -1 --before="$DAY 00:00" --format=%ad --date=short -- notes wiki raw ':(exclude)notes/archived'
```

If the vault has no `.git` folder, fall back to `LW digest --since "$DAY" --until "$NEXT"`. It lists wiki pages and
sources only (no un-ingested notes), and its days are UTC.

## Step 3: read what is new

Find the vault state before and after the study day:

```bash
BASE=$(git -C "$VAULT" rev-list -1 --before="$DAY 00:00" HEAD)
END=$(git -C "$VAULT" rev-list -1 --before="$NEXT 00:00" HEAD)
```

For each file in the list:

- **Edited file:** `git -C "$VAULT" diff "$BASE" "$END" -- "<file>"`. The `+` lines are what was studied that day:
  make cards from those. Read the whole file (`git -C "$VAULT" show "$END:<file>"`) only for context.
- **New file** (not in `BASE`, or `BASE` is empty): the whole file is new.
- **Same topic in several places:** a `wiki/` page is reviewed; prefer it over the `raw/` copy of the same
  material. Use a `notes/` file for what the wiki page leaves out (the user's own mistakes, exam questions, examples).

Notes embed screenshots as `![[Pasted image <date>.png]]` (in `notes/` or `raw/assets/`). Exam-practice notes often
keep the question itself in the screenshot. If you can read images, read the ones embedded in the new lines. If you
cannot, skip them and say so in the reply.

## Step 4: write the cards

**How many:** 10 to 25 in total. With more material than that, choose in this order:

1. Mistakes the user wrote down: wrong exam answers, "I thought X but it is Y", corrections.
2. Distinctions: X vs Y, when to use which.
3. Exact things to remember: commands, ports, protocol names, numbers, acronyms.
4. Definitions and everything else.

Skip to-dos, links, trivia, and anything the note only mentions without explaining.

**Each card:**

- One fact. The question makes the user recall something; it is not yes/no and not "explain X".
  Good: "Which TLS extension lets the client name the site it wants?" Bad: "Is SNI part of TLS?"
- The answer is one or two short lines.
- Exam-practice material: put the scenario in the question, and the right answer plus a one-line "why" in the
  answer. If the note records the wrong choice, add "trap: <the wrong choice>".
- Cite the source path. Mark a card from `notes/` or a root note with `(note)`, since it is unreviewed.
- Correction card (rule 4): question as usual; answer `Your note says "<X>"; correct: "<Y>" (<why>). Check it.`

## Step 5: save the cards

```bash
mkdir -p "$HOME/lw-flashcards"
```

Write `~/lw-flashcards/<DAY>.md` (for a range: `<DAY>_to_<last day>.md`). Overwrite it on a re-run. Questions come
first and answers after, so the user can test themselves before looking:

```markdown
# Flashcards: <DAY>

<N> cards from <M> files. Answer each question aloud, then check the answers below.

## Questions

1. <question>
2. <question>

## Answers

1. <answer>. `<source path>`
2. <answer>. `<source path>` (note)
```

Only if the user asks for Anki: also write `~/lw-flashcards/<DAY>.tsv`, one card per line as
`question<TAB>answer<TAB>lw <topic-tag>`, with no tab or newline inside a field (use `<br>` for a line break). In
Anki: File > Import, "Fields separated by: Tab".

## Step 6: reply

Keep it short:

- The cards themselves, in the same Questions-then-Answers layout, so the user can revise straight from your message.
- The file path.
- One line: which files the cards came from, and which you skipped and why (images you could not read, files with no
  new study material).
- If you wrote correction cards, say how many, so the user knows to fix those notes.
