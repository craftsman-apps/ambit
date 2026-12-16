#!/usr/bin/env bash
# The collector hashes the session IDs of a call record and never lets the raw text through (issue: session fields in the audit
# record). Runs the chart's own collector config (helm template) with only the ClickHouse exporter swapped for a file exporter, in
# the pinned collector image, and sends it OTLP records. No cluster. Needs helm, uv and one of:
#   docker (CI)              runs the image the chart pins
#   OTELCOL=/path/otelcol-contrib   a contrib binary of the same version (0.167.0), when Docker is not running
set -euo pipefail
cd "$(dirname "$0")/.."
W=$(mktemp -d); cid=""; pid=""
trap 'rc=$?; [[ -n "$pid" ]] && { kill "$pid" 2>/dev/null || true; }; [[ -n "$cid" ]] && { docker rm -f "$cid" >/dev/null 2>&1 || true; }; rm -rf "$W"; exit $rc' EXIT
fail() { echo "FAIL collector-session: $*"; exit 1; }
PORT=$(uv run --no-project python -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')

helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml --set evidence.enabled=true > "$W/render.yaml"
IMAGE=$(uv run --no-project --with pyyaml python - "$W" "${OTELCOL:+127.0.0.1}" <<'PY'
import sys, yaml
w, local = sys.argv[1], sys.argv[2]
docs = [d for d in yaml.safe_load_all(open(w + "/render.yaml")) if d]
cm = [d for d in docs if d["kind"] == "ConfigMap" and d["metadata"]["name"].startswith("ambit-otel-collector-")][0]
dep = [d for d in docs if d["kind"] == "Deployment" and d["metadata"]["name"] == "ambit-otel-collector"][0]
c = yaml.safe_load(cm["data"]["config.yaml"])
# Only these change: the exporter (a file instead of ClickHouse), an HTTP receiver for the test, and no ports for health and metrics.
c["exporters"] = {"file": {"path": ("/w" if not local else w) + "/out.jsonl", "flush_interval": "200ms"}}
c["receivers"]["otlp"]["protocols"] = {"http": {"endpoint": f"{'127.0.0.1' if local else '0.0.0.0'}:{'PORT' if local else '4318'}"}}
c.pop("extensions", None); c["service"].pop("extensions", None); c["service"]["telemetry"] = {"metrics": {"level": "none"}}
pl = c["service"]["pipelines"]["logs"]; pl["exporters"] = ["file"]
assert "transform/session" in pl["processors"], pl  # the processor is in the chart's pipeline
yaml.safe_dump(c, open(w + "/config.yaml", "w"))
print(dep["spec"]["template"]["spec"]["containers"][0]["image"])
PY
)
sed -i.bak "s/PORT/$PORT/" "$W/config.yaml"
: > "$W/out.jsonl"; chmod 777 "$W"; chmod 666 "$W/out.jsonl"
if [[ -n "${OTELCOL:-}" ]]; then
  "$OTELCOL" --config "$W/config.yaml" >"$W/collector.log" 2>&1 & pid=$!
else
  cid=$(docker run -d --user "$(id -u):$(id -g)" -p "127.0.0.1:$PORT:4318" -v "$W:/w" "$IMAGE" --config=/w/config.yaml)
fi

uv run --no-project python - "$W/out.jsonl" "$PORT" "$W/collector.log" <<'PY' || { echo "FAIL collector-session (collector log: $( { [[ -n "$cid" ]] && docker logs "$cid" 2>&1 || cat "$W/collector.log" 2>/dev/null; } | tail -c 600))"; exit 1; }
import hashlib, json, sys, time, urllib.request
out, port = sys.argv[1], sys.argv[2]
C, M, G, A = "ambit.session.client", "ambit.session.mcp", "mcp.session.id", "agentgateway.session"
UUID = "7f1c2b3a-1111-4222-8333-444455556666"
LONG = "x" * 1_000_000
hh = lambda s: hashlib.sha256(s.encode()).hexdigest()[:16]
HASH_C, HASH_M = hh(UUID), hh("mcp-session-AbC-123")
NAN, INF = float("nan"), float("inf")
def v(x):
    if x is None: return {}  # an AnyValue with no value set
    if isinstance(x, bool): return {"boolValue": x}
    if isinstance(x, int): return {"intValue": str(x)}
    if isinstance(x, float): return {"doubleValue": "NaN" if x != x else "Infinity" if x > 0 else "-Infinity"}  # OTLP JSON writes a double that is not finite as text
    if isinstance(x, dict): return {"kvlistValue": {"values": [{"key": k, "value": v(i)} for k, i in x.items()]}}
    if isinstance(x, list): return {"arrayValue": {"values": [v(i) for i in x]}}
    return {"stringValue": x}
def rec(name, **attrs):
    a = [{"key": k.replace("_", "."), "value": v(x)} for k, x in attrs.items()]
    return {"timeUnixNano": "1", "body": {"stringValue": name}, "attributes": a}
def attrs(**kw): return {k.replace("_", "."): x for k, x in kw.items()}
cases = {
    "client":    {C: UUID, "ambit.request_bytes": "42", "ambit.agent": "keep"},
    "mcp":       {M: "mcp-session-AbC-123"},
    "both":      {C: UUID, M: "mcp-session-AbC-123"},
    "none":      {"ambit.agent": "keep"},
    "empty":     {C: "", M: ""},
    "int":       {C: 12345, M: True},
    "int16":     {C: 1234567890123456},          # an integer of 16 digits looks like 16 hex characters as text
    "gateway":   {G: "mcp-session-AbC-123"},      # the gateway's own raw field (an older gateway policy still sends it)
    "standard":  {A: "mcp-session-AbC-123", "ambit.agent": "keep"},  # agentgateway v1.8's standard attribute holds the raw session (the policy removes it; this is the second line)
    "standard16": {A: "0123456789abcdef"},        # a raw value that looks like a hash is deleted too
    "array":     {C: ["a", "b"]},
    "long":      {C: LONG},
    "hex16":     {C: "0123456789abcdef"},          # already 16 hex characters: the gateway's own hash, kept (not hashed twice)
    "hashed":    {C: HASH_C, M: HASH_M},            # what the gateway sends since 0.8.0: both stay the same
    "unicode":   {C: "séssion-ü-日本語-12345"},
    # A name that is listed twice (invalid OTLP, but the collector accepts it; the statements below read the first entry, so the second would stay raw): every
    # entry of the four session names is removed, and the record keeps its other attributes. A list of pairs, not a dict.
    "dup_client": [(C, UUID), (C, "SECOND-RAW-CLIENT-1"), ("ambit.agent", "keep")],
    "dup_mcp":    [(M, "SECOND-RAW-MCP-2"), (M, "mcp-session-AbC-123"), ("ambit.agent", "keep")],
    "dup_gw":     [(G, "SECOND-RAW-GW-3"), (G, "mcp-session-AbC-123"), (A, "SECOND-RAW-STD-4"), (A, "SECOND-RAW-STD-5"), ("ambit.agent", "keep")],
    "dup_other":  [("ambit.agent", "keep"), ("ambit.agent", "keep-2"), (C, UUID)],  # another name twice: it does not touch the session name, which is hashed as always
    "dup_hashed": [(C, HASH_C), (C, "SECOND-RAW-CLIENT-6")],  # even a hash is not kept next to a second entry
    # A number that is not finite (NaN, infinity) cannot be written as JSON. The check for a name that is listed twice must not depend on that: it used to read the
    # whole attribute map as JSON, failed, and (error mode ignore) left the second entry of the name in place. Every case below has a second raw ID.
    "nan_dup_attr":  [(C, UUID), (C, "SECOND-RAW-CLIENT-7"), ("duration", NAN), ("ambit.agent", "keep")],            # a number that is not finite in another attribute
    "nan_dup_entry": [(C, UUID), (C, NAN), (M, "SECOND-RAW-MCP-8"), (M, "mcp-session-AbC-123")],                      # in an entry of the duplicated name itself
    "nan_dup_list":  [(G, "mcp-session-AbC-123"), (G, "SECOND-RAW-GW-9"), ("jwt.groups", [NAN, "g1"]), ("ambit.agent", "keep")],  # inside a list
    "nan_dup_map":   [(A, "SECOND-RAW-STD-10"), (A, "SECOND-RAW-STD-11"), ("x.map", {"inner": INF}), ("ambit.agent", "keep")],  # inside a map
    # delete_key moves the last entry into the place of the one it removes: a test of the value of the next entry (here unset) must not decide whether the name was listed twice
    "unset_dup":     [(C, "SECOND-RAW-CLIENT-12"), (C, None), (C, "SECOND-RAW-CLIENT-13"), (A, "SECOND-RAW-STD-14"), ("duration", NAN), ("ambit.agent", "keep")],
    "nan_client":    {C: UUID, "duration": NAN, "gen_ai.usage.input_tokens": -INF, "ambit.agent": "keep"},          # no name twice: the ID is hashed as always, the record stays
}
pairs = lambda a: a if isinstance(a, list) else list(a.items())
body = {"resourceLogs": [{"resource": {"attributes": []}, "scopeLogs": [{"scope": {}, "logRecords": [
    {"timeUnixNano": "1", "body": {"stringValue": n}, "attributes": [{"key": k, "value": v(x)} for k, x in pairs(a)]} for n, a in cases.items()]}]}]}
req = urllib.request.Request(f"http://127.0.0.1:{port}/v1/logs", data=json.dumps(body).encode(), headers={"Content-Type": "application/json"})
empty = urllib.request.Request(f"http://127.0.0.1:{port}/v1/logs", data=b'{"resourceLogs":[]}', headers={"Content-Type": "application/json"})
for _ in range(60):  # ready when an empty batch is accepted; the records are then sent once
    try: assert urllib.request.urlopen(empty, timeout=10).status == 200; break
    except Exception: time.sleep(0.5)
else: raise SystemExit("the collector did not become ready")
assert urllib.request.urlopen(req, timeout=30).status == 200
got, n = {}, 0
for _ in range(60):
    got, n = {}, 0
    for line in open(out):
        for rl in json.loads(line)["resourceLogs"]:
            for sl in rl["scopeLogs"]:
                for r in sl["logRecords"]:
                    n += 1
                    got[r["body"]["stringValue"]] = {a["key"]: list(a["value"].values())[0] for a in r.get("attributes", [])}
    if n >= len(cases): break
    time.sleep(0.5)
h = lambda s: hashlib.sha256(s.encode()).hexdigest()[:16]
def is16(s): return isinstance(s, str) and len(s) == 16 and all(c in "0123456789abcdef" for c in s)
# Audit is not harmed: every record arrives (the processor drops none), with its other attributes.
assert n == len(cases) and set(got) == set(cases), f"records before {len(cases)} {sorted(cases)} / after {n} {sorted(got)}"
assert got["client"][C] == h(UUID) and is16(got["client"][C]), got["client"]
assert got["client"]["ambit.request_bytes"] == "42" and got["client"]["ambit.agent"] == "keep", got["client"]
assert got["mcp"][M] == h("mcp-session-AbC-123") and C not in got["mcp"], got["mcp"]
assert got["both"][C] == h(UUID) and got["both"][M] == h("mcp-session-AbC-123"), got["both"]  # both IDs are stored
assert C not in got["none"] and M not in got["none"] and "ambit.request_bytes" not in got["none"], got["none"]  # no ID: no hash of "", and no 0
assert C not in got["empty"] and M not in got["empty"], got["empty"]              # an empty value is deleted, not hashed
assert C not in got["int"] and M not in got["int"], got["int"]                    # not a string: deleted
assert C not in got["array"], got["array"]
assert C not in got["int16"], got["int16"]                                        # an integer that looks like 16 hex characters is deleted, not kept
assert got["gateway"][G] == h("mcp-session-AbC-123"), got["gateway"]             # the gateway's own field is hashed too
assert A not in got["standard"] and A not in got["standard16"] and got["standard"]["ambit.agent"] == "keep", got  # agentgateway.session is deleted, whatever its value
assert got["long"][C] == h(LONG), "a 1 MB value is hashed, not kept"
assert got["hex16"][C] == "0123456789abcdef", got["hex16"]                       # 16 hex characters: kept as it is (a hash is never hashed twice)
assert got["hashed"][C] == h(UUID) and got["hashed"][M] == h("mcp-session-AbC-123"), got["hashed"]  # the gateway's hash equals shasum of the ID, unchanged
assert got["unicode"][C] == h("séssion-ü-日本語-12345"), got["unicode"]
for n in ("dup_client", "dup_mcp", "dup_gw", "dup_hashed"):
    check_keys = got[n].keys() & {C, M, G, A}
    assert not check_keys, f"{n}: a session name is still there: {got[n]}"
for n in ("nan_dup_attr", "nan_dup_entry", "nan_dup_list", "nan_dup_map", "unset_dup"):
    assert not (got[n].keys() & {C, M, G, A}), f"{n}: a session name is still there (the check for a name that is listed twice must work next to a number that is not finite): {got[n]}"
assert got["nan_dup_attr"]["ambit.agent"] == got["nan_dup_list"]["ambit.agent"] == got["nan_dup_map"]["ambit.agent"] == "keep", "a name listed twice next to a NaN: the other attributes are kept"
assert got["nan_client"][C] == h(UUID) and got["nan_client"]["ambit.agent"] == "keep" and "duration" in got["nan_client"], got["nan_client"]  # ClickHouse keeps the number itself
assert got["dup_client"]["ambit.agent"] == got["dup_mcp"]["ambit.agent"] == got["dup_gw"]["ambit.agent"] == "keep", "a name listed twice: the other attributes are kept"
assert got["dup_other"]["ambit.agent"] in ("keep", "keep-2") and got["dup_other"][C] == h(UUID), got["dup_other"]
# No raw text anywhere in what the exporter received: attributes, body, resource.
raw = open(out).read()
for s in (UUID, "mcp-session-AbC-123", LONG[:100], "séssion", "日本語", *[f"SECOND-RAW-{x}" for x in ("CLIENT-1", "MCP-2", "GW-3", "STD-4", "STD-5", "CLIENT-6", "CLIENT-7", "MCP-8", "GW-9", "STD-10", "STD-11", "CLIENT-12", "CLIENT-13", "STD-14")]):
    assert s not in raw and json.dumps(s)[1:-1] not in raw, f"the raw value {s[:30]!r} reached the exporter"
print("ok", len(got), "records,", sum(1 for r in got.values() for k in (C, M) if k in r), "session hashes")
PY
echo "PASS collector-session: a raw session ID is hashed in place, a 16-hex hash from the gateway stays, an empty or non-text value is deleted, no record is dropped, no raw text reaches the exporter"
