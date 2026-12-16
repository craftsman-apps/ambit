#!/usr/bin/env bash
# Tests the Pod Security parser with recorded pod and API-warning JSON/text: when the API
# server groups two pods under one warning name, both Ambit pods are evaluated and reported
# (and a non-Ambit pod is ignored); a partial-check warning makes coverage incomplete and the
# gate fails; a warning that disagrees with the evaluator makes coverage incomplete.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
parse=.github/scripts/pod-security-parse.py
gate=.github/scripts/pod-security-gate.py

cat > "$tmp/pods.json" <<'EOF'
{
  "items": [
    {
      "metadata": {"namespace": "ambit-system", "name": "ambit-dex-7d9f8c-abcde", "labels": {"app.kubernetes.io/name": "dex"}},
      "spec": {
        "securityContext": {"runAsNonRoot": true},
        "containers": [
          {"name": "dex", "image": "ghcr.io/dexidp/dex:v2.45.1",
           "securityContext": {"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": {"drop": ["ALL"]}}}
        ]
      }
    },
    {
      "metadata": {"namespace": "ambit-system", "name": "ambit-dex-7d9f8c-fghij", "labels": {"app.kubernetes.io/name": "dex"}},
      "spec": {
        "securityContext": {"runAsNonRoot": true},
        "containers": [
          {"name": "dex", "image": "ghcr.io/dexidp/dex:v2.45.1",
           "securityContext": {"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": {"drop": ["ALL"]}}}
        ]
      }
    },
    {
      "metadata": {"namespace": "ambit-system", "name": "keycloak-fake", "labels": {"app.kubernetes.io/name": "keycloak"}},
      "spec": {"containers": [{"name": "keycloak", "image": "quay.io/keycloak/keycloak:26.7.4"}]}
    }
  ]
}
EOF
printf 'ambit-system\n' > "$tmp/namespaces.txt"
mkdir -p "$tmp/warn-ok" "$tmp/warn-partial" "$tmp/warn-mismatch"
cat > "$tmp/warn-ok/warnings-ambit-system.txt" <<'EOF'
Warning: existing pods in namespace "ambit-system" violate the new PodSecurity enforce level "restricted:latest"
Warning: ambit-dex-7d9f8c-abcde (and 1 other pod): seccompProfile
Warning: keycloak-fake: allowPrivilegeEscalation != false, unrestricted capabilities, runAsNonRoot != true, seccompProfile
EOF
cat > "$tmp/warn-partial/warnings-ambit-system.txt" <<'EOF'
Warning: new PodSecurity enforce level only checked against the first 1 of 3 existing pods
Warning: ambit-dex-7d9f8c-abcde (and 1 other pod): seccompProfile
EOF
cat > "$tmp/warn-mismatch/warnings-ambit-system.txt" <<'EOF'
Warning: ambit-dex-7d9f8c-abcde: seccompProfile, privileged
EOF

python3 "$parse" parse "$tmp/pods.json" "$tmp/namespaces.txt" "$tmp/warn-ok" "$tmp/raw-ok.json"
if python3 - "$tmp/raw-ok.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
assert d['coverage']['complete'] is True, d['coverage']
assert sorted((f['pod'],f['rule']) for f in d['findings'])==[('ambit-dex-7d9f8c-abcde','seccompProfile'),('ambit-dex-7d9f8c-fghij','seccompProfile')], d['findings']
print('ok   grouped warning reports both Ambit pods and ignores the non-Ambit pod')
PY
then :; else fails=$((fails + 1)); fi

python3 "$parse" parse "$tmp/pods.json" "$tmp/namespaces.txt" "$tmp/warn-partial" "$tmp/raw-partial.json"
python3 "$gate" --result "$tmp/raw-partial.json" --exceptions security/testdata/pod-security-exception.json --output "$tmp/out-partial.json" > "$tmp/partial.log" 2>&1
rc=$?
if [ "$rc" = 1 ] && ! python3 -c "import json; assert json.load(open('$tmp/raw-partial.json'))['coverage']['complete'] is False"; then
  echo "ok   a partial-check warning fails the gate"
elif [ "$rc" = 1 ]; then
  echo "ok   a partial-check warning makes coverage incomplete and fails the gate"
else
  echo "FAIL a partial-check warning passed"; cat "$tmp/partial.log"; fails=$((fails + 1))
fi

python3 "$parse" parse "$tmp/pods.json" "$tmp/namespaces.txt" "$tmp/warn-mismatch" "$tmp/raw-mismatch.json"
if python3 - "$tmp/raw-mismatch.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
assert d['coverage']['complete'] is False, d['coverage']
assert any('disagrees' in p or 'API server warned' in p for p in d['coverage']['problems']), d['coverage']
print('ok   an API warning that disagrees with the evaluator makes coverage incomplete')
PY
then :; else fails=$((fails + 1)); fi

[[ $fails == 0 ]] && echo "PASS pod-security-parse_test" || exit 1
