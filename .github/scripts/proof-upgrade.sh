#!/usr/bin/env bash
# `ambit upgrade` of the previous release on the kind cluster of the release run to the candidate (release-proof.yml): the
# upgrade a customer makes, with the development CLI in bin/ambit and the chart of the checkout.
# Run it from the repository root with KUBECONFIG naming the kind cluster of the run (context kind-ambit).
set -euo pipefail
cat > "$RUNNER_TEMP/candidate-image.yaml" <<'YAML'
console:
  image:
    repository: ambit-console
    tag: dev
    pullPolicy: Never
YAML
# Exit 3 is "installed and ready, a production check failed": a one-node kind cluster fails some production checks.
rc=0
bin/ambit --kubeconfig "$KUBECONFIG" --context kind-ambit --namespace ambit-system upgrade --reuse-values \
  -f "$RUNNER_TEMP/candidate-image.yaml" --chart-dir charts --yes || rc=$?
[ "$rc" = 0 ] || [ "$rc" = 3 ] || { echo "::error::ambit upgrade exited $rc"; exit 1; }
kubectl -n ambit-system get deploy,statefulset -o wide
for r in $(kubectl -n ambit-system get deploy,statefulset -o name); do kubectl -n ambit-system rollout status "$r" --timeout=300s; done
