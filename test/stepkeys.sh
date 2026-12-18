#!/usr/bin/env bash
# Personal API keys: the gateway accepts a key exactly like its owner's JWT, refuses every invalid credential, never
# forwards the key, records one identity, and only the console writes key objects. Run after `make install`.
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
LLM=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
KC=http://keycloak.localtest.me:$HOST_PORT
NC=system:serviceaccount:kube-system:namespace-controller
body='{"model":"mock/echo","messages":[{"role":"user","content":"hi"}]}'
# code [curl args]: HTTP status of one chat request; the answer is in $W/llm
code() { command curl -s -o "$W/llm" -w '%{http_code}' "$LLM" -H 'Content-Type: application/json' "$@" -d "$body"; }
seen_key() { uv run --no-project python -c 'import json,sys;print(json.load(open(sys.argv[1]))["x_seen"]["ambit_value"])' "$W/llm"; }
field() { uv run --no-project python -c "import json,sys;d=json.load(open(sys.argv[1]));print($1)" "$W/api"; }
scim() { # scim METHOD PATH [JSON]: as the identity provider; body in $W/api
  local -a a=(-s -o "$W/api" -w '%{http_code}' -X "$1" -H "Authorization: Bearer $SCIM_TOKEN" -H 'Content-Type: application/scim+json')
  [[ $# -ge 3 ]] && a+=(-d "$3")
  command curl "${a[@]}" "$BASE/scim/v2$2"
}
SCIM_ID=""; DEACTIVATED=""; DISABLED=""
PATCH_ON='{"Operations":[{"op":"replace","path":"active","value":true}]}'
PATCH_OFF='{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"Replace","path":"active","value":"False"}]}'
past() { date -u -v-1H +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '1 hour ago' +%Y-%m-%dT%H:%M:%SZ; }
cleanup() {
  kubectl -n "$NS" delete "accessrules.$G" keys-everyone-mock keys-eng-mock keys-users-mock keys-users-tool --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "budgets.$G" keys-user09 --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete secret forge-test forge-scope --ignore-not-found >/dev/null 2>&1 || true
  drop_forged_keys
  [[ -n "$DISABLED" ]] && helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --wait --timeout 5m >/dev/null 2>&1 || true
  # R3-3: reactivation clears the block list and the owner flag (the console answers 503 until it holds the key Lease)
  [[ -n "$DEACTIVATED" ]] && { wait_for 60 '[[ $(scim PATCH "/Users/$SCIM_ID" "$PATCH_OFF") == 200 ]]' && wait_for 60 '[[ $(scim PATCH "/Users/$SCIM_ID" "$PATCH_ON") == 200 ]]'; } >/dev/null 2>&1 || true
  local pw; pw=$(kubectl -n "$NS" get secret ambit-initial-admin -o jsonpath='{.data.password}' 2>/dev/null | base64 -d) || true
  if sign_in local admin@ambit.local "$pw" >/dev/null 2>&1; then
    for id in ${KEYIDS[@]+"${KEYIDS[@]}"}; do api DELETE "/api/admin/keys/$id" >/dev/null 2>&1 || true; done
  fi
}
trap 'rc=$?; cleanup; on_exit "$rc"' EXIT

ensure_llm_setup "$NS"
# The Keycloak realm is imported once, at its first start: restart it when the realm lacks this test's users.
if [[ -z "$(token keytest 2>/dev/null || true)" || -z "$(token noemail 2>/dev/null || true)" ]]; then
  kubectl -n "$NS" rollout restart deploy/keycloak >/dev/null && kubectl -n "$NS" rollout status deploy/keycloak --timeout=300s >/dev/null
  wait_for 120 '[[ -n "$(token keytest 2>/dev/null)" && -n "$(token noemail 2>/dev/null)" ]]' || fail "0 keycloak realm lacks the users keytest or noemail"
fi
kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: keys-everyone-mock }
spec: { allSignedIn: true, models: [mock-echo] }
EOF
PW=$(kubectl -n "$NS" get secret ambit-initial-admin -o jsonpath='{.data.password}' | base64 -d)
SCIM_TOKEN=$(kubectl -n "$NS" get secret ambit-console-keys -o jsonpath='{.data.scim-token}' | base64 -d)
# a run that stopped half way may have left keytest offboarded: reactivate it first
if [[ $(scim GET '/Users?filter=userName%20eq%20%22keytest@example.com%22') == 200 ]]; then
  OLD_ID=$(field 'd["Resources"][0]["id"] if d.get("Resources") else ""')
  # ponytail: a failed deactivation (503) can leave the block set with the user still active, and PATCH active=true on an
  # active user changes nothing; deactivating again, then reactivating, completes and clears it.
  [[ -z "$OLD_ID" ]] || { wait_for 60 '[[ $(scim PATCH "/Users/$OLD_ID" "$PATCH_OFF") == 200 ]]' && wait_for 60 '[[ $(scim PATCH "/Users/$OLD_ID" "$PATCH_ON") == 200 ]]'; } || true
fi
sign_in local admin@ambit.local "$PW"
[[ $(api POST /api/test/keys/reset-limits '{}') == 204 ]] || fail "0 reset-limits hook: $(cat "$W/api")"
mkkey llm-key llm; K=$KEY; KID_K=$KID
mkkey mcp-key mcp; M=$KEY; MID=$KID
wait_for 60 '[[ $(code -H "Authorization: Bearer $K") == 200 ]]' || fail "0 a new key is not accepted: $(cat "$W/llm")"

at_case_where 1 AT-SECRET-01
# 1 · allowed in both headers; route filters run after authentication: the model is reached and never sees an ambit_ value
[[ $(code -H "Authorization: Bearer $K") == 200 && $(seen_key) == False ]] || fail "1 bearer key: $(cat "$W/llm")"
[[ $(code -H "x-api-key: $K") == 200 && $(seen_key) == False ]] || fail "1 x-api-key: $(cat "$W/llm")"
pass "1 a key in either header reaches the model; the model received no ambit_ value ($(uv run --no-project python -c 'import json,sys;print(json.load(open(sys.argv[1]))["x_seen"]["headers"])' "$W/llm"))"

# 1b · #115: a path the LLM host does not serve answers 404 with or without a key (a wrong base URL must not look like a
# bad key), the body names the path, and the known paths keep their authentication
LLMHOST=http://llm.localtest.me:$HOST_PORT
at() { command curl -s -o "$W/llm" -w '%{http_code}' -X POST "$LLMHOST$1" -H 'Content-Type: application/json' "${@:2}" -d "$body"; }
[[ $(at /v1/v1/messages -H "x-api-key: $K") == 404 ]] || fail "1b /v1/v1/messages with a valid key: $(cat "$W/llm")"
grep -q 'no such path on the Ambit LLM gateway: /v1/v1/messages' "$W/llm" || fail "1b the 404 body does not name the path: $(cat "$W/llm")"
[[ $(at /v1/v1/chat/completions) == 404 ]] || fail "1b an unknown path with no key: $(cat "$W/llm")"
[[ $(at /v1/messages/count_tokens -H "x-api-key: $K") == 404 ]] || fail "1b count_tokens: $(cat "$W/llm")"
[[ $(at /v1/messages) =~ ^40[13]$ ]] || fail "1b /v1/messages with no key must stay refused: $(cat "$W/llm")"
[[ $(at /v1/chat/completions -H "x-api-key: ambit_wrongwrongwrongwrongwrongwrongwrongwrongwro") == 403 ]] || fail "1b a wrong key on a known path: $(cat "$W/llm")"
[[ $(code -H "x-api-key: $K") == 200 ]] || fail "1b a model call must still work: $(cat "$W/llm")"
pass "1b unknown LLM paths answer 404 with or without a key; known paths keep 401/403; a model call works"
# #940: the 404 and the "no key" text are chosen in the response metadata by the host name that the Gateway looked the route up with
# (destination.hostname), so the same host in capital letters, with its port or with a name before it gives the same answers as the plain name. If the
# name were not set there, the answer would be the plain 403 or 404 of the gateway, without the body of Ambit.
for hh in "LLM.localtest.me:$HOST_PORT" "Llm.LocalTest.Me" "LLM.LOCALTEST.ME:$HOST_PORT"; do
  [[ $(command curl -s -o "$W/llm" -w '%{http_code}' -X POST "$LLMHOST/v1/v1/messages" -H "Host: $hh" -H 'Content-Type: application/json' -H "x-api-key: $K" -d "$body") == 404 ]] &&
    grep -q 'no such path on the Ambit LLM gateway: /v1/v1/messages' "$W/llm" || fail "1b the unknown path on the host written as $hh: $(cat "$W/llm") (destination.hostname in the response metadata)"
  [[ $(command curl -s -o "$W/llm" -w '%{http_code}' -X POST "$LLMHOST/v1/chat/completions" -H "Host: $hh" -H 'Content-Type: application/json' -d "$body") == 403 ]] &&
    grep -q 'no Ambit key or token was sent' "$W/llm" || fail "1b no credential on the host written as $hh: $(cat "$W/llm") (destination.hostname in the response metadata)"
done
pass "1b the same host written in capital letters or with its port gets the same 404 and the same text for a missing key"

# 1c · #139: Codex asks GET /v1/models?client_version=... and reads {"models": [...]}; it gets that. Any other request
# keeps the OpenAI list, and the same identity gate applies to both.
models() { command curl -s -o "$W/llm" -w '%{http_code}' "$LLMHOST/v1/models$1" "${@:2}"; }
[[ $(models '?client_version=0.159.3' -H "x-api-key: $K") == 200 && "$(cat "$W/llm")" == '{"models":[]}' ]] || fail "1c Codex model list: $(cat "$W/llm")"
[[ $(models '' -H "x-api-key: $K") == 200 && "$(cat "$W/llm")" == *'"object":"list"'* && "$(cat "$W/llm")" == *'"data":['* ]] || fail "1c OpenAI model list: $(cat "$W/llm")"
[[ $(models '?client_version=0.159.3') =~ ^40[13]$ && $(models '?client_version=0.159.3' -H "x-api-key: ambit_wrongwrongwrongwrongwrongwrongwrongwrongwro") == 403 ]] || fail "1c Codex model list without a valid key: $(cat "$W/llm")"
pass "1c GET /v1/models?client_version= answers {\"models\":[]} for Codex, the OpenAI list otherwise; both need a key"
# 1d · #490: a key lists only the models its owner may use. K belongs to the local admin: the models granted to everyone
#      (mock/echo, gemma) are listed, and the models that only ml-research may use are not
[[ $(models '' -H "x-api-key: $K") == 200 ]] || fail "1d GET /v1/models with the key: $(cat "$W/llm")"
ids=" $(uv run --no-project python -c 'import json,sys;print(" ".join(m["id"] for m in json.load(open(sys.argv[1]))["data"]))' "$W/llm") "
[[ "$ids" == *" mock/echo "* && "$ids" == *" google/gemma-4-31b-it:free "* ]] || fail "1d the key's model list lacks mock/echo or gemma: $ids"
[[ "$ids" != *" nvidia/nemotron-3-super-120b-a12b:free "* && "$ids" != *" mock/free "* ]] || fail "1d the key's model list holds a model that only ml-research may use: $ids"
pass "1d GET /v1/models with a key lists only the models its owner may use"

# 2 · refused: no credential, wrong key, broken JWT, wrong-scope key, valid JWT + wrong key
at_case_where 2 AT-SIGNIN-01
START2=$(date -u -v-5S +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '5 seconds ago' +%Y-%m-%dT%H:%M:%SZ)
NEXT2=$(date -u -v+2d +%Y-%m-%d 2>/dev/null || date -u -d '+2 days' +%Y-%m-%d)
audit2() { api GET "/api/audit?$1&from=$START2&to=$NEXT2&limit=200&protocol=false"; }
has_call2() { [[ $(audit2 "$1") == 200 && $(field "sum(1 for c in d['calls'] if $2)") -ge 1 ]]; }
TOK=$(token user01)
# First prove a valid JWT works (after a Keycloak restart the gateway holds the old keys until the controller
# refreshes them, every 5 minutes), so the JWT refusals below cannot pass merely because every JWT is rejected.
wait_for 400 '[[ $(code -H "Authorization: Bearer $TOK") == 200 ]]' || fail "2 user01's JWT alone must work: $(cat "$W/llm")"
# #321: no credential (or an empty one, as opencode 2's service sent) is told so; a wrong key or token is not
NOKEY='no Ambit key or token was sent'
[[ $(code) == 403 ]] && grep -q "$NOKEY" "$W/llm" || fail "2 no credential: $(cat "$W/llm")"
[[ $(code -H "Authorization: Bearer ") == 403 ]] && grep -q "$NOKEY" "$W/llm" || fail "2 an empty Bearer: $(cat "$W/llm")"
[[ $(at /v1/messages) == 403 ]] && grep -q '"authentication_error"' "$W/llm" && grep -q "$NOKEY" "$W/llm" || fail "2 no credential on /v1/messages: $(cat "$W/llm")"
RND=$(openssl rand -hex 22); FAKE="ambit_${RND:0:43}"; PFX=${FAKE:0:10}
[[ $(code -H "Authorization: Bearer $FAKE") == 403 ]] && ! grep -q "$NOKEY" "$W/llm" || fail "2 wrong key: $(cat "$W/llm")"
[[ $(code -H "Authorization: Bearer eyJhbGciOiJSUzI1NiJ9.e30.x") == 403 ]] && ! grep -q "$NOKEY" "$W/llm" || fail "2 broken JWT: $(cat "$W/llm")"
[[ $(code -H "x-api-key: $M") == 403 ]] || fail "2 an MCP-scoped key reached the LLM gateway: $(cat "$W/llm")"
[[ $(code -H "Authorization: Bearer $TOK" -H "x-api-key: ambit_wrong") == 403 ]] || fail "2 JWT + wrong key: $(cat "$W/llm")"
wait_for 120 'has_call2 "refusal=no-credentials" "c.get(\"status\")==\"403\""' || fail "2 no no-credentials record: $(head -c 800 "$W/api")"
wait_for 120 'has_call2 "refusal=invalid-key" "c.get(\"keyPrefix\")==\"$PFX\" and c[\"identity\"]==\"invalid key\" and not c.get(\"email\")"' ||
  fail "2 no invalid-key record with prefix $PFX: $(head -c 800 "$W/api")"
! grep -q "${FAKE:10}" "$W/api" || fail "2 the rest of the wrong key is in the Audit answer"
pass "2 no credential, wrong key, broken JWT, wrong-scope key, JWT + wrong key: refused (only no credential is told the key is missing); no-credentials and invalid-key with key prefix $PFX (and none of the rest of the key) are recorded; JWT alone: allowed"

# 3 · expiry is checked by the gateway on every request (the test hook sets until to the past, through the console)
[[ $(api POST "/api/test/keys/$KID_K/expire" "{\"until\":\"$(past)\"}") == 204 ]] || fail "3 expire hook: $(cat "$W/api")"
wait_for 10 '[[ $(code -H "Authorization: Bearer $K") == 403 ]]' || fail "3 an expired key still works: $(cat "$W/llm")"
pass "3 an expired key is refused within 10 s"

# 3b · a key revokes itself (DELETE /api/keys/self, the key as bearer, no cookie); another key of the person stays
mkkey self-a llm; SA=$KEY; SA_ID=$KID; mkkey self-b llm; SB=$KEY
wait_for 30 '[[ $(code -H "Authorization: Bearer $SA") != 403 ]]' || fail "3b the new key does not work: $(cat "$W/llm")"
[[ $(command curl -s -o "$W/self" -w '%{http_code}' -X DELETE -b "$W/jar" "$BASE/api/keys/self") == 401 ]] || fail "3b a session without the key was accepted: $(cat "$W/self")"
[[ $(command curl -s -o "$W/self" -w '%{http_code}' -X DELETE -H "Authorization: Bearer $SA" "$BASE/api/keys/self") == 204 ]] || fail "3b self-revoke: $(cat "$W/self")"
wait_for 10 '[[ $(code -H "Authorization: Bearer $SA") == 403 ]]' || fail "3b a revoked key still works: $(cat "$W/llm")"
[[ $(code -H "Authorization: Bearer $SB") != 403 ]] || fail "3b the other key stopped working: $(cat "$W/llm")"
[[ $(api GET /api/admin/key-events) == 200 && $(field 'sum(1 for e in d["events"] if e["action"]=="revoke-self" and e["keyId"]=="'"$SA_ID"'")') == 1 ]] || fail "3b no History record: $(head -c 600 "$W/api")"
pass "3b a key revoked itself with DELETE /api/keys/self (204), is refused at once; a session alone gets 401; the other key works"

# 4 · only the Lease-holding console writes key objects; namespace cleanup can still delete them
kubectl -n "$NS" create secret generic forge-test --from-literal=key=x >/dev/null
if kubectl -n "$NS" label secret forge-test ambitproject.dev/key=true ambitproject.dev/key-llm=true 2>"$W/err"; then
  fail "4a relabelling a Secret into a key was admitted"
fi
grep -q "only the Ambit console may write personal API key objects" "$W/err" || fail "4a wrong refusal: $(cat "$W/err")"
kubectl -n "$NS" delete secret forge-test >/dev/null
! kubectl -n "$NS" delete secret "ambit-key-$MID" 2>"$W/err" || fail "4a an admin's kubectl deleted a key directly"
grep -q "only the Ambit console may write personal API key objects" "$W/err" || fail "4a direct delete refused for the wrong reason: $(cat "$W/err")"
pass "4a a Secret relabelled into a key, and a direct delete of a key, are refused by admission"
# 4b · a Secret with only the scope label (not protected) holding the hash of a known value gives no access
FORGED=ambit_forgedforgedforgedforgedforgedforgedforged1
HASH=$(printf %s "$FORGED" | shasum -a 256 | cut -d' ' -f1)
kubectl -n "$NS" create secret generic forge-scope --from-literal=key="{\"keyHash\":\"sha256:$HASH\",\"metadata\":{\"keyId\":\"forged\",\"email\":\"admin@ambit.local\",\"groups\":[],\"until\":\"2099-01-01T00:00:00Z\"}}" >/dev/null
kubectl -n "$NS" label secret forge-scope ambitproject.dev/key-llm=true >/dev/null
# Positive control: a real key made after the forged Secret is read through the same selectors; once it is accepted,
# the forged Secret has had the time to load too.
mkkey control-key llm
wait_for 90 '[[ $(code -H "Authorization: Bearer $KEY") == 200 ]]' || fail "4b the control key is not accepted: $(cat "$W/llm")"
[[ $(code -H "Authorization: Bearer $FORGED") == 403 ]] || fail "4b a Secret with only the scope label was accepted as a key: $(cat "$W/llm")"
kubectl -n "$NS" delete secret forge-scope >/dev/null
pass "4b a Secret labelled only key-llm, holding a known hash, gives 403"
# 4c · no Lease: unrelated writes work, and the namespace controller can still delete a key Secret
kubectl -n "$NS" delete lease ambit-key-writer --as="$NC" >/dev/null || fail "4c delete the Lease as the namespace controller"
kubectl -n "$NS" create secret generic "unrelated-$$" --from-literal=a=b >/dev/null || fail "4c an unrelated Secret write failed without the Lease"
kubectl -n "$NS" delete secret "unrelated-$$" >/dev/null
kubectl -n "$NS" delete secret "ambit-key-$MID" --as="$NC" >/dev/null || fail "4c namespace deletion must be able to remove a key while the Lease is absent"
wait_for 30 'kubectl -n "$NS" get lease ambit-key-writer' || fail "4c the console did not re-create the Lease within 30 s"
pass "4c with no Lease: unrelated Secret created; a key Secret deleted as the namespace controller; the Lease came back"

# 5 · audit: one identity per record, the key id, never a JWT subject on key records
day=$(date -u +%Y-%m-%d); next=$(date -u -v+1d +%Y-%m-%d 2>/dev/null || date -u -d tomorrow +%Y-%m-%d)
keyrecs() { # keyrecs EMAIL KEYID: records of calls made with that key
  [[ $(api GET "/api/audit?email=$1&from=$day&to=$next") == 200 ]] || return 1
  field 'sum(1 for c in d["calls"] if c.get("identity")=="key" and c.get("keyId")=="'"$2"'")'
}
wait_for 90 '[[ $(keyrecs admin@ambit.local "$KID_K") -ge 1 ]]' || fail "5 no key record: $(head -c 600 "$W/api")"
[[ $(field 'sum(1 for c in d["calls"] if c.get("identity")=="key" and c.get("subject"))') == 0 ]] || fail "5 a key record carries a subject"
[[ $(field 'sum(1 for c in d["calls"] if c.get("identity")=="key" and c.get("email")!="admin@ambit.local")') == 0 ]] || fail "5 a key record has another identity"
pass "5 audit records the key's requests as the owner, with the key id and no subject"

# 11 · the settings endpoint reports the chart values
[[ $(api GET /api/settings/keys) == 200 && "$(field '__import__("json").dumps(d,sort_keys=True)')" == '{"enabled": true, "inactivityDays": 30, "lastUsedAvailable": true, "maxDays": 365}' ]] || fail "11 settings: $(cat "$W/api")"
pass "11 GET /api/settings/keys: $(cat "$W/api")"

# 6 · offboarding: keytest's key is refused at once (block list) and deleted (SCIM, as in step 6)
at_case_where 6 AT-SCOPE-03
sign_in keycloak keytest keytest-test-pass
mkkey keytest-laptop llm; AK=$KEY; AKID=$KID; AKPFX=${AK:0:10}
START6=$(date -u -v-5S +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '5 seconds ago' +%Y-%m-%dT%H:%M:%SZ)
NEXT6=$(date -u -v+2d +%Y-%m-%d 2>/dev/null || date -u -d '+2 days' +%Y-%m-%d)
wait_for 60 '[[ $(code -H "Authorization: Bearer $AK") == 200 ]]' || fail "6 keytest's key is not accepted: $(cat "$W/llm")"
c=$(scim POST /Users '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"keytest@example.com","active":true,"emails":[{"value":"keytest@example.com","primary":true}]}')
if [[ "$c" == 409 ]]; then  # a rerun: the SCIM user stays after the test
  [[ $(scim GET '/Users?filter=userName%20eq%20%22keytest@example.com%22') == 200 ]] || fail "6 scim lookup"
  SCIM_ID=$(field 'd["Resources"][0]["id"]')
else
  [[ "$c" == 201 ]] || fail "6 scim create: $c $(cat "$W/api")"
  SCIM_ID=$(field 'd["id"]')
fi
DEACTIVATED=1
[[ $(scim PATCH "/Users/$SCIM_ID" "$PATCH_OFF") == 200 ]] || fail "6 deactivate: $(cat "$W/api")"
wait_for 10 '[[ $(code -H "Authorization: Bearer $AK") == 403 ]]' || fail "6 an offboarded person's key still works"
wait_for 5 '[[ $(code -H "Authorization: Bearer $(token keytest)") == 403 ]]' || fail "6 the offboarded person's JWT still works"
! kubectl -n "$NS" get secret "ambit-key-$AKID" >/dev/null 2>&1 || fail "6 the key Secret survived offboarding"
sign_in local admin@ambit.local "$PW"
offboarded_key_records() {
  [[ $(api GET "/api/audit?refusal=offboarded&email=keytest@example.com&from=$START6&to=$NEXT6&limit=200&protocol=false") == 200 ]] || return 1
  [[ $(field 'sum(1 for c in d["calls"] if c.get("status")=="403" and c.get("identity")=="jwt")') -ge 1 ]] || return 1
  [[ $(api GET "/api/audit?refusal=invalid-key&from=$START6&to=$NEXT6&limit=200&protocol=false") == 200 ]] || return 1
  [[ $(field "sum(1 for c in d[\"calls\"] if c.get(\"status\")==\"403\" and c.get(\"keyPrefix\")==\"$AKPFX\")") -ge 1 ]]
}
wait_for 120 offboarded_key_records || fail "6 no offboarded JWT record or invalid-key prefix record for keytest: $(head -c 1200 "$W/api")"
! grep -q "${AK:10}" "$W/api" || fail "6 the rest of keytest's key is in the Audit answer"
[[ $(scim PATCH "/Users/$SCIM_ID" "$PATCH_ON") == 200 ]] || fail "6 reactivate: $(cat "$W/api")"
DEACTIVATED=""
wait_for 30 '[[ $(code -H "Authorization: Bearer $(token keytest)") == 200 ]]' || fail "6 reactivation did not lift the block"
sign_in keycloak keytest keytest-test-pass; mkkey keytest-again llm   # the owner flag is cleared: new keys are allowed
pass "6 offboarding refuses the key and the JWT at once (JWT recorded as offboarded, the deleted key as invalid-key with prefix $AKPFX) and deletes the key; reactivation allows both again"

# 7 · requireEmail: a token without an email claim is refused by default (Keycloak user "noemail")
NT=$(command curl -s -d grant_type=password -d client_id=ambit-cli-test -d username=noemail -d password=noemail-test-pass \
  "$KC/realms/acme/protocol/openid-connect/token" | uv run --no-project python -c 'import json,sys;print(json.load(sys.stdin)["access_token"])') || fail "7 no token for noemail"
[[ $(code -H "Authorization: Bearer $NT") == 403 ]] || fail "7 a JWT without email was not refused: $(cat "$W/llm")"
pass "7 a JWT without an email is refused (requireEmail default)"

# 8 · MCP: a key sees exactly the tools its owner's JWT sees (same groups)
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null && mcp_ready "$NS"
sign_in keycloak user09 user09-test-pass
mkkey user09-mcp mcp; MK=$KEY
tools "$(token user09)"; JWT_TOOLS=$TOOLS
wait_for 60 'try_tools "$MK"; [[ "$TOOLS" == "$JWT_TOOLS" ]]' || fail "8 key tools '$TOOLS' differ from JWT tools '$JWT_TOOLS'"
[[ -n "$JWT_TOOLS" ]] || fail "8 user09 sees no tools"
pass "8 MCP: a key gets its owner's tools ($JWT_TOOLS)"

# 8b · #484: the console test buttons make a key for one press, the real gateway answers it with the owner's rights, and no key
# is left. user01 (group eng) may use only get_current_time of the time server (see step4a) and not the everything server.
# The buttons are a console API (the key never reaches this script), so the scope is shown by what the gateway answers to the
# console's own key: the allowed tool is answered, the tool list holds only what the rules allow.
press() { api POST "/api/test/server/$1/$2" "$3"; }  # press SERVER tools|call JSON -> HTTP status, body in $W/api
sign_in keycloak user01 user01-test-pass
# 503 until the controller has published that the test-key rule is in force for the current rules (up to the activation time)
# (a person has 6 presses a minute and this block uses 6: the last press of the wait is List tools itself, it is not repeated)
wait_for 150 '[[ $(press time tools "{}") != 503 ]]' || fail "8b the test buttons stay 'gateway not ready': $(cat "$W/api")"
[[ $(field 'd["outcome"]') == answered ]] || fail "8b List tools was not answered: $(cat "$W/api")"
LT=$(field 'd["text"]')
[[ "$LT" == *get_current_time* && "$LT" != *convert_time* ]] || fail "8b List tools shows more than the rules allow: $LT"
# The test sends no arguments, so the time server answers the call with an input error ("timezone is required"): the console
# shows that as "reached" (the call got to the server and the rules allowed it). A tool the rules hide is "refused".
[[ $(press time call '{"tool":"get_current_time"}') == 200 && $(field 'd["outcome"]') == reached ]] || fail "8b Call a tool did not reach the server: $(cat "$W/api")"
# convert_time is read-only, so the console may send it, but the key has user01's rights and the gateway refuses it
CT=$(press time call '{"tool":"convert_time"}')
[[ "$CT" == 400 || ( "$CT" == 200 && $(field 'd["outcome"]') == refused ) ]] || fail "8b a tool the person's rules do not allow was not refused: $CT $(cat "$W/api")"
# a server that no rule names for this person: refused by the gateway (or not tested at all when it has no read-only tool)
EV=$(press everything tools "{}")
[[ "$EV" == 409 || ( "$EV" == 200 && $(field 'd["outcome"]') != answered ) ]] || fail "8b a press on a server the person may not use was answered: $EV $(cat "$W/api")"
# Send test call on the mock model (the rule keys-everyone-mock allows it to everyone; no real provider is called). The probe waits until
# the gateway has loaded the key, then one chat call is sent through the LLM route.
mpress() { api POST "/api/test/model/$1/call" "{}"; }  # mpress MODEL -> HTTP status, body in $W/api
# the controller publishes both readiness marks together, so the wait above covers this button too; the person has 6 presses a minute
[[ $(mpress mock-echo) == 200 && $(field 'd["outcome"]') == answered ]] || fail "8b Send test call on mock-echo: $(cat "$W/api")"
[[ $(field 'd["text"]') == mock-echo\ answered* ]] || fail "8b the model answer: $(cat "$W/api")"
# a Model that only ml-research may use: the gateway's denial of a Model is shown as "No access rule" (a plain 403, as for a key
# the pod has not loaded, is not: that text says the gateway did not accept the key)
[[ $(mpress nemotron-3-super) == 200 && $(field 'd["outcome"]') == refused && $(field 'd["text"]') == "No access rule lets you use nemotron-3-super."* ]] || fail "8b a Model the person may not use: $(cat "$W/api")"
sign_in local admin@ambit.local "$PW"
[[ $(api GET /api/admin/keys) == 200 ]] || fail "8b all keys: $(cat "$W/api")"
[[ $(field 'sum(1 for k in d.get("keys", d) if k.get("consoleTest"))') == 0 ]] || fail "8b a console test key is left after the presses: $(head -c 600 "$W/api")"
pass "8b console test buttons: List tools, Call a tool and Send test call answered with the owner's rights (a Model the rules do not allow is refused with the rules' text), a tool the rules do not allow is not answered, no key is left"

# 8c · #559: the scope of a console test key, held against the gateway directly. The console never gives the key to a browser, so
# the key is made here (forge_test_key). user09 (group ml-research) may use every tool of both servers, so a refusal below comes
# from the key's own target list, and the same call with user09's token is the control.
forge_test_key user09@example.com '["ml-research"]' '["tool:time/get_current_time"]' 150; TK=$FKEY
wait_for 90 'try_tools "$TK"; [[ $TOOLS == *time_get_current_time* ]]' || fail "8c the gateway does not accept the test key: $TOOLS"
[[ "$TOOLS" == time_get_current_time ]] || fail "8c the test key lists more than its one tool: $TOOLS"
CONVERT='{"source_timezone":"UTC","time":"12:00","target_timezone":"Asia/Seoul"}'
mcp_open "$TK"
r=$(call time_get_current_time '{"timezone":"Asia/Seoul"}'); [[ "$r" == ok*Asia/Seoul* ]] || fail "8c the listed tool was not answered: $r"
r=$(call time_convert_time "$CONVERT"); [[ "$r" == error* ]] || fail "8c another tool of the same server was answered: $r"
r=$(call everything_echo '{"message":"hello"}'); [[ "$r" == error* ]] || fail "8c a tool of another server was answered: $r"
mcp_open "$(token user09)"
r=$(call time_convert_time "$CONVERT"); [[ "$r" == ok* ]] || fail "8c control: user09's own token is refused for convert_time: $r"
r=$(call everything_echo '{"message":"hello"}'); [[ "$r" == ok* ]] || fail "8c control: user09's own token is refused for everything_echo: $r"
# After its until time the gateway refuses the key on the next request (the key is still in its Secret)
[[ $(mcp_status "$TK") == 200 ]] || fail "8c the test key is refused before its until time"
while (( $(date +%s) <= FEND + 5 )); do sleep 2; done
# the Secret is still there (the console's repair would remove a test key older than two minutes): the refusal is the gateway's check of until
console_kubectl get secret "ambit-key-$FKID" >/dev/null || fail "8c the test key's Secret is gone, so a refusal after its until time shows nothing"
c=$(mcp_status "$TK"); [[ "$c" == 401 || "$c" == 403 ]] || fail "8c the test key was not refused after its until time: HTTP $c"
[[ $(mcp_status "$(token user09)") == 200 ]] || fail "8c control: user09's own token is refused after the key ended"
drop_forged_keys
pass "8c a console test key with one tool: lists and answers only that tool, another tool of the server and a tool of another server are refused (user09's token is not), and the key is refused after its until time"

# 10 · mixed credentials: user09's key in x-api-key plus user01's JWT in Authorization is served as user09
#      (docs/api-keys.md: when a key is present, only the key counts and a token sent alongside is ignored)
at_case_where 10 AT-SCOPE-04
sign_in keycloak user09 user09-test-pass
mkkey user09-llm llm; ML=$KEY; ML_ID=$KID
START10=$(date -u -v-5S +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '5 seconds ago' +%Y-%m-%dT%H:%M:%SZ)
NEXT10=$(date -u -v+2d +%Y-%m-%d 2>/dev/null || date -u -d '+2 days' +%Y-%m-%d)
wait_for 60 '[[ $(code -H "x-api-key: $ML" -H "Authorization: Bearer $(token user01)" -H "x-ambit-agent: victim" -H "x-ambit-ingress: other") == 200 ]]' || fail "10 mixed credentials: $(cat "$W/llm")"
sign_in local admin@ambit.local "$PW"
mixed_request_record() {
  [[ $(api GET "/api/audit?key=$ML_ID&from=$START10&to=$NEXT10&limit=200&protocol=false") == 200 ]] || return 1
  [[ $(field "sum(1 for c in d[\"calls\"] if c.get(\"email\")==\"user09@example.com\" and c.get(\"keyId\")==\"$ML_ID\" and c.get(\"identity\")==\"key\" and not c.get(\"subject\") and not c.get(\"agent\") and c.get(\"ingress\",\"\") in (\"\",\"private\"))") -ge 1 ]]
}
wait_for 90 mixed_request_record || fail "10 no audit record of the mixed request as user09's key: $(head -c 800 "$W/api")"
[[ $(field 'sum(1 for c in d["calls"] if c.get("email")=="user01@example.com" or c.get("subject"))') == 0 ]] || fail "10 the record carries user01's identity"
pass "10 key + another person's JWT: key precedence serves it as user09; that request's record has user09's email, the key id, no subject or agent and no client ingress header"

# 9 · budgets: one counter per person, whatever the credential
flush() { kubectl -n "$NS" exec deploy/ambit-valkey -- sh -c "valkey-cli --scan --pattern 'ambit-llm*' | xargs -r valkey-cli del" >/dev/null 2>&1 || true; }
kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: keys-user09 }
spec: { group: ml-research, userRequestsPerDay: 1 }
EOF
kubectl -n "$NS" wait "budgets.$G" keys-user09 --for=condition=Ready --timeout=60s >/dev/null || fail "9 budget not Ready"
wait_rl "$NS" "group_ml-research.user: unit=DAY requests_per_unit=0,"   # the Budget's 1, minus one (budgets.go)
flush
hold_for_midnight 60; day=$(( $(date -u +%s) / 86400 * 86400 ))
b1=$(code -H "x-api-key: $ML")
# the answer is counted a moment after it arrives
for _ in $(seq 1 30); do [[ $(kubectl -n "$NS" exec deploy/ambit-valkey -- valkey-cli GET "ambit-llm_group_ml-research_user_user09@example.com_$day" 2>/dev/null | tr -d '\r') == 1 ]] && break; sleep 1; done
b2=$(code -H "x-api-key: $ML"); b3=$(code -H "Authorization: Bearer $(token user09)")
[[ "$b1" == 200 && "$b2" == 429 && "$b3" == 429 ]] || fail "9 user09's key then key then JWT: $b1 $b2 $b3 (want 200 429 429): $(cat "$W/llm")"
kubectl -n "$NS" delete "budgets.$G" keys-user09 >/dev/null
flush
pass "9 user09's key got one 200 then 429; her JWT then got 429 too (same counter)"

# 12 · apiKeys.enabled=false: the gateway still decides JWTs (group rule, offboarding); keys are refused
kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: keys-eng-mock }
spec: { groups: [eng], models: [mock-echo] }
EOF
kubectl -n "$NS" delete "accessrules.$G" keys-everyone-mock >/dev/null
wait_for 120 '[[ $(code -H "Authorization: Bearer $(token user01)") == 200 && $(code -H "Authorization: Bearer $(token user10)") == 403 ]]' || fail "12 setup: only the eng group rule should allow mock-echo"
sign_in keycloak keytest keytest-test-pass
mkkey keytest-before llm; KT=$KEY
wait_for 60 '[[ $(code -H "x-api-key: $KT") == 200 ]]' || fail "12 setup: keytest's key (group eng) is not accepted: $(cat "$W/llm")"
DISABLED=1
helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --set apiKeys.enabled=false --wait --timeout 5m >/dev/null
wait_for 90 '[[ $(code -H "x-api-key: $KT") =~ ^40[13]$ ]]' || fail "12 with keys off a key is still accepted: $(cat "$W/llm")"
[[ $(code -H "Authorization: Bearer $KT") =~ ^40[13]$ ]] || fail "12 with keys off a bearer key is accepted: $(cat "$W/llm")"
[[ $(code -H "Authorization: Bearer $(token keytest)") == 200 ]] || fail "12 with keys off a group-rule JWT user is refused: $(cat "$W/llm")"
DEACTIVATED=1
# the new console pod answers 503 ("retry") until it holds the key Lease (up to the 15 s lease time)
wait_for 60 '[[ $(scim PATCH "/Users/$SCIM_ID" "$PATCH_OFF") == 200 ]]' || fail "12 deactivate: $(cat "$W/api")"
wait_for 30 '[[ $(code -H "Authorization: Bearer $(token keytest)") == 403 ]]' || fail "12 with keys off an offboarded JWT user is not refused: $(cat "$W/llm")"
wait_for 60 '[[ $(scim PATCH "/Users/$SCIM_ID" "$PATCH_ON") == 200 ]]' || fail "12 reactivate: $(cat "$W/api")"
DEACTIVATED=""
helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --wait --timeout 5m >/dev/null
DISABLED=""
wait_for 60 '[[ $(code -H "Authorization: Bearer $(token keytest)") == 200 ]]' || fail "12 after restore the JWT user is refused"
sign_in keycloak keytest keytest-test-pass; mkkey keytest-after llm
wait_for 90 '[[ $(code -H "x-api-key: $KEY") == 200 ]]' || fail "12 after restore a new key is not accepted: $(cat "$W/llm")"
pass "12 apiKeys.enabled=false: group-rule JWT 200, keys refused, offboarded JWT 403; enabled again: keys work"

# 13 · users: a rule naming a person (keytest, in group eng) admits that person by JWT and by key and nobody else
# (user01 is in eng too); offboarding still wins; an MCP tool granted to the person is listed only for that person
kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: keys-users-mock }
spec: { users: [keytest@example.com], models: [mock-echo] }
---
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: keys-users-tool }
spec: { users: [keytest@example.com], servers: [{ name: everything, tools: [echo] }] }
EOF
kubectl -n "$NS" delete "accessrules.$G" keys-eng-mock >/dev/null
sign_in keycloak keytest keytest-test-pass; mkkey keytest-users llm; UK=$KEY
wait_for 120 '[[ $(code -H "Authorization: Bearer $(token keytest)") == 200 && $(code -H "Authorization: Bearer $(token user01)") == 403 ]]' ||
  fail "13 only keytest should reach mock-echo: $(cat "$W/llm")"
wait_for 60 '[[ $(code -H "x-api-key: $UK") == 200 ]]' || fail "13 keytest's key is refused: $(cat "$W/llm")"
[[ $(code -H "Authorization: Bearer $(token user10)") == 403 ]] || fail "13 user10 reached a rule naming only keytest: $(cat "$W/llm")"
# The status is written when the controller's pass ends, after both steps; the calls above are served as soon as the
# authorization is written (a removal ends the wait of the pass in progress, #430), so the status can be a few seconds behind.
wait_for 60 '[[ $(kubectl -n "$NS" get "models.$G" mock-echo -o jsonpath="{.status.allowedUsers}") == *keytest@example.com* ]]' || fail "13 Model status lacks allowedUsers"
wait_for 60 'try_tools "$(token keytest)"; [[ $TOOLS == *everything_echo* ]]' || fail "13 keytest does not see everything_echo: $TOOLS"
tools "$(token user01)"; [[ $TOOLS != *everything_* ]] || fail "13 user01 sees a tool granted to keytest: $TOOLS"
DEACTIVATED=1
wait_for 60 '[[ $(scim PATCH "/Users/$SCIM_ID" "$PATCH_OFF") == 200 ]]' || fail "13 deactivate: $(cat "$W/api")"
wait_for 10 '[[ $(code -H "Authorization: Bearer $(token keytest)") == 403 && $(code -H "x-api-key: $UK") == 403 ]]' ||
  fail "13 an offboarded person listed in users is not refused: $(cat "$W/llm")"
wait_for 60 '[[ $(scim PATCH "/Users/$SCIM_ID" "$PATCH_ON") == 200 ]]' || fail "13 reactivate: $(cat "$W/api")"
DEACTIVATED=""
wait_for 30 '[[ $(code -H "Authorization: Bearer $(token keytest)") == 200 ]]' || fail "13 reactivation did not lift the block"
kubectl -n "$NS" delete "accessrules.$G" keys-users-mock keys-users-tool >/dev/null
pass "13 users: keytest by JWT and key 200, user01 and user10 403, everything_echo listed for keytest only; offboarded keytest 403"
done_step keys
