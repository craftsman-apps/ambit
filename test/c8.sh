# Shared by test/contracts.sh and test/stepc8.sh (an e2e step): C8 needs the test MCP servers and a kind cluster.
c8_check() {
  local A M out
  A=$(token user01); M=$(token user09)
# C8 · MCP tool names stay <server>_<tool>; an unknown server, an unknown tool and a tool a person may not use get one
#      answer (issue 949): HTTP 400, content-type application/json, JSON-RPC -32602 with the exact request id. A tool call
#      says "This tool is not available to you, or it does not 
#      exist. Ask your Ambit admin for access." (issue 1194), the other methods "unknown resource". Checked with
#      raw HTTP in one session per person, at the same id as a denied tool or prompt, comparing every response header
#      except Date and every body byte, for tools/call, prompts/get, resources/read, resources/subscribe and
#      resources/unsubscribe, on protocol versions 2024-11-05 and 2025-11-25.
#      An allowed call is not rewritten; a missing or invalid session id passes through unchanged.
#      One MCP version (docs/mcp-gateway.md, "MCP versions"): every way to declare a version outside the list gets HTTP
#      400 -32022 with the list, whatever the name; GET gets 405; subscriptions/listen is refused.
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
    st = r.status
    hdrs = {}
    for k, v in r.getheaders():
        hdrs.setdefault(k.lower(), []).append(v)
    c.close()
    return st, hdrs, data

def send(token, headers, body):
    return send_bytes(token, headers, json.dumps(body, separators=(",", ":")).encode())

def headers_without_date(h):
    return {k: v for k, v in h.items() if k != "date"}

def header(h, name):
    v = h.get(name, [])
    return v[-1] if v else ""

def open_session(token, pv):
    st, h, data = send(token, {}, {"jsonrpc": "2.0", "id": 1, "method": "initialize",
        "params": {"protocolVersion": pv, "capabilities": {}, "clientInfo": {"name": "contracts", "version": "1"}}})
    if st != 200 or "mcp-session-id" not in h:
        raise SystemExit(f"initialize {pv} answered HTTP {st}: {data[:200]!r}")
    sid = header(h, "mcp-session-id")
    send(token, {"Mcp-Session-Id": sid}, {"jsonrpc": "2.0", "method": "notifications/initialized"})
    return {"Mcp-Session-Id": sid}

TOOL_REFUSED = "This tool is not available to you, or it does not exist. Ask your Ambit admin for access."

def expected(rid, message):
    return json.dumps({"jsonrpc": "2.0", "id": rid, "error": {"code": -32602, "message": message}},
                      separators=(",", ":"), ensure_ascii=False).encode()

def check(label, res, rid, ref=None, message=TOOL_REFUSED):
    st, h, data = res
    want = expected(rid, message)
    if st != 400:
        raise SystemExit(f"{label}: HTTP {st}, want 400; body {data[:300]!r}")
    ct = header(h, "content-type").split(";")[0].strip().lower()
    if ct != "application/json":
        raise SystemExit(f"{label}: content-type {h.get('content-type')!r}, want application/json")
    if h.get("content-length") != [str(len(data))]:
        raise SystemExit(f"{label}: content-length {h.get('content-length')!r}, want {[str(len(data))]}")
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
    ct = header(h, "content-type").split(";")[0].strip().lower()
    if not ct.startswith(want_ct):
        raise SystemExit(f"{label}: content-type {h.get('content-type')!r}, want {want_ct}")
    return res

def legacy(token, hdrs, rid, method, params, label, ref=None):
    res = send(token, hdrs, {"jsonrpc": "2.0", "id": rid, "method": method, "params": params})
    return check(label, res, rid, ref, TOOL_REFUSED if method == "tools/call" else "unknown resource")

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

VERSIONS = ["2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"]

def request(method, token, headers, raw=None):
    # headers: a list, so that a header can be sent twice
    c = http.client.HTTPConnection(u.hostname, u.port, timeout=30)
    c.putrequest(method, u.path, skip_accept_encoding=True)
    for k, v in [("Authorization", "Bearer " + token), ("Content-Type", "application/json"), ("Accept", ACCEPT)] + headers:
        c.putheader(k, v)
    if raw is not None:
        c.putheader("Content-Length", str(len(raw)))
    c.endheaders(raw)
    r = c.getresponse()
    hdrs = {}
    for k, v in r.getheaders():
        hdrs.setdefault(k.lower(), []).append(v)
    # an open event stream never ends: read its body only when the answer has one
    data = b"" if header(hdrs, "content-type").startswith("text/event-stream") and method == "GET" else r.read()
    st = r.status
    c.close()
    return st, hdrs, data

def refused(res, rid, requested, label):
    st, h, data = res
    want = {"jsonrpc": "2.0", "id": rid, "error": {"code": -32022,
            "message": "Unsupported protocol version. This gateway speaks MCP 2025-11-25 and older.",
            "data": {"supported": VERSIONS, "requested": requested}}}
    if st != 400 or header(h, "content-type") != "application/json" or header(h, "x-ambit-refusal") != "mcp-version" or json.loads(data or b"null") != want:
        raise SystemExit(f"{label}: HTTP {st} {header(h, 'x-ambit-refusal')!r} {data[:400]!r}, want 400 {want}")

a = open_session(A, "2025-11-25")
m = open_session(M, "2025-11-25")
a_old = open_session(A, "2024-11-05")

denied = {"name": "time_convert_time", "arguments": CONVERT}
ref = legacy(A, a, 41, "tools/call", denied, "denied tool")
# A served call stays as the server answered it: the response rule runs on every tools/call (on the public Gateway,
# test/stepfd.sh check 9 calls a tool).
raw_ok(M, m, {"jsonrpc": "2.0", "id": 42, "method": "tools/call",
              "params": {"name": "time_convert_time", "arguments": CONVERT}}, "allowed tool")
prompt_ref = legacy(A, a, 41, "prompts/get", {"name": "time_someprompt", "arguments": {}}, "denied prompt on a configured server")

legacy(A, a, 41, "tools/call", {"name": "everything_echo", "arguments": {}}, "denied server", ref=ref)
legacy(A, a, 41, "tools/call", {"name": "everything_nosuch", "arguments": {}}, "unknown tool on a fully denied server", ref=ref)
legacy(A, a, 41, "tools/call", {"name": "nosuchserver_x", "arguments": {}}, "unknown server", ref=ref)
legacy(A, a, 41, "tools/call", {"name": "nosuchname", "arguments": {}}, "unknown name without a delimiter", ref=ref)
legacy(A, a, 41, "tools/call", {"name": "time_nosuch", "arguments": {}}, "unknown tool on a server of the person", ref=ref)
legacy(M, m, 41, "tools/call", {"name": "time_nosuch", "arguments": {}}, "unknown tool of an allowed server", ref=ref)
legacy(M, m, 41, "tools/call", {"name": "nosuchserver_x", "arguments": {}}, "unknown server of an allowed person", ref=ref)
legacy(A, a, 41, "prompts/get", {"name": "nosuchserver_p", "arguments": {}}, "unknown prompt server", ref=prompt_ref)
legacy(A, a, 41, "resources/read", {"uri": "nosuchserver+x"}, "unknown resource server", ref=prompt_ref)
legacy(A, a, 41, "resources/subscribe", {"uri": "nosuchserver+x"}, "subscribe unknown resource server", ref=prompt_ref)
legacy(A, a, 41, "resources/unsubscribe", {"uri": "nosuchserver+x"}, "unsubscribe unknown resource server", ref=prompt_ref)
# Other name-resolving methods (issue 949, Opus L3): task methods and completion/complete.
legacy(A, a, 41, "tasks/get", {"taskId": "nosuchserver+x"}, "unknown task server", ref=prompt_ref)
legacy(A, a, 41, "completion/complete", {"ref": {"type": "ref/prompt", "name": "nosuchserver_p"}, "argument": {"name": "arg", "value": "v"}}, "unknown completion server", ref=prompt_ref)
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
# A request that declares a version outside the list is refused before any server, the same for every name.
real_params = real_call["params"]
for version in ("1999-01-01", "2099-01-01", "2026-07-28", "unknown service nosuchserver", ""):
    refused(send(A, {**a, "MCP-Protocol-Version": version}, real_call), 41, version, f"header {version!r}")
    refused(send(A, {**a, "MCP-Protocol-Version": version}, unknown_call), 41, version, f"header {version!r}, unknown server")
# The newest version as a client sends it: header and _meta; also when only _meta declares it; also when the header differs.
def modern(method, params):
    return {"jsonrpc": "2.0", "id": "req-9", "method": method, "params": {**params, "_meta": META}}
for method, params in (("server/discover", {}), ("tools/call", real_params), ("subscriptions/listen", {"notifications": {}})):
    refused(send(M, {"MCP-Protocol-Version": PV, "MCP-Method": method}, modern(method, params)), "req-9", PV, f"{PV} {method}")
    refused(send(M, {}, modern(method, params)), "req-9", PV, f"{method}, version in _meta only")
    refused(send(M, {"MCP-Protocol-Version": PV}, {"jsonrpc": "2.0", "id": "req-9", "method": method, "params": params}), "req-9", PV, f"{method}, version in the header only")
# server/discover is refused in every version (issue 1196): no version declared, or an older one.
discover = {"jsonrpc": "2.0", "id": "req-9", "method": "server/discover", "params": {}}
for headers, requested in (({}, ""), (m, ""), ({**m, "MCP-Protocol-Version": "2025-11-25"}, "2025-11-25")):
    refused(send(M, headers, discover), "req-9", requested, f"server/discover, {requested or 'no version'}")
# The id comes back as sent; a notification and a DELETE have none.
for rid in (0, LARGE_ID):
    refused(send(M, {"MCP-Protocol-Version": PV}, {**real_call, "id": rid}), rid, PV, f"id {rid}")
refused(send(M, {**m, "MCP-Protocol-Version": PV}, {"jsonrpc": "2.0", "method": "notifications/initialized"}), None, PV, "notification")
refused(request("DELETE", M, [("MCP-Protocol-Version", PV), ("Mcp-Session-Id", m["Mcp-Session-Id"])]), None, PV, "DELETE")
# initialize that proposes a newer version, without the header.
for version in (PV, "2099-01-01"):
    refused(send(M, {}, {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": version, "capabilities": {}, "clientInfo": {"name": "contracts", "version": "1"}}}), 1, version, f"initialize {version}")
# A repeated header is in no list.
body = json.dumps(real_call).encode()
st, h, data = request("POST", M, [("Mcp-Session-Id", m["Mcp-Session-Id"]), ("MCP-Protocol-Version", "2025-11-25"), ("MCP-Protocol-Version", "2025-11-25")], body)
if st != 400 or header(h, "x-ambit-refusal") != "mcp-version":
    raise SystemExit(f"repeated header: HTTP {st} {data[:300]!r}")
# Every version of the list is served, with the header; without it too (all the calls above).
for version in VERSIONS:
    session = open_session(M, version)
    raw_ok(M, {**session, "MCP-Protocol-Version": version}, {"jsonrpc": "2.0", "id": 42, "method": "tools/list"}, f"version {version} in the header")
# An initialize of an older unknown version is negotiated, not refused.
st, h, data = send(M, {}, {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2024-10-07", "capabilities": {}, "clientInfo": {"name": "contracts", "version": "1"}}})
if st != 200:
    raise SystemExit(f"initialize 2024-10-07 is not negotiated: HTTP {st} {data[:300]!r}")
# The header names a version of the list and _meta a newer one: the gateway refuses the mismatch (-32020).
st, h, data = send(M, {**m, "MCP-Protocol-Version": "2025-11-25"}, modern("tools/call", real_params))
if st != 400 or (json.loads(data).get("error") or {}).get("code") != -32020:
    raise SystemExit(f"header 2025-11-25, _meta {PV}: HTTP {st} {data[:300]!r}, want 400 -32020")
# A body that is not JSON keeps the gateway's own answer (no error of the version rule).
st, h, data = request("POST", M, [("Mcp-Session-Id", m["Mcp-Session-Id"])], b"not json")
if not 400 <= st < 500 or "x-ambit-refusal" in h:
    raise SystemExit(f"a body that is not JSON: HTTP {st} {h} {data[:300]!r}")
# No event stream: GET on the MCP path, and subscriptions/listen in a version of the list.
for path in (u.path, u.path + "/", u.path + "/x"):
    saved, u = u, u._replace(path=path)
    st, h, data = request("GET", M, [("Mcp-Session-Id", m["Mcp-Session-Id"]), ("MCP-Protocol-Version", "2025-11-25")])
    u = saved
    if st != 405 or header(h, "allow") != "POST, DELETE" or header(h, "x-ambit-refusal") != "event-stream":
        raise SystemExit(f"GET {path}: HTTP {st} {h} {data[:300]!r}, want 405")
for headers in (m, {**m, "MCP-Protocol-Version": "2025-11-25"}):
    st, h, data = send(M, headers, {"jsonrpc": "2.0", "id": 7, "method": "subscriptions/listen", "params": {"notifications": {"toolsListChanged": True}}})
    if st != 400 or header(h, "x-ambit-refusal") != "event-stream" or (json.loads(data).get("error") or {}).get("code") != -32601:
        raise SystemExit(f"subscriptions/listen: HTTP {st} {data[:300]!r}, want 400 -32601")
# A DELETE of a session in a version of the list still works.
st, h, data = request("DELETE", M, [("Mcp-Session-Id", m["Mcp-Session-Id"])])
if not 200 <= st < 300:
    raise SystemExit(f"DELETE of a session: HTTP {st} {data[:300]!r}")
print("ok")
PY
) || fail "C8 $out"
kubectl -n "$NS" delete -f test/protection/objects.yaml --ignore-not-found >/dev/null 2>&1 || true
}
