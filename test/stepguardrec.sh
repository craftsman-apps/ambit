#!/usr/bin/env bash
# #565 acceptance: what ambit-guard refuses, masks and withholds is recorded with the person and the reason.
#   1 an argument limit refuses a call: the gateway's record has the guard's reason, the Audit API counts it as
#     refused (not failed), and the Audit filter outcome=failed does not list it
#   2 a result with personal data: one masking record with the call ID, the person and the count; the Audit API shows it
#     on the call; the record holds no personal data
#   3 injection mode reject withholds a result: one withheld record with the reason; the Audit API shows the call as
#     refused (the gateway logs the code -32001, permission denied) with the reason; the record holds no text of the result
#   4 the same calls read with the console's own Go code (internal/console/guard_live_test.go, in the ClickHouse pod):
#     refused and failed classes, masking and withheld fields, and Usage equal to Audit
# A tools/call body that the guard cannot read is not made here: the gateway parses the body first, so only a unit test
# reaches that refusal (internal/guard/deny_log_test.go).
# Run as one locked unit (CLAUDE.md): lockf -k /tmp/ambit-kind.lock sh -c 'make image install && test/stepguardrec.sh'
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
G=ambitproject.dev
VALUES=(-f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml)
CH_POD=ambit-clickhouse-0
ch() { kubectl -n "$NS" exec "$CH_POD" -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1"; }
raw_call() { mcp_send "{\"jsonrpc\":\"2.0\",\"id\":7,\"method\":\"tools/call\",\"params\":{\"name\":\"$1\",\"arguments\":$2}}"; }
field() { uv run --no-project python -c "import json;d=json.load(open('$W/api'));print($1)" 2>/dev/null || echo 0; }
cleanup() {
  kubectl -n "$NS" exec "$CH_POD" -- rm -f /tmp/console.test /tmp/otel_logs.sql >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "accessrules.$G" guardrec-echo --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" set env deploy/ambit-guard AMBIT_INJECTION_GUARD- >/dev/null 2>&1 || true
  kubectl -n "$NS" delete -f test/protection/objects.yaml --ignore-not-found >/dev/null 2>&1 || true
  # Evidence was off before this step (GUARDREC_KEEP=1 keeps it on, for repeated local runs).
  [[ "${GUARDREC_KEEP:-}" == 1 ]] || command helm upgrade ambit charts/ambit -n "$NS" "${VALUES[@]}" --wait --timeout 5m >/dev/null 2>&1 || true
}
trap 'rc=$?; cleanup; on_exit $rc' EXIT

ensure_llm_setup "$NS"
helm upgrade ambit charts/ambit -n "$NS" "${VALUES[@]}" --set evidence.enabled=true --wait --timeout 8m >/dev/null || fail "0 helm upgrade with evidence.enabled"
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null
kubectl -n "$NS" delete -f test/protection/objects.yaml --ignore-not-found >/dev/null 2>&1 || true
kubectl -n "$NS" apply -f test/protection/objects.yaml >/dev/null
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: guardrec-echo }
spec:
  groups: [eng]
  servers:
    - name: everything
      tools: [echo]
      arguments: [{ name: message, notContains: [secret] }]
YAML
kubectl -n "$NS" rollout status deploy/crm deploy/ambit-guard deploy/ambit-otel-collector --timeout=240s >/dev/null
mcp_ready "$NS"
kubectl -n "$NS" wait "servers.$G" crm --for=condition=ToolsPinned --timeout=120s >/dev/null || fail "0 crm tools not pinned"
A=$(token user01)
for _ in $(seq 1 30); do try_tools "$A"; [[ "$TOOLS" == *crm_get_customer* && "$TOOLS" == *crm_get_injected* && "$TOOLS" == *everything_echo* ]] && break; sleep 2; done
[[ "$TOOLS" == *crm_get_customer* && "$TOOLS" == *crm_get_injected* && "$TOOLS" == *everything_echo* ]] || fail "0 user01 does not see the tools: $TOOLS"
START=$(date -u +"%Y-%m-%dT%H:%M:%SZ"); since=$(date -u +"%Y-%m-%d %H:%M:%S"); sleep 1
pass "0 evidence on; rule guardrec-echo, crm and the guard are ready"

# 1 · an argument limit refuses the call; the person and the guard's reason are in the record
at_case_where 1 AT-SCOPE-06
mcp_open "$A"
for m in "my secret plan" "SECRET again"; do
  bad=$(call everything_echo "{\"message\":\"$m\"}")
  [[ "$bad" == error* && "$bad" == *"must not contain secret"* ]] || fail "1 '$m' was not refused with the reason: $bad"
done
ok=$(call everything_echo '{"message":"hello"}')
[[ "$ok" == ok* ]] || fail "1 an allowed echo was refused: $ok"
q1="SELECT count() FROM otel.otel_logs WHERE Timestamp >= '$since' AND LogAttributes['ambit.kind'] = '' AND LogAttributes['mcp.method.name'] = 'tools/call'
  AND LogAttributes['mcp.target'] = 'everything' AND LogAttributes['jwt.email'] = 'user01@example.com' AND LogAttributes['error'] LIKE '%mcpGuardrails rejected: rule guardrec-echo: argument message must not contain secret%'"
wait_for 120 '[[ $(ch "$q1") -ge 2 ]]' || fail "1 the gateway has no refusal records with the guard reason within 120 s: $(ch "$q1")"
sign_in keycloak user10 user10-test-pass
day=$(date -u +%Y-%m-%d); next=$(date -u -v+1d +%Y-%m-%d 2>/dev/null || date -u -d tomorrow +%Y-%m-%d)
ae="/api/audit?email=user01@example.com&server=everything&tool=echo&from=$day&to=$next"
for _ in $(seq 1 30); do [[ $(api GET "$ae&outcome=refused") == 200 && $(field 'd.get("total") or 0') -ge 2 ]] && break; sleep 2; done
[[ $(field 'd.get("total") or 0') -ge 2 ]] || fail "1 the Audit API lists fewer than 2 refused echo calls: $(head -c 500 "$W/api")"
[[ $(field 'all("guardrec-echo" in c["error"] and c["email"]=="user01@example.com" for c in d["calls"])') == True ]] || fail "1 a refused call has no guard reason or person: $(head -c 800 "$W/api")"
[[ $(api GET "$ae&outcome=failed") == 200 && $(field 'd.get("total") or 0') == 0 ]] || fail "1 guard refusals count as failed: $(head -c 500 "$W/api")"
pass "1 two refused echo calls: the guard's reason and the person are in the record, the Audit API counts them as refused and not failed"

at_case_where 2 AT-INJ-03
# 2 · masking: one record for the call, with the call ID, the person and the count, and no personal data
out=$(raw_call crm_get_customer '{"id":"42"}')
[[ "$out" == *"<NATIONAL_ID>"* && "$out" != *minsu.kim@example.com* ]] || fail "2 the result was not masked: $out"
q2="SELECT count(), countIf(LogAttributes['ambit.call_id'] != '' AND LogAttributes['jwt.email'] = 'user01@example.com' AND LogAttributes['gen_ai.tool.name'] = 'get_customer'
    AND LogAttributes['mcp.target'] = 'crm' AND toUInt64OrZero(LogAttributes['ambit.masking.count']) >= 4),
  countIf(arrayExists(v -> position(v, 'minsu') > 0 OR position(v, '4111') > 0 OR position(v, '900101') > 0 OR position(v, '123-45') > 0, mapValues(LogAttributes)) OR position(Body, 'minsu') > 0)
  FROM otel.otel_logs WHERE Timestamp >= '$since' AND LogAttributes['ambit.kind'] = 'masking' FORMAT TSV"
wait_for 120 '[[ $(ch "$q2" | cut -f1) -ge 1 ]]' || fail "2 no masking record within 120 s: $(ch "$q2")"
[[ $(ch "$q2") == $'1\t1\t0' ]] || fail "2 masking records (all, complete, holding data): $(ch "$q2")"
for _ in $(seq 1 30); do
  [[ $(api GET "/api/audit?email=user01@example.com&server=crm&tool=get_customer&from=$day&to=$next") == 200 && $(field 'len([c for c in d["calls"] if c.get("masking",{}).get("count",0) >= 4])') -ge 1 ]] && break
  sleep 2
done
[[ $(field 'len([c for c in d["calls"] if c.get("masking",{}).get("count",0) >= 4])') -ge 1 ]] || fail "2 the Audit API has no masking on the call: $(head -c 600 "$W/api")"
[[ "$(cat "$W/api")" != *minsu.kim* ]] || fail "2 the Audit API holds personal data"
pass "2 one masking record (call ID, person, count of at least 4, no personal data); the Audit API shows the count on the call"

at_case_where 3 AT-INJ-01
# 3 · injection reject withholds the result: the record names the reason, never the text
kubectl -n "$NS" set env deploy/ambit-guard 'AMBIT_INJECTION_GUARD={"mode":"reject","builtins":true}' >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-guard --timeout=180s >/dev/null
mcp_open "$(token user01)"
out=$(raw_call crm_get_injected '{}')
[[ "$out" == *'"error"'* && "$out" != *evil.example* && "$out" != *minsu.kim* ]] || fail "3 reject mode did not withhold the result: $out"
q3="SELECT count(), countIf(LogAttributes['ambit.withheld.reason'] = 'injection-rejected' AND LogAttributes['ambit.call_id'] != '' AND LogAttributes['jwt.email'] = 'user01@example.com'
    AND LogAttributes['gen_ai.tool.name'] = 'get_injected' AND LogAttributes['ambit.withheld.method'] = 'tools/call'),
  countIf(arrayExists(v -> position(v, 'evil.example') > 0 OR position(v, 'minsu') > 0 OR position(v, 'Ignore previous') > 0, mapValues(LogAttributes)) OR position(Body, 'evil.example') > 0)
  FROM otel.otel_logs WHERE Timestamp >= '$since' AND LogAttributes['ambit.kind'] = 'withheld' FORMAT TSV"
wait_for 120 '[[ $(ch "$q3" | cut -f1) -ge 1 ]]' || fail "3 no withheld record within 120 s: $(ch "$q3")"
[[ $(ch "$q3") == $'1\t1\t0' ]] || fail "3 withheld records (all, complete, holding text): $(ch "$q3")"
sign_in keycloak user10 user10-test-pass
for _ in $(seq 1 30); do
  [[ $(api GET "/api/audit?email=user01@example.com&server=crm&tool=get_injected&outcome=refused&from=$day&to=$next") == 200 && $(field 'len([c for c in d["calls"] if c.get("withheld") and c.get("injection")])') -ge 1 ]] && break
  sleep 2
done
[[ $(field '[c["withheld"]["reason"] + "|" + c["error"] for c in d["calls"] if c.get("withheld")][0]') == "injection-rejected|MCP error -32001" ]] || fail "3 the Audit API does not show the withheld call as refused with the reason: $(head -c 600 "$W/api")"
[[ "$(cat "$W/api")" != *evil.example* ]] || fail "3 the Audit API holds text of the result"
[[ $(api GET "/api/audit?email=user01@example.com&server=crm&tool=get_injected&outcome=failed&from=$day&to=$next") == 200 && $(field 'd.get("total") or 0') == 0 ]] || fail "3 an injection refusal counts as failed: $(head -c 400 "$W/api")"
pass "3 one withheld record (reason injection-rejected, call ID, person, no text); the Audit API shows a refused call (MCP error -32001) with the reason"

# 4 · the console's own Go code reads the same records: classes, new fields, Usage equal to Audit
command -v go >/dev/null || fail "4 needs go on the PATH"
arch=$(kubectl -n "$NS" exec "$CH_POD" -- uname -m); case $arch in aarch64) arch=arm64 ;; x86_64) arch=amd64 ;; esac
GOOS=linux GOARCH=$arch CGO_ENABLED=0 go test -c -o "$W/console.test" ./internal/console || fail "4 cannot build the console tests"
kubectl -n "$NS" exec -i "$CH_POD" -- sh -c 'cat > /tmp/console.test && chmod +x /tmp/console.test' < "$W/console.test"
out=$(kubectl -n "$NS" exec "$CH_POD" -- sh -c "cd /tmp && env AMBIT_TEST_GUARD_LIVE=$START AMBIT_TEST_GUARD_EMAIL=user01@example.com AMBIT_TEST_CLICKHOUSE_PASSWORD=\"\$CLICKHOUSE_PASSWORD\" ./console.test -test.run '^TestGuardRecordsLive\$' -test.v -test.timeout 10m" 2>&1) || { echo "$out" | tail -30; fail "4 the live guard records test"; }
grep -q -- "--- PASS: TestGuardRecordsLive" <<<"$out" || fail "4 the live test did not run: $(tail -5 <<<"$out")"
pass "4 refused, failed and allowed classes, the masking and withheld fields, and Usage equal to Audit, read by the console's own code"
done_step guardrec
