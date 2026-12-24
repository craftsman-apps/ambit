#!/usr/bin/env bash
# Tests scan-summary.py on recorded JSON (security/testdata): per-tool counts, platforms,
# per-framework Kubescape scores, the list of explained findings (Trivy VEX, Kubescape
# exceptions per framework, Pod Security exceptions), Pod Security "not run", tool failures
# from workflow outcomes, shared govulncheck classification, Grype Critical/High warnings for
# findings Trivy did not report, and release exceptions used in a release.
set -euo pipefail
cd "$(dirname "$0")/../.." || exit 1
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/trivy" "$tmp/grype"
cp security/testdata/trivy-critical-not-affected.json "$tmp/trivy/01-explained.json"
python3 - security/testdata/trivy-critical.json "$tmp/trivy/02-unexplained.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
a='sha256:'+'a'*64
b='sha256:'+'b'*64
d['ArtifactName']=d['ArtifactName'].replace(a,b)
d['Metadata']['RepoDigests']=[d['Metadata']['RepoDigests'][0].replace(a,b)]
json.dump(d,open(sys.argv[2],'w'))
PY
cp security/testdata/kubescape-default.json "$tmp/kubescape-default.json"
cp security/testdata/kubescape-all.json "$tmp/kubescape-all.json"
cp security/testdata/kubescape-expected-default.json "$tmp/kubescape-expected-default.json"
cp security/testdata/kubescape-expected-all.json "$tmp/kubescape-expected-all.json"
cp security/testdata/govulncheck-module-only.json "$tmp/govulncheck.json"
printf '%s\n' 'ghcr.io/example/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' 'ghcr.io/example/test@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb' > "$tmp/images.txt"
printf 'ghcr.io/example/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\tlinux/amd64\tsha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n' > "$tmp/targets.txt"
printf 'ghcr.io/example/test@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\tlinux/amd64\tsha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\n' >> "$tmp/targets.txt"
python3 - "$tmp/grype/one.json" <<'PY'
import json,sys
doc={"matches":[
    {"vulnerability":{"id":"CVE-2026-1111","severity":"High"}},
    {"vulnerability":{"id":"CVE-2026-0001","severity":"Critical"}},
],"source":{"type":"image","target":{"userInput":"ghcr.io/example/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","architecture":"amd64","os":"linux","repoDigests":["ghcr.io/example/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"]}},"descriptor":{"name":"grype","version":"0.122.1","configuration":{"platform":"linux/amd64"}}}
json.dump(doc,open(sys.argv[1],'w'))
PY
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
  --release-exceptions security/testdata/release-exceptions-empty.json \
  --targets-file "$tmp/targets.txt" \
  --out "$tmp/scan-summary.json" >/dev/null
python3 - "$tmp/scan-summary.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
t=d['tools']
assert d['schemaVersion']==1 and d['errors']==[], d
assert d['toolFailures']==[{'check':'trivy_scan','outcome':'failure'}], d['toolFailures']
assert d['releaseExceptions']==[], d['releaseExceptions']
gw=[w for w in d['warnings'] if w.get('source')=='grype']
assert gw==[{'source':'grype','image':'ghcr.io/example/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa','platform':'linux/amd64','vulnerability':'CVE-2026-1111','severity':'HIGH'}], d['warnings']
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
assert t['grype']['platforms']==[{'image':'ghcr.io/example/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa','platform':'linux/amd64'}], t['grype']['platforms']
k=t['kubescape']
assert k['renders']['default']['failed']==1 and k['renders']['default']['excepted']==1, k
assert k['renders']['all']['excepted']==1, k
assert k['renders']['default']['scores']['NSA']['score']==50, k['renders']['default']['scores']
assert k['explained'][0]['controlID']=='C-0270' and k['explained'][0]['reason'], k['explained']
p=t['podSecurity']
assert p['status']=='ran' and p['findings']==1 and p['excepted']==1 and p['explained'][0]['rule']=='seccompProfile', p
print('ok   summary fields with all tools, Grype warnings and a recorded tool failure')
PY

# A second directory: reachable govulncheck is not also module-only, Pod Security not run, invalid report recorded.
tmp2=$(mktemp -d); trap 'rm -rf "$tmp" "$tmp2"' EXIT
mkdir -p "$tmp2/trivy"
cp security/testdata/trivy-critical.json "$tmp2/trivy/a.json"
cp security/testdata/govulncheck-reachable.json "$tmp2/govulncheck.json"
set +e
python3 .github/scripts/scan-summary.py --results-dir "$tmp2" --vex security/testdata/vex-empty.json \
  --exceptions security/testdata/kubescape-exception.json --release-exceptions security/testdata/release-exceptions-empty.json \
  --out "$tmp2/scan-summary.json" >/dev/null 2>&1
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
assert d['warnings']==[], d['warnings']
print('ok   reachable govulncheck is not counted module-only; Pod Security is visibly not run')
PY
# Malformed and empty reports are not counted as clean.
printf '{}\n' > "$tmp2/trivy/a.json"
printf '' > "$tmp2/govulncheck.json"
set +e
python3 .github/scripts/scan-summary.py --results-dir "$tmp2" --vex security/testdata/vex-empty.json \
  --exceptions security/testdata/kubescape-exception.json --release-exceptions security/testdata/release-exceptions-empty.json \
  --out "$tmp2/bad-summary.json" >/dev/null 2>&1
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

# A release exception used by an affected statement is listed in the summary.
tmp3=$(mktemp -d); trap 'rm -rf "$tmp2" "$tmp3"' EXIT
mkdir -p "$tmp3/trivy"
cp security/testdata/trivy-critical.json "$tmp3/trivy/a.json"
cat > "$tmp3/affected.json" <<'EOF'
{"@context":"https://openvex.dev/ns/v0.2.0","@id":"https://example.invalid/vex","author":"test","timestamp":"2026-12-16T00:00:00Z","version":1,"statements":[{"vulnerability":{"name":"CVE-2026-0001"},"products":[{"@id":"pkg:oci/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa?repository_url=ghcr.io/example/test&arch=amd64"}],"status":"affected","action_statement":"Tracked in https://github.com/craftsman-apps/ambit/issues/1056."}]}
EOF
cat > "$tmp3/release-exceptions.json" <<'EOF'
[{"vulnerability":"CVE-2026-0001","product":{"repository":"ghcr.io/example/test","digest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","arch":"amd64"},"issue":"https://github.com/craftsman-apps/ambit/issues/1056","reason":"No upstream fix is available yet; the owner approved this release.","approved":"2026-12-16","review_by":"2099-01-01"}]
EOF
python3 .github/scripts/scan-summary.py --results-dir "$tmp3" --vex "$tmp3/affected.json" \
  --exceptions security/testdata/kubescape-exception.json --release-exceptions "$tmp3/release-exceptions.json" \
  --release --out "$tmp3/scan-summary.json" >/dev/null 2>&1 && { echo "FAIL a release without the Pod Security result must fail"; exit 1; }
grep -q 'the Pod Security result of the release run (release-proof.yml) is missing' "$tmp3/scan-summary.json" || { echo "FAIL the missing Pod Security result is not in errors"; exit 1; }
echo "ok   a release summary without pod-security.json fails"
# A patch release has no release run: --no-release-proof makes the missing file "not run" (the Trivy gate and the other release rules stay).
python3 .github/scripts/scan-summary.py --results-dir "$tmp3" --vex "$tmp3/affected.json" \
  --exceptions security/testdata/kubescape-exception.json --release-exceptions "$tmp3/release-exceptions.json" \
  --release --no-release-proof --out "$tmp3/scan-summary.json" >/dev/null
python3 - "$tmp3/scan-summary.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
assert d['errors']==[], d['errors']
assert d['release'] is True and d['tools']['podSecurity']=={'status':'not run'}, d['tools']['podSecurity']
assert d['tools']['trivy']['remainingCriticalHigh']==0, d['tools']['trivy']
print('ok   a patch release summary without pod-security.json passes, with Pod Security "not run"')
PY
cp "$tmp/pod-security.json" "$tmp3/pod-security.json"   # explained findings (reason and allowed): the release passes
python3 .github/scripts/scan-summary.py --results-dir "$tmp3" --vex "$tmp3/affected.json" \
  --exceptions security/testdata/kubescape-exception.json --release-exceptions "$tmp3/release-exceptions.json" \
  --release --out "$tmp3/scan-summary.json" >/dev/null
python3 - "$tmp3/scan-summary.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
assert d['errors']==[], d['errors']
assert d['tools']['trivy']['remainingCriticalHigh']==0, d['tools']['trivy']
assert d['releaseExceptions']==[{"vulnerability":"CVE-2026-0001","product":{"repository":"ghcr.io/example/test","digest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","arch":"amd64"},"issue":"https://github.com/craftsman-apps/ambit/issues/1056","reason":"No upstream fix is available yet; the owner approved this release.","review_by":"2099-01-01"}], d['releaseExceptions']
assert any('stale release exception' not in str(w) for w in d['warnings']) or d['warnings']==[]
print('ok   a used release exception is listed in the summary')
PY
# Release mode and Pod Security: a finding that no exception explains, and an incomplete coverage, fail the release; a pull request only records them.
tmp4=$(mktemp -d); trap 'rm -rf "$tmp2" "$tmp3" "$tmp4"' EXIT
cp security/testdata/pod-security-findings.json "$tmp4/pod-security.json"
for mode in "" "--release"; do
  set +e
  python3 .github/scripts/scan-summary.py --results-dir "$tmp4" --vex security/testdata/vex-empty.json \
    --exceptions security/testdata/kubescape-exception.json --release-exceptions security/testdata/release-exceptions-empty.json \
    $mode --out "$tmp4/scan-summary.json" >/dev/null 2>&1
  rc=$?
  set -e
  if [ -z "$mode" ]; then
    [ "$rc" = 0 ] || { echo "FAIL a Pod Security finding fails a pull request summary (it must only be recorded)"; exit 1; }
  else
    [ "$rc" = 1 ] || { echo "FAIL a Pod Security finding that no exception explains must fail the release summary"; exit 1; }
    grep -q 'Pod Security finding(s) that no exception explains' "$tmp4/scan-summary.json" || { echo "FAIL error text"; exit 1; }
  fi
done
echo "ok   an unexplained Pod Security finding fails the release summary and only shows in a pull request summary"
set +e
python3 .github/scripts/scan-summary.py --results-dir "$tmp4" --vex security/testdata/vex-empty.json \
  --exceptions security/testdata/kubescape-exception.json --release-exceptions security/testdata/release-exceptions-empty.json \
  --release --no-release-proof --out "$tmp4/scan-summary.json" >/dev/null 2>&1
rc=$?
set -e
[ "$rc" = 1 ] || { echo "FAIL --no-release-proof must not hide a Pod Security finding of a file that is there"; exit 1; }
echo "ok   --no-release-proof only excuses a missing pod-security.json, not a finding in one that is there"
echo "PASS scan-summary_test"
