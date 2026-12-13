"""evidence.export.otlp, tested with the chart's own collector config in its pinned image (no cluster; needs Docker, helm, uv).

Only these change from what `helm template` renders: ClickHouse is swapped for a file exporter (the stand-in for ClickHouse), the
OTLP input is HTTP, and the export endpoint points to a test receiver on this host. The receiver is Python (HTTPS, decodes the
protobuf, checks headers; can be slow or stopped). One smoke test uses a collector as receiver over gRPC.
Never sends anything to an address outside this machine.
"""
import gzip, json, os, re, socket, ssl, subprocess, sys, tempfile, threading, time, urllib.request, datetime
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
import yaml
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from cryptography.x509.oid import NameOID
from google.protobuf.json_format import MessageToDict
from opentelemetry.proto.collector.logs.v1 import logs_service_pb2 as pb

ROOT = Path(__file__).resolve().parent.parent
W = Path(tempfile.mkdtemp()); os.chmod(W, 0o777)
HOST = "host.docker.internal"
TOKEN = "tok-9f3a7c1e5b-secret"
containers, servers = [], []
post_why = []  # why each post that was not answered with 200 failed: "HTTP 503", or the name of the exception (a timeout)

subprocess.run(["docker", "rm", "-f"] + [f"ambit-export-{n}" for n in ("1", "2", "3", "4", "4a", "4b", "5", "6", "recv", "grpc")], capture_output=True)  # left over from a run that stopped
def fail(m): print("FAIL collector-export:", m); cleanup(); sys.exit(1)
def check(c, m):
    if not c: fail(m)
def port():
    s = socket.socket(); s.bind(("127.0.0.1", 0)); p = s.getsockname()[1]; s.close(); return p
def cleanup():
    for c in containers: subprocess.run(["docker", "rm", "-f", c], capture_output=True)
    for s in servers: s.stop()
def sh(*a, **k): return subprocess.run(a, check=True, capture_output=True, text=True, **k).stdout

# ---- certificates: a CA, a server certificate for this host name, and a certificate from another CA (the bad one)
def make_ca(cn):
    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, cn)])
    now = datetime.datetime.now(datetime.timezone.utc)
    cert = (x509.CertificateBuilder().subject_name(name).issuer_name(name).public_key(key.public_key()).serial_number(x509.random_serial_number())
            .not_valid_before(now - datetime.timedelta(days=1)).not_valid_after(now + datetime.timedelta(days=2))
            .add_extension(x509.BasicConstraints(ca=True, path_length=None), True).sign(key, hashes.SHA256()))
    return key, cert
def make_leaf(ca_key, ca_cert):
    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    now = datetime.datetime.now(datetime.timezone.utc)
    cert = (x509.CertificateBuilder().subject_name(x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, HOST)])).issuer_name(ca_cert.subject)
            .public_key(key.public_key()).serial_number(x509.random_serial_number())
            .not_valid_before(now - datetime.timedelta(days=1)).not_valid_after(now + datetime.timedelta(days=2))
            .add_extension(x509.SubjectAlternativeName([x509.DNSName(HOST)]), False).sign(ca_key, hashes.SHA256()))
    return key, cert
def write_pem(path, key, cert):
    path.write_bytes(cert.public_bytes(serialization.Encoding.PEM))
    if key is not None:
        path.with_suffix(".key").write_bytes(key.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.TraditionalOpenSSL, serialization.NoEncryption()))
ca_key, ca_cert = make_ca("test ca"); other_key, other_cert = make_ca("another ca")
good_key, good_cert = make_leaf(ca_key, ca_cert); bad_key, bad_cert = make_leaf(other_key, other_cert)
write_pem(W / "ca.crt", None, ca_cert); write_pem(W / "good.crt", good_key, good_cert); write_pem(W / "bad.crt", bad_key, bad_cert)
os.chmod(W / "ca.crt", 0o644)

# ---- the test receiver
class Receiver:
    def __init__(self, cert, delay=0.0, token=None):
        self.got, self.headers, self.delay, self.port, self.refused = [], [], delay, port(), 0  # token: answer 401 to any other Authorization header
        outer = self
        class H(BaseHTTPRequestHandler):
            def log_message(self, *a): pass
            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
                if self.headers.get("Content-Encoding") == "gzip": body = gzip.decompress(body)
                time.sleep(outer.delay)
                if token is not None and self.headers.get("Authorization") != token:
                    outer.refused += 1; self.send_response(401); self.send_header("Content-Length", "0"); self.end_headers(); return
                m = pb.ExportLogsServiceRequest(); m.ParseFromString(body)
                outer.got.append(MessageToDict(m)); outer.headers.append(dict(self.headers))
                self.send_response(200); self.send_header("Content-Type", "application/x-protobuf"); self.send_header("Content-Length", "0"); self.end_headers()
        self.srv = ThreadingHTTPServer(("0.0.0.0", self.port), H); self.srv.daemon_threads = True
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER); ctx.load_cert_chain(W / f"{cert}.crt", W / f"{cert}.key")
        self.srv.socket = ctx.wrap_socket(self.srv.socket, server_side=True)
        threading.Thread(target=self.srv.serve_forever, daemon=True).start(); servers.append(self)
    def stop(self):
        try: self.srv.shutdown(); self.srv.server_close()
        except Exception: pass
    def records(self):
        out = []
        for req in list(self.got):
            for rl in req.get("resourceLogs", []):
                for sl in rl.get("scopeLogs", []):
                    for r in sl.get("logRecords", []):
                        out.append((rl, sl, r))
        return out

# ---- the chart's config
def render(*sets):
    a = ["helm", "template", "ambit", str(ROOT / "charts/ambit"), "-n", "ambit-system", "-f", str(ROOT / "charts/ambit/values-kind.yaml"), "--set", "evidence.enabled=true"]
    for s in sets: a += ["--set", s]
    docs = [d for d in yaml.safe_load_all(sh(*a)) if d]
    cm = [d for d in docs if d["kind"] == "ConfigMap" and d["metadata"]["name"] == "ambit-otel-collector"][0]
    dep = [d for d in docs if d["kind"] == "Deployment" and d["metadata"]["name"] == "ambit-otel-collector"][0]
    return cm, dep, docs
EXPORT = ["evidence.export.otlp.enabled=true", "evidence.export.otlp.protocol=http", "evidence.export.otlp.headers[0].name=Authorization",
          "evidence.export.otlp.headers[0].secret=siem-token", "evidence.export.otlp.headers[0].key=header"]
def start_sender(name, rport, extra=(), ca=True, memory=None, export=True, header=True, ca_file=None, ready=True):
    sets = (EXPORT + [f"evidence.export.otlp.endpoint=https://{HOST}:{rport}"] if export else []) + list(extra)
    if ca and export: sets.append("evidence.export.otlp.tls.caSecret=siem-ca")
    cm, dep, _ = render(*sets)
    c = yaml.safe_load(cm["data"]["config.yaml"])
    c["exporters"]["file/ch"] = {"path": "/w/ch.jsonl", "flush_interval": "200ms"}; del c["exporters"]["clickhouse"]
    c["receivers"]["otlp"]["protocols"] = {"http": {"endpoint": "0.0.0.0:4318"}}
    pl = c["service"]["pipelines"]; pl["logs"]["exporters"] = ["file/ch" if e == "clickhouse" else e for e in pl["logs"]["exporters"]]
    memory = memory or dep["spec"]["template"]["spec"]["containers"][0]["resources"]["limits"]["memory"].replace("Mi", "m")  # the limit the chart sets
    d = W / name; d.mkdir(); os.chmod(d, 0o777)
    (d / "config.yaml").write_text(yaml.safe_dump(c)); (d / "ch.jsonl").write_text(""); os.chmod(d / "ch.jsonl", 0o666)
    p_in, p_m = port(), port()
    args = ["docker", "run", "-d", "--name", name, "--memory", memory, "--memory-swap", memory, "--add-host", f"{HOST}:host-gateway", "--user", f"{os.getuid()}:{os.getgid()}",
            "-p", f"127.0.0.1:{p_in}:4318", "-p", f"127.0.0.1:{p_m}:8888", "-v", f"{d}:/w"]
    if header: args += ["-e", f"AMBIT_EXPORT_HEADER_0={TOKEN}"]  # without it: a header Secret that does not exist (the chart marks it optional, so the variable is not set)
    if ca: args += ["-v", f"{ca_file or W/'ca.crt'}:/etc/ambit/export-ca/ca.crt:ro"]
    sh(*args, dep["spec"]["template"]["spec"]["containers"][0]["image"], "--config=/w/config.yaml"); containers.append(name)
    if not ready: return types_ns(name=name, inp=p_in, metrics=p_m, ch=d / "ch.jsonl", cm=cm)
    empty = urllib.request.Request(f"http://127.0.0.1:{p_in}/v1/logs", data=b'{"resourceLogs":[]}', headers={"Content-Type": "application/json"})
    for _ in range(80):
        try:
            if urllib.request.urlopen(empty, timeout=5).status == 200: break
        except Exception: time.sleep(0.5)
    else: fail(f"{name}: the collector did not become ready: " + subprocess.run(["docker", "logs", name], capture_output=True, text=True).stderr[-800:])
    return types_ns(name=name, inp=p_in, metrics=p_m, ch=d / "ch.jsonl", cm=cm)
class types_ns:
    def __init__(self, **k): self.__dict__.update(k)

def v(x):
    if isinstance(x, bool): return {"boolValue": x}
    if isinstance(x, int): return {"intValue": str(x)}
    if isinstance(x, float): return {"doubleValue": x}
    if isinstance(x, tuple): return {"bytesValue": x[1]}  # ("bytes", base64 text)
    if isinstance(x, dict): return {"kvlistValue": {"values": [{"key": "inner", "value": {"stringValue": x["map"]}}]}}
    if isinstance(x, list): return {"arrayValue": {"values": [v(i) for i in x]}}
    return {"stringValue": x}
def kv(d): return [{"key": k, "value": v(x)} for k, x in d.items()]
def batch(recs, res=None, scope=None):
    return {"resourceLogs": [{"resource": {"attributes": kv(res or {})}, "scopeLogs": [{"scope": {"name": "t", "attributes": kv(scope or {})},
            "logRecords": [{"timeUnixNano": str(time.time_ns()), "body": {"stringValue": b}, "attributes": kv(a)} for b, a in recs]}]}]}
def post(s, body):
    t = time.time()
    req = urllib.request.Request(f"http://127.0.0.1:{s.inp}/v1/logs", data=json.dumps(body).encode(), headers={"Content-Type": "application/json"})
    try: ok = urllib.request.urlopen(req, timeout=30).status == 200
    except Exception as e: ok = False; post_why.append(f"HTTP {e.code}" if hasattr(e, "code") else type(e).__name__)
    return ok, time.time() - t
def ch_count(s):
    n = 0
    for line in open(s.ch):
        try: batch_ = json.loads(line)
        except ValueError: continue  # the exporter is still writing this line
        for rl in batch_["resourceLogs"]:
            for sl in rl["scopeLogs"]: n += len(sl.get("logRecords", []))
    return n
def wait(f, secs=40):
    for _ in range(secs * 4):
        if f(): return True
        time.sleep(0.25)
    return False
def metric(s, prefix, label=None):
    t = urllib.request.urlopen(f"http://127.0.0.1:{s.metrics}/metrics", timeout=10).read().decode(); tot = 0.0
    for line in t.splitlines():
        if line.startswith(prefix) and (label is None or label in line): tot += float(line.rsplit(" ", 1)[1])
    return tot
def inspect(name, f): return sh("docker", "inspect", "-f", f, name).strip()
def logs(s): return subprocess.run(["docker", "logs", s.name], capture_output=True, text=True); 
def attrs(r): return {a["key"]: list(a["value"].values())[0] for a in r.get("attributes", [])}
def pv(x):
    """An AnyValue as MessageToDict shows it -> the python form of v(): a list, ("bytes", text), {"map": ...} or a scalar."""
    (k, y), = x.items()
    if k == "arrayValue": return [pv(i) for i in y.get("values", [])]
    if k == "kvlistValue": return {"map": y["values"][0]["value"]["stringValue"]}
    if k == "bytesValue": return ("bytes", y)
    if k == "intValue": return int(y)
    return y
def typed(r): return {a["key"]: pv(a["value"]) for a in r.get("attributes", []) if a["value"]}
def post_pb(s, msg):
    req = urllib.request.Request(f"http://127.0.0.1:{s.inp}/v1/logs", data=msg.SerializeToString(), headers={"Content-Type": "application/x-protobuf"})
    return urllib.request.urlopen(req, timeout=30).status == 200

# ---- 0. The list in the chart and the list in the docs are the same
fields = yaml.safe_load((ROOT / "charts/ambit/files/otel-export-fields.yaml").read_text())
allow = set(fields["attributes"]); res_allow = set(fields["resource"])
doc = (ROOT / "docs/audit.md").read_text()
sec = doc.split("### The fields that are sent", 1)[1].split("\n### ", 1)[0]
documented = set(re.findall(r"^\| `([A-Za-z0-9_.]+)` \|", sec, re.M))
check(documented == allow | res_allow, f"docs/audit.md and files/otel-export-fields.yaml differ: only in docs {sorted(documented - allow - res_allow)}, only in the chart {sorted((allow | res_allow) - documented)}")
check(not any(re.search(r"prompt|completion|argument|result|comment|error|url\.|routeReason|key_prefix|captur", k) for k in allow - {"mcp.error.code", "ambit.promptGuard"}), "a content-like name is in the allow-list")
print("ok the allow-list is the same in the chart and in docs/audit.md:", len(allow), "attributes,", len(res_allow), "resource attributes")

CALL = {"ambit.session.client": "7f1c2b3a-1111-4222-8333-444455556666", "ambit.session.mcp": "mcp-session-AbC-123", "ambit.request_bytes": "42", "jwt.email": "ana@example.com",
        "mcp.target": "crm", "gen_ai.tool.name": "get_customer", "route": "mcp/crm", "ambit.call_id": "c_1", "http.response.status_code": "200", "ambit.identity": "key"}
FAKE = {"llm.prompt": "PROMPT-TEXT-1", "llm.completion": "ANSWER-TEXT-2", "mcp.tool.arguments": "ARGS-TEXT-3", "mcp.tool.result": "RESULT-TEXT-4",
        "x.secret": "SECRET-TEXT-5", "ambit.capture": "yes", "ambit.capture.window": "cw-1", "error": "ERROR-TEXT-6", "url.path": "/PATH-TEXT-7"}
BAD = ["EMPTY-RES-13", "EMPTY-SCOPE-14", "EMPTY-SCOPE-15", "NESTED-SECRET-12", "PROMPT-TEXT-1", "ANSWER-TEXT-2", "ARGS-TEXT-3", "RESULT-TEXT-4", "SECRET-TEXT-5", "ERROR-TEXT-6", "PATH-TEXT-7", "RES-SECRET-8", "SCOPE-SECRET-9", "BODY-SECRET-10", "ambit.capture", "ambit.capture.window"]

# ---- 1. allow-list at every level, sessions, header, TLS with the CA; ClickHouse keeps everything
r1 = Receiver("good"); s1 = start_sender("ambit-export-1", r1.port)
cfg = s1.cm["data"]["config.yaml"]; check(TOKEN not in cfg and "tok-" not in cfg, "the header value is in the ConfigMap")
check("${env:AMBIT_EXPORT_HEADER_0}" in cfg, "the header is not read from the environment")
recs = [("BODY-SECRET-10", {**CALL, **FAKE, "jwt.sub": {"map": "NESTED-SECRET-12"}}), ("", {"ambit.kind": "refusal", "ambit.refusal.area": "key-create", "ambit.actor": "root@example.com", "ambit.app.comment": "COMMENT-TEXT-11"})]
body1 = batch(recs, res={"service.name": "gw", "x.res.secret": "RES-SECRET-8"}, scope={"x.scope.secret": "SCOPE-SECRET-9"})
# a resource with no record, and a scope with no record, that hold unlisted attributes
body1["resourceLogs"].append({"resource": {"attributes": kv({"x.empty.res": "EMPTY-RES-13"})}, "scopeLogs": [{"scope": {"name": "e", "attributes": kv({"x.empty.scope": "EMPTY-SCOPE-14"})}, "logRecords": []}]})
body1["resourceLogs"][0]["scopeLogs"].append({"scope": {"name": "e2", "attributes": kv({"x.empty.scope2": "EMPTY-SCOPE-15"})}, "logRecords": []})
ok, _ = post(s1, body1); check(ok, "ingest refused")
check(wait(lambda: len(r1.records()) >= 2), f"the receiver got {len(r1.records())} of 2 records; collector log: {logs(s1).stderr[-600:]}")
check(wait(lambda: ch_count(s1) >= 2), "ClickHouse stand-in did not get the records")
raw = json.dumps(r1.got); BAD.append("COMMENT-TEXT-11")
for t in BAD: check(t not in raw, f"{t!r} reached the receiver")
rl, sl, r = [x for x in r1.records() if attrs(x[2]).get("jwt.email")][0]
a = attrs(r); h = lambda s: __import__("hashlib").sha256(s.encode()).hexdigest()[:16]
check(a["ambit.session.client"] == h(CALL["ambit.session.client"]) and re.fullmatch("[0-9a-f]{16}", a["ambit.session.client"]), f"session.client {a}")
check(a["ambit.session.mcp"] == h("mcp-session-AbC-123") and a["ambit.request_bytes"] == "42", a)
check({k: a[k] for k in CALL if k not in ("ambit.session.client", "ambit.session.mcp")} == {k: x for k, x in CALL.items() if k not in ("ambit.session.client", "ambit.session.mcp")}, f"the fields of the list arrive: {a}")
check(not (set(a) - allow), f"an attribute that is not on the list arrived: {set(a) - allow}")
check(rl["resource"].get("attributes") == [{"key": "service.name", "value": {"stringValue": "gw"}}], rl["resource"])
check("attributes" not in sl["scope"], f"scope attributes arrived: {sl['scope']}")
check(r.get("body", {}).get("stringValue", "") == "", f"the body arrived: {r.get('body')}")
rr = [attrs(x[2]) for x in r1.records() if attrs(x[2]).get("ambit.kind") == "refusal"][0]
check(rr == {"ambit.kind": "refusal", "ambit.refusal.area": "key-create", "ambit.actor": "root@example.com"}, f"refusal record {rr}")
lines = open(s1.ch).read()
for t in ["PROMPT-TEXT-1", "ANSWER-TEXT-2", "ARGS-TEXT-3", "RESULT-TEXT-4", "SECRET-TEXT-5", "RES-SECRET-8", "SCOPE-SECRET-9", "BODY-SECRET-10", "COMMENT-TEXT-11", "NESTED-SECRET-12", "ambit.capture", "ambit.capture.window"]:
    check(t in lines, f"{t!r} is not in the ClickHouse copy")
check(all(hd.get("Authorization") == TOKEN for hd in r1.headers), f"the header: {[hd.get('Authorization') for hd in r1.headers]}")
lg = logs(s1); check(TOKEN not in lg.stdout + lg.stderr, "the header value is in the collector log")
print("ok allow-list at every level, session fields, header from the environment, TLS with the CA; ClickHouse copy is complete")

# ---- 1b. A value under an allowed name is a string, a number or a boolean (#779). A list stays only under a list field and only of strings.
G = ("bytes", "aGVsbG8gc2VjcmV0")  # "hello secret"
CASES = [  # (record id, attributes sent, attributes expected at the receiver, besides ambit.call_id)
    ("a1", {"jwt.sub": [{"map": "MAP-IN-LIST-1"}], "ambit.key_id": G, "ambit.agent": ["x", "y"], "mcp.target": [["nested"]], "route": {"map": "MAP-2"}}, {}),
    ("a2", {"jwt.groups": ["g1", "g2"], "ambit.promptGuard": ["request:regex:reject"], "jwt.email": "ana@example.com"},
            {"jwt.groups": ["g1", "g2"], "ambit.promptGuard": ["request:regex:reject"], "jwt.email": "ana@example.com"}),
    ("a3", {"jwt.groups": [{"map": "MAP-IN-LIST-3"}], "ambit.promptGuard": [1, 2], "http.status": 200, "ambit.wouldRefuse": True, "duration": 1.5},
            {"http.status": 200, "ambit.wouldRefuse": True, "duration": 1.5}),
    ("a4", {"jwt.groups": [G, "g"], "ambit.promptGuard": [["a"]]}, {"jwt.groups": [G[1], "g"]}),  # bytes in a list: the receiver gets text, never bytes
    ("a5", {"jwt.groups": [], "ambit.router": "", "jwt.sub": 7, "ambit.limit": False}, {"jwt.groups": [], "ambit.router": "", "jwt.sub": 7, "ambit.limit": False}),
    ("a6", {"jwt.groups": "[\"g1\"]", "ambit.promptGuard": ["quote\" and \\ and é"], "ambit.agent": G}, {"jwt.groups": "[\"g1\"]", "ambit.promptGuard": ["quote\" and \\ and é"]}),
    ("a7", {"jwt.groups": [1], "ambit.promptGuard": [True], "ambit.limit_group": [G]}, {}),
]
ok, _ = post(s1, batch([("", {"ambit.call_id": cid, **a}) for cid, a, _ in CASES])); check(ok, "ingest refused (value types)")
check(wait(lambda: len([x for x in r1.records() if attrs(x[2]).get("ambit.call_id") in {c[0] for c in CASES}]) >= len(CASES)), "the receiver did not get the value type records")
got1b = {attrs(x[2])["ambit.call_id"]: typed(x[2]) for x in r1.records() if attrs(x[2]).get("ambit.call_id") in {c[0] for c in CASES}}
for cid, sent, want in CASES: check(got1b[cid] == {"ambit.call_id": cid, **want}, f"value types {cid}: sent {sent}, the receiver got {got1b[cid]}, wanted {want}")
check("MAP-IN-LIST-1" not in json.dumps(r1.got) and "MAP-IN-LIST-3" not in json.dumps(r1.got) and "MAP-2" not in json.dumps(r1.got), "a map under an allowed name reached the receiver")
check(wait(lambda: ch_count(s1) >= 2 + len(CASES)), "ClickHouse stand-in did not get the value type records")
chtxt = open(s1.ch).read()
check("MAP-IN-LIST-1" in chtxt and "MAP-IN-LIST-3" in chtxt and "MAP-2" in chtxt, "the ClickHouse copy lost a value that only the export removes")
print("ok values under an allowed name: scalars stay, a list of strings stays under a list field only, maps, bytes, other lists and numbers in lists are removed")

# ---- 1b2. A name that is listed twice (invalid OTLP, accepted by the collector): the checks read the first value, so the export removes all attributes
T0 = "1234567890123456789"
dup = {"resourceLogs": [{"resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "gw"}}, {"key": "service.name", "value": v({"map": "DUP-RES-1"})}]},
        "scopeLogs": [{"scope": {}, "logRecords": [{"timeUnixNano": T0, "attributes": [{"key": "ambit.key_id", "value": {"stringValue": "123456789012"}},
            {"key": "ambit.key_id", "value": v({"map": "DUP-ATTR-2"})}, {"key": "ambit.call_id", "value": {"stringValue": "dup-1"}}]}]}]}]}
ok, _ = post(s1, dup); check(ok, "ingest refused (duplicate names)")
check(wait(lambda: any(x[2].get("timeUnixNano") == T0 for x in r1.records())), "the receiver did not get the duplicate names record")
drl, dsl, dr = [x for x in r1.records() if x[2].get("timeUnixNano") == T0][0]
check("DUP-RES-1" not in json.dumps(r1.got) and "DUP-ATTR-2" not in json.dumps(r1.got), "a second value under a name that is listed twice reached the receiver")
check(not dr.get("attributes") and not drl["resource"].get("attributes"), f"a name that is listed twice: attributes arrived: {dr.get('attributes')} {drl['resource']}")
check(wait(lambda: "DUP-RES-1" in open(s1.ch).read() and "DUP-ATTR-2" in open(s1.ch).read()), "the ClickHouse copy lost the duplicate values")  # the file stand-in flushes every 200 ms: wait, do not read once
print("ok a name that is listed twice: the export removes all attributes of that record and resource, ClickHouse keeps them")

# ---- 1c. The top-level fields of a record (#778): the fields that arrive are the ones docs/audit.md lists. Every field of the OTLP messages
# is set to a value, so a field that the collector would pass and the filter does not clear shows up here (also after an image update).
sec2 = doc.split("### The other fields of a record", 1)[1].split("\n### ", 1)[0]
top_documented = set(re.findall(r"^\| `([a-z_]+)` \|", sec2, re.M))
check(top_documented, "docs/audit.md has no table of the other fields of a record")
from google.protobuf.descriptor import FieldDescriptor as FD
def fill(m):
    """Every field of m that is not a message and not a list gets a value that is not the default."""
    for f in m.DESCRIPTOR.fields:
        if f.is_repeated and f.message_type is None and f.type == FD.TYPE_STRING: getattr(m, f.name).append("TOP-" + f.name); continue  # a list of names
        if f.is_repeated and f.message_type is not None and f.name not in ("attributes", "scope_logs", "log_records"): fill(getattr(m, f.name).add()); continue  # for example the entity references of a resource
        if f.is_repeated or f.message_type is not None: continue
        if f.name == "trace_id": setattr(m, f.name, bytes(range(1, 17)))
        elif f.name == "span_id": setattr(m, f.name, bytes(range(1, 9)))
        elif f.type == FD.TYPE_STRING: setattr(m, f.name, "TOP-" + f.name)
        elif f.type == FD.TYPE_BYTES: setattr(m, f.name, b"TOP-" + f.name.encode())
        elif f.type == FD.TYPE_BOOL: setattr(m, f.name, True)
        elif f.type == FD.TYPE_ENUM: setattr(m, f.name, f.enum_type.values[-1].number if f.name != "severity_number" else 9)
        elif f.type == FD.TYPE_FIXED64: setattr(m, f.name, 1700000000000000000)
        else: setattr(m, f.name, 7)
    return m
top = pb.ExportLogsServiceRequest(); rl = top.resource_logs.add(); fill(rl); fill(rl.resource)
rl.resource.attributes.add(key="service.name").value.string_value = "gw"
sl = rl.scope_logs.add(); fill(sl); fill(sl.scope); lr = sl.log_records.add(); fill(lr)
lr.body.string_value = "TOP-BODY"; lr.attributes.add(key="ambit.call_id").value.string_value = "top-1"
check(post_pb(s1, top), "ingest refused (top-level fields)")
check(wait(lambda: any(attrs(x[2]).get("ambit.call_id") == "top-1" for x in r1.records())), "the receiver did not get the top-level fields record")
trl, tsl, tr = [x for x in r1.records() if attrs(x[2]).get("ambit.call_id") == "top-1"][0]
snake = lambda k: re.sub(r"[A-Z]", lambda m: "_" + m.group(0).lower(), k)
sent_top = {snake(k) for k in tr} - {"attributes", "body"}
check(sent_top == top_documented, f"the fields of a record that arrive ({sorted(sent_top)}) are not the ones docs/audit.md lists ({sorted(top_documented)}): only at the receiver {sorted(sent_top - top_documented)}, only in the docs {sorted(top_documented - sent_top)}")
check(tr.get("body", {}).get("stringValue", "") == "", f"the body arrived: {tr.get('body')}")
check({snake(k) for k in trl} == {"resource", "scope_logs"}, f"a field of the resource group arrived: {sorted(trl)}")
check({snake(k) for k in trl["resource"]} == {"attributes"}, f"a field of the resource arrived: {trl['resource']}")
check({snake(k) for k in tsl} == {"scope", "log_records"}, f"a field of the scope group arrived: {sorted(tsl)}")
check(tsl["scope"] == {}, f"a field of the scope arrived: {tsl['scope']}")
check("TOP-" not in json.dumps(trl), f"text of a top-level field arrived: {trl}")
check(wait(lambda: all(t in open(s1.ch).read() for t in ("TOP-severity_text", "TOP-event_name", "TOP-schema_url", "TOP-name", "TOP-version"))), "the ClickHouse copy lost a top-level field that only the export clears")
print("ok the top-level fields that arrive are the ones docs/audit.md lists:", ", ".join(sorted(top_documented)))

# ---- 2. TLS: a receiver with a bad certificate gets nothing; ClickHouse is not affected
rb = Receiver("bad"); s2 = start_sender("ambit-export-2", rb.port, extra=["evidence.export.otlp.timeout=2s", "evidence.export.otlp.retry.initialInterval=1s", "evidence.export.otlp.retry.maxInterval=1s", "evidence.export.otlp.retry.maxElapsedTime=3s"])
ok, _ = post(s2, batch([("", CALL)])); check(ok, "ingest refused")
check(wait(lambda: ch_count(s2) >= 1), "ClickHouse stand-in did not get the record")
check(wait(lambda: metric(s2, "otelcol_exporter_send_failed_log_records", "export") > 0, 30), "the failed send to the bad certificate is not counted")
check(not rb.records(), "records were sent to a receiver with a bad certificate")
rb.stop(); containers.remove("ambit-export-2"); subprocess.run(["docker", "rm", "-f", "ambit-export-2"], capture_output=True)
print("ok a receiver with a bad certificate gets nothing (insecure: false)")

# ---- 3. Dead receiver, 60 seconds
rd = Receiver("good"); s3 = start_sender("ambit-export-3", rd.port, extra=["evidence.export.otlp.timeout=3s"])
def run(s, secs, per_batch=50, size=300, gap=0.5):
    sent = acc = 0; lat = []; end = time.time() + secs; i = 0
    while time.time() < end:
        i += 1; ok, dt = post(s, batch([("", {**CALL, "ambit.call_id": f"c_{i}_{j}", "ambit.agent": "x" * size}) for j in range(per_batch)])); sent += per_batch; lat.append(dt)
        if ok: acc += per_batch
        time.sleep(gap)
    return sent, acc, sorted(lat)
sent0, acc0, lat0 = run(s3, 6); check(wait(lambda: len(rd.records()) >= acc0), "a healthy receiver got every record")
rd.stop(); t0 = inspect("ambit-export-3", "{{.State.StartedAt}}")
sent, acc, lat = run(s3, 60)
check(acc == sent, f"the collector refused {sent - acc} of {sent} records while the receiver was down")
check(wait(lambda: ch_count(s3) >= acc0 + acc), f"ClickHouse stand-in has {ch_count(s3)} of {acc0 + acc}")
check(inspect("ambit-export-3", "{{.State.StartedAt}}") == t0 and inspect("ambit-export-3", "{{.RestartCount}} {{.State.OOMKilled}}") == "0 false", "the collector restarted")
p95 = lambda l: l[int(len(l) * 0.95) - 1]
check(p95(lat) <= max(3 * p95(lat0), 0.25), f"calls were slowed: p95 {p95(lat):.3f}s with the receiver down, {p95(lat0):.3f}s before")
q, cap = metric(s3, "otelcol_exporter_queue_size", "export"), metric(s3, "otelcol_exporter_queue_capacity", "export")
check(0 < cap and q <= cap, f"queue {q} of {cap}")
check(all(set(attrs(x[2])) <= allow for x in rd.records()), "records before the stop")
print(f"ok receiver down for 60 s: {acc0 + acc} of {acc0 + acc} records in the ClickHouse copy, no restart, p95 {p95(lat)*1000:.0f} ms (before: {p95(lat0)*1000:.0f} ms), queue {q:.0f} of {cap:.0f} bytes")
subprocess.run(["docker", "rm", "-f", "ambit-export-3"], capture_output=True); containers.remove("ambit-export-3")

# ---- 4. Saturation: a slow receiver and more records than the export queue holds
def load(s):
    """About 60 MiB of records (1 KiB each) in 60 posts; returns (sent, accepted, peak memory in MiB)."""
    peak, stop = [0], threading.Event(); post_why.clear()
    def sample():
        while not stop.is_set():
            try:
                m = sh("docker", "stats", "--no-stream", "--format", "{{.MemUsage}}", s.name).split("/")[0].strip()
                n = float(re.match(r"[0-9.]+", m).group()) * {"KiB": 1 / 1024, "MiB": 1, "GiB": 1024}[re.search(r"[KMG]iB", m).group()]; peak[0] = max(peak[0], n)
            except Exception: pass
    threading.Thread(target=sample, daemon=True).start()
    sent = acc = 0
    for i in range(60):
        ok, _ = post(s, batch([("", {**CALL, "ambit.call_id": f"s_{i}_{j}", "ambit.agent": "y" * 1000}) for j in range(1000)])); sent += 1000; acc += 1000 if ok else 0
    time.sleep(3); stop.set()
    return sent, acc, peak[0]
s0 = start_sender("ambit-export-4a", 1, export=False)  # the same load without the export, to compare the memory
sent0, acc0, peak0 = load(s0)  # only for the comparison of the memory: not a check
subprocess.run(["docker", "rm", "-f", "ambit-export-4a"], capture_output=True); containers.remove("ambit-export-4a")
for qb, nm in ((None, "ambit-export-4"),):  # the default queue, which is also the largest the schema allows (8 MiB)
    rs = Receiver("good", delay=60); s4 = start_sender(nm, rs.port, extra=["evidence.export.otlp.timeout=2s"] + ([f"evidence.export.otlp.queueBytes={qb}"] if qb else []))
    sent, acc, peak = load(s4)
    check(wait(lambda: ch_count(s4) >= acc, 60), f"ClickHouse stand-in has {ch_count(s4)} of {acc} accepted records (queue {qb})")
    dropped = metric(s4, "otelcol_exporter_enqueue_failed_log_records", "export")
    q, cap = metric(s4, "otelcol_exporter_queue_size", "export"), metric(s4, "otelcol_exporter_queue_capacity", "export")
    check(0 < dropped < acc, f"the export must drop and count when saturated, and not everything: dropped {dropped} of {acc}")
    check(q <= cap, f"queue {q} of {cap}")
    refused_by = {"receiver": metric(s4, "otelcol_receiver_refused_log_records", 'receiver="otlp"'), "main limiter": metric(s4, "otelcol_processor_memory_limiter_refused_log_records", 'processor="memory_limiter"'),
                  "export limiter": metric(s4, "otelcol_processor_memory_limiter_refused_log_records", 'processor="memory_limiter/export"')}
    check(acc == sent, f"the collector did not accept {sent - acc} records while the export was saturated (queue {qb or 'default'}); the posts failed with {sorted(set(post_why))}; "
          f"refused records counted by {refused_by}; peak memory {peak:.0f} MiB; collector log: {logs(s4).stderr[-1500:]}")
    check('otelcol_receiver_refused_log_records{receiver="otlp",transport="http"} 0' in urllib.request.urlopen(f"http://127.0.0.1:{s4.metrics}/metrics", timeout=10).read().decode(), "the main memory_limiter refused records (the receiver counts them)")
    check(inspect(nm, "{{.RestartCount}} {{.State.OOMKilled}}") == "0 false", "the collector restarted or was killed")
    check(peak < 512, f"peak memory {peak:.0f} MiB")
    print(f"ok saturation (queue {qb or 'default'}): {acc} of {sent} accepted, all {ch_count(s4)} in the ClickHouse copy, {dropped:.0f} export records dropped and counted, queue {q:.0f} of {cap:.0f} bytes, peak memory {peak:.0f} MiB of 512 (without the export: {peak0:.0f} MiB), the main memory_limiter refused none, no restart")
    rs.stop(); subprocess.run(["docker", "rm", "-f", nm], capture_output=True); containers.remove(nm)

# ---- 4b. A bad export setting must not stop the path to ClickHouse (#777)
# A header Secret that does not exist: the chart marks the variable optional, so the pod starts without it (here: the variable is not set).
# The receiver refuses the empty header, the export fails and is counted, and ClickHouse gets every record.
rh = Receiver("good", token=TOKEN); s6 = start_sender("ambit-export-5", rh.port, header=False, extra=["evidence.export.otlp.timeout=2s", "evidence.export.otlp.retry.initialInterval=1s", "evidence.export.otlp.retry.maxInterval=1s", "evidence.export.otlp.retry.maxElapsedTime=3s"])
ok, _ = post(s6, batch([("", {**CALL, "ambit.call_id": "nohdr-1"}), ("", {**CALL, "ambit.call_id": "nohdr-2"})])); check(ok, "ingest refused (no header Secret)")
check(wait(lambda: ch_count(s6) >= 2), "ClickHouse stand-in did not get the records while the header Secret is missing")
check(wait(lambda: rh.refused >= 1 and metric(s6, "otelcol_exporter_send_failed_log_records", "export") > 0, 30), f"the refused export is not counted (receiver refused {rh.refused})")
check(not rh.records(), "the receiver kept records that came without its token")
check(inspect("ambit-export-5", "{{.State.Status}} {{.RestartCount}}") == "running 0", "the collector stopped or restarted without the header Secret")
print("ok a missing header Secret: the collector runs, ClickHouse has the records, the refused export is counted (otelcol_exporter_send_failed_log_records)")
rh.stop(); subprocess.run(["docker", "rm", "-f", "ambit-export-5"], capture_output=True); containers.remove("ambit-export-5")
# A CA file that is not valid PEM (or a CA Secret that does not exist: no file): the collector cannot start the export, and it does not start
# at all, so the path to ClickHouse stops too. The collector has no setting that skips one failed exporter. This check documents that limit
# (docs/audit.md says it); if a later collector starts without the export, it fails, and the docs and the chart check can change.
(W / "bad-ca.crt").write_text("this is not a PEM file\n"); os.chmod(W / "bad-ca.crt", 0o644)
start_sender("ambit-export-6", 1, ca_file=W / "bad-ca.crt", ready=False)
check(wait(lambda: inspect("ambit-export-6", "{{.State.Status}}") == "exited", 40), "the collector with a CA file that is not PEM still runs: update docs/audit.md (the failure mode is gone)")
check(inspect("ambit-export-6", "{{.State.ExitCode}}") != "0" and "otlphttp/export" in logs(types_ns(name="ambit-export-6")).stderr, "the collector with a bad CA file did not stop with an error about the export")
print("ok a CA file that is not valid PEM stops the collector at start (the limit that docs/audit.md names)")
subprocess.run(["docker", "rm", "-f", "ambit-export-6"], capture_output=True); containers.remove("ambit-export-6")

# ---- 5. gRPC smoke test: a collector as the receiver
RC = {"receivers": {"otlp": {"protocols": {"grpc": {"endpoint": "0.0.0.0:4317"}}}}, "exporters": {"file": {"path": "/w/recv.jsonl", "flush_interval": "200ms"}},
      "service": {"telemetry": {"metrics": {"level": "none"}}, "pipelines": {"logs": {"receivers": ["otlp"], "exporters": ["file"]}}}}
(W / "recv").mkdir(); os.chmod(W / "recv", 0o777); (W / "recv/config.yaml").write_text(yaml.safe_dump(RC)); (W / "recv/recv.jsonl").write_text(""); os.chmod(W / "recv/recv.jsonl", 0o666)
gp = port(); img = render()[1]["spec"]["template"]["spec"]["containers"][0]["image"]
sh("docker", "run", "-d", "--name", "ambit-export-recv", "--user", f"{os.getuid()}:{os.getgid()}", "-p", f"{gp}:4317", "-v", f"{W/'recv'}:/w", img, "--config=/w/config.yaml"); containers.append("ambit-export-recv")
cm, dep, _ = render("evidence.export.otlp.enabled=true", f"evidence.export.otlp.endpoint={HOST}:{gp}", "evidence.export.otlp.tls.insecure=true")
c = yaml.safe_load(cm["data"]["config.yaml"]); check("otlp/export" in c["exporters"] and "logs/export" in c["service"]["pipelines"], "grpc export in the render")
s5 = None
c["exporters"]["file/ch"] = {"path": "/w/ch.jsonl", "flush_interval": "200ms"}; del c["exporters"]["clickhouse"]
c["receivers"]["otlp"]["protocols"] = {"http": {"endpoint": "0.0.0.0:4318"}}; c["service"]["pipelines"]["logs"]["exporters"] = ["file/ch", "forward/export"]
d = W / "grpc"; d.mkdir(); os.chmod(d, 0o777); (d / "config.yaml").write_text(yaml.safe_dump(c)); (d / "ch.jsonl").write_text(""); os.chmod(d / "ch.jsonl", 0o666)
pin = port(); sh("docker", "run", "-d", "--name", "ambit-export-grpc", "--add-host", f"{HOST}:host-gateway", "--user", f"{os.getuid()}:{os.getgid()}", "-p", f"127.0.0.1:{pin}:4318", "-v", f"{d}:/w", img, "--config=/w/config.yaml"); containers.append("ambit-export-grpc")
s5 = types_ns(name="ambit-export-grpc", inp=pin, metrics=0, ch=d / "ch.jsonl")
wait(lambda: post(s5, {"resourceLogs": []})[0], 30)
post(s5, batch([("B", {**CALL, **FAKE})]))
check(wait(lambda: "ambit.session.client" in open(W / "recv/recv.jsonl").read()), "gRPC receiver got nothing")
got = open(W / "recv/recv.jsonl").read()
check(all(t not in got for t in BAD[4:11]) and "ambit.request_bytes" in got, "gRPC export: content or missing fields")
print("ok gRPC export (insecure, no CA) reaches a collector receiver without content")
cleanup()
print("PASS collector-export")
