#!/usr/bin/env bash
# Person upgrade test (0.9.0 package FX8b): install 0.8.2 with the audit trail on and Dex local accounts, make objects
# with it, upgrade to this chart, check the 30-day migration window, a held address, the window end and a rollback to 0.8.2.
# 0 · 0.8.2 installed from oci://ghcr.io/craftsman-apps/charts/ambit (evidence.enabled=true, mcp.localtest.me with Dex
#     tokens): alice and bob sign in, keys for both, a person-mode agent of alice with a key, an itself-mode agent owned by
#     bob, carol offboarded by SCIM; a call with every key reaches ClickHouse.
# 1 · upgrade to this chart: every key still works, ambit-person-migration exists once and a console restart does not change it.
# 2 · alice signs in: her keys and her agent carry her person ID; the History event person-bound has the counts.
# 3 · alice's Dex entry is replaced with a new userID: her sign-in is refused (address-reused), her key is refused at the
#     gateway (address-held); the admin decides new-person: her keys are deleted and her agent is stopped; the new alice
#     signs in and makes a key that works.
# 4 · the window end is moved with the test hook: bob never signed in, so his key is deleted and his itself-mode agent's
#     orphan clock starts, with one legacy-retired event; carol stays offboarded.
# 5 · rollback to 0.8.2 with the documented commands (scale the controller down, wait for its pods, delete ambit-access-log,
#     helm rollback): the new alice's key works (0.8.2 ignores the new fields and the key held).
# Reinstalls Ambit: run on your own cluster under /tmp/ambit-kind.lock. Not in a CI e2e part; run it for a release.
#   AMBIT_PREVIOUS_VERSION  the release to upgrade from (default 0.8.2)
#   AMBIT_EXTRA_VALUES      values file for this chart (for example the workspace image tag)
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
PREV=${AMBIT_PREVIOUS_VERSION:-0.8.2}
: > "$W/pids"
cleanup() {
  for p in $(cat "$W/pids" 2>/dev/null); do kill "$p" 2>/dev/null || true; done
}
trap 'rc=$?; cleanup; on_exit "$rc"' EXIT
PORT=(); [[ "$HOST_PORT" != 8080 ]] && PORT=(--set "gateway.port=$HOST_PORT")
rnd() { openssl rand -hex 12; }
freeport() { python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])'; }
jf() { python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print(eval(sys.argv[2]))' "$W/api" "$1"; }
pw_of() { kubectl -n "$NS" get secret "$1" -o jsonpath='{.data.password}' | base64 -d; }
ch() { kubectl -n "$NS" exec ambit-clickhouse-0 -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1"; }
key_records() { ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.key_id'] = '$1' AND LogAttributes['mcp.method.name'] = 'tools/call' AND LogAttributes['gen_ai.tool.name'] LIKE '%get_current_time'" 2>/dev/null || echo 0; }
refusal_records() { ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.key_id'] = '$1' AND LogAttributes['ambit.refusal'] = '$2'" 2>/dev/null || echo 0; }
key_writer_live() {
  local h; h=$(kubectl -n "$NS" get lease ambit-key-writer -o jsonpath='{.spec.holderIdentity}' 2>/dev/null) || h=
  [[ -n "$h" ]] && [[ $(kubectl -n "$NS" get pod "$h" -o jsonpath='{.status.phase}{.metadata.deletionTimestamp}' 2>/dev/null) == Running ]]
}
api_jar() { # JAR METHOD PATH [JSON]: console API with a saved cookie jar; status on stdout, body in $W/api
  local jar=$1 m=$2 p=$3
  local -a a=(-s -o "$W/api" -w '%{http_code}' -X "$m" -b "$W/jar.$jar" -c "$W/jar.$jar")
  [[ $# -ge 4 ]] && a+=(-H 'Content-Type: application/json' -d "$4")
  command curl "${a[@]}" "$BASE$p"
}
is_held() { # EMAIL: true when EMAIL is on the admin's held list (admin jar)
  api_jar admin GET /api/people/held >/dev/null
  python3 -c 'import json,sys; sys.exit(0 if any(h["email"]==sys.argv[2] for h in json.load(open(sys.argv[1])).get("held",[])) else 1)' "$W/api" "$1"
}
login_jar() { # NAME EMAIL PASSWORD
  sign_in local "$2" "$3" || fail "sign-in of $2 did not run"
  [[ $(me_status) == 200 ]] || fail "sign-in of $2 gave no session (HTTP $(me_status))"
  cp "$W/jar" "$W/jar.$1"
}
owner_hash() { printf %s "$1" | shasum -a 256 | cut -c1-32; }
owner_person() {
  kubectl -n "$NS" get secret "ambit-key-owner-$(owner_hash "$1")" -o go-template='{{index .data "owner.json"}}' | base64 -d |
    python3 -c 'import json,sys; print(json.load(sys.stdin).get("person",""))'
}
key_person() {
  kubectl -n "$NS" get secret "ambit-key-$1" -o go-template='{{index .data "key"}}' | base64 -d |
    python3 -c 'import json,sys; print(json.load(sys.stdin).get("metadata",{}).get("person",""))'
}
agent_json() { kubectl -n "$NS" get configmap "ambit-agent-$1" -o go-template='{{index .data "agent.json"}}'; }
agent_field() { agent_json "$1" | python3 -c 'import json,sys; print(json.load(sys.stdin).get(sys.argv[1],""))' "$2"; }
mcp_call() { # KEY: one initialize + tools/list (sets TOK, SID and TOOLS); prints nothing
  tools "$1" >/dev/null 2>&1
  call time_get_current_time '{"timezone":"UTC"}' | grep -q '^ok' || return 1
}
works() { # KEY LABEL: wait until the gateway accepts the key and calls the time tool
  wait_for 240 "try_tools $1; [[ \"\$TOOLS\" == *time_get_current_time* ]]" || fail "$2: the key is not accepted at the gateway or sees no tool: $TOOLS"
  mcp_call "$1" || fail "$2: the call with the key failed"
  tools "$1" >/dev/null
  mcp_call "$1" || fail "$2: the second call with the key failed"
}
scim() { # METHOD PATH [JSON]: as the identity provider; body in $W/api
  local -a a=(-s -o "$W/api" -w '%{http_code}' -X "$1" -H "Authorization: Bearer $SCIM_TOKEN" -H 'Content-Type: application/scim+json')
  [[ $# -ge 3 ]] && a+=(-d "$3")
  command curl "${a[@]}" "$BASE/scim/v2$2"
}
mig_fields() { kubectl -n "$NS" get configmap ambit-person-migration -o jsonpath='{.data.start}|{.data.windowEnd}|{.data.retiredAt}'; }
mig_check() { # start|windowEnd|retiredAt: window is 30 days; retiredAt is empty
  python3 -c 'import sys,datetime as d; s,e,r=sys.argv[1].split("|"); f=lambda x: d.datetime.fromisoformat(x.replace("Z","+00:00")); assert f(e)-f(s)==d.timedelta(days=30), (s,e); assert r=="", r' "$1"
}

# --- 0 · 0.8.2 with audit and Dex local accounts, and the objects it makes
# Preflight before the first mutation: this step installs and uninstalls Ambit, so it runs only against a dedicated kind cluster
# named by KUBECONFIG (never the shared kind-ambit, and never host ports 8080/8443).
[[ -n "${KUBECONFIG:-}" ]] || fail "0a preflight: KUBECONFIG is not set; set it to the kubeconfig of your own kind cluster (never kind-ambit)"
PF_CTX=$(kubectl config current-context 2>/dev/null || true)
[[ "$PF_CTX" == kind-?* ]] || fail "0a preflight: current context '$PF_CTX' is not a kind cluster (KUBECONFIG=$KUBECONFIG)"
[[ "$PF_CTX" != "kind-ambit" ]] || fail "0a preflight: refusing to run on the shared cluster kind-ambit; use your own kind cluster and KUBECONFIG"
if [[ -n "${KIND_CLUSTER:-}" && "$PF_CTX" != "kind-$KIND_CLUSTER" ]]; then
  fail "0a preflight: KIND_CLUSTER=$KIND_CLUSTER but the current context is $PF_CTX"
fi
case "$HOST_PORT" in 8080|8443) fail "0a preflight: BASE uses port $HOST_PORT (the shared local port); run on your own kind cluster's host port" ;; esac
kubectl apply --server-side --force-conflicts -f deploy/crds/ >/dev/null
command helm upgrade --install ambit-crds charts/ambit-crds -n "$NS" --create-namespace --wait >/dev/null
command helm uninstall ambit -n "$NS" --wait >/dev/null 2>&1 || true
kubectl -n "$NS" delete "accessrules.$G" person-upgrade-all --ignore-not-found >/dev/null 2>&1 || true
kubectl -n "$NS" delete "servers.$G" time --ignore-not-found >/dev/null 2>&1 || true
kubectl -n "$NS" delete agentgatewaypolicy ambit-access-log --ignore-not-found >/dev/null 2>&1 || true
kubectl -n "$NS" delete configmap ambit-offboarded ambit-person-migration --ignore-not-found >/dev/null 2>&1 || true
kubectl -n "$NS" delete secret ambit-initial-admin --ignore-not-found >/dev/null   # the old console makes its own (plain) one
git show "v$PREV:charts/ambit/values-kind.yaml" > "$W/prev-values.yaml"
command helm install ambit oci://ghcr.io/craftsman-apps/charts/ambit --version "$PREV" -n "$NS" -f "$W/prev-values.yaml" \
  --set evidence.enabled=true --set mcp.enabled=true --set mcp.host=mcp.localtest.me --set mcp.jwt.dex=true \
  --set "console.url=$BASE" ${PORT[@]+"${PORT[@]}"} \
  --set console.image.repository=ghcr.io/craftsman-apps/ambit-console --set console.image.tag="$PREV" --set console.image.pullPolicy=IfNotPresent \
  --wait --timeout 15m >/dev/null || fail "0a install of release $PREV"
prev_rev=$(command helm history ambit -n "$NS" -o json | python3 -c 'import json,sys; print(json.load(sys.stdin)[-1]["revision"])')
for d in ambit-console ambit-dex; do kubectl -n "$NS" rollout status "deploy/$d" --timeout=300s >/dev/null; done
[[ -z "$(kubectl -n "$NS" get configmap ambit-person-migration -o name 2>/dev/null || true)" ]] || fail "0a release $PREV already has ambit-person-migration"
go build -o "$W/oauthtest" ./test/oauthtest || fail "0a build test/oauthtest"
DEXP=$(freeport)
kubectl -n "$NS" port-forward svc/ambit-dex "$DEXP:5557" >/dev/null 2>&1 & echo $! >> "$W/pids"
wait_for 30 '(exec 3<>"/dev/tcp/127.0.0.1/$DEXP") 2>/dev/null' || fail "0a port-forward to Dex's gRPC API"
dexadd() { # EMAIL PASSWORD USERID [TOKEN-FILE]
  local email=$1 pw=$2 uid=$3 token=${4:-}
  DEX_ADDR="127.0.0.1:$DEXP" DEX_USER_ID="$uid" DEX_TOKEN_FILE="$token" "$W/oauthtest" dexpasswd "$email" "$pw" >/dev/null || fail "dexpasswd $email"
}
# The release $PREV keeps the plain password in the Secret: read it before the upgrade. The upgrade converts it to a hash, and
# the sign-ins below use this same password (an admin of an old install is not locked out).
wait_for 60 "kubectl -n '$NS' get secret ambit-initial-admin >/dev/null" || fail "0a the console of $PREV did not make Secret ambit-initial-admin"
PW=$(kubectl -n "$NS" get secret ambit-initial-admin -o jsonpath='{.data.password}' | base64 -d)
ALICE_PW=$(rnd); BOB_PW=$(rnd); CAROL_PW=$(rnd)
dexadd alice@example.com "$ALICE_PW" local-alice-1
dexadd bob@example.com "$BOB_PW" local-bob-1
dexadd carol@example.com "$CAROL_PW" local-carol-1
kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: $G/v1alpha1
kind: Server
metadata: { name: time }
spec:
  displayName: Time
  image: ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2bdad14086b356790d2d61d06cab221b85950805427be9d06d949
  transport: stdio
---
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: person-upgrade-all }
spec: { allSignedIn: true, servers: [{ name: time }] }
EOF
mcp_ready "$NS"
pass "0a release $PREV installed with evidence.enabled=true and Dex local accounts; the time server is Ready"

login_jar alice alice@example.com "$ALICE_PW"
mkkey alice-laptop mcp; ALICE_KEY=$KEY; ALICE_KID=$KID
c=$(api POST /api/agents '{"displayName":"Alice Bot","platform":"claude","scope":["time/get_current_time"]}'); [[ "$c" == 201 ]] || fail "0b create alice's person-mode agent: HTTP $c $(cat "$W/api")"
ALICE_AGENT=$(jf 'd["name"]')
c=$(api POST "/api/agents/$ALICE_AGENT/keys" '{"name":"agent-laptop","days":30}'); [[ "$c" == 201 ]] || fail "0b key for alice's agent: HTTP $c $(cat "$W/api")"
ALICE_AGENT_KEY=$(jf 'd["key"]'); ALICE_AGENT_KID=$(jf 'd["view"]["id"]')
[[ $(jf 'd["view"]["agent"]') == "$ALICE_AGENT" ]] || fail "0b the agent key does not name $ALICE_AGENT"
login_jar bob bob@example.com "$BOB_PW"
mkkey bob-laptop mcp; BOB_KEY=$KEY; BOB_KID=$KID
login_jar admin admin@ambit.local "$PW"
c=$(api POST /api/agents '{"displayName":"Bob Batch","mode":"itself","name":"bob-batch","group":"eng","owner":"bob@example.com","scope":["time"]}'); [[ "$c" == 201 ]] || fail "0b create bob's itself-mode agent: HTTP $c $(cat "$W/api")"
[[ $(jf 'd["owner"]+" "+d["mode"]+" "+d["state"]') == "bob@example.com itself active" ]] || fail "0b bob's itself-mode agent: $(cat "$W/api")"
login_jar carol carol@example.com "$CAROL_PW"
SCIM_TOKEN=$(kubectl -n "$NS" get secret ambit-console-keys -o jsonpath='{.data.scim-token}' | base64 -d)
c=$(scim POST /Users '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"carol@example.com","active":true,"emails":[{"value":"carol@example.com","primary":true}]}')
if [[ "$c" == 409 ]]; then
  c=$(scim GET '/Users?filter=userName%20eq%20%22carol@example.com%22'); [[ "$c" == 200 ]] || fail "0b scim lookup carol: HTTP $c"
  CAROL_ID=$(jf 'd["Resources"][0]["id"]')
else
  [[ "$c" == 201 ]] || fail "0b scim create carol: HTTP $c $(cat "$W/api")"
  CAROL_ID=$(jf 'd["id"]')
fi
[[ $(scim PATCH "/Users/$CAROL_ID" '{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"Replace","path":"active","value":"False"}]}') == 200 ]] || fail "0b scim deactivate carol: $(cat "$W/api")"
wait_for 60 "kubectl -n '$NS' get configmap ambit-offboarded -o jsonpath='{.data.emails}' | grep -q carol@example.com" || fail "0b carol is not on the offboarding list"
works "$ALICE_KEY" "0b alice's key"
works "$BOB_KEY" "0b bob's key"
works "$ALICE_AGENT_KEY" "0b alice's agent key"
for pair in "alice's key:$ALICE_KID" "bob's key:$BOB_KID" "alice's agent key:$ALICE_AGENT_KID"; do
  label=${pair%:*}; kid=${pair##*:}
  wait_for 180 "[[ \$(key_records '$kid') -ge 1 ]]" || fail "0b $label: no call with the key reached ClickHouse"
done
pass "0b on $PREV: alice and bob signed in; keys for alice, bob and alice's person-mode agent plus bob's itself-mode agent; carol offboarded by SCIM; a call with every key reached ClickHouse"

# --- 1 · upgrade to this chart: every key still works, the migration record exists once and survives a console restart
NEW=(-f charts/ambit/values-kind.yaml --set evidence.enabled=true --set mcp.enabled=true --set mcp.host=mcp.localtest.me --set mcp.jwt.dex=true)
helm upgrade ambit charts/ambit -n "$NS" "${NEW[@]}" --wait --timeout 15m >/dev/null || fail "1 upgrade to this chart"
# The Helm upgrade may move ToolHive; let its proxies settle before the keys are tried.
toolhive_settled "$NS" 300 || fail "1 ToolHive did not settle after the upgrade"
for d in ambit-console ambit-dex; do kubectl -n "$NS" rollout status "deploy/$d" --timeout=300s >/dev/null; done
wait_for 90 key_writer_live || fail "1 the console did not take the key Lease after the upgrade"
mcp_ready "$NS"
wait_for 90 "kubectl -n '$NS' get configmap ambit-person-migration" || fail "1 ambit-person-migration was not created"
[[ $(kubectl -n "$NS" get configmap -o name | grep -cx 'configmap/ambit-person-migration') == 1 ]] || fail "1 ambit-person-migration exists more than once"
MIG1=$(mig_fields)
mig_check "$MIG1" || fail "1 ambit-person-migration fields are wrong: $MIG1 (want a 30-day window, retiredAt empty)"
works "$ALICE_KEY" "1 after upgrade, alice's key"
works "$BOB_KEY" "1 after upgrade, bob's key"
works "$ALICE_AGENT_KEY" "1 after upgrade, alice's agent key"
kubectl -n "$NS" rollout restart deploy/ambit-console >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-console --timeout=300s >/dev/null
wait_for 90 key_writer_live || fail "1 the restarted console did not take the key Lease"
MIG2=$(mig_fields)
[[ "$MIG2" == "$MIG1" ]] || fail "1 a console restart changed ambit-person-migration: $MIG1 -> $MIG2"
pass "1 upgraded to this chart: every key works; ambit-person-migration exists once with a 30-day window; a console restart did not change it ($MIG1)"

# --- 2 · alice signs in: her keys and her agent carry her person ID; person-bound counts them
login_jar alice alice@example.com "$ALICE_PW"
P_ALICE=$(owner_person alice@example.com)
[[ "$P_ALICE" =~ ^p-[a-z2-7]{24}$ ]] || fail "2 alice is not bound to a person ID: '$P_ALICE'"
[[ $(key_person "$ALICE_KID") == "$P_ALICE" ]] || fail "2 alice's key does not carry her person ID (key $(key_person "$ALICE_KID"), person $P_ALICE)"
[[ $(key_person "$ALICE_AGENT_KID") == "$P_ALICE" ]] || fail "2 alice's agent key does not carry her person ID (key $(key_person "$ALICE_AGENT_KID"), person $P_ALICE)"
[[ $(agent_field "$ALICE_AGENT" ownerPerson) == "$P_ALICE" ]] || fail "2 alice's agent does not carry her person ID (agent $(agent_field "$ALICE_AGENT" ownerPerson), person $P_ALICE)"
login_jar admin admin@ambit.local "$PW"
[[ $(api_jar admin GET /api/admin/key-events) == 200 ]] || fail "2 History: HTTP $(cat "$W/api")"
python3 - "$W/api" "$P_ALICE" <<'PY' || fail "2 the person-bound History event does not hold alice's person and counts keys=2 agents=1 grants=0"
import json, sys
d = json.load(open(sys.argv[1])); p = sys.argv[2]
ev = [e for e in d.get("events", []) if e.get("action") == "person-bound" and e.get("email") == "alice@example.com"]
assert len(ev) == 1, ev
assert f"person={p}" in ev[0]["detail"] and "keys=2 agents=1 grants=0" in ev[0]["detail"], ev[0]["detail"]
PY
pass "2 alice signed in and bound to $P_ALICE: both of her keys and her agent carry it; person-bound records keys=2 agents=1 grants=0"

# --- 3 · alice's Dex entry is replaced with a new userID: refused sign-in, held address, new-person decision, new key
CPOD=$(kubectl -n "$NS" get pod -l app.kubernetes.io/name=ambit-console -o jsonpath='{.items[0].metadata.name}')
CPUID=$(kubectl -n "$NS" get pod "$CPOD" -o jsonpath='{.metadata.uid}')
kubectl -n "$NS" create token ambit-console --audience=ambit-dex-api --bound-object-kind Pod --bound-object-name "$CPOD" --bound-object-uid "$CPUID" > "$W/dex-token" || fail "3 token for Dex's gRPC API"
DEXP2=$(freeport)
kubectl -n "$NS" port-forward svc/ambit-dex "$DEXP2:5557" >/dev/null 2>&1 & echo $! >> "$W/pids"
wait_for 30 '(exec 3<>"/dev/tcp/127.0.0.1/$DEXP2") 2>/dev/null' || fail "3 port-forward to Dex's gRPC API"
DEXP=$DEXP2
dexadd alice@example.com "$ALICE_PW" local-alice-2 "$W/dex-token"
sign_in local alice@example.com "$ALICE_PW" || fail "3 refused alice sign-in did not finish"
grep -qi '^location: /login?error=address-reused' "$W/all-headers" || fail "3 alice's sign-in with the new userID was not refused with error=address-reused: $(grep -i '^location:' "$W/all-headers" | tr '\n' ' ')"
[[ $(me_status) == 401 ]] || fail "3 refused alice sign-in gave a session"
kubectl -n "$NS" logs deploy/ambit-console --since=2m | grep -q 'reason=address-reused' || fail "3 the console log does not record reason=address-reused"
login_jar admin admin@ambit.local "$PW"
wait_for 30 "is_held alice@example.com" || fail "3 alice@example.com is not on the held list"
wait_for 90 "[[ \$(mcp_status '$ALICE_KEY') == 403 ]]" || fail "3 held: alice's key is not refused at the gateway (HTTP $(mcp_status "$ALICE_KEY"))"
wait_for 90 "[[ \$(mcp_status '$ALICE_AGENT_KEY') == 403 ]]" || fail "3 held: alice's agent key is not refused at the gateway (HTTP $(mcp_status "$ALICE_AGENT_KEY"))"
wait_for 180 "[[ \$(refusal_records '$ALICE_KID' address-held) -ge 1 ]]" || fail "3 the gateway record of alice's refused key does not say address-held"
login_jar admin admin@ambit.local "$PW"
[[ $(api_jar admin POST /api/people/password "{\"password\":\"$PW\"}") == 200 ]] || fail "3 the admin password step: $(cat "$W/api")"
code=$(api_jar admin POST /api/people/alice@example.com/resolve '{"decision":"new-person","rulesChecked":true}')
[[ "$code" == 200 ]] || fail "3 new-person decision: HTTP $code $(cat "$W/api")"
[[ $(jf 'd.get("done")') == True ]] || fail "3 new-person decision is not done: $(cat "$W/api")"
NEW_PERSON=$(jf 'd.get("person","")')
[[ "$NEW_PERSON" =~ ^p-[a-z2-7]{24}$ && "$NEW_PERSON" != "$P_ALICE" ]] || fail "3 new-person decision gave person '$NEW_PERSON' (former $P_ALICE)"
! kubectl -n "$NS" get secret "ambit-key-$ALICE_KID" >/dev/null 2>&1 || fail "3 the former alice's key survived new-person"
! kubectl -n "$NS" get secret "ambit-key-$ALICE_AGENT_KID" >/dev/null 2>&1 || fail "3 the former alice's agent key survived new-person"
[[ $(agent_field "$ALICE_AGENT" state) == stopped ]] || fail "3 the former alice's agent is not stopped ($(agent_field "$ALICE_AGENT" state))"
wait_for 30 "! is_held alice@example.com" || fail "3 alice is still held after the new-person decision"
login_jar alice alice@example.com "$ALICE_PW"
[[ $(owner_person alice@example.com) == "$NEW_PERSON" ]] || fail "3 the new alice did not bind to $NEW_PERSON ($(owner_person alice@example.com))"
mkkey alice-new-laptop mcp; NEW_ALICE_KEY=$KEY; NEW_ALICE_KID=$KID
[[ $(key_person "$NEW_ALICE_KID") == "$NEW_PERSON" ]] || fail "3 the new alice's key does not carry her person ID"
works "$NEW_ALICE_KEY" "3 the new alice's key"
pass "3 the new Dex userID was refused (address-reused); alice's key was refused at the gateway (address-held); new-person deleted her keys and stopped her agent; the new alice ($NEW_PERSON) signed in and her new key works"

# --- 4 · the window end: bob never signed in, so his legacy objects are retired; carol stays offboarded
login_jar admin admin@ambit.local "$PW"
code=$(api_jar admin POST /api/test/people/window-end '{}')
[[ "$code" == 204 ]] || fail "4 window-end test hook: HTTP $code $(cat "$W/api")"
! kubectl -n "$NS" get secret "ambit-key-$BOB_KID" >/dev/null 2>&1 || fail "4 bob's key survived the window end"
[[ -n "$(agent_field bob-batch orphanedAt)" ]] || fail "4 bob's itself-mode agent did not start its orphan clock (orphanedAt empty)"
[[ $(agent_field bob-batch state) == active ]] || fail "4 bob's itself-mode agent must keep running while orphaned ($(agent_field bob-batch state))"
[[ -n "$(kubectl -n "$NS" get configmap ambit-person-migration -o jsonpath='{.data.retiredAt}')" ]] || fail "4 retiredAt was not written to ambit-person-migration"
[[ $(api_jar admin GET /api/admin/key-events) == 200 ]] || fail "4 History: $(cat "$W/api")"
python3 - "$W/api" <<'PY' || fail "4 expected exactly one legacy-retired event for bob@example.com with keys=1 agents=1 grants=0"
import json, sys
ev = [e for e in json.load(open(sys.argv[1])).get("events", []) if e.get("action") == "legacy-retired"]
assert len(ev) == 1, ev
assert ev[0]["email"] == "bob@example.com" and "keys=1 agents=1 grants=0" in ev[0]["detail"], ev[0]
PY
kubectl -n "$NS" get configmap ambit-offboarded -o jsonpath='{.data.emails}' | grep -q carol@example.com || fail "4 carol is no longer on the offboarding list after the window end"
sign_in local carol@example.com "$CAROL_PW" || true  # the callback answers 403: CODE and the body say why
[[ "$CODE" == 403 ]] && grep -q 'Sign-in refused: this account cannot sign in.' "$W/body" || fail "4 carol is no longer refused as offboarded (HTTP $CODE): $(head -c 200 "$W/body")"
[[ $(me_status) == 401 ]] || fail "4 carol got a session after the window end"
pass "4 window end: bob's key deleted, his itself-mode agent's orphan clock started (active), one legacy-retired event (keys=1 agents=1 grants=0), retiredAt written; carol stays offboarded"

# --- 5 · rollback to the previous release with the documented commands: the new alice's key works
kubectl -n "$NS" scale deployment ambit-controller --replicas=0 >/dev/null
kubectl -n "$NS" wait --for=delete pod -l app.kubernetes.io/name=ambit-controller --timeout=120s >/dev/null
kubectl -n "$NS" delete agentgatewaypolicy ambit-access-log >/dev/null
command helm rollback ambit "$prev_rev" -n "$NS" --wait --timeout 15m >/dev/null || fail "5 helm rollback to revision $prev_rev ($PREV)"
toolhive_settled "$NS" 300 || fail "5 ToolHive did not settle after the rollback"
for d in ambit-console ambit-dex; do kubectl -n "$NS" rollout status "deploy/$d" --timeout=300s >/dev/null; done
mcp_ready "$NS"
works "$NEW_ALICE_KEY" "5 after the rollback the new alice's key"
pass "5 rollback to $PREV with the documented commands: the new alice's key works"
done_step person
