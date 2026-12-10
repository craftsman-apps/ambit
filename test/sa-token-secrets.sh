#!/usr/bin/env bash
# No service account may create a service-account token Secret in Ambit's namespaces (the release and the grants namespace).
# Needs a cluster of Kubernetes 1.30 or later of your own and its KUBECONFIG; it applies only the policy and test objects.
# Usage: KUBECONFIG=<your own file> test/sa-token-secrets.sh
set -euo pipefail
cd "$(dirname "$0")/.."
[ -n "${KUBECONFIG:-}" ] || { echo "set KUBECONFIG to the test cluster's own file"; exit 1; }
fail() { echo "FAIL sa-token-secrets: $1"; exit 1; }
ctx=$(kubectl config current-context)
case "$ctx" in kind-ambit|"") fail "context '$ctx': run on a cluster of your own, never the shared kind-ambit" ;; esac
! kubectl get validatingadmissionpolicy ambit-sa-token-secrets >/dev/null 2>&1 || fail "ambit-sa-token-secrets exists; use a cluster without Ambit"
ns=ambit-system; grants=ambit-system-grants; other=w8-other
! kubectl get ns $other >/dev/null 2>&1 || fail "namespace $other exists; use a cluster without it"
for n in $ns $grants $other; do kubectl get ns $n >/dev/null 2>&1 || kubectl create ns $n >/dev/null; kubectl label ns $n --overwrite kubernetes.io/metadata.name=$n >/dev/null; done
cleanup() { kubectl delete validatingadmissionpolicybinding,validatingadmissionpolicy ambit-sa-token-secrets --ignore-not-found >/dev/null 2>&1 || true
  kubectl delete ns $other --ignore-not-found >/dev/null 2>&1 || true
  for n in $ns $grants; do kubectl -n $n delete secret tok-by-admin tok-by-sa plain-by-sa --ignore-not-found >/dev/null 2>&1 || true
    kubectl -n $n delete rolebinding -l w8test=1 --ignore-not-found >/dev/null 2>&1 || true
    kubectl -n $n delete role,serviceaccount w8-writer --ignore-not-found >/dev/null 2>&1 || true; done; }
trap cleanup EXIT
# The writers: two service accounts (the console's, and one of another component) that may do anything with Secrets.
for n in $ns $grants $other; do
  kubectl -n $n create serviceaccount w8-writer --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n $n create role w8-writer --verb='*' --resource=secrets --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  for u in $ns:w8-writer $ns:ambit-console $other:w8-writer; do
    kubectl -n $n create rolebinding w8-$(tr ':' '-' <<<"$u") --role=w8-writer --user=system:serviceaccount:$u --dry-run=client -o yaml | kubectl label --local -f - w8test=1 -o yaml | kubectl apply -f - >/dev/null
  done
done
helm template ambit charts/ambit -n $ns -f deploy/quickstart.yaml --show-only templates/keys/admission.yaml |
  uv run --no-project --with pyyaml python -c "import sys,yaml
print(yaml.safe_dump_all([d for d in yaml.safe_load_all(sys.stdin) if d and d['metadata']['name']=='ambit-sa-token-secrets']))" | kubectl apply -f - >/dev/null
sleep 5 # the policy takes a moment to be enforced
tok() { printf 'apiVersion: v1\nkind: Secret\nmetadata:\n  name: %s\n  annotations: { kubernetes.io/service-account.name: w8-writer }\ntype: kubernetes.io/service-account-token\n' "$1"; }
msg='service accounts may not create or change service-account token Secrets in the Ambit namespaces'
for sa in $ns:w8-writer $ns:ambit-console; do
  for n in $ns $grants; do
    out=$(tok tok-by-sa | kubectl -n $n --as=system:serviceaccount:$sa create -f - 2>&1) && fail "$sa created a token Secret in $n"
    grep -qF "$msg" <<<"$out" || fail "$sa in $n: refused without the policy message: $out"
  done
done
# A service account of another namespace is a service account too.
out=$(tok tok-by-sa | kubectl -n $ns --as=system:serviceaccount:$other:w8-writer create -f - 2>&1) && fail "a service account of another namespace created a token Secret"
grep -qF "$msg" <<<"$out" || fail "another namespace's account: refused without the policy message: $out"
# A token Secret that exists cannot be pointed at another service account by a service account.
tok tok-by-admin | kubectl -n $ns create -f - >/dev/null || fail "a person (not a service account) must still be able to create a token Secret"
out=$(kubectl -n $ns --as=system:serviceaccount:$ns:ambit-console annotate secret tok-by-admin --overwrite kubernetes.io/service-account.name=other 2>&1) && fail "a service account changed a token Secret"
grep -qF "$msg" <<<"$out" || fail "UPDATE refused without the policy message: $out"
# Not refused: other Secrets by a service account, a token Secret by a person, a token Secret in a namespace that is not Ambit's.
printf 'apiVersion: v1\nkind: Secret\nmetadata: { name: plain-by-sa }\nstringData: { k: v }\n' | kubectl -n $ns --as=system:serviceaccount:$ns:ambit-console create -f - >/dev/null || fail "a service account must still create an ordinary Secret"
tok tok-by-sa | kubectl -n $other --as=system:serviceaccount:$ns:ambit-console create -f - >/dev/null || fail "a token Secret outside Ambit's namespaces is not this policy's business"
echo "PASS sa-token-secrets: service accounts are refused for token Secrets in Ambit's namespaces; ordinary Secrets and people are not affected"
