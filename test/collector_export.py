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

subprocess.run(["docker", "rm", "-f"] + [f"ambit-export-{n}" for n in ("1", "2", "3", "4", "4a", "4b", "recv", "grpc")], capture_output=True)  # left over from a run that stopped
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
    def __init__(self, cert, delay=0.0):
        self.got, self.headers, self.delay, self.port = [], [], delay, port()
        outer = self
        class H(BaseHTTPRequestHandler):
            def log_message(self, *a): pass
            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
                if self.headers.get("Content-Encoding") == "gzip": body = gzip.decompress(body)
                time.sleep(outer.delay)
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
def start_sender(name, rport, extra=(), ca=True, memory=None, export=True):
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
            "-p", f"127.0.0.1:{p_in}:4318", "-p", f"127.0.0.1:{p_m}:8888", "-v", f"{d}:/w", "-e", f"AMBIT_EXPORT_HEADER_0={TOKEN}"]
    if ca: args += ["-v", f"{W/'ca.crt'}:/etc/ambit/export-ca/ca.crt:ro"]
    sh(*args, dep["spec"]["template"]["spec"]["containers"][0]["image"], "--config=/w/config.yaml"); containers.append(name)
    empty = urllib.request.Request(f"http://127.0.0.1:{p_in}/v1/logs", data=b'{"resourceLogs":[]}', headers={"Content-Type": "application/json"})
    for _ in range(80):
        try:
            if urllib.request.urlopen(empty, timeout=5).status == 200: break
        except Exception: time.sleep(0.5)
    else: fail(f"{name}: the collector did not become ready: " + sh("docker", "logs", name))
    return types_ns(name=name, inp=p_in, metrics=p_m, ch=d / "ch.jsonl", cm=cm)
class types_ns:
    def __init__(self, **k): self.__dict__.update(k)

def v(x):
    if isinstance(x, bool): return {"boolValue": x}
    if isinstance(x, int): return {"intValue": str(x)}
    if isinstance(x, list): return {"arrayValue": {"values": [v(i) for i in x]}}
    return {"stringValue": x}
def kv(d): return [{"key": k, "value": ({"kvlistValue": {"values": [{"key": "inner", "value": {"stringValue": x["map"]}}]}} if isinstance(x, dict) else v(x))} for k, x in d.items()]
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
# ---- 4m. Measurement for #806 (not a check): the same saturation at the chart's memory limit and at 512 MiB, with the peak read from the
# collector's own telemetry every 200 ms (docker stats is too slow to see a short peak) and from the cgroup high-water mark.
def telemetry_peak(s, stop, out):
    seen = out.setdefault("seen", set())
    while not stop.is_set():
        try:
            t = urllib.request.urlopen(f"http://127.0.0.1:{s.metrics}/metrics", timeout=2).read().decode()
            for line in t.splitlines():
                if line.startswith("#") or " " not in line: continue
                name = line.split("{")[0].split(" ")[0]
                if "process_" in name and ("heap" in name or "rss" in name or "memory" in name): seen.add(name)
                for key, want in (("heap", "otelcol_process_runtime_heap_alloc_bytes"), ("rss", "otelcol_process_memory_rss")):
                    if name.startswith(want): out[key] = max(out.get(key, 0), float(line.rsplit(" ", 1)[1]) / 1048576)
        except Exception: pass
        time.sleep(0.2)
def cgroup_file(name, f):
    cid = inspect(name, "{{.Id}}")
    for d in (f"/sys/fs/cgroup/system.slice/docker-{cid}.scope", f"/sys/fs/cgroup/docker/{cid}"):
        try: return int(open(f"{d}/{f}").read()) / 1048576
        except Exception: pass
    return None
def measure(memory, tag):
    nm = f"ambit-export-4m{tag}"
    rs = Receiver("good", delay=60); sm = start_sender(nm, rs.port, extra=["evidence.export.otlp.timeout=2s"], memory=memory)
    out, stop = {}, threading.Event(); th = threading.Thread(target=telemetry_peak, args=(sm, stop, out), daemon=True); th.start()
    sent_, acc_, dpeak = load(sm)
    stop.set(); th.join(5)
    r = lambda x: "n/a" if x is None else f"{x:.0f}"
    ref_main = metric(sm, "otelcol_processor_memory_limiter_refused_log_records", 'processor="memory_limiter"')
    ref_export = metric(sm, "otelcol_processor_memory_limiter_refused_log_records", 'processor="memory_limiter/export"')
    print(f"RESULT limit={memory or 'chart'} accepted={acc_}/{sent_} refused_main={ref_main:.0f} refused_export={ref_export:.0f} reasons={sorted(set(post_why))} "
          f"heap_peak_mib={out.get('heap', -1):.0f} rss_peak_mib={out.get('rss', -1):.0f} cgroup_peak_mib={r(cgroup_file(nm, 'memory.peak'))} cgroup_max_mib={r(cgroup_file(nm, 'memory.max'))} "
          f"docker_stats_peak_mib={dpeak:.0f} metrics_seen={sorted(out.get('seen', []))}", flush=True)
    rs.stop(); subprocess.run(["docker", "rm", "-f", nm], capture_output=True); containers.remove(nm)
for memory_, tag_ in ((None, "a"), ("512m", "b")):
    try: measure(memory_, tag_)
    except Exception as e: print(f"RESULT limit={memory_ or 'chart'} error={type(e).__name__}: {e}", flush=True)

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
    check(peak < 384, f"peak memory {peak:.0f} MiB")
    print(f"ok saturation (queue {qb or 'default'}): {acc} of {sent} accepted, all {ch_count(s4)} in the ClickHouse copy, {dropped:.0f} export records dropped and counted, queue {q:.0f} of {cap:.0f} bytes, peak memory {peak:.0f} MiB of 384 (without the export: {peak0:.0f} MiB), the main memory_limiter refused none, no restart")
    rs.stop(); subprocess.run(["docker", "rm", "-f", nm], capture_output=True); containers.remove(nm)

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
