#!/usr/bin/env bash
# Rollback to the previous release (AP9, docs/performance.md). Runs on a fresh cluster with no Ambit release (the
# suite fails fast when one exists or when PREVIOUS is missing). Steps:
#   1. apply the previous release's dependency CRDs (crds.yaml of its GitHub release), install ambit-crds and ambit
#      from oci://ghcr.io/craftsman-apps/charts with helm at PREVIOUS;
#   2. create state: a Model (mock-echo), an AccessRule (model + MCP), a Budget, a Server with approved tools
#      (time, pinned on first read) and an Agent with a key; check a model call, an MCP tool call, the agent key,
#      the approved tools, the Budget and that audit records arrive;
#   3. ambit upgrade to the candidate (dev CLI, --chart-dir AMBIT_CHART_DIR, CANDIDATE_IMAGE loaded in the kind node,
#      values stored in the release kept): check the same;
#   4. roll back with helm rollback ambit <previous revision>, then helm rollback ambit-crds <previous revision>
#      (the reverse of the upgrade order: dependency CRDs, ambit-crds, ambit), wait for the workloads, check the same
#      again, that the controller owns its fields again, and that the pre-upgrade audit record is still stored.
#      Each rollback first tries the plain helm rollback. Only on Helm 4, and only when the plain rollback fails with
#      field conflicts (a release installed with Helm 4 server-side apply, upgraded by the client-side CLI), the
#      script records the fields owned by the ambit-controller field manager and retries the same rollback with
#      --force-conflicts. If a rollback cannot work because of a one-way change (a CRD version or a table change),
#      the check that failed names it and the extra field one_way_change says so; docs/upgrading.md must already
#      describe it.
# Every check is one row phase/check/pass/detail in $OUT/raw/rollback/checks.tsv (before_upgrade, after_upgrade,
# after_rollback). Mock model only: OPENROUTER_KEY_FILE=/nonexistent.
# Settings (environment): PREVIOUS (required, also the first argument; e.g. 0.8.2),
#   CANDIDATE_IMAGE (ambit-console:dev; built and loaded in the kind node), CANDIDATE_VERSION (charts/ambit/Chart.yaml
#   version), AMBIT_BIN (bin/ambit; built with -tags dev when missing), AMBIT_CHART_DIR (charts; packed dependencies
#   needed), PREVIOUS_IMAGE_REPO (ghcr.io/craftsman-apps/ambit-console), PREVIOUS_IMAGE_TAG (PREVIOUS), READY_TIMEOUT
#   (300 s), CHECK_TIMEOUT (120 s), HELM_TIMEOUT (10m), OUT ($PWD/results, created when missing), NS (ambit-system).
# Results: $OUT/rollback.json (raw in $OUT/raw/rollback/). Common top-level fields: suite, pass, reason, previous
# {chart_version}, candidate {chart_version,commit,image}, settings, machine {hostname,runner,os,kernel,arch,
# cpu_model,cpu_cores,memory_bytes,kind_version,kubernetes_version}, started, finished. Suite fields: phases{phase:
# {passed,failed_checks}}, checks[]{phase,check,passed,detail}, rollback{order,previous_revisions,upgraded_revisions,
# final_revisions,dependency_crds_changed,crd_chart_changed,crd_changed_files,one_way_change,helm{version,major,plain
# {ambit,ambit-crds}{exit_code,field_conflicts,managers,objects,fields,error,log_file},forced_retry{ambit,
# ambit-crds:null or same fields},force_conflicts_needed}}, controller_fields{manager,restored,recorded_objects,
# recorded_fields,missing,snapshot_file,after_file}, upgrade{exit_code,seconds,chart_version,image,candidate_version},
# rollback_commands{exit_codes,seconds}. The check controller_fields_restored in after_rollback is false when the
# controller does not own its recorded fields again.
# pass is true when every check of all three phases passed. Exit code: 0 when the suite ran and wrote its JSON, even
# when pass is false; non-zero when it could not run (setup error) or could not write the JSON.
# Run as one locked unit on a quiet, fresh cluster:
#   lockf /tmp/ambit-kind.lock env BASE=http://console.localtest.me:19082 PREVIOUS=0.8.2 CANDIDATE_IMAGE=ambit-console:ap9 test/rollback.sh
set -euo pipefail
PREVIOUS=${PREVIOUS:-${1:-}}
if [[ -z "$PREVIOUS" ]]; then
  echo "FAIL rollback.sh: PREVIOUS is required: set PREVIOUS=<previous release version> or pass it as the first argument (for example 0.8.2)" >&2
  exit 2
fi
if [[ ! -s "${KUBECONFIG:-}" ]]; then
  echo "FAIL rollback.sh: KUBECONFIG must name the kubeconfig file of a fresh cluster" >&2
  exit 2
fi
if ! kubectl config current-context >/dev/null 2>&1; then
  echo "FAIL rollback.sh: kubectl cannot read the context of KUBECONFIG=$KUBECONFIG" >&2
  exit 2
fi
NS=${NS:-ambit-system}
cd "$(dirname "$0")/.."
# shellcheck disable=SC1091
source test/lib.sh
# shellcheck disable=SC1091
source test/lib-ap9.sh
export OPENROUTER_KEY_FILE=/nonexistent
G=ambitproject.dev
CANDIDATE_IMAGE=${CANDIDATE_IMAGE:-ambit-console:dev}
CANDIDATE_VERSION=${CANDIDATE_VERSION:-$(ap9_chart_version)}
AMBIT_BIN=${AMBIT_BIN:-$PWD/bin/ambit}
AMBIT_CHART_DIR=${AMBIT_CHART_DIR:-charts}
PREVIOUS_IMAGE_REPO=${PREVIOUS_IMAGE_REPO:-ghcr.io/craftsman-apps/ambit-console}
PREVIOUS_IMAGE_TAG=${PREVIOUS_IMAGE_TAG:-$PREVIOUS}
READY_TIMEOUT=${READY_TIMEOUT:-300}
CHECK_TIMEOUT=${CHECK_TIMEOUT:-120}
HELM_TIMEOUT=${HELM_TIMEOUT:-10m}
CHART_VERSION=$(sed -n 's/^version:[[:space:]]*//p' "$AMBIT_CHART_DIR/ambit/Chart.yaml" | head -1)
HELM_VERSION_SHORT=$(helm version --short 2>/dev/null || true)
HELM_MAJOR=$(printf '%s' "$HELM_VERSION_SHORT" | sed -E 's/^v?([0-9]+).*/\1/')
[[ "$HELM_MAJOR" =~ ^[0-9]+$ ]] || HELM_MAJOR=""
for v in READY_TIMEOUT CHECK_TIMEOUT; do
  [[ "${!v}" =~ ^[0-9]+$ ]] || fail "$v must be a whole number of seconds"
done

# --- preconditions: fresh cluster, packed chart dependencies, CLI and candidate image
existing=$(helm list -n "$NS" -q 2>/dev/null || true)
if printf '%s\n' "$existing" | grep -qx 'ambit' || printf '%s\n' "$existing" | grep -qx 'ambit-crds'; then
  echo "FAIL rollback.sh: the cluster is not fresh: namespace $NS already has an Ambit Helm release ($(printf '%s' "$existing" | tr '\n' ' ')). Use a new cluster." >&2
  exit 2
fi
if kubectl -n "$NS" get deploy ambit-console >/dev/null 2>&1; then
  echo "FAIL rollback.sh: the cluster is not fresh: Deployment ambit-console exists in namespace $NS. Use a new cluster." >&2
  exit 2
fi
if kubectl get crd accessrules.ambitproject.dev >/dev/null 2>&1; then
  echo "FAIL rollback.sh: the cluster is not fresh: the Ambit CRDs exist (accessrules.ambitproject.dev). Use a new cluster." >&2
  exit 2
fi
if ! ls "$AMBIT_CHART_DIR/ambit/charts/"*.tgz >/dev/null 2>&1; then
  fail "$AMBIT_CHART_DIR/ambit/charts has no packaged dependencies; run make deps (or helm dependency build charts/ambit) first"
fi
if [[ ! -x "$AMBIT_BIN" ]]; then
  mkdir -p "$(dirname "$AMBIT_BIN")"
  go build -tags dev -o "$AMBIT_BIN" ./cmd/ambit || fail "could not build $AMBIT_BIN with -tags dev"
fi
node=$(kind_node 2>"$W/kindnode") || fail "rollback.sh needs a kind cluster named by its kubectl context: $(cat "$W/kindnode")"
if ! docker exec "$node" crictl inspecti "$CANDIDATE_IMAGE" >/dev/null 2>&1; then
  fail "CANDIDATE_IMAGE $CANDIDATE_IMAGE is not loaded in the kind node $node; build and load it before rollback.sh"
fi

ap9_out_init rollback
mkdir -p "$RAW/logs"
: > "$RAW/checks.tsv"
STARTED=$(ap9_now)
CTX=$(kubectl config current-context)
PREFIX="rb$(date +%s)$$"
ap9_image_values "$W/candidate-image.yaml" "$CANDIDATE_IMAGE"

# --- compare the dependency CRDs and the CRD chart of the previous release with the candidate tree
echo "=== previous release v$PREVIOUS: charts and CRDs"
curl -fsSL "https://github.com/craftsman-apps/ambit/releases/download/v$PREVIOUS/crds.yaml" -o "$W/crds-prev.yaml" ||
  fail "could not download crds.yaml of the previous release v$PREVIOUS"
helm pull oci://ghcr.io/craftsman-apps/charts/ambit-crds --version "$PREVIOUS" --untar --untardir "$W/prev-crds-chart" >/dev/null ||
  fail "could not pull the ambit-crds chart $PREVIOUS"
python3 - "$W/crds-prev.yaml" deploy/crds "$W/prev-crds-chart/ambit-crds" "$AMBIT_CHART_DIR/ambit-crds" "$RAW/crd-compare.json" <<'PY'
import glob, hashlib, json, os, sys
prev_bundle, dep_dir, prev_chart, cand_chart, out = sys.argv[1:6]
cand = b""
for f in sorted(glob.glob(os.path.join(dep_dir, "*.yaml"))):
    with open(f, "rb") as fh:
        cand += fh.read() + b"\n---\n"
prev = open(prev_bundle, "rb").read()

def files(root):
    d = {}
    tdir = os.path.join(root, "templates")
    for base, _, names in os.walk(tdir):
        for n in names:
            full = os.path.join(base, n)
            rel = os.path.relpath(full, root)
            d[rel] = hashlib.sha256(open(full, "rb").read()).hexdigest()
    return d

a, b = files(prev_chart), files(cand_chart)
changed = sorted(k for k in set(a) | set(b) if a.get(k) != b.get(k))
doc = {
    "dependency_crds_changed": prev != cand,
    "dependency_crds_previous_sha256": hashlib.sha256(prev).hexdigest(),
    "dependency_crds_candidate_sha256": hashlib.sha256(cand).hexdigest(),
    "crd_chart_changed": bool(changed),
    "crd_changed_files": changed,
}
json.dump(doc, open(out, "w"), indent=2)
open(out, "a").write("\n")
PY
echo "  dependency CRDs changed: $(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["dependency_crds_changed"])' "$RAW/crd-compare.json"); ambit-crds chart changed: $(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["crd_chart_changed"])' "$RAW/crd-compare.json")"

# --- install the previous release exactly as docs/install.md says (Helm and the OCI charts)
kubectl apply --server-side --force-conflicts -f "$W/crds-prev.yaml" >/dev/null
helm install ambit-crds oci://ghcr.io/craftsman-apps/charts/ambit-crds --version "$PREVIOUS" -n "$NS" --create-namespace --wait --timeout "$HELM_TIMEOUT" >/dev/null ||
  fail "helm install ambit-crds $PREVIOUS failed"
kubectl label namespace "$NS" pod-security.kubernetes.io/enforce=baseline --overwrite >/dev/null
kubectl -n "$NS" apply -f "$(rendered test/keycloak/keycloak.yaml)" >/dev/null
kubectl -n "$NS" rollout status deploy/keycloak --timeout=300s >/dev/null ||
  fail "Keycloak did not become Ready"
SSO_VALUES=$(rendered test/keycloak/values-sso.yaml)
helm install ambit oci://ghcr.io/craftsman-apps/charts/ambit --version "$PREVIOUS" -n "$NS" \
  -f charts/ambit/values-kind.yaml -f "$SSO_VALUES" \
  --set console.url="$BASE" --set gateway.port="$HOST_PORT" \
  --set console.image.repository="$PREVIOUS_IMAGE_REPO" --set console.image.tag="$PREVIOUS_IMAGE_TAG" --set console.image.pullPolicy=IfNotPresent \
  --wait --timeout "$HELM_TIMEOUT" >/dev/null || fail "helm install ambit $PREVIOUS failed"
sso_settled "$NS"
echo "  installed ambit $PREVIOUS and ambit-crds $PREVIOUS"

# --- test state: secrets, mock model, MCP server with approved tools, Budget, personal key, Agent with a key
kubectl -n "$NS" create secret generic ambit-llm-openrouter --from-literal=Authorization=no-key --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$NS" create secret generic ambit-llm-mock --from-literal=Authorization=not-used --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n "$NS" apply -f test/llm/mock.yaml >/dev/null
kubectl -n "$NS" rollout status deploy/mock-llm --timeout=240s >/dev/null || fail "mock-llm did not become Ready"
kubectl -n "$NS" apply -f test/mcp/objects.yaml >/dev/null
kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Budget
metadata: { name: rollback-budget }
spec: { group: ml-research, userRequestsPerDay: 100000000, groupRequestsPerDay: 100000000 }
YAML
kubectl -n "$NS" wait models.ambitproject.dev --all --for=condition=Ready --timeout=180s >/dev/null || fail "Models not Ready"
kubectl -n "$NS" wait servers.ambitproject.dev --all --for=condition=Ready --timeout=300s >/dev/null || fail "Servers not Ready"
kubectl -n "$NS" wait accessrules.ambitproject.dev --all --for=condition=Ready --timeout=120s >/dev/null || fail "AccessRules not Ready"
kubectl -n "$NS" wait servers.ambitproject.dev time --for=condition=ToolsPinned --timeout=180s >/dev/null || fail "tools of Server time not pinned"
kubectl -n "$NS" wait "budgets.$G" rollback-budget --for=condition=Ready --timeout=60s >/dev/null || fail "Budget rollback-budget not Ready"
sign_in keycloak user09 user09-test-pass || fail "sign in as user09"
mkkey rollback llm
MODEL_KEY=$KEY
sign_in keycloak user01 user01-test-pass || fail "sign in as user01"
SUFFIX=$(date +%s | tail -c 7)
c=0
for _ in $(seq 1 15); do
  c=$(api POST /api/agents "{\"displayName\":\"Rollback Agent $SUFFIX\",\"platform\":\"grok\",\"scope\":[\"time/get_current_time\"]}")
  [[ "$c" == 503 ]] || break
  sleep 2
done
[[ "$c" == 201 ]] || fail "create agent: HTTP $c $(head -c 300 "$W/api")"
AGENT=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["name"])' "$W/api")
c=$(api POST "/api/agents/$AGENT/keys" '{"name":"rollback","days":30}')
[[ "$c" == 201 ]] || fail "create agent key: HTTP $c $(head -c 300 "$W/api")"
AGENT_KEY=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["key"])' "$W/api")

approved_snapshot() {
  kubectl -n "$NS" get "servers.$G" -o json > "$W/servers.json" 2>/dev/null || return 1
  python3 - "$W/servers.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
out = []
for s in sorted(d.get("items", []), key=lambda x: x["metadata"]["name"]):
    st = s.get("status") or {}
    conds = {c.get("type"): c.get("status") for c in (st.get("conditions") or [])}
    out.append("%s ToolsPinned=%s" % (s["metadata"]["name"], conds.get("ToolsPinned", "")))
    for t in sorted(st.get("approvedTools") or [], key=lambda x: x["name"]):
        out.append("%s/%s=%s" % (s["metadata"]["name"], t["name"], t.get("fingerprint", "")))
print("\n".join(out))
PY
}
SNAPSHOT=""
for _ in $(seq 1 30); do
  SNAPSHOT=$(approved_snapshot || true)
  [[ "$SNAPSHOT" == *"time/"*"="* ]] && break
  sleep 2
done
[[ "$SNAPSHOT" == *"time/"*"="* ]] || fail "Server time has no approved tools after its first read: $SNAPSHOT"

MODEL_GW=http://llm.localtest.me:$HOST_PORT/v1/chat/completions
ACCEPT='Accept: application/json, text/event-stream'

record() { # phase check ok detail
  local d=${4:-}
  d=${d//$'\t'/ }; d=${d//$'\n'/ }; d=${d//$'\r'/ }
  printf '%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "${d:0:300}" >> "$RAW/checks.tsv"
}
model_call_once() { # rid
  local rid=$1 code
  code=$(command curl -s -o "$W/rb-model" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $MODEL_KEY" -H 'Content-Type: application/json' \
    -H "x-claude-code-session-id: $rid" -d '{"model":"mock/echo","messages":[{"role":"user","content":"rollback check"}]}' "$MODEL_GW")
  if [[ "$code" == 200 ]] && grep -q '"choices"' "$W/rb-model"; then echo "HTTP 200 mock/echo"; return 0; fi
  echo "HTTP $code $(head -c 160 "$W/rb-model" | tr '\n\t' '  ')"; return 1
}
try_model_call() {
  local end=$((SECONDS + CHECK_TIMEOUT)) msg=""
  while (( SECONDS < end )); do
    if msg=$(model_call_once "$1"); then echo "$msg"; return 0; fi
    sleep 2
  done
  echo "${msg:-no answer}"; return 1
}
mcp_call_once() { # token tool rid outfile
  local tok=$1 tool=$2 rid=$3 out=$4 code sid hdr="$W/rb-mcp-h"
  code=$(command curl -s -D "$hdr" -o /dev/null -w '%{http_code}' --max-time 30 -H "Authorization: Bearer $tok" -H 'Content-Type: application/json' -H "$ACCEPT" \
    -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"rollback","version":"1"}}}' "$MCP")
  sid=$(awk 'tolower($1)=="mcp-session-id:"{print $2}' "$hdr" | tr -d '\r')
  if [[ -z "$sid" ]]; then echo "initialize HTTP $code, no Mcp-Session-Id"; return 1; fi
  code=$(command curl -s -o "$out" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $tok" -H "Mcp-Session-Id: $sid" -H 'Content-Type: application/json' -H "$ACCEPT" \
    -H "x-claude-code-session-id: $rid" \
    -d "{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"tools/call\",\"params\":{\"name\":\"$tool\",\"arguments\":{\"timezone\":\"UTC\"}}}" "$MCP")
  if [[ "$code" == 200 ]] && grep -q '"result"' "$out" && ! grep -q '"error"' "$out"; then echo "HTTP 200 $tool"; return 0; fi
  echo "HTTP $code $(head -c 160 "$out" | tr '\n\t' '  ')"; return 1
}
try_mcp_call() {
  local end=$((SECONDS + CHECK_TIMEOUT)) msg=""
  while (( SECONDS < end )); do
    if msg=$(mcp_call_once "$1" "$2" "$3" "$4"); then echo "$msg"; return 0; fi
    sleep 2
  done
  echo "${msg:-no answer}"; return 1
}
wait_audit_count() { # hash timeout
  local h=$1 end=$((SECONDS + $2)) n=0
  while (( SECONDS < end )); do
    n=$(ap9_ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.session.client'] = '$h' AND LogAttributes['ambit.kind'] = ''" || true)
    [[ "$n" =~ ^[0-9]+$ ]] || n=0
    (( n >= 1 )) && { echo "$n"; return 0; }
    sleep 2
  done
  echo "${n:-0}"; return 1
}
installed_expected() { # version
  helm list -n "$NS" -o json > "$W/helm-list.json" 2>/dev/null || { echo "helm list failed"; return 1; }
  python3 - "$W/helm-list.json" "$1" <<'PY'
import json, sys
d = json.load(open(sys.argv[1])); want = sys.argv[2]
by = {x["name"]: x for x in d}
for n in ("ambit", "ambit-crds"):
    r = by.get(n)
    if not r:
        sys.exit("%s is missing" % n)
    v = r.get("app_version") or ""
    c = r.get("chart") or ""
    if not v:
        prefix = n + "-"
        v = c[len(prefix):] if c.startswith(prefix) else ""
    if v != want:
        sys.exit("%s is version %s (%s), want %s" % (n, v, c, want))
print("ambit and ambit-crds at %s" % want)
PY
}
console_image_expected() { # image
  local img
  img=$(kubectl -n "$NS" get deploy ambit-console -o jsonpath='{.spec.template.spec.containers[0].image}' 2>/dev/null || true)
  if [[ "$img" == "$1" ]]; then echo "console image $img"; return 0; fi
  echo "console image '$img', want '$1'"; return 1
}
state_created_check() {
  local ok=true msg="" c
  kubectl -n "$NS" get "models.$G" mock-echo >/dev/null 2>&1 || { ok=false; msg="$msg model mock-echo missing;"; }
  kubectl -n "$NS" get "accessrules.$G" ml-research-mock eng-time >/dev/null 2>&1 || { ok=false; msg="$msg accessrule missing;"; }
  kubectl -n "$NS" wait "budgets.$G" rollback-budget --for=condition=Ready --timeout=5s >/dev/null 2>&1 || { ok=false; msg="$msg budget not Ready;"; }
  [[ "$SNAPSHOT" == *"time/get_current_time="* ]] || { ok=false; msg="$msg approved tools of time missing;"; }
  c=$(api GET "/api/agents/$AGENT"); [[ "$c" == 200 ]] || { ok=false; msg="$msg agent GET HTTP $c;"; }
  if [[ "$ok" == true ]]; then
    echo "Model mock-echo, AccessRules, Budget Ready, Server time with approved tools, Agent $AGENT with a key"
    return 0
  fi
  echo "$msg"; return 1
}

HASH_BEFORE_MODEL=""
CTRL_BEFORE=""
controller_check_detail() {
  python3 - "$RAW/controller-fields-check.json" <<'PYCONTROLLER'
import json, sys
try:
    d = json.load(open(sys.argv[1]))
    if d.get("restored"):
        print("%d objects, %d field paths: the controller owns them again" % (d.get("recorded_objects", 0), d.get("recorded_fields", 0)))
    else:
        print("%d objects, %d field paths recorded; missing: %s" % (d.get("recorded_objects", 0), d.get("recorded_fields", 0), "; ".join((d.get("missing") or [])[:3])))
except Exception as e:
    print("no controller fields check result: %s" % e)
PYCONTROLLER
}
conflict_in_log() {
  grep -Eqi 'conflict occurred while applying object|Apply failed with [0-9]+ conflicts|field conflict' "$1"
}
# helm_rollback_try NAME REVISION: tries the plain helm rollback first. Only on Helm 4, and only when the plain
# rollback fails with field conflicts, it retries the same rollback with --force-conflicts (taking a snapshot of the
# controller-owned fields right before the retry). Sets RO_PLAIN_RC, RO_FORCED_RC, RO_FINAL_RC and RO_FORCED_USED.
helm_rollback_try() {
  local name=$1 rev=$2
  local plain_log="$RAW/logs/helm-rollback-$name-plain.log" forced_log="$RAW/logs/helm-rollback-$name-forced.log"
  rm -f "$forced_log"
  RO_PLAIN_RC=0; RO_FORCED_RC=""; RO_FINAL_RC=0; RO_FORCED_USED=false
  helm rollback "$name" "$rev" -n "$NS" --wait --timeout "$HELM_TIMEOUT" > "$plain_log" 2>&1 || RO_PLAIN_RC=$?
  if [[ "$RO_PLAIN_RC" == 0 ]]; then
    RO_FINAL_RC=0
    return 0
  fi
  if [[ "$HELM_MAJOR" == 4 ]] && conflict_in_log "$plain_log"; then
    RO_FORCED_USED=true
    python3 test/ap9_report.py controller-fields --ns "$NS" --out "$RAW/controller-fields-before-forced-$name.json" >/dev/null 2>&1 || true
    CTRL_BEFORE="$RAW/controller-fields-before-forced-$name.json"
    RO_FORCED_RC=0
    helm rollback "$name" "$rev" -n "$NS" --wait --timeout "$HELM_TIMEOUT" --force-conflicts > "$forced_log" 2>&1 || RO_FORCED_RC=$?
    RO_FINAL_RC=$RO_FORCED_RC
    return "$RO_FINAL_RC"
  fi
  RO_FINAL_RC=$RO_PLAIN_RC
  return "$RO_FINAL_RC"
}

run_phase_checks() { # phase expected_version expected_image
  local phase=$1 expected_ver=$2 expected_img=$3
  local rid_model="rb${PREFIX}-${phase}-model" rid_mcp="rb${PREFIX}-${phase}-mcp" rid_agent="rb${PREFIX}-${phase}-agent"
  local hash_model hash_mcp detail tok nm mm cur old
  hash_model=$(ap9_sha16 "$rid_model"); hash_mcp=$(ap9_sha16 "$rid_mcp")
  echo "--- checks: $phase"
  if detail=$(try_model_call "$rid_model"); then record "$phase" model_call true "$detail"; else record "$phase" model_call false "$detail"; fi
  tok=$(token user01 || true)
  if [[ -z "$tok" ]]; then
    record "$phase" mcp_tool_call false "no Keycloak token for user01"
  elif detail=$(try_mcp_call "$tok" time_get_current_time "$rid_mcp" "$W/rb-mcp-$phase.json"); then
    record "$phase" mcp_tool_call true "$detail"
  else
    record "$phase" mcp_tool_call false "$detail"
  fi
  nm=$(wait_audit_count "$hash_model" "$CHECK_TIMEOUT") || true
  mm=$(wait_audit_count "$hash_mcp" "$CHECK_TIMEOUT") || true
  if [[ "$nm" =~ ^[0-9]+$ ]] && (( nm >= 1 )) && [[ "$mm" =~ ^[0-9]+$ ]] && (( mm >= 1 )); then
    record "$phase" audit_records_arrive true "model=$nm mcp=$mm"
  else
    record "$phase" audit_records_arrive false "model=${nm:-0} mcp=${mm:-0}"
  fi
  cur=$(approved_snapshot || true)
  if [[ "$cur" == "$SNAPSHOT" && -n "$cur" ]]; then
    record "$phase" approved_tools_unchanged true "$(grep -c '/.*=' <<<"$cur") approved tool pins unchanged; ToolsPinned unchanged"
  else
    record "$phase" approved_tools_unchanged false "changed: before [$(tr '\n' ';' <<<"$SNAPSHOT" | cut -c1-110)] now [$(tr '\n' ';' <<<"$cur" | cut -c1-110)]"
  fi
  if kubectl -n "$NS" wait "budgets.$G" rollback-budget --for=condition=Ready --timeout=5s >/dev/null 2>&1; then
    record "$phase" budget_ready true "Budget rollback-budget Ready"
  else
    record "$phase" budget_ready false "Budget rollback-budget not Ready"
  fi
  if detail=$(try_mcp_call "$AGENT_KEY" time_get_current_time "$rid_agent" "$W/rb-agent-$phase.json"); then
    record "$phase" agent_key_works true "$detail"
  else
    record "$phase" agent_key_works false "$detail"
  fi
  if detail=$(installed_expected "$expected_ver"); then record "$phase" installed_versions true "$detail"; else record "$phase" installed_versions false "$detail"; fi
  if detail=$(console_image_expected "$expected_img"); then record "$phase" console_image true "$detail"; else record "$phase" console_image false "$detail"; fi
  if [[ "$phase" == before_upgrade ]]; then
    if detail=$(state_created_check); then record "$phase" state_created true "$detail"; else record "$phase" state_created false "$detail"; fi
    HASH_BEFORE_MODEL=$hash_model
  fi
  if [[ "$phase" == after_rollback ]]; then
    local ctrl_ok=false ctrl_detail="" end_s=$((SECONDS + CHECK_TIMEOUT))
    if [[ -n "$CTRL_BEFORE" && -s "$CTRL_BEFORE" ]]; then
      while (( SECONDS < end_s )); do
        if python3 test/ap9_report.py controller-fields --ns "$NS" --out "$RAW/controller-fields-after.json" >/dev/null 2>&1 &&
          python3 test/ap9_report.py controller-fields-check --before "$CTRL_BEFORE" --after "$RAW/controller-fields-after.json" --out "$RAW/controller-fields-check.json" >/dev/null 2>&1 &&
          python3 -c 'import json,sys; sys.exit(0 if json.load(open(sys.argv[1]))["restored"] else 1)' "$RAW/controller-fields-check.json" 2>/dev/null; then
          ctrl_ok=true
          break
        fi
        sleep 2
      done
      ctrl_detail=$(controller_check_detail || true)
    else
      ctrl_detail="no controller fields snapshot was taken before the rollback"
    fi
    record "$phase" controller_fields_restored "$ctrl_ok" "$ctrl_detail"
    old=$(ap9_ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.session.client'] = '$HASH_BEFORE_MODEL' AND LogAttributes['ambit.kind'] = ''" || true)
    if [[ "$old" =~ ^[0-9]+$ ]] && (( old >= 1 )); then
      record "$phase" audit_records_survive true "pre-upgrade record still stored ($old)"
    else
      record "$phase" audit_records_survive false "pre-upgrade record missing (count ${old:-0})"
    fi
  fi
}

rev_of() {
  helm history "$1" -n "$NS" -o json 2>/dev/null | python3 -c 'import json,sys
try:
    h = json.load(sys.stdin)
    d = [x for x in h if x.get("status") == "deployed"]
    print(str(d[-1]["revision"]) if d else "")
except Exception:
    print("")'
}

# --- check before the upgrade
run_phase_checks before_upgrade "$PREVIOUS" "$PREVIOUS_IMAGE_REPO:$PREVIOUS_IMAGE_TAG"
PREV_AMBIT_REV=$(rev_of ambit)
PREV_CRDS_REV=$(rev_of ambit-crds)
[[ -n "$PREV_AMBIT_REV" && -n "$PREV_CRDS_REV" ]] || fail "could not read the previous revisions of ambit and ambit-crds"
echo "  previous revisions: ambit $PREV_AMBIT_REV, ambit-crds $PREV_CRDS_REV"

# --- upgrade to the candidate with the CLI
echo "=== ambit upgrade to candidate $CANDIDATE_VERSION (chart $CHART_VERSION, image $CANDIDATE_IMAGE)"
UP_START=$(ap9_epoch)
up_rc=0
"$AMBIT_BIN" --kubeconfig "$KUBECONFIG" --context "$CTX" upgrade --reuse-values -f "$W/candidate-image.yaml" --chart-dir "$AMBIT_CHART_DIR" --yes \
  > "$RAW/logs/ambit-upgrade.log" 2>&1 || up_rc=$?
UP_SECS=$(python3 -c 'import sys; print(round(float(sys.argv[2]) - float(sys.argv[1]), 1))' "$UP_START" "$(ap9_epoch)")
NEW_AMBIT_REV=$(rev_of ambit); NEW_CRDS_REV=$(rev_of ambit-crds)
rb1_rc=skipped; rb2_rc=skipped; RB_SECS=0
AMB_PLAIN_RC=skipped; AMB_FORCED_RC=""; AMB_FINAL_RC=skipped; AMB_FORCED_USED=false
CRDS_PLAIN_RC=skipped; CRDS_FORCED_RC=""; CRDS_FINAL_RC=skipped; CRDS_FORCED_USED=false
if [[ "$up_rc" == 0 || "$up_rc" == 3 ]]; then
  record after_upgrade upgrade_command true "ambit upgrade exit $up_rc in ${UP_SECS}s; attempts: ambit $PREV_AMBIT_REV->$NEW_AMBIT_REV ambit-crds $PREV_CRDS_REV->$NEW_CRDS_REV"
  ap9_wait_ready_all "$READY_TIMEOUT" || true
  run_phase_checks after_upgrade "$CHART_VERSION" "$CANDIDATE_IMAGE"
else
  record after_upgrade upgrade_command false "ambit upgrade exit $up_rc: $(tail -c 180 "$RAW/logs/ambit-upgrade.log" | tr '\n\t' '  ')"
  for c in model_call mcp_tool_call audit_records_arrive approved_tools_unchanged budget_ready agent_key_works installed_versions console_image; do
    record after_upgrade "$c" false "not run: ambit upgrade exited $up_rc"
  done
  echo "=== rollback skipped: ambit upgrade failed"
  for c in rollback_ambit rollback_ambit_crds model_call mcp_tool_call audit_records_arrive audit_records_survive controller_fields_restored approved_tools_unchanged budget_ready agent_key_works installed_versions console_image; do
    record after_rollback "$c" false "not run: ambit upgrade exited $up_rc"
  done
fi

# --- roll back: ambit first, then ambit-crds (reverse of the upgrade order). Plain rollback first; on Helm 4 with
# field conflicts, retry with --force-conflicts after recording the fields owned by the controller.
if [[ "$up_rc" == 0 || "$up_rc" == 3 ]]; then
  echo "=== rollback to previous release v$PREVIOUS: helm rollback ambit $PREV_AMBIT_REV, then ambit-crds $PREV_CRDS_REV"
  RB_START=$(ap9_epoch)
  python3 test/ap9_report.py controller-fields --ns "$NS" --out "$RAW/controller-fields-before.json" >/dev/null 2>&1 || true
  CTRL_BEFORE="$RAW/controller-fields-before.json"

  helm_rollback_try ambit "$PREV_AMBIT_REV" || true
  AMB_PLAIN_RC=$RO_PLAIN_RC; AMB_FORCED_RC=$RO_FORCED_RC; AMB_FINAL_RC=$RO_FINAL_RC; AMB_FORCED_USED=$RO_FORCED_USED
  rb1_rc=$AMB_FINAL_RC
  if [[ "$rb1_rc" == 0 ]]; then
    if [[ "$AMB_FORCED_USED" == true ]]; then
      record after_rollback rollback_ambit true "plain helm rollback exit $AMB_PLAIN_RC (field conflict); --force-conflicts retry exit 0"
    else
      record after_rollback rollback_ambit true "plain helm rollback exit 0"
    fi
  else
    if [[ "$AMB_FORCED_USED" == true ]]; then
      record after_rollback rollback_ambit false "plain helm rollback exit $AMB_PLAIN_RC (field conflict); --force-conflicts retry exit $AMB_FORCED_RC: $(tail -c 180 "$RAW/logs/helm-rollback-ambit-forced.log" | tr '\n\t' '  ')"
    else
      record after_rollback rollback_ambit false "plain helm rollback exit $AMB_PLAIN_RC: $(tail -c 180 "$RAW/logs/helm-rollback-ambit-plain.log" | tr '\n\t' '  ')"
    fi
  fi

  helm_rollback_try ambit-crds "$PREV_CRDS_REV" || true
  CRDS_PLAIN_RC=$RO_PLAIN_RC; CRDS_FORCED_RC=$RO_FORCED_RC; CRDS_FINAL_RC=$RO_FINAL_RC; CRDS_FORCED_USED=$RO_FORCED_USED
  rb2_rc=$CRDS_FINAL_RC
  if [[ "$rb2_rc" == 0 ]]; then
    if [[ "$CRDS_FORCED_USED" == true ]]; then
      record after_rollback rollback_ambit_crds true "plain helm rollback exit $CRDS_PLAIN_RC (field conflict); --force-conflicts retry exit 0"
    else
      record after_rollback rollback_ambit_crds true "plain helm rollback exit 0"
    fi
  else
    if [[ "$CRDS_FORCED_USED" == true ]]; then
      record after_rollback rollback_ambit_crds false "plain helm rollback exit $CRDS_PLAIN_RC (field conflict); --force-conflicts retry exit $CRDS_FORCED_RC: $(tail -c 180 "$RAW/logs/helm-rollback-ambit-crds-forced.log" | tr '\n\t' '  ')"
    else
      record after_rollback rollback_ambit_crds false "plain helm rollback exit $CRDS_PLAIN_RC: $(tail -c 180 "$RAW/logs/helm-rollback-ambit-crds-plain.log" | tr '\n\t' '  ')"
    fi
  fi
  RB_SECS=$(python3 -c 'import sys; print(round(float(sys.argv[2]) - float(sys.argv[1]), 1))' "$RB_START" "$(ap9_epoch)")
  ap9_wait_ready_all "$READY_TIMEOUT" || true
  run_phase_checks after_rollback "$PREVIOUS" "$PREVIOUS_IMAGE_REPO:$PREVIOUS_IMAGE_TAG"
fi
FINAL_AMBIT_REV=$(rev_of ambit); FINAL_CRDS_REV=$(rev_of ambit-crds)
if [[ "$rb1_rc" != 0 || "$rb2_rc" != 0 ]] && [[ "$up_rc" == 0 || "$up_rc" == 3 ]]; then
  echo "rollback did not complete cleanly: check the failed checks in $OUT/rollback.json; if a one-way change (CRD or table) blocks it, docs/upgrading.md must say so"
fi

# --- extra fields of rollback.json and the JSON itself
python3 - "$RAW/crd-compare.json" "$RAW/rollback-extra.json" "$PREV_AMBIT_REV" "$PREV_CRDS_REV" "$NEW_AMBIT_REV" "$NEW_CRDS_REV" "$FINAL_AMBIT_REV" "$FINAL_CRDS_REV" "$up_rc" "$UP_SECS" "$rb1_rc" "$rb2_rc" "$RB_SECS" "$CANDIDATE_VERSION" "$CANDIDATE_IMAGE" "$CHART_VERSION" "$HELM_VERSION_SHORT" "$HELM_MAJOR" "$AMB_PLAIN_RC" "$AMB_FORCED_RC" "$AMB_FORCED_USED" "$CRDS_PLAIN_RC" "$CRDS_FORCED_RC" "$CRDS_FORCED_USED" "$CTRL_BEFORE" "$RAW" "$OUT" <<'PYEXTRA'
import json, os, re, sys
(crdp, outp, prev_a, prev_c, new_a, new_c, fin_a, fin_c, up_rc, up_s, rb1, rb2, rb_s, cand_v, cand_img,
 chart_v, helm_short, helm_major, amb_plain, amb_forced, amb_used, crds_plain, crds_forced, crds_used,
 ctrl_before, raw_dir, out_dir) = sys.argv[1:28]
cc = json.load(open(crdp))

def num(x):
    return int(x) if str(x).lstrip("-").isdigit() else x

def parse_log(name, kind, rc):
    path = os.path.join(raw_dir, "logs", "helm-rollback-%s-%s.log" % (name, kind))
    text = ""
    if os.path.exists(path):
        try:
            text = open(path, errors="replace").read()
        except OSError:
            pass
    norm = text.replace("\\n", "\n").replace('\\"', '"').replace(" && ", "\n")
    managers = sorted(set(re.findall(r'conflicts? with "([^"]+)"', norm)))
    objects = sorted(set(re.findall(r'conflict occurred while applying object ([^ :]+)', norm)) |
                     set(re.findall(r'applying object ([^ :]+)', norm)))
    fields = sorted({line[2:].strip() for line in norm.splitlines() if line.startswith("- .")})
    err = ""
    if str(rc) != "0":
        lines = norm.splitlines()
        for line in lines:
            if line.startswith("Error:"):
                err = line
                break
        if not err:
            for line in lines:
                if line.startswith("level="):
                    err = line
                    break
        if not err and text.strip():
            err = text.strip().splitlines()[-1]
    return {
        "log_file": os.path.relpath(path, out_dir),
        "exit_code": num(rc),
        "field_conflicts": bool(managers or fields),
        "managers": managers,
        "objects": objects[:20],
        "fields": fields[:40],
        "error": err.strip()[:320],
    }

plain = {
    "ambit": parse_log("ambit", "plain", amb_plain),
    "ambit-crds": parse_log("ambit-crds", "plain", crds_plain),
}
forced = {
    "ambit": parse_log("ambit", "forced", amb_forced) if amb_used == "true" else None,
    "ambit-crds": parse_log("ambit-crds", "forced", crds_forced) if crds_used == "true" else None,
}
helm = {
    "version": helm_short,
    "major": int(helm_major) if str(helm_major).isdigit() else None,
    "plain": plain,
    "forced_retry": forced,
    "force_conflicts_needed": bool(amb_used == "true" or crds_used == "true"),
}
rollback_failed = (rb1 != "0" or rb2 != "0") and up_rc in ("0", "3")
one_way = None
if rollback_failed:
    one_way = "helm rollback did not complete (ambit exit %s, ambit-crds exit %s); check the failed checks and docs/upgrading.md for rollback notes of this release" % (rb1, rb2)
ctrl = {}
try:
    ctrl = json.load(open(os.path.join(raw_dir, "controller-fields-check.json")))
except Exception:
    pass
ctrl_fields = {
    "manager": "ambit-controller",
    "restored": bool(ctrl.get("restored")),
    "recorded_objects": ctrl.get("recorded_objects", 0),
    "recorded_fields": ctrl.get("recorded_fields", 0),
    "missing": (ctrl.get("missing") or [])[:20],
    "snapshot_file": os.path.relpath(ctrl_before, out_dir) if ctrl_before and os.path.exists(ctrl_before) else None,
    "after_file": os.path.relpath(os.path.join(raw_dir, "controller-fields-after.json"), out_dir) if os.path.exists(os.path.join(raw_dir, "controller-fields-after.json")) else None,
}
doc = {
    "rollback": {
        "order": ["ambit", "ambit-crds"],
        "previous_revisions": {"ambit": num(prev_a), "ambit-crds": num(prev_c)},
        "upgraded_revisions": {"ambit": num(new_a), "ambit-crds": num(new_c)},
        "final_revisions": {"ambit": num(fin_a), "ambit-crds": num(fin_c)},
        "dependency_crds_changed": cc["dependency_crds_changed"],
        "crd_chart_changed": cc["crd_chart_changed"],
        "crd_changed_files": cc["crd_changed_files"],
        "one_way_change": one_way,
        "helm": helm,
    },
    "controller_fields": ctrl_fields,
    "upgrade": {"exit_code": int(up_rc), "seconds": float(up_s), "chart_version": chart_v, "image": cand_img, "candidate_version": cand_v},
    "rollback_commands": {"exit_codes": {"ambit": num(rb1), "ambit-crds": num(rb2)}, "seconds": float(rb_s)},
}
json.dump(doc, open(outp, "w"), indent=2)
open(outp, "a").write("\n")
PYEXTRA
FINISHED_AT=$(ap9_now)
CANDIDATE_JSON=$(ap9_candidate_json "$CANDIDATE_VERSION" "$CANDIDATE_IMAGE")
PREVIOUS_JSON=$(AP9_PREV=$PREVIOUS python3 -c 'import json,os; print(json.dumps({"chart_version": os.environ["AP9_PREV"]}))')
python3 test/ap9_report.py meta --suite rollback --started "$STARTED" --finished "$FINISHED_AT" --previous "$PREVIOUS_JSON" --candidate "$CANDIDATE_JSON" \
  --set previous="$PREVIOUS" --set previous_image="$PREVIOUS_IMAGE_REPO:$PREVIOUS_IMAGE_TAG" --set candidate_image="$CANDIDATE_IMAGE" \
  --set candidate_version="$CANDIDATE_VERSION" --set chart_version="$CHART_VERSION" --set ambit_bin="$AMBIT_BIN" --set chart_dir="$AMBIT_CHART_DIR" \
  --set ready_timeout_seconds="$READY_TIMEOUT" --set check_timeout_seconds="$CHECK_TIMEOUT" --set helm_timeout="$HELM_TIMEOUT" --set out="$OUT" \
  --out "$RAW/meta.json"
python3 test/ap9_report.py rollback --checks "$RAW/checks.tsv" --meta "$RAW/meta.json" --extra "$RAW/rollback-extra.json" --out "$OUT/rollback.json"
python3 - "$OUT/rollback.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
print(f"rollback: pass={d['pass']} reason={d['reason']!r}")
for phase, p in d.get("phases", {}).items():
    print(f"  {phase}: passed={p['passed']} failed={p['failed_checks']}")
rb = d.get("rollback", {})
print(f"  revisions: {rb.get('previous_revisions')} -> {rb.get('upgraded_revisions')} -> {rb.get('final_revisions')}")
h = rb.get("helm", {})
print(f"  helm {h.get('version')}: plain ambit exit {(h.get('plain', {}).get('ambit') or {}).get('exit_code')}, "
      f"force_conflicts_needed={h.get('force_conflicts_needed')}")
cf = d.get("controller_fields", {})
print(f"  controller fields: restored={cf.get('restored')} ({cf.get('recorded_objects')} objects, {cf.get('recorded_fields')} field paths)")
PY
# shellcheck disable=SC2034
FINISHED=1
exit 0
