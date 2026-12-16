#!/usr/bin/env bash
# Tests of crd-versions.sh: matching files pass; a Chart.yaml version without its CRD file fails
# and names `make vendor-crds`; two files for one part fail; Makefile and Chart.yaml disagreeing
# fails. Nothing touches the network.
set -uo pipefail
cd "$(dirname "$0")" || exit 1
S=$PWD
ROOT=$(cd ../.. && pwd)
fails=0
ok()   { echo "ok   $1"; }
bad()  { echo "FAIL $1"; fails=$((fails + 1)); }
W=$(mktemp -d) || exit 1; trap 'rm -rf "$W"' EXIT

make_repo() { # make_repo <name> <agw chart version> <thv chart version> <make agw> <make thv>
  local d="$W/$1"
  mkdir -p "$d/charts/ambit" "$d/deploy/crds"
  cat > "$d/charts/ambit/Chart.yaml" <<YAML
apiVersion: v2
name: ambit
version: 0.0.1
dependencies:
  - name: agentgateway
    version: $2
    repository: oci://cr.agentgateway.dev/charts
  - name: toolhive-operator
    version: $3
    repository: oci://ghcr.io/stacklok/toolhive
YAML
  cat > "$d/Makefile" <<MK
GATEWAY_API_VERSION ?= v1.7.0
AGENTGATEWAY_VERSION ?= $4
TOOLHIVE_VERSION ?= $5
MK
  touch "$d/deploy/crds/agentgateway-crds-$2.yaml"
  touch "$d/deploy/crds/gateway-api-standard-v1.7.0.yaml"
  touch "$d/deploy/crds/toolhive-crds-$3.yaml"
}

run() { # run <name> <root> <want exit>
  local name=$1 root=$2 want=$3 rc
  "$S/crd-versions.sh" "$root" > "$W/out" 2>&1
  rc=$?
  if [ "$rc" = "$want" ]; then ok "$name"; else bad "$name: exit $rc, want $want: $(cat "$W/out")"; fi
}
out_has() { # out_has <name> <text>
  if grep -qF -- "$2" "$W/out"; then ok "$1"; else bad "$1: output does not contain '$2': $(cat "$W/out")"; fi
}

make_repo good v1.8.1 0.79.1 v1.8.1 0.79.1
run "matching files pass" "$W/good" 0

make_repo newchart v1.8.2 0.79.1 v1.8.1 0.79.1
mv "$W/newchart/deploy/crds/agentgateway-crds-v1.8.2.yaml" "$W/newchart/deploy/crds/agentgateway-crds-v1.8.1.yaml"
run "Chart.yaml version without its CRD file fails" "$W/newchart" 1
out_has "the missing CRD error names make vendor-crds" "make vendor-crds"
out_has "the missing CRD error names the expected file" "agentgateway-crds-v1.8.2.yaml"

make_repo two v1.8.1 0.79.1 v1.8.1 0.79.1
touch "$W/two/deploy/crds/agentgateway-crds-v1.8.0.yaml"
run "two files for one part fail" "$W/two" 1
out_has "the two-file error says exactly one" "exactly one CRD file"
out_has "the two-file error names make vendor-crds" "make vendor-crds"

make_repo disagree v1.8.1 0.80.0 v1.8.1 0.79.1
run "Makefile and Chart.yaml disagreeing fails" "$W/disagree" 1
out_has "the disagreement names Chart.yaml" "Chart.yaml"
out_has "the disagreement names the Makefile variable" "TOOLHIVE_VERSION"
out_has "the disagreement names make vendor-crds" "make vendor-crds"

make_repo gateway v1.8.1 0.79.1 v1.8.1 0.79.1
rm "$W/gateway/deploy/crds/gateway-api-standard-v1.7.0.yaml"
run "a missing Gateway API CRD file fails" "$W/gateway" 1
out_has "the Gateway API error names make vendor-crds" "make vendor-crds"

# The repository itself passes.
run "the repository's deploy/crds/ matches its pins" "$ROOT" 0

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
