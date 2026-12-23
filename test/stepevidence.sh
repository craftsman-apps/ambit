#!/usr/bin/env bash
# Evidence exports (issue #89, Settings → Evidence):
#   1 the export queries on this ClickHouse (go test in the ClickHouse pod, scratch database): only gateway records in
#     calls.csv, its rows equal count() of the same period and kinds, the one-person filter, the export's settings
#   2 the audit export through the console for a closed period with a model call and a wrong-key call: the ZIP opens,
#     manifest.json is last, each file's rows and SHA-256 equal a recomputation, calls.csv has exactly the gateway
#     records of SELECT count() for the same period and kinds, the wrong-key row has its client address, daily-counts
#     adds up; the export history has the ZIP's SHA-256
#   3 a viewer gets 403 on both endpoints, with no ZIP
#   4 the offboarding export: keytest calls a model, is deactivated through SCIM and calls again (refused); the export's
#     row for keytest has a last accepted call before, 0 accepted calls after and a first refused call after
#   5 the access export for today: grants.csv equals the AccessRules (kubectl), with the published rules version; after
#     a rule change the manifest lists both snapshots of the day
#   6 refused sign-ins and console requests (#566): a request without a session, a viewer's 403, an offboarded person's console
#     sign-in and a wrong CLI sign-in code each write one refusal record with the person and the reason, and the audit
#     export has them in refusals.csv; no gateway-call count changes
#   7 the collector's OTLP port takes records from Ambit's own senders only (the NetworkPolicy)
#   8 a CA Secret of the OTLP export (evidence.export.otlp.tls.caSecret) that does not exist, has no key ca.crt or holds no PEM certificate
#     does not stop the collector (#883): it stays ready, ClickHouse gets every call, the failed export is counted and says "unknown
#     authority"; with the cluster's own CA in the Secret the export reaches the API server's TLS port (the error is then an HTTP one);
#     with ClickHouse stopped for longer than the old 5-minute retry limit the collectors keep the records and deliver all of them
# Run as one locked unit (CLAUDE.md): lockf -k /tmp/ambit-kind.lock sh -c 'make image install && test/stepevidence.sh'
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
LLM=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
CH_POD=ambit-clickhouse-0
G=ambitproject.dev
SCIM_ID=""; DEACTIVATED=""; CH_DOWN=""
PATCH_ON='{"Operations":[{"op":"replace","path":"active","value":true}]}'
PATCH_OFF='{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"Replace","path":"active","value":"False"}]}'
scim() { # scim METHOD PATH [JSON]: as the identity provider; body in $W/api
  local -a a=(-s -o "$W/api" -w '%{http_code}' -X "$1" -H "Authorization: Bearer $SCIM_TOKEN" -H 'Content-Type: application/scim+json')
  [[ $# -ge 3 ]] && a+=(-d "$3")
  command curl "${a[@]}" "$BASE/scim/v2$2"
}
field() { uv run --no-project python -c "import json;d=json.load(open('$W/api'));print($1)"; }
mock() { command curl -s -o "$W/llm" -w '%{http_code}' -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
  -d '{"model":"mock/echo","messages":[{"role":"user","content":"ping"}]}' "$LLM"; }
ch() { kubectl -n "$NS" exec "$CH_POD" -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1"; }
cleanup() {
  [[ -n "$DEACTIVATED" ]] && { wait_for 60 '[[ $(scim PATCH "/Users/$SCIM_ID" "$PATCH_ON") == 200 ]]'; } >/dev/null 2>&1 || true
  kubectl -n "$NS" delete "accessrules.$G" evidence-everyone-mock evidence-snapshot --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" exec "$CH_POD" -- rm -f /tmp/console.test /tmp/otel_logs.sql >/dev/null 2>&1 || true
  ch "DROP DATABASE IF EXISTS evidence_test SYNC" >/dev/null 2>&1 || true
  if [[ -n "$CH_DOWN" ]]; then
    kubectl -n "$NS" scale statefulset/ambit-clickhouse --replicas=1 >/dev/null 2>&1 || true
    CH_DOWN=""
  fi
  if [[ -n "${EXPORT8:-}" ]]; then  # step 8: the export off again, and its test Secret gone
    kubectl -n "$NS" delete secret "$CASEC" --ignore-not-found >/dev/null 2>&1 || true
    helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --wait --timeout 6m >/dev/null 2>&1 || true
  fi
}
trap 'rc=$?; cleanup; on_exit $rc' EXIT

ensure_llm_setup "$NS"
kubectl -n "$NS" rollout status statefulset/ambit-clickhouse --timeout=300s >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-otel-collector --timeout=180s >/dev/null

# 1 · the queries on the pinned ClickHouse. The test binary runs in the pod, which has the password in its environment.
command -v go >/dev/null || fail "1 needs go on the PATH"
arch=$(kubectl -n "$NS" exec "$CH_POD" -- uname -m); case $arch in aarch64) arch=arm64 ;; x86_64) arch=amd64 ;; esac
GOOS=linux GOARCH=$arch CGO_ENABLED=0 go test -c -o "$W/console.test" ./internal/console || fail "1 cannot build the console tests"
ch "SHOW CREATE TABLE otel.otel_logs FORMAT TSVRaw" > "$W/otel_logs.sql"
kubectl -n "$NS" exec -i "$CH_POD" -- sh -c 'cat > /tmp/console.test && chmod +x /tmp/console.test' < "$W/console.test"
kubectl -n "$NS" exec -i "$CH_POD" -- sh -c 'cat > /tmp/otel_logs.sql' < "$W/otel_logs.sql"
ch "DROP DATABASE IF EXISTS evidence_test SYNC" >/dev/null; ch "CREATE DATABASE evidence_test" >/dev/null
out=$(kubectl -n "$NS" exec "$CH_POD" -- sh -c "cd /tmp && env AMBIT_TEST_CLICKHOUSE_ADDR=127.0.0.1:8123 AMBIT_TEST_CLICKHOUSE_USER=ambit AMBIT_TEST_CLICKHOUSE_PASSWORD=\"\$CLICKHOUSE_PASSWORD\" AMBIT_TEST_OTEL_LOGS_DDL=/tmp/otel_logs.sql ./console.test -test.run '^(TestEvidenceOnClickHouse|TestOffboardingEvidenceOnClickHouse|TestAccessEvidenceOnClickHouse|TestCaptureEvidenceOnClickHouse)\$' -test.v" 2>&1) ||
  { echo "$out" | tail -30; fail "1 the export queries on ClickHouse"; }
grep -q -- "--- PASS: TestEvidenceOnClickHouse" <<<"$out" && grep -q -- "--- PASS: TestOffboardingEvidenceOnClickHouse" <<<"$out" && grep -q -- "--- PASS: TestAccessEvidenceOnClickHouse" <<<"$out" && grep -q -- "--- PASS: TestCaptureEvidenceOnClickHouse" <<<"$out" || fail "1 tests did not run: $(tail -5 <<<"$out")"
pass "1 export queries on ClickHouse $(ch 'SELECT version()'): only gateway records, count matches, one-person filter, offboarding grace and accepted statuses, snapshot lookup, $(grep -o 'retention [^ ]* from [a-z]*' <<<"$out" || true)"

at_case_where 2 AT-AUDIT-04
# 2 · a closed period [from, to) around two requests: user09's model call and a wrong key
from=$(date -u +%Y-%m-%dT%H:%M:%SZ)
sleep 1
M=$(token user09)
code=$(command curl -s -o "$W/llm" -w '%{http_code}' -H "Authorization: Bearer $M" -H 'Content-Type: application/json' \
  -d '{"model":"mock/echo","messages":[{"role":"user","content":"ping"}]}' "$LLM")
[[ "$code" == 200 ]] || fail "2 user09's model call answered $code: $(head -c 200 "$W/llm")"
code=$(command curl -s -o "$W/llm" -w '%{http_code}' -H "Authorization: Bearer ambit_evid1evid1evid1evid1evid1evid1evid1evid1" -H 'Content-Type: application/json' \
  -d '{"model":"mock/echo","messages":[{"role":"user","content":"ping"}]}' "$LLM")
[[ "$code" == 403 ]] || fail "2 the wrong key was answered $code"
inperiod() { echo "Timestamp >= parseDateTime64BestEffort('$from', 9) AND Timestamp < parseDateTime64BestEffort('$1', 9)"; }
for _ in $(seq 1 60); do
  now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  got=$(ch "SELECT countIf(LogAttributes['jwt.email'] = 'user09@example.com'), countIf(LogAttributes['ambit.identity'] = 'invalid key') FROM otel.otel_logs WHERE $(inperiod "$now")")
  [[ "$got" == $'1\t1' ]] && break; sleep 2
done
[[ "$got" == $'1\t1' ]] || fail "2 the two requests did not reach otel_logs: '$got'"
sleep 2
to=$(date -u +%Y-%m-%dT%H:%M:%SZ)
want=$(ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.kind'] = '' AND $(inperiod "$to")")
sign_in keycloak user10 user10-test-pass
code=$(command curl -s -b "$W/jar" -D "$W/zip-headers" -o "$W/audit.zip" -w '%{http_code}' "$BASE/api/evidence/audit.zip?from=$from&to=$to")
[[ "$code" == 200 ]] || fail "2 audit export answered $code: $(head -c 300 "$W/audit.zip")"
grep -qi '^content-type: application/zip' "$W/zip-headers" || fail "2 not a ZIP: $(cat "$W/zip-headers")"
sum=$(uv run --no-project python - "$W/audit.zip" "$want" <<'PY'
import csv, hashlib, io, json, os, sys, zipfile
path, want = sys.argv[1], int(sys.argv[2])
EXPECTED = ["calls.csv", "daily-counts.csv", "app-requests.csv", "compression.csv", "guard-records.csv", "injection.csv", "audit-gaps.csv", "refusals.csv"]
def verify(p):
    z = zipfile.ZipFile(p)
    names = z.namelist()
    assert names[-1] == "manifest.json", names
    m = json.loads(z.read("manifest.json"))
    listed = [f["name"] for f in m["files"]]
    assert set(listed) == set(names[:-1]), ("manifest files", listed, names)
    assert set(EXPECTED) <= set(listed), ("manifest lacks a payload", set(EXPECTED) - set(listed))
    for f in m["files"]:
        b = z.read(f["name"])
        rows = list(csv.reader(io.StringIO(b.decode("utf-8"), newline="")))
        assert hashlib.sha256(b).hexdigest() == f["sha256"], ("sha256", f["name"])
        assert len(rows) - 1 == f["rows"], ("rows", f["name"], len(rows) - 1, f["rows"])
    return z, m
z, m = verify(path)
calls = list(csv.DictReader(io.StringIO(z.read("calls.csv").decode("utf-8"), newline="")))
assert len(calls) == want, ("calls.csv", len(calls), "count()", want)
assert any(c["email"] == "user09@example.com" and c["model"] == "mock/echo" and c["status"] == "200" for c in calls), "user09's call"
bad = [c for c in calls if c["identity"] == "invalid key"]
assert bad and all(c["client_address"] and c["email"] == "" for c in bad), ("wrong-key row", bad)
assert all(c["client_address"] == "" for c in calls if c["identity"] != "invalid key"), "client address outside wrong-key rows"
days = list(csv.DictReader(io.StringIO(z.read("daily-counts.csv").decode("utf-8"), newline="")))
assert sum(int(d["records"]) for d in days) == len(calls), "daily counts"
assert m["parameters"]["email"] == "" and m["sources"]["auditRetentionFrom"] == "table", m["sources"]
# Tamper detection: change a row in a copy and check that verification fails.
tampered = os.path.join(os.path.dirname(path), "audit-tampered.zip")
with zipfile.ZipFile(path) as zin, zipfile.ZipFile(tampered, "w") as zout:
    for name in zin.namelist():
        b = zin.read(name)
        if name == "calls.csv":
            old = b"user09@example.com"
            assert old in b, "calls.csv has no user09 row to tamper"
            b = b.replace(old, b"user09@example.org", 1)
        zout.writestr(name, b)
try:
    verify(tampered)
except AssertionError as e:
    assert "sha256" in str(e), e
else:
    raise AssertionError("the tampered copy verified")
print(hashlib.sha256(open(path, "rb").read()).hexdigest())
PY
) || fail "2 the ZIP does not match its manifest or the store"
[[ $(api GET /api/evidence) == 200 ]] || fail "2 GET /api/evidence: $(cat "$W/api")"
hist=$(uv run --no-project python -c "import json;h=json.load(open('$W/api'))['history'][0];print(h['result'], h['zipSha256'], h['admin'])")
[[ "$hist" == "complete $sum user10@example.com" ]] || fail "2 export history '$hist', ZIP $sum"
pass "2 audit export of $want records: manifest rows and SHA-256 match, calls.csv = count() of gateway records, wrong-key row with its address; history has ZIP $sum"

# 3 · a viewer may not export
sign_in keycloak user01 user01-test-pass
[[ $(api GET /api/evidence) == 403 ]] || fail "3 a viewer read GET /api/evidence"
code=$(command curl -s -b "$W/jar" -o "$W/viewer.zip" -w '%{http_code}' "$BASE/api/evidence/audit.zip?from=$from&to=$to")
[[ "$code" == 403 && $(head -c 2 "$W/viewer.zip") != PK ]] || fail "3 a viewer's export answered $code"
pass "3 a viewer gets 403 on both endpoints"

# 4 · offboarding: a call before, the SCIM deactivation, a refused call after
kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: evidence-everyone-mock }
spec: { allSignedIn: true, models: [mock-echo] }
EOF
SCIM_TOKEN=$(kubectl -n "$NS" get secret ambit-console-keys -o jsonpath='{.data.scim-token}' | base64 -d)
c=$(scim POST /Users '{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"keytest@example.com","active":true,"emails":[{"value":"keytest@example.com","primary":true}]}')
if [[ "$c" == 409 ]]; then  # the SCIM user stays after stepkeys or a rerun; make sure it is active
  [[ $(scim GET '/Users?filter=userName%20eq%20%22keytest@example.com%22') == 200 ]] || fail "4 scim lookup"
  SCIM_ID=$(field 'd["Resources"][0]["id"]')
  { wait_for 60 '[[ $(scim PATCH "/Users/$SCIM_ID" "$PATCH_OFF") == 200 ]]' && wait_for 60 '[[ $(scim PATCH "/Users/$SCIM_ID" "$PATCH_ON") == 200 ]]'; } || fail "4 reset keytest"
else
  [[ "$c" == 201 ]] || fail "4 scim create: $c $(cat "$W/api")"
  SCIM_ID=$(field 'd["id"]')
fi
wait_for 60 '[[ $(mock "$(token keytest)") == 200 ]]' || fail "4 keytest's model call before offboarding: $(head -c 200 "$W/llm")"
sleep 1
DEACTIVATED=1
[[ $(scim PATCH "/Users/$SCIM_ID" "$PATCH_OFF") == 200 ]] || fail "4 deactivate: $(cat "$W/api")"
wait_for 10 '[[ $(mock "$(token keytest)") == 403 ]]' || fail "4 the offboarded person's call was not refused"
sleep 6  # past the 5 s grace time
[[ $(mock "$(token keytest)") == 403 ]] || fail "4 the offboarded person's later call was not refused"
# 6 (first half): the same person signs in to the console while offboarded: refused (#569), no session, and recorded below
sign_in keycloak keytest keytest-test-pass || true  # the callback answers 403: there is no session
[[ $(me_status) == 401 ]] || fail "6 an offboarded person has a console session: GET /api/me answered $(me_status)"
for _ in $(seq 1 60); do
  n=$(ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['jwt.email'] = 'keytest@example.com' AND Timestamp >= now() - INTERVAL 2 MINUTE AND (LogAttributes['http.status'] = '403' OR LogAttributes['http.response.status_code'] = '403')")
  [[ "$n" -ge 2 ]] && break; sleep 2
done
[[ "$n" -ge 2 ]] || fail "4 the refused calls did not reach otel_logs ($n)"
sign_in keycloak user10 user10-test-pass
day=$(date -u +%Y-%m-%d)
code=$(command curl -s -b "$W/jar" -o "$W/off.zip" -w '%{http_code}' "$BASE/api/evidence/offboarding.zip?from=$day&to=$day")
[[ "$code" == 200 ]] || fail "4 offboarding export answered $code: $(head -c 300 "$W/off.zip")"
row=$(uv run --no-project python - "$W/off.zip" <<'PY'
import csv, hashlib, io, json, sys, zipfile
z = zipfile.ZipFile(sys.argv[1])
assert z.namelist()[-1] == "manifest.json"
m = json.loads(z.read("manifest.json"))
for f in m["files"]:
    assert hashlib.sha256(z.read(f["name"])).hexdigest() == f["sha256"], f["name"]
rows = [r for r in csv.DictReader(io.StringIO(z.read("offboarding.csv").decode("utf-8"), newline="")) if r["email"] == "keytest@example.com"]
assert rows, "offboarding.csv has no row for keytest@example.com"
r = rows[-1]
print(r["gateway_blocked"], "last-before" if r["last_accepted_call_before"] else "no-last-before", r["accepted_calls_after"], "refused-after" if r["first_refused_call_after"] else "no-refused-after")
PY
) || fail "4 the offboarding ZIP"
[[ "$row" == "true last-before 0 refused-after" ]] || fail "4 keytest's offboarding row: '$row'"
[[ $(scim PATCH "/Users/$SCIM_ID" "$PATCH_ON") == 200 ]] || fail "4 reactivate: $(cat "$W/api")"
DEACTIVATED=""
pass "4 offboarding export: keytest's row is blocked, with a call before, 0 accepted calls after and a refused call after"
# 5 · access review for today: grants.csv is the AccessRules in force, with the published rules version; after a rule
#     change the manifest lists both snapshots of the day
published() { kubectl -n "$NS" get configmap ambit-access-mode -o jsonpath='{.data.rulesVersion}'; }
newest_snap() { ch "SELECT LogAttributes['ambit.rulesVersion'] FROM otel.otel_logs WHERE LogAttributes['ambit.kind'] = 'access-snapshot' ORDER BY Timestamp DESC LIMIT 1"; }
access_zip() {
  local code
  code=$(command curl -s -b "$W/jar" -o "$W/access.zip" -w '%{http_code}' "$BASE/api/evidence/access.zip?date=$(date -u +%Y-%m-%d)")
  [[ "$code" == 200 ]] || fail "5 access export answered $code: $(head -c 300 "$W/access.zip")"
}
for _ in $(seq 1 60); do [[ "$(newest_snap)" == "$(published)" ]] && break; sleep 2; done
[[ "$(newest_snap)" == "$(published)" ]] || fail "5 no access snapshot of the rules in force ($(published)): '$(newest_snap)'"
v1=$(published)
sign_in keycloak user10 user10-test-pass
access_zip
kubectl -n "$NS" get accessrules -o json > "$W/rules.json"
uv run --no-project python - "$W/access.zip" "$W/rules.json" "$v1" <<'PY' || fail "5 grants.csv is not the AccessRules in force"
import csv, hashlib, io, json, sys, zipfile
z = zipfile.ZipFile(sys.argv[1])
m = json.loads(z.read("manifest.json"))
for f in m["files"]:
    assert hashlib.sha256(z.read(f["name"])).hexdigest() == f["sha256"], f["name"]
got = {(r["rule"], r["who_type"], r["who"], r["what_type"], r["what"]) for r in csv.DictReader(io.StringIO(z.read("grants.csv").decode("utf-8"), newline=""))}
versions = {r["rules_version"] for r in csv.DictReader(io.StringIO(z.read("grants.csv").decode("utf-8"), newline=""))}
want = set()
for o in json.load(open(sys.argv[2]))["items"]:
    s = o["spec"]
    who = [("group", g) for g in s.get("groups", [])] + [("service account" if u.endswith("@svc.ambit.internal") else "user", u) for u in s.get("users", [])]
    if s.get("allSignedIn"):
        who.append(("all-signed-in", "*"))
    what = [("model", x) for x in s.get("models", [])]
    for sv in s.get("servers", []):
        what += [("tool", sv["name"] + "/" + t) for t in sv["tools"]] if sv.get("tools") else [("server", sv["name"])]
    want |= {(o["metadata"]["name"], a, b, c, d) for a, b in who for c, d in what}
def guard(v):
    return "'" + v if v[:1] in ("=", "+", "-", "@", "\t", "\r") else v
want = {tuple(guard(x) for x in t) for t in want}
assert got == want, ("missing", sorted(want - got)[:5], "extra", sorted(got - want)[:5])
assert versions <= {sys.argv[3]}, versions
assert m["sources"]["snapshot"]["rulesVersion"] == sys.argv[3]
PY
kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: evidence-snapshot }
spec: { groups: [evidence-snapshot], models: [mock-echo] }
EOF
for _ in $(seq 1 60); do [[ "$(published)" != "$v1" && "$(newest_snap)" == "$(published)" ]] && break; sleep 2; done
v2=$(published)
[[ "$v2" != "$v1" && "$(newest_snap)" == "$v2" ]] || fail "5 the rule change wrote no snapshot ($v1 -> $v2, newest '$(newest_snap)')"
access_zip
day=$(uv run --no-project python -c "import json,sys,zipfile;m=json.loads(zipfile.ZipFile(sys.argv[1]).read('manifest.json'));print(' '.join(sorted({s['rulesVersion'] for s in m['sources']['snapshotsOfTheDay']})), m['sources']['snapshot']['rulesVersion'])" "$W/access.zip")
[[ "$day" == *"$v1"* && "$day" == *"$v2"* && "$day" == *" $v2" ]] || fail "5 snapshots of the day: '$day' (want $v1 and $v2, in force $v2)"
# the page's list of the day's snapshots, and the export as of the last $v1 snapshot (before the change): rules version $v1
today=$(date -u +%Y-%m-%d)
command curl -s -b "$W/jar" "$BASE/api/evidence/access/snapshots?date=$today" > "$W/snapshots.json"
at=$(uv run --no-project python -c "import json,sys;l=json.load(open(sys.argv[1]))['snapshots'];assert [s['time'] for s in l]==sorted(s['time'] for s in l);print([s['time'] for s in l if s['rulesVersion']==sys.argv[2]][-1])" "$W/snapshots.json" "$v1") || fail "5 snapshots of the day: $(head -c 400 "$W/snapshots.json")"
code=$(command curl -s -b "$W/jar" -o "$W/access-at.zip" -w '%{http_code}' "$BASE/api/evidence/access.zip?date=$today&at=$at")
[[ "$code" == 200 ]] || fail "5 access export at $at answered $code: $(head -c 300 "$W/access-at.zip")"
atv=$(uv run --no-project python -c "import csv,io,json,sys,zipfile;z=zipfile.ZipFile(sys.argv[1]);m=json.loads(z.read('manifest.json'));print(m['parameters']['at'], {r['rules_version'] for r in csv.DictReader(io.StringIO(z.read('grants.csv').decode()))})" "$W/access-at.zip")
[[ "$atv" == "$at {'$v1'}" ]] || fail "5 access export at $at: '$atv' (want rules version $v1)"
[[ "$(command curl -s -b "$W/jar" -o /dev/null -w '%{http_code}' "$BASE/api/evidence/access.zip?date=$today&at=2000-01-01T00:00:00Z")" == 400 ]] || fail "5 an at outside the date was not refused with 400"
kubectl -n "$NS" delete "accessrules.$G" evidence-snapshot --ignore-not-found >/dev/null
pass "5 access export: grants.csv equals the AccessRules (rules version $v1); after a change the day lists $v1 and $v2; at=$at gives $v1; an at outside the date is refused"
at_case_where 6 AT-AUDIT-02
# 6 · refused sign-ins and console requests: each refusal is one record with the person and the reason (#566)
refs() { ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.kind'] = 'refusal' AND Timestamp >= parseDateTime64BestEffort('$from', 9) AND $1"; }
wait_refs() { # wait_refs QUERY WANT WHAT: the exact count, failing at once when there are duplicates
  local q=$1 want=$2 what=$3 i v
  for i in $(seq 1 60); do
    v=$(refs "$q")
    [[ "$v" == "$want" ]] && return 0
    (( v > want )) && break
    sleep 2
  done
  fail "6 $what: $v refusal record(s), want exactly $want for: $q"
}
WRITTEN='192.0.2.99'
source_nonempty="LogAttributes['ambit.refusal.source'] != '' AND LogAttributes['ambit.refusal.source'] != '$WRITTEN'"
[[ $(command curl -s -o /dev/null -w '%{http_code}' "$BASE/api/admin/keys") == 401 ]] || fail "6 a request without a session was not answered 401"
sign_in keycloak user10 user10-test-pass
wait_refs "LogAttributes['ambit.refusal.area'] = 'console-api' AND LogAttributes['ambit.refusal'] = 'not-signed-in' AND LogAttributes['ambit.actor'] = '' AND $source_nonempty" 1 "request without a session"
# The viewer's two refused requests in check 3 each have exactly one row: one per route.
for route in 'GET /api/evidence' 'GET /api/evidence/{file}'; do
  wait_refs "LogAttributes['ambit.refusal.area'] = 'console-api' AND LogAttributes['ambit.refusal'] = 'not-allowed' AND LogAttributes['ambit.actor'] = 'user01@example.com' AND LogAttributes['ambit.actor.role'] = 'viewer' AND LogAttributes['ambit.refusal.route'] = '$route' AND LogAttributes['ambit.refusal.status'] = '403' AND $source_nonempty" 1 "the viewer's refused request $route"
done
wait_refs "LogAttributes['ambit.refusal.area'] = 'console-sign-in' AND LogAttributes['ambit.refusal'] = 'offboarded' AND LogAttributes['ambit.actor'] = 'keytest@example.com' AND $source_nonempty" 1 "the offboarded console sign-in"
wrongcode="LogAttributes['ambit.refusal.area'] = 'cli-sign-in' AND LogAttributes['ambit.refusal'] = 'wrong-code' AND LogAttributes['ambit.actor'] = 'user10@example.com' AND $source_nonempty"
n0=$(refs "$wrongcode") # the wrong-code records with a source so far: the two lookups below add one each
[[ $(api POST /api/cli/lookup '{"code":"ZZZZ-ZZZZ"}') == 404 ]] || fail "6 a wrong CLI code was not answered 404"
wait_refs "$wrongcode" $((n0 + 1)) "the first wrong CLI code"
# a caller cannot write the address of its own refusal: the Gateway replaces x-ambit-client-address on the console route (the page of the sign-in shows it)
[[ $(command curl -s -o /dev/null -w '%{http_code}' -X POST -b "$W/jar" -H 'Content-Type: application/json' -H "X-Ambit-Client-Address: $WRITTEN" -d '{"code":"YYYY-YYYY"}' "$BASE/api/cli/lookup") == 404 ]] || fail "6 a wrong CLI code with a forged address header was not answered 404"
wait_refs "$wrongcode" $((n0 + 2)) "the second wrong CLI code with a forged address header"
[[ $(refs "LogAttributes['ambit.refusal.source'] = '$WRITTEN'") == 0 ]] || fail "6 a caller-sent x-ambit-client-address reached a refusal record"
# a refusal record has no jwt.email, no key, no code and no content (the body is the word refusal)
for bad in "LogAttributes['jwt.email'] != ''" "match(toString(LogAttributes), 'ambit_[a-z2-7]{20}')" "position(toString(LogAttributes), 'ZZZZ') > 0" "position(toString(LogAttributes), 'YYYY') > 0" "Body != 'refusal'"; do
  [[ "$(refs "$bad")" == 0 ]] || fail "6 a refusal record matches [$bad]: $(ch "SELECT toString(LogAttributes) FROM otel.otel_logs WHERE LogAttributes['ambit.kind'] = 'refusal' AND Timestamp >= parseDateTime64BestEffort('$from', 9) AND $bad LIMIT 1" | cut -c1-600)"
done
to=$(date -u +%Y-%m-%dT%H:%M:%SZ)
code=$(command curl -s -b "$W/jar" -o "$W/audit6.zip" -w '%{http_code}' "$BASE/api/evidence/audit.zip?from=$from&to=$to")
[[ "$code" == 200 ]] || fail "6 audit export answered $code: $(head -c 300 "$W/audit6.zip")"
uv run --no-project python - "$W/audit6.zip" "$(refs "Timestamp < parseDateTime64BestEffort('$to', 9)")" <<'PY' || fail "6 refusals.csv does not match the records"
import csv, io, sys, zipfile
z = zipfile.ZipFile(sys.argv[1])
rows = list(csv.DictReader(io.StringIO(z.read("refusals.csv").decode("utf-8"), newline="")))
assert len(rows) == int(sys.argv[2]), ("refusals.csv", len(rows), "records", sys.argv[2])
assert len({(r["time"], r["area"], r["reason"], r["actor"], r["route"], r["status"], r["source"]) for r in rows}) == len(rows), "duplicate refusal rows"
def one(**kw):
    m = [r for r in rows if all(r.get(k) == v for k, v in kw.items())]
    assert len(m) == 1, (kw, len(m), m[:2])
    return m[0]
one(area="console-api", reason="not-signed-in", actor="", status="401")
one(area="console-sign-in", reason="offboarded", actor="keytest@example.com")
wrong = [r for r in rows if r["area"] == "cli-sign-in" and r["reason"] == "wrong-code" and r["actor"] == "user10@example.com" and r["status"] == "404"]
assert len(wrong) == 2 and len({r["time"] for r in wrong}) == 2, ("wrong-code rows", wrong)
for route in ("GET /api/evidence", "GET /api/evidence/{file}"):
    one(area="console-api", reason="not-allowed", actor="user01@example.com", route=route, status="403")
assert all(r["source"] and r["source"] != "192.0.2.99" for r in rows), "refusal row without the Gateway address"
PY
pass "6 refusal records with person, reason and address: no session (401), the viewer's two requests (403, role, route), an offboarded person's console sign-in, two wrong CLI codes each exactly one row; none has a jwt.email, a key, a code or a response body; refusals.csv has all of them"

at_case_where 7 AT-GHSA-9m8v-xj79-xq8w
# 7 · the collector's OTLP port takes records from Ambit's own senders only (the chart's NetworkPolicy ambit-otel-collector, whose
#     list test/chart.sh checks against every workload that sends records): a pod without a sender's label times out (curl exit 28,
#     no HTTP answer); a pod with the label of each sender gets an HTTP answer from the collector (any status: it is not a gRPC call).
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
otlp_try() { # otlp_try NAME [LABELS]: "R:<http code> <curl exit code>" of an HTTP/2 request to the OTLP port
  # `kubectl run --rm -i` can print nothing (the pod is removed before its output is read, or the image pull failed), so a
  # missing result line is tried once more under another pod name. If both tries print none, the answer is the raw output,
  # so the failure message of the check shows what kubectl said (#853).
  local out all="" got try
  for try in 1 2; do
    out=$(kubectl -n "$NS" run "$1-$try" --rm -i --restart=Never --image="$CURL_IMAGE" ${2:+--labels="$2"} --command -- \
      curl --http2-prior-knowledge -s -o /dev/null -w 'R:%{http_code} %{exitcode}' --connect-timeout 5 --max-time 8 http://ambit-otel-collector:4317 2>&1) || true
    got=$(grep -o 'R:[0-9]* [0-9]*' <<<"$out" | tail -1 || true)
    [[ -n "$got" ]] && { echo "$got"; return 0; }
    all+="[try $try: ${out:-nothing}] "
    kubectl -n "$NS" delete pod "$1-$try" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  done
  echo "no result line from kubectl run, output: $all"
}
got=$(otlp_try otlp-outsider)
[[ "$got" == "R:000 28" ]] || fail "7 a pod without a sender's label did not time out at the collector's OTLP port: '$got'"
n=0
for label in app.kubernetes.io/name=ambit-auth app.kubernetes.io/name=ambit-console app.kubernetes.io/name=ambit-controller app.kubernetes.io/name=ambit-guard gateway.networking.k8s.io/gateway-name=ambit; do
  n=$((n + 1)); got=$(otlp_try "otlp-sender-$n" "$label")
  [[ "$got" =~ ^R:[1-5][0-9][0-9]\ 0$ ]] || fail "7 a pod with the label $label got no HTTP answer from the collector's OTLP port: '$got'"
done
pass "7 the collector's OTLP port: a pod without a sender's label times out; a pod with the label of the guard, the console, the controller, ambit-auth or the gateway gets an answer"
at_case_where 8 AT-AUDIT-03
# 8 · a CA Secret of the OTLP export that is not usable does not stop the collector (#883). The export goes to the API server's TLS port
#     (https://kubernetes.default.svc:443), which every cluster has: it answers 401 or 403 to the records, so the export always fails, and the
#     reason in the collector's log tells whether the CA was used ("unknown authority": not; an HTTP error: yes).
CASEC=ambit-export-ca-test
EXPORT8=1
helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml \
  --set evidence.export.otlp.enabled=true --set evidence.export.otlp.protocol=http --set evidence.export.otlp.endpoint=https://kubernetes.default.svc:443 \
  --set evidence.export.otlp.tls.caSecret="$CASEC" --set evidence.export.otlp.timeout=3s --set evidence.export.otlp.retry.initialInterval=1s \
  --set evidence.export.otlp.retry.maxInterval=1s --set evidence.export.otlp.retry.maxElapsedTime=3s --wait --timeout 6m >/dev/null \
  || fail "8 helm upgrade with the export on and a CA Secret that does not exist"
user_calls() { ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['jwt.email'] = 'user09@example.com'"; }
col_live_pods() { live_pods "$NS" -l app.kubernetes.io/name=ambit-otel-collector --field-selector=status.phase=Running; }
col_pod() { col_live_pods | sed -n 1p; }
col_replicas() { kubectl -n "$NS" get deploy ambit-otel-collector -o jsonpath='{.spec.replicas}'; }
# col_metrics: the metrics of every running collector pod (the image has no shell: through the API server's pod proxy).
col_metrics() { # returns 1 when a collector pod's metrics cannot be read (never hides a failed scrape)
  local pods pod out
  pods=$(col_live_pods)
  [[ -n "$pods" ]] || return 1
  for pod in $pods; do
    out=$(kubectl get --raw "/api/v1/namespaces/$NS/pods/$pod:8888/proxy/metrics") || return 1
    printf '%s\n' "$out"
  done
}
col_failed() { # the export's failed records, summed over every collector pod
  col_metrics | awk '/^otelcol_exporter_send_failed_log_records(_total)?\{/ && /exporter="otlphttp\/export"/ {s += $NF} END {print s + 0}'
}
col_any_log() { # the log of any running collector pod matches the extended regular expression
  local pod; for pod in $(col_live_pods); do kubectl -n "$NS" logs "$pod" 2>/dev/null | grep -E -- "$1" >/dev/null && return 0; done; return 1
}
ca_case() { # ca_case LABEL INIT_LOG_PATTERN: a restart of the collector with the Secret as it is now
  local label=$1 want=$2 before after pod
  kubectl -n "$NS" rollout restart deploy/ambit-otel-collector >/dev/null
  # 300 s: after an upgrade each of the two new pods must be Ready for 60 s (minReadySeconds) before the next step
  kubectl -n "$NS" rollout status deploy/ambit-otel-collector --timeout=300s >/dev/null || fail "8 $label: the collector is not ready"
  wait_for 60 '[[ $(col_live_pods | wc -l | tr -d " ") -eq $(col_replicas) ]]' || fail "8 $label: an old collector pod is still there"
  for pod in $(col_live_pods); do
    [[ $(kubectl -n "$NS" get pod "$pod" -o jsonpath='{.status.initContainerStatuses[?(@.name=="export-ca")].state.terminated.exitCode}') == 0 ]] || fail "8 $label: the init container export-ca of $pod did not end with exit code 0"
    kubectl -n "$NS" logs "$pod" -c export-ca | grep -- "$want" >/dev/null || fail "8 $label: the log of export-ca of $pod lacks '$want': $(kubectl -n "$NS" logs "$pod" -c export-ca | cut -c1-400)"
  done
  before=$(user_calls); M=$(token user09)
  for _ in 1 2 3 4 5; do [[ $(mock "$M") == 200 ]] || fail "8 $label: a model call did not answer 200"; done
  wait_for 90 "[[ \$(user_calls) -ge $((before + 5)) ]]" || fail "8 $label: ClickHouse got $(( $(user_calls) - before )) of 5 calls"
  sleep 3; after=$(user_calls); [[ $after == $((before + 5)) ]] || fail "8 $label: ClickHouse has $((after - before)) records for 5 calls"
  wait_for 90 '[[ $(col_failed) -gt 0 ]]' || fail "8 $label: the failed export is not counted"
  [[ $(kubectl -n "$NS" get deploy ambit-otel-collector -o jsonpath='{.status.availableReplicas}') == $(col_replicas) ]] || fail "8 $label: not every collector pod is available"
}
unknown() { col_any_log "unknown authority"; }
ca_case "no Secret" "does not exist"
# #881: the alerts AmbitAuditLogsDropped and AmbitAuditExportFailing read these names and labels. The collector of the chart writes them without
# the suffix _total (the exporter clickhouse and the receiver otlp are the real ones; the export's own exporter is checked by test/collector-export.sh).
scrape=$(col_metrics)
grep -q '^otelcol_exporter_sent_log_records{[^}]*exporter="clickhouse"' <<<"$scrape" || fail "8 the collector does not write otelcol_exporter_sent_log_records for the exporter clickhouse"
grep -q '^otelcol_receiver_refused_log_records{[^}]*receiver="otlp"' <<<"$scrape" || fail "8 the collector does not write otelcol_receiver_refused_log_records for the receiver otlp"
grep -q '^otelcol_exporter_send_failed_log_records{[^}]*exporter="otlphttp/export"' <<<"$scrape" || fail "8 the collector does not write otelcol_exporter_send_failed_log_records for the export"
grep -q '_log_records_total' <<<"$scrape" && fail "8 the collector writes a counter of log records with the suffix _total"
wait_for 60 unknown || fail "8 no Secret: the export did not fail with an unknown authority (does it use the system CAs?)"
kubectl -n "$NS" create secret generic "$CASEC" --from-literal=other=x >/dev/null
ca_case "a Secret without the key ca.crt" "does not exist"
wait_for 60 unknown || fail "8 no key: the export did not fail with an unknown authority"
kubectl -n "$NS" create secret generic "$CASEC" --from-literal=ca.crt='this is not a PEM file' --dry-run=client -o yaml | kubectl apply -f - >/dev/null
ca_case "a ca.crt that is not PEM" "no certificate"
wait_for 60 unknown || fail "8 not PEM: the export did not fail with an unknown authority"
# The cluster's CA behind a comment line with a DEL character and a C1 control character: the check writes the certificate only, and exits 0
{ printf '# note \177 \302\220\n'; kubectl -n "$NS" get configmap kube-root-ca.crt -o jsonpath='{.data.ca\.crt}'; } > "$W/cluster-ca.crt"
kubectl -n "$NS" create secret generic "$CASEC" --from-file=ca.crt="$W/cluster-ca.crt" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
ca_case "the cluster's CA with control characters before it" "using the CA of the Secret"
wait_for 60 'col_any_log "Forbidden|Unauthorized|Not Found|40[134]"' || fail "8 the cluster's CA: the export did not reach the API server: $(for pod in $(col_live_pods); do kubectl -n "$NS" logs "$pod" | grep -i 'export'; done | tail -2 | cut -c1-400)"
unknown && fail "8 the cluster's CA: the export still fails with an unknown authority"
# Audit while ClickHouse is away for longer than the old 5-minute exporter limit (retry_on_failure max_elapsed_time: 0):
# calls still answer, the collector waits with the records in its queue, nothing is dropped (a try of a few seconds would
# also pass with the old limit), and all records arrive when ClickHouse returns. OUTAGE overrides the wait (seconds).
col_ch_failed() {
  col_metrics | awk '/^otelcol_exporter_send_failed_log_records(_total)?\{/ && /exporter="clickhouse"/ {s += $NF} END {print s + 0}'
}
before_down=$(user_calls)
ch_failed_before=$(col_ch_failed) || fail "8 the collector's metrics cannot be read before ClickHouse stops"
CH_DOWN=1
kubectl -n "$NS" scale statefulset/ambit-clickhouse --replicas=0 >/dev/null
for _ in $(seq 1 60); do [[ -z "$(kubectl -n "$NS" get pod ambit-clickhouse-0 -o name 2>/dev/null)" ]] && break; sleep 2; done
[[ -z "$(kubectl -n "$NS" get pod ambit-clickhouse-0 -o name 2>/dev/null)" ]] || fail "8 ClickHouse did not stop for the audit-outage check"
M=$(token user09)
for _ in 1 2 3 4 5; do [[ $(mock "$M") == 200 ]] || fail "8 a model call did not answer 200 while ClickHouse was down"; done
OUTAGE=${OUTAGE:-330}
sleep "$OUTAGE"
ch_failed_after=$(col_ch_failed) || fail "8 the collector's metrics cannot be read while ClickHouse is away"
[[ "$ch_failed_after" == "$ch_failed_before" ]] || fail "8 the collector dropped records while ClickHouse was away for ${OUTAGE}s ($ch_failed_before -> $ch_failed_after)"
kubectl -n "$NS" scale statefulset/ambit-clickhouse --replicas=1 >/dev/null
kubectl -n "$NS" rollout status statefulset/ambit-clickhouse --timeout=300s >/dev/null || fail "8 ClickHouse did not come back after the audit-outage check"
CH_DOWN=""
wait_for 180 "[[ \$(user_calls) -ge $((before_down + 5)) ]]" || fail "8 ClickHouse got $(( $(user_calls) - before_down )) of the 5 calls made while it was away"
sleep 2; after_down=$(user_calls); [[ $after_down == $((before_down + 5)) ]] || fail "8 ClickHouse has $((after_down - before_down)) records for the 5 calls made while it was away"
# The alert AmbitAuditLogsDropped still fires for a failed-send counter (shown with a sample increase; the short outage above drops nothing).
delta=5
helm template ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --set alerts.enabled=true > "$W/alerts-render.yaml" ||
  fail "8 cannot render the chart with alerts for the audit-loss alert check"
uv run --no-project --with pyyaml python - "$W" <<'PY' || fail "8 cannot write the alert rules for promtool"
import sys, yaml
w = sys.argv[1]
rules = [d for d in yaml.safe_load_all(open(f"{w}/alerts-render.yaml", encoding="utf-8")) if d and d.get("kind") == "PrometheusRule"]
assert len(rules) == 1, len(rules)
yaml.safe_dump({"groups": rules[0]["spec"]["groups"]}, open(f"{w}/rules.yaml", "w"))
PY
pod=$(col_pod)
cat > "$W/alert-tests.yaml" <<YAML
rule_files: [rules.yaml]
evaluation_interval: 1m
tests:
  - interval: 1m
    input_series:
      - series: 'otelcol_exporter_send_failed_log_records{namespace="$NS",pod="$pod",exporter="clickhouse"}'
        values: '0x5 ${delta}x10'
    alert_rule_test:
      - eval_time: 10m
        alertname: AmbitAuditLogsDropped
        exp_alerts:
          - exp_labels: { severity: critical, namespace: $NS, pod: $pod }
            exp_annotations:
              summary: "Audit records were lost in the last 10 minutes (${delta})"
              description: "The collector could not write to ClickHouse, or refused records near its memory limit. Check ClickHouse first: kubectl -n $NS logs -l app.kubernetes.io/name=ambit-otel-collector --prefix --tail=200"
YAML
docker run --rm --user "$(id -u):$(id -g)" -v "$W:/w" -w /w --entrypoint promtool prom/prometheus:v3.7.3 check rules rules.yaml >/dev/null ||
  fail "8 promtool refused the rendered alert rules"
docker run --rm --user "$(id -u):$(id -g)" -v "$W:/w" -w /w --entrypoint promtool prom/prometheus:v3.7.3 test rules alert-tests.yaml >/dev/null ||
  fail "8 the rendered AmbitAuditLogsDropped alert did not fire for the measured dropped-records rise ($delta)"
pass "8 an export CA Secret that is missing, has no ca.crt key or has no PEM certificate: the collector stays ready, ClickHouse gets every call, the export fails closed (unknown authority) and is counted; the cluster's own CA is used; with ClickHouse stopped for ${OUTAGE}s (longer than the old 5-minute retry limit) calls still answer 200, the collector keeps the records and delivers all 5 when ClickHouse returns without a failed send, and the rendered AmbitAuditLogsDropped alert fires for a sample failed-send increase"

# 9 · access-log attribute ambit.person (FX8c): a call with a personal key has a person ID (p- and 24 base32 characters); a
#     call with a token of another issuer (the Keycloak test realm, not Ambit's sign-in issuer) has an empty one.
sign_in keycloak user10 user10-test-pass
mkkey evidence-person-key llm
key_code=$(mock "$KEY")
[[ "$key_code" == 200 ]] || fail "9 the key call did not answer 200: $key_code $(head -c 200 "$W/llm")"
tok_since=$(ch "SELECT now64(3)")
kt=$(token user09)
tok_code=$(mock "$kt")
[[ "$tok_code" == 200 ]] || fail "9 the token call did not answer 200: $tok_code $(head -c 200 "$W/llm")"
wait_for 90 "[[ \$(ch \"SELECT countIf(match(LogAttributes['ambit.person'], '^p-[a-z2-7]{24}\$')) FROM otel.otel_logs WHERE LogAttributes['ambit.kind'] = '' AND LogAttributes['ambit.key_id'] = '$KID' AND Timestamp >= now() - INTERVAL 5 MINUTE\") -ge 1 ]]" ||
  fail "9 the key call did not reach otel_logs with ambit.person set to a person ID: $(ch "SELECT LogAttributes['ambit.key_id'], LogAttributes['ambit.person'], LogAttributes['jwt.email'] FROM otel.otel_logs WHERE LogAttributes['ambit.key_id'] = '$KID' ORDER BY Timestamp DESC LIMIT 1")"
wait_for 90 "[[ \$(ch \"SELECT countIf(LogAttributes['ambit.person'] = '') FROM otel.otel_logs WHERE LogAttributes['ambit.kind'] = '' AND LogAttributes['jwt.email'] = 'user09@example.com' AND LogAttributes['ambit.identity'] = 'jwt' AND Timestamp >= toDateTime64('$tok_since', 3)\") -ge 1 ]]" ||
  fail "9 the other-issuer token call did not reach otel_logs with ambit.person empty: $(ch "SELECT LogAttributes['ambit.person'], LogAttributes['jwt.email'], LogAttributes['ambit.token_issuer'] FROM otel.otel_logs WHERE LogAttributes['jwt.email'] = 'user09@example.com' AND LogAttributes['ambit.identity'] = 'jwt' AND Timestamp >= toDateTime64('$tok_since', 3) ORDER BY Timestamp DESC LIMIT 1")"
pass "9 ambit.person in otel_logs: a key call carries a person ID ($(ch "SELECT LogAttributes['ambit.person'] FROM otel.otel_logs WHERE LogAttributes['ambit.key_id'] = '$KID' AND match(LogAttributes['ambit.person'], '^p-[a-z2-7]{24}\$') ORDER BY Timestamp DESC LIMIT 1")); a token of another issuer has it empty"
done_step evidence
