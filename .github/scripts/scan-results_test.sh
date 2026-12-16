#!/usr/bin/env bash
# Tests scan-results-check.py and scan-result.py: one valid report per image and platform passes
# alongside real zero-finding Trivy reports (explicit empty Results and an omitted Results field),
# distinct recorded Kubescape render fixtures with expected resources; empty/malformed reports,
# a missing report, platform mismatch, missing expected Kubescape resources or an invalid
# framework fail; the final gate fails on a failed or skipped step or summary error.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

make_valid() { # make_valid DIR [trivy-fixture]
  local d=$1 fixture=${2:-security/testdata/trivy-no-results.json}
  local digest=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
  rm -rf "$d"; mkdir -p "$d/trivy" "$d/grype"
  cp "$fixture" "$d/trivy/01.json"
  cp security/testdata/govulncheck-module-only.json "$d/govulncheck.json"
  cp security/testdata/kubescape-default.json "$d/kubescape-default.json"
  cp security/testdata/kubescape-all.json "$d/kubescape-all.json"
  cp security/testdata/kubescape-expected-default.json "$d/kubescape-expected-default.json"
  cp security/testdata/kubescape-expected-all.json "$d/kubescape-expected-all.json"
  printf '%s\n' "ghcr.io/example/test@$digest" > "$d/images.txt"
  printf 'ghcr.io/example/test@%s\tlinux/amd64\t%s\n' "$digest" "$digest" > "$d/targets.txt"
  cat > "$d/grype/01.json" <<EOF
{"matches":[],"source":{"type":"image","target":{"userInput":"ghcr.io/example/test@$digest","repoDigests":["ghcr.io/example/test@$digest"],"architecture":"amd64","os":"linux"}},"descriptor":{"name":"grype","version":"0.122.1"}}
EOF
  printf '%s\n' '{"schemaVersion":1,"errors":[],"releaseExceptions":[],"warnings":[],"toolFailures":[],"tools":{}}' > "$d/scan-summary.json"
}

check_results() { # want-exit label dir
  python3 .github/scripts/scan-results-check.py --results-dir "$3" --targets-file "$3/targets.txt" --images-file "$3/images.txt" > "$tmp/out" 2>&1
  local rc=$?
  if [ "$rc" = "$1" ]; then echo "ok   $2"; else echo "FAIL $2: exit $rc, want $1"; cat "$tmp/out"; fails=$((fails + 1)); fi
}

make_valid "$tmp/v" security/testdata/trivy-no-results.json
check_results 0 "complete reports with a Trivy report without Results pass" "$tmp/v"
make_valid "$tmp/v" security/testdata/trivy-zero-results.json
check_results 0 "complete reports with a Trivy report with Results: [] pass" "$tmp/v"

make_valid "$tmp/bad"
printf '{}\n' > "$tmp/bad/trivy/01.json"
check_results 1 "an empty Trivy report fails" "$tmp/bad"
make_valid "$tmp/bad"
printf '' > "$tmp/bad/govulncheck.json"
check_results 1 "an empty govulncheck stream fails" "$tmp/bad"
make_valid "$tmp/bad"
rm "$tmp/bad/grype/01.json"
check_results 1 "a missing Grype report fails" "$tmp/bad"
make_valid "$tmp/bad"
rm "$tmp/bad/trivy/01.json"
check_results 1 "a missing Trivy report fails" "$tmp/bad"
make_valid "$tmp/bad"
printf 'ghcr.io/example/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\tlinux/arm64\tsha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\n' >> "$tmp/bad/targets.txt"
check_results 1 "a missing arm64 report fails" "$tmp/bad"
make_valid "$tmp/bad"
python3 - "$tmp/bad/trivy/01.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1])); d['Metadata']['ImageConfig']['architecture']='arm64'; json.dump(d,open(sys.argv[1],'w'))
PY
check_results 1 "a report whose platform does not match its target fails" "$tmp/bad"
make_valid "$tmp/bad"
python3 - "$tmp/bad/kubescape-all.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1])); d['summaryDetails']['frameworks'].pop(); json.dump(d,open(sys.argv[1],'w'))
PY
check_results 1 "a Kubescape report without both frameworks fails" "$tmp/bad"
make_valid "$tmp/bad"
python3 - "$tmp/bad/kubescape-expected-all.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1])); d.append({'kind':'ConfigMap','name':'missing','namespace':''}); json.dump(d,open(sys.argv[1],'w'))
PY
check_results 1 "a Kubescape report missing an expected rendered resource fails" "$tmp/bad"
make_valid "$tmp/bad"
rm "$tmp/bad/kubescape-expected-default.json"
check_results 1 "a missing Kubescape expected resources file fails" "$tmp/bad"

run_result() { # want-exit label dir [VAR=value...]
  local want=$1 label=$2 dir=$3; shift 3
  env SCAN_OUTCOME_CONSOLE=success SCAN_OUTCOME_CHART=success SCAN_OUTCOME_GOVULNCHECK=success \
    SCAN_OUTCOME_IMAGES=success SCAN_OUTCOME_TARGETS=success SCAN_OUTCOME_TRIVY=success \
    SCAN_OUTCOME_GRYPE=success SCAN_OUTCOME_KUBESCAPE=success SCAN_OUTCOME_GOVULNCHECK_GATE=success \
    SCAN_OUTCOME_VEX_GATE=success SCAN_OUTCOME_KUBESCAPE_GATE=success SCAN_OUTCOME_REPORTS=success \
    SCAN_OUTCOME_SUMMARY=success "$@" python3 .github/scripts/scan-result.py --results-dir "$dir" > "$tmp/out" 2>&1
  local rc=$?
  if [ "$rc" = "$want" ]; then echo "ok   $label"; else echo "FAIL $label: exit $rc, want $want"; cat "$tmp/out"; fails=$((fails + 1)); fi
}
make_valid "$tmp/r"
run_result 0 "final gate passes when every step succeeded and the summary is clean" "$tmp/r"
run_result 1 "final gate fails on a failed scan step" "$tmp/r" SCAN_OUTCOME_TRIVY=failure
run_result 1 "final gate fails on a skipped gate" "$tmp/r" SCAN_OUTCOME_VEX_GATE=skipped
run_result 1 "final gate fails on a failed summary step" "$tmp/r" SCAN_OUTCOME_SUMMARY=failure
printf '%s\n' '{"schemaVersion":1,"errors":["bad report"],"warnings":[],"releaseExceptions":[],"toolFailures":[],"tools":{}}' > "$tmp/r/scan-summary.json"
run_result 1 "final gate fails when the summary has errors" "$tmp/r"

[[ $fails == 0 ]] && echo "PASS scan-results_test" || exit 1
