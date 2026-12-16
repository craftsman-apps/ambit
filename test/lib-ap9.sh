# shellcheck shell=bash
# Shared helpers of the AP9 load and reliability suites (test/stress.sh, test/restarts.sh, test/rollback.sh).
# Source after test/lib.sh (NS, fail, kind_node and on_exit come from there).

# Refuse a kubeconfig that does not name a local kind cluster of this test, before any change.
ap9_require_kind_cluster() {
  [[ -s "${KUBECONFIG:-}" ]] || fail "KUBECONFIG must point to the kubeconfig file of a kind cluster of this test"
  local ctx name server
  ctx=$(kubectl config current-context 2>/dev/null) || fail "kubectl cannot read the context of KUBECONFIG=$KUBECONFIG"
  [[ "$ctx" == kind-?* ]] || fail "the kubectl context must be a kind cluster of this test (kind-<name>), got '$ctx'"
  name=${ctx#kind-}
  if [[ -n "${KIND_CLUSTER:-}" && "$KIND_CLUSTER" != "$name" ]]; then
    fail "KIND_CLUSTER=$KIND_CLUSTER does not match the context $ctx"
  fi
  server=$(kubectl config view --minify --kubeconfig "$KUBECONFIG" -o jsonpath='{.clusters[0].cluster.server}' 2>/dev/null || true)
  case "$server" in
    https://127.0.0.1:* | https://localhost:* | https://\[::1\]:*) ;;
    *) fail "the API endpoint '$server' of context $ctx is not a local kind cluster; refusing to touch it" ;;
  esac
  kind get clusters 2>/dev/null | grep -qx "$name" || fail "the kind cluster '$name' named by context $ctx does not exist"
}

# Output directory and raw directory of a suite. OUT defaults to $PWD/results and is created when missing; an old
# suite JSON in OUT is removed at start, so a failed run never leaves an old verdict behind.
ap9_out_init() { # suite
  OUT=${OUT:-$PWD/results}
  mkdir -p "$OUT"
  OUT=$(cd "$OUT" && pwd)
  rm -f "$OUT/$1.json"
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
  # The node container of the selected pod, not a name found from the context alone.
  node=$(kubectl -n "$NS" get pod "$pod" -o jsonpath='{.spec.nodeName}')
  [[ -n "$node" ]] || return 1
  docker inspect "$node" >/dev/null 2>&1 || return 1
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

# --- Helm rollback conflict handling (used by test/rollback.sh and its script-level test)
json_field() { # file key: prints a JSON string, list joined by spaces, lowercase bool or empty
  python3 - "$1" "$2" <<'PYJSONFIELD'
import json, sys
try:
    d = json.load(open(sys.argv[1]))
except Exception:
    print("")
    sys.exit(0)
v = d.get(sys.argv[2], "")
if isinstance(v, list):
    print(" ".join(str(x) for x in v))
elif isinstance(v, bool):
    print("true" if v else "false")
elif v is None:
    print("")
else:
    print(str(v))
PYJSONFIELD
}
snapshot_controller_fields() { # out
  python3 test/ap9_report.py controller-fields --ns "$NS" --out "$1" >/dev/null 2>&1 || true
}
conflict_in_log() {
  grep -Eqi 'conflict occurred while applying object|Apply failed with [0-9]+ conflicts|field conflict' "$1"
}
# helm_rollback_try NAME REVISION: tries the plain helm rollback first. On Helm 4 with field conflicts it classifies
# the conflicting resources and managers: conflicts with the controller on the access-log policies follow the
# documented procedure (stop the controller, wait for its pod, delete the policies) and are retried plain; only
# release-owned conflicts (managers helm, ambit, ambit-cli) are retried with --force-conflicts; any other conflict is
# not forced. Diagnostic controller-field snapshots are kept per attempt; the immutable reference snapshot is taken
# on the previous release before the upgrade and is never replaced. Sets RO_PLAIN_RC, RO_PLAIN2_RC,
# RO_CONTROLLER_STEPS, RO_FORCED_ATTEMPTED, RO_FORCED_RC, RO_FINAL_RC and RO_FAIL_REASON.
# shellcheck disable=SC2034
helm_rollback_try() {
  local name=$1 rev=$2
  local plain="$RAW/logs/helm-rollback-$name-plain.log" plain2="$RAW/logs/helm-rollback-$name-plain2.log"
  local forced="$RAW/logs/helm-rollback-$name-forced.log"
  local plain_conf="$RAW/logs/helm-rollback-$name-plain-conflicts.json" plain2_conf="$RAW/logs/helm-rollback-$name-plain2-conflicts.json"
  rm -f "$plain2" "$forced" "$plain_conf" "$plain2_conf" "$RAW/logs/helm-rollback-$name-controller-steps.log"
  RO_PLAIN_RC=0; RO_PLAIN2_RC=""; RO_CONTROLLER_STEPS=false; RO_FORCED_ATTEMPTED=false
  RO_FORCED_RC=""; RO_FINAL_RC=0; RO_FAIL_REASON=""
  snapshot_controller_fields "$RAW/controller-fields-before-plain-$name.json"
  helm rollback "$name" "$rev" -n "$NS" --wait --timeout "$HELM_TIMEOUT" > "$plain" 2>&1 || RO_PLAIN_RC=$?
  snapshot_controller_fields "$RAW/controller-fields-after-plain-$name.json"
  if [[ "$RO_PLAIN_RC" == 0 ]]; then
    RO_FINAL_RC=0
    return 0
  fi
  if [[ "$HELM_MAJOR" != 4 ]]; then
    RO_FINAL_RC=$RO_PLAIN_RC
    RO_FAIL_REASON="plain helm rollback failed on Helm ${HELM_MAJOR:-unknown} (no --force-conflicts retry outside Helm 4)"
    return "$RO_FINAL_RC"
  fi
  if ! conflict_in_log "$plain"; then
    RO_FINAL_RC=$RO_PLAIN_RC
    RO_FAIL_REASON="plain helm rollback failed without field conflicts"
    return "$RO_FINAL_RC"
  fi
  python3 test/ap9_report.py helm-conflicts --log "$plain" --out "$plain_conf" >/dev/null 2>&1 || true
  local ctrl_objs unhandled
  ctrl_objs=$(json_field "$plain_conf" controller_policy_objects)
  unhandled=$(json_field "$plain_conf" unhandled_managers)
  if [[ -n "$ctrl_objs" ]]; then
    if [[ -n "$unhandled" ]]; then
      RO_FINAL_RC=$RO_PLAIN_RC
      RO_FAIL_REASON="field conflicts include controller policies ($ctrl_objs) and unhandled managers ($unhandled); not forcing"
      return "$RO_FINAL_RC"
    fi
    RO_CONTROLLER_STEPS=true
    if ! {
      echo "documented rollback of the controller-written access-log policy: stop the controller, delete $ctrl_objs"
      kubectl -n "$NS" scale deployment/ambit-controller --replicas=0
      kubectl -n "$NS" wait pod -l app.kubernetes.io/name=ambit-controller --for=delete --timeout=120s
      for o in $ctrl_objs; do kubectl -n "$NS" delete agentgatewaypolicy "$o" --ignore-not-found; done
    } > "$RAW/logs/helm-rollback-$name-controller-steps.log" 2>&1; then
      RO_FINAL_RC=$RO_PLAIN_RC
      RO_FAIL_REASON="the documented controller steps failed: $(tail -c 180 "$RAW/logs/helm-rollback-$name-controller-steps.log" | tr '\n\t' '  ')"
      return "$RO_FINAL_RC"
    fi
    RO_PLAIN2_RC=0
    helm rollback "$name" "$rev" -n "$NS" --wait --timeout "$HELM_TIMEOUT" > "$plain2" 2>&1 || RO_PLAIN2_RC=$?
    snapshot_controller_fields "$RAW/controller-fields-after-plain2-$name.json"
    if [[ "$RO_PLAIN2_RC" == 0 ]]; then
      RO_FINAL_RC=0
      return 0
    fi
    if ! conflict_in_log "$plain2"; then
      RO_FINAL_RC=$RO_PLAIN2_RC
      RO_FAIL_REASON="plain helm rollback failed after the controller steps without field conflicts"
      return "$RO_FINAL_RC"
    fi
    python3 test/ap9_report.py helm-conflicts --log "$plain2" --out "$plain2_conf" >/dev/null 2>&1 || true
    local rel
    rel=$(json_field "$plain2_conf" release_owned_only)
    if [[ "$rel" != true ]]; then
      RO_FINAL_RC=$RO_PLAIN2_RC
      RO_FAIL_REASON="field conflicts remain after the controller steps and are not release-owned (managers: $(json_field "$plain2_conf" managers)); not forcing"
      return "$RO_FINAL_RC"
    fi
  else
    local rel rest
    rel=$(json_field "$plain_conf" release_owned_only)
    rest=$(json_field "$plain_conf" unhandled_managers)
    if [[ "$rel" != true ]]; then
      RO_FINAL_RC=$RO_PLAIN_RC
      RO_FAIL_REASON="field conflicts are not release-owned (managers: $(json_field "$plain_conf" managers); unhandled: ${rest:-none}); not forcing"
      return "$RO_FINAL_RC"
    fi
  fi
  RO_FORCED_ATTEMPTED=true
  snapshot_controller_fields "$RAW/controller-fields-before-forced-$name.json"
  RO_FORCED_RC=0
  helm rollback "$name" "$rev" -n "$NS" --wait --timeout "$HELM_TIMEOUT" --force-conflicts > "$forced" 2>&1 || RO_FORCED_RC=$?
  snapshot_controller_fields "$RAW/controller-fields-after-forced-$name.json"
  RO_FINAL_RC=$RO_FORCED_RC
  return "$RO_FINAL_RC"
}

