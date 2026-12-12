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
ctx=$(kubectl config current-context)
case "$ctx" in kind-ambit|"") fail "context '$ctx': run on a cluster of your own, never the shared kind-ambit" ;; esac
# The policy has the chart's name: never replace an installed one.
! kubectl -n $ns get role ambit-console >/dev/null 2>&1 || fail "Ambit is installed here (role ambit-console exists); use a cluster without Ambit"
! kubectl get validatingadmissionpolicy ambit-notify-secret-writer >/dev/null 2>&1 || fail "ambit-notify-secret-writer exists; use a cluster without Ambit"
kubectl get ns $ns >/dev/null 2>&1 || kubectl create ns $ns
cleanup() { kubectl delete validatingadmissionpolicybinding,validatingadmissionpolicy ambit-notify-secret-writer --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n $ns delete secret notify-test ambit-console-keys ambit-key-test --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n $ns delete role,rolebinding,serviceaccount ambit-console --ignore-not-found >/dev/null 2>&1 || true; }
trap cleanup EXIT
kubectl label ns $ns --overwrite kubernetes.io/metadata.name=$ns >/dev/null
# The console's own Role and service account, as the chart renders them (templates/console/rbac.yaml).
helm template ambit charts/ambit -n $ns -f deploy/quickstart.yaml --show-only templates/console/rbac.yaml | kubectl -n $ns apply -f - >/dev/null
kubectl -n $ns create secret generic notify-test --from-literal=url=https://example.invalid/a --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n $ns create secret generic ambit-console-keys --from-literal=k=v --dry-run=client -o yaml | kubectl apply -f - >/dev/null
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
kubectl -n $ns $as patch secret ambit-console-keys --type=merge -p '{"stringData":{"k":"w"}}' >/dev/null || fail "console UPDATE of another Secret must work"
kubectl -n $ns $as create secret generic ambit-key-test --from-literal=k=v >/dev/null || fail "console CREATE of another Secret must work"
kubectl -n $ns patch secret notify-test --type=merge -p '{"stringData":{"url":"https://example.invalid/c"}}' >/dev/null || fail "another writer must still be able to update the Secret"
kubectl -n $ns delete secret notify-test >/dev/null
out=$(kubectl -n $ns $as create secret generic notify-test --from-literal=url=x 2>&1) && fail "console CREATE was allowed"
grep -qF "$msg" <<<"$out" || fail "CREATE refused without the policy message: $out"
echo "PASS notify-secret: the console is refused for the notifications Secret; other Secrets and other writers are not affected"
