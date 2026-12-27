#!/usr/bin/env bash
# Test of sign_in and sso_settled in test/lib.sh. sign_in names the request that failed (method and address without the query)
# and returns 1; a script that stops there fails the pending attack check. sso_settled waits until the live console pod holds
# the key Lease: before that, the first sign-in of an address is refused with 503 (docs/oauth.md, "One address, one account").
# curl, kubectl and sleep are stubs: nothing touches a cluster.
set -uo pipefail
cd "$(dirname "$0")/.."
fails=0
dir=$(mktemp -d) || exit 1; trap 'rm -rf "$dir"' EXIT
export NS=ambit-system KUBECONFIG=$dir/none BASE=http://console.localtest.me:38080 AMBIT_ALLOW_DEFAULT_PORT=1 D=$dir
unset AMBIT_ATTACK_DIR AMBIT_ATTACK_JOB

# The stubs. curl answers from $D/answers, one line per request: STATUS [LOCATION]; 000 is no answer (curl's exit 7). The page of
# a 200 is a login form unless $D/noform exists. kubectl prints the Lease holder from $D/holders (one line per read, the last one
# stays) and the live console pod's name.
cat > "$dir/stubs.sh" <<'STUBS'
curl() {
  local out= hdr= a prev= status loc
  for a in "$@"; do
    case "$prev" in -o) out=$a ;; -D) hdr=$a ;; esac
    prev=$a
  done
  read -r status loc < "$D/answers"; sed -i.bak 1d "$D/answers"
  [[ "$status" == 000 ]] && return 7
  { echo "HTTP/1.1 $status X"; [[ -n "$loc" ]] && echo "location: $loc"; } > "$hdr"
  if [[ -e "$D/noform" ]]; then echo '<p>nothing</p>' > "$out"
  else echo '<form action="http://keycloak.localtest.me:38080/login?session_code=SECRET-CODE">' > "$out"; fi
}
kubectl() {
  case " $* " in
    *" get lease "*) sed -n 1p "$D/holders"; [[ $(wc -l < "$D/holders") -gt 1 ]] && sed -i.bak 1d "$D/holders"; echo read >> "$D/reads" ;;
    *" get pods -l app.kubernetes.io/name in "*) printf 'pod/dex\npod/console\n' ;;
    *" get pods "*) echo console-new ;;
  esac
  return 0
}
sleep() { :; }
STUBS

run() { # run SHELL: source test/lib.sh and the stubs in a subshell under set -e; output in $D/out, exit code in $D/rc
  ( set -euo pipefail; source test/lib.sh; source "$D/stubs.sh"; eval "$1" ) > "$dir/out" 2>&1
  echo $? > "$dir/rc"
}
answers() { printf '%s\n' "$@" > "$dir/answers"; rm -f "$dir/noform"; }
want() { grep -qF -- "$2" "$dir/out" || { echo "FAIL $1: output lacks '$2': $(tr '\n' '|' < "$dir/out")"; fails=$((fails + 1)); }; }
lacks() { ! grep -qF -- "$2" "$dir/out" || { echo "FAIL $1: output has '$2': $(tr '\n' '|' < "$dir/out")"; fails=$((fails + 1)); }; }
want_rc() { [[ $(cat "$dir/rc") == "$2" ]] || { echo "FAIL $1: exit $(cat "$dir/rc"), want $2"; fails=$((fails + 1)); }; }

GOOD=('302 http://console.localtest.me:38080/dex/auth?state=SECRET-STATE' '200' '302 http://console.localtest.me:38080/auth/callback?code=SECRET-CODE')
CALLBACK='GET http://console.localtest.me:38080/auth/callback'

# 1 · every request answers: the sign-in returns 0 and says nothing
answers "${GOOD[@]}" '302 /' '200'
run 'sign_in keycloak user09 pw-SECRET; echo "after $CODE"; FINISHED=1'
want_rc "success" 0
want "success: goes on" 'after 200'
lacks "success: no failure line" 'sign-in of'

# 2 · the callback answers 503: the request is named without its query, the script ends there, no secret is printed
answers "${GOOD[@]}" '503'
run 'sign_in keycloak user09 pw-SECRET; echo "went on"; FINISHED=1'
want_rc "503: the script stops" 1
want "503: names the request" "sign-in of user09 through keycloak failed: $CALLBACK -> 503"
lacks "503: nothing after it" 'went on'
lacks "503: no code, state or password" 'SECRET'

# 3 · no answer at all, at the form's POST
answers "${GOOD[@]:0:2}" '000'
run 'sign_in keycloak user09 pw; FINISHED=1'
want_rc "no answer: the script stops" 1
want "no answer: names the request" 'POST http://keycloak.localtest.me:38080/login -> 000'

# 4 · a page without a login form, and a redirect that never ends
answers "${GOOD[@]:0:2}"; : > "$dir/noform"
run 'sign_in keycloak user09 pw; FINISHED=1'
want_rc "no form: the script stops" 1
want "no form: says so" 'no sign-in form'
answers "$(for _ in $(seq 1 20); do echo '302 /again'; done)"
run 'sign_in keycloak user09 pw; FINISHED=1'
want_rc "redirect loop: the script stops" 1
want "redirect loop: the status" '/again -> 302'

# 5 · a test that expects the refusal goes on, and reads the status of the refusal
answers "${GOOD[@]}" '403'
run 'sign_in keycloak svc pw || true; echo "after $CODE"; FINISHED=1'
want_rc "expected refusal: exit 0" 0
want "expected refusal: CODE is the refusal" 'after 403'

# 6 · the script stops in a pending attack check: the check fails, with its number, and the record says fail
answers "${GOOD[@]}" '503'
run 'AMBIT_ATTACK_DIR=$D/records; trap "on_exit \$?" EXIT; at_case_where 1 AT-SIGNIN-06; sign_in keycloak user09 pw; pass "1 never"'
want_rc "pending case: exit 1" 1
want "pending case: FAIL line names the check and the request" "FAIL 1 the script stopped: sign-in of user09 through keycloak failed: $CALLBACK -> 503 [AT-SIGNIN-06]"
want "pending case: E2E-FAIL with the check" 'E2E-FAIL step=lib-signin_test check=1'
lacks "pending case: not also check=stopped" 'check=stopped'
got=$(cat "$dir"/records/*.jsonl 2>/dev/null)
[[ "$got" == *'"id":"AT-SIGNIN-06"'*'#1"'*'"result":"fail"'* ]] || { echo "FAIL pending case: record is '$got'"; fails=$((fails + 1)); }

# 7 · without a pending attack check a stop is reported as before
answers "${GOOD[@]}" '503'
run 'trap "on_exit \$?" EXIT; sign_in keycloak user09 pw; FINISHED=1'
want "no pending case: check=stopped" 'E2E-FAIL step=lib-signin_test check=stopped'

# 8 · sso_settled waits until the live console pod holds the key Lease
printf 'console-old\nconsole-old\nconsole-new\n' > "$dir/holders"; : > "$dir/reads"
run 'sso_settled "$NS"; echo settled; FINISHED=1'
want_rc "lease: exit 0" 0
want "lease: returns once the new pod holds it" 'settled'
[[ $(wc -l < "$dir/reads") -ge 3 ]] || { echo "FAIL lease: returned after $(wc -l < "$dir/reads") reads of the Lease, before the new pod held it"; fails=$((fails + 1)); }

# 9 · it never holds it: sso_settled fails and names both pods
printf 'console-old\n' > "$dir/holders"
run 'wait_for() { eval "$2" >/dev/null 2>&1; }; sso_settled "$NS"; echo settled; FINISHED=1'
want_rc "lease never held: exit 1" 1
want "lease never held: says why" "does not hold the key Lease (holder: console-old, pod: console-new)"

[[ $fails == 0 ]] && echo "PASS lib-signin_test" || exit 1
