#!/usr/bin/env bash
# The job `build` of ci.yml runs its quick checks (seconds each) before its slow ones (minutes each), so that a change that breaks a
# quick check fails after about 3 minutes and not after 11. This test keeps that order and checks that no check was dropped:
# every step named below exists once in the job, and every quick step is in front of every slow step.
set -uo pipefail
cd "$(dirname "$0")"
ci=../workflows/ci.yml
fails=0

steps() { # the names of the steps of the job build, one per line
  awk '/^  build:$/ {f=1; next} f && /^  [a-z-]+:$/ {exit} f && /^      - (name|uses): / {sub(/^      - (name|uses): /, ""); print}' "$ci"
}
list=$(steps)
n() { printf '%s\n' "$list" | grep -nxF -- "$1" | cut -d: -f1; } # line number of a step (none: empty)

quick=(
  "Preset versions bumped"
  "Generated CRDs and deepcopy code are up to date"
  "CRD files match the versions in Chart.yaml and the Makefile"
  "Versions script tests (recorded API answers, no network)"
  "Helm lint and deterministic render"
  "Alert rules (promtool unit tests)"
  "Collector hashes the session IDs (the chart's collector config, in its pinned image)"
  "Collector sends synchronous inserts and ClickHouse removes a repeated block (the chart's collector config, in its pinned image)"
  "Result compression saves tokens (offline tokenizer)"
)
slow=(
  "Go vet, unit and integration tests (envtest API server)"
  "Go tests on a real ClickHouse (Audit filters, outcome table, refusal reasons, capture counters, the collector's user)"
  "Chart rules (ambit-router shape and RBAC)"
  "OTLP export of the audit records (allow-list, TLS, dead and slow receiver; the chart's collector config, in its pinned image)"
)
# the steps that were in the job before the quick ones moved, and are still there
others=(
  "Front end type-check and build"
  "Front end unit tests and the e2e kubectl guard (node:test)"
  "npm packaging and Homebrew formula scripts (node:test)"
  "Chart image list (defaults and every component) resolves every image to a digest"
  "Release mode requires every image of the real chart to be pinned by digest"
  "govulncheck (reachable findings fail; module-only findings are listed)"
  "govulncheck JSON"
)

for s in "${quick[@]}" "${slow[@]}" "${others[@]}"; do
  c=$(n "$s" | grep -c .)
  if [ "$c" = 1 ]; then :; else echo "FAIL the step '$s' is in the build job $c times (want 1)"; fails=$((fails + 1)); fi
done
[ "$fails" = 0 ] && echo "ok   all ${#quick[@]} quick, ${#slow[@]} slow and ${#others[@]} other steps are in the build job, once each"

first_slow=999999
for s in "${slow[@]}"; do l=$(n "$s"); [ -n "$l" ] && [ "$l" -lt "$first_slow" ] && first_slow=$l; done
bad=0
for s in "${quick[@]}"; do
  l=$(n "$s")
  if [ -z "$l" ] || [ "$l" -ge "$first_slow" ]; then echo "FAIL the quick step '$s' is not in front of the slow steps"; bad=$((bad + 1)); fi
done
if [ "$bad" = 0 ]; then echo "ok   every quick step comes before the first slow step"; else fails=$((fails + bad)); fi

# the steps of the job build that are in no list above: a new step must be put in a list, so that its place is a decision
known=$(printf '%s\n' "${quick[@]}" "${slow[@]}" "${others[@]}")
# the setup actions are known by their first characters (the line has the pinned commit and the version)
unknown=""
while IFS= read -r s; do
  [ -n "$s" ] || continue
  case $s in
    actions/checkout@* | ./.github/actions/go | actions/setup-node@* | astral-sh/setup-uv@* | azure/setup-helm@*) continue ;;
    "Third-party chart dependencies and agentgateway images (cache)" | "Fetch them (cache miss)") continue ;;
  esac
  grep -qxF -- "$s" <<<"$known" || unknown="$unknown$s"$'\n'
done <<<"$list"
unknown=${unknown%$'\n'}
if [ -z "$unknown" ]; then echo "ok   no step of the build job is missing from the lists of this test"; else echo "FAIL steps of the build job in no list (add them to quick, slow or others in build-order_test.sh):"; printf '  %s\n' "$unknown"; fails=$((fails + 1)); fi

# a step without a name and without uses (an unnamed run step) is in no list: count the steps of the job
total=$(awk '/^  build:$/ {f=1; next} f && /^  [a-z-]+:$/ {exit} f && /^      - / {n++} END {print n + 0}' "$ci")
named=$(printf '%s\n' "$list" | grep -c .)
if [ "$total" = "$named" ]; then echo "ok   every step of the build job has a name or an action ($total steps)"; else echo "FAIL the build job has $total steps, $named with a name or an action"; fails=$((fails + 1)); fi

# a step that is turned off or replaced keeps its name: each quick step still runs its command and has no condition of its own
# (the preset step runs on pull requests and in the queue only, by design)
block() { # the lines of one step of the job build
  awk -v want="      - name: $1" '/^  build:$/ {f=1; next} f && /^  [a-z-]+:$/ {exit} f && /^      - / {p = ($0 == want)} f && p' "$ci"
}
cmd() { # cmd NAME SUBSTRING
  local b; b=$(block "$1")
  if grep -qF -- "$2" <<<"$b"; then :; else echo "FAIL the step '$1' does not run '$2'"; fails=$((fails + 1)); fi
  if [ "$1" != "Preset versions bumped" ] && grep -qE '^        (if|continue-on-error):' <<<"$b"; then echo "FAIL the step '$1' has its own if: or continue-on-error:"; fails=$((fails + 1)); fi
}
cmd "Preset versions bumped" "cmd/presetcheck lockcheck"
cmd "Generated CRDs and deepcopy code are up to date" "make generate"
cmd "Generated CRDs and deepcopy code are up to date" "git status --porcelain"
cmd "CRD files match the versions in Chart.yaml and the Makefile" ".github/scripts/crd-versions.sh"
cmd "Versions script tests (recorded API answers, no network)" "hack/versions_test.py"
cmd "Helm lint and deterministic render" "make lint"
cmd "Alert rules (promtool unit tests)" "test/alerts.sh"
cmd "Collector hashes the session IDs (the chart's collector config, in its pinned image)" "test/collector-session.sh"
cmd "Collector sends synchronous inserts and ClickHouse removes a repeated block (the chart's collector config, in its pinned image)" "test/collector-dedup.sh"
cmd "Result compression saves tokens (offline tokenizer)" "TestTokenRatios"
cmd "Go vet, unit and integration tests (envtest API server)" "go test -count=1 ./..."
cmd "Go tests on a real ClickHouse (Audit filters, outcome table, refusal reasons, capture counters, the collector's user)" "TestAuditFiltersAgainstClickHouse"
cmd "Chart rules (ambit-router shape and RBAC)" "test/chart.sh"
cmd "OTLP export of the audit records (allow-list, TLS, dead and slow receiver; the chart's collector config, in its pinned image)" "test/collector-export.sh"
[ "$fails" = 0 ] && echo "ok   the quick and slow steps run their commands, without a condition of their own"

[ "$fails" = 0 ] && echo "PASS build-order_test" || { echo "$fails failed"; exit 1; }
