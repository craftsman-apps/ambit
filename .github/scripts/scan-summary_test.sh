#!/usr/bin/env bash
# Tests scan-summary.py on recorded JSON (security/testdata): per-tool counts, platforms,
# per-framework Kubescape scores, the list of explained findings (Trivy VEX, Kubescape
# exceptions per framework, Pod Security exceptions), Pod Security "not run", tool failures
# from workflow outcomes, and the shared govulncheck classification (a reachable advisory is
# not also counted as module-only/package-only).
set -euo pipefail
cd "$(dirname "$0")/../.." || exit 1
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/trivy" "$tmp/grype"
cp security/testdata/trivy-critical-not-affected.json "$tmp/trivy/01-explained.json"
python3 - security/testdata/trivy-critical.json "$tmp/trivy/02-unexplained.json" <<'PY'
import json,sys
import re
d=json.load(open(sys.argv[1]))
b='sha256:'+'b'*64
a='sha256:'+'a'*64
d['ArtifactName']=d['ArtifactName'].replace(a,b)
d['Metadata']['RepoDigests']=[d['Metadata']['RepoDigests'][0].replace(a,b)]
json.dump(d,open(sys.argv[2],'w'))
PY
cp security/testdata/kubescape-failed.json "$tmp/kubescape-default.json"
cp security/testdata/govulncheck-module-only.json "$tmp/govulncheck.json"
printf '%s\n' '{"matches":[{"vulnerability":{"severity":"High"}},{"vulnerability":{"severity":"Critical"}}],"source":{"type":"image","target":{"userInput":"example","architecture":"amd64","os":"linux","repoDigests":["example@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"]}},"descriptor":{"name":"grype","version":"0.122.1","configuration":{"platform":"linux/amd64"}}}' > "$tmp/grype/one.json"
python3 - security/testdata/pod-security-findings.json "$tmp/pod-security.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
for f in d['findings']:
    f['allowed']=True
    f['reason']='Test exception for the recorded Pod Security finding.'
json.dump(d,open(sys.argv[2],'w'))
PY
SCAN_OUTCOME_TRIVY_SCAN=failure SCAN_OUTCOME_GRYPE_SCAN=success python3 .github/scripts/scan-summary.py \
  --results-dir "$tmp" \
  --vex security/testdata/vex-not-affected.json \
  --exceptions security/testdata/kubescape-exception.json \
  --out "$tmp/scan-summary.json" >/dev/null
python3 - "$tmp/scan-summary.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
t=d['tools']
assert d['schemaVersion']==1 and d['errors']==[], d
assert d['toolFailures']==[{'check':'trivy_scan','outcome':'failure'}], d['toolFailures']
assert t['govulncheck']['reachable']==0 and t['govulncheck']['moduleOnly']==1, t['govulncheck']
assert t['trivy']['images']==2, t['trivy']
assert t['trivy']['platforms']==[
    {'image':'ghcr.io/example/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa','platform':'linux/amd64'},
    {'image':'ghcr.io/example/test@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb','platform':'linux/amd64'},
], t['trivy']['platforms']
assert t['trivy']['counts']['critical']==2, t['trivy']['counts']
assert t['trivy']['remainingCriticalHigh']==1, t['trivy']
assert len(t['trivy']['explained'])==1 and t['trivy']['explained'][0]['vulnerability']=='CVE-2026-0001' and t['trivy']['explained'][0]['platform']=='linux/amd64', t['trivy']['explained']
assert t['grype']['counts']['high']==1 and t['grype']['counts']['critical']==1, t['grype']
assert t['grype']['platforms']==[{'image':'example','platform':'linux/amd64'}], t['grype']['platforms']
k=t['kubescape']
assert k['renders']['default']['failed']==1 and k['renders']['default']['excepted']==1, k
assert k['renders']['default']['scores']['NSA']['score']==50, k['renders']['default']['scores']
assert k['explained'][0]['controlID']=='C-0270' and k['explained'][0]['reason'], k['explained']
p=t['podSecurity']
assert p['status']=='ran' and p['findings']==1 and p['excepted']==1 and p['explained'][0]['rule']=='seccompProfile', p
print('ok   summary fields with all tools and a recorded tool failure')
PY

# A second directory: reachable govulncheck is not also module-only, Pod Security not run, invalid report recorded.
tmp2=$(mktemp -d); trap 'rm -rf "$tmp" "$tmp2"' EXIT
mkdir -p "$tmp2/trivy"
cp security/testdata/trivy-critical.json "$tmp2/trivy/a.json"
cp security/testdata/govulncheck-reachable.json "$tmp2/govulncheck.json"
set +e
python3 .github/scripts/scan-summary.py --results-dir "$tmp2" --vex security/testdata/vex-empty.json \
  --exceptions security/testdata/kubescape-exception.json --out "$tmp2/scan-summary.json" >/dev/null 2>&1
rc=$?
set -e
[ "$rc" = 0 ] || { echo "FAIL summary exited $rc on a valid directory"; exit 1; }
python3 - "$tmp2/scan-summary.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
g=d['tools']['govulncheck']
assert g['reachable']==1 and g['moduleOnly']==0 and g['packageOnly']==0 and g['moduleOnlyFindings']==[], g
assert d['tools']['podSecurity']=={'status':'not run'}, d['tools']['podSecurity']
assert d['tools']['kubescape']=={'status':'not run'}, d['tools']['kubescape']
print('ok   reachable govulncheck is not counted module-only; Pod Security is visibly not run')
PY
# Malformed and empty reports are not counted as clean.
printf '{}\n' > "$tmp2/trivy/a.json"
printf '' > "$tmp2/govulncheck.json"
set +e
python3 .github/scripts/scan-summary.py --results-dir "$tmp2" --vex security/testdata/vex-empty.json \
  --exceptions security/testdata/kubescape-exception.json --out "$tmp2/bad-summary.json" >/dev/null 2>&1
rc=$?
set -e
[ "$rc" = 1 ] || { echo "FAIL malformed Trivy/govulncheck reports must fail the summary"; exit 1; }
python3 - "$tmp2/bad-summary.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
assert any('invalid Trivy report' in e for e in d['errors']), d['errors']
assert any('invalid govulncheck JSON' in e for e in d['errors']), d['errors']
print('ok   malformed Trivy and govulncheck reports are recorded under errors, not counted as clean')
PY
echo "PASS scan-summary_test"
