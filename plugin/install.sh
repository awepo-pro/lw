#!/bin/sh
# Install the lw agent skills from this repo, in the form each agent wants.
#   Claude Code:          the `lw` plugin (/lw:ask, /lw:ingest ...), read in place from plugin/.
#   Codex / Antigravity:  one symlink per skill, lw-<name> -> plugin/skills/<name>.
# Nothing is copied, so a `git pull` of this repo is the whole update. An existing copy that is not our symlink is
# moved to ~/.local/share/lw-skills-backup/<timestamp>/ first.
#
#   sh plugin/install.sh          install / refresh
#   sh plugin/install.sh -n       show what would change, change nothing
set -eu

dry=0
[ "${1:-}" = "-n" ] && dry=1

repo=$(cd "$(dirname "$0")/.." && pwd -P)
stamp=$(date +%Y%m%d-%H%M%S)
backup_root="$HOME/.local/share/lw-skills-backup/$stamp"

run() { if [ "$dry" = 1 ]; then echo "would: $*"; else "$@"; fi; }

# Remove links into this repo whose skill is gone. With "all" as $2, remove every link into this repo (Claude Code
# gets the skills from the plugin, so a link would list each skill twice). Other links and folders are left alone.
drop_links() {
  for link in "$1"/*; do
    [ -L "$link" ] || continue
    target=$(readlink "$link")
    case "$target" in "$repo"/skills/* | "$repo"/plugin/skills/*) ;; *) continue ;; esac
    [ "${2:-}" != all ] && [ -f "$target/SKILL.md" ] && continue
    run rm "$link"
    echo "removed $link"
  done
}

if command -v claude >/dev/null 2>&1; then
  if claude plugin marketplace list 2>/dev/null | grep -qF "$repo"; then
    echo "ok      marketplace lw"
  else
    run claude plugin marketplace add "$repo"
  fi
  if claude plugin list 2>/dev/null | grep -qF "lw@lw"; then
    echo "ok      plugin lw@lw"
  else
    run claude plugin install lw@lw
  fi
  drop_links "$HOME/.claude/skills" all
fi

for agent_dir in "$HOME/.codex/skills" "$HOME/.gemini/config/skills"; do
  [ -d "$(dirname "$agent_dir")" ] || continue          # that agent is not installed here
  run mkdir -p "$agent_dir"
  drop_links "$agent_dir"
  for skill in "$repo"/plugin/skills/*/; do
    [ -f "$skill/SKILL.md" ] || continue
    want=${skill%/}
    dest="$agent_dir/lw-$(basename "$want")"
    if [ -L "$dest" ] && [ "$(readlink -f "$dest")" = "$want" ]; then
      echo "ok      $dest"
      continue
    fi
    if [ -e "$dest" ] || [ -L "$dest" ]; then
      bak="$backup_root/$(echo "$agent_dir" | sed "s|^$HOME/||; s|/|_|g")"
      run mkdir -p "$bak"
      run mv "$dest" "$bak/"
      echo "backup  $dest -> $bak/"
    fi
    run ln -s "$want" "$dest"
    echo "linked  $dest -> $want"
  done
done
