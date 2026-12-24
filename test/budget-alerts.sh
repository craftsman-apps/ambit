#!/usr/bin/env bash
# Budget alerts (docs/budgets.md, docs/notifications.md): a Budget's group limit sends one message at 80 % and one
# at 100 % through the notifications webhook; a restart of the console sends neither again. The test receiver is a
# small TLS server in the cluster, trusted with console.caBundleSecret. Run on a cluster of its own after make install
# (the LLM test setup of test/lib.sh is made here), with notifications off before the test.
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
LLM=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
PYTHON_IMAGE=python@sha256:79e7a9b9ff1cbceff819f856fb374477792a5967759d94df266de7b7b4120e6f

cleanup() {
  # Put the chart back as the step tests find it (no notifications, no extra CA) before deleting its Secrets.
  helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --wait --timeout 5m >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "budgets.$G" alerts-ml --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete deployment budget-alerts-receiver --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete service budget-alerts-receiver --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete configmap budget-alerts-receiver --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete secret budget-alerts-webhook budget-alerts-ca budget-alerts-receiver-tls --ignore-not-found >/dev/null 2>&1 || true
}
rc=0
trap 'rc=$?; cleanup; on_exit "$rc"' EXIT

kubectl -n "$NS" delete "budgets.$G" alerts-ml --ignore-not-found >/dev/null 2>&1 || true
ensure_llm_setup "$NS"
kubectl -n "$NS" rollout status deploy/ambit-ratelimit statefulset/ambit-valkey --timeout=180s >/dev/null

# 0 · a TLS receiver in the cluster: POST /hook keeps each message, GET :8080/messages returns them as JSON.
cat > "$W/receiver.py" <<'PY'
import http.server, json, ssl, threading
MESSAGES = []
LOCK = threading.Lock()
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass
    def answer(self, code, body=b"", ctype="application/json"):
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def do_POST(self):
        if self.path != "/hook":
            return self.answer(404)
        n = int(self.headers.get("Content-Length", "0"))
        raw = self.rfile.read(n)
        try:
            m = json.loads(raw)
        except Exception:
            return self.answer(400)
        with LOCK:
            MESSAGES.append(m)
        self.answer(200, b"ok", "text/plain")
    def do_GET(self):
        if self.path != "/messages":
            return self.answer(404)
        with LOCK:
            body = json.dumps(MESSAGES).encode()
        self.answer(200, body)
    def do_DELETE(self):
        with LOCK:
            MESSAGES.clear()
        self.answer(204)
def plain():
    http.server.ThreadingHTTPServer(("", 8080), H).serve_forever()
threading.Thread(target=plain, daemon=True).start()
ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.load_cert_chain("/tls/tls.crt", "/tls/tls.key")
srv = http.server.ThreadingHTTPServer(("", 8443), H)
srv.socket = ctx.wrap_socket(srv.socket, server_side=True)
srv.serve_forever()
PY
kubectl -n "$NS" create configmap budget-alerts-receiver --from-file=server.py="$W/receiver.py" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj "/CN=budget-alerts-test-ca" \
  -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" -keyout "$W/ca.key" -out "$W/ca.crt" >/dev/null 2>&1
openssl req -newkey rsa:2048 -nodes -subj "/CN=budget-alerts-receiver.$NS.svc" -keyout "$W/tls.key" -out "$W/tls.csr" >/dev/null 2>&1
printf 'subjectAltName=DNS:budget-alerts-receiver.%s.svc,DNS:budget-alerts-receiver.%s.svc.cluster.local\nextendedKeyUsage=serverAuth\n' "$NS" "$NS" > "$W/tls.ext"
openssl x509 -req -in "$W/tls.csr" -CA "$W/ca.crt" -CAkey "$W/ca.key" -CAcreateserial -days 2 -extfile "$W/tls.ext" -out "$W/tls.crt" >/dev/null 2>&1
kubectl -n "$NS" create secret tls budget-alerts-receiver-tls --cert="$W/tls.crt" --key="$W/tls.key" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$NS" create secret generic budget-alerts-ca --from-file=ca.crt="$W/ca.crt" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$NS" create secret generic budget-alerts-webhook --from-literal=url="https://budget-alerts-receiver.$NS.svc:8443/hook" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: apps/v1
kind: Deployment
metadata: { name: budget-alerts-receiver }
spec:
  replicas: 1
  selector: { matchLabels: { app: budget-alerts-receiver } }
  template:
    metadata: { labels: { app: budget-alerts-receiver } }
    spec:
      securityContext: { runAsNonRoot: true, runAsUser: 65534 }
      containers:
        - name: receiver
          image: $PYTHON_IMAGE
          command: [python, /app/server.py]
          ports: [{ containerPort: 8443 }, { containerPort: 8080 }]
          volumeMounts: [{ name: app, mountPath: /app }, { name: tls, mountPath: /tls, readOnly: true }]
      volumes:
        - { name: app, configMap: { name: budget-alerts-receiver } }
        - { name: tls, secret: { secretName: budget-alerts-receiver-tls } }
---
apiVersion: v1
kind: Service
metadata: { name: budget-alerts-receiver }
spec:
  selector: { app: budget-alerts-receiver }
  ports: [{ name: hook, port: 8443, targetPort: 8443 }]
YAML
kubectl -n "$NS" rollout status deploy/budget-alerts-receiver --timeout=180s >/dev/null
pass "0 the TLS test receiver runs"

# 1 · notifications on with only the two budget events, and the receiver's CA trusted by the console
helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml \
  --set notifications.enabled=true,notifications.webhook.existingSecret=budget-alerts-webhook,console.caBundleSecret=budget-alerts-ca \
  --set-json 'notifications.events=["budget_warning","budget_reached"]' --wait --timeout 5m >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-console --timeout=180s >/dev/null
pass "1 notifications are on with budget_warning and budget_reached and the test CA"

# The gateway may still be loading the model rule of the test setup: one call before the Budget counts nothing.
M=$(token user09)
for _ in $(seq 1 60); do
  c=$(command curl -s -o "$W/llm" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $M" -H 'Content-Type: application/json' \
    -d '{"model":"mock/echo","max_tokens":4,"messages":[{"role":"user","content":"hi"}]}' "$LLM")
  [[ "$c" == 200 ]] && break
  sleep 2
done
[[ "$c" == 200 ]] || fail "2 warm-up call: mock/echo answered $c: $(head -c 300 "$W/llm")"

# 2 · a group limit of 10 requests per day (compiled as 9): 8 answers are 80 %, 10 answers are 100 %.
hold_for_midnight 420
day=$(( $(date -u +%s) / 86400 * 86400 ))
valkey_cli DEL "ambit-llm_group_ml-research_$day" >/dev/null 2>&1 || true
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: alerts-ml }
spec: { group: ml-research, groupRequestsPerDay: 10, alertAtPercent: [80, 100] }
YAML
kubectl -n "$NS" wait "budgets.$G" alerts-ml --for=condition=Ready --timeout=60s >/dev/null || fail "2 budget not enforced: $(kubectl -n "$NS" get "budgets.$G" alerts-ml -o yaml)"
wait_rl "$NS" "ambit-llm.group_ml-research: unit=DAY requests_per_unit=9,"
ctr() { valkey_cli GET "ambit-llm_group_ml-research_$day" 2>/dev/null | tr -d '\r'; }
wait_ctr() { for _ in $(seq 1 30); do [[ $(ctr) == "$1" ]] && return 0; sleep 1; done; fail "$2: group counter $(ctr), want $1"; }
ask() {
  local c; c=$(command curl -s -o "$W/llm" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $M" -H 'Content-Type: application/json' \
    -d '{"model":"mock/echo","max_tokens":4,"messages":[{"role":"user","content":"hi"}]}' "$LLM")
  [[ "$c" == 200 ]] || fail "$1: mock/echo answered $c: $(head -c 300 "$W/llm")"
}
for i in 1 2 3 4 5 6 7 8; do ask "2 call $i"; done
wait_ctr 8 "2 after eight calls"
messages() { kubectl -n "$NS" exec deploy/budget-alerts-receiver -- python -c 'import sys,urllib.request;print(urllib.request.urlopen("http://localhost:"+sys.argv[1]+"/messages").read().decode())' "$MOCK_PORT"; }
count() { messages | uv run --no-project python -c 'import json,sys;print(len(json.load(sys.stdin)))'; }
wait_for 120 '[[ $(count) == 1 ]]' || fail "2 no 80 % message within two minutes (got $(count)): $(messages)"
messages | uv run --no-project python -c 'import json,sys
m = json.load(sys.stdin)[0]
assert m["event"] == "budget_warning" and m["budget"] == "alerts-ml" and m["limit"] == "group:requests:day" and m["percent"] == 80, m
assert m["count"] == 1 and m["link"].endswith("/budgets") and m["text"].startswith("Budget alerts-ml: 80% of the group\x27s request limit for today is used."), m
assert "window" not in m, m' || fail "2 the 80 % message is wrong: $(messages)"
kubectl -n "$NS" get "budgets.$G" alerts-ml -o json | uv run --no-project python -c 'import json,sys
b = json.load(sys.stdin); a = b.get("status", {}).get("alerts", [])
assert len(a) == 1 and a[0]["group"] == "ml-research" and a[0]["percent"] == 80 and a[0]["limit"] == "group:requests:day" and a[0]["cap"] == "10" and a[0]["windowStart"].endswith("T00:00:00Z"), a' || fail "2 the 80 % entry is not in status.alerts"
pass "2 one message at 80 %: budget_warning, no person or amount, and its entry in status.alerts"

for i in 9 10; do ask "3 call $i"; done
wait_ctr 10 "3 after ten calls"
wait_for 120 '[[ $(count) == 2 ]]' || fail "3 no 100 % message within two minutes (got $(count)): $(messages)"
messages | uv run --no-project python -c 'import json,sys
m = json.load(sys.stdin)[1]
assert m["event"] == "budget_reached" and m["budget"] == "alerts-ml" and m["limit"] == "group:requests:day" and m["percent"] == 100, m
assert m["count"] == 1 and m["text"].startswith("Budget alerts-ml: 100% of the group\x27s request limit for today is used."), m' || fail "3 the 100 % message is wrong: $(messages)"
kubectl -n "$NS" get "budgets.$G" alerts-ml -o json | uv run --no-project python -c 'import json,sys
a = json.load(sys.stdin).get("status", {}).get("alerts", [])
assert len(a) == 2 and sorted(x["percent"] for x in a) == [80, 100] and all(x["group"] == "ml-research" for x in a), a' || fail "3 status.alerts does not hold both entries"
# The request after the 100 % message is refused by the gateway (the counter is above the compiled number 9).
c=$(command curl -s -o "$W/llm" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $M" -H 'Content-Type: application/json' \
  -d '{"model":"mock/echo","max_tokens":4,"messages":[{"role":"user","content":"hi"}]}' "$LLM")
[[ "$c" == 429 ]] || fail "3 the request after 100 % was not refused: $c $(head -c 300 "$W/llm")"
grep -q '"code":"budget_exceeded"' "$W/llm" || fail "3 the refusal after 100 % is not a Budget refusal: $(head -c 300 "$W/llm")"
pass "3 one message at 100 %: budget_reached, separate from the warning; both entries stay in status.alerts, and the next request is refused with 429"

# 4 · restart the console: the entries in the Budget status keep it from sending again.
kubectl -n "$NS" rollout restart deploy/ambit-console >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-console --timeout=180s >/dev/null
sleep 75
[[ $(count) == 2 ]] || fail "4 the console restart sent another message (got $(count)): $(messages)"
pass "4 after a console restart (and more than a minute) there is no other message: still 2"

done_step budget-alerts
