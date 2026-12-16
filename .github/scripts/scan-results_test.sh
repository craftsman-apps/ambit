#!/usr/bin/env bash
# Tests scan-results-check.py and scan-result.py: one valid report per image and platform passes
# alongside real zero-finding reports; empty/malformed reports, a missing report or an invalid
# Kubescape framework fail; the final gate fails on a failed or skipped step or summary error.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

make_valid() { # make_valid DIR
  local d=$1
  rm -rf "$d"; mkdir -p "$d/trivy" "$d/grype"
  cp security/testdata/trivy-zero.json "$d/trivy/01.json"
  cp security/testdata/govulncheck-module-only.json "$d/govulncheck.json"
  cp security/testdata/kubescape-failed.json "$d/kubescape-default.json"
  cp security/testdata/kubescape-failed.json "$d/kubescape-all.json"
  printf '%s\n' 'ghcr.io/example/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' > "$d/images.txt"
  printf '%s\tlinux/amd64\n' 'ghcr.io/example/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' > "$d/targets.txt"
  cat > "$d/grype/01.json" <<'EOF'
{"matches":[],"source":{"type":"image","target":{"userInput":"ghcr.io/example/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","repoDigests":["ghcr.io/example/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"],"architecture":"amd64","os":"linux"}},"descriptor":{"name":"grype","version":"0.122.1"}}
EOF
  printf '%s\n' '{"schemaVersion":1,"errors":[],"toolFailures":[],"tools":{}}' > "$d/scan-summary.json"
}

check_results() { # want-exit label dir
  python3 .github/scripts/scan-results-check.py --results-dir "$3" --targets-file "$3/targets.txt" --images-file "$3/images.txt" > "$tmp/out" 2>&1
  local rc=$?
  if [ "$rc" = "$1" ]; then echo "ok   $2"; else echo "FAIL $2: exit $rc, want $1"; cat "$tmp/out"; fails=$((fails + 1)); fi
}

make_valid "$tmp/v"
check_results 0 "complete reports with a real zero-finding Trivy report pass" "$tmp/v"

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
printf '%s\tlinux/arm64\n' 'ghcr.io/example/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' >> "$tmp/bad/targets.txt"
check_results 1 "a missing arm64 report fails" "$tmp/bad"
make_valid "$tmp/bad"
python3 - "$tmp/bad/kubescape-all.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1])); d['summaryDetails']['frameworks'].pop(); json.dump(d,open(sys.argv[1],'w'))
PY
check_results 1 "a Kubescape report without both frameworks fails" "$tmp/bad"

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
printf '%s\n' '{"schemaVersion":1,"errors":["bad report"],"toolFailures":[],"tools":{}}' > "$tmp/r/scan-summary.json"
run_result 1 "final gate fails when the summary has errors" "$tmp/r"

[[ $fails == 0 ]] && echo "PASS scan-results_test" || exit 1
