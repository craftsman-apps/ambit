#!/usr/bin/env bash
# An upgrade that adds evidence.export.otlp.tls.caSecret to an export that already runs (#1034, point 4): the new collector pod must never
# export without the CA. The checksum of the config is in the name of the collector's ConfigMap, so a config change always starts pods with
# the matching config.
#
# Runs on a kind cluster of your own (set KUBECONFIG; the cluster must not be `ambit`, the shared one). It installs only the evidence part of
# the chart (ClickHouse and the collector), twice: first the release FROM (default v0.8.2: the export is on, no CA Secret), then this
# working tree with the CA Secret. A receiver in the cluster has a certificate of a private CA, so an export without the CA fails the TLS
# handshake and the receiver logs it. A sender writes a record every half second through the whole upgrade.
#   KUBECONFIG=<your file> lockf -k /tmp/ambit-kind.lock test/collector-ca-upgrade.sh
# Needs docker, go, helm, kubectl, kind, uv, and a network (the collector and ClickHouse images are pulled by the node).
set -euo pipefail
cd "$(dirname "$0")/.."
FROM_REF=${FROM_REF:-v0.8.2}
fail() { echo "FAIL collector-ca-upgrade: $*"; exit 1; }
[[ -n "${KUBECONFIG:-}" && -s "$KUBECONFIG" ]] || fail "set KUBECONFIG to the file of your own kind cluster"
CTX=$(kubectl config current-context); [[ "$CTX" == kind-* && "$CTX" != kind-ambit ]] || fail "the context is $CTX: use a kind cluster of your own, never kind-ambit"
CLUSTER=${CTX#kind-}; NS=ambit-system; RNS=siem
W=$(mktemp -d); pf=""; sender=""; watcher=""
cleanup() { rc=$?; for p in $sender $pf $watcher; do kill "$p" 2>/dev/null || true; done; rm -rf "$W"; exit $rc; }
trap cleanup EXIT
IMG_TAG=fx3f-ca
COLLECTOR=$(sed -n 's/^    image: \(otel\/opentelemetry-collector-contrib:[^ ]*\)$/\1/p' charts/ambit/values.yaml | head -1); [[ -n "$COLLECTOR" ]] || fail "no collector image in values.yaml"

# ---- the evidence part of a chart: no sub-charts, no other templates (the console, the gateway and the rest are not needed)
mini() { # mini <ref or ."> <directory>
  mkdir -p "$2"
  if [[ "$1" == . ]]; then cp -R charts/ambit "$2/ambit"; else git archive "$1" charts/ambit | tar -x -C "$2"; mv "$2/charts/ambit" "$2/ambit"; fi
  rm -rf "$2/ambit/charts" "$2/ambit/Chart.lock"
  uv run --no-project python - "$2/ambit" <<'PY'
import re, sys, pathlib, shutil
d = pathlib.Path(sys.argv[1])
c = d / "Chart.yaml"; c.write_text(re.sub(r"\ndependencies:.*", "\n", c.read_text(), flags=re.S))
for t in (d / "templates").iterdir():
    if t.name != "evidence" and not t.name.startswith("_"): shutil.rmtree(t) if t.is_dir() else t.unlink()
PY
}
mini "$FROM_REF" "$W/from"; mini . "$W/to"

# ---- the init container image: only the binary (the whole console image is not needed), loaded into the node
GOARCH=$(docker info --format '{{.Architecture}}' | sed 's/aarch64/arm64/;s/x86_64/amd64/')
CGO_ENABLED=0 GOOS=linux GOARCH=$GOARCH go build -o "$W/ambit-controller" ./cmd/ambit-controller
printf 'FROM scratch\nCOPY ambit-controller /ambit-controller\nUSER 65532:65532\n' > "$W/Dockerfile"
docker build -q -t "ambit-console:$IMG_TAG" -f "$W/Dockerfile" "$W" >/dev/null
kind load docker-image "ambit-console:$IMG_TAG" --name "$CLUSTER" >/dev/null

# ---- a receiver with a certificate of a private CA, and the CA as a Secret for the collector
uv run --no-project --with cryptography python - "$W" "$RNS" <<'PY'
import datetime, sys
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import ec
from cryptography.x509.oid import NameOID
w, ns = sys.argv[1], sys.argv[2]
now = datetime.datetime.now(datetime.timezone.utc)
def build(cn, key, issuer, issuer_key, ca, san=None):
    b = (x509.CertificateBuilder().subject_name(x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, cn)])).issuer_name(issuer).public_key(key.public_key())
         .serial_number(x509.random_serial_number()).not_valid_before(now - datetime.timedelta(days=1)).not_valid_after(now + datetime.timedelta(days=2))
         .add_extension(x509.BasicConstraints(ca=ca, path_length=None), True))
    if san: b = b.add_extension(x509.SubjectAlternativeName([x509.DNSName(n) for n in san]), False)
    return b.sign(issuer_key, hashes.SHA256())
ca_key = ec.generate_private_key(ec.SECP256R1()); ca = build("fx3 test ca", ca_key, x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, "fx3 test ca")]), ca_key, True)
key = ec.generate_private_key(ec.SECP256R1()); leaf = build("siem", key, ca.subject, ca_key, False, [f"siem.{ns}.svc", f"siem.{ns}.svc.cluster.local"])
pem = serialization.Encoding.PEM
open(f"{w}/ca.crt", "wb").write(ca.public_bytes(pem)); open(f"{w}/tls.crt", "wb").write(leaf.public_bytes(pem))
open(f"{w}/tls.key", "wb").write(key.private_bytes(pem, serialization.PrivateFormat.PKCS8, serialization.NoEncryption()))
PY
kubectl create namespace "$RNS" >/dev/null; kubectl create namespace "$NS" >/dev/null
kubectl -n "$RNS" create secret tls siem-tls --cert="$W/tls.crt" --key="$W/tls.key" >/dev/null
kubectl -n "$NS" create secret generic siem-ca --from-file=ca.crt="$W/ca.crt" >/dev/null
kubectl -n "$NS" create secret generic ambit-clickhouse --from-literal=password="$(uv run --no-project python -c 'import secrets;print(secrets.token_hex(16))')" >/dev/null  # a test password; the console makes this Secret in a real install
# The collector of this tree reads two Secrets that the console makes in a real install (it is not in this miniature chart): its token for the
# senders, and its ClickHouse user's password with the key "ready", which is added below once the user exists. The test password and token are random.
TOKEN=$(uv run --no-project python -c 'import secrets;print(secrets.token_hex(20))'); CPW=$(uv run --no-project python -c 'import secrets;print(secrets.token_hex(16))')
kubectl -n "$NS" create secret generic ambit-otel-collector-token --from-literal=token="$TOKEN" >/dev/null
kubectl -n "$NS" create secret generic ambit-otel-collector-clickhouse --from-literal=password="$CPW" >/dev/null
cat > "$W/receiver.yaml" <<EOF
apiVersion: v1
kind: ConfigMap
metadata: { name: siem, namespace: $RNS }
data:
  config.yaml: |
    receivers: { otlp: { protocols: { http: { endpoint: 0.0.0.0:4318, tls: { cert_file: /certs/tls.crt, key_file: /certs/tls.key } } } } }
    exporters: { debug: { verbosity: basic } }
    service: { pipelines: { logs: { receivers: [otlp], exporters: [debug] } } }
---
apiVersion: apps/v1
kind: Deployment
metadata: { name: siem, namespace: $RNS }
spec:
  selector: { matchLabels: { app: siem } }
  template:
    metadata: { labels: { app: siem } }
    spec:
      containers:
        - name: collector
          image: $COLLECTOR
          args: [--config=/etc/otel/config.yaml]
          volumeMounts: [{ name: config, mountPath: /etc/otel }, { name: certs, mountPath: /certs }]
      volumes: [{ name: config, configMap: { name: siem } }, { name: certs, secret: { secretName: siem-tls } }]
---
apiVersion: v1
kind: Service
metadata: { name: siem, namespace: $RNS }
spec: { selector: { app: siem }, ports: [{ port: 4318 }] }
EOF
kubectl apply -f "$W/receiver.yaml" >/dev/null
kubectl -n "$RNS" rollout status deploy/siem --timeout=240s >/dev/null

COMMON=(--set evidence.enabled=true --set console.image.repository=ambit-console --set "console.image.tag=$IMG_TAG" --set console.image.pullPolicy=Never
        --set evidence.export.otlp.enabled=true --set evidence.export.otlp.protocol=http --set "evidence.export.otlp.endpoint=https://siem.$RNS.svc:4318"
        --set evidence.export.otlp.retry.initialInterval=1s --set evidence.export.otlp.retry.maxInterval=2s)
echo "install $FROM_REF: export on, no CA Secret"
helm install ambit "$W/from/ambit" -n "$NS" "${COMMON[@]}" --wait --timeout 8m >/dev/null
OLD_POD=$(kubectl -n "$NS" get pod -l app.kubernetes.io/name=ambit-otel-collector -o jsonpath='{.items[0].metadata.name}')
OLD_IP=$(kubectl -n "$NS" get pod "$OLD_POD" -o jsonpath='{.status.podIP}')

# ---- a record every half second through the whole upgrade (a port-forward to the Service, started again when its pod goes away)
cat > "$W/send.py" <<'PY'
import os, time, grpc
from opentelemetry.proto.collector.logs.v1 import logs_service_pb2 as pb, logs_service_pb2_grpc as rpc
while True:
    try:
        stub = rpc.LogsServiceStub(grpc.insecure_channel("127.0.0.1:14317"))
        while True:
            m = pb.ExportLogsServiceRequest(); lr = m.resource_logs.add().scope_logs.add().log_records.add()
            lr.time_unix_nano = time.time_ns(); lr.attributes.add(key="ambit.call_id").value.string_value = "ca-upgrade"
            stub.Export(m, timeout=2, metadata=(("authorization", "Bearer " + os.environ["AMBIT_TEST_TOKEN"]),)); time.sleep(0.5)
    except Exception: time.sleep(0.5)
PY
( while true; do kubectl -n "$NS" port-forward svc/ambit-otel-collector 14317:4317 >/dev/null 2>&1 || true; sleep 0.3; done ) & pf=$!
AMBIT_TEST_TOKEN="$TOKEN" uv run --no-project --with grpcio --with opentelemetry-proto python "$W/send.py" & sender=$!
rcv() { kubectl -n "$RNS" logs deploy/siem --tail=-1 2>&1; }
hs() { local l; l=$(rcv); grep -c "handshake error from $1:" <<<"$l" || true; }   # failed handshakes from one pod IP
n_records() { local l; l=$(rcv); grep -c "log records" <<<"$l" || true; }
for _ in $(seq 60); do [[ $(hs "$OLD_IP") -gt 0 ]] && break; sleep 2; done
[[ $(hs "$OLD_IP") -gt 0 ]] || fail "control: the old collector ($OLD_IP) exports without the CA, and the receiver did not log a failed handshake (the receiver log: $(rcv | tail -5))"
echo "ok control: before the upgrade the export has no CA, and the receiver logs its failed handshakes ($OLD_IP)"
OLD_CM=$(kubectl -n "$NS" get pod "$OLD_POD" -o jsonpath='{.spec.volumes[?(@.name=="config")].configMap.name}')

# ---- the upgrade, with a watch that records every collector pod: its IP, the ConfigMap it mounts, and whether that ConfigMap names the CA file
cat > "$W/watch.py" <<'PY'
import json, subprocess, sys, time
ns = sys.argv[1]
def kc(*a): return subprocess.run(["kubectl", "-n", ns, *a], capture_output=True, text=True)
while True:
    r = kc("get", "pod", "-l", "app.kubernetes.io/name=ambit-otel-collector", "-o", "json")
    for p in (json.loads(r.stdout)["items"] if r.returncode == 0 else []):
        cm = [v["configMap"]["name"] for v in p["spec"]["volumes"] if v["name"] == "config"][0]
        init = any(c["name"] == "export-ca" for c in p["spec"].get("initContainers", []))
        d = kc("get", "cm", cm, "-o", "json")
        has = "gone" if d.returncode else str("ca_file" in json.loads(d.stdout)["data"]["config.yaml"])
        print(p["metadata"]["name"], p["status"].get("podIP", "-"), cm, init, has, flush=True)
    time.sleep(0.3)
PY
uv run --no-project python "$W/watch.py" "$NS" >> "$W/watch.txt" & watcher=$!
echo "upgrade to this tree: tls.caSecret=siem-ca"
helm upgrade ambit "$W/to/ambit" -n "$NS" "${COMMON[@]}" --set evidence.export.otlp.tls.caSecret=siem-ca >/dev/null
# the console's part (not in this chart): when ClickHouse runs again with access management, make the collector's user, then open the gate
kubectl -n "$NS" rollout status statefulset/ambit-clickhouse --timeout=300s >/dev/null
for _ in $(seq 60); do kubectl -n "$NS" exec ambit-clickhouse-0 -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "SELECT 1"' >/dev/null 2>&1 && break; sleep 2; done
kubectl -n "$NS" exec ambit-clickhouse-0 -- env "CPW=$CPW" sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" --multiquery -q "CREATE USER IF NOT EXISTS ambit_collector IDENTIFIED WITH sha256_password BY '"'"'$CPW'"'"'; GRANT CREATE DATABASE ON otel.* TO ambit_collector; GRANT CREATE TABLE, INSERT ON otel.otel_logs TO ambit_collector"' >/dev/null || fail "cannot make the collector's ClickHouse user"
kubectl -n "$NS" patch secret ambit-otel-collector-clickhouse --type merge -p '{"stringData":{"ready":"1"}}' >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-otel-collector --timeout=240s >/dev/null
NEW_POD=$(kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-otel-collector -o go-template='{{range .items}}{{if not .metadata.deletionTimestamp}}{{.metadata.name}}{{"\n"}}{{end}}{{end}}' | sed -n 1p); [[ "$NEW_POD" != "$OLD_POD" ]] || fail "the collector pod was not replaced"
NEW_IP=$(kubectl -n "$NS" get pod "$NEW_POD" -o jsonpath='{.status.podIP}')
BEFORE=$(n_records)
for _ in $(seq 60); do [[ $(n_records) -gt $BEFORE ]] && break; sleep 1; done
[[ $(n_records) -gt $BEFORE ]] || fail "the receiver got no record from the new collector ($NEW_IP) after the upgrade"
sleep 3; kill "$watcher" 2>/dev/null || true; watcher=""

# ---- what the watch saw
INITS=$(awk '$4=="True" {print $2}' "$W/watch.txt" | sort -u | grep -v '^-$' || true)
[[ -n "$INITS" ]] || fail "the watch saw no pod with the init container export-ca"
awk '$4=="True" && $5!="True" {bad=1; print "FAIL a pod with the CA init container mounted a ConfigMap without ca_file: " $0} END {exit bad}' "$W/watch.txt" || exit 1
for ip in $INITS; do [[ $(hs "$ip") -eq 0 ]] || fail "the new collector ($ip) exported without the CA: $(rcv | grep "handshake error from $ip:" | head -2)"; done
[[ "$(kubectl -n "$NS" get pod "$NEW_POD" -o jsonpath='{.spec.volumes[?(@.name=="config")].configMap.name}')" != "$OLD_CM" ]] || fail "the new pod mounts the ConfigMap of the old release ($OLD_CM)"
! kubectl -n "$NS" get cm "$OLD_CM" >/dev/null 2>&1 || fail "the old ConfigMap $OLD_CM is still there"
kubectl -n "$NS" logs "$NEW_POD" -c export-ca | grep -q . || fail "the init container wrote no log line"
echo "PASS collector-ca-upgrade: $FROM_REF to this tree: old pod $OLD_POD ($OLD_IP, no CA, failed handshakes logged), new pod $NEW_POD ($NEW_IP): its ConfigMap names ca_file at every sample ($(wc -l < "$W/watch.txt") samples), no failed handshake from it, records arrive; the old ConfigMap $OLD_CM is removed"
