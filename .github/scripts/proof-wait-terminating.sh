#!/usr/bin/env bash
# Wait until no pod in a namespace has a deletionTimestamp (for example, a pod of the previous release still
# terminating after an upgrade). The release run calls it before the Pod Security check, which evaluates every pod
# the API server lists, including pods that are still terminating.
#   .github/scripts/proof-wait-terminating.sh [namespace] [timeout seconds]
# Defaults: namespace ambit-system, timeout 120. Polls every POLL_SECONDS (default 2). Every kubectl call is bounded by
# the time left, and the wait never sleeps past the deadline. Exits 0 when no pod is terminating; exits 1 with the
# names of the pods still terminating when the timeout passes, or when kubectl fails or times out.
set -euo pipefail
ns=${1:-ambit-system}
timeout=${2:-120}
poll=${POLL_SECONDS:-2}
[[ $timeout =~ ^[0-9]+$ ]] || { echo "usage: $0 [namespace] [timeout seconds]" >&2; exit 2; }
timeout=$((10#$timeout))
[ "$timeout" -ge 1 ] || { echo "proof-wait-terminating: timeout must be at least 1 second" >&2; exit 2; }
[[ $poll =~ ^[0-9]+$ ]] || { echo "proof-wait-terminating: POLL_SECONDS must be a whole number" >&2; exit 2; }
poll=$((10#$poll))

read_terminating() { # read_terminating SECONDS: prints the names of the pods with a deletionTimestamp
  python3 -I - "$ns" "$1" <<'PY'
import json, subprocess, sys
ns, remaining = sys.argv[1], float(sys.argv[2])
try:
    done = subprocess.run(["kubectl", "-n", ns, "get", "pods", "-o", "json"], capture_output=True, text=True, timeout=remaining)
except subprocess.TimeoutExpired:
    sys.stderr.write("proof-wait-terminating: kubectl timed out\n")
    sys.exit(124)
sys.stderr.write(done.stderr)
if done.returncode != 0:
    sys.exit(done.returncode)
try:
    doc = json.loads(done.stdout)
except ValueError as err:
    sys.stderr.write(f"proof-wait-terminating: kubectl returned invalid JSON: {err}\n")
    sys.exit(1)
if not isinstance(doc, dict) or not isinstance(doc.get("items"), list):
    sys.stderr.write("proof-wait-terminating: kubectl returned no pod list\n")
    sys.exit(1)
names = []
for pod in doc["items"]:
    metadata = (pod or {}).get("metadata") or {}
    if metadata.get("deletionTimestamp") and metadata.get("name"):
        names.append(str(metadata["name"]))
print("\n".join(sorted(names)))
PY
}

deadline=$((SECONDS + timeout))
still=
while :; do
  remaining=$((deadline - SECONDS))
  if [ "$remaining" -le 0 ]; then
    echo "::error::pods in $ns are still terminating after ${timeout}s: ${still:-unknown}" >&2
    exit 1
  fi
  rc=0
  out=$(read_terminating "$remaining") || rc=$?
  if [ "$rc" = 124 ]; then
    echo "::error::proof-wait-terminating: kubectl timed out after ${timeout}s listing pods in $ns${still:+; still terminating: $still}" >&2
    exit 1
  fi
  if [ "$rc" != 0 ]; then
    echo "::error::proof-wait-terminating: cannot list pods in $ns" >&2
    exit 1
  fi
  still=$(printf '%s\n' "$out" | awk 'NF' | sort | tr '\n' ' ')
  still=${still% }
  if [ -z "$still" ]; then
    if [ "$SECONDS" -ge "$deadline" ]; then
      echo "::error::proof-wait-terminating: no terminating pods confirmed in $ns within ${timeout}s" >&2
      exit 1
    fi
    echo "proof-wait-terminating: no terminating pods in $ns"
    exit 0
  fi
  left=$((deadline - SECONDS))
  if [ "$left" -le 0 ]; then
    echo "::error::pods in $ns are still terminating after ${timeout}s: $still" >&2
    exit 1
  fi
  sleep_for=$poll
  [ "$sleep_for" -gt "$left" ] && sleep_for=$left
  [ "$sleep_for" -gt 0 ] && sleep "$sleep_for"
done
