#!/usr/bin/env bash
# Run a command; when it fails with one of the two transient network errors below, wait
# briefly and run it once more. Any other error fails at once, with the command's status.
#
#   .github/scripts/retry-network.sh LABEL COMMAND [ARG...]
#
# Retried errors (case-insensitive, in the command's standard error):
#   - "connection reset by peer"
#   - "read operation timed out"
#
# Standard output of the last run goes to standard output, unchanged. Exit 0 when the first
# or the second run passes; otherwise the status of the last run. There is never a third run.
# RETRY_PAUSE is the number of seconds before the retry (default 5).
set -uo pipefail
[ $# -ge 2 ] || { echo "usage: $0 LABEL COMMAND [ARG...]" >&2; exit 2; }
label=$1; shift
dir=$(mktemp -d) || exit 1
trap 'rm -rf "$dir"' EXIT

run() { # run <n> <command...>: stdout in $dir/<n>.out, stderr in $dir/<n>.err
  local n=$1; shift
  "$@" >"$dir/$n.out" 2>"$dir/$n.err"
}

run 1 "$@"; rc=$?
if [ "$rc" = 0 ]; then
  cat "$dir/1.out"
  cat "$dir/1.err" >&2
  exit 0
fi
if ! grep -qiE 'connection reset by peer|read operation timed out' "$dir/1.err"; then
  cat "$dir/1.out"
  cat "$dir/1.err" >&2
  exit "$rc"
fi
cat "$dir/1.err" >&2
pause=${RETRY_PAUSE:-5}
echo "retry-network: $label failed with a transient network error; one more run in ${pause} s" >&2
sleep "$pause"
run 2 "$@"; rc=$?
cat "$dir/2.out"
cat "$dir/2.err" >&2
if [ "$rc" = 0 ]; then
  echo "retry-network: $label passed on its retry" >&2
fi
exit "$rc"
