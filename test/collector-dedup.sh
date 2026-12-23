#!/usr/bin/env bash
# The chart's collector config in its pinned image with a real ClickHouse: the collector sends synchronous inserts even
# when the ClickHouse profile and user force async_insert=1, and a repeated block through two collectors is removed while
# a new block in the same partition is stored. No cluster; needs Docker, helm and uv. Never sends anything outside this
# machine.
set -euo pipefail
cd "$(dirname "$0")/.."
W=$(mktemp -d); net="ambit-dedup-net-$$"; ch="ambit-dedup-ch-$$"; c1="ambit-dedup-col-1-$$"; c2="ambit-dedup-col-2-$$"
cleanup() {
  for c in "$c1" "$c2" "$ch"; do docker rm -f "$c" >/dev/null 2>&1 || true; done
  docker network rm "$net" >/dev/null 2>&1 || true
  rm -rf "$W"
}
trap cleanup EXIT
fail() { echo "FAIL collector-dedup: $*"; exit 1; }
docker info >/dev/null 2>&1 || fail "Docker is not running"
port() { uv run --no-project python -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1]);s.close()'; }

helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml --set evidence.enabled=true > "$W/render.yaml"
uv run --no-project --with pyyaml python - "$W" <<'PY'
import sys, yaml, json
w = sys.argv[1]
docs = [d for d in yaml.safe_load_all(open(w + "/render.yaml")) if d]
cm = [d for d in docs if d["kind"] == "ConfigMap" and d["metadata"]["name"].startswith("ambit-otel-collector-")][0]
c = yaml.safe_load(cm["data"]["config.yaml"])
ex = c["exporters"]["clickhouse"]
assert ex.get("async_insert") is False and ex.get("connection_params", {}).get("async_insert") == "0", ex
assert ex.get("username") == "ambit_collector" and ex.get("database") == "otel", ex
ex["endpoint"] = "tcp://" + "{{CH}}" + ":9000?dial_timeout=10s"
open(w + "/config.tmpl", "w").write(yaml.safe_dump(c, sort_keys=False))
dep = [d for d in docs if d["kind"] == "Deployment" and d["metadata"]["name"] == "ambit-otel-collector"][0]
img = dep["spec"]["template"]["spec"]["containers"][0]["image"]
sts = [d for d in docs if d["kind"] == "StatefulSet" and d["metadata"]["name"] == "ambit-clickhouse"]
chimg = sts[0]["spec"]["template"]["spec"]["containers"][0]["image"] if sts else ""
open(w + "/images.json", "w").write(json.dumps({"collector": img, "clickhouse": chimg}))
PY
COL_IMG=$(uv run --no-project python -c 'import json,sys;print(json.load(open(sys.argv[1]))["collector"])' "$W/images.json")
CH_IMG=$(uv run --no-project python -c 'import json,sys;print(json.load(open(sys.argv[1]))["clickhouse"])' "$W/images.json")
[[ -n "$COL_IMG" && -n "$CH_IMG" ]] || fail "the chart render gave no collector or ClickHouse image"
sed "s#{{CH}}#$ch#" "$W/config.tmpl" > "$W/config.yaml"

cat > "$W/users-async.xml" <<'XML'
<clickhouse>
  <profiles>
    <default>
      <async_insert>1</async_insert>
      <wait_for_async_insert>0</wait_for_async_insert>
    </default>
  </profiles>
</clickhouse>
XML
cat > "$W/logs.xml" <<'XML'
<clickhouse>
  <asynchronous_insert_log>
    <database>system</database>
    <table>asynchronous_insert_log</table>
    <flush_interval_milliseconds>1000</flush_interval_milliseconds>
  </asynchronous_insert_log>
</clickhouse>
XML
printf 'dedup-test-token-123456' > "$W/token"

docker network create "$net" >/dev/null
# The data and log directories live in the temp directory: ClickHouse writes no anonymous Docker volume, and the test
# also runs on a machine whose Docker disk is nearly full.
mkdir -p "$W/chdata" "$W/chlog"; chmod 777 "$W/chdata" "$W/chlog"
# ClickHouse runs as the caller, so that the cleanup can remove what it writes (Linux keeps the container's owner).
docker run -d --name "$ch" --user "$(id -u):$(id -g)" --network "$net" --hostname "$ch" -e CLICKHOUSE_SKIP_USER_SETUP=1 \
  -v "$W/chdata:/var/lib/clickhouse" -v "$W/chlog:/var/log/clickhouse-server" \
  -v "$W/users-async.xml:/etc/clickhouse-server/users.d/zz-async.xml:ro" \
  -v "$W/logs.xml:/etc/clickhouse-server/config.d/zz-logs.xml:ro" \
  "$CH_IMG" >/dev/null
chq() { docker exec "$ch" clickhouse-client --user default -q "$1"; }
for _ in $(seq 1 60); do chq 'SELECT 1' >/dev/null 2>&1 && break; sleep 1; done
chq 'SELECT 1' >/dev/null 2>&1 || fail "ClickHouse did not start"
chq 'CREATE DATABASE IF NOT EXISTS otel' >/dev/null
chq "CREATE USER IF NOT EXISTS ambit_collector IDENTIFIED WITH sha256_password BY 'pw'" >/dev/null
chq 'GRANT ALL ON otel.* TO ambit_collector' >/dev/null
chq 'GRANT CREATE DATABASE ON otel.* TO ambit_collector' >/dev/null
chq 'ALTER USER ambit_collector SETTINGS async_insert=1, wait_for_async_insert=0' >/dev/null
chq 'CREATE TABLE IF NOT EXISTS otel.dedup_ctl (x UInt8) ENGINE = MergeTree ORDER BY x' >/dev/null
# Control: a direct asynchronous insert as the collector's user is recorded in asynchronous_insert_log.
docker exec "$ch" clickhouse-client --user ambit_collector --password pw --database otel \
  -q 'INSERT INTO dedup_ctl SETTINGS async_insert=1, wait_for_async_insert=0 VALUES (1)' >/dev/null
sleep 2
chq 'SYSTEM FLUSH LOGS' >/dev/null
ASYNC_BEFORE=$(chq 'SELECT count() FROM system.asynchronous_insert_log')
[[ "$ASYNC_BEFORE" -ge 1 ]] || fail "the asynchronous_insert_log control insert was not recorded"

pa=$(port); pb=$(port)
for n in 1 2; do
  p=$pa; [[ $n == 2 ]] && p=$pb
  docker run -d --name "ambit-dedup-col-$n-$$" --network "$net" -p "127.0.0.1:$p:4317" \
    -v "$W/config.yaml:/etc/otel/config.yaml:ro" -v "$W/token:/var/run/ambit/collector-token/token:ro" \
    -e CLICKHOUSE_PASSWORD=pw "$COL_IMG" --config=/etc/otel/config.yaml >/dev/null
done
c1="ambit-dedup-col-1-$$"; c2="ambit-dedup-col-2-$$"
for _ in $(seq 1 60); do
  [[ "$(chq "SELECT count() FROM system.tables WHERE database='otel' AND name='otel_logs'" 2>/dev/null || echo 0)" == 1 ]] && break
  sleep 1
done
[[ "$(chq "SELECT count() FROM system.tables WHERE database='otel' AND name='otel_logs'")" == 1 ]] || { docker logs "$c1" 2>&1 | tail -30; fail "the collector did not create otel_logs"; }
chq 'ALTER TABLE otel.otel_logs MODIFY SETTING non_replicated_deduplication_window = 1000' >/dev/null

RUN="dedup-$(date +%s)"
uv run --no-project --with grpcio --with opentelemetry-proto python - "$pa" "$pb" "$W/token" "$RUN" "$ch" <<'PY' || fail "sending the records failed"
import subprocess, sys, time, threading, datetime
import grpc
from opentelemetry.proto.collector.logs.v1 import logs_service_pb2 as pb, logs_service_pb2_grpc as rpc
from opentelemetry.proto.common.v1 import common_pb2
port_a, port_b, token_file, run, ch = int(sys.argv[1]), int(sys.argv[2]), sys.argv[3], sys.argv[4], sys.argv[5]
token = "Bearer " + open(token_file).read().strip()
a = rpc.LogsServiceStub(grpc.insecure_channel(f"127.0.0.1:{port_a}"))
b = rpc.LogsServiceStub(grpc.insecure_channel(f"127.0.0.1:{port_b}"))
t0 = datetime.datetime(2026, 12, 3, 12, 0, 0, tzinfo=datetime.timezone.utc)
ts0 = int(t0.timestamp() * 1_000_000_000)
attrs = lambda d: [common_pb2.KeyValue(key=k, value=common_pb2.AnyValue(string_value=v)) for k, v in d.items()]
def block(ts_ns, email, kind):
    llm = {"protocol": "llm", "jwt.email": email, "jwt.sub": "sub-" + email, "jwt.groups": '["eng"]', "gen_ai.request.model": "gemma",
           "gen_ai.usage.input_tokens": "1000", "gen_ai.usage.output_tokens": "200", "http.status": "200", "ambit.accessMode": "enforce",
           "ambit.identity": "jwt", "ambit.router": "auto", "ambit.classifier.input_tokens": "300", "ambit.classifier.output_tokens": "2",
           "route": "ambit/llm", "ambit.key_id": "aaaaaaaaaaaa", "ambit.call_id": "c_" + kind, "test.run": run, "test.kind": kind}
    comp = {"ambit.kind": "compression", "mcp.target": "crm", "gen_ai.tool.name": "crm_get_rows", "ambit.compress.type": "json",
            "ambit.compress.mode": "lossless", "ambit.compress.bytes_in": "4800", "ambit.compress.bytes_out": "900",
            "ambit.compress.omitted": "0", "jwt.groups": '["eng"]', "test.run": run, "test.kind": kind}
    return [logspb_record(ts_ns, "call", attrs(llm)), logspb_record(ts_ns, "compression", attrs(comp))]
def logspb_record(ts_ns, body, kv):
    from opentelemetry.proto.logs.v1 import logs_pb2
    return logs_pb2.LogRecord(time_unix_nano=ts_ns, observed_time_unix_nano=ts_ns, severity_number=logs_pb2.SeverityNumber.SEVERITY_NUMBER_INFO,
                              severity_text="INFO", body=common_pb2.AnyValue(string_value=body), attributes=kv)
def send(stub, recs):
    m = pb.ExportLogsServiceRequest()
    lr = m.resource_logs.add()
    lr.resource.SetInParent()
    lr.resource.attributes.add(key="service.name", value=common_pb2.AnyValue(string_value="ambit"))
    sl = lr.scope_logs.add()
    for r in recs: sl.log_records.add().CopyFrom(r)
    stub.Export(m, timeout=10, metadata=(("authorization", token),))
def stored():
    out = subprocess.check_output(["docker", "exec", ch, "clickhouse-client", "--user", "default", "-q",
        f"SELECT count() FROM otel.otel_logs WHERE LogAttributes['test.run'] = '{run}'"], text=True)
    return int(out.strip())
repeat = block(ts0, "repeat@example.com", "repeat")
send(a, repeat)
# Wait until the first block is stored before sending the repeat and the new block, so both see a stored block.
n = -1
for _ in range(60):
    n = stored()
    if n == 2:
        break
    time.sleep(1)
if n != 2:
    raise SystemExit(f"otel_logs holds {n} rows of the first block, want 2")
fresh = block(ts0 + 60_000_000_000, "new@example.com", "new")
errs = []
def go(stub, recs):
    try: send(stub, recs)
    except Exception as e: errs.append(str(e))
t1 = threading.Thread(target=go, args=(b, block(ts0, "repeat@example.com", "repeat")))
t2 = threading.Thread(target=go, args=(a, fresh))
t1.start(); t2.start(); t1.join(); t2.join()
if errs: raise SystemExit("; ".join(errs))
PY

for _ in $(seq 1 30); do
  got=$(chq "SELECT count() FROM otel.otel_logs WHERE LogAttributes['test.run']='$RUN'")
  [[ "$got" == 4 ]] && break
  sleep 1
done
sleep 2
chq 'SYSTEM FLUSH LOGS' >/dev/null
counts=$(chq "SELECT countIf(LogAttributes['test.kind']='repeat'), countIf(LogAttributes['test.kind']='new') FROM otel.otel_logs WHERE LogAttributes['test.run']='$RUN' FORMAT TSV")
[[ "$counts" == $'2\t2' ]] || fail "repeat/new counts are '$counts', want 2 and 2"
sync_rows=$(chq "SELECT count() FROM system.query_log WHERE type='QueryFinish' AND query_kind='Insert' AND user='ambit_collector' AND arrayExists(t -> t LIKE '%otel_logs', tables) AND toString(Settings['async_insert'])='0'")
[[ "$sync_rows" -ge 1 ]] || fail "system.query_log does not show async_insert=0 for the collector's inserts"
ASYNC_AFTER=$(chq 'SELECT count() FROM system.asynchronous_insert_log')
[[ "$ASYNC_AFTER" == "$ASYNC_BEFORE" ]] || fail "the collector made asynchronous inserts (asynchronous_insert_log $ASYNC_BEFORE -> $ASYNC_AFTER)"
echo "PASS collector-dedup: collector inserts show async_insert=0 under a profile and user with async_insert=1, asynchronous_insert_log did not grow, repeat stayed 2 rows and new stored 2 rows through two collectors"
