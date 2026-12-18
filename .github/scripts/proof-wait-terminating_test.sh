#!/usr/bin/env bash
# Tests for proof-wait-terminating.sh with a fake kubectl: it waits until no pod in the namespace has a deletionTimestamp
# (a terminating pod is found, then only an active pod is left); it fails at the timeout with the names of the pods
# still terminating (not the active pod); a kubectl response slower than the time left is cut off at the timeout; and a
# kubectl failure fails the wait. No cluster or network.
set -euo pipefail
cd "$(dirname "$0")/../.." || exit 1
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin"
cat > "$work/bin/kubectl" <<'SH'
#!/usr/bin/env bash
echo "$*" >> "$FAKE_KUBECTL_CALLS"
[[ -n "${FAKE_KUBECTL_FAIL:-}" ]] && { echo "the server is not reachable" >&2; exit 1; }
if [ -n "${FAKE_KUBECTL_DELAY:-}" ]; then
  exec python3 -c 'import sys, time; time.sleep(float(sys.argv[1])); print(sys.argv[2], end="")' "$FAKE_KUBECTL_DELAY" "${FAKE_KUBECTL_ALWAYS:-}"
fi
if [ -n "${FAKE_KUBECTL_ALWAYS:-}" ]; then printf '%s' "$FAKE_KUBECTL_ALWAYS"; exit 0; fi
n=$(wc -l < "$FAKE_KUBECTL_REPLIES" | tr -d ' ')
if [ "$n" -gt 0 ]; then
  reply=$(sed -n '1p' "$FAKE_KUBECTL_REPLIES")
  sed -i.bak '1d' "$FAKE_KUBECTL_REPLIES"
  printf '%s' "$reply"
fi
SH
chmod +x "$work/bin/kubectl"
script=.github/scripts/proof-wait-terminating.sh
fails=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fails=$((fails + 1)); }

# One terminating pod, then only an active pod: succeeds after two checks (the active pod does not count).
active='{"metadata":{"name":"ambit-active"}}'
terminating='{"metadata":{"name":"ambit-555c447898-2t2l2","deletionTimestamp":"2026-12-18T10:23:20Z"}}'
printf '%s\n' "{\"items\":[$active,$terminating]}" "{\"items\":[$active]}" > "$work/replies"
: > "$work/calls"
rc=0
PATH="$work/bin:$PATH" FAKE_KUBECTL_REPLIES="$work/replies" FAKE_KUBECTL_CALLS="$work/calls" POLL_SECONDS=0 \
  "$script" ambit-system 5 > "$work/out" 2>&1 || rc=$?
[[ "$rc" = 0 ]] && ok "one terminating pod then none passes" || bad "one terminating pod then none: exit $rc $(cat "$work/out")"
calls=$(wc -l < "$work/calls" | tr -d ' ')
[[ "$calls" = 2 ]] && ok "it polled twice" || bad "it polled $calls times, want 2"
grep -qxF -- "-n ambit-system get pods -o json" "$work/calls" || bad "it does not list the pods of the namespace: $(cat "$work/calls")"
grep -qF "no terminating pods in ambit-system" "$work/out" || bad "the success message: $(cat "$work/out")"

# Pods that never go away: fails at the timeout and names them, not an active pod.
: > "$work/replies"
: > "$work/calls"
always="{\"items\":[{\"metadata\":{\"name\":\"ambit-aaa\",\"deletionTimestamp\":\"2026-12-18T10:23:20Z\"}},{\"metadata\":{\"name\":\"ambit-bbb\",\"deletionTimestamp\":\"2026-12-18T10:23:20Z\"}},$active]}"
rc=0
PATH="$work/bin:$PATH" FAKE_KUBECTL_ALWAYS="$always" FAKE_KUBECTL_REPLIES="$work/replies" FAKE_KUBECTL_CALLS="$work/calls" \
  POLL_SECONDS=1 "$script" ambit-system 1 > "$work/out" 2>&1 || rc=$?
[[ "$rc" != 0 ]] && ok "a pod still terminating fails the wait" || bad "a pod still terminating returned 0"
grep -qF "still terminating after 1s" "$work/out" || bad "the timeout message: $(cat "$work/out")"
grep -qF "ambit-aaa" "$work/out" || bad "the timeout message must name ambit-aaa: $(cat "$work/out")"
grep -qF "ambit-bbb" "$work/out" || bad "the timeout message must name ambit-bbb: $(cat "$work/out")"
if grep -qF "ambit-active" "$work/out"; then bad "the timeout message must not name the active pod"; fi

# kubectl answers slower than the time left: cut off at the timeout, not accepted later.
: > "$work/calls"
start=$(date +%s)
rc=0
PATH="$work/bin:$PATH" FAKE_KUBECTL_ALWAYS="$always" FAKE_KUBECTL_DELAY=3 FAKE_KUBECTL_REPLIES="$work/replies" \
  FAKE_KUBECTL_CALLS="$work/calls" "$script" ambit-system 1 > "$work/out" 2>&1 || rc=$?
elapsed=$(( $(date +%s) - start ))
[[ "$rc" != 0 ]] && ok "a kubectl answer after the deadline fails the wait" || bad "a kubectl answer after the deadline returned 0"
grep -qF "timed out" "$work/out" || bad "the kubectl timeout message: $(cat "$work/out")"
[[ "$elapsed" -le 2 ]] && ok "the wait is bounded by the timeout (${elapsed}s)" || bad "the wait took ${elapsed}s for a 1s timeout"

# A pod list without an items list is not an empty list.
: > "$work/calls"
rc=0
PATH="$work/bin:$PATH" FAKE_KUBECTL_ALWAYS='{"kind":"PodList"}' FAKE_KUBECTL_REPLIES="$work/replies" FAKE_KUBECTL_CALLS="$work/calls" \
  "$script" ambit-system 5 > "$work/out" 2>&1 || rc=$?
[[ "$rc" != 0 ]] && ok "a pod list without items fails the wait" || bad "a pod list without items returned 0"
grep -qF "no pod list" "$work/out" || bad "the no pod list message: $(cat "$work/out")"

# kubectl fails: the wait fails with its error, not as a timeout.
printf '%s\n' "{\"items\":[$active]}" > "$work/replies"
: > "$work/calls"
rc=0
PATH="$work/bin:$PATH" FAKE_KUBECTL_REPLIES="$work/replies" FAKE_KUBECTL_CALLS="$work/calls" FAKE_KUBECTL_FAIL=1 \
  "$script" ambit-system 5 > "$work/out" 2>&1 || rc=$?
[[ "$rc" != 0 ]] && ok "a kubectl failure fails the wait" || bad "a kubectl failure returned 0"
grep -qF "cannot list pods" "$work/out" || bad "the kubectl error message: $(cat "$work/out")"

[[ "$fails" = 0 ]] || exit 1
echo "PASS proof-wait-terminating_test"
