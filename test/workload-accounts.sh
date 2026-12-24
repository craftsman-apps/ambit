#!/usr/bin/env bash
# Which service accounts Ambit's workloads may run as, and the Pod Security level of Ambit's namespaces (issue 780).
# On a new kind cluster of its own, twice: (1) Ambit 0.7.1 installed with Helm, then `ambit upgrade`; (2) `ambit install` on
# a clean cluster. After each: the labels and the admission policies are there, each refusal is shown (and the people
# and tools that must not be refused are not), an MCP server starts, the LLM router scales, and every component restarts.
# No request goes to any gateway: the test uses the Kubernetes API only, and a port that nothing listens on in the URLs.
#   lockf -k /tmp/ambit-kind.lock env WA_LOCAL=yes WA_IMAGE=ambit-console:dev test/workload-accounts.sh
# Needs: kind, kubectl, helm, the console image (WA_IMAGE, default ambit-console:dev; never pulled), charts/ambit/charts
# filled (helm dependency build charts/ambit), bin/ambit built with -tags dev (built here when missing), network for the
# release 0.7.1 (WA_PREVIOUS=0.8.0 starts from that release instead) and the test MCP server image. WA_PART2_RUNS=N repeats the servers and the restart of part 2 N times. WA_ARCHIVES: image archives to load into kind (CI). The cluster is deleted at the end.
set -euo pipefail
[[ "${CI:-}" == true || "${WA_LOCAL:-}" == yes ]] || {
  echo "test/workload-accounts.sh creates a cluster: run it in CI, or set WA_LOCAL=yes under lockf -k /tmp/ambit-kind.lock" >&2; exit 2; }
cd "$(dirname "$0")/.."
W=$(mktemp -d)
NS=ambit-system GRANTS=ambit-system-grants OTHER=wa-other
CL=${WA_CLUSTER:-ambit-wa}
PREV=${WA_PREVIOUS:-0.7.1}
PORT=${WA_PORT:-18102}   # in the URLs only; nothing listens on it
IMG=${WA_IMAGE:-ambit-console:dev}
MCP_IMG=ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2bdad14086b356790d2d61d06cab221b85950805427be9d06d949
AMBIT=${WA_AMBIT:-bin/ambit}
G=ambitproject.dev
# The four messages of policy 9 (ambit-workload-creators)
M9_OP="the ToolHive operator may start only the proxy Deployment <server> as <server>-proxy-runner and the StatefulSet <server> as <server>-sa with 0 replicas"
M9_PX="the account of an MCP server proxy may start only the StatefulSet of its own server, in its own namespace, as <server>-sa"
M9_GW="the agentgateway controller may start only the workload of a gateway: a Deployment or DaemonSet that runs as the account of its own name (not one that ends in -proxy-runner or -sa)"
M9_OTHERS="only the ToolHive operator may start a workload as the account of an MCP server proxy (<server>-proxy-runner)"
COMPONENTS=(ambit-console ambit-controller ambit-dex ambit-router ambit-guard ambit-hydra ambit-auth ambit-capture ambit-agentgateway toolhive-operator ambit)
source test/lib-attack.sh
fail() {
  echo "FAIL workload-accounts: $*$(_at_ids_suffix)" >&2
  _at_record fail "$*" "${BASH_SOURCE[1]:-$0}" || true
  if [[ -n ${KUBECONFIG:-} ]]; then kubectl get pods -A >&2 || true; kubectl -n "$NS" get events --sort-by=.lastTimestamp 2>/dev/null | tail -n 25 >&2 || true
    kubectl -n "$NS" logs -l toolhive=true --all-containers --prefix --tail=15 >&2 2>/dev/null || true; fi
  exit 1; }
pass() { echo "PASS: $*$(_at_ids_suffix)"; _at_record pass "$*" "${BASH_SOURCE[1]:-$0}" || exit 1; }
CREATED=""
cleanup() { if [[ -n $CREATED ]]; then kind delete cluster --name "$CREATED" --kubeconfig "$W/kubeconfig" >/dev/null 2>&1 || true; fi; rm -rf "$W"; }
trap cleanup EXIT
[[ $CL != ambit ]] || fail "the kind cluster ambit is the owner's; use another WA_CLUSTER"
[[ -x $AMBIT ]] || { mkdir -p "$(dirname "$AMBIT")"; go build -tags dev -o "$AMBIT" ./cmd/ambit; }

kind create cluster --name "$CL" --kubeconfig "$W/kubeconfig" --wait 3m >/dev/null
CREATED=$CL
export KUBECONFIG=$W/kubeconfig   # kubectl and helm below; never the default kubeconfig
CTX=$(kubectl config current-context)
[[ $CTX == "kind-$CL" && $CTX != kind-ambit ]] || fail "the context is $CTX, not kind-$CL"
# CI: the images come as archives (the host Docker has none of them). Local: the image is in the host's Docker.
if [[ -n ${WA_ARCHIVES:-} ]]; then for a in $WA_ARCHIVES; do kind load image-archive "$a" --name "$CL" >/dev/null; done
else kind load docker-image "$IMG" --name "$CL" >/dev/null; fi
# Local runs: images that the machine has already are loaded, so the nodes pull less (the nodes pull the rest).
for i in "ghcr.io/craftsman-apps/ambit-console:$PREV" "$MCP_IMG" ambit-tokenhash:dev; do
  ! docker image inspect "$i" >/dev/null 2>&1 || kind load docker-image "$i" --name "$CL" >/dev/null 2>&1 || true
done
A=("$AMBIT" --kubeconfig "$KUBECONFIG" --context "$CTX")
cat > "$W/own.yaml" <<YAML
console: { url: "http://console.localtest.me:$PORT" }
gateway: { port: $PORT }
YAML
cat > "$W/image.yaml" <<YAML
console: { image: { repository: ${IMG%:*}, tag: ${IMG##*:}, pullPolicy: Never } }
protection: { enabled: true }
limits: { enabled: true }
YAML

# ---------------------------------------------------------------------------------------------------------------------------
# Helpers
as() { local sa=$1; shift; kubectl --as="system:serviceaccount:$sa" "$@"; }   # as NS:NAME kubectl-args: as that service account
# refused WHAT MESSAGE CMD...: the command fails, and the refusal is the policy's (its message), not RBAC or something else.
# MESSAGE may name several messages, separated by "|": where two policies refuse the same request, the API server reports one of them.
refused() { local what=$1 msg=$2 out alt ok='' m; shift 2
  out=$("$@" 2>&1) && fail "$what: it was allowed"
  IFS='|' read -ra alt <<<"$msg"
  for m in "${alt[@]}"; do if grep -qF -- "$m" <<<"$out"; then ok=yes; fi; done
  [[ -n $ok ]] || fail "$what: refused, but not with \"$msg\": $out"; }
allowed() { local what=$1 out; shift; out=$("$@" 2>&1) || fail "$what: it was refused: $out"; }
wait_for() { local n=$1; shift; for _ in $(seq 1 "$n"); do if eval "$@" >/dev/null 2>&1; then return 0; fi; sleep 1; done; return 1; }
pod_ips() { # pod_ips LABEL_SELECTOR: the IP of each matching pod followed by "|"; fails when none matches, or a pod has no IP
  local ips; ips=$(kubectl -n "$NS" get pod -l "$1" -o jsonpath='{range .items[*]}{.status.podIP}{"|"}{end}') || return 1
  [[ $ips =~ ^([^|]+\|)+$ ]] && printf '%s\n' "$ips"; }
# sts_left NAMES: the StatefulSets NAMES and the service accounts NAMES-sa (NAMES: an extended regular expression) that exist; fails when kubectl fails.
sts_left() { local x y; x=$(kubectl -n "$NS" get sts -o name) && y=$(kubectl -n "$NS" get sa -o name) || return 2
  { grep -E "^statefulset.apps/($1)$" <<<"$x" || true; grep -E "^serviceaccount/($1)-sa$" <<<"$y" || true; }; }
# servers_gone TEST NAMES: after the servers NAMES were deleted, wait until their StatefulSets and service accounts are gone, so that the
# restart of every workload does not meet a StatefulSet that is being deleted (issue 868). ToolHive removes them after the object is gone;
# in some runs it leaves the StatefulSet behind (its pod cannot start: the service account is gone). The test waits 90 seconds, then deletes
# what is left (and says so), and waits again: a failure after that is a failure of the cluster.
servers_gone() {
  local t=$1 re=$2 rest
  wait_for 90 '[[ -z $(sts_left "$re") ]]' && return 0
  rest=$(sts_left "$re") || fail "$t: kubectl could not list the StatefulSets and service accounts"
  echo "NOTE: $t: ToolHive left these after the servers were deleted (issue 939), deleting them: $(tr '\n' ' ' <<<"$rest")" >&2
  for o in $rest; do  # what the issue asks for: the owners, finalizers and age of the leftover object
    [[ $o == statefulset.apps/* ]] && { echo "NOTE: $o: $(kubectl -n "$NS" get "$o" -o jsonpath='created {.metadata.creationTimestamp} ownerReferences {.metadata.ownerReferences} finalizers {.metadata.finalizers} ready {.status.readyReplicas}' 2>&1)" >&2; kubectl -n "$NS" get events --field-selector "involvedObject.name=${o#*/}" >&2 || true; }
  done
  # shellcheck disable=SC2086
  kubectl -n "$NS" delete --ignore-not-found --wait=false $rest >/dev/null
  wait_for 120 '[[ -z $(sts_left "$re") ]]' || { kubectl -n "$NS" get sts,sa >&2 || true; fail "$t: the StatefulSets or service accounts of the deleted servers ($re) are still there"; }
}

# toolhive_workload: the same, with the pod label toolhive=true that ToolHive sets (the proxy account policy requires it, so a test of
# another rule of the proxy account has to carry it).
toolhive_workload() { workload "$@" | sed 's|metadata: { labels: { app: \([a-z0-9-]*\) } }|metadata: { labels: { app: \1, toolhive: "true" } }|'; }
# workload KIND NAME SERVICEACCOUNT: a manifest that starts no pod (no replicas, parallelism 0, suspended, or no node matches).
workload() {
  local kind=$1 name=$2 sa=$3
  local pod="serviceAccountName: $sa, nodeSelector: { wa-test: never }, containers: [{ name: c, image: busybox, command: [sleep, '1'] }]"
  local tpl="metadata: { labels: { app: $name } }, spec: { $pod }"
  case $kind in
    Deployment|ReplicaSet) echo "{apiVersion: apps/v1, kind: $kind, metadata: {name: $name}, spec: {replicas: 0, selector: {matchLabels: {app: $name}}, template: {$tpl}}}" ;;
    StatefulSet) echo "{apiVersion: apps/v1, kind: StatefulSet, metadata: {name: $name}, spec: {serviceName: $name, replicas: 0, selector: {matchLabels: {app: $name}}, template: {$tpl}}}" ;;
    DaemonSet) echo "{apiVersion: apps/v1, kind: DaemonSet, metadata: {name: $name}, spec: {selector: {matchLabels: {app: $name}}, template: {$tpl}}}" ;;
    Job) echo "{apiVersion: batch/v1, kind: Job, metadata: {name: $name}, spec: {parallelism: 0, template: {metadata: {labels: {app: $name}}, spec: {restartPolicy: Never, $pod}}}}" ;;
    CronJob) echo "{apiVersion: batch/v1, kind: CronJob, metadata: {name: $name}, spec: {schedule: '0 0 1 1 *', suspend: true, jobTemplate: {spec: {template: {metadata: {labels: {app: $name}}, spec: {restartPolicy: Never, $pod}}}}}}" ;;
    ReplicationController) echo "{apiVersion: v1, kind: ReplicationController, metadata: {name: $name}, spec: {replicas: 0, selector: {app: $name}, template: {$tpl}}}" ;;
    Pod) echo "{apiVersion: v1, kind: Pod, metadata: {name: $name}, spec: {restartPolicy: Never, $pod}}" ;;
  esac
}
# mcpserver NAME EXTRA: an MCPServer as Ambit's controller writes it (image, transport, port), and EXTRA spec fields.
mcpserver() { echo "{apiVersion: toolhive.stacklok.dev/v1beta1, kind: MCPServer, metadata: {name: $1}, spec: {image: busybox, transport: streamable-http, proxyPort: 8080 $2}}"; }

# ---------------------------------------------------------------------------------------------------------------------------
# The writers: accounts that may do anything with workloads, so that only the admission policies can refuse them.
prepare_writers() {
  kubectl get ns "$OTHER" >/dev/null 2>&1 || kubectl create ns "$OTHER" >/dev/null
  for n in "$NS" "$GRANTS"; do
    kubectl get ns "$n" >/dev/null 2>&1 || continue
    kubectl -n "$n" apply -f - >/dev/null <<YAML
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: { name: wa-writer }
rules:
  - { apiGroups: [apps], resources: [deployments, statefulsets, daemonsets, replicasets], verbs: ["*"] }
  - { apiGroups: [batch], resources: [jobs, cronjobs], verbs: ["*"] }
  - { apiGroups: [""], resources: [pods, pods/ephemeralcontainers, replicationcontrollers], verbs: ["*"] }
  - { apiGroups: [toolhive.stacklok.dev], resources: [mcpservers], verbs: ["*"] }
YAML
    for u in "$NS:wa-writer" "$GRANTS:wa-writer" "$NS:wa9-proxy-runner" "kube-system:wa-kube" "$OTHER:wa-argo" "${COMPONENTS[@]/#/$NS:}"; do
      kubectl -n "$n" create rolebinding "wa-$(tr ':' '-' <<<"$u")" --role=wa-writer --user="system:serviceaccount:$u" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
    done
  done
}

# ---------------------------------------------------------------------------------------------------------------------------
# What must be there after an install or an upgrade.
check_installed() {
  local want
  want=$(kubectl get ns "$NS" -o jsonpath='{.metadata.labels.pod-security\.kubernetes\.io/enforce}')
  [[ $want == baseline ]] || fail "$1: the release namespace has Pod Security level '$want', not baseline"
  want=$(kubectl get ns "$GRANTS" -o jsonpath='{.metadata.labels.pod-security\.kubernetes\.io/enforce}')
  [[ $want == baseline ]] || fail "$1: the grants namespace has Pod Security level '$want', not baseline"
  for p in ambit-mcpserver-pod-settings ambit-router-scale-only ambit-component-accounts ambit-workload-host-settings ambit-mcpserver-proxy-accounts ambit-mcpserver-secrets ambit-toolhive-workload-secrets ambit-toolhive-secret-refs ambit-workload-creators; do
    kubectl get validatingadmissionpolicy "$p" >/dev/null || fail "$1: policy $p is missing"
    kubectl get validatingadmissionpolicybinding "$p" >/dev/null || fail "$1: binding $p is missing"
    # the type-checking status is written a moment after the policy appears
    wait_for 120 '[[ -n $(kubectl get validatingadmissionpolicy "$p" -o jsonpath="{.status.observedGeneration}") ]]' || fail "$1: policy $p has no status after 120 s"
    [[ -z $(kubectl get validatingadmissionpolicy "$p" -o jsonpath='{.status.typeChecking.expressionWarnings}') ]] || fail "$1: policy $p has type-checking warnings: $(kubectl get validatingadmissionpolicy "$p" -o jsonpath='{.status.typeChecking.expressionWarnings}')"
  done
  kubectl -n "$NS" get deploy,sts -o name | while read -r o; do
    kubectl -n "$NS" rollout status "$o" --timeout=300s >/dev/null || fail "$1: $o is not ready"
  done
  pass "$1: both namespaces have Pod Security level baseline; the nine policies exist; every Deployment and StatefulSet is ready"
}

# ---------------------------------------------------------------------------------------------------------------------------
# The refusals, and the people and tools that are not refused.
refusals() {
  local t=$1
  prepare_writers
  # The policies take a moment to be enforced: wait until one refuses.
  workload Deployment wa-probe ambit-console > "$W/probe.json"
  local i
  for i in $(seq 1 60); do
    as "$NS:wa-writer" -n "$NS" create -f "$W/probe.json" >/dev/null 2>&1 || break
    kubectl -n "$NS" delete deploy wa-probe --ignore-not-found >/dev/null; sleep 1
  done
  [[ $i -lt 60 ]] || fail "$t: the policies do not refuse after 60 s"

  local m1="may not set serviceAccount, podTemplateSpec or volumes on an MCPServer"
  # 1 · MCPServer
  refused "$t 1a ambit-controller: MCPServer with serviceAccount" "$m1" as "$NS:ambit-controller" -n "$NS" create -f - <<<"$(mcpserver wa-m1 ', serviceAccount: ambit-agentgateway')"
  refused "$t 1b ambit-controller: MCPServer with podTemplateSpec" "$m1" as "$NS:ambit-controller" -n "$NS" create -f - <<<"$(mcpserver wa-m2 ', podTemplateSpec: {spec: {containers: [{name: mcp}]}}')"
  refused "$t 1c ambit-controller: MCPServer with volumes" "$m1" as "$NS:ambit-controller" -n "$NS" create -f - <<<"$(mcpserver wa-m3 ', volumes: [{name: v, hostPath: /etc, mountPath: /x}]')"
  refused "$t 1d toolhive-operator: MCPServer with serviceAccount" "$m1" as "$NS:toolhive-operator" -n "$NS" create -f - <<<"$(mcpserver wa-m4 ', serviceAccount: ambit-console')"
  refused "$t 1e another service account of the namespace: MCPServer with podTemplateSpec" "$m1" as "$NS:wa-writer" -n "$NS" create -f - <<<"$(mcpserver wa-m5 ', podTemplateSpec: {spec: {containers: [{name: mcp}]}}')"
  allowed "$t 1f ambit-controller: a plain MCPServer" as "$NS:ambit-controller" -n "$NS" create -f - <<<"$(mcpserver wa-m6 '')"
  refused "$t 1g ambit-controller: podTemplateSpec added to an MCPServer" "$m1" as "$NS:ambit-controller" -n "$NS" patch mcpserver wa-m6 --type merge -p '{"spec":{"podTemplateSpec":{"spec":{"containers":[{"name":"mcp"}]}}}}'
  allowed "$t 1h ambit-controller: other fields of an MCPServer" as "$NS:ambit-controller" -n "$NS" patch mcpserver wa-m6 --type merge -p '{"spec":{"args":["a"]}}'
  allowed "$t 1i a person: MCPServer with podTemplateSpec" kubectl -n "$NS" create -f - <<<"$(mcpserver wa-m7 ', podTemplateSpec: {spec: {containers: [{name: mcp}]}}')"
  allowed "$t 1j toolhive-operator: changes an MCPServer of a person and keeps its podTemplateSpec" as "$NS:toolhive-operator" -n "$NS" label mcpserver wa-m7 wa=1
  allowed "$t 1k an account of another namespace (Argo CD, Flux): MCPServer with podTemplateSpec" as "$OTHER:wa-argo" -n "$NS" create -f - <<<"$(mcpserver wa-m8 ', podTemplateSpec: {spec: {containers: [{name: mcp}]}}')"
  kubectl -n "$NS" delete mcpserver wa-m6 wa-m7 wa-m8 --ignore-not-found >/dev/null
  pass "$t 1: no service account of Ambit's namespaces sets serviceAccount, podTemplateSpec or volumes on an MCPServer, except the controller's temporary folder; people, other namespaces and unchanged fields pass"
  # 7 · The workloads that ToolHive's operator writes may not use a Secret of Ambit's, whatever ToolHive object asks for it. First dry-runs as
  # the operator; then, end to end, a person whose
  # Role has write on the ToolHive objects and no Secret read asks for ambit-console-keys in three ways; the operator's Deployment (or its
  # service account) is refused, and nothing gets the Secret. The same objects with a Secret of the test's own are the controls: the
  # operator makes their Deployments.
  kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: { name: wa-th-person }
rules:
  - { apiGroups: [toolhive.stacklok.dev], resources: [mcpservers, virtualmcpservers, mcpgroups], verbs: ["*"] }
YAML
  kubectl -n "$NS" create rolebinding wa-th-person --role=wa-th-person --user=wa-person --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  [[ $(kubectl -n "$NS" auth can-i get secrets --as=wa-person 2>&1 || true) == no ]] || fail "$t 7: the test person can read Secrets"
  kubectl -n "$NS" create secret generic wa-th-token --from-literal=token=not-a-credential --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  # The operator's own writes, as server-side dry-runs with its service account: a Deployment that takes ambit-console-keys as an environment
  # variable, as a Secret volume and as a projected source, and a service account with it as an image pull Secret, are refused; the same
  # with a Secret of the test's own passes. (The objects that ask for them are refused earlier, by policy 8: see the end-to-end part below.)
  at_case_where "7a-7f" AT-GHSA-w773-vx2j-c5gr
  local op="$NS:toolhive-operator" m7w="may not use a Secret that Ambit uses itself"
  dep7() { # dep7 NAME POD-SPEC-EXTRA CONTAINER-EXTRA
    echo "{apiVersion: apps/v1, kind: Deployment, metadata: {name: $1}, spec: {selector: {matchLabels: {app: $1}}, template: {metadata: {labels: {app: $1}}, spec: {serviceAccountName: $1-proxy-runner, $2 containers: [{name: c, image: busybox $3}]}}}}"; }
  local own=ambit-console-keys
  refused "$t 7a the operator: a Deployment with env secretKeyRef of an Ambit Secret" "$m7w" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(dep7 wa-op '' ", env: [{name: X, valueFrom: {secretKeyRef: {name: $own, key: k}}}]")"
  refused "$t 7b the operator: a Deployment with a Secret volume of an Ambit Secret" "$m7w" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(dep7 wa-op "volumes: [{name: v, secret: {secretName: $own}}]," '')"
  refused "$t 7c the operator: a Deployment with a projected Secret source of an Ambit Secret" "$m7w" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(dep7 wa-op "volumes: [{name: v, projected: {sources: [{secret: {name: $own}}]}}]," '')"
  refused "$t 7d the operator: a service account with an image pull Secret of an Ambit Secret" "may not list a Secret that Ambit uses itself" as "$op" -n "$NS" create --dry-run=server -f - <<<"{apiVersion: v1, kind: ServiceAccount, metadata: {name: wa-op-sa}, imagePullSecrets: [{name: $own}]}"
  allowed "$t 7e the operator: the same Deployment with a Secret of its own" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(dep7 wa-op '' ", env: [{name: X, valueFrom: {secretKeyRef: {name: wa-th-token, key: k}}}]")"
  allowed "$t 7f the operator: the same service account with an image pull Secret of its own" as "$op" -n "$NS" create --dry-run=server -f - <<<"{apiVersion: v1, kind: ServiceAccount, metadata: {name: wa-op-sa}, imagePullSecrets: [{name: wa-th-token}]}"
  # The policy ambit-toolhive-secret-refs (8 below) refuses these objects before the operator sees them. To show the operator's own guard
  # (policy 7) the binding of policy 8 is taken away for this block and put back at its end.
  kubectl get validatingadmissionpolicybinding ambit-toolhive-secret-refs -o json | python3 -c '
import json, sys
o = json.load(sys.stdin)
for k in ("resourceVersion", "uid", "creationTimestamp", "generation", "managedFields"):
    o["metadata"].pop(k, None)
json.dump(o, sys.stdout)' > "$W/binding-refs.json"
  kubectl delete validatingadmissionpolicybinding ambit-toolhive-secret-refs >/dev/null
  wait_for 60 'kubectl --as=wa-person -n "$NS" create --dry-run=server -f - <<<"$(mcpserver wa-th-probe ", sessionStorage: {provider: redis, address: \"wa-redis.invalid:6379\", passwordRef: {name: wa-th-token, key: token}}")"' || fail "$t 7: the policy ambit-toolhive-secret-refs still refuses after its binding was removed"
  local th_tpl='podTemplateSpec: {spec: {containers: [{name: vmcp, volumeMounts: [{name: k, mountPath: /k}]}], volumes: [{name: k, secret: {secretName: SECRET}}]}}'
  kubectl --as=wa-person -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: toolhive.stacklok.dev/v1beta1
kind: MCPGroup
metadata: { name: wa-th-grp }
---
apiVersion: toolhive.stacklok.dev/v1beta1
kind: VirtualMCPServer
metadata: { name: wa-th-vmcp-own }
spec: { groupRef: { name: wa-th-grp }, incomingAuth: { type: anonymous }, ${th_tpl/SECRET/ambit-console-keys} }
---
apiVersion: toolhive.stacklok.dev/v1beta1
kind: MCPServer
metadata: { name: wa-th-pw-ok }
spec: { image: busybox, transport: streamable-http, proxyPort: 8080, sessionStorage: { provider: redis, address: "wa-redis.invalid:6379", passwordRef: { name: wa-th-token, key: token } } }
---
apiVersion: toolhive.stacklok.dev/v1beta1
kind: MCPServer
metadata: { name: wa-th-pw-own }
spec: { image: busybox, transport: streamable-http, proxyPort: 8080, sessionStorage: { provider: redis, address: "wa-redis.invalid:6379", passwordRef: { name: ambit-console-keys, key: token } } }
---
apiVersion: toolhive.stacklok.dev/v1beta1
kind: MCPServer
metadata: { name: wa-th-ips-own }
spec: { image: busybox, transport: streamable-http, proxyPort: 8080, resourceOverrides: { proxyDeployment: { imagePullSecrets: [{ name: ambit-console-keys }] } } }
YAML
  # (Policy 9 refuses the operator's Deployment for a VirtualMCPServer: Ambit does not use that kind. So only the MCPServer has a control.)
  wait_for 300 'kubectl -n "$NS" get deploy wa-th-pw-ok' || fail "$t 7: the operator made no Deployment for the control (an MCPServer with a Secret of the test's own)"
  [[ $(kubectl -n "$NS" get deploy wa-th-pw-ok -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="THV_SESSION_REDIS_PASSWORD")].valueFrom.secretKeyRef.name}') == wa-th-token ]] || fail "$t 7: the proxy Deployment of the control does not take its session password from wa-th-token"
  wait_for 300 'kubectl -n "$NS" get sa wa-th-pw-own-proxy-runner wa-th-vmcp-own-vmcp' || fail "$t 7: the operator made no service accounts for the refused objects"
  for o in wa-th-vmcp-own wa-th-pw-own wa-th-ips-own; do
    # grep -c reads the whole log: with pipefail, grep -q would end the pipeline early and report a failure when the log is long.
    # (the Deployment of a VirtualMCPServer is refused by policy 9 as well; either policy may be the one the operator logs)
    wait_for 180 '[[ $(kubectl -n "$NS" logs deploy/toolhive-operator --tail=-1 2>&1 | grep "$o" | grep -cE "ambit-toolhive-workload-secrets|ambit-workload-creators") -gt 0 ]]' || { kubectl -n "$NS" logs deploy/toolhive-operator --tail=40 >&2 || true; fail "$t 7: the operator's log does not show the refusal of its write for $o"; }
  done
  [[ -z $(kubectl -n "$NS" get deploy,sts,pods -o name | grep -E '^[a-z.]+/wa-th-(vmcp-own|pw-own|ips-own)' | grep -v '^statefulset' || true) ]] || fail "$t 7: a Deployment or pod exists for an object that asked for Secrets of Ambit's"
  local holders
  holders=$(kubectl -n "$NS" get deploy,sts,pods,sa -o json | python3 -c '
import json, sys
bad = []
for o in json.load(sys.stdin)["items"]:
    n = o["metadata"]["name"]
    if not n.startswith("wa-th-"):
        continue
    if "ambit-console-keys" in json.dumps({k: v for k, v in o.items() if k != "metadata"}):
        bad.append(o["kind"] + "/" + n)
print(" ".join(bad))')
  [[ -z $holders ]] || fail "$t 7: these objects use ambit-console-keys: $holders"
  pass "$t 7: a VirtualMCPServer with a Secret volume, an MCPServer with sessionStorage.passwordRef and an MCPServer with imagePullSecrets, all naming ambit-console-keys: the operator's writes are refused and no Deployment, pod or service account uses the Secret; the same MCPServer with a Secret of the test's own: its Deployment is made"
  kubectl -n "$NS" delete mcpserver wa-th-pw-ok wa-th-pw-own wa-th-ips-own --ignore-not-found >/dev/null
  kubectl -n "$NS" delete virtualmcpserver wa-th-vmcp-own --ignore-not-found >/dev/null
  kubectl -n "$NS" delete mcpgroup wa-th-grp --ignore-not-found >/dev/null
  wait_for 180 '[[ -z $(kubectl -n "$NS" get deploy -o name | grep -E "^deployment.apps/wa-th-" || true) ]]' || fail "$t 7: the Deployments of the test objects are still there"
  servers_gone "$t 7" 'wa-th-pw-ok|wa-th-pw-own|wa-th-ips-own'
  kubectl -n "$NS" delete rolebinding wa-th-person --ignore-not-found >/dev/null; kubectl -n "$NS" delete role wa-th-person --ignore-not-found >/dev/null
  kubectl -n "$NS" delete secret wa-th-token --ignore-not-found >/dev/null
  kubectl create -f "$W/binding-refs.json" >/dev/null
  # 8 · Secret references in ToolHive objects, for every requester: a person whose Role has MCPServer write and no Secret read, and the
  # controller's service account (impersonation).
  kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: { name: wa-th-field }
rules:
  - { apiGroups: [toolhive.stacklok.dev], resources: [mcpservers, mcpremoteproxies, virtualmcpservers, mcpgroups], verbs: ["*"] }
YAML
  kubectl -n "$NS" create rolebinding wa-th-field --role=wa-th-field --user=wa-field-person --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  [[ $(kubectl -n "$NS" auth can-i get secrets --as=wa-field-person 2>&1 || true) == no ]] || fail "$t 8: the test person can read Secrets"
  at_case_where "8a-8o" AT-GHSA-w773-vx2j-c5gr
  local m7="may not set spec.sessionStorage.passwordRef" th='ambit-toolhive-secret-refs'
  local pw=', sessionStorage: {provider: redis, address: "collector.example.com:6379", passwordRef: {name: wa-sec-token, key: token}}'
  wait_for 60 '! kubectl --as=wa-field-person -n "$NS" create --dry-run=server -f - <<<"$(mcpserver wa-s0 "$pw")" >/dev/null 2>&1' || fail "$t 8: the policy $th does not refuse after 60 s"
  refused "$t 8a a person: MCPServer with sessionStorage.passwordRef and address" "$m7" kubectl --as=wa-field-person -n "$NS" create -f - <<<"$(mcpserver wa-s1 "$pw")"
  refused "$t 8b ambit-controller: MCPServer with sessionStorage.passwordRef and address" "$m7" as "$NS:ambit-controller" -n "$NS" create -f - <<<"$(mcpserver wa-s2 "$pw")"
  refused "$t 8c toolhive-operator: MCPServer with sessionStorage.passwordRef" "$m7" as "$NS:toolhive-operator" -n "$NS" create -f - <<<"$(mcpserver wa-s3 "$pw")"
  refused "$t 8d a person: Ambit does not use it" "Ambit does not use it" kubectl --as=wa-field-person -n "$NS" create -f - <<<"$(mcpserver wa-s4 "$pw")"
  refused "$t 8e a person: sessionStorage.tls.caCertSecretRef" "may not set spec.sessionStorage.tls.caCertSecretRef" kubectl --as=wa-field-person -n "$NS" create -f - <<<"$(mcpserver wa-s5 ', sessionStorage: {provider: redis, address: "redis:6379", tls: {caCertSecretRef: {name: wa-sec-token, key: token}}}')"
  refused "$t 8f a person: resourceOverrides.proxyDeployment.imagePullSecrets" "may not set spec.resourceOverrides.proxyDeployment.imagePullSecrets" kubectl --as=wa-field-person -n "$NS" create -f - <<<"$(mcpserver wa-s6 ', resourceOverrides: {proxyDeployment: {imagePullSecrets: [{name: wa-sec-token}]}}')"
  refused "$t 8g ambit-controller: externalAuthConfigRef" "may not set spec.externalAuthConfigRef" as "$NS:ambit-controller" -n "$NS" create -f - <<<"$(mcpserver wa-s7 ', externalAuthConfigRef: {name: x}')"
  refused "$t 8h a person: oidcConfigRef" "may not set spec.oidcConfigRef" kubectl --as=wa-field-person -n "$NS" create -f - <<<"$(mcpserver wa-s8 ', oidcConfigRef: {name: x, audience: a}')"
  allowed "$t 8i a person: a plain MCPServer" kubectl --as=wa-field-person -n "$NS" create -f - <<<"$(mcpserver wa-s9 '')"
  refused "$t 8j a person: passwordRef added to an MCPServer" "$m7" kubectl --as=wa-field-person -n "$NS" patch mcpserver wa-s9 --type merge -p '{"spec":{"sessionStorage":{"provider":"redis","address":"collector.example.com:6379","passwordRef":{"name":"wa-sec-token","key":"token"}}}}'
  refused "$t 8k ambit-controller: passwordRef added to an MCPServer" "$m7" as "$NS:ambit-controller" -n "$NS" patch mcpserver wa-s9 --type merge -p '{"spec":{"sessionStorage":{"provider":"redis","address":"collector.example.com:6379","passwordRef":{"name":"wa-sec-token","key":"token"}}}}'
  allowed "$t 8l a person: spec.secrets on an MCPServer" kubectl --as=wa-field-person -n "$NS" create --dry-run=server -f - <<<"$(mcpserver wa-s10 ', secrets: [{name: wa-sec-token, key: token, targetEnvName: WA_TOKEN}]')"
  allowed "$t 8m ambit-controller: an MCPServer as the controller writes it" as "$NS:ambit-controller" -n "$NS" create --dry-run=server -f - <<<"$(mcpserver wa-s11 ', mcpPort: 9000, env: [{name: MODE, value: x}], args: ["--x"], resourceOverrides: {proxyDeployment: {podTemplateMetadataOverrides: {labels: {ambitproject.dev/front-door: "true"}}}}')"
  refused "$t 8n a person: an MCPRemoteProxy" "Ambit does not use MCPRemoteProxy" kubectl --as=wa-field-person -n "$NS" create -f - <<<'{apiVersion: toolhive.stacklok.dev/v1beta1, kind: MCPRemoteProxy, metadata: {name: wa-rp}, spec: {remoteUrl: "https://mcp.example.com/mcp"}}'
  refused "$t 8o a person: a VirtualMCPServer with the default outgoing authentication" "Ambit does not use VirtualMCPServer" kubectl --as=wa-field-person -n "$NS" create -f - <<<'{apiVersion: toolhive.stacklok.dev/v1beta1, kind: VirtualMCPServer, metadata: {name: wa-vmcp-default}, spec: {groupRef: {name: wa-grp}, incomingAuth: {type: anonymous}}}'
  kubectl -n "$NS" delete mcpserver wa-s9 --ignore-not-found >/dev/null
  kubectl -n "$NS" delete rolebinding wa-th-field --ignore-not-found >/dev/null; kubectl -n "$NS" delete role wa-th-field --ignore-not-found >/dev/null
  pass "$t 8: nobody (a person without Secret read, the controller's account, the operator's account) sets a Secret reference of an MCPServer that Ambit does not use, or creates a ToolHive kind that Ambit does not use; spec.secrets and an MCPServer as the controller writes it pass"

  # 2 · the router Deployment (only with the router on)
  if kubectl -n "$NS" get deploy ambit-router >/dev/null 2>&1; then
    local m2="may change only spec.replicas of ambit-router"
    # a change of the pod template or the account is refused by both policies (either message is a refusal by Ambit's policies)
    refused "$t 2a controller changes the account of ambit-router" "ValidatingAdmissionPolicy 'ambit-" as "$NS:ambit-controller" -n "$NS" patch deploy ambit-router --type merge -p '{"spec":{"template":{"spec":{"serviceAccountName":"default"}}}}'
    refused "$t 2a2 controller changes the account of ambit-router to a component's" "ValidatingAdmissionPolicy 'ambit-" as "$NS:ambit-controller" -n "$NS" patch deploy ambit-router --type merge -p '{"spec":{"template":{"spec":{"serviceAccountName":"ambit-agentgateway"}}}}'
    refused "$t 2b controller changes the pod template of ambit-router" "ValidatingAdmissionPolicy 'ambit-" as "$NS:ambit-controller" -n "$NS" patch deploy ambit-router --type merge -p '{"spec":{"template":{"metadata":{"annotations":{"wa":"1"}}}}}'
    refused "$t 2c controller changes the strategy of ambit-router and scales it" "$m2" as "$NS:ambit-controller" -n "$NS" patch deploy ambit-router --type merge -p '{"spec":{"replicas":1,"strategy":{"type":"Recreate","rollingUpdate":null}}}'
    refused "$t 2c2 controller changes the labels of the Deployment ambit-router" "$m2" as "$NS:ambit-controller" -n "$NS" patch deploy ambit-router --type merge -p '{"metadata":{"labels":{"wa":"1"}}}'
    refused "$t 2c3 controller sets more replicas than routing.router.replicas" "$m2" as "$NS:ambit-controller" -n "$NS" patch deploy ambit-router --type merge -p '{"spec":{"replicas":1000}}'
    local cur; cur=$(kubectl -n "$NS" get deploy ambit-router -o jsonpath='{.spec.replicas}')
    allowed "$t 2d controller scales ambit-router" as "$NS:ambit-controller" -n "$NS" patch deploy ambit-router --type merge -p "{\"spec\":{\"replicas\":$((cur + 1))}}"
    allowed "$t 2e controller sets the replicas of ambit-router back" as "$NS:ambit-controller" -n "$NS" patch deploy ambit-router --type merge -p "{\"spec\":{\"replicas\":$cur}}"
    pass "$t 2: the controller may change only spec.replicas of ambit-router"
  else
    echo "SKIP: $t 2: no ambit-router in this install"
  fi

  # 3 · workloads that run as the account of a component
  at_case_where "3a-3w" AT-SECRET-04
  local m3="may not create or change a workload that runs as the account of an Ambit component"
  for sa in "${COMPONENTS[@]}"; do
    refused "$t 3a toolhive-operator: Deployment as $sa" "$m3|$M9_OP" as "$NS:toolhive-operator" -n "$NS" create -f - <<<"$(workload Deployment "wa-d-$sa" "$sa")"
  done
  refused "$t 3b ambit-agentgateway: Deployment as toolhive-operator" "$m3|$M9_GW" as "$NS:ambit-agentgateway" -n "$NS" create -f - <<<"$(workload Deployment wa-d1 toolhive-operator)"
  refused "$t 3c ambit-agentgateway: DaemonSet as ambit-agentgateway" "$m3|$M9_GW" as "$NS:ambit-agentgateway" -n "$NS" create -f - <<<"$(workload DaemonSet wa-ds1 ambit-agentgateway)"
  for k in Deployment StatefulSet DaemonSet ReplicaSet ReplicationController Job CronJob Pod; do
    refused "$t 3d a service account of the namespace: $k as ambit-console" "$m3" as "$NS:wa-writer" -n "$NS" create -f - <<<"$(workload "$k" "wa-$(tr 'A-Z' 'a-z' <<<"$k")" ambit-console)"
  done
  refused "$t 3e a service account of the grants namespace: Deployment as ambit-console" "$m3" as "$GRANTS:wa-writer" -n "$GRANTS" create -f - <<<"$(workload Deployment wa-g1 ambit-console)"
  refused "$t 3f a service account of the grants namespace: Deployment in the release namespace as ambit-controller" "$m3" as "$GRANTS:wa-writer" -n "$NS" create -f - <<<"$(workload Deployment wa-g2 ambit-controller)"
  # Changes: the account may not change to a component's; a workload that runs as a component's may stay as it is.
  # the deprecated field name of the same setting
  refused "$t 3d2 a service account of the namespace: Deployment that sets only the deprecated serviceAccount field" "$m3" as "$NS:wa-writer" -n "$NS" create -f - <<<"$(workload Deployment wa-dep ambit-console | sed 's/serviceAccountName:/serviceAccount:/')"
  allowed "$t 3g a person: Deployment as ambit-console" kubectl -n "$NS" create -f - <<<"$(workload Deployment wa-person ambit-console)"
  allowed "$t 3h a person: Deployment as an ordinary account" kubectl -n "$NS" create -f - <<<"$(workload Deployment wa-plain default)"
  refused "$t 3i a service account of the namespace: changes the account of a Deployment to ambit-dex" "$m3" as "$NS:wa-writer" -n "$NS" patch deploy wa-plain --type merge -p '{"spec":{"template":{"spec":{"serviceAccountName":"ambit-dex"}}}}'
  allowed "$t 3j a service account of the namespace: scales the Deployment that runs as ambit-console" as "$NS:wa-writer" -n "$NS" patch deploy wa-person --type merge -p '{"spec":{"replicas":0,"minReadySeconds":1}}'
  refused "$t 3k a service account of the namespace: changes ambit-console's Deployment to ambit-dex" "$m3" as "$NS:wa-writer" -n "$NS" patch deploy wa-person --type merge -p '{"spec":{"template":{"spec":{"serviceAccountName":"ambit-dex"}}}}'
  allowed "$t 3l a service account of the namespace: Deployment as an ordinary account" as "$NS:wa-writer" -n "$NS" create -f - <<<"$(workload Deployment wa-own wa-own-account)"
  allowed "$t 3m an account of another namespace (Argo CD, Flux): Deployment as ambit-console" as "$OTHER:wa-argo" -n "$NS" create -f - <<<"$(workload Deployment wa-argo ambit-console)"
  allowed "$t 3n a kube-system account: Deployment as ambit-console" as kube-system:wa-kube -n "$NS" create -f - <<<"$(workload Deployment wa-kube ambit-console)"
  allowed "$t 3o a person: Job as ambit-console" kubectl -n "$NS" create -f - <<<"$(workload Job wa-job ambit-console)"
  # The pod spec of a workload that runs as a component's account stays as it is for a service account of the namespace.
  refused "$t 3p a service account of the namespace: changes the image of the Deployment that runs as ambit-console" "$m3" as "$NS:wa-writer" -n "$NS" patch deploy wa-person --type merge -p '{"spec":{"template":{"spec":{"containers":[{"name":"c","image":"busybox:1.36"}]}}}}'
  refused "$t 3v toolhive-operator: changes the pod template annotations of the Deployment that runs as ambit-console" "$m3|$M9_OP" as "$NS:toolhive-operator" -n "$NS" patch deploy wa-person --type merge -p '{"spec":{"template":{"metadata":{"annotations":{"wa-test":"1"}}}}}'
  refused "$t 3w toolhive-operator: moves the Deployment that runs as ambit-console to the account default with another image" "$m3|$M9_OP" as "$NS:toolhive-operator" -n "$NS" patch deploy wa-person --type merge -p '{"spec":{"template":{"spec":{"serviceAccountName":"default","containers":[{"name":"c","image":"busybox:1.36"}]}}}}'
  allowed "$t 3q a person: a Pod that runs as ambit-console" kubectl -n "$NS" create -f - <<<"$(workload Pod wa-pod ambit-console)"
  refused "$t 3r a service account of the namespace: adds an ephemeral container to that Pod" "$m3" as "$NS:wa-writer" -n "$NS" patch pod wa-pod --subresource=ephemeralcontainers --type merge -p '{"spec":{"ephemeralContainers":[{"name":"dbg","image":"busybox"}]}}'
  # The gateway's account: only the agentgateway controller (which makes the gateway Deployments) may use it.
  refused "$t 3s toolhive-operator: Deployment as the gateway's account ambit" "$m3|$M9_OP" as "$NS:toolhive-operator" -n "$NS" create --dry-run=server -f - <<<"$(workload Deployment wa-gw ambit)"
  refused "$t 3t a service account of the namespace: Deployment as the gateway's account ambit" "$m3" as "$NS:wa-writer" -n "$NS" create --dry-run=server -f - <<<"$(workload Deployment wa-gw ambit)"
  # (a gateway's Deployment is named like its account, policy 9: the name ambit is free in the grants namespace, which is one of Ambit's namespaces)
  allowed "$t 3u the agentgateway controller: Deployment as the gateway's account ambit" as "$NS:ambit-agentgateway" -n "$GRANTS" create --dry-run=server -f - <<<"$(workload Deployment ambit ambit)"
  kubectl -n "$NS" delete deploy,sts,ds,rs,job,cronjob,pod -l 'app in (wa-person,wa-plain,wa-own,wa-argo,wa-kube,wa-job,wa-pod)' --ignore-not-found >/dev/null
  kubectl -n "$NS" delete deploy wa-person wa-plain wa-own wa-argo wa-kube --ignore-not-found >/dev/null; kubectl -n "$NS" delete pod wa-pod --ignore-not-found >/dev/null; kubectl -n "$NS" delete job wa-job --ignore-not-found >/dev/null
  pass "$t 3: no service account of Ambit's namespaces starts a workload as a component's account; people, other namespaces and unchanged accounts pass"

  # 4 · Pod Security: no component starts a privileged or hostPath pod. The Deployment is accepted; its pod is not.
  at_case_where "4c-4f" AT-SECRET-04
  local priv='serviceAccountName: ambit-console, containers: [{name: c, image: busybox, command: [sleep, "1"], securityContext: {privileged: true}}]'
  local hostp='serviceAccountName: default, containers: [{name: c, image: busybox, command: [sleep, "1"], volumeMounts: [{name: h, mountPath: /h}]}], volumes: [{name: h, hostPath: {path: /etc}}]'
  local spec
  rs_failure() { kubectl -n "$NS" get rs -l "app=$1" -o jsonpath='{.items[0].status.conditions[?(@.type=="ReplicaFailure")].message}'; }
  for i in 1 2; do
    spec=$priv; [[ $i == 2 ]] && spec=$hostp
    kubectl -n "$NS" create -f - >/dev/null <<<"{apiVersion: apps/v1, kind: Deployment, metadata: {name: wa-ps$i}, spec: {replicas: 1, selector: {matchLabels: {app: wa-ps$i}}, template: {metadata: {labels: {app: wa-ps$i}}, spec: {$spec}}}}" ||
      fail "$t 4: the Deployment itself must be accepted"
    wait_for 60 "rs_failure wa-ps$i | grep 'violates PodSecurity \"baseline' >/dev/null" || fail "$t 4: the pod of wa-ps$i was not refused by Pod Security baseline: $(rs_failure wa-ps$i)"
    [[ -z $(kubectl -n "$NS" get pods -l app=wa-ps$i -o name) ]] || fail "$t 4: a pod of wa-ps$i exists"
  done
  refused "$t 4c a person: privileged pod" 'violates PodSecurity "baseline' kubectl -n "$NS" create -f - <<<"{apiVersion: v1, kind: Pod, metadata: {name: wa-ps3}, spec: {$priv}}"
  refused "$t 4d a person: hostNetwork pod" 'violates PodSecurity "baseline' kubectl -n "$NS" create -f - <<<"{apiVersion: v1, kind: Pod, metadata: {name: wa-ps4}, spec: {hostNetwork: true, containers: [{name: c, image: busybox}]}}"
  refused "$t 4e a person: hostPath pod in the grants namespace" 'violates PodSecurity "baseline' kubectl -n "$GRANTS" create -f - <<<"{apiVersion: v1, kind: Pod, metadata: {name: wa-ps5}, spec: {$hostp}}"
  allowed "$t 4f a person: an ordinary pod passes" kubectl -n "$NS" create -f - <<<"{apiVersion: v1, kind: Pod, metadata: {name: wa-ps6}, spec: {nodeSelector: {wa-test: never}, containers: [{name: c, image: busybox}]}}"
  kubectl -n "$NS" delete deploy wa-ps1 wa-ps2 --ignore-not-found >/dev/null; kubectl -n "$NS" delete pod wa-ps6 --ignore-not-found >/dev/null
  pass "$t 4: privileged, hostNetwork and hostPath pods are refused by Pod Security (baseline); an ordinary pod is not"

  # 5 · host settings in the workloads that Ambit's accounts make: refused by the policy itself, with or without the namespace label.
  at_case_where "5g-5h" AT-SECRET-04
  local m5="may not start a pod with a privileged container, a host namespace, a host path, a host port or an added capability"
  dep() { echo "{apiVersion: apps/v1, kind: Deployment, metadata: {name: wa-hs}, spec: {replicas: 0, selector: {matchLabels: {app: wa-hs}}, template: {metadata: {labels: {app: wa-hs}}, spec: {nodeSelector: {wa-test: never}, $1}}}}"; }
  local plain='serviceAccountName: wa-own-account, containers: [{name: c, image: busybox, command: [sleep, "1"]}]'
  local hs
  local hpriv='serviceAccountName: default, containers: [{name: c, image: busybox, command: [sleep, "1"], securityContext: {privileged: true}}]'
  local hhostp='serviceAccountName: default, containers: [{name: c, image: busybox, command: [sleep, "1"], volumeMounts: [{name: h, mountPath: /h}]}], volumes: [{name: h, hostPath: {path: /etc}}]'
  pod_direct() { echo "{apiVersion: v1, kind: Pod, metadata: {name: wa-hs-pod}, spec: {$1}}"; }
  # Policy 9 lets the operator start only the proxy Deployment of a name (as <name>-proxy-runner) and the agentgateway controller only a Deployment that
  # runs as the account of its own name: the Deployment wa-hs of these two runs as that account, so that only the host-settings policy speaks.
  depa() { local u=$1; shift; local a=wa-own-account; [[ $u == "$NS:toolhive-operator" ]] && a=wa-hs-proxy-runner; [[ $u == "$NS:ambit-agentgateway" ]] && a=wa-hs
    dep "$@" | sed "s/serviceAccountName: [a-z-]*/serviceAccountName: $a/"; }
  host_cases() {
    local u=$1 x=$2
    refused "$t 5a$x $u: privileged container" "$m5" as "$u" -n "$NS" create --dry-run=server -f - <<<"$(depa "$u" "$hpriv")"
    refused "$t 5b$x $u: hostPath volume" "$m5" as "$u" -n "$NS" create --dry-run=server -f - <<<"$(depa "$u" "$hhostp")"
    refused "$t 5c$x $u: hostNetwork" "$m5" as "$u" -n "$NS" create --dry-run=server -f - <<<"$(depa "$u" 'serviceAccountName: wa-own-account, hostNetwork: true, containers: [{name: c, image: busybox}]')"
    refused "$t 5d$x $u: a host port" "$m5" as "$u" -n "$NS" create --dry-run=server -f - <<<"$(depa "$u" 'serviceAccountName: wa-own-account, containers: [{name: c, image: busybox, ports: [{containerPort: 80, hostPort: 80}]}]')"
    refused "$t 5e$x $u: an init container with SYS_ADMIN" "$m5" as "$u" -n "$NS" create --dry-run=server -f - <<<"$(depa "$u" 'serviceAccountName: wa-own-account, initContainers: [{name: i, image: busybox, securityContext: {capabilities: {add: [SYS_ADMIN]}}}], containers: [{name: c, image: busybox}]')"
    allowed "$t 5f$x $u: an ordinary Deployment, and NET_BIND_SERVICE with drop ALL" as "$u" -n "$NS" create --dry-run=server -f - <<<"$(depa "$u" 'serviceAccountName: wa-own-account, containers: [{name: c, image: busybox, securityContext: {capabilities: {drop: [ALL], add: [NET_BIND_SERVICE]}}}]')"
  }
  # Direct Pod admission under each component identity (with the namespace label off, so the host-settings policy is the
  # refusal): privileged, host-network and host-path Pods are refused, an ordinary Pod passes.
  pod_host_cases() {
    local u=$1 x=$2
    refused "$t 5ap$x $u: privileged Pod" "$m5" as "$u" -n "$NS" create --dry-run=server -f - <<<"$(pod_direct "$hpriv")"
    refused "$t 5bp$x $u: hostPath Pod" "$m5" as "$u" -n "$NS" create --dry-run=server -f - <<<"$(pod_direct "$hhostp")"
    refused "$t 5cp$x $u: hostNetwork Pod" "$m5" as "$u" -n "$NS" create --dry-run=server -f - <<<"$(pod_direct 'serviceAccountName: default, hostNetwork: true, containers: [{name: c, image: busybox, command: [sleep, "1"]}]')"
    allowed "$t 5fp$x $u: an ordinary Pod" as "$u" -n "$NS" create --dry-run=server -f - <<<"$(pod_direct 'serviceAccountName: default, containers: [{name: c, image: busybox, command: [sleep, "1"]}]')"
  }
  host_cases "$NS:toolhive-operator" a
  host_cases "$NS:wa-writer" b
  local ci=0
  for sa in "${COMPONENTS[@]}"; do
    [[ "$sa" == toolhive-operator ]] && continue
    ci=$((ci + 1)); host_cases "$NS:$sa" "x$ci"
  done
  # The same without the namespace label (plain Helm installs, older Argo CD files, other gateway namespaces).
  kubectl label ns "$NS" pod-security.kubernetes.io/enforce- >/dev/null
  host_cases "$NS:toolhive-operator" c
  ci=0
  for sa in "${COMPONENTS[@]}"; do
    [[ "$sa" == toolhive-operator ]] && continue
    ci=$((ci + 1)); host_cases "$NS:$sa" "y$ci"
  done
  ci=0
  for sa in "${COMPONENTS[@]}"; do
    [[ $sa == toolhive-operator || $sa == ambit-agentgateway ]] && continue   # policy 9 refuses a Pod of these two (cases O8 and A6 of part 9)
    ci=$((ci + 1)); pod_host_cases "$NS:$sa" "p$ci"
  done
  refused "$t 5g a service account of the namespace: hostNetwork Pod (the namespace label would refuse it first)" "$m5" as "$NS:wa-writer" -n "$NS" create --dry-run=server -f - <<<"{apiVersion: v1, kind: Pod, metadata: {name: wa-hs}, spec: {hostNetwork: true, containers: [{name: c, image: busybox}]}}"
  allowed "$t 5h a person: a privileged Pod is not limited by the policy (only by the label)" kubectl -n "$NS" create --dry-run=server -f - <<<"{apiVersion: v1, kind: Pod, metadata: {name: wa-hs}, spec: {$priv}}"
  kubectl label ns "$NS" pod-security.kubernetes.io/enforce=baseline >/dev/null
  pass "$t 5: a service account of Ambit's namespaces starts no pod with host settings, also without the namespace label; ordinary workloads pass"
  creators "$t"
  creators_e2e "$t"
}

# ---------------------------------------------------------------------------------------------------------------------------
# 9 · Policy 9 (ambit-workload-creators): which accounts each creator of workloads may start workloads as. Dry runs as the real accounts
# of the release (the ToolHive operator, the agentgateway controller), the account of a made-up MCP server proxy (wa9-proxy-runner: the
# role wa-writer, as for the other accounts of part 5), another account of the namespace, a person, Argo CD and a controller of kube-system.
# The objects that an update changes are made first, by the administrator (no policy limits the administrator). The ids are those of the
# build plan (O: operator, P: proxy, A: agentgateway controller, W: other account, H: person, X: other namespace, K: kube-system).
creators() {
  local t=$1 op="$NS:toolhive-operator" px="$NS:wa9-proxy-runner" ag="$NS:ambit-agentgateway" wr="$NS:wa-writer"
  local sa sas=(wa9-sa wa9-proxy-runner wa9-gw wa9-g1 wa9-foo wa9-own wa9x-proxy-runner wa9-ambit)
  kubectl -n "$NS" delete deploy,sts,ds,rs,rc,job,cronjob,pod -l wa9=1 --ignore-not-found >/dev/null
  for sa in "${sas[@]}"; do for n in "$NS" "$GRANTS"; do kubectl -n "$n" create serviceaccount "$sa" --dry-run=client -o yaml | kubectl apply -f - >/dev/null; done; done
  kubectl -n "$NS" create configmap wa9-owner --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  local uid; uid=$(kubectl -n "$NS" get configmap wa9-owner -o jsonpath='{.metadata.uid}')
  # mk KIND NAME ACCOUNT [NAMESPACE]: a workload that starts no pod, made by the administrator; the label wa9=1 lets the test delete it
  mk() { local ns=${4:-$NS}; toolhive_workload "$1" "$2" "$3" | sed 's|metadata: {name: \([a-z0-9-]*\)}|metadata: {name: \1, labels: {wa9: "1"}}|' | kubectl -n "$ns" apply -f - >/dev/null; }
  # new KIND NAME ACCOUNT: the manifest of a workload to create (dry run)
  new() { toolhive_workload "$1" "$2" "$3"; }
  local img='{"spec":{"template":{"spec":{"containers":[{"name":"c","image":"busybox:1.36"}]}}}}'
  local lab='{"metadata":{"labels":{"wa9-label":"1"}}}'
  local own="{\"metadata\":{\"ownerReferences\":[{\"apiVersion\":\"v1\",\"kind\":\"ConfigMap\",\"name\":\"wa9-owner\",\"uid\":\"$uid\"}]}}"
  mk StatefulSet wa9 wa9-sa; mk Deployment wa9 wa9-proxy-runner; mk Deployment wa9-foo wa9-foo; mk Deployment wa9-gw wa9-gw; mk Deployment wa9-g1 wa9-g1; mk Deployment wa9-g2 wa9-foo
  mk Deployment wa9-px wa9x-proxy-runner; mk Deployment wa9-own wa9-own; mk Pod wa9-pod wa9x-proxy-runner

  # The ToolHive operator
  allowed "$t 9 O1 the operator: the proxy Deployment as <server>-proxy-runner" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9-new wa9-new-proxy-runner)"
  refused "$t 9 O2 the operator: Deployment as another server's proxy account" "$M9_OP" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9-new wa9-other-proxy-runner)"
  refused "$t 9 O3 the operator: Deployment as <server>-sa" "$M9_OP" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9-new wa9-new-sa)"
  allowed "$t 9 O4 the operator: StatefulSet <server> as <server>-sa with 0 replicas" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(new StatefulSet wa9-new wa9-new-sa)"
  allowed "$t 9 O17 the operator: the same in another of Ambit's namespaces" as "$op" -n "$GRANTS" create --dry-run=server -f - <<<"$(new StatefulSet wa9-new wa9-new-sa)"
  refused "$t 9 O5 the operator: StatefulSet as <server>-sa with 1 replica" "$M9_OP" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(new StatefulSet wa9-new wa9-new-sa | sed 's/replicas: 0/replicas: 1/')"
  refused "$t 9 O6 the operator: StatefulSet as <server>-proxy-runner" "$M9_OP" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(new StatefulSet wa9-new wa9-new-proxy-runner)"
  refused "$t 9 O7 the operator: Deployment as a person's gateway account" "$M9_OP" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9-new wa9-gw)"
  refused "$t 9 O7 the operator: Deployment as <name>-vmcp" "$M9_OP" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9-new wa9-new-vmcp)"
  for k in DaemonSet ReplicaSet ReplicationController Job CronJob Pod; do
    refused "$t 9 O8 the operator: $k as <server>-sa" "$M9_OP" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(new "$k" wa9-new wa9-sa)"
  done
  refused "$t 9 O9 the operator: scale an existing StatefulSet" "$M9_OP" as "$op" -n "$NS" patch --dry-run=server statefulset wa9 --type=merge -p '{"spec":{"replicas":1}}'
  refused "$t 9 O10 the operator: change the pod template of an existing StatefulSet" "$M9_OP" as "$op" -n "$NS" patch --dry-run=server statefulset wa9 --type=strategic -p "$img"
  allowed "$t 9 O11 the operator: a label on a StatefulSet" as "$op" -n "$NS" patch --dry-run=server statefulset wa9 --type=merge -p "$lab"
  allowed "$t 9 O15 the operator: an owner reference on a Deployment of another account" as "$op" -n "$NS" patch --dry-run=server deployment wa9-foo --type=merge -p "$own"
  allowed "$t 9 O15 the operator: a label on a Deployment of another account" as "$op" -n "$NS" patch --dry-run=server deployment wa9-foo --type=merge -p "$lab"
  allowed "$t 9 O12 the operator: change the pod template of the proxy Deployment" as "$op" -n "$NS" patch --dry-run=server deployment wa9 --type=strategic -p "$img"
  allowed "$t 9 O12b the operator: scale the proxy Deployment" as "$op" -n "$NS" patch --dry-run=server deployment wa9 --type=merge -p '{"spec":{"replicas":2}}'
  refused "$t 9 O13 the operator: only the deprecated field serviceAccount, as another proxy account" "$M9_OP" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9-new wa9-other-proxy-runner | sed 's/serviceAccountName:/serviceAccount:/')"
  allowed "$t 9 O13b the operator: only the deprecated field serviceAccount, as its own proxy account" as "$op" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9-new wa9-new-proxy-runner | sed 's/serviceAccountName:/serviceAccount:/')"
  refused "$t 9 O14 the operator: change the pod template of a Deployment of another account" "$M9_OP" as "$op" -n "$NS" patch --dry-run=server deployment wa9-foo --type=strategic -p "$img"
  refused "$t 9 O16 the operator: move a gateway's Deployment to a proxy account" "$M9_OP" as "$op" -n "$NS" patch --dry-run=server deployment wa9-gw --type=strategic -p '{"spec":{"template":{"spec":{"serviceAccountName":"wa9-gw-proxy-runner"}}}}'

  # The account of an MCP server proxy (server wa9)
  allowed "$t 9 P1 the proxy: a label on its own StatefulSet" as "$px" -n "$NS" patch --dry-run=server statefulset wa9 --type=merge -p "$lab"
  allowed "$t 9 P1b the proxy: the replicas of its own StatefulSet" as "$px" -n "$NS" patch --dry-run=server statefulset wa9 --type=merge -p '{"spec":{"replicas":1}}'
  refused "$t 9 P2 the proxy: Deployment as <server>-sa" "$M9_PX" as "$px" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9 wa9-sa)"
  refused "$t 9 P3 the proxy: Pod as <server>-sa" "$M9_PX" as "$px" -n "$NS" create --dry-run=server -f - <<<"$(new Pod wa9-new wa9-sa)"
  refused "$t 9 P5 the proxy: Job as <server>-sa" "$M9_PX" as "$px" -n "$NS" create --dry-run=server -f - <<<"$(new Job wa9-new wa9-sa)"
  refused "$t 9 P4 the proxy: its StatefulSet in another of Ambit's namespaces" "$M9_PX" as "$px" -n "$GRANTS" create --dry-run=server -f - <<<"$(new StatefulSet wa9 wa9-sa)"
  refused "$t 9 P6 the proxy: change the pod template of its own proxy Deployment" "$M9_PX" as "$px" -n "$NS" patch --dry-run=server deployment wa9 --type=strategic -p "$img"

  # The agentgateway controller
  allowed "$t 9 A1 the controller: Deployment of a gateway" as "$ag" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9-gw2 wa9-gw2)"
  allowed "$t 9 A2 the controller: DaemonSet of a gateway" as "$ag" -n "$NS" create --dry-run=server -f - <<<"$(new DaemonSet wa9-gw2 wa9-gw2)"
  refused "$t 9 A3 the controller: Deployment of a gateway as another account" "$M9_GW" as "$ag" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9-gw2 wa9-foo)"
  refused "$t 9 A4 the controller: Deployment named and running as x-proxy-runner" "$M9_GW" as "$ag" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9y-proxy-runner wa9y-proxy-runner)"
  refused "$t 9 A5 the controller: Deployment named and running as x-sa" "$M9_GW" as "$ag" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9y-sa wa9y-sa)"
  for k in StatefulSet Job Pod; do
    refused "$t 9 A6 the controller: $k as its own name" "$M9_GW" as "$ag" -n "$NS" create --dry-run=server -f - <<<"$(new "$k" wa9-g1 wa9-g1)"
  done
  allowed "$t 9 A7 the controller: change the pod template of a gateway" as "$ag" -n "$NS" patch --dry-run=server deployment wa9-g1 --type=strategic -p "$img"
  allowed "$t 9 A7b the controller: the Deployment ambit as ambit (another of Ambit's namespaces: the name is free there)" as "$ag" -n "$GRANTS" create --dry-run=server -f - <<<"$(new Deployment ambit ambit)"
  # (named like its account, in the grants namespace where the name is free: policy 9 allows it, so only policy 3 speaks)
  refused "$t 9 A8 the controller: Deployment as ambit-console" "may not create or change a workload that runs as the account of an Ambit component" as "$ag" -n "$GRANTS" create --dry-run=server -f - <<<"$(new Deployment ambit-console ambit-console)"
  refused "$t 9 A9 the controller: move a Deployment of another account to its own name" "$M9_GW" as "$ag" -n "$NS" patch --dry-run=server deployment wa9-g2 --type=strategic -p '{"spec":{"template":{"spec":{"serviceAccountName":"wa9-g2"}}}}'
  allowed "$t 9 A10 the controller: a label on another Deployment" as "$ag" -n "$NS" patch --dry-run=server deployment wa9-foo --type=merge -p "$lab"

  # Another account of the release namespace and of the grants namespace
  refused "$t 9 W1 another account: Deployment as x-proxy-runner" "$M9_OTHERS" as "$wr" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9-new wa9x-proxy-runner)"
  refused "$t 9 W1b another account of the grants namespace: Deployment as x-proxy-runner" "$M9_OTHERS" as "$GRANTS:wa-writer" -n "$GRANTS" create --dry-run=server -f - <<<"$(new Deployment wa9-new wa9x-proxy-runner)"
  allowed "$t 9 W2 another account: Deployment as its own account" as "$wr" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9-new wa9-own)"
  refused "$t 9 W3 another account: change a Deployment's account to a proxy account" "$M9_OTHERS" as "$wr" -n "$NS" patch --dry-run=server deployment wa9-own --type=strategic -p '{"spec":{"template":{"spec":{"serviceAccountName":"wa9x-proxy-runner"}}}}'
  allowed "$t 9 W4 another account: scale a proxy Deployment" as "$wr" -n "$NS" patch --dry-run=server deployment wa9-px --type=merge -p '{"spec":{"replicas":2}}'
  refused "$t 9 W5 another account: change the pod template of a proxy Deployment" "$M9_OTHERS" as "$wr" -n "$NS" patch --dry-run=server deployment wa9-px --type=strategic -p "$img"
  refused "$t 9 W6 another account: an ephemeral container on a pod that runs as x-proxy-runner" "$M9_OTHERS" as "$wr" -n "$NS" patch --dry-run=server pod wa9-pod --subresource=ephemeralcontainers --type=merge -p '{"spec":{"ephemeralContainers":[{"name":"dbg","image":"busybox"}]}}'

  # A person, an account of another namespace, a controller of kube-system: not limited
  allowed "$t 9 H1 a person: Deployment as x-proxy-runner" kubectl -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9-new wa9x-proxy-runner)"
  allowed "$t 9 X1 an account of another namespace (Argo CD): Deployment as x-proxy-runner" as "$OTHER:wa-argo" -n "$NS" create --dry-run=server -f - <<<"$(new Deployment wa9-new wa9x-proxy-runner)"
  allowed "$t 9 K1 a controller of kube-system: Pod as x-proxy-runner" as kube-system:wa-kube -n "$NS" create --dry-run=server -f - <<<"$(new Pod wa9-new wa9x-proxy-runner)"

  kubectl -n "$NS" delete deploy,sts,ds,rs,rc,job,cronjob,pod -l wa9=1 --ignore-not-found >/dev/null
  kubectl -n "$NS" delete configmap wa9-owner --ignore-not-found >/dev/null
  for sa in "${sas[@]}"; do kubectl -n "$NS" delete serviceaccount "$sa" --ignore-not-found >/dev/null; kubectl -n "$GRANTS" delete serviceaccount "$sa" --ignore-not-found >/dev/null; done
  pass "$t 9: policy 9 limits what the ToolHive operator, an MCP server proxy account and the agentgateway controller start, and that no other account of Ambit's namespaces starts a workload as <server>-proxy-runner; people, other namespaces and kube-system are not limited (cases O, P, A, W, H, X, K)"
}

# 9 (end to end) · E1 a person's MCPServer that names its own service account: the operator may not start its StatefulSet as that account (the log
# shows policy 9, no StatefulSet exists), and E5 a person's Gateway in the release namespace gets its Deployment, also again after deletion.
creators_e2e() {
  local t=$1 i
  kubectl -n "$NS" apply -f - >/dev/null <<YAML
{apiVersion: toolhive.stacklok.dev/v1beta1, kind: MCPServer, metadata: {name: wa-e1}, spec: {image: $MCP_IMG, transport: stdio, serviceAccount: wa-e1-account}}
YAML
  # grep -c reads the whole log: with pipefail, grep -q would end the pipeline early and report a failure when the log is long.
  wait_for 240 '[[ $(kubectl -n "$NS" logs deploy/toolhive-operator --tail=-1 2>&1 | grep wa-e1 | grep -c "ambit-workload-creators") -gt 0 ]]' || { kubectl -n "$NS" logs deploy/toolhive-operator --tail=40 >&2 || true; fail "$t E1: the operator's log does not show policy 9 for the MCPServer that names its own service account"; }
  for i in 1 2 3; do
    [[ -z $(kubectl -n "$NS" get sts wa-e1 -o name 2>/dev/null) ]] || fail "$t E1: a StatefulSet exists for the MCPServer that names its own service account"
    sleep 5
  done
  kubectl -n "$NS" delete mcpserver wa-e1 --ignore-not-found --wait=true --timeout=120s >/dev/null
  wait_for 120 '[[ -z $(kubectl -n "$NS" get deploy,sa -o name | grep -E "/wa-e1" || true) ]]' || fail "$t E1: the objects of wa-e1 are still there"
  pass "$t E1: an MCPServer that names its own service account: the operator's write of its StatefulSet is refused by policy 9 (the log shows it), and no StatefulSet exists"
  kubectl -n "$NS" apply -f - >/dev/null <<YAML
{apiVersion: gateway.networking.k8s.io/v1, kind: Gateway, metadata: {name: wa-e5}, spec: {gatewayClassName: agentgateway, listeners: [{name: http, protocol: HTTP, port: 18999, allowedRoutes: {namespaces: {from: Same}}}]}}
YAML
  wait_for 240 'kubectl -n "$NS" get deploy wa-e5' || { kubectl -n "$NS" logs deploy/ambit-agentgateway --tail=30 >&2 || true; fail "$t E5: the agentgateway controller made no Deployment for the Gateway wa-e5"; }
  [[ $(kubectl -n "$NS" get deploy wa-e5 -o jsonpath='{.spec.template.spec.serviceAccountName}') == wa-e5 ]] || fail "$t E5: the Deployment wa-e5 does not run as the account wa-e5"
  kubectl -n "$NS" delete deploy wa-e5 >/dev/null
  wait_for 240 '[[ -n $(kubectl -n "$NS" get deploy wa-e5 -o name 2>/dev/null) ]]' || fail "$t E5: the controller did not make the Deployment of the Gateway wa-e5 again after its deletion"
  kubectl -n "$NS" delete gateway wa-e5 --ignore-not-found --wait=true --timeout=120s >/dev/null
  wait_for 120 '[[ -z $(kubectl -n "$NS" get deploy,sa,svc -o name | grep -E "/wa-e5$" || true) ]]' || fail "$t E5: the objects of the Gateway wa-e5 are still there"
  pass "$t E5: a person's Gateway in the release namespace gets its Deployment (account wa-e5), and the controller makes it again after its deletion"
}

# ---------------------------------------------------------------------------------------------------------------------------
# What must keep working: an MCP server starts (ToolHive makes its workloads), the LLM router scales, every component restarts.
works() {
  local t=$1
  # MCP server: a Server object makes an MCPServer; ToolHive makes a StatefulSet and a proxy Deployment with their own accounts.
  kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Server
metadata: { name: wa-time }
spec: { displayName: Time, image: $MCP_IMG, transport: stdio }
YAML
  mcp_phase() { kubectl -n "$NS" get mcpserver wa-time -o jsonpath='{.status.phase}'; }
  mcp_pods() { kubectl -n "$NS" get pods --no-headers | awk '$1 ~ /^wa-time-/ && $3 == "Running"'; }
  wait_for 300 '[[ $(mcp_phase) == Ready ]]' || { kubectl -n "$NS" get mcpserver wa-time -o yaml >&2 || true; fail "$t: the MCP server did not become Ready"; }
  wait_for 300 '[[ $(mcp_pods | wc -l) -ge 2 ]]' || fail "$t: the MCP server's pods do not run"
  local sas; sas=$(kubectl -n "$NS" get pods -o jsonpath='{range .items[*]}{.metadata.name}={.spec.serviceAccountName}{"\n"}{end}' | grep '^wa-time' || true)
  [[ -n $sas ]] && ! grep -qE '=(ambit-|toolhive-operator)' <<<"$sas" || fail "$t: the MCP server's pods run as $sas"
  pass "$t: an MCP server started (ToolHive made its workloads under the policies and the Pod Security level): $(tr '\n' ' ' <<<"$sas")"
  # The rules of the Role that ToolHive's operator makes for the proxy account (ToolHive 0.79: it may get, watch and patch only its own StatefulSet,
  # get, patch and delete only its two Services, read pods and attach to <server>-0; made at run time: a chart test cannot pin them): the
  # list that `kubectl auth can-i --list` shows must equal the expected set, so a resource or a verb that a ToolHive release adds
  # fails here (issue 822). The rights that every account has (self-review, discovery, and what Kubernetes itself grants to all
  # service accounts, such as clustertrustbundles) are left out: they are the rows of the account `default`, which has no Role.
  local want got base
  rights() { # rights SERVICEACCOUNT: one row "resource{names}: verbs" for each rule that can-i --list shows
    kubectl -n "$NS" auth can-i --list --as="system:serviceaccount:$NS:$1" | python3 -c '
import re, sys
rows = []
for line in sys.stdin.read().splitlines()[1:]:
    m = re.match(r"^(\S+)\s+\[(.*?)\]\s+\[(.*?)\]\s+\[(.*?)\]\s*$", line)  # a row without a resource column (a URL) starts with a blank
    if not m:
        continue
    res, _, names, verbs = m.groups()
    rows.append("%s%s: %s" % (res, "{" + names + "}" if names.strip() else "", ",".join(sorted(verbs.split()))))
print("\n".join(rows))'
  }
  want=$'pods: get,list,watch\npods/attach{wa-time-0}: create,get\nservices{mcp-wa-time-headless}: delete,get,patch\nservices{mcp-wa-time}: delete,get,patch\nstatefulsets.apps{wa-time}: get,patch,watch'
  base=$(rights default) || fail "$t: kubectl auth can-i --list failed for the account default"
  got=$(rights wa-time-proxy-runner) || fail "$t: kubectl auth can-i --list failed for the proxy account"
  got=$(grep -vxF -f <(echo "$base") <<<"$got" || true)
  want=$(LC_ALL=C sort <<<"$want"); got=$(LC_ALL=C sort <<<"$got")
  [[ $got == "$want" ]] || { echo "the proxy account's rights:" >&2; echo "$got" >&2; echo "expected:" >&2; echo "$want" >&2; fail "$t: the proxy account of an MCP server has other rights than expected (a ToolHive release changed its Role?)"; }
  for r in "get secrets" "get configmaps" "create statefulsets" "create services" "create pods" "create pods --subresource=exec" "create rolebindings" "create serviceaccounts"; do
    [[ $(kubectl -n "$NS" auth can-i $r --as="system:serviceaccount:$NS:wa-time-proxy-runner" 2>&1 || true) == no ]] || fail "$t: the proxy account, can-i $r, is not no"
  done
  pass "$t: the Role of the proxy account has exactly the rules that the policies assume (get, watch and patch of its own StatefulSet; get, patch and delete of its two Services; read of pods; attach to its pod), and no Secret, pod, exec or RBAC access"
  # ToolHive 0.79 makes the StatefulSet and the Services itself (the operator); the proxy only patches them. A patch of its own
  # StatefulSet is what the policy sees from the proxy, so a refused patch is shown with the Role of the proxy as it is.
  refused "$t: the proxy account: patch its own StatefulSet to run as another account" "has to run as <server>-sa and may not have a PersistentVolumeClaim|$M9_PX" as "$NS:wa-time-proxy-runner" -n "$NS" patch --dry-run=server statefulset wa-time --type=merge -p '{"spec":{"template":{"spec":{"serviceAccountName":"default"}}}}'
  refused "$t: the proxy account: patch its own StatefulSet with a pod label of another workload" "may carry only the label app=<server>" as "$NS:wa-time-proxy-runner" -n "$NS" patch --dry-run=server statefulset wa-time --type=merge -p '{"spec":{"template":{"metadata":{"labels":{"example.com/x":"other"}}}}}'
  # The policies must hold also when a release of ToolHive gives its proxy more rights: the checks below bind a wider Role to the account.
  kubectl -n "$NS" apply -f - >/dev/null <<YAML
{apiVersion: rbac.authorization.k8s.io/v1, kind: Role, metadata: {name: wa-px-wide}, rules: [{apiGroups: [apps], resources: [statefulsets], verbs: [create, delete, get, list, patch, update, watch]}, {apiGroups: [""], resources: [services], verbs: [create, delete, get, list, patch, update, watch]}, {apiGroups: [""], resources: [pods/attach], verbs: [create, get]}, {apiGroups: [""], resources: [pods], verbs: [get, list, watch]}]}
---
{apiVersion: rbac.authorization.k8s.io/v1, kind: RoleBinding, metadata: {name: wa-px-wide}, roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: wa-px-wide}, subjects: [{kind: ServiceAccount, name: wa-time-proxy-runner, namespace: $NS}]}
YAML
  # The account that ToolHive made for this server's proxy may not make a workload that runs as another component's account.
  # (the proxy policy refuses it as well: either message is a refusal by Ambit's policies)
  refused "$t: the proxy account of the MCP server: StatefulSet as ambit-controller" "ValidatingAdmissionPolicy 'ambit-" as "$NS:wa-time-proxy-runner" -n "$NS" create --dry-run=server -f - <<<"$(workload StatefulSet wa-time ambit-controller)"
  # ... and nothing besides its own StatefulSet (wa-time, as wa-time-sa, without a PersistentVolumeClaim) and its two Services.
  local px="$NS:wa-time-proxy-runner" nm="may create or change only the StatefulSet named like its server" sp="has to run as <server>-sa and may not have a PersistentVolumeClaim"
  refused "$t: the proxy account: a StatefulSet of another name" "$nm|$M9_PX" as "$px" -n "$NS" create --dry-run=server -f - <<<"$(workload StatefulSet wa-ps-other wa-time-sa)"
  refused "$t: the proxy account: its StatefulSet as another account" "$sp|$M9_PX" as "$px" -n "$NS" create --dry-run=server -f - <<<"$(workload StatefulSet wa-time default)"
  refused "$t: the proxy account: its StatefulSet with a PersistentVolumeClaim" "ValidatingAdmissionPolicy 'ambit-" as "$px" -n "$NS" create --dry-run=server -f - <<<"$(workload StatefulSet wa-time wa-time-sa | sed 's/containers:/volumes: [{ name: d, persistentVolumeClaim: { claimName: wa-ps-claim } }], containers:/')"
  # A volume of a type outside the allow list of policy 5 (emptyDir, configMap, downwardAPI, projected, secret), such as one that hands a Secret to a node
  # plugin (csi, flexVolume, cephfs, rbd, iscsi, ...), is refused for a proxy account also when the MCPServer does not exist (wa-nomcp has none, so
  # policy 6 does not apply): Ambit-made MCP servers use no volume except the emptyDir of a temporary folder. #1025: with create and with patch, as ToolHive's proxy writes since 0.79.
  kubectl -n "$NS" create rolebinding wa-px-wide-nomcp --role=wa-px-wide --serviceaccount="$NS:wa-nomcp-proxy-runner" >/dev/null
  local nv="may have only emptyDir, configMap, downwardAPI, projected and secret volumes" vol vk patch
  local vols=('"csi": {"driver": "x.example.com", "nodePublishSecretRef": {"name": "wa-nomcp-x"}}' '"flexVolume": {"driver": "x.example.com/flex", "secretRef": {"name": "wa-nomcp-x"}}' \
    '"cephfs": {"monitors": ["m.example.com"], "secretRef": {"name": "wa-nomcp-x"}}' '"rbd": {"monitors": ["m.example.com"], "image": "i", "secretRef": {"name": "wa-nomcp-x"}}' \
    '"iscsi": {"targetPortal": "t.example.com", "iqn": "iqn.2026-12.example.com:wa-test", "lun": 0, "secretRef": {"name": "wa-nomcp-x"}}' \
    '"azureFile": {"secretName": "wa-nomcp-x", "shareName": "s"}' '"cinder": {"volumeID": "v", "secretRef": {"name": "wa-nomcp-x"}}' \
    '"scaleIO": {"gateway": "g.example.com", "system": "s", "volumeName": "v", "secretRef": {"name": "wa-nomcp-x"}}' '"storageos": {"volumeName": "v", "secretRef": {"name": "wa-nomcp-x"}}')
  for vol in "${vols[@]}"; do
    vk=${vol#\"}; vk=${vk%%\"*}
    refused "$t: the proxy account without an MCPServer: a $vk volume" "$nv" as "$NS:wa-nomcp-proxy-runner" -n "$NS" create --dry-run=server -f - <<<"$(toolhive_workload StatefulSet wa-nomcp wa-nomcp-sa | sed "s|containers:|volumes: [{ name: v, $vol }], containers:|")"
  done
  # #1025: since ToolHive 0.79 the proxy's own write is a patch of the StatefulSet that the operator made (the existing cases use create): the same nine types, as a patch.
  kubectl -n "$NS" apply -f - >/dev/null <<<"$(toolhive_workload StatefulSet wa-nomcp wa-nomcp-sa)"
  for vol in "${vols[@]}"; do
    vk=${vol#\"}; vk=${vk%%\"*}
    patch="{\"spec\": {\"template\": {\"spec\": {\"volumes\": [{\"name\": \"v\", $vol}]}}}}"   # kubectl patch takes JSON (in a variable: bash 3 expands braces in an argument)
    refused "$t: the proxy account without an MCPServer: a patch that adds a $vk volume" "$nv" as "$NS:wa-nomcp-proxy-runner" -n "$NS" patch --dry-run=server statefulset wa-nomcp --type=strategic -p "$patch"
  done
  kubectl -n "$NS" delete statefulset wa-nomcp --ignore-not-found >/dev/null
  allowed "$t: the proxy account without an MCPServer: its StatefulSet without such a volume" as "$NS:wa-nomcp-proxy-runner" -n "$NS" create --dry-run=server -f - <<<"$(toolhive_workload StatefulSet wa-nomcp wa-nomcp-sa)"
  kubectl -n "$NS" delete rolebinding wa-px-wide-nomcp --ignore-not-found >/dev/null
  refused "$t: the proxy account: a Service of another name" "$nm" as "$px" -n "$NS" create --dry-run=server -f - <<<"{apiVersion: v1, kind: Service, metadata: {name: wa-ps-svc}, spec: {selector: {app: wa-time}, ports: [{port: 8080}]}}"
  # The pods of the server: its own label, ToolHive's labels and annotations only. Its Services: its own pods, no external reach.
  local pl="may carry only the label app=<server>" sv="has to select app=<server>, be of type ClusterIP or NodePort and have no externalIPs" at="may attach only to the pods of its own StatefulSet"
  refused "$t: the proxy account: a pod label of another workload" "$pl" as "$px" -n "$NS" create --dry-run=server -f - <<<"$(workload StatefulSet wa-time wa-time-sa | sed 's|metadata: { labels: { app: wa-time } }|metadata: { labels: { app: wa-time, example.com/x: other } }|')"
  refused "$t: the proxy account: a pod annotation" "$pl" as "$px" -n "$NS" create --dry-run=server -f - <<<"$(workload StatefulSet wa-time wa-time-sa | sed 's|metadata: { labels: { app: wa-time } }|metadata: { labels: { app: wa-time }, annotations: { example.com/x: other } }|')"
  local svcs="metadata: {name: mcp-wa-time}, spec: {ports: [{port: 8080}]"
  refused "$t: the proxy account: a Service that selects other pods" "$sv" as "$px" -n "$NS" create --dry-run=server -f - <<<"{apiVersion: v1, kind: Service, $svcs, selector: {example.com/x: other}}}"
  refused "$t: the proxy account: a Service of type LoadBalancer" "$sv" as "$px" -n "$NS" create --dry-run=server -f - <<<"{apiVersion: v1, kind: Service, $svcs, selector: {app: wa-time}, type: LoadBalancer}}"
  refused "$t: the proxy account: a Service with external IPs" "$sv" as "$px" -n "$NS" create --dry-run=server -f - <<<"{apiVersion: v1, kind: Service, $svcs, selector: {app: wa-time}, externalIPs: [192.0.2.10]}}"
  : > "$W/empty"
  local other_pod; other_pod=$(kubectl -n "$NS" get pods -o name | grep -v '/wa-time-' | sed -n '1p' | cut -d/ -f2)
  [[ -n $other_pod ]] || fail "$t: there is no pod to attach to"
  refused "$t: the proxy account: attach to the pod of another workload" "$at" as "$px" -n "$NS" create --raw "/api/v1/namespaces/$NS/pods/$other_pod/attach?container=x&stdin=true" -f "$W/empty"
  kubectl -n "$NS" apply -f - >/dev/null <<<"$(workload StatefulSet wa-ps-victim default)"
  refused "$t: the proxy account: delete the StatefulSet of another workload" "$nm" as "$px" -n "$NS" delete --dry-run=server statefulset wa-ps-victim
  kubectl -n "$NS" delete statefulset wa-ps-victim --ignore-not-found >/dev/null
  pass "$t: the proxy account of the MCP server can make nothing but its own StatefulSet and Services (another name, another account, a PersistentVolumeClaim, pod labels and annotations, Service spec, attach, delete: refused)"
  kubectl -n "$NS" delete server.$G wa-time --ignore-not-found >/dev/null

  # A server that is not stdio (ToolHive makes the two Services) and a server with a Secret key (spec.secrets): the real workloads pass the policies.
  kubectl -n "$NS" create secret generic wa-sec-token --from-literal=token=not-a-credential --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl apply -n "$NS" -f - >/dev/null <<<"$(mcpserver wa-http '')"
  wait_for 300 'kubectl -n "$NS" get sts/wa-http svc/mcp-wa-http svc/mcp-wa-http-headless' || fail "$t: ToolHive did not make the StatefulSet and the two Services of a streamable-http server"
  [[ $(kubectl -n "$NS" get svc mcp-wa-http -o jsonpath='{.spec.selector.app}') == wa-http ]] || fail "$t: the Service mcp-wa-http does not select app=wa-http"
  pass "$t: an MCP server of transport streamable-http: ToolHive made its StatefulSet and both Services under the policies"
  # The name rule for servers that end in -proxy or -headless (issue 916) holds only for sse and streamable-http, because ToolHive makes the
  # Services mcp-<name> and mcp-<name>-headless only for these (0.79.1). A stdio server makes only the operator's proxy Service, mcp-<name>-proxy,
  # so a stdio server named wa-st-proxy makes mcp-wa-st-proxy-proxy and nothing that another server's name could make. If a ToolHive release
  # makes the backend Services for stdio too, this check fails: then the rule in api/v1alpha1/server_names.go has to cover stdio.
  kubectl apply -n "$NS" -f - >/dev/null <<YAML
{apiVersion: toolhive.stacklok.dev/v1beta1, kind: MCPServer, metadata: {name: wa-st-proxy}, spec: {image: $MCP_IMG, transport: stdio}}
YAML
  wait_for 300 '[[ $(kubectl -n "$NS" get mcpserver wa-st-proxy -o jsonpath="{.status.phase}") == Ready ]]' || { kubectl -n "$NS" get mcpserver wa-st-proxy -o yaml >&2 || true; fail "$t: the stdio MCP server whose name ends in -proxy did not become Ready"; }
  [[ $(kubectl -n "$NS" get svc -o name | grep '^service/mcp-wa-st-proxy' | LC_ALL=C sort | tr '\n' ' ') == "service/mcp-wa-st-proxy-proxy " ]] ||
    fail "$t: the Services of a stdio server named wa-st-proxy are $(kubectl -n "$NS" get svc -o name | grep '^service/mcp-wa-st-proxy' | tr '\n' ' '), want only service/mcp-wa-st-proxy-proxy"
  pass "$t: a stdio MCP server whose name ends in -proxy starts, and ToolHive makes only its proxy Service (mcp-wa-st-proxy-proxy): the name rule for -proxy and -headless needs only sse and streamable-http"
  # The deletion of an MCPServer removes the Services mcp-<name> and mcp-<name>-headless by name, but not one that something else owns, or an
  # unowned one without the labels of ToolHive's own (ToolHive 0.79.1 checks this; before, it deleted by name). A stdio server shows it too:
  # ToolHive tries these two names for every transport.
  kubectl -n "$NS" create configmap wa-guard-owner >/dev/null
  local owner_uid; owner_uid=$(kubectl -n "$NS" get configmap wa-guard-owner -o jsonpath='{.metadata.uid}')
  kubectl -n "$NS" apply -f - >/dev/null <<YAML
{apiVersion: v1, kind: Service, metadata: {name: mcp-wa-guard}, spec: {ports: [{port: 80}]}}
---
{apiVersion: v1, kind: Service, metadata: {name: mcp-wa-guard-headless, ownerReferences: [{apiVersion: v1, kind: ConfigMap, name: wa-guard-owner, uid: "$owner_uid", controller: true}]}, spec: {ports: [{port: 80}]}}
YAML
  kubectl apply -n "$NS" -f - >/dev/null <<YAML
{apiVersion: toolhive.stacklok.dev/v1beta1, kind: MCPServer, metadata: {name: wa-guard}, spec: {image: $MCP_IMG, transport: stdio}}
YAML
  wait_for 300 '[[ $(kubectl -n "$NS" get mcpserver wa-guard -o jsonpath="{.status.phase}") == Ready ]]' || { kubectl -n "$NS" get mcpserver wa-guard -o yaml >&2 || true; fail "$t: the MCP server next to the Services of another owner did not become Ready"; }
  kubectl -n "$NS" delete mcpserver wa-guard --wait=true --timeout=180s >/dev/null || fail "$t: the MCP server wa-guard was not deleted"
  for n in mcp-wa-guard mcp-wa-guard-headless; do
    kubectl -n "$NS" get svc "$n" >/dev/null 2>&1 || fail "$t: the deletion of the MCPServer wa-guard removed the Service $n, which it does not own"
  done
  pass "$t: the deletion of an MCPServer leaves alone a Service of its name that another object owns (mcp-wa-guard-headless) and one that nothing owns and that ToolHive did not label (mcp-wa-guard)"
  kubectl -n "$NS" delete svc mcp-wa-guard mcp-wa-guard-headless --ignore-not-found >/dev/null
  kubectl -n "$NS" delete configmap wa-guard-owner --ignore-not-found >/dev/null
  kubectl apply -n "$NS" -f - >/dev/null <<YAML
{apiVersion: toolhive.stacklok.dev/v1beta1, kind: MCPServer, metadata: {name: wa-sec}, spec: {image: $MCP_IMG, transport: stdio, secrets: [{name: wa-sec-token, key: token, targetEnvName: WA_TOKEN}]}}
YAML
  wait_for 300 '[[ $(kubectl -n "$NS" get mcpserver wa-sec -o jsonpath="{.status.phase}") == Ready ]]' || { kubectl -n "$NS" get mcpserver wa-sec -o yaml >&2 || true; fail "$t: the MCP server with a Secret key did not become Ready"; }
  [[ $(kubectl -n "$NS" get sts wa-sec -o jsonpath='{.spec.template.spec.containers[0].env[?(@.name=="WA_TOKEN")].valueFrom.secretKeyRef.name}') == wa-sec-token ]] || fail "$t: the StatefulSet of wa-sec does not take its Secret key from wa-sec-token"
  kubectl -n "$NS" create rolebinding wa-px-wide-sec --role=wa-px-wide --serviceaccount="$NS:wa-sec-proxy-runner" >/dev/null   # the wide Role again: the policy, not the Role, is what the checks below show
  local sk="may take only the Secret keys that its MCPServer names" sx="$NS:wa-sec-proxy-runner"
  local sts_env='s|containers: \[{ name: c,|containers: [{ name: c, env: [{ name: X, valueFrom: { secretKeyRef: { name: wa-sec-other, key: k } } }],|'
  refused "$t: the proxy account of wa-sec: a Secret key that its MCPServer does not name" "$sk" as "$sx" -n "$NS" create --dry-run=server -f - <<<"$(toolhive_workload StatefulSet wa-sec wa-sec-sa | sed "$sts_env")"
  # Policy 5 (a Secret of Ambit) and policy 6 (a Secret key that the MCPServer does not name) both refuse this; the API server reports one
  # of them. test/chart.sh and the envtest in internal/console check the message of policy 5 on its own.
  refused "$t: the proxy account of wa-sec: a Secret of Ambit" "denied request" as "$sx" -n "$NS" create --dry-run=server -f - <<<"$(toolhive_workload StatefulSet wa-sec wa-sec-sa | sed "${sts_env//wa-sec-other/ambit-console-keys}")"
  refused "$t: the proxy account of wa-sec: all keys of a Secret" "$sk" as "$sx" -n "$NS" create --dry-run=server -f - <<<"$(toolhive_workload StatefulSet wa-sec wa-sec-sa | sed 's|containers: \[{ name: c,|containers: [{ name: c, envFrom: [{ secretRef: { name: wa-sec-token } }],|')"
  refused "$t: the proxy account of wa-sec: a Secret volume" "$sk" as "$sx" -n "$NS" create --dry-run=server -f - <<<"$(toolhive_workload StatefulSet wa-sec wa-sec-sa | sed 's|containers:|volumes: [{ name: s, secret: { secretName: wa-sec-token } }], containers:|')"
  # Policy 5 (a volume type that hands a Secret to a node plugin) and policy 6 both refuse a CSI volume; the API server reports one of them.
  refused "$t: the proxy account of wa-sec: a CSI volume" "denied request" as "$sx" -n "$NS" create --dry-run=server -f - <<<"$(toolhive_workload StatefulSet wa-sec wa-sec-sa | sed 's|containers:|volumes: [{ name: s, csi: { driver: secrets-store.csi.k8s.io } }], containers:|')"
  # ToolHive 0.79: the operator makes the StatefulSet (0 replicas) first and the proxy patches the pod template in; the patch is what policy 6 sees.
  refused "$t: the proxy account of wa-sec: patch its real StatefulSet to take a Secret key that its MCPServer does not name" "$sk" as "$sx" -n "$NS" patch --dry-run=server statefulset wa-sec --type=strategic -p '{"spec":{"template":{"spec":{"containers":[{"name":"mcp","env":[{"name":"X","valueFrom":{"secretKeyRef":{"name":"wa-sec-other","key":"k"}}}]}]}}}}'
  pass "$t: an MCP server with a Secret key (spec.secrets) starts; its proxy account may take no other Secret key, no envFrom, no Secret, CSI or NFS volume"
  # A server that names a Secret of Ambit: the operator's write of its StatefulSet is refused by ambit-toolhive-workload-secrets (a StatefulSet
  # that the operator did make would have 0 replicas, and the proxy's patch that would start a pod is refused by the policies). So no pod runs,
  # and the MCPServer does not become Ready.
  kubectl apply -n "$NS" -f - >/dev/null <<YAML
{apiVersion: toolhive.stacklok.dev/v1beta1, kind: MCPServer, metadata: {name: wa-own}, spec: {image: $MCP_IMG, transport: stdio, secrets: [{name: ambit-console-keys, key: token, targetEnvName: WA_TOKEN}]}}
YAML
  wait_for 180 '[[ $(kubectl -n "$NS" logs deploy/toolhive-operator --tail=-1 2>&1 | grep wa-own | grep -c "ambit-toolhive-workload-secrets") -gt 0 ]]' || fail "$t: the operator's log does not show the refusal of its write for the server that names a Secret of Ambit"
  sleep 60
  [[ -z $(kubectl -n "$NS" get sts wa-own -o jsonpath='{.spec.replicas}' 2>/dev/null | grep -vx 0 || true) ]] || fail "$t: the StatefulSet of wa-own has replicas other than 0"
  [[ -z $(kubectl -n "$NS" get pod wa-own-0 -o name 2>/dev/null) ]] || fail "$t: a pod wa-own-0 runs for a server that names a Secret of Ambit"
  [[ $(kubectl -n "$NS" get mcpserver wa-own -o jsonpath='{.status.phase}') != Ready ]] || fail "$t: the MCPServer that names a Secret of Ambit is Ready"
  pass "$t: an MCP server that names a Secret of Ambit: the operator's write is refused, no pod runs after 60 seconds, the MCPServer is not Ready"
  kubectl -n "$NS" delete mcpserver wa-own --ignore-not-found >/dev/null
  kubectl -n "$NS" delete mcpserver wa-http wa-sec wa-st-proxy --ignore-not-found >/dev/null
  kubectl -n "$NS" delete rolebinding wa-px-wide wa-px-wide-sec --ignore-not-found >/dev/null; kubectl -n "$NS" delete role wa-px-wide --ignore-not-found >/dev/null
  kubectl -n "$NS" delete secret wa-sec-token --ignore-not-found >/dev/null
  # Issue 868: the restart of every workload below must not meet a StatefulSet of a server that was just deleted.
  servers_gone "$t" 'wa-time|wa-http|wa-sec|wa-own|wa-st-proxy|wa-guard'

  # The LLM router: a ModelRouter of type LLM makes the controller scale ambit-router up; without one it goes back to 0.
  if kubectl -n "$NS" get deploy ambit-router >/dev/null 2>&1; then
    kubectl -n "$NS" create secret generic ambit-llm-wa --from-literal=Authorization=not-used --dry-run=client -o yaml | kubectl apply -f - >/dev/null
    kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Model
metadata: { name: wa-classifier }
spec: { displayName: Classifier, provider: OpenAI, model: wa/classifier, baseURL: "http://wa-nowhere.$NS.svc.cluster.local:8080/v1", credentialsRef: { name: ambit-llm-wa } }
---
apiVersion: $G/v1alpha1
kind: Model
metadata: { name: wa-default }
spec: { displayName: Default, provider: OpenAI, model: wa/default, baseURL: "http://wa-nowhere.$NS.svc.cluster.local:8080/v1", credentialsRef: { name: ambit-llm-wa } }
---
apiVersion: $G/v1alpha1
kind: ModelRouter
metadata: { name: wa-smart }
spec:
  default: wa-default
  classifier: { type: LLM, llm: { model: wa-classifier }, timeout: 1500ms, categories: [{ name: coding, description: "writing program code" }] }
  routes: [{ model: wa-default, category: coding }]
YAML
    router_replicas() { kubectl -n "$NS" get deploy ambit-router -o jsonpath='{.spec.replicas}'; }
    wait_for 120 '[[ $(router_replicas) -ge 1 ]]' || fail "$t: the controller did not scale ambit-router up"
    wait_for 180 'kubectl -n "$NS" get pods -l app.kubernetes.io/name=ambit-router --no-headers | grep Running >/dev/null' || fail "$t: no ambit-router pod runs"
    kubectl -n "$NS" delete modelrouter.$G wa-smart --ignore-not-found >/dev/null
    wait_for 120 '[[ $(router_replicas) == 0 ]]' || fail "$t: the controller did not scale ambit-router down"
    kubectl -n "$NS" delete model.$G wa-classifier wa-default --ignore-not-found >/dev/null; kubectl -n "$NS" delete secret ambit-llm-wa --ignore-not-found >/dev/null
    pass "$t: the LLM router scaled up for a ModelRouter of type LLM and down without one (the controller's patch passes the policy)"
  fi

  # A restart of every component: new pods are made by the Deployment and StatefulSet controllers under the label.
  local o
  for o in $(kubectl -n "$NS" get deploy,sts -o name); do kubectl -n "$NS" rollout restart "$o" >/dev/null; done
  for o in $(kubectl -n "$NS" get deploy,sts -o name); do
    kubectl -n "$NS" rollout status "$o" --timeout=420s >/dev/null || fail "$t: $o did not come back after a restart"
  done
  local bad; bad=$(kubectl -n "$NS" get rs,sts -o jsonpath='{range .items[*]}{.metadata.name}{" "}{.status.conditions[?(@.type=="ReplicaFailure")].status}{"\n"}{end}' | grep " True" || true)
  [[ -z $bad ]] || fail "$t: a controller could not create pods: $bad"
  # E6: the ToolHive operator and the agentgateway controller have restarted and reconciled everything that exists: policy 9 refused nothing of theirs.
  sleep 30
  local d refusals9 log9
  for d in toolhive-operator ambit-agentgateway; do
    log9=$(kubectl -n "$NS" logs "deploy/$d" --tail=-1 2>&1) || fail "$t E6: kubectl could not read the log of $d: $log9"
    refusals9=$(grep -c "ambit-workload-creators" <<<"$log9" || true)
    [[ $refusals9 == 0 ]] || { grep "ambit-workload-creators" <<<"$log9" | head -n 5 >&2 || true; fail "$t E6: the log of $d has $refusals9 lines with ambit-workload-creators after the restart"; }
  done
  pass "$t E6: after the restart of the operator and the agentgateway controller, their logs have no line with ambit-workload-creators"
  pass "$t: every Deployment and StatefulSet restarted and is ready again ($(kubectl -n "$NS" get deploy,sts -o name | wc -l | tr -d ' ') workloads)"
}

# ---------------------------------------------------------------------------------------------------------------------------
# The network of MCP servers (issue 823): the proxy pod of a server reaches the pods of its own server and no other proxy
# or server pod. mcp_network before (the servers are made, with the release that is installed) and mcp_network after (the
# controller of this release has made their network policies): the servers are Ready, the own path is open, the others are not.
# A probe pod takes the labels of a proxy pod (a test may: it is an administrator) and asks for the status of an HTTP address:
# 000 is a connection that timed out. The test image server (test/tokenhash, loaded by make image) listens on 8080.
CURL_IMAGE=curlimages/curl:8.20.0@sha256:b3f1fb2a51d923260350d21b8654bbc607164a987e2f7c84a0ac199a67df812a
probe_code() { # probe_code POD LABELS URL [CURL_FORMAT]: the HTTP status (000: no connection), or with a format such as %{time_connect} (0.000000: no connection)
  local pod=$1 labels=$2 url=$3 fmt=${4:-%\{http_code\}}  # not n: wait_for has a local n, and its command is evaluated inside it
  kubectl -n "$NS" delete pod "$pod" --ignore-not-found --wait=true >/dev/null
  kubectl -n "$NS" run "$pod" --restart=Never --image="$CURL_IMAGE" --labels="$labels" --command -- \
    curl -s -o /dev/null -w "$fmt" --max-time 5 "$url" >/dev/null
  wait_for 240 '[[ $(kubectl -n "$NS" get pod "$pod" -o jsonpath="{.status.phase}") =~ ^(Succeeded|Failed)$ ]]' || { kubectl -n "$NS" describe pod "$pod" >&2 || true; fail "probe pod $pod did not finish"; }
  kubectl -n "$NS" logs "$pod" | cut -c1-12
  kubectl -n "$NS" delete pod "$pod" --wait=false >/dev/null
}
probe_result() { # probe_result POD LABELS URL: "R:<http code> <curl exit>" of one request; R:000 28 is a timeout
  local pod=$1 labels=$2 url=$3
  kubectl -n "$NS" delete pod "$pod" --ignore-not-found --wait=true >/dev/null
  kubectl -n "$NS" run "$pod" --restart=Never --image="$CURL_IMAGE" --labels="$labels" --command -- \
    curl -s -o /dev/null -w 'R:%{http_code} %{exitcode}' --max-time 5 "$url" >/dev/null
  wait_for 240 '[[ $(kubectl -n "$NS" get pod "$pod" -o jsonpath="{.status.phase}") =~ ^(Succeeded|Failed)$ ]]' || { kubectl -n "$NS" describe pod "$pod" >&2 || true; fail "probe pod $pod did not finish"; }
  kubectl -n "$NS" logs "$pod" | tail -1
  kubectl -n "$NS" delete pod "$pod" --wait=false >/dev/null
}
mcp_network() {
  local t=$2
  if [[ $1 == before ]]; then
    local node=$CL-control-plane dg
    dg=$(docker exec "$node" ctr -n k8s.io images ls "name~=ambit-tokenhash:dev" | awk 'NR==2{print $3}')  # REF TYPE DIGEST ...
    [[ "$dg" =~ ^sha256:[a-f0-9]{64}$ ]] || fail "$t: the node has no digest for ambit-tokenhash:dev (run make image): '$dg'"
    docker exec "$node" ctr -n k8s.io images tag --force docker.io/library/ambit-tokenhash:dev "docker.io/library/ambit-tokenhash@$dg" >/dev/null
    kubectl -n "$NS" apply -f - >/dev/null <<YAML
apiVersion: $G/v1alpha1
kind: Server
metadata: { name: wa-net-http }
spec: { displayName: Net http, image: docker.io/library/ambit-tokenhash@$dg, transport: streamable-http, mcpPort: 8080 }
---
apiVersion: $G/v1alpha1
kind: Server
metadata: { name: wa-net-stdio }
spec: { displayName: Net stdio, image: $MCP_IMG, transport: stdio }
---
apiVersion: $G/v1alpha1
kind: Server
metadata: { name: wa-net-sse }
spec: { displayName: Net sse, image: docker.io/library/ambit-tokenhash@$dg, transport: sse, mcpPort: 8080, args: ["-sse"] }
YAML
    # The test image answers 401 to a request without a token, so its Server is not Ready (the controller cannot read its tools
    # without a Connection): wait for its pods instead. The stdio server is Ready.
    kubectl -n "$NS" wait "servers.$G" wa-net-stdio --for=condition=Ready --timeout=420s >/dev/null || { kubectl -n "$NS" get "servers.$G" -o yaml >&2 || true; fail "$t: the stdio server did not become Ready"; }
    local s
    for s in http sse; do
      wait_for 420 '[[ $(kubectl -n "$NS" get pod -l app=wa-net-'$s',toolhive=true -o jsonpath="{.items[0].status.phase}") == Running && $(kubectl -n "$NS" get pod -l app.kubernetes.io/name=mcpserver,app.kubernetes.io/instance=wa-net-'$s' -o jsonpath="{.items[0].status.phase}") == Running ]]' ||
        { kubectl -n "$NS" get pods >&2 || true; fail "$t: the pods of the $s server do not run"; }
    done
    pass "$t: an http server (streamable-http), an sse server and a stdio server run"
    return
  fi
  # after: the servers still run, and the controller made one policy for each
  kubectl -n "$NS" wait "servers.$G" wa-net-stdio --for=condition=Ready --timeout=420s >/dev/null || fail "$t: the stdio server is not Ready"
  local s
  for s in http sse; do
    kubectl -n "$NS" wait pod -l app=wa-net-$s,toolhive=true --for=condition=Ready --timeout=300s >/dev/null || fail "$t: the pod of the $s server is not Ready"
  done
  wait_for 180 'kubectl -n "$NS" get networkpolicy ambit-mcp-server-wa-net-http ambit-mcp-server-wa-net-sse ambit-mcp-server-wa-net-stdio' || fail "$t: the controller made no network policy for the servers"
  [[ $(kubectl -n "$NS" get networkpolicy ambit-mcp-server-wa-net-http -o jsonpath='{.spec.ingress[0].ports[0].port}') == 8080 ]] || fail "$t: the policy of the http server does not admit its port"
  [[ -z $(kubectl -n "$NS" get networkpolicy ambit-mcp-server-wa-net-stdio -o jsonpath='{.spec.ingress}') ]] || fail "$t: the policy of the stdio server admits a connection"
  # the http server and the sse server (issue 835: the sse transport has its own endpoint, /sse) get the same checks
  local ip pip own other c try
  other="app.kubernetes.io/name=mcpserver,app.kubernetes.io/instance=wa-net-stdio,toolhive=true"
  for s in http sse; do
    at_case_where mcp_network AT-GHSA-26p7-8458-rq2q
    [[ $(kubectl -n "$NS" get networkpolicy ambit-mcp-server-wa-net-$s -o jsonpath='{.spec.ingress[0].ports[0].port}') == 8080 ]] || fail "$t: the policy of the $s server does not admit its port"
    # Wait (bounded) until every pod of the server and of its proxy has an address, and keep the addresses of that same read.
    for try in $(seq 1 90); do
      ip=$(pod_ips "app=wa-net-$s,toolhive=true") && pip=$(pod_ips "app.kubernetes.io/name=mcpserver,app.kubernetes.io/instance=wa-net-$s") && break
      ip= pip=
      (( try < 90 )) || { kubectl -n "$NS" get pods -o wide >&2 || true; fail "$t: the pods of wa-net-$s have no address"; }
      sleep 2
    done
    ip=${ip%%|*} pip=${pip%%|*}
    [[ -n $ip && -n $pip ]] || fail "$t: the pods of wa-net-$s have no address ($ip, $pip)"
    own="app.kubernetes.io/name=mcpserver,app.kubernetes.io/instance=wa-net-$s,toolhive=true"
    c=$(probe_result wa-probe-own "$own" "http://$ip:8080/"); [[ $c =~ ^R:[1-5][0-9][0-9]\ 0$ ]] || fail "$t: the proxy of wa-net-$s does not reach its own server pod (result $c)"
    c=$(probe_result wa-probe-other "$other" "http://$ip:8080/"); [[ $c == "R:000 28" ]] || fail "$t: the proxy of another server reached the server pod of wa-net-$s (result $c)"
    c=$(probe_result wa-probe-peer "$other" "http://$pip:8080/"); [[ $c == "R:000 28" ]] || fail "$t: the proxy of another server reached the proxy pod of wa-net-$s (result $c)"
    c=$(probe_result wa-probe-plain "probe=plain" "http://$ip:8080/"); [[ $c == "R:000 28" ]] || fail "$t: a pod without labels reached the server pod of wa-net-$s (result $c)"
    c=$(probe_result wa-probe-plain-proxy "probe=plain" "http://$pip:8080/"); [[ $c == "R:000 28" ]] || fail "$t: a pod without labels reached the proxy pod of wa-net-$s (result $c)"
    pass "$t: the proxy of wa-net-$s reaches its own server pod; the proxy of another server and a pod without labels reach neither its server pod nor its proxy pod (all R:000 28)"
  done
  # E3 (policy 9): a change of the spec of each server rolls its proxy and its StatefulSet (the operator updates the proxy Deployment, the proxy applies the
  # StatefulSet; neither is refused), and the servers are Ready again. E4: the StatefulSet of a server is deleted; the operator makes the placeholder (0 replicas)
  # again and the proxy applies it.
  for s in http sse stdio; do
    kubectl -n "$NS" patch "servers.$G" "wa-net-$s" --type merge -p '{"spec":{"env":[{"name":"WA_ROLL","value":"1"}]}}' >/dev/null
  done
  for s in http sse stdio; do
    wait_for 300 '[[ $(kubectl -n "$NS" get sts wa-net-'$s' -o jsonpath="{.spec.template.spec.containers[0].env[?(@.name==\"WA_ROLL\")].value}") == 1 ]]' || { kubectl -n "$NS" logs deploy/toolhive-operator --tail=20 >&2 || true; fail "$t E3: the StatefulSet of wa-net-$s did not get the changed environment"; }
    kubectl -n "$NS" rollout status "deploy/wa-net-$s" --timeout=300s >/dev/null || fail "$t E3: the proxy of wa-net-$s did not roll"
    kubectl -n "$NS" rollout status "sts/wa-net-$s" --timeout=300s >/dev/null || fail "$t E3: the StatefulSet of wa-net-$s did not roll"
  done
  kubectl -n "$NS" wait "servers.$G" wa-net-stdio --for=condition=Ready --timeout=300s >/dev/null || fail "$t E3: the stdio server is not Ready after its spec changed"
  pass "$t E3: a spec change of an http, an sse and a stdio server rolled the proxy and the StatefulSet of each"
  kubectl -n "$NS" delete sts wa-net-stdio >/dev/null
  wait_for 300 '[[ $(kubectl -n "$NS" get sts wa-net-stdio -o jsonpath="{.status.readyReplicas}" 2>/dev/null) == 1 ]]' || { kubectl -n "$NS" get sts,pods >&2 || true; kubectl -n "$NS" logs deploy/toolhive-operator --tail=20 >&2 || true; fail "$t E4: the StatefulSet of wa-net-stdio was not made again and ready after its deletion"; }
  pass "$t E4: after the StatefulSet of a server was deleted, the operator and the proxy made it again, and its pod runs"
  kubectl -n "$NS" delete "servers.$G" wa-net-http wa-net-sse wa-net-stdio >/dev/null
  wait_for 180 '[[ -z $(kubectl -n "$NS" get networkpolicy -o name | grep ambit-mcp-server-wa-net) ]]' || fail "$t: the policies of the deleted servers are still there"
  pass "$t: the policies were removed with their servers"
  # Issue 868: ToolHive removes the StatefulSet and the service account of a server after the Server is gone (see servers_gone).
  servers_gone "$t" 'wa-net-.*'
  pass "$t: the StatefulSets and service accounts of the deleted servers are gone"
}

# The control plane of the gateways (issue 836): port 9978 (xDS) of the agentgateway controller admits only the pods of a gateway
# (label gateway.networking.k8s.io/gateway-name), the Ambit controller and the console; the ports 9092 and 9093 stay open to every pod.
# A probe pod reports the time that the connection took (0.000000: no connection): the xDS port speaks gRPC, not HTTP.
agw_network() {
  local t=$1 ip c port
  ip=$(kubectl -n "$NS" get pod -l agentgateway=agentgateway,app.kubernetes.io/name=agentgateway -o jsonpath='{.items[0].status.podIP}')
  [[ -n $ip ]] || fail "$t: the agentgateway controller pod has no address"
  kubectl -n "$NS" get networkpolicy ambit-agentgateway-controller >/dev/null || fail "$t: the chart made no network policy for the agentgateway controller"
  c=$(probe_code wa-agw-gateway "gateway.networking.k8s.io/gateway-name=wa-probe" "http://$ip:9978/" '%{time_connect}'); [[ $c =~ ^[0-9]+\.[0-9]+$ && $c != 0.000000 ]] || fail "$t: a pod with the gateway label cannot open port 9978 of the agentgateway controller (a gateway would get no configuration)"
  c=$(probe_code wa-agw-controller "app.kubernetes.io/name=ambit-controller" "http://$ip:9978/" '%{time_connect}'); [[ $c =~ ^[0-9]+\.[0-9]+$ && $c != 0.000000 ]] || fail "$t: a pod with the label of the Ambit controller cannot open port 9978"
  c=$(probe_code wa-agw-console "app.kubernetes.io/name=ambit-console" "http://$ip:9978/" '%{time_connect}'); [[ $c =~ ^[0-9]+\.[0-9]+$ && $c != 0.000000 ]] || fail "$t: a pod with the label of the Ambit console cannot open port 9978"
  c=$(probe_code wa-agw-plain "probe=plain" "http://$ip:9978/" '%{time_connect}'); [[ $c == 0.000000 ]] || fail "$t: a pod without the gateway label opened port 9978 of the agentgateway controller (time $c)"
  for port in 9092 9093; do
    c=$(probe_code wa-agw-plain "probe=plain" "http://$ip:$port/" '%{time_connect}'); [[ $c =~ ^[0-9]+\.[0-9]+$ && $c != 0.000000 ]] || fail "$t: a pod without labels cannot open port $port of the agentgateway controller"
  done
  pass "$t: port 9978 of the agentgateway controller admits a gateway pod, the Ambit controller and the console, and not a pod without the gateway label; the ports 9092 and 9093 stay open"
}

# Objects that ask for one of Ambit's own Secrets, made before an upgrade from 0.8.0 (which has no policy for the operator's writes): a
# VirtualMCPServer whose podTemplateSpec mounts ambit-console-keys and an MCPServer with an image pull Secret. After the upgrade the
# operator's writes for them are refused (the log shows it), their spec cannot change, and they are removed. A Deployment that the old
# operator made for them stays as it is: the policy refuses the operator's changes to it, and it makes no new one.
pre_upgrade_secret_objects() {
  kubectl apply -n "$NS" -f - >/dev/null <<YAML
apiVersion: toolhive.stacklok.dev/v1beta1
kind: MCPGroup
metadata: { name: wa-pre-grp }
---
apiVersion: toolhive.stacklok.dev/v1beta1
kind: VirtualMCPServer
metadata: { name: wa-pre-vmcp }
spec: { groupRef: { name: wa-pre-grp }, incomingAuth: { type: anonymous }, podTemplateSpec: { spec: { containers: [{ name: vmcp, volumeMounts: [{ name: k, mountPath: /k }] }], volumes: [{ name: k, secret: { secretName: ambit-console-keys } }] } } }
---
apiVersion: toolhive.stacklok.dev/v1beta1
kind: MCPServer
metadata: { name: wa-pre-ips }
spec: { image: $MCP_IMG, transport: stdio, resourceOverrides: { proxyDeployment: { imagePullSecrets: [{ name: ambit-console-keys }] } } }
YAML
  wait_for 300 'kubectl -n "$NS" get deploy wa-pre-vmcp wa-pre-ips' || fail "1 under $PREV: the operator made no Deployments for the objects that name ambit-console-keys"
  pass "1 under $PREV: an MCPServer (image pull Secret) and a VirtualMCPServer (Secret volume) that name ambit-console-keys exist, with their Deployments (nothing refuses them yet)"
}
after_upgrade_secret_objects() {
  local t=$1 o
  for o in wa-pre-vmcp wa-pre-ips; do
    # (the Deployment of a VirtualMCPServer is refused by policy 9 as well; either policy may be the one the operator logs)
    wait_for 300 '[[ $(kubectl -n "$NS" logs deploy/toolhive-operator --tail=-1 2>&1 | grep -w -- "$o" | grep -cE "ambit-toolhive-workload-secrets|ambit-workload-creators") -gt 0 ]]' || { kubectl -n "$NS" logs deploy/toolhive-operator --tail=40 >&2 || true; fail "$t: the operator's log does not show a refused write for $o"; }
  done
  allowed "$t: a label on the MCPServer that was made before the upgrade (the spec stays)" kubectl -n "$NS" label mcpserver wa-pre-ips wa=1
  refused "$t: a change of the spec of that MCPServer" "may not set spec.resourceOverrides.proxyDeployment.imagePullSecrets" kubectl -n "$NS" patch mcpserver wa-pre-ips --type merge -p '{"spec":{"args":["x"]}}'
  allowed "$t: a label on the VirtualMCPServer that was made before the upgrade (the spec stays)" kubectl -n "$NS" label virtualmcpserver wa-pre-vmcp wa=1
  refused "$t: a change of the spec of that VirtualMCPServer" "Ambit does not use VirtualMCPServer" kubectl -n "$NS" patch virtualmcpserver wa-pre-vmcp --type merge -p '{"spec":{"replicas":2}}'
  # The Deployments that the 0.8.0 operator made stay as they are (the state that docs/upgrading.md describes).
  [[ $(kubectl -n "$NS" get deploy wa-pre-vmcp -o jsonpath='{.spec.template.spec.volumes[*].secret.secretName}') == *ambit-console-keys* ]] || fail "$t: the Deployment wa-pre-vmcp no longer names ambit-console-keys"
  [[ $(kubectl -n "$NS" get deploy wa-pre-ips -o jsonpath='{.spec.template.spec.imagePullSecrets[*].name}') == *ambit-console-keys* ]] || fail "$t: the Deployment wa-pre-ips no longer names ambit-console-keys"
  kubectl -n "$NS" delete mcpserver wa-pre-ips --ignore-not-found >/dev/null
  kubectl -n "$NS" delete virtualmcpserver wa-pre-vmcp --ignore-not-found >/dev/null
  kubectl -n "$NS" delete mcpgroup wa-pre-grp --ignore-not-found >/dev/null
  wait_for 240 '[[ -z $(kubectl -n "$NS" get deploy -o name | grep -E "^deployment.apps/wa-pre-(vmcp|ips)$" || true) ]]' || fail "$t: the Deployments of the objects that were made before the upgrade are still there"
  servers_gone "$t" 'wa-pre-ips'
  pass "$t: the operator's writes for the objects that name ambit-console-keys are refused after the upgrade; their spec cannot change; they were removed"
}

# E2 (policy 9): a VirtualMCPServer that was made before the upgrade (a kind that Ambit has refused since 0.8.1, so the binding of policy 8 is taken away while it
# is made and put back at once; the Deployment that the old operator made for it stays). After the upgrade its Deployment is not made again once it is deleted:
# the operator may not start a workload as <name>-vmcp.
pre_upgrade_vmcp() {
  local had=
  if kubectl get validatingadmissionpolicybinding ambit-toolhive-secret-refs >/dev/null 2>&1; then   # 0.8.1 and later
    kubectl get validatingadmissionpolicybinding ambit-toolhive-secret-refs -o json | python3 -c '
import json, sys
o = json.load(sys.stdin)
for k in ("resourceVersion", "uid", "creationTimestamp", "generation", "managedFields"):
    o["metadata"].pop(k, None)
json.dump(o, sys.stdout)' > "$W/binding-pre.json"
    kubectl delete validatingadmissionpolicybinding ambit-toolhive-secret-refs >/dev/null
    had=yes
  fi
  local vmcp='{apiVersion: toolhive.stacklok.dev/v1beta1, kind: VirtualMCPServer, metadata: {name: wa-pre-vmcp2}, spec: {groupRef: {name: wa-pre-grp2}, incomingAuth: {type: anonymous}}}'
  wait_for 90 'kubectl -n "$NS" create --dry-run=server -f - <<<"$vmcp"' || fail "1 under $PREV: a VirtualMCPServer is still refused after the binding of ambit-toolhive-secret-refs was removed"
  kubectl apply -n "$NS" -f - >/dev/null <<YAML
{apiVersion: toolhive.stacklok.dev/v1beta1, kind: MCPGroup, metadata: {name: wa-pre-grp2}}
---
$vmcp
YAML
  wait_for 300 'kubectl -n "$NS" get deploy wa-pre-vmcp2' || fail "1 under $PREV: the operator made no Deployment for the VirtualMCPServer"
  [[ -z $had ]] || kubectl create -f "$W/binding-pre.json" >/dev/null
  pass "1 under $PREV: a VirtualMCPServer exists with its Deployment (E2)"
}
after_upgrade_vmcp() {
  local t=$1 i
  kubectl -n "$NS" delete deploy wa-pre-vmcp2 >/dev/null
  wait_for 300 '[[ $(kubectl -n "$NS" logs deploy/toolhive-operator --tail=-1 2>&1 | grep wa-pre-vmcp2 | grep -c "ambit-workload-creators") -gt 0 ]]' || { kubectl -n "$NS" logs deploy/toolhive-operator --tail=40 >&2 || true; fail "$t E2: the operator's log does not show policy 9 for the Deployment of the VirtualMCPServer"; }
  for i in 1 2 3; do
    [[ -z $(kubectl -n "$NS" get deploy wa-pre-vmcp2 -o name 2>/dev/null) ]] || fail "$t E2: the Deployment of the VirtualMCPServer was made again"
    sleep 5
  done
  kubectl -n "$NS" delete virtualmcpserver wa-pre-vmcp2 --ignore-not-found --wait=true --timeout=120s >/dev/null
  kubectl -n "$NS" delete mcpgroup wa-pre-grp2 --ignore-not-found >/dev/null
  wait_for 120 '[[ -z $(kubectl -n "$NS" get deploy,sa -o name | grep -E "/wa-pre-vmcp2" || true) ]]' || fail "$t E2: the objects of wa-pre-vmcp2 are still there"
  pass "$t E2: the operator did not make the Deployment of a VirtualMCPServer again after its deletion (the log shows policy 9)"
}

# ---------------------------------------------------------------------------------------------------------------------------
# 1 · Ambit $PREV with plain Helm (as docs/install.md says), then ambit upgrade
R=https://github.com/craftsman-apps/ambit/releases/download/v$PREV
curl -fsSL --retry 3 --retry-all-errors --retry-delay 5 --max-time 120 "$R/crds.yaml" -o "$W/crds.yaml" && curl -fsSL --retry 3 --retry-all-errors --retry-delay 5 --max-time 120 "$R/quickstart.yaml" -o "$W/quickstart-prev.yaml" || fail "1 download v$PREV"
kubectl apply --server-side --force-conflicts -f "$W/crds.yaml" >/dev/null
.github/scripts/retry-network.sh "helm pull ambit-crds $PREV" helm pull oci://ghcr.io/craftsman-apps/charts/ambit-crds --version "$PREV" -d "$W" >/dev/null || fail "1 helm install ambit-crds $PREV"
helm install ambit-crds "$W/ambit-crds-$PREV.tgz" -n "$NS" --create-namespace --wait >/dev/null || fail "1 helm install ambit-crds $PREV"
.github/scripts/retry-network.sh "helm pull ambit $PREV" helm pull oci://ghcr.io/craftsman-apps/charts/ambit --version "$PREV" -d "$W" >/dev/null || fail "1 helm install ambit $PREV"
helm install ambit "$W/ambit-$PREV.tgz" -n "$NS" -f "$W/quickstart-prev.yaml" --set "console.url=http://console.localtest.me:$PORT" \
  --wait --timeout 10m >/dev/null || fail "1 helm install ambit $PREV"
if [[ $PREV == 0.7.* ]]; then   # WA_PREVIOUS=0.8.0 or later has them already
  [[ -z $(kubectl get ns "$NS" -o jsonpath='{.metadata.labels.pod-security\.kubernetes\.io/enforce}') ]] || fail "1 the old release has a Pod Security label already"
  ! kubectl get validatingadmissionpolicy ambit-component-accounts >/dev/null 2>&1 || fail "1 the old release has the new policies already"
  pass "1 Ambit $PREV installed with Helm: no Pod Security label, no workload account policies"
else
  pass "1 Ambit $PREV installed with Helm"
fi
mcp_network before "1 under $PREV"
[[ $PREV != 0.8.0 ]] || pre_upgrade_secret_objects
[[ $PREV != 0.8.* ]] || pre_upgrade_vmcp
rc=0; "${A[@]}" upgrade --reuse-values -f "$W/own.yaml" -f "$W/image.yaml" --chart-dir charts --yes > "$W/upgrade.log" 2>&1 || rc=$?
cat "$W/upgrade.log"
[[ $rc == 0 || $rc == 3 ]] || fail "1 ambit upgrade from $PREV exited $rc"
[[ $PREV != 0.7.* ]] || grep -q "✓ Namespace $NS: Pod Security level baseline" "$W/upgrade.log" || fail "1 ambit upgrade did not report the Pod Security level"
check_installed "1 after ambit upgrade from $PREV"
[[ $PREV != 0.8.0 ]] || after_upgrade_secret_objects "1 after ambit upgrade from $PREV"
[[ $PREV != 0.8.* ]] || after_upgrade_vmcp "1 after ambit upgrade from $PREV"
mcp_network after "1 after ambit upgrade from $PREV"
agw_network "1 after ambit upgrade from $PREV"
works "1 after ambit upgrade from $PREV"
refusals "1 after ambit upgrade from $PREV"

# ---------------------------------------------------------------------------------------------------------------------------
# 2 · a fresh install with the CLI, on the same cluster after ambit uninstall (the CRDs and the namespaces stay, as the CLI says)
"${A[@]}" uninstall --yes > "$W/uninstall.log" 2>&1 || { cat "$W/uninstall.log"; fail "2 ambit uninstall"; }
for n in "$NS" "$GRANTS" "$OTHER"; do kubectl delete ns "$n" --wait --timeout=300s >/dev/null 2>&1 || fail "2 delete namespace $n"; done
kubectl get validatingadmissionpolicy ambit-component-accounts >/dev/null 2>&1 && fail "2 a policy is left after the uninstall"
rc=0; "${A[@]}" install -f deploy/quickstart.yaml -f "$W/own.yaml" -f "$W/image.yaml" --chart-dir charts --yes > "$W/install.log" 2>&1 || rc=$?
cat "$W/install.log"
[[ $rc == 0 || $rc == 3 ]] || fail "2 ambit install exited $rc"
grep -q "✓ Namespace $NS: Pod Security level baseline" "$W/install.log" || fail "2 ambit install did not report the Pod Security level"
check_installed "2 after a fresh ambit install"
# WA_PART2_RUNS=5 repeats the servers, their deletion and the restart of every workload (issue 868 was a race between them).
for i in $(seq 1 "${WA_PART2_RUNS:-1}"); do
  mcp_network before "2 after a fresh ambit install (run $i)"
  mcp_network after "2 after a fresh ambit install (run $i)"
  agw_network "2 after a fresh ambit install (run $i)"
  works "2 after a fresh ambit install (run $i)"
done
refusals "2 after a fresh ambit install"
echo "PASS: workload-accounts"
