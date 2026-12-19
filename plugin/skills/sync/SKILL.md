---
name: sync
description: >-
  Keep the user's lw (llmwiki) vault in sync: between PCs, with the phone, and for notes written by hand in
  Obsidian. Use when the user says "sync my vault now", "is my vault synced", "set up sync on my Mac/new PC",
  "copy my vault to this PC", "the sync watcher stopped", "sync my notes", "handle my notes", "push my vault
  notes", "I wrote notes in Obsidian / on my phone", "I pasted images in Obsidian", "set up phone sync", "sync
  my phone", "my phone isn't syncing", "lw hub", "check my hub", "any conflicts?", "approve my phone" or "phone
  sync status". Covers lw sync (status, watch, install, clone), tidying unfinished notes before a push (this is
  not ingest; that is lw:ingest) and lw hub over Tailscale. Works in any agent with a shell (Claude Code, Codex,
  Antigravity).
---

# lw:sync: keep the vault in step

Pick the guide, read it in full, then follow it. Do not run a sync command before you have read it.

| The user wants | Guide |
|---|---|
| notes they wrote in Obsidian, on a PC or the phone, tidied and pushed ("sync my notes") | `notes/GUIDE.md` |
| phone sync: set up, check, approve a phone, the hub, conflict copies | `phone/GUIDE.md` |
| sync between PCs: status, the watcher, a new PC ("sync my vault") | `pc/GUIDE.md` |

Two rules hold on every route: never run `lw sync --take-remote` without the user's yes, and never run `lw commit`.
A diverged sync that will not resolve: the `lw-sync-diverge` skill.
