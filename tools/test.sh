#!/usr/bin/env bash
# Hermetic tests for tools/view-html. (agy-run and its tests moved to the
# agy-run plugin in apstack, 2026-12-23.)
# Usage: sh tools/test.sh   (prints PASS/FAIL per case, exit 0 only if all pass)
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
T="$(mktemp -d "${TMPDIR:-/tmp}/lw-tools-test.XXXXXX")"
fails=0
pass() { echo "PASS $1"; }
fail() { echo "FAIL $1"; fails=$((fails + 1)); }

# view-html: blank page is BLANK (exit 1), a drawn page is ok (exit 0)
if command -v google-chrome >/dev/null || ls ~/.cache/ms-playwright/chromium-*/chrome-linux*/chrome >/dev/null 2>&1; then
  echo '<html><body></body></html>' > "$T/blank.html"
  echo '<html><body style="margin:0"><div style="width:50%;height:100vh;background:red"></div></body></html>' > "$T/red.html"
  python3 "$HERE/view-html" "$T/blank.html" -o "$T/b.png" > "$T/b.out" 2>&1; b=$?
  python3 "$HERE/view-html" "$T/red.html" -o "$T/r.png" -w 390 -H 844 > "$T/r.out" 2>&1; r=$?
  if [ $b = 1 ] && grep -q BLANK "$T/b.out" && [ $r = 0 ] && grep -q 'size=390x844px' "$T/r.out"; then
    pass "view-html flags a blank page and measures a drawn one"
  else fail "view-html (blank=$b red=$r)"; cat "$T/b.out" "$T/r.out"; fi
else echo "SKIP view-html (no Chrome)"; fi

echo "scratch: $T"
[ $fails = 0 ]
