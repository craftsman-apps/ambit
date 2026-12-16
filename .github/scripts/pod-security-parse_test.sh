#!/usr/bin/env bash
# Tests the Pod Security parser with recorded pod, namespace and API-warning JSON/text: grouped
# warnings are reconstructed over every pod in the namespace (representative pod may be outside
# Ambit), the policy version follows the namespace enforce-version label, an empty/partial/
# malformed/mismatching warning output and zero evaluated pods make coverage incomplete and fail
# the gate.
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
mkdir -p "$tmp/warn-ok" "$tmp/warn-partial" "$tmp/warn-mismatch" "$tmp/warn-empty" "$tmp/warn-unparsed" "$tmp/warn-ghost"
cat > "$tmp/warn-ok/warnings-ambit-system.txt" <<'EOF'
Warning: existing pods in namespace "ambit-system" violate the new PodSecurity enforce level "restricted:latest"
Warning: ambit-dex-7d9f8c-abcde (and 1 other pod): seccompProfile
Warning: keycloak-fake: allowPrivilegeEscalation != false, unrestricted capabilities, runAsNonRoot != true, seccompProfile
EOF
cat > "$tmp/warn-partial/warnings-ambit-system.txt" <<'EOF'
Warning: new PodSecurity enforce level only checked against the first 1 of 3 existing pods
Warning: existing pods in namespace "ambit-system" violate the new PodSecurity enforce level "restricted:latest"
Warning: ambit-dex-7d9f8c-abcde (and 1 other pod): seccompProfile
Warning: keycloak-fake: allowPrivilegeEscalation != false, unrestricted capabilities, runAsNonRoot != true, seccompProfile
EOF
cat > "$tmp/warn-mismatch/warnings-ambit-system.txt" <<'EOF'
Warning: ambit-dex-7d9f8c-abcde: seccompProfile, privileged
EOF
: > "$tmp/warn-empty/warnings-ambit-system.txt"
cat > "$tmp/warn-unparsed/warnings-ambit-system.txt" <<'EOF'
Warning: this line has no pod separator
EOF
cat > "$tmp/warn-ghost/warnings-ambit-system.txt" <<'EOF'
Warning: existing pods in namespace "ambit-system" violate the new PodSecurity enforce level "restricted:latest"
Warning: ghost-pod: seccompProfile
Warning: keycloak-fake: allowPrivilegeEscalation != false, unrestricted capabilities, runAsNonRoot != true, seccompProfile
EOF

python3 "$parse" parse "$tmp/pods.json" "$tmp/namespaces.txt" "$tmp/warn-ok" "$tmp/raw-ok.json"
if python3 - "$tmp/raw-ok.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
assert d['coverage']['complete'] is True, d['coverage']
assert d['coverage']['podsChecked']==2, d['coverage']
assert sorted((f['pod'],f['rule']) for f in d['findings'])==[('ambit-dex-7d9f8c-abcde','seccompProfile'),('ambit-dex-7d9f8c-fghij','seccompProfile')], d['findings']
print('ok   grouped warning reports both Ambit pods and ignores the non-Ambit pod')
PY
then :; else fails=$((fails + 1)); fi

python3 "$parse" parse "$tmp/pods.json" "$tmp/namespaces.txt" "$tmp/warn-partial" "$tmp/raw-partial.json"
python3 "$gate" --result "$tmp/raw-partial.json" --exceptions security/testdata/pod-security-exception.json --output "$tmp/out-partial.json" > "$tmp/partial.log" 2>&1
rc=$?
if [ "$rc" = 1 ] && python3 - <<PY
import json
d=json.load(open("$tmp/raw-partial.json"))
assert d['coverage']['complete'] is False, d['coverage']
assert any('could not check every pod' in p for p in d['coverage']['problems']), d['coverage']
PY
then
  echo "ok   a partial-check warning makes coverage incomplete and fails the gate"
else
  echo "FAIL a partial-check warning did not both make coverage incomplete and fail the gate"; cat "$tmp/partial.log"; fails=$((fails + 1))
fi

for case in mismatch empty unparsed ghost; do
  python3 "$parse" parse "$tmp/pods.json" "$tmp/namespaces.txt" "$tmp/warn-$case" "$tmp/raw-$case.json"
  if python3 - "$tmp/raw-$case.json" "$case" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
assert d['coverage']['complete'] is False, d['coverage']
print(f"ok   {sys.argv[2]} API warning output makes coverage incomplete")
PY
  then :; else fails=$((fails + 1)); fi
done

# A namespace pinned to v1.30 evaluates with the v1.30 checks (net.ipv4.tcp_rmem is forbidden
# before v1.32), not the latest checks; the API warning header names the pinned version.
cat > "$tmp/pinned-pods.json" <<'EOF'
{
  "items": [
    {
      "metadata": {"namespace": "ambit-system", "name": "ambit-dex-pinned", "labels": {"app.kubernetes.io/name": "dex"}},
      "spec": {
        "securityContext": {"runAsNonRoot": true, "seccompProfile": {"type": "RuntimeDefault"}, "sysctls": [{"name": "net.ipv4.tcp_rmem", "value": "4096 87380 6291456"}]},
        "containers": [
          {"name": "dex", "securityContext": {"allowPrivilegeEscalation": false, "capabilities": {"drop": ["ALL"]}}}
        ]
      }
    }
  ]
}
EOF
cat > "$tmp/pinned-ns.json" <<'EOF'
{
  "items": [
    {"metadata": {"name": "ambit-system", "labels": {"pod-security.kubernetes.io/enforce-version": "v1.30"}}}
  ]
}
EOF
mkdir -p "$tmp/warn-pinned"
cat > "$tmp/warn-pinned/warnings-ambit-system.txt" <<'EOF'
Warning: existing pods in namespace "ambit-system" violate the new PodSecurity enforce level "restricted:v1.30"
Warning: ambit-dex-pinned: forbidden sysctls
EOF
python3 "$parse" parse "$tmp/pinned-pods.json" "$tmp/namespaces.txt" "$tmp/warn-pinned" "$tmp/raw-pinned.json" "$tmp/pinned-ns.json"
if python3 - "$tmp/raw-pinned.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
assert d['coverage']['complete'] is True, d['coverage']
assert [(f['pod'],f['rule']) for f in d['findings']]==[('ambit-dex-pinned','forbidden sysctls')], d['findings']
print('ok   a namespace pinned to v1.30 uses the version-matched evaluator and header')
PY
then :; else fails=$((fails + 1)); fi

# A grouped warning whose representative pod is outside the selected (Ambit) pods is matched
# against the evaluation of every pod in the namespace.
cat > "$tmp/grouped-pods.json" <<'EOF'
{
  "items": [
    {
      "metadata": {"namespace": "ambit-system", "name": "aaa-other", "labels": {"app.kubernetes.io/name": "other"}},
      "spec": {
        "securityContext": {"runAsNonRoot": true},
        "containers": [{"name": "app", "securityContext": {"allowPrivilegeEscalation": false, "capabilities": {"drop": ["ALL"]}}}]
      }
    },
    {
      "metadata": {"namespace": "ambit-system", "name": "zzz-ambit-dex", "labels": {"app.kubernetes.io/name": "dex"}},
      "spec": {
        "securityContext": {"runAsNonRoot": true},
        "containers": [{"name": "app", "securityContext": {"allowPrivilegeEscalation": false, "capabilities": {"drop": ["ALL"]}}}]
      }
    }
  ]
}
EOF
mkdir -p "$tmp/warn-grouped"
cat > "$tmp/warn-grouped/warnings-ambit-system.txt" <<'EOF'
Warning: existing pods in namespace "ambit-system" violate the new PodSecurity enforce level "restricted:latest"
Warning: aaa-other (and 1 other pod): seccompProfile
EOF
python3 "$parse" parse "$tmp/grouped-pods.json" "$tmp/namespaces.txt" "$tmp/warn-grouped" "$tmp/raw-grouped.json"
if python3 - "$tmp/raw-grouped.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
assert d['coverage']['complete'] is True, d['coverage']
assert [(f['pod'],f['rule']) for f in d['findings']]==[('zzz-ambit-dex','seccompProfile')], d['findings']
print('ok   a grouped warning with a non-Ambit representative pod is checked over all pods')
PY
then :; else fails=$((fails + 1)); fi

# Zero evaluated Ambit pods is incomplete coverage.
printf '{"items": []}\n' > "$tmp/no-pods.json"
: > "$tmp/no-pods.warn"
python3 "$parse" parse "$tmp/no-pods.json" "$tmp/namespaces.txt" "$tmp/warn-empty" "$tmp/raw-zero.json"
if python3 - "$tmp/raw-zero.json" <<'PY'
import json,sys
d=json.load(open(sys.argv[1]))
assert d['coverage']['complete'] is False and d['coverage']['podsChecked']==0, d['coverage']
print('ok   zero evaluated pods is incomplete coverage')
PY
then :; else fails=$((fails + 1)); fi

[[ $fails == 0 ]] && echo "PASS pod-security-parse_test" || exit 1
