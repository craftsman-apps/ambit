#!/usr/bin/env bash
# Tests for retry-network.sh with fake commands (no network): one retry on the two transient
# network errors, no retry on any other error, and never a third run.
set -uo pipefail
cd "$(dirname "$0")" || exit 1
fails=0
ok() { # ok <name> <condition result: 0 is good>
  if [ "$2" = 0 ]; then echo "ok   $1"; else echo "FAIL $1"; fails=$((fails + 1)); fi
}
tmp=$(mktemp -d) || exit 1; trap 'rm -rf "$tmp"' EXIT
export RETRY_PAUSE=0 STATE=$tmp/state

cat >"$tmp/fake" <<'FAKE'
#!/usr/bin/env bash
name=$1; mode=$2
n=$(( $(cat "$STATE.$name" 2>/dev/null || echo 0) + 1 )); echo "$n" >"$STATE.$name"
case "$mode" in
  pass) printf 'second %s\n' "$n"; exit 0 ;;
  reset-once)
    if [ "$n" = 1 ]; then
      echo 'Get https://vuln.go.dev/index/modules.json.gz: read: connection reset by peer' >&2
      echo 'partial stdout'
      exit 1
    fi
    echo '{"ok":true}'; exit 0 ;;
  timeout-once)
    if [ "$n" = 1 ]; then
      echo 'image-digest: cr.agentgateway.dev/controller@sha256:aa: The read operation timed out' >&2
      exit 1
    fi
    echo 'sha256:good'; exit 0 ;;
  http400-once)
    if [ "$n" = 1 ]; then
      echo 'GET https://registry.example/v2/x/manifests/y: HTTP 400 Bad Request' >&2
      echo 'bad stdout'
      exit 3
    fi
    echo 'should not run'; exit 0 ;;
  reset-always)
    echo 'read tcp: connection reset by peer' >&2
    echo "try$n"
    exit 4 ;;
esac
FAKE
chmod +x "$tmp/fake"
runs() { cat "$STATE.$1" 2>/dev/null || echo 0; }

# 1. a command that passes runs once and prints its output
out=$(./retry-network.sh "pass" "$tmp/fake" green pass 2>"$tmp/err"); rc=$?
ok "passes at once: exit 0" "$rc"
ok "passes at once: one run" "$([ "$(runs green)" = 1 ] && echo 0 || echo 1)"
ok "passes at once: stdout is unchanged" "$([ "$out" = "second 1" ] && echo 0 || echo 1)"
ok "passes at once: no retry message" "$(grep -q 'retry-network:' "$tmp/err" && echo 1 || echo 0)"

# 2. "connection reset by peer" is retried once; stdout belongs to the second run only
out=$(./retry-network.sh "govulncheck" "$tmp/fake" reset reset-once 2>"$tmp/err"); rc=$?
ok "connection reset: exit 0 on the retry" "$rc"
ok "connection reset: two runs" "$([ "$(runs reset)" = 2 ] && echo 0 || echo 1)"
ok "connection reset: stdout is the retry's stdout only" "$([ "$out" = '{"ok":true}' ] && echo 0 || echo 1)"
ok "connection reset: the first error and the retry are shown on stderr" \
  "$(grep -q 'connection reset by peer' "$tmp/err" && grep -q 'one more run' "$tmp/err" && grep -q 'passed on its retry' "$tmp/err" && echo 0 || echo 1)"

# 3. "read operation timed out" is retried once (case-insensitive)
out=$(./retry-network.sh "image-digest" "$tmp/fake" timeout timeout-once 2>"$tmp/err"); rc=$?
ok "read timeout: exit 0 on the retry" "$rc"
ok "read timeout: two runs" "$([ "$(runs timeout)" = 2 ] && echo 0 || echo 1)"
ok "read timeout: stdout is the retry's stdout" "$([ "$out" = 'sha256:good' ] && echo 0 || echo 1)"

# 4. any other error fails at once, with the command's status and output
out=$(./retry-network.sh "image-digest" "$tmp/fake" bad http400-once 2>"$tmp/err"); rc=$?
ok "other error: no retry, exit status of the command" "$([ "$rc" = 3 ] && [ "$(runs bad)" = 1 ] && echo 0 || echo 1)"
ok "other error: stdout and stderr are unchanged" \
  "$([ "$out" = 'bad stdout' ] && grep -q 'HTTP 400 Bad Request' "$tmp/err" && ! grep -q 'one more run' "$tmp/err" && echo 0 || echo 1)"

# 5. a transient error that happens twice fails after the one retry, never a third run
out=$(./retry-network.sh "twice" "$tmp/fake" red reset-always 2>"$tmp/err"); rc=$?
ok "failed twice: exit status of the second run" "$([ "$rc" = 4 ] && echo 0 || echo 1)"
ok "failed twice: two runs, never a third" "$([ "$(runs red)" = 2 ] && echo 0 || echo 1)"
ok "failed twice: stdout is the second run's" "$([ "$out" = 'try2' ] && echo 0 || echo 1)"

# 6. usage
./retry-network.sh onlyalabel >/dev/null 2>&1; ok "usage: a label without a command is refused" "$([ $? = 2 ] && echo 0 || echo 1)"

[ "$fails" = 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
