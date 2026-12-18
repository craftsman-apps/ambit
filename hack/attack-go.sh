#!/usr/bin/env bash
# Run the Go tests named in test/attack/cases.json (where entries of the form file.go:TestName) with `go test -json` and
# write one JSON-Lines record per case and test to $AMBIT_ATTACK_DIR/<AMBIT_ATTACK_JOB or go>.jsonl:
#   {"id":"AT-...","where":"internal/controller/accesslog_base_test.go:TestName","result":"pass","job":"go"}
# A test that was skipped, never reported a result (for example an envtest test without KUBEBUILDER_ASSETS, or a build
# error), or whose package failed before/after it ran without failing itself, is not a pass: missing execution is printed
# as NOT RUN and gets no record (the join reports the case not_run), and a package infrastructure failure is an error.
# Without AMBIT_ATTACK_DIR the tests still run and their results are printed, but no file is written.
# The Output lines of every failing test and every build failure are printed to stderr (from the decoded `go test -json`
# events), so the job log shows the real error.
# Exits 0 when every named test produced a pass or fail record (a failing test is in the record); exits 1 when a named
# test did not run, a package infrastructure failure happened, or on a usage or registry error.
set -euo pipefail
cd "$(dirname "$0")/.."
ROOT=$PWD
CASES=$ROOT/test/attack/cases.json
out_dir=${AMBIT_ATTACK_DIR:-}
job=${AMBIT_ATTACK_JOB:-go}
[[ "$job" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || { echo "attack-go: invalid AMBIT_ATTACK_JOB '$job'" >&2; exit 1; }
[ -f "$CASES" ] || { echo "attack-go: missing $CASES" >&2; exit 1; }
command -v go >/dev/null || { echo "attack-go: go is not on PATH" >&2; exit 1; }

# specs: one line pkg<TAB>file<TAB>Test<TAB>case-id per named Go test. Groups are run per package below.
specs=$(python3 -I - "$CASES" <<'PY'
import json, os, re, sys
cases = json.load(open(sys.argv[1], encoding="utf-8")).get("cases", [])
go_re = re.compile(r"^(.+\.go):(Test[A-Za-z0-9_]+)$")
rows = []
for c in cases:
    cid = c.get("id", "")
    for w in c.get("where", []):
        m = go_re.match(w)
        if not m:
            continue
        f, test = m.group(1), m.group(2)
        if not f.endswith("_test.go"):
            print(f"attack-go: malformed Go test path {w!r} in case {cid}", file=sys.stderr)
            sys.exit(1)
        pkg = "./" + os.path.dirname(f)
        rows.append("\t".join([pkg, f, test, cid]))
print("\n".join(rows))
PY
) || exit 1
[ -n "$specs" ] || { echo "attack-go: cases.json names no Go tests" >&2; exit 1; }

if [ -n "$out_dir" ]; then
  mkdir -p "$out_dir" || exit 1
  out="$out_dir/$job.jsonl"
  : > "$out" || exit 1
else
  out=""
fi
work=$(mktemp -d) || exit 1
trap 'rm -rf "$work"' EXIT

# One run per package: every named test of that package in one `go test -json` call so TestMain and the package build
# run once. Each status line is: pkg<TAB>file<TAB>Test<TAB>case-id<TAB>result<TAB>note<TAB>infra, where result is pass,
# fail or not_run (not_run gets no JSONL record) and infra is 1 for a package infrastructure failure.
: > "$work/results"
idx=0
pkgs=$(printf '%s\n' "$specs" | cut -f1 | sort -u)
while IFS= read -r pkg; do
  [ -n "$pkg" ] || continue
  idx=$((idx + 1))
  tests=$(printf '%s\n' "$specs" | awk -F'\t' -v p="$pkg" '$1==p {print $3}' | sort -u | paste -sd'|' -)
  printf '%s\n' "$specs" | awk -F'\t' -v p="$pkg" '$1==p' > "$work/specs$idx"
  log="$work/pkg$idx.log"
  rc=0
  go test -json -count=1 -timeout 600s -run "^(${tests})\$" "$pkg" > "$log" 2>&1 || rc=$?
  python3 -I - "$log" "$rc" "$work/specs$idx" >> "$work/results" <<'PY'
import json, sys
log, rc = sys.argv[1], int(sys.argv[2])
actions = {}
package_failed = False
build_failed = False
outputs = []
plain = []
for line in open(log, encoding="utf-8", errors="replace"):
    raw = line.rstrip("\n")
    if not raw.startswith("{"):
        if raw.strip():
            plain.append(raw)
        continue
    try:
        ev = json.loads(raw)
    except ValueError:
        plain.append(raw)
        continue
    test = ev.get("Test")
    act = ev.get("Action")
    if act in ("output", "build-output") and isinstance(ev.get("Output"), str):
        outputs.append(ev)
    if act == "build-fail":
        build_failed = True
    if test and act in ("pass", "fail", "skip"):
        actions.setdefault(test, []).append(act)
    elif not test and act in ("fail", "build-fail"):
        package_failed = True
specs = []
for line in open(sys.argv[3], encoding="utf-8"):
    p = line.rstrip("\n").split("\t")
    if len(p) == 4:
        specs.append((p[0], p[1], p[2], p[3]))
named_test_fail = any("fail" in actions.get(t, []) for _, _, t, _ in specs)
failed_tests = {t for t, acts in actions.items() if "fail" in acts}
passed_tests = {t for t, acts in actions.items() if "pass" in acts and "fail" not in acts}
unclean = build_failed or package_failed or rc != 0
if failed_tests or unclean:
    for ev in outputs:
        t = ev.get("Test")
        if (t and (t in failed_tests or (unclean and t not in passed_tests))) or (not t and unclean):
            sys.stderr.write(ev["Output"])
    if unclean:
        for raw in plain:
            sys.stderr.write(raw + "\n")
for pkg, file, test, cid in specs:
    acts = actions.get(test, [])
    if "fail" in acts:
        result, note, infra = "fail", "the test failed", "0"
    elif "pass" in acts:
        if (rc != 0 or package_failed) and not named_test_fail:
            # An otherwise-passing check in an unclean package run is unconfirmed: no pass record, so its case is
            # not_run. The package event is not needed (a truncated stream with rc != 0 is the same unclean run).
            note = "the package failed after the test passed" if package_failed else "the package exited nonzero after the test passed"
            result, note, infra = "not_run", note, "1"
        else:
            result, note, infra = "pass", "", "0"
    elif "skip" in acts:
        result, note, infra = "not_run", "skipped (envtest binaries missing? set KUBEBUILDER_ASSETS)", "0"
    elif rc != 0:
        result, note, infra = "not_run", "the package failed before the test ran (build error or missing test)", "1"
    else:
        result, note, infra = "not_run", "not run (build error or test missing)", "0"
    print("\t".join([pkg, file, test, cid, result, note, infra]))
PY
done <<< "$pkgs"

npass=0; nfail=0; nnotrun=0; ninfra=0
while IFS=$'\t' read -r _pkg file test cid result note infra; do
  [ -n "$cid" ] || continue
  [[ "$infra" == 1 ]] && ninfra=$((ninfra + 1))
  where="$file:$test"
  if [ "$result" = pass ]; then
    echo "PASS $where [$cid]"
    npass=$((npass + 1))
  elif [ "$result" = fail ]; then
    [[ -n "$note" ]] && echo "FAIL $where [$cid] ($note)" || echo "FAIL $where [$cid]"
    nfail=$((nfail + 1))
  else
    echo "NOT RUN $where [$cid] ($note)"
    nnotrun=$((nnotrun + 1))
    continue
  fi
  if [ -n "$out" ]; then
    jq -cn --arg id "$cid" --arg where "$where" --arg result "$result" --arg job "$job" \
      '{id:$id,where:$where,result:$result,job:$job}' >> "$out" || exit 1
  fi
done < "$work/results"

if [ "$ninfra" -gt 0 ]; then
  echo "attack-go: package infrastructure failure ($ninfra named test(s) affected)" >&2
fi
echo "attack-go: $npass passed, $nfail failed, $nnotrun not run" >&2
[ -n "$out" ] && echo "wrote $out" >&2
[ "$nnotrun" -eq 0 ] && [ "$ninfra" -eq 0 ]
