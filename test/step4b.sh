#!/usr/bin/env bash
# Step 4b acceptance: a user requests an MCP server in the console, an approver approves the exact image
# digest, ToolHive starts it, the controller reads its tools, and an admin grants one tool in the rules form.
# Journeys A1 (add a server with approval), U3 (see what you may use) and U5 (tool sets per group).
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
IMAGE=ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2bdad14086b356790d2d61d06cab221b85950805427be9d06d949
field() { uv run --no-project python -c "import json;d=json.load(open('$W/api'));print($1)"; }
cleanup() {
  kubectl -n "$NS" delete "servers.$G" time-b --ignore-not-found >/dev/null
  kubectl -n "$NS" delete "serverrequests.$G" --all >/dev/null
  kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null
}
trap 'rc=$?; cleanup; on_exit $rc' EXIT

ensure_llm_setup "$NS"
cleanup
kubectl -n "$NS" wait "servers.$G" --all --for=condition=Ready --timeout=300s >/dev/null || fail "0 test servers not Ready"
toolhive_settled "$NS" 300 || fail "0 the ToolHive proxies are still restarting"  # after a ToolHive upgrade (issue #1045)

# 1 · the controller reads each running server's tools into its status (through the NetworkPolicy)
for _ in $(seq 1 60); do
  n=$(kubectl -n "$NS" get "servers.$G" time -o jsonpath='{.status.tools[*].name}'); [[ "$n" == "convert_time get_current_time" ]] && break; sleep 1
done
[[ "$n" == "convert_time get_current_time" ]] || fail "1 time tools in status: '$n'"
pass "1 Server time lists its tools in status: $n"

# 2 · user01 (viewer) asks for a server; nothing runs yet
at_case_where 2 AT-SCOPE-07
sign_in keycloak user01 user01-test-pass
code=$(api POST /api/server-requests "{\"serverName\":\"time-b\",\"displayName\":\"Time, second copy\",\"image\":\"$IMAGE\",\"reason\":\"step 4b test\"}")
[[ "$code" == 201 ]] || fail "2 request: $code $(cat "$W/api")"
REQ=$(field 'd["name"]')
REQ_UID=$(field 'd["uid"]')
[[ $(field 'd["requestedBy"]') == user01@example.com ]] || fail "2 requestedBy: $(cat "$W/api")"
kubectl -n "$NS" get "servers.$G" time-b >/dev/null 2>&1 && fail "2 server exists before approval"
code=$(api POST "/api/server-requests/$REQ/approve" "{\"uid\":\"$REQ_UID\"}")
[[ "$code" == 403 ]] || fail "2 viewer approved: $code"
code=$(api POST /api/server-requests "{\"serverName\":\"time-c\",\"image\":\"ghcr.io/stacklok/dockyard/uvx/mcp-server-time:2026.8.18\"}")
[[ "$code" == 400 && "$(cat "$W/api")" == *digest* ]] || fail "2 tag accepted: $code $(cat "$W/api")"
pass "2 user01 requested time-b ($REQ); no Server yet; she cannot approve; a tag-only image is refused"

# 3 · separation of duties: an approver cannot approve their own request
at_case_where 3 AT-SCOPE-07
sign_in keycloak user11 user11-test-pass
code=$(api POST /api/server-requests "{\"serverName\":\"time-c\",\"image\":\"$IMAGE\"}")
[[ "$code" == 201 ]] || fail "3 user11 request: $code"
OWN=$(field 'd["name"]')
OWN_UID=$(field 'd["uid"]')
code=$(api POST "/api/server-requests/$OWN/approve" "{\"uid\":\"$OWN_UID\"}")
[[ "$code" == 403 && "$(cat "$W/api")" == *"another approver"* ]] || fail "3 own approval: $code $(cat "$W/api")"
sign_in keycloak user10 user10-test-pass
DAY3=$(date -u +%Y-%m-%d); NEXT3=$(date -u -v+1d +%Y-%m-%d 2>/dev/null || date -u -d tomorrow +%Y-%m-%d)
wait_for 90 '[[ $(api GET "/api/audit?approvals=true&from=$DAY3&to=$NEXT3") == 200 && $(field "sum(1 for e in d[\"events\"] if e[\"action\"]==\"approve-refused\" and e[\"request\"]==\"$OWN\" and e[\"actor\"]==\"user11@example.com\" and e[\"reason\"]==\"own request\")") -ge 1 ]]' ||
  fail "3 self-approval refusal not recorded: $(head -c 600 "$W/api")"
sign_in keycloak user11 user11-test-pass
pass "3 user11 (approver) cannot approve his own request (403, recorded as approve-refused / own request): $(field 'd["error"]')"

# 4 · user11 approves user01's request: the Server is created with the record, starts, and lists its tools
code=$(api POST "/api/server-requests/$REQ/approve" "{\"comment\":\"digest matches the catalog\",\"uid\":\"$REQ_UID\"}")
[[ "$code" == 200 ]] || fail "4 approve: $code $(cat "$W/api")"
[[ $(kubectl -n "$NS" get "servers.$G" time-b -o jsonpath='{.metadata.annotations.ambitproject\.dev/approved-by} {.metadata.annotations.ambitproject\.dev/requested-by} {.spec.image}') == "user11@example.com user01@example.com $IMAGE" ]] ||
  fail "4 server record: $(kubectl -n "$NS" get "servers.$G" time-b -o yaml)"
[[ $(kubectl -n "$NS" get "serverrequests.$G" "$REQ" -o jsonpath='{.status.decision} {.status.decidedBy}') == "Approved user11@example.com" ]] || fail "4 request status"
kubectl -n "$NS" wait "servers.$G" time-b --for=condition=Ready --timeout=300s >/dev/null || fail "4 time-b not Ready"
for _ in $(seq 1 60); do n=$(kubectl -n "$NS" get "servers.$G" time-b -o jsonpath='{.status.tools[*].name}'); [[ -n "$n" ]] && break; sleep 1; done
[[ "$n" == "convert_time get_current_time" ]] || fail "4 time-b tools: '$n'"
code=$(api POST "/api/server-requests/$REQ/deny" "{\"uid\":\"$REQ_UID\"}")
[[ "$code" == 409 ]] || fail "4 second decision: $code"
pass "4 user11 approved; time-b created with requested-by user01, approved-by user11, exact digest; Running with tools: $n"

# 5 · approval alone grants nothing: user01 cannot see time-b's tools yet, and a direct call is refused
at_case_where 5 AT-SCOPE-07
tools "$(token user01)"
[[ "$TOOLS" != *time-b_* ]] || fail "5 user01 sees time-b tools before any rule: $TOOLS"
mcp_open "$(token user01)"
r=$(call time-b_convert_time '{"source_timezone":"UTC","time":"12:00","target_timezone":"Asia/Seoul"}')
[[ "$r" == error* ]] || fail "5 approved server without a rule allowed a direct call: $r"
pass "5 approved server is still closed until a rule names it (user01: $TOOLS; direct call refused: $r)"

# 6 · user10 (admin) grants eng one tool of time-b in the rules form; user01 sees it, and only it
sign_in keycloak user10 user10-test-pass
code=$(api PUT /api/access-rules/eng-time "{\"version\":\"$(object_version /api/access-rules/eng-time)\",\"groups\":[\"eng\"],\"allSignedIn\":false,\"models\":[],\"servers\":[{\"name\":\"time\",\"tools\":[\"get_current_time\"]},{\"name\":\"time-b\",\"tools\":[\"convert_time\"]}]}")
[[ "$code" == 200 ]] || fail "6 rule update: $code $(cat "$W/api")"
code=$(api GET /api/access-rules/eng-time)
cel=$(field '[e["cel"] for e in d["effectiveServers"] if e["server"] == "time-b"][0]')
[[ "$cel" == 'mcp.tool.target == "time-b" && mcp.tool.name == "convert_time" && (has(apiKey.keyId) ? apiKey.groups : (has(jwt.groups) ? jwt.groups : [])).exists(g, g in ["eng"])' ]] ||
  fail "6 rule detail shows: $cel"
for _ in $(seq 1 30); do tools "$(token user01)"; [[ "$TOOLS" == *time-b_convert_time* ]] && break; sleep 1; done
[[ "$TOOLS" == "time-b_convert_time time_get_current_time" ]] || fail "6 user01 sees: $TOOLS"
pass "6 rule edited in the console -> user01 sees exactly: $TOOLS"

# 7 · U3: user01 can see what she may use and which rule grants it
sign_in keycloak user01 user01-test-pass
code=$(api GET /api/me/access)
got=$(field '" ".join(s["server"]+":"+",".join(s["tools"])+"@"+",".join(s["rules"]) for s in d["servers"])')
[[ "$got" == "time:get_current_time@eng-time time-b:convert_time@eng-time" ]] || fail "7 my access: $got"
pass "7 user01's own access page: $got"

# 8 · issue #112: requests, decisions and refused attempts are audit records (Audit page API and otel_logs) and Events
ch() { kubectl -n "$NS" exec ambit-clickhouse-0 -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1"; }
sign_in keycloak user10 user10-test-pass
code=$(api POST "/api/server-requests/$OWN/deny" "{\"comment\":\"duplicate of time-b\",\"uid\":\"$OWN_UID\"}")
[[ "$code" == 200 ]] || fail "8 deny: $code $(cat "$W/api")"
day=$(date -u +%Y-%m-%d); next=$(date -u -v+1d +%Y-%m-%d 2>/dev/null || date -u -d tomorrow +%Y-%m-%d)
seen() { field '" ".join(sorted("%s:%s:%s:%s" % (e["action"], e["server"], e["actor"].split("@")[0], e["role"]) for e in d["events"] if e["request"] in ("'"$REQ"'", "'"$OWN"'")))'; }
want="approve-refused:time-b:user01:viewer approve-refused:time-c:user11:approver approved:time-b:user11:approver denied:time-c:user10:admin deny-refused:time-b:user11:approver requested:time-b:user01:viewer requested:time-c:user11:approver"
for _ in $(seq 1 60); do  # the records arrive a few seconds after the calls; wait up to 2 minutes
  [[ $(api GET "/api/audit?approvals=true&from=$day&to=$next") == 200 && $(seen) == "$want" ]] && break; sleep 2
done
[[ $(seen) == "$want" ]] || fail "8 audit records: $(seen) (want $want) $(head -c 600 "$W/api")"
row=$(field '[(e["requestedBy"], e["image"], e["comment"]) for e in d["events"] if e["action"] == "approved" and e["request"] == "'"$REQ"'"][0]')
[[ "$row" == "('user01@example.com', '$IMAGE', 'digest matches the catalog')" ]] || fail "8 approved record: $row"
reason=$(field '[e["reason"] for e in d["events"] if e["action"] == "approve-refused" and e["request"] == "'"$OWN"'"][0]')
[[ "$reason" == "own request" ]] || fail "8 self-approval reason: $reason"
[[ $(api GET "/api/audit?approvals=true&email=user01@example.com&from=$day&to=$next") == 200 && $(field 'sorted({e["server"] for e in d["events"] if e["request"] in ("'"$REQ"'", "'"$OWN"'")})') == "['time-b']" ]] ||
  fail "8 email filter: $(head -c 400 "$W/api")"
n=$(ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.kind'] = 'app-approval' AND LogAttributes['ambit.app.request'] = '$REQ' AND LogAttributes['jwt.email'] = ''")
[[ "$n" == 4 ]] || fail "8 otel_logs rows for $REQ: $n (want requested, approve-refused, approved, deny-refused)"
ev=$(kubectl -n "$NS" get events --field-selector "involvedObject.name=$REQ" -o jsonpath='{range .items[*]}{.reason}{" "}{end}' | tr ' ' '\n' | LC_ALL=C sort | xargs)
[[ "$ev" == "ServerRequestApproveRefused ServerRequestApproved ServerRequestDenyRefused ServerRequested" ]] || fail "8 Kubernetes Events on $REQ: $ev"
sign_in keycloak user01 user01-test-pass
[[ $(api GET "/api/audit?approvals=true") == 403 ]] || fail "8 a viewer could read the approval records"
pass "8 Audit (approvals): $want; $n otel_logs rows for $REQ, none with jwt.email; Events: $ev; viewer gets 403"

# 9 · issue #332: deleting the Server (here with kubectl, so no person is known) is a "removed" record of the same request
kubectl -n "$NS" delete "servers.$G" time-b >/dev/null || fail "9 delete time-b"
sign_in keycloak user10 user10-test-pass
for _ in $(seq 1 60); do
  n=$(ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.kind'] = 'app-approval' AND LogAttributes['ambit.app.action'] = 'removed' AND LogAttributes['ambit.app.request'] = '$REQ' AND LogAttributes['mcp.target'] = 'time-b' AND LogAttributes['ambit.app.requested_by'] = 'user01@example.com' AND LogAttributes['ambit.app.image'] = '$IMAGE' AND LogAttributes['ambit.actor'] = '' AND LogAttributes['jwt.email'] = ''")
  [[ "$n" == 1 ]] && break; sleep 2
done
[[ "$n" == 1 ]] || fail "9 removed records for $REQ: $n (want 1)"
[[ $(api GET "/api/audit?approvals=true&from=$day&to=$next") == 200 && $(field '[e["action"] for e in d["events"] if e["request"] == "'"$REQ"'" and e["action"] == "removed"]') == "['removed']" ]] ||
  fail "9 Audit (approvals) does not list the removal: $(head -c 400 "$W/api")"
pass "9 deleting time-b wrote one removed record (request $REQ, requested by user01, image digest, no actor); the Audit page lists it"
done_step 4b
