# shellcheck shell=bash
# Shared helpers of the AP9 load and reliability suites (test/stress.sh, test/restarts.sh, test/rollback.sh).
# Source after test/lib.sh (NS, fail, kind_node and on_exit come from there).

# The default stops of the restart suite. A stop id is the stop's id in restarts.json and manifest.tsv; kill:PART
# has the id container-PART.
AP9_RESTARTS_DEFAULT_STOPS="gateway guard collector clickhouse clickhouse:12m collector+clickhouse console controller kill:gateway kill:collector"

# ap9_wait_stable_pods: returns when every Ambit pod (name ambit*, not a finished job) has been ready, with no
# container restart and no new pod, for STABLE_PODS_SECONDS (60). After STABLE_PODS_TIMEOUT (300) it names the pod
# that was not stable and returns 1.
ap9_wait_stable_pods() {
  local need=${STABLE_PODS_SECONDS:-60} limit=${STABLE_PODS_TIMEOUT:-300} poll=${AP9_WAIT_POLL:-2}
  local started=$SECONDS since=$SECONDS prev="" now bad last="the pods could not be read"
  while (( SECONDS - started < limit )); do
    if now=$(kubectl -n "$NS" get pods -o json 2>/dev/null | python3 -c 'import json, sys
for p in json.load(sys.stdin)["items"]:
    m, s = p["metadata"], p.get("status") or {}
    if not m["name"].startswith("ambit") or s.get("phase") == "Succeeded":
        continue
    ready = "deletionTimestamp" not in m and any(c["type"] == "Ready" and c["status"] == "True" for c in s.get("conditions") or [])
    print(m["name"], m["uid"], sum(c.get("restartCount", 0) for c in s.get("containerStatuses") or []), "ready" if ready else "notready")') && [[ -n "$now" ]]; then
      bad=$(awk '$4=="notready"{print $1; exit}' <<<"$now")
      if [[ -n "$bad" ]]; then
        last=$bad; since=$SECONDS
      elif [[ "$now" != "$prev" ]]; then
        if [[ -n "$prev" ]]; then last=$(diff <(printf '%s\n' "$prev") <(printf '%s\n' "$now") | awk '/^[<>]/{print $2; exit}'); fi
        since=$SECONDS
      elif (( SECONDS - since >= need )); then
        echo "  every Ambit pod was ready without a restart for ${need}s (waited $((SECONDS - started))s)"
        return 0
      fi
      prev=$now
    else
      since=$SECONDS; prev=""
    fi
    sleep "$poll"
  done
  echo "not stable after ${limit}s: $last"
  return 1
}

# ap9_load_tag ID: the tag the restart load uses in its session header value and file names (also the result files under
# $OUT: the artifact upload refuses a colon and a few other characters). The gateway
# records a session id only when it has the characters A-Z a-z 0-9 - _ .; every other character becomes "-".
ap9_load_tag() {
  local t=$1
  LC_ALL=C
  printf '%s' "${t//[^A-Za-z0-9_-]/-}"
}

# Refuse a kubeconfig that does not name a local kind cluster of this test, before any change. The selected context
# must be kind-<name>, the cluster <name> must exist in kind, and the selected API endpoint and CA must match the
# kubeconfig that kind writes for that cluster (so a kubeconfig whose context name and endpoint belong to two
# different clusters cannot pass). The validated context is then pinned in a private copy of the kubeconfig, used for
# every later kubectl and helm call through KUBECONFIG, so mutations cannot move to another context.
ap9_require_kind_cluster() {
  [[ -s "${KUBECONFIG:-}" ]] || fail "KUBECONFIG must point to the kubeconfig file of a kind cluster of this test"
  local ctx name kindkc server ca want_server want_ca
  ctx=$(kubectl config current-context 2>/dev/null) || fail "kubectl cannot read the context of KUBECONFIG=$KUBECONFIG"
  [[ "$ctx" == kind-?* ]] || fail "the kubectl context must be a kind cluster of this test (kind-<name>), got '$ctx'"
  name=${ctx#kind-}
  if [[ -n "${KIND_CLUSTER:-}" && "$KIND_CLUSTER" != "$name" ]]; then
    fail "KIND_CLUSTER=$KIND_CLUSTER does not match the context $ctx"
  fi
  kind get clusters 2>/dev/null | grep -qx "$name" || fail "the kind cluster '$name' named by context $ctx does not exist"
  kindkc="${W:-${TMPDIR:-/tmp}}/ap9-kind-$name-$$.kubeconfig"
  kind get kubeconfig --name "$name" > "$kindkc" 2>/dev/null || fail "cannot read the kubeconfig of the kind cluster '$name'"
  server=$(kubectl config view --minify --raw --kubeconfig "$KUBECONFIG" -o jsonpath='{.clusters[0].cluster.server}' 2>/dev/null || true)
  want_server=$(kubectl config view --minify --raw --kubeconfig "$kindkc" -o jsonpath='{.clusters[0].cluster.server}' 2>/dev/null || true)
  case "$server" in
    https://127.0.0.1:* | https://localhost:* | https://\[::1\]:*) ;;
    *) fail "the API endpoint '$server' of context $ctx is not a local kind cluster; refusing to touch it" ;;
  esac
  [[ -n "$want_server" && "$server" == "$want_server" ]] ||
    fail "the API endpoint '$server' of context $ctx does not match the kind cluster '$name' ($want_server); refusing to touch it"
  ca=$(kubectl config view --minify --raw --kubeconfig "$KUBECONFIG" -o jsonpath='{.clusters[0].cluster.certificate-authority-data}' 2>/dev/null || true)
  if [[ -z "$ca" ]]; then
    local capath
    capath=$(kubectl config view --minify --raw --kubeconfig "$KUBECONFIG" -o jsonpath='{.clusters[0].cluster.certificate-authority}' 2>/dev/null || true)
    [[ -n "$capath" && -r "$capath" ]] && ca=$(shasum -a 256 < "$capath" | awk '{print $1}')
  fi
  want_ca=$(kubectl config view --minify --raw --kubeconfig "$kindkc" -o jsonpath='{.clusters[0].cluster.certificate-authority-data}' 2>/dev/null || true)
  if [[ -z "$want_ca" ]]; then
    local want_path
    want_path=$(kubectl config view --minify --raw --kubeconfig "$kindkc" -o jsonpath='{.clusters[0].cluster.certificate-authority}' 2>/dev/null || true)
    [[ -n "$want_path" && -r "$want_path" ]] && want_ca=$(shasum -a 256 < "$want_path" | awk '{print $1}')
  fi
  [[ -n "$ca" && -n "$want_ca" && "$ca" == "$want_ca" ]] ||
    fail "the CA of context $ctx does not match the kind cluster '$name'; refusing to touch it"
  rm -f "$kindkc"
  local pin="${W:-${TMPDIR:-/tmp}}/ap9-pinned-$$.kubeconfig"
  kubectl config view --minify --raw --kubeconfig "$KUBECONFIG" > "$pin" 2>/dev/null || fail "cannot pin the validated context $ctx"
  chmod 600 "$pin"
  export KUBECONFIG="$pin"
  export AP9_KUBECONTEXT="$ctx"
  export AP9_KIND_CLUSTER="$name"
}
ap9_kind_cluster_name() {
  if [[ -n "${AP9_KIND_CLUSTER:-}" ]]; then echo "$AP9_KIND_CLUSTER"; return 0; fi
  local c; c=$(kubectl config current-context 2>/dev/null) || return 1
  [[ "$c" == kind-?* ]] || return 1
  echo "${c#kind-}"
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

# ClickHouse query inside the ClickHouse pod; the password stays in the pod's environment. For a small query (the
# query is an argument; never pass a long hash list here).
ap9_ch() {
  # shellcheck disable=SC2016
  kubectl -n "$NS" exec statefulset/ambit-clickhouse -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1" 2>/dev/null | tr -d '\r'
}
# A ClickHouse query script on stdin, with no query text in any command argument: 36,000 hashes (about 1.4 MB) fit
# neither a Linux argument (128 KiB) nor one ClickHouse query (max_query_size 256 KiB), so match queries are split
# into blocks and sent here with --multiquery. The password stays in the pod's environment.
ap9_ch_stdin() {
  kubectl -n "$NS" exec -i statefulset/ambit-clickhouse -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" --multiquery' 2>/dev/null | tr -d '\r'
}

ap9_sha16() { printf %s "$1" | shasum -a 256 | cut -c1-16; }

# ap9_pod_selector COMPONENT: the label selector of a watched component.
ap9_pod_selector() {
  case "$1" in
    clickhouse) echo app.kubernetes.io/name=ambit-clickhouse ;;
    gateway) echo gateway.networking.k8s.io/gateway-name=ambit ;;
    guard) echo app.kubernetes.io/name=ambit-guard ;;
    collector) echo app.kubernetes.io/name=ambit-otel-collector ;;
    console) echo app.kubernetes.io/name=ambit-console ;;
    controller) echo app.kubernetes.io/name=ambit-controller ;;
    *) return 1 ;;
  esac
}

# ap9_pod_for COMPONENT: the name of the newest Running pod of a watched component.
ap9_pod_for() {
  local comp=$1 sel
  [[ "$comp" == clickhouse ]] && { echo ambit-clickhouse-0; return 0; }
  sel=$(ap9_pod_selector "$comp") || return 1
  kubectl -n "$NS" get pods -l "$sel" -o json 2>/dev/null | python3 -c 'import json, sys
try:
    d = json.load(sys.stdin)
    items = [p for p in d.get("items", []) if (p.get("status") or {}).get("phase") == "Running"]
    items.sort(key=lambda p: (p.get("metadata") or {}).get("creationTimestamp", ""))
    print((items[-1]["metadata"]["name"] if items else ""))
except Exception:
    print("")'
}

# ap9_pod_uids COMPONENT: the UIDs of all Running pods of a watched component, one per line. A test records them before a
# stop so that a surviving pod cannot pass for the replacement when the Deployment has two pods (the collectors).
ap9_pod_uids() {
  local comp=$1 sel
  sel=$(ap9_pod_selector "$comp") || return 1
  kubectl -n "$NS" get pods -l "$sel" -o json 2>/dev/null | python3 -c 'import json, sys
try:
    d = json.load(sys.stdin)
    for p in d.get("items", []):
        if (p.get("status") or {}).get("phase") == "Running":
            uid = (p.get("metadata") or {}).get("uid", "")
            if uid: print(uid)
except Exception:
    pass'
}

ap9_pod_uid() { kubectl -n "$NS" get pod "$1" -o jsonpath='{.metadata.uid}' 2>/dev/null || true; }

ap9_pod_is_ready() {
  [[ "$(kubectl -n "$NS" get pod "$1" -o jsonpath='{range .status.conditions[?(@.type=="Ready")]}{.status}{end}' 2>/dev/null || true)" == True ]]
}

ap9_restarts() { # pod name -> sum of the restart counts of its containers
  kubectl -n "$NS" get pod "$1" -o jsonpath='{range .status.containerStatuses[*]}{.restartCount}{" "}{end}' 2>/dev/null |
    awk '{s = 0; for (i = 1; i <= NF; i++) s += $i; print s}'
}

# ap9_wait_new_pod COMPONENT OLD_NAME OLD_UIDS TIMEOUT_SECONDS: waits until a Running pod of the component whose UID is
# not in OLD_UIDS is Ready. OLD_UIDS holds the UIDs of the Running pods before the stop, one per line as ap9_pod_uids
# prints them (spaces work too). With two collector pods the surviving pod, whose UID is in OLD_UIDS, cannot pass for the
# replacement. OLD_NAME is the deleted pod (the same name with a new UID is accepted for the ClickHouse StatefulSet); a
# Deployment pod gets a new name. Sets AP9_READY_POD to the pod name. Returns 1 on timeout.
ap9_wait_new_pod() {
  local comp=$1 old_name=$2 old_uids=$3 end=$((SECONDS + $4)) name uid old known
  AP9_READY_POD=""
  while (( SECONDS < end )); do
    name=$(ap9_pod_for "$comp" || true)
    if [[ -n "$name" ]]; then
      uid=$(ap9_pod_uid "$name")
      known=0
      for old in $old_uids; do
        [[ "$old" == "$uid" ]] && { known=1; break; }
      done
      if [[ -n "$uid" && "$known" == 0 ]] && { [[ "$name" != "$old_name" ]] || [[ "$comp" == clickhouse ]]; } && ap9_pod_is_ready "$name"; then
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
  local pod=$1 cid node cluster label
  cid=$(kubectl -n "$NS" get pod "$pod" -o jsonpath='{.status.containerStatuses[0].containerID}')
  cid=${cid#containerd://}
  [[ -n "$cid" ]] || return 1
  # The node container of the selected pod, not a name found from the context alone. The node must be a node of this
  # Kubernetes cluster and its docker container must carry the kind cluster label of this cluster before docker exec.
  node=$(kubectl -n "$NS" get pod "$pod" -o jsonpath='{.spec.nodeName}')
  [[ -n "$node" ]] || return 1
  kubectl get node "$node" >/dev/null 2>&1 || return 1
  cluster=$(ap9_kind_cluster_name) || return 1
  label=$(docker inspect -f '{{index .Config.Labels "io.x-k8s.kind.cluster"}}' "$node" 2>/dev/null) || return 1
  [[ "$label" == "$cluster" ]] || return 1
  docker inspect "$node" >/dev/null 2>&1 || return 1
  docker exec "$node" sh -c "kill -KILL \$(crictl inspect --output go-template --template '{{.info.pid}}' $cid)" >/dev/null
}

# ap9_wait_pod_gone POD TIMEOUT: waits until the pod object is NotFound (scaled to 0). A kubectl error other than
# NotFound is not taken as gone; it is recorded in AP9_POD_GONE_ERROR and retried until the timeout.
ap9_wait_pod_gone() {
  local pod=$1 end=$((SECONDS + $2)) out
  AP9_POD_GONE_ERROR=""
  while (( SECONDS < end )); do
    if out=$(kubectl -n "$NS" get pod "$pod" 2>&1); then
      sleep 1
      continue
    fi
    if [[ "$out" == "Error from server (NotFound): pods \"$pod\" not found" ]]; then return 0; fi
    AP9_POD_GONE_ERROR=$(printf '%s' "$out" | head -c 180 | tr '\n\t' '  ')
    sleep 1
  done
  return 1
}

# ap9_container_ended POD: the finishedAt time (RFC 3339, as Kubernetes writes it) of the last container that ended in
# the pod, or empty when no end state is visible yet. Used for a killed container to check the 2 s kill window.
ap9_container_ended() {
  kubectl -n "$NS" get pod "$1" -o json 2>/dev/null | python3 -c 'import json, sys
try:
    d = json.load(sys.stdin)
    ts = [((c.get("lastState") or {}).get("terminated") or {}).get("finishedAt", "") or ""
          for c in ((d.get("status") or {}).get("containerStatuses") or [])]
    ts = [t for t in ts if t]
    print(max(ts) if ts else "")
except Exception:
    print("")'
}

# ap9_wait_extras WID WS WE CONSOLE: polls the audit-gap records overlapping the window, the distinct matched hashes of
# the window, the call-record counts (rows, distinct and duplicates) and (for a console stop) the console refusal
# record count until all four results are unchanged for EXTRAS_STABLE seconds (default 90: a console gap record is sent
# again only after 60 s plus a tick, so reading once could make a planned stop pass or a kill fail by chance), bounded
# by EXTRAS_TIMEOUT (default DRAIN_TIMEOUT + 60). Only then it appends the parsed marker rows to $RAW/gaps.tsv,
# $RAW/matched.tsv and $RAW/console.tsv and replaces this window's $RAW/counts.tsv row with the refreshed counts:
# "wid ok", "wid gap ...", "wid hash H", "wid ok records suppressed" or "wid error message". A query error or an
# unsettled result is written as an error row, never as zero. Uses ap9_ch (small queries), ap9_ch_stdin (matched hashes
# and match blocks on stdin) and $W; tests stub those.
ap9_wait_extras() { # wid ws we console(true|false)
  local wid=$1 ws=$2 we=$3 console=${4:-false}
  local poll=${EXTRAS_POLL:-${AP9_WAIT_POLL:-10}}
  local stable_req=${EXTRAS_STABLE:-90}
  local timeout=${EXTRAS_TIMEOUT:-$((DRAIN_TIMEOUT + 60))}
  local end=$((SECONDS + timeout))
  local hf; hf="$RAW/hashes-$(ap9_load_tag "$wid").txt"
  local pad=${MATCH_WINDOW_PAD_SECONDS:-600}
  local gap_sql="" matched_sql="" counts_sql="" console_sql="" out parsed err="" why=""
  if [[ -n "$ws" && -n "$we" ]]; then
    gap_sql=$(python3 test/ap9_report.py restarts-gaps-sql --start "$ws" --end "$we" --pad-seconds "$pad" 2>/dev/null) || gap_sql=""
  fi
  if [[ -s "$hf" ]]; then
    matched_sql=$(python3 test/ap9_report.py restarts-matched-sql --dispatched "$hf" --start "$ws" --end "$we" \
      --pad-seconds "$pad" 2>/dev/null) || matched_sql=""
    counts_sql=$(python3 test/ap9_report.py restarts-match-sql --dispatched "$hf" --start "$ws" --end "$we" \
      --pad-seconds "$pad" 2>/dev/null) || counts_sql=""
  fi
  if [[ "$console" == true ]]; then
    if [[ -n "$ws" && -n "$we" ]]; then
      console_sql=$(python3 test/ap9_report.py restarts-console-sql --start "$ws" --end "$we" --pad-seconds "$pad" 2>/dev/null) || console_sql=""
    fi
  fi
  local prev_sig="" last_change=0 settled=false cur_gap="" cur_matched="" cur_counts="" cur_console="" sig=""
  while (( SECONDS < end )); do
    err=""
    if [[ -n "$gap_sql" ]] && out=$(ap9_ch "$gap_sql" 2>/dev/null); then
      printf '%s\n' "$out" > "$W/ap9-gaps-row"
      if parsed=$(python3 test/ap9_report.py restarts-gaps-parse --wid "$wid" --file "$W/ap9-gaps-row" 2>/dev/null); then
        cur_gap=$parsed
      else
        cur_gap=""; err="cannot parse the audit-gap query result"
      fi
    else
      cur_gap=""; err="the audit-gap query failed"
    fi
    if [[ ! -s "$hf" ]]; then
      cur_matched="$wid"$'\tok'
      cur_counts=""
    else
      if [[ -n "$matched_sql" ]] && out=$(printf '%s\n' "$matched_sql" | ap9_ch_stdin 2>/dev/null) && [[ -n "$out" ]]; then
        printf '%s\n' "$out" > "$W/ap9-matched-row"
        if parsed=$(python3 test/ap9_report.py restarts-matched-parse --wid "$wid" --file "$W/ap9-matched-row" 2>/dev/null); then
          cur_matched=$parsed
        else
          cur_matched=""; err="${err:+$err; }cannot parse the matched hash query result"
        fi
      else
        cur_matched=""; err="${err:+$err; }the matched hash query failed"
      fi
      if [[ -n "$counts_sql" ]] && out=$(printf '%s\n' "$counts_sql" | ap9_ch_stdin 2>/dev/null) && [[ -n "$out" ]]; then
        printf '%s\n' "$out" > "$W/ap9-match-row"
        if parsed=$(python3 test/ap9_report.py restarts-match-parse --file "$W/ap9-match-row" 2>/dev/null) && [[ -n "$parsed" ]]; then
          cur_counts=$(python3 - "$wid" "$RAW/counts.tsv" "$(wc -l < "$hf" | tr -d ' ')" "$parsed" <<'PYCOUNTSROW'
import json, sys
wid, counts_path, n, d = sys.argv[1], sys.argv[2], int(sys.argv[3]), json.loads(sys.argv[4])
row = None
try:
    for line in open(counts_path, encoding="utf-8"):
        cols = line.rstrip("\n").split("\t")
        if cols and cols[0] == wid:
            row = cols
            break
except FileNotFoundError:
    pass
if row is not None and len(row) >= 11:
    dispatched, confirmed, drained, qerr, merr = row[1], row[7], row[8], row[9], row[10]
else:
    dispatched, confirmed, drained, qerr, merr = str(n), "false", "false", "0", "0"
print("\t".join([wid, str(dispatched), str(d["matched_rows"]), str(d["matched_distinct"]),
                 str(d["duplicate_rows"]), str(d["duplicate_hashes"]), str(d["unrelated_rows"]),
                 confirmed, drained, qerr, merr]))
PYCOUNTSROW
)
        else
          cur_counts=""; err="${err:+$err; }cannot parse the count query result"
        fi
      else
        cur_counts=""; err="${err:+$err; }the count query failed"
      fi
    fi
    cur_console=""
    if [[ "$console" == true ]]; then
      if [[ -n "$console_sql" ]] && out=$(ap9_ch "$console_sql" 2>/dev/null); then
        printf '%s\n' "$out" > "$W/ap9-console-row"
        if parsed=$(python3 test/ap9_report.py restarts-console-parse --wid "$wid" --file "$W/ap9-console-row" 2>/dev/null); then
          cur_console=$parsed
        else
          cur_console=""; err="${err:+$err; }cannot parse the console record query result"
        fi
      else
        cur_console=""; err="${err:+$err; }the console record query failed"
      fi
    fi
    if [[ -n "$err" ]]; then
      why=$err
      prev_sig=""
    else
      why=""
      sig="$cur_gap"$'\n'"$cur_matched"$'\n'"$cur_counts"$'\n'"$cur_console"
      if [[ -n "$prev_sig" && "$sig" == "$prev_sig" ]] && (( SECONDS - last_change >= stable_req )); then
        settled=true; break
      fi
      if (( stable_req == 0 )); then settled=true; break; fi
      if [[ "$sig" != "$prev_sig" ]]; then prev_sig=$sig; last_change=$SECONDS; fi
    fi
    sleep "$poll"
  done
  if $settled; then
    if [[ -n "$cur_counts" ]]; then
      python3 - "$RAW/counts.tsv" "$wid" "$cur_counts" <<'PYCOUNTS'
import sys
path, wid, row = sys.argv[1], sys.argv[2], sys.argv[3]
try:
    lines = open(path, encoding="utf-8").read().splitlines()
except FileNotFoundError:
    lines = []
out, found = [], False
for line in lines:
    if line.split("\t", 1)[0] == wid:
        if not found:
            out.append(row)
            found = True
    else:
        out.append(line)
if not found:
    out.append(row)
open(path, "w", encoding="utf-8").write("\n".join(out) + "\n")
PYCOUNTS
    fi
    printf '%s\n' "$cur_gap" >> "$RAW/gaps.tsv"
    printf '%s\n' "$cur_matched" >> "$RAW/matched.tsv"
    if [[ "$console" == true ]]; then printf '%s\n' "$cur_console" >> "$RAW/console.tsv"; fi
    echo "  $wid: audit-gap, matched-hash, counts and console results settled"
  else
    why=${why:-extras did not settle within ${timeout}s}
    why=$(printf '%s' "$why" | tr '\n\t' '  ')
    printf '%s\terror\t%s\n' "$wid" "$why" >> "$RAW/gaps.tsv"
    printf '%s\terror\t%s\n' "$wid" "$why" >> "$RAW/matched.tsv"
    if [[ "$console" == true ]]; then printf '%s\terror\t%s\n' "$wid" "$why" >> "$RAW/console.tsv"; fi
    echo "  $wid: EXTRAS NOT SETTLED: $why"
  fi
}

# --- upgrade audit: load under the upgrade, using the restart suite's load tool, block queries and helpers.
upgrade_time_sql() { python3 -c 'import datetime; print(datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%d %H:%M:%S.%f"))'; }
upgrade_time_ms() { python3 -c 'import time; print(int(time.time() * 1000))'; }
# The difference between the host clock and ClickHouse, measured once: offset (ClickHouse minus host) and tolerance
# (half the round trip of the query), both in milliseconds. No file when the query fails.
upgrade_clock_measure() {
  local t0 t1 ch
  rm -f "$RAW/upgrade-clock.tsv"
  t0=$(upgrade_time_ms)
  ch=$(ap9_ch "SELECT toUnixTimestamp64Milli(now64(3))" 2>/dev/null) || return 0
  t1=$(upgrade_time_ms)
  [[ "$ch" =~ ^[0-9]+$ ]] || return 0
  printf '%s\t%s\n' $((ch - (t0 + t1) / 2)) $(((t1 - t0) / 2 + 1)) > "$RAW/upgrade-clock.tsv"
}
upgrade_wait_until() { # target_epoch
  python3 - "$1" <<'PYWAIT'
import sys, time
target = float(sys.argv[1])
while True:
    left = target - time.time()
    if left <= 0:
        break
    time.sleep(min(left, 0.5))
PYWAIT
}
UPGRADE_LLM_PID=""; UPGRADE_MCP_PID=""; UPGRADE_TOKEN_PID=""; UPGRADE_CONSOLE_PID=""; UPGRADE_SESSION_PID=""; UPGRADE_PARTS_PID=""
upgrade_load_cleanup() {
  local p
  for p in "$UPGRADE_LLM_PID" "$UPGRADE_MCP_PID" "$UPGRADE_TOKEN_PID" "$UPGRADE_CONSOLE_PID" "$UPGRADE_SESSION_PID" "$UPGRADE_PARTS_PID"; do
    [[ -n "$p" ]] && kill -KILL "$p" 2>/dev/null || true
  done
  for p in "$UPGRADE_LLM_PID" "$UPGRADE_MCP_PID" "$UPGRADE_TOKEN_PID" "$UPGRADE_CONSOLE_PID" "$UPGRADE_SESSION_PID" "$UPGRADE_PARTS_PID"; do
    [[ -n "$p" ]] && wait "$p" 2>/dev/null || true
  done
  UPGRADE_LLM_PID=""; UPGRADE_MCP_PID=""; UPGRADE_TOKEN_PID=""; UPGRADE_CONSOLE_PID=""; UPGRADE_SESSION_PID=""; UPGRADE_PARTS_PID=""
}
# The collector metrics read through the API server pod proxy (rollback.sh has no sender pod).
ap9_collector_metrics() {
  local pods pod out
  pods=$(kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-otel-collector --field-selector=status.phase=Running -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null || true)
  [[ -n "$pods" ]] || return 1
  for pod in $pods; do
    out=$(kubectl get --raw "/api/v1/namespaces/$NS/pods/$pod:8888/proxy/metrics" 2>/dev/null) || return 1
    [[ -n "$out" ]] || return 1
    printf '%s\n' "$out"
  done
}
upgrade_mcp_session() {
  local t code sid
  t=$(token user01 2>/dev/null || true)
  [[ -n "$t" ]] || return 1
  printf '%s' "$t" > "$W/upgrade-jwt.session.tmp" && mv "$W/upgrade-jwt.session.tmp" "$W/upgrade-jwt" || return 1
  code=$(command curl -s -D "$W/upgrade-mcp-hdr" -o /dev/null -w '%{http_code}' --max-time 15 -H "Authorization: Bearer $t" -H 'Content-Type: application/json' -H "$ACCEPT" \
    -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"upgrade-audit","version":"1"}}}' "$MCP" 2>/dev/null) || code=000
  [[ "$code" == 200 ]] || return 1
  sid=$(awk 'tolower($1)=="mcp-session-id:"{print $2}' "$W/upgrade-mcp-hdr" | tr -d '\r')
  [[ -n "$sid" ]] || return 1
  printf '%s' "$sid" > "$W/upgrade-mcp-sid.tmp" && mv "$W/upgrade-mcp-sid.tmp" "$W/upgrade-mcp-sid" || return 1
  printf '%s\tok\n' "$(upgrade_time_ms)" >> "$RAW/upgrade-mcp-sessions.tsv" 2>/dev/null || true
}
upgrade_token_loop() {
  local t
  while [[ ! -f "$W/upgrade.stop-token" ]]; do
    sleep "$JWT_REFRESH_SECONDS"
    [[ -f "$W/upgrade.stop-token" ]] && break
    t=$(token user01 2>/dev/null || true)
    if [[ -n "$t" ]]; then printf '%s' "$t" > "$W/upgrade-jwt.loop.tmp" && mv "$W/upgrade-jwt.loop.tmp" "$W/upgrade-jwt" || true; fi
  done
}
upgrade_console_action() { # file
  local f=$1 at code
  at=$(upgrade_time_ms)
  code=$(command curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$BASE/api/keys" 2>/dev/null)
  [[ -n "$code" ]] || code=000
  printf '%s\t%s\t%s\n' "$at" "$(upgrade_time_ms)" "$code" >> "$f"
}
upgrade_console_start() {
  local f=$1 i
  : > "$f"
  (
    while [[ ! -f "$W/upgrade.stop-console" ]]; do
      upgrade_console_action "$f"
      if [[ -f "$W/upgrade-console-burst" ]]; then
        rm -f "$W/upgrade-console-burst"
        # More requests around the console restart, within the refusal burst (5 tokens): 4 more after this one,
        # 2 s apart so that each record has only one request it can belong to.
        for i in 1 2 3 4; do
          [[ -f "$W/upgrade.stop-console" ]] && break
          sleep 2
          upgrade_console_action "$f"
        done
      fi
      for ((i = 0; i < CONSOLE_INTERVAL; i++)); do
        [[ -f "$W/upgrade.stop-console" ]] && break
        (( i >= 2 )) && [[ -f "$W/upgrade-console-burst" ]] && break
        sleep 1
      done
    done
  ) >/dev/null 2>&1 &
  UPGRADE_CONSOLE_PID=$!
}
upgrade_session_loop() {
  local code
  while [[ ! -f "$W/upgrade.stop-session" ]]; do
    sleep 0.5
    [[ -f "$W/upgrade.stop-session" ]] && break
    code=$(command curl -s -o /dev/null -w '%{http_code}' --max-time 3 \
      -H "Authorization: Bearer $(cat "$W/upgrade-jwt" 2>/dev/null || true)" -H 'Content-Type: application/json' -H "$ACCEPT" \
      -H "Mcp-Session-Id: $(cat "$W/upgrade-mcp-sid" 2>/dev/null || true)" \
      -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}' "$MCP" 2>/dev/null) || code=000
    [[ "$code" == 200 ]] && continue
    while [[ ! -f "$W/upgrade.stop-session" ]]; do
      if upgrade_mcp_session; then break; fi
      sleep 0.5
    done
  done
}
upgrade_parts_snapshot() { # outfile (append)
  local pods="$1.pods.json"
  kubectl -n "$NS" get pods -o json > "$pods" 2>/dev/null || return 0
  python3 - "$1" "$(upgrade_time_ms)" "$pods" <<'PYPARTS'
import json, sys
out, ms, pods_path = sys.argv[1], sys.argv[2], sys.argv[3]
try:
    d = json.load(open(pods_path, encoding="utf-8"))
except Exception:
    sys.exit(0)
rows = []
for p in d.get("items", []):
    md = p.get("metadata") or {}
    labels = md.get("labels") or {}
    part = None
    if labels.get("gateway.networking.k8s.io/gateway-name") == "ambit":
        part = "gateway"
    elif labels.get("app.kubernetes.io/name") == "ambit-guard":
        part = "guard"
    elif labels.get("app.kubernetes.io/name") == "ambit-otel-collector":
        part = "collector"
    elif labels.get("app.kubernetes.io/name") == "ambit-console":
        part = "console"
    elif md.get("name") == "ambit-clickhouse-0":
        part = "clickhouse"
    if part is None:
        continue
    st = p.get("status") or {}
    ready = any(c.get("type") == "Ready" and c.get("status") == "True" for c in (st.get("conditions") or []))
    starts = []
    for c in st.get("containerStatuses") or []:
        state = c.get("state") or {}
        last = c.get("lastState") or {}
        s = ((state.get("running") or {}).get("startedAt") or (state.get("terminated") or {}).get("startedAt")
             or (last.get("terminated") or {}).get("startedAt") or "")
        starts.append("%s=%s" % (c.get("name", ""), s))
    rows.append("\t".join([ms, part, md.get("name", ""), md.get("uid", ""), "1" if ready else "0",
                           "1" if md.get("deletionTimestamp") else "0", ";".join(sorted(starts))]))
with open(out, "a", encoding="utf-8") as f:
    for r in rows:
        f.write(r + "\n")
PYPARTS
}
# The pod templates of the parts' workloads, as hashes. No file when kubectl fails: the audit is then not measured.
upgrade_templates_snapshot() { # outfile
  rm -f "$1"
  kubectl -n "$NS" get deployments,statefulsets,daemonsets -o json 2>/dev/null | python3 test/ap9_report.py upgrade-templates --out "$1" || rm -f "$1"
}
# Waits until a pod list shows all five parts, every pod ready and none terminating (the old pods are gone).
upgrade_parts_settled() { # timeout
  local end=$((SECONDS + $1)) f="$W/upgrade-parts-settle.tsv"
  while :; do
    rm -f "$f"
    upgrade_parts_snapshot "$f"
    awk -F'\t' '$5 != 1 || $6 != 0 {bad = 1} {seen[$2] = 1} END {for (p in seen) n++; exit !(n == 5 && !bad)}' "$f" 2>/dev/null && return 0
    (( SECONDS < end )) || return 1
    sleep "${UPGRADE_POLL_SECONDS:-1}"
  done
}
upgrade_parts_watch_start() {
  : > "$RAW/upgrade-parts-samples.tsv"
  (
    while [[ ! -f "$W/upgrade.stop-parts" ]]; do
      upgrade_parts_snapshot "$RAW/upgrade-parts-samples.tsv"
      if [[ ! -f "$W/upgrade-console-restart-seen" ]] && python3 - "$RAW/upgrade-parts-before.tsv" "$RAW/upgrade-parts-samples.tsv" <<'PYCONSOLE'
import sys
def ids(path):
    out = {}
    for line in open(path, encoding="utf-8"):
        c = line.rstrip("\n").split("\t")
        if len(c) >= 7 and c[1] == "console":
            out[c[3]] = c[6]
    return sorted(out.items())
try:
    before = ids(sys.argv[1])
    last = {}
    for line in open(sys.argv[2], encoding="utf-8"):
        c = line.rstrip("\n").split("\t")
        if len(c) >= 7 and c[1] == "console":
            last[c[3]] = c[6]
    sys.exit(0 if before and sorted(last.items()) != before else 1)
except Exception:
    sys.exit(1)
PYCONSOLE
      then touch "$W/upgrade-console-burst" "$W/upgrade-console-restart-seen"; fi
      sleep "${UPGRADE_POLL_SECONDS:-1}"
    done
  ) >/dev/null 2>&1 &
  UPGRADE_PARTS_PID=$!
}
upgrade_parts_watch_stop() {
  touch "$W/upgrade.stop-parts"
  if [[ -n "$UPGRADE_PARTS_PID" ]]; then
    kill "$UPGRADE_PARTS_PID" 2>/dev/null || true
    wait "$UPGRADE_PARTS_PID" 2>/dev/null || true
    UPGRADE_PARTS_PID=""
  fi
}
upgrade_load_start() { # runid
  local runid=$1
  rm -f "$W/upgrade.stop-load" "$W/upgrade.stop-token" "$W/upgrade.stop-console" "$W/upgrade.stop-session" "$W/upgrade.stop-parts" \
    "$RAW/upgrade-llm.hashes" "$RAW/upgrade-mcp.hashes" "$RAW/upgrade-llm.json" "$RAW/upgrade-mcp.json" "$RAW/upgrade-console.tsv"
  : > "$RAW/upgrade-mcp-sessions.tsv"
  upgrade_mcp_session || return 1
  printf '%s' "$MODEL_KEY" > "$W/upgrade-model-key"
  "$W/load" -url "$MODEL_GW" -rate "$UPGRADE_RATE" -duration 2h -warmup 0s -token-file "$W/upgrade-model-key" -body-file "$W/upgrade-llm.json" \
    -session-header x-claude-code-session-id -session-prefix "${runid}-llm-key" -sessions-file "$RAW/upgrade-llm.hashes" \
    -timeout 10s -max-in-flight 512 -stats-file "$RAW/upgrade-llm.json" > "$RAW/upgrade-llm.out" 2> "$RAW/upgrade-llm.err" &
  UPGRADE_LLM_PID=$!
  "$W/load" -url "$MCP" -rate "$UPGRADE_RATE" -duration 2h -warmup 0s -token-file "$W/upgrade-jwt" -body-file "$W/upgrade-mcp.json" -mcp \
    -header "$ACCEPT" -mcp-session-file "$W/upgrade-mcp-sid" -session-header x-claude-code-session-id -session-prefix "${runid}-mcp-mask" \
    -sessions-file "$RAW/upgrade-mcp.hashes" -timeout 10s -max-in-flight 512 -stats-file "$RAW/upgrade-mcp.json" > "$RAW/upgrade-mcp.out" 2> "$RAW/upgrade-mcp.err" &
  UPGRADE_MCP_PID=$!
  ( upgrade_token_loop ) >/dev/null 2>&1 &
  UPGRADE_TOKEN_PID=$!
  upgrade_console_start "$RAW/upgrade-console.tsv"
  ( upgrade_session_loop ) >/dev/null 2>&1 &
  UPGRADE_SESSION_PID=$!
  return 0
}
upgrade_load_stop() {
  local p end alive early=0
  # A load process that already ended did not measure the whole window, even when it wrote its files.
  for p in "$UPGRADE_LLM_PID" "$UPGRADE_MCP_PID"; do [[ -n "$p" ]] && ! kill -0 "$p" 2>/dev/null && early=1; done
  touch "$W/upgrade.stop-console" "$W/upgrade.stop-token" "$W/upgrade.stop-load" "$W/upgrade.stop-session"
  for p in "$UPGRADE_LLM_PID" "$UPGRADE_MCP_PID"; do [[ -n "$p" ]] && kill -TERM "$p" 2>/dev/null || true; done
  end=$((SECONDS + 60))
  while (( SECONDS < end )); do
    alive=0
    for p in "$UPGRADE_LLM_PID" "$UPGRADE_MCP_PID"; do [[ -n "$p" ]] && kill -0 "$p" 2>/dev/null && alive=1; done
    (( alive == 0 )) && break
    sleep 1
  done
  for p in "$UPGRADE_LLM_PID" "$UPGRADE_MCP_PID"; do
    if [[ -n "$p" ]] && kill -0 "$p" 2>/dev/null; then kill -KILL "$p" 2>/dev/null || true; fi
    [[ -n "$p" ]] && wait "$p" 2>/dev/null || true
  done
  # The console loop ends by itself at its stop file, so that an open request is still written down.
  for p in "$UPGRADE_TOKEN_PID" "$UPGRADE_SESSION_PID"; do [[ -n "$p" ]] && kill "$p" 2>/dev/null || true; done
  for p in "$UPGRADE_TOKEN_PID" "$UPGRADE_CONSOLE_PID" "$UPGRADE_SESSION_PID"; do [[ -n "$p" ]] && wait "$p" 2>/dev/null || true; done
  UPGRADE_LLM_PID=""; UPGRADE_MCP_PID=""; UPGRADE_TOKEN_PID=""; UPGRADE_CONSOLE_PID=""; UPGRADE_SESSION_PID=""
  [[ $early == 0 && -s "$RAW/upgrade-llm.json" && -s "$RAW/upgrade-mcp.json" && -s "$RAW/upgrade-llm.hashes" && -s "$RAW/upgrade-mcp.hashes" ]]
}
upgrade_audit_not_measured() { # reason
  python3 test/ap9_report.py upgrade-audit --not-measured "$1" --previous-version "$PREVIOUS" --candidate-version "$CANDIDATE_VERSION" \
    --started "${UPGRADE_AUDIT_STARTED:-}" --ended "${UPGRADE_AUDIT_ENDED:-}" --out "$RAW/upgrade-audit.json"
}
upgrade_audit_collect() {
  local load_ok=$1 claim_reason=${2:-} gateway_sql masking_sql out rc
  UPGRADE_AUDIT_ENDED=$(ap9_now)
  UPGRADE_AUDIT_ENDED_SQL=$(upgrade_time_sql)
  if [[ "$load_ok" != 1 ]]; then
    upgrade_audit_not_measured "${claim_reason:+$claim_reason; }the upgrade audit load did not run to its stop or did not write its stats"
    return 0
  fi
  cat "$RAW/upgrade-llm.hashes" "$RAW/upgrade-mcp.hashes" > "$RAW/hashes-upgrade.txt"
  : > "$RAW/upgrade-path-sessions.tsv"
  awk '{print "llm-key\t" $0}' "$RAW/upgrade-llm.hashes" >> "$RAW/upgrade-path-sessions.tsv"
  awk '{print "mcp-mask\t" $0}' "$RAW/upgrade-mcp.hashes" >> "$RAW/upgrade-path-sessions.tsv"
  : > "$RAW/counts.tsv"
  printf 'llm-key\t%s\nmcp-mask\t%s\n' "$RAW/upgrade-llm.json" "$RAW/upgrade-mcp.json" > "$RAW/upgrade-load.tsv"
  ap9_wait_records upgrade "$RAW/hashes-upgrade.txt" "$UPGRADE_AUDIT_STARTED_SQL" "$UPGRADE_AUDIT_ENDED_SQL"
  : > "$RAW/gaps.tsv"; : > "$RAW/matched.tsv"; : > "$RAW/console.tsv"
  ap9_wait_extras upgrade "$UPGRADE_AUDIT_STARTED_SQL" "$UPGRADE_AUDIT_ENDED_SQL" true
  gateway_sql=$(python3 test/ap9_report.py upgrade-gateway-calls-sql --dispatched "$RAW/upgrade-mcp.hashes" \
    --start "$UPGRADE_AUDIT_STARTED_SQL" --end "$UPGRADE_AUDIT_ENDED_SQL" --pad-seconds "$MATCH_WINDOW_PAD_SECONDS" 2>/dev/null) || gateway_sql=""
  if [[ -n "$gateway_sql" ]] && out=$(printf '%s\n' "$gateway_sql" | ap9_ch_stdin 2>/dev/null) && [[ -n "$out" ]]; then
    printf '%s\n' "$out" > "$RAW/upgrade-gateway-calls.txt"
  else
    printf 'error\n' > "$RAW/upgrade-gateway-calls.txt"
  fi
  masking_sql=$(python3 test/ap9_report.py upgrade-masking-ids-sql --start "$UPGRADE_AUDIT_STARTED_SQL" --end "$UPGRADE_AUDIT_ENDED_SQL" \
    --pad-seconds "$MATCH_WINDOW_PAD_SECONDS" 2>/dev/null) || masking_sql=""
  if [[ -n "$masking_sql" ]] && out=$(printf '%s\n' "$masking_sql" | ap9_ch_stdin 2>/dev/null) && [[ -n "$out" ]]; then
    printf '%s\n' "$out" > "$RAW/upgrade-masking-ids.txt"
  else
    printf 'error\n' > "$RAW/upgrade-masking-ids.txt"
  fi
  local console_sql
  console_sql=$(python3 test/ap9_report.py upgrade-console-times-sql --start "$UPGRADE_AUDIT_STARTED_SQL" --end "$UPGRADE_AUDIT_ENDED_SQL" \
    --pad-seconds "$MATCH_WINDOW_PAD_SECONDS" 2>/dev/null) || console_sql=""
  if [[ -n "$console_sql" ]] && out=$(printf '%s\n' "$console_sql" | ap9_ch_stdin 2>/dev/null) && [[ -n "$out" ]]; then
    printf '%s\n' "$out" > "$RAW/upgrade-console-records.txt"
  else
    printf 'error\n' > "$RAW/upgrade-console-records.txt"
  fi
  python3 test/ap9_report.py upgrade-audit --stats "$RAW/upgrade-load.tsv" --sessions "$RAW/hashes-upgrade.txt" \
    --path-sessions "$RAW/upgrade-path-sessions.tsv" --gateway-calls "$RAW/upgrade-gateway-calls.txt" --masking-ids "$RAW/upgrade-masking-ids.txt" \
    --parts-before "$RAW/upgrade-parts-before.tsv" --parts-after "$RAW/upgrade-parts-after.tsv" --part-samples "$RAW/upgrade-parts-samples.tsv" \
    --templates-before "$RAW/upgrade-templates-before.tsv" --templates-after "$RAW/upgrade-templates-after.tsv" \
    --mcp-sessions "$RAW/upgrade-mcp-sessions.tsv" \
    --counts "$RAW/counts.tsv" --matched "$RAW/matched.tsv" --gaps "$RAW/gaps.tsv" \
    --console-actions "$RAW/upgrade-console.tsv" --console-records "$RAW/upgrade-console-records.txt" --clock "$RAW/upgrade-clock.tsv" \
    --allow-duplicates "$ALLOW_DUPLICATES" --previous-version "$PREVIOUS" --candidate-version "$CANDIDATE_VERSION" \
    --started "$UPGRADE_AUDIT_STARTED" --ended "$UPGRADE_AUDIT_ENDED" \
    --upgrade-started "${UPGRADE_STARTED_AT:-}" --upgrade-ready "${UPGRADE_READY_AT:-}" \
    --claim-failed "$claim_reason" --out "$RAW/upgrade-audit.json"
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

# --- Helm rollback (used by test/rollback.sh and its script-level test)
snapshot_controller_fields() { # out
  python3 test/ap9_report.py controller-fields --ns "$NS" --out "$1" >/dev/null 2>&1 || true
}
# ownership_policies LOG: prints the access-log policy names when LOG is the Helm "invalid ownership metadata" error on
# an Ambit controller-written access-log policy; returns 1 otherwise.
ownership_policies() {
  grep -Eqi 'invalid ownership metadata' "$1" || return 1
  local objs
  objs=$(grep -Eo 'ambit-(public-)?access-log' "$1" | sort -u | tr '\n' ' ')
  [[ -n "$objs" ]] || return 1
  local o
  for o in $objs; do printf '%s\n' "$o"; done
}
# controller_steps NAME POLICIES: the documented controller steps (stop the controller, wait for its pod to be gone,
# delete the controller-written access-log policy). Every command is checked individually in a subshell with set -e, so
# a failed scale or wait aborts before any delete and before any rollback retry. Returns 1 when a step failed.
controller_steps() {
  local name=$1 objs=$2
  (
    set -e
    echo "documented rollback of the controller-written access-log policy: stop the controller, delete $objs"
    kubectl -n "$NS" scale deployment/ambit-controller --replicas=0 || { echo "scale deployment/ambit-controller failed"; exit 1; }
    kubectl -n "$NS" wait pod -l app.kubernetes.io/name=ambit-controller --for=delete --timeout=120s || { echo "wait for the controller pod failed"; exit 1; }
    local o
    for o in $objs; do
      kubectl -n "$NS" delete agentgatewaypolicy "$o" --ignore-not-found || { echo "delete agentgatewaypolicy $o failed"; exit 1; }
    done
  ) > "$RAW/logs/helm-rollback-$name-controller-steps.log" 2>&1
}
# helm_rollback_try NAME REVISION: rolls back with `helm rollback`, client-side on Helm 4 (--server-side=false): the
# three-way merge from the current release manifest to the previous one removes fields that the new chart added and that
# another field manager (ambit, the client-side CLI upgrade) owns. A server-side rollback with --force-conflicts takes
# over the changed fields but leaves those added fields in place (the release run on a kind cluster found the 0.9.0 Dex
# sidecar container and the console's token volume left behind, so the previous console and Dex did not start).
# An "invalid ownership metadata" error on the controller-written access-log policy runs the documented controller steps
# (stop the controller, wait for its pod, delete the policies) and retries the plain rollback, with every step checked so
# a failed scale or wait aborts before any delete or retry. Diagnostic controller-field snapshots are kept per attempt;
# the immutable reference snapshot is taken on the previous release before the upgrade and is never replaced. Sets
# RO_PLAIN_RC, RO_PLAIN2_RC, RO_CONTROLLER_STEPS, RO_FORCED_ATTEMPTED (false), RO_FORCED_RC (empty), RO_FINAL_RC and
# RO_FAIL_REASON.
# shellcheck disable=SC2034
helm_rollback_try() {
  local name=$1 rev=$2
  local plain="$RAW/logs/helm-rollback-$name-plain.log" plain2="$RAW/logs/helm-rollback-$name-plain2.log"
  local flags=()
  if [[ "$HELM_MAJOR" == 4 ]]; then flags+=(--server-side=false); fi
  rm -f "$plain2" "$RAW/logs/helm-rollback-$name-controller-steps.log"
  RO_PLAIN_RC=0; RO_PLAIN2_RC=""; RO_CONTROLLER_STEPS=false; RO_FORCED_ATTEMPTED=false
  RO_FORCED_RC=""; RO_FINAL_RC=0; RO_FAIL_REASON=""
  snapshot_controller_fields "$RAW/controller-fields-before-plain-$name.json"
  helm rollback "$name" "$rev" -n "$NS" --wait --timeout "$HELM_TIMEOUT" ${flags[@]+"${flags[@]}"} > "$plain" 2>&1 || RO_PLAIN_RC=$?
  snapshot_controller_fields "$RAW/controller-fields-after-plain-$name.json"
  if [[ "$RO_PLAIN_RC" == 0 ]]; then
    RO_FINAL_RC=0
    return 0
  fi
  local own
  if own=$(ownership_policies "$plain"); then
    RO_CONTROLLER_STEPS=true
    if ! controller_steps "$name" "$own"; then
      RO_FINAL_RC=$RO_PLAIN_RC
      RO_FAIL_REASON="the documented controller steps failed: $(tail -c 180 "$RAW/logs/helm-rollback-$name-controller-steps.log" | tr '\n\t' '  ')"
      return "$RO_FINAL_RC"
    fi
    RO_PLAIN2_RC=0
    helm rollback "$name" "$rev" -n "$NS" --wait --timeout "$HELM_TIMEOUT" ${flags[@]+"${flags[@]}"} > "$plain2" 2>&1 || RO_PLAIN2_RC=$?
    snapshot_controller_fields "$RAW/controller-fields-after-plain2-$name.json"
    RO_FINAL_RC=$RO_PLAIN2_RC
    if [[ "$RO_PLAIN2_RC" != 0 ]]; then
      RO_FAIL_REASON="plain helm rollback after the controller steps failed: $(tail -c 180 "$plain2" | tr '\n\t' '  ')"
    fi
    return "$RO_FINAL_RC"
  fi
  RO_FINAL_RC=$RO_PLAIN_RC
  RO_FAIL_REASON="plain helm rollback failed without the controller-owned access-log policy error: $(tail -c 180 "$plain" | tr '\n\t' '  ')"
  return "$RO_FINAL_RC"
}

# ap9_wait_records WID HASHES_FILE WINDOW_STARTED WINDOW_ENDED: waits until the audit records of the dispatched requests
# are confirmed, then appends the counts row to $RAW/counts.tsv. ClickHouse rows are joined to the hashes of the
# requests actually dispatched (unrelated session hashes in the window are counted separately and ignored). A query
# error or a missing collector metric is counted, never turned into 0. A count is confirmed only after the collector's
# clickhouse exporter queue and in-flight requests are both 0 and the matched counts stay unchanged for DRAIN_STABLE
# seconds (each poll drained); DRAIN_TIMEOUT bounds the wait. When the deadline is reached the row has confirmed=false
# (incomplete). The hash list is sent in blocks on stdin to ap9_ch_stdin (never as a command argument). Uses
# ap9_collector_metrics (defined by test/restarts.sh; tests stub it).
# shellcheck disable=SC2034
ap9_wait_records() { # wid hashes_file ws we
  local wid=$1 hf=$2 ws=$3 we=$4
  local dispatched=0 sql="" started=$SECONDS end=$((SECONDS + DRAIN_TIMEOUT)) stable=0 prev_sig="" prev_drained=false
  local poll=${AP9_WAIT_POLL:-2}
  local confirmed=false drained=false qerr=0 merr=0
  local matched_rows="" matched_distinct="" duplicate_rows="" duplicate_hashes="" unrelated_rows=""
  local out parsed drain_json metrics sig okrow
  if [[ -s "$hf" ]]; then dispatched=$(wc -l < "$hf" | tr -d ' '); fi
  if (( dispatched > 0 )); then
    sql=$(python3 test/ap9_report.py restarts-match-sql --dispatched "$hf" --start "$ws" --end "$we" \
      --pad-seconds "${MATCH_WINDOW_PAD_SECONDS:-600}" 2>/dev/null) || sql=""
  fi
  while (( SECONDS < end )); do
    okrow=false
    if [[ -n "$sql" ]] && out=$(printf '%s\n' "$sql" | ap9_ch_stdin 2>/dev/null) && [[ -n "$out" ]]; then
      printf '%s\n' "$out" > "$W/ap9-match-row"
      if parsed=$(python3 test/ap9_report.py restarts-match-parse --file "$W/ap9-match-row" 2>/dev/null) && [[ -n "$parsed" ]]; then
        matched_rows=$(python3 -c 'import json,sys; print(json.loads(sys.argv[1])["matched_rows"])' "$parsed")
        matched_distinct=$(python3 -c 'import json,sys; print(json.loads(sys.argv[1])["matched_distinct"])' "$parsed")
        duplicate_rows=$(python3 -c 'import json,sys; print(json.loads(sys.argv[1])["duplicate_rows"])' "$parsed")
        duplicate_hashes=$(python3 -c 'import json,sys; print(json.loads(sys.argv[1])["duplicate_hashes"])' "$parsed")
        unrelated_rows=$(python3 -c 'import json,sys; print(json.loads(sys.argv[1])["unrelated_rows"])' "$parsed")
        okrow=true
      else
        qerr=$((qerr + 1))
      fi
    else
      qerr=$((qerr + 1))
    fi
    drained=false
    if metrics=$(ap9_collector_metrics 2>/dev/null) && [[ -n "$metrics" ]]; then
      printf '%s\n' "$metrics" > "$W/ap9-collector-metrics"
      drain_json=$(python3 test/ap9_report.py collector-drain --file "$W/ap9-collector-metrics" 2>/dev/null || true)
      if [[ -n "$drain_json" ]] && python3 -c 'import json,sys; sys.exit(0 if json.loads(sys.argv[1])["available"] else 1)' "$drain_json" 2>/dev/null; then
        if python3 -c 'import json,sys; sys.exit(0 if json.loads(sys.argv[1])["drained"] else 1)' "$drain_json" 2>/dev/null; then drained=true; fi
      else
        merr=$((merr + 1))
      fi
    else
      merr=$((merr + 1))
    fi
    if [[ $okrow == true ]]; then
      sig="$matched_rows/$matched_distinct/$duplicate_rows/$duplicate_hashes/$unrelated_rows"
      if [[ "$drained" == true && "$prev_drained" == true && "$sig" == "$prev_sig" ]]; then
        stable=$((stable + poll))
      else
        stable=0
      fi
      prev_sig=$sig; prev_drained=$drained
      if [[ "$drained" == true ]] && { (( DRAIN_STABLE == 0 )) || (( stable >= DRAIN_STABLE )); }; then
        confirmed=true
        break
      fi
    else
      stable=0; prev_sig=""; prev_drained=false
    fi
    sleep "$poll"
  done
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$wid" "$dispatched" "${matched_rows:-}" \
    "${matched_distinct:-}" "${duplicate_rows:-}" "${duplicate_hashes:-}" "${unrelated_rows:-}" "$confirmed" "$drained" "$qerr" "$merr" >> "$RAW/counts.tsv"
  local took=$((SECONDS - started))
  printf '%s\t%s\t%s\n' "$wid" "$took" "$confirmed" >> "$RAW/settle.tsv"
  echo "  $wid: dispatched=$dispatched matched=${matched_rows:-?}/${matched_distinct:-?} dup=${duplicate_rows:-?} unrelated=${unrelated_rows:-?} confirmed=$confirmed drained=$drained query_errors=$qerr metrics_errors=$merr settled_after=${took}s"
}
