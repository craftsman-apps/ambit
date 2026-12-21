#!/usr/bin/env bash
# Tests codeql-gate.py: an open CodeQL alert of Critical, High or Medium severity fails the gate, Low alerts and no alert pass,
# an alert of another tool (Scorecard) does not count, and a list that is missing or not a JSON list fails.
set -euo pipefail
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
fail() { echo "FAIL: $*"; exit 1; }
gate() { python3 -I .github/scripts/codeql-gate.py "$@" 2>&1; }

for level in critical high medium; do
  printf '[{"rule":{"security_severity_level":"%s","severity":"warning"},"tool":{"name":"CodeQL"}}]' "$level" > "$tmp/a.json"
  if out=$(gate "$tmp/a.json"); then fail "an open $level alert must fail the gate"; fi
  [[ "$out" == *"stops the release"* ]] || fail "the $level message: $out"
done
echo "ok   an open Critical, High or Medium CodeQL alert fails the gate"

echo '[]' > "$tmp/none.json"
gate "$tmp/none.json" | grep -q 'CodeQL: pass' || fail "no alert must pass"
printf '[{"rule":{"security_severity_level":"low"},"tool":{"name":"CodeQL"}},{"rule":{"security_severity_level":"low"},"tool":{"name":"CodeQL"}}]' > "$tmp/low.json"
gate "$tmp/low.json" | grep -q 'CodeQL: warn' || fail "Low alerts must only warn"
printf '[{"rule":{"security_severity_level":"critical"},"tool":{"name":"Scorecard"}}]' > "$tmp/other.json"
gate "$tmp/other.json" | grep -q 'CodeQL: pass' || fail "an alert of another tool must not count"
echo "ok   no alert and Low alerts pass; an alert of another tool does not count"

if gate "$tmp/missing.json" >/dev/null; then fail "a missing list must fail the gate"; fi
echo '{"not":"a list"}' > "$tmp/obj.json"
if gate "$tmp/obj.json" >/dev/null; then fail "a list that is not a JSON list must fail the gate"; fi
echo 'not json' > "$tmp/bad.json"
if gate "$tmp/bad.json" >/dev/null; then fail "unreadable JSON must fail the gate"; fi
for odd in '[null]' '[[{}]]' '[{}]' '[1]' '[{"rule":"x"}]'; do
  echo "$odd" > "$tmp/odd.json"
  if gate "$tmp/odd.json" >/dev/null; then fail "an entry that is not an alert ($odd) must fail the gate"; fi
done
rc=0; python3 -I .github/scripts/codeql-gate.py >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] || fail "no argument is a usage error (exit 2), got $rc"
echo "ok   a missing or unreadable list fails the gate (fail closed)"
echo "PASS codeql-gate_test"
