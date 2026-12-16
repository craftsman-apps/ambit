#!/usr/bin/env bash
# Check Ambit's pods against the Kubernetes Pod Security "restricted" profile.
#
# For every namespace with Ambit pods, asks the API server with
#   kubectl label --dry-run=server --overwrite ns <ns> pod-security.kubernetes.io/enforce=restricted
# and records the warnings (pod, rule). Writes the result as JSON, applies
# security/pod-security-exceptions.json and fails on a (pod, rule) that is not excepted with a
# reason. Run after the install (e2e part a of ci.yml, release run package AP8):
#
#   .github/scripts/pod-security.sh --output scan-results/pod-security.json
#
# Options: --output FILE (required), --exceptions FILE, --namespace NAME (repeat; default: find
# the namespaces with Ambit pods).
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)

output=
exceptions=$root/security/pod-security-exceptions.json
namespaces=()
while [ $# -gt 0 ]; do
  case "$1" in
    --output) output=${2:?--output needs a file}; shift 2 ;;
    --exceptions) exceptions=${2:?--exceptions needs a file}; shift 2 ;;
    --namespace) namespaces+=("${2:?--namespace needs a name}"); shift 2 ;;
    *) echo "pod-security: unknown argument: $1" >&2; exit 2 ;;
  esac
done
[ -n "$output" ] || { echo "pod-security: --output FILE is required" >&2; exit 2; }
mkdir -p "$(dirname "$output")"

context=$(kubectl config current-context 2>/dev/null || true)
[ -n "$context" ] || { echo "FAIL pod-security: no current kubectl context" >&2; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

kubectl get pods -A -o json > "$tmp/pods.json" || { echo "FAIL pod-security: cannot list pods" >&2; exit 1; }
kubectl get namespaces -o json > "$tmp/namespaces.json" || { echo "FAIL pod-security: cannot list namespaces" >&2; exit 1; }

if [ ${#namespaces[@]} -eq 0 ]; then
  python3 "$root/.github/scripts/pod-security-parse.py" discover "$tmp/pods.json" "$tmp/namespaces.txt"
else
  printf '%s\n' "${namespaces[@]}" | sort -u > "$tmp/namespaces.txt"
fi

while IFS= read -r ns; do
  [ -n "$ns" ] || continue
  if ! kubectl label --dry-run=server --overwrite namespace "$ns" \
      pod-security.kubernetes.io/enforce=restricted \
      > "$tmp/label-$ns.txt" 2> "$tmp/warnings-$ns.txt"; then
    echo "FAIL pod-security: kubectl label --dry-run=server failed for namespace $ns:" >&2
    cat "$tmp/warnings-$ns.txt" >&2
    exit 1
  fi
done < "$tmp/namespaces.txt"

python3 "$root/.github/scripts/pod-security-parse.py" parse \
  "$tmp/pods.json" "$tmp/namespaces.txt" "$tmp" "$tmp/raw.json" "$tmp/namespaces.json"

status=0
if ! python3 "$root/.github/scripts/pod-security-gate.py" \
    --result "$tmp/raw.json" --exceptions "$exceptions" --output "$output"; then
  status=1
fi
exit "$status"
