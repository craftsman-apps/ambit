#!/usr/bin/env bash
# Step fd: the public front door (frontDoor.*, docs/front-door.md), key-only. A second Gateway, ambit-public, with HTTPS
# only, one host and one route. This step checks that nothing private is reachable on it, that only a valid MCP key passes,
# that the limits count what they should, and that the Gateway keeps working when a pod restarts or the limiter is down.
# Nothing is exposed: the test reaches the pods through kubectl port-forward on random local ports.
# Server `time` is on the front door (acknowledged); server `everything` is private. Both are allowed to the key's owner by an
# AccessRule, so only the front door's own backend keeps the second one out. Run after `make install`.
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
source test/frontdoor/lib.sh
G=ambitproject.dev
PUB=mcp-public.localtest.me
CH_POD=ambit-clickhouse-0
ch() { kubectl -n "$NS" exec "$CH_POD" -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1"; }
# values used by every helm upgrade of this step; the limits are high so the other checks never reach them (check 7 lowers them)
fdset() { helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/frontdoor/values.yaml \
  --set frontDoor.rateLimit.perCredentialPerMinute=600 --set frontDoor.rateLimit.perSourcePerMinute=100000 --set frontDoor.rateLimit.perPodPerSecond=200 \
  "$@" --wait --timeout 5m >/dev/null; }
cleanup() {
  stop_forwards
  kubectl -n "$NS" delete configmap ambit-offboarded --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" patch "servers.$G" time --type json -p '[{"op":"remove","path":"/spec/frontDoor"}]' >/dev/null 2>&1 || true
  kubectl -n "$NS" patch "servers.$G" everything --type json -p '[{"op":"remove","path":"/spec/frontDoor"}]' >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "servers.$G" fd-unack fd-conn --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "accessrules.$G" fd-time --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete httproute fd-evil fd-other --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" scale deploy/ambit-ratelimit --replicas=1 >/dev/null 2>&1 || true
  drop_forged_keys
  kubectl -n "$NS" scale statefulset/ambit-valkey --replicas=1 >/dev/null 2>&1 || true
  for id in ${KEYIDS[@]+"${KEYIDS[@]}"}; do api DELETE "/api/keys/$id" >/dev/null 2>&1 || true; done
}
trap 'rc=$?; cleanup; on_exit "$rc"' EXIT

# --- 0 · setup: certificate, install, test servers (one on the front door), keys
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=$PUB" -addext "subjectAltName=DNS:$PUB" -keyout "$W/tls.key" -out "$W/ca.pem" >/dev/null 2>&1
kubectl -n "$NS" create secret tls ambit-public-tls --cert="$W/ca.pem" --key="$W/tls.key" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
rm -f "$W/tls.key"
# Dex issues the gateway tokens (mcp.jwt.dex in test/frontdoor/values.yaml): no Keycloak is needed for this step.
fdset
kubectl -n "$NS" rollout status deploy/ambit-public --timeout=300s >/dev/null
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null
kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: fd-time }
spec: { allSignedIn: true, servers: [{ name: time }, { name: everything }] }
EOF
kubectl -n "$NS" rollout status deploy/ambit-guard --timeout=300s >/dev/null || fail "0 ambit-guard is not running"
kubectl -n "$NS" wait "servers.$G" time everything --for=condition=Ready --timeout=300s >/dev/null || fail "0 servers not Ready"
# the guard hides and refuses a shared server's tools until they are read and pinned
kubectl -n "$NS" wait "servers.$G" time everything --for=condition=ToolsPinned --timeout=300s >/dev/null || fail "0 tools not pinned: $(kubectl -n "$NS" get "servers.$G" time everything -o jsonpath='{range .items[*]}{.metadata.name}={.status.conditions[*].reason} {end}')"
# time is on the front door, with the acknowledgment; everything is not
kubectl -n "$NS" patch "servers.$G" time --type merge -p '{"spec":{"frontDoor":{"enabled":true,"acceptUnmaskedServerMessages":true}}}' >/dev/null
wait_for 120 "kubectl -n '$NS' get agentgatewaybackend ambit-mcp-public >/dev/null && kubectl -n '$NS' get agentgatewaypolicy ambit-mcp-public-access >/dev/null" || fail "0 no public backend for the front-door server"
kubectl -n "$NS" wait agentgatewaybackend/ambit-mcp-public --for=condition=Accepted --timeout=120s >/dev/null || fail "0 public backend not accepted"
wait_server_settled time  # the label restarts the proxy pod and the MCP server pod (issue #562)
PW=$(admin_pw)
sign_in local admin@ambit.local "$PW"
[[ $(api POST /api/test/keys/reset-limits '{}') == 204 ]] || fail "0 reset-limits hook: $(cat "$W/api")"
mkkey fd-mcp mcp; K=$KEY; KID_K=$KID
mkkey fd-llm llm; LK=$KEY
mkkey fd-mcp-2 mcp; K2=$KEY; KID_K2=$KID
public_pods
[[ ${#PODS[@]} -eq 2 ]] || fail "0 want 2 public gateway pods, have: ${PODS[*]}"
PA=$(forward "${PODS[0]}"); PB=$(forward "${PODS[1]}")
KH=(-H "x-api-key: $K")
# the private route lists the time server's tool for this key before the public route is asked (the policy copy is then settled)
privtools() { # the tool names the key sees on the private route
  local sid; command curl -s -D "$W/ph" -o /dev/null -X POST "$MCP" "${MCPH[@]}" -H "x-api-key: $K" -d "$INIT"
  sid=$(awk 'tolower($1)=="mcp-session-id:"{print $2}' "$W/ph" | tr -d '\r')
  command curl -s -o /dev/null -X POST "$MCP" "${MCPH[@]}" -H "x-api-key: $K" -H "Mcp-Session-Id: $sid" -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
  command curl -s -X POST "$MCP" "${MCPH[@]}" -H "x-api-key: $K" -H "Mcp-Session-Id: $sid" -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | awk '/^data: /{print substr($0, 7); next} /^\{/{print}' |
    "${PY[@]}" -c 'import json,sys;print(" ".join(sorted(t["name"] for t in json.loads(sys.stdin.read())["result"]["tools"])))'
}
wait_for 120 '[[ "$(privtools)" == *time_get_current_time* ]]' || fail "0 the private route does not list the time server's tool for the key: '$(privtools 2>&1)'"
# a new key is accepted within seconds; the public Gateway needs the same time
wait_for 120 '[[ $(ptools $PA "${KH[@]}") == *time_get_current_time* ]]' || { pinit "$PA" "${KH[@]}"; fail "0 a valid key does not reach the public backend: status '$PCODE', port '$PA', curl: $(tail -c 300 "$W/pub.err"); a tool list: $(ptools "$PA" "${KH[@]}" 2>&1 | cut -c1-300) $(head -c 300 "$W/pubj")"; }
pass "0 installed; two public gateway pods (${PODS[*]}); a new key lists the front-door server's tools through the public Gateway"

# --- 1 · what is not served: every private path and host is 404 (or no answer) on the public port
not_served() { # not_served PORT PATH [curl args]
  local c; c=$(pub "$1" "$2" "${@:3}")
  [[ "$c" == 404 ]] || fail "1 $2 ${*:3}: HTTP $c, want 404: $(head -c 200 "$W/pub")"
}
for p in / /api/me /api/keys /api/agents /dex/.well-known/openid-configuration /dex/auth /auth/login /scim/v2/Users /connections /.well-known/oauth-protected-resource/mcp /mcp/ /mcp/x /v1/models /v1/chat/completions; do
  not_served "$PA" "$p"
  not_served "$PA" "$p" "${KH[@]}"          # a valid key does not open a private path
done
not_served "$PA" /mcp/anything -X POST "${KH[@]}"
# Another host name on the public port: the listener is bound to one host. The answer is 404, or the TLS handshake is
# refused; never a page of the console, Dex or the LLM host.
HOSTSEEN=""
for h in console.localtest.me llm.localtest.me mcp.localtest.me other.example.com; do
  c=$(command curl -sk -o "$W/pub" -w '%{http_code}' --max-time 15 --resolve "$h:$PA:127.0.0.1" "https://$h:$PA/" || true)
  [[ "$c" == 404 || "$c" == 000 ]] || fail "1 host $h on the public port: HTTP $c: $(head -c 200 "$W/pub")"
  c=$(command curl -sk -o "$W/pub" -w '%{http_code}' --max-time 15 --resolve "$h:$PA:127.0.0.1" -H "x-api-key: $K" "https://$h:$PA/mcp" -X POST -d "$INIT" -H 'Content-Type: application/json' || true)
  [[ "$c" == 404 || "$c" == 000 ]] || fail "1 /mcp with a key under host $h on the public port: HTTP $c: $(head -c 200 "$W/pub")"
  HOSTSEEN="$HOSTSEEN $h=$c"
done
# The Host header alone (valid TLS name, other Host header): the route's host name does not match
c=$(pub "$PA" /mcp -X POST -H 'Host: console.localtest.me' "${MCPH[@]}" -d "$INIT" "${KH[@]}")
[[ "$c" == 404 ]] || fail "1 /mcp with Host console.localtest.me under the public name: HTTP $c: $(head -c 200 "$W/pub")"
# Plain HTTP on the HTTPS port gets no MCP answer
c=$(command curl -s -o "$W/pub" -w '%{http_code}' --max-time 10 "http://127.0.0.1:$PA/mcp" -X POST -d "$INIT" "${KH[@]}" || true)
[[ "$c" != 200 ]] || fail "1 plain HTTP reached MCP: $(head -c 200 "$W/pub")"
pass "1 on the public port: 14 private or unknown paths are 404 with and without a key; other host names:${HOSTSEEN:-none}; plain HTTP: HTTP $c"

# --- 2 · who passes: only a valid MCP key
[[ $(pub "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT") == 403 ]] || fail "2 no key: $(head -c 200 "$W/pub")"
[[ $(pub "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H 'x-api-key: ambit_wrongwrongwrongwrongwrongwrongwrongwrongwro') == 403 ]] || fail "2 wrong key: $(head -c 200 "$W/pub")"
[[ $(pub "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H 'Authorization: Bearer ambit_wrongwrongwrongwrongwrongwrongwrongwrongwro') == 403 ]] || fail "2 wrong bearer key: $(head -c 200 "$W/pub")"
[[ $(pub "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $LK") == 403 ]] || fail "2 an LLM-scoped key: $(head -c 200 "$W/pub")"
[[ $(ptools "$PA" -H "Authorization: Bearer $K") == *time_get_current_time* ]] || fail "2 a valid key in the Authorization header"
[[ $(ptools "$PA" -H "x-api-key: $K") == *time_get_current_time* ]] || fail "2 a valid key in x-api-key"
TOK=$(command curl -s "$BASE/dex/token" -d grant_type=password -d client_id=ambit-cli -d scope="openid email profile" \
  --data-urlencode username=admin@ambit.local --data-urlencode password="$PW" | "${PY[@]}" -c 'import json,sys;print(json.load(sys.stdin)["access_token"])') || fail "2 no token from Dex"
[[ $(pub "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "Authorization: Bearer $TOK") == 403 ]] || fail "2 a company token is accepted on the public Gateway: $(head -c 200 "$W/pub")"
# the same token and the same key on the private route: no regression
[[ $(command curl -s -o /dev/null -w '%{http_code}' -X POST "$MCP" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H "Authorization: Bearer $TOK" -d "$INIT") == 200 ]] || fail "2 the company token no longer works on the private route"
[[ $(command curl -s -o /dev/null -w '%{http_code}' -X POST "$MCP" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H "x-api-key: $K" -d "$INIT") == 200 ]] || fail "2 the key no longer works on the private route"
pass "2 no key, wrong keys, an LLM-scoped key and a company token: 403; a valid MCP key in either header: tools listed; the private route still takes both"
# 2b · one MCP version and no event stream, on both Gateways (docs/mcp-gateway.md, "MCP versions"). Who passes is decided first.
NEW='{"jsonrpc":"2.0","id":3,"method":"server/discover","params":{}}'
[[ $(pub "$PA" /mcp) == 403 ]] || fail "2b a GET without a key on the public Gateway is not refused as before: $(head -c 200 "$W/pub")"
[[ $(pub "$PA" /mcp "${KH[@]}") == 405 ]] || fail "2b a GET with a key on the public Gateway: want 405: $(head -c 200 "$W/pub")"
grep -qi '^allow: POST, DELETE' "$W/pubh" || fail "2b the 405 has no Allow header: $(cat "$W/pubh")"
[[ $(pub "$PA" /mcp -X POST "${MCPH[@]}" "${KH[@]}" -H 'MCP-Protocol-Version: 2026-07-28' -d "$NEW") == 400 ]] && grep -q -- '-32022' "$W/pub" || fail "2b the newest version on the public Gateway: want 400 -32022: $(head -c 300 "$W/pub")"
[[ $(command curl -s -o /dev/null -w '%{http_code}' --max-time 10 -H "x-api-key: $K" -H 'Accept: text/event-stream' "$MCP") == 405 ]] || fail "2b a GET with a key on the private Gateway: want 405"
pass "2b GET: 403 without a key, 405 with one, on the public and private Gateway; the newest version: 400 -32022"

# --- 3 · the key expires and the owner is offboarded: refused on the public Gateway like on the private one
[[ $(api POST "/api/test/keys/$KID_K/expire" "{\"until\":\"$(past)\"}") == 204 ]] || fail "3 expire hook: $(cat "$W/api")"
wait_for 20 '[[ $(pub "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" "${KH[@]}") == 403 ]]' || fail "3 an expired key still works on the public Gateway"
pass "3 an expired key is refused (403) on the public Gateway"
# A long list (800 people before the owner): the policy needs more than one expression, and the owner is on the last one.
LEAVERS=$("${PY[@]}" -c 'import json;print(json.dumps(["a-%04d@example.com" % i for i in range(800)] + ["admin@ambit.local"]))')
kubectl -n "$NS" create configmap ambit-offboarded --from-literal=emails="$LEAVERS" >/dev/null
wait_for 60 '[[ $(pub "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K2") == 403 ]]' || fail "3 an offboarded owner's key still works on the public Gateway"
[[ $(command curl -s -o /dev/null -w '%{http_code}' -X POST "$MCP" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H "x-api-key: $K2" -d "$INIT") == 403 ]] || fail "3 the private route does not refuse the offboarded owner"
kubectl -n "$NS" delete configmap ambit-offboarded >/dev/null
wait_for 60 '[[ $(pub "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K2") == 200 ]]' || fail "3 the key does not work again after reactivation"
pass "3 an offboarded owner's key is refused on both Gateways, and works again when the person is reactivated"

# --- 4 · only the named route may be attached to the public Gateway (admission, server-side dry run)
route() { # route NAME GATEWAY HOST: a route to dry-run
  cat <<EOF2
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: { name: $1 }
spec:
  parentRefs: [{ name: $2 }]
  hostnames: [$3]
  rules: [{ matches: [{ path: { type: PathPrefix, value: / } }], backendRefs: [{ name: ambit-console, port: 8080 }] }]
EOF2
}
out=$(route fd-evil ambit-public "$PUB" | kubectl -n "$NS" apply --dry-run=server -f - 2>&1) && fail "4 a route of another name was admitted on the public Gateway"
grep -q 'only the route ambit-mcp-public' <<<"$out" || fail "4 wrong refusal: $out"
out=$(route ambit-mcp-public ambit-public other.example.com | kubectl -n "$NS" apply --dry-run=server -f - 2>&1) && fail "4 the public route for another host was admitted"
grep -q 'only the route ambit-mcp-public' <<<"$out" || fail "4 wrong refusal (host): $out"
route fd-other ambit console.localtest.me | kubectl -n "$NS" apply --dry-run=server -f - >/dev/null 2>&1 || fail "4 a route of the private Gateway was refused"
# a change of the real route: another path, another backend, another Gateway next to the public one
edit() { # edit PYTHON-STATEMENT: the real route with one change, dry-run
  kubectl -n "$NS" get httproute ambit-mcp-public -o json | "${PY[@]}" -c "
import json, sys
o = json.load(sys.stdin)
for k in ('status',): o.pop(k, None)
for k in ('resourceVersion', 'uid', 'creationTimestamp', 'generation', 'managedFields'): o['metadata'].pop(k, None)
$1
print(json.dumps(o))" | kubectl -n "$NS" apply --dry-run=server -f - 2>&1
}
for change in "o['spec']['rules'][0]['matches'][0]['path']['value']='/mcp/x'" \
  "o['spec']['rules'][0]['backendRefs']=[{'name':'ambit-console','port':8080}]" \
  "o['spec']['rules'][0]['matches'][0]['path']['type']='PathPrefix'" \
  "o['spec']['parentRefs'].append({'name':'ambit'})"; do
  out=$(edit "$change") && fail "4 a change of the public route was admitted: $change"
  grep -q 'only the route ambit-mcp-public' <<<"$out" || fail "4 wrong refusal for $change: $out"
done
edit "pass" >/dev/null || fail "4 the unchanged public route was refused"
pass "4 admission: a route of another name, or for another host, is refused on ambit-public, and so is a change of the public route (path, backend, extra Gateway); routes of the private Gateway are not affected"

# --- 5 · the audit record says public, with the caller; a private call says private
cnt() { ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.ingress'] = '$1' AND LogAttributes['ambit.key_id'] = '$KID_K2' AND Timestamp >= now() - INTERVAL 10 MINUTE"; }
wait_for 120 '[[ $(cnt public) -ge 1 && $(cnt private) -ge 1 ]]' || fail "5 audit has no public and private record of key $KID_K2 (public $(cnt public), private $(cnt private))"
who=$(ch "SELECT any(LogAttributes['jwt.email']) FROM otel.otel_logs WHERE LogAttributes['ambit.ingress'] = 'public' AND LogAttributes['ambit.key_id'] = '$KID_K2'")
[[ "$who" == admin@ambit.local ]] || fail "5 the public record names '$who'"
bad=$(ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.ingress'] = 'public' AND LogAttributes['ambit.accessMode'] != 'enforce'")
[[ "$bad" == 0 ]] || fail "5 $bad public records are not in enforce mode"
pass "5 audit: the key's public calls say ambit.ingress=public and name the owner; its private calls say private ($(cnt public) public, $(cnt private) private)"

# --- 6 · an MCP session survives a restart of the public pods, and any pod answers it (shared session key)
kubectl -n "$NS" get secret -o name | grep -i 'ambit-public' >/dev/null && SESSKEY=$(kubectl -n "$NS" get secret -o name | grep -i 'ambit-public' | tr '\n' ' ') || SESSKEY="(none named ambit-public)"
pinit "$PA" -H "x-api-key: $K2"; S1=$PSID
[[ "$PCODE" == 200 && -n "$S1" ]] || fail "6 no session on pod A: $PCODE"
psend "$PA" '{"jsonrpc":"2.0","method":"notifications/initialized"}' -H "x-api-key: $K2" >/dev/null
PSID=$S1; c=$(psend "$PB" '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' -H "x-api-key: $K2")
[[ "$c" == 200 ]] && grep -q time_get_current_time "$W/pubj" || fail "6 pod B does not know the session of pod A: $c $(head -c 200 "$W/pub")"
kubectl -n "$NS" rollout restart deploy/ambit-public >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-public --timeout=300s >/dev/null
reforward
PSID=$S1; wait_for 60 'c=$(psend "$PA" "{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"tools/list\"}" -H "x-api-key: $K2"); [[ "$c" == 200 ]]' || fail "6 the session did not survive the restart of the public pods: $c $(head -c 200 "$W/pub")"
pass "6 an MCP session opened on one public pod is answered by the other and by the new pods after a rollout restart (session secrets: $SESSKEY)"

# --- 7 · limits: per key, per source, per pod, and the limiter down
next_window() { local s; s=$(date +%S); s=$((10#$s)); (( s < 35 )) || sleep $((62 - s)); } # leave 25 s or more in this minute
burst() { # burst N PORT [curl args]: N MCP initialize requests in a row; prints "<ok> <limited> <refused> <other>"
  local n=$1 port=$2; shift 2; local ok=0 lim=0 den=0 other=0 r last=-
  for _ in $(seq 1 "$n"); do
    r=$(pubk "$port" /mcp -X POST "${MCPH[@]}" -d "$INIT" "$@")
    case $r in ok) ok=$((ok+1));; limited) lim=$((lim+1));; refused) den=$((den+1));; *) other=$((other+1)); last=$r;; esac
  done
  echo "$ok $lim $den $other $last"
}
new_window() { local s; s=$(date +%S); s=$((10#$s)); sleep $((62 - s)); } # the start of the next minute (the limits count in fixed minutes)
mkkey fd-mcp-burst mcp; K4=$KEY
mkkey fd-mcp-3 mcp; K3=$KEY
for k in "$K4" "$K3"; do wait_for 60 '[[ $(ptools "$PA" -H "x-api-key: $k") == *time_get_current_time* ]]' || fail "7 a key of this check does not work"; done
fdset --set frontDoor.rateLimit.perCredentialPerMinute=20 >/dev/null
wait_for 150 'rlconfig "$NS" | grep "fd_credential.*requests_per_unit=20" >/dev/null' || fail "7 the ratelimit service did not load the key limit 20: $(rlconfig "$NS" | grep ambit-public)"
next_window
read -r ok lim den other LASTOTHER <<<"$(burst 30 "$PA" -H "x-api-key: $K4")"
(( lim >= 1 && ok >= 1 && ok <= 20 && other == 0 && den == 0 )) || fail "7 per key (limit 20 a minute): $ok ok, $lim limited, $den refused, $other other (${LASTOTHER:-}; curl: $(tail -c 200 "$W/pub.err" 2>/dev/null))"
KEY1_OK=$ok; KEY1_LIM=$lim
[[ $(pubk "$PB" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K3") == ok ]] || fail "7 a second key was limited by the first key's counter"
[[ $(pubk "$PB" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K4") == limited ]] || fail "7 the limited key passed on the other pod (the counter is shared)"
pass "7 per key: of 30 requests with one key, $KEY1_OK passed and $KEY1_LIM were limited in one minute (limit 20); a second key passed; the first key was limited on the other pod too (a shared counter)"
fdset >/dev/null
wait_for 150 'rlconfig "$NS" | grep "fd_credential.*requests_per_unit=600" >/dev/null' || fail "7 the key limit was not restored"

# Request headers that only ambit-router may set; a client's copies must not reach a record (checked in 9).
ROUTERH=(-H 'x-ambit-route: forged-label' -H 'x-ambit-route-reason: forged-reason' -H 'x-ambit-config: forged' -H 'x-ambit-classifier-input-tokens: 999' -H 'x-ambit-classifier-output-tokens: 999')
# per source: counts EVERY request of an address before authentication and before the route is matched (#390): no key, a wrong
# key, an unknown path and a valid key all use the same counter. Over the limit the answer is 429.
fdset --set frontDoor.rateLimit.perSourcePerMinute=30 >/dev/null
wait_for 150 'rlconfig "$NS" | grep "fd_source.*requests_per_unit=30" >/dev/null' || fail "7 the ratelimit service did not load the source limit 30: $(rlconfig "$NS" | grep ambit-public)"
reforward  # a port-forward that sat idle may be gone
new_window  # the source counter of this minute holds every request of the checks before: start in a new minute
read -r nok nlim nden nother LASTOTHER <<<"$(burst 40 "$PA")"       # no key: 403 until the source is over its limit, then 429
(( nden >= 1 && nden <= 30 && nlim >= 10 && nok == 0 && nother == 0 )) || fail "7 requests without a key (source limit 30): $nok ok, $nlim limited, $nden refused, $nother other (${LASTOTHER:-}; want some 403, then 429, from the 31st request on)"
SRC_DEN=$nden; SRC_LIM=$nlim
[[ $(pubk "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K3") == limited ]] || fail "7 a valid key from the source that is over its limit was not limited"
[[ $(pubk "$PB" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K4") == limited ]] || fail "7 another key from the limited source was not limited on the other pod (the source counter is shared by all keys and pods)"
pass "7 per source: of 40 requests without a key, $SRC_DEN were refused (403) and $SRC_LIM were limited (429, limit 30 a minute); then a valid key from the same source, on either pod, was limited too"
new_window
n404=0; n429=0; nx=0
for _ in $(seq 1 40); do c=$(pub "$PA" /nothing "${ROUTERH[@]}"); case $c in 404) n404=$((n404+1));; 429) n429=$((n429+1));; *) nx=$((nx+1));; esac; done
(( n404 >= 1 && n404 <= 30 && n429 >= 1 && nx == 0 )) || fail "7 unknown path (source limit 30): $n404 not found, $n429 limited, $nx other (want 404 until the limit, then 429)"
pass "7 per source: of 40 requests for an unknown path, $n404 got 404 and $n429 were limited (429): requests the route does not match are counted too"
fdset >/dev/null
wait_for 150 'rlconfig "$NS" | grep "fd_source.*requests_per_unit=100000" >/dev/null' || fail "7 the source limit was not restored"

# per pod, and the ratelimit service down: FailOpen keeps serving and the per-pod limit still applies; FailClosed refuses
fdset --set frontDoor.rateLimit.perPodPerSecond=3 >/dev/null
kubectl -n "$NS" scale deploy/ambit-ratelimit --replicas=0 >/dev/null
kubectl -n "$NS" wait --for=delete pod -l app.kubernetes.io/name=ambit-ratelimit --timeout=60s >/dev/null
sleep 3
[[ $(pubk "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K3") == ok ]] || fail "7 FailOpen: with the ratelimit service down a single request did not pass"
rm -f "$W"/burst.*
for i in $(seq 1 40); do ( pubk "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K3" > "$W/burst.$i" ) & done; wait
pp=$(cat "$W"/burst.* | sort | uniq -c | tr '\n' ' ')
grep -q limited "$W"/burst.* || fail "7 the per-pod limit (3 a second) did not apply with the ratelimit service down: $pp"
pass "7 per pod: with the ratelimit service down (FailOpen) a single request passes and 40 at once are limited by the pod: $pp"
# helm upgrade brings the ratelimit Deployment back to 1 replica: change the setting first, then stop the service again
fdset --set frontDoor.rateLimit.perPodPerSecond=200 --set frontDoor.rateLimit.failureMode=FailClosed >/dev/null
kubectl -n "$NS" scale deploy/ambit-ratelimit --replicas=0 >/dev/null
kubectl -n "$NS" wait --for=delete pod -l app.kubernetes.io/name=ambit-ratelimit --timeout=60s >/dev/null
wait_for 90 '[[ $(pub "$PA" /nothing) == 403 ]]' ||
  fail "7 FailClosed: with the ratelimit service down a request still passed (policy failureMode: $(kubectl -n "$NS" get agentgatewaypolicy ambit-public-limits -o jsonpath='{.spec.traffic.rateLimit.global.failureMode}'))"
FC=$(pub "$PA" /nothing)   # without the source check this path is 404: a 403 comes from the check that cannot be reached
[[ "$FC" == 403 ]] || fail "7 FailClosed: with the ratelimit service down a request for an unknown path got '$FC', want 403 from the source check"
kubectl -n "$NS" scale deploy/ambit-ratelimit --replicas=1 >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-ratelimit --timeout=120s >/dev/null
fdset >/dev/null
wait_for 90 '[[ $(pubk "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K3") == ok ]]' || fail "7 the front door does not recover when the ratelimit service is back"
pass "7 FailClosed with the ratelimit service down: an unknown path got HTTP $FC (it is 404 when the check works; here the source check cannot be reached, so the request is refused before the route is matched); back to normal when the service returns"

# Valkey down while the ratelimit service runs: the service reports its error as HTTP 400 on /json, so the source check
# refuses every request, whatever frontDoor.rateLimit.failureMode says (it applies when the service cannot be reached).
kubectl -n "$NS" scale statefulset/ambit-valkey --replicas=0 >/dev/null
kubectl -n "$NS" wait --for=delete pod -l app.kubernetes.io/name=ambit-valkey --timeout=60s >/dev/null
wait_for 60 '[[ $(pubk "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K3") == other:400 ]]' || fail "7 Valkey down (FailOpen): want HTTP 400 from the source check, got $(pubk "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K3")"
kubectl -n "$NS" scale statefulset/ambit-valkey --replicas=1 >/dev/null
kubectl -n "$NS" rollout status statefulset/ambit-valkey --timeout=120s >/dev/null
# The ratelimit service reconnects to Valkey one connection at a time: right after one good answer another request can still
# get 400 (seen in the merge queue, 2026-11-26). Ask for 15 good answers in a row, on both pods.
valkey_back() { local p i; for p in "$PA" "$PB"; do for i in $(seq 1 15); do [[ $(pub "$p" /nothing) == 404 ]] || return 1; done; done; }
wait_for 120 'valkey_back' || fail "7 the front door does not recover when Valkey is back (an unknown path: $(pub "$PA" /nothing))"
pass "7 Valkey down with the ratelimit service up: every request is refused with HTTP 400 (documented); back to normal when Valkey returns"

# --- 8 · the client address: direct (this test: the connection) and the PROXY protocol
REQ=(uv run --no-project python -I test/frontdoor/request.py)
# Right after check 7 (Valkey back) the ratelimit service can still answer 400 for a few seconds (documented in docs/front-door.md;
# seen in the merge queue, run 47620219884, right after 15 good answers in a row on each pod): wait for 404; a steady 400 or any other answer still fails.
wait_for 60 '[[ $("${REQ[@]}" "$PA" "$W/ca.pem" "$PUB" /nothing) == 404 ]]' || fail "8 direct: no PROXY header, GET /nothing: $("${REQ[@]}" "$PA" "$W/ca.pem" "$PUB" /nothing) (want 404)"
fdset --set frontDoor.clientAddress=proxyProtocol --set frontDoor.rateLimit.perSourcePerMinute=30 >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-public --timeout=300s >/dev/null
reforward
wait_for 60 '[[ $("${REQ[@]}" "$PA" "$W/ca.pem" "$PUB" /nothing --proxy 203.0.113.7) == 404 ]]' || fail "8 a request with a PROXY header is not answered: $("${REQ[@]}" "$PA" "$W/ca.pem" "$PUB" /nothing --proxy 203.0.113.7)"
wait_for 90 'rlconfig "$NS" | grep "fd_source.*requests_per_unit=30" >/dev/null' || fail "8 source limit 30 not loaded"
new_window  # all 40 requests must fall in ONE minute (the limit counts in fixed minutes): start at the beginning of one
t0=$SECONDS
a=0
# 203.0.113.7 floods the door with a WRONG key (403, never authenticated): the source limit must still count it (#390)
for _ in $(seq 1 40); do c=$("${REQ[@]}" "$PA" "$W/ca.pem" "$PUB" /mcp --proxy 203.0.113.7 --header "x-api-key: ambit_wrongwrongwrongwrongwrongwrongwrongwrongwro" --post "$INIT"); [[ "$c" == 429 ]] && a=$((a+1)); done
c8=$("${REQ[@]}" "$PA" "$W/ca.pem" "$PUB" /mcp --proxy 203.0.113.8 --header "x-api-key: $K3" --post "$INIT")
(( a >= 1 )) || fail "8 203.0.113.7 was never limited with a wrong key ($a of 40; the last answer of 203.0.113.8: $c8; the 40 requests took $((SECONDS - t0)) s, 58 s or more means they may have split over two limit windows)"
[[ "$c8" == 200 ]] || fail "8 203.0.113.8 got '$c8' while 203.0.113.7 was limited: the limit does not use the address in the PROXY header"
wait_for 120 '[[ $(ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['"'"'ambit.ingress'"'"'] = '"'"'public'"'"' AND Timestamp >= now() - INTERVAL 5 MINUTE AND LogAttributes['"'"'client.address'"'"'] = '"'"'203.0.113.7'"'"'") -ge 1 ]]' || fail "8 the audit record does not carry the proxied client address"
# last: a connection that the gateway refuses can end kubectl's port-forward
[[ $("${REQ[@]}" "$PA" "$W/ca.pem" "$PUB" /nothing) == refused ]] || fail "8 a connection without a PROXY header was served (a caller could choose its own address)"
pass "8 PROXY protocol: no header: refused; 203.0.113.7 was limited ($a of 40 requests with a wrong key, limit 30) while a valid key from 203.0.113.8 was not (HTTP $c8); the audit record (client.address) has 203.0.113.7"
fdset >/dev/null
# The ratelimit service loads the restored limit some seconds after helm returns; until then it still counts against 30 a
# minute, and the many requests of check 9 would get 429 (seen in the merge queue, run 47420573851).
wait_for 150 'rlconfig "$NS" | grep "fd_source.*requests_per_unit=100000" >/dev/null' || fail "8 the source limit was not restored"

# --- 9 · public/private separation: every MCP method on the public route (a front-door server `time`, a private server
# `everything`; the owner may use both)
at_case_where 9 AT-GHSA-xc9f-qph6-mm88 AT-SESSION-01 AT-SCOPE-04
priv() { # priv JSON [curl args]: one request in the private session $PRSID; the answer's JSON is in $W/privj
  command curl -s -o "$W/priv" -w '%{http_code}' -X POST "$MCP" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
    -H "x-api-key: $K5" ${PRSID:+-H "Mcp-Session-Id: $PRSID"} -d "$1" "${@:2}"
  awk '/^data: /{print substr($0, 7); next} /^\{/{print}' "$W/priv" > "$W/privj"
}
mkkey fd-mcp-4 mcp; K5=$KEY; KID_K5=$KID
wait_for 60 '[[ $(ptools "$PA" -H "x-api-key: $K5") == *time_get_current_time* ]]' || fail "9 the key of this step does not work"
HK=(-H "x-api-key: $K5")
pinit "$PA" "${HK[@]}"; [[ "$PCODE" == 200 && -n "$PSID" ]] || fail "9 initialize: $PCODE"
pm() { psend "$PA" "$1" "${HK[@]}" "${@:2}"; }   # a request in the public session; prints the status; JSON in $W/pubj
c=$(pm '{"jsonrpc":"2.0","method":"notifications/initialized"}'); [[ "$c" == 202 || "$c" == 200 ]] || fail "9 notifications/initialized: $c"
c=$(pm '{"jsonrpc":"2.0","id":2,"method":"ping"}'); [[ "$c" == 200 ]] || fail "9 ping: $c"
# a private session of the same key, for comparison
command curl -s -D "$W/privh" -o /dev/null -X POST "$MCP" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H "x-api-key: $K5" -d "$INIT"
PRSID=$(awk 'tolower($1)=="mcp-session-id:"{print $2}' "$W/privh" | tr -d '\r'); [[ -n "$PRSID" ]] || fail "9 no private session"
priv '{"jsonrpc":"2.0","method":"notifications/initialized"}' >/dev/null
names() { "${PY[@]}" -c 'import json,sys;print(" ".join(sorted(t["name"] for t in json.load(open(sys.argv[1]))["result"]["tools"])))' "$1"; }
c=$(pm '{"jsonrpc":"2.0","id":3,"method":"tools/list"}'); PUBTOOLS=$(names "$W/pubj")
priv '{"jsonrpc":"2.0","id":3,"method":"tools/list"}' >/dev/null; PRIVTOOLS=$(names "$W/privj")
[[ "$PUBTOOLS" == *time_get_current_time* && "$PUBTOOLS" != *everything_* ]] || fail "9 tools/list on the public route: $PUBTOOLS"
[[ "$PRIVTOOLS" == *time_get_current_time* && "$PRIVTOOLS" == *everything_* ]] || fail "9 tools/list on the private route (no regression): $PRIVTOOLS"
ET=$(tr ' ' '\n' <<<"$PRIVTOOLS" | grep '^everything_echo' | sed -n '1p')   # a tool of the private server, with its prefix
[[ -n "$ET" ]] || fail "9 the private server has no echo tool: $PRIVTOOLS"
leak() { grep -qi 'everything\|resource 1\|simple_prompt\|"echo' "$W/pub"; }
FORGED=(-H 'x-ambit-ingress: private' -H 'X-Ambit-User: other@example.com' -H 'x-ambit-agent: other' "${ROUTERH[@]}")
matrix() { # matrix NAME JSON: the public route answers without and with forged identity/router headers identically and without leaking
  local name=$1 json=$2 base_c forged_c
  base_c=$(pm "$json"); cp "$W/pubj" "$W/m.base"
  [[ "$base_c" != 000 ]] || fail "9 $name: no answer without forged headers (a transport failure proves nothing)"
  forged_c=$(pm "$json" "${FORGED[@]}"); cp "$W/pubj" "$W/m.forged"
  [[ "$forged_c" != 000 ]] || fail "9 $name: no answer with forged headers (a transport failure proves nothing)"
  if leak; then fail "9 $name: the private server answered through the public route with forged headers: $forged_c $(head -c 300 "$W/pub")"; fi
  [[ "$base_c" == "$forged_c" && "$(cat "$W/m.base")" == "$(cat "$W/m.forged")" ]] ||
    fail "9 $name: forged headers changed the answer: HTTP $base_c vs HTTP $forged_c $(head -c 300 "$W/pub")"
  echo "$name=$base_c"
}
fresh_matrix() { # initialize and notifications/initialized on fresh sessions, without and with forged headers
  local base_c base_sid forged_c forged_sid base_n forged_n save=$PSID
  base_c=$(pub "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" "${HK[@]}")
  base_sid=$(awk 'tolower($1)=="mcp-session-id:"{print $2}' "$W/pubh" | tr -d '\r')
  cp "$W/pub" "$W/m.init.base"
  forged_c=$(pub "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" "${HK[@]}" "${FORGED[@]}")
  forged_sid=$(awk 'tolower($1)=="mcp-session-id:"{print $2}' "$W/pubh" | tr -d '\r')
  cp "$W/pub" "$W/m.init.forged"
  [[ "$base_c" == 200 && "$forged_c" == 200 && -n "$base_sid" && -n "$forged_sid" ]] || fail "9 initialize: HTTP $base_c vs HTTP $forged_c"
  [[ "$(cat "$W/m.init.base")" == "$(cat "$W/m.init.forged")" ]] || fail "9 initialize: forged headers changed the answer: $(head -c 200 "$W/pub")"
  PSID=$base_sid
  base_n=$(psend "$PA" '{"jsonrpc":"2.0","method":"notifications/initialized"}' "${HK[@]}"); cp "$W/pubj" "$W/m.notif.base"
  PSID=$forged_sid
  forged_n=$(psend "$PA" '{"jsonrpc":"2.0","method":"notifications/initialized"}' "${HK[@]}" "${FORGED[@]}"); cp "$W/pubj" "$W/m.notif.forged"
  PSID=$save
  [[ ( "$base_n" == 200 || "$base_n" == 202 ) && ( "$forged_n" == 200 || "$forged_n" == 202 ) ]] || fail "9 notifications/initialized: HTTP $base_n vs HTTP $forged_n"
  [[ "$(cat "$W/m.notif.base")" == "$(cat "$W/m.notif.forged")" ]] || fail "9 notifications/initialized: forged headers changed the answer"
  echo "initialize=$base_c notifications/initialized=$base_n"
}
R="$(fresh_matrix)"
R="$R $(matrix 'ping' '{"jsonrpc":"2.0","id":9,"method":"ping"}')"
R="$R $(matrix 'tools/call everything_echo' "{\"jsonrpc\":\"2.0\",\"id\":10,\"method\":\"tools/call\",\"params\":{\"name\":\"$ET\",\"arguments\":{\"message\":\"hi\"}}}")"
R="$R $(matrix 'tools/call echo' '{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"echo","arguments":{"message":"hi"}}}')"
R="$R $(matrix 'resources/list' '{"jsonrpc":"2.0","id":12,"method":"resources/list"}')"
R="$R $(matrix 'resources/templates/list' '{"jsonrpc":"2.0","id":13,"method":"resources/templates/list"}')"
R="$R $(matrix 'prompts/list' '{"jsonrpc":"2.0","id":14,"method":"prompts/list"}')"
R="$R $(matrix 'resources/read' '{"jsonrpc":"2.0","id":15,"method":"resources/read","params":{"uri":"test://static/resource/1"}}')"
R="$R $(matrix 'prompts/get' '{"jsonrpc":"2.0","id":16,"method":"prompts/get","params":{"name":"simple_prompt"}}')"
R="$R $(matrix 'prompts/get-prefixed' '{"jsonrpc":"2.0","id":17,"method":"prompts/get","params":{"name":"everything_simple_prompt"}}')"
R="$R $(matrix 'completion/complete' '{"jsonrpc":"2.0","id":18,"method":"completion/complete","params":{"ref":{"type":"ref/prompt","name":"everything_simple_prompt"},"argument":{"name":"x","value":""}}}')"
R="$R $(matrix 'logging/setLevel' '{"jsonrpc":"2.0","id":19,"method":"logging/setLevel","params":{"level":"debug"}}')"
R="$R $(matrix 'resources/subscribe' '{"jsonrpc":"2.0","id":20,"method":"resources/subscribe","params":{"uri":"test://static/resource/1"}}')"
R="$R $(matrix 'unknown-method' '{"jsonrpc":"2.0","id":21,"method":"nope/nothing"}')"
R="$R $(matrix 'batch' '[{"jsonrpc":"2.0","id":22,"method":"tools/list"},{"jsonrpc":"2.0","id":23,"method":"resources/list"}]')"
# the front-door server's own tool works; a call of a private tool is not a target (an error, not a result)
c=$(pm '{"jsonrpc":"2.0","id":30,"method":"tools/call","params":{"name":"time_get_current_time","arguments":{"timezone":"UTC"}}}')
[[ "$c" == 200 ]] && grep -q '"result"' "$W/pubj" && ! grep -q '"isError":true' "$W/pubj" || fail "9 the front-door server's tool: $c $(head -c 300 "$W/pub")"
c=$(pm "{\"jsonrpc\":\"2.0\",\"id\":31,\"method\":\"tools/call\",\"params\":{\"name\":\"$ET\",\"arguments\":{\"message\":\"hi\"}}}")
! grep -q '"result"' "$W/pubj" || grep -q '"isError":true' "$W/pubj" || fail "9 a private server's tool returned a result on the public route: $(head -c 300 "$W/pub")"
# a private session id is unknown on the public Gateway
# a client's router headers never reach a record of the public Gateway, whether the request is answered (200), refused
# before the Gateway's header removal (429 by the source limit in check 7, 405 for CONNECT), or answered 404
HDRF="LogAttributes['ambit.route'] != '' OR LogAttributes['ambit.routeReason'] != '' OR LogAttributes['ambit.classifier.input_tokens'] != '' OR LogAttributes['ambit.classifier.output_tokens'] != ''"
T0=$(ch "SELECT now64(3)")
c=$(psend "$PA" '{"jsonrpc":"2.0","id":42,"method":"tools/list"}' "${HK[@]}" "${FORGED[@]}")
[[ "$c" == 200 && "$(names "$W/pubj")" == "$PUBTOOLS" ]] || fail "9 forged headers changed tools/list: HTTP $c $(head -c 200 "$W/pub")"
# curl cannot send a plain CONNECT to an origin, so the request is written by hand: the status line is the answer
c=$("${PY[@]}" -c 'import socket,ssl,sys
ctx=ssl.create_default_context(cafile=sys.argv[1]); h=sys.argv[3]
s=ctx.wrap_socket(socket.create_connection(("127.0.0.1",int(sys.argv[2])),timeout=15),server_hostname=h)
s.sendall(("CONNECT /hdrprobe HTTP/1.1\r\nHost: %s\r\nx-ambit-route: forged-label\r\nx-ambit-route-reason: forged-reason\r\nx-ambit-config: forged\r\nx-ambit-classifier-input-tokens: 999\r\nx-ambit-classifier-output-tokens: 999\r\nConnection: close\r\n\r\n" % h).encode())
print(s.recv(64).decode().split(" ")[1])' "$W/ca.pem" "$PA" "$PUB" 2>"$W/connect.err" || true)
[[ "$c" == 405 ]] || fail "9 CONNECT on the public Gateway: HTTP $c (want 405)"
PUBREC="FROM otel.otel_logs WHERE LogAttributes['ambit.ingress'] = 'public' AND Timestamp >= toDateTime64('$T0', 3)"
# each wait is for the record of the request just sent (nothing else sent a request since T0 that is answered like it)
wait_for 90 '[[ $(ch "SELECT count() $PUBREC AND LogAttributes['"'"'ambit.key_id'"'"'] = '"'"'$KID_K5'"'"'") -ge 1 ]]' || fail "9 no record of the request with the router's headers"
wait_for 90 '[[ $(ch "SELECT count() $PUBREC AND (LogAttributes['"'"'http.status'"'"'] = '"'"'405'"'"' OR LogAttributes['"'"'http.response.status_code'"'"'] = '"'"'405'"'"')") -ge 1 ]]' || fail "9 no record of the CONNECT request"
[[ $(ch "SELECT count() $PUBREC AND ($HDRF)") == 0 ]] || fail "9 a client's router headers reached a record (200 or CONNECT)"
# the 429 records of check 7 (unknown path, over the source limit) and every other public record of the last hour
n429=$(ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.ingress'] = 'public' AND LogAttributes['url.path'] = '/nothing' AND (LogAttributes['http.status'] = '429' OR LogAttributes['http.response.status_code'] = '429') AND Timestamp >= now() - INTERVAL 1 HOUR")
(( n429 >= 1 )) || fail "9 no record of a request limited by the source limit in check 7"
[[ $(ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.ingress'] = 'public' AND Timestamp >= now() - INTERVAL 1 HOUR AND ($HDRF)") == 0 ]] || fail "9 a client's router headers reached a record of the public Gateway"
SAVE=$PSID; PSID=$PRSID
c=$(psend "$PA" '{"jsonrpc":"2.0","id":41,"method":"tools/list"}' "${HK[@]}")
[[ "$c" == 404 ]] && grep -qi 'session not found' "$W/pub" || fail "9 a private session id did not get the unknown-session answer (404 session not found): HTTP $c $(head -c 200 "$W/pub")"
PSID=$SAVE
# the private route still has both servers' tools after all of this
priv '{"jsonrpc":"2.0","id":50,"method":"tools/list"}' >/dev/null; [[ "$(names "$W/privj")" == "$PRIVTOOLS" ]] || fail "9 the private route lost tools"
pass "9 public route: tools/list shows only the front-door server ($PUBTOOLS); every other method refused or without a private server's data:$R; forged headers (the router's too, which the record does not show) and a private session id had no effect; the private route keeps both servers"

# --- 10 · Ready says why a server is marked but not served; only front-door pods accept the public Gateway
at_case_where 10 AT-NET-02
kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: $G/v1alpha1
kind: Server
metadata: { name: fd-unack }
spec: { url: "https://fd-unack.invalid/mcp", transport: streamable-http, frontDoor: { enabled: true } }
---
apiVersion: $G/v1alpha1
kind: Server
metadata: { name: fd-conn }
spec: { url: "https://fd-conn.invalid/mcp", transport: streamable-http, connection: fd-no-such-connection, frontDoor: { enabled: true, acceptUnmaskedServerMessages: true } }
EOF
ready() { kubectl -n "$NS" get "servers.$G" "$1" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status} {.status.conditions[?(@.type=="Ready")].reason}'; }
wait_for 60 '[[ "$(ready fd-unack)" == "False FrontDoorNotAcknowledged" && "$(ready fd-conn)" == "False FrontDoorConnection" ]]' || fail "10 Ready: fd-unack '$(ready fd-unack)', fd-conn '$(ready fd-conn)'"
PRIV_TARGETS=$(kubectl -n "$NS" get agentgatewaybackend ambit-mcp -o jsonpath='{.spec.mcp.targets[*].name}') || fail "10 cannot read the private backend"
PUB_TARGETS=$(kubectl -n "$NS" get agentgatewaybackend ambit-mcp-public -o jsonpath='{.spec.mcp.targets[*].name}') || fail "10 cannot read the public backend"
[[ " $PRIV_TARGETS " == *" time "* && " $PUB_TARGETS " == *" time "* ]] || fail "10 the servers are missing from a backend (private: $PRIV_TARGETS, public: $PUB_TARGETS)"
for n in fd-unack fd-conn; do
  [[ " $PRIV_TARGETS " != *" $n "* ]] || fail "10 $n is a target of the private backend"
  [[ " $PUB_TARGETS " != *" $n "* ]] || fail "10 $n is a target of the public backend"
done
kubectl -n "$NS" delete "servers.$G" fd-unack fd-conn >/dev/null
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
PUBPOD=gateway.networking.k8s.io/gateway-name=ambit-public
kubectl -n "$NS" get pod -l ambitproject.dev/front-door=true -o name | grep . >/dev/null || fail "10 no pod has the label ambitproject.dev/front-door"
a=$(pod_curl_result "$PUBPOD" "http://mcp-time-proxy.$NS.svc:8080/mcp" -X POST -H 'Content-Type: application/json' -d "$INIT")
b=$(pod_curl_result "$PUBPOD" "http://mcp-everything-proxy.$NS.svc:8080/mcp" -X POST -H 'Content-Type: application/json' -d "$INIT")
d=$(pod_curl_result "$PUBPOD" "http://ambit-console.$NS.svc:8082/v1/connection/x")
g=$(pod_curl_result "gateway.networking.k8s.io/gateway-name=ambit" "http://mcp-everything-proxy.$NS.svc:8080/mcp" -X POST -H 'Content-Type: application/json' -d "$INIT")
[[ "$a" =~ ^R:[1-5][0-9][0-9]\ 0$ ]] || fail "10 a pod of the public Gateway did not get an HTTP answer from the front-door server ($a)"
[[ "$b" == "R:000 28" ]] || fail "10 a pod of the public Gateway did not time out at the private server ($b)"
[[ "$d" == "R:000 28" ]] || fail "10 a pod of the public Gateway did not time out at the token broker ($d)"
[[ "$g" =~ ^R:[1-5][0-9][0-9]\ 0$ ]] || fail "10 the private Gateway's own access to the private server was lost ($g)"
pass "10 Ready is False with the reason (FrontDoorNotAcknowledged, FrontDoorConnection) and the server is a target of neither backend; a pod labelled as the public Gateway reaches the front-door server ($a) but times out at the private server and token broker ($b, $d); the private Gateway still reaches it ($g)"

# --- 11 · an agent key's source ranges apply on the public Gateway too (the Require rule of the private route is repeated there)
agent_key() { # agent_key NAME RANGES-JSON: an agent for the signed-in admin and one key; sets AKEY
  local c; c=$(api POST /api/agents "{\"displayName\":\"$1 $$\",\"platform\":\"other\",\"scope\":[\"time\"]}"); [[ "$c" == 201 ]] || fail "11 agent: HTTP $c $(cat "$W/api")"
  AGENT=$("${PY[@]}" -c 'import json,sys;print(json.load(open(sys.argv[1]))["name"])' "$W/api"); AGENTS+=("$AGENT")
  c=$(api POST "/api/agents/$AGENT/keys" "{\"name\":\"k\",\"days\":30,\"sourceRanges\":$2}"); [[ "$c" == 201 ]] || fail "11 agent key: HTTP $c $(cat "$W/api")"
  AKEY=$("${PY[@]}" -c 'import json,sys;print(json.load(open(sys.argv[1]))["key"])' "$W/api")
}
AGENTS=()
[[ $(api POST /api/test/keys/reset-limits '{}') == 204 ]] || fail "11 reset-limits hook"
agent_key elsewhere '["192.0.2.0/24"]'; K_ELSE=$AKEY
agent_key anywhere '["0.0.0.0/0","::/0"]'; K_ANY=$AKEY
wait_for 60 '[[ $(pub "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K_ANY") == 200 ]]' || fail "11 an agent key that allows every address does not work: $(head -c 200 "$W/pub")"
[[ $(pub "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K_ELSE") == 403 ]] || fail "11 an agent key for other addresses worked on the public Gateway: $(head -c 200 "$W/pub")"
[[ $(command curl -s -o /dev/null -w '%{http_code}' -X POST "$MCP" "${MCPH[@]}" -H "x-api-key: $K_ELSE" -d "$INIT") == 403 ]] || fail "11 the same key worked on the private route"
for a in "${AGENTS[@]}"; do api DELETE "/api/agents/$a" >/dev/null || true; done
pass "11 an agent key with source ranges for other addresses is refused (403) on the public and the private Gateway; one that allows every address works"

# --- 12 · the ratelimit service's port 8080 (/json counts a hit for any descriptor, with no authentication) is for the public
#         Gateway's pods only (#417): another pod, even one labelled as the private Gateway, cannot change a counter
RLJ="http://ambit-ratelimit.$NS.svc:8080/json"
RLBODY='{"domain":"ambit-public","descriptors":[{"entries":[{"key":"fd_source","value":"198.51.100.77"}]}]}'
a=$(pod_curl_result "ambitproject.dev/test=other" "$RLJ" -X POST -d "$RLBODY")
b=$(pod_curl_result "ambitproject.dev/test=other" "http://ambit-ratelimit.$NS.svc:8080/healthcheck")
c=$(pod_curl_result "gateway.networking.k8s.io/gateway-name=ambit" "$RLJ" -X POST -d "$RLBODY")
d=$(pod_curl_result "$PUBPOD" "$RLJ" -X POST -d "$RLBODY")
GUARDIP=$(kubectl -n "$NS" get pod "$(live_pod "$NS" -l app.kubernetes.io/name=ambit-guard)" -o jsonpath='{.status.podIP}')
e=$(pod_curl_result "ambitproject.dev/test=other" "http://$GUARDIP:8081/")   # a control: the guard's health port (8081, no Service) is open to every pod
[[ "$e" =~ ^R:[1-5][0-9][0-9]\ 0$ ]] || fail "12 the pod with no label did not get an HTTP answer from the guard health port ($e), so a refusal below proves nothing"
[[ "$a" == "R:000 28" ]] || fail "12 a pod with no label did not time out at /json of the ratelimit service ($a): it could change any counter"
[[ "$b" == "R:000 28" ]] || fail "12 a pod with no label did not time out at port 8080 of the ratelimit service ($b)"
[[ "$c" == "R:000 28" ]] || fail "12 a pod of the private Gateway did not time out at /json of the ratelimit service ($c)"
[[ "$d" == "R:200 0" ]] || fail "12 a pod of the public Gateway cannot use /json of the ratelimit service ($d)"
kubectl -n "$NS" rollout status deploy/ambit-ratelimit --timeout=60s >/dev/null || fail "12 the ratelimit service is not Ready under its network policy (the kubelet's probe is refused?)"
# the public Gateway still passes a valid key through the policy (check 7 shows that the source limit counts and limits)
[[ $(pubk "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K3") == ok && $(pubk "$PB" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K3") == ok ]] || fail "12 the front door does not pass a valid key (the source check cannot reach the ratelimit service?)"
pass "12 ratelimit port 8080: a pod with no label and a pod of the private Gateway time out (R:000 28); a pod of the public Gateway gets 200; the service stays Ready (the kubelet's probe passes); the public Gateway still passes a valid key"

# --- 13 · a console test key is for the private Gateway only (#559): the public Gateway refuses it
# The key is made first and a real key after it (as in 4b of stepkeys): once the public pods accept the real key they have loaded the
# test key too, so its refusal is the clause and not a key that is not known yet. The private route accepts the same test key.
forge_test_key admin@ambit.local '[]' '["tool:time/get_current_time"]' 330; TK=$FKEY
mkkey fd-mcp-13 mcp; K13=$KEY
for port in "$PA" "$PB"; do wait_for 90 '[[ $(pubk "$port" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $K13") == ok ]]' || fail "13 the control key does not work on the public Gateway"; done
wait_for 90 '[[ $(command curl -s --max-time 15 -o /dev/null -w "%{http_code}" -X POST "$MCP" "${MCPH[@]}" -H "x-api-key: $TK" -d "$INIT") == 200 ]]' || fail "13 the private route does not accept the test key"
for port in "$PA" "$PB"; do
  [[ $(pub "$port" /mcp -X POST "${MCPH[@]}" -d "$INIT" -H "x-api-key: $TK") == 403 ]] || fail "13 the public Gateway did not refuse a console test key: $(head -c 200 "$W/pub")"
done
pass "13 a console test key is accepted by the private route and refused (403) by both public Gateway pods, next to a real key that they accept"

# --- 14 · a public session opened while a server is on the front door, then the server is taken off the front door:
#         the open session ends (HTTP 404 session not found, as the target list of the public backend changed); a new
#         public session lists only the remaining front-door server, and calling the removed server's tool is refused
#         as the unknown-name answer or 403 and recorded. A second server (everything) stays on the front door so the
#         public backend and its policy remain after time is removed.
at_case_where 14 AT-SESSION-04
kubectl -n "$NS" patch "servers.$G" everything --type merge -p '{"spec":{"frontDoor":{"enabled":true,"acceptUnmaskedServerMessages":true}}}' >/dev/null
wait_for 120 '[[ " $(kubectl -n "$NS" get agentgatewaybackend ambit-mcp-public -o jsonpath="{.spec.mcp.targets[*].name}" 2>/dev/null) " == *" everything "* ]]' ||
  fail "14 everything did not join the public backend: $(kubectl -n "$NS" get agentgatewaybackend ambit-mcp-public -o jsonpath='{.spec.mcp.targets[*].name}' 2>/dev/null)"
wait_server_settled everything 14
mkkey fd-mcp-14 mcp; K14=$KEY; KID14=$KID
wait_for 120 '[[ $(ptools "$PA" -H "x-api-key: $K14") == *time_get_current_time* ]]' || fail "14 the key did not reach the front-door tools: $(ptools "$PA" -H "x-api-key: $K14")"
KH14=(-H "x-api-key: $K14")
pinit "$PA" "${KH14[@]}"; [[ "$PCODE" == 200 && -n "$PSID" ]] || fail "14 no public session on the front door: HTTP $PCODE"
S14=$PSID
c=$(psend "$PA" '{"jsonrpc":"2.0","method":"notifications/initialized"}' "${KH14[@]}"); [[ "$c" == 200 || "$c" == 202 ]] || fail "14 notifications/initialized: $c"
c=$(psend "$PA" '{"jsonrpc":"2.0","id":60,"method":"tools/list"}' "${KH14[@]}")
[[ "$c" == 200 ]] && grep -q time_get_current_time "$W/pubj" || fail "14 the first tools/list does not show the front-door tool: $c $(head -c 300 "$W/pubj")"
kubectl -n "$NS" patch "servers.$G" time --type json -p '[{"op":"remove","path":"/spec/frontDoor"}]' >/dev/null
wait_for 120 't=$(kubectl -n "$NS" get agentgatewaybackend ambit-mcp-public -o jsonpath="{.spec.mcp.targets[*].name}" 2>/dev/null) && [[ -n "$t" && " $t " != *" time "* ]]' ||
  fail "14 the controller kept time in the public backend: $(kubectl -n "$NS" get agentgatewaybackend ambit-mcp-public -o jsonpath='{.spec.mcp.targets[*].name}' 2>/dev/null)"
# The open session ends when the public backend targets change: wait until the Gateway answers it as unknown.
old_status=000
for _ in $(seq 1 60); do
  PSID=$S14
  c=$(psend "$PA" '{"jsonrpc":"2.0","id":61,"method":"tools/list"}' "${KH14[@]}")
  if [[ "$c" == 404 ]] && grep -qi 'session not found' "$W/pub"; then old_status=404; break; fi
  sleep 2
done
[[ "$old_status" == 404 ]] || fail "14 the open session did not end after the public backend targets changed: HTTP $c $(head -c 300 "$W/pub")"
PSID=$S14
c=$(psend "$PA" '{"jsonrpc":"2.0","id":62,"method":"tools/call","params":{"name":"time_get_current_time","arguments":{"timezone":"UTC"}}}' "${KH14[@]}")
[[ "$c" == 404 ]] && grep -qi 'session not found' "$W/pub" || fail "14 a call to the removed tool in the open session did not get the unknown-session answer: HTTP $c $(head -c 300 "$W/pub")"
pinit "$PA" "${KH14[@]}"; [[ "$PCODE" == 200 && -n "$PSID" ]] || fail "14 no new public session after the removal: HTTP $PCODE"
NEW14=$PSID
c=$(psend "$PA" '{"jsonrpc":"2.0","method":"notifications/initialized"}' "${KH14[@]}"); [[ "$c" == 200 || "$c" == 202 ]] || fail "14 new session notifications/initialized: $c"
c=$(psend "$PA" '{"jsonrpc":"2.0","id":63,"method":"tools/list"}' "${KH14[@]}")
[[ "$c" == 200 ]] || fail "14 a new public session tools/list: HTTP $c $(head -c 300 "$W/pubj")"
NEW14TOOLS=$(names "$W/pubj") || fail "14 the new public session's tool list is not valid JSON: $(head -c 300 "$W/pubj")"
[[ " $NEW14TOOLS " == *" everything_echo "* && " $NEW14TOOLS " != *" time_"* ]] ||
  fail "14 a new public session did not list exactly the surviving front-door server's tools: $NEW14TOOLS"
T14=$(ch "SELECT now64(3)")
c=$(psend "$PA" '{"jsonrpc":"2.0","id":64,"method":"tools/call","params":{"name":"time_get_current_time","arguments":{"timezone":"UTC"}}}' "${KH14[@]}")
call_body=$(cat "$W/pubj")
if [[ "$c" == 403 ]]; then :
elif [[ "$c" == 400 && "$call_body" == *'This tool is not available to you, or it does not exist.'* && "$call_body" == *'"error"'* ]]; then :
else fail "14 the call to the removed server's tool was not refused with the refused-tool text or 403: HTTP $c $(head -c 300 "$W/pub")"; fi
S14H=$(printf %s "$NEW14" | shasum -a 256 | cut -c1-16)
Q14="SELECT count() FROM otel.otel_logs WHERE Timestamp >= toDateTime64('$T14', 3) AND LogAttributes['ambit.key_id'] = '$KID14' AND LogAttributes['ambit.ingress'] = 'public' AND LogAttributes['ambit.session.mcp'] = '$S14H' AND LogAttributes['ambit.refusal'] != ''"
wait_for 90 '[[ $(ch "$Q14") -ge 1 ]]' || fail "14 no public refusal record of the new-session call after the server was taken off the front door: $(ch "$Q14")"
pass "14 a server taken off the front door: the open public session and its call to the removed tool end with 404 session not found; a new public session lists the surviving server's tools and not the removed one, and its call to the removed tool is refused as the unknown-name answer or 403 and recorded for that session"

done_step fd
