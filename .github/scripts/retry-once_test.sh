#!/usr/bin/env bash
# Tests for retry-once.sh with small fake commands (no cluster, no network).
set -uo pipefail
cd "$(dirname "$0")" || exit 1
fails=0
ok() { # ok <name> <condition result: 0 is good>
  if [ "$2" = 0 ]; then echo "ok   $1"; else echo "FAIL $1"; fails=$((fails + 1)); fi
}
tmp=$(mktemp -d) || exit 1; trap 'rm -rf "$tmp"' EXIT
export RETRY_PAUSE=0 STATE=$tmp/state SUMMARY=$tmp/summary
export GITHUB_STEP_SUMMARY=$SUMMARY GITHUB_OUTPUT=$tmp/output

# fake <name> <fail runs> <output of a failed run>: a command that fails its first N runs, counts its runs in $STATE.<name>
cat >"$tmp/fake" <<'FAKE'
#!/usr/bin/env bash
name=$1; failing=$2
n=$(( $(cat "$STATE.$name" 2>/dev/null || echo 0) + 1 )); echo $n >"$STATE.$name"
if [ "$n" -le "$failing" ]; then
  printf 'PASS 1 pods ready\nFAIL 12 the sign-in checks failed (see FAIL lines above)\nE2E-FAIL step=oauth check=12\nE2E-FAIL step=oauth check=12\n'
  exit 2
fi
echo "PASS all"
FAKE
chmod +x "$tmp/fake"
runs() { cat "$STATE.$1" 2>/dev/null || echo 0; }

# 1. a command that passes runs once and writes nothing
: >"$SUMMARY"; : >"$GITHUB_OUTPUT"
out=$(./retry-once.sh "part a step 0" "$tmp/fake" green 0 2>&1); rc=$?
ok "passes at once: exit 0" "$rc"
ok "passes at once: one run" "$([ "$(runs green)" = 1 ] && echo 0 || echo 1)"
ok "passes at once: no flaky line, no summary, no flaky output" "$([[ $out != *FLAKY* && ! -s $SUMMARY && ! -s $GITHUB_OUTPUT ]] && echo 0 || echo 1)"

# 2. it fails once and passes on its retry: exit 0, two runs, recorded as flaky with the failing check and first error
: >"$SUMMARY"
out=$(./retry-once.sh "e2e part g1 step oauth1" "$tmp/fake" flaky 1 2>&1); rc=$?
ok "flaky: exit 0" "$rc"
ok "flaky: two runs" "$([ "$(runs flaky)" = 2 ] && echo 0 || echo 1)"
ok "flaky: FLAKY-RETRY line names the label, the check and the first error" \
  "$([[ $out == *'FLAKY-RETRY label=e2e part g1 step oauth1 failed=step=oauth check=12 first-error=FAIL 12 the sign-in checks failed'* ]] && echo 0 || echo 1)"
ok "flaky: the first run's E2E-FAIL lines are printed as E2E-RETRIED, so e2e-failures.sh does not count them" \
  "$([[ $out == *'E2E-RETRIED step=oauth check=12'* && $out != *'E2E-FAIL'* ]] && echo 0 || echo 1)"
ok "flaky: the first run's FAIL lines are printed as FAILED-ONCE" "$([[ $out == *'FAILED-ONCE 12 the sign-in checks failed'* && $out != *$'\nFAIL '* ]] && echo 0 || echo 1)"
ok "flaky: a warning annotation" "$([[ $out == *'::warning title=flaky retry::e2e part g1 step oauth1 failed (step=oauth check=12) and passed on its retry'* ]] && echo 0 || echo 1)"
ok "flaky: the step output says flaky=true (ci.yml runs its Flaky retry step then)" "$(grep -qx 'flaky=true' "$GITHUB_OUTPUT" && echo 0 || echo 1)"
ok "flaky: the job summary has the part, the check and the first error" \
  "$(grep -q 'flaky, passed on its retry.*e2e part g1 step oauth1.*step=oauth check=12.*FAIL 12 the sign-in checks failed' "$SUMMARY" && echo 0 || echo 1)"

# 3. it fails twice: the status of the second run, two runs and no third, the summary says so
: >"$SUMMARY"; : >"$GITHUB_OUTPUT"
out=$(./retry-once.sh "e2e part c step 9" "$tmp/fake" red 5 2>&1); rc=$?
ok "failed twice: exit status 2 of the command" "$([ "$rc" = 2 ] && echo 0 || echo 1)"
ok "failed twice: only the second run's lines are E2E-FAIL (the first is E2E-RETRIED)" \
  "$([[ $(grep -c '^E2E-FAIL' <<<"$out") = 2 && $(grep -c '^E2E-RETRIED' <<<"$out") = 2 ]] && echo 0 || echo 1)"
ok "failed twice: two runs, never a third" "$([ "$(runs red)" = 2 ] && echo 0 || echo 1)"
ok "failed twice: FAILED-TWICE line, no flaky line" "$([[ $out == *'FAILED-TWICE label=e2e part c step 9'* && $out != *FLAKY-RETRY* ]] && echo 0 || echo 1)"
ok "failed twice: the job summary says so" "$(grep -q 'failed twice.*e2e part c step 9' "$SUMMARY" && echo 0 || echo 1)"
ok "failed twice: no flaky output" "$(grep -qx 'flaky=true' "$GITHUB_OUTPUT" && echo 1 || echo 0)"

# 4. a command that prints no E2E-FAIL line and no FAIL line: the check is "-", the first error is the last line
cat >"$tmp/quiet" <<'Q'
#!/usr/bin/env bash
n=$(( $(cat "$STATE.quiet" 2>/dev/null || echo 0) + 1 )); echo $n >"$STATE.quiet"
[ "$n" -ge 2 ] && exit 0
printf 'pulling image\nno route to host\n'; exit 1
Q
chmod +x "$tmp/quiet"
out=$(./retry-once.sh "image build" "$tmp/quiet" 2>&1); rc=$?
ok "quiet failure: retried and passed" "$rc"
ok "quiet failure: check is - and the first error is the last line" "$([[ $out == *'failed=- first-error=no route to host'* ]] && echo 0 || echo 1)"

# 5. arguments with spaces reach the command unchanged; a % and a newline in the first error do not break the annotation
cat >"$tmp/args" <<'A'
#!/usr/bin/env bash
n=$(( $(cat "$STATE.args" 2>/dev/null || echo 0) + 1 )); echo $n >"$STATE.args"
[ "$n" -ge 2 ] && { printf '%s' "$1" >"$STATE.args.arg"; exit 0; }
printf 'FAIL 3 100%% of the rows\nare gone\n'; exit 1
A
chmod +x "$tmp/args"
out=$(./retry-once.sh "x" "$tmp/args" "two words" 2>&1); rc=$?
ok "arguments: the retry gets them unchanged" "$([ "$(cat "$STATE.args.arg")" = "two words" ] && echo 0 || echo 1)"
ok "annotation: % is escaped, one line" "$([[ $out == *'::warning title=flaky retry::x failed'*'FAIL 3 100%25 of the rows'* ]] && echo 0 || echo 1)"

# 6. usage
./retry-once.sh onlyalabel >/dev/null 2>&1; ok "usage: a label without a command is refused" "$([ $? = 1 ] && echo 0 || echo 1)"

[ "$fails" = 0 ] || { echo "$fails failed"; exit 1; }
