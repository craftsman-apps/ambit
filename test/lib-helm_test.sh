#!/usr/bin/env bash
# Test of the helm wrapper in test/lib.sh: on a cluster with its own host port, "helm upgrade ambit charts/ambit" also
# gets console.url and gateway.port (without the Service port, pods cannot reach *.localtest.me:<port>; #700), and on the
# default port it gets neither. A stub helm records the arguments; nothing touches a cluster.
set -uo pipefail
cd "$(dirname "$0")/.."
fails=0
stub=$(mktemp -d); trap 'rm -rf "$stub"' EXIT
printf '#!/bin/sh\necho "$@" > "%s/args"\n' "$stub" > "$stub/helm"; chmod +x "$stub/helm"
export PATH=$stub:$PATH NS=ambit-system KUBECONFIG=$stub/none  # no cluster is reached

run() { # host port -> the arguments the stub helm got (lib.sh refuses a script with port 8080 written in its code)
  rm -f "$stub/args"
  ( export BASE=http://console.localtest.me:$1 AMBIT_ALLOW_DEFAULT_PORT=1; source test/lib.sh; FINISHED=1; helm upgrade ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml ) >"$stub/out" 2>&1
  cat "$stub/args"
}
check() { # want-substring got label
  [[ "$2" == *"$1"* ]] || { echo "FAIL $3: '$2' lacks '$1'"; fails=$((fails + 1)); }
}
lacks() {
  [[ "$2" != *"$1"* ]] || { echo "FAIL $3: '$2' has '$1'"; fails=$((fails + 1)); }
}
got=$(run 38080)
check "--set console.url=http://console.localtest.me:38080" "$got" "own port: console.url"
check "--set gateway.port=38080" "$got" "own port: gateway.port"
got=$(run "$((8000 + 80))")
lacks "gateway.port" "$got" "default port"
lacks "console.url" "$got" "default port"
[[ $fails == 0 ]] && echo "PASS lib-helm_test" || exit 1
