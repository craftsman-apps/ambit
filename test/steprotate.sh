#!/usr/bin/env bash
# Rotation of the four keys of ambit-console-keys (docs/install.md, "Rotate Ambit's own Secrets"). The script runs the commands of
# the documented block as they stand (the fenced block titled "Rotate the four keys of ambit-console-keys"), so a change of the
# documented steps is tested. Before: an admin session, an agent, the SCIM token, and a stored app token of user01. After: sign-in
# works with the new values; the old session cookie is refused; the old agent record is ignored; the old SCIM token is refused and
# the new one is accepted; the stored app token is gone, so the app asks to be connected again, and connecting works.
# Run after step 5 (the saas realm of Keycloak and the test Connection). Run after `make install`.
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
GRANTS=$NS-grants
KC=http://keycloak.localtest.me:$HOST_PORT
field() { uv run --no-project python -c "import json;d=json.load(open('$W/api'));print($1)"; }
state_of() { api GET /api/connections >/dev/null; field '[c["state"] for c in d if c["name"]=="saas"][0]'; }
scim() { # scim METHOD PATH TOKEN: the status of a SCIM call with a bearer token; body in $W/api
  command curl -s -o "$W/api" -w '%{http_code}' -X "$1" -H "Authorization: Bearer $3" -H 'Content-Type: application/scim+json' "$BASE/scim/v2$2"
}
cleanup() {
  kubectl -n "$NS" scale deploy/ambit-console --replicas=1 >/dev/null 2>&1 || true
  kubectl -n "$NS" delete -f "$(rendered test/connections/objects.yaml)" --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$GRANTS" delete secret -l ambitproject.dev/connection --ignore-not-found >/dev/null 2>&1 || true
}
trap 'rc=$?; cleanup; on_exit $rc' EXIT

ensure_llm_setup "$NS"
[[ $(command curl -s -o /dev/null -w '%{http_code}' "$KC/realms/saas/.well-known/openid-configuration") == 200 ]] || fail "0 the saas realm of Keycloak is missing: run step 5 first"
kubectl -n "$GRANTS" create secret generic ambit-conn-saas --from-literal=clientSecret=saas-test-client-secret --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$GRANTS" delete secret -l ambitproject.dev/connection --ignore-not-found >/dev/null
kubectl -n "$NS" apply -f "$(rendered test/connections/objects.yaml)" >/dev/null
kubectl -n "$NS" rollout status deploy/whoami --timeout=120s >/dev/null

# The console takes the key Lease about 15 s after it starts; a request that needs it answers 503 until then (docs/api-keys.md).
ag() { local c; for _ in $(seq 1 30); do c=$(api "$@"); [[ "$c" == 503 ]] || break; sleep 2; done; echo "$c"; }
PW=$(kubectl -n "$NS" get secret ambit-initial-admin -o jsonpath='{.data.password}' | base64 -d)
OLD_SCIM=$(kubectl -n "$NS" get secret ambit-console-keys -o jsonpath='{.data.scim-token}' | base64 -d)
OLD_KEYS=$(kubectl -n "$NS" get secret ambit-console-keys -o jsonpath='{.data}')

# 0 · before: an admin session, an agent of the admin, SCIM with the token, and a stored app token of user01
sign_in local admin@ambit.local "$PW" || fail "0 bootstrap admin sign-in"
cp "$W/jar" "$W/old-jar"
[[ $(ag POST /api/agents '{"displayName":"Rotation test","platform":"grok","scope":[]}') == 201 ]] || fail "0 create agent: $(cat "$W/api")"
AGENT=$(field 'd["name"]')
[[ $(ag GET '/api/agents?all=true') == 200 && $(field '[a["name"] for a in d["agents"]].count("'"$AGENT"'")') == 1 ]] || fail "0 the agent is not listed: $(cat "$W/api")"
[[ $(scim GET /ServiceProviderConfig "$OLD_SCIM") == 200 ]] || fail "0 SCIM with the token: $(cat "$W/api")"
sign_in keycloak user01 user01-test-pass || fail "0 user01 sign-in"
connect_app saas user01 user01-saas-pass
[[ $(state_of) == connected ]] || fail "0 user01 state: $(cat "$W/api")"
[[ $(kubectl -n "$GRANTS" get secret -l ambitproject.dev/connection=saas --no-headers | wc -l | tr -d ' ') == 1 ]] || fail "0 grant count"
pass "0 before: admin session and agent $AGENT, SCIM with the token, user01's app token stored"

# 1 · the documented steps, as they stand in docs/install.md
awk '/^```sh title="Rotate the four keys of ambit-console-keys"$/ {on=1; next} /^```$/ {on=0} on' docs/install.md |
  sed "s/^NS=ambit-system /NS=$NS /" >"$W/rotate.sh"
grep -q 'patch secret ambit-console-keys' "$W/rotate.sh" || fail "1 the documented block was not found in docs/install.md"
grep -q "^NS=$NS " "$W/rotate.sh" || fail "1 the documented block does not set NS (the script cannot point it at $NS)"
bash -euo pipefail "$W/rotate.sh" >"$W/rotate.out" 2>&1 || { cat "$W/rotate.out"; fail "1 the documented steps failed"; }
NEW_KEYS=$(kubectl -n "$NS" get secret ambit-console-keys -o jsonpath='{.data}')
for k in session-key client-secret grant-key scim-token; do
  [[ $(uv run --no-project python -c "import json,sys;print(json.loads(sys.argv[1])['$k'])" "$OLD_KEYS") != $(uv run --no-project python -c "import json,sys;print(json.loads(sys.argv[1])['$k'])" "$NEW_KEYS") ]] ||
    fail "1 the key $k did not change"
done
[[ $(uv run --no-project python -c "import json,sys,base64;d=json.loads(sys.argv[1]);print(len(base64.b64decode(d['session-key'])),len(base64.b64decode(d['grant-key'])))" "$NEW_KEYS") == "32 32" ]] ||
  fail "1 session-key and grant-key are not 32 bytes"
pass "1 the documented steps ran; all four keys changed (session-key and grant-key: 32 bytes)"

# 2 · sign-in works with the new values (the console made its Dex client again with the new client-secret)
wait_for 180 'sign_in local admin@ambit.local "$PW"' || fail "2 admin sign-in after the rotation"
[[ $(ag GET /api/agents) == 200 ]] || fail "2 the new session: HTTP $(cat "$W/api")"
pass "2 sign-in works after the rotation"

# 3 · the old session cookie is refused
cp "$W/jar" "$W/new-jar"; cp "$W/old-jar" "$W/jar"
[[ $(me_status) == 401 ]] || fail "3 the old session cookie still works: $(cat "$W/me")"
cp "$W/new-jar" "$W/jar"
pass "3 the old session cookie is refused (401)"

# 4 · the old agent record is ignored: it is not listed, and it cannot be read
[[ $(ag GET '/api/agents?all=true') == 200 && $(field '[a["name"] for a in d["agents"]].count("'"$AGENT"'")') == 0 ]] || fail "4 the old agent is still listed: $(cat "$W/api")"
[[ $(ag GET "/api/agents/$AGENT") == 404 ]] || fail "4 the old agent can be read: $(cat "$W/api")"
pass "4 agent $AGENT (signed with the old session-key) is ignored"

# 5 · SCIM: the old token is refused, the new one is accepted
NEW_SCIM=$(kubectl -n "$NS" get secret ambit-console-keys -o jsonpath='{.data.scim-token}' | base64 -d)
[[ "$NEW_SCIM" != "$OLD_SCIM" ]] || fail "5 the SCIM token did not change"
[[ $(scim GET /ServiceProviderConfig "$OLD_SCIM") == 401 ]] || fail "5 SCIM with the old token: $(cat "$W/api")"
[[ $(scim GET /ServiceProviderConfig "$NEW_SCIM") == 200 ]] || fail "5 SCIM with the new token: $(cat "$W/api")"
pass "5 SCIM: the old token is refused (401), the new token is accepted"

# 6 · the stored app token is gone: user01's page shows the app as not connected, and connecting works again
[[ $(kubectl -n "$GRANTS" get secret -l ambitproject.dev/connection=saas --no-headers 2>/dev/null | wc -l | tr -d ' ') == 0 ]] || fail "6 a stored app token is left"
sign_in keycloak user01 user01-test-pass || fail "6 user01 sign-in"
[[ $(state_of) == not-connected ]] || fail "6 user01 state: $(cat "$W/api")"
connect_app saas user01 user01-saas-pass
[[ $(state_of) == connected ]] || fail "6 user01 state after connecting again: $(cat "$W/api")"
pass "6 user01's app shows as not connected after the rotation, and connects again with the new grant-key"

done_step rotate
