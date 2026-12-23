#!/usr/bin/env bash
# Step c8 acceptance: contract C8 alone, so an MCP e2e part also checks the answers for unknown MCP names.
# test/contracts.sh and test/upgrade.sh run the same check through test/c8.sh.
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
source test/c8.sh
G=ambitproject.dev
cleanup() {
  kubectl -n "$NS" delete -f test/protection/objects.yaml --ignore-not-found >/dev/null 2>&1 || true
}
trap 'rc=$?; cleanup; on_exit "$rc"' EXIT

ensure_llm_setup "$NS"
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null
kubectl -n "$NS" wait "servers.$G" --all --for=condition=Ready --timeout=300s >/dev/null || fail "C8 MCP servers not Ready"
toolhive_settled "$NS" 300 || fail "C8 the ToolHive proxies are still restarting"
c8_check
pass "C8 MCP names: unknown, denied and deferred-pin calls get HTTP 400 application/json -32602 with the exact id (a tool call: not available or does not exist), headers except Date and bytes matching a denied call on every protocol version tested; session and protocol errors pass through unchanged"
done_step c8
