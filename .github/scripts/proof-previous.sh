#!/usr/bin/env bash
# Install the previous release on the kind cluster of the release run (release-proof.yml), from its published files only:
# the dependency CRDs (crds.yaml of its GitHub release) and the charts and image in ghcr.io, as docs/install.md says.
#   .github/scripts/proof-previous.sh install 0.8.3 "$RUNNER_TEMP/previous"
# Writes in the directory: ambit/ (the previous chart, unpacked) and values.yaml (its console image). test/bench.sh and the other
# suites run `helm upgrade ambit charts/ambit`: with AMBIT_CHART=<dir>/ambit and AMBIT_EXTRA_VALUES=<dir>/values.yaml
# (test/lib.sh) that upgrade keeps the previous chart and image, so the suite measures the previous release, not the candidate.
# Run it from the repository root with KUBECONFIG naming the kind cluster of the run (context kind-ambit).
set -euo pipefail
[[ ${1:-} == install && $# -eq 3 ]] || { echo "usage: proof-previous.sh install <version without v> <directory>" >&2; exit 2; }
version=$2 dir=$3
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "proof-previous: not a release version (x.y.z): $version" >&2; exit 2; }
[[ "$(kubectl config current-context 2>/dev/null)" == kind-ambit ]] || { echo "proof-previous: the kubectl context must be kind-ambit" >&2; exit 1; }
ns=ambit-system
mkdir -p "$dir"

curl -fsSL --retry 3 "https://github.com/craftsman-apps/ambit/releases/download/v$version/crds.yaml" -o "$dir/crds.yaml" ||
  { echo "::error::no crds.yaml in the release v$version: is $version published?"; exit 1; }
kubectl apply --server-side --force-conflicts -f "$dir/crds.yaml" > /dev/null
helm install ambit-crds "oci://ghcr.io/craftsman-apps/charts/ambit-crds" --version "$version" -n "$ns" --create-namespace --wait --timeout 10m > /dev/null ||
  { echo "::error::helm install ambit-crds $version failed"; exit 1; }
kubectl label namespace "$ns" pod-security.kubernetes.io/enforce=baseline --overwrite > /dev/null
kubectl -n "$ns" apply -f test/keycloak/keycloak.yaml > /dev/null
kubectl -n "$ns" rollout status deploy/keycloak --timeout=300s > /dev/null

helm pull "oci://ghcr.io/craftsman-apps/charts/ambit" --version "$version" --untar --untardir "$dir" > /dev/null ||
  { echo "::error::helm pull ambit $version failed"; exit 1; }
cat > "$dir/values.yaml" <<YAML
console:
  image:
    repository: ghcr.io/craftsman-apps/ambit-console
    tag: "$version"
    pullPolicy: IfNotPresent
YAML
# The same values files as test/bench.sh uses (kind, the Keycloak test identity provider), with the published image last.
helm install ambit "$dir/ambit" -n "$ns" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml -f "$dir/values.yaml" \
  --wait --timeout 10m > /dev/null || { echo "::error::helm install ambit $version failed"; exit 1; }
echo "installed ambit and ambit-crds $version from the published charts"
kubectl -n "$ns" get deploy -o wide
