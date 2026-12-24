#!/usr/bin/env bash
# Rollback to the previous release (AP9, docs/performance.md). Runs on a fresh cluster with no Ambit release (the
# suite fails fast when one exists or when PREVIOUS is missing). Steps:
#   1. apply the previous release's dependency CRDs (crds.yaml of its GitHub release), install ambit-crds and ambit
#      from oci://ghcr.io/craftsman-apps/charts with helm at PREVIOUS;
#   2. create state: a Model (mock-echo), an AccessRule (model + MCP), a Budget, a Server with approved tools
#      (time, pinned on first read) and an Agent with a key; check a model call (a JSON-RPC error or a tool result
#      with isError is a failure), an MCP tool call, the agent key, the approved tools, the Budget and that audit
#      records arrive; take immutable reference snapshots of the previous release: the fields owned by the
#      ambit-controller field manager (including agentgatewaypolicy/ambit-access-log) and the live CRDs;
#   3. ambit upgrade to the candidate (dev CLI, --chart-dir AMBIT_CHART_DIR, --namespace, CANDIDATE_IMAGE loaded in
#      the kind node, values stored in the release kept): check the same;
#   4. roll back with helm rollback ambit <previous revision>, then helm rollback ambit-crds <previous revision>
#      (the reverse of the upgrade order: dependency CRDs, ambit-crds, ambit), wait for the workloads, check the same
#      again, that the controller owns the immutable previous-release fields again (with separate diagnostic
#      snapshots per attempt), that the live CRDs are compatible with the previous release (description-only changes
#      such as ToolHive 0.80.0 are compatible; missing or structurally changed CRDs are not), that otel_logs is
#      readable, and that the pre-upgrade audit record is still stored. Each rollback runs helm rollback client-side
#      on Helm 4 (--server-side=false): the three-way merge from the current release manifest to the previous one
#      removes fields the new chart added and the client-side CLI owns (a server-side rollback with --force-conflicts
#      leaves those fields, such as the 0.9.0 Dex sidecar container, so the previous pods do not start). On Helm 3
#      the invalid ownership metadata error on the controller-written access-log policy runs the documented
#      controller steps (stop the controller, wait for its pod, delete the policy) and retries the plain rollback;
#      the same steps run when Helm reports that error on Helm 4. Every controller step is checked: a failed scale,
#      wait or delete aborts before the next step, delete or retry. The live CRDs are compared with
#      the previous-release snapshot and the expected CRDs (dependency CRDs in crds.yaml plus the ambit-crds chart);
#      a failed or empty snapshot is invalid, never an empty baseline. otel_logs readability is retried up to
#      CHECK_TIMEOUT: a missing table/column is a confirmed incompatibility, a timeout/connection failure is
#      inconclusive. Each check has result passed/failed/skipped/inconclusive; only a completed failed check that
#      finds a specific incompatibility (CRD compatibility or an otel_logs table/column error) sets one_way_change;
#      skipped and inconclusive checks fail the suite without setting it. docs/upgrading.md must describe a one-way
#      change. The MCP probe requires curl exit 0 and a complete JSON-RPC 2.0 tool result for id 3 (JSON or SSE).
# Every check is one row phase/check/result/detail in $OUT/raw/rollback/checks.tsv (result true, false, skipped or
# inconclusive; before_upgrade, after_upgrade, after_rollback). Mock model only: OPENROUTER_KEY_FILE=/nonexistent.
# Settings (environment): PREVIOUS (required, also the first argument; e.g. 0.8.2),
#   CANDIDATE_IMAGE (ambit-console:dev; built and loaded in the kind node), CANDIDATE_VERSION (charts/ambit/Chart.yaml
#   version), AMBIT_BIN (bin/ambit; built with -tags dev when missing), AMBIT_CHART_DIR (charts; packed dependencies
#   needed), PREVIOUS_IMAGE_REPO (ghcr.io/craftsman-apps/ambit-console), PREVIOUS_IMAGE_TAG (PREVIOUS), READY_TIMEOUT
#   (300 s), CHECK_TIMEOUT (120 s), HELM_TIMEOUT (10m), ALLOW_DUPLICATES (1), UPGRADE_BEFORE (60 s),
#   UPGRADE_AFTER (60 s), UPGRADE_RATE (25 per path), CONSOLE_INTERVAL (10 s), JWT_REFRESH_SECONDS (60 s),
#   DRAIN_TIMEOUT (120 s), DRAIN_STABLE (35 s), EXTRAS_STABLE (90 s), EXTRAS_TIMEOUT (DRAIN_TIMEOUT+60),
#   MATCH_WINDOW_PAD_SECONDS (600 s), WHOAMI_IMAGE (ambit-whoami:dev), OUT ($PWD/results, created when missing). NS must be
#   ambit-system (the test manifests name it); the script checks that its kubeconfig names a local kind cluster.
# Results: $OUT/rollback.json (raw in $OUT/raw/rollback/). Common top-level fields: suite, pass, reason, previous
# {chart_version}, candidate {chart_version,commit,image}, settings, machine {hostname,runner,os,kernel,arch,
# cpu_model,cpu_cores,memory_bytes,kind_version,kubernetes_version}, started, finished. Suite fields: phases{phase:
# {passed,failed_checks,skipped_checks,inconclusive_checks}}, checks[]{phase,check,passed,result,detail},
# rollback{order,previous_revisions,upgraded_revisions,
# final_revisions,dependency_crds_changed,crd_chart_changed,crd_changed_files,one_way_change,helm{version,major,plain
# {ambit,ambit-crds}{exit_code,outcome,field_conflicts,managers,objects,fields,conflicts,error,log_file},
# controller_steps{ambit,ambit-crds}{attempted,log_file},plain_retry{... or null},forced_retry{ambit,ambit-crds:
# null or {attempted,exit_code,outcome,error,log_file}},force_conflicts_attempted,force_conflicts_needed,
# failure_reasons}}, controller_fields{manager,restored,recorded_objects,recorded_fields,missing,snapshot_file,
# after_file,diagnostic_snapshots}, upgrade{exit_code,seconds,chart_version,image,candidate_version},
# rollback_commands{exit_codes,seconds}, upgrade_audit{measured,pass,reason,previous_version,candidate_version,
# started,ended,upgrade_started,upgrade_ready,calls_sent,answered,not_answered,statuses,by_path,records_stored,
# records_distinct,missing_records,lost_records,not_connected_requests,not_connected_without_record,unanswered_requests,
# unanswered_without_record,duplicate_records,duplicate_hashes,allow_duplicates,duplicate_rule,duplicate_ok,count_confirmed,
# lost_by_part,not_restarted,parts,mcp_sessions,lost_records_list,skipped_limit,audit_gap_records,audit_gap_ok,store_away_gap_records}.
# parts records before/after pod UID and container start, stop/ready times and before/during/after calls for
# gateway, guard, collector, console and clickhouse. A part whose pod template changed must restart, and a part whose
# template did not change must not (it passes and is listed in not_restarted); a template that was not read fails. The
# guard and the console run the release's image: their templates must change. Every part must be ready when it is read
# after the upgrade. Guard matches per ambit.call_id (cut calls are listed
# as not verified). A console record belongs to the request whose time span contains it, after the clock difference
# measured once against ClickHouse; only a 401 requires one. Each lost record lists part/path/time/restarted part; a failed upgrade still writes the
# counts with measured=false. The upgrade audit runs the restart suite's
# load tool at UPGRADE_RATE per path from UPGRADE_BEFORE seconds before ambit upgrade until UPGRADE_AFTER seconds after all
# workloads are ready, then counts with the same block queries (lost_records must be 0; a request with result 0, nothing
# written to a connection, is counted in not_connected_requests and not lost; a request with result -1, written with no
# HTTP answer, without a record counts as lost in unanswered_without_record; duplicates follow ALLOW_DUPLICATES; an
# audit-gap record fails except store-away; guard masking and console refusal records of the old release are shown in
# lost_by_part). Mandatory checks per phase are required by the writer; after_rollback
# includes rollback_ambit, rollback_ambit_crds, controller_fields_restored,
# dependency_crds_compatible_with_previous, audit_store_readable and audit_records_survive.
# pass is true when every check of all three phases passed. Exit code: 0 when the suite ran and wrote its JSON, even
# when pass is false; non-zero when it could not run (setup error) or could not write the JSON.
# Run as one locked unit on a quiet, fresh cluster:
#   lockf -k /tmp/ambit-kind.lock env BASE=http://console.localtest.me:19082 PREVIOUS=0.8.2 CANDIDATE_IMAGE=ambit-console:ap9 test/rollback.sh
set -euo pipefail
cd "$(dirname "$0")/.."
# Resolve OUT and remove an old verdict before any validation can exit (a failed run never leaves an old report).
out_early=${OUT:-$PWD/results}
if ! mkdir -p "$out_early"; then echo "FAIL rollback.sh: cannot create OUT=$out_early" >&2; exit 2; fi
out_early=$(cd "$out_early" && pwd)
rm -f "$out_early/rollback.json"
export OUT=$out_early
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
# shellcheck disable=SC1091
source test/lib.sh
# shellcheck disable=SC1091
source test/lib-ap9.sh
ap9_require_kind_cluster
[[ "$NS" == ambit-system ]] || fail "rollback.sh needs namespace ambit-system (the test manifests name it), not $NS"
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
ALLOW_DUPLICATES=${ALLOW_DUPLICATES:-1}
UPGRADE_BEFORE=${UPGRADE_BEFORE:-60}
UPGRADE_AFTER=${UPGRADE_AFTER:-60}
UPGRADE_RATE=${UPGRADE_RATE:-25}
CONSOLE_INTERVAL=${CONSOLE_INTERVAL:-10}
JWT_REFRESH_SECONDS=${JWT_REFRESH_SECONDS:-60}
DRAIN_TIMEOUT=${DRAIN_TIMEOUT:-120}
DRAIN_STABLE=${DRAIN_STABLE:-35}
EXTRAS_STABLE=${EXTRAS_STABLE:-90}
EXTRAS_TIMEOUT=${EXTRAS_TIMEOUT:-$((DRAIN_TIMEOUT + 60))}
MATCH_WINDOW_PAD_SECONDS=${MATCH_WINDOW_PAD_SECONDS:-600}
WHOAMI_IMAGE=${WHOAMI_IMAGE:-ambit-whoami:dev}
CHART_VERSION=$(sed -n 's/^version:[[:space:]]*//p' "$AMBIT_CHART_DIR/ambit/Chart.yaml" | head -1)
HELM_VERSION_SHORT=$(helm version --short 2>/dev/null || true)
HELM_MAJOR=$(printf '%s' "$HELM_VERSION_SHORT" | sed -E 's/^v?([0-9]+).*/\1/')
[[ "$HELM_MAJOR" =~ ^[0-9]+$ ]] || HELM_MAJOR=""
for v in READY_TIMEOUT CHECK_TIMEOUT UPGRADE_BEFORE UPGRADE_AFTER CONSOLE_INTERVAL JWT_REFRESH_SECONDS DRAIN_TIMEOUT DRAIN_STABLE EXTRAS_STABLE MATCH_WINDOW_PAD_SECONDS; do
  [[ "${!v}" =~ ^[0-9]+$ ]] || fail "$v must be a whole number of seconds"
done
[[ "$UPGRADE_RATE" =~ ^[1-9][0-9]*$ ]] || fail "UPGRADE_RATE must be a positive whole number"
case "$ALLOW_DUPLICATES" in 0|1) ;; *) fail "ALLOW_DUPLICATES must be 0 or 1";; esac
if [[ ! "$EXTRAS_TIMEOUT" =~ ^[0-9]+$ ]] || (( EXTRAS_TIMEOUT <= 0 )); then fail "EXTRAS_TIMEOUT must be a positive whole number of seconds"; fi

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
if ! docker exec "$node" crictl inspecti "$WHOAMI_IMAGE" >/dev/null 2>&1; then
  fail "WHOAMI_IMAGE $WHOAMI_IMAGE is not loaded in the kind node $node; the upgrade audit loads crm_get_rows through the guard (make image builds and loads it)"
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
# The expected CRD names of the previous release: the dependency CRDs in crds.yaml plus the CRDs of the ambit-crds
# chart. Both the previous-release snapshot and the after-rollback snapshot must contain all of them.
AP9_PREV=$PREVIOUS python3 - "$W/crds-prev.yaml" "$W/prev-crds-chart/ambit-crds" "$RAW/expected-crds.txt" <<'PYEXPECTED'
import glob, json, os, re, sys
bundle, chart, out = sys.argv[1:4]
names = set()


def yaml_crd_name(text):
    if not re.search(r"(?m)^kind:\s*CustomResourceDefinition\s*$", text):
        return None
    m = re.search(r"(?m)^metadata:\s*\n(?:[ \t]+.*\n)*?[ \t]+name:\s*([^\s#]+)", text)
    return m.group(1).strip("'\"") if m else None


for doc in re.split(r"(?m)^---\s*$", open(bundle, encoding="utf-8").read()):
    s = doc.strip()
    if not s:
        continue
    s = "\n".join(line for line in s.splitlines() if not line.strip().startswith("#")).strip()
    if not s:
        continue
    if s.startswith("{"):
        try:
            obj = json.loads(s)
        except ValueError:
            continue
        for item in (obj if isinstance(obj, list) else [obj]):
            if isinstance(item, dict) and item.get("kind") == "CustomResourceDefinition":
                n = (item.get("metadata") or {}).get("name")
                if n:
                    names.add(n)
    else:
        n = yaml_crd_name(s)
        if n:
            names.add(n)
for f in glob.glob(os.path.join(chart, "templates", "**", "*.yaml"), recursive=True):
    n = yaml_crd_name(open(f, encoding="utf-8").read())
    if n:
        names.add(n)
if not names:
    sys.exit("no expected CRD names found in %s and %s" % (bundle, chart))
open(out, "w").write("\n".join(sorted(names)) + "\n")
print("  expected CRDs of v%s: %d" % (os.environ.get("AP9_PREV", ""), len(names)))
PYEXPECTED
[[ -s "$RAW/expected-crds.txt" ]] || fail "could not list the expected CRDs of the previous release"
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
sed "s#image: ambit-whoami:dev#image: $WHOAMI_IMAGE#" test/protection/objects.yaml | kubectl -n "$NS" apply -f - >/dev/null
kubectl -n "$NS" rollout status deploy/crm --timeout=240s >/dev/null || fail "crm (ambit-whoami) did not become Ready"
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
kubectl -n "$NS" wait servers.ambitproject.dev crm --for=condition=ToolsPinned --timeout=180s >/dev/null || fail "tools of Server crm not pinned"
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
  local rid=$1 code rc
  code=$(command curl -s -o "$W/rb-model" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $MODEL_KEY" -H 'Content-Type: application/json' \
    -H "x-claude-code-session-id: $rid" -d '{"model":"mock/echo","messages":[{"role":"user","content":"rollback check"}]}' "$MODEL_GW" 2>/dev/null); rc=$?
  if (( rc != 0 )); then echo "curl exit $rc (HTTP ${code:-none})"; return 1; fi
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
  local tok=$1 tool=$2 rid=$3 out=$4 code rc sid hdr="$W/rb-mcp-h"
  code=$(command curl -s -D "$hdr" -o /dev/null -w '%{http_code}' --max-time 30 -H "Authorization: Bearer $tok" -H 'Content-Type: application/json' -H "$ACCEPT" \
    -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"rollback","version":"1"}}}' "$MCP" 2>/dev/null); rc=$?
  if (( rc != 0 )); then echo "initialize curl exit $rc (HTTP ${code:-none})"; return 1; fi
  sid=$(awk 'tolower($1)=="mcp-session-id:"{print $2}' "$hdr" | tr -d '\r')
  if [[ -z "$sid" ]]; then echo "initialize HTTP $code, no Mcp-Session-Id"; return 1; fi
  code=$(command curl -s -o "$out" -w '%{http_code}' --max-time 60 -H "Authorization: Bearer $tok" -H "Mcp-Session-Id: $sid" -H 'Content-Type: application/json' -H "$ACCEPT" \
    -H "x-claude-code-session-id: $rid" \
    -d "{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"tools/call\",\"params\":{\"name\":\"$tool\",\"arguments\":{\"timezone\":\"UTC\"}}}" "$MCP" 2>/dev/null); rc=$?
  if (( rc != 0 )); then echo "tools/call curl exit $rc (HTTP ${code:-none})"; return 1; fi
  if [[ "$code" == 200 ]]; then
    if detail=$(python3 test/ap9_report.py mcp-check --file "$out" --id 3 2>&1); then echo "HTTP 200 $tool"; return 0; fi
    echo "HTTP $code $detail"; return 1
  fi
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
trap 'rc=$?; upgrade_load_cleanup; on_exit $rc' EXIT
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
CTRL_BASELINE=""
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
    local ctrl_ok=false ctrl_detail="" ctrl_checked=false end_s=$((SECONDS + CHECK_TIMEOUT))
    if [[ -n "$CTRL_BASELINE" && -s "$CTRL_BASELINE" ]] &&
      python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); sys.exit(0 if not d.get("missing_required") and not d.get("errors") else 1)' "$CTRL_BASELINE" 2>/dev/null; then
      while (( SECONDS < end_s )); do
        if snapshot_controller_fields "$RAW/controller-fields-after.json" &&
          [[ -s "$RAW/controller-fields-after.json" ]] &&
          python3 test/ap9_report.py controller-fields-check --before "$CTRL_BASELINE" --after "$RAW/controller-fields-after.json" --out "$RAW/controller-fields-check.json" >/dev/null 2>&1 &&
          [[ -s "$RAW/controller-fields-check.json" ]]; then
          ctrl_checked=true
          ctrl_detail=$(controller_check_detail || true)
          if python3 -c 'import json,sys; sys.exit(0 if json.load(open(sys.argv[1]))["restored"] else 1)' "$RAW/controller-fields-check.json" 2>/dev/null; then
            ctrl_ok=true
            break
          fi
        fi
        sleep 2
      done
      if [[ $ctrl_checked == true ]]; then
        record "$phase" controller_fields_restored "$ctrl_ok" "$ctrl_detail"
      else
        record "$phase" controller_fields_restored inconclusive "the controller fields snapshot/check did not complete; $ctrl_detail"
      fi
    else
      record "$phase" controller_fields_restored inconclusive "no valid immutable controller fields snapshot was taken on the previous release"
    fi
    # Compare the live CRDs with the previous-release snapshot and the expected CRDs (previous dependency CRDs and
    # ambit-crds chart). A failed snapshot/check is inconclusive, not a confirmed incompatibility.
    python3 test/ap9_report.py crds-snapshot --out "$RAW/crds-after.json" >/dev/null 2>&1 || true
    crd_check_rc=0
    python3 test/ap9_report.py crds-check --before "$RAW/crds-previous.json" --after "$RAW/crds-after.json" --expected "$RAW/expected-crds.txt" --out "$RAW/crds-check.json" >/dev/null 2>&1 || crd_check_rc=$?
    if [[ -s "$RAW/crds-check.json" ]]; then
      crd_state=$(python3 - "$RAW/crds-check.json" <<'PYCRDS'
import json, sys
try:
    d = json.load(open(sys.argv[1]))
except Exception as e:
    print("invalid " + str(e))
    sys.exit(0)
if not d.get("valid"):
    print("invalid " + "; ".join((d.get("errors") or [])[:3]))
elif d.get("compatible"):
    parts = ["%d CRDs" % d.get("after_count", 0)]
    text_only = [x for x in d.get("changed", []) if x not in d.get("structural_changes", []) and x not in d.get("optional_additions", [])]
    if text_only:
        parts.append("description/text-only changes: " + ",".join(text_only))
    if d.get("optional_additions"):
        parts.append("added optional fields: " + ",".join(d["optional_additions"]))
    if d.get("extra"):
        parts.append("extra CRDs: " + ",".join(d["extra"]))
    print("compatible live CRDs are compatible with the previous release (" + "; ".join(parts) + ")")
else:
    print("incompatible CRDs are incompatible with the previous release: structural changes=%s missing=%s extra=%s" % (
        ",".join(d.get("structural_changes", [])) or "-", ",".join(d.get("missing", [])) or "-",
        ",".join(d.get("extra", [])) or "-"))
PYCRDS
)
      case "$crd_state" in
        "compatible "*) record "$phase" dependency_crds_compatible_with_previous true "${crd_state#compatible }" ;;
        "incompatible "*) record "$phase" dependency_crds_compatible_with_previous false "${crd_state#incompatible }" ;;
        *) record "$phase" dependency_crds_compatible_with_previous inconclusive "CRD check did not complete: ${crd_state#invalid }" ;;
      esac
    else
      record "$phase" dependency_crds_compatible_with_previous inconclusive "CRD check produced no result (exit $crd_check_rc)"
    fi
    # otel_logs readability: retry transient query failures up to CHECK_TIMEOUT; a missing table/column is a confirmed
    # incompatibility (one-way change), a timeout/connection failure is only inconclusive.
    local audit_ok=false audit_out="" audit_err="" audit_end=$((SECONDS + CHECK_TIMEOUT)) audit_rc
    audit_end=$((SECONDS + CHECK_TIMEOUT))
    while (( SECONDS < audit_end )); do
      # shellcheck disable=SC2016
      audit_out=$(kubectl -n "$NS" exec statefulset/ambit-clickhouse -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "SELECT count() FROM otel.otel_logs"' 2>"$W/ch.err" | tr -d '\r'); audit_rc=$?
      if (( audit_rc == 0 )) && [[ "$audit_out" =~ ^[0-9]+$ ]]; then audit_ok=true; break; fi
      sleep 2
    done
    if [[ $audit_ok == true ]]; then
      record "$phase" audit_store_readable true "otel_logs readable ($audit_out rows)"
    else
      audit_err=$(tail -c 300 "$W/ch.err" 2>/dev/null | tr '\n\t' '  ')
      audit_kind=$(python3 - "$audit_err" <<'PYCH'
import re, sys
e = sys.argv[1]
if re.search(r"(?i)(Code:\s*(16|47|53|60|81)\.|table .* does not exist|unknown table|missing columns|no such column|database .* does not exist)", e):
    print("incompatible")
else:
    print("inconclusive")
PYCH
)
      if [[ "$audit_kind" == incompatible ]]; then
        record "$phase" audit_store_readable false "otel_logs query failed with a table/column error: ${audit_err:-no error text}"
      else
        record "$phase" audit_store_readable inconclusive "otel_logs query failed after ${CHECK_TIMEOUT}s (transient): ${audit_err:-no error text}"
      fi
    fi
    old=$(ap9_ch "SELECT count() FROM otel.otel_logs WHERE LogAttributes['ambit.session.client'] = '$HASH_BEFORE_MODEL' AND LogAttributes['ambit.kind'] = ''" 2>/dev/null || true)
    if [[ "$old" =~ ^[0-9]+$ ]] && (( old >= 1 )); then
      record "$phase" audit_records_survive true "pre-upgrade record still stored ($old)"
    elif [[ "$old" =~ ^[0-9]+$ ]]; then
      record "$phase" audit_records_survive false "pre-upgrade record missing (count $old)"
    else
      record "$phase" audit_records_survive inconclusive "pre-upgrade record query failed after rollback"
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

# --- immutable reference snapshots of the previous release, before the upgrade: the controller-owned fields and
# the CRDs. They are never replaced by a later attempt; the after-rollback checks compare against them.
for _ in $(seq 1 30); do
  snapshot_controller_fields "$RAW/controller-fields-previous.json"
  if python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); sys.exit(0 if not d.get("missing_required") and not d.get("errors") else 1)' "$RAW/controller-fields-previous.json" 2>/dev/null; then break; fi
  sleep 2
done
CTRL_BASELINE="$RAW/controller-fields-previous.json"
python3 test/ap9_report.py crds-snapshot --out "$RAW/crds-previous.json" >/dev/null 2>&1 || true

# --- start the upgrade audit load at least UPGRADE_BEFORE seconds before the upgrade
CGO_ENABLED=0 go build -o "$W/load" ./test/load || fail "could not build the load tool for the upgrade audit"
printf '{"model":"mock/echo","messages":[{"role":"user","content":"upgrade audit load"}]}\n' > "$W/upgrade-llm.json"
printf '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"crm_get_rows","arguments":{"n":50}}}\n' > "$W/upgrade-mcp.json"
UPGRADE_AUDIT_STARTED=$(ap9_now)
UPGRADE_AUDIT_STARTED_SQL=$(upgrade_time_sql)
UPGRADE_STARTED_AT=""
UPGRADE_READY_AT=""
UPGRADE_LOAD_OK=1
upgrade_clock_measure
upgrade_load_start "rb${PREFIX}-upgrade" || UPGRADE_LOAD_OK=0
UPGRADE_LOAD_EPOCH=$(ap9_epoch) # after the MCP session and the load processes are up
if [[ "$UPGRADE_LOAD_OK" == 1 ]]; then
  UPGRADE_CMD_EARLIEST=$(python3 -c 'import sys; print(round(float(sys.argv[1])+float(sys.argv[2]),3))' "$UPGRADE_LOAD_EPOCH" "$UPGRADE_BEFORE")
  upgrade_wait_until "$UPGRADE_CMD_EARLIEST"
else
  echo "  upgrade audit: load did not start; the upgrade audit will be not measured" >&2
fi
rm -f "$RAW/upgrade-parts-before.tsv" "$RAW/upgrade-parts-after.tsv"
upgrade_parts_snapshot "$RAW/upgrade-parts-before.tsv"
upgrade_templates_snapshot "$RAW/upgrade-templates-before.tsv"
upgrade_parts_watch_start

# --- upgrade to the candidate with the CLI
echo "=== ambit upgrade to candidate $CANDIDATE_VERSION (chart $CHART_VERSION, image $CANDIDATE_IMAGE)"
UPGRADE_STARTED_AT=$(ap9_now)
UP_START=$(ap9_epoch)
up_rc=0
"$AMBIT_BIN" --kubeconfig "$KUBECONFIG" --context "$CTX" --namespace "$NS" upgrade --reuse-values -f "$W/candidate-image.yaml" --chart-dir "$AMBIT_CHART_DIR" --yes \
  > "$RAW/logs/ambit-upgrade.log" 2>&1 || up_rc=$?
UP_SECS=$(python3 -c 'import sys; print(round(float(sys.argv[2]) - float(sys.argv[1]), 1))' "$UP_START" "$(ap9_epoch)")
NEW_AMBIT_REV=$(rev_of ambit); NEW_CRDS_REV=$(rev_of ambit-crds)
rb1_rc=skipped; rb2_rc=skipped; RB_SECS=0
AMB_PLAIN_RC=skipped; AMB_PLAIN2_RC=""; AMB_CONTROLLER_STEPS=false; AMB_FORCED_ATTEMPTED=false; AMB_FORCED_RC=""; AMB_FINAL_RC=skipped; AMB_FAIL_REASON=""
CRDS_PLAIN_RC=skipped; CRDS_PLAIN2_RC=""; CRDS_CONTROLLER_STEPS=false; CRDS_FORCED_ATTEMPTED=false; CRDS_FORCED_RC=""; CRDS_FINAL_RC=skipped; CRDS_FAIL_REASON=""
if [[ "$up_rc" == 0 || "$up_rc" == 3 ]]; then
  record after_upgrade upgrade_command true "ambit upgrade exit $up_rc in ${UP_SECS}s; attempts: ambit $PREV_AMBIT_REV->$NEW_AMBIT_REV ambit-crds $PREV_CRDS_REV->$NEW_CRDS_REV"
  UPGRADE_NOT_READY=""
  ap9_wait_ready_all "$READY_TIMEOUT" || UPGRADE_NOT_READY="workloads were not ready within ${READY_TIMEOUT}s after ambit upgrade"
  upgrade_parts_settled "$READY_TIMEOUT" || UPGRADE_NOT_READY=${UPGRADE_NOT_READY:-"old pods were not gone within ${READY_TIMEOUT}s after ambit upgrade"}
  UPGRADE_READY_EPOCH=$(ap9_epoch)
  UPGRADE_READY_AT=$(ap9_now)
  upgrade_parts_snapshot "$RAW/upgrade-parts-after.tsv"
  upgrade_templates_snapshot "$RAW/upgrade-templates-after.tsv"
  upgrade_parts_watch_stop
  cat "$RAW/upgrade-parts-after.tsv" >> "$RAW/upgrade-parts-samples.tsv" || true
  run_phase_checks after_upgrade "$CHART_VERSION" "$CANDIDATE_IMAGE"
  UPGRADE_AFTER_UNTIL=$(python3 -c 'import sys; print(round(float(sys.argv[1])+float(sys.argv[2]),3))' "$UPGRADE_READY_EPOCH" "$UPGRADE_AFTER")
  upgrade_wait_until "$UPGRADE_AFTER_UNTIL"
  if upgrade_load_stop; then UPGRADE_LOAD_STOPPED=1; else UPGRADE_LOAD_STOPPED=0; fi
  upgrade_audit_collect "$UPGRADE_LOAD_STOPPED" "$UPGRADE_NOT_READY"
else
  record after_upgrade upgrade_command false "ambit upgrade exit $up_rc: $(tail -c 180 "$RAW/logs/ambit-upgrade.log" | tr '\n\t' '  ')"
  for c in model_call mcp_tool_call audit_records_arrive approved_tools_unchanged budget_ready agent_key_works installed_versions console_image; do
    record after_upgrade "$c" skipped "not run: ambit upgrade exited $up_rc"
  done
  echo "=== rollback skipped: ambit upgrade failed"
  for c in rollback_ambit rollback_ambit_crds model_call mcp_tool_call audit_records_arrive audit_records_survive controller_fields_restored dependency_crds_compatible_with_previous audit_store_readable approved_tools_unchanged budget_ready agent_key_works installed_versions console_image; do
    record after_rollback "$c" skipped "not run: ambit upgrade exited $up_rc"
  done
  upgrade_parts_snapshot "$RAW/upgrade-parts-after.tsv"
  upgrade_templates_snapshot "$RAW/upgrade-templates-after.tsv"
  upgrade_parts_watch_stop
  if upgrade_load_stop; then UPGRADE_LOAD_STOPPED=1; else UPGRADE_LOAD_STOPPED=0; fi
  UPGRADE_AUDIT_ENDED=$(ap9_now)
  upgrade_audit_collect "$UPGRADE_LOAD_STOPPED" "ambit upgrade exited $up_rc"
fi

# --- roll back: ambit first, then ambit-crds (reverse of the upgrade order). Client-side on Helm 4; an invalid
# ownership metadata error on the controller-written access-log policy runs the documented controller steps and
# retries. The immutable previous-release controller fields are checked after the rollback.
if [[ "$up_rc" == 0 || "$up_rc" == 3 ]]; then
  echo "=== rollback to previous release v$PREVIOUS: helm rollback ambit $PREV_AMBIT_REV, then ambit-crds $PREV_CRDS_REV"
  RB_START=$(ap9_epoch)

  helm_rollback_try ambit "$PREV_AMBIT_REV" || true
  AMB_PLAIN_RC=$RO_PLAIN_RC; AMB_PLAIN2_RC=$RO_PLAIN2_RC; AMB_CONTROLLER_STEPS=$RO_CONTROLLER_STEPS
  AMB_FORCED_ATTEMPTED=$RO_FORCED_ATTEMPTED; AMB_FORCED_RC=$RO_FORCED_RC; AMB_FINAL_RC=$RO_FINAL_RC; AMB_FAIL_REASON=$RO_FAIL_REASON
  rb1_rc=$AMB_FINAL_RC
  if [[ "$rb1_rc" == 0 ]]; then
    if [[ "$AMB_FORCED_ATTEMPTED" == true ]]; then
      record after_rollback rollback_ambit true "plain helm rollback exit $AMB_PLAIN_RC (field conflict); --force-conflicts retry exit 0"
    elif [[ "$AMB_CONTROLLER_STEPS" == true ]]; then
      record after_rollback rollback_ambit true "plain helm rollback exit $AMB_PLAIN_RC (controller policy conflict); controller steps; plain retry exit $AMB_PLAIN2_RC"
    else
      record after_rollback rollback_ambit true "plain helm rollback exit 0"
    fi
  else
    if [[ "$AMB_FORCED_ATTEMPTED" == true ]]; then
      record after_rollback rollback_ambit false "plain helm rollback exit $AMB_PLAIN_RC (field conflict); --force-conflicts retry exit $AMB_FORCED_RC: $(tail -c 180 "$RAW/logs/helm-rollback-ambit-forced.log" | tr '\n\t' '  ')"
    else
      record after_rollback rollback_ambit false "plain helm rollback exit $AMB_PLAIN_RC: ${AMB_FAIL_REASON:-field conflicts}; $(tail -c 160 "$RAW/logs/helm-rollback-ambit-plain.log" | tr '\n\t' '  ')"
    fi
  fi

  helm_rollback_try ambit-crds "$PREV_CRDS_REV" || true
  CRDS_PLAIN_RC=$RO_PLAIN_RC; CRDS_PLAIN2_RC=$RO_PLAIN2_RC; CRDS_CONTROLLER_STEPS=$RO_CONTROLLER_STEPS
  CRDS_FORCED_ATTEMPTED=$RO_FORCED_ATTEMPTED; CRDS_FORCED_RC=$RO_FORCED_RC; CRDS_FINAL_RC=$RO_FINAL_RC; CRDS_FAIL_REASON=$RO_FAIL_REASON
  rb2_rc=$CRDS_FINAL_RC
  if [[ "$rb2_rc" == 0 ]]; then
    if [[ "$CRDS_FORCED_ATTEMPTED" == true ]]; then
      record after_rollback rollback_ambit_crds true "plain helm rollback exit $CRDS_PLAIN_RC (field conflict); --force-conflicts retry exit 0"
    elif [[ "$CRDS_CONTROLLER_STEPS" == true ]]; then
      record after_rollback rollback_ambit_crds true "plain helm rollback exit $CRDS_PLAIN_RC (controller policy conflict); controller steps; plain retry exit $CRDS_PLAIN2_RC"
    else
      record after_rollback rollback_ambit_crds true "plain helm rollback exit 0"
    fi
  else
    if [[ "$CRDS_FORCED_ATTEMPTED" == true ]]; then
      record after_rollback rollback_ambit_crds false "plain helm rollback exit $CRDS_PLAIN_RC (field conflict); --force-conflicts retry exit $CRDS_FORCED_RC: $(tail -c 180 "$RAW/logs/helm-rollback-ambit-crds-forced.log" | tr '\n\t' '  ')"
    else
      record after_rollback rollback_ambit_crds false "plain helm rollback exit $CRDS_PLAIN_RC: ${CRDS_FAIL_REASON:-field conflicts}; $(tail -c 160 "$RAW/logs/helm-rollback-ambit-crds-plain.log" | tr '\n\t' '  ')"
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
python3 - "$RAW/crd-compare.json" "$RAW/rollback-extra.json" "$PREV_AMBIT_REV" "$PREV_CRDS_REV" "$NEW_AMBIT_REV" "$NEW_CRDS_REV" "$FINAL_AMBIT_REV" "$FINAL_CRDS_REV" "$up_rc" "$UP_SECS" "$rb1_rc" "$rb2_rc" "$RB_SECS" "$CANDIDATE_VERSION" "$CANDIDATE_IMAGE" "$CHART_VERSION" "$HELM_VERSION_SHORT" "$HELM_MAJOR" "$AMB_PLAIN_RC" "$AMB_PLAIN2_RC" "$AMB_CONTROLLER_STEPS" "$AMB_FORCED_ATTEMPTED" "$AMB_FORCED_RC" "$AMB_FAIL_REASON" "$CRDS_PLAIN_RC" "$CRDS_PLAIN2_RC" "$CRDS_CONTROLLER_STEPS" "$CRDS_FORCED_ATTEMPTED" "$CRDS_FORCED_RC" "$CRDS_FAIL_REASON" "$CTRL_BASELINE" "$RAW" "$OUT" <<'PYEXTRA'
import glob, json, os, sys
(crdp, outp, prev_a, prev_c, new_a, new_c, fin_a, fin_c, up_rc, up_s, rb1, rb2, rb_s, cand_v, cand_img,
 chart_v, helm_short, helm_major, amb_plain, amb_plain2, amb_steps, amb_forced, amb_forced_rc, amb_fail,
 crds_plain, crds_plain2, crds_steps, crds_forced, crds_forced_rc, crds_fail, ctrl_baseline, raw_dir, out_dir) = sys.argv[1:34]
cc = json.load(open(crdp))

def num(x):
    return int(x) if str(x).lstrip("-").isdigit() else x

def rel(path):
    return os.path.relpath(path, out_dir)

def read_conflicts(name, kind):
    path = os.path.join(raw_dir, "logs", "helm-rollback-%s-%s-conflicts.json" % (name, kind))
    try:
        return json.load(open(path))
    except Exception:
        return {}

def log_error(name, kind, rc):
    path = os.path.join(raw_dir, "logs", "helm-rollback-%s-%s.log" % (name, kind))
    text = ""
    if os.path.exists(path):
        try:
            text = open(path, errors="replace").read()
        except OSError:
            pass
    if str(rc) == "0":
        return ""
    norm = text.replace("\\n", "\n").replace('\\"', '"')
    for line in norm.splitlines():
        if line.startswith("Error:") or line.startswith("level="):
            return line.strip()[:320]
    return (norm.strip().splitlines()[-1][:320] if norm.strip() else "")

def attempt(name, plain_rc, kind="plain"):
    rc = plain_rc
    conf = read_conflicts(name, kind) if kind in ("plain", "plain2") else {}
    if str(rc) == "0":
        return {"exit_code": 0, "outcome": "succeeded", "field_conflicts": False, "managers": [], "objects": [],
                "fields": [], "conflicts": [], "error": "", "log_file": rel(os.path.join(raw_dir, "logs", "helm-rollback-%s-%s.log" % (name, kind)))}
    path = os.path.join(raw_dir, "logs", "helm-rollback-%s-%s.log" % (name, kind))
    return {"exit_code": num(rc), "outcome": "failed", "field_conflicts": bool(conf.get("field_conflicts")),
            "managers": conf.get("managers", []), "objects": conf.get("objects", []), "fields": conf.get("fields", []),
            "conflicts": conf.get("conflicts", [])[:20], "error": log_error(name, kind, rc),
            "log_file": rel(path) if os.path.exists(path) else None}

def plain2_obj(name, rc):
    if rc == "":
        return None
    return attempt(name, rc, "plain2")

def forced_obj(name, attempted, rc):
    if attempted != "true":
        return None
    path = os.path.join(raw_dir, "logs", "helm-rollback-%s-forced.log" % name)
    return {"attempted": True, "exit_code": num(rc), "outcome": "succeeded" if str(rc) == "0" else "failed",
            "error": log_error(name, "forced", rc), "log_file": rel(path) if os.path.exists(path) else None}

def steps_obj(name, attempted):
    path = os.path.join(raw_dir, "logs", "helm-rollback-%s-controller-steps.log" % name)
    return {"attempted": attempted == "true", "log_file": rel(path) if os.path.exists(path) else None}

plain = {"ambit": attempt("ambit", amb_plain), "ambit-crds": attempt("ambit-crds", crds_plain)}
steps = {"ambit": steps_obj("ambit", amb_steps), "ambit-crds": steps_obj("ambit-crds", crds_steps)}
plain_retry = {"ambit": plain2_obj("ambit", amb_plain2), "ambit-crds": plain2_obj("ambit-crds", crds_plain2)}
forced = {"ambit": forced_obj("ambit", amb_forced, amb_forced_rc), "ambit-crds": forced_obj("ambit-crds", crds_forced, crds_forced_rc)}
forced_attempted = (amb_forced == "true" or crds_forced == "true")
forced_succeeded = ((amb_forced != "true" or str(amb_forced_rc) == "0") and
                    (crds_forced != "true" or str(crds_forced_rc) == "0"))
helm = {
    "version": helm_short,
    "major": int(helm_major) if str(helm_major).isdigit() else None,
    "plain": plain,
    "controller_steps": steps,
    "plain_retry": plain_retry,
    "forced_retry": forced,
    "force_conflicts_attempted": forced_attempted,
    "force_conflicts_needed": bool(forced_attempted and forced_succeeded),
    "failure_reasons": {"ambit": amb_fail or None, "ambit-crds": crds_fail or None},
}
ctrl = {}
try:
    ctrl = json.load(open(os.path.join(raw_dir, "controller-fields-check.json")))
except Exception:
    pass
diag = sorted(rel(p) for p in glob.glob(os.path.join(raw_dir, "controller-fields-*.json")))
ctrl_fields = {
    "manager": "ambit-controller",
    "restored": bool(ctrl.get("restored")),
    "recorded_objects": ctrl.get("recorded_objects", 0),
    "recorded_fields": ctrl.get("recorded_fields", 0),
    "missing": (ctrl.get("missing") or [])[:20],
    "snapshot_file": rel(ctrl_baseline) if ctrl_baseline and os.path.exists(ctrl_baseline) else None,
    "after_file": rel(os.path.join(raw_dir, "controller-fields-after.json")) if os.path.exists(os.path.join(raw_dir, "controller-fields-after.json")) else None,
    "diagnostic_snapshots": diag,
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
        "one_way_change": None,
        "helm": helm,
    },
    "controller_fields": ctrl_fields,
    "upgrade": {"exit_code": int(up_rc), "seconds": float(up_s), "chart_version": chart_v, "image": cand_img, "candidate_version": cand_v},
    "rollback_commands": {"exit_codes": {"ambit": num(rb1), "ambit-crds": num(rb2)}, "seconds": float(rb_s)},
}
json.dump(doc, open(outp, "w"), indent=2)
open(outp, "a").write("\n")
PYEXTRA
if [[ ! -s "$RAW/upgrade-audit.json" ]]; then
  upgrade_audit_not_measured "the upgrade audit was not measured"
fi
python3 - "$RAW/rollback-extra.json" "$RAW/upgrade-audit.json" <<'PYUA'
import json, sys
extra = json.load(open(sys.argv[1]))
extra["upgrade_audit"] = json.load(open(sys.argv[2]))
json.dump(extra, open(sys.argv[1], "w"), indent=2)
open(sys.argv[1], "a").write("\n")
PYUA
FINISHED_AT=$(ap9_now)
CANDIDATE_JSON=$(ap9_candidate_json "$CANDIDATE_VERSION" "$CANDIDATE_IMAGE")
PREVIOUS_JSON=$(AP9_PREV=$PREVIOUS python3 -c 'import json,os; print(json.dumps({"chart_version": os.environ["AP9_PREV"]}))')
python3 test/ap9_report.py meta --suite rollback --started "$STARTED" --finished "$FINISHED_AT" --previous "$PREVIOUS_JSON" --candidate "$CANDIDATE_JSON" \
  --set previous="$PREVIOUS" --set previous_image="$PREVIOUS_IMAGE_REPO:$PREVIOUS_IMAGE_TAG" --set candidate_image="$CANDIDATE_IMAGE" \
  --set candidate_version="$CANDIDATE_VERSION" --set chart_version="$CHART_VERSION" --set ambit_bin="$AMBIT_BIN" --set chart_dir="$AMBIT_CHART_DIR" \
  --set ready_timeout_seconds="$READY_TIMEOUT" --set check_timeout_seconds="$CHECK_TIMEOUT" --set helm_timeout="$HELM_TIMEOUT" --set out="$OUT" \
  --set allow_duplicates="$ALLOW_DUPLICATES" --set upgrade_before_seconds="$UPGRADE_BEFORE" --set upgrade_after_seconds="$UPGRADE_AFTER" \
  --set upgrade_rate_per_path="$UPGRADE_RATE" --set console_interval_seconds="$CONSOLE_INTERVAL" --set jwt_refresh_seconds="$JWT_REFRESH_SECONDS" \
  --set drain_timeout_seconds="$DRAIN_TIMEOUT" --set drain_stable_seconds="$DRAIN_STABLE" --set extras_stable_seconds="$EXTRAS_STABLE" \
  --set extras_timeout_seconds="$EXTRAS_TIMEOUT" --set match_window_pad_seconds="$MATCH_WINDOW_PAD_SECONDS" \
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
ua = d.get("upgrade_audit") or {}
print(f"  upgrade audit: measured={ua.get('measured')} pass={ua.get('pass')} sent={ua.get('calls_sent')} answered={ua.get('answered')} stored={ua.get('records_stored')} lost={ua.get('lost_records')} duplicates={ua.get('duplicate_records')} no_answer={ua.get('not_connected_requests')} by_part={ua.get('lost_by_part')} reason={ua.get('reason')!r}")
PY
# shellcheck disable=SC2034
FINISHED=1
exit 0
