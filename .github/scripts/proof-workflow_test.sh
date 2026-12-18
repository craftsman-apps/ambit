#!/usr/bin/env bash
# The step order of the measure job of release-proof.yml (the comparison of two releases is fair): see proof-workflow_test.py.
set -euo pipefail
cd "$(dirname "$0")/../.." || exit 1
python3 -I .github/scripts/proof-workflow_test.py .github/workflows/release-proof.yml
# The test must fail on the old order: the candidate measured on a second cluster after the contracts.
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
python3 -I - .github/workflows/release-proof.yml "$tmp/old.yml" <<'PY'
import sys
t = open(sys.argv[1]).read()
# swap the candidate bench and contracts steps: the candidate is measured after the contracts
a = t.index('      - name: "Candidate: test/bench.sh"'); b = t.index("      - name: Pod Security restricted")
bench = t[a:b]
t = t[:a] + t[b:]
c = t.index("      - name: The attack records of the contracts run")
t = t[:c] + bench + t[c:]
open(sys.argv[2], "w").write(t)
PY
if python3 -I .github/scripts/proof-workflow_test.py "$tmp/old.yml" 2>"$tmp/err"; then echo "FAIL: a candidate bench after the contracts must fail the test"; exit 1; fi
grep -q "not in this order" "$tmp/err" || { echo "FAIL: the order problem is not named"; cat "$tmp/err"; exit 1; }
echo "ok   a candidate bench that comes after the contracts is refused"
python3 -I - .github/workflows/release-proof.yml "$tmp/nosettle.yml" <<'PY'
import sys
t = open(sys.argv[1]).read()
i = t.rindex("          SETTLE: ${{ env.BENCH_SETTLE }}\n")
open(sys.argv[2], "w").write(t[:i] + t[i + len("          SETTLE: ${{ env.BENCH_SETTLE }}\n"):])
PY
if python3 -I .github/scripts/proof-workflow_test.py "$tmp/nosettle.yml" 2>"$tmp/err"; then echo "FAIL: a bench without SETTLE must fail the test"; exit 1; fi
grep -q "must set SETTLE" "$tmp/err" || { echo "FAIL: the missing SETTLE is not named"; cat "$tmp/err"; exit 1; }
echo "ok   a candidate bench without the same SETTLE is refused"
# The gate must be required: without it, a full run does not check the preset gate; with a failure swallowed, it cannot fail the run.
python3 -I - .github/workflows/release-proof.yml "$tmp/nogate.yml" "$tmp/swallow.yml" "$tmp/always.yml" <<'PY'
import sys
t = open(sys.argv[1]).read()
a = t.index("      - uses: actions/setup-go@"); b = t.index("  measure:\n")
open(sys.argv[2], "w").write(t[:a] + "\n" + t[b:])
open(sys.argv[3], "w").write(t.replace('          exit "$status"\n', "          exit 0\n", 1).replace("        id: preset_gate\n", "        id: preset_gate\n        continue-on-error: true\n", 1))
open(sys.argv[4], "w").write(t.replace("        id: preset_gate\n        if: ${{ !inputs.measure_only }}\n", "        id: preset_gate\n", 1))
PY
for v in nogate:"preset_gate" swallow:"failed gate fails its step" always:"skipped in a measure-only run"; do
  f=${v%%:*}; msg=${v#*:}
  if python3 -I .github/scripts/proof-workflow_test.py "$tmp/$f.yml" 2>"$tmp/err"; then echo "FAIL: $f must fail the test"; exit 1; fi
  grep -q "$msg" "$tmp/err" || { echo "FAIL: $f: '$msg' is not named"; cat "$tmp/err"; exit 1; }
  echo "ok   $f is refused"
done
echo "PASS proof-workflow_test"
