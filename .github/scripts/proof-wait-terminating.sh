#!/usr/bin/env bash
# Wait until no pod in a namespace has a deletionTimestamp (for example, a pod of the previous release still
# terminating after an upgrade). The release run calls it before the Pod Security check, which evaluates every pod
# the API server lists, including pods that are still terminating.
#   .github/scripts/proof-wait-terminating.sh [namespace] [timeout seconds]
# Defaults: namespace ambit-system, timeout 120. Polls every POLL_SECONDS (default 2). Exits 0 when no pod is
# terminating; exits 1 with the names of the pods still terminating when the timeout passes, or when kubectl fails.
set -euo pipefail
ns=${1:-ambit-system}
timeout=${2:-120}
poll=${POLL_SECONDS:-2}
[[ $timeout =~ ^[0-9]+$ ]] || { echo "usage: $0 [namespace] [timeout seconds]" >&2; exit 2; }
[[ $poll =~ ^[0-9]+$ ]] || { echo "proof-wait-terminating: POLL_SECONDS must be a whole number" >&2; exit 2; }
deadline=$((SECONDS + timeout))
while :; do
  out=$(kubectl -n "$ns" get pods -o jsonpath='{range .items[?(@.metadata.deletionTimestamp)]}{.metadata.name}{"\n"}{end}') || {
    echo "::error::proof-wait-terminating: cannot list pods in $ns" >&2
    exit 1
  }
  still=$(printf '%s\n' "$out" | awk 'NF' | sort | tr '\n' ' ')
  still=${still% }
  if [ -z "$still" ]; then
    echo "proof-wait-terminating: no terminating pods in $ns"
    exit 0
  fi
  if [ "$SECONDS" -ge "$deadline" ]; then
    echo "::error::pods in $ns are still terminating after ${timeout}s: $still" >&2
    exit 1
  fi
  sleep "$poll"
done
