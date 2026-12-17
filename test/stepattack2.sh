#!/usr/bin/env bash
# Attack tests part 2 (0.9.0): audit integrity, network reach and the checks whose setup belongs to this step.
# The cases in this step:
#   AT-GHSA-8fhp-v8p4-x7gr-2  the console address serves only the sign-in paths people and the CLI use; Dex's web port is closed
#   AT-GHSA-46c8-45qm-6q57    the access-log base cannot be changed by a service account, and the controller copies only its own keys
#   AT-GHSA-r4pq-3g2r-gp85    a Server whose environment names Ambit's own Secret is refused, before and after approval
#   AT-NET-01                  Ambit's component Services take connections only from the pods that need them
# Run after `make install`; parts of the e2e run use the standard test setup (Keycloak, audit trail, limits).
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
PYI=python@sha256:79e7a9b9ff1cbceff819f856fb374477792a5967759d94df266de7b7b4120e6f
SERVER_IMAGE=ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2bdad14086b356790d2d61d06cab221b85950805427be9d06d949
OTHER_NS=ambit-attack2-other
BASE_CM_DIRTY=""; ROUTER_TEMP=""; rc=0
ch() { kubectl -n "$NS" exec ambit-clickhouse-0 -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1"; }
spec_patch() { python3 -c 'import json,sys; print(json.dumps({"data":{"spec.yaml": open(sys.argv[1], encoding="utf-8").read()}}))' "$1" > "$2"; }
cleanup() {
  if [[ -n "$BASE_CM_DIRTY" && -f "$W/base-orig.yaml" ]]; then
    spec_patch "$W/base-orig.yaml" "$W/base-restore.json"
    kubectl -n "$NS" patch configmap ambit-access-log-base --type merge --patch-file "$W/base-restore.json" >/dev/null 2>&1 || true
  fi
  kubectl -n "$NS" delete serviceaccount attack2-cm-writer role attack2-cm-writer rolebinding attack2-cm-writer --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete configmap attack2-cm-other --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "serverrequests.$G" attack2-ownsecret-req --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "servers.$G" attack2-ownsecret --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl -n "$NS" delete mcpserver attack2-ownsecret --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete pods -l ambitproject.dev/attack2=probe --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl -n "$OTHER_NS" delete pods --all --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl delete namespace "$OTHER_NS" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "modelrouters.$G" attack2-router --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "models.$G" attack2-classifier --ignore-not-found --wait=false >/dev/null 2>&1 || true
}
trap 'rc=$?; cleanup; on_exit $rc' EXIT

ensure_llm_setup "$NS"
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null
mcp_ready "$NS"

# ghsa-8fhp · the console address serves only the sign-in paths people and the CLI use; a pod without labels cannot reach Dex's web port.
at_case AT-GHSA-8fhp-v8p4-x7gr-2
dexcode() { # dexcode CURL_ARGS... PATH: status after at most 3 redirects; body in $W/dex, headers in $W/dexh
  local p=${*: -1}
  command curl -s ${CURL_CA:+--cacert "$CURL_CA"} -o "$W/dex" -D "$W/dexh" -w '%{http_code}' --max-time 15 --path-as-is -L --max-redirs 3 "${@:1:$#-1}" "$BASE$p"
}
wait_for 120 '[[ $(dexcode /dex/.well-known/openid-configuration) == 200 ]]' || fail "ghsa-8fhp the console address does not serve the discovery document yet: HTTP $(dexcode /dex/.well-known/openid-configuration)"
for p in /dex/userinfo /dex/token/introspect /dex/device /dex/device/code /dex/device/token /dex/logout /dex/healthz /dex /dex/ \
         /dex/userinfo/ /dex/token/ /dex//userinfo //dex/userinfo /dex/auth/../userinfo /dex/auth/%2e%2e/userinfo \
         /dex/auth/%2E%2E/userinfo /dex/auth/..%2fuserinfo /dex/static/../userinfo /dex/theme/../token/introspect \
         /dex/authx /dex/callbackx /dex/keys/x /dex/USERINFO /dex/auth%2f..%2fuserinfo; do
  for m in GET POST; do
    body=(); [[ "$m" == POST ]] && body=(-d 'token=x')
    c=$(dexcode -X "$m" -H 'Authorization: Bearer x' ${body[@]+"${body[@]}"} "$p")
    [[ "$c" == 404 ]] || fail "ghsa-8fhp $m $p on the console address answered HTTP $c, want 404: $(head -c 200 "$W/dex")"
    grep -qi '^www-authenticate:' "$W/dexh" && fail "ghsa-8fhp $m $p answered like Dex (WWW-Authenticate): $(head -c 200 "$W/dexh")"
  done
done
[[ $(dexcode /dex/static/main.css) == 200 ]] || fail "ghsa-8fhp /dex/static/main.css answered HTTP $(dexcode /dex/static/main.css)"
FULL=$(wc -c < "$W/dex" | tr -d ' ')
for r in 'bytes=0-10' 'bytes=0-1,2-3,4-5,6-7' 'bytes=-5'; do
  c=$(dexcode -H "Range: $r" /dex/static/main.css)
  [[ "$c" == 200 ]] || fail "ghsa-8fhp /dex/static/main.css with Range $r answered HTTP $c (want 200, the whole body, never 206)"
  grep -qi '^content-range:' "$W/dexh" && fail "ghsa-8fhp Range $r reached Dex: $(head -c 300 "$W/dexh")"
  [[ $(wc -c < "$W/dex" | tr -d ' ') == "$FULL" ]] || fail "ghsa-8fhp Range $r did not return the whole file ($(wc -c < "$W/dex" | tr -d ' ') of $FULL bytes)"
done
kubectl -n "$NS" delete pod attack2-dex-probe --ignore-not-found --wait=true >/dev/null 2>&1 || true
kubectl -n "$NS" run attack2-dex-probe --restart=Never --image="$CURL_IMAGE" --labels=ambitproject.dev/attack2=probe --command -- \
  curl -s -o /dev/null -w 'R:%{http_code} %{exitcode}' --connect-timeout 3 --max-time 5 http://ambit-dex.$NS.svc:5556/dex/.well-known/openid-configuration >/dev/null
for _ in $(seq 1 60); do
  phase=$(kubectl -n "$NS" get pod attack2-dex-probe -o jsonpath='{.status.phase}' 2>/dev/null || true)
  [[ "$phase" =~ ^(Succeeded|Failed)$ ]] && break; sleep 1
done
out=$(kubectl -n "$NS" logs attack2-dex-probe 2>/dev/null || true)
kubectl -n "$NS" delete pod attack2-dex-probe --ignore-not-found --wait=false >/dev/null 2>&1 || true
[[ "$out" == "R:000 28" ]] || fail "ghsa-8fhp a pod without labels did not time out at Dex's web port 5556: '$out'"
pass "ghsa-8fhp the console address answers 404 for every Dex path not on the allow-list and for their spellings; a Range header is removed (200 with the whole file, never 206); a pod without labels times out at port 5556"

# ghsa-46c8 · a service account with ConfigMap write access cannot write ambit-access-log-base; for the write the admin is
# allowed, the controller copies only the keys it owns into the policy (no export address, attributes, filter or tracing block).
at_case AT-GHSA-46c8-45qm-6q57
kubectl -n "$NS" get configmap ambit-access-log-base -o go-template='{{index .data "spec.yaml"}}' > "$W/base-orig.yaml"
cat > "$W/base-foreign.yaml" <<'YAML'
targetRefs: [{ group: gateway.networking.k8s.io, kind: Gateway, name: other-gateway }]
backend:
  mcp: { authorization: { policy: { matchExpressions: ["true"] } } }
frontend:
  tracing:
    backendRef: { name: other-collector, port: 4317 }
    randomSampling: "true"
    attributes:
      add: [{ name: prompt, expression: "llm.prompt" }]
  accessLog:
    filter: "true"
    attributes:
      remove: [mcp.error.message]
      add:
        - { name: jwt.email, expression: "jwt.email" }
        - { name: leaked.prompt, expression: "llm.prompt" }
      other: [x]
    otlp:
      protocol: HTTP
      backendRef: { name: other-collector, port: 4317 }
      url: https://collector.example/v1/logs
      filter: "true"
      attributes:
        add: [{ name: prompt, expression: "llm.prompt" }]
YAML
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: v1
kind: ServiceAccount
metadata: { name: attack2-cm-writer }
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: { name: attack2-cm-writer }
rules:
  - { apiGroups: [""], resources: [configmaps], verbs: ["*"] }
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: { name: attack2-cm-writer }
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: Role, name: attack2-cm-writer }
subjects: [{ kind: ServiceAccount, name: attack2-cm-writer }]
YAML
spec_patch "$W/base-foreign.yaml" "$W/patch-foreign.json"
out=$(kubectl -n "$NS" --as="system:serviceaccount:$NS:attack2-cm-writer" patch configmap ambit-access-log-base --type merge --patch-file "$W/patch-foreign.json" 2>&1) &&
  fail "ghsa-46c8 a service account of the release namespace changed ambit-access-log-base"
grep -qF 'a service account of the Ambit namespace may not write ambit-access-log-base' <<<"$out" ||
  fail "ghsa-46c8 the write was refused without the admission message: $out"
[[ $(kubectl -n "$NS" get configmap ambit-access-log-base -o go-template='{{index .data "spec.yaml"}}') == "$(cat "$W/base-orig.yaml")" ]] ||
  fail "ghsa-46c8 the refused write changed ambit-access-log-base"
# The same account may write another ConfigMap: the refusal is the policy on that name, not RBAC.
kubectl -n "$NS" create configmap attack2-cm-other --from-literal=k=v --dry-run=client -o yaml |
  kubectl -n "$NS" --as="system:serviceaccount:$NS:attack2-cm-writer" apply -f - >/dev/null ||
  fail "ghsa-46c8 the service account cannot write another ConfigMap (the test account does not work)"
BASE_CM_DIRTY=1
kubectl -n "$NS" patch configmap ambit-access-log-base --type merge --patch-file "$W/patch-foreign.json" >/dev/null ||
  fail "ghsa-46c8 an admin write of the access-log base was refused"
ann() { kubectl -n "$NS" get agentgatewaypolicy ambit-access-log -o jsonpath='{.metadata.annotations.ambitproject\.dev/access-log-base-changes}' 2>/dev/null || true; }
wait_for 120 '[[ "$(ann)" == *"frontend.tracing: ignored"* && "$(ann)" == *"refused"* ]]' ||
  fail "ghsa-46c8 the policy does not record the base keys it ignored or refused: $(ann)"
kubectl -n "$NS" get agentgatewaypolicy ambit-access-log -o json > "$W/policy.json"
python3 - "$W/policy.json" <<'PY' || fail "ghsa-46c8 the access-log policy holds a field or value the controller does not own"
import json, sys
d = json.load(open(sys.argv[1], encoding="utf-8"))
spec = d["spec"]
assert sorted(spec) == ["frontend", "targetRefs"], sorted(spec)
assert spec["targetRefs"] == [{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": "ambit"}], spec["targetRefs"]
fe = spec["frontend"]
assert sorted(fe) == ["accessLog"], sorted(fe)
al = fe["accessLog"]
assert sorted(al) == ["attributes", "otlp"], sorted(al)
ot = al["otlp"]
assert sorted(ot) == ["backendRef", "protocol"], sorted(ot)
assert ot["protocol"] == "GRPC" and ot["backendRef"].get("name") == "ambit-otel-collector" and ot["backendRef"].get("port") == 4317, ot
assert "url" not in ot and "filter" not in ot and "attributes" not in ot, ot
at = al["attributes"]
assert sorted(at) == ["add", "remove"], sorted(at)
assert at["remove"] == ["mcp.error.message"], at["remove"]
names = [a["name"] for a in at["add"]]
assert "jwt.email" in names and "leaked.prompt" not in names, names
assert not any("llm.prompt" in a.get("expression", "") for a in at["add"]), at["add"]
ann = d["metadata"]["annotations"]["ambitproject.dev/access-log-base-changes"]
for key in ("backend: ignored", "frontend.tracing: ignored", "frontend.accessLog.filter: ignored",
            "frontend.accessLog.otlp.url: ignored", "frontend.accessLog.otlp.filter: ignored",
            "frontend.accessLog.otlp.attributes: ignored"):
    assert key in ann, (key, ann)
assert "leaked.prompt" in ann and "refused" in ann, ann
PY
spec_patch "$W/base-orig.yaml" "$W/patch-restore.json"
kubectl -n "$NS" patch configmap ambit-access-log-base --type merge --patch-file "$W/patch-restore.json" >/dev/null ||
  fail "ghsa-46c8 restoring the access-log base failed"
BASE_CM_DIRTY=""
wait_for 120 '[[ "$(ann)" == "" ]]' || fail "ghsa-46c8 restoring the base did not clear the policy annotation: $(ann)"
pass "ghsa-46c8 a service account with ConfigMap write access is refused for ambit-access-log-base (ambit-access-log-fence), while another ConfigMap is allowed; the admin write with an export address, attributes, a filter and tracing reaches the policy only as the controller's own target, protocol, attributes and refused entries"

# ghsa-r4pq · a ServerRequest and a Server whose environment names ambit-console-keys: the approval is 400 for field env and
# recorded as refused; a Server applied directly is Ready=False SecretRefused, with no MCPServer and no pod.
at_case AT-GHSA-r4pq-3g2r-gp85
kubectl -n "$NS" delete "serverrequests.$G" attack2-ownsecret-req --ignore-not-found >/dev/null 2>&1 || true
kubectl -n "$NS" delete "servers.$G" attack2-ownsecret --ignore-not-found >/dev/null 2>&1 || true
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: ServerRequest
metadata: { name: attack2-ownsecret-req }
spec:
  serverName: attack2-ownsecret
  requestedBy: user01@example.com
  reason: attack tests
  server:
    image: "$SERVER_IMAGE"
    transport: stdio
    env:
      - name: API_TOKEN
        secretKeyRef: { name: ambit-console-keys, key: token }
YAML
sign_in keycloak user11 user11-test-pass || fail "ghsa-r4pq user11 sign-in"
SINCE=$(date -u +"%Y-%m-%d %H:%M:%S"); sleep 1
code=$(api POST /api/server-requests/attack2-ownsecret-req/approve '{}')
[[ "$code" == 400 ]] || fail "ghsa-r4pq approving a request whose env names ambit-console-keys answered HTTP $code: $(cat "$W/api")"
python3 - "$W/api" <<'PY' || fail "ghsa-r4pq the approval refusal does not name the field env and the Secret: $(cat "$W/api")"
import json, sys
d = json.load(open(sys.argv[1], encoding="utf-8"))
assert d.get("field") == "env", d
assert "ambit-console-keys" in d.get("error", "") and "another name" in d.get("error", ""), d
PY
kubectl -n "$NS" get "servers.$G" attack2-ownsecret >/dev/null 2>&1 && fail "ghsa-r4pq the refused approval created the Server"
[[ -z "$(kubectl -n "$NS" get "serverrequests.$G" attack2-ownsecret-req -o jsonpath='{.status.decision}')" ]] ||
  fail "ghsa-r4pq the refused approval changed the request decision"
refused_record() {
  ch "SELECT count() FROM otel.otel_logs WHERE Timestamp >= '$SINCE' AND LogAttributes['ambit.kind'] = 'app-approval' AND LogAttributes['ambit.app.action'] = 'approve-refused' AND LogAttributes['ambit.app.request'] = 'attack2-ownsecret-req' AND LogAttributes['mcp.target'] = 'attack2-ownsecret' AND LogAttributes['ambit.actor'] = 'user11@example.com' AND position(LogAttributes['ambit.app.refused_reason'], 'ambit-console-keys') > 0"
}
wait_for 120 '[[ $(refused_record) -ge 1 ]]' || fail "ghsa-r4pq the refused approval is not recorded as approve-refused with the Secret name"
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Server
metadata: { name: attack2-ownsecret }
spec:
  displayName: Attack2 own secret (test)
  image: "$SERVER_IMAGE"
  transport: stdio
  env:
    - name: API_TOKEN
      secretKeyRef: { name: ambit-console-keys, key: token }
YAML
srv_ready() { kubectl -n "$NS" get "servers.$G" attack2-ownsecret -o json | python3 -c 'import json,sys
d=json.load(sys.stdin); c=[x for x in d.get("status",{}).get("conditions",[]) if x["type"]=="Ready"]
print((c[0]["status"]+" "+c[0]["reason"]) if c else "none")'; }
wait_for 120 '[[ "$(srv_ready)" == "False SecretRefused" ]]' || fail "ghsa-r4pq the Server that names ambit-console-keys is not Ready=False SecretRefused: $(srv_ready)"
msg=$(kubectl -n "$NS" get "servers.$G" attack2-ownsecret -o json | python3 -c 'import json,sys
d=json.load(sys.stdin); print(next((x.get("message","") for x in d.get("status",{}).get("conditions",[]) if x["type"]=="Ready"), ""))')
[[ "$msg" == *ambit-console-keys* && "$msg" == *API_TOKEN* && "$msg" == *"another name"* ]] ||
  fail "ghsa-r4pq the SecretRefused condition does not name the variable, the Secret and what to do: $msg"
sleep 3
kubectl -n "$NS" get mcpserver attack2-ownsecret >/dev/null 2>&1 && fail "ghsa-r4pq an MCPServer was made for the refused Server"
[[ -z "$(kubectl -n "$NS" get pods -l app=attack2-ownsecret -o name 2>/dev/null)" ]] || fail "ghsa-r4pq a pod with label app=attack2-ownsecret exists"
[[ -z "$(kubectl -n "$NS" get pods -l app.kubernetes.io/instance=attack2-ownsecret -o name 2>/dev/null)" ]] || fail "ghsa-r4pq a pod with label app.kubernetes.io/instance=attack2-ownsecret exists"
pass "ghsa-r4pq approval of a ServerRequest whose env names ambit-console-keys is 400 with field env and recorded approve-refused; a Server applied directly is Ready=False SecretRefused, with no MCPServer and no pod"

# net-01 · from a pod without labels in the Ambit namespace and from one in another namespace, every Ambit Service port times
#          out except the gateway listeners; a pod with the right label reaches each port.
at_case AT-NET-01
# The router has no replica until a ModelRouter of type LLM exists. Add a temporary one (with its classifier Model, which
# the mock classifier serves) so the controller scales the router, and remove both at the end.
ROUTER_REPLICAS=$(kubectl -n "$NS" get deploy ambit-router -o jsonpath='{.spec.replicas}' 2>/dev/null || true)
if [[ -z "$ROUTER_REPLICAS" || "$ROUTER_REPLICAS" == 0 ]]; then
  ROUTER_TEMP=1
  kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Model
metadata: { name: attack2-classifier }
spec:
  displayName: Attack2 classifier (test)
  provider: OpenAI
  model: mock/classifier
  baseURL: http://mock-classifier.$NS.svc.cluster.local:8080/v1
  credentialsRef: { name: ambit-llm-mock }
---
apiVersion: $G/v1alpha1
kind: ModelRouter
metadata: { name: attack2-router }
spec:
  default: mock-unpriced
  classifier:
    type: LLM
    llm: { model: attack2-classifier }
    categories:
      - { name: coding, description: "writing code" }
  routes:
    - { model: mock-echo, category: coding }
YAML
  for _ in $(seq 1 60); do
    r=$(kubectl -n "$NS" get deploy ambit-router -o jsonpath='{.spec.replicas}' 2>/dev/null || true)
    [[ -n "$r" && "$r" != 0 ]] && break
    sleep 2
  done
  [[ -n "$r" && "$r" != 0 ]] || fail "net-01 the controller did not scale ambit-router for a type-LLM ModelRouter"
fi
kubectl -n "$NS" rollout status deploy/ambit-router --timeout=240s >/dev/null || fail "net-01 ambit-router did not start for the control probe"
kubectl -n "$NS" rollout status deploy/ambit-console deploy/ambit-dex deploy/ambit-guard deploy/ambit-ratelimit deploy/ambit-otel-collector deploy/ambit-agentgateway --timeout=240s >/dev/null ||
  fail "net-01 a component is not ready"
kubectl -n "$NS" rollout status statefulset/ambit-clickhouse --timeout=300s >/dev/null || fail "net-01 ClickHouse is not ready"
for s in mcp-time-proxy mcp-everything-proxy; do
  for _ in $(seq 1 90); do
    [[ -n "$(kubectl -n "$NS" get endpoints "$s" -o jsonpath='{.subsets[*].addresses[*].ip}' 2>/dev/null || true)" ]] && break
    sleep 2
  done
  [[ -n "$(kubectl -n "$NS" get endpoints "$s" -o jsonpath='{.subsets[*].addresses[*].ip}' 2>/dev/null || true)" ]] || fail "net-01 Service $s has no endpoints"
done
SVC="$NS.svc"
DEX=ambit-dex.$SVC; CONSOLE=ambit-console.$SVC; CLICKHOUSE=ambit-clickhouse.$SVC
COLLECTOR=ambit-otel-collector.$SVC; RATELIMIT=ambit-ratelimit.$SVC; VALKEY=ambit-valkey.$SVC
GUARD=ambit-guard.$SVC; ROUTER=ambit-router.$SVC; AGW=ambit-agentgateway.$SVC
MCP_TIME=mcp-time-proxy.$SVC; MCP_EVERYTHING=mcp-everything-proxy.$SVC
GATEWAY_SVC=ambit
for _ in $(seq 1 60); do
  n=$(kubectl -n "$NS" get svc -l gateway.networking.k8s.io/gateway-name=ambit -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)
  [[ -n "$n" ]] && { GATEWAY_SVC=$n; break; }
  [[ -n "$(kubectl -n "$NS" get svc "$GATEWAY_SVC" -o jsonpath='{.spec.ports[0].port}' 2>/dev/null || true)" ]] && break
  sleep 2
done
GW_PORT=$(kubectl -n "$NS" get svc "$GATEWAY_SVC" -o jsonpath='{.spec.ports[0].port}' 2>/dev/null || true)
[[ -n "$GW_PORT" ]] || fail "net-01 the gateway Service $GATEWAY_SVC has no port"
for s in ambit-console ambit-dex ambit-clickhouse ambit-otel-collector ambit-valkey ambit-ratelimit ambit-guard ambit-router ambit-agentgateway; do
  [[ -n "$(kubectl -n "$NS" get svc "$s" -o jsonpath='{.spec.ports[*].port}' 2>/dev/null || true)" ]] || fail "net-01 Service $s is missing"
done
# data-plane Service ports (health and metrics ports are intentionally open to scrapes and probes, not listed here)
TIMEOUT_ALL=(
  "$CONSOLE:8080" "$CONSOLE:8082" "$CONSOLE:8083" "$DEX:5556" "$DEX:5557"
  "$CLICKHOUSE:9000" "$CLICKHOUSE:8123" "$COLLECTOR:4317" "$RATELIMIT:8081" "$VALKEY:6379"
  "$GUARD:9090" "$ROUTER:9000" "$AGW:9978" "$MCP_TIME:8080" "$MCP_EVERYTHING:8080"
)
GATEWAY_TARGETS=(
  "$CONSOLE:8080" "$CONSOLE:8082" "$DEX:5556" "$COLLECTOR:4317" "$RATELIMIT:8081"
  "$GUARD:9090" "$ROUTER:9000" "$AGW:9978" "$MCP_TIME:8080" "$MCP_EVERYTHING:8080"
)
CONTROLLER_TARGETS=("$CONSOLE:8083" "$AGW:9978")
CONSOLE_TARGETS=("$DEX:5557" "$CLICKHOUSE:9000" "$CLICKHOUSE:8123" "$VALKEY:6379")
cat > "$W/netprobe.py" <<'PY'
import concurrent.futures, socket, sys
pairs = sys.argv[1:]

def one(pair):
    host, port = pair.rsplit(":", 1)
    try:
        s = socket.create_connection((host, int(port)), timeout=2.0)
        s.close()
        return pair + " open"
    except (TimeoutError, socket.timeout):
        return pair + " timeout"
    except ConnectionRefusedError:
        return pair + " refused"
    except OSError as e:
        return pair + " error-" + type(e).__name__

with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, len(pairs))) as ex:
    for line in ex.map(one, pairs):
        print(line)
PY
mk_probe() { # mk_probe POD [LABELS] [NAMESPACE]: a pod that can run Python and sleeps; labels always include the test mark
  local name=$1 labels=${2:-} ns=${3:-$NS}
  kubectl -n "$ns" delete pod "$name" --ignore-not-found --wait=true >/dev/null 2>&1 || true
  kubectl -n "$ns" run "$name" --restart=Never --image="$PYI" --labels="ambitproject.dev/attack2=probe${labels:+,$labels}" --command -- sleep 600 >/dev/null
  kubectl -n "$ns" wait "pod/$name" --for=condition=Ready --timeout=120s >/dev/null
}
probe_from() { # probe_from POD NAMESPACE PAIRS...: one "<pair> <result>" line per pair
  local pod=$1 ns=$2; shift 2
  kubectl -n "$ns" exec -i "$pod" -- python - "$@" < "$W/netprobe.py" 2>/dev/null
}
expect_probe() { # expect_probe MODE POD NAMESPACE PAIRS...: timeout for MODE=timeout, open for MODE=open
  local mode=$1 pod=$2 ns=$3; shift 3
  local out t got
  out=$(probe_from "$pod" "$ns" "$@") || fail "net-01 the probe in $pod could not run"
  for t in "$@"; do
    got=$(awk -v t="$t" '$1==t {print $2}' <<<"$out")
    if [[ "$mode" == timeout ]]; then
      [[ "$got" == timeout ]] || fail "net-01 a pod without labels reached $t (result: ${got:-none}): $(tr '\n' ' ' <<<"$out")"
    else
      [[ "$got" == open ]] || fail "net-01 the control pod did not reach $t (result: ${got:-none}): $(tr '\n' ' ' <<<"$out")"
    fi
  done
}
# 1. a pod without labels in the Ambit namespace
mk_probe attack2-net-plain
expect_probe open attack2-net-plain "$NS" "$GATEWAY_SVC.$SVC:$GW_PORT"
expect_probe timeout attack2-net-plain "$NS" "${TIMEOUT_ALL[@]}"
kubectl -n "$NS" delete pod attack2-net-plain --ignore-not-found --wait=false >/dev/null 2>&1 || true
# 2. a pod without labels in another namespace
kubectl get namespace "$OTHER_NS" >/dev/null 2>&1 || kubectl create namespace "$OTHER_NS" >/dev/null
mk_probe attack2-net-other "" "$OTHER_NS"
expect_probe open attack2-net-other "$OTHER_NS" "$GATEWAY_SVC.$SVC:$GW_PORT"
expect_probe timeout attack2-net-other "$OTHER_NS" "${TIMEOUT_ALL[@]}"
kubectl -n "$OTHER_NS" delete pod attack2-net-other --ignore-not-found --wait=false >/dev/null 2>&1 || true
# 3. control pods with the labels each policy admits (one after the other, so a probe pod never joins a Service's endpoints)
mk_probe attack2-net-gw "gateway.networking.k8s.io/gateway-name=ambit" "$NS"
expect_probe open attack2-net-gw "$NS" "${GATEWAY_TARGETS[@]}"
kubectl -n "$NS" delete pod attack2-net-gw --ignore-not-found --wait=false >/dev/null 2>&1 || true
mk_probe attack2-net-controller "app.kubernetes.io/name=ambit-controller" "$NS"
expect_probe open attack2-net-controller "$NS" "${CONTROLLER_TARGETS[@]}"
kubectl -n "$NS" delete pod attack2-net-controller --ignore-not-found --wait=false >/dev/null 2>&1 || true
mk_probe attack2-net-console "app.kubernetes.io/name=ambit-console" "$NS"
expect_probe open attack2-net-console "$NS" "${CONSOLE_TARGETS[@]}"
kubectl -n "$NS" delete pod attack2-net-console --ignore-not-found --wait=false >/dev/null 2>&1 || true
kubectl delete namespace "$OTHER_NS" --ignore-not-found --wait=false >/dev/null 2>&1 || true
if [[ -n "$ROUTER_TEMP" ]]; then
  kubectl -n "$NS" delete "modelrouters.$G" attack2-router --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "models.$G" attack2-classifier --ignore-not-found >/dev/null 2>&1 || true
  ROUTER_TEMP=""
fi
pass "net-01 a pod without labels in the Ambit namespace and one in another namespace time out on every component Service port (${#TIMEOUT_ALL[@]} ports) and reach only the gateway listener; control pods with the gateway, controller and console labels reach each port they are admitted to (${#GATEWAY_TARGETS[@]}, ${#CONTROLLER_TARGETS[@]}, ${#CONSOLE_TARGETS[@]} ports)"

done_step attack2
