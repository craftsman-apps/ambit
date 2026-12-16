#!/usr/bin/env bash
# Tests the govulncheck gate with recorded JSON (security/testdata): a call trace into Ambit's
# code fails; module-only and package-only findings are listed and pass; an empty, broken or
# invalid-config stream fails.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
gate=.github/scripts/govulncheck-gate.py
module_only=security/testdata/govulncheck-module-only.json
reachable=security/testdata/govulncheck-reachable.json
other_call=security/testdata/govulncheck-other-module-call.json
package_and_module=security/testdata/govulncheck-package-and-module.json

printf '' > "$tmp/empty.json"
printf '{"config": {"protocol_version": "v1.0.0", "scanner_name": "something-else"}}\n' > "$tmp/bad-config.json"
printf '{not json\n' > "$tmp/broken.json"

run() { python3 "$gate" --module github.com/craftsman-apps/ambit "$1" > "$tmp/out" 2>&1; }
want() {
  local rc=$?
  if [ "$rc" = "$2" ]; then echo "ok   $1"; else echo "FAIL $1: exit $rc, want $2"; cat "$tmp/out"; fails=$((fails + 1)); fi
}

run "$module_only"; want "module-only and package-only findings pass" 0
grep -q "module-only finding (not failed): GO-2026-1111" "$tmp/out" || { echo "FAIL the module-only finding was not listed"; fails=$((fails + 1)); }
grep -q "GO-2026-2222" "$tmp/out" || { echo "FAIL the package-only finding was not listed"; fails=$((fails + 1)); }
run "$reachable"; want "a call trace into Ambit fails" 1
grep -q "GO-2026-3333" "$tmp/out" || { echo "FAIL the reachable finding was not named"; fails=$((fails + 1)); }
run "$other_call"; want "a call trace between other modules does not fail" 0
run "$package_and_module"; want "an advisory found at both package and module levels passes with package evidence" 0
grep -q "package-only finding (not failed): GO-2026-4444" "$tmp/out" || { echo "FAIL the package+module advisory was not classified package-only"; fails=$((fails + 1)); }
if grep -q "module-only finding (not failed): GO-2026-4444" "$tmp/out"; then echo "FAIL the package+module advisory was also counted module-only"; fails=$((fails + 1)); fi
for bad in empty bad-config broken; do
  run "$tmp/$bad.json"; want "an invalid govulncheck stream fails ($bad)" 1
done

[[ $fails == 0 ]] && echo "PASS govulncheck-gate_test" || exit 1
