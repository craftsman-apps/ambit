#!/usr/bin/env bash
# Tests the govulncheck gate with recorded JSON (security/testdata): a call trace into Ambit's
# code fails; module-only and package-only findings are listed and pass.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
gate=.github/scripts/govulncheck-gate.py

run() { python3 "$gate" --module github.com/craftsman-apps/ambit "$1" > "$tmp/out" 2>&1; }
want() {
  local rc=$?
  if [ "$rc" = "$2" ]; then echo "ok   $1"; else echo "FAIL $1: exit $rc, want $2"; cat "$tmp/out"; fails=$((fails + 1)); fi
}

run security/testdata/govulncheck-module-only.json; want "module-only and package-only findings pass" 0
grep -q "module-only finding (not failed): GO-2026-1111" "$tmp/out" || { echo "FAIL the module-only finding was not listed"; fails=$((fails + 1)); }
grep -q "GO-2026-2222" "$tmp/out" || { echo "FAIL the package-only finding was not listed"; fails=$((fails + 1)); }
run security/testdata/govulncheck-reachable.json; want "a call trace into Ambit fails" 1
grep -q "GO-2026-3333" "$tmp/out" || { echo "FAIL the reachable finding was not named"; fails=$((fails + 1)); }
run security/testdata/govulncheck-other-module-call.json; want "a call trace between other modules does not fail" 0
[[ $fails == 0 ]] && echo "PASS govulncheck-gate_test" || exit 1
