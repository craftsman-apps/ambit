#!/usr/bin/env bash
# Tests codeql-gate.py: an open CodeQL alert of Critical, High or Medium severity fails the gate, Low alerts and no alert pass,
# an alert of another tool does not count, a list that is missing or malformed fails, and an empty list of alerts passes only with a
# CodeQL analysis (without an error) of the tagged commit or of main within the last 7 days.
set -euo pipefail
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
fail() { echo "FAIL: $*"; exit 1; }
SHA=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
OTHER=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
NOW=2026-12-21T12:00:00Z
# a fresh analysis of main, for the tests of the alerts
printf '[{"tool":{"name":"CodeQL"},"ref":"refs/heads/main","commit_sha":"%s","created_at":"2026-12-21T01:00:00Z","error":""}]' "$OTHER" > "$tmp/fresh.json"
gate() { python3 -I .github/scripts/codeql-gate.py "$1" "${2:-$tmp/fresh.json}" "${3:-$SHA}" --now "$NOW" 2>&1; }

for level in critical high medium; do
  printf '[{"rule":{"security_severity_level":"%s","severity":"warning"},"tool":{"name":"CodeQL"}}]' "$level" > "$tmp/a.json"
  if out=$(gate "$tmp/a.json"); then fail "an open $level alert must fail the gate"; fi
  [[ "$out" == *"stops the release"* ]] || fail "the $level message: $out"
done
echo "ok   an open Critical, High or Medium CodeQL alert fails the gate"

echo '[]' > "$tmp/none.json"
gate "$tmp/none.json" | grep -q 'CodeQL alerts: pass' || fail "no alert must pass"
printf '[{"rule":{"security_severity_level":"low"},"tool":{"name":"CodeQL"}},{"rule":{"security_severity_level":"low"},"tool":{"name":"CodeQL"}}]' > "$tmp/low.json"
gate "$tmp/low.json" | grep -q 'CodeQL alerts: warn' || fail "Low alerts must only warn"
printf '[{"rule":{"security_severity_level":"critical"},"tool":{"name":"Scorecard"}}]' > "$tmp/other.json"
gate "$tmp/other.json" | grep -q 'CodeQL alerts: pass' || fail "an alert of another tool must not count"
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
rc=0; python3 -I .github/scripts/codeql-gate.py "$tmp/none.json" "$tmp/fresh.json" main >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] || fail "a commit that is not a full ID is a usage error (exit 2), got $rc"
echo "ok   a missing or unreadable list fails the gate (fail closed)"

# an empty list of alerts passes only with a recent CodeQL analysis
check_analysis() { # <name> <expected: pass|fail> <json>
  printf '%s' "$3" > "$tmp/an.json"
  if out=$(gate "$tmp/none.json" "$tmp/an.json"); then got=pass; else got=fail; fi
  [ "$got" = "$2" ] || fail "$1: expected $2, got $got: $out"
}
check_analysis "an analysis of main from 11 hours ago" pass '[{"tool":{"name":"CodeQL"},"ref":"refs/heads/main","commit_sha":"'$OTHER'","created_at":"2026-12-21T01:00:00Z","error":""}]'
check_analysis "an analysis of main 6 days ago" pass '[{"tool":{"name":"CodeQL"},"ref":"refs/heads/main","commit_sha":"'$OTHER'","created_at":"2026-12-15T13:00:00Z","error":""}]'
check_analysis "an analysis of main 8 days ago" fail '[{"tool":{"name":"CodeQL"},"ref":"refs/heads/main","commit_sha":"'$OTHER'","created_at":"2026-12-13T11:00:00Z","error":""}]'
check_analysis "an old analysis of the tagged commit" pass '[{"tool":{"name":"CodeQL"},"ref":"refs/heads/release-0.9","commit_sha":"'$SHA'","created_at":"2026-10-01T00:00:00Z","error":""}]'
check_analysis "a fresh analysis of another branch and another commit" fail '[{"tool":{"name":"CodeQL"},"ref":"refs/heads/release-0.9","commit_sha":"'$OTHER'","created_at":"2026-12-21T01:00:00Z","error":""}]'
check_analysis "a fresh analysis of main with an error" fail '[{"tool":{"name":"CodeQL"},"ref":"refs/heads/main","commit_sha":"'$OTHER'","created_at":"2026-12-21T01:00:00Z","error":"out of memory"}]'
check_analysis "a fresh analysis of another tool" fail '[{"tool":{"name":"Scorecard"},"ref":"refs/heads/main","commit_sha":"'$OTHER'","created_at":"2026-12-21T01:00:00Z","error":""}]'
check_analysis "an analysis in the future" fail '[{"tool":{"name":"CodeQL"},"ref":"refs/heads/main","commit_sha":"'$OTHER'","created_at":"2027-01-21T01:00:00Z","error":""}]'
check_analysis "no analysis at all" fail '[]'
check_analysis "entries that are not analyses" fail '[null, 1, {"tool":null}, {"tool":{"name":"CodeQL"},"ref":"refs/heads/main","created_at":"yesterday"}]'
check_analysis "a list of analyses that is not a list" fail '{"a":1}'
if gate "$tmp/none.json" "$tmp/missing-analyses.json" >/dev/null; then fail "a missing list of analyses must fail the gate"; fi
echo "ok   an empty list of alerts passes only with a CodeQL analysis of the tagged commit, or of main within 7 days, without an error"
echo "PASS codeql-gate_test"
