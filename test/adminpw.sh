#!/usr/bin/env bash
# Prints the bootstrap admin's password of a TEST cluster: test/adminpw.sh [namespace] [kubectl context].
# The cluster keeps only a bcrypt hash of that password, so a test cannot read it from the Secret. The first call sets a
# new password with `ambit admin reset-password` and keeps it in a file (mode 600, in $TMPDIR) named after the cluster and
# the hash in the Secret; later calls print it again. A new install has another hash, so it gets a new password.
# AMBIT: path of an ambit binary (default: built from this checkout into the password folder). Never run this against a cluster that is not a test cluster:
# it replaces the admin's password.
set -euo pipefail
NS=${1:-${NS:-ambit-system}}
CTX=${2:-$(kubectl config current-context)}
[[ "$CTX" == kind-* || "${CI:-}" == true || "${AMBIT_TEST_CLUSTER:-}" == "$CTX" ]] || { echo "adminpw.sh: $CTX is not a kind test cluster (kind-*); it replaces the admin's password. To use it anyway: AMBIT_TEST_CLUSTER=$CTX" >&2; exit 1; }
[[ "$CTX" != kind-ambit || "${CI:-}" == true ]] || { echo "adminpw.sh: refusing to change the password of the shared cluster kind-ambit; use a cluster of your own (KIND_CLUSTER)" >&2; exit 1; }
cd "$(dirname "$0")/.."
DIR=${AMBIT_TEST_PW_DIR:-${TMPDIR:-/tmp}/ambit-test-admin-pw}
mkdir -p "$DIR"; chmod 700 "$DIR"
# One caller at a time per cluster: two resets at once would store a password under another caller's hash.
LOCK="$DIR/lock.$(printf '%s' "$CTX $NS" | shasum -a 256 | cut -c1-16)"
for _ in $(seq 1 120); do mkdir "$LOCK" 2>/dev/null && break; sleep 1; done
[[ -d "$LOCK" ]] || { echo "adminpw.sh: could not take the lock $LOCK (remove it if no other adminpw.sh runs)" >&2; exit 1; }
trap 'rmdir "$LOCK" 2>/dev/null || true' EXIT
hash_of() { kubectl --context "$CTX" -n "$NS" get secret ambit-initial-admin -o jsonpath='{.data.hash}' 2>/dev/null || true; }
file_for() { printf '%s' "$CTX $NS $1" | shasum -a 256 | cut -c1-40; }
h=$(hash_of)
if [[ -n "$h" && -s "$DIR/$(file_for "$h")" ]]; then cat "$DIR/$(file_for "$h")"; exit 0; fi
if [[ -z "${AMBIT:-}" ]]; then go build -o "$DIR/ambit" ./cmd/ambit; AMBIT=$DIR/ambit; fi   # always this checkout's CLI (the Go build cache makes it quick)
ambit=("$AMBIT")
out=$("${ambit[@]}" admin reset-password --context "$CTX" -n "$NS" --yes) || { echo "adminpw.sh: ambit admin reset-password failed" >&2; exit 1; }
pw=$(tail -n 1 <<<"$out")
[[ ${#pw} -eq 24 ]] || { echo "adminpw.sh: ambit admin reset-password did not print a password" >&2; exit 1; }
h=$(hash_of)
[[ -n "$h" ]] || { echo "adminpw.sh: the Secret ambit-initial-admin has no hash after the reset" >&2; exit 1; }
# Another reset between the command and this read would put this password under a newer hash: check the pair first.
if command -v htpasswd >/dev/null 2>&1; then
  t=$(mktemp); trap 'rm -f "$t"; rmdir "$LOCK" 2>/dev/null || true' EXIT
  printf 'admin:%s\n' "$(printf '%s' "$h" | base64 -d 2>/dev/null || printf '%s' "$h" | base64 -D)" > "$t"
  printf '%s\n' "$pw" | htpasswd -vi "$t" admin >/dev/null 2>&1 || { echo "adminpw.sh: the Secret was changed by another reset while this one ran; run it again" >&2; exit 1; }
fi
f="$DIR/$(file_for "$h")"
( umask 077; printf '%s\n' "$pw" > "$f" )
printf '%s\n' "$pw"
