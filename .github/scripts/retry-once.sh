#!/usr/bin/env bash
# Run a command; when it fails, run it once more, and record that it needed the second run.
#
#   .github/scripts/retry-once.sh LABEL COMMAND [ARG...]
#
# Exit 0: the first run passed, or the second one did. Exit 1 or more: both failed (the status of the second run).
# There is never a third run: "a step that fails twice gets an issue and a fix" (docs/maintainers/merging.md).
#
# A command that passes on its retry is FLAKY, not green. The script writes where it failed:
#   - a line `FLAKY-RETRY label=... failed=... first-error=...` in the job log (hack/ci-failures.sh counts these),
#   - a `::warning title=flaky retry::` annotation on the job,
#   - a line in the job summary ($GITHUB_STEP_SUMMARY, when it is set): the label, the failing check and the first error,
#   - `flaky=true` in the output of the step ($GITHUB_OUTPUT, when it is set): ci.yml then runs a step named "Flaky retry ...",
#     which hack/ci-failures.sh counts (the jobs API shows steps, not annotations).
# "failed" is the first `E2E-FAIL step=<step> check=<check>` line of the step scripts (test/lib.sh), or "-" when the
# command printed none. The first run prints that line as `E2E-RETRIED`, and FAIL as FAILED-ONCE (see run() below). The first error is the first line
# that starts with FAIL or names an error, else the last line.
# RETRY_PAUSE is the number of seconds between the two runs (default 10).
set -uo pipefail
[ $# -ge 2 ] || { echo "usage: $0 LABEL COMMAND [ARG...]" >&2; exit 1; }
label=$1; shift
dir=$(mktemp -d) || exit 1
trap 'rm -rf "$dir"' EXIT

# run <n>: the command, its output also in $dir/<n>.log; the status of the command, not of tee. The first run prints its
# E2E-FAIL lines as E2E-RETRIED and its FAIL lines as FAILED-ONCE: a failure that the retry cleared must not be counted by
# e2e-failures.sh, which reads the first E2E-FAIL line (or, in an old log, the first FAIL line) of the log of a failed job.
run() {
  if [ "$n" = 1 ]; then
    "$@" 2>&1 | awk '{ sub(/^E2E-FAIL /, "E2E-RETRIED "); sub(/^FAIL /, "FAILED-ONCE "); print; fflush() }' | tee "$dir/$n.log"
  else
    "$@" 2>&1 | tee "$dir/$n.log"
  fi
  return "${PIPESTATUS[0]}"
}
# one line of plain text for an annotation and the summary: no control characters, no pipe, at most 300 characters
clean() { tr -d '\000-\010\013-\037' | tr '\n|' ' /' | cut -c1-300; }
failed_check() {
  local l; l=$(grep -aoEm1 'E2E-(FAIL|RETRIED) step=[^ ]* check=[^ ]*' "$1" | tr -d '\r')
  [ -n "$l" ] && echo "${l#E2E-* }" || echo "-"
}
first_error() {
  local l
  l=$(grep -aEm1 '^(FAIL|FAILED-ONCE|--- FAIL|ERROR|Error|error:)|^ *[0-9]+\) \[|##\[error\]' "$1" | tr -d '\r')
  [ -n "$l" ] || l=$(grep -av '^[[:space:]]*$' "$1" | tail -n 1 | tr -d '\r')
  printf '%s' "$l" | sed 's/^FAILED-ONCE /FAIL /' | clean
}
summary() { [ -z "${GITHUB_STEP_SUMMARY:-}" ] || printf '%s\n' "$1" >> "$GITHUB_STEP_SUMMARY"; }

n=1
if run "$@"; then exit 0; fi
failed=$(failed_check "$dir/1.log"); err=$(first_error "$dir/1.log")
echo "::group::$label failed ($failed); one more run in ${RETRY_PAUSE:-10} s"
echo "first error: $err"
echo "::endgroup::"
sleep "${RETRY_PAUSE:-10}"
n=2
run "$@"; rc=$?
safe_label=$(printf '%s' "$label" | clean)
if [ "$rc" = 0 ]; then
  echo "FLAKY-RETRY label=$safe_label failed=$failed first-error=$err"
  echo "::warning title=flaky retry::$(printf '%s' "$safe_label failed ($failed) and passed on its retry. First error: $err" | sed 's/%/%25/g')"
  [ -z "${GITHUB_OUTPUT:-}" ] || echo "flaky=true" >> "$GITHUB_OUTPUT" || echo "::warning::retry-once.sh could not write flaky=true to GITHUB_OUTPUT"
  summary "- **flaky, passed on its retry:** $safe_label; failed check: \`$failed\`; first error: $err"
else
  failed2=$(failed_check "$dir/2.log")
  echo "FAILED-TWICE label=$safe_label failed=$failed second=$failed2 first-error=$err"
  summary "- **failed twice:** $safe_label; failed check: \`$failed\`; first error: $err"
fi
exit "$rc"
