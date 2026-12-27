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
NAMES="nv-time nv-clock nv-memory nv-thinking"

setup() {
  kubectl -n "$NS" apply -f - >/dev/null <<'YAML'
apiVersion: ambitproject.dev/v1alpha1
kind: Server
metadata: { name: nv-time }
spec: { displayName: Time (newest image), transport: stdio, image: "ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:df26946c682d6fe8c3fc953e623423b882a88d38606f2daa838a15b287e4715a" }
---
apiVersion: ambitproject.dev/v1alpha1
kind: Server
metadata: { name: nv-clock }
spec: { displayName: Clock (newest image), transport: stdio, image: "ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:df26946c682d6fe8c3fc953e623423b882a88d38606f2daa838a15b287e4715a" }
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
spec: { groups: [ml-research], servers: [{ name: nv-time }, { name: nv-clock }, { name: nv-memory }, { name: nv-thinking }] }
YAML
}
restart_value() { kubectl -n "$NS" get mcpserver "$1" -o jsonpath='{.spec.env[?(@.name=="AMBIT_SERVER_RESTART")].value}'; }
generation() { kubectl -n "$NS" get mcpserver "$1" -o jsonpath='{.metadata.generation}'; }
pod_uid() { kubectl -n "$NS" get pods -l "app=$1,toolhive=true" -o jsonpath='{.items[0].metadata.uid}'; }
listed() { try_tools "$(token user09)"; [[ "$TOOLS" == *nv-time_* && "$TOOLS" == *nv-clock_* && "$TOOLS" == *nv-memory_* && "$TOOLS" == *nv-thinking_* ]]; }
container_id() { kubectl -n "$NS" get pod "$1-0" -o jsonpath='{.status.containerStatuses[0].containerID}' 2>/dev/null; }
restarted_at() { kubectl -n "$NS" get mcpserver "$1" -o jsonpath='{.metadata.annotations.mcpserver\.toolhive\.stacklok\.dev/restarted-at}'; }
# known NAME: Ambit has read the tools of the server pod that runs now, so it can tell when another one takes its place.
known() { [[ "$(kubectl -n "$NS" get mcpserver "$1" -o jsonpath='{.metadata.annotations.ambitproject\.dev/proxy-repair}')" == *"$(pod_uid "$1")/$(container_id "$1")"* ]]; }
# works NAME: a new session calls the server. In a subshell, so that no failed attempt ends the script.
works() { r=$( (mcp_open "$(token user09)" && call "$1_get_current_time" '{"timezone":"UTC"}') 2>/dev/null) || r=; [[ "$r" == ok* ]]; }

ensure_llm_setup "$NS"
setup
if [[ "$MODE" == setup ]]; then
  # The upgrade check needs 0.9.0 to have asked the servers (that is what locks them): wait until it has their tools.
  for n in $NAMES; do
    wait_for 600 "[[ -n \"\$(kubectl -n '$NS' get $S/$n -o jsonpath='{.status.tools[*].name}')\" ]]" || fail "0 $n: the tools are not read yet"
  done
  echo "applied the servers, and their tools are read"; done_step newest-version-servers; exit 0
fi
toolhive_settled "$NS" 300 || fail "the ToolHive proxies are still restarting"
for n in $NAMES; do
  kubectl -n "$NS" wait "$S/$n" --for=condition=Ready --timeout=600s >/dev/null || fail "$n is not Ready: $(kubectl -n "$NS" get "$S/$n" -o yaml)"
done
wait_for 180 listed || fail "the servers' tools are not listed: $TOOLS"
pass "1 the images are Ready and their tools are listed"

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

# A stdio server whose pod, or only its container, is replaced can keep failing calls (no initialize at its new process)
# until its proxy is restarted (docs/mcp-gateway.md, "Server versions and restarts"). Ambit restarts it by itself, and
# a ToolHive that repairs itself passes too: a new session must call the server, with no manual command.
# repaired NAME WHAT OLD COMMAND...: runs COMMAND, waits for the new container, and measures until a call works again.
repaired() {
  local n=$1 what=$2 old start asked
  shift 2
  wait_for 180 "known $n" || fail "3 $n: Ambit has not read the tools of the server pod that runs now"
  old=$(container_id "$n"); asked=$(restarted_at "$n"); start=$SECONDS
  "$@" >/dev/null
  wait_for 180 '[[ -n "$(container_id '"$n"')" && "$(container_id '"$n"')" != "'"$old"'" ]]' || fail "3 $n: $what did not happen"
  wait_for 300 "works $n" || fail "3 $n: no call works 300 s after $what: $r
$(kubectl -n "$NS" get "$S/$n" -o yaml)"
  echo "3 $n, $what: a new session calls the server again after $((SECONDS - start)) s ($([[ "$(restarted_at "$n")" == "$asked" ]] && echo "Ambit restarted nothing" || echo "Ambit restarted the proxy"))"
}
end_container() { # only the container of the server ends; the kubelet starts it again in the same pod
  local node
  node=$(kubectl -n "$NS" get pod "$1-0" -o jsonpath='{.spec.nodeName}')
  docker exec "$node" crictl stop "$(container_id "$1" | sed 's,.*//,,')"
}
mcp_open "$(token user09)"
repaired nv-time "a deleted pod" kubectl -n "$NS" delete pod nv-time-0
before=$(mcp_send '{"jsonrpc":"2.0","id":5,"method":"tools/list"}')
echo "3 the session that was open before: ${before:0:600}"
repaired nv-clock "an ended container" end_container nv-clock
wait_for 180 listed || fail "3 the tools are not listed in a new session: $TOOLS"
pass "3 a replaced server pod and an ended server container: a new session calls the server with no manual command"
done_step newest-version-servers
