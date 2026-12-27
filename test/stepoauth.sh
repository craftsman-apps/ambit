#!/usr/bin/env bash
# Step oauth: OAuth sign-in (oauth.*, docs/oauth.md), the part that runs without a person signing in: Hydra on a
# PostgreSQL database with TLS, its one signing key, the exact public routes, the network rules, the database checks
# and the way pods start. (The sign-in flow itself is added with ambit-auth.) The test makes its own PostgreSQL 17 and 15
# (test/oauth/postgres.yaml), certificates and passwords, and prints none of them. Nothing is exposed: the test reaches
# the pods through kubectl port-forward on random local ports. Run after `make install`.
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
source test/frontdoor/lib.sh
PUB=mcp-public.localtest.me
AUTH=auth.localtest.me
PYI=python@sha256:79e7a9b9ff1cbceff819f856fb374477792a5967759d94df266de7b7b4120e6f
L=ambitproject.dev/oauth-test=true
: > "$W/pids"
cleanup() {
  for p in $(cat "$W/pids" 2>/dev/null); do kill "$p" 2>/dev/null || true; done
  stop_forwards  # the forward loops of `forward` (test/frontdoor/lib.sh): their PIDs are in $W/forward.pids
  kubectl -n "$NS" delete pod -l "$L" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl -n kube-system delete pod -l "$L" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl -n "$NS" delete secret -l "$L" --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" delete statefulset,deployment,service,configmap -l "$L" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl -n "$NS" delete pvc -l "$L" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl -n "$NS" delete job ambit-hydra-janitor-e2e --ignore-not-found --wait=false >/dev/null 2>&1 || true
  kubectl -n "$NS" delete configmap ambit-offboarded ambit-agent-stops --ignore-not-found >/dev/null 2>&1 || true
}
trap 'rc=$?; cleanup; on_exit "$rc"' EXIT
rnd() { openssl rand -hex "${1:-16}"; }
OACHART=(charts/ambit) # check 21 sets the chart of the previous release for one call
oaset() { helm upgrade ambit "${OACHART[@]}" -n "$NS" -f charts/ambit/values-kind.yaml -f test/frontdoor/values.yaml -f test/oauth/values.yaml \
  --set frontDoor.rateLimit.perCredentialPerMinute=600 --set frontDoor.rateLimit.perSourcePerMinute=1000 --set frontDoor.rateLimit.perPodPerSecond=200 \
  --set "oauth.signIn.issuer=https://ambit-oauth-idp.$NS.svc" --set "oauth.auth.consoleURL=http://ambit-oauth-console.$NS.svc:8085" \
  ${OARL[@]+"${OARL[@]}"} ${OAREG[@]+"${OAREG[@]}"} --force-conflicts "$@" >/dev/null; }  # --force-conflicts: check 18's Argo CD-style re-apply owns fields of the chart's policies
# OAREG: from check 12 on the registration limits are high for every upgrade (the key rotation of check 15 upgrades too), because the checks register many clients
OAREG=()
# OARL: the sign-in buckets are far above what the checks send from one address (check 19 sets them back to the chart's values)
OARL=(--set oauth.rateLimit.discoveryPerMinute=100000 --set oauth.rateLimit.signInPerMinute=100000 --set oauth.rateLimit.tokenPerMinute=100000 --set oauth.rateLimit.bearerPerMinute=100000)
# oaset_real: the same, with the real console behind ambit-auth (the stand-in is for the sign-in checks of step 12)
oaset_real() { oaset --set "oauth.auth.consoleURL=" "$@"; }
freeport() { "${PY[@]}" -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])'; }
# adm POD METHOD PATH [json]: Hydra's admin API in one pod, through a port-forward to its loopback port 4446 (no token: a port-forward
# needs the right to forward ports in this namespace). Prints the HTTP status; the body is in $W/adm.
adm() {
  local pod=$1 m=$2 p=$3 port pid code
  port=$(freeport)
  kubectl -n "$NS" port-forward "pod/$pod" "$port:4446" >/dev/null 2>&1 & pid=$!
  for _ in $(seq 1 40); do (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null && break; sleep 0.3; done
  code=$(command curl -s -o "$W/adm" -w '%{http_code}' --max-time 20 -X "$m" ${4:+-H 'Content-Type: application/json' -d "$4"} "http://127.0.0.1:$port$p" || true)
  kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true
  echo "$code"
}
kids() { # kids POD SET: the key IDs of a set, space separated ("-" when the set does not exist)
  local c; c=$(adm "$1" GET "/admin/keys/$2")
  [[ "$c" == 404 ]] && { echo "-"; return; }
  [[ "$c" == 200 ]] || { echo "<$c>"; return; }
  "${PY[@]}" -c 'import json,sys;print(" ".join(sorted(k["kid"] for k in json.load(open(sys.argv[1]))["keys"])))' "$W/adm"
}
# auth PORT METHOD PATH [curl args]: one request to the sign-in host on a public Gateway pod. The status is printed, the body is in $W/au.
auth() {
  local port=$1 m=$2 p=$3; shift 3
  command curl -s -o "$W/au" -D "$W/auh" -w '%{http_code}' --max-time 15 --cacert "$W/ca.pem" --path-as-is --connect-to "$AUTH:443:127.0.0.1:$port" -X "$m" "$@" "https://$AUTH$p" || true
}
pubpods() { live_pods "$NS" -l gateway.networking.k8s.io/gateway-name=ambit-public --field-selector=status.phase=Running | paste -sd' ' -; }
hydra_ready() { kubectl -n "$NS" get pod "$1" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null; }
IMG=$(kubectl -n "$NS" get deploy ambit-console -o jsonpath='{.spec.template.spec.containers[0].image}')

# CI runs this step as three parts (the e2e parts g1 to g3: test/stepoauth1.sh to stepoauth3.sh), because the whole step took 33 minutes and a part
# should take about 15. OAUTH_PART is 1, 2 or 3; empty runs everything, in the order of the file. "infra" is the checks 1 to 10, "fd" is the set-up
# that every later check needs (a server on the front door, a key, the port-forwards, the helpers of the database checks). Check 0 (the install)
# and check 13 (the removal) are in every part. The sections below are not indented, so that a check keeps its lines.
case "${OAUTH_PART:-all}" in
  all) SECTIONS=" infra 12 fd 14 15 16 17 18 19 20 21 23 22 " ;;
  1) SECTIONS=" infra 12 fd 14 17 18 21 23 " ;;
  2) SECTIONS=" fd 15 " ;;
  3) SECTIONS=" fd 16 19 20 22 " ;;
  *) echo "OAUTH_PART must be 1, 2 or 3 (or empty for every check)"; exit 1 ;;
esac
runs() { [[ "$SECTIONS" == *" $1 "* ]]; }
# --- 0 · setup: certificates, two PostgreSQL servers with TLS only, their roles, the Secrets, the install
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=oauth-test-ca" -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign" -keyout "$W/dbca.key" -out "$W/dbca.pem" >/dev/null 2>&1
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=oauth-other-ca" -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign" -keyout "$W/other.key" -out "$W/other.pem" >/dev/null 2>&1
openssl req -newkey rsa:2048 -nodes -keyout "$W/pg.key" -out "$W/pg.csr" -subj "/CN=ambit-pg" >/dev/null 2>&1
SANS=""; for v in 17 15; do SANS+="DNS:ambit-pg$v.$NS.svc,DNS:ambit-pg$v.$NS.svc.cluster.local,"; done
printf 'subjectAltName=%s\nextendedKeyUsage=serverAuth\nbasicConstraints=CA:FALSE\n' "${SANS%,}" > "$W/pg.ext"
openssl x509 -req -in "$W/pg.csr" -CA "$W/dbca.pem" -CAkey "$W/dbca.key" -CAcreateserial -out "$W/pg.crt" -days 1 -extfile "$W/pg.ext" >/dev/null 2>&1
# the public certificate: one for both public host names (the same Secret serves both listeners)
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=$PUB" -addext "subjectAltName=DNS:$PUB,DNS:$AUTH" -keyout "$W/tls.key" -out "$W/ca.pem" >/dev/null 2>&1
kubectl -n "$NS" create secret tls ambit-public-tls --cert="$W/ca.pem" --key="$W/tls.key" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
SU=$(rnd); HP=$(rnd); SP=$(rnd); SYS=$(rnd 24)
sec() { kubectl -n "$NS" create secret generic "$@" --dry-run=client -o yaml | kubectl label --local -f - "$L" -o yaml | kubectl apply -f - >/dev/null; }
sec ambit-pg-tls --from-file=tls.crt="$W/pg.crt" --from-file=tls.key="$W/pg.key"
sec ambit-pg-superuser --from-literal=password="$SU"
sec ambit-oauth-db-ca --from-file=ca.crt="$W/dbca.pem"
sec ambit-oauth-wrong-ca --from-file=ca.crt="$W/other.pem"
sec ambit-oauth-hydra --from-literal=system="$SYS"
kubectl -n "$NS" apply -f test/oauth/postgres.yaml >/dev/null
for v in 17 15; do kubectl -n "$NS" rollout status "sts/ambit-pg$v" --timeout=300s >/dev/null; done
for v in 17 15; do
  kubectl -n "$NS" exec "ambit-pg$v-0" -- psql -q -U postgres -v ON_ERROR_STOP=1 \
    -c "CREATE ROLE hydra LOGIN PASSWORD '$HP' NOSUPERUSER CONNECTION LIMIT 40" -c "CREATE DATABASE hydra OWNER hydra" -c "CREATE DATABASE hydra_conc OWNER hydra" \
    -c "CREATE ROLE hydra_small LOGIN PASSWORD '$SP' NOSUPERUSER CONNECTION LIMIT 10" -c "CREATE DATABASE hydra_small OWNER hydra_small" >/dev/null
done
# dsn VERSION [ROLE PASSWORD DATABASE HOST-SUFFIX EXTRA]: the address Hydra gets; sslmode=verify-full unless EXTRA replaces it
dsn() {
  local v=$1 role=${2:-hydra} pw=${3:-$HP} db=${4:-hydra} host=${5-.$NS.svc} extra=${6:-sslmode=verify-full&sslrootcert=/ca/ca.crt&max_conns=8&max_idle_conns=4}
  echo "postgres://$role:$pw@ambit-pg$v$host:5432/$db?$extra"
}
sec ambit-oauth-db --from-literal=dsn="$(dsn 17)"
# the company's identity provider and the console's internal API: stand-ins (test/oauthtest), with a certificate of the test CA
IDPH="ambit-oauth-idp.$NS.svc"
openssl req -newkey rsa:2048 -nodes -keyout "$W/idp.key" -out "$W/idp.csr" -subj "/CN=$IDPH" >/dev/null 2>&1
printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\nbasicConstraints=CA:FALSE\n' "$IDPH" > "$W/idp.ext"
openssl x509 -req -in "$W/idp.csr" -CA "$W/dbca.pem" -CAkey "$W/dbca.key" -CAcreateserial -out "$W/idp.crt" -days 1 -extfile "$W/idp.ext" >/dev/null 2>&1
kubectl -n "$NS" create secret tls ambit-oauth-idp-tls --cert="$W/idp.crt" --key="$W/idp.key" --dry-run=client -o yaml | kubectl label --local -f - "$L" -o yaml | kubectl apply -f - >/dev/null
sec ambit-oauth-idp --from-literal=client-secret="$(rnd 24)"
sec ambit-oauth-cookie --from-literal=cookie="$(rnd 32)"
sec ambit-oauth-idp-ca --from-file=ca.crt="$W/dbca.pem"
kubectl -n "$NS" create configmap ambit-oauth-test --from-literal=issuer="https://$IDPH" --from-literal=redirect="https://$AUTH/callback" --dry-run=client -o yaml | kubectl label --local -f - "$L" -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$NS" apply -f test/oauth/auth-test.yaml >/dev/null
if [[ -n "${OAUTH_TEST_IMAGE:-}" ]]; then # own cluster: use the test images with this workspace's tag, not the shared local tags
  for d in "ambit-oauth-idp idp" "ambit-oauth-console console" "ambit-oauth-saas saas"; do
    set -- $d; kubectl -n "$NS" set image "deploy/$1" "$2=$OAUTH_TEST_IMAGE" >/dev/null
  done
fi
for d in ambit-oauth-idp ambit-oauth-console; do kubectl -n "$NS" rollout status "deploy/$d" --timeout=300s >/dev/null; done
# A retry (the e2e runs a failed step once more): the cleanup removed the PostgreSQL servers and their Secrets, and this run made new passwords, roles and Secrets.
# Hydra and ambit-auth of the first attempt are still there with the old ones (they read the Secrets when they start, and the chart's pod templates
# do not change when a Secret does), so they never become ready. Restart them now; on a first run they do not exist yet.
# The chart's templates go first (the first attempt may have stopped while Hydra named another Secret, as in check 5), then Hydra's pods are deleted, not
# rolled: a StatefulSet that has a pod that is not ready does not replace it by a rollout (check 5 deletes the pod too).
if kubectl -n "$NS" get sts/ambit-hydra >/dev/null 2>&1; then
  oaset
  kubectl -n "$NS" delete pod -l app.kubernetes.io/name=ambit-hydra --ignore-not-found --wait=false >/dev/null
  if kubectl -n "$NS" get deploy/ambit-auth >/dev/null 2>&1; then kubectl -n "$NS" rollout restart deploy/ambit-auth >/dev/null; fi
fi
oaset --wait --timeout 8m
kubectl -n "$NS" rollout status deploy/ambit-auth --timeout=300s >/dev/null
kubectl -n "$NS" rollout status sts/ambit-hydra --timeout=300s >/dev/null
wait_for 120 '[[ "$(hydra_ready ambit-hydra-0)" == True && "$(hydra_ready ambit-hydra-1)" == True ]]' ||
  fail "0 Hydra is not ready after the install: it may run with an older database password than the one of this run (a Secret change is read only at a restart of the pods): $(kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-hydra 2>&1)"
pass "0 installed: PostgreSQL 17 and 15 with TLS only, Hydra on 17 (2 pods), ambit-auth (2 pods), the public Gateway with the sign-in host"
cat "$W/ca.pem" "$W/dbca.pem" > "$W/allca.pem"
HYIMG=$(kubectl -n "$NS" get sts ambit-hydra -o jsonpath='{.spec.template.spec.containers[?(@.name=="hydra")].image}')
# helpers that checks 4, 6 and 16 share (check 16 may run without 4 and 6)
chk() { # chk NAME DSN [replicas [ca secret]]: runs check-database; prints "ok" or "refused", the log in $W/chk-NAME
  local n=chk-$1 ca=${4:-ambit-oauth-db-ca}
  kubectl -n "$NS" delete pod "$n" --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Pod
metadata: { name: $n, labels: { ambitproject.dev/oauth-test: "true" } }
spec:
  restartPolicy: Never
  containers:
    - name: c
      image: $IMG
      imagePullPolicy: IfNotPresent
      command: [/ambit-auth, check-database, --replicas=${3:-2}]
      env: [{ name: DSN, value: "$2" }]
      volumeMounts: [{ name: ca, mountPath: /ca }]
  volumes: [{ name: ca, secret: { secretName: $ca, items: [{ key: ca.crt, path: ca.crt }] } }]
EOF
  wait_for 90 "[[ \$(kubectl -n '$NS' get pod $n -o jsonpath='{.status.phase}') == Succeeded || \$(kubectl -n '$NS' get pod $n -o jsonpath='{.status.phase}') == Failed ]]" || { echo hung; return; }
  kubectl -n "$NS" logs "$n" > "$W/chk-$1" 2>&1 || true
  [[ $(kubectl -n "$NS" get pod "$n" -o jsonpath='{.status.phase}') == Succeeded ]] && echo ok || echo refused
}
want() { # want NAME ok|refused PATTERN DSN [replicas [ca]]
  local r; r=$(chk "$1" "$4" "${5:-2}" "${6:-ambit-oauth-db-ca}")
  [[ "$r" == "$2" ]] || fail "4 $1: $r, want $2: $(tail -c 400 "$W/chk-$1")"
  grep -q -- "$3" "$W/chk-$1" || fail "4 $1: the log must say '$3': $(tail -c 400 "$W/chk-$1")"
  ! grep -qE "$HP|$SU|$SP" "$W/chk-$1" || fail "4 $1: the log repeats a password"
}
phase_of() { kubectl -n "$NS" get pod "$1" -o jsonpath='{.status.phase}'; }
await() { wait_for 120 "[[ \$(phase_of $1) == Succeeded || \$(phase_of $1) == Failed ]]" || fail "6 $1 did not finish"; phase_of "$1"; }

if runs infra; then
# --- 1 · the pods start one at a time, and each key set holds exactly one key that Ambit created
t0=$(kubectl -n "$NS" get pod ambit-hydra-0 -o jsonpath='{.status.conditions[?(@.type=="Ready")].lastTransitionTime}')
c1=$(kubectl -n "$NS" get pod ambit-hydra-1 -o jsonpath='{.metadata.creationTimestamp}')
[[ "$c1" > "$t0" || "$c1" == "$t0" ]] || fail "1 pod 1 was created ($c1) before pod 0 was Ready ($t0)"
KA=$(kids ambit-hydra-0 hydra.jwt.access-token); KI=$(kids ambit-hydra-0 hydra.openid.id-token)
[[ "$KA" != *" "* && "$KA" != "-" && "$KA" != "<"* ]] || fail "1 the access-token set must hold one key, has: $KA"
[[ "$KI" != *" "* && "$KI" != "-" && "$KI" != "<"* ]] || fail "1 the id-token set must hold one key, has: $KI"
[[ "$(kids ambit-hydra-1 hydra.jwt.access-token)" == "$KA" ]] || fail "1 the two pods see different access-token keys"
for p in ambit-hydra-0 ambit-hydra-1; do
  n=$(kubectl -n "$NS" logs "$p" -c hydra | grep -c 'does not exist yet' || true)
  [[ "$n" == 0 ]] || fail "1 Hydra of $p created a key set by itself ($n times): the key must come from hydra-keys"
done
pass "1 pod 1 started after pod 0 was Ready; both key sets hold one key; Hydra created none itself"

# --- 2 · the public routes: exact paths and methods, nothing else of Hydra
at_case_where 2 AT-GHSA-8fhp-v8p4-x7gr
PODS=($(pubpods)); [[ ${#PODS[@]} -eq 2 ]] || fail "2 want 2 public gateway pods, have: ${PODS[*]}"
PA=$(forward "${PODS[0]}"); PB=$(forward "${PODS[1]}")
wait_for 180 '[[ $(auth "$PA" GET /.well-known/jwks.json) == 200 ]]' || fail "2 the JWKS is not served on the sign-in host: HTTP $(auth "$PA" GET /.well-known/jwks.json) $(head -c 200 "$W/au")"
for port in "$PA" "$PB"; do
  [[ $(auth "$port" GET /.well-known/jwks.json) == 200 ]] || fail "2 JWKS on a public pod: $(head -c 200 "$W/au")"
  "${PY[@]}" -c 'import json,sys;k=json.load(open(sys.argv[1]))["keys"];assert len(k)==2 and all("d" not in x for x in k), k;print(" ".join(sorted(x["kid"] for x in k)))' "$W/au" > "$W/jk" || fail "2 the JWKS must hold two public keys and no private part"
  grep -q "$KA" "$W/jk" || fail "2 the JWKS does not hold the access-token key $KA"
done
for p in /oauth2/token /oauth2/revoke; do
  c=$(auth "$PA" POST "$p" -d x=y); [[ "$c" == 400 || "$c" == 401 ]] && grep -q '"error"' "$W/au" || fail "2 POST $p without a client: HTTP $c $(head -c 200 "$W/au")"
done
# token and revoke pass the container hydra-public of Hydra's pod first: what Ambit's clients never use is refused there, before Hydra
# (internal/oauth/tokenfront.go), and every refusal is a line in that container's log (and a record, with the collector) that names the
# reason and the client, never the assertion or the token.
JWKHEAD=$(printf '{"alg":"RS256","jwk":{"kty":"RSA","n":"AQAB","e":"AQAB"}}' | openssl base64 -A | tr '+/' '-_' | tr -d '=').e30.c2ln
for t in "/oauth2/token|client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer&client_assertion=$JWKHEAD&grant_type=authorization_code&client_id=0b1c2d3e-aaaa-bbbb-cccc-1234567890ab" \
         "/oauth2/token|grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer&assertion=$JWKHEAD&client_id=0b1c2d3e-aaaa-bbbb-cccc-1234567890ab" \
         "/oauth2/revoke|client_assertion=$JWKHEAD&token=x&client_id=0b1c2d3e-aaaa-bbbb-cccc-1234567890ab" \
         "/oauth2/revoke|token=$JWKHEAD&client_id=0b1c2d3e-aaaa-bbbb-cccc-1234567890ab" "/oauth2/revoke|token=ory_rt_made-up.x&token=$JWKHEAD&client_id=0b1c2d3e-aaaa-bbbb-cccc-1234567890ab"; do
  p=${t%%|*}; b=${t#*|}
  c=$(auth "$PA" POST "$p" --data-raw "$b"); grep -q '"error":"invalid_request"' "$W/au" && [[ "$c" == 400 ]] || fail "2 POST $p with a client assertion, an assertion or a key in the token header: HTTP $c $(head -c 200 "$W/au")"
done
c=$(auth "$PA" POST /oauth2/token -H 'Content-Type: application/json' -d '{"grant_type":"refresh_token"}'); [[ "$c" == 400 ]] && grep -q '"error":"invalid_request"' "$W/au" || fail "2 POST /oauth2/token as JSON: HTTP $c $(head -c 200 "$W/au")"
head -c 40000 /dev/zero | tr '\0' x > "$W/big"
c=$(auth "$PA" POST /oauth2/revoke --data-urlencode "token@$W/big"); [[ "$c" == 413 ]] || fail "2 POST /oauth2/revoke with a body of 40 KB: HTTP $c, want 413"
c=$(auth "$PA" POST /oauth2/token --data-raw "grant_type=refresh_token&refresh_token=ory_rt_made-up.x&client_id=nobody"); [[ "$c" == 400 || "$c" == 401 ]] && grep -q '"error"' "$W/au" || fail "2 POST /oauth2/token with an unknown client: HTTP $c, want Hydra's error: $(head -c 200 "$W/au")"
# the form type in another spelling (letter case, white space, a parameter) is accepted, and Hydra answers it as it answers the plain form type above
ref_c=$c; ref_err=$(grep -o '"error":"[a-z_]*"' "$W/au" | head -1)
for ct in 'Application/X-WWW-Form-Urlencoded' 'application/x-www-form-urlencoded ; charset=UTF-8 ; x=y' '  application/x-www-form-urlencoded;charset=ISO-8859-1'; do
  c=$(auth "$PA" POST /oauth2/token -H "Content-Type: $ct" --data-raw "grant_type=refresh_token&refresh_token=ory_rt_made-up.x&client_id=nobody")
  [[ "$c" == "$ref_c" && "$(grep -o '"error":"[a-z_]*"' "$W/au" | head -1)" == "$ref_err" ]] && ! grep -q 'must be application/x-www-form-urlencoded' "$W/au" || fail "2 POST /oauth2/token with Content-Type '$ct': HTTP $c, want Hydra's answer to the plain form type ($ref_c $ref_err): $(head -c 200 "$W/au")"
done
FRONTLOG=$(for h in ambit-hydra-0 ambit-hydra-1; do kubectl -n "$NS" logs "$h" -c hydra-public 2>/dev/null; done)
grep -q 'oauth-token' <<<"$FRONTLOG" && grep -q 'client-assertion' <<<"$FRONTLOG" && grep -q 'jwk-header' <<<"$FRONTLOG" && grep -q '0b1c2d3e-aaaa-bbbb-cccc-1234567890ab' <<<"$FRONTLOG" || fail "2 the refusals of the front are not in the log of hydra-public with the area, the reason and the client"
! grep -q 'eyJ\|ory_rt_made-up' <<<"$FRONTLOG" || fail "2 the log of hydra-public repeats a refused assertion or token"
for p in /oauth2/register /.well-known/openid-configuration /userinfo /oauth2/device/auth /oauth2/device/verify /oauth2/sessions/logout /oauth2/fallbacks/error \
         /oauth2/fallbacks/consent /admin/keys/hydra.jwt.access-token /admin/clients /health/ready /health/alive /version /metrics/prometheus / /mcp /hooks/token /internal/stop /metrics /healthz \
         /oauth2//token /oauth2/token/ /OAUTH2/token '/oauth2/%74oken' /oauth2/./token /oauth2/x/../token /LOGIN /login/ /callback/ /consent/ /register/ /oauth2/auth/; do
  for m in GET POST; do
    c=$(auth "$PA" "$m" "$p" -d x=y)
    # /oauth2/./token and /oauth2/x/../token are the same path as /oauth2/token to a proxy that normalises; the others are not
    if [[ "$m" == POST && ( "$p" == /oauth2/./token || "$p" == /oauth2/x/../token || "$p" == '/oauth2/%74oken' ) ]]; then
      [[ "$c" == 404 || "$c" == 400 || "$c" == 401 ]] || fail "2 $m $p: HTTP $c"
    else
      [[ "$c" == 404 ]] || fail "2 $m $p on the sign-in host: HTTP $c, want 404: $(head -c 200 "$W/au")"
    fi
  done
done
for m in PUT DELETE PATCH OPTIONS HEAD; do
  for p in /oauth2/token /oauth2/revoke /.well-known/jwks.json; do
    c=$(auth "$PA" "$m" "$p"); [[ "$c" == 404 ]] || fail "2 $m $p: HTTP $c, want 404"
  done
done
[[ $(auth "$PA" GET /oauth2/token) == 404 && $(auth "$PA" GET /oauth2/revoke) == 404 && $(auth "$PA" POST /.well-known/jwks.json) == 404 ]] || fail "2 a wrong method on a Hydra path is not 404"
# Hydra's paths under the other public host name, and a request for another name, never reach Hydra
c=$(command curl -s -o "$W/au" -w '%{http_code}' --max-time 15 --cacert "$W/ca.pem" --resolve "$PUB:$PA:127.0.0.1" "https://$PUB:$PA/.well-known/jwks.json" || true)
[[ "$c" == 404 ]] || fail "2 the JWKS under the MCP host: HTTP $c"
c=$(command curl -sk -o "$W/au" -w '%{http_code}' --max-time 15 --resolve "other.localtest.me:$PA:127.0.0.1" "https://other.localtest.me:$PA/.well-known/jwks.json" || true)
[[ "$c" == 404 || "$c" == 000 ]] || fail "2 the JWKS under another host name: HTTP $c"
c=$(auth "$PA" GET /.well-known/jwks.json -H 'Host: console.localtest.me'); [[ "$c" == 404 ]] || fail "2 Host header console.localtest.me under the sign-in name: HTTP $c"
pass "2 on the sign-in host: JWKS (GET) reaches Hydra, token and revoke (POST) reach it through hydra-public, which refuses client assertions, assertion grants, a key in the revoked token's header, other form types and a body of 40 KB, and logs each refusal; 70 other paths, methods and path variants and other host names are 404"

# the admission policy: a change of the Hydra route that opens more than the chart wrote is refused (server-side dry run)
at_case_where 2 AT-GHSA-8fhp-v8p4-x7gr
for patch in '[{"op":"add","path":"/spec/rules/0/filters/-","value":{"type":"URLRewrite","urlRewrite":{"path":{"type":"ReplaceFullPath","replaceFullPath":"/admin/keys/hydra.jwt.access-token"}}}}]' \
  '[{"op":"replace","path":"/spec/rules/0/backendRefs/0/port","value":4445}]' \
  '[{"op":"replace","path":"/spec/rules/0/backendRefs/0/name","value":"ambit-hydra-admin"}]' \
  '[{"op":"add","path":"/spec/rules/0/matches/-","value":{"method":"GET","path":{"type":"Exact","value":"/oauth2/sessions/logout"}}}]' \
  '[{"op":"remove","path":"/spec/rules/0/matches/2"}]' \
  '[{"op":"replace","path":"/spec/parentRefs/0/sectionName","value":"https"}]' \
  '[{"op":"add","path":"/spec/rules/0/filters/0/requestHeaderModifier/remove","value":["authorization"]}]' \
  '[{"op":"replace","path":"/spec/hostnames/0","value":"*.example.com"}]'; do
  out=$(kubectl -n "$NS" patch httproute ambit-auth-hydra --type json -p "$patch" --dry-run=server 2>&1) && fail "2 the admission policy admitted a change of the Hydra route: $patch"
  grep -q "ambit-public-routes" <<<"$out" || fail "2 the change was refused, but not by the route policy: $patch: $(head -c 200 <<<"$out")"
done
for patch in '[{"op":"add","path":"/spec/rules/0/filters/-","value":{"type":"RequestMirror","requestMirror":{"backendRef":{"name":"ambit-hydra-admin","port":4445}}}}]' \
  '[{"op":"add","path":"/spec/rules/0/filters/-","value":{"type":"URLRewrite","urlRewrite":{"path":{"type":"ReplaceFullPath","replaceFullPath":"/admin/keys/hydra.jwt.access-token"}}}}]' \
  '[{"op":"remove","path":"/spec/rules/0/filters"}]' \
  '[{"op":"replace","path":"/spec/rules/0/filters/0/requestHeaderModifier/remove","value":["X-Ambit-User"]}]' \
  '[{"op":"replace","path":"/spec/rules/0/backendRefs/0/group","value":"other.example"}]'; do
  out=$(kubectl -n "$NS" patch httproute ambit-mcp-public --type json -p "$patch" --dry-run=server 2>&1) && fail "2 the admission policy admitted a change of the MCP route: $patch"
  grep -q "ambit-public-routes" <<<"$out" || fail "2 the change was refused, but not by the route policy: $patch: $(head -c 200 <<<"$out")"
done
# a change that keeps what the chart wrote is admitted: the policy refuses the change, not the route
kubectl -n "$NS" patch httproute ambit-auth-hydra --type json -p '[{"op":"replace","path":"/spec/rules/0/name","value":"token"}]' --dry-run=server >/dev/null 2>&1 || fail "2 a change that keeps the chart's route was refused"
pass "2 the route policy refuses a rewrite, a mirror, another header edit, another backend or port, an extra or a missing path, a wildcard host and another listener"

# --- 3 · who may reach Hydra (NetworkPolicy), and what the admin port asks for (a token of ambit-auth or the console)
at_case_where 3 AT-GHSA-p978-pfc5-vvv2
probe() { # probe NAME [label=value ...]: a pod that can run Python, with the given labels (PROBE_ARGS: more kubectl run arguments)
  local n=$1; shift
  kubectl -n "${PROBE_NS:-$NS}" delete pod "$n" --ignore-not-found --wait=true >/dev/null 2>&1 || true
  kubectl -n "${PROBE_NS:-$NS}" run "$n" --image="$PYI" --restart=Never --labels="$(IFS=,; echo "ambitproject.dev/oauth-test=true${*:+,$*}")" ${PROBE_ARGS:-} --command -- sleep 600 >/dev/null
}
reach() { # reach POD URL [TOKEN_FILE]: sets REACH_STATUS to the HTTP status, "no" (no connection within 4 s) or "exec-failed", and REACH_BODY to the first 160 characters of an error answer.
  local out
  out=$(kubectl -n "${PROBE_NS:-$NS}" exec "$1" -- python -c 'import sys,urllib.request,urllib.error
h={"Authorization":"Bearer "+open(sys.argv[2]).read().strip()} if len(sys.argv)>2 else {}
try: print(urllib.request.urlopen(urllib.request.Request(sys.argv[1],headers=h), timeout=4).status)
except urllib.error.HTTPError as e: print(e.code); print((e.read(160) or b"").decode("utf-8","replace").replace("\n"," "), end="")
except Exception as e: print("no")' "$2" ${3:+"$3"} 2>/dev/null) || { REACH_STATUS=exec-failed; REACH_BODY=""; return 0; }
  if [[ "$out" == *$'\n'* ]]; then REACH_STATUS=${out%%$'\n'*}; REACH_BODY=${out#*$'\n'}; else REACH_STATUS=$out; REACH_BODY=""; fi
}
expect_reach() { # expect_reach WANT POD URL [TOKEN_FILE]: one reach call; on a mismatch fails with the status and the short answer body, never the token
  local want=$1; shift
  reach "$@"
  [[ "$REACH_STATUS" == "$want" ]] || fail "3 $1 $2${3:+ ($3)}: got ${REACH_STATUS}${REACH_BODY:+ \"$REACH_BODY\"}, want $want"
}
put_token() { # put_token POD FILE TOKEN: sends TOKEN with the builtin printf through stdin (never on a command line or in the output); the pod must get every byte sent
  local pod=$1 file=$2 tok=$3 want got
  want=$(builtin printf '%s' "$tok" | wc -c | tr -d '[:space:]')
  builtin printf '%s' "$tok" | kubectl -n "${PROBE_NS:-$NS}" exec -i "$pod" -- sh -c 'cat > "$1"' sh "$file" || fail "3 the token for $pod could not be sent to $file"
  got=$(kubectl -n "${PROBE_NS:-$NS}" exec "$pod" -- sh -c 'wc -c < "$1"' sh "$file" 2>/dev/null | tr -d '[:space:]') || fail "3 the bytes of the token in $file of $pod could not be counted"
  [[ "$got" == "$want" ]] || fail "3 the token sent to $file of $pod did not arrive whole: $want bytes sent, $got in the pod"
}
HPUB=http://ambit-hydra-public:4444/health/ready; HADM=http://ambit-hydra-admin:4445/health/ready; HKEYS=http://ambit-hydra-admin:4445/admin/keys/hydra.jwt.access-token
probe np-other; probe np-auth app.kubernetes.io/name=ambit-auth; probe np-gw gateway.networking.k8s.io/gateway-name=ambit-public
probe np-agw app.kubernetes.io/name=agentgateway; probe np-private gateway.networking.k8s.io/gateway-name=ambit; probe np-console app.kubernetes.io/name=ambit-console
# ambit-auth's label and service account, with the token of that account for the API server (not for Hydra's admin API)
PROBE_ARGS='--overrides={"spec":{"serviceAccountName":"ambit-auth"}}' probe np-auth-sa app.kubernetes.io/name=ambit-auth
# a process in the host network of the node of ambit-hydra-0 (network policies do not limit what a pod receives from its own node)
HN=$(kubectl -n "$NS" get pod ambit-hydra-0 -o jsonpath='{.spec.nodeName}'); HIP=$(kubectl -n "$NS" get pod ambit-hydra-0 -o jsonpath='{.status.podIP}')
PROBE_NS=kube-system PROBE_ARGS="--overrides={\"spec\":{\"hostNetwork\":true,\"nodeName\":\"$HN\"}}" probe np-host
kubectl -n "$NS" wait pod -l "$L" --for=condition=Ready --timeout=180s >/dev/null
kubectl -n kube-system wait pod np-host --for=condition=Ready --timeout=180s >/dev/null
expect_reach no np-other "$HPUB"; expect_reach no np-other "$HADM"
expect_reach no np-private "$HPUB"; expect_reach no np-private "$HADM"
expect_reach 200 np-gw "$HPUB"; expect_reach no np-gw "$HADM"
expect_reach 200 np-agw "$HPUB"; expect_reach no np-agw "$HADM"
expect_reach 200 np-auth "$HPUB"
expect_reach 200 np-console "$HPUB"
# The label opens the port, and the admin API still refuses: no token, or a token that is not for Hydra's admin API.
for p in np-auth np-console; do
  expect_reach 401 $p "$HADM"; expect_reach 401 $p "$HKEYS"
done
expect_reach 401 np-auth-sa "$HKEYS" /var/run/secrets/kubernetes.io/serviceaccount/token
# #880: a token of ambit-auth made for the right audience (ambit-hydra-admin) is accepted by the API server (TokenReview says authenticated, with that audience),
# and the proxy still refuses it when it is bound to no pod: 401. The same account's token bound to a running pod passes (200). The tokens stay in shell variables
# and go to the pod with the builtin printf through stdin, never into a host file, a command line or the output; the pod's byte count is compared.
tok_unbound=$(kubectl -n "$NS" create token ambit-auth --audience ambit-hydra-admin --duration 10m) || fail "3 the token of ambit-auth that is bound to no pod could not be made"
put_token np-auth-sa /tmp/token-unbound "$tok_unbound"; unset tok_unbound
tok_pod=$(kubectl -n "$NS" create token ambit-auth --audience ambit-hydra-admin --duration 10m --bound-object-kind Pod --bound-object-name np-auth-sa) || fail "3 the token of ambit-auth that is bound to a pod could not be made"
put_token np-auth-sa /tmp/token-pod "$tok_pod"; unset tok_pod
expect_reach 401 np-auth-sa "$HKEYS" /tmp/token-unbound
expect_reach 401 np-auth-sa "$HADM" /tmp/token-unbound
expect_reach 200 np-auth-sa "$HADM" /tmp/token-pod
# From the node: Hydra's admin API is not on the pod's address (only on its loopback), and the proxy asks for the token.
PROBE_NS=kube-system expect_reach 401 np-host "http://$HIP:4445/admin/keys/hydra.jwt.access-token"
PROBE_NS=kube-system expect_reach no np-host "http://$HIP:4446/health/ready"
# Hydra's own public API is on loopback too: from the node and from ambit-auth's pod only the front (4444) answers
for h in ambit-hydra-0 ambit-hydra-1; do # the front answers on the pod address (4444), Hydra's own port (4443) does not, on either pod
  ip=$(kubectl -n "$NS" get pod $h -o jsonpath='{.status.podIP}')
  PROBE_NS=kube-system expect_reach no np-host "http://$ip:4443/health/ready"
done
expect_reach no np-auth "http://ambit-hydra-public:4443/health/ready"
# The front is reached on the Service: it refuses a client assertion for a caller inside the cluster too, and passes the health and key set endpoints
c=$(kubectl -n "$NS" exec np-auth -- python -c 'import urllib.request,urllib.error
r=urllib.request.Request("http://ambit-hydra-public:4444/oauth2/token",data=b"grant_type=authorization_code&client_assertion=x&client_id=0b1c2d3e-aaaa-bbbb-cccc-1234567890ab",headers={"Content-Type":"application/x-www-form-urlencoded"})
try: print(urllib.request.urlopen(r,timeout=4).status)
except urllib.error.HTTPError as e: print(e.code)' 2>/dev/null || echo exec-failed)
[[ "$c" == 400 ]] || fail "3 a client assertion sent to the Service ambit-hydra-public:4444 from inside the cluster: $c, want 400 from the front"
expect_reach 200 np-auth "http://ambit-hydra-public:4444/health/alive"
expect_reach 200 np-auth "http://ambit-hydra-public:4444/.well-known/jwks.json"
kubectl -n "$NS" delete pod -l "$L" --wait=false >/dev/null; kubectl -n kube-system delete pod np-host --wait=false >/dev/null
pass "3 Hydra's public port is open to the public Gateway, the controller, ambit-auth and the console only; the admin port to ambit-auth and the console only, and it answers 401 to their labels without their token, and to a token of ambit-auth with the right audience that is bound to no pod (a real TokenReview; the same token bound to a pod passes; also from the node); Hydra's admin API itself is on loopback only"

# --- 4 · the database check, one pod per case (the init container of Hydra's pods, run alone)
want pg17 ok 'postgresMajor=17' "$(dsn 17)"
want pg15 ok 'postgresMajor=15' "$(dsn 15)"
for m in disable allow prefer require verify-ca; do
  want "mode-$m" refused "sslmode=verify-full (it says $m)" "$(dsn 17 hydra "$HP" hydra .$NS.svc "sslmode=$m&sslrootcert=/ca/ca.crt&max_conns=8")"
done
want nomode refused 'sslmode=verify-full (it says (not set))' "$(dsn 17 hydra "$HP" hydra .$NS.svc 'sslrootcert=/ca/ca.crt&max_conns=8')"
want noca refused 'sslrootcert' "$(dsn 17 hydra "$HP" hydra .$NS.svc 'sslmode=verify-full&max_conns=8')"
want nopool refused 'max_conns' "$(dsn 17 hydra "$HP" hydra .$NS.svc 'sslmode=verify-full&sslrootcert=/ca/ca.crt')"
want wrongca refused 'certificate was not accepted' "$(dsn 17)" 2 ambit-oauth-wrong-ca
want wrongname refused 'certificate was not accepted' "$(dsn 17 hydra "$HP" hydra '')"          # the short Service name is not in the certificate
want superuser refused 'is a superuser' "$(dsn 17 postgres "$SU")"
want limit refused 'CONNECTION LIMIT' "$(dsn 17 hydra_small "$SP" hydra_small)" 2
want limitok ok 'database ok' "$(dsn 17 hydra_small "$SP" hydra_small)" 1
want badpw refused 'SQLSTATE 28P01' "$(dsn 17 hydra WRONG$HP)"
pass "4 the database check: 17 and 15 pass; sslmode disable, allow, prefer, require, verify-ca and none, no CA file, no pool limit, a wrong CA, a name that is not in the certificate, a superuser, too few connections and a wrong password are refused; no log repeats a password"

# --- 5 · a bad database address stops one pod, not the service
sec ambit-oauth-db-bad --from-literal=dsn="$(dsn 17 hydra "$HP" hydra .$NS.svc 'sslmode=require&sslrootcert=/ca/ca.crt&max_conns=8')"
oaset --set oauth.database.dsnSecret.name=ambit-oauth-db-bad
init_exit() { kubectl -n "$NS" get pod ambit-hydra-1 -o jsonpath='{.status.initContainerStatuses[?(@.name=="check-database")].lastState.terminated.exitCode}{.status.initContainerStatuses[?(@.name=="check-database")].state.terminated.exitCode}' 2>/dev/null; }
wait_for 180 '[[ "$(init_exit)" == 1* ]]' || fail "5 the database check of the new pod did not fail: exit '$(init_exit)'"
log=$(kubectl -n "$NS" logs ambit-hydra-1 -c check-database 2>&1) || true  # read first: grep -q on a pipe can end kubectl with SIGPIPE (#456)
if ! grep -q 'sslmode=verify-full (it says require)' <<<"$log"; then
  # The kubelet may have restarted the failed init container since; the message is then in the previous instance's log.
  prev=$(kubectl -n "$NS" logs ambit-hydra-1 -c check-database --previous 2>&1) || true
  if ! grep -q 'sslmode=verify-full (it says require)' <<<"$prev"; then
    fail "5 the pod's log does not name the fix: current: $(tail -c 150 <<<"$log"); previous: $(tail -c 150 <<<"$prev")"
  fi
fi
[[ "$(hydra_ready ambit-hydra-0)" == True ]] || fail "5 pod 0 must keep serving while pod 1 is refused"
[[ $(auth "$PA" GET /.well-known/jwks.json) == 200 ]] || fail "5 the JWKS must still be served from pod 0"
# A StatefulSet does not replace a pod that failed its start when the template is fixed: the operator deletes it (docs/oauth.md).
oaset
kubectl -n "$NS" delete pod ambit-hydra-1 --wait=true >/dev/null
kubectl -n "$NS" rollout status sts/ambit-hydra --timeout=300s >/dev/null
pass "5 a Secret with sslmode=require stops the roll-out at the first pod with a message that names the fix; the other pod keeps serving; the right Secret and a deleted pod recover"

# --- 6 · migrations: two runs at the same time on an empty database (Hydra v26.2.0 can fail one of them: that is why the pods start one at a time), then a repeat
sec ambit-oauth-db-conc --from-literal=dsn="$(dsn 15 hydra "$HP" hydra_conc)"
mig() { # mig NAME: Hydra's migration against the empty database hydra_conc on PostgreSQL 15
  kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Pod
metadata: { name: $1, labels: { ambitproject.dev/oauth-test: "true" } }
spec:
  restartPolicy: Never
  containers:
    - name: m
      image: $HYIMG
      args: [migrate, sql, up, -e, --yes]
      env: [{ name: DSN, valueFrom: { secretKeyRef: { name: ambit-oauth-db-conc, key: dsn } } }]
      volumeMounts: [{ name: ca, mountPath: /ca }]
  volumes: [{ name: ca, secret: { secretName: ambit-oauth-db-ca, items: [{ key: ca.crt, path: ca.crt }] } }]
EOF
}
mig mig-a; mig mig-b
pa=$(await mig-a); pb=$(await mig-b)
# Hydra v26.2.0 can fail both runs of an empty database that start together (a race on its first table): what matters is that a
# run on its own then succeeds, as the retry of a pod's init container does
echo "  two at the same time: $pa and $pb"
for m in mig-a mig-b; do [[ $(phase_of $m) == Succeeded ]] || kubectl -n "$NS" logs $m 2>&1 | grep -iE "SQLSTATE|level=error" | head -2 | cut -c1-200 | sed "s/^/  (expected, from the migration of this check that failed: $m) /"; done
mig mig-c
[[ $(await mig-c) == Succeeded ]] || fail "6 a repeat of the migration must succeed whatever the first two did: $(kubectl -n "$NS" logs mig-c | tail -c 400)"
pass "6 two migrations of an empty PostgreSQL 15 database started together: $pa and $pb (they may fail if they overlap: the pods start one at a time); a run on its own then succeeds"

# --- 7 · another database: PostgreSQL 15 (a new, empty database gets its own key), then back to 17 (its key is still there)
sec ambit-oauth-db-15 --from-literal=dsn="$(dsn 15)"
oaset --set oauth.database.dsnSecret.name=ambit-oauth-db-15 --wait --timeout 8m
kubectl -n "$NS" rollout status sts/ambit-hydra --timeout=300s >/dev/null
K15=$(kids ambit-hydra-0 hydra.jwt.access-token)
[[ "$K15" != "$KA" && "$K15" != *" "* && "$K15" != "-" && "$K15" != "<"* && "$(kids ambit-hydra-1 hydra.jwt.access-token)" == "$K15" ]] || fail "7 on the new PostgreSQL 15 database both pods must see one new key, got $K15 and $(kids ambit-hydra-1 hydra.jwt.access-token) (old $KA)"
wait_for 60 '[[ $(auth "$PA" GET /.well-known/jwks.json) == 200 ]]' || fail "7 no JWKS on PostgreSQL 15"
grep -q "$K15" "$W/au" || fail "7 the JWKS does not hold the new key"
oaset --wait --timeout 8m
kubectl -n "$NS" rollout status sts/ambit-hydra --timeout=300s >/dev/null
[[ "$(kids ambit-hydra-0 hydra.jwt.access-token)" == "$KA" && "$(kids ambit-hydra-1 hydra.jwt.access-token)" == "$KA" ]] || fail "7 back on PostgreSQL 17 the first key must be there again"
pass "7 on PostgreSQL 15 (empty database): migrated, one new key, JWKS served; back on 17: the first key is there again"

# --- 8 · a second key in a signing set takes the pods out of service; removing it brings them back
[[ $(adm ambit-hydra-0 POST /admin/keys/hydra.jwt.access-token '{"alg":"RS256","use":"sig"}') == 201 ]] || fail "8 could not add a key: $(head -c 200 "$W/adm")"
wait_for 90 '[[ "$(hydra_ready ambit-hydra-0)" != True && "$(hydra_ready ambit-hydra-1)" != True ]]' || fail "8 a set with two keys must make both pods NotReady"
log=$(kubectl -n "$NS" logs ambit-hydra-0 -c hydra-keys --tail=5 2>&1) || true
grep -q 'holds 2 keys' <<<"$log" || fail "8 the log must say the set holds 2 keys"
c=$(auth "$PA" GET /.well-known/jwks.json); [[ "$c" != 200 ]] || fail "8 the JWKS is still served with two signing keys"
K2=$(kids ambit-hydra-0 hydra.jwt.access-token); EXTRA=$(tr ' ' '\n' <<<"$K2" | grep -vx "$KA")
[[ $(adm ambit-hydra-0 DELETE "/admin/keys/hydra.jwt.access-token/$EXTRA") == 204 ]] || fail "8 could not remove the extra key"
wait_for 90 '[[ "$(hydra_ready ambit-hydra-0)" == True && "$(hydra_ready ambit-hydra-1)" == True ]]' || fail "8 the pods are not Ready again after the extra key was removed"
wait_for 60 '[[ $(auth "$PA" GET /.well-known/jwks.json) == 200 ]]' || fail "8 no JWKS after recovery"
pass "8 a second signing key: both pods NotReady and the JWKS not served; removed: Ready again"

# --- 9 · restarts keep the key
kubectl -n "$NS" delete pod ambit-hydra-0 --wait=true >/dev/null
kubectl -n "$NS" rollout status sts/ambit-hydra --timeout=300s >/dev/null
[[ "$(kids ambit-hydra-0 hydra.jwt.access-token)" == "$KA" ]] || fail "9 pod 0 came back with another key"
kubectl -n "$NS" delete pod -l app.kubernetes.io/name=ambit-hydra --wait=true >/dev/null
kubectl -n "$NS" rollout status sts/ambit-hydra --timeout=300s >/dev/null
[[ "$(kids ambit-hydra-0 hydra.jwt.access-token)" == "$KA" && "$(kids ambit-hydra-1 hydra.jwt.access-token)" == "$KA" ]] || fail "9 after both pods restarted the key changed"
for p in ambit-hydra-0 ambit-hydra-1; do
  n=$(kubectl -n "$NS" logs "$p" -c hydra | grep -c 'does not exist yet' || true); [[ "$n" == 0 ]] || fail "9 Hydra of $p created a key set by itself"
done
pass "9 one pod restarted, then both: the signing key is the same, and Hydra created none itself"
# A rolling update (what a Helm upgrade does to the pods) takes one pod at a time, and the next one only after the first is Ready again (its
# readiness is the front's /health/ready through Hydra): at every moment of it one pod is Ready, and the token requests that reach the
# Service are not refused.
kubectl -n "$NS" rollout restart sts/ambit-hydra >/dev/null
LOW=2; N=0
until kubectl -n "$NS" rollout status sts/ambit-hydra --timeout=1s >/dev/null 2>&1; do
  # Ready, and not being deleted (a pod that is being deleted is out of the Service's endpoints while its Ready condition is still True)
  R=$(kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-hydra -o json | "${PY[@]}" -c 'import json,sys
print(sum(1 for p in json.load(sys.stdin)["items"] if not p["metadata"].get("deletionTimestamp") and any(c["type"]=="Ready" and c["status"]=="True" for c in p["status"].get("conditions",[]))))' || echo 0)
  (( R < LOW )) && LOW=$R
  (( ++N < 400 )) || fail "9 the rolling update of Hydra's pods did not finish in 400 s"
  sleep 1
done
(( LOW >= 1 )) || fail "9 during the rolling update of Hydra's pods no pod was Ready at one moment (both restarted at the same time)"
pass "9 a rolling update of Hydra's pods keeps one pod Ready all the time (lowest count seen: $LOW)"

# --- 10 · no secret outside a Secret: not in any object of the chart, not in a log
{
  helm get manifest ambit -n "$NS"
  # not the test's own pods: check pods of step 4 carry a DSN as a plain value on purpose
  kubectl -n "$NS" get configmap,statefulset,deployment,pod -l '!ambitproject.dev/oauth-test' -o yaml
  for p in ambit-hydra-0 ambit-hydra-1; do for c in check-database migrate hydra hydra-keys hydra-admin; do kubectl -n "$NS" logs "$p" -c "$c" 2>&1 || true; done; done
} > "$W/everything"
for s in "$HP" "$SU" "$SP" "$SYS"; do ! grep -q "$s" "$W/everything" || fail "10 a password or key shows in the chart's objects or in a log"; done
pass "10 the database password, the superuser password and the system secret are in no ConfigMap, StatefulSet, pod spec, Helm manifest or log"
fi

if runs 12; then
# --- 12 · the sign-in itself: discovery, registration, the code flow at the company's identity provider, consent, tokens, refresh,
#         stop and offboarding of a refresh, two sign-ins in one browser, what is refused, the limits, a restart (test/oauthtest/flow.py)
kubectl -n "$NS" rollout status deploy/ambit-auth --timeout=300s >/dev/null
PODS=($(pubpods)); PA=$(forward "${PODS[0]}")
IDPP=$(freeport); kubectl -n "$NS" port-forward svc/ambit-oauth-idp "$IDPP:443" >/dev/null 2>&1 & echo $! >> "$W/pids"
CONP=$(freeport); kubectl -n "$NS" port-forward svc/ambit-oauth-console "$CONP:8085" >/dev/null 2>&1 & echo $! >> "$W/pids"
wait_for 60 '(exec 3<>"/dev/tcp/127.0.0.1/$IDPP") 2>/dev/null && (exec 3<>"/dev/tcp/127.0.0.1/$CONP") 2>/dev/null' || fail "12 port-forwards"
flow() { GW_PORT=$PA IDP_PORT=$IDPP CA_FILE="$W/allca.pem" AUTH_HOST=$AUTH MCP_HOST=$PUB IDP_HOST=$IDPH CONSOLE_URL="http://127.0.0.1:$CONP" KUBECTL="kubectl -n $NS" KUBECTL_CONSOLE="kubectl -n $NS --as=system:serviceaccount:$NS:ambit-console --as-user-extra=authentication.kubernetes.io/pod-name=oauth-test" \
  "${PY[@]}" test/oauthtest/flow.py "$@" || fail "12 the sign-in checks failed (see FAIL lines above)"; }
# the registration limit first, at its default of 10 per hour and address (the counter is per hour: nothing registered before)
flow limits
# then the limit is raised, so that the many registrations of the other checks pass
OAREG=(--set oauth.registration.dynamic.perSourcePerHour=1000 --set oauth.registration.dynamic.globalPerHour=1000 --set oauth.registration.dynamic.maxClients=5000)
oaset --set oauth.registration.dynamic.perSourcePerHour=1000 --set oauth.registration.dynamic.globalPerHour=1000 --set oauth.registration.dynamic.maxClients=5000 --wait --timeout 8m
wait_rl "$NS" "unit=HOUR requests_per_unit=1000"  # the Gateway counts registrations too: its limit must be the new one before the checks register
kubectl -n "$NS" rollout status deploy/ambit-auth --timeout=300s >/dev/null
flow
pass "12 the sign-in flow and its refusals"
fi

# --- 14 · tokens at the public Gateway, with the real console behind ambit-auth (test/oauthtest/gateway.py)
# The 401 challenge, the metadata, the consented scope and nothing else, changed and forged tokens, offboarding, the emergency block (also with
# Hydra down), API keys on the same route, a restart of the console. A server on the front door, an AccessRule for everyone, and a key.
if runs fd; then
G=ambitproject.dev
OAREG=(--set oauth.registration.dynamic.perSourcePerHour=1000 --set oauth.registration.dynamic.globalPerHour=1000 --set oauth.registration.dynamic.maxClients=5000)  # as in check 12, which a part may not run
oaset_real --set oauth.registration.dynamic.perSourcePerHour=1000 --set oauth.registration.dynamic.globalPerHour=1000 --set oauth.registration.dynamic.maxClients=5000 --wait --timeout 8m
wait_rl "$NS" "unit=HOUR requests_per_unit=1000"  # the Gateway counts registrations too: its limit must be the new one before the checks register
kubectl -n "$NS" rollout status deploy/ambit-auth --timeout=300s >/dev/null
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null
kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: $G/v1alpha1
kind: AccessRule
metadata: { name: oauth-time, labels: { ambitproject.dev/oauth-test: "true" } }
spec: { allSignedIn: true, servers: [{ name: time }, { name: everything }] }
EOF
kubectl -n "$NS" rollout status deploy/ambit-guard --timeout=300s >/dev/null || fail "14 ambit-guard is not running"
kubectl -n "$NS" wait "servers.$G" time everything --for=condition=Ready --timeout=300s >/dev/null || fail "14 servers not Ready"
kubectl -n "$NS" wait "servers.$G" time everything --for=condition=ToolsPinned --timeout=300s >/dev/null || fail "14 tools not pinned"
kubectl -n "$NS" patch "servers.$G" time --type merge -p '{"spec":{"frontDoor":{"enabled":true,"acceptUnmaskedServerMessages":true}}}' >/dev/null
kubectl -n "$NS" patch "servers.$G" everything --type merge -p '{"spec":{"frontDoor":{"enabled":true,"acceptUnmaskedServerMessages":true}}}' >/dev/null
wait_for 120 "kubectl -n '$NS' get agentgatewaybackend ambit-mcp-public >/dev/null && kubectl -n '$NS' get agentgatewaypolicy ambit-mcp-public-access >/dev/null" || fail "14 no public backend"
kubectl -n "$NS" wait agentgatewaybackend/ambit-mcp-public --for=condition=Accepted --timeout=120s >/dev/null || fail "14 public backend not accepted"
wait_for 120 't=$(kubectl -n "'"$NS"'" get agentgatewaybackend ambit-mcp-public -o jsonpath="{.spec.mcp.targets[*].name}" 2>/dev/null); [[ " $t " == *" time "* && " $t " == *" everything "* ]]' ||
  fail "14 the public backend does not hold both front-door servers: $(kubectl -n "$NS" get agentgatewaybackend ambit-mcp-public -o jsonpath='{.spec.mcp.targets[*].name}' 2>/dev/null)"
accepted() { kubectl -n "$NS" get agentgatewaypolicy "$1" -o jsonpath='{.status.ancestors[*].conditions[?(@.type=="Accepted")].status}' 2>/dev/null; }
wait_for 120 '[[ "$(accepted ambit-mcp-public-oauth)" == *True* && "$(accepted ambit-mcp-public-auth)" == *True* ]]' || fail "14 the token or key policy is not accepted: oauth '$(accepted ambit-mcp-public-oauth)' keys '$(accepted ambit-mcp-public-auth)': $(kubectl -n "$NS" get agentgatewaypolicy ambit-mcp-public-oauth ambit-mcp-public-auth -o jsonpath='{range .items[*]}{.metadata.name}: {.status.ancestors[*].conditions[*].message}{"\n"}{end}')"
# The console counts the keys a person made in the last hour (at most 10) in its memory: restart it, so that a second run of the
# step on the same cluster (retry-once.sh) can make its keys again. mkkey waits for the new pod to take the key Lease (503).
kubectl -n "$NS" rollout restart deploy/ambit-console >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-console --timeout=300s >/dev/null || fail "14 ambit-console did not restart"
PW=$(admin_pw)
sign_in local admin@ambit.local "$PW"
mkkey oauth-key mcp; OKEY=$KEY; OKID=$KID
# Five more keys for the bucket checks (19): a key has its own count of 60 a minute, and a check of one address uses up to 36 calls: every use of a valid key has a key of its own.
for kl in B C D E F; do mkkey "oauth-key-$kl" mcp; eval "OKEY$kl=\$KEY"; done; KEY=$OKEY
cleanup_keys() { for id in ${KEYIDS[@]+"${KEYIDS[@]}"}; do api DELETE "/api/keys/$id" >/dev/null 2>&1 || true; done; kubectl -n "$NS" delete "accessrules.$G" oauth-time --ignore-not-found >/dev/null 2>&1 || true
  for s in time everything; do kubectl -n "$NS" patch "servers.$G" "$s" --type json -p '[{"op":"remove","path":"/spec/frontDoor"}]' >/dev/null 2>&1 || true; done; }
trap 'rc=$?; cleanup_keys; cleanup; on_exit "$rc"' EXIT
PODS=($(pubpods)); [[ ${#PODS[@]} -eq 2 ]] || fail "14 want 2 public gateway pods, have: ${PODS[*]}"
PA=$(forward "${PODS[0]}"); PB=$(forward "${PODS[1]}")
IDPP=$(freeport); kubectl -n "$NS" port-forward svc/ambit-oauth-idp "$IDPP:443" >/dev/null 2>&1 & echo $! >> "$W/pids"
CONP=$(freeport); kubectl -n "$NS" port-forward svc/ambit-oauth-console "$CONP:8085" >/dev/null 2>&1 & echo $! >> "$W/pids"
wait_for 60 '(exec 3<>"/dev/tcp/127.0.0.1/$IDPP") 2>/dev/null && (exec 3<>"/dev/tcp/127.0.0.1/$CONP") 2>/dev/null' || fail "14 port-forwards"
dbo() { GW_PORT=$PA GW_PORTS="$PA,$PB" IDP_PORT=$IDPP CA_FILE="$W/allca.pem" AUTH_HOST=$AUTH MCP_HOST=$PUB IDP_HOST=$IDPH CONSOLE_URL="http://127.0.0.1:$CONP" KUBECTL="kubectl -n $NS" \
  HTTP_TIMEOUT=60 KEY="$OKEY" ONE_TOOL=time_get_current_time "${PY[@]}" test/oauthtest/dbops.py "$@"; }
now() { "${PY[@]}" -c 'import time;print("%.2f" % time.time())'; }
live() { echo "$(kubectl -n "$NS" get svc ambit-pg17 -o jsonpath='{.spec.selector.app}')-0"; }  # the pod the name ambit-pg17 points to
psq() { kubectl -n "$NS" exec "$(live)" -c postgres -- psql -q -At -U postgres -d hydra -c "$1"; }
hydra_both_ready() { [[ "$(hydra_ready ambit-hydra-0)" == True && "$(hydra_ready ambit-hydra-1)" == True ]]; }
jwks_ok() { [[ $(auth "$PA" GET /.well-known/jwks.json) == 200 ]]; }
fi
if runs 14; then
# A token with a valid signature but two audiences: the test signs it with Hydra's own key (read through a port-forward to the Hydra pod, which the
# NetworkPolicy does not stop) and a small signer built from test/oauthtest (check 3 of gateway.py, "audience").
HAP=$(freeport); kubectl -n "$NS" port-forward pod/ambit-hydra-0 "$HAP:4446" >/dev/null 2>&1 & echo $! >> "$W/pids"
wait_for 30 '(exec 3<>"/dev/tcp/127.0.0.1/$HAP") 2>/dev/null' || fail "14 port-forward to Hydra's admin port"
curl -s "http://127.0.0.1:$HAP/admin/keys/hydra.jwt.access-token" | uv run --no-project python -c 'import json,sys;json.dump(json.load(sys.stdin)["keys"][0],open(sys.argv[1],"w"))' "$W/signing.jwk" || fail "14 the signing key could not be read"
chmod 600 "$W/signing.jwk"; go build -o "$W/oauthmint" ./test/oauthtest || fail "14 build the test signer"
GW_PORT=$PA GW_PORTS="$PA,$PB" IDP_PORT=$IDPP CA_FILE="$W/allca.pem" AUTH_HOST=$AUTH MCP_HOST=$PUB IDP_HOST=$IDPH CONSOLE_URL="http://127.0.0.1:$CONP" KUBECTL="kubectl -n $NS" \
  MINT="$W/oauthmint" SIGNING_JWK="$W/signing.jwk" STOPCTL="$PWD/test/oauthtest/stopctl.sh" ADMIN_PW="$PW" HTTP_TIMEOUT=90 KEY="$OKEY" KEY_ID="$OKID" ONE_TOOL=time_get_current_time "${PY[@]}" test/oauthtest/gateway.py || fail "14 the gateway checks failed (see FAIL lines above)"
pass "14 tokens at the public Gateway"
fi

if runs 15; then
# --- 15 · the emergency rotation of the signing keys (test/oauthtest/rotate.py): the JWKS failures J1 to J3, a rotation that fails while Hydra is down (E2),
# the rotation itself with the check on every proxy (R0 to R7), and the time that it takes (a gateway fetches the keys every 5 minutes)
GW_PORT=$PA GW_PORTS="$PA,$PB" IDP_PORT=$IDPP CA_FILE="$W/allca.pem" AUTH_HOST=$AUTH MCP_HOST=$PUB IDP_HOST=$IDPH CONSOLE_URL="http://127.0.0.1:$CONP" KUBECTL="kubectl -n $NS" \
  STOPCTL="$PWD/test/oauthtest/stopctl.sh" ADMIN_PW="$PW" HTTP_TIMEOUT=90 KEY="$OKEY" ONE_TOOL=time_get_current_time "${PY[@]}" test/oauthtest/rotate.py || fail "15 the signing key checks failed (see FAIL lines above)"
pass "15 emergency rotation of the signing keys"
fi

if runs 16; then
# --- 16 · PostgreSQL operations (docs/oauth.md, "Operations"): TLS only, the pool, a dump, a restore into another instance and a name moved
#         to it, a crash, a 30 second outage, and what a rollback by `hydra migrate sql down` does. Names P1 to P6 are those of the design.
#         What the people see is checked with real grants (test/oauthtest/dbops.py). Needs the real console (check 14).
oaset_real --set oauth.registration.dynamic.perSourcePerHour=1000 --wait --timeout 8m
kubectl -n "$NS" rollout status deploy/ambit-console --timeout=300s >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-auth --timeout=300s >/dev/null
reforward
[[ ${#PODS[@]} -eq 2 && "${PODS[0]}" != "${PODS[1]}" ]] || fail "16 want two different public gateway pods, have: ${PODS[*]}"
dbo grants 4 "$W/g.json" 0 >/dev/null || fail "16 could not make four connections (grants) to keep"
for i in 0 1 2 3; do [[ "$(dbo refresh "$W/g.json" $i)" == "200 " ]] || fail "16 grant $i does not refresh before the tests"; done

# P1: TLS only. A connection without TLS is refused by the server; every connection of Hydra uses TLS.
out=$(kubectl -n "$NS" exec ambit-pg17-0 -c postgres -- env PGPASSWORD="$HP" psql "host=127.0.0.1 sslmode=disable user=hydra dbname=hydra" -c 'select 1' 2>&1 || true)
grep -qE 'pg_hba.conf (rejects|entry)' <<<"$out" || fail "16 P1 a connection without TLS must be refused by the server, got: $(head -c 200 <<<"$out")"
! grep -q "$HP" <<<"$out" || fail "16 P1 the refusal repeats the password"
TLSV=$(kubectl -n "$NS" exec ambit-pg17-0 -c postgres -- env PGPASSWORD="$HP" psql -q -At "host=127.0.0.1 sslmode=require user=hydra dbname=hydra" -c 'select version from pg_stat_ssl where pid = pg_backend_pid()')
[[ "$TLSV" == TLSv1.* ]] || fail "16 P1 the session must use TLS, got '$TLSV'"
SSLC=$(psq "select count(*) filter (where s.ssl), count(*) filter (where not s.ssl) from pg_stat_activity a join pg_stat_ssl s on s.pid = a.pid where a.usename = 'hydra'")
[[ "$SSLC" == [1-9]*"|0" ]] || fail "16 P1 every connection of Hydra must use TLS (with TLS | without): $SSLC"
pass "16 P1 PostgreSQL 17: a connection without TLS is refused; a session with TLS uses $TLSV; Hydra's connections (with TLS | without) = $SSLC"

# P3: the pool. 60 concurrent clients straight to both Hydra pods for 15 s: the database sees at most pods x max_conns connections of the role.
HPA=$(freeport); HPB=$(freeport)
kubectl -n "$NS" port-forward pod/ambit-hydra-0 "$HPA:4444" >/dev/null 2>&1 & echo $! >> "$W/pids"
kubectl -n "$NS" port-forward pod/ambit-hydra-1 "$HPB:4444" >/dev/null 2>&1 & echo $! >> "$W/pids"
wait_for 30 '(exec 3<>"/dev/tcp/127.0.0.1/$HPA") 2>/dev/null && (exec 3<>"/dev/tcp/127.0.0.1/$HPB") 2>/dev/null' || fail "16 P3 port-forwards to Hydra"
( for _ in $(seq 1 12); do psq "select count(*) from pg_stat_activity where usename = 'hydra'"; sleep 1; done > "$W/conns" 2>/dev/null ) & SAMPLER=$!
dbo load 15 60 "$W/load.json" "$HPA" "$HPB" >/dev/null
wait "$SAMPLER" 2>/dev/null || true
MAXC=$(sort -n "$W/conns" | tail -1)
"${PY[@]}" -c 'import json,sys
r=json.load(open(sys.argv[1])); c=r["codes"]
print("   %d requests, p50 %d ms, p95 %d ms, statuses %s" % (r["requests"], r["p50_ms"], r["p95_ms"], c))
assert set(c) <= {"400", "401"}, c' "$W/load.json" || fail "16 P3 under load Hydra must answer 4xx for a made-up token and nothing else: $(cat "$W/load.json")"
[[ -n "$MAXC" && "$MAXC" -le 16 ]] || fail "16 P3 the role used $MAXC connections, more than 2 pods x max_conns 8"
pass "16 P3 60 concurrent clients for 15 s on both pods: at most $MAXC database connections (limit 2 x 8 = 16), no error answer"

# P4: a logical dump of the live database.
kubectl -n "$NS" exec ambit-pg17-0 -c postgres -- rm -f /tmp/hydra.dump
t0=$(now)
kubectl -n "$NS" exec ambit-pg17-0 -c postgres -- pg_dump -Fc -U postgres -d hydra -f /tmp/hydra.dump
t1=$(now)
DUMPB=$(kubectl -n "$NS" exec ambit-pg17-0 -c postgres -- stat -c %s /tmp/hydra.dump)
CL0=$(psq "select count(*) from hydra_client"); RF0=$(psq "select count(*) from hydra_oauth2_refresh"); FL0=$(psq "select count(*) from hydra_oauth2_flow")
[[ "$DUMPB" -gt 1000 && "$CL0" -gt 3 && "$RF0" -gt 3 ]] || fail "16 P4 dump $DUMPB bytes, clients $CL0, refresh tokens $RF0"
DUMPS=$("${PY[@]}" -c "print(round($t1 - $t0, 1))")
pass "16 P4 pg_dump -Fc of the live database: $DUMPB bytes in $DUMPS s ($CL0 clients, $RF0 refresh tokens, $FL0 login and consent records)"

# A grant that refreshes AFTER the backup: its new refresh token is not in the dump.
[[ "$(dbo refresh "$W/g.json" 1)" == "200 " ]] || fail "16 grant 1 does not refresh after the dump"

# P5: restore into a new instance, then move the name ambit-pg17 to it and stop the old one, while probes run for 80 s.
kubectl -n "$NS" scale sts/ambit-pg17r --replicas=1 >/dev/null
kubectl -n "$NS" rollout status sts/ambit-pg17r --timeout=300s >/dev/null
# the dump leaves the database pod as a file on this machine (as the runbook says), then goes into the new one
kubectl -n "$NS" exec ambit-pg17-0 -c postgres -- cat /tmp/hydra.dump > "$W/hydra.dump"
[[ "$(wc -c < "$W/hydra.dump" | tr -d ' ')" == "$DUMPB" ]] || fail "16 P5 the dump that came out of the pod has $(wc -c < "$W/hydra.dump") bytes, not $DUMPB"
kubectl -n "$NS" cp -c postgres "$W/hydra.dump" ambit-pg17r-0:/tmp/hydra.dump
[[ "$(kubectl -n "$NS" exec ambit-pg17r-0 -c postgres -- stat -c %s /tmp/hydra.dump)" == "$DUMPB" ]] || fail "16 P5 the dump did not arrive whole in the new database pod"
kubectl -n "$NS" exec ambit-pg17r-0 -c postgres -- psql -q -U postgres -v ON_ERROR_STOP=1 -c "CREATE ROLE hydra LOGIN PASSWORD '$HP' NOSUPERUSER CONNECTION LIMIT 40" -c "CREATE DATABASE hydra OWNER hydra" >/dev/null
t0=$(now)
kubectl -n "$NS" exec ambit-pg17r-0 -c postgres -- pg_restore -U postgres -d hydra --exit-on-error /tmp/hydra.dump
t1=$(now)
RESTS=$("${PY[@]}" -c "print(round($t1 - $t0, 1))")
r() { kubectl -n "$NS" exec ambit-pg17r-0 -c postgres -- psql -q -At -U postgres -d hydra -c "$1"; }
[[ "$(r 'select count(*) from hydra_client')" == "$CL0" && "$(r 'select count(*) from hydra_oauth2_refresh')" == "$RF0" && "$(r 'select count(*) from hydra_oauth2_flow')" == "$FL0" ]] \
  || fail "16 P5 the restored database must hold what the dump held (clients $CL0, refresh tokens $RF0, flows $FL0)"
dbo probe 80 "$W/probe-failover.json" >/dev/null & PRB=$!; echo $PRB >> "$W/pids"
sleep 8
T_SWITCH=$(now)
kubectl -n "$NS" patch svc ambit-pg17 --type merge -p '{"spec":{"selector":{"app":"ambit-pg17r"}}}' >/dev/null
kubectl -n "$NS" scale sts/ambit-pg17 --replicas=0 >/dev/null
wait "$PRB" || true
REP=$(dbo report "$W/probe-failover.json"); echo "   fail-over probes: $REP"
probes_ok() { [[ "$(sed -E 's/^probes=([0-9]+) .*/\1/' <<<"$1")" -ge "$2" ]]; }  # a probe that died early must not pass as "no errors"
probes_ok "$REP" 40 || fail "16 P5 the probe ran too few times: $REP"
[[ "$REP" == *"end_ok=True"* ]] || fail "16 P5 Hydra did not recover after the name moved to the restored instance: $REP"
wait_for 60 'hydra_both_ready && jwks_ok' || fail "16 P5 Hydra pods are not Ready on the restored instance"
FIRST=$(sed -E 's/.* first=([0-9.]+) .*/\1/' <<<"$REP"); LAST=$(sed -E 's/.* last=([0-9.]+) .*/\1/' <<<"$REP"); NERR=$(sed -E 's/.* errors=([0-9]+) .*/\1/' <<<"$REP")
FO=$("${PY[@]}" -c "f,l,s=$FIRST,$LAST,$T_SWITCH; print('no error' if $NERR==0 else f'{$NERR} error probes between {f-s:.1f} s and {l-s:.1f} s after the switch')")
# What the people see: the grant that was not used since the dump refreshes; the one that refreshed after it must connect again.
[[ "$(dbo refresh "$W/g.json" 0)" == "200 " ]] || fail "16 P5 a grant that was not used since the backup must refresh on the restored database"
[[ "$(dbo refresh "$W/g.json" 1)" == "400 invalid_grant" ]] || fail "16 P5 a grant that refreshed after the backup must be refused with invalid_grant, got: $(dbo refresh "$W/g.json" 1)"
dbo grants 1 "$W/g-new.json" 10 >/dev/null || fail "16 P5 a new sign-in must work on the restored database"
pass "16 P5 restore of the dump into a new PostgreSQL 17 in $RESTS s, the name ambit-pg17 moved to it and the old one stopped: $FO; a grant not used since the backup refreshes (200), one refreshed after it is refused (invalid_grant) and connects again, a new sign-in works"

# P6: the database pod is deleted (its volume stays): Hydra recovers by itself, the data is there.
dbo probe 45 "$W/probe-crash.json" >/dev/null & PRB=$!; echo $PRB >> "$W/pids"
sleep 5
T_DEL=$(now)
kubectl -n "$NS" delete pod ambit-pg17r-0 --wait=false >/dev/null
wait "$PRB" || true
REP=$(dbo report "$W/probe-crash.json"); echo "   after deleting the database pod: $REP"
probes_ok "$REP" 25 || fail "16 P6 the probe ran too few times: $REP"
[[ "$REP" == *"end_ok=True"* ]] || fail "16 P6 Hydra did not recover after the database pod was deleted: $REP"
wait_for 60 'hydra_both_ready && jwks_ok' || fail "16 P6 Hydra pods are not Ready after the database pod came back"
[[ "$(dbo refresh "$W/g.json" 0)" == "200 " ]] || fail "16 P6 the data must be there after the pod came back (a grant refreshes)"
FIRST=$(sed -E 's/.* first=([0-9.]+) .*/\1/' <<<"$REP"); LAST=$(sed -E 's/.* last=([0-9.]+) .*/\1/' <<<"$REP"); NERR=$(sed -E 's/.* errors=([0-9]+) .*/\1/' <<<"$REP")
P6=$("${PY[@]}" -c "f,l,s=$FIRST,$LAST,$T_DEL; print('no error' if $NERR==0 else f'{$NERR} error probes between {f-s:.1f} s and {l-s:.1f} s after the delete')")
pass "16 P6 database pod deleted with its volume kept: $P6; the data is there (a grant refreshes)"

# 30 second outage: the database is stopped for 30 s. An access token that was issued before keeps working at the gateway; sign-in and
# refresh answer 5xx while no Hydra pod is Ready; recovery is measured from the moment the database accepts connections.
[[ "$(dbo refresh "$W/g.json" 0)" == "200 " ]] || fail "16 outage: grant 0 does not refresh before the outage"
[[ "$(dbo mcp "$W/g.json" 0)" == "200 200" ]] || fail "16 outage: the access token is not accepted at both pods before the outage: $(dbo mcp "$W/g.json" 0)"
gw5xx() { # the sum of the Gateway's 5xx counters of the route to Hydra, on the first public pod (port 15020, read through a port-forward)
  local gm; gm=$(freeport); kubectl -n "$NS" port-forward "pod/${PODS[0]}" "$gm:15020" >/dev/null 2>&1 & local pf=$!
  wait_for 30 "(exec 3<>/dev/tcp/127.0.0.1/$gm) 2>/dev/null" || { kill "$pf" 2>/dev/null; echo -1; return; }
  command curl -s --max-time 10 "http://127.0.0.1:$gm/metrics" | grep '^agentgateway_requests_total{' | grep "route=\"$NS/ambit-auth-hydra\"" | grep -E 'status="5[0-9][0-9]"' \
    | "${PY[@]}" -c 'import re,sys;print(sum(float(l.rsplit(" ",1)[1]) for l in sys.stdin))'
  kill "$pf" 2>/dev/null || true
}
G5_BEFORE=$(gw5xx)
dbo probe 100 "$W/probe-outage.json" >/dev/null & PRB=$!; echo $PRB >> "$W/pids"
sleep 5
T_DOWN=$(now)
kubectl -n "$NS" scale sts/ambit-pg17r --replicas=0 >/dev/null
kubectl -n "$NS" wait --for=delete pod/ambit-pg17r-0 --timeout=60s >/dev/null 2>&1 || true
T_NOTREADY=""; MCP_DURING=""
for _ in $(seq 1 40); do
  [[ -z "$T_NOTREADY" && "$(hydra_ready ambit-hydra-0)" != True && "$(hydra_ready ambit-hydra-1)" != True ]] && T_NOTREADY=$(now)
  [[ $("${PY[@]}" -c "print(int($(now) - $T_DOWN))") -ge 30 ]] && break
  sleep 1
done
MCP_DURING=$(dbo mcp "$W/g.json" 0)
T_UP=$(now)
kubectl -n "$NS" scale sts/ambit-pg17r --replicas=1 >/dev/null
kubectl -n "$NS" rollout status sts/ambit-pg17r --timeout=300s >/dev/null
T_DBREADY=$(now)
wait "$PRB" || true
REP=$(dbo report "$W/probe-outage.json"); echo "   30 second outage: $REP"
probes_ok "$REP" 50 || fail "16 outage: the probe ran too few times: $REP"
[[ "$REP" == *"end_ok=True"* && "$REP" != *"errors=0 "* ]] || fail "16 outage: the probes must show errors during the outage and none at the end: $REP"
[[ -n "$T_NOTREADY" ]] || fail "16 outage: both Hydra pods must be NotReady while the database is down"
[[ "$MCP_DURING" == "200 200" ]] || fail "16 outage: an access token that was issued before must keep working at the gateway during the outage, got: $MCP_DURING"
LAST=$(sed -E 's/.* last=([0-9.]+) .*/\1/' <<<"$REP"); FIRST=$(sed -E 's/.* first=([0-9.]+) .*/\1/' <<<"$REP")
OUT=$("${PY[@]}" -c "print(f'first error {$FIRST-$T_DOWN:.1f} s after the stop, last error {$LAST-$T_DBREADY:+.1f} s from the moment the database was Ready; Hydra NotReady {$T_NOTREADY-$T_DOWN:.1f} s after the stop; database down for {$T_UP-$T_DOWN:.0f} s')")
RECOV=$("${PY[@]}" -c "print($LAST-$T_DBREADY)")
"${PY[@]}" -c "import sys;sys.exit(0 if $RECOV < 60 else 1)" || fail "16 outage: sign-in and refresh took more than 60 s to recover after the database was Ready: $OUT"
wait_for 60 'hydra_both_ready && jwks_ok' || fail "16 outage: Hydra pods are not Ready after the database came back"
# The alert AmbitOAuthTokenErrors reads the Gateway's request counter of the route to Hydra: the 5xx of the outage must have raised it.
G5_AFTER=$(gw5xx)
"${PY[@]}" -c "import sys;sys.exit(0 if $G5_AFTER > $G5_BEFORE >= 0 else 1)" || fail "16 outage: the Gateway's 5xx counter for the route ambit-auth-hydra did not rise ($G5_BEFORE before, $G5_AFTER after; the alert AmbitOAuthTokenErrors reads it)"
[[ "$(dbo refresh "$W/g.json" 0)" == "200 " ]] || fail "16 outage: a refresh must work after the outage"
pass "16 30 second outage of the database: $OUT; the access token kept working at both gateway pods during it ($MCP_DURING); refresh works again"

# Rotation of the database password: change the role's password, change the Secret, roll Hydra's pods one at a time. Connections that exist keep
# working (a password is checked when a connection starts), so the probes (made-up refresh requests) show how long the new connections are refused.
NEWPW=$(rnd)
dbo probe 100 "$W/probe-rot.json" >/dev/null & PRB=$!; echo $PRB >> "$W/pids"
sleep 3
T_ROT=$(now)
psq "alter role hydra password '$NEWPW'" >/dev/null
OLDPW=$HP; HP=$NEWPW
sec ambit-oauth-db --from-literal=dsn="$(dsn 17)"
kubectl -n "$NS" rollout restart sts/ambit-hydra >/dev/null
kubectl -n "$NS" rollout status sts/ambit-hydra --timeout=300s >/dev/null
wait_for 60 'hydra_both_ready && jwks_ok' || fail "16 password rotation: Hydra pods are not Ready with the new password"
wait "$PRB" || true
REP=$(dbo report "$W/probe-rot.json"); echo "   password rotation: $REP"
probes_ok "$REP" 50 || fail "16 password rotation: the probe ran too few times: $REP"
[[ "$REP" == *"end_ok=True"* ]] || fail "16 password rotation: Hydra did not recover: $REP"
[[ "$(dbo refresh "$W/g.json" 0)" == "200 " ]] || fail "16 password rotation: a grant must refresh with the new password"
kubectl -n "$NS" logs ambit-hydra-0 -c hydra > "$W/hydra0.log" 2>&1 || fail "16 password rotation: the Hydra log cannot be read"
[[ -s "$W/hydra0.log" ]] && ! grep -qE "$OLDPW|$NEWPW" "$W/hydra0.log" || fail "16 password rotation: a Hydra log is empty or holds a password"
NERR=$(sed -E 's/.* errors=([0-9]+) .*/\1/' <<<"$REP")
pass "16 rotation of the database password (ALTER ROLE, a new Secret, the pods rolled one at a time): $NERR error probes of a 100 s run, Hydra on the new password, a grant refreshes, no log holds a password"
# A file with two CAs (the middle of a CA rotation): the start check and verify-full accept it.
cat "$W/other.pem" "$W/dbca.pem" > "$W/bundle.pem"
sec ambit-oauth-db-ca-bundle --from-file=ca.crt="$W/bundle.pem"
want cabundle ok 'database ok' "$(dsn 17)" 2 ambit-oauth-db-ca-bundle
pass "16 a CA file with two certificates (an unrelated one first, the right one second) passes the database check with sslmode=verify-full"

# Rollback by `hydra migrate sql down`: NOT a rollback for a live database. One step down (the latest Hydra migration of v26.2.0) removes every
# login and consent record, and with them (a cascading rule of the database) every access and refresh token. Clients stay. This is why the runbook
# restores the backup that was taken before the upgrade, and does not run `migrate sql down`.
CL1=$(psq "select count(*) from hydra_client"); RF1=$(psq "select count(*) from hydra_oauth2_refresh"); SM1=$(psq "select count(*) from schema_migration")
hyrun() { # hyrun NAME ARGS...: one run of Hydra's image on the live database (the Secret ambit-oauth-db); prints Succeeded or Failed
  local n=$1; shift
  kubectl -n "$NS" delete pod "$n" --ignore-not-found >/dev/null 2>&1 || true
  kubectl -n "$NS" apply -f - >/dev/null <<EOY
apiVersion: v1
kind: Pod
metadata: { name: $n, labels: { ambitproject.dev/oauth-test: "true" } }
spec:
  restartPolicy: Never
  containers:
    - name: m
      image: $HYIMG
      args: [$(printf '"%s", ' "$@" | sed 's/, $//')]
      env: [{ name: DSN, valueFrom: { secretKeyRef: { name: ambit-oauth-db, key: dsn } } }]
      volumeMounts: [{ name: ca, mountPath: /ca }]
  volumes: [{ name: ca, secret: { secretName: ambit-oauth-db-ca, items: [{ key: ca.crt, path: ca.crt }] } }]
EOY
  await "$n"
}
[[ "$(hyrun mig-down migrate sql down -e --yes --steps 1)" == Succeeded ]] || fail "16 migrate down failed: $(kubectl -n "$NS" logs mig-down | tail -c 300)"
[[ "$(psq 'select count(*) from schema_migration')" == "$((SM1 - 1))" ]] || fail "16 one step down must remove one migration"
RF2=$(psq "select count(*) from hydra_oauth2_refresh"); FL2=$(psq "select count(*) from hydra_oauth2_flow"); AC2=$(psq "select count(*) from hydra_oauth2_access")
[[ "$(hyrun mig-up migrate sql up -e --yes)" == Succeeded ]] || fail "16 migrate up failed: $(kubectl -n "$NS" logs mig-up | tail -c 300)"
[[ "$(psq 'select count(*) from schema_migration')" == "$SM1" && "$(psq 'select count(*) from hydra_client')" == "$CL1" ]] || fail "16 after up again the migrations and the clients must be as before"
[[ "$RF2" == 0 && "$FL2" == 0 && "$AC2" == 0 && "$RF1" -gt 0 ]] || fail "16 one step down: expected the flows, refresh tokens and access tokens to go (flows $FL2, refresh tokens $RF2, access tokens $AC2, before: refresh tokens $RF1)"
[[ "$(dbo refresh "$W/g.json" 0)" == "400 invalid_grant" ]] || fail "16 after migrate down every grant must be refused with invalid_grant, got: $(dbo refresh "$W/g.json" 0)"
dbo grants 1 "$W/g-new2.json" 20 >/dev/null || fail "16 a new sign-in must work after migrate down and up"
pass "16 P2 \`hydra migrate sql down --steps 1\` then \`up\`: the clients stay ($CL1), the login and consent records and all $RF1 refresh tokens are gone, every grant must connect again, a new sign-in works. A rollback is a restore of the backup, not migrate down"
fi

if runs 17; then
# --- 17 · the clean-up: `hydra janitor` (the CronJob, run once by hand) and the clients that nobody used (ambit-auth)
# Rows are made old by SQL (a token lives 15 minutes and a refresh token 30 days: the test cannot wait): a grant whose tokens are 40 days old, and a
# live grant whose login and consent record is two days old (10 minutes is the janitor's limit for a record): the janitor must remove the tokens of the
# first and must not touch the second (the record of a sign-in holds the refresh token by a cascading rule of the database: if the janitor deleted
# it, the connection would end), nor any grant younger than an hour.
reforward  # the pods of the Gateway may have changed since the check before (this part may not run check 16, which did it)
dbo grants 3 "$W/j.json" 30 >/dev/null || fail "17 could not make three connections"
JLIVE=$("${PY[@]}" -c 'import json,sys;print(json.load(open(sys.argv[1]))[0]["cid"])' "$W/j.json")
JOLD=$("${PY[@]}" -c 'import json,sys;print(json.load(open(sys.argv[1]))[2]["cid"])' "$W/j.json")
cnt() { psq "select count(*) from hydra_oauth2_$1 where client_id = '$2'"; }
[[ "$(cnt flow "$JLIVE")" -ge 1 && "$(cnt refresh "$JOLD")" -ge 1 && "$(cnt refresh "$JLIVE")" -ge 1 ]] || fail "17 the test rows are not there"
for t in access refresh; do psq "update hydra_oauth2_$t set requested_at = now() - interval '40 days', expires_at = now() - interval '39 days' where client_id = '$JOLD'" >/dev/null; done
psq "update hydra_oauth2_flow set requested_at = now() - interval '2 days' where client_id = '$JLIVE'" >/dev/null
TOTAL_BEFORE=$(psq "select (select count(*) from hydra_oauth2_access) + (select count(*) from hydra_oauth2_refresh) + (select count(*) from hydra_oauth2_flow)")
kubectl -n "$NS" delete job ambit-hydra-janitor-e2e --ignore-not-found >/dev/null
kubectl -n "$NS" create job ambit-hydra-janitor-e2e --from=cronjob/ambit-hydra-janitor >/dev/null
kubectl -n "$NS" wait --for=condition=complete job/ambit-hydra-janitor-e2e --timeout=300s >/dev/null 2>&1 || fail "17 the janitor job did not complete: $(kubectl -n "$NS" logs job/ambit-hydra-janitor-e2e --tail=5 2>&1 | head -c 400)"
kubectl -n "$NS" logs job/ambit-hydra-janitor-e2e > "$W/janitor.log" 2>&1
for what in 'access tokens' 'refresh tokens' 'login-consent requests' 'grants'; do grep -q "Successfully completed Janitor run on $what" "$W/janitor.log" || fail "17 the janitor log must say it completed $what: $(tail -c 300 "$W/janitor.log")"; done
! grep -q "$HP" "$W/janitor.log" || fail "17 the janitor log repeats the database password"
JT=$(kubectl -n "$NS" get job ambit-hydra-janitor-e2e -o jsonpath='{.status.startTime} {.status.completionTime}' | "${PY[@]}" -c 'import sys,datetime as d;a,b=sys.stdin.read().split();f=lambda x:d.datetime.strptime(x,"%Y-%m-%dT%H:%M:%SZ");print(int((f(b)-f(a)).total_seconds()))')
TOTAL_AFTER=$(psq "select (select count(*) from hydra_oauth2_access) + (select count(*) from hydra_oauth2_refresh) + (select count(*) from hydra_oauth2_flow)")
[[ "$(cnt access "$JOLD")" == 0 && "$(cnt refresh "$JOLD")" == 0 ]] || fail "17 the tokens that are 40 days old must be gone"
[[ "$(cnt refresh "$JLIVE")" -ge 1 && "$(cnt flow "$JLIVE")" -ge 1 ]] || fail "17 the live grant lost rows to the janitor"
[[ "$(dbo refresh "$W/j.json" 0)" == "200 " ]] || fail "17 the live grant must still refresh after the janitor ran: $(dbo refresh "$W/j.json" 0)"
[[ "$(dbo refresh "$W/j.json" 2)" == "400 invalid_grant" ]] || fail "17 the grant with 40 day old tokens must be refused: $(dbo refresh "$W/j.json" 2)"
[[ "$(dbo refresh "$W/j.json" 1)" == "200 " ]] || fail "17 a young grant must still refresh after the janitor ran"
pass "17 the Hydra janitor (CronJob ambit-hydra-janitor, run once by hand): $TOTAL_BEFORE rows of tokens and records before, $TOTAL_AFTER after, in ${JT} s; the tokens that are 40 days old are gone; a live grant (with a two day old login and consent record) and a young grant still refresh; the log holds no password"

# Security review N4: how many rows a connection writes, and a janitor run that has more to delete than its limit. One connection refreshes 5 times: the
# new refresh token is a new row, and the old row stays (it is spent, not deleted) until the janitor takes it.
dbo grants 1 "$W/jm.json" 40 >/dev/null || fail "17 a connection for the row count"
JM=$("${PY[@]}" -c 'import json,sys;print(json.load(open(sys.argv[1]))[0]["cid"])' "$W/jm.json")
RR0=$(cnt refresh "$JM"); AR0=$(cnt access "$JM"); FR0=$(cnt flow "$JM")
for i in 1 2 3 4 5; do [[ "$(dbo refresh "$W/jm.json" 0)" == "200 " ]] || fail "17 refresh $i of the row count"; done
RR1=$(cnt refresh "$JM"); AR1=$(cnt access "$JM")
(( RR1 - RR0 == 5 )) || fail "17 each refresh must add one refresh token row (before $RR0, after 5 refreshes $RR1)"
ROWS_PER_REFRESH=$(( (RR1 - RR0 + AR1 - AR0) / 5 ))
echo "   rows of one connection: a sign-in writes $RR0 refresh token, $AR0 access token and $FR0 login and consent rows; each refresh adds $(( (RR1 - RR0) / 5 )) refresh token and $(( (AR1 - AR0) / 5 )) access token rows"
for t in access refresh; do psq "update hydra_oauth2_$t set requested_at = now() - interval '40 days', expires_at = now() - interval '39 days' where client_id = '$JM'" >/dev/null; done
oaset_real --set oauth.registration.dynamic.perSourcePerHour=1000 --set oauth.registration.dynamic.globalPerHour=1000 --set oauth.registration.dynamic.maxClients=5000 --set oauth.janitor.limit=3 --wait --timeout 8m
jrun() { # jrun: one janitor job by hand
  kubectl -n "$NS" delete job ambit-hydra-janitor-e2e --ignore-not-found >/dev/null
  kubectl -n "$NS" create job ambit-hydra-janitor-e2e --from=cronjob/ambit-hydra-janitor >/dev/null
  kubectl -n "$NS" wait --for=condition=complete job/ambit-hydra-janitor-e2e --timeout=300s >/dev/null 2>&1 || fail "17 the janitor job did not complete: $(kubectl -n "$NS" logs job/ambit-hydra-janitor-e2e --all-containers --tail=6 2>&1 | head -c 600)"
}
jrun; REM1=$(cnt refresh "$JM")
(( REM1 > 0 && REM1 < RR1 )) || fail "17 a janitor run with the limit 3 must delete some of the $RR1 old refresh tokens and not all (left: $REM1)"
for _ in 1 2 3 4; do [[ "$(cnt refresh "$JM")" == 0 ]] && break; jrun; done
[[ "$(cnt refresh "$JM")" == 0 ]] || fail "17 repeated runs with the limit 3 must delete all old refresh tokens (left: $(cnt refresh "$JM"))"
oaset_real --set oauth.registration.dynamic.perSourcePerHour=1000 --set oauth.registration.dynamic.globalPerHour=1000 --set oauth.registration.dynamic.maxClients=5000 --wait --timeout 8m
pass "17 janitor limit: a connection writes about $ROWS_PER_REFRESH rows a refresh ($RR1 refresh token rows after 5 refreshes); with the limit 3 one run deleted $(( RR1 - REM1 )) of them (left $REM1) and the next runs the rest; the default is 100,000 rows a kind every hour"

# Unused clients. ambit-auth deletes a client that was registered dynamically and not used for 30 days, and one that no consent or refresh ever used
# an hour after it registered (a flood of registrations must not fill the cap for a month: security review N2, S2-1), when it starts and every minute.
# A used client of 29 days stays, and a client that an admin made stays however old it is.
IDS=($(dbo dcr 5)); [[ ${#IDS[@]} -eq 5 ]] || fail "17 five registrations"
setused() { # setused ID MINUTES [used]: the last use (for a client that never was used: the registration) in Hydra, MINUTES minutes ago; "used" marks a client that a consent or a refresh used
  [[ $(adm ambit-hydra-0 GET "/admin/clients/$1") == 200 ]] || fail "17 client $1 is not in Hydra"
  local body; body=$("${PY[@]}" -c 'import json,sys,datetime as d;c=json.load(open(sys.argv[1]));m=c.setdefault("metadata",{});m["last_used"]=(d.datetime.now(d.timezone.utc)-d.timedelta(minutes=int(sys.argv[2]))).strftime("%Y-%m-%dT%H:%M:%SZ")
if len(sys.argv)>3: m["used"]=True
print(json.dumps(c))' "$W/adm" "$2" ${3:+used})
  [[ $(adm ambit-hydra-0 PUT "/admin/clients/$1" "$body") == 200 ]] || fail "17 could not change client $1: $(head -c 200 "$W/adm")"
}
setused "${IDS[0]}" 44640 used   # used, last 31 days ago: goes
setused "${IDS[1]}" 41760 used   # used 29 days ago: stays
setused "${IDS[2]}" 90         # never used, registered an hour and a half ago: goes
setused "${IDS[3]}" 30         # never used, registered half an hour ago: stays
setused "${IDS[4]}" 90 used    # an hour and a half old but used by a consent: stays
[[ $(adm ambit-hydra-0 POST /admin/clients '{"client_id":"admin-made-e2e","redirect_uris":["https://chatgpt.com/cb"],"grant_types":["authorization_code"],"response_types":["code"],"token_endpoint_auth_method":"none","metadata":{"registered_via":"admin","last_used":"2020-01-01T00:00:00Z"}}') == 201 ]] || fail "17 could not make the admin client: $(head -c 200 "$W/adm")"
kubectl -n "$NS" rollout restart deploy/ambit-auth >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-auth --timeout=300s >/dev/null
wait_for 120 '[[ $(adm ambit-hydra-0 GET "/admin/clients/${IDS[0]}") == 404 && $(adm ambit-hydra-0 GET "/admin/clients/${IDS[2]}") == 404 ]]' || fail "17 a client that was not used for 31 days, or one that never was used and registered 90 minutes ago, is still there after ambit-auth started"
for i in 1 3 4; do [[ $(adm ambit-hydra-0 GET "/admin/clients/${IDS[$i]}") == 200 ]] || fail "17 client $i (used 29 days ago, never used and 30 minutes old, or used and 90 minutes old) was deleted"; done
[[ $(adm ambit-hydra-0 GET /admin/clients/admin-made-e2e) == 200 ]] || fail "17 a client that an admin made was deleted"
adm ambit-hydra-0 DELETE /admin/clients/admin-made-e2e >/dev/null; for i in 1 3 4; do adm ambit-hydra-0 DELETE "/admin/clients/${IDS[$i]}" >/dev/null; done
pass "17 ambit-auth deletes a registered client that was not used for 31 days, and one that was never used an hour after it registered (90 minutes here); it keeps one used 29 days ago, one that registered 30 minutes ago, one that a consent used and a client that an admin made (clean-up on start and every minute)"
fi
if runs 18; then
# --- 18 · the emergency block as an object of its own (test/oauthtest/block.py): `ambit oauth block on` survives a Helm upgrade and an Argo CD-style re-apply of the chart
# (the old kind of block, an edit of the chart's policy, does not: the test shows that first)
# (--force-conflicts: Helm 4 applies server-side, and the test's Argo CD-style re-apply has taken some fields of the chart's policies; Argo CD users do not run helm upgrade)
go build -o "$W/ambit" ./cmd/ambit || fail "18 build the CLI"
helm get values ambit -n "$NS" -a -o yaml > "$W/release-values.yaml" || fail "18 the values of the release"
GW_PORT=$PA GW_PORTS="$PA,$PB" IDP_PORT=$IDPP CA_FILE="$W/allca.pem" AUTH_HOST=$AUTH MCP_HOST=$PUB IDP_HOST=$IDPH CONSOLE_URL="http://127.0.0.1:$CONP" KUBECTL="kubectl -n $NS" NS="$NS" \
  BLOCKCTL="$W/ambit" HELM_UPGRADE="helm upgrade ambit charts/ambit -n $NS --reuse-values --force-conflicts --wait --timeout 8m" HELM_TEMPLATE="helm template ambit charts/ambit -n $NS -f $W/release-values.yaml" \
  HTTP_TIMEOUT=90 KEY="$OKEY" ONE_TOOL=time_get_current_time "${PY[@]}" test/oauthtest/block.py || fail "18 the emergency block checks failed (see FAIL lines above)"
pass "18 the emergency block (ambit oauth block on) survives a Helm upgrade and a re-apply of the chart; the old kind of block does not"
fi
if runs 19; then
# --- 19 · rate limits of the sign-in host: separate buckets at the Gateway, by the address of the connection (test/oauthtest/limits.py)
# The Gateway runs in PROXY protocol mode here, so the test can be any client address (a load balancer tells the Gateway the address in production).
lim() { env GW_PORT=$PA GW_PORTS="$PA,$PB" IDP_PORT=$IDPP CA_FILE="$W/allca.pem" AUTH_HOST=$AUTH MCP_HOST=$PUB IDP_HOST=$IDPH CONSOLE_URL="http://127.0.0.1:$CONP" KUBECTL="kubectl -n $NS" \
  HTTP_TIMEOUT=60 KEY="$OKEY" KEY_B="$OKEYB" KEY_C="$OKEYC" KEY_D="$OKEYD" KEY_E="$OKEYE" KEY_F="$OKEYF" ONE_TOOL=time_get_current_time "$@" "${PY[@]}" test/oauthtest/limits.py "$MODE"; }
rl_phase() { # rl_phase DISCOVERY SIGNIN TOKEN REGISTRATION MCP CREDENTIAL GLOBAL-REGISTRATIONS: the buckets, the Gateway in PROXY protocol mode, the loaded limits
  oaset_real --set frontDoor.clientAddress=proxyProtocol --set frontDoor.rateLimit.perSourcePerMinute="$5" --set frontDoor.rateLimit.perCredentialPerMinute="$6" --set oauth.registration.dynamic.perSourcePerHour="$4" --set oauth.registration.dynamic.globalPerHour="$7" --set oauth.registration.dynamic.maxClients=5000 --wait --timeout 8m
  kubectl -n "$NS" rollout status deploy/ambit-public --timeout=300s >/dev/null
  kubectl -n "$NS" rollout status deploy/ambit-auth --timeout=300s >/dev/null
  reforward
  wait_rl "$NS" "requests_per_unit=$2"
  wait_for 60 '[[ $("${PY[@]}" test/frontdoor/request.py "$PA" "$W/ca.pem" "$AUTH" /.well-known/jwks.json --proxy 203.0.113.1) == 200 ]]' || fail "19 the Gateway does not answer with a PROXY header"
}
OARL=(--set oauth.rateLimit.discoveryPerMinute=30 --set oauth.rateLimit.signInPerMinute=40 --set oauth.rateLimit.tokenPerMinute=50 --set oauth.rateLimit.bearerPerMinute=100)
rl_phase 30 40 50 5 30 60 8
# The counters of the hour hold every registration of the checks before (the global limit is per hour): start the bucket checks with empty counters.
# The bundled Valkey keeps its counters on a volume, so a restart would keep them: empty the store instead.
valkey_cli FLUSHDB >/dev/null
wait_rl "$NS" "requests_per_unit=40"
wait_for 60 '[[ $("${PY[@]}" test/frontdoor/request.py "$PA" "$W/ca.pem" "$AUTH" /.well-known/jwks.json --proxy 203.0.113.1) == 200 ]]' || fail "19 the Gateway does not answer after the counters were emptied"
MODE=buckets lim LIM_DISCOVERY=30 LIM_SIGNIN=40 LIM_TOKEN=50 LIM_REGISTRATION=5 LIM_MCP=30 LIM_CRED=60 LIM_GLOBAL=8 LIM_BEARER=100 || fail "19 the bucket checks failed (see FAIL lines above)"
pass "19 six buckets (mcp, bearer, discovery, sign-in, token, registration): each stops at its own limit and leaves the others open; headers that name an address change nothing; two Gateway pods count together; the 401 for a call without a credential is in the discovery bucket"
# the second line: with the ratelimit service stopped (FailOpen) ambit-auth's own counter is what limits the sign-in pages
kubectl -n "$NS" scale deploy/ambit-ratelimit --replicas=0 >/dev/null
kubectl -n "$NS" wait --for=delete pod -l app.kubernetes.io/name=ambit-ratelimit --timeout=120s >/dev/null 2>&1 || true
MODE=second lim LIM_DISCOVERY=30 LIM_SIGNIN=40 LIM_TOKEN=50 LIM_REGISTRATION=5 || { kubectl -n "$NS" scale deploy/ambit-ratelimit --replicas=1 >/dev/null; fail "19 the second line failed (see FAIL lines above)"; }
kubectl -n "$NS" scale deploy/ambit-ratelimit --replicas=1 >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-ratelimit --timeout=180s >/dev/null
pass "19 with the ratelimit service stopped, ambit-auth's own counter stops the sign-in pages at the same limit (the second line)"
# the chart's own values: the NAT measurement
OARL=()
rl_phase 600 300 600 10 1000 600 1000
MODE=nat lim LIM_DISCOVERY=600 LIM_SIGNIN=300 LIM_TOKEN=600 LIM_REGISTRATION=10 LIM_BEARER=1200 || { kubectl -n "$NS" logs deploy/ambit-auth --tail=12 2>&1 | cut -c1-300; fail "19 the NAT measurement failed (see FAIL lines above)"; }
pass "19 many people behind one address: measured with the chart's default limits (the numbers are printed above)"
# back to the other mode and the high limits of the other checks
OARL=(--set oauth.rateLimit.discoveryPerMinute=100000 --set oauth.rateLimit.signInPerMinute=100000 --set oauth.rateLimit.tokenPerMinute=100000 --set oauth.rateLimit.bearerPerMinute=100000)
oaset_real --set oauth.registration.dynamic.perSourcePerHour=1000 --set oauth.registration.dynamic.globalPerHour=1000 --set oauth.registration.dynamic.maxClients=5000 --wait --timeout 8m
wait_rl "$NS" "unit=HOUR requests_per_unit=1000"  # the Gateway counts registrations too: its limit must be the new one before the checks register
kubectl -n "$NS" rollout status deploy/ambit-public --timeout=300s >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-auth --timeout=300s >/dev/null
reforward
fi

if runs 20; then
# --- 20 · the request shapes of the guide "Connect an OAuth MCP client" (docs/guides/oauth-mcp-client.md), each sent as the guide shows it
env GW_PORT=$PA GW_PORTS="$PA,$PB" IDP_PORT=$IDPP CA_FILE="$W/allca.pem" AUTH_HOST=$AUTH MCP_HOST=$PUB IDP_HOST=$IDPH CONSOLE_URL="http://127.0.0.1:$CONP" KUBECTL="kubectl -n $NS" \
  HTTP_TIMEOUT=60 KEY="$OKEY" ONE_TOOL=time_get_current_time GUIDE="$PWD/docs/guides/oauth-mcp-client.md" "${PY[@]}" test/oauthtest/shapes.py || fail "20 the shape checks failed (see FAIL lines above)"
pass "20 every request shape of the guide works as written"
fi

# --- 21 · the upgrade from 0.8.0 with the front door on: the chart of 0.8.0 is installed over this one (the old pods, routes and policies, and the
#         console image of 0.8.0, which runs ambit-auth and Hydra's helpers), then this chart is applied again. The upgrade must be accepted (the route policy of 0.8.0 is
#         still in the cluster while the new routes are applied), the pods are replaced one at a time, and sign-ins and refreshes work afterwards.
if runs 21; then
.github/scripts/retry-network.sh "helm pull ambit 0.8.0" helm pull oci://ghcr.io/craftsman-apps/charts/ambit --version 0.8.0 -d "$W" >/dev/null || fail "21 the chart of 0.8.0 cannot be applied over this one (the test starts from the old shape)"
OACHART=("$W/ambit-0.8.0.tgz")
# with the image of 0.8.0 too (its commands and flags are those of its chart: the new image has other defaults for the ports of Hydra's APIs)
oaset --set console.image.repository=ghcr.io/craftsman-apps/ambit-console --set console.image.tag=0.8.0 --set console.image.pullPolicy=IfNotPresent --wait --timeout 10m || fail "21 the chart of 0.8.0 cannot be applied over this one (the test starts from the old shape)"
OACHART=(charts/ambit)
kubectl -n "$NS" rollout status sts/ambit-hydra --timeout=300s >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-auth --timeout=300s >/dev/null
OLDC=$(kubectl -n "$NS" get sts ambit-hydra -o jsonpath='{.spec.template.spec.containers[*].name}')
[[ "$OLDC" != *hydra-public* ]] || fail "21 the chart of 0.8.0 has the container hydra-public: the test does not start from the old shape ($OLDC)"
# a pod count that never reaches zero during the upgrade, sampled in the background
( while :; do kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-hydra -o json | "${PY[@]}" -c 'import json,sys
print(sum(1 for p in json.load(sys.stdin)["items"] if not p["metadata"].get("deletionTimestamp") and any(c["type"]=="Ready" and c["status"]=="True" for c in p["status"].get("conditions",[]))))' >> "$W/up-ready" 2>/dev/null; sleep 1; done ) & UPW=$!; echo $UPW >> "$W/pids"
oaset --wait --timeout 10m || fail "21 the upgrade from the chart of 0.8.0 to this chart was refused or did not finish"
kubectl -n "$NS" rollout status sts/ambit-hydra --timeout=300s >/dev/null
kill $UPW 2>/dev/null || true
NEWC=$(kubectl -n "$NS" get sts ambit-hydra -o jsonpath='{.spec.template.spec.containers[*].name}')
[[ "$NEWC" == *hydra-public* ]] || fail "21 after the upgrade the Hydra pods have no hydra-public container ($NEWC)"
[[ $(sort -n "$W/up-ready" | head -1) -ge 1 ]] || fail "21 during the upgrade no Hydra pod was Ready at one moment: $(sort -n "$W/up-ready" | uniq -c | tr '\n' ' ')"
for h in ambit-hydra-0 ambit-hydra-1; do
  [[ $(kubectl -n "$NS" get pod $h -o jsonpath='{.spec.containers[*].name}') == *hydra-public* ]] || fail "21 $h was not replaced"
done
# The agentgateway controller of this chart replaces the pods of the Gateways (they still run the proxy of 0.8.0) some seconds after helm has returned: wait until every
# pod of ambit-public runs the proxy of this chart and the set of pods stays the same for 20 s, before a port-forward is made to one of them.
# The proxy image is the data plane image the controller starts: take it from the controller's
# own AGW_PROXY_IMAGE_* env (pinned by tag and digest in this chart), not from the controller image.
AGWIMG=$(kubectl -n "$NS" get deploy ambit-agentgateway -o json | "${PY[@]}" -c 'import json,sys
env={e["name"]:e.get("value","") for e in json.load(sys.stdin)["spec"]["template"]["spec"]["containers"][0].get("env",[])}
reg=env.get("AGW_PROXY_IMAGE_REGISTRY","")
print((reg+"/" if reg else "")+env["AGW_PROXY_IMAGE_REPOSITORY"]+":"+env["AGW_PROXY_IMAGE_TAG"])')
wait_for 300 '[[ -n "$(pubpods)" && -z "$(kubectl -n "$NS" get pods -l gateway.networking.k8s.io/gateway-name=ambit-public -o jsonpath="{range .items[*]}{.metadata.deletionTimestamp}|{.spec.containers[0].image}{\"\\n\"}{end}" | grep -vFx "|$AGWIMG")" ]]' || fail "21 the pods of ambit-public do not run the proxy $AGWIMG after the upgrade"
kubectl -n "$NS" rollout status deploy/ambit-public --timeout=300s >/dev/null
prev=""; same=0
for _ in $(seq 1 60); do
  cur=$(pubpods)
  if [[ -n "$cur" && "$cur" == "$prev" ]]; then same=$((same + 1)); else same=0; fi
  (( same >= 4 )) && break
  prev=$cur; sleep 5
done
(( same >= 4 )) || fail "21 the pods of ambit-public keep changing after the upgrade: $cur"
PODS=($(pubpods)); PA=$(forward "${PODS[0]}")
IDPP=$(freeport); kubectl -n "$NS" port-forward svc/ambit-oauth-idp "$IDPP:443" >/dev/null 2>&1 & echo $! >> "$W/pids"
CONP=$(freeport); kubectl -n "$NS" port-forward svc/ambit-oauth-console "$CONP:8085" >/dev/null 2>&1 & echo $! >> "$W/pids"
wait_for 60 '(exec 3<>"/dev/tcp/127.0.0.1/$IDPP") 2>/dev/null && (exec 3<>"/dev/tcp/127.0.0.1/$CONP") 2>/dev/null' || fail "21 port-forwards"
wait_for 120 '[[ $(auth "$PA" GET /.well-known/jwks.json) == 200 ]]' || fail "21 the key list is not served after the upgrade"
flow
pass "21 the upgrade from the chart of 0.8.0 was accepted in one step, Hydra's pods were replaced with one Ready all the time, and the sign-in flow, tokens and refresh work after it"
fi

# --- 23 · the round trip from 0.9.0 with the front door on: the chart of 0.9.0 is installed over this one, then this chart is applied again.
#         Both upgrades must be accepted and the sign-in flow, tokens and refresh must work after it.
if runs 23; then
.github/scripts/retry-network.sh "helm pull ambit 0.9.0" helm pull oci://ghcr.io/craftsman-apps/charts/ambit --version 0.9.0 -d "$W" >/dev/null || fail "23 the chart of 0.9.0 cannot be applied over this one"
OACHART=("$W/ambit-0.9.0.tgz")
oaset --set console.image.repository=ghcr.io/craftsman-apps/ambit-console --set console.image.tag=0.9.0 --set console.image.pullPolicy=IfNotPresent --wait --timeout 10m || fail "23 the chart of 0.9.0 cannot be applied over this one"
OACHART=(charts/ambit)
kubectl -n "$NS" rollout status sts/ambit-hydra --timeout=300s >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-auth --timeout=300s >/dev/null
[[ $(kubectl -n "$NS" get deploy ambit-console -o jsonpath='{.spec.template.spec.containers[0].image}') == *":0.9.0"* ]] || fail "23 the console does not run the 0.9.0 image"
oaset --wait --timeout 10m || fail "23 the upgrade from the chart of 0.9.0 to this chart was refused or did not finish"
kubectl -n "$NS" rollout status sts/ambit-hydra --timeout=300s >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-auth --timeout=300s >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-public --timeout=300s >/dev/null
reforward
IDPP=$(freeport); kubectl -n "$NS" port-forward svc/ambit-oauth-idp "$IDPP:443" >/dev/null 2>&1 & echo $! >> "$W/pids"
CONP=$(freeport); kubectl -n "$NS" port-forward svc/ambit-oauth-console "$CONP:8085" >/dev/null 2>&1 & echo $! >> "$W/pids"
wait_for 60 '(exec 3<>"/dev/tcp/127.0.0.1/$IDPP") 2>/dev/null && (exec 3<>"/dev/tcp/127.0.0.1/$CONP") 2>/dev/null' || fail "23 port-forwards"
wait_for 120 '[[ $(auth "$PA" GET /.well-known/jwks.json) == 200 ]]' || fail "23 the key list is not served after the round trip"
flow
pass "23 the round trip from 0.9.0 (the 0.9.0 chart over this one, then this chart again) was accepted and the sign-in flow, tokens and refresh work after it"
fi

if runs 22; then
# --- 22 · FX8b: agents and app connections by person, the token broker, and the 30-day migration window (test/oauthtest/person.py).
#         O2: same-person on a held address: alice's agent keeps working and refreshes; a real per-user MCP request through the gateway
#             (alice's key -> broker -> her app token at the test SaaS server) works, direct broker calls give her token only to her
#             person, none to another person or without X-Ambit-Person. O3: a grant without ambit_person (a 0.8 consent) refreshes while
#             the window is open; after the window end is moved with the test hook the hook refuses it as agent-inactive while a current
#             grant still refreshes.
# The test SaaS app redirects only to the redirect URI it is registered with: the console's callback (the redirect URI the console sends is its public URL).
kubectl -n "$NS" set env deploy/ambit-oauth-saas "SAAS_REDIRECT_URIS=$BASE/connections/callback" >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-oauth-saas --timeout=120s >/dev/null || fail "22 the test SaaS app is not running"
go build -o "$W/oauthtest" ./test/oauthtest || fail "22 build test/oauthtest"
ALICE_PW=$(rnd 16)
CPOD=$(live_pod "$NS" -l app.kubernetes.io/name=ambit-console)
[[ -n "$CPOD" ]] || fail "22 no console pod"
CPUID=$(kubectl -n "$NS" get pod "$CPOD" -o jsonpath='{.metadata.uid}')
# The dex-api proxy in Dex's pod accepts only the console's token for ambit-dex-api bound to the console pod.
kubectl -n "$NS" create token ambit-console --audience=ambit-dex-api --bound-object-kind Pod --bound-object-name "$CPOD" --bound-object-uid "$CPUID" > "$W/dex-token" || fail "22 token for Dex's gRPC API"
DEXP=$(freeport); kubectl -n "$NS" port-forward svc/ambit-dex "$DEXP:5557" >/dev/null 2>&1 & echo $! >> "$W/pids"
wait_for 30 '(exec 3<>"/dev/tcp/127.0.0.1/$DEXP") 2>/dev/null' || fail "22 port-forward to Dex's gRPC API"
DEX_ADDR="127.0.0.1:$DEXP" DEX_TOKEN_FILE="$W/dex-token" DEX_USER_ID="local-person180" "$W/oauthtest" dexpasswd person180@acme.test "$ALICE_PW" >/dev/null || fail "22 could not add a Dex local password for person180"
GRANTS="$NS-grants"
kubectl -n "$GRANTS" create secret generic ambit-conn-saas --from-literal=clientSecret=saas-secret --dry-run=client -o yaml | kubectl apply -f - >/dev/null || fail "22 the test Connection's client secret"
# The browser on the test host follows the authorization redirect, so the SaaS authorize page is reachable through a
# port-forward; the console in the cluster reaches the token and revoke endpoints through the Service.
SAASP=$(freeport); kubectl -n "$NS" port-forward svc/ambit-oauth-saas "$SAASP:8080" >/dev/null 2>&1 & echo $! >> "$W/pids"
wait_for 30 '(exec 3<>"/dev/tcp/127.0.0.1/$SAASP") 2>/dev/null' || fail "22 port-forward to the test SaaS app"
kubectl -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: ambitproject.dev/v1alpha1
kind: Connection
metadata: { name: saas, labels: { ambitproject.dev/oauth-test: "true" } }
spec:
  displayName: SaaS (test)
  authorizationURL: http://127.0.0.1:$SAASP/authorize
  tokenURL: http://ambit-oauth-saas.$NS.svc:8080/token
  revocationURL: http://ambit-oauth-saas.$NS.svc:8080/revoke
  clientID: ambit-connect
  clientSecretRef: { name: ambit-conn-saas }
  scopes: [openid]
  serverURL: http://ambit-oauth-saas.$NS.svc:8080/mcp
---
apiVersion: ambitproject.dev/v1alpha1
kind: Server
metadata: { name: saas, labels: { ambitproject.dev/oauth-test: "true" } }
spec:
  displayName: SaaS (test)
  url: http://ambit-oauth-saas.$NS.svc:8080/mcp
  connection: saas
---
apiVersion: ambitproject.dev/v1alpha1
kind: AccessRule
metadata: { name: oauth-saas, labels: { ambitproject.dev/oauth-test: "true" } }
spec: { allSignedIn: true, servers: [{ name: saas }] }
EOF
kubectl -n "$NS" wait servers.ambitproject.dev saas --for=condition=Ready --timeout=120s >/dev/null || fail "22 the per-user SaaS server is not Ready"
wait_for 60 '[[ $(kubectl -n "$NS" get agentgatewaypolicy ambit-conn-saas -o jsonpath='\''{.status.ancestors[*].conditions[?(@.type=="Accepted")].status}'\'' 2>/dev/null) == True ]]' || fail "22 the per-user SaaS broker policy is not accepted"
BROKER=$(freeport); kubectl -n "$NS" port-forward "pod/$CPOD" "$BROKER:8082" >/dev/null 2>&1 & echo $! >> "$W/pids"
HADM=$(freeport); kubectl -n "$NS" port-forward pod/ambit-hydra-0 "$HADM:4446" >/dev/null 2>&1 & echo $! >> "$W/pids"
HADMPUB=$(freeport); kubectl -n "$NS" port-forward pod/ambit-hydra-0 "$HADMPUB:4444" >/dev/null 2>&1 & echo $! >> "$W/pids"
wait_for 30 '(exec 3<>"/dev/tcp/127.0.0.1/$BROKER") 2>/dev/null && (exec 3<>"/dev/tcp/127.0.0.1/$HADM") 2>/dev/null && (exec 3<>"/dev/tcp/127.0.0.1/$HADMPUB") 2>/dev/null' || fail "22 port-forwards to the broker and Hydra's admin and public front"
person_cmd() { env GW_PORT=$PA GW_PORTS="$PA,$PB" IDP_PORT=$IDPP CA_FILE="$W/allca.pem" AUTH_HOST=$AUTH MCP_HOST=$PUB IDP_HOST=$IDPH CONSOLE_URL="http://127.0.0.1:$CONP" KUBECTL="kubectl -n $NS" CONSOLE_BASE="$BASE" ALICE_PW="$ALICE_PW" ADMIN_PW="$PW" BROKER_PORT="$BROKER" HADM_PORT="$HADM" HADM_PUB_PORT="$HADMPUB" STATE_FILE="$W/person.json" ONE_TOOL=time_get_current_time PRIVATE_MCP="$MCP" SAAS_MCP_URL="http://ambit-oauth-saas.$NS.svc:8080/mcp" HTTP_TIMEOUT=90 "$@"; }
person_cmd "${PY[@]}" test/oauthtest/person.py o2 || fail "22/O2 the agents-and-app-connections-by-person checks failed (see FAIL lines above)"
pass "22/O2 same-person: alice's agent works and refreshes; the broker gives her app token only for her person, none for another person or without the header"
person_cmd "${PY[@]}" test/oauthtest/person.py o3a || fail "22/O3 the legacy grant checks failed before the window end (see FAIL lines above)"
sign_in local admin@ambit.local "$PW" || fail "22 admin sign-in for the window-end hook"
code=$(api POST /api/test/people/window-end '{}')
[[ "$code" == 204 ]] || fail "22 the window-end test hook answered $code: $(cat "$W/api")"
person_cmd "${PY[@]}" test/oauthtest/person.py o3b || fail "22/O3 the legacy grant check failed after the window end (see FAIL lines above)"
pass "22/O3 a grant without ambit_person refreshes while the window is open and is refused after the window end is moved with the test hook"
kubectl -n "$NS" delete connection saas --ignore-not-found >/dev/null
kubectl -n "$NS" delete server saas --ignore-not-found >/dev/null
kubectl -n "$NS" delete accessrule oauth-saas --ignore-not-found >/dev/null
kubectl -n "$GRANTS" delete secret ambit-conn-saas --ignore-not-found >/dev/null
fi

# --- 13 · off again: everything of OAuth goes, the front door stays
# (--force-conflicts: check 18's Argo CD-style re-apply shares ownership of fields of the chart's policies; a change of one of them is then a conflict for Helm 4's server-side apply)
helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/frontdoor/values.yaml \
  --set frontDoor.rateLimit.perCredentialPerMinute=600 --set frontDoor.rateLimit.perSourcePerMinute=1000 --set frontDoor.rateLimit.perPodPerSecond=200 --force-conflicts --wait --timeout 5m >/dev/null
wait_for 120 '[[ -z "$(kubectl -n "$NS" get sts ambit-hydra -o name 2>/dev/null)" ]]' || fail "13 Hydra is still there with oauth.enabled=false"
for o in service/ambit-hydra-public service/ambit-hydra-admin networkpolicy/ambit-hydra configmap/ambit-hydra httproute/ambit-auth-hydra httproute/ambit-auth-app deploy/ambit-auth; do
  [[ -z "$(kubectl -n "$NS" get "$o" -o name 2>/dev/null)" ]] || fail "13 $o is still there"
done
l=$(kubectl -n "$NS" get gateway ambit-public -o jsonpath='{.spec.listeners[*].name}'); [[ "$l" == https ]] || fail "13 the sign-in listener is still on the Gateway: $l"
pass "13 oauth.enabled=false removes Hydra, ambit-auth, their Services, policies, routes and the sign-in listener; the front door's own listener stays"
done_step "oauth${OAUTH_PART:+ part $OAUTH_PART}"
