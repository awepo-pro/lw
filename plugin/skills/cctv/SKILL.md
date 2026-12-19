---
name: cctv
description: >-
  Log, search, update and review CCTV technician jobs and site notes inside the user's lw (llmwiki) Obsidian vault
  under notes/cctv/. Use when the user says "new job: ...", "log a CCTV job", "what did I do at X", "jobs at X",
  "which jobs are unpaid", "what is unpaid", "mark that job paid", "update job status", or "note for this shop: ...".
  Totals and checks come from scripts/jobs.py; never add amounts yourself and never save passwords. Works in any
  agent with a shell (Claude Code, Codex, Antigravity).
---

# lw:cctv: CCTV job log and site notes

Jobs and site notes live inside the Obsidian vault under `notes/cctv/`, outside the curated wiki (`notes/` is ignored
by `lw search` and `lw lint`). `scripts/jobs.py` creates notes, filters them, totals amounts in MOP, and checks for
bad fields, missing media, and leaked passwords.

## Rules you must not break

1. **Never save a password, PIN, passcode or master code in the vault.** The vault syncs to every device and git keeps
   old versions forever. Write `login: see "<entry name>"` instead. If the user dictates a password, do not save it
   and tell them why (`jobs.py new` also refuses a body that looks like it holds a password).
2. **Keep the user's own words in the body.** Do not rewrite or summarise what they dictated.
3. **Totals come from `jobs.py`, never from you.** Never add or count money in your head.
4. **Ask only for a missing date, site or client; never guess an amount.** Leave `--amount` out when the price is not
   known yet (it writes `amount: null`).
5. **Confirm new shops or spellings before editing `names.json`.** If `jobs.py` reports an unknown site or client, ask
   the user whether it is a new canonical name or an alias for an existing one, then update `names.json`.
6. **Never write `bookkeeping.md`.** Job money stays in `notes/cctv/jobs/` (see `lw:bookkeeping` for personal expenses).
7. **Run `jobs.py check` after every write** and fix any problem it reports before finishing.
8. **Write no drafts into the vault.** The sync watcher commits and pushes within seconds; prepare temp files (such as
   resized photos or compressed videos) outside the vault first, then place the finished file.

## Step 0: find lw and the vault

```bash
for c in "$(command -v lw)" "$HOME/go/bin/lw" "$HOME/.local/bin/lw" /usr/local/bin/lw; do
  [ -x "$c" ] && echo "$(readlink -f "$c"): $("$c" version)"; done; true
```

Use the newest one as `LW`. Vault path (`VAULT`): the user names it, or `LW config 2>&1 | grep '^vault.path'`. Set
`D="$VAULT/notes/cctv"` and `SKILL` to this skill's folder.

## Where things live

- `notes/cctv/cctv.base` — Obsidian Bases views (All jobs, Unpaid, By site, Needs checking).
- `notes/cctv/names.json` — canonical site and client names with their aliases:
  `{"sites": {"Harbour Mall": ["harbor mall", "海港"]}, "clients": {"Acme": ["acme co"]}}`.
- `notes/cctv/jobs/<YYYY>/<stem>.md` — one file per job; `stem` = `<date>-<site-slug>[-<client-slug>]` (`-2`, `-3` if
  taken; `unknown-site` if `--no-site`). Front matter fields: `type`, `date`, `end`, `time`, `site`, `client`, `kind`,
  `amount`, `currency`, `status`, `paid_on`, `check`, `notion`.
- `notes/cctv/sites/<slug>.md` — standing notes for a shop/site (NVR location, cabling, `login: see "..."`).
- `notes/cctv/media/<YYYY>/<stem>-NN.jpg` — photos and small attachments embedded with `![[<stem>-01.jpg]]`.

## Job 1: add a job

Check that you have at least the date, site (or the user confirms no site) and client (if applicable). Pass the user's
exact body text on stdin with a quoted heredoc:

```bash
python3 "$SKILL/scripts/jobs.py" new --dir "$D" \
  --date 2026-03-05 --site "Harbour Mall" --client "Acme" \
  --kind service-call --amount 500 <<'EOF'
Replaced NVR fan and checked ch 1-8 recording.
EOF
python3 "$SKILL/scripts/jobs.py" check --dir "$D"
```

Useful flags: `--end YYYY-MM-DD`, `--time "09:00-11:00"`, `--no-site`, `--kind project`, `--status pending|partial|paid|cancelled`, `--paid-on YYYY-MM-DD`.
`jobs.py new` prints the new vault-relative path (`jobs/2026/2026-03-05-harbour-mall-acme.md`) and never overwrites.
It scans the body before writing and refuses (exit 2) if any line looks like it holds a password.

Look at each photo and video first; if a password is readable in it, do not store it.

**Photos:** resize outside the vault to at most 2000 px and strip metadata (including GPS), name `<stem>-NN.jpg`, move
into `media/<YYYY>/`, and embed `![[<stem>-01.jpg]]` in the job body:

```bash
mkdir -p "$D/media/2026"
magick "$SRC_PHOTO" -auto-orient -resize '2000x2000>' -quality 80 -strip /tmp/photo.jpg
mv /tmp/photo.jpg "$D/media/2026/<stem>-01.jpg"
```

**Videos:** compress to 720p outside the vault and strip metadata (including GPS), store with `lw storage add`, and
write the stored name in the job note (do not put large videos in `media/`):

```bash
ffmpeg -y -i "$SRC_VIDEO" -map_metadata -1 -vf "scale=-2:'min(720,ih)'" -c:v libx264 -crf 26 -c:a aac -movflags +faststart /tmp/video.mp4
LW storage add --vault "$VAULT" --name "<stem>-01.mp4" -m "CCTV job video" /tmp/video.mp4
rm -f /tmp/video.mp4
```

## Job 2: find jobs

```bash
python3 "$SKILL/scripts/jobs.py" list --dir "$D" --site "Harbour Mall"
python3 "$SKILL/scripts/jobs.py" list --dir "$D" --site "海港" --since 2026-01-01 --until 2026-03-31
python3 "$SKILL/scripts/jobs.py" list --dir "$D" --client "Acme" --text "NVR"
python3 "$SKILL/scripts/jobs.py" list --dir "$D" --site "Pier 9" --json
```

`--site` and `--client` accept any alias or case from `names.json`. Open matching files when the user asks what work
was done. Report totals verbatim from the script's footer line.

## Job 3: update a job

1. Find the exact file with `jobs.py list` first; if more than one job matches, confirm with the user.
2. Edit the front matter field(s) in place (do not reorder or drop other keys or body lines).
   - Marking a job `paid` **requires** setting `paid_on: YYYY-MM-DD` (ask for the date if not given; use today if the
     user says "paid today"). Imported paid jobs (those with `notion` set) may have no payment date.
   - Marking `partial` or updating `amount` changes only those fields.
   - If `date`, `site`, or `client` changes, rename the note (and year folder if needed) and its media to the new stem
     and update the embeds, then run `check`.
3. Run `python3 "$SKILL/scripts/jobs.py" check --dir "$D"`.

## Job 4: unpaid summary

```bash
python3 "$SKILL/scripts/jobs.py" unpaid --dir "$D"
```

Lists all `pending` and `partial` jobs grouped by site, newest first, ending with the exact count, MOP total, and count
without an amount. Quote those numbers directly.

## Job 5: site notes

Standing facts about a shop live in `notes/cctv/sites/<slug>.md` (same lowercase ASCII slug as in job stems, e.g.
`notes/cctv/sites/harbour-mall.md`). Confirm the site is in `names.json`, append the user's note in their own words,
never write passwords (use `login: see "Harbour Mall NVR"`), and run `jobs.py check --dir "$D"`.

## First-time setup

```bash
mkdir -p "$D/jobs" "$D/sites" "$D/media"
cp "$SKILL/assets/cctv.base" "$D/cctv.base"
cat > "$D/names.json" <<'EOF'
{
  "sites": {
    "Harbour Mall": ["harbor mall", "海港"],
    "Pier 9": []
  },
  "clients": {
    "Acme": ["acme co"]
  }
}
EOF
python3 "$SKILL/scripts/jobs.py" check --dir "$D"
```

Replace the example entries in `names.json` with the user's confirmed sites and clients.

## Which skill does what

| The user wants | Skill |
|---|---|
| log, search, update CCTV jobs or site notes | lw:cctv |
| personal expenses (`bookkeeping.md`) | lw:bookkeeping |
| quick general inbox note (`notes/`) | lw:note |
| search across the whole vault | lw:find |
| tidy and sync hand-written Obsidian notes | lw:sync |
