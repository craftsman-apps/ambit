#!/usr/bin/env bash
# Attack tests part 1 (0.9.0): sign-in, scope, tool changes after approval, MCP sessions across routes.
# The cases in this step:
#   AT-GHSA-vv6c-pjgf-8qv8  offboarding stays enforced when older Budgets use all the gateway limits
#   AT-SESSION-02           an MCP session ID used by another person gives only their own rights
# Run after `make install`; parts of the e2e run use the standard test setup (Keycloak, audit trail, limits).
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
KC=http://keycloak.localtest.me:$HOST_PORT
LLM=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
field() { uv run --no-project python -c "import json,sys;d=json.load(open(sys.argv[1]));print($1)" "$W/api"; }
ch() { kubectl -n "$NS" exec ambit-clickhouse-0 -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1"; }
PATCH_ON='{"Operations":[{"op":"replace","path":"active","value":true}]}'
PATCH_OFF='{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"Replace","path":"active","value":"False"}]}'
SCIM_TOKEN=""; FIXTURE_ID=""; FIXTURE=""; FIXTURE_EMAIL=""; FIXTURE_PASS=""; KC_ADMIN=""
budgets() { local i; for i in $(seq 1 17); do printf 'attack1-limit-%02d ' "$i"; done; }
prune_offboarded_fixture() { # remove only this run's fixture identity and its session marker with a version guard
  local attempt err=""
  for attempt in 1 2 3 4 5; do
    kubectl -n "$NS" get configmap ambit-offboarded -o json > "$W/offboarded.json" 2>/dev/null || return 0
    if ! uv run --no-project python - "$W/offboarded.json" "$FIXTURE_EMAIL" "$W/offboarded.patch" <<'PY2'
import json, sys
d = json.load(open(sys.argv[1])); email = sys.argv[2].lower(); data = d.get("data") or {}
emails = json.loads(data.get("emails") or "[]")
kept = [e for e in emails if e.lower() != email]
changed = len(kept) != len(emails)
out = {}
if changed: out["emails"] = json.dumps(kept)
raw = data.get("sessionsBefore")
if raw:
    try: marks = json.loads(raw)
    except Exception: marks = {}
    n = len(marks)
    marks = {k: v for k, v in marks.items() if k.lower() != email}
    if len(marks) != n:
        out["sessionsBefore"] = json.dumps(marks); changed = True
if changed:
    json.dump({"metadata": {"resourceVersion": d["metadata"]["resourceVersion"]}, "data": out}, open(sys.argv[3], "w"))
else:
    open(sys.argv[3], "w").write("")
PY2
    then return 1; fi
    [[ -s "$W/offboarded.patch" ]] || return 0
    if err=$(kubectl -n "$NS" patch configmap ambit-offboarded --type merge --patch-file "$W/offboarded.patch" 2>&1); then
      if kubectl -n "$NS" get configmap ambit-offboarded -o json > "$W/offboarded.verify" 2>/dev/null &&
         uv run --no-project python - "$W/offboarded.verify" "$FIXTURE_EMAIL" <<'PY3'
import json, sys
d = json.load(open(sys.argv[1])); email = sys.argv[2].lower(); data = d.get("data") or {}
emails = json.loads(data.get("emails") or "[]")
raw = data.get("sessionsBefore")
marks = json.loads(raw) if raw else {}
assert all(e.lower() != email for e in emails), emails
assert all(k.lower() != email for k in marks), marks
PY3
      then return 0; fi
    fi
    sleep 0.2
  done
  echo "cleanup: the fixture identity is still in configmap ambit-offboarded: $err" >&2
  return 1
}
cleanup() {
  local failed=0
  kubectl -n "$NS" delete "budgets.$G" $(budgets) --ignore-not-found >/dev/null 2>&1 || true
  if [[ -n "$FIXTURE_ID" && -n "$SCIM_TOKEN" ]]; then
    scim PATCH "/Users/$FIXTURE_ID" "$PATCH_ON" >/dev/null 2>&1 || true
    scim DELETE "/Users/$FIXTURE_ID" >/dev/null 2>&1 || true
    if [[ $(scim GET "/Users/$FIXTURE_ID") != 404 ]]; then echo "cleanup: the SCIM fixture user was not deleted" >&2; failed=1; fi
  fi
  if [[ -n "$FIXTURE_EMAIL" ]]; then
    prune_offboarded_fixture || failed=1
  fi
  if [[ -n "$KC_ADMIN" && -n "$FIXTURE" ]]; then
    kc_uid=$(command curl -s -H "Authorization: Bearer $KC_ADMIN" "$KC/admin/realms/acme/users?username=$FIXTURE&exact=true" | uv run --no-project python -c 'import json,sys
u=json.load(sys.stdin); print(u[0]["id"] if u else "")' 2>/dev/null || true)
    [[ -z "$kc_uid" ]] || command curl -s -o /dev/null -X DELETE -H "Authorization: Bearer $KC_ADMIN" "$KC/admin/realms/acme/users/$kc_uid" >/dev/null 2>&1 || true
    kc_left=$(command curl -s -H "Authorization: Bearer $KC_ADMIN" "$KC/admin/realms/acme/users?username=$FIXTURE&exact=true" | uv run --no-project python -c 'import json,sys
u=json.load(sys.stdin); print(len(u))' 2>/dev/null || echo 1)
    if [[ "$kc_left" != 0 ]]; then echo "cleanup: the Keycloak fixture user was not deleted" >&2; failed=1; fi
  fi
  kubectl -n "$NS" delete -f test/protection/objects.yaml --ignore-not-found >/dev/null 2>&1 || true
  return $failed
}
trap 'rc=$?; cleanup || rc=1; on_exit $rc' EXIT


ensure_llm_setup "$NS"
PW=$(kubectl -n "$NS" get secret ambit-initial-admin -o jsonpath='{.data.password}' | base64 -d)
sign_in local admin@ambit.local "$PW" || fail "0 admin sign-in"
START=$(date -u -v-5S +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '5 seconds ago' +%Y-%m-%dT%H:%M:%SZ)
NEXT=$(date -u -v+2d +%Y-%m-%d 2>/dev/null || date -u -d '+2 days' +%Y-%m-%d)
calls() { api GET "/api/audit?$1&from=$START&to=$NEXT&limit=200&protocol=false"; }
has_call() { [[ $(calls "$1") == 200 && $(field "sum(1 for c in d['calls'] if $2)") -ge 1 ]]; }
llm_code() { command curl -s --max-time 30 -o "$W/llm" -w '%{http_code}' -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
  -d '{"model":"mock/echo","messages":[{"role":"user","content":"hi"}]}' "$LLM"; }
wait_llm_code() { # wait_llm_code TOKEN WANT [SECS]: polls without putting the token into eval source
  local tok=$1 want=$2 end=$((SECONDS + ${3:-90}))
  while [[ $(llm_code "$tok") != "$want" ]]; do (( SECONDS < end )) || return 1; sleep 2; done
}
scim() { # scim METHOD PATH [JSON]: as the identity provider; body in $W/api
  local -a a=(-s -o "$W/api" -w '%{http_code}' -X "$1" -H "Authorization: Bearer $SCIM_TOKEN" -H 'Content-Type: application/scim+json')
  [[ $# -ge 3 ]] && a+=(-d "$3")
  command curl "${a[@]}" "$BASE/scim/v2$2"
}
budget_state() { kubectl -n "$NS" get "budgets.$G" "$(printf 'attack1-limit-%02d' "$1")" -o json | uv run --no-project python -c 'import json,sys
d=json.load(sys.stdin); c=[x for x in d.get("status",{}).get("conditions",[]) if x["type"]=="Ready"]
print((c[0]["status"]+" "+c[0]["reason"]) if c else "none")'; }

# vv6c · offboarding is applied first in every controller pass: it stays enforced when the Budgets use all 16 gateway limits.
at_case_where vv6c AT-GHSA-vv6c-pjgf-8qv8
kubectl -n "$NS" delete "budgets.$G" $(budgets) --ignore-not-found >/dev/null 2>&1 || true
{
  for i in $(seq 1 16); do
    printf 'apiVersion: %s/v1alpha1\nkind: Budget\nmetadata: { name: attack1-limit-%02d }\nspec: { group: attack1-group-%02d, groupRequestsPerDay: 100 }\n---\n' "$G" "$i" "$i"
  done
  printf 'apiVersion: %s/v1alpha1\nkind: Budget\nmetadata: { name: attack1-limit-17 }\nspec: { group: attack1-group-17, groupRequestsPerDay: 100 }\n' "$G"
} > "$W/budgets.yaml"
kubectl -n "$NS" apply -f "$W/budgets.yaml" >/dev/null || fail "vv6c create the 17 Budgets"
for i in $(seq 1 16); do
  wait_for 120 "[[ \$(budget_state $i) == 'True Enforced' ]]" || fail "vv6c Budget $i is not enforced: $(budget_state $i)"
done
wait_for 120 '[[ $(budget_state 17) == "False TooManyLimits" ]]' || fail "vv6c the 17th group limit must be left out with TooManyLimits: $(budget_state 17)"
# The person still holds a valid identity provider token; offboarding must refuse the next call at the gateway and record it.
SCIM_TOKEN=$(kubectl -n "$NS" get secret ambit-console-keys -o jsonpath='{.data.scim-token}' | base64 -d)
wait_for 90 'h=$(kubectl -n "$NS" get lease ambit-key-writer -o jsonpath="{.spec.holderIdentity}" 2>/dev/null); [[ -n "$h" && $(kubectl -n "$NS" get pod "$h" -o jsonpath="{.status.phase}{.metadata.deletionTimestamp}" 2>/dev/null) == Running ]]' ||
  fail "vv6c the console did not take the key Lease"
# A dedicated Keycloak and SCIM fixture identity, so other people's offboarding state is not touched.
KC_ADMIN=$(command curl -s -d grant_type=password -d client_id=admin-cli -d username=admin -d password=admin \
  "$KC/realms/master/protocol/openid-connect/token" | uv run --no-project python -c 'import json,sys;print(json.load(sys.stdin)["access_token"])')
FIXTURE="attack1-$(openssl rand -hex 4)"
FIXTURE_EMAIL="$FIXTURE@example.com"; FIXTURE_PASS="$FIXTURE-test-pass"
GID=$(command curl -s -H "Authorization: Bearer $KC_ADMIN" "$KC/admin/realms/acme/groups" | uv run --no-project python -c 'import json,sys
for g in json.load(sys.stdin):
    if g.get("path") == "/ml-research": print(g["id"]); break')
[[ -n "$GID" ]] || fail "vv6c the ml-research Keycloak group was not found"
uc=$(printf '%s' "{\"username\":\"$FIXTURE\",\"email\":\"$FIXTURE_EMAIL\",\"emailVerified\":true,\"enabled\":true,\"firstName\":\"Attack1\",\"lastName\":\"Fixture\",\"credentials\":[{\"type\":\"password\",\"value\":\"$FIXTURE_PASS\",\"temporary\":false}]}" | \
  command curl -s -o "$W/kc" -w '%{http_code}' -X POST -H "Authorization: Bearer $KC_ADMIN" -H 'Content-Type: application/json' --data-binary @- "$KC/admin/realms/acme/users")
[[ "$uc" == 201 ]] || fail "vv6c could not create the fixture Keycloak user: HTTP $uc $(head -c 300 "$W/kc")"
KC_UID=$(command curl -s -H "Authorization: Bearer $KC_ADMIN" "$KC/admin/realms/acme/users?username=$FIXTURE&exact=true" | uv run --no-project python -c 'import json,sys;print(json.load(sys.stdin)[0]["id"])')
[[ $(command curl -s -o /dev/null -w '%{http_code}' -X PUT -H "Authorization: Bearer $KC_ADMIN" "$KC/admin/realms/acme/users/$KC_UID/groups/$GID") == 204 ]] || fail "vv6c could not add the fixture user to ml-research"
fixture_token() { command curl -s -d grant_type=password -d client_id=ambit-cli-test -d username="$FIXTURE" -d password="$FIXTURE_PASS" \
  "$KC/realms/acme/protocol/openid-connect/token" | uv run --no-project python -c 'import json,sys;print(json.load(sys.stdin)["access_token"])'; }
c=$(scim POST /Users "{\"schemas\":[\"urn:ietf:params:scim:schemas:core:2.0:User\"],\"userName\":\"$FIXTURE_EMAIL\",\"active\":true,\"emails\":[{\"value\":\"$FIXTURE_EMAIL\",\"primary\":true}]}")
if [[ "$c" == 409 ]]; then
  [[ $(scim GET "/Users?filter=userName%20eq%20%22$FIXTURE_EMAIL%22") == 200 ]] || fail "vv6c scim lookup: $(cat "$W/api")"
  FIXTURE_ID=$(field 'd["Resources"][0]["id"]')
else
  [[ "$c" == 201 ]] || fail "vv6c scim create: HTTP $c $(cat "$W/api")"
  FIXTURE_ID=$(field 'd["id"]')
fi
A9=$(fixture_token)
wait_llm_code "$A9" 200 90 || fail "vv6c the fixture token is not accepted before offboarding: $(head -c 300 "$W/llm")"
[[ $(scim PATCH "/Users/$FIXTURE_ID" "$PATCH_OFF") == 200 ]] || fail "vv6c offboard: $(cat "$W/api")"
wait_llm_code "$A9" 403 30 || fail "vv6c the offboarded fixture token was not refused: $(llm_code "$A9") $(head -c 300 "$W/llm")"
# The first 403 can still be "no-rule": the person's access is gone, but the route policy ambit-offboarded has not reached the gateway yet.
# Reactivating then would leave no call refused as offboarded. Keep calling until the audit shows a refusal "offboarded", and only then reactivate.
end=$((SECONDS + 60))
until has_call "refusal=offboarded&email=$FIXTURE_EMAIL&outcome=refused" "c.get(\"status\")==\"403\""; do
  if (( SECONDS >= end )); then
    calls "email=$FIXTURE_EMAIL&outcome=refused" >/dev/null
    fail "vv6c no call of the offboarded fixture person was refused as offboarded within 60 s; the refusals seen: $(head -c 800 "$W/api")"
  fi
  llm_code "$A9" >/dev/null || true; sleep 2
done
[[ $(scim PATCH "/Users/$FIXTURE_ID" "$PATCH_ON") == 200 ]] || fail "vv6c reactivate: $(cat "$W/api")"
wait_llm_code "$(fixture_token)" 200 30 || fail "vv6c reactivation did not let the fixture person call again"
sign_in local admin@ambit.local "$PW"
wait_for 120 'has_call "refusal=offboarded&email=$FIXTURE_EMAIL&outcome=refused" "c.get(\"status\")==\"403\""' ||
  fail "vv6c no offboarded refusal record for the fixture identity: $(head -c 800 "$W/api")"
pass "vv6c 17 group limits: the 17th Budget is Ready=False TooManyLimits; offboarding still refuses the fixture person's next call (403, refusal offboarded) and reactivation lets it through"
kubectl -n "$NS" delete "budgets.$G" $(budgets) --ignore-not-found >/dev/null

# session-02 · a session ID used by another person gives that person only their own rights.
at_case_where session-02 AT-SESSION-02
kubectl -n "$NS" apply -f test/protection/objects.yaml >/dev/null
kubectl -n "$NS" rollout status deploy/crm --timeout=180s >/dev/null
kubectl -n "$NS" wait "servers.$G" crm --for=condition=ToolsPinned --timeout=120s >/dev/null || fail "session-02 crm tools not pinned"
kubectl -n "$NS" wait "servers.$G" crm --for=condition=Ready --timeout=120s >/dev/null || fail "session-02 crm not Ready"
A1=$(token user01); A9=$(token user09)
for _ in $(seq 1 30); do tools "$A1"; [[ " $TOOLS " == *" crm_get_customer "* ]] && break; sleep 2; done
[[ " $TOOLS " == *" crm_get_customer "* ]] || fail "session-02 user01 does not see crm_get_customer: $TOOLS"
mcp_open "$A1"; U1SID=$SID
r=$(call crm_get_customer '{"id":"41"}')
[[ "$r" == ok* ]] || fail "session-02 user01's own call in the session failed: $r"
# raw_mcp TOKEN SID JSON: one tools/call in the session; sets RM_STATUS and puts the JSON-RPC response text in $W/rm.body
raw_mcp() {
  local st
  st=$(command curl -s -D "$W/rm.h" -o "$W/rm.raw" -w '%{http_code}' -H "Authorization: Bearer $1" -H "Mcp-Session-Id: $2" \
    -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d "$3" "$MCP")
  awk '/^data: /{print substr($0, 7); next} /^\{/{print}' "$W/rm.raw" > "$W/rm.body"
  RM_STATUS=$st
}
request() { printf '{"jsonrpc":"2.0","id":41,"method":"tools/call","params":{"name":"%s","arguments":{"id":"42"}}}' "$1"; }
SINCE=$(date -u +"%Y-%m-%d %H:%M:%S"); sleep 1
raw_mcp "$A9" "$U1SID" "$(request crm_get_customer)"; ST_DENIED=$RM_STATUS; cp "$W/rm.body" "$W/denied.body"
raw_mcp "$A9" "$U1SID" "$(request crm_no_such_tool)"; ST_UNKNOWN=$RM_STATUS
[[ "$ST_DENIED" == "$ST_UNKNOWN" && "$(cat "$W/denied.body")" == "$(cat "$W/rm.body")" && "$(cat "$W/denied.body")" == *'"error"'* ]] ||
  fail "session-02 a session ID used by another person did not give only that person's rights: HTTP $ST_DENIED $(cat "$W/denied.body") / unknown tool: HTTP $ST_UNKNOWN $(cat "$W/rm.body")"
SESSH=$(printf %s "$U1SID" | shasum -a 256 | cut -c1-16)
q="SELECT count(), any(LogAttributes['jwt.email']), any(LogAttributes['ambit.refusal']), any(LogAttributes['ambit.session.mcp']) FROM otel.otel_logs WHERE Timestamp >= '$SINCE' AND LogAttributes['gen_ai.tool.name'] = 'get_customer' AND LogAttributes['jwt.email'] = 'user09@example.com' FORMAT TSV"
wait_for 120 '[[ -n $(ch "$q") && $(ch "$q" | cut -f1) -ge 1 ]]' || fail "session-02 no audit record of user09's refused call within 120 s"
rec=$(ch "$q"); IFS=$'\t' read -r n email refusal sess <<<"$rec"
[[ "$n" -ge 1 && "$email" == user09@example.com && "$refusal" == no-rule && "$sess" == "$SESSH" ]] ||
  fail "session-02 audit record (count, email, refusal, session hash): '$rec', want refusal no-rule and session hash $SESSH"
# user01's session still works after user09's call.
TOK=$A1; SID=$U1SID
r=$(call crm_get_customer '{"id":"43"}')
[[ "$r" == ok* ]] || fail "session-02 user01's session stopped working after user09's call: $r"
pass "session-02 a session ID used by another person gives that person only their own rights: the call gets the unknown-name answer (same as a tool that does not exist), recorded with refusal no-rule, user09 and session hash $SESSH; user01's session still works"

done_step attack1
