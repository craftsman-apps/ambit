#!/usr/bin/env bash
# The notifications Secret is fenced against the console's service account (docs/notifications.md). Needs a cluster of
# Kubernetes 1.30 or later and KUBECONFIG for it; it applies only the policy and test objects, not the whole chart.
# Usage: KUBECONFIG=<your own file> test/notify-secret.sh
set -euo pipefail
cd "$(dirname "$0")/.."
[ -n "${KUBECONFIG:-}" ] || { echo "set KUBECONFIG to the test cluster's own file"; exit 1; }
ns=ambit-system
as=--as=system:serviceaccount:$ns:ambit-console
fail() { echo "FAIL notify-secret: $1"; exit 1; }
# The policy has the chart's name: never replace an installed one.
! kubectl get validatingadmissionpolicy ambit-notify-secret-writer >/dev/null 2>&1 || fail "ambit-notify-secret-writer exists; use a cluster without Ambit"
kubectl get ns $ns >/dev/null 2>&1 || kubectl create ns $ns
cleanup() { kubectl delete validatingadmissionpolicybinding,validatingadmissionpolicy ambit-notify-secret-writer --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n $ns delete secret notify-test other-test other-test2 --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n $ns delete role,rolebinding console-secrets --ignore-not-found >/dev/null 2>&1 || true; }
trap cleanup EXIT
kubectl label ns $ns --overwrite kubernetes.io/metadata.name=$ns >/dev/null
# The console may write Secrets in the namespace (as the chart's Role does); only the policy stops it for one of them.
kubectl -n $ns create role console-secrets --verb=get,create,update,patch,delete --resource=secrets --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n $ns create rolebinding console-secrets --role=console-secrets --user=system:serviceaccount:$ns:ambit-console --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n $ns create secret generic notify-test --from-literal=url=https://example.invalid/a --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n $ns create secret generic other-test --from-literal=k=v --dry-run=client -o yaml | kubectl apply -f - >/dev/null
helm template ambit charts/ambit -n $ns -f deploy/quickstart.yaml --show-only templates/keys/admission.yaml \
  --set notifications.enabled=true,notifications.webhook.existingSecret=notify-test |
  uv run --no-project --with pyyaml python -c "import sys,yaml
print(yaml.safe_dump_all([d for d in yaml.safe_load_all(sys.stdin) if d and 'notify-secret' in d['metadata']['name']]))" | kubectl apply -f - >/dev/null
sleep 5 # the policy takes a moment to be enforced
msg='the Ambit console may not write the notifications Secret'
out=$(kubectl -n $ns $as patch secret notify-test --type=merge -p '{"stringData":{"url":"https://example.invalid/b"}}' 2>&1) && fail "console UPDATE was allowed"
grep -qF "$msg" <<<"$out" || fail "UPDATE refused without the policy message: $out"
out=$(kubectl -n $ns $as delete secret notify-test 2>&1) && fail "console DELETE was allowed"
grep -qF "$msg" <<<"$out" || fail "DELETE refused without the policy message: $out"
kubectl -n $ns $as patch secret other-test --type=merge -p '{"stringData":{"k":"w"}}' >/dev/null || fail "console UPDATE of another Secret must work"
kubectl -n $ns $as create secret generic other-test2 --from-literal=k=v >/dev/null || fail "console CREATE of another Secret must work"
kubectl -n $ns patch secret notify-test --type=merge -p '{"stringData":{"url":"https://example.invalid/c"}}' >/dev/null || fail "another writer must still be able to update the Secret"
kubectl -n $ns delete secret notify-test >/dev/null
out=$(kubectl -n $ns $as create secret generic notify-test --from-literal=url=x 2>&1) && fail "console CREATE was allowed"
grep -qF "$msg" <<<"$out" || fail "CREATE refused without the policy message: $out"
echo "PASS notify-secret: the console is refused for the notifications Secret; other Secrets and other writers are not affected"
