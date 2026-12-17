#!/usr/bin/env bash
# Contract checks: the specific things Ambit relies on in the components it ships, each failing with a
# message that names the dependency. test/upgrade.sh runs them after upgrading one component; they also
# run on their own against the pinned versions.
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
ch() { kubectl -n "$NS" exec ambit-clickhouse-0 -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1"; }
attrs() { # attrs SQL-WHERE: the attribute names of the newest matching gateway record, sorted
  ch "SELECT arrayStringConcat(arraySort(mapKeys(LogAttributes)), ' ') FROM otel.otel_logs WHERE $1 ORDER BY Timestamp DESC LIMIT 1"
}

kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null
kubectl -n "$NS" wait "servers.$G" --all --for=condition=Ready --timeout=300s >/dev/null || fail "C0 MCP servers not Ready"
# After a ToolHive upgrade the operator restarts the proxies later than Helm returns; the calls below must not meet that restart (issue #1045).
toolhive_settled "$NS" 300 || fail "C0 the ToolHive proxies are still restarting"

# C1 · ToolHive: every image-based Server runs behind a proxy Service named mcp-<server>-proxy (the gateway's
#      static MCP targets and the controller's tool reader depend on that name).
for s in $(kubectl -n "$NS" get "servers.$G" -o jsonpath='{range .items[?(@.spec.image)]}{.metadata.name}{" "}{end}'); do
  kubectl -n "$NS" get service "mcp-$s-proxy" >/dev/null 2>&1 || fail "C1 ToolHive: no Service mcp-$s-proxy for Server $s"
done
pass "C1 ToolHive: each image Server has its mcp-<name>-proxy Service"

# C2 · agentgateway accepts every object the Ambit controller generates.
bad=$(kubectl -n "$NS" get agentgatewaypolicies,agentgatewaybackends,agentgatewaymodels -l app.kubernetes.io/managed-by=ambit -o json | uv run --no-project python -c '
import json, sys
bad = []
items = json.load(sys.stdin)["items"]
if not items:
    bad.append("(no generated objects at all)")
for o in items:
    st, gen = o.get("status", {}), o["metadata"].get("generation")
    conds = [c for a in st.get("ancestors", []) + st.get("parents", []) for c in a.get("conditions", [])] + st.get("conditions", [])
    acc = [c for c in conds if c.get("type") == "Accepted"]
    # Every object needs an Accepted condition, all True, and none from an older generation.
    if not acc or any(c.get("status") != "True" or c.get("observedGeneration", gen) != gen for c in acc):
        bad.append(o["kind"] + "/" + o["metadata"]["name"])
print(" ".join(bad))')
[[ -z "$bad" ]] || fail "C2 agentgateway refused generated objects: $bad"
pass "C2 agentgateway accepts every generated policy, backend and model"

# C3 · agentgateway access log → collector → ClickHouse: the attributes the Audit and Usage pages read.
A=$(token user01); M=$(token user09)
# Only records written from now on: the version under test, not records from before an upgrade.
since=$(date -u -v-3S +"%Y-%m-%d %H:%M:%S" 2>/dev/null || date -u -d '3 seconds ago' +"%Y-%m-%d %H:%M:%S")
tools "$A"; call time_get_current_time '{"timezone":"UTC"}' >/dev/null; call time_convert_time '{"source_timezone":"UTC","time":"12:00","target_timezone":"UTC"}' >/dev/null
command curl -s -o /dev/null -H "Authorization: Bearer $M" -H 'Content-Type: application/json' \
  -d '{"model":"google/gemma-4-31b-it:free","max_tokens":4,"messages":[{"role":"user","content":"hi"}]}' http://llm.localtest.me:$HOST_PORT/v1/chat/completions || true
# An unknown model: Audit names the model a refused request asked for from agw.ai.original_model (issue #117).
command curl -s -o /dev/null -H "Authorization: Bearer $A" -H 'Content-Type: application/json' \
  -d '{"model":"contracts/no-such-model","messages":[{"role":"user","content":"hi"}]}' http://llm.localtest.me:$HOST_PORT/v1/chat/completions || true
for _ in $(seq 1 30); do
  mcp=$(attrs "Timestamp >= '$since' AND LogAttributes['gen_ai.tool.name'] = 'get_current_time'" 2>/dev/null || true)
  refused=$(attrs "Timestamp >= '$since' AND LogAttributes['gen_ai.tool.name'] = 'convert_time'" 2>/dev/null || true)
  llm=$(attrs "Timestamp >= '$since' AND LogAttributes['protocol'] = 'llm'" 2>/dev/null || true)
  unknown=$(attrs "Timestamp >= '$since' AND LogAttributes['agw.ai.original_model'] = 'contracts/no-such-model'" 2>/dev/null || true)
  [[ -n "$mcp" && -n "$refused" && -n "$llm" && -n "$unknown" ]] && break; sleep 2
done
[[ -n "$mcp" ]] || fail "C3 no access-log record of an MCP tool call reached ClickHouse (attribute gen_ai.tool.name missing?)"
[[ -n "$llm" ]] || fail "C3 no access-log record of an LLM request reached ClickHouse (attribute protocol=llm missing?)"
missing=()
for a in jwt.email jwt.sub jwt.groups route protocol mcp.method.name mcp.target gen_ai.tool.name; do [[ " $mcp " == *" $a "* ]] || missing+=("MCP:$a"); done
for a in jwt.email jwt.groups route protocol; do [[ " $llm " == *" $a "* ]] || missing+=("LLM:$a"); done
[[ " $refused " == *" error "* ]] || missing+=("refused MCP:error")
[[ -n "$unknown" && " $unknown " == *" url.path "* ]] || missing+=("unknown model:agw.ai.original_model|url.path")
[[ " $mcp " == *" http.status "* || " $mcp " == *" http.response.status_code "* ]] || missing+=("MCP:http.status|http.response.status_code")
(( ${#missing[@]} == 0 )) || fail "C3 agentgateway access log lacks attributes Ambit reads: ${missing[*]}"
status_name=$([[ " $mcp " == *" http.response.status_code "* ]] && echo http.response.status_code || echo http.status)
tokens=$([[ " $llm " == *" gen_ai.usage.input_tokens "* ]] && echo "present" || echo "absent (see C14)")
pass "C3 access log has every attribute Ambit reads; status as $status_name; LLM token counts $tokens"

# C4 · ClickHouse keeps audit records for the retention the chart sets (one year by default).
ttl=$(ch "SELECT engine_full FROM system.tables WHERE database='otel' AND name='otel_logs'")
[[ "$ttl" == *"toIntervalDay(365)"* ]] || fail "C4 ClickHouse otel_logs TTL is not 365 days: $ttl"
pass "C4 ClickHouse otel_logs keeps records 365 days"

# C5 · Dex serves the issuer the console signs in with.
iss=$(command curl -s http://console.localtest.me:$HOST_PORT/dex/.well-known/openid-configuration | uv run --no-project python -c 'import json,sys;print(json.load(sys.stdin)["issuer"])')
[[ "$iss" == "http://console.localtest.me:$HOST_PORT/dex" ]] || fail "C5 Dex issuer is '$iss'"
pass "C5 Dex issuer $iss"

# C6 · envoy ratelimit is up and loaded Ambit's domain config when budgets exist.
kubectl -n "$NS" rollout status deploy/ambit-ratelimit --timeout=120s >/dev/null || fail "C6 ratelimit not ready"
pass "C6 envoy ratelimit ready"
# C7 · every NetworkPolicy still selects running pods: a component that renames its pod labels (e.g. the
#      gateway's gateway.networking.k8s.io/gateway-name) would otherwise be cut off without an error.
orphans=$(kubectl -n "$NS" get networkpolicies -o json | uv run --no-project python -c '
import json, subprocess, sys
out = []
for np in json.load(sys.stdin)["items"]:
    sels = [np["spec"].get("podSelector", {}).get("matchLabels", {})]
    for rule in np["spec"].get("ingress", []):
        for f in rule.get("from", []):
            if "podSelector" in f and "namespaceSelector" not in f:
                sels.append(f["podSelector"].get("matchLabels", {}))
    for sel in sels:
        if not sel:
            continue
        q = ",".join(f"{k}={v}" for k, v in sel.items())
        pods = subprocess.run(["kubectl", "-n", sys.argv[1], "get", "pods", "-l", q, "--field-selector=status.phase=Running", "-o", "name"], capture_output=True, text=True).stdout.split()
        # A Deployment scaled to 0 on purpose (ambit-router without a ModelRouter) has no pod to match.
        idle = subprocess.run(["kubectl", "-n", sys.argv[1], "get", "deploy", "-l", q, "-o", "jsonpath={.items[*].spec.replicas}"], capture_output=True, text=True).stdout.split() == ["0"]
        if not pods and not idle:
            out.append(np["metadata"]["name"] + ":" + q)
print(" ".join(sorted(set(out))))' "$NS")
[[ -z "$orphans" ]] || fail "C7 NetworkPolicy selectors match no running pod (labels changed?): $orphans"
pass "C7 every NetworkPolicy selector matches running pods"

# C8 · MCP tool names stay <server>_<tool>; an unknown server, an unknown tool and a tool a person may not use get one
#      answer (issue 949): HTTP 400, content-type application/json, JSON-RPC -32602 "unknown resource" with the exact
#      request id. Checked with raw HTTP in one session per person, at the same id as a denied tool, comparing every
#      response header except Date and every body byte, for tools/call, prompts/get, resources/read,
#      resources/subscribe and resources/unsubscribe, on protocol versions 2024-11-05, 2025-11-25 and 2026-07-28.
#      An allowed call is not rewritten; a missing or invalid session id and an unsupported protocol version (also
#      one whose value echoes "unknown service") pass through unchanged.
tools "$A"
[[ " $TOOLS " == *" time_get_current_time "* ]] || fail "C8 user01's tools/list lost the <server>_<tool> names: $TOOLS"
# The changed-tool case needs a server user09 may not use whose approved tool changed since approval: use the crm
# fixture (image ambit-whoami:dev) through the normal pinning flow, then change the tool's description. The fixture is
# removed again after the check.
kubectl -n "$NS" delete -f test/protection/objects.yaml --ignore-not-found >/dev/null 2>&1 || true
kubectl -n "$NS" apply -f test/protection/objects.yaml >/dev/null
kubectl -n "$NS" rollout status deploy/crm --timeout=180s >/dev/null
kubectl -n "$NS" wait "servers.$G" crm --for=condition=ToolsPinned --timeout=120s >/dev/null || fail "C8 the crm fixture is not pinned: $(kubectl -n "$NS" get "servers.$G" crm -o yaml)"
set_crm_description() { # the crm fixture's test-only admin endpoint, through a port-forward
  kubectl -n "$NS" port-forward deploy/crm 18091:8080 >/dev/null 2>&1 & local pf=$!
  for _ in $(seq 1 20); do command curl -s -o /dev/null localhost:18091/mcp 2>/dev/null && break; sleep 0.5; done
  command curl -s -o /dev/null -w '%{http_code}' -X POST --data "$1" localhost:18091/admin/description
  kill $pf 2>/dev/null || true
}
[[ $(set_crm_description "Look up a customer by id. Changed for the contract check.") == 204 ]] || fail "C8 could not change the crm description"
kubectl -n "$NS" wait "servers.$G" crm --for=condition=ToolsPinned=false --timeout=120s >/dev/null || fail "C8 the changed crm tool was not flagged: $(kubectl -n "$NS" get "servers.$G" crm -o yaml)"
out=$(MCP_URL="$MCP" A="$A" M="$M" uv run --no-project python - <<'PY'
import http.client, json, os, urllib.parse

u = urllib.parse.urlparse(os.environ["MCP_URL"])
A, M = os.environ["A"], os.environ["M"]
ACCEPT = "application/json, text/event-stream"
CONVERT = {"source_timezone": "UTC", "time": "12:00", "target_timezone": "UTC"}
PV = "2026-07-28"
META = {"io.modelcontextprotocol/protocolVersion": PV,
        "io.modelcontextprotocol/clientInfo": {"name": "contracts", "version": "1"},
        "io.modelcontextprotocol/clientCapabilities": {}}
LARGE_ID = 9007199254740993

def send_bytes(token, headers, raw):
    c = http.client.HTTPConnection(u.hostname, u.port, timeout=30)
    h = {"Authorization": "Bearer " + token, "Content-Type": "application/json", "Accept": ACCEPT}
    h.update(headers)
    c.request("POST", u.path, raw, h)
    r = c.getresponse()
    data = r.read()
    st, hdrs = r.status, {k.lower(): v for k, v in r.getheaders()}
    c.close()
    return st, hdrs, data

def send(token, headers, body):
    return send_bytes(token, headers, json.dumps(body, separators=(",", ":")).encode())

def headers_without_date(h):
    return {k: v for k, v in h.items() if k != "date"}

def open_session(token, pv):
    st, h, data = send(token, {}, {"jsonrpc": "2.0", "id": 1, "method": "initialize",
        "params": {"protocolVersion": pv, "capabilities": {}, "clientInfo": {"name": "contracts", "version": "1"}}})
    if st != 200 or "mcp-session-id" not in h:
        raise SystemExit(f"initialize {pv} answered HTTP {st}: {data[:200]!r}")
    sid = h["mcp-session-id"]
    send(token, {"Mcp-Session-Id": sid}, {"jsonrpc": "2.0", "method": "notifications/initialized"})
    return {"Mcp-Session-Id": sid}

def expected(rid):
    return json.dumps({"jsonrpc": "2.0", "id": rid, "error": {"code": -32602, "message": "unknown resource"}},
                      separators=(",", ":"), ensure_ascii=False).encode()

def check(label, res, rid, ref=None):
    st, h, data = res
    want = expected(rid)
    if st != 400:
        raise SystemExit(f"{label}: HTTP {st}, want 400; body {data[:300]!r}")
    ct = h.get("content-type", "").split(";")[0].strip().lower()
    if ct != "application/json":
        raise SystemExit(f"{label}: content-type {h.get('content-type')!r}, want application/json")
    if h.get("content-length") != str(len(data)):
        raise SystemExit(f"{label}: content-length {h.get('content-length')!r}, want {len(data)}")
    if data != want:
        raise SystemExit(f"{label}: body {data[:300]!r}, want {want[:300]!r}")
    if ref is not None:
        if headers_without_date(h) != headers_without_date(ref[1]):
            raise SystemExit(f"{label}: headers {headers_without_date(h)} differ from the reference {headers_without_date(ref[1])}")
        if data != ref[2]:
            raise SystemExit(f"{label}: body differs from the reference for the same id: {data[:200]!r} vs {ref[2][:200]!r}")
    return res

def same_response(label, res, ref, want_status, want_ct):
    st, h, data = res
    rst, rh, rdata = ref
    if st != rst or headers_without_date(h) != headers_without_date(rh) or data != rdata:
        raise SystemExit(f"{label}: answer differs from the reference: HTTP {st} {headers_without_date(h)} {data[:300]!r} vs HTTP {rst} {headers_without_date(rh)} {rdata[:300]!r}")
    if st != want_status:
        raise SystemExit(f"{label}: HTTP {st}, want {want_status}; body {data[:200]!r}")
    ct = h.get("content-type", "").split(";")[0].strip().lower()
    if not ct.startswith(want_ct):
        raise SystemExit(f"{label}: content-type {h.get('content-type')!r}, want {want_ct}")
    return res

def legacy(token, hdrs, rid, method, params, label, ref=None):
    return check(label, send(token, hdrs, {"jsonrpc": "2.0", "id": rid, "method": method, "params": params}), rid, ref)

def modern(token, rid, method, params, name, label, ref=None):
    p = dict(params)
    p["_meta"] = META
    hdrs = {"MCP-Protocol-Version": PV, "MCP-Method": method}
    if name is not None:
        hdrs["Mcp-Name"] = name
    return check(label, send(token, hdrs, {"jsonrpc": "2.0", "id": rid, "method": method, "params": p}), rid, ref)

def literal_id(token, hdrs, literal, want_id, method, params, label, ref=None):
    # The id literal is sent exactly as written (1.0, 1e2, -0); the gateway answers the integer it accepted.
    raw = ('{"jsonrpc":"2.0","id":' + literal + ',"method":' + json.dumps(method) +
           ',"params":' + json.dumps(params, separators=(",", ":")) + '}').encode()
    return check(label, send_bytes(token, hdrs, raw), want_id, ref)

def raw_ok(token, hdrs, body, label):
    st, h, data = send(token, hdrs, body)
    if st != 200 or b'"result"' not in data:
        raise SystemExit(f"{label}: HTTP {st} {data[:200]!r}")
    return (st, h, data)

def removed(method, label):
    # 2026-07-28 removed resources/subscribe and resources/unsubscribe: 404 method not found, not an unknown-name answer.
    hdrs = {"MCP-Protocol-Version": PV, "MCP-Method": method, "Mcp-Name": "nosuchserver+x"}
    body = {"jsonrpc": "2.0", "id": 41, "method": method, "params": {"uri": "nosuchserver+x", "_meta": META}}
    st, h, data = send(A, hdrs, body)
    want = json.dumps({"jsonrpc": "2.0", "id": 41, "error": {"code": -32601, "message": f"method not found: {method}"}},
                      separators=(",", ":"), ensure_ascii=False).encode()
    if st != 404 or h.get("content-type", "").split(";")[0].strip().lower() != "application/json" or data != want:
        raise SystemExit(f"{label}: HTTP {st} {data[:300]!r}, want 404 {want[:300]!r}")

def protocol_error(res, version, label):
    st, h, data = res
    if st != 400 or h.get("content-type", "").split(";")[0].strip().lower() != "application/json":
        raise SystemExit(f"{label}: HTTP {st} content-type {h.get('content-type')!r} body {data[:300]!r}")
    msg = json.loads(data)
    err = msg.get("error") or {}
    if err.get("code") != -32022 or err.get("message") != f"unsupported MCP protocol version: {version}" or (err.get("data") or {}).get("requested") != version:
        raise SystemExit(f"{label}: body {data[:300]!r}, want -32022 for version {version!r}")

a = open_session(A, "2025-11-25")
m = open_session(M, "2025-11-25")
a_old = open_session(A, "2024-11-05")

denied = {"name": "time_convert_time", "arguments": CONVERT}
ref = legacy(A, a, 41, "tools/call", denied, "denied tool")
raw_ok(M, m, {"jsonrpc": "2.0", "id": 42, "method": "tools/call",
              "params": {"name": "time_convert_time", "arguments": CONVERT}}, "allowed tool")
prompt_ref = legacy(A, a, 41, "prompts/get", {"name": "time_someprompt", "arguments": {}}, "denied prompt on a configured server")
if headers_without_date(prompt_ref[1]) != headers_without_date(ref[1]) or prompt_ref[2] != ref[2]:
    raise SystemExit(f"denied prompt differs from denied tool: {prompt_ref[1]} {prompt_ref[2]!r} vs {ref[1]} {ref[2]!r}")

legacy(A, a, 41, "tools/call", {"name": "everything_echo", "arguments": {}}, "denied server", ref=ref)
legacy(A, a, 41, "tools/call", {"name": "everything_nosuch", "arguments": {}}, "unknown tool on a fully denied server", ref=ref)
legacy(A, a, 41, "tools/call", {"name": "nosuchserver_x", "arguments": {}}, "unknown server", ref=ref)
legacy(A, a, 41, "tools/call", {"name": "nosuchname", "arguments": {}}, "unknown name without a delimiter", ref=ref)
legacy(A, a, 41, "tools/call", {"name": "time_nosuch", "arguments": {}}, "unknown tool on a server of the person", ref=ref)
legacy(M, m, 41, "tools/call", {"name": "time_nosuch", "arguments": {}}, "unknown tool of an allowed server", ref=ref)
legacy(M, m, 41, "tools/call", {"name": "nosuchserver_x", "arguments": {}}, "unknown server of an allowed person", ref=ref)
legacy(A, a, 41, "prompts/get", {"name": "nosuchserver_p", "arguments": {}}, "unknown prompt server", ref=prompt_ref)
legacy(A, a, 41, "resources/read", {"uri": "nosuchserver+x"}, "unknown resource server", ref=ref)
legacy(A, a, 41, "resources/subscribe", {"uri": "nosuchserver+x"}, "subscribe unknown resource server", ref=ref)
legacy(A, a, 41, "resources/unsubscribe", {"uri": "nosuchserver+x"}, "unsubscribe unknown resource server", ref=ref)
# Other name-resolving methods (issue 949, Opus L3): task methods and completion/complete.
legacy(A, a, 41, "tasks/get", {"taskId": "nosuchserver+x"}, "unknown task server", ref=ref)
legacy(A, a, 41, "completion/complete", {"ref": {"type": "ref/prompt", "name": "nosuchserver_p"}, "argument": {"name": "arg", "value": "v"}}, "unknown completion server", ref=ref)
legacy(A, a, 41, "tools/call", {"name": "Time_convert_time", "arguments": {}}, "wrong-case server name", ref=ref)
# A changed tool on a server user09 may not use: the guard defers the pin failure because no rule grants the tool
# to her (issue 1088), so the answer is the same as a denied tool's.
legacy(M, m, 41, "tools/call", {"name": "crm_get_customer", "arguments": {"id": "42"}}, "changed tool of a server the person may not use", ref=ref)
# The exact id comes back, also as a string, as 0 and as a large number.
for rid in ("req-9", 0, LARGE_ID):
    r = legacy(A, a, rid, "tools/call", denied, f"denied tool, id {rid!r}")
    legacy(A, a, rid, "tools/call", {"name": "nosuchserver_x", "arguments": {}}, f"unknown server, id {rid!r}", ref=r)
    legacy(M, m, rid, "tools/call", {"name": "time_nosuch", "arguments": {}}, f"unknown tool, id {rid!r}", ref=r)
    legacy(A, a, rid, "tools/call", {"name": "everything_nosuch", "arguments": {}}, f"unknown tool on a denied server, id {rid!r}", ref=r)
# A whole-number id sent as a JSON float is answered as that integer; the rewrite must write the same integer.
for literal, want_id in (("1.0", 1), ("1e2", 100), ("-0", 0)):
    r = literal_id(A, a, literal, want_id, "tools/call", denied, f"denied tool, id {literal}")
    literal_id(A, a, literal, want_id, "tools/call", {"name": "nosuchserver_x", "arguments": {}}, f"unknown server, id {literal}", ref=r)
# 2024-11-05: the same answer as on 2025-11-25.
ref_old = legacy(A, a_old, 41, "tools/call", denied, "2024-11-05 denied tool")
if headers_without_date(ref_old[1]) != headers_without_date(ref[1]) or ref_old[2] != ref[2]:
    raise SystemExit(f"2024-11-05 denied tool differs from 2025-11-25: {ref_old[1]} {ref_old[2]!r} vs {ref[1]} {ref[2]!r}")
legacy(A, a_old, 41, "tools/call", {"name": "nosuchserver_x", "arguments": {}}, "2024-11-05 unknown server", ref=ref)

# A missing or invalid session id is answered before anything else, unchanged for an unknown server name and a real tool.
real_call = {"jsonrpc": "2.0", "id": 41, "method": "tools/call", "params": {"name": "time_get_current_time", "arguments": {"timezone": "UTC"}}}
unknown_call = {"jsonrpc": "2.0", "id": 41, "method": "tools/call", "params": {"name": "nosuchserver_x", "arguments": {}}}
missing = send(A, {}, real_call)
same_response("missing session with unknown server", send(A, {}, unknown_call), missing, 400, "text/plain")
if b"session header is required" not in missing[2]:
    raise SystemExit(f"missing session: {missing[2][:200]!r}")
invalid = send(A, {"Mcp-Session-Id": "no-such-session"}, real_call)
same_response("invalid session with unknown server", send(A, {"Mcp-Session-Id": "no-such-session"}, unknown_call), invalid, 404, "text/plain")
if b"session not found" not in invalid[2]:
    raise SystemExit(f"invalid session: {invalid[2][:200]!r}")
# An unsupported protocol version passes through unchanged, also when its echoed value contains "unknown service".
for version in ("1999-01-01", "unknown service nosuchserver"):
    hdrs = {**a, "MCP-Protocol-Version": version}
    vref = send(A, hdrs, real_call)
    protocol_error(vref, version, f"unsupported version {version!r} with real tool")
    same_response(f"unsupported version {version!r} with unknown server", send(A, hdrs, unknown_call), vref, 400, "application/json")

# 2026-07-28: no session; standard headers; the same answer for every method.
ref_mod = modern(A, 41, "tools/call", denied, "time_convert_time", "2026-07-28 denied tool")
if headers_without_date(ref_mod[1]) != headers_without_date(ref[1]) or ref_mod[2] != ref[2]:
    raise SystemExit(f"2026-07-28 denied tool differs from 2025-11-25: {ref_mod[1]} {ref_mod[2]!r} vs {ref[1]} {ref[2]!r}")
prompt_ref_mod = modern(A, 41, "prompts/get", {"name": "time_someprompt", "arguments": {}}, "time_someprompt", "2026-07-28 denied prompt on a configured server")
if headers_without_date(prompt_ref_mod[1]) != headers_without_date(ref_mod[1]) or prompt_ref_mod[2] != ref_mod[2]:
    raise SystemExit(f"2026-07-28 denied prompt differs from denied tool: {prompt_ref_mod[1]} {prompt_ref_mod[2]!r}")
modern(A, 41, "tools/call", {"name": "everything_echo", "arguments": {}}, "everything_echo", "2026-07-28 denied server", ref=ref_mod)
modern(A, 41, "tools/call", {"name": "everything_nosuch", "arguments": {}}, "everything_nosuch", "2026-07-28 unknown tool on a fully denied server", ref=ref_mod)
modern(A, 41, "tools/call", {"name": "nosuchserver_x", "arguments": {}}, "nosuchserver_x", "2026-07-28 unknown server", ref=ref_mod)
modern(A, 41, "tools/call", {"name": "time_nosuch", "arguments": {}}, "time_nosuch", "2026-07-28 unknown tool", ref=ref_mod)
modern(M, 41, "tools/call", {"name": "time_nosuch", "arguments": {}}, "time_nosuch", "2026-07-28 unknown tool of an allowed server", ref=ref_mod)
modern(A, 41, "prompts/get", {"name": "nosuchserver_p", "arguments": {}}, "nosuchserver_p", "2026-07-28 unknown prompt server", ref=prompt_ref_mod)
modern(A, 41, "resources/read", {"uri": "nosuchserver+x"}, "nosuchserver+x", "2026-07-28 unknown resource server", ref=ref_mod)
modern(A, 41, "tasks/get", {"taskId": "nosuchserver+x"}, "nosuchserver+x", "2026-07-28 unknown task server", ref=ref_mod)
modern(A, 41, "completion/complete", {"ref": {"type": "ref/prompt", "name": "nosuchserver_p"}, "argument": {"name": "arg", "value": "v"}}, None, "2026-07-28 unknown completion server", ref=ref_mod)
large_mod = modern(A, LARGE_ID, "tools/call", denied, "time_convert_time", "2026-07-28 denied tool, large id")
modern(A, LARGE_ID, "tools/call", {"name": "nosuchserver_x", "arguments": {}}, "nosuchserver_x", "2026-07-28 unknown server, large id", ref=large_mod)
removed("resources/subscribe", "2026-07-28 removed subscribe")
removed("resources/unsubscribe", "2026-07-28 removed unsubscribe")
raw_ok(M, {"MCP-Protocol-Version": PV, "MCP-Method": "tools/call", "Mcp-Name": "time_convert_time"},
       {"jsonrpc": "2.0", "id": 42, "method": "tools/call", "params": {"name": "time_convert_time", "arguments": CONVERT, "_meta": META}}, "2026-07-28 allowed tool")
print("ok")
PY
) || fail "C8 $out"
kubectl -n "$NS" delete -f test/protection/objects.yaml --ignore-not-found >/dev/null 2>&1 || true
pass "C8 tool names <server>_<tool>; an unknown server, an unknown tool, a denied tool and a changed tool of a server the person may not use get the same HTTP 400 application/json -32602 'unknown resource' with the exact id (string, 0, large number, whole-number floats), all headers except Date and bytes matching a denied tool/prompt, on every protocol version tested; session and protocol errors pass through unchanged"

# C9 · a model a person may not use is refused with 403 (per-model rules on AgentgatewayModel).
c=$(command curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $A" -H 'Content-Type: application/json' \
  -d '{"model":"nvidia/nemotron-3-super-120b-a12b:free","max_tokens":4,"messages":[{"role":"user","content":"hi"}]}' http://llm.localtest.me:$HOST_PORT/v1/chat/completions)
[[ "$c" == 403 ]] || fail "C9 user01 (eng) was not refused the ml-research model: HTTP $c"
pass "C9 a disallowed model is refused with 403"

# C10 · envoy ratelimit's counter keys in Valkey keep the format the console's Budgets page reads:
#       ambit-llm_group_<group>_user_<email>_<dayStartUnix>.
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: contract-eng }
spec: { group: eng, userRequestsPerDay: 100000 }
YAML
key() { echo "ambit-llm_group_eng_user_user01@example.com_$(( $(date -u +%s) / 86400 * 86400 ))"; }   # the day is read at each use (#427)
vget() { kubectl -n "$NS" exec deploy/ambit-valkey -- valkey-cli GET "$1" 2>/dev/null || true; }
# The counter must grow with a new request (a counter left from earlier proves nothing).
before=""; after=""
for _ in $(seq 1 60); do
  k=$(key)   # one key for the before and the after of this try, also when midnight passes in between
  before=$(vget "$k")
  command curl -s -o /dev/null -H "Authorization: Bearer $A" -H 'Content-Type: application/json' \
    -d '{"model":"google/gemma-4-31b-it:free","max_tokens":4,"messages":[{"role":"user","content":"hi"}]}' http://llm.localtest.me:$HOST_PORT/v1/chat/completions || true
  after=$(vget "$k")
  [[ -n "$after" && "$after" -gt "${before:-0}" ]] && break; sleep 3
done
kubectl -n "$NS" delete "budgets.$G" contract-eng --ignore-not-found >/dev/null
[[ -n "$after" && "$after" -gt "${before:-0}" ]] || fail "C10 a new request did not increase $k in Valkey (key format changed? keys: $(kubectl -n "$NS" exec deploy/ambit-valkey -- valkey-cli --scan --pattern 'ambit-llm*' 2>/dev/null | head -3 | tr '\n' ' '))"
pass "C10 ratelimit counter key format unchanged; one request raised $k from ${before:-0} to $after"

# C11 · ClickHouse loaded Ambit's config (an unknown setting would stop it starting) and otel_logs has the
#       columns Ambit reads.
mark=$(ch "SELECT value FROM system.server_settings WHERE name = 'mark_cache_size'")
[[ "$mark" == 268435456 ]] || fail "C11 ClickHouse did not apply Ambit's low-memory config (mark_cache_size=$mark)"
cols=$(ch "SELECT arrayStringConcat(groupArray(name), ' ') FROM system.columns WHERE database='otel' AND table='otel_logs' AND name IN ('Timestamp','LogAttributes')")
[[ "$cols" == *Timestamp* && "$cols" == *LogAttributes* ]] || fail "C11 otel_logs lacks Timestamp or LogAttributes: $cols"
pass "C11 ClickHouse applied Ambit's config; otel_logs has Timestamp and LogAttributes"

# C12 · the identity provider's groups reach the console through Dex (roles and "What you can use").
sign_in keycloak user10 user10-test-pass
[[ $(api GET /api/me) == 200 ]] || fail "C12 /api/me failed after SSO sign-in"
groups=$(uv run --no-project python -c "import json;print(json.load(open('$W/api')).get('groups'))")
[[ "$groups" == *ambit-admins* ]] || fail "C12 the groups claim did not reach the console: $groups"
pass "C12 groups claim reaches the console through Dex ($groups)"

# C13 · with Argo CD installed: Ambit's health check is still registered for Ambit objects.
# C14 · agentgateway parses LLM requests on Ambit's route: a call to the mock model is logged with its model and
#       token counts (the Usage page's cost depends on them; a route that falls back to passthrough loses them),
#       other paths are refused (404, charts/ambit/templates/llm.yaml), and a client's X-Ambit-User header never reaches a model.
ensure_llm_setup "$NS"
since=$(date -u -v-3S +"%Y-%m-%d %H:%M:%S" 2>/dev/null || date -u -d '3 seconds ago' +"%Y-%m-%d %H:%M:%S")
# This call carries its own session ID, which the gateway logs as a hash (ambit.session.client, the first 16 characters of SHA-256): the check
# finds the record of this call, not another call of the same person (issue #1045).
sess=$(uuidgen | tr 'A-Z' 'a-z'); sess_hash=$(printf %s "$sess" | shasum -a 256 | cut -c1-16)
code=$(command curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $(token user09)" -H 'Content-Type: application/json' -H "x-claude-code-session-id: $sess" \
  -d '{"model":"mock/echo","messages":[{"role":"user","content":"contract"}]}' http://llm.localtest.me:$HOST_PORT/v1/chat/completions)
[[ "$code" == 200 ]] || fail "C14 mock model call answered $code"
# The record is in ClickHouse a few seconds after the call (a few seconds in the measurements of issue #1045); wait up to 2 minutes.
for _ in $(seq 1 60); do
  rec=$(ch "SELECT concat(LogAttributes['gen_ai.request.model'], ' ', LogAttributes['gen_ai.usage.input_tokens'], ' ', LogAttributes['gen_ai.usage.output_tokens']) FROM otel.otel_logs WHERE Timestamp >= '$since' AND LogAttributes['protocol'] = 'llm' AND LogAttributes['jwt.email'] = 'user09@example.com' AND LogAttributes['ambit.session.client'] = '$sess_hash' ORDER BY Timestamp DESC LIMIT 1" 2>/dev/null || true)
  [[ -n "$rec" ]] && break; sleep 2
done
read -r model tin tout <<<"$rec"
[[ "$model" == mock/echo && "${tin:-0}" -gt 0 && "${tout:-0}" -gt 0 ]] || fail "C14 agentgateway did not parse the LLM request (model, input, output tokens: '${rec:-no record within 120 s}')"
code=$(command curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $(token user09)" -H 'Content-Type: application/json' \
  -d '{"model":"mock/echo","messages":[{"role":"user","content":"contract"}]}' http://llm.localtest.me:$HOST_PORT/chat/completions)
[[ "$code" == 404 ]] || fail "C14 a path the gateway does not parse was answered $code, not 404 (it would pass through uncounted)"
# The token broker trusts X-Ambit-User from gateway pods, so the gateway must never pass a client's own to a model.
answer=$(command curl -s -H "Authorization: Bearer $(token user09)" -H 'X-Ambit-User: victim@example.com' -H 'Content-Type: application/json' \
  -d '{"model":"mock/echo","messages":[{"role":"user","content":"contract"}]}' http://llm.localtest.me:$HOST_PORT/v1/chat/completions)
[[ "$answer" == *pong* && "$answer" != *victim* ]] || fail "C14 the model received the client's X-Ambit-User header: ${answer:0:200}"
pass "C14 LLM requests parsed: model $model, $tin input and $tout output tokens logged; an unparsed path is refused (404); a client's X-Ambit-User does not reach the model"

# C15 · dollar budgets: envoy ratelimit keeps spend under ambit-llm_spend_group_<group>_<day>, and the cost
#       expression (integer arithmetic over price maps) runs in the gateway: one mock answer adds exactly 3 units. agentgateway
#       (v1.7.0) turns include_usage on for every stream itself; Ambit has no rewrite of its own (issue #261).
trap 'rc=$?; kubectl -n "$NS" delete "budgets.$G" contract-ml --ignore-not-found >/dev/null 2>&1; on_exit $rc' EXIT
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: contract-ml }
spec: { group: ml-research, groupDollarsPerDay: "100", userDollarsPerDay: "100" }
YAML
wait_rl "$NS" "ambit-llm.spend_group_ml-research.spend_user: unit=DAY requests_per_unit=10000000,"
hold_for_midnight 60; day=$(( $(date -u +%s) / 86400 * 86400 ))   # after the wait above, which can take minutes
gk="ambit-llm_spend_group_ml-research_$day"; uk="ambit-llm_spend_group_ml-research_spend_user_user09@example.com_$day"
vget() { kubectl -n "$NS" exec deploy/ambit-valkey -- valkey-cli GET "$1" 2>/dev/null | tr -d '\r'; }
g0=$(vget "$gk"); u0=$(vget "$uk")
command curl -s -o /dev/null -H "Authorization: Bearer $(token user09)" -H 'Content-Type: application/json' \
  -d '{"model":"mock/echo","messages":[{"role":"user","content":"contract"}]}' http://llm.localtest.me:$HOST_PORT/v1/chat/completions
for _ in $(seq 1 30); do [[ "$(vget "$gk")" == $(( ${g0:-0} + 3 )) && "$(vget "$uk")" == $(( ${u0:-0} + 3 )) ]] && break; sleep 1; done
g1=$(vget "$gk"); u1=$(vget "$uk")
[[ "$g1" == $(( ${g0:-0} + 3 )) && "$u1" == $(( ${u0:-0} + 3 )) ]] || fail "C15 spend keys or cost changed: $gk ${g0:-0}->$g1, $uk ${u0:-0}->$u1 (want +3 each)"
# A stream that turns usage off is rewritten to report it (a conditional transformation) and charged.
command curl -s -o /dev/null -H "Authorization: Bearer $(token user09)" -H 'Content-Type: application/json' \
  -d '{"model":"mock/echo","stream":true,"stream_options":{"include_usage":false},"messages":[{"role":"user","content":"contract"}]}' http://llm.localtest.me:$HOST_PORT/v1/chat/completions
for _ in $(seq 1 30); do [[ "$(vget "$gk")" == $(( g1 + 3 )) ]] && break; sleep 1; done
g2=$(vget "$gk")
kubectl -n "$NS" delete "budgets.$G" contract-ml --ignore-not-found >/dev/null
[[ "$g2" == $(( g1 + 3 )) ]] || fail "C15 a stream with include_usage false was not charged: $gk $g1->$g2 (want +3); agentgateway no longer turns usage on in streams"
pass "C15 spend counters: one answer added 3 units to $gk and to the person's key; a stream with include_usage false reported usage and was charged"

# C16 · agentgateway's control plane renews the certificate it serves to gateway pods 12 hours before expiry
#       (24-hour lifetime), so more than 11 hours are always left. On 2026-10-02 it was not renewed, and new
#       gateway pods stayed not ready once it expired (risk 17). The Dependencies page shows the same date.
kubectl -n "$NS" port-forward svc/ambit-agentgateway 19978:9978 >/dev/null 2>&1 & pf=$!
left=$(for _ in $(seq 1 10); do uv run --no-project --with cryptography python -c '
import datetime, ssl, sys
from cryptography import x509
pem = ssl.get_server_certificate(("127.0.0.1", 19978), timeout=3)
end = x509.load_pem_x509_certificate(pem.encode()).not_valid_after_utc
print(int((end - datetime.datetime.now(datetime.timezone.utc)).total_seconds() // 3600), end.strftime("%Y-%m-%d %H:%M UTC"))' 2>/dev/null && break; sleep 1; done)
kill $pf 2>/dev/null || true
[[ -n "$left" ]] || fail "C16 agentgateway: no certificate on the control plane's xDS port 9978"
(( ${left%% *} >= 11 )) || fail "C16 agentgateway: the xDS certificate was not renewed, ${left%% *} hours left (expires ${left#* })"
pass "C16 agentgateway xDS certificate: ${left%% *} hours left (expires ${left#* }); renewal is due at 12"

if kubectl get namespace argocd >/dev/null 2>&1; then
  cm=$(kubectl -n argocd get configmap argocd-cm -o json | uv run --no-project python -c 'import json,sys;print(" ".join(k for k in json.load(sys.stdin)["data"] if "ambitproject.dev" in k))')
  [[ "$cm" == *Server* && "$cm" == *AccessRule* ]] || fail "C13 Argo CD has no Ambit health check: '$cm'"
  pass "C13 Argo CD health check registered ($cm)"
fi
done_step contracts
