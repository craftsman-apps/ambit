#!/usr/bin/env bash
# Image MCP servers that also speak MCP 2026-07-28 (issue 1196). Needs a kind cluster with Ambit and the test
# Keycloak (test/lib.sh ensure_llm_setup); it is not part of the CI matrix.
#   test/newest-version-servers.sh [namespace]            a fresh install of this checkout
#   test/newest-version-servers.sh [namespace] upgraded   after an upgrade from 0.9.0: run `... setup` on 0.9.0 first,
#                                                         then install this checkout
#   test/newest-version-servers.sh [namespace] setup      only apply the three servers and their rule
set -euo pipefail
NS=${1:-ambit-system}
MODE=${2:-fresh}
cd "$(dirname "$0")/.."
source test/lib.sh
trap 'on_exit $?' EXIT
S=servers.ambitproject.dev
NAMES="nv-time nv-memory nv-thinking"

setup() {
  kubectl -n "$NS" apply -f - >/dev/null <<'YAML'
apiVersion: ambitproject.dev/v1alpha1
kind: Server
metadata: { name: nv-time }
spec: { displayName: Time (newest image), transport: stdio, image: "ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:df26946c682d6fe8c3fc953e623423b882a88d38606f2daa838a15b287e4715a" }
---
apiVersion: ambitproject.dev/v1alpha1
kind: Server
metadata: { name: nv-memory }
spec: { displayName: Memory (newest image), transport: stdio, image: "ghcr.io/stacklok/dockyard/npx/server-memory@sha256:3e6670e5a291ae179762ca7cec8af5bb01888fad30d3df41a248f02a8930d3c5" }
---
apiVersion: ambitproject.dev/v1alpha1
kind: Server
metadata: { name: nv-thinking }
spec: { displayName: Thinking (newest image), transport: stdio, image: "ghcr.io/stacklok/dockyard/npx/server-sequential-thinking@sha256:9628463fdfc46d55bcc37454a05c35769a6fe2e8bb9947939efdbfc323dcd36e" }
---
apiVersion: ambitproject.dev/v1alpha1
kind: AccessRule
metadata: { name: nv-tools }
spec: { groups: [ml-research], servers: [{ name: nv-time }, { name: nv-memory }, { name: nv-thinking }] }
YAML
}
restart_value() { kubectl -n "$NS" get mcpserver "$1" -o jsonpath='{.spec.env[?(@.name=="AMBIT_SERVER_RESTART")].value}'; }
generation() { kubectl -n "$NS" get mcpserver "$1" -o jsonpath='{.metadata.generation}'; }
pod_uid() { kubectl -n "$NS" get pods -l "app=$1,toolhive=true" -o jsonpath='{.items[0].metadata.uid}'; }
listed() { try_tools "$(token user09)"; [[ "$TOOLS" == *nv-time_* && "$TOOLS" == *nv-memory_* && "$TOOLS" == *nv-thinking_* ]]; }

ensure_llm_setup "$NS"
setup
if [[ "$MODE" == setup ]]; then
  # The upgrade check needs 0.9.0 to have asked the servers (that is what locks them): wait until it has their tools.
  for n in $NAMES; do
    wait_for 600 "[[ -n \"\$(kubectl -n '$NS' get $S/$n -o jsonpath='{.status.tools[*].name}')\" ]]" || fail "0 $n: the tools are not read yet"
  done
  FINISHED=1; echo "applied the three servers, and their tools are read"; exit 0
fi
toolhive_settled "$NS" 300 || fail "the ToolHive proxies are still restarting"
for n in $NAMES; do
  kubectl -n "$NS" wait "$S/$n" --for=condition=Ready --timeout=600s >/dev/null || fail "$n is not Ready: $(kubectl -n "$NS" get "$S/$n" -o yaml)"
done
wait_for 180 listed || fail "the three servers' tools are not listed: $TOOLS"
pass "1 the three images are Ready and their tools are listed"

for n in $NAMES; do
  v=$(restart_value "$n")
  if [[ "$MODE" == upgraded ]]; then
    [[ -n "$v" ]] || fail "2 $n was locked by 0.9.0 and has no restart value"
  else
    [[ -z "$v" ]] || fail "2 $n was restarted on a fresh install (value $v): something asked it in a newer version first"
  fi
done
before=$(for n in $NAMES; do echo "$n $(restart_value "$n") $(generation "$n") $(pod_uid "$n")"; done)
kubectl -n "$NS" rollout restart deploy/ambit-controller >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-controller --timeout=180s >/dev/null
sleep 180
after=$(for n in $NAMES; do echo "$n $(restart_value "$n") $(generation "$n") $(pod_uid "$n")"; done)
[[ "$before" == "$after" ]] || fail "2 a restart after a controller restart: before $before / after $after"
pass "2 $MODE: restart values as expected, and no restart after the controller started again"

# A stdio server whose pod is replaced can keep failing calls (-32602, no initialize at its new process) until its proxy is
# restarted (docs/mcp-gateway.md, "Server versions and restarts"). A new session calls it again after that; a later ToolHive
# may repair it by itself, which is a pass too.
mcp_open "$(token user09)"
old=$(pod_uid nv-time)
kubectl -n "$NS" delete pod -l app=nv-time,toolhive=true --wait=false >/dev/null
during=$(mcp_send '{"jsonrpc":"2.0","id":5,"method":"tools/list"}')
echo "3 the open session, while nv-time restarts: $(head -c 600 <<<"$during")"
wait_for 180 '[[ -n "$(pod_uid nv-time)" && "$(pod_uid nv-time)" != "'"$old"'" ]]' || fail "3 the pod was not replaced"
kubectl -n "$NS" wait "$S/nv-time" --for=condition=Ready --timeout=600s >/dev/null || fail "3 nv-time is not Ready again"
repaired=false
for _ in $(seq 1 10); do
  if listed; then
    mcp_open "$(token user09)" # listed opens its session in a subshell
    r=$(call nv-time_get_current_time '{"timezone":"UTC"}')
    [[ "$r" == ok* ]] && { repaired=true; break; }
  fi
  sleep 2
done
if [[ "$repaired" != true ]]; then
  kubectl -n "$NS" rollout restart deployment/nv-time >/dev/null
  kubectl -n "$NS" rollout status deployment/nv-time --timeout=180s >/dev/null
fi
wait_for 180 listed || fail "3 the tools are not listed in a new session: $TOOLS"
mcp_open "$(token user09)"
r=$(call nv-time_get_current_time '{"timezone":"UTC"}')
[[ "$r" == ok* ]] || fail "3 a new session cannot call the restarted server: $r"
pass "3 a deleted server pod: the tools are listed and a new session calls the server ($([[ "$repaired" == true ]] && echo "no proxy restart needed" || echo "after rollout restart deployment/nv-time"))"
