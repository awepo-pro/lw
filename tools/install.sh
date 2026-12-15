#!/bin/sh
# Copy the dev tools into ~/.local/bin (next to agy-start). Copies, not symlinks:
# a symlink into this repo would vanish whenever a branch without tools/ is checked out.
# Run again after changing a tool:  sh tools/install.sh
set -eu
here="$(cd "$(dirname "$0")" && pwd)"
dest="$HOME/.local/bin"
mkdir -p "$dest"
for t in agy-run view-html; do
  install -m 0755 "$here/$t" "$dest/$t"
  echo "installed $dest/$t"
done
