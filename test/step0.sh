#!/usr/bin/env bash
# Step 0 acceptance: GatewayClass accepted, Gateway programmed, proxy running, the host port of the cluster reaches it.
set -euo pipefail
NS=${1:-ambit-system}
# AMBIT_HOST_PORT: the host port of your own cluster (CI: 8080; the shared local Ambit's 8080 and 8443 are refused).
PORT=${AMBIT_HOST_PORT:-}; [ -z "$PORT" ] && [ -n "${CI:-}" ] && PORT=8080
if [ -z "$PORT" ] || { [ -z "${CI:-}" ] && [ "${AMBIT_ALLOW_DEFAULT_PORT:-}" != 1 ] && { [ "$PORT" = 8080 ] || [ "$PORT" = 8443 ]; }; }; then
  echo "FAIL: set AMBIT_HOST_PORT to the host port of a cluster of your own (not 8080 or 8443; see docs/maintainers/step-tests.md)"; exit 1
fi
kubectl wait gatewayclass/agentgateway --for=condition=Accepted --timeout=120s
kubectl -n "$NS" wait gateway/ambit --for=condition=Programmed --timeout=180s
# Programmed means config accepted, not that the proxy pod is up.
kubectl -n "$NS" wait deploy -l gateway.networking.k8s.io/gateway-name=ambit --for=condition=Available --timeout=180s
# No routes exist yet, so the proxy itself must answer 404. 000 means nothing is listening.
code=000
for _ in $(seq 1 15); do
  code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 3 http://127.0.0.1:$PORT/ || true)
  [ "$code" = "404" ] && break
  sleep 2
done
[ "$code" = "404" ] || { echo "FAIL: expected 404 from agentgateway on :$PORT, got $code"; exit 1; }
echo "PASS: step 0"  # no lib.sh and no EXIT trap here, so a failure keeps its exit code
