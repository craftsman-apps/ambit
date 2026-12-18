#!/usr/bin/env bash
# Tests for proof-wait-terminating.sh with a fake kubectl: it waits until no pod in the namespace has a deletionTimestamp
# (one terminating pod, then none); it fails at the timeout with the names of the pods still terminating, and fails when
# kubectl cannot list the pods. No cluster or network.
set -euo pipefail
cd "$(dirname "$0")/../.." || exit 1
root=$PWD
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
mkdir -p "$work/bin"
cat > "$work/bin/kubectl" <<'SH'
#!/usr/bin/env bash
echo "$*" >> "$FAKE_KUBECTL_CALLS"
[[ -n "${FAKE_KUBECTL_FAIL:-}" ]] && { echo "the server is not reachable" >&2; exit 1; }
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

# One terminating pod, then none: succeeds after two checks.
printf 'ambit-555c447898-2t2l2\n' > "$work/replies"
: > "$work/calls"
rc=0
PATH="$work/bin:$PATH" FAKE_KUBECTL_REPLIES="$work/replies" FAKE_KUBECTL_CALLS="$work/calls" POLL_SECONDS=0 \
  "$script" ambit-system 5 > "$work/out" 2>&1 || rc=$?
[[ "$rc" = 0 ]] && ok "one terminating pod then none passes" || bad "one terminating pod then none: exit $rc $(cat "$work/out")"
calls=$(wc -l < "$work/calls" | tr -d ' ')
[[ "$calls" = 2 ]] && ok "it polled twice" || bad "it polled $calls times, want 2"
grep -qF -- "-n ambit-system get pods -o jsonpath=" "$work/calls" || bad "it does not list the pods of the namespace with the jsonpath"
grep -qF "no terminating pods in ambit-system" "$work/out" || bad "the success message: $(cat "$work/out")"

# Pods that never go away: fails at the timeout and names them.
: > "$work/replies"
: > "$work/calls"
rc=0
PATH="$work/bin:$PATH" FAKE_KUBECTL_ALWAYS=$'ambit-aaa\nambit-bbb' FAKE_KUBECTL_REPLIES="$work/replies" FAKE_KUBECTL_CALLS="$work/calls" \
  POLL_SECONDS=0 "$script" ambit-system 0 > "$work/out" 2>&1 || rc=$?
[[ "$rc" != 0 ]] && ok "a pod still terminating fails the wait" || bad "a pod still terminating returned 0"
grep -qF "still terminating after 0s" "$work/out" || bad "the timeout message: $(cat "$work/out")"
grep -qF "ambit-aaa" "$work/out" || bad "the timeout message must name ambit-aaa: $(cat "$work/out")"
grep -qF "ambit-bbb" "$work/out" || bad "the timeout message must name ambit-bbb: $(cat "$work/out")"

# kubectl fails: the wait fails with its error, not as a timeout.
printf 'ambit-aaa\n' > "$work/replies"
: > "$work/calls"
rc=0
PATH="$work/bin:$PATH" FAKE_KUBECTL_REPLIES="$work/replies" FAKE_KUBECTL_CALLS="$work/calls" FAKE_KUBECTL_FAIL=1 \
  "$script" ambit-system 5 > "$work/out" 2>&1 || rc=$?
[[ "$rc" != 0 ]] && ok "a kubectl failure fails the wait" || bad "a kubectl failure returned 0"
grep -qF "cannot list pods" "$work/out" || bad "the kubectl error message: $(cat "$work/out")"

[[ "$fails" = 0 ]] || exit 1
echo "PASS proof-wait-terminating_test"
