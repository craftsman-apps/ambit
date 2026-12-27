# Shared helpers for the step tests. Source after setting NS.
BASE=${BASE:-http://console.localtest.me:8080}
source "$(dirname "${BASH_SOURCE[0]}")/kindnode.sh"   # kind_node, kind_context: from the current kubectl context, never a default name (#953)
# url_port URL: the port of the URL's authority as a number (08080 is 8080), empty without one.
url_port() { local a=${1#*://}; a=${a%%[/?#]*}; a=${a##*@}; [[ "$a" == *:* && "${a##*:}" =~ ^[0-9]+$ ]] && echo $((10#${a##*:})) || true; }
# HOST_PORT: the host port of the cluster these tests run against; the gateway, Keycloak and MCP addresses below follow it.
HOST_PORT=$(url_port "$BASE")
# Ports 8080 and 8443 are the ones of a shared local Ambit (kind/cluster.yaml). A test that starts with them sends its requests
# to that cluster, and `ambit check` takes its test-call address from console.url, so a script must run on a cluster of its own:
# set BASE (http://console.localtest.me:<port>) to the port of that cluster. GitHub Actions (CI is set) has its own cluster on
# 8080; on a machine that has no other Ambit, AMBIT_ALLOW_DEFAULT_PORT=1 says the same. A script that has such an address
# written in its own code (not a comment) is not converted yet: it is refused too.
if [[ -z "${CI:-}" && "${AMBIT_ALLOW_DEFAULT_PORT:-}" != 1 ]]; then
  for _u in "$BASE" "${KEYCLOAK:-}" "${MCP:-}" "${AMBIT_LLM_URL:-}"; do
    case "$(url_port "$_u")" in
      8080|8443) echo "FAIL the address $_u uses port 8080 or 8443, the ports of a shared local Ambit. Run on a cluster of your own: set BASE=http://console.localtest.me:<its host port> (and KEYCLOAK, MCP, AMBIT_LLM_URL if you set them)."; exit 1 ;;
    esac
  done
  if [[ -f "${BASH_SOURCE[1]:-}" ]] && grep -v '^[[:space:]]*#' "${BASH_SOURCE[1]}" | grep -E '(localtest\.me|localhost|127\.0\.0\.1):(8080|8443)' >/dev/null; then
    echo "FAIL ${BASH_SOURCE[1]} has an address on port 8080 or 8443 in its code, the ports of a shared local Ambit, and is not converted to run on a cluster of its own yet (set AMBIT_ALLOW_DEFAULT_PORT=1 only on a machine that has no other Ambit)."
    exit 1
  fi
fi
# Real model calls are opt-in (#924): the local provider key file is used only with OPENROUTER_USE_KEY=1 (the CI job sets it, with the
# repository secret). Otherwise OPENROUTER_KEY_FILE is replaced by a path that does not exist, so no key is copied into a test cluster
# and the checks that need the real provider are skipped (HAVE_KEY=false).
if [[ "${OPENROUTER_USE_KEY:-}" == 1 ]]; then OPENROUTER_KEY_FILE=${OPENROUTER_KEY_FILE:-$HOME/.config/ambit/openrouter-api-key}
else OPENROUTER_KEY_FILE=/nonexistent/no-key; fi
export OPENROUTER_KEY_FILE
export MOCK_PORT=8080   # the port the mock servers listen on inside their pods (not a host port)
# admin_pw [NS]: the bootstrap admin's password of the cluster of the current kubectl context. The cluster keeps only a bcrypt
# hash, so test/adminpw.sh sets a password with `ambit admin reset-password` on the first call and prints it on every call.
admin_pw() { "$(dirname "${BASH_SOURCE[0]}")/adminpw.sh" "${1:-${NS:-ambit-system}}"; }
CURL_CA=${CURL_CA:-}   # set to a CA file when BASE is https with a private CA
W=$(mktemp -d)
# A step passes only if it reaches done_step. macOS's bash 3.2 exits 0 from an EXIT trap after an
# unset-variable error, which would turn a failed test green; this catches that on every bash.
FINISHED=
done_step() { FINISHED=1; echo "PASS: step $1"; }
# Every failure also prints one line that a program can count (.github/scripts/e2e-failures.sh): E2E-FAIL step=<step> check=<id>.
# The step is the name of the script that sourced this file (test/step12.sh: 12; test/stepoauth1.sh runs test/stepoauth.sh: oauth);
# the check is the first word of the message of fail(), so start every message with the number or name of the check.
E2E_STEP=$(basename "${BASH_SOURCE[1]:-$0}" .sh); E2E_STEP=${E2E_STEP#step}
E2E_REPORTED=
e2e_fail_line() { local c=${1%%[ :]*}; c=${c:-unknown}; E2E_REPORTED=1; echo "E2E-FAIL step=$E2E_STEP check=${c//[^A-Za-z0-9._\/-]/_}"; }
on_exit() {
  local rc=$1
  # A script that stops while an attack check is pending (a sign_in that failed, or any command under `set -e`) failed that check:
  # without this record a passing retry of the step would leave no fail record of the first run.
  if [[ -z "$FINISHED" && $rc -ne 0 && -z "$E2E_REPORTED" && -n "$AT_CHECK" ]]; then
    (fail "$AT_CHECK the script stopped${SIGNIN_ERROR:+: $SIGNIN_ERROR}") || true; E2E_REPORTED=1
  fi
  if [[ -z "$FINISHED" && $rc -eq 0 ]]; then echo "FAIL: the script stopped before its last check"; rc=1; fi
  # a command that failed under `set -e` (no fail() call) is a failure too: check=stopped
  if [[ -z "$FINISHED" && $rc -ne 0 && -z "$E2E_REPORTED" ]]; then e2e_fail_line stopped || true; fi
  rm -rf "$W"; exit "$rc"
}
trap 'on_exit $?' EXIT
# Upgrade checks (test/upgrade.sh) run the steps against a candidate version: AMBIT_CHART is a copy of
# the chart with candidate subcharts, AMBIT_EXTRA_VALUES a values file with candidate images. Every
# "helm upgrade ambit charts/ambit" in the steps goes through here; unset, nothing changes.
helm() {
  local a args=() tls=
  for a in "$@"; do
    case "$a" in test/keycloak/values-sso.yaml|test/tls/values-tls.yaml) a=$(rendered "$a") ;; esac
    [[ "$a" == *values-tls.yaml ]] && tls=1
    args+=("$a")
  done
  set -- "${args[@]}"
  if [[ "${1:-}" == upgrade && "${3:-}" == charts/ambit ]]; then
    args=("$@")
    args[2]=${AMBIT_CHART:-charts/ambit}
    # A cluster with its own port: console.url follows BASE (`ambit check` and the console build their addresses from it).
    # gateway.port follows the host port too: pods reach *.localtest.me:<host port> (CoreDNS sends it to the gateway
    # Service), so Dex cannot reach Keycloak while the Service listens on 8080 only. https (step 3c) keeps the chart's own values.
    # An https upgrade (step 3c, test/tls/values-tls.yaml) keeps the https console.url of its values file (rendered with this
    # cluster's https host port); gateway.tls.port follows that port, because the redirect from http names it (#926).
    local own=()
    if [[ -n "$tls" ]]; then
      [[ "$HOST_PORT" != 8080 ]] && own+=(--set "gateway.port=$HOST_PORT")
      [[ "${HTTPS_PORT:-8443}" != 8443 ]] && own+=(--set "gateway.tls.port=$HTTPS_PORT")
    elif [[ "$BASE" == http://* && "$HOST_PORT" != 8080 ]]; then own=(--set "console.url=$BASE" --set "gateway.port=$HOST_PORT")
    fi
    command helm "${args[@]}" ${AMBIT_EXTRA_VALUES:+-f "$AMBIT_EXTRA_VALUES"} ${own[@]+"${own[@]}"}
  else
    command helm "$@"
  fi
}
# rendered FILE: a copy of a test manifest or values file (test/keycloak, test/connections, test/tls) with the host ports of
# this cluster instead of the default 8080 (http) and 8443 (https, HTTPS_PORT); prints its path. On the default ports the
# copy equals the file. The files name those ports in the addresses that browsers, Dex and the gateway use for the host.
rendered() {
  local o; mkdir -p "$W/rendered"; o="$W/rendered/$(basename "$1")"
  sed -e "s/localtest\\.me:8080/localtest.me:$HOST_PORT/g" -e "s/localtest\\.me:8443/localtest.me:${HTTPS_PORT:-8443}/g" "$1" > "$o"; echo "$o"
}
# Attack-test case IDs: at_case (and at_case_where) tag the next pass or fail; see test/lib-attack.sh.
source "$(dirname "${BASH_SOURCE[0]}")/lib-attack.sh"
pass() {
  echo "PASS $1$(_at_ids_suffix)"
  _at_record pass "$1" "${BASH_SOURCE[1]:-$0}" || exit 1
}
fail() {
  echo "FAIL $1$(_at_ids_suffix)"; e2e_fail_line "$1"; [[ -t 1 ]] || { echo "FAIL $1$(_at_ids_suffix)" >&2; e2e_fail_line "$1" >&2; }
  _at_record fail "$1" "${BASH_SOURCE[1]:-$0}" || true; exit 1
}  # also stderr: stdout may be captured

# hop METHOD URL [curl args]: one request with the shared cookie jar; sets CODE (000: no answer), LOC and HOP (the request,
# without the query: that is where codes and state values are).
hop() {
  local m=$1 u=$2; shift 2
  HOP="$m ${u%%\?*}"; CODE=000; LOC=
  curl -s ${CURL_CA:+--cacert "$CURL_CA"} -X "$m" -o "$W/body" -D "$W/hdr" -b "$W/jar" -c "$W/jar" "$@" "$u" || return
  CODE=$(awk 'NR==1{print $2}' "$W/hdr")
  LOC=$(awk 'tolower($1)=="location:"{print $2}' "$W/hdr" | tr -d '\r')
  if [[ -n "$LOC" && "$LOC" != http* ]]; then LOC="$(sed -E 's|^(https?://[^/]+).*|\1|' <<<"$u")$LOC"; fi
  cat "$W/hdr" >> "$W/all-headers"
}
# follow: keep following redirects until a non-redirect response.
follow() { local n=0; while [[ "$CODE" =~ ^30 && $n -lt 15 ]]; do hop GET "$LOC" || return; n=$((n+1)); done; }
# form_action: the first <form action> on the last page, made absolute.
form_action() {
  local a; a=$(grep -o 'action="[^"]*"' "$W/body" | sed -n '1p' | cut -d'"' -f2 | sed 's/&amp;/\&/g')
  [[ -z "$a" || "$a" == http* ]] && echo "$a" || echo "$BASE$a"
}
# sign_in CONNECTOR USER PASSWORD: Dex local form (login=) or Keycloak form (username=). It returns 1 and says which request
# failed when one gets no answer or does not end in a 2xx status, or when there is no form; CODE and $W/body are then that answer,
# for a test that expects a refusal (`sign_in ... || true`). Without `||` the script stops there.
SIGNIN_ERROR=
sign_in() {
  rm -f "$W/jar" "$W/all-headers"; SIGNIN_ERROR=
  local field=username action
  [[ "$1" == local ]] && field=login
  if hop GET "$BASE/auth/login?connector=$1" && follow && [[ "$CODE" == 2* ]]; then
    action=$(form_action)
    if [[ -z "$action" ]]; then SIGNIN_ERROR="no sign-in form at $HOP"
    elif hop POST "$action" --data-urlencode "$field=$2" --data-urlencode "password=$3" && follow && [[ "$CODE" == 2* ]]; then return 0
    fi
  fi
  SIGNIN_ERROR="sign-in of $2 through $1 failed: ${SIGNIN_ERROR:-$HOP -> $CODE}"
  echo "$SIGNIN_ERROR" >&2
  return 1
}
# token USER: an access token from the Keycloak test realm (password grant, client ambit-cli-test).
token() { command curl -s --max-time 10 -d grant_type=password -d client_id=ambit-cli-test -d username="$1" -d password="$1-test-pass" \
  "${KEYCLOAK:-http://keycloak.localtest.me:$HOST_PORT}/realms/acme/protocol/openid-connect/token" | uv run --no-project python -c 'import json,sys;print(json.load(sys.stdin)["access_token"])'; }
# api METHOD PATH [JSON]: console API call with the signed-in cookie jar; body in $W/api
api() {
  local -a a=(-s -o "$W/api" -w '%{http_code}' -X "$1" -b "$W/jar")
  [[ $# -ge 3 ]] && a+=(-H 'Content-Type: application/json' -d "$3")
  command curl "${a[@]}" "$BASE$2"
}
# valkey_cli ARGS...: valkey-cli in the bundled Valkey pod, authenticated with the password of this test cluster
# (Secret ambit-valkey). The plain password is not in the Valkey pod's own environment; REDISCLI_AUTH is set for this
# one command only.
valkey_cli() {
  local pw; pw=$(kubectl -n "$NS" get secret ambit-valkey -o jsonpath='{.data.password}' | base64 -d)
  printf '%s\n' "$pw" | kubectl -n "$NS" exec -i statefulset/ambit-valkey -- sh -c 'IFS= read -r REDISCLI_AUTH; export REDISCLI_AUTH; exec valkey-cli "$@"' sh "$@"
}
# valkey_sh SCRIPT: a shell command in the bundled Valkey pod with REDISCLI_AUTH set (for example a pipeline of
# valkey-cli commands).
valkey_sh() {
  local pw; pw=$(kubectl -n "$NS" get secret ambit-valkey -o jsonpath='{.data.password}' | base64 -d)
  printf '%s\n' "$pw" | kubectl -n "$NS" exec -i statefulset/ambit-valkey -- sh -c 'IFS= read -r REDISCLI_AUTH; export REDISCLI_AUTH; exec sh -c "$1"' sh "$1"
}
# object_version PATH: the version that an edit form opened now would send, from GET PATH. It works for a rule
# (GET /api/access-rules/NAME) and for an agent (GET /api/agents/NAME). A budget has no route of its own: read it from the list
# (GET /api/budgets). A PUT of a rule or a budget, and a PATCH of an agent, must carry the version ("version"); without it the
# console answers 400.
object_version() {
  api GET "$1" >/dev/null
  uv run --no-project python -c "import json;print(json.load(open('$W/api'))['version'])"
}
# reached_provider CODE: the gateway allowed an LLM request and OpenRouter answered. 200, or OpenRouter's own
# free-tier 429 ("rate-limited upstream"): both prove the request passed Ambit's checks. Sets VIA for the log.
reached_provider() {
  VIA="$1 from OpenRouter"
  [[ "$1" == 200 ]] && return 0
  if [[ "$1" == 429 ]] && grep -q '"code":429' "$W/llm" && grep -qi 'rate-limited upstream\|Provider returned error' "$W/llm"; then
    VIA="429 from OpenRouter (free-tier limit; the gateway allowed the request)"; return 0
  fi
  return 1
}
# live_pods NS [KUBECTL-GET-ARGS...]: the names of the pods that are not being deleted, one per line. A rollout restart,
# a Helm upgrade or a pod delete leaves the old pod in the list (with a deletion timestamp, often still "Running") until
# it has ended, so a step that counts pods, takes the first one or forwards a port to each one right after a restart reads
# only these (#957). live_pod NS [ARGS...] is the first of them. Example: live_pods "$NS" -l app.kubernetes.io/name=ambit-guard
live_pods() { local ns=$1; shift; kubectl -n "$ns" get pods "$@" -o go-template='{{range .items}}{{if not .metadata.deletionTimestamp}}{{.metadata.name}}{{"\n"}}{{end}}{{end}}'; }
live_pod() { live_pods "$@" | sed -n 1p; }
# sso_settled NS: after a Helm upgrade that restarts Dex or the console, wait until sign-in reaches only the new pods
# (#242). rollout status returns when an old pod is marked for deletion, not when it stops: Dex rolls with a surge pod,
# so the old Dex, with the old connectors and issuer, can still answer for a moment, and even after it is gone the
# Service (the console's code exchange goes to http://ambit-dex:5556) can still send a request to its address.
sso_settled() {
  kubectl -n "$1" rollout status deploy/ambit-dex --timeout=180s >/dev/null  # the new pods exist; then the old ones go
  kubectl -n "$1" rollout status deploy/ambit-console --timeout=180s >/dev/null
  wait_for 120 "[[ \$(kubectl -n '$1' get pods -l 'app.kubernetes.io/name in (dex,ambit-console),!ambit-test-probe' -o name | wc -l) -eq 2 ]]" ||
    fail "old Dex or console pods still exist: $(kubectl -n "$1" get pods -l 'app.kubernetes.io/name in (dex,ambit-console),!ambit-test-probe' --no-headers)"
  # A console writes the record of a first sign-in only while it holds the key Lease, and a new console pod gets it about 15 s
  # after it is ready (the old holder's Lease has to expire); until then such a sign-in gets 503 (docs/oauth.md). Wait for it.
  local holder="kubectl -n '$1' get lease ambit-key-writer -o jsonpath='{.spec.holderIdentity}'" console="live_pod '$1' -l app.kubernetes.io/name=ambit-console"
  wait_for 120 "[[ \$($holder) == \$($console) ]]" ||
    fail "the new console pod does not hold the key Lease (holder: $(eval "$holder"), pod: $(eval "$console"))"
  # The Dex image (distroless since v2.46) has no shell, so the 20 requests come from a short-lived pod that carries Dex's
  # label (the Dex NetworkPolicy lets Dex's own pods reach port 5556). It has no ports, so the Service never selects it, and its label
  # ambit-test-probe keeps a leftover probe out of the pod count above. The first request (a new pod's DNS lookup took 1 s) is a warm-up.
  wait_for 90 "kubectl -n '$1' run sso-probe-\$RANDOM --rm -i --restart=Never --quiet --image='${CURL_IMAGE:-curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a}' --labels=app.kubernetes.io/name=dex,ambit-test-probe=sso --command -- sh -c 'curl -s -m 5 -o /dev/null http://ambit-dex:5556/dex/healthz; for i in \$(seq 1 20); do curl -sf -m 2 -o /dev/null http://ambit-dex:5556/dex/healthz || exit 1; done'" ||
    fail "the ambit-dex Service does not answer 20 requests in a row"
}
me_status() { curl -s ${CURL_CA:+--cacert "$CURL_CA"} -o "$W/me" -w '%{http_code}' -b "$W/jar" "$BASE/api/me"; }

# rlconfig NS: the limits envoy ratelimit has actually loaded, from its debug endpoint (port 6070) through the
# API server's pod proxy. Its image has no shell tools, so the mounted ConfigMap cannot be read with exec.
# Lines look like "ambit-llm.spend_group_eng: unit=DAY requests_per_unit=5, shadow_mode: false, ...".
rlconfig() {
  local pod; pod=$(live_pod "$1" -l app.kubernetes.io/name=ambit-ratelimit --field-selector=status.phase=Running 2>/dev/null)
  [[ -n "$pod" ]] && kubectl get --raw "/api/v1/namespaces/$1/pods/$pod:6070/proxy/rlconfig" 2>/dev/null
}
# wait_rl NS TEXT: wait until the loaded limits contain TEXT; fail after 3 minutes (ConfigMaps reach pods in up to ~2)
wait_rl() {
  for _ in $(seq 1 60); do [[ "$(rlconfig "$1")" == *"$2"* ]] && return 0; sleep 3; done
  fail "ratelimit did not load '$2' (loaded: $(rlconfig "$1" | sed -n '1,5p' | tr '\n' ' '))"
}
# ensure_llm_setup NS: Keycloak test IdP, SSO + LLM chart values, provider key Secret, test catalog.
# Every LLM test calls this, so each can run on its own after `make install`.
ensure_llm_setup() {
  local ns=$1 keyfile=${OPENROUTER_KEY_FILE:-$HOME/.config/ambit/openrouter-api-key}
  kubectl -n "$ns" apply -f "$(rendered test/keycloak/keycloak.yaml)" >/dev/null
  kubectl -n "$ns" rollout status deploy/keycloak --timeout=300s >/dev/null
  helm upgrade ambit charts/ambit -n "$ns" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --wait --timeout 5m >/dev/null
  sso_settled "$ns"
  HAVE_KEY=false
  if [[ -s "$keyfile" ]]; then
    kubectl -n "$ns" create secret generic ambit-llm-openrouter --from-file=Authorization="$keyfile" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
    HAVE_KEY=true
  else
    kubectl -n "$ns" create secret generic ambit-llm-openrouter --from-literal=Authorization=no-key --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  fi
  kubectl -n "$ns" apply -f test/llm/objects.yaml >/dev/null
  # A fake OpenAI-compatible model with a price (test/llm/mock.yaml), for token counts and cost.
  kubectl -n "$ns" create secret generic ambit-llm-mock --from-literal=Authorization=not-used --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$ns" apply -f test/llm/mock.yaml >/dev/null
  kubectl -n "$ns" rollout restart deploy/mock-llm deploy/mock-classifier >/dev/null
  kubectl -n "$ns" rollout status deploy/mock-llm --timeout=180s >/dev/null
  kubectl -n "$ns" rollout status deploy/mock-classifier --timeout=180s >/dev/null
  kubectl -n "$ns" wait models.ambitproject.dev --all --for=condition=Ready --timeout=120s >/dev/null
}
me_field() { uv run --no-project python -c "import json,sys;v=json.load(open('$W/me')).get('$1');print(json.dumps(v))"; }

# MCP through the gateway.
MCP=${MCP:-http://mcp.localtest.me:$HOST_PORT/mcp}
TOOLS=""
# mcp_open TOKEN: starts an MCP session; sets TOK and SID.
mcp_open() {
  TOK=$1
  command curl -s -D "$W/mh" -o /dev/null -H "Authorization: Bearer $TOK" -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' \
    -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"step4a","version":"1"}}}' "$MCP"
  SID=$(awk 'tolower($1)=="mcp-session-id:"{print $2}' "$W/mh" | tr -d '\r')
  [[ -n "$SID" ]] || fail "no MCP session: $(head -1 "$W/mh")"
  mcp_send '{"jsonrpc":"2.0","method":"notifications/initialized"}' >/dev/null
}
# mcp_status TOKEN: the HTTP status of one initialize request with the key or token.
mcp_status() {
  command curl -s --max-time 15 -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
    -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"step","version":"1"}}}' "$MCP"
}
# console_kubectl ARGS: kubectl as the console's service account with a pod name. Admission lets nobody else write key objects
# (charts/ambit/templates/keys/admission.yaml); step 4c acts as the namespace controller the same way.
console_kubectl() {
  kubectl -n "$NS" --as="system:serviceaccount:$NS:ambit-console" \
    --as-user-extra="authentication.kubernetes.io/pod-name=$(live_pod "$NS" -l app.kubernetes.io/name=ambit-console)" "$@"
}
# forge_test_key EMAIL GROUPS-JSON TARGETS-JSON SECONDS: a console test key made the way the console makes it
# (docs/maintainers/console-test-key.md). The console never gives the key to a browser, so a test that holds the gateway to the
# key's scope makes the key itself instead of a test hook in the console. Sets FKEY (the key), FKID and FEND (the epoch second
# when it ends); drop_forged_keys deletes it. The console's hourly repair deletes a test key that ends later than six minutes.
FORGED_IDS=()
forge_test_key() {
  # a random id: a key left by a run that stopped early must not make this create fail with "already exists"
  local email=$1 id; id=$(printf 'scopekey%s' "$(printf '%04d' $((RANDOM % 10000)) | tr 0-9 a-j)")
  FORGED_IDS+=("$id") # before the create: a create whose answer is lost is still deleted
  FKEY="ambit_$(openssl rand -hex 22)"
  local hash now end owner
  hash=$(printf %s "$FKEY" | shasum -a 256 | cut -d' ' -f1); owner=$(printf %s "$email" | shasum -a 256 | cut -c1-32)
  now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  end=$(date -u -v+"$4"S +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d "$4 seconds" +%Y-%m-%dT%H:%M:%SZ)
  FEND=$(( $(date +%s) + $4 )); FKID=$id
  console_kubectl create -f - >/dev/null <<EOF
apiVersion: v1
kind: Secret
metadata:
  name: ambit-key-$id
  labels: { ambitproject.dev/key: "true", ambitproject.dev/key-owner: $owner, ambitproject.dev/key-console-test: "true", ambitproject.dev/key-mcp: "true" }
  annotations:
    ambitproject.dev/key-name: "console test: server time"
    ambitproject.dev/key-prefix: console-test
    ambitproject.dev/key-owner-email: $email
    ambitproject.dev/key-created: $now
    ambitproject.dev/key-expires: $end
    ambitproject.dev/key-signed-in: $now
    ambitproject.dev/key-ceiling: $end
    ambitproject.dev/key-scope: mcp
    ambitproject.dev/key-console-test: server/time
type: Opaque
stringData:
  key: '{"keyHash":"sha256:$hash","metadata":{"keyId":"$id","email":"$email","groups":$2,"until":"$end","consoleTest":true,"consoleTestTargets":$3}}'
EOF
}
drop_forged_keys() { for id in ${FORGED_IDS[@]+"${FORGED_IDS[@]}"}; do console_kubectl delete secret "ambit-key-$id" --ignore-not-found >/dev/null 2>&1 || true; done; }
# mcp_send JSON: one request in the open session; prints the JSON-RPC response (SSE or plain JSON).
mcp_send() {
  command curl -s -H "Authorization: Bearer $TOK" -H "Mcp-Session-Id: $SID" -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' -d "$1" "$MCP" | awk '/^data: /{print substr($0, 7); next} /^\{/{print}'
}
# tools TOKEN: opens a session and sets TOOLS to the sorted tool names this user sees, space separated.
# mcp_ready NS: the MCP test servers (test/mcp/objects.yaml) run and the gateway serves them. A step that applies
# them must wait here: on a fresh cluster (CI runs steps in parallel parts) they are not ready at once.
mcp_ready() {
  kubectl -n "$1" wait "servers.ambitproject.dev" --all --for=condition=Ready --timeout=300s >/dev/null ||
    fail "MCP servers not Ready: $(kubectl -n "$1" get servers.ambitproject.dev -o wide)"
  kubectl -n "$1" wait "accessrules.ambitproject.dev" --all --for=condition=Ready --timeout=60s >/dev/null || fail "access rules not Ready"
  kubectl -n "$1" wait agentgatewaybackend/ambit-mcp --for=condition=Accepted --timeout=60s >/dev/null || fail "MCP backend not accepted"
}
# toolhive_settled NS [SECS]: ToolHive's operator has finished restarting what it owns for the image MCP servers: every Server that has
# an image has its proxy Deployment, which runs the operator's runner image (TOOLHIVE_RUNNER_IMAGE) and is rolled out, every server
# StatefulSet is rolled out, and no pod of them is still terminating (an old proxy that is shutting down still takes requests that the
# gateway sends to its old address: this is when the HTTP 500 of issue #1045 happens). After a `helm upgrade` that moves ToolHive, the
# operator starts that restart about 20 s after Helm has returned (measured on kind), so `helm --wait` and the rollout of Ambit's own
# Deployments are over before it begins; a check that runs then meets the restart. Bounded: 1 (and a message on stderr) after SECS
# seconds, default 300. 0 at once when there is no operator (mcp.enabled false). 1 at once when kubectl cannot be read or the operator
# does not name its runner image: never a silent pass. Sets TOOLHIVE_RESTART_FROM to the Unix time of the poll before the one that first saw
# a proxy on the new image (the restart began after it), or leaves it empty when the first poll already saw one (it began earlier).
toolhive_settled() {
  local ns=$1 secs=${2:-300} end op want servers pending nnew first=1 prev last=
  end=$((SECONDS + secs)); TOOLHIVE_RESTART_FROM=
  op=$(kubectl --request-timeout=20s -n "$ns" get deploy -l app.kubernetes.io/name=toolhive-operator -o jsonpath='{.items[*].metadata.name}') ||
    { echo "toolhive_settled: kubectl cannot list the ToolHive operator" >&2; return 1; }
  op=${op%% *}
  [[ -n "$op" ]] || return 0
  want=$(kubectl --request-timeout=20s -n "$ns" get deploy "$op" -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="TOOLHIVE_RUNNER_IMAGE")].value}') || want=
  [[ -n "$want" ]] || { echo "toolhive_settled: the operator $op has no env TOOLHIVE_RUNNER_IMAGE" >&2; return 1; }
  while :; do
    prev=$(date -u +%s)
    # The Servers that have an image are read in every round: a failed read is "not settled", never an empty list.
    servers=$(kubectl --request-timeout=20s -n "$ns" get servers.ambitproject.dev -o jsonpath='{range .items[?(@.spec.image)]}{.metadata.name}{" "}{end}' 2>/dev/null) || servers="servers-lookup-failed"
    pending=$( (kubectl --request-timeout=20s -n "$ns" get deploy,statefulset,pods -o json 2>/dev/null || echo "") | python3 -c '
import json, sys
want, servers = sys.argv[1], sys.argv[2].split()
try:
    items = json.load(sys.stdin)["items"]
except Exception:
    print("kubectl-failed|0"); sys.exit()
out, proxies, owned, new = [], set(), set(), 0
for o in items:
    if o["kind"] == "Pod" or not any(r.get("kind") == "MCPServer" for r in o["metadata"].get("ownerReferences", [])):
        continue
    s, sp, name = o.get("status", {}), o["spec"], o["metadata"]["name"]
    n = sp.get("replicas", 1)
    owned.add(name)
    if o["kind"] == "Deployment":
        proxies.add(name)
        new += sp["template"]["spec"]["containers"][0]["image"] == want
    if s.get("observedGeneration") != o["metadata"].get("generation"):
        out.append(name)
    elif o["kind"] == "Deployment":
        if sp["template"]["spec"]["containers"][0]["image"] != want or not (s.get("updatedReplicas", 0) == s.get("replicas", 0) == s.get("availableReplicas", 0) == n):
            out.append(name)
    elif s.get("currentRevision") != s.get("updateRevision") or s.get("readyReplicas", 0) != n:
        out.append(name)
# a pod of a proxy (<deployment>-<hash>-<id>) or of a server (<statefulset>-<n>) that is still shutting down
for o in items:
    if o["kind"] == "Pod" and o["metadata"].get("deletionTimestamp") and any(o["metadata"]["name"].startswith(w + "-") for w in owned):
        out.append(o["metadata"]["name"] + "(terminating)")
out += [x + "(no proxy yet)" for x in servers if x not in proxies]
print(" ".join(out) + "|" + str(new))' "$want" "$servers") || pending="check-failed|0"
    nnew=${pending##*|}; pending=${pending%|*}
    if [[ -z "$TOOLHIVE_RESTART_FROM" && "$nnew" =~ ^[0-9]+$ ]] && (( nnew > 0 )) && (( first == 0 )); then TOOLHIVE_RESTART_FROM=$last; fi
    [[ -z "$pending" && "$servers" != *servers-lookup-failed* ]] && return 0
    (( SECONDS < end )) || { echo "ToolHive is still restarting these after $secs s: $pending$([[ "$servers" == *servers-lookup-failed* ]] && echo " (the Servers could not be read)")" >&2; return 1; }
    first=0; last=$prev
    sleep 2
  done
}
# toolhive_candidate_values TGZ: a values file (on stdout) that gives the operator, the proxy runner and vmcp the images that the ToolHive chart
# TGZ ships. The Ambit chart pins these three images itself (values.yaml, toolhive-operator.operator.*), so a candidate chart alone would
# keep the old ones and the upgrade would move nothing but the chart. 1 (and a message on stderr) when one of them is not in the chart.
toolhive_candidate_values() {
  local k v out=$'toolhive-operator:\n  operator:\n'
  for k in image toolhiveRunnerImage vmcpImage; do
    v=$(tar -xzOf "$1" toolhive-operator/values.yaml 2>/dev/null | sed -n "s/^  $k: *\([^ #]*\).*/\1/p" | sed -n '1p')
    [[ -n "$v" ]] || { echo "toolhive_candidate_values: no operator.$k in $1" >&2; return 1; }
    out+="    $k: $v"$'\n'
  done
  v=$(tar -xzOf "$1" toolhive-operator/values.yaml 2>/dev/null | awk '
    /^registryAPI:/ { in_reg = 1; next }
    in_reg && /^[^[:space:]]/ { exit }
    in_reg && /^  image:[[:space:]]*/ { sub(/^  image:[[:space:]]*/, ""); sub(/[[:space:]]+#.*$/, ""); gsub(/"/, ""); print; exit }')
  [[ -n "$v" ]] || { echo "toolhive_candidate_values: no registryAPI.image in $1" >&2; return 1; }
  out+="  registryAPI:"$'\n'"    image: $v"$'\n'
  printf %s "$out"
}
# upgrade_bad_counts FILE FROM TO: FILE has one line "<unix time of the answer> <kind> [<unix time of the request>]" for every
# request that failed (test/upgrade.sh). Prints "<seconds with a failure from FROM to TO> <seconds with a failure at any other
# time>": each second from the request to its answer counts once, however many requests failed in it.
upgrade_bad_counts() {
  awk -v from="$2" -v to="$3" 'NF >= 2 { for (t = (NF >= 3 ? $3 : $1) + 0; t <= $1 + 0; t++) if (!(t in seen)) { seen[t] = 1; if (t >= from && t <= to) i++; else o++ } } END { print i + 0, o + 0 }' "$1" 2>/dev/null || echo "0 0"
}
tools() {
  mcp_open "$1"
  TOOLS=$(mcp_send '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' |
    uv run --no-project python -c 'import json,sys;print(" ".join(sorted(t["name"] for t in json.loads(sys.stdin.read())["result"]["tools"])))')
}
# try_tools TOKEN: like tools, but an error (e.g. a 500 while the gateway reloads) sets TOOLS to "<error>"
# instead of ending the test; for use inside wait_for.
try_tools() { TOOLS=$( (tools "$1" >/dev/null 2>&1 && echo "$TOOLS") ) || TOOLS="<error>"; }
# call NAME ARGS: calls a tool in the open session; prints "ok <text>" or "error <message>".
call() {
  mcp_send "{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"tools/call\",\"params\":{\"name\":\"$1\",\"arguments\":$2}}" |
    uv run --no-project python -c 'import json,sys
d=json.loads(sys.stdin.read())
# A refusal is a JSON-RPC error (agentgateway v1.5.0) or a result with isError (v1.6.0 for ExtMcp refusals).
r=d.get("result",{}); t=r.get("content",[{}])[0].get("text","").replace("\n"," ")
print("error "+d["error"]["message"] if "error" in d else ("error " if r.get("isError") else "ok ")+t)'
}

# hold_for_midnight SECS: daily counters (budgets) are keyed by the UTC day, and a charge goes to the day in which the
# answer's token counts arrive. A check that reads a counter by `day=` must not run across 00:00 UTC (#427: a stream that
# started at 23:59:52 was charged to the next day's key, and the check read the old one). When fewer than SECS seconds
# remain in the UTC day, wait until just after midnight. `now` is for testing the function.
hold_for_midnight() {
  local now=${2:-$(date -u +%s)} left
  left=$(( 86400 - now % 86400 ))
  if (( left <= $1 )); then echo "waiting $((left + 1)) s for 00:00 UTC (daily counters change their key)"; sleep $((left + 1)); fi
}
# wait_for SECS CMD: run CMD (eval) every 2 s until it succeeds; non-zero when SECS pass first.
wait_for() {
  local end=$((SECONDS + $1))
  while ! eval "$2" >/dev/null 2>&1; do (( SECONDS < end )) || return 1; sleep 2; done
}
# connect_app NAME USER PASS: the browser flow for Connection NAME — console -> SaaS login -> console callback.
connect_app() {
  hop GET "$BASE/connections/$1/connect"; follow
  local action; action=$(form_action)
  [[ -n "$action" ]] || fail "no saas login form for $1 (HTTP $CODE)"
  hop POST "$action" --data-urlencode "username=$2" --data-urlencode "password=$3"; follow
  grep -q "connected=$1" "$W/all-headers" || fail "connect $1 for $2 did not return to /connections?connected=$1"
}
# pod_curl LABELS URL [CURL ARGS...]: HTTP status of URL seen from a short-lived pod with LABELS (comma separated,
# e.g. "app.kubernetes.io/name=ambit-controller"); always 3 characters, 000 = curl made no connection, ERR = no probe answered (a probe that did not run proves nothing). Needs NS, CURL_IMAGE.
# kubectl run --rm -i can lose the output of a container that ends before it attaches (seen in CI: no
# output within 2 s); an empty answer is retried, while curl's own 000 (no connection) is returned at once.
pod_curl() {
  local out labels=$1 url=$2 try; shift 2
  for try in 1 2 3; do
    out=$(kubectl -n "$NS" run "probe-$RANDOM" --rm -i --restart=Never --quiet --image="$CURL_IMAGE" --labels="$labels" --command -- \
      curl -s -m 3 -o /dev/null -w '%{http_code}' "$@" "$url" 2>"$W/pod_curl.err") || true   # kubectl errors stay in $W/pod_curl.err
    out=${out: -3}
    [[ $out =~ ^[0-9]{3}$ ]] && { echo "$out"; return; }
  done
  echo ERR
}
# pod_curl_result LABELS URL [CURL ARGS...]: "R:<http code> <curl exit>" of a request seen from a pod; R:000 28 is a
# timeout (no answer), while R:000 7 is connection refused and R:<1-5xx> 0 is a real HTTP answer.
pod_curl_result() {
  local out labels=$1 url=$2 try; shift 2
  for try in 1 2 3; do
    out=$(kubectl -n "$NS" run "probe-$RANDOM" --rm -i --restart=Never --quiet --image="$CURL_IMAGE" --labels="$labels" --command -- \
      curl -s -m 3 -o /dev/null -w 'R:%{http_code} %{exitcode}' "$@" "$url" 2>"$W/pod_curl.err") || true
    out=$(grep -o 'R:[0-9][0-9][0-9] [0-9]*' <<<"$out" | tail -1 || true)
    [[ $out =~ ^R:[0-9]{3}\ [0-9]+$ ]] && { echo "$out"; return; }
  done
  echo ERR
}

# Personal API keys. mkkey NAME SCOPE (llm|mcp|both): creates a key through the console API as the signed-in
# user (the only way keys are made); sets KEY (shown once) and KID, and records KID in KEYIDS for cleanup.
KEYIDS=()
mkkey() {
  local c
  for _ in $(seq 1 15); do  # 503 while the console takes over the key Lease
    c=$(api POST /api/keys "{\"name\":\"$1\",\"scope\":\"$2\",\"days\":30}"); [[ "$c" == 503 ]] || break; sleep 2
  done
  [[ "$c" == 201 ]] || fail "create key $1: HTTP $c $(cat "$W/api")"
  KEY=$(uv run --no-project python -c 'import json,sys;print(json.load(open(sys.argv[1]))["key"])' "$W/api")
  KID=$(uv run --no-project python -c 'import json,sys;print(json.load(open(sys.argv[1]))["view"]["id"])' "$W/api")
  KEYIDS+=("$KID")
}
