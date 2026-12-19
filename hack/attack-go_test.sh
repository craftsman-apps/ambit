#!/usr/bin/env bash
# Tests for hack/attack-go.sh with a fake `go test -json`: a pass writes pass records; a failing test writes fail
# records and still exits 0 and prints the failed test's output; a skip, a missing test event and a package that fails
# before the test are not_run (no record) and exit 1; a package that fails after named pass events, or exits nonzero
# with a truncated event stream, is an infrastructure failure (the otherwise-passing checks are unconfirmed not_run,
# no records, exit 1); a build failure, a package failure and an interrupted test print their output, and an early
# non-JSON Go error is printed. The fake emits the same JSON shape as `go test -json` (`Time` first for test events,
# text in an `output` event's `Output` field, build events with ImportPath and no Time).
# No Go build, cluster or network.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin"
cat > "$work/bin/go" <<'PY'
#!/usr/bin/env python3
import json, os, re, sys
args = sys.argv[1:]
if not args or args[0] != "test":
    sys.exit(2)
pat = next((args[i + 1] for i, a in enumerate(args) if a == "-run"), "")
pkg = args[-1]
m = re.match(r"^\^?\((.*)\)\$?$", pat)
tests = [t for t in (m.group(1).split("|") if m else []) if t]
mode = os.environ.get("FAKE_GO_MODE", "pass")
def ev(**kw): print(json.dumps({"Time": "2026-12-18T00:00:00Z", **kw}), flush=True)
def bev(**kw): print(json.dumps(kw), flush=True)
if mode == "earlyfail":
    print("go: cannot load module: network unreachable", file=sys.stderr)
    sys.exit(1)
if mode == "buildfail":
    bev(Action="build-output", ImportPath=pkg, Output="# "+pkg+"\n")
    bev(Action="build-output", ImportPath=pkg, Output="pkg/x.go:1: compile error: boom\n")
    bev(Action="build-fail", ImportPath=pkg)
    sys.exit(1)
if mode == "interrupted":
    ev(Action="run", Package=pkg, Test=tests[0])
    ev(Action="output", Package=pkg, Test=tests[0], Output="    interrupted_test.go:7: still running when killed\n")
    sys.exit(1)
for i, t in enumerate(tests):
    ev(Action="run", Package=pkg, Test=t)
    if mode == "skip":
        ev(Action="skip", Package=pkg, Test=t)
    elif mode == "testfail" and i == 0:
        ev(Action="output", Package=pkg, Test=t, Output="    failing_test.go:12: boom: the test failed\n")
        ev(Action="fail", Package=pkg, Test=t)
    elif mode in ("pass", "testfail", "pkgfail", "truncated"):
        ev(Action="pass", Package=pkg, Test=t)
if mode == "truncated":
    sys.exit(1)
if mode == "pkgfail":
    ev(Action="output", Package=pkg, Output="TestMain: envtest start failed\n")
if mode in ("testfail", "pkgfail"):
    ev(Action="fail", Package=pkg)
    sys.exit(1)
ev(Action="pass", Package=pkg)
PY
chmod +x "$work/bin/go"
check() { # check MODE EXPECT-RC RECORDS LINES...
  local mode=$1 want_rc=$2 want_records=$3; shift 3
  local dir="$work/$mode" rc=0
  FAKE_GO_MODE=$mode PATH="$work/bin:$PATH" AMBIT_ATTACK_DIR="$dir" AMBIT_ATTACK_JOB=go \
    hack/attack-go.sh > "$dir.out" 2> "$dir.err" || rc=$?
  [[ "$rc" == "$want_rc" ]] || { echo "FAIL $mode: exit $rc, want $want_rc"; cat "$dir.out"; cat "$dir.err"; exit 1; }
  local got=0
  [[ ! -f "$dir/go.jsonl" ]] || got=$(wc -l < "$dir/go.jsonl" | tr -d ' ')
  [[ "$got" == "$want_records" ]] || { echo "FAIL $mode: $got records, want $want_records"; cat "$dir/go.jsonl" 2>/dev/null || true; cat "$dir.out"; exit 1; }
  for line in "$@"; do
    grep -qF -- "$line" "$dir.out" "$dir.err" || { echo "FAIL $mode: output lacks '$line'"; cat "$dir.out"; cat "$dir.err"; exit 1; }
  done
}
check pass 0 13 'PASS internal/console/refusals_test.go:TestConsoleSignInRefusesUnverifiedEmail [AT-GHSA-wqw4-cmw2-g78w]' \
  'attack-go: 13 passed, 0 failed, 0 not run'
python3 - "$work/pass/go.jsonl" <<'PY'
import json, sys
rows = [json.loads(l) for l in open(sys.argv[1])]
assert len(rows) == 13 and all(r["result"] == "pass" and r["job"] == "go" and ":" in r["where"] for r in rows), rows
assert {r["id"] for r in rows} >= {"AT-GHSA-r4pq-3g2r-gp85", "AT-GHSA-46c8-45qm-6q57"}
PY
check testfail 0 13 'FAIL internal/console/accesslog_base_admission_envtest_test.go:TestAdmissionFencesAccessLogBase [AT-GHSA-46c8-45qm-6q57] (the test failed)' \
  'boom: the test failed' 'attack-go: 10 passed, 3 failed, 0 not run'
grep -qF 'boom: the test failed' "$work/testfail.err" || { echo "FAIL testfail: error text not on stderr"; cat "$work/testfail.err"; exit 1; }
check skip 1 0 'NOT RUN internal/console/refusals_test.go:TestConsoleSignInRefusesUnverifiedEmail [AT-GHSA-wqw4-cmw2-g78w] (skipped (envtest binaries missing? set KUBEBUILDER_ASSETS))' \
  'attack-go: 0 passed, 0 failed, 13 not run'
check missing 1 0 'NOT RUN internal/console/refusals_test.go:TestConsoleSignInRefusesUnverifiedEmail [AT-GHSA-wqw4-cmw2-g78w] (not run (build error or test missing))' \
  'attack-go: 0 passed, 0 failed, 13 not run'
check buildfail 1 0 'NOT RUN internal/console/refusals_test.go:TestConsoleSignInRefusesUnverifiedEmail [AT-GHSA-wqw4-cmw2-g78w] (the package failed before the test ran (build error or missing test))' \
  'compile error: boom' 'attack-go: package infrastructure failure'
grep -qF 'compile error: boom' "$work/buildfail.err" || { echo "FAIL buildfail: output not on stderr"; cat "$work/buildfail.err"; exit 1; }
check pkgfail 1 0 'NOT RUN internal/console/refusals_test.go:TestConsoleSignInRefusesUnverifiedEmail [AT-GHSA-wqw4-cmw2-g78w] (the package failed after the test passed)' \
  'TestMain: envtest start failed' 'attack-go: 0 passed, 0 failed, 13 not run' 'attack-go: package infrastructure failure'
grep -qF 'TestMain: envtest start failed' "$work/pkgfail.err" || { echo "FAIL pkgfail: output not on stderr"; cat "$work/pkgfail.err"; exit 1; }
[[ ! -s "$work/pkgfail/go.jsonl" ]] || { echo "FAIL pkgfail: unexpected records"; cat "$work/pkgfail/go.jsonl"; exit 1; }
check earlyfail 1 0 'NOT RUN internal/console/refusals_test.go:TestConsoleSignInRefusesUnverifiedEmail [AT-GHSA-wqw4-cmw2-g78w] (the package failed before the test ran (build error or missing test))' \
  'go: cannot load module: network unreachable' 'attack-go: package infrastructure failure'
grep -qF 'go: cannot load module: network unreachable' "$work/earlyfail.err" || { echo "FAIL earlyfail: output not on stderr"; cat "$work/earlyfail.err"; exit 1; }
check interrupted 1 0 'NOT RUN internal/console/refusals_test.go:TestConsoleSignInRefusesUnverifiedEmail [AT-GHSA-wqw4-cmw2-g78w] (the package failed before the test ran (build error or missing test))' \
  'interrupted_test.go:7: still running when killed' 'attack-go: 0 passed, 0 failed, 13 not run' 'attack-go: package infrastructure failure'
grep -qF 'interrupted_test.go:7: still running when killed' "$work/interrupted.err" || { echo "FAIL interrupted: output not on stderr"; cat "$work/interrupted.err"; exit 1; }
check truncated 1 0 'NOT RUN internal/console/refusals_test.go:TestConsoleSignInRefusesUnverifiedEmail [AT-GHSA-wqw4-cmw2-g78w] (the package exited nonzero after the test passed)' \
  'attack-go: 0 passed, 0 failed, 13 not run' 'attack-go: package infrastructure failure'
[[ ! -s "$work/truncated/go.jsonl" ]] || { echo "FAIL truncated: unexpected records"; cat "$work/truncated/go.jsonl"; exit 1; }
echo "PASS attack-go_test"
