---
name: project
description: >-
  Record a CCTV project (工程: installation, new shop, dismantling an old shop, relocation, or a repair that takes
  several visits) in the user's lw (llmwiki) Obsidian vault under notes/cctv/. Use when the user says "record this
  工程", "new 工程", "this is a 工程", "add this visit to the 工程", "that service call is really a 工程, move it",
  "拆舊舖", "拆防盜", "裝 cam 工程", "list my 工程", or pastes a table or screenshot of visits (date, technician,
  description). One 工程 is one note with a table of visits, written in Traditional Chinese. For a single service
  call, payments or site notes use cctv:service. Works in any agent with a shell (Claude Code, Codex, Antigravity).
---

# cctv:project: record a 工程

A 工程 is stored in the same job log as service calls (`notes/cctv/jobs/<YYYY>/`), with `kind: project`. This skill
says what a 工程 note looks like and how to move visits that were logged as service calls. It has no script of its own:
it uses `jobs.py` of `cctv:service`. The rules of `cctv:service` apply here too; read `../service/SKILL.md` first.

## 工程 or service call?

| It is a 工程 | It is a service call |
|---|---|
| install or add cameras, access points, access control | one visit for one fault |
| a new shop, dismantling an old shop (拆舊舖), or removing a shop's security system (拆防盜), even in one visit | add or delete users, change a password, sync time |
| move equipment to another room | check or clean equipment |
| one job that needs several visits, even if it began as a fault | a follow-up visit that closes a small fault |

If it is still unclear, ask the user. Do not move a job on your own guess.

## Rules

1. **One 工程 = one note.** `date` is the first visit, `end` is the last visit, and each visit is one row of the table.
   Never create a second note for a later visit. Older 工程 may have one note per visit: leave them as they are, and
   link them.
2. **Write in Traditional Chinese (zh-TW).** Translate an English table or message, and keep brand, product and people's
   names, and words the user writes in English (cam, switch, NVR), as given. When you move an old note, keep its
   original text and add the table below it.
3. **Write only what happened.** A survey lists changes that are needed, not work that is done.
4. **A service report is optional.** If there is one, embed it and name its date. If there is none, say nothing: do not
   ask for it and do not list it as missing.
5. **New 工程 are unpaid.** Leave `status: pending`, and leave `--amount` out unless the user gives a price. Do not show
   payment status in a report for someone else.
6. **Never guess a date, site, client or technician.** Ask for a missing date, site or client. Leave an unknown
   technician blank.

## Step 0: set the paths

Find the vault as in step 0 of `cctv:service`, then:

```bash
D="$VAULT/notes/cctv"
JOBS="<folder of this skill>/../service/scripts/jobs.py"
```

## Step 1: look for visits that are already logged

Do this before writing anything. The user often logs the first visits as service calls.

```bash
python3 "$JOBS" list --dir "$D" --site "Harbour Mall" --client "Acme"
```

Compare every date the user gave with this list, open the matching notes, then choose:

| You find | Do |
|---|---|
| no visit is logged | step 2 |
| a 工程 note for the same work | step 3 |
| one or more visits logged as `service-call` | step 4 |

## Step 2: new 工程

```bash
python3 "$JOBS" new --dir "$D" --kind project \
  --date 2026-03-05 --end 2026-03-20 --site "Harbour Mall" --client "Acme" <<'EOF'
# 工程：Harbour Mall Acme 加裝 4 支 cam

| 日期 | 時間 | 技術員 | 工作內容 | 結果 |
|---|---|---|---|---|
| 2026-03-05 | 12:00-15:00 | Lee | 測試 cam 是否相容 | 完成 |
| 2026-03-20 | | Lee | 倉庫裝 2 支、店舖裝 2 支 | 完成 |
EOF
```

- Name the 工程 `<site> <client> <what is built or changed>`.
- Leave `--end` out when there is only one visit.
- Put the hours in the table. Use `--time` only when there is one visit.
- If the user pasted a table or a screenshot, copy every row. If the picture is cut off, ask whether there are more rows.

**Service report or photos:** resize and name them as in job 1 of `cctv:service`, then embed them under the table:

```markdown
Service report 2026-03-20:

![[2026-03-05-harbour-mall-acme-01.jpg]]
```

## Step 3: add a visit to a 工程

Add a row to the table in date order and set `end` to the date of the last visit. Change nothing else. If the note has
no table yet, add one below the existing text.

## Step 4: move service calls to a 工程

1. Tell the user which notes match, then edit them. Ask first only if a match is not certain.
2. In **every** matching note, change `kind: service-call` to `kind: project`. Do not delete, merge or rename the notes:
   they hold the photos, amounts and service reports of those visits.
3. In the note of the **first** visit, set `end` to the date of the last visit and add the heading and the table of all
   visits, including visits that had no note.
4. Link the notes both ways: `第 2 次：[[<stem of the other note>]]` in the first note, and
   `工程：[[<stem of the first note>]]` in each of the others.

## Step 5: check

```bash
python3 "$JOBS" check --dir "$D"
python3 "$JOBS" list --dir "$D" --site "Harbour Mall" --client "Acme"
```

`check` must report 0 problems, and every visit note must show `project`. Then tell the user what was added, which notes
were moved, and anything in the user's table that does not match a service report.

## List the 工程

```bash
python3 "$JOBS" list --dir "$D" --since 2026-01-01 --json |
  python3 -c 'import json,sys
for j in json.load(sys.stdin):
    if j["kind"] == "project": print(j["date"], j["end"] or "", j["site"], j["client"], j["path"])'
```

## If the user also wants it in an Excel report

Put 工程 on their own sheet, one row each: name, site, client, dates, and a comment with one line per visit. Put service
report pictures inside the comment. Remove moved visits from the service call sheet by building that sheet again:
`openpyxl` does not move pictures when a row is deleted, so every later picture would sit in the wrong row.
