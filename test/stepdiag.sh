#!/usr/bin/env bash
# DIAGNOSTIC, never merged: step 4d, then step 5 up to its check 1, several times; for every round the hops of the sign-in
# (method, path without the query, status) and the console's times. No cookies, codes, state values or tokens are printed.
set -uo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
ROUNDS=${ROUNDS:-10}
T=$(mktemp -d); trap 'rm -rf "$T" test/.diag5.sh' EXIT
sed '/^pass "1 user09 without a grant/q' test/step5.sh > test/.diag5.sh; echo 'done_step 5' >> test/.diag5.sh; chmod +x test/.diag5.sh
ts() { while IFS= read -r l; do echo "$(date -u +%H:%M:%S) $l"; done; }
unbind() { # delete user09's person record, so its next sign-in is a first one again (test cluster: the admission binding is off for that moment)
  local n; n=$(kubectl -n "$NS" get secret -l ambitproject.dev/key-owner-record=true -o json | python3 -c 'import json,sys,base64
for i in json.load(sys.stdin)["items"]:
    if json.loads(base64.b64decode(i["data"]["owner.json"]))["email"]=="user09@example.com": print(i["metadata"]["name"])')
  [[ -z "$n" ]] && return 0
  kubectl get validatingadmissionpolicybinding ambit-keys-writer-1 -o json |
    python3 -c 'import json,sys;d=json.load(sys.stdin);[d["metadata"].pop(k,None) for k in ("resourceVersion","uid","creationTimestamp","generation")];print(json.dumps(d))' > "$T/binding.json"
  kubectl delete validatingadmissionpolicybinding ambit-keys-writer-1 >/dev/null
  for _ in $(seq 1 30); do kubectl -n "$NS" delete secret "$n" >/dev/null 2>&1 && break; sleep 1; done
  kubectl apply --server-side --field-manager=helm --force-conflicts -f "$T/binding.json" >/dev/null
}
for i in $(seq 1 "$ROUNDS"); do
  unbind
  ./test/step4d.sh "$NS" > "$T/4d.log" 2>&1 || { echo "DIAG round $i: step 4d failed"; tail -5 "$T/4d.log"; continue; }
  echo "DIAG round $i: step 4d passed $(date -u +%H:%M:%S)"
  : > "$T/hops"
  HOPLOG=$T/hops ./test/.diag5.sh "$NS" 2>&1 | ts > "$T/5.log"
  echo "DIAG round $i: $(grep -E '(PASS|FAIL) (0|1) ' "$T/5.log" | head -1 | cut -c1-120)"
  echo "DIAG round $i: hops of the sign-in:"; sed "s/^/DIAG round $i:   /" "$T/hops"
  pod=$(kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-console -o jsonpath='{.items[0].metadata.name}')
  echo "DIAG round $i: console pod $pod created $(kubectl -n "$NS" get pod "$pod" -o jsonpath='{.metadata.creationTimestamp}') (lease holder $(kubectl -n "$NS" get lease ambit-key-writer -o jsonpath='{.spec.holderIdentity} acquired {.spec.acquireTime}'))"
  kubectl -n "$NS" logs "$pod" | grep -E 'console ready|Successfully acquired|not the key writer|could not be bound|signed in email=user09|sign-in' | head -6 | cut -c1-250 | sed "s/^/DIAG round $i:   console: /"
done
echo "PASS: step diag"
