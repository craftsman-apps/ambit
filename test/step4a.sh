#!/usr/bin/env bash
# Step 4a acceptance: Server + AccessRule.servers -> ambit-controller -> ToolHive MCPServer, one multiplexed
# AgentgatewayBackend and a per-tool access policy. Journeys U5 (each group sees only its tools) and
# U3 for tools (a denied tool is refused), plus A1's "nobody reaches a server except through the gateway".
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a

policy_expr() { kubectl -n "$NS" get agentgatewaypolicy ambit-mcp-access -o jsonpath='{.spec.backend.mcp.authorization.policy.matchExpressions[0]}'; }
wait_for() { # wait_for DESCRIPTION CONDITION: evaluates CONDITION every second for 60 s
  for _ in $(seq 1 60); do eval "$2" && return 0; sleep 1; done
  fail "$1"
}

ensure_llm_setup "$NS"   # Keycloak, SSO and gateway values (values-sso.yaml turns MCP on)
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null

# 1 · servers running in ToolHive, rules compiled, generated backend and policy accepted
kubectl -n "$NS" wait "servers.$G" --all --for=condition=Ready --timeout=300s >/dev/null ||
  fail "1 servers not Ready: $(kubectl -n "$NS" get "servers.$G" -o wide)"
kubectl -n "$NS" wait "accessrules.$G" --all --for=condition=Ready --timeout=60s >/dev/null || fail "1 access rules not Ready"
kubectl -n "$NS" wait agentgatewaybackend/ambit-mcp --for=condition=Accepted --timeout=60s >/dev/null || fail "1 backend not accepted"
# Policies report per attachment point (status.ancestors), not at the top level.
wait_for "1 access policy not accepted" '[[ $(kubectl -n "$NS" get agentgatewaypolicy ambit-mcp-access -o jsonpath="{.status.ancestors[*].conditions[?(@.type==\"Accepted\")].status}") == True ]]'
pass "1 2 servers Ready in ToolHive; backend and access policy accepted by agentgateway"

# 2 · no token
code=$(command curl -s -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}' "$MCP")
[[ "$code" =~ ^40[13]$ ]] || fail "2 request without a token returned $code"
pass "2 no token -> 401 or 403 (the Require rule answers 403: JWT auth is permissive)"

# 3 · U5: user01 (eng) sees exactly the one tool her rule names
tools "$(token user01)"
[[ "$TOOLS" == "time_get_current_time" ]] || fail "3 user01 sees: $TOOLS"
pass "3 user01 (eng) tools/list: $TOOLS"

# 4 · allowed call works; tools outside her rule are refused, on the same server and on another
at_case_where 4 AT-SCOPE-01
r=$(call time_get_current_time '{"timezone":"Asia/Seoul"}')
[[ "$r" == ok*Asia/Seoul* ]] || fail "4 allowed call: $r"
r1=$(call time_convert_time '{"source_timezone":"UTC","time":"12:00","target_timezone":"Asia/Seoul"}')
r2=$(call everything_echo '{"message":"hello"}')
[[ "$r1" == error* && "$r2" == error* ]] || fail "4 denied calls went through: $r1 / $r2"
pass "4 user01: get_current_time ok; convert_time and everything_echo refused ($r1)"

# 5 · user09 (ml-research) gets every tool on both servers
tools "$(token user09)"
n=$(wc -w <<<"$TOOLS" | tr -d ' ')
[[ "$TOOLS" == *everything_echo* && "$TOOLS" == *time_convert_time* && "$TOOLS" == *time_get_current_time* && $n -ge 15 ]] ||
  fail "5 user09 sees: $TOOLS"
r=$(call everything_echo '{"message":"hello from user09"}')
[[ "$r" == ok*"hello from user09"* ]] || fail "5 user09 echo: $r"
pass "5 user09 (ml-research) sees $n tools and calls everything_echo"

# 6 · deny by default: with no rule for her group, user09 sees nothing
at_case_where 6 AT-SCOPE-01
kubectl -n "$NS" delete "accessrules.$G" ml-research-tools >/dev/null
wait_for "6 policy still names ml-research after the rule was deleted" '[[ $(policy_expr) != *ml-research* ]]'
wait_for "6 user09 still sees tools: $TOOLS" 'try_tools "$(token user09)"; [[ -z "$TOOLS" ]]'
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null
wait_for "6 rule not restored" '[[ $(policy_expr) == *ml-research* ]]'
pass "6 no rule for ml-research -> user09's tools/list is empty; rule restored"

# 7 · a rule naming a missing server says which name
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: typo-tools }
spec: { groups: [eng], servers: [{ name: tiem }] }
YAML
wait_for "7 typo rule not reported" '[[ $(kubectl -n "$NS" get "accessrules.$G" typo-tools -o jsonpath="{.status.conditions[?(@.type==\"Ready\")].reason}") == UnknownServer ]]'
msg=$(kubectl -n "$NS" get "accessrules.$G" typo-tools -o jsonpath='{.status.conditions[?(@.type=="Ready")].message}')
kubectl -n "$NS" delete "accessrules.$G" typo-tools >/dev/null
[[ "$msg" == *tiem* ]] || fail "7 message: $msg"
pass "7 rule with an unknown server -> Ready=False UnknownServer: $msg"

# 8 · a manual edit that opens every tool to everyone is reverted
want=$(policy_expr)
kubectl -n "$NS" patch agentgatewaypolicy ambit-mcp-access --type=json \
  -p '[{"op":"replace","path":"/spec/backend/mcp/authorization/policy/matchExpressions","value":["true"]}]' >/dev/null
wait_for "8 manual edit not reverted" '[[ $(policy_expr) == "$want" ]]'
pass "8 manual edit of the access policy reverted by the controller"

# 9 · GitOps rules: owners set, no Argo CD metadata, Ambit objects' spec never written
for o in mcpserver/time agentgatewaybackend/ambit-mcp agentgatewaypolicy/ambit-mcp-access; do
  kubectl -n "$NS" get "$o" -o json | uv run --no-project python -c '
import json,sys
md=json.load(sys.stdin)["metadata"]; kind=sys.argv[1]
refs=md.get("ownerReferences",[])
assert refs and all(r["kind"]=="Server" for r in refs), refs
if kind.startswith("mcpserver/"): assert len(refs)==1 and refs[0]["name"]=="time" and refs[0].get("controller"), refs
else: assert sorted(r["name"] for r in refs)==["everything","time"] and not any(r.get("controller") for r in refs), refs
assert not [k for k in md.get("annotations",{}) if k.startswith("argocd.argoproj.io/")], md.get("annotations")
assert "app.kubernetes.io/instance" not in md.get("labels",{}), md.get("labels")' "$o" || fail "9 $o breaks a GitOps rule"
done
gens=$(kubectl -n "$NS" get "servers.$G" -o jsonpath='{range .items[*]}{.metadata.generation}{" "}{end}')
[[ -z "$(tr -d '1 ' <<<"$gens")" ]] || fail "9 controller changed a Server's spec (generations: $gens)"
pass "9 MCPServer owned by its Server; shared backend and policy owned by every Server; no Argo CD metadata"

at_case_where 10 AT-GHSA-26p7-8458-rq2q
# 10 · only the gateway reaches MCP servers. The same probe with the gateway's label is the control:
# it must get an HTTP answer, so the blocked case is the NetworkPolicy and not DNS or the image.
# probe NAME [LABELS]: HTTP status from a pod calling the ToolHive proxy directly. Runs to completion and
# reads the log: attaching with "kubectl run -i" loses the output when the pod finishes first.
probe() {
  kubectl -n "$NS" delete pod "$1" --ignore-not-found >/dev/null
  kubectl -n "$NS" run "$1" --restart=Never --image="$CURL_IMAGE" ${2:+--labels="$2"} --command -- \
    curl -s -o /dev/null -w 'R:%{http_code} %{exitcode}' --max-time 5 -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
    -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' "http://mcp-time-proxy.$NS.svc:8080/mcp" >/dev/null
  # A blocked request times out, curl exits non-zero and the pod ends Failed: wait for either phase.
  for _ in $(seq 1 120); do
    [[ $(kubectl -n "$NS" get pod "$1" -o jsonpath='{.status.phase}' 2>/dev/null) =~ ^(Succeeded|Failed)$ ]] && break; sleep 1
  done
  kubectl -n "$NS" logs "$1" 2>/dev/null | tail -1
  kubectl -n "$NS" delete pod "$1" --wait=false >/dev/null
}
allowed=$(probe mcp-probe-gw gateway.networking.k8s.io/gateway-name=ambit)
blocked=$(probe mcp-probe)
[[ "$allowed" =~ ^R:[1-5][0-9][0-9]\ 0$ ]] || fail "10 control probe with the gateway label got no HTTP answer ($allowed)"
[[ "$blocked" == "R:000 28" ]] || fail "10 direct request to the ToolHive proxy did not time out (want R:000 28, got $blocked)"
pass "10 direct request from a non-gateway pod blocked (timeout, $blocked); same request with the gateway label answered ($allowed)"

at_case_where 11 AT-SUPPLY-01
# 11 · digest pinning is enforced by the API server, and deleting a Server removes its pods and tools
if kubectl -n "$NS" apply -f - >/dev/null 2>"$W/err" <<YAML
apiVersion: $G/v1alpha1
kind: Server
metadata: { name: tagged }
spec: { image: "ghcr.io/stacklok/dockyard/uvx/mcp-server-time:2026.8.18" }
YAML
then fail "11 a Server with a tag instead of a digest was accepted"; fi
grep -q 'spec.image' "$W/err" && grep -q 'Invalid value: "ghcr.io/stacklok/dockyard/uvx/mcp-server-time:2026.8.18"' "$W/err" && grep -q '@sha256' "$W/err" ||
  fail "11 the Server with a tag was refused, but not by the digest schema pattern: $(cat "$W/err")"
# While a Server is deleted and created again, the other servers' users must keep working (risk 16: a Service
# backendRef made agentgateway drop the whole shared backend, HTTP 500 for every user). user01 may use only time.
# A server joins the list only once it answers, so a booting one must not slow them either (it took ~10 s per
# request: agentgateway introduces every new session to every target). A deleted server's pod may still hold its
# connections for a moment (up to the 2 s connect timeout, twice per probe), hence 8 s, not less.
AL=$(token user01); : > "$W/probes"
( set +e  # one timed-out curl must not end the probe loop (set -e is inherited)
  while :; do
    t0=$(perl -MTime::HiRes=time -e 'printf "%d", time*1000')
    # agentgateway v1.8 ends a session ("session not found", HTTP 404 on the next request) when the targets of its backend change, as this check does on
    # purpose; the MCP specification says the client then starts a new session. A probe does the same, once: a session that was in flight at that moment is not a failure.
    for _ in 1 2; do
      c=$(command curl -s -m 30 -D "$W/ph" -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $AL" -H 'Content-Type: application/json' \
        -H 'Accept: application/json, text/event-stream' \
        -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"r16","version":"1"}}}' "$MCP")
      sid=$(awk 'tolower($1)=="mcp-session-id:"{print $2}' "$W/ph" | tr -d '\r'); r=fail; body=""
      if [[ "$c" == 200 && -n "$sid" ]]; then
        body=$(command curl -s -m 30 -H "Authorization: Bearer $AL" -H "Mcp-Session-Id: $sid" -H 'Content-Type: application/json' \
          -H 'Accept: application/json, text/event-stream' -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' "$MCP")
        grep -q get_current_time <<<"$body" && r=ok
      fi
      [[ "$r" == ok || "$body" != "session not found"* ]] && break
    done
    echo "$c $r $(( $(perl -MTime::HiRes=time -e 'printf "%d", time*1000') - t0 ))" >> "$W/probes"
  done ) & probes=$!
kubectl -n "$NS" delete "servers.$G" everything >/dev/null
wait_for "11 MCPServer everything not garbage-collected" '! kubectl -n "$NS" get mcpserver everything >/dev/null 2>&1'
wait_for "11 user09 still sees everything_* tools: $TOOLS" 'try_tools "$(token user09)"; [[ $TOOLS != *everything_* && $TOOLS == *time_get_current_time* ]]'
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null
kubectl -n "$NS" wait "servers.$G" --all --for=condition=Ready --timeout=300s >/dev/null || fail "11 everything not Ready again"
sleep 10; kill "$probes" 2>/dev/null || true; wait "$probes" 2>/dev/null || true
n=$(wc -l <"$W/probes" | tr -d ' '); bad=$(grep -c ' fail ' "$W/probes" || true)
slowest=$(awk '$3>m{m=$3} END{print m+0}' "$W/probes")
[[ "$slowest" -le 8000 ]] || fail "11 another Server's create or delete slowed user01's new sessions: slowest $slowest ms"
[[ "$n" -ge 20 && "$bad" -eq 0 ]] || fail "11 user01's sessions failed while another Server was deleted and created: $bad of $n (codes: $(grep ' fail ' "$W/probes" | cut -d' ' -f1 | sort | uniq -c | tr -s ' \n' ' '))"
pass "11 tag-only image rejected: $(tr -d '\n' <"$W/err" | sed 's/.*spec.image//' | cut -c1-90); deleted Server's tools gone, restored; other users unaffected ($n sessions, 0 failed, slowest $slowest ms)"

# 11b · temporaryFolder (issue 1197): a server that saves files works, and its pod keeps every restriction of a server
# without the setting. The memory server writes its graph to a file; /tmp is the folder's default mount path.
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Server
metadata: { name: memory }
spec:
  image: ghcr.io/stacklok/dockyard/npx/server-memory@sha256:4ad6e5960e34f9aceeb1dee88ebed235bebe1cc63f19f77f6f7544f3db80e584
  env: [{ name: MEMORY_FILE_PATH, value: /tmp/memory.jsonl }]
  temporaryFolder: { sizeMiB: 16 }
---
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: memory-eng }
spec: { groups: [eng], servers: [{ name: memory, tools: [create_entities, read_graph] }] }
YAML
kubectl -n "$NS" wait "servers.$G" memory --for=condition=Ready --timeout=300s >/dev/null ||
  fail "11b memory not Ready: $(kubectl -n "$NS" get "servers.$G" memory -o jsonpath='{.status.conditions}')"
wait_for "11b user01 does not see the memory tools: $TOOLS" 'try_tools "$(token user01)"; [[ " $TOOLS " == *" memory_create_entities "* ]]'
tools "$(token user01)"
r=$(call memory_create_entities '{"entities":[{"name":"ambit-e2e","entityType":"test","observations":["kept in the temporary folder"]}]}')
[[ "$r" == ok*ambit-e2e* ]] || fail "11b create_entities: $r"
r=$(call memory_read_graph '{}')
[[ "$r" == ok*ambit-e2e*"kept in the temporary folder"* ]] || fail "11b the entity was not read back: $r"
restrictions() { # restrictions SERVER: the pod and container security settings of the server's StatefulSet
  kubectl -n "$NS" get statefulset "$1" -o jsonpath='{.spec.template.spec.securityContext} {.spec.template.spec.containers[?(@.name=="mcp")].securityContext}'
}
[[ "$(restrictions memory)" == "$(restrictions time)" && "$(restrictions memory)" == *'"readOnlyRootFilesystem":true'* ]] ||
  fail "11b the folder changed the restrictions: $(restrictions memory) / $(restrictions time)"
for want in '"runAsNonRoot":true' '"allowPrivilegeEscalation":false' '"drop":["ALL"]' '"type":"RuntimeDefault"'; do
  [[ "$(restrictions memory)" == *"$want"* ]] || fail "11b the server with a folder lacks $want: $(restrictions memory)"
done
vol=$(kubectl -n "$NS" get statefulset memory -o jsonpath='{.spec.template.spec.volumes}')
[[ "$vol" == '[{"emptyDir":{"sizeLimit":"16Mi"},"name":"ambit-tmp"}]' ]] || fail "11b volumes: $vol"
[[ -z "$(kubectl -n "$NS" get statefulset time -o jsonpath='{.spec.template.spec.volumes}')" ]] || fail "11b a Server without the setting has a volume"
kubectl -n "$NS" delete "servers.$G/memory" "accessrules.$G/memory-eng" >/dev/null
wait_for "11b MCPServer memory not garbage-collected" '! kubectl -n "$NS" get mcpserver memory >/dev/null 2>&1'
pass "11b memory server with a temporary folder: entity created and read back; one emptyDir of 16Mi; same security settings as time"

# 12 · chart renders identically with MCP on
helm template ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml > "$W/r1"
helm template ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml > "$W/r2"
cmp -s "$W/r1" "$W/r2" || fail "12 two renders differ"
pass "12 chart renders identically"
done_step 4a
