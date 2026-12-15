# shellcheck shell=bash
# The kind node and kube context a test script may touch, taken from the cluster the script's own kubeconfig names.
# Sourced by test/lib.sh and by scripts that do not source it (test/prepull.sh). No function here falls back to a default
# cluster name: a step must never change a cluster that its kubeconfig does not name (#953).
#
# kind_node: the node container, in this order: KIND_NODE; "$KIND_CLUSTER-control-plane"; "<name>-control-plane" when
# `kubectl config current-context` is kind-<name>. Otherwise it prints a message to stderr and returns 1; GitHub Actions
# (CI is set) names its own cluster, ci_cluster, in that case.
# kind_context: the kube context, KIND_CLUSTER first ("kind-$KIND_CLUSTER"), else the current context when it is kind-<name>.
ci_cluster=ambit
_kind_current_name() {
  local ctx; ctx=$(kubectl config current-context 2>/dev/null) || ctx=
  [[ "$ctx" == kind-?* ]] && echo "${ctx#kind-}"
  return 0
}
_kind_unknown() {
  echo "the kind cluster is not known: set KIND_NODE (the node container) or KIND_CLUSTER (the cluster name), or use a kubectl context named kind-<name> (the current context is '$(kubectl config current-context 2>/dev/null)')" >&2
  return 1
}
kind_node() {
  local n
  if [[ -n "${KIND_NODE:-}" ]]; then echo "$KIND_NODE"; return 0; fi
  if [[ -n "${KIND_CLUSTER:-}" ]]; then echo "$KIND_CLUSTER-control-plane"; return 0; fi
  n=$(_kind_current_name)
  if [[ -n "$n" ]]; then echo "$n-control-plane"; return 0; fi
  if [[ -n "${CI:-}" ]]; then echo "$ci_cluster-control-plane"; return 0; fi
  _kind_unknown
}
kind_context() {
  local n
  if [[ -n "${KIND_CLUSTER:-}" ]]; then echo "kind-$KIND_CLUSTER"; return 0; fi
  n=$(_kind_current_name)
  if [[ -n "$n" ]]; then echo "kind-$n"; return 0; fi
  if [[ -n "${CI:-}" ]]; then echo "kind-$ci_cluster"; return 0; fi
  _kind_unknown
}
