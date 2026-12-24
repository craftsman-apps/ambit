#!/usr/bin/env bash
# Step 1 acceptance: console sign-in with the bootstrap admin through Dex. Run after `make install`.
set -euo pipefail
NS=${1:-ambit-system}
source "$(dirname "$0")/lib.sh"

# 1 · every pod Ready (make install already waited up to 5 minutes)
kubectl -n "$NS" wait deploy --all --for=condition=Available --timeout=180s >/dev/null && pass "1 pods ready"

# 2 · no session: pages redirect to /login, API answers 401
r=$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' "$BASE/")
[[ "$r" == "302 $BASE/login" ]] || fail "2 GET / without session gave: $r"
[[ $(curl -s -o /dev/null -w '%{http_code}' "$BASE/api/me") == 401 ]] || fail "2 /api/me without session"
pass "2 unauthenticated: 302 /login, API 401"

# 3 · bootstrap admin signs in
PW=$(admin_pw)
[[ ${#PW} -eq 24 ]] || fail "3 bootstrap password missing"
sign_in local admin@ambit.local "$PW"
[[ $(me_status) == 200 ]] || fail "3 /api/me after sign-in: $(cat "$W/me")"
grep -q '"email":"admin@ambit.local"' "$W/me" && grep -q '"role":"admin"' "$W/me" && grep -q '"bootstrap":true' "$W/me" \
  || fail "3 wrong identity: $(cat "$W/me")"
pass "3 signed in as admin (bootstrap)"

# 7 · session cookie flags (checked on the Set-Cookie header from this sign-in)
ck=$(grep -i '^set-cookie: ambit_session=' "$W/all-headers" | tail -1)
[[ "$ck" == *HttpOnly* && "$ck" == *"SameSite=Lax"* ]] || fail "7 cookie flags: $(sed -E 's/ambit_session=[^;]*/ambit_session=<redacted>/' <<<"$ck")"
pass "7 session cookie HttpOnly, SameSite=Lax (Secure is added when the URL is https)"

# 6 · sign out, then Back: the page must not come back
r=$(curl -s -o /dev/null -w '%{http_code} %{redirect_url}' -X POST -b "$W/jar" -c "$W/jar" "$BASE/auth/logout")
[[ "$r" == "303 $BASE/login" ]] || fail "6 logout gave: $r"
[[ $(me_status) == 401 ]] || fail "6 /api/me still works after logout"
[[ $(curl -s -o /dev/null -w '%{http_code}' -b "$W/jar" "$BASE/") == 302 ]] || fail "6 dashboard after logout"
pass "6 sign-out ends the session"

# 4 · wrong password: error, no session
sign_in local admin@ambit.local "wrong-password-$RANDOM" || true
grep -qi 'invalid' "$W/body" || fail "4 no error message shown"
grep -q 'ambit_session' "$W/jar" && fail "4 session cookie set for a wrong password"
pass "4 wrong password rejected, no session"

# 5 · helm upgrade keeps the password
helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml --wait --timeout 5m >/dev/null
kubectl -n "$NS" rollout restart deploy/ambit-console >/dev/null
kubectl -n "$NS" rollout status deploy/ambit-console --timeout=120s >/dev/null
sign_in local admin@ambit.local "$PW"
[[ $(me_status) == 200 ]] || fail "5 old password rejected after upgrade and console restart"
pass "5 password unchanged after helm upgrade and console restart"

# 9 · Dex on the console host: only the paths that browsers and the CLI use, no Range header, only the grants Ambit uses
dexcode() { # dexcode CURL_ARGS... PATH: the status after at most 3 redirects; the body is in $W/dex, the headers in $W/dexh
  curl -s -o "$W/dex" -D "$W/dexh" -w '%{http_code}' --max-time 15 --path-as-is -L --max-redirs 3 "${@:1:$#-1}" "$BASE${@: -1}"
}
for p in /dex/.well-known/openid-configuration /dex/keys; do
  [[ $(dexcode "$p") == 200 ]] || fail "9 GET $p on the console host: HTTP $(dexcode "$p")"
done
[[ $(dexcode /dex/.well-known/openid-configuration) == 200 ]] && grep -Eq "\"issuer\": *\"$BASE/dex\"" "$W/dex" || fail "9 the discovery document does not name the issuer $BASE/dex: $(head -c 200 "$W/dex")"
# not routed: the paths that Ambit does not use, and every spelling of them. Each ends in 404 (the console's or Dex's answer), also after a redirect;
# a POST under /dex/auth that is not the password form path is refused with 403 by the Gateway policy.
for p in /dex/userinfo /dex/token/introspect /dex/device /dex/device/code /dex/device/token /dex/logout /dex/healthz /dex /dex/ /dex/userinfo/ /dex/token/ \
         /dex//userinfo //dex/userinfo /dex/auth/../userinfo /dex/auth/%2e%2e/userinfo /dex/auth/%2E%2E/userinfo /dex/auth/..%2fuserinfo /dex/static/../userinfo \
         /dex/theme/../token/introspect /dex/authx /dex/callbackx /dex/keys/x /dex/USERINFO /dex/auth%2f..%2fuserinfo; do
  for m in GET POST; do
    body=(); [[ "$m" == POST ]] && body=(-d 'token=x')
    want=404; [[ "$m" == POST && "$p" == /dex/auth/* ]] && want=403
    c=$(dexcode -X "$m" -H 'Authorization: Bearer x' ${body[@]+"${body[@]}"} "$p")
    [[ "$c" == "$want" ]] || fail "9 $m $p on the console host: HTTP $c, want $want: $(head -c 200 "$W/dex")"
    grep -qi '^www-authenticate:' "$W/dexh" && fail "9 $m $p: an answer with WWW-Authenticate, as Dex gives: $(head -c 200 "$W/dexh")"
  done
done
# a Range header does not reach Dex (a file answers a range with 206 and Content-Range): the answer is the whole file, as without the header
[[ $(dexcode /dex/static/main.css) == 200 ]] || fail "9 /dex/static/main.css: HTTP $(dexcode /dex/static/main.css)"
FULL=$(wc -c < "$W/dex")
for r in 'bytes=0-10' 'bytes=0-1,2-3,4-5,6-7' 'bytes=-5'; do
  [[ $(dexcode -H "Range: $r" /dex/static/main.css) == 200 ]] || fail "9 /dex/static/main.css with Range $r: HTTP $(dexcode -H "Range: $r" /dex/static/main.css), want 200"
  grep -qi '^content-range:' "$W/dexh" && fail "9 Range $r reached Dex: $(head -c 300 "$W/dexh")"
  [[ $(wc -c < "$W/dex") == "$FULL" ]] || fail "9 Range $r: the answer is not the whole file"
done
# the grants: no token exchange, no device code, and no password grant without Dex gateway tokens (llm/mcp.jwt.dex)
for g in urn:ietf:params:oauth:grant-type:token-exchange urn:ietf:params:oauth:grant-type:device_code password; do
  c=$(dexcode -X POST -d "grant_type=$g" -d client_id=ambit-cli -d subject_token=x -d device_code=x -d username=a -d password=b "/dex/token")
  [[ "$c" == 400 ]] && grep -q 'unsupported_grant_type' "$W/dex" || fail "9 POST /dex/token with grant_type=$g: HTTP $c $(head -c 200 "$W/dex")"
done
# the Gateway sets the Content-Type: a sign-in token request that names another one still reaches Dex as a form. Dex reads the
# form and refuses the unknown client (401 invalid_client); without the form type it would see no grant type (400 unsupported_grant_type).
c=$(dexcode -X POST -H 'Content-Type: text/plain' -d grant_type=authorization_code -d client_id=no-such-client -d code=x "/dex/token")
[[ "$c" == 401 ]] && grep -q 'invalid_client' "$W/dex" || fail "9 POST /dex/token with another Content-Type and a form body: HTTP $c $(head -c 200 "$W/dex"), want 401 invalid_client"
pass "9 on the console host: discovery and keys answer; the user info, introspection and device paths and their spellings are 404 (403 from the Gateway for a POST under /dex/auth); a Range header does not reach Dex; a token request that names another Content-Type is read as a form; token exchange, device code and (without Dex gateway tokens) the password grant are refused"

# 9b · The Gateway passes to Dex only the methods and parameters that Ambit's sign-in uses. A normal sign-in above used
# only allowed names; a request with another method, an unknown or undecodable parameter name, the same name percent-encoded
# or twice, or an address over the limit is refused by the Gateway and does not reach Dex (Dex's request counter is unchanged).
dex_requests() { # dex_requests: the sum of Dex's http_requests_total counter, read on its telemetry port through a port-forward
  local pt pid m="" sum
  pt=$(python3 -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
  kubectl -n "$NS" port-forward "pod/$(live_pod "$NS" -l app.kubernetes.io/name=dex)" "$pt:5558" >/dev/null 2>&1 &
  pid=$!
  for _ in $(seq 1 50); do
    m=$(curl -s --max-time 1 "http://127.0.0.1:$pt/metrics" 2>/dev/null) && [[ -n "$m" ]] && break
    m=""; sleep 0.2
  done
  kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true
  [[ -n "$m" ]] || fail "9b could not read Dex's metrics on its telemetry port"
  sum=$(awk '$1 ~ /^http_requests_total/ {s += $2} END {printf "%.0f", s}' <<<"$m")
  [[ -n "$sum" ]] || fail "9b Dex's metrics have no http_requests_total"
  echo "$sum"
}
# An allowed name that is percent-encoded and comes twice passes the Gateway to Dex (Dex answers its normal redirect).
c=$(curl -s -o /dev/null -D "$W/dexposh" -w '%{http_code}' --get \
  --data-urlencode "redirect_uri=$BASE/auth/callback" \
  "$BASE/dex/auth?%63lient_id=ambit-console&response_type=code&scope=openid&%73tate=one&state=two")
loc=$(tr -d '\r' < "$W/dexposh" | awk -F': ' 'tolower($1)=="location"{print $2}')
[[ "$c" == 302 && "$loc" == /dex/auth/local\?* ]] || fail "9b percent-encoded and repeated allowed parameter names did not reach Dex: HTTP $c, Location ${loc:-none}"
# An allowed form body name that is percent-encoded and comes twice also passes the Gateway (Dex refuses the unknown state, 400).
# The connector segment of the password path is percent-encoded too: %6cocal is local.
c=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE/dex/auth/%6cocal/login?state=no-such-state&back=/" \
  --data '%6cogin=admin%40ambit.local&login=other&password=wrong')
[[ "$c" == 400 ]] || fail "9b a percent-encoded path segment, body name and repeated allowed form body name did not reach Dex: HTTP $c"
before=$(dex_requests)
refused_dex() { # refused_dex DESCRIPTION EXPECTED_STATUS CURL_ARGS...
  local d=$1 want=$2 got; shift 2
  got=$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 --path-as-is "$@")
  [[ "$got" == "$want" ]] || fail "9b $d: Gateway answered HTTP $got, want $want"
}
# another method: POST /dex/auth is refused with 403 by the Gateway policy; PUT/DELETE under /dex and GET /dex/token fall to the
# console, which answers 404 for the Dex paths that no Dex rule matches
refused_dex "POST /dex/auth" 403 -X POST "$BASE/dex/auth?state=x"
refused_dex "PUT /dex/auth/local" 404 -X PUT "$BASE/dex/auth/local"
refused_dex "DELETE /dex/static/main.css" 404 -X DELETE "$BASE/dex/static/main.css"
refused_dex "GET /dex/token" 404 "$BASE/dex/token"
# a POST under /dex/auth that is not the password form path: an empty segment, .., percent-encoded .. or a slash in the
# segment (403 from the authorization rule; Dex is not reached)
refused_dex "POST /dex/auth//login" 403 -X POST "$BASE/dex/auth//login?state=x&back=/"
refused_dex "POST /dex/auth/../login" 403 -X POST "$BASE/dex/auth/../login?state=x&back=/"
refused_dex "POST /dex/auth/%2e%2e/login" 403 -X POST "$BASE/dex/auth/%2e%2e/login?state=x&back=/"
refused_dex "POST /dex/auth/a%2Fb/login" 403 -X POST "$BASE/dex/auth/a%2Fb/login?state=x&back=/"
# unknown parameter name (403 from the policy), the same name percent-encoded, twice, both, and undecodable names
refused_dex "an unknown parameter name" 403 "$BASE/dex/auth?state=x&unknown_param=1"
refused_dex "the unknown name percent-encoded" 403 "$BASE/dex/auth?state=x&%75nknown_param=1"
refused_dex "the unknown name twice" 403 "$BASE/dex/auth?state=x&unknown_param=1&unknown_param=2"
refused_dex "the unknown name front and percent-encoded too" 403 "$BASE/dex/auth?state=x&unknown_param=1&%75nknown_param=2"
refused_dex "a malformed percent-encoded name" 403 "$BASE/dex/auth?state=x&%zz=1"
refused_dex "a name that is not UTF-8" 403 "$BASE/dex/auth?state=x&%FF=1"
# the password form body: unknown, percent-encoded unknown and twice (403 from the policy)
refused_dex "an unknown form body name" 403 -X POST "$BASE/dex/auth/local/login?state=x&back=/" --data 'login=a&password=b&unknown_param=1'
refused_dex "the unknown body name percent-encoded" 403 -X POST "$BASE/dex/auth/local/login?state=x&back=/" --data 'login=a&password=b&%75nknown_param=1'
refused_dex "the unknown body name twice" 403 -X POST "$BASE/dex/auth/local/login?state=x&back=/" --data 'login=a&password=b&unknown_param=1&unknown_param=2'
# an address over the limit (2048 bytes of path and query) with an allowed name; a keys address over that limit; a
# callback address over 8192 bytes; a password form body over 8192 bytes (all 403 from the policy)
long=$(python3 -c 'print("q" * 2100)')
refused_dex "an address over 2048 bytes" 403 "$BASE/dex/auth?state=$long"
refused_dex "a keys address over 2048 bytes" 403 "$BASE/dex/keys?x=$long"
cb_long=$(python3 -c 'print("s" * 8300)')
refused_dex "a callback address over 8192 bytes" 403 "$BASE/dex/callback?state=$cb_long"
long_pw=$(python3 -c 'print("p" * 9000)')
refused_dex "a password form body over 8192 bytes" 403 -X POST "$BASE/dex/auth/local/login?state=x&back=/" --data "login=a&password=$long_pw"
after=$(dex_requests)
# Dex's http_requests_total counts requests that reach its instrumented handlers; /dex/static, /dex/theme and paths without a
# Dex handler are proved by their status alone.
[[ "$before" == "$after" ]] || fail "9b a refused request reached Dex: http_requests_total was $before, then $after"
# A callback address of about 4,000 bytes (an identity provider's authorization code and a short state) is passed to Dex.
# Dex looks up the short state, not the code; the unknown state is not found and Dex answers 400.
cbcode=$(python3 -c 'print("s" * 4000)')
c=$(curl -s -o /dev/null -w '%{http_code}' "$BASE/dex/callback?state=no-such-state&code=$cbcode")
after_cb=$(dex_requests)
if (( after_cb > after )); then cb_rose=yes; else cb_rose=no; fi
[[ "$c" == 400 ]] || fail "9b a callback address of about 4,000 bytes with a short unknown state: HTTP $c, Dex's request counter rose: $cb_rose ($after -> $after_cb), want HTTP 400"
[[ "$cb_rose" == yes ]] || fail "9b a callback address of about 4,000 bytes with a short unknown state: HTTP $c, Dex's request counter rose: $cb_rose ($after -> $after_cb), want counter rose: yes"
pass "9b the Gateway passes to Dex only the methods and parameters that the sign-in uses: allowed names percent-encoded and twice pass, a 4,000-byte callback address with a short unknown state reaches Dex (400, counter rises); another method (403 or 404), a POST under /dex/auth that is not the password form path (403), an unknown, percent-encoded, repeated or undecodable name, an unknown form field, an over-length address or password form body (403) are refused and Dex's request counter stays at $before before the callback"

# 10 · who may reach Dex's web port (NetworkPolicy ambit-dex): the private Gateway, the agentgateway controller, the console and Dex itself.
# The control is a pod with the Gateway's label: it must get an answer, so the blocked case is the policy and not DNS or the image.
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
dexprobe() { # dexprobe NAME [LABELS]: the HTTP status of Dex's discovery document, from a pod with these labels ("000": no answer in 5 seconds)
  kubectl -n "$NS" delete pod "$1" --ignore-not-found >/dev/null
  kubectl -n "$NS" run "$1" --restart=Never --image="$CURL_IMAGE" ${2:+--labels="$2"} --command -- \
    curl -s -o /dev/null -w '%{http_code}' --max-time 5 "http://ambit-dex.$NS.svc:5556/dex/.well-known/openid-configuration" >/dev/null
  # a blocked request times out, curl exits non-zero and the pod ends Failed: wait for either phase
  for _ in $(seq 1 120); do
    [[ $(kubectl -n "$NS" get pod "$1" -o jsonpath='{.status.phase}' 2>/dev/null) =~ ^(Succeeded|Failed)$ ]] && break; sleep 1
  done
  kubectl -n "$NS" logs "$1" 2>/dev/null | head -c 3
  kubectl -n "$NS" delete pod "$1" --wait=false >/dev/null
}
for l in gateway.networking.k8s.io/gateway-name=ambit app.kubernetes.io/name=agentgateway app.kubernetes.io/name=ambit-console; do
  c=$(dexprobe "dex-probe-ok" "$l"); [[ "$c" == 200 ]] || fail "10 a pod with the label $l got no answer from Dex's web port (HTTP $c)"
done
for l in "" app.kubernetes.io/name=ambit-router gateway.networking.k8s.io/gateway-name=ambit-public app.kubernetes.io/name=ambit-auth; do
  c=$(dexprobe "dex-probe-no" "$l"); [[ "$c" == 000 ]] || fail "10 a pod with the label '${l:-none}' reached Dex's web port (HTTP $c)"
done
pass "10 Dex's web port answers pods of the private Gateway, the agentgateway controller and the console; a pod without those labels, the public Gateway's label, ambit-router's and ambit-auth's get no answer"

# 11 · Dex's management API (port 5557): the proxy in Dex's pod passes a call only with the console's service account token (audience
# ambit-dex-api, pod-bound). The probe pod has the console's labels, so the network policy admits it: the refusals come from the proxy.
# The gRPC status is in the response headers (a refused call) or the trailers (a call that passed); an empty request message is 5 zero bytes.
kubectl -n "$NS" get passwords.dex.coreos.com -o name | grep -q . || fail "11 the bootstrap password is not stored in Dex (the console's CreatePassword through the proxy did not work)"
kubectl -n "$NS" delete pod dex-api-probe --ignore-not-found --now >/dev/null
kubectl -n "$NS" run dex-api-probe --restart=Never --image="$CURL_IMAGE" --labels=app.kubernetes.io/name=ambit-console --command -- sleep 600 >/dev/null
kubectl -n "$NS" wait pod/dex-api-probe --for=condition=Ready --timeout=120s >/dev/null
probe_uid=$(kubectl -n "$NS" get pod dex-api-probe -o jsonpath='{.metadata.uid}')
console_pod=$(kubectl -n "$NS" get pod -l app.kubernetes.io/name=ambit-console -o jsonpath='{.items[0].metadata.name}')
console_uid=$(kubectl -n "$NS" get pod "$console_pod" -o jsonpath='{.metadata.uid}')
dexapi() { # dexapi ADDRESS [TOKEN]: the gRPC status of ListPasswords from the probe pod ("none": no answer). The token goes in through
  # the standard input, not the command line, which the API server may record.
  local o
  o=$(printf '%s\n' "${2:-}" | kubectl -n "$NS" exec -i dex-api-probe -- sh -c 'IFS= read -r T; printf "\0\0\0\0\0" | curl -s --max-time 10 --http2-prior-knowledge -o /dev/null -D - -X POST --data-binary @- -H "content-type: application/grpc" -H "te: trailers" ${T:+-H "authorization: Bearer $T"} "http://$1/api.Dex/ListPasswords"' sh "$1" 2>/dev/null | tr -d '\r' | awk -F': ' 'tolower($1)=="grpc-status"{print $2}' | tail -1) || true
  echo "${o:-none}"
}
tok() { kubectl -n "$NS" create token "$@"; }
dex_svc=ambit-dex.$NS.svc:5557
[[ $(dexapi "$dex_svc") == 16 ]] || fail "11 a call without a token was not refused with Unauthenticated (16): $(dexapi "$dex_svc")"
[[ $(dexapi "$dex_svc" garbage) == 16 ]] || fail "11 a call with a token that is not one was not refused with Unauthenticated (16)"
[[ $(dexapi "$dex_svc" "$(tok default --bound-object-kind Pod --bound-object-name dex-api-probe --bound-object-uid "$probe_uid")") == 16 ]] \
  || fail "11 a token for the API server's own audience was not refused with Unauthenticated (16)"
[[ $(dexapi "$dex_svc" "$(tok default --audience ambit-dex-api --bound-object-kind Pod --bound-object-name dex-api-probe --bound-object-uid "$probe_uid")") == 7 ]] \
  || fail "11 another service account's token for ambit-dex-api was not refused with PermissionDenied (7)"
[[ $(dexapi "$dex_svc" "$(tok ambit-console --audience ambit-dex-api)") == 7 ]] \
  || fail "11 the console's token that is bound to no pod was not refused with PermissionDenied (7)"
[[ $(dexapi "$dex_svc" "$(tok ambit-console --audience ambit-hydra-admin --bound-object-kind Pod --bound-object-name "$console_pod" --bound-object-uid "$console_uid")") == 16 ]] \
  || fail "11 the console's token for the audience of Hydra's admin API was not refused with Unauthenticated (16)"
[[ $(dexapi "$dex_svc" "$(tok ambit-console --audience ambit-dex-api --bound-object-kind Pod --bound-object-name "$console_pod" --bound-object-uid "$console_uid")") == 0 ]] \
  || fail "11 the console's token for ambit-dex-api was refused (the control: the same call must pass)"
# Dex's own gRPC port is on the pod's loopback address: Dex says so, and it does not answer on the pod address (the network policy
# blocks that port as well, so the log is the proof of the address)
kubectl -n "$NS" logs deploy/ambit-dex -c dex | grep 'msg="listening on" server=grpc' | grep -q 'address=127.0.0.1:5559$' \
  || fail "11 Dex does not listen for gRPC on 127.0.0.1:5559 only: $(kubectl -n "$NS" logs deploy/ambit-dex -c dex | grep 'server=grpc')"
dex_ip=$(kubectl -n "$NS" get pod -l app.kubernetes.io/name=dex -o jsonpath='{.items[0].status.podIP}')
[[ $(dexapi "$dex_ip:5559") == none ]] || fail "11 Dex's gRPC port answers on the pod address"
kubectl -n "$NS" delete pod dex-api-probe --wait=false >/dev/null
pass "11 Dex's gRPC API: no token, another audience, another service account and an unbound token are refused (Unauthenticated, PermissionDenied) by a pod with the console's labels; the console's token passes; Dex does not answer on the pod address"

# 8 · the chart renders identically (GitOps rule 6)
helm template ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml > "$W/r1"
helm template ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml > "$W/r2"
cmp -s "$W/r1" "$W/r2" || fail "8 two renders differ"
pass "8 chart renders identically"
done_step 1
