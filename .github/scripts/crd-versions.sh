#!/usr/bin/env bash
# Checks that the CRD versions in charts/ambit/Chart.yaml (agentgateway and
# toolhive-operator) and the Makefile (GATEWAY_API_VERSION,
# AGENTGATEWAY_VERSION, TOOLHIVE_VERSION) match exactly one file each in
# deploy/crds/: agentgateway-crds-<version>.yaml,
# gateway-api-standard-<version>.yaml and toolhive-crds-<version>.yaml.
# A failure names `make vendor-crds`, the target that writes those files.
# CRD_VERSIONS_ROOT may name another repository root (used by the tests).
set -euo pipefail
ROOT=${CRD_VERSIONS_ROOT:-$(cd "$(dirname "$0")/../.." && pwd)}
CHART="$ROOT/charts/ambit/Chart.yaml"
MAKEFILE="$ROOT/Makefile"
CRDS="$ROOT/deploy/crds"
errors=0

fail() { echo "::error::$*" >&2; errors=$((errors + 1)); }
ok() { echo "ok: $*"; }

chart_dep_version() { # chart_dep_version <dependency name>
  awk -v want="$1" '
    /^[[:space:]]*-[[:space:]]+name:[[:space:]]*/ {
      name = $0
      sub(/^.*name:[[:space:]]*/, "", name)
      sub(/[[:space:]]*#.*/, "", name)
      gsub(/["'\''[:space:]]/, "", name)
      in_item = (name == want)
      next
    }
    in_item && /^[[:space:]]+version:[[:space:]]*/ {
      v = $0
      sub(/^.*version:[[:space:]]*/, "", v)
      sub(/[[:space:]]*#.*/, "", v)
      gsub(/["'\''[:space:]]/, "", v)
      print v
      exit
    }
  ' "$CHART"
}

make_version() { # make_version <variable>
  awk -v want="$1" '
    $1 == want {
      for (i = 2; i <= NF; i++) {
        if ($i ~ /^(\?=|:=|=)$/ && i + 1 <= NF) {
          v = $(i + 1)
          sub(/#.*/, "", v)
          print v
          exit
        }
      }
    }
  ' "$MAKEFILE"
}

files_for() { # files_for <glob pattern in deploy/crds>
  local f name
  for f in "$CRDS"/$1; do
    [ -e "$f" ] || continue
    name=$(basename "$f")
    printf '%s\n' "$name"
  done
}

check_part() { # check_part <label> <expected version> <expected file> <glob pattern>
  local label=$1 version=$2 expected=$3 pattern=$4
  local files=() f
  while IFS= read -r f; do [ -n "$f" ] && files+=("$f"); done < <(files_for "$pattern")
  if [ "${#files[@]}" -eq 0 ]; then
    fail "$label: expected deploy/crds/$expected for version $version, found no $pattern; run make vendor-crds"
    return
  fi
  if [ "${#files[@]}" -gt 1 ]; then
    fail "$label: found ${#files[@]} files for one part in deploy/crds (${files[*]}); expected only $expected; run make vendor-crds"
    return
  fi
  if [ "${files[0]}" != "$expected" ]; then
    fail "$label: expected deploy/crds/$expected for version $version, found deploy/crds/${files[0]}; run make vendor-crds"
    return
  fi
  ok "$label $version matches deploy/crds/${files[0]}"
}

chart_agw=$(chart_dep_version agentgateway)
make_agw=$(make_version AGENTGATEWAY_VERSION)
chart_thv=$(chart_dep_version toolhive-operator)
make_thv=$(make_version TOOLHIVE_VERSION)
make_gw=$(make_version GATEWAY_API_VERSION)

[ -n "$chart_agw" ] || fail "charts/ambit/Chart.yaml has no agentgateway dependency version; run make vendor-crds"
[ -n "$make_agw" ] || fail "Makefile has no AGENTGATEWAY_VERSION; run make vendor-crds"
[ -n "$chart_thv" ] || fail "charts/ambit/Chart.yaml has no toolhive-operator dependency version; run make vendor-crds"
[ -n "$make_thv" ] || fail "Makefile has no TOOLHIVE_VERSION; run make vendor-crds"
[ -n "$make_gw" ] || fail "Makefile has no GATEWAY_API_VERSION; run make vendor-crds"

if [ -n "$chart_agw" ] && [ -n "$make_agw" ] && [ "$chart_agw" != "$make_agw" ]; then
  fail "charts/ambit/Chart.yaml has agentgateway $chart_agw but Makefile AGENTGATEWAY_VERSION is $make_agw; keep them equal and run make vendor-crds"
fi
if [ -n "$chart_thv" ] && [ -n "$make_thv" ] && [ "$chart_thv" != "$make_thv" ]; then
  fail "charts/ambit/Chart.yaml has toolhive-operator $chart_thv but Makefile TOOLHIVE_VERSION is $make_thv; keep them equal and run make vendor-crds"
fi

if [ -n "$chart_agw" ] && [ "$chart_agw" = "$make_agw" ]; then
  check_part "agentgateway CRDs" "$chart_agw" "agentgateway-crds-$chart_agw.yaml" "agentgateway-crds-*.yaml"
fi
if [ -n "$make_gw" ]; then
  check_part "Gateway API CRDs" "$make_gw" "gateway-api-standard-$make_gw.yaml" "gateway-api-standard-*.yaml"
fi
if [ -n "$chart_thv" ] && [ "$chart_thv" = "$make_thv" ]; then
  check_part "ToolHive CRDs" "$chart_thv" "toolhive-crds-$chart_thv.yaml" "toolhive-crds-*.yaml"
fi

if [ "$errors" -ne 0 ]; then
  exit 1
fi
echo "all CRD versions match"
