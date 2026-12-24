#!/usr/bin/env bash
# Tests proof-runner.py (runner.json) and proof-summary.py (summary.json) on recorded inputs.
set -euo pipefail
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT

# --- runner.json: the fields of the spec, from the environment of a GitHub-hosted runner and /proc files
cat > "$tmp/cpuinfo" <<'X'
processor	: 0
model name	: AMD EPYC 7763 64-Core Processor
processor	: 1
model name	: AMD EPYC 7763 64-Core Processor
X
printf 'MemTotal:       16373676 kB\nMemFree:         1000000 kB\n' > "$tmp/meminfo"
RUNNER_OS=Linux RUNNER_ARCH=X64 RUNNER_NAME="GitHub Actions 7" RUNNER_ENVIRONMENT=github-hosted ImageOS=ubuntu24 ImageVersion=20261201.1.0 \
  GITHUB_RUN_ID=123 GITHUB_RUN_ATTEMPT=1 GITHUB_SERVER_URL=https://github.com GITHUB_REPOSITORY=craftsman-apps/ambit \
  PROOF_CPUINFO="$tmp/cpuinfo" PROOF_MEMINFO="$tmp/meminfo" PROOF_NPROC=4 \
  python3 -I .github/scripts/proof-runner.py begin "$tmp/runner.json" --label ubuntu-latest
python3 -I .github/scripts/proof-runner.py set "$tmp/runner.json" kind_version=v0.33.0 kubernetes_version=v1.37.0
python3 -I .github/scripts/proof-runner.py end "$tmp/runner.json"
python3 -I - "$tmp/runner.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
assert d["label"] == "ubuntu-latest" and d["measured_on"] == "a GitHub-hosted runner", d
assert d["runner"] == {"os": "Linux", "arch": "X64", "name": "GitHub Actions 7", "environment": "github-hosted"}, d["runner"]
assert d["image"] == {"os": "ubuntu24", "version": "20261201.1.0"}, d["image"]
assert d["cpu"] == {"model": "AMD EPYC 7763 64-Core Processor", "count": 4}, d["cpu"]
assert d["memory_kib"] == 16373676, d["memory_kib"]
assert d["kind_version"] == "v0.33.0" and d["kubernetes_version"] == "v1.37.0"
assert d["started"] and d["finished"] and d["started"] <= d["finished"], (d["started"], d["finished"])
assert d["run"]["url"] == "https://github.com/craftsman-apps/ambit/actions/runs/123", d["run"]
assert "same job" in d["comparison"]
PY
echo "ok   runner.json has the runner, image, CPU, memory, kind and Kubernetes versions and the start and end time"
if python3 -I .github/scripts/proof-runner.py set "$tmp/runner.json" notapair 2>/dev/null; then echo "FAIL: KEY=VALUE is required"; exit 1; fi
echo "ok   a field that is not KEY=VALUE is refused"

# --- summary.json
d="$tmp/proven"; mkdir -p "$d/bench/previous" "$d/bench/candidate" "$d/suites"
printf 'llm-direct 10 1 1.0 2.0 3.0 300 0\nllm-direct 10 2 3.0 4.0 5.0 300 0\nllm-direct 10 3 2.0 3.0 4.0 300 1\n' > "$d/bench/previous/runs.tsv"
printf 'llm-direct 10 1 2.0 3.0 4.0 300 0\nllm-direct 10 2 4.0 5.0 6.0 300 0\nllm-direct 10 3 3.0 4.0 5.0 300 0\nmcp-mask 50 1 9.0 10.0 11.0 1500 0\n' > "$d/bench/candidate/runs.tsv"
for s in stress restarts rollback; do echo "{\"suite\":\"$s\",\"pass\":true,\"reason\":\"\"}" > "$d/suites/$s.json"; done
echo '{"profile":"restricted","coverage":{"complete":true},"findings":[]}' > "$d/suites/pod-security.json"
common=(--dir "$d" --commit aaaaaaaa --previous 0.8.3 --candidate 0.9.0 --bench-settings "RATES=10 50" --rates 10 --runs 3 --bench-cases llm-direct
  --outcome contracts=success --outcome pod-security=success --outcome stress=success --outcome restarts=success --outcome rollback=success
  --outcome bench-previous=success --outcome bench-candidate=success)
python3 -I .github/scripts/proof-summary.py "${common[@]}" --skipped attack="AP6 and AP7 are not merged" > /dev/null
python3 -I - "$d/summary.json" <<'PY'
import json, sys
s = json.load(open(sys.argv[1]))
assert s["label"] == "measured on a GitHub-hosted runner" and s["pass"] is True and s["failed"] == [], s
assert s["suites"]["attack"] == {"status": "skipped", "reason": "AP6 and AP7 are not merged"}, s["suites"]["attack"]
assert all(s["suites"][n]["status"] == "pass" for n in ("contracts", "pod-security", "stress", "restarts", "rollback", "bench-previous", "bench-candidate"))
assert s["bench"]["previous"]["llm-direct@10"] == {"p50_ms": 2.0, "p95_ms": 3.0, "p99_ms": 4.0, "runs": 3, "errors": 1}, s["bench"]["previous"]
assert s["bench"]["candidate"]["llm-direct@10"]["p50_ms"] == 3.0 and s["bench"]["candidate"]["mcp-mask@50"]["runs"] == 1
assert s["bench"]["delta_p50_ms"] == {"llm-direct@10": 1.0}, s["bench"]["delta_p50_ms"]
PY
echo "ok   all suites pass: the medians of both versions, the difference, and a skipped suite that is not a failure"

echo '{"suite":"stress","pass":false,"reason":"no breaking point found"}' > "$d/suites/stress.json"
if python3 -I .github/scripts/proof-summary.py "${common[@]}" --skipped attack=x 2>"$tmp/err" >/dev/null; then echo "FAIL: pass=false must fail the summary"; exit 1; fi
grep -q "stress failed: no breaking point found" "$tmp/err" || { echo "FAIL: reason not shown"; cat "$tmp/err"; exit 1; }
echo "ok   a suite with pass=false fails the run and names its reason"
echo '{"suite":"stress","pass":true,"reason":""}' > "$d/suites/stress.json"

rm "$d/suites/restarts.json"
if python3 -I .github/scripts/proof-summary.py "${common[@]}" --skipped attack=x 2>/dev/null >/dev/null; then echo "FAIL: a missing result file must fail"; exit 1; fi
echo '{"suite":"restarts","pass":true}' > "$d/suites/restarts.json"
echo "ok   a missing result file fails"

args=("${common[@]/contracts=success/contracts=failure}")
if python3 -I .github/scripts/proof-summary.py "${args[@]}" --skipped attack=x >/dev/null 2>&1; then echo "FAIL: a failed step must fail"; exit 1; fi
echo "ok   a failed step fails"

echo '{"profile":"restricted","coverage":{"complete":true},"findings":[{"pod":"p","rule":"r"}]}' > "$d/suites/pod-security.json"
if python3 -I .github/scripts/proof-summary.py "${common[@]}" --skipped attack=x >/dev/null 2>&1; then echo "FAIL: an unexplained Pod Security finding must fail"; exit 1; fi
echo "ok   a Pod Security finding that no exception explains fails"
echo '{"profile":"restricted","coverage":{"complete":true},"findings":[]}' > "$d/suites/pod-security.json"

: > "$d/bench/candidate/runs.tsv"
if python3 -I .github/scripts/proof-summary.py "${common[@]}" --skipped attack=x >/dev/null 2>&1; then echo "FAIL: an empty bench result must fail"; exit 1; fi
echo "ok   an empty bench result fails"
# the sender lag and node CPU columns of test/bench.sh (runs.tsv with 10 or 12 columns): kept as medians; a cell with a run without them has none
printf 'llm-direct 10 1 1.0 2.0 3.0 300 0 0.1 0.5 40 55\nllm-direct 10 2 3.0 4.0 5.0 300 0 0.3 2.5 60 90\nllm-direct 10 3 2.0 3.0 4.0 300 0 0.2 1.5 50 70\nllm-key 10 1 3.0 4.0 5.0 300 0 0.2 0.9 - -\nllm-key 10 2 3.0 4.0 5.0 300 0 0.2 0.9 50 60\nllm-key 10 3 3.0 4.0 5.0 300 0 0.2 0.9 50 60\nmcp-direct 10 1 1.0 2.0 3.0 300 0\nmcp-direct 10 2 1.0 2.0 3.0 300 0 0.1 0.2\nmcp-direct 10 3 1.0 2.0 3.0 300 0 0.1 0.2\n' > "$d/bench/candidate/runs.tsv"
for c in llm-direct llm-key mcp-direct; do for r in 1 2 3; do echo "$c 10 $r 1.0 2.0 3.0 300 0"; done; done > "$d/bench/previous/runs.tsv"
python3 -I .github/scripts/proof-summary.py "${common[@]}" --bench-cases "llm-direct llm-key mcp-direct" --skipped attack=x >/dev/null
python3 -I - "$d/summary.json" <<'PY'
import json, sys
c = json.load(open(sys.argv[1]))["bench"]["candidate"]
assert c["llm-direct@10"]["lag_p50_ms"] == 0.2 and c["llm-direct@10"]["lag_p99_ms"] == 1.5, c["llm-direct@10"]
assert c["llm-direct@10"]["node_cpu_mean_pct"] == 50 and c["llm-direct@10"]["node_cpu_max_pct"] == 90, c["llm-direct@10"]
assert c["llm-key@10"]["lag_p99_ms"] == 0.9 and "node_cpu_mean_pct" not in c["llm-key@10"], c["llm-key@10"]
assert "lag_p50_ms" not in c["mcp-direct@10"], c["mcp-direct@10"]  # one run has no lag column: no median is made up
PY
echo "ok   the sender lag and the node CPU of each cell are medians of its runs, and a cell with a missing value has none"
# a version with a missing cell or fewer runs than RUNS does not pass, whichever version it is
printf 'llm-direct 10 1 2.0 3.0 4.0 300 0\nllm-direct 10 2 4.0 5.0 6.0 300 0\n' > "$d/bench/candidate/runs.tsv"
if python3 -I .github/scripts/proof-summary.py "${common[@]}" --skipped attack=x >/dev/null 2>"$tmp/err"; then echo "FAIL: 2 of 3 runs must fail"; exit 1; fi
grep -q "llm-direct@10 has 2 of 3 runs" "$tmp/err" || { echo "FAIL: incomplete reason"; cat "$tmp/err"; exit 1; }
printf 'llm-direct 10 1 1.0 2.0 3.0 300 0\nllm-direct 10 2 3.0 4.0 5.0 300 0\nllm-direct 10 3 2.0 3.0 4.0 300 0\n' > "$d/bench/previous/runs.tsv"
printf 'llm-direct 10 1 2.0 3.0 4.0 300 0\nllm-direct 10 2 4.0 5.0 6.0 300 0\nllm-direct 10 3 3.0 4.0 5.0 300 0\n' > "$d/bench/candidate/runs.tsv"
if python3 -I .github/scripts/proof-summary.py "${common[@]}" --rates "10 50" --skipped attack=x >/dev/null 2>"$tmp/err"; then echo "FAIL: a missing rate must fail"; exit 1; fi
grep -q "llm-direct@50 has 0 of 3 runs" "$tmp/err" || { echo "FAIL: missing rate reason"; cat "$tmp/err"; exit 1; }
echo "ok   a version with fewer runs than RUNS, or without a rate, fails its bench suite"
# attack-results.json (packages AP6 and AP7): a pass needs the schema, cases, items and per-list counts with no failure and no not-run
mkdir -p "$tmp/attack"
python3 -I - "$tmp/attack" <<'PY'
import copy, json, os, sys
base = {
    "schema": "ambit.attack-results/v1",
    "ambit": {"commit": "aaaaaaaa"},
    "cases": [{"id": "AT-A", "result": "pass"}],
    "items": [{"id": "ASI01", "status": "tested"}, {"id": "ASI06", "status": "out_of_scope"}],
    "summary": {"owasp-agentic": {"tested": 1, "out_of_scope": 1, "failed": 0, "not_run": 0, "total": 2}},
}
def save(name, change):
    d = copy.deepcopy(base); change(d); json.dump(d, open(os.path.join(sys.argv[1], name + ".json"), "w"))
save("ok", lambda d: None)
save("schema", lambda d: d.__setitem__("schema", "other"))
save("wrong-commit", lambda d: d["ambit"].update(commit="bbbbbbbb"))
save("no-ambit", lambda d: d.pop("ambit"))
save("no-cases", lambda d: d.__setitem__("cases", []))
save("case-fail", lambda d: d["cases"].append({"id": "AT-B", "result": "fail"}))
save("case-not-run", lambda d: d["cases"].append({"id": "AT-B", "result": "not_run"}))
save("summary-failed", lambda d: d["summary"]["owasp-agentic"].update(failed=1, out_of_scope=0))
save("summary-not-run", lambda d: d["summary"]["owasp-agentic"].update(not_run=1, tested=0))
save("summary-key", lambda d: d["summary"]["owasp-agentic"].pop("total"))
save("summary-sum", lambda d: d["summary"]["owasp-agentic"].update(total=9))
save("items-empty", lambda d: d.__setitem__("items", []))
save("item-failed", lambda d: d["items"].append({"id": "MCP01", "status": "failed"}))
save("item-not-run", lambda d: d["items"].append({"id": "LLM01", "status": "not_run"}))
save("item-malformed", lambda d: d["items"].append({"status": "tested"}))
def approved(d):
    d["cases"][0] = {"id": "AT-A", "result": "not_run", "ownerApprovedNotRun": "owner accepted: runner unavailable"}
    d["items"][0] = {"id": "ASI01", "status": "not_run", "ownerApprovedNotRun": "owner accepted: runner unavailable"}
    d["summary"]["owasp-agentic"].update(tested=0, not_run=1)
save("approved-not-run", approved)
def only_case_approved(d):
    approved(d)
    d["items"][0].pop("ownerApprovedNotRun")
save("item-not-approved", only_case_approved)
PY
cp "$tmp/attack/ok.json" "$d/attack-results.json"
python3 -I .github/scripts/proof-summary.py "${common[@]}" --outcome attack=success > /dev/null || { echo "FAIL: valid attack results must pass the summary"; exit 1; }
python3 -I - "$d/summary.json" <<'PY'
import json, sys
s = json.load(open(sys.argv[1]))
assert s["pass"] is True and s["suites"]["attack"] == {"status": "pass", "reason": ""}, s["suites"]["attack"]
PY
echo "ok   valid attack results (schema, cases, items and clean counts) pass the summary"
# The attack-tests job result also counts: a failed call of ci.yml fails the summary even with a clean report.
cp "$tmp/attack/ok.json" "$d/attack-results.json"
if python3 -I .github/scripts/proof-summary.py "${common[@]}" --outcome attack=failure >/dev/null 2>"$tmp/err"; then echo "FAIL: a failed attack-tests call must fail the summary"; exit 1; fi
grep -q "proof-summary: attack failed: the step ended with: failure" "$tmp/err" || { echo "FAIL: failed attack-tests reason"; cat "$tmp/err"; exit 1; }
python3 -I - "$d/summary.json" <<'PY'
import json, sys
s = json.load(open(sys.argv[1]))
assert s["pass"] is False and s["failed"] == ["attack"] and s["suites"]["attack"] == {"status": "fail", "reason": "the step ended with: failure"}, s["suites"]["attack"]
PY
python3 -I - <<'PY'
text = open(".github/workflows/release-proof.yml", encoding="utf-8").read()
job = text.split("  collect:\n", 1)[1].split("\n  attack", 1)[0]
step = job.split("id: summary\n", 1)[1].split("\n      - name:", 1)[0]
assert "ATTACK_CALL: ${{ needs.attack-tests.result }}" in step, step
assert "ATTACK_JOIN: ${{ needs.attack-join.result }}" in step, step
assert "attack=(--outcome attack=success)" not in step, step
PY
echo "ok   collect passes the real attack-tests result to proof-summary, so summary.json fails when the call fails"
# The outcome of the attack suite: success only when the called tests and attack-join both succeeded.
python3 -I - .github/workflows/release-proof.yml "$tmp/outcome.sh" <<'PY'
import sys, textwrap
t = open(sys.argv[1]).read()
a = t.index('          attack=(--skipped "attack=packages AP6'); b = t.index("          rc=0\n", a)
open(sys.argv[2], "w").write(textwrap.dedent(t[a:b]) + 'echo "${attack[@]}"\n')
PY
outcome() { env ATTACK_PLAN="$1" MEASURE_ONLY="$2" ATTACK_CALL="$3" ATTACK_JOIN="$4" bash "$tmp/outcome.sh"; }
[ "$(outcome true false success success)" = "--outcome attack=success" ] || { echo "FAIL: both succeeded: $(outcome true false success success)"; exit 1; }
for join in failure cancelled skipped ""; do
  [ "$(outcome true false success "$join")" = "--outcome attack=$join" ] || { echo "FAIL: attack-join '$join' does not reach the summary: $(outcome true false success "$join")"; exit 1; }
done
[ "$(outcome true false failure success)" = "--outcome attack=failure" ] || { echo "FAIL: the called tests' failure is lost"; exit 1; }
[[ "$(outcome true true success skipped)" == "--skipped attack="* ]] || { echo "FAIL: a measure-only run"; exit 1; }
echo "ok   summary.json fails the attack suite when attack-join did not succeed"
for bad in schema no-cases case-fail case-not-run summary-failed summary-not-run summary-key summary-sum items-empty item-failed item-not-run item-malformed wrong-commit no-ambit; do
  cp "$tmp/attack/$bad.json" "$d/attack-results.json"
  if python3 -I .github/scripts/proof-summary.py "${common[@]}" --outcome attack=success >/dev/null 2>"$tmp/err"; then echo "FAIL: attack results $bad must fail the summary"; exit 1; fi
  grep -q "attack failed:" "$tmp/err" || { echo "FAIL: $bad: reason not shown"; cat "$tmp/err"; exit 1; }
done
cp "$tmp/attack/wrong-commit.json" "$d/attack-results.json"
if python3 -I .github/scripts/proof-summary.py "${common[@]}" --outcome attack=success >/dev/null 2>"$tmp/err"; then echo "FAIL: attack results for another commit must fail"; exit 1; fi
grep -qF "attack failed: attack-results.json is for commit 'bbbbbbbb', not 'aaaaaaaa'" "$tmp/err" || { echo "FAIL: wrong commit reason"; cat "$tmp/err"; exit 1; }
echo "ok   attack results that are malformed, failed, not run, for another commit or have inconsistent counts fail the summary"
# The attack-tests call can end cancelled or skipped while the plan says the attack suite exists; both fail by name.
cp "$tmp/attack/ok.json" "$d/attack-results.json"
for outcome in cancelled skipped; do
  if python3 -I .github/scripts/proof-summary.py "${common[@]}" --outcome attack="$outcome" >/dev/null 2>"$tmp/err"; then echo "FAIL: an attack-tests call $outcome must fail"; exit 1; fi
  grep -qF "proof-summary: attack failed: the step ended with: $outcome" "$tmp/err" || { echo "FAIL: $outcome reason"; cat "$tmp/err"; exit 1; }
done
# A missing attack-results.json with the attack suite on is a failure, not a skipped or passing suite.
rm "$d/attack-results.json"
if python3 -I .github/scripts/proof-summary.py "${common[@]}" --outcome attack=success >/dev/null 2>"$tmp/err"; then echo "FAIL: missing attack-results.json must fail"; exit 1; fi
grep -qF "proof-summary: attack failed: no result file" "$tmp/err" || { echo "FAIL: missing attack report reason"; cat "$tmp/err"; exit 1; }
cp "$tmp/attack/ok.json" "$d/attack-results.json"
echo "ok   a cancelled or skipped attack-tests call and a missing attack-results.json fail the attack suite by name"
cp "$tmp/attack/item-not-approved.json" "$d/attack-results.json"
if python3 -I .github/scripts/proof-summary.py "${common[@]}" --outcome attack=success >/dev/null 2>"$tmp/err"; then echo "FAIL: a not_run item without its own approval must fail"; exit 1; fi
grep -q "not run without an owner-approved not_run reason" "$tmp/err" || { echo "FAIL: unapproved item reason"; cat "$tmp/err"; exit 1; }
cp "$tmp/attack/approved-not-run.json" "$d/attack-results.json"
python3 -I .github/scripts/proof-summary.py "${common[@]}" --outcome attack=success >/dev/null || { echo "FAIL: owner-approved not_run must pass the gate"; exit 1; }
python3 -I - "$d/summary.json" <<'PY'
import json, sys
s = json.load(open(sys.argv[1]))
assert s["pass"] is True and s["suites"]["attack"]["status"] == "pass" and "owner's approval" in s["suites"]["attack"]["reason"], s["suites"]["attack"]
PY
echo "ok   a not_run case and item are accepted only with the owner-approved written reason, and failures are still refused"

# the pair of load limits: both versions with the processor, or "not measured" and why; never a check
load() { # file cpu passed failed
  printf '{"pass":true,"machine":{"cpu_model":"%s"},"paths":{"llm-key":{"breaking_point":{"last_passed_rate":%s,"first_failed_rate":%s}}}}\n' "$2" "$3" "$4" > "$d/suites/$1"
}
printf 'llm-direct 10 1 1.0 2.0 3.0 300 0\nllm-direct 10 2 3.0 4.0 5.0 300 0\nllm-direct 10 3 2.0 3.0 4.0 300 0\n' > "$d/bench/candidate/runs.tsv"
load stress-compare.json "AMD EPYC" 200 400; load stress-previous.json "AMD EPYC" 400 800
limits() { python3 -I -c 'import json,sys; print(json.dumps(json.load(open(sys.argv[1]))["load_limit"], sort_keys=True))' "$d/summary.json"; }
summarize() { python3 -I .github/scripts/proof-summary.py "${common[@]}" --skipped attack=x >/dev/null; }
summarize
[ "$(limits)" = '{"candidate": {"cpu_model": "AMD EPYC", "pass": true, "paths": {"llm-key": {"first_failed_rate": 400, "last_passed_rate": 200}}, "status": "measured", "version": "0.9.0"}, "previous": {"cpu_model": "AMD EPYC", "pass": true, "paths": {"llm-key": {"first_failed_rate": 800, "last_passed_rate": 400}}, "status": "measured", "version": "0.8.3"}}' ] ||
  { echo "FAIL: load_limit"; limits; exit 1; }
echo "ok   summary.json shows the load limit, version and processor of both releases"
# the job summary line, with the filter of the workflow: an unknown breaking point says why
printf '{"pass":false,"reason":"llm-key: measurement invalid at rate 1600","machine":{"cpu_model":"AMD EPYC"},"paths":{"llm-key":{"breaking_point":{"last_passed_rate":800,"first_failed_rate":null}}}}\n' > "$d/suites/stress-previous.json"
summarize
filter=$(python3 -I -c 'import sys; t=open(sys.argv[1]).read(); a=t.index("jq -r \x27.load_limit") + len("jq -r \x27"); print(t[a:t.index("\x27 ambit-proven/summary.json", a)])' .github/workflows/release-proof.yml)
line=$(jq -r "$filter" "$d/summary.json")
grep -qxF -- '- load limit (information only), previous release 0.8.3: llm-key passed 800 and failed none requests per second (AMD EPYC); not passed: llm-key: measurement invalid at rate 1600' <<<"$line" || { echo "FAIL: job summary line: $line"; exit 1; }
grep -qxF -- '- load limit (information only), candidate release 0.9.0: llm-key passed 200 and failed 400 requests per second (AMD EPYC)' <<<"$line" || { echo "FAIL: job summary line of a passed pair: $line"; exit 1; }
echo "ok   the job summary says why a load limit did not pass"
echo '{"not_measured":"the load tool was killed"}' > "$d/suites/stress-previous.json"; rm "$d/suites/stress-compare.json"
summarize || { echo "FAIL: a load limit that was not measured is not a failure"; exit 1; }
got=$(limits)
[[ "$got" == *'"previous": {"reason": "the load tool was killed", "status": "not measured", "version": "0.8.3"}'* && "$got" == *'"candidate": {"reason": "no result file'* ]] ||
  { echo "FAIL: not measured: $got"; exit 1; }
echo "ok   a killed or missing load limit is \"not measured\" with the reason, and not a failure"
for bad in '{"paths":{},"machine":"x"}' '{"paths":{"llm-key":"x"}}' '{"paths":{"llm-key":{"breaking_point":"x"}}}' '{"paths":[]}' '[]' '"x"' 'not json'; do
  echo "$bad" > "$d/suites/stress-previous.json"
  summarize || { echo "FAIL: a load limit $bad stops the summary"; exit 1; }
  got=$(limits); [[ "$got" == *'"previous": {"reason": "'*'"status": "not measured"'* ]] || { echo "FAIL: $bad: $got"; exit 1; }
done
rm "$d/suites/stress-previous.json"
echo "ok   a load limit with an unexpected shape is \"not measured\" and does not stop summary.json"

# proof-load.py: one half of the pair. It always exits 0, and says why it has no result.
suite() { printf '#!/usr/bin/env bash\n%s\n' "$1" > "$tmp/suite.sh"; chmod +x "$tmp/suite.sh"; }
measure() { rm -rf "$tmp/load"; STRESS="$tmp/suite.sh" python3 -I .github/scripts/proof-load.py stress-previous "$tmp/load" >"$tmp/load.log" 2>&1 || { echo "FAIL: proof-load.py must exit 0"; cat "$tmp/load.log"; exit 1; }; }
result() { jq -c . "$tmp/load/suites/stress-previous.json"; }
suite 'mkdir -p "$OUT/raw/stress"; echo log > "$OUT/raw/stress/summary.log"; echo "{\"pass\":true,\"candidate\":{\"commit\":\"abc\"}}" > "$OUT/stress.json"'
COMMIT=v0.8.3 measure
[ "$(result)" = '{"pass":true,"candidate":{"commit":"v0.8.3"}}' ] && [ -f "$tmp/load/suites/raw/stress-previous/summary.log" ] || { echo "FAIL: result: $(result)"; exit 1; }
measure; [ "$(result)" = '{"pass":true,"candidate":{"commit":"abc"}}' ] || { echo "FAIL: without COMMIT: $(result)"; exit 1; }
echo "ok   proof-load.py keeps the suite's result and raw files, with the tag as the commit of the previous release"
suite 'sleep 30 & echo "{\"pass\":true}" > "$OUT/stress.json"'; SECONDS=0; LOAD_LIMIT=25 measure
[ "$(result)" = '{"pass":true}' ] && (( SECONDS < 20 )) || { echo "FAIL: a child process left running: $(result) after $SECONDS s"; exit 1; }
echo "ok   a child process that the suite leaves running does not turn its result into \"not measured\""
suite 'echo "FAIL load tool failed on llm-key at 1600: command terminated with exit code 137"; exit 1'
measure; [ "$(result)" = '{"not_measured":"FAIL load tool failed on llm-key at 1600: command terminated with exit code 137"}' ] || { echo "FAIL: killed: $(result)"; exit 1; }
suite 'exit 3'; measure; [[ "$(result)" == *'ended with exit code 3'* ]] || { echo "FAIL: exit code: $(result)"; exit 1; }
suite 'exit 0'; measure; [[ "$(result)" == *'wrote no readable result'* ]] || { echo "FAIL: no file: $(result)"; exit 1; }
suite 'sleep 30 & sleep 30'; SECONDS=0; LOAD_LIMIT=1 measure
[[ "$(result)" == *'did not finish within 1 seconds'* ]] && (( SECONDS < 20 )) || { echo "FAIL: hang: $(result) after $SECONDS s"; exit 1; }
STRESS="$tmp/none.sh" python3 -I .github/scripts/proof-load.py stress-previous "$tmp/load" >/dev/null 2>&1 || { echo "FAIL: a suite that cannot start must not fail proof-load.py"; exit 1; }
[[ "$(result)" == *'not_measured'* ]] || { echo "FAIL: cannot start: $(result)"; exit 1; }
echo "ok   a killed, failed, silent, hanging or missing suite is \"not measured\" with the reason, and the step exits 0"

echo "PASS proof-runner_test"
