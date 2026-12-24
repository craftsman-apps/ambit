#!/usr/bin/env bash
# Bundled Valkey password upgrade test (0.9.0 package FX14 PR C): install 0.8.2 with limits.enabled=true and
# oauth.enabled=true, write a marker key in Valkey, upgrade to this chart with one helm upgrade, then roll back to 0.8.2.
# 0 · 0.8.2 installed from oci://ghcr.io/craftsman-apps/charts/ambit with the bundled Valkey (no password) and OAuth on
#     (test/oauth/postgres.yaml and test/oauth/auth-test.yaml, test/frontdoor/values.yaml, test/oauth/values.yaml): the
#     Valkey pod answers PING without a password, and a marker key is set.
# 1 · upgrade to this chart: the console makes Secret ambit-valkey (password, users.acl); the Valkey pod restarts once and
#     answers only with the password (a client without it gets NOAUTH); every client works (ratelimit counts a public
#     request, the console reads a budget count, ambit-auth is ready) and no current pod logs NOAUTH. The marker key is gone.
# 2 · rollback to 0.8.2 with the documented commands: the Valkey pod restarts again without a password, a client without a
#     password works, and the ratelimit service and console work again.
# Reinstalls Ambit: run on your own cluster under /tmp/ambit-kind.lock. Not in a CI e2e part; run it for a release.
#   AMBIT_PREVIOUS_VERSION  the release to upgrade from (default 0.8.2)
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
source test/frontdoor/lib.sh
G=ambitproject.dev
PREV=${AMBIT_PREVIOUS_VERSION:-0.8.2}
PUB=mcp-public.localtest.me
AUTH=auth.localtest.me
: > "$W/pids"
: > "$W/forward.pids"
cleanup() {
  stop_forwards
  for p in $(cat "$W/pids" 2>/dev/null); do kill "$p" 2>/dev/null || true; done
}
trap 'rc=$?; cleanup; on_exit "$rc"' EXIT

# Preflight before the first mutation: this step installs and uninstalls Ambit, so it runs only against a dedicated kind cluster.
[[ -n "${KUBECONFIG:-}" ]] || fail "0a preflight: KUBECONFIG is not set; set it to the kubeconfig of your own kind cluster (never kind-ambit)"
PF_CTX=$(kubectl config current-context 2>/dev/null || true)
[[ "$PF_CTX" == kind-?* ]] || fail "0a preflight: current context '$PF_CTX' is not a kind cluster (KUBECONFIG=$KUBECONFIG)"
[[ "$PF_CTX" != "kind-ambit" ]] || fail "0a preflight: refusing to run on the shared cluster kind-ambit; use your own kind cluster and KUBECONFIG"
if [[ -n "${KIND_CLUSTER:-}" && "$PF_CTX" != "kind-$KIND_CLUSTER" ]]; then
  fail "0a preflight: KIND_CLUSTER=$KIND_CLUSTER but the current context is $PF_CTX"
fi
case "$HOST_PORT" in 8080|8443) fail "0a preflight: BASE uses port $HOST_PORT (the shared local port); run on your own kind cluster's host port" ;; esac
! grep -q 'REDISCLI_AUTH="' docs/upgrading.md || fail "0 docs/upgrading.md still shows REDISCLI_AUTH in a command line"

rnd() { openssl rand -hex 16; }
# wait_ready DEPLOYMENTS...: every Deployment and StatefulSet has finished its rollout.
wait_ready() {
  local x
  for x in "$@"; do kubectl -n "$NS" rollout status "$x" --timeout=300s >/dev/null || fail "wait: $x is not ready"; done
}
valkey_uid() { kubectl -n "$NS" get pod -l app.kubernetes.io/name=ambit-valkey -o jsonpath='{.items[0].metadata.uid}'; }
# valkey_unauth ARGS...: valkey-cli in the bundled Valkey pod after a rollback to a release without a password.
valkey_unauth() { kubectl -n "$NS" exec deploy/ambit-valkey -- sh -c 'unset REDISCLI_AUTH; exec valkey-cli "$@"' sh "$@"; }
# no_noauth LOGS-FROM DEPLOYMENTS...: the current pods of these Deployments log no Valkey authentication error.
no_noauth() {
  local d logs errs i
  for d in "$@"; do
    logs=""
    for i in $(seq 1 30); do
      if logs=$(kubectl -n "$NS" logs "deploy/$d" --all-containers --tail=-1 2>/dev/null) && [[ -n "$logs" ]]; then
        break
      fi
      logs=""
      sleep 2
    done
    [[ -n "$logs" ]] || fail "1 the logs of $d could not be read or are empty after 60 seconds"
    errs=$(grep -Ei 'NOAUTH|WRONGPASS' <<<"$logs" || true)
    if [[ -n "$errs" ]]; then
      fail "1 $d logged a Valkey authentication error after the rollout: ${errs%%$'\n'*}"
    fi
  done
}
# public_request_count CHECK: a request without a key to the public Gateway gets 401 or 403 (not 400 from the ratelimit
# service), and ratelimit raises a counter of domain ambit-public in Valkey.
public_request_count() {
  local c i keys sum allkeys loaded
  public_pods
  [[ ${#PODS[@]} -gt 0 ]] || fail "$1 no running ambit-public pod"
  PA=$(forward "${PODS[0]}")
  keys=""; sum=0; c=""
  for i in $(seq 1 30); do
    c=$(pub "$PA" /mcp -X POST "${MCPH[@]}" -d "$INIT")
    if [[ "$c" == 403 || "$c" == 401 ]]; then
      keys=$(valkey_cli --scan --pattern 'ambit-public*' 2>/dev/null | tr -d '\r' || true)
      sum=0
      for k in $keys; do
        v=$(valkey_cli GET "$k" 2>/dev/null | tr -d '\r' || true)
        [[ "$v" =~ ^[0-9]+$ ]] && sum=$((sum + v))
      done
      (( sum > 0 )) && break
    fi
    sleep 2
  done
  [[ "$c" == 403 || "$c" == 401 ]] || fail "$1 a request without a key to the public Gateway answered $c (400 means the ratelimit service cannot use Valkey): $(head -c 200 "$W/pub")"
  if [[ -z "$keys" ]]; then
    allkeys=$(valkey_cli --scan --pattern '*' 2>/dev/null | tr '\n' ' ' || true)
    loaded=$(rlconfig "$NS" 2>/dev/null | awk 'NR<=4' | tr '\n' ' ' || true)
    fail "$1 ratelimit wrote no ambit-public counter in Valkey (keys: $allkeys); loaded: $loaded"
  fi
  (( sum > 0 )) || fail "$1 ratelimit's ambit-public counters in Valkey are all zero or unreadable (keys: $keys)"
}
# ratelimit_json_count CHECK: the ratelimit service answers its /json endpoint and writes an ambit-public counter in Valkey.
ratelimit_json_count() {
  local port pid i c keys sum k v allkeys loaded vk=valkey_cli
  [[ "${2:-}" == noauth ]] && vk=valkey_unauth
  port=$(python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
  kubectl -n "$NS" port-forward svc/ambit-ratelimit "$port:8080" >/dev/null 2>&1 & pid=$!
  echo "$pid" >> "$W/pids"
  for i in $(seq 1 40); do (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null && break; sleep 0.3; done
  c=""; keys=""; sum=0
  for i in $(seq 1 30); do
    c=$(command curl -s -o "$W/rljson" -w '%{http_code}' --max-time 5 -X POST "http://127.0.0.1:$port/json" -H 'Content-Type: application/json' \
      -d '{"domain":"ambit-public","descriptors":[{"entries":[{"key":"fd_bucket","value":"mcp"},{"key":"fd_source","value":"10.0.0.1"}]}]}' || true)
    if [[ "$c" == 200 ]]; then
      keys=$("$vk" --scan --pattern 'ambit-public*' 2>/dev/null | tr -d '\r' || true)
      sum=0
      for k in $keys; do
        v=$("$vk" GET "$k" 2>/dev/null | tr -d '\r' || true)
        [[ "$v" =~ ^[0-9]+$ ]] && sum=$((sum + v))
      done
      (( sum > 0 )) && break
    fi
    sleep 1
  done
  kill "$pid" 2>/dev/null || true
  [[ "$c" == 200 ]] || fail "$1 ratelimit /json answered $c: $(head -c 200 "$W/rljson")"
  if [[ -z "$keys" ]]; then
    allkeys=$("$vk" --scan --pattern '*' 2>/dev/null | tr '\n' ' ' || true)
    loaded=$(rlconfig "$NS" 2>/dev/null | awk 'NR<=4' | tr '\n' ' ' || true)
    fail "$1 ratelimit wrote no ambit-public counter in Valkey (keys: $allkeys); loaded: $loaded"
  fi
  (( sum > 0 )) || fail "$1 ratelimit's ambit-public counters in Valkey are all zero or unreadable (keys: $keys)"
}
# ambit_auth_ticket CHECK VK: ambit-auth registers a client, writes a login ticket in Valkey for an authorization
# request, then reads and uses the ticket up when following the login step (redirect to the identity provider).
ambit_auth_ticket() {
  local check=$1 vk=$2 port c cid challenge loc loc2 ticket idpport pid i body cb
  public_pods
  [[ ${#PODS[@]} -gt 0 ]] || fail "$check no running ambit-public pod"
  stop_forwards
  port=$(forward "${PODS[0]}")
  c=$(command curl -sS -o "$W/reg" -w '%{http_code}' --max-time 20 --cacert "$W/ca.pem" --connect-to "$AUTH:443:127.0.0.1:$port" \
    -X POST -H 'Content-Type: application/json' --data '{"client_name":"valkey-check","application_type":"web","redirect_uris":["https://chatgpt.com/connector_platform_oauth_redirect"]}' "https://$AUTH/register" || true)
  [[ "$c" == 201 ]] || fail "$check ambit-auth /register answered $c: $(head -c 200 "$W/reg")"
  cid=$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1])).get("client_id",""))' "$W/reg" || true)
  [[ -n "$cid" ]] || fail "$check ambit-auth /register returned no client_id"
  challenge=$(python3 -c 'import secrets;print(secrets.token_urlsafe(32))')
  c=$(command curl -sS -o "$W/authbody" -D "$W/authhdr" -w '%{http_code}' --max-time 20 --cacert "$W/ca.pem" --connect-to "$AUTH:443:127.0.0.1:$port" \
    -c "$W/authcookies" -b "$W/authcookies" -G "https://$AUTH/oauth2/auth" \
    --data-urlencode "client_id=$cid" --data-urlencode "redirect_uri=https://chatgpt.com/connector_platform_oauth_redirect" \
    --data-urlencode "response_type=code" --data-urlencode "code_challenge=$challenge" --data-urlencode "code_challenge_method=S256" \
    --data-urlencode "state=valkey-check" --data-urlencode "resource=https://$PUB/mcp" || true)
  [[ "$c" == 302 ]] || fail "$check ambit-auth /oauth2/auth answered $c: $(head -c 200 "$W/authbody")"
  loc=$(awk 'tolower($1)=="location:"{print $2}' "$W/authhdr" | tr -d '\r')
  [[ "$loc" == "https://$AUTH/login?"* ]] || fail "$check /oauth2/auth did not redirect to the login step: $loc"
  ticket=$("$vk" --scan --pattern 'ambit:oauth:ticket:login:*' 2>/dev/null | awk 'NR==1{print $1}' | tr -d '\r' || true)
  [[ -n "$ticket" ]] || fail "$check ambit-auth wrote no login ticket in Valkey"
  c=$(command curl -sS -o "$W/authbody" -D "$W/authhdr" -w '%{http_code}' --max-time 20 --cacert "$W/ca.pem" --connect-to "$AUTH:443:127.0.0.1:$port" \
    -c "$W/authcookies" -b "$W/authcookies" "$loc" || true)
  [[ "$c" == 302 ]] || fail "$check the login step answered $c, not a redirect to the identity provider: $(head -c 200 "$W/authbody")"
  loc2=$(awk 'tolower($1)=="location:"{print $2}' "$W/authhdr" | tr -d '\r')
  [[ "$loc2" == "https://$IDPH/authorize?"* ]] || fail "$check the login step did not redirect to the identity provider: $loc2"
  idpport=$(python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
  kubectl -n "$NS" port-forward svc/ambit-oauth-idp "$idpport:443" >/dev/null 2>&1 & pid=$!
  echo "$pid" >> "$W/pids"
  for i in $(seq 1 40); do (exec 3<>"/dev/tcp/127.0.0.1/$idpport") 2>/dev/null && break; sleep 0.3; done
  body=$(python3 -c 'import sys,urllib.parse as u; q=u.parse_qs(u.urlparse(sys.argv[1]).query); q={k:v[0] for k,v in q.items() if k in ("state","nonce","code_challenge","redirect_uri")}; q.update(user="alice",action="login"); print(u.urlencode(q))' "$loc2")
  c=$(command curl -sS -o "$W/idpbody" -D "$W/idphdr" -w '%{http_code}' --max-time 20 --cacert "$W/allca.pem" --connect-to "$IDPH:443:127.0.0.1:$idpport" \
    -X POST -H 'Content-Type: application/x-www-form-urlencoded' --data "$body" "https://$IDPH/authorize" || true)
  [[ "$c" == 302 ]] || fail "$check the identity provider answered $c: $(head -c 200 "$W/idpbody")"
  cb=$(awk 'tolower($1)=="location:"{print $2}' "$W/idphdr" | tr -d '\r')
  [[ "$cb" == "https://$AUTH/callback?"* ]] || fail "$check the identity provider did not redirect to the callback: $cb"
  c=$(command curl -sS -o "$W/authbody" -D "$W/authhdr" -w '%{http_code}' --max-time 20 --cacert "$W/ca.pem" --connect-to "$AUTH:443:127.0.0.1:$port" \
    -c "$W/authcookies" -b "$W/authcookies" "$cb" || true)
  [[ "$c" == 302 ]] || fail "$check the callback answered $c, not a redirect after using the login ticket: $(head -c 200 "$W/authbody")"
  loc3=$(awk 'tolower($1)=="location:"{print $2}' "$W/authhdr" | tr -d '\r')
  [[ -n "$loc3" && "$loc3" != *error=* ]] || fail "$check the callback redirected with an error: $loc3"
  [[ "$("$vk" EXISTS "$ticket" 2>/dev/null | tr -d '\r')" == 0 ]] || fail "$check the login ticket $ticket is still in Valkey after the callback"
  kill "$pid" 2>/dev/null || true
}
# console_budget_count CHECK DAY: the signed-in bootstrap admin reads a budget count of 2 written in Valkey.
console_budget_count() {
  local c day=$2 vk=valkey_cli
  [[ "${3:-}" == noauth ]] && vk=valkey_unauth
  "$vk" SET "ambit-llm_group_eng_user_admin@ambit.local_$day" 2 >/dev/null
  sign_in local admin@ambit.local "$PW" || fail "$1 bootstrap admin sign-in"
  c=$(api GET /api/budgets)
  [[ "$c" == 200 ]] || fail "$1 GET /api/budgets answered $c: $(head -c 300 "$W/api")"
  python3 - "$W/api" <<'PY' || fail "$1 the console Budgets API does not show the count from Valkey (countsMissing?): $(head -c 500 "$W/api")"
import json, sys
d = json.load(open(sys.argv[1]))
b = [x for x in d if x["group"] == "eng"]
assert len(b) == 1, d
assert not b[0].get("countsMissing"), b[0]
assert any(u["email"] == "admin@ambit.local" and u["used"] == 2 for u in b[0]["users"]), b[0]["users"]
PY
}

# --- 0 · certificates, PostgreSQL, the OAuth stand-ins and the Secrets (all test values)
mkdir -p "$W/tls"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=oauth-test-ca" -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign" -keyout "$W/dbca.key" -out "$W/dbca.pem" >/dev/null 2>&1
openssl req -newkey rsa:2048 -nodes -keyout "$W/pg.key" -out "$W/pg.csr" -subj "/CN=ambit-pg17" >/dev/null 2>&1
printf 'subjectAltName=DNS:ambit-pg17.%s.svc,DNS:ambit-pg17.%s.svc.cluster.local\nextendedKeyUsage=serverAuth\nbasicConstraints=CA:FALSE\n' "$NS" "$NS" > "$W/pg.ext"
openssl x509 -req -in "$W/pg.csr" -CA "$W/dbca.pem" -CAkey "$W/dbca.key" -CAcreateserial -out "$W/pg.crt" -days 1 -extfile "$W/pg.ext" >/dev/null 2>&1
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj "/CN=$PUB" -addext "subjectAltName=DNS:$PUB,DNS:$AUTH" -keyout "$W/tls.key" -out "$W/ca.pem" >/dev/null 2>&1
IDPH="ambit-oauth-idp.$NS.svc"
openssl req -newkey rsa:2048 -nodes -keyout "$W/idp.key" -out "$W/idp.csr" -subj "/CN=$IDPH" >/dev/null 2>&1
printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\nbasicConstraints=CA:FALSE\n' "$IDPH" > "$W/idp.ext"
openssl x509 -req -in "$W/idp.csr" -CA "$W/dbca.pem" -CAkey "$W/dbca.key" -CAcreateserial -out "$W/idp.crt" -days 1 -extfile "$W/idp.ext" >/dev/null 2>&1
cat "$W/ca.pem" "$W/dbca.pem" > "$W/allca.pem"
kubectl create namespace "$NS" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
SU=$(rnd); HP=$(rnd); SYS=$(rnd 24)
sec() { kubectl -n "$NS" create secret "$@" --dry-run=client -o yaml | kubectl apply -f - >/dev/null; }
sec tls ambit-public-tls --cert="$W/ca.pem" --key="$W/tls.key"
sec tls ambit-pg-tls --cert="$W/pg.crt" --key="$W/pg.key"
sec tls ambit-oauth-idp-tls --cert="$W/idp.crt" --key="$W/idp.key"
sec generic ambit-pg-superuser --from-literal=password="$SU"
sec generic ambit-oauth-db-ca --from-file=ca.crt="$W/dbca.pem"
sec generic ambit-oauth-idp-ca --from-file=ca.crt="$W/dbca.pem"
sec generic ambit-oauth-hydra --from-literal=system="$SYS"
sec generic ambit-oauth-cookie --from-literal=cookie="$(rnd 24)"
sec generic ambit-oauth-idp --from-literal=client-secret="$(rnd 24)"
sec generic ambit-oauth-db --from-literal=dsn="postgres://hydra:$HP@ambit-pg17.$NS.svc:5432/hydra?sslmode=verify-full&sslrootcert=/ca/ca.crt&max_conns=8&max_idle_conns=4"
kubectl -n "$NS" create configmap ambit-oauth-test --from-literal=issuer="https://$IDPH" --from-literal=redirect="https://$AUTH/callback" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$NS" apply -f test/oauth/postgres.yaml >/dev/null
kubectl -n "$NS" scale statefulset ambit-pg15 --replicas=0 >/dev/null 2>&1 || true
kubectl -n "$NS" rollout status statefulset/ambit-pg17 --timeout=300s >/dev/null || fail "0 PostgreSQL 17 is not ready"
kubectl -n "$NS" exec ambit-pg17-0 -- psql -q -U postgres -v ON_ERROR_STOP=1 \
  -c "CREATE ROLE hydra LOGIN PASSWORD '$HP' NOSUPERUSER CONNECTION LIMIT 40" -c "CREATE DATABASE hydra OWNER hydra" >/dev/null ||
  fail "0 could not create the hydra role and database"
kubectl -n "$NS" apply -f test/oauth/auth-test.yaml >/dev/null

# CRDs and CRDs chart (as `make install`), then remove any older Ambit release.
kubectl apply --server-side --force-conflicts -f deploy/crds/ >/dev/null
command helm upgrade --install ambit-crds charts/ambit-crds -n "$NS" --wait >/dev/null
command helm uninstall ambit -n "$NS" --wait >/dev/null 2>&1 || true
kubectl -n "$NS" delete agentgatewaypolicy ambit-access-log --ignore-not-found >/dev/null 2>&1 || true
kubectl -n "$NS" delete configmap ambit-access-log-base ambit-access-mode --ignore-not-found >/dev/null 2>&1 || true

VALS=(-f test/frontdoor/values.yaml -f test/oauth/values.yaml
  --set frontDoor.replicas=1 --set gateway.replicas=1 --set oauth.auth.replicas=1
  --set "oauth.signIn.issuer=https://$IDPH"
  --set "oauth.auth.consoleURL=http://ambit-oauth-console.$NS.svc:8085")
PORT=(); [[ "$HOST_PORT" != 8080 ]] && PORT=(--set "gateway.port=$HOST_PORT" --set "console.url=$BASE")
kubectl -n "$NS" delete secret ambit-initial-admin --ignore-not-found >/dev/null   # the old console makes its own (plain) one
git show "v$PREV:charts/ambit/values-kind.yaml" > "$W/prev-values.yaml" || fail "0 no tag v$PREV in this checkout"
command helm install ambit oci://ghcr.io/craftsman-apps/charts/ambit --version "$PREV" -n "$NS" \
  -f "$W/prev-values.yaml" "${VALS[@]}" ${PORT[@]+"${PORT[@]}"} \
  --set console.image.repository=ghcr.io/craftsman-apps/ambit-console --set console.image.tag="$PREV" --set console.image.pullPolicy=IfNotPresent \
  --wait --timeout 15m >/dev/null || fail "0 install of release $PREV"
prev_rev=$(command helm history ambit -n "$NS" -o json | python3 -c 'import json,sys; print(json.load(sys.stdin)[-1]["revision"])')
wait_ready deploy/ambit-console deploy/ambit-dex deploy/ambit-controller deploy/ambit-guard deploy/ambit-ratelimit deploy/ambit-valkey deploy/ambit-auth deploy/ambit-public \
  statefulset/ambit-clickhouse statefulset/ambit-hydra deploy/ambit-otel-collector deploy/ambit-oauth-idp deploy/ambit-oauth-console
wait_for 60 "kubectl -n '$NS' get secret ambit-initial-admin >/dev/null" || fail "0 the console did not make Secret ambit-initial-admin"
# The release $PREV keeps the plain password in the Secret: read it here, before the upgrade. Step 1 checks that the upgrade replaces it
# with a hash, and every sign-in below uses this same password (an admin of an old install is not locked out).
PW=$(kubectl -n "$NS" get secret ambit-initial-admin -o jsonpath='{.data.password}' | base64 -d)
valkey_old=$(valkey_uid)
out=$(kubectl -n "$NS" exec deploy/ambit-valkey -- valkey-cli PING 2>&1 || true)
[[ "$out" == PONG ]] || fail "0 on $PREV the bundled Valkey without a password should answer PONG: $out"
kubectl -n "$NS" exec deploy/ambit-valkey -- valkey-cli SET e2e:before-upgrade 1 >/dev/null
pass "0 $PREV installed with limits and OAuth on: the bundled Valkey (pod $valkey_old) answers PING without a password, a marker key is set"

# --- 1 · one helm upgrade: the console makes ambit-valkey, the Valkey pod restarts once and requires the password
helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml "${VALS[@]}" ${PORT[@]+"${PORT[@]}"} --wait --timeout 15m >/dev/null ||
  fail "1 helm upgrade to this chart"
wait_ready deploy/ambit-console deploy/ambit-dex deploy/ambit-controller deploy/ambit-guard deploy/ambit-ratelimit statefulset/ambit-valkey deploy/ambit-auth deploy/ambit-public \
  statefulset/ambit-clickhouse statefulset/ambit-hydra deploy/ambit-otel-collector deploy/ambit-oauth-idp deploy/ambit-oauth-console
# The console writes the hash after it starts, and again later when Dex is not reachable yet: wait for it.
admin_keys() { kubectl -n "$NS" get secret ambit-initial-admin -o go-template='{{range $k, $v := .data}}{{$k}} {{end}}'; }
wait_for 180 '[[ $(admin_keys) == "email hash " ]]' || fail "1 after the upgrade the Secret ambit-initial-admin should hold email and hash only, it holds: $(admin_keys)"
sign_in local admin@ambit.local "$PW" || true
[[ $(me_status) == 200 ]] || fail "1 the old admin password does not work after the upgrade"
kubectl -n "$NS" get secret ambit-valkey >/dev/null 2>&1 || fail "1 the console did not make Secret ambit-valkey"
pwv=$(kubectl -n "$NS" get secret ambit-valkey -o jsonpath='{.data.password}' | base64 -d)
acl=$(kubectl -n "$NS" get secret ambit-valkey -o go-template='{{index .data "users.acl"}}' | base64 -d)
hash=$(printf %s "$pwv" | shasum -a 256 | awk '{print $1}')
[[ "$pwv" =~ ^[A-Za-z0-9]{40}$ ]] || fail "1 the password in ambit-valkey is not 40 letters or digits"
[[ "$acl" == "user default on #$hash ~* &* +@all"* ]] || fail "1 users.acl does not hold the default user with the SHA-256 of the password: $acl"
# The documented command in docs/upgrading.md (password on standard input) works and answers INFO server.
docout=$(kubectl -n "$NS" get secret ambit-valkey -o jsonpath='{.data.password}' | base64 -d |
  kubectl -n "$NS" exec -i statefulset/ambit-valkey -- valkey-cli --askpass INFO server 2>&1 || true)
grep -qE 'redis_version|valkey_version' <<<"$docout" || fail "1 the documented valkey-cli --askpass command failed: $(head -c 200 <<<"$docout")"
valkey_new=$(valkey_uid)
[[ -n "$valkey_new" && "$valkey_new" != "$valkey_old" ]] || fail "1 the bundled Valkey pod did not restart at the upgrade ($valkey_old -> $valkey_new)"
kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-valkey -o json | python3 -c '
import json, sys
ps = json.load(sys.stdin)["items"]
assert len(ps) == 1, [p["metadata"]["name"] for p in ps]
p = ps[0]
assert p["status"]["phase"] == "Running" and not p["metadata"].get("deletionTimestamp"), p["status"]["phase"]
assert all(s["ready"] and s["restartCount"] == 0 for s in p["status"]["containerStatuses"]), p["status"]["containerStatuses"]
' || fail "1 the bundled Valkey pod is not one running pod without restarts after the upgrade"
args=$(kubectl -n "$NS" get statefulset ambit-valkey -o jsonpath='{.spec.template.spec.containers[0].args}')
envs=$(kubectl -n "$NS" get statefulset ambit-valkey -o jsonpath='{.spec.template.spec.containers[0].env}')
! grep -qF "$pwv" <<<"$args $envs" || fail "1 the plain Valkey password is in the Valkey Deployment's args or env"
out=$(kubectl -n "$NS" exec statefulset/ambit-valkey -- sh -c 'unset REDISCLI_AUTH; valkey-cli PING' 2>&1 || true)
[[ "$out" == *NOAUTH* ]] || fail "1 a client without the password was not refused with NOAUTH: $out"
[[ "$(valkey_cli EXISTS e2e:before-upgrade 2>/dev/null | tr -d '\r')" == 0 ]] || fail "1 the marker key survived the Valkey restart: counters should start again"
hold_for_midnight 300
day=$(( $(date -u +%s) / 86400 * 86400 ))
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: valkey-eng }
spec: { group: eng, userRequestsPerDay: 1000 }
YAML
public_request_count "1 after the upgrade"
console_budget_count "1 after the upgrade" "$day"
ambit_auth_ticket "1 after the upgrade" valkey_cli
[[ $(kubectl -n "$NS" get deploy ambit-auth -o jsonpath='{.status.readyReplicas}') == 1 ]] || fail "1 ambit-auth is not ready with the Valkey password"
sleep 3
no_noauth ambit-ratelimit ambit-auth ambit-console
pass "1 one helm upgrade: the Valkey pod restarted once to $valkey_new; ambit-valkey has password and users.acl; a client without the password gets NOAUTH; ratelimit counts a public request, the console reads a budget count, ambit-auth writes and uses up a login ticket in Valkey and is ready; no current pod logs NOAUTH"

# --- 2 · rollback to the previous release with the documented commands: the Valkey has no password again and works
kubectl -n "$NS" scale deployment ambit-controller --replicas=0 >/dev/null
kubectl -n "$NS" wait --for=delete pod -l app.kubernetes.io/name=ambit-controller --timeout=120s >/dev/null
kubectl -n "$NS" delete agentgatewaypolicy ambit-access-log >/dev/null
command helm rollback ambit "$prev_rev" -n "$NS" --wait --timeout 15m >/dev/null || fail "2 helm rollback to revision $prev_rev ($PREV)"
wait_ready deploy/ambit-console deploy/ambit-dex deploy/ambit-controller deploy/ambit-guard deploy/ambit-ratelimit deploy/ambit-valkey deploy/ambit-auth deploy/ambit-public \
  statefulset/ambit-clickhouse statefulset/ambit-hydra deploy/ambit-otel-collector deploy/ambit-oauth-idp deploy/ambit-oauth-console
valkey_rolled=$(valkey_uid)
[[ -n "$valkey_rolled" && "$valkey_rolled" != "$valkey_new" ]] || fail "2 the bundled Valkey pod did not restart at the rollback ($valkey_new -> $valkey_rolled)"
out=$(kubectl -n "$NS" exec deploy/ambit-valkey -- sh -c 'unset REDISCLI_AUTH; valkey-cli PING' 2>&1 || true)
[[ "$out" == PONG ]] || fail "2 after the rollback the bundled Valkey should answer PING without a password: $out"
ratelimit_json_count "2 after the rollback" noauth
hold_for_midnight 300
day=$(( $(date -u +%s) / 86400 * 86400 ))
console_budget_count "2 after the rollback" "$day" noauth
ambit_auth_ticket "2 after the rollback" valkey_unauth
[[ $(kubectl -n "$NS" get deploy ambit-auth -o jsonpath='{.status.readyReplicas}') == 1 ]] || fail "2 ambit-auth is not ready after the rollback"
[[ $(kubectl -n "$NS" get deploy ambit-controller -o jsonpath='{.status.readyReplicas}') == 1 ]] || fail "2 ambit-controller is not ready after the rollback"
kubectl -n "$NS" delete secret ambit-valkey >/dev/null || fail "2 could not delete Secret ambit-valkey after the rollback"
pass "2 rollback to $PREV: the Valkey pod restarted again to $valkey_rolled without a password; a client without a password answers PONG; ratelimit counts a /json request, the console reads the budget count, ambit-auth writes and uses up a login ticket in Valkey and is ready; Secret ambit-valkey deleted"

# --- 3 · upgrade again after deleting Secret ambit-valkey: the console makes a new password
helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml "${VALS[@]}" ${PORT[@]+"${PORT[@]}"} --wait --timeout 15m >/dev/null ||
  fail "3 helm upgrade to this chart after deleting the Secret"
wait_ready deploy/ambit-console deploy/ambit-dex deploy/ambit-controller deploy/ambit-guard deploy/ambit-ratelimit statefulset/ambit-valkey deploy/ambit-auth deploy/ambit-public \
  statefulset/ambit-clickhouse statefulset/ambit-hydra deploy/ambit-otel-collector deploy/ambit-oauth-idp deploy/ambit-oauth-console
kubectl -n "$NS" get secret ambit-valkey >/dev/null 2>&1 || fail "3 the console did not make a new Secret ambit-valkey"
new_pw=$(kubectl -n "$NS" get secret ambit-valkey -o jsonpath='{.data.password}' | base64 -d)
new_acl=$(kubectl -n "$NS" get secret ambit-valkey -o go-template='{{index .data "users.acl"}}' | base64 -d)
new_hash=$(printf %s "$new_pw" | shasum -a 256 | awk '{print $1}')
[[ "$new_hash" != "$hash" ]] || fail "3 the console kept the old password after Secret ambit-valkey was deleted"
[[ "$new_acl" == "user default on #$new_hash ~* &* +@all"* ]] || fail "3 the new users.acl does not hold the new password's SHA-256"
out=$(valkey_cli PING 2>/dev/null | tr -d '\r' || true)
[[ "$out" == PONG ]] || fail "3 the bundled Valkey does not answer PING with the new password"
pass "3 upgraded again after deleting Secret ambit-valkey: the console made a new password (the SHA-256 differs from step 1's) and users.acl matches it; valkey-cli PING answers PONG"
# --- 4 · the counters are on a volume (0.10.0): they survive a deleted pod and a stopped process, and a used sign-in ticket stays used
kubectl -n "$NS" get pvc ambit-valkey-data -o jsonpath='{.status.phase}' | grep -x Bound >/dev/null || fail "4 the claim ambit-valkey-data is not Bound"
args=$(kubectl -n "$NS" get statefulset ambit-valkey -o jsonpath='{.spec.template.spec.containers[0].args}')
[[ "$args" == *'"--appendfsync","always"'* ]] || fail "4 with OAuth on, appendfsync should be always: $args"
valkey_cli SET e2e:counter 5 EX 3600 >/dev/null
valkey_cli SET e2e:ticket 1 EX 660 >/dev/null
valkey_cli DEL e2e:ticket >/dev/null # used up
kept() { # kept WHEN
  local c t
  c=$(valkey_cli GET e2e:counter 2>/dev/null | tr -d '\r'); t=$(valkey_cli EXISTS e2e:ticket 2>/dev/null | tr -d '\r')
  [[ "$c" == 5 && "$t" == 0 ]] || fail "4 $1: the counter is '$c' (want 5), the used ticket exists '$t' (want 0)"
}
old=$(valkey_uid)
kubectl -n "$NS" delete pod ambit-valkey-0 >/dev/null
wait_ready statefulset/ambit-valkey
[[ "$(valkey_uid)" != "$old" ]] || fail "4 the pod was not replaced"
kept "after a deleted pod"
kubectl -n "$NS" exec statefulset/ambit-valkey -- sh -c 'kill -TERM 1' >/dev/null 2>&1 || true
wait_for 60 "[[ \$(kubectl -n '$NS' get pod ambit-valkey-0 -o jsonpath='{.status.containerStatuses[0].restartCount}') -ge 1 ]]" || fail "4 the container did not restart"
wait_ready statefulset/ambit-valkey
kept "after a stopped process"
leaked=$(kubectl -n "$NS" exec statefulset/ambit-valkey -- sh -c 'grep -rl -e "user default" -e "$0" /data 2>/dev/null || true' "$new_hash")
[[ -z "$leaked" ]] || fail "4 the volume holds the ACL or the password hash: $leaked"
pass "4 the counter and the used ticket are the same after a deleted pod and a stopped process; /data holds no ACL or password hash"

# --- 5 · (E2) how long the store is away at a restart of the pod
gone=0
kubectl -n "$NS" rollout restart statefulset/ambit-valkey >/dev/null
end=$((SECONDS + 90)); start=
while (( SECONDS < end )); do
  if [[ "$(valkey_cli PING 2>/dev/null | tr -d '\r')" != PONG ]]; then start=${start:-$(date +%s)}
  elif [[ -n "$start" ]]; then gone=$(($(date +%s) - start)); break; fi
  sleep 0.5
done
wait_ready statefulset/ambit-valkey
pass "5 (E2) the bundled Valkey did not answer for about $gone s at a restart"

# --- 6 · (E3) a full Valkey removes the keys that end soonest, whatever they count, and stays within its memory limit while it rewrites its file
valkey_info() { valkey_cli INFO "$1" | tr -d '\r' | awk -F: -v k="$2" '$1==k{print $2}'; }
valkey_state() { kubectl -n "$NS" get pod ambit-valkey-0 -o jsonpath="{.status.containerStatuses[0].$1}"; }
# fill FROM TO: minute keys of random data. The file must get the data itself: a SETRANGE is written as a short command.
fill() { valkey_sh "i=$1; while [ \$i -lt $2 ]; do head -c 1048576 /dev/urandom | base64 | valkey-cli -x SET e2e:minute:\$i; valkey-cli EXPIRE e2e:minute:\$i 360; i=\$((i+1)); done" >/dev/null; }
restarts=$(valkey_state restartCount); rewrites=$(valkey_info persistence aof_rewrites)
valkey_sh 'for i in 1 2 3; do valkey-cli SET e2e:month:soon:$i 1 EX 300; valkey-cli SET e2e:month:late:$i 1 EX 72000; done' >/dev/null
fill 0 100  # about 135 MiB
[[ "$(valkey_info persistence aof_rewrites)" -gt "$rewrites" ]] || valkey_cli BGREWRITEAOF >/dev/null
fill 100 150  # about 200 MiB in all, written while the file may be rewritten
wait_for 120 '[[ $(valkey_info persistence aof_rewrite_in_progress) == 0 && $(valkey_info persistence aof_rewrite_scheduled) == 0 ]]' || fail "6 the rewrite of the append-only file did not end"
[[ "$(valkey_state restartCount)" == "$restarts" ]] || fail "6 the Valkey container restarted while about 200 MiB were written: $(valkey_state lastState)"
[[ "$(valkey_state lastState.terminated.reason)" != OOMKilled ]] || fail "6 the Valkey container was OOMKilled while about 200 MiB were written"
after=$(valkey_info persistence aof_rewrites); status=$(valkey_info persistence aof_last_bgrewrite_status)
[[ "$after" -gt "$rewrites" && "$status" == ok ]] || fail "6 no rewrite of the append-only file: aof_rewrites $rewrites before and $after after, status $status"
soon=$(valkey_cli EXISTS e2e:month:soon:1 e2e:month:soon:2 e2e:month:soon:3 | tr -d '\r')
late=$(valkey_cli EXISTS e2e:month:late:1 e2e:month:late:2 e2e:month:late:3 | tr -d '\r')
[[ "$late" == 3 ]] || fail "6 counters that end in 20 hours were removed before minute keys: $late of 3 left"
pass "6 (E3) after about 200 MiB of minute keys: $late of 3 counters ending in 20 h are left, $soon of 3 ending in 5 minutes; no restart, no OOMKill, aof_rewrites $rewrites before and $after after, file now $(valkey_info persistence aof_current_size) bytes"

# --- 7 · (E1) what appendfsync always costs inside the pod; the measurement through the gateway is done by hand
for mode in always everysec; do
  valkey_cli CONFIG SET appendfsync "$mode" >/dev/null
  out=$(valkey_sh 'valkey-benchmark -a "$REDISCLI_AUTH" -t incr -n 20000 -c 10 --csv' | tail -1)
  pass "7 (E1) appendfsync $mode: $out"
done
valkey_cli CONFIG SET appendfsync always >/dev/null
valkey_cli FLUSHDB >/dev/null
done_step valkey
