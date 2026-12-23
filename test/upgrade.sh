#!/usr/bin/env bash
# Upgrade verification: does Ambit still work with a new version of one component it ships?
#   test/upgrade.sh COMPONENT VERSION [STEPS]
#   COMPONENT  agentgateway | toolhive (VERSION = chart version, CRDs included)
#              clickhouse | collector | ratelimit | valkey (VERSION = image, pinned by digest if you can)
#              dex (VERSION = image tag)
#   GATEWAY_API_CRDS=<file>  (environment, agentgateway only) the Gateway API CRDs that the candidate needs, applied with its own CRDs
#   STEPS      acceptance steps to run on the candidate; default: every step and the console UI tests
#              (4c only when the GitHub App key exists). Not these five, which the script refuses before it calls the
#              cluster (run them alone, on a fresh install): audit (it reinstalls Ambit), oauth1, oauth2 and oauth3
#              (they apply objects with the field manager argocd-controller, which later block Helm, so the restore at the
#              rollback fails with a conflict), capture (it keeps state between runs; a second run fails on an erased user)
# Order: baseline on the pinned versions → state created there → upgrade with 2 gateway replicas under
# traffic → that state still works → contracts → steps and UI → roll back (verified) → contracts again.
# A ToolHive move restarts the proxy of every image MCP server, and the operator starts that restart about 20 s after Helm has
# returned: the script waits for it (toolhive_settled in test/lib.sh) before it stops the traffic and before every check.
# A request that fails while the proxies restart (for example the gateway's HTTP 500 for a proxy that has just closed its port) is
# expected, up to $RESTART_FAILURES_MAX of them; a failure at any other time fails the run (issue #1045, docs/upgrading.md).
# One run at a time (a ConfigMap lock). Whatever happens, the cleanup stops the traffic, restores the pinned
# versions and checks them, removes the Ambit objects the run created, writes the report and unlocks.
# Exit code 0 only when nothing failed.
set -euo pipefail
COMP=${1:?component}; VER=${2:?version}
ALL="0 1 2 3 3b 3c 4a 4b 4c 4d 5 6 7 8 9 10 12 ext args ui"  # add new steps here too
no4c=""
[[ -s "$HOME/.config/ambit/github-app.pem" ]] || { ALL=${ALL/ 4c / }; no4c=1; }
STEPS=${3:-$ALL}
for s in $STEPS; do
  case "$s" in
    audit) why="it reinstalls Ambit" ;;
    oauth1 | oauth2 | oauth3) why="it applies objects with the field manager argocd-controller, which later block Helm (the restore at the rollback fails with a conflict)" ;;
    capture) why="it keeps state between runs (a second run fails on an erased user)" ;;
    *) continue ;;
  esac
  echo "FAIL: test/upgrade.sh cannot run the step '$s': $why. Run it alone on a fresh install: test/step$s.sh" >&2
  exit 2
done
NS=ambit-system
cd "$(dirname "$0")/.."
source test/lib.sh
CAND=$W/candidate; mkdir -p "$CAND"
G=ambitproject.dev
REPORT=${UPGRADE_REPORT:-$PWD/upgrade-report-$COMP.txt}
results=(); failed=0; traffic=""; candidate_applied=""
RESTART_FAILURES_MAX=10
# Reports and logs never carry credentials: session cookies and JWTs are removed.
redact() { sed -E 's/(ambit_[a-z_]+)=[^; "]+/\1=<redacted>/g; s/eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*/<token>/g'; }
note() { local l; l=$(redact <<<"$1"); results+=("$l"); echo "$l"; }
crds() { kubectl apply --server-side --force-conflicts -f "$1" >/dev/null; }
ch() { kubectl -n "$NS" exec ambit-clickhouse-0 -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "$0"' "$1"; }
proxy_image() { kubectl -n "$NS" get deploy -l gateway.networking.k8s.io/gateway-name=ambit -o jsonpath='{.items[0].spec.template.spec.containers[0].image}' 2>/dev/null || true; }
registry_image() { kubectl -n "$NS" get deploy -l app.kubernetes.io/name=toolhive-operator -o jsonpath='{.items[0].spec.template.spec.containers[0].env[?(@.name=="TOOLHIVE_REGISTRY_API_IMAGE")].value}' 2>/dev/null || true; }
image_tag_is() { # image_tag_is IMAGE TAG: TAG at the end of the image, or followed by @sha256:<digest> when pinned by digest
  [[ "$1" == *":$2" || "$1" == *":$2@"* ]]
}
printf 'gateway:\n  replicas: 2\n' > "$CAND/replicas.yaml"

# 0 · the lock. Owned by this run: unlock deletes it only when the owner matches. One older than 3 hours
#     is stale (a run that was killed; no trap runs on SIGKILL).
lock=ambit-upgrade-check-lock; owner="$(hostname)-$$-$(date -u +%s)"
take_lock() { kubectl -n "$NS" create configmap "$lock" --from-literal=owner="$owner" --from-literal=since="$(date -u +%s)" --from-literal=what="$COMP $VER" >/dev/null 2>&1; }
if ! take_lock; then
  since=$(kubectl -n "$NS" get configmap "$lock" -o jsonpath='{.data.since}' 2>/dev/null || echo 0)
  if (( $(date -u +%s) - ${since:-0} > 10800 )); then
    kubectl -n "$NS" delete configmap "$lock" >/dev/null; take_lock || fail "could not take the lock"
  else
    echo "FAIL another upgrade check is running ($(kubectl -n "$NS" get configmap "$lock" -o jsonpath='{.data.what}')); wait for it, or delete configmap $lock in $NS if it was killed"
    exit 1
  fi
fi
unlock() { [[ $(kubectl -n "$NS" get configmap "$lock" -o jsonpath='{.data.owner}' 2>/dev/null) == "$owner" ]] && kubectl -n "$NS" delete configmap "$lock" >/dev/null 2>&1 || true; }

# Ambit objects that exist now; the cleanup removes the ones a step created and left behind.
kinds="budgets.$G,accessrules.$G,connections.$G,servers.$G,models.$G,serverrequests.$G"
kubectl -n "$NS" get "$kinds" -o name 2>/dev/null | sort > "$CAND/objects.before"

FROM=""
pinned_ok() { # the pinned version of the component under test is what runs
  case "$COMP" in
    agentgateway) image_tag_is "$(proxy_image)" "$FROM" && image_tag_is "$(kubectl -n "$NS" get deploy ambit-agentgateway -o jsonpath='{.spec.template.spec.containers[0].image}')" "$FROM" ;;
    toolhive) [[ $(kubectl -n "$NS" get deploy -l app.kubernetes.io/name=toolhive-operator -o jsonpath='{.items[0].spec.template.spec.containers[0].image}') == *"$FROM"* ]] ;;
    clickhouse) [[ $(kubectl -n "$NS" get statefulset ambit-clickhouse -o jsonpath='{.spec.template.spec.containers[0].image}') == "$FROM" ]] ;;
    collector) [[ $(kubectl -n "$NS" get deploy ambit-otel-collector -o jsonpath='{.spec.template.spec.containers[0].image}') == "$FROM" ]] ;;
    ratelimit) [[ $(kubectl -n "$NS" get deploy ambit-ratelimit -o jsonpath='{.spec.template.spec.containers[0].image}') == "$FROM" ]] ;;
    valkey) [[ $(kubectl -n "$NS" get statefulset ambit-valkey -o jsonpath='{.spec.template.spec.containers[0].image}') == "$FROM" ]] ;;
    dex) image_tag_is "$(kubectl -n "$NS" get deploy ambit-dex -o jsonpath='{.spec.template.spec.containers[0].image}')" "$FROM" ;;
  esac
}
restore() { # the pinned versions, verified; returns 1 when they are not what runs afterwards
  unset AMBIT_CHART AMBIT_EXTRA_VALUES
  if [[ -n "${GATEWAY_API_CRDS:-}" ]]; then  # a Gateway API version is never moved back (its safe-upgrades policy refuses it); the rollback of Ambit leaves it
    for f in deploy/crds/*.yaml; do [[ $f == */gateway-api-standard-* ]] || crds "$f" || return 1; done
  else crds deploy/crds/ || return 1; fi
  helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --wait --timeout 6m >/dev/null 2>&1 || return 1  # the lib.sh wrapper: the ports of this cluster
  [[ -z "$FROM" ]] && return 0
  for _ in $(seq 1 60); do pinned_ok && { toolhive_settled "$NS" 300 || return 1; return 0; }; sleep 3; done
  return 1
}
cleanup() {
  set +e
  if [[ -n "$traffic" ]]; then touch "$CAND/stop"; kill "$traffic" 2>/dev/null; wait "$traffic" 2>/dev/null; traffic=""; fi
  if [[ -n "$candidate_applied" ]]; then
    if restore; then candidate_applied=""; echo "restored $COMP $FROM"
    else note "restore       FAIL  the pinned versions are not running; run make restore-pins"; fi
  fi
  kubectl -n "$NS" get "$kinds" -o name 2>/dev/null | sort > "$CAND/objects.after"
  for o in $(comm -13 "$CAND/objects.before" "$CAND/objects.after"); do kubectl -n "$NS" delete "$o" --ignore-not-found >/dev/null 2>&1; done
  kubectl delete namespace ambit-ext --ignore-not-found --wait=false >/dev/null 2>&1
  { printf "%s\n" "${results[@]}" > "$REPORT"; } 2>/dev/null || echo "could not write the report to $REPORT"
  unlock
}
trap 'rc=$?; cleanup; on_exit $rc' EXIT

# 0b · a run killed earlier can leave a candidate behind: start from the pinned versions.
pinned_agw=$(uv run --no-project --with pyyaml python -c "import yaml;print([d['version'] for d in yaml.safe_load(open('charts/ambit/Chart.yaml'))['dependencies'] if d['name']=='agentgateway'][0])")
if ! image_tag_is "$(proxy_image)" "$pinned_agw"; then
  echo "the cluster does not run the pinned agentgateway ($(proxy_image)); restoring the pinned versions first"
  restore || fail "could not restore the pinned versions before starting; run make restore-pins"
fi

# 1 · prepare the candidate (the repository is not changed)
CAND_CHART=""; CAND_VALUES="$CAND/replicas.yaml"
case "$COMP" in
  agentgateway|toolhive)
    sub=$([[ "$COMP" == agentgateway ]] && echo agentgateway || echo toolhive-operator)
    FROM=$(uv run --no-project --with pyyaml python -c "import yaml;print([d['version'] for d in yaml.safe_load(open('charts/ambit/Chart.yaml'))['dependencies'] if d['name']=='$sub'][0])")
    cp -R charts/ambit "$CAND/chart"; rm -rf "$CAND/chart/charts"
    uv run --no-project --with pyyaml python - "$CAND/chart/Chart.yaml" "$sub" "$VER" <<'PY'
import sys, yaml
p, sub, ver = sys.argv[1:4]
c = yaml.safe_load(open(p))
for d in c["dependencies"]:
    if d["name"] == sub:
        d["version"] = ver
yaml.safe_dump(c, open(p, "w"), sort_keys=False)
PY
    command helm dependency update "$CAND/chart" >/dev/null
    mkdir -p "$CAND/crds"
    if [[ "$COMP" == agentgateway ]]; then
      command helm template agentgateway-crds oci://cr.agentgateway.dev/charts/agentgateway-crds --version "$VER" > "$CAND/crds/agentgateway.yaml"
      # A new agentgateway minor version may need a newer Gateway API: GATEWAY_API_CRDS=<file> applies that file with the candidate.
      [[ -n "${GATEWAY_API_CRDS:-}" ]] && cp "$GATEWAY_API_CRDS" "$CAND/crds/gateway-api.yaml"
    else
      command helm template toolhive-operator-crds oci://ghcr.io/stacklok/toolhive/toolhive-operator-crds --version "$VER" > "$CAND/crds/toolhive.yaml"
    fi
    CAND_CHART="$CAND/chart"
    if [[ "$COMP" == toolhive ]]; then  # the Ambit chart pins the three ToolHive images: the candidate runs the images of its own chart
      { cat "$CAND/replicas.yaml"; toolhive_candidate_values "$CAND/chart/charts/toolhive-operator-$VER.tgz"; } > "$CAND/toolhive-values.yaml" ||
        fail "the candidate ToolHive chart $VER does not name its images"
      CAND_VALUES="$CAND/toolhive-values.yaml"
    fi ;;
  clickhouse|collector|ratelimit|valkey|dex)
    key=evidence.clickhouse.image
    [[ "$COMP" == collector ]] && key=evidence.collector.image
    [[ "$COMP" == ratelimit ]] && key=limits.ratelimit.image
    [[ "$COMP" == valkey ]] && key=limits.valkey.image
    [[ "$COMP" == dex ]] && key=dex.image.tag
    FROM=$(uv run --no-project --with pyyaml python -c "
import yaml; v = yaml.safe_load(open('charts/ambit/values.yaml'))
for k in '$key'.split('.'): v = v[k]
print(v)")
    uv run --no-project --with pyyaml python - "$CAND/values.yaml" "$key" "$VER" <<'PY'
import sys, yaml
p, key, ver = sys.argv[1:4]
out = cur = {}
parts = key.split(".")
for k in parts[:-1]:
    cur = cur.setdefault(k, {})
cur[parts[-1]] = ver
out["gateway"] = {"replicas": 2}
yaml.safe_dump(out, open(p, "w"))
PY
    CAND_VALUES="$CAND/values.yaml" ;;
  *) fail "unknown component $COMP" ;;
esac
note "component     $COMP   $FROM → $VER"

# gateway_ready: a pod can report ready before its configuration has arrived; wait until tools/list
# answers correctly 5 times in a row.
gateway_ready() {
  local ok=0 t; t=$(token user01)
  for _ in $(seq 1 90); do
    if [[ -n "$( (tools "$t" >/dev/null 2>&1 && echo "$TOOLS") )" ]]; then ok=$((ok + 1)); else ok=0; fi
    (( ok >= 5 )) && return 0; sleep 2
  done
  fail "the gateway did not answer tools/list 5 times in a row"
}

# 2 · baseline: the pinned versions run with 2 replicas, and every contract holds
export AMBIT_EXTRA_VALUES="$CAND/replicas.yaml"
ensure_llm_setup "$NS"
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null
for _ in $(seq 1 60); do pinned_ok && break; sleep 3; done
pinned_ok || fail "baseline: the pinned $COMP ($FROM) is not what runs"
REG_BEFORE=$(registry_image)
[[ -n "$REG_BEFORE" ]] || fail "baseline: the ToolHive operator has no TOOLHIVE_REGISTRY_API_IMAGE"
gateway_ready
out=$(./test/contracts.sh "$NS" 2>&1) || fail "baseline: the pinned install does not pass the contracts: $(grep '^FAIL' <<<"$out" | head -1 | redact)"
note "baseline      PASS  pinned versions healthy, 2 gateway replicas"

# 2b · state created on the pinned versions, checked again after the upgrade
A=$(token user01); M=$(token user09)
tools "$A"
t0=$(date -u +%s); call time_get_current_time '{"timezone":"UTC"}' >/dev/null; t1=$(( $(date -u +%s) + 1 ))
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: upgrade-eng }
spec: { group: eng, userRequestsPerDay: 100000 }
YAML
day=$(( t0 / 86400 * 86400 )); key="ambit-llm_group_eng_user_user01@example.com_$day"
count=""
for _ in $(seq 1 60); do
  command curl -s -o /dev/null -H "Authorization: Bearer $A" -H 'Content-Type: application/json' \
    -d '{"model":"google/gemma-4-31b-it:free","max_tokens":4,"messages":[{"role":"user","content":"hi"}]}' http://llm.localtest.me:$HOST_PORT/v1/chat/completions || true
  count=$(valkey_cli GET "$key" 2>/dev/null || true)
  [[ -n "$count" ]] && break; sleep 3
done
[[ -n "$count" ]] || fail "state: no budget counter before the upgrade"
mcp_open "$M"; sid=$SID
pins=$(kubectl -n "$NS" get "servers.$G" -o jsonpath='{range .items[*]}{.metadata.name}={range .status.conditions[?(@.type=="ToolsPinned")]}{.status}{end} {end}')
note "state         recorded: user01's call at $t0, budget count $count, user09's open MCP session, tool pins ($pins)"

# 3 · upgrade in place under steady MCP traffic
# Every request carries its own session ID (the header that agents send; the gateway logs it as ambit.session.client, the first 16
# characters of its SHA-256): the audit check below finds the record of each request that answered 200 by it. The body has a length
# that no other request of the steps has (the gateway logs it as ambit.request_bytes): the failed requests are counted by it.
traffic_body='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"upgrade-traffic-for-the-audit-check","version":"1"}}}'
: > "$CAND/bad"; : > "$CAND/sent"  # bad: "<unix time> <HTTP status>" of every failed request, 000: no answer at all. sent: the ID hash of every request that answered 200
( ok=0; bad=0; tok=$(token user09) || tok=; tt=$SECONDS
  while [[ ! -f "$CAND/stop" ]]; do
    # a token that cannot be renewed stays: the requests then fail with 401 and are counted, the traffic does not end
    (( SECONDS - tt > 60 )) && { new=$(token user09) && tok=$new; tt=$SECONDS; }
    sess=$(uuidgen | tr 'A-Z' 'a-z')
    c=$(command curl -s -o /dev/null -w '%{http_code}' --max-time 10 -H "Authorization: Bearer $tok" -H 'Content-Type: application/json' -H "x-claude-code-session-id: $sess" \
      -H 'Accept: application/json, text/event-stream' -d "$traffic_body" "$MCP") || c=000  # a refused connection or a timeout is a failed request, not the end of the traffic
    if [[ "$c" == 200 ]]; then ok=$((ok + 1)); printf %s "$sess" | shasum -a 256 | cut -c1-16 >> "$CAND/sent"; else bad=$((bad + 1)); echo "$(date -u +%s) $c" >> "$CAND/bad"; fi
    sleep 0.3
  done
  echo "$ok $bad" > "$CAND/traffic" ) &
traffic=$!
sleep 3
candidate_applied=1
[[ -n "$CAND_CHART" ]] && export AMBIT_CHART="$CAND_CHART"
export AMBIT_EXTRA_VALUES="$CAND_VALUES"
[[ -d "$CAND/crds" ]] && crds "$CAND/crds/"
up_begin=$(date -u +%s)
helm upgrade ambit charts/ambit -n "$NS" -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --wait --timeout 8m >/dev/null
up0=$(date -u +%s)  # Helm has returned: ToolHive's restart of the proxies comes after this
if [[ "$COMP" == agentgateway ]]; then
  for _ in $(seq 1 80); do image_tag_is "$(proxy_image)" "$VER" && break; sleep 3; done
  image_tag_is "$(proxy_image)" "$VER" || fail "upgrade: the gateway pods never moved to $VER ($(proxy_image))"
fi
for d in $(kubectl -n "$NS" get deploy -o name); do kubectl -n "$NS" rollout status "$d" --timeout=300s >/dev/null; done
toolhive_settled "$NS" 300 || fail "upgrade: the ToolHive proxies did not finish restarting"
if [[ "$COMP" == toolhive ]]; then
  REG_EXPECT=$(uv run --no-project --with pyyaml python -c "import yaml;print(yaml.safe_load(open('$CAND/toolhive-values.yaml'))['toolhive-operator']['registryAPI']['image'])")
else
  REG_EXPECT="$REG_BEFORE"
fi
REG_AFTER=$(registry_image)
[[ "$REG_AFTER" == "$REG_EXPECT" ]] || fail "upgrade: the ToolHive registry API image is $REG_AFTER, want $REG_EXPECT"
note "registry      PASS  the operator's ToolHive registry API image is $REG_AFTER (was $REG_BEFORE)"
up1=$(date -u +%s)
gateway_ready  # a new session lists the tools five times in a row, after the restart
sleep 5; touch "$CAND/stop"; wait "$traffic"; traffic=""
read -r ok bad < "$CAND/traffic"
# Only a ToolHive move restarts the proxies; for any other component every failed request counts.
# The window runs from the poll before the one that first saw a proxy on the new image (TOOLHIVE_RESTART_FROM; from the return of Helm
# when the restart had begun before the first poll) to the end of the restart, plus 3 s: a failure outside it counts.
if [[ "$COMP" == toolhive ]]; then read -r in_restart elsewhere < <(upgrade_bad_counts "$CAND/bad" "${TOOLHIVE_RESTART_FROM:-$up0}" "$((up1 + 3))"); else in_restart=0; elsewhere=$bad; fi
codes=$(cut -d' ' -f2 "$CAND/bad" | sort | uniq -c | tr -s ' ' | tr '\n' ' ')
if [[ "$bad" == 0 ]]; then note "upgrade       PASS  $ok requests during the upgrade, 0 failed; Helm returned $((up0 - up_begin)) s after the start, the proxies finished restarting $((up1 - up0)) s later"
elif (( elsewhere == 0 && in_restart <= RESTART_FAILURES_MAX )); then
  note "upgrade       PASS  $ok requests during the upgrade, $in_restart failed while the proxies restarted ($codes; expected, docs/upgrading.md), 0 at other times; Helm returned $((up0 - up_begin)) s after the start, the proxies finished restarting $((up1 - up0)) s later"
else failed=$((failed + 1)); note "upgrade       FAIL  $ok requests, $bad failed ($codes): $in_restart while the proxies restarted (at most $RESTART_FAILURES_MAX), $elsewhere at other times"; fi

# 3a · every request of that traffic that reached a gateway has an audit record, also the failed ones: wait up to 2 minutes for them.
#      Each request that answered 200 is found by its own ID; a failed one (no ID is certain) by the length of the body and its status.
failed_reached=$(awk '$2 != "000"' "$CAND/bad" | wc -l | tr -d ' '); got_ok=0; got_bad=0
ids=$(sed "s/.*/'&'/" "$CAND/sent" | paste -sd, -); ids=${ids:-"''"}
for _ in $(seq 1 60); do
  since_s="Timestamp >= now() - INTERVAL $(( $(date -u +%s) - up_begin + 60 )) SECOND AND LogAttributes['jwt.email'] = 'user09@example.com'"
  got_ok=$(ch "SELECT count(DISTINCT LogAttributes['ambit.session.client']) FROM otel.otel_logs WHERE $since_s AND LogAttributes['ambit.session.client'] IN ($ids)" 2>/dev/null || echo 0)
  got_bad=$(ch "SELECT count() FROM otel.otel_logs WHERE $since_s AND LogAttributes['ambit.request_bytes'] = '${#traffic_body}' AND LogAttributes['http.response.status_code'] != '200'" 2>/dev/null || echo 0)
  [[ "$got_ok" =~ ^[0-9]+$ ]] || got_ok=0; [[ "$got_bad" =~ ^[0-9]+$ ]] || got_bad=0
  (( got_ok >= ok && got_bad >= failed_reached )) && break; sleep 2
done
if (( got_ok >= ok && got_bad >= failed_reached )); then note "audit         PASS  $got_ok of $ok requests that answered 200 have their record (found by their own ID), $got_bad of $failed_reached failed ones"
else failed=$((failed + 1)); note "audit         FAIL  after 2 minutes: $got_ok records for $ok requests that answered 200 (by their own ID), $got_bad for $failed_reached failed ones"; fi

# 3b · the state from before the upgrade still works
state=()
SID=$sid; TOK=$(token user09)  # a fresh token for the same person; the session is what is checked
# A ToolHive move restarts the proxies, which ends the open MCP sessions (docs/upgrading.md): there the session may answer or be
# gone ("session not found"); any other answer fails. Before the script waited for the restart, this check ran before it began.
r=$(mcp_send '{"jsonrpc":"2.0","id":7,"method":"tools/list"}'); r=${r:0:200}
if [[ "$COMP" == toolhive ]]; then
  if [[ "$r" == *'"tools"'* ]]; then session_note="the open MCP session still answers"
  elif grep -qi 'session not found' <<<"$r"; then session_note="the open MCP session ended with the proxy restart (expected)"
  else session_note="the open MCP session"; state+=("user09's open MCP session answered neither with tools nor with 'session not found': ${r:-no response}"); fi
else
  session_note="session"
  [[ "$r" == *'"tools"'* ]] || state+=("user09's open MCP session no longer answers: ${r:-no response}")
fi
now=$(valkey_cli GET "$key" 2>/dev/null || true)
if [[ "$COMP" == valkey ]]; then
  # The bundled Valkey keeps nothing on disk, so its own upgrade starts with an empty store: the counter resets.
  [[ -z "$now" || "$now" -lt "$count" ]] || state+=("the Valkey upgrade did not reset the budget count ($count -> $now)")
else
  [[ -n "$now" && "$now" -ge "$count" ]] || state+=("budget count went from $count to '${now}'")
fi
pins_now=$(kubectl -n "$NS" get "servers.$G" -o jsonpath='{range .items[*]}{.metadata.name}={range .status.conditions[?(@.type=="ToolsPinned")]}{.status}{end} {end}')
[[ "$pins_now" == "$pins" ]] || state+=("tool pins changed: $pins → $pins_now")
sign_in keycloak user10 user10-test-pass
from=$(date -u -r "$((t0 - 120))" +%Y-%m-%d 2>/dev/null || date -u -d "@$((t0 - 120))" +%Y-%m-%d)
next=$(date -u -v+1d +%Y-%m-%d 2>/dev/null || date -u -d tomorrow +%Y-%m-%d)
# The record can arrive a few seconds after the call (the collector batches for 2 s): wait up to 2 minutes for it.
kept=0; code=
for _ in $(seq 1 60); do
  code=$(api GET "/api/audit?email=user01@example.com&from=$from&to=$next") || code=000
  if [[ "$code" == 200 ]]; then
    # The call recorded above, by its time window, not any earlier call of the same tool.
    kept=$(uv run --no-project python - "$W/api" "$t0" "$t1" <<'PY'
import json, re, sys
from datetime import datetime
d = json.load(open(sys.argv[1])); t0, t1 = int(sys.argv[2]), int(sys.argv[3])
def ts(s):  # RFC 3339 with any number of fractional digits
    m = re.match(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(\.\d+)?(Z|[+-]\d\d:\d\d)?$", s)
    base = datetime.fromisoformat(m.group(1) + ("+00:00" if m.group(3) in (None, "Z") else m.group(3)))
    return base.timestamp() + float(m.group(2) or 0)
print(sum(1 for c in d["calls"] if c["tool"] == "get_current_time" and t0 - 1 <= ts(c["time"]) <= t1))
PY
)
    [[ "$kept" -ge 1 ]] && break
  fi
  sleep 2
done
if [[ "$code" != 200 ]]; then state+=("audit search failed: $code $(head -c 150 "$W/api")")
elif [[ "$kept" -lt 1 ]]; then state+=("the audit has no record of user01's call made at $t0 after 2 minutes"); fi
if [[ "$COMP" == valkey ]]; then
  # After the restart a new request counts again, and the budget refuses again.
  kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: upgrade-eng }
spec: { group: eng, userRequestsPerDay: 1 }
YAML
  kubectl -n "$NS" wait "budgets.$G" upgrade-eng --for=condition=Ready --timeout=60s >/dev/null || state+=("the budget upgrade-eng is not Ready after the Valkey upgrade")
  wait_rl "$NS" "ambit-llm.group_eng.user: unit=DAY requests_per_unit=0,"
  A=$(token user01)
  llm_call() {
    command curl -s -o "$W/llm" -w '%{http_code}' --max-time 120 -H "Authorization: Bearer $A" -H 'Content-Type: application/json' \
      -d '{"model":"google/gemma-4-31b-it:free","max_tokens":4,"messages":[{"role":"user","content":"hi"}]}' "http://llm.localtest.me:$HOST_PORT/v1/chat/completions" || true
  }
  first=$(llm_call)
  if [[ "$first" == 429 ]] && grep -q 'budget_exceeded' "$W/llm"; then
    state+=("after the Valkey upgrade the first new request was refused by the budget")
  else
    newcount=""
    for _ in $(seq 1 30); do newcount=$(valkey_cli GET "$key" 2>/dev/null | tr -d '\r' || true); [[ "$newcount" == 1 ]] && break; sleep 1; done
    [[ "$newcount" == 1 ]] || state+=("after the Valkey upgrade a new request did not count (budget count '$newcount', want 1)")
    second=$(llm_call)
    if ! { [[ "$second" == 429 ]] && grep -q 'budget_exceeded' "$W/llm"; }; then
      state+=("after the Valkey upgrade the budget did not refuse the second request (HTTP $second)")
    fi
  fi
fi
kubectl -n "$NS" delete "budgets.$G" upgrade-eng --ignore-not-found >/dev/null
if (( ${#state[@]} == 0 )); then
  if [[ "$COMP" == valkey ]]; then note "state         PASS  $session_note, the budget counter reset with the Valkey restart, a new request counted and the budget refused again, tool pins and user01's audited call survived"
  else note "state         PASS  $session_note, budget count ($now), tool pins and user01's audited call survived"; fi
else failed=$((failed + 1)); note "state         FAIL  ${state[*]}"; fi

# 4 · contracts, 5 · acceptance steps and UI — all on the candidate; failures are collected, not fatal
if out=$(./test/contracts.sh "$NS" 2>&1); then note "contracts     PASS  $(grep -o '^PASS C[0-9]*' <<<"$out" | cut -d' ' -f2 | tr '\n' ' ')· $(grep '^PASS C3' <<<"$out" | sed 's/.*reads; //')"
else failed=$((failed + 1)); note "contracts     FAIL  $(grep '^FAIL' <<<"$out" | head -1)"; fi
for s in $STEPS; do
  if [[ "$s" == ui ]]; then
    pw=$(admin_pw)
    if ! ctx=$(kind_context 2>"$W/kindnode"); then failed=$((failed + 1)); note "ui            FAIL  $(<"$W/kindnode")"; continue; fi
    if out=$(cd web && AMBIT_E2E_CONTEXT="$ctx" AMBIT_E2E_KUBECONFIG="${KUBECONFIG:-}" AMBIT_URL="$BASE" AMBIT_ADMIN_PASSWORD="$pw" npx playwright test 2>&1); then note "ui            PASS  $(grep -o '[0-9]* passed' <<<"$out" | tail -1)"
    else failed=$((failed + 1)); note "ui            FAIL  $(grep -E '^\s+[0-9]+ failed|✘' <<<"$out" | head -2 | tr -s ' ')"; fi
    continue
  fi
  if out=$(./test/step$s.sh "$NS" 2>&1); then note "step $(printf %-8s "$s") PASS"
  else failed=$((failed + 1)); note "step $(printf %-8s "$s") FAIL  $(grep '^FAIL' <<<"$out" | head -1)"; fi
done
[[ -n "$no4c" && -z "${3:-}" ]] && note "step 4c       SKIPPED  no GitHub App key (~/.config/ambit/github-app.pem)"

# 6 · roll back to the pinned versions (verified), then the contracts again
if restore; then
  candidate_applied=""
  REG_ROLLBACK=$(registry_image)
  if [[ "$REG_ROLLBACK" != "$REG_BEFORE" ]]; then
    failed=$((failed + 1)); note "rollback      FAIL  the ToolHive registry API image is $REG_ROLLBACK after the rollback, want $REG_BEFORE"
  fi
  if out=$(./test/contracts.sh "$NS" 2>&1); then note "rollback      PASS  back on $COMP $FROM; registry API image $REG_ROLLBACK; contracts hold"
  else failed=$((failed + 1)); note "rollback      FAIL  $(grep '^FAIL' <<<"$out" | head -1)"; fi
else failed=$((failed + 1)); note "rollback      FAIL  the pinned $COMP $FROM is not running after the rollback"; fi
if (( failed == 0 )); then note "verdict       READY: $COMP $VER passed every check"; FINISHED=1
else note "verdict       NOT READY: $failed check(s) failed"; exit 1; fi
