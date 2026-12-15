#!/usr/bin/env bash
# Hermetic tests for tools/agy-run and tools/view-html. No network, no Gemini quota:
# agy-run is pointed at a fake agy-start (AGY_START) that replays real event shapes,
# including the real network-error lines from workflow 079's agent.log.
# Usage: sh tools/test.sh   (prints PASS/FAIL per case, exit 0 only if all pass)
set -u
HERE="$(cd "$(dirname "$0")" && pwd)"
T="$(mktemp -d "${TMPDIR:-/tmp}/lw-tools-test.XXXXXX")"
fails=0
pass() { echo "PASS $1"; }
fail() { echo "FAIL $1"; fails=$((fails + 1)); }

# Fake agy-start. FAKE_MODE: net (network error then success on resume), fatal
# (non-retryable error), hang (alive, silent).
cat > "$T/fake-agy-start" <<'EOF'
#!/usr/bin/env bash
conv=c0ffee00-0000-0000-0000-000000000001
resumed=0; for a in "$@"; do [ "$a" = "--conversation" ] && resumed=1; done
echo "$*" >> "$FAKE_LOG"
echo '{"event":"init","conversation_id":"'$conv'","init":{"model":"fake"}}'
echo '{"event":"step_update","step_update":{"conversation_id":"'$conv'","step_index":1,"state":"DONE","step_type":"tool","tool_name":"run_command"}}'
case "$FAKE_MODE" in
  net)
    if [ $resumed = 0 ]; then
      echo 'Error: There was a network issue connecting to the server, please try again.' >&2
      echo 'AGY_ERROR: {"short_error":"agent executor error: generating and executing: stream reading error: unexpected EOF","status":"UNKNOWN","error_code":2,"code_kind":"grpc","retryable":true,"error_id":"6e332402-64"}' >&2
      exit 1
    fi ;;
  fatal)
    echo 'AGY_ERROR: {"short_error":"invalid argument","retryable":false,"error_id":"x-1"}' >&2
    exit 1 ;;
  hang) sleep 6 ;;
esac
echo '{"event":"result","result":{"conversation_id":"'$conv'","status":"SUCCESS","response":"ok"}}'
EOF
chmod +x "$T/fake-agy-start"
export AGY_START="$T/fake-agy-start" AGY_RESUME_DELAY=1 AGY_HEARTBEAT=9999

run_case() { # name mode stall
  export FAKE_MODE="$2" FAKE_LOG="$T/$1.calls" AGY_STALL="$3"
  python3 "$HERE/agy-run" "$T/$1" -- --model fake -p "do the task" > /dev/null 2>&1
  echo $?
}

# 1. Network error -> RESUME on the same conversation -> DONE
rc=$(run_case net net 900); ev="$T/net/events.log"
if [ "$rc" = 0 ] && grep -q 'RESUME .*retryable=True' "$ev" && grep -q 'DONE    status=SUCCESS .*attempts=2' "$ev" \
   && sed -n 2p "$T/net.calls" | grep -q -- '--conversation c0ffee00-0000-0000-0000-000000000001'; then
  pass "network error is resumed on the same conversation"
else fail "network error resume (rc=$rc)"; cat "$ev" "$T/net.calls"; fi

# 2. Non-retryable error -> FAILED, no second attempt
rc=$(run_case fatal fatal 900); ev="$T/fatal/events.log"
if [ "$rc" = 1 ] && grep -q 'FAILED  reason=not-retryable' "$ev" && [ "$(wc -l < "$T/fatal.calls")" = 1 ]; then
  pass "non-retryable error is not retried"
else fail "non-retryable (rc=$rc)"; cat "$ev"; fi

# 3. Silent but alive -> one STALL line, then DONE
rc=$(run_case hang hang 2); ev="$T/hang/events.log"
if [ "$rc" = 0 ] && [ "$(grep -c "^[0-9:]* STALL " "$ev")" = 1 ] && grep -q DONE "$ev"; then
  pass "silence gives one STALL warning, no kill"
else fail "stall (rc=$rc)"; cat "$ev"; fi

# 4. view-html: blank page is BLANK (exit 1), a drawn page is ok (exit 0)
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
