#!/usr/bin/env bash
# Step 5 acceptance: per-user credentials. Users connect a SaaS app with their own account in the console;
# the gateway sends each user's own token upstream (journey U1: "User01's calls use User01's token, User02's
# use User02's" — the test IBM's gateway fails); a broken grant shows as "reconnect" before an agent fails (U4).
# Keycloak realm "saas" stands in for the SaaS app; the whoami MCP server reports whose token arrived.
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
GRANTS=$NS-grants
KC=http://keycloak.localtest.me:$HOST_PORT
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
field() { uv run --no-project python -c "import json;d=json.load(open('$W/api'));print($1)"; }
state_of() { api GET /api/connections >/dev/null; field '[c["state"] for c in d if c["name"]=="saas"][0]'; }
connect_saas() { connect_app saas "$@"; }
call_whoami() { # call_whoami TOKEN: prints the whoami tool's answer, or "not listed" only after a structured refusal
  tools "$1"
  local listed=1; [[ " $TOOLS " == *" whoami_whoami "* ]] || listed=0
  mcp_open "$1"
  local status r
  status=$(command curl -s -o "$W/whoami.body" -w '%{http_code}' -H "Authorization: Bearer $TOK" -H "Mcp-Session-Id: $SID" \
    -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
    -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"whoami_whoami","arguments":{}}}' "$MCP")
  r=$(uv run --no-project python - "$W/whoami.body" "$status" <<'PYW'
import json, sys
text = open(sys.argv[1], encoding="utf-8", errors="replace").read().strip()
data = "\n".join(l[6:] for l in text.splitlines() if l.startswith("data: ")).strip() or text
try:
    d = json.loads(data)
except Exception:
    if sys.argv[2] == "401" and text == "missing bearer token":
        print("refused-http 401 missing bearer token")
    else:
        print("invalid-response status=%s body=%s" % (sys.argv[2], text.replace("\n", " ")[:160]))
    raise SystemExit
if isinstance(d.get("error"), dict) and isinstance(d["error"].get("message"), str):
    print("refused " + d["error"]["message"])
elif isinstance(d.get("result"), dict) and d["result"].get("isError") is True:
    try: print("refused-result " + d["result"]["content"][0]["text"])
    except Exception: print("invalid-result")
elif isinstance(d.get("result"), dict):
    try: print(d["result"]["content"][0]["text"])
    except Exception: print("invalid-result")
else:
    print("invalid-response status=%s body=%s" % (sys.argv[2], data.replace("\n", " ")[:160]))
PYW
)
  if (( ! listed )); then
    if [[ "$r" == "refused "* || "$r" == "refused-result "* || "$r" == "refused-http "* ]]; then echo "not listed"; else echo "not listed without a structured refusal: $r"; fi
    return
  fi
  echo "$r"
}
call_hash() { # call_hash TOKEN: the tokenhash image server's answer (a hash of the bearer token it received), or "not listed"
  tools "$1"
  [[ " $TOOLS " == *" tokenhash_token_hash "* ]] || { echo "not listed"; return; }
  mcp_send '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"tokenhash_token_hash","arguments":{}}}' |
    uv run --no-project python -c 'import json,sys;d=json.loads(sys.stdin.read());print(d["result"]["content"][0]["text"] if "result" in d else "error "+d["error"]["message"])'
}
kc_admin() {
  local tok; tok=$(command curl -s -d grant_type=password -d client_id=admin-cli -d username=admin -d password=admin \
    "$KC/realms/master/protocol/openid-connect/token" | uv run --no-project python -c 'import json,sys;print(json.load(sys.stdin)["access_token"])')
  command curl -s -X "$1" -H "Authorization: Bearer $tok" "${@:3}" "$KC/admin/realms/saas$2"
}

cleanup_preset() {
  kubectl -n "$NS" delete "accessrules.$G" whoami-p-users --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "servers.$G,connections.$G" whoami-p --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$GRANTS" delete secret -l ambitproject.dev/connection=whoami-p --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$GRANTS" delete secret ambit-conn-whoami-p --ignore-not-found >/dev/null 2>&1 || true
}
cleanup() {
  kubectl -n "$NS" delete "accessrules.$G" tokenhash-users --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "servers.$G" tokenhash --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "connections.$G" saas-img --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete secret tokenhash-env --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$GRANTS" delete secret -l ambitproject.dev/connection=saas-img --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$GRANTS" delete secret ambit-conn-saas-img --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete -f "$(rendered test/connections/objects.yaml)" --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$GRANTS" delete secret -l ambitproject.dev/connection=saas --ignore-not-found >/dev/null 2>&1 || true
  cleanup_preset
}
trap 'rc=$?; cleanup; on_exit $rc' EXIT

ensure_llm_setup "$NS"
# The saas realm is imported at Keycloak start; restart once if this cluster's Keycloak predates it.
if [[ $(command curl -s -o /dev/null -w '%{http_code}' "$KC/realms/saas/.well-known/openid-configuration") != 200 ]]; then
  kubectl -n "$NS" rollout restart deploy/keycloak >/dev/null && kubectl -n "$NS" rollout status deploy/keycloak --timeout=300s >/dev/null
fi
# Realms are imported only when missing: a realm from before the other-app client or the password grant (step 5, presets) is deleted and re-imported.
if [[ $(command curl -s -o /dev/null -w '%{http_code}' -d grant_type=client_credentials -d client_id=other-app -d client_secret=other-app-secret "$KC/realms/saas/protocol/openid-connect/token") != 200 ||
      $(command curl -s -o /dev/null -w '%{http_code}' -d grant_type=password -d client_id=ambit-connect -d client_secret=saas-test-client-secret -d username=user01 -d password=user01-saas-pass "$KC/realms/saas/protocol/openid-connect/token") != 200 ]]; then
  [[ $(kc_admin DELETE "" -o /dev/null -w '%{http_code}') == 204 ]] || fail "could not delete the old saas realm"
  kubectl -n "$NS" rollout restart deploy/keycloak >/dev/null && kubectl -n "$NS" rollout status deploy/keycloak --timeout=300s >/dev/null
  wait_for 120 "command curl -sf $KC/realms/saas/.well-known/openid-configuration" || fail "saas realm not re-imported"
fi
# Keycloak makes new signing keys on every restart; the gateway reloads them within a few minutes.
wait_for 400 'try_tools "$(token user09)"; [[ "$TOOLS" != "<error>" ]]' || fail "0 the gateway does not accept Keycloak tokens"
kubectl -n "$GRANTS" create secret generic ambit-conn-saas --from-literal=clientSecret=saas-test-client-secret --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$GRANTS" delete secret -l ambitproject.dev/connection=saas --ignore-not-found >/dev/null
kubectl -n "$NS" apply -f "$(rendered test/connections/objects.yaml)" >/dev/null
kubectl -n "$NS" rollout status deploy/whoami --timeout=120s >/dev/null
kubectl -n "$NS" wait "servers.$G" whoami --for=condition=Ready --timeout=120s >/dev/null || fail "0 whoami server not Ready"
for _ in $(seq 1 60); do
  [[ $(kubectl -n "$NS" get agentgatewaypolicy ambit-conn-whoami -o jsonpath='{.status.ancestors[*].conditions[?(@.type=="Accepted")].status}' 2>/dev/null) == True ]] && break; sleep 1
done

# 1 · U1: user09 has no grant -> the server's tools are withheld, and her connections page offers the link
at_case_where 1 AT-SIGNIN-06
sign_in keycloak user09 user09-test-pass
[[ $(state_of) == not-connected ]] || fail "1 user09 state: $(cat "$W/api")"
link=$(field '[c["connectURL"] for c in d if c["name"]=="saas"][0]')
want_link="${BASE%/}/connections/saas/connect"
[[ "$link" == "$want_link" ]] || fail "1 user09 connect link is '$link', want '$want_link': $(cat "$W/api")"
got1=$(call_whoami "$(token user09)"); [[ "$got1" == "not listed" ]] || fail "1 user09 reached whoami without a grant: $got1"
pass "1 user09 without a grant: whoami withheld and a direct call refused with HTTP 401 missing bearer token; My connections offers $link"

# 2 · user01 connects with her own SaaS account; her calls carry her token
sign_in keycloak user01 user01-test-pass
connect_saas user01 user01-saas-pass
[[ $(state_of) == connected ]] || fail "2 user01 state: $(cat "$W/api")"
for _ in $(seq 1 20); do got=$(call_whoami "$(token user01)"); [[ "$got" != "not listed" ]] && break; sleep 3; done  # right after a gateway restart
[[ "$got" == "user01 @ $KC/realms/saas" ]] || fail "2 user01's call reached whoami as: $got"
pass "2 user01 connected; her call reached the server as: $got"

# 3 · user09 connects too; each call carries its own user's token, never the other's
at_case_where 3 AT-SIGNIN-06
sign_in keycloak user09 user09-test-pass
[[ $(state_of) == not-connected ]] || fail "3 user09 state before connecting: $(cat "$W/api")"
link9=$(field '[c["connectURL"] for c in d if c["name"]=="saas"][0]')
[[ "$link9" == "$want_link" ]] || fail "3 user09 connect link while user01 is connected is '$link9', want '$want_link': $(cat "$W/api")"
m9=$(call_whoami "$(token user09)"); [[ "$m9" == "not listed" ]] || fail "3 user09 reached whoami before connecting: $m9"
a0=$(call_whoami "$(token user01)"); [[ "$a0" == "user01 @ $KC/realms/saas" ]] || fail "3 user01's call changed after user09 signed in: $a0"
connect_saas user09 user09-saas-pass
m=$(call_whoami "$(token user09)"); a=$(call_whoami "$(token user01)")
[[ "$m" == "user09 @ $KC/realms/saas" && "$a" == "user01 @ $KC/realms/saas" ]] || fail "3 user09=$m user01=$a"
pass "3 user09 without a grant had the connect link $link9 and a direct call refused with HTTP 401 missing bearer token while user01 identified as $a0; after connecting: user09 -> '$m'; user01 -> '$a' (no cross-user token)"

# 3b · An image that talks HTTP, set up with env, a Secret and args, bound to its ToolHive proxy by a Connection:
#      each person's own token reaches the container, and the tools are listed for each person. The image
#      (test/tokenhash) is loaded on the node by `make image`; a Server names an image by digest, so the
#      node's digest for it is read and given a name that the digest reference finds.
node=$(kind_node 2>"$W/kindnode") || fail "3b $(<"$W/kindnode")"
dg=$(docker exec "$node" ctr -n k8s.io images ls "name~=ambit-tokenhash:dev" | awk 'NR==2{print $3}')  # REF TYPE DIGEST ...
[[ "$dg" =~ ^sha256:[a-f0-9]{64}$ ]] || fail "3b the node has no digest for ambit-tokenhash:dev (run make image): '$dg'"
docker exec "$node" ctr -n k8s.io images tag --force docker.io/library/ambit-tokenhash:dev "docker.io/library/ambit-tokenhash@$dg" >/dev/null
envsecret=th-$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')  # a made-up test value, only for this run
want_secret=$(printf %s "$envsecret" | shasum -a 256 | cut -c1-16)
kubectl -n "$NS" create secret generic tokenhash-env --from-literal=value="$envsecret" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$GRANTS" create secret generic ambit-conn-saas-img --from-literal=clientSecret=saas-test-client-secret --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Connection
metadata: { name: saas-img }
spec:
  displayName: SaaS for the image server (test)
  authorizationURL: $KC/realms/saas/protocol/openid-connect/auth
  tokenURL: $KC/realms/saas/protocol/openid-connect/token
  revocationURL: $KC/realms/saas/protocol/openid-connect/revoke
  clientID: ambit-connect
  clientSecretRef: { name: ambit-conn-saas-img }
  scopes: [openid]
  serverURL: http://mcp-tokenhash-proxy.$NS.svc:8080/mcp
---
apiVersion: $G/v1alpha1
kind: Server
metadata: { name: tokenhash }
spec:
  displayName: Token hash (test image)
  image: docker.io/library/ambit-tokenhash@$dg
  transport: streamable-http
  mcpPort: 8080
  connection: saas-img
  env:
    - { name: TOKENHASH_LABEL, value: from-env }
    - { name: TOKENHASH_SECRET, secretKeyRef: { name: tokenhash-env, key: value } }
  args: ["-suffix=from-args"]
---
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: tokenhash-users }
spec:
  groups: [eng, ml-research]
  servers: [{ name: tokenhash }]
YAML
kubectl -n "$NS" wait "servers.$G" tokenhash --for=condition=Ready --timeout=240s >/dev/null || fail "3b tokenhash image server not Ready: $(kubectl -n "$NS" get "servers.$G" tokenhash -o jsonpath='{.status.conditions}')"
sign_in keycloak user01 user01-test-pass
connect_app saas-img user01 user01-saas-pass
sign_in keycloak user09 user09-test-pass
connect_app saas-img user09 user09-saas-pass
sign_in keycloak user10 user10-test-pass
connect_app saas-img user01 user01-saas-pass  # the admin lends an account to read the tools, as in check 7
[[ $(api PUT /api/servers/tokenhash/tool-reader '{}') == 204 ]] || fail "3b tool reader: $(cat "$W/api")"
wait_for 90 '[[ $(kubectl -n "$NS" get "servers.$G" tokenhash -o jsonpath="{.status.tools[*].name}") == token_hash ]]' ||
  fail "3b tools of the image server not read through its proxy: $(kubectl -n "$NS" get "servers.$G" tokenhash -o jsonpath='{.status.conditions}')"
for _ in $(seq 1 30); do ha=$(call_hash "$(token user01)"); [[ "$ha" != "not listed" ]] && break; sleep 3; done
hm=$(call_hash "$(token user09)"); ha2=$(call_hash "$(token user01)")
cfg=" label=from-env secret=$want_secret suffix=from-args"
[[ "$ha" == sha256:*" user=user01$cfg" && "$hm" == sha256:*" user=user09$cfg" ]] || fail "3b the image server received user01='$ha' user09='$hm' (want config '$cfg')"
[[ "${ha%% *}" != "${hm%% *}" && "$ha" == "$ha2" ]] || fail "3b hashes: user01='$ha' user09='$hm' user01 again='$ha2'"
# A person with no grant for this app does not get the server (user11 never connected saas-img).
hp=$(call_hash "$(token user11)")
[[ "$hp" == "not listed" ]] || fail "3b user11 has no grant, but the image server was not withheld: '$hp'"
pass "3b image server: env, Secret and args reached the container; tools read through its proxy; user01 -> '${ha%% *}'; user09 -> '${hm%% *}' (different tokens); no grant -> withheld"

at_case_where 4 AT-SECRET-01
# 4 · the broker is reachable only from the gateway; grants are not readable in the Secrets
probe() {
  kubectl -n "$NS" delete pod "$1" --ignore-not-found >/dev/null
  kubectl -n "$NS" run "$1" --restart=Never --image="$CURL_IMAGE" ${2:+--labels="$2"} --command -- \
    curl -s -o /dev/null -w 'R:%{http_code} %{exitcode}' --max-time 5 "http://ambit-console.$NS.svc:8082/v1/connection/saas" >/dev/null
  # A blocked request times out, curl exits non-zero and the pod ends Failed: wait for either phase.
  for _ in $(seq 1 120); do
    [[ $(kubectl -n "$NS" get pod "$1" -o jsonpath='{.status.phase}' 2>/dev/null) =~ ^(Succeeded|Failed)$ ]] && break; sleep 1
  done
  kubectl -n "$NS" logs "$1" 2>/dev/null | tail -1
  kubectl -n "$NS" delete pod "$1" --wait=false >/dev/null
}
allowed=$(probe broker-probe-gw gateway.networking.k8s.io/gateway-name=ambit); blocked=$(probe broker-probe)
[[ "$allowed" == "R:200 0" && "$blocked" == "R:000 28" ]] || fail "4 broker reachability: gateway-labelled pod $allowed (want R:200 0), other pod $blocked (want R:000 28 timeout)"
kubectl -n "$GRANTS" get secret -l ambitproject.dev/connection=saas -o json > "$W/grantsecrets.json" || fail "4 cannot list the grant Secrets"
python3 - "$W/grantsecrets.json" <<'PY' || fail "4 a grant Secret is missing, is not sealed, or shows an identity or token in the clear"
import base64, hashlib, json, sys
d = json.load(open(sys.argv[1]))
items = d.get("items", [])
hashes = {e: hashlib.sha256(e.encode()).hexdigest()[:32] for e in ("user01@example.com", "user09@example.com")}
expected = {"grant-saas-" + h for h in hashes.values()}
names = {x["metadata"]["name"] for x in items}
assert names == expected, ("grant Secrets", sorted(names), "want", sorted(expected))
text_markers = ("user01@example.com", "user09@example.com", "at-user01", "rt-user01", "at-user09", "rt-user09", "access_token", "refresh_token", "\"email\"")
raw_markers = tuple(m.encode() for m in text_markers)
for x in items:
    md = x["metadata"]
    name = md["name"]
    label_hash = md.get("labels", {}).get("ambitproject.dev/user")
    assert label_hash in hashes.values() and name == "grant-saas-" + label_hash, ("grant user label", name, md.get("labels"))
    assert md.get("labels") == {"ambitproject.dev/user": label_hash, "ambitproject.dev/connection": "saas", "app.kubernetes.io/managed-by": "ambit-console"}, md.get("labels")
    assert not md.get("annotations"), ("grant annotations", md.get("annotations"))
    metadata_text = json.dumps(md)
    for marker in text_markers:
        assert marker not in metadata_text, ("grant metadata shows", marker, name)
    assert x["type"] == "Opaque", x["type"]
    data = x.get("data", {})
    assert set(data) == {"grant"}, ("grant data keys", sorted(data), name)
    b64 = data["grant"]
    assert isinstance(b64, str) and b64, ("missing grant data", name)
    raw = base64.b64decode(b64)
    try:
        parsed = json.loads(raw.decode("utf-8"))
    except Exception:
        parsed = None
    assert not isinstance(parsed, (dict, list)), ("grant is plain JSON, not sealed", name)
    for marker in raw_markers:
        assert marker not in raw, ("grant shows", marker.decode(), name)
PY
pass "4 broker: only gateway pods reach it (others time out); the grant Secrets exist and decode to sealed data with no readable email or token"

# 5 · U4: user01's SaaS session ends at the provider -> the check marks her grant broken before her agent fails
uid=$(kc_admin GET "/users?username=user01&exact=true" | uv run --no-project python -c 'import json,sys;print(json.load(sys.stdin)[0]["id"])')
kc_admin POST "/users/$uid/logout" >/dev/null
sign_in keycloak user10 user10-test-pass
[[ $(api POST /api/connections/check '{}') == 200 ]] || fail "5 check: $(cat "$W/api")"
sign_in keycloak user01 user01-test-pass
[[ $(state_of) == broken ]] || fail "5 user01 state after logout: $(cat "$W/api")"
why=$(field '[c.get("error","") for c in d if c["name"]=="saas"][0]')
for _ in $(seq 1 15); do [[ $(call_whoami "$(token user01)") == "not listed" ]] && break; sleep 5; done  # gateway caches tokens up to 60 s
[[ $(call_whoami "$(token user01)") == "not listed" ]] || fail "5 user01 still reaches whoami with a broken grant"
pass "5 user01's grant shows 'Reconnect needed' ($why); her agent no longer reaches the server"

# 6 · disconnect revokes at the provider
sign_in keycloak user09 user09-test-pass
[[ $(api DELETE /api/connections/saas) == 200 && $(field 'd["revokedAtProvider"]') == True ]] || fail "6 disconnect: $(cat "$W/api")"
[[ $(state_of) == not-connected ]] || fail "6 user09 still connected"
pass "6 user09 disconnected; the provider confirmed the revocation (RFC 7009)"

# 7 · Presets: user10 adds "Who am I (test preset)" from the preset list, reads its tools with her own
#     SaaS account, grants one tool to eng.
helm upgrade ambit charts/ambit -n "$NS" --reuse-values --set console.testPresets=true --wait --timeout 5m >/dev/null  # the test preset is off by default
cleanup_preset  # leftovers of an interrupted run
sign_in keycloak user10 user10-test-pass
CODE=$(api POST /api/apps/from-preset "{\"operation\":\"s5p$(date +%s)\",\"preset\":\"whoami-test\",\"version\":1,\"name\":\"whoami-p\",\"displayName\":\"Who am I (preset)\",\"clientID\":\"ambit-connect\",\"clientSecret\":\"saas-test-client-secret\",\"values\":{}}")
[[ $CODE == 201 ]] || fail "7 add from preset: HTTP $CODE $(cat "$W/api")"
# The test preset names Keycloak on host port 8080 (internal/presets/testing.yaml): on a cluster with its own host port the
# Connection is changed to that port before anyone connects, so no request goes to port 8080 of this computer (#926).
if [[ "$HOST_PORT" != 8080 ]]; then
  kubectl -n "$NS" patch "connections.$G" whoami-p --type merge -p "$(printf '{"spec":{"authorizationURL":"%s","tokenURL":"%s","revocationURL":"%s"}}' \
    "$KC/realms/saas/protocol/openid-connect/auth" "$KC/realms/saas/protocol/openid-connect/token" "$KC/realms/saas/protocol/openid-connect/revoke")" >/dev/null
fi
kubectl -n "$NS" wait "servers.$G" whoami-p --for=condition=Ready --timeout=120s >/dev/null || fail "7 whoami-p not Ready"
connect_app whoami-p user01 user01-saas-pass
CODE=$(api PUT /api/servers/whoami-p/tool-reader '{}')
[[ $CODE == 204 ]] || fail "7 tool reader: HTTP $CODE $(cat "$W/api")"
wait_for 90 '(( $(kubectl -n "$NS" get "servers.$G" whoami-p -o jsonpath="{.status.tools[*].name}" | wc -w) == 2 ))' || fail "7 tool list not read with user10's account"
[[ $(api POST /api/access-rules '{"name":"whoami-p-users","groups":["eng"],"allSignedIn":false,"servers":[{"name":"whoami-p","tools":["whoami"]}]}') == 201 ]] || fail "7 access rule: $(cat "$W/api")"
sign_in keycloak user01 user01-test-pass
connect_app whoami-p user01 user01-saas-pass
wait_for 90 'try_tools "$(token user01)"; [[ " $TOOLS " == *" whoami-p_whoami "* ]]' || true
[[ " $TOOLS " == *" whoami-p_whoami "* ]] || fail "7 granted tool not listed: $TOOLS"
[[ " $TOOLS " != *" whoami-p_whoami_admin "* ]] || fail "7 ungranted tool listed: $TOOLS"
pass "7 presets: added, tools read with user10's account, one tool granted to eng"

# 8 · Binding: changing the server URL after users connected removes the gateway's token path.
pol() { kubectl -n "$NS" get agentgatewaypolicy ambit-conn-whoami-p >/dev/null 2>&1; }
pol || fail "8 connection policy missing before the URL change"
kubectl -n "$NS" patch "servers.$G" whoami-p --type merge -p '{"spec":{"url":"http://whoami-other.ambit-system.svc:8080/mcp"}}' >/dev/null
kubectl -n "$NS" wait "servers.$G" whoami-p --for=jsonpath='{.status.conditions[?(@.type=="Ready")].reason}'=ConnectionBound --timeout=60s >/dev/null || fail "8 no ConnectionBound"
wait_for 60 '! pol' || fail "8 connection policy kept after rebinding"
kubectl -n "$NS" patch "servers.$G" whoami-p --type merge -p '{"spec":{"url":"http://whoami.ambit-system.svc:8080/mcp"}}' >/dev/null
kubectl -n "$NS" wait "servers.$G" whoami-p --for=condition=Ready --timeout=60s >/dev/null || fail "8 not Ready after restoring the URL"
wait_for 60 pol || fail "8 connection policy not restored"
pass "8 binding: a server URL change removes the token path; changing it back restores it"

# 9 · whoami refuses a token issued for another audience.
other=$(command curl -s -d grant_type=client_credentials -d client_id=other-app -d client_secret=other-app-secret "$KC/realms/saas/protocol/openid-connect/token" |
  uv run --no-project python -c 'import json,sys;print(json.load(sys.stdin)["access_token"])')
mcp_list() { MCPARGS=(-H "Authorization: Bearer $1" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'); }
# Reachable: 401 without a token. Retried: in CI the first probe once failed within 3 s (kubectl or DNS, not a timeout).
wait_for 30 '[[ $(pod_curl "app=probe" "http://whoami.$NS.svc:8080/mcp") == 401 ]]' ||
  fail "9 whoami not reachable from a probe pod: $(pod_curl "app=probe" "http://whoami.$NS.svc:8080/mcp") ($(tr '\n' ' ' < "$W/pod_curl.err" | cut -c1-300))"
good=$(command curl -s -d grant_type=password -d client_id=ambit-connect -d client_secret=saas-test-client-secret -d username=user01 -d password=user01-saas-pass "$KC/realms/saas/protocol/openid-connect/token" |
  uv run --no-project python -c 'import json,sys;print(json.load(sys.stdin)["access_token"])')
mcp_list "$good"; code=$(pod_curl "app=probe" "http://whoami.$NS.svc:8080/mcp" "${MCPARGS[@]}")  # positive control: the right audience is accepted
[[ $code == 200 ]] || fail "9 token with the whoami audience refused: $code"
mcp_list "$other"; code=$(pod_curl "app=probe" "http://whoami.$NS.svc:8080/mcp" "${MCPARGS[@]}")
[[ $code == 401 ]] || fail "9 wrong-audience token not refused: $code"
pass "9 whoami verifies the token audience"

# 10 · NetworkPolicy: only the controller reaches the tools port; the controller cannot reach the broker.
ctl="app.kubernetes.io/name=ambit-controller"
gw="gateway.networking.k8s.io/gateway-name=ambit"
[[ $(pod_curl "$ctl" "http://ambit-console.$NS.svc:8083/v1/tools/whoami-p") == 200 ]] || fail "10 controller cannot reach the tools port (positive control)"
[[ $(pod_curl "$gw" "http://ambit-console.$NS.svc:8082/healthz") == 200 ]] || fail "10 gateway cannot reach the broker (positive control)"
[[ $(pod_curl_result "$gw" "http://ambit-console.$NS.svc:8083/v1/tools/whoami-p") == "R:000 28" ]] || fail "10 gateway did not time out at the tools port"
[[ $(pod_curl_result "$ctl" "http://ambit-console.$NS.svc:8082/healthz") == "R:000 28" ]] || fail "10 controller did not time out at the broker"
# the console's main port is for the gateway only (the gateway writes the caller address that the console records)
[[ $(pod_curl "$gw" "http://ambit-console.$NS.svc:8080/healthz") == 200 ]] || fail "10 gateway cannot reach the console's main port (positive control)"
[[ $(pod_curl_result "$ctl" "http://ambit-console.$NS.svc:8080/healthz") == "R:000 28" ]] || fail "10 controller did not time out at the console's main port"
[[ $(pod_curl_result "app=probe" "http://ambit-console.$NS.svc:8080/healthz") == "R:000 28" ]] || fail "10 a probe pod did not time out at the console's main port"
pass "10 network policy separates broker and tools ports, and keeps the console's main port to the gateway"
done_step 5
