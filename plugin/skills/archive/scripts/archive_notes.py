#!/usr/bin/env python3
"""Move notes the user will not finish into <vault>/notes/archived/, with the images only they embed.

Without --apply it prints the plan and changes nothing. One block per note:

  MOVE   a file that moves (the note, then its images)
  KEEP   an image that stays, and why (another note embeds it)
  WARN   the note can move, but ask the user first (tagged #finished, or a path link would break)
  BLOCK  the note cannot be archived by this script; nothing of it moves

Moving never overwrites: a different file with the same name in notes/archived/ is a BLOCK. File text is
never changed.

usage: python3 -I archive_notes.py <vault> [--tag TAG] [--apply] [<note> ...]
       <note>  a name ("WPA 2 cracking"), a vault path (notes/x.md) or an absolute path
       --tag   every note directly in notes/ or at the vault root that carries this tag
exit:  0 plan printed / everything moved, 1 usage error or at least one BLOCK, 2 a move failed
"""
import argparse
import os
import re
import shutil
import sys
from urllib.parse import quote, unquote

HERE = os.path.dirname(os.path.abspath(__file__))
# python3 -I leaves this off sys.path. The ingest guide owns the embed parser, so both skills read embeds alike.
sys.path.insert(0, os.path.join(HERE, "..", "..", "ingest", "lw-notes-ingest"))
from notes_preflight import (DAY_NOTE, IMAGE_LIKE, LW_ROOT_FILES, default_notes, embeds, is_remote,  # noqa: E402
                             split_frontmatter, strip_code)

ARCHIVE = os.path.join("notes", "archived")
SKIP = {".git", ".llmwiki", ".obsidian", ".trash"}
MONTH_NOTE = re.compile(r"^\d{4}-\d{2}\.md$")
LW_OWN = "lw's own file or a bookkeeping note"


def read(path):
    with open(path, encoding="utf-8", errors="replace") as f:
        return f.read()


def tags(text):
    """Lower-case tags of a note: #inline ones outside code, and the frontmatter's tags."""
    fm, body, _ = split_frontmatter(text)
    found = set(re.findall(r"(?<!\S)#([\w/-]*[^\W\d][\w/-]*)", strip_code(body)))
    m = re.search(r"^tags?:[ \t]*(.*(?:\n[ \t]*-[ \t]+.*)*)", fm, re.M)
    if m:
        found |= set(re.findall(r"[\w/-]*\w", m.group(1)))
    return {t.lower() for t in found}


def scan(vault):
    """(every note's text by path, every image's paths by name)."""
    texts, images = {}, {}
    for root, dirs, files in os.walk(vault):
        dirs[:] = [d for d in dirs if d not in SKIP]
        for f in files:
            p = os.path.join(root, f)
            ext = os.path.splitext(f)[1].lower()
            if ext == ".md":
                texts[p] = read(p)
            elif ext in IMAGE_LIKE:
                images.setdefault(f, []).append(p)
    return texts, images


def local_embeds(text):
    return [unquote(d) for d in embeds(split_frontmatter(text)[1]) if not is_remote(d)]


def resolve(vault, arg):
    """The note's absolute path, or None."""
    for n in (arg, arg + ".md"):
        for p in (n, os.path.join(vault, n), os.path.join(vault, "notes", n)):
            if os.path.isabs(p) and p.endswith(".md") and os.path.isfile(p):
                return os.path.realpath(p)
    return None


def block_reason(vault, path):
    rel = os.path.relpath(path, vault)
    parts = rel.split(os.sep)
    if parts[0] == "..":
        return "outside the vault"
    if parts[:2] == ["notes", "archived"]:
        return "already archived"
    if parts[:2] == ["notes", "cctv"]:
        return "a CCTV record: cctv:service reads it from where it is"
    if len(parts) == 1 and (rel in LW_ROOT_FILES or DAY_NOTE.match(rel) or MONTH_NOTE.match(rel)):
        return LW_OWN
    if len(parts) > 1 and parts[0] not in ("notes", "Clippings"):
        return f"{parts[0]}/ is not a notes folder"
    if os.path.lexists(os.path.join(vault, ARCHIVE, parts[-1])):
        return "notes/archived/ already has a file with this name"
    return None


def path_linkers(vault, path, texts):
    """Notes that link to this note by file path. [[Name]] links resolve by name, survive a move, do not count."""
    rel = os.path.relpath(path, vault)
    base = os.path.basename(path)
    out = []
    for p, text in texts.items():
        if p == path or os.path.relpath(p, vault).startswith("raw" + os.sep):
            continue
        body = strip_code(text)
        hit = any(re.search(r"\]\(<?(?:[^)\n]*/)?" + re.escape(b) + r"[)>#]", body) for b in {base, quote(base)})
        if not hit and os.sep in rel:
            hit = re.search(re.escape("[[" + rel[:-3]) + r"(?:\.md)?[\]|#]", body)
        if hit:
            out.append(os.path.relpath(p, vault))
    return sorted(out)


def plan_note(vault, path, texts, images, leaving):
    """(moves, keeps, warns, block) for one note. `leaving`: every note this run archives."""
    block = block_reason(vault, path)
    if block:
        return [], [], [], block
    moves, keeps, warns = [path], [], []
    if "finished" in tags(texts[path]):
        warns.append("tagged #finished: that means ready to ingest, not given up on")
    for p in path_linkers(vault, path, texts):
        warns.append(f"{p} links to this note by its path; the move breaks that link")
    for dest in local_embeds(texts[path]):
        name = os.path.basename(dest)
        if os.path.splitext(name)[1].lower() not in IMAGE_LIKE:
            continue
        found = images.get(name, [])
        beside = os.path.join(os.path.dirname(path), name)
        if beside in found:
            found = [beside]
        if not found:
            warns.append(f"embedded image {name} is not in the vault")
            continue
        if len(found) > 1:
            keeps.append((name, "several images have this name"))
            continue
        img = found[0]
        rel = os.path.relpath(img, vault)
        if os.path.dirname(img) not in (vault, os.path.dirname(path)):
            keeps.append((rel, "not in the note's folder"))
            continue
        others = sorted(os.path.relpath(p, vault) for p, t in texts.items()
                        if p != path and p not in leaving and name in [os.path.basename(d) for d in local_embeds(t)])
        if others:
            keeps.append((rel, "also embedded by " + ", ".join(others)))
            continue
        if os.path.lexists(os.path.join(vault, ARCHIVE, name)):
            return [], [], [], f"notes/archived/ already has an image named {name}"
        if "/" in dest:
            warns.append(f"embeds {dest} by path; the move may break that embed")
        if img not in moves:
            moves.append(img)
    return moves, keeps, warns, None


def main(argv):
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("vault")
    ap.add_argument("notes", nargs="*")
    ap.add_argument("--tag")
    ap.add_argument("--apply", action="store_true")
    a = ap.parse_intermixed_args(argv)
    vault = os.path.realpath(a.vault)
    if not os.path.isfile(os.path.join(vault, "SCHEMA.md")) or not os.path.isdir(os.path.join(vault, "notes")):
        print(f"error: {vault} is not an lw vault (no SCHEMA.md or notes/)")
        return 1
    if bool(a.tag) == bool(a.notes):
        print("error: give note names or --tag, one of the two")
        return 1

    texts, images = scan(vault)
    picked, bad = [], 0
    if a.tag:
        want = a.tag.lstrip("#").lower()
        picked = [p for p in default_notes(vault)
                  if want in tags(texts.get(p, "")) and block_reason(vault, p) != LW_OWN]
        if not picked:
            print(f"no note in notes/ or at the vault root is tagged #{want}")
            return 0
    for arg in a.notes:
        p = resolve(vault, arg)
        if p is None:
            print(f"BLOCK  {arg}: no such note")
            bad += 1
        elif p not in picked:
            picked.append(p)

    # A blocked note stays, so an image it shares must stay too: settle who leaves, then plan the images.
    leaving = {p for p in picked if block_reason(vault, p) is None}
    while True:
        plans = {p: plan_note(vault, p, texts, images, leaving) for p in picked}
        still = {p for p in leaving if plans[p][3] is None}
        if still == leaving:
            break
        leaving = still

    done, warned = set(), 0
    for path, (moves, keeps, warns, block) in plans.items():
        print(f"\n{os.path.relpath(path, vault)}")
        if block:
            print(f"  BLOCK  {block}")
            bad += 1
            continue
        for w in warns:
            print(f"  WARN   {w}")
        warned += bool(warns)
        for src in moves:
            if src in done:
                continue
            dest = os.path.join(vault, ARCHIVE, os.path.basename(src))
            if a.apply:
                os.makedirs(os.path.dirname(dest), exist_ok=True)
                if os.path.lexists(dest):
                    print(f"  FAILED {dest} already exists; stopped")
                    return 2
                shutil.move(src, dest)
                if os.path.lexists(src) or not os.path.isfile(dest):
                    print(f"  FAILED {src} -> {dest}")
                    return 2
            done.add(src)
            verb = "MOVED " if a.apply else "MOVE  "
            print(f"  {verb} {os.path.relpath(src, vault)} -> {os.path.relpath(dest, vault)}")
        for name, why in keeps:
            print(f"  KEEP   {name}: {why}")

    n = sum(1 for p in done if p.endswith(".md"))
    print(f"\n{'moved' if a.apply else 'plan'}: {n} note(s), {len(done) - n} image(s); "
          f"{warned} with a warning, {bad} blocked")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
