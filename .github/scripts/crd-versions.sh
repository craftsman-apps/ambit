#!/usr/bin/env bash
# The CRD files in deploy/crds/ must match the versions pinned in charts/ambit/Chart.yaml
# (agentgateway, toolhive-operator) and in the Makefile (GATEWAY_API_VERSION,
# AGENTGATEWAY_VERSION, TOOLHIVE_VERSION): exactly one file per part, named with that version.
# `make vendor-crds` downloads them; run it when this check fails.
# Usage: crd-versions.sh [ROOT]   (ROOT defaults to the repository root)
set -euo pipefail
ROOT=${1:-$(cd "$(dirname "$0")/../.." && pwd)}
chart="$ROOT/charts/ambit/Chart.yaml"
makefile="$ROOT/Makefile"
crds="$ROOT/deploy/crds"
failed=0
bad() { echo "FAIL $*" >&2; failed=1; }

chart_version() { # chart_version <dependency name>
  awk -v dep="$1" '
    /^[[:space:]]*(-[[:space:]]+)?name:[[:space:]]*/ {
      line=$0
      sub(/^[[:space:]]*(-[[:space:]]+)?name:[[:space:]]*/, "", line)
      sub(/[[:space:]]*#.*/, "", line)
      gsub(/^"|"$/, "", line)
      cur=line
      next
    }
    /^[[:space:]]*version:[[:space:]]*/ && cur==dep {
      line=$0
      sub(/^[[:space:]]*version:[[:space:]]*/, "", line)
      sub(/[[:space:]]*#.*/, "", line)
      gsub(/^"|"$/, "", line)
      print line
      exit
    }
  ' "$chart"
}

makefile_version() { # makefile_version <variable name>
  awk -v k="$1" '$1==k && ($2=="?=" || $2=="=") { print $3; exit }' "$makefile"
}

check_one() { # check_one <part> <prefix> <expected version>
  local part=$1 prefix=$2 ver=$3
  local expected="$prefix$ver.yaml"
  local -a files=()
  local f
  shopt -s nullglob
  files=("$crds/$prefix"*.yaml)
  shopt -u nullglob
  if [ ! -f "$crds/$expected" ]; then
    bad "$part: deploy/crds/$expected is missing for version $ver (run make vendor-crds)"
  fi
  if [ "${#files[@]}" -ne 1 ]; then
    bad "$part: expected exactly one CRD file in deploy/crds/ matching ${prefix}*.yaml, found ${#files[@]} (${files[*]:-none}); run make vendor-crds"
  elif [ "${files[0]##*/}" != "$expected" ]; then
    bad "$part: deploy/crds/${files[0]##*/} does not match version $ver (expected $expected; run make vendor-crds)"
  fi
}

check_pair() { # check_pair <part> <Chart.yaml dependency> <Makefile variable> <file prefix>
  local part=$1 dep=$2 var=$3 prefix=$4
  local cv mv
  cv=$(chart_version "$dep")
  mv=$(makefile_version "$var")
  if [ -z "$cv" ] && [ -z "$mv" ]; then
    bad "$part: no version in charts/ambit/Chart.yaml dependency '$dep' and no $var in the Makefile"
    return
  fi
  if [ -z "$cv" ]; then
    bad "$part: no version for dependency '$dep' in charts/ambit/Chart.yaml (Makefile $var is $mv); run make vendor-crds"
    return
  fi
  if [ -z "$mv" ]; then
    bad "$part: no $var in the Makefile (charts/ambit/Chart.yaml dependency '$dep' is $cv); run make vendor-crds"
    return
  fi
  if [ "$cv" != "$mv" ]; then
    bad "$part: charts/ambit/Chart.yaml dependency '$dep' is $cv but Makefile $var is $mv; make them equal and run make vendor-crds"
  fi
  check_one "$part" "$prefix" "$cv"
}

check_pair "agentgateway" "agentgateway" "AGENTGATEWAY_VERSION" "agentgateway-crds-"
check_pair "toolhive-operator" "toolhive-operator" "TOOLHIVE_VERSION" "toolhive-crds-"
gateway_ver=$(makefile_version "GATEWAY_API_VERSION")
if [ -z "$gateway_ver" ]; then
  bad "gateway-api: no GATEWAY_API_VERSION in the Makefile (run make vendor-crds)"
else
  check_one "gateway-api" "gateway-api-standard-" "$gateway_ver"
fi

# Every YAML file in deploy/crds/ belongs to one of the three parts.
for f in "$crds"/*.yaml; do
  [ -f "$f" ] || continue
  b=${f##*/}
  case "$b" in
    agentgateway-crds-*.yaml | gateway-api-standard-*.yaml | toolhive-crds-*.yaml) ;;
    *) bad "unexpected file deploy/crds/$b (not an agentgateway, gateway-api or toolhive CRD file; run make vendor-crds)" ;;
  esac
done

[ "$failed" -eq 0 ] || exit 1
echo "ok: deploy/crds/ has one file per part and matches Chart.yaml and Makefile versions"
