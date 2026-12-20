#!/usr/bin/env bash
# Tests for crd-versions.sh: matching Chart.yaml, Makefile and deploy/crds pass;
# a missing CRD file, two files for one part, and a Chart.yaml/Makefile
# disagreement fail with a message naming `make vendor-crds`.
set -euo pipefail
cd "$(dirname "$0")"
S=$PWD
ROOT=$(cd ../.. && pwd)
fails=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fails=$((fails + 1)); }
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT

prepare() {
  rm -rf "$T/r"
  mkdir -p "$T/r/charts/ambit" "$T/r/deploy/crds"
  cp "$ROOT/charts/ambit/Chart.yaml" "$T/r/charts/ambit/Chart.yaml"
  cp "$ROOT/Makefile" "$T/r/Makefile"
  cp "$ROOT"/deploy/crds/*.yaml "$T/r/deploy/crds/"
}

run() {
  out=$(CRD_VERSIONS_ROOT="$T/r" "$S/crd-versions.sh" 2>&1) && rc=0 || rc=$?
}

expect_ok() {
  local name=$1
  run
  if [ "$rc" = 0 ] && [[ $out == *"all CRD versions match"* ]]; then ok "$name"; else bad "$name: exit $rc, output: $out"; fi
}

expect_fail() {
  local name=$1 pattern=$2
  run
  if [ "$rc" != 0 ] && [[ $out == *"make vendor-crds"* && $out == *"$pattern"* ]]; then ok "$name"; else bad "$name: exit $rc, output: $out"; fi
}

prepare
expect_ok "matching Chart.yaml, Makefile and deploy/crds pass"

# Chart.yaml moved to a version that has no CRD file (Makefile agrees): the missing file is named.
sed -i.bak 's/version: v1.8.1/version: v1.9.0/' "$T/r/charts/ambit/Chart.yaml"
sed -i.bak 's/^AGENTGATEWAY_VERSION ?= v1.8.1$/AGENTGATEWAY_VERSION ?= v1.9.0/' "$T/r/Makefile"
expect_fail "Chart.yaml version without its CRD file" "agentgateway-crds-v1.9.0.yaml"

# Dependabot moves only Chart.yaml (no Makefile, no CRD files): mismatch fails naming make vendor-crds.
prepare
sed -i.bak 's/version: v1.8.1/version: v1.9.0/' "$T/r/charts/ambit/Chart.yaml"
expect_fail "Chart.yaml moved without CRD files" "agentgateway v1.9.0"

# Two files for one part.
prepare
cp "$T/r/deploy/crds/toolhive-crds-0.80.0.yaml" "$T/r/deploy/crds/toolhive-crds-0.80.1.yaml"
expect_fail "two files for one part" "found 2 files for one part"

# Makefile and Chart.yaml disagree.
prepare
sed -i.bak 's/^TOOLHIVE_VERSION ?= 0.80.0$/TOOLHIVE_VERSION ?= 0.79.2/' "$T/r/Makefile"
expect_fail "Makefile and Chart.yaml disagreeing" "toolhive-operator 0.80.0"

# Gateway API version has no CRD file.
prepare
sed -i.bak 's/^GATEWAY_API_VERSION ?= v1.7.1$/GATEWAY_API_VERSION ?= v1.7.2/' "$T/r/Makefile"
expect_fail "Gateway API version without its CRD file" "gateway-api-standard-v1.7.2.yaml"

# A wrong-version file instead of the expected one.
prepare
mv "$T/r/deploy/crds/gateway-api-standard-v1.7.1.yaml" "$T/r/deploy/crds/gateway-api-standard-v1.6.3.yaml"
expect_fail "wrong CRD file version" "found deploy/crds/gateway-api-standard-v1.6.3.yaml"

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
