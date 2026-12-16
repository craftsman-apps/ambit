# shellcheck shell=bash
# Shared helpers of the AP9 load and reliability suites (test/stress.sh, test/restarts.sh, test/rollback.sh).
# Source after test/lib.sh (NS, fail, kind_node and on_exit come from there).

# Output directory and raw directory of a suite. OUT defaults to $PWD/results and is created when missing.
ap9_out_init() { # suite
  OUT=${OUT:-$PWD/results}
  mkdir -p "$OUT"
  OUT=$(cd "$OUT" && pwd)
  RAW=$OUT/raw/$1
  rm -rf "$RAW"
  mkdir -p "$RAW"
}

# A values file that makes the chart use the candidate image, built and loaded in the kind node (never pulled).
ap9_image_values() { # file image
  local f=$1 img=$2
  [[ "$img" == *:* ]] || fail "CANDIDATE_IMAGE must be repository:tag, got '$img'"
  local repo=${img%:*} tag=${img##*:}
  cat > "$f" <<YAML
console:
  image:
    repository: $repo
    tag: $tag
    pullPolicy: Never
YAML
}

ap9_check_chart_deps() {
  if ! ls charts/ambit/charts/*.tgz >/dev/null 2>&1; then
    fail "charts/ambit/charts has no packaged dependencies; run make deps (or helm dependency build charts/ambit) first"
  fi
}

ap9_candidate_commit() { git rev-parse --short HEAD 2>/dev/null || echo unknown; }

ap9_chart_version() {
  sed -n 's/^version:[[:space:]]*//p' charts/ambit/Chart.yaml | head -1
}

# Candidate object for the common JSON fields: chart version, commit, image.
ap9_candidate_json() { # version image
  AP9_CV=$1 AP9_CI=$2 AP9_CC=$(ap9_candidate_commit) python3 -c '
import json, os
print(json.dumps({"chart_version": os.environ["AP9_CV"], "commit": os.environ["AP9_CC"], "image": os.environ["AP9_CI"]}))'
}

ap9_now() { date -u +%Y-%m-%dT%H:%M:%SZ; }
ap9_epoch() { python3 -c 'import time; print(time.time())'; }

# kind_node from test/kindnode.sh works from the kubectl context of the kubeconfig the script runs with.

# ClickHouse query inside the ClickHouse pod; the password stays in the pod's environment.
ap9_ch() {
  # shellcheck disable=SC2016
  kubectl -n "$NS" exec statefulset/ambit-clickhouse -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1" 2>/dev/null | tr -d '\r'
}

ap9_sha16() { printf %s "$1" | shasum -a 256 | cut -c1-16; }

# ap9_pod_for COMPONENT: the name of the newest Running pod of a watched component.
ap9_pod_for() {
  local comp=$1 sel
  case "$comp" in
    clickhouse) echo ambit-clickhouse-0; return 0 ;;
    gateway) sel=gateway.networking.k8s.io/gateway-name=ambit ;;
    guard) sel=app.kubernetes.io/name=ambit-guard ;;
    collector) sel=app.kubernetes.io/name=ambit-otel-collector ;;
    console) sel=app.kubernetes.io/name=ambit-console ;;
    controller) sel=app.kubernetes.io/name=ambit-controller ;;
    *) return 1 ;;
  esac
  kubectl -n "$NS" get pods -l "$sel" -o json 2>/dev/null | python3 -c 'import json, sys
try:
    d = json.load(sys.stdin)
    items = [p for p in d.get("items", []) if (p.get("status") or {}).get("phase") == "Running"]
    items.sort(key=lambda p: (p.get("metadata") or {}).get("creationTimestamp", ""))
    print((items[-1]["metadata"]["name"] if items else ""))
except Exception:
    print("")'
}

ap9_pod_uid() { kubectl -n "$NS" get pod "$1" -o jsonpath='{.metadata.uid}' 2>/dev/null || true; }

ap9_pod_is_ready() {
  [[ "$(kubectl -n "$NS" get pod "$1" -o jsonpath='{range .status.conditions[?(@.type=="Ready")]}{.status}{end}' 2>/dev/null || true)" == True ]]
}

ap9_restarts() { # pod name -> sum of the restart counts of its containers
  kubectl -n "$NS" get pod "$1" -o jsonpath='{range .status.containerStatuses[*]}{.restartCount}{" "}{end}' 2>/dev/null |
    awk '{s = 0; for (i = 1; i <= NF; i++) s += $i; print s}'
}

# ap9_wait_new_pod COMPONENT OLD_NAME OLD_UID TIMEOUT_SECONDS: waits until a pod other than the old one is Ready
# (a new pod name or UID for a Deployment deleted pod; the same StatefulSet pod name with a new UID after deletion).
# Sets AP9_READY_POD to the pod name. Returns 1 on timeout.
ap9_wait_new_pod() {
  local comp=$1 old_name=$2 old_uid=$3 end=$((SECONDS + $4)) name uid
  AP9_READY_POD=""
  while (( SECONDS < end )); do
    name=$(ap9_pod_for "$comp" || true)
    if [[ -n "$name" ]]; then
      uid=$(ap9_pod_uid "$name")
      if [[ -n "$uid" && "$uid" != "$old_uid" ]] && { [[ "$name" != "$old_name" ]] || [[ "$comp" == clickhouse ]]; } && ap9_pod_is_ready "$name"; then
        # shellcheck disable=SC2034
        AP9_READY_POD=$name
        return 0
      fi
    fi
    sleep 1
  done
  return 1
}

# ap9_wait_restarted POD OLD_RESTARTS TIMEOUT_SECONDS: waits until a container of the pod has restarted (restart count
# above OLD_RESTARTS) and the pod is Ready again. Used after a container kill through crictl.
ap9_wait_restarted() {
  local pod=$1 old=$2 end=$((SECONDS + $3))
  while (( SECONDS < end )); do
    if (( $(ap9_restarts "$pod") > old )) && ap9_pod_is_ready "$pod"; then
      return 0
    fi
    sleep 1
  done
  return 1
}

# ap9_crictl_kill POD: SIGKILL the first container of the pod through crictl in the kind node, as test/step12.sh does.
ap9_crictl_kill() {
  local pod=$1 cid node
  cid=$(kubectl -n "$NS" get pod "$pod" -o jsonpath='{.status.containerStatuses[0].containerID}')
  cid=${cid#containerd://}
  node=$(kind_node) || return 1
  docker exec "$node" sh -c "kill -KILL \$(crictl inspect --output go-template --template '{{.info.pid}}' $cid)" >/dev/null
}

# ap9_wait_ready_all: waits for every Deployment and StatefulSet in NS to finish its rollout (up to TIMEOUT seconds).
ap9_wait_ready_all() { # timeout
  local end=$((SECONDS + $1)) kind name
  while (( SECONDS < end )); do
    local pending=""
    while read -r kind name; do
      [[ -n "$kind" ]] || continue
      kubectl -n "$NS" rollout status "$kind/$name" --timeout=5s >/dev/null 2>&1 || pending="$pending $kind/$name"
    done < <(kubectl -n "$NS" get deploy,statefulset -o name 2>/dev/null | sed 's|^deployment.apps/|deploy |; s|^statefulset.apps/|statefulset |')
    [[ -z "$pending" ]] && return 0
    sleep 3
  done
  return 1
}

# ap9_load_done OUT_FILE STATS_FILE: true when a load tool that was asked to stop wrote its result line and stats JSON.
ap9_load_done() {
  [[ -s "$1" ]] || return 1
  grep -q 'p50=.*offered=.*completed=.*errors=' "$1" || return 1
  [[ -s "$2" ]] || return 1
  python3 -c 'import json,sys; json.load(open(sys.argv[1]))' "$2" >/dev/null 2>&1
}
