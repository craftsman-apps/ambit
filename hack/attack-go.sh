#!/usr/bin/env bash
# Run the Go tests named in test/attack/cases.json (where entries of the form file.go:TestName) with `go test -json` and
# write one JSON-Lines record per case and test to $AMBIT_ATTACK_DIR/<AMBIT_ATTACK_JOB or go>.jsonl:
#   {"id":"AT-...","where":"internal/controller/accesslog_base_test.go:TestName","result":"pass","job":"go"}
# A test that is skipped (for example an envtest test without KUBEBUILDER_ASSETS) is not a pass: its record is fail.
# Without AMBIT_ATTACK_DIR the tests still run and their results are printed, but no file is written.
# Exits 0 when every named test ran and a record was written for it (a failing test is in the record); exits 1 on a
# usage or registry error (no Go tests named, malformed cases.json, cannot write the records file).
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
# run once. The results are parsed into $work/results: pkg<TAB>file<TAB>Test<TAB>case-id<TAB>result<TAB>note.
: > "$work/results"
pkgs=$(printf '%s\n' "$specs" | cut -f1 | sort -u)
while IFS= read -r pkg; do
  [ -n "$pkg" ] || continue
  tests=$(printf '%s\n' "$specs" | awk -F'\t' -v p="$pkg" '$1==p {print $3}' | sort -u | paste -sd'|' -)
  log="$work/$(printf '%s' "$pkg" | tr '/.' '__').log"
  rc=0
  go test -json -count=1 -timeout 600s -run "^(${tests})\$" "$pkg" > "$log" 2>&1 || rc=$?
  printf '%s\n' "$specs" | awk -F'\t' -v p="$pkg" '$1==p' | while IFS=$'\t' read -r _ file test cid; do
    python3 -I - "$log" "$test" <<'PY' > "$work/status"
import json, sys
log, test = sys.argv[1], sys.argv[2]
actions = []
text = []
for line in open(log, encoding="utf-8", errors="replace"):
    line = line.strip()
    if not line.startswith("{"):
        continue
    try:
        ev = json.loads(line)
    except ValueError:
        continue
    if ev.get("Test") == test and ev.get("Action") in ("pass", "fail", "skip"):
        actions.append(ev["Action"])
    if ev.get("Action") == "output" and ev.get("Test") == test:
        text.append(ev.get("Output", ""))
if "fail" in actions:
    print("fail\tthe test failed")
elif "pass" in actions:
    print("pass\t")
elif "skip" in actions:
    print("fail\tskipped (envtest binaries missing? set KUBEBUILDER_ASSETS)")
else:
    print("fail\tnot run (build error or test missing)")
PY
    status=$(cat "$work/status")
    printf '%s\t%s\t%s\t%s\t%s\n' "$pkg" "$file" "$test" "$cid" "$status" >> "$work/results"
  done
  if [ "$rc" -ne 0 ]; then
    # Show the failing test output once, for the job log (never on a clean pass).
    grep -E '^(--- FAIL|FAIL|panic:|# |\{"Action":"(fail|build-fail)")' "$log" | head -20 >&2 || true
  fi
done <<< "$pkgs"

npass=0; nfail=0
while IFS=$'\t' read -r _pkg file test cid result note; do
  [ -n "$cid" ] || continue
  where="$file:$test"
  suffix=""
  [[ "$note" != "" ]] && suffix=" ($note)"
  if [ "$result" = pass ]; then
    echo "PASS $where [$cid]"
    npass=$((npass + 1))
  else
    echo "FAIL $where [$cid]$suffix"
    nfail=$((nfail + 1))
  fi
  if [ -n "$out" ]; then
    jq -cn --arg id "$cid" --arg where "$where" --arg result "$result" --arg job "$job" \
      '{id:$id,where:$where,result:$result,job:$job}' >> "$out" || exit 1
  fi
done < "$work/results"

echo "attack-go: $npass passed, $nfail failed" >&2
[ -n "$out" ] && echo "wrote $out" >&2
exit 0
