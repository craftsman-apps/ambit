#!/usr/bin/env bash
# Tests the Pod Security exceptions gate with recorded JSON (security/testdata): a finding
# (pod, rule) not in the exceptions file fails; a matching exception with a reason passes.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
gate=.github/scripts/pod-security-gate.py
recorded=security/testdata/pod-security-findings.json
exc=security/testdata/pod-security-exception.json

run() { # result exceptions -> exit of gate; output in $tmp/out.json
  python3 "$gate" --result "$1" --exceptions "$2" --output "$tmp/out.json" > "$tmp/log" 2>&1
}
want() {
  local rc=$?
  if [ "$rc" = "$2" ]; then echo "ok   $1"; else echo "FAIL $1: exit $rc, want $2"; cat "$tmp/log"; fails=$((fails + 1)); fi
}

printf '{"profile":"restricted","exceptions":[]}\n' > "$tmp/empty.json"
cp "$recorded" "$tmp/r.json"
run "$tmp/r.json" "$tmp/empty.json"; want "a finding not in the file fails" 1
python3 - "$tmp" "$recorded" <<'PY'
import json,sys
tmp,recorded=sys.argv[1:3]
d=json.load(open(recorded)); d['coverage']['complete']=False; d['coverage']['problems']=['new PodSecurity enforce level only checked against the first 1 of 3 existing pods']
json.dump(d,open(tmp+'/incomplete.json','w'))
d=json.load(open(recorded)); d.pop('coverage')
json.dump(d,open(tmp+'/no-coverage.json','w'))
PY
run "$tmp/incomplete.json" "$exc"; want "incomplete Pod Security coverage fails even when excepted" 1
run "$tmp/no-coverage.json" "$exc"; want "missing Pod Security coverage fails" 1
python3 - "$tmp" "$recorded" "$exc" <<'PY'
import json,sys
tmp,recorded,exc=sys.argv[1:4]
base=json.load(open(exc))
def write(name, mutate):
    d=json.loads(json.dumps(base)); mutate(d); json.dump(d,open(tmp+'/'+name,'w'))
write('wrong-rule.json', lambda d: d['exceptions'][0].__setitem__('rule','runAsNonRoot != true'))
write('wrong-pod.json', lambda d: d['exceptions'][0].__setitem__('pod','ambit-console-.*'))
write('wrong-namespace.json', lambda d: d['exceptions'][0].__setitem__('namespace','other'))
write('no-reason.json', lambda d: d['exceptions'][0].pop('reason'))
write('multiline-reason.json', lambda d: d['exceptions'][0].__setitem__('reason','line one\nline two'))
write('regex-pod.json', lambda d: d['exceptions'][0].__setitem__('pod','ambit-dex-[0-9a-z]+-[a-z]+'))
write('all-pods.json', lambda d: d['exceptions'][0].__setitem__('pod','.*'))
r=json.load(open(recorded)); r['findings'].append({'namespace':'ambit-system','pod':'ambit-console-12345','rule':'runAsNonRoot != true'})
json.dump(r,open(tmp+'/two.json','w'))
PY
cp "$recorded" "$tmp/r.json"; run "$tmp/r.json" "$exc"; want "a matching exception passes" 0
grep -q '"allowed": true' "$tmp/out.json" || { echo "FAIL the result JSON was not annotated"; fails=$((fails + 1)); }
run "$tmp/r.json" "$tmp/wrong-rule.json"; want "an exception for another rule does not match" 1
run "$tmp/r.json" "$tmp/wrong-pod.json"; want "an exception for another pod does not match" 1
run "$tmp/r.json" "$tmp/wrong-namespace.json"; want "an exception for another namespace does not match" 1
run "$tmp/r.json" "$tmp/no-reason.json"; want "an exception without a reason fails" 1
run "$tmp/r.json" "$tmp/multiline-reason.json"; want "a reason must be one line" 1
run "$tmp/r.json" "$tmp/regex-pod.json"; want "a pod regex matches" 0
run "$tmp/r.json" "$tmp/all-pods.json"; want ".* matches the pod" 0
run "$tmp/two.json" "$exc"; want "one unexplained finding among two fails" 1
[[ $fails == 0 ]] && echo "PASS pod-security-gate_test" || exit 1
