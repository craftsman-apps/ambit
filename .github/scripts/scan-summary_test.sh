#!/usr/bin/env bash
# Tests scan-summary.py on recorded JSON (security/testdata): per-tool counts, per-framework
# Kubescape scores and the list of explained findings (Trivy VEX, Kubescape exceptions, Pod
# Security exceptions).
set -euo pipefail
cd "$(dirname "$0")/../.." || exit 1
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/trivy" "$tmp/grype"
cp security/testdata/trivy-critical-not-affected.json "$tmp/trivy/01-explained.json"
python3 - security/testdata/trivy-critical.json "$tmp/trivy/02-unexplained.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
d['ArtifactName']=d['ArtifactName'].replace('@sha256:aaaa','@sha256:bbbb')
d['Metadata']['RepoDigests']=[d['Metadata']['RepoDigests'][0].replace('@sha256:aaaa','@sha256:bbbb')]
json.dump(d,open(sys.argv[2],'w'))
PY
cp security/testdata/kubescape-failed.json "$tmp/kubescape-default.json"
cp security/testdata/govulncheck-module-only.json "$tmp/govulncheck.json"
printf '%s\n' '{"matches":[{"vulnerability":{"severity":"High"}},{"vulnerability":{"severity":"Critical"}}],"source":{"target":{"userInput":"example"}},"descriptor":{"version":"0.122.1"}}' > "$tmp/grype/one.json"
python3 - security/testdata/pod-security-findings.json "$tmp/pod-security.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
for f in d['findings']:
    f['allowed']=True
    f['reason']='Test exception for the recorded Pod Security finding.'
json.dump(d,open(sys.argv[2],'w'))
PY
python3 .github/scripts/scan-summary.py \
  --results-dir "$tmp" \
  --vex security/testdata/vex-not-affected.json \
  --exceptions security/testdata/kubescape-exception.json \
  --out "$tmp/scan-summary.json" >/dev/null
python3 - "$tmp/scan-summary.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
t=d['tools']
assert d['schemaVersion']==1
assert t['govulncheck']['reachable']==0 and t['govulncheck']['moduleOnly']==1, t['govulncheck']
assert t['trivy']['images']==2, t['trivy']
assert t['trivy']['counts']['critical']==2, t['trivy']['counts']
assert t['trivy']['remainingCriticalHigh']==1, t['trivy']
assert len(t['trivy']['explained'])==1 and t['trivy']['explained'][0]['vulnerability']=='CVE-2026-0001', t['trivy']['explained']
assert t['grype']['counts']['high']==1 and t['grype']['counts']['critical']==1, t['grype']
k=t['kubescape']
assert k['renders']['default']['failed']==1 and k['renders']['default']['excepted']==1, k
assert k['renders']['default']['scores']['NSA']['score']==50, k['renders']['default']['scores']
assert k['explained'][0]['controlID']=='C-0270' and k['explained'][0]['reason'], k['explained']
p=t['podSecurity']
assert p['findings']==1 and p['excepted']==1 and p['explained'][0]['rule']=='seccompProfile', p
print('PASS scan-summary_test')
PY
