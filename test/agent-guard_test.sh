#!/usr/bin/env bash
# Tests for hack/agent-guard.sh. It decides on the command text, so nothing here runs any of the commands.
set -uo pipefail
cd "$(dirname "$0")/.."
fails=0
home=$(mktemp -d); trap 'rm -rf "$home"' EXIT
export HOME=$home AMBIT_AGENT_GUARD_MARKER=$home/marker
unset KUBECONFIG

run() { # tool command-or-json -> exit code of the guard
  local json
  if [ "$1" = Bash ]; then json=$(jq -nc --arg c "$2" '{tool_name:"Bash",tool_input:{command:$c}}')
  else json=$(jq -nc --arg t "$1" --arg u "$2" '{tool_name:$t,tool_input:{url:$u}}'); fi
  printf '%s' "$json" | hack/agent-guard.sh 2>/dev/null
}
expect() { # want-code tool command
  local got; run "$2" "$3"; got=$?
  [ "$got" = "$1" ] || { echo "FAIL (want $1, got $got): $2: $3"; fails=$((fails + 1)); }
}
refuse() { expect 2 Bash "$1"; }
allow() { expect 0 Bash "$1"; }

touch "$AMBIT_AGENT_GUARD_MARKER"   # marker on

# Refused: the context, a bare client, the cluster name, the addresses, the node container.
refuse 'kubectl --context kind-ambit get pods'
refuse 'kubectl --context=kind-ambit -n ambit-system get pods'
refuse 'KUBECONFIG=/tmp/own helm --kube-context kind-ambit ls'
refuse 'kubectl get pods'
refuse 'helm upgrade --install ambit charts/ambit'
refuse 'k9s'
refuse 'stern -n ambit-system console'
refuse 'ambit local status'
refuse 'KUBECONFIG=$HOME/.kube/config kubectl get pods'
refuse 'KUBECONFIG=~/.kube/config kubectl get pods'
refuse 'cd web && kubectl get pods'
refuse 'echo hi | xargs kubectl get pod'
refuse 'bash -c "kubectl get pods"'
refuse "sh -c 'kubectl delete pod x'"
refuse 'make image install'
refuse 'KUBECONFIG=/tmp/own make kind-down'
refuse 'KUBECONFIG=/tmp/own KIND_CLUSTER=ambit make image'
refuse 'KUBECONFIG=/tmp/own bash test/upgrade.sh'
refuse 'KUBECONFIG=/tmp/own kubectl --kubeconfig ~/.kube/config get pods'
refuse 'echo KUBECONFIG=/tmp/own; kubectl get pods'
refuse 'timeout -k 5 60 kubectl get pods'
refuse '(>/dev/null kubectl get pods)'
refuse 'find . -name x -exec kubectl get pod {} +'
refuse 'kubectl exec pod -- sh --help'
refuse 'KUBECONFIG=/tmp/own kubectl --server https://127.0.0.1:8443 get pods'
refuse 'curl http://127.1:8080/'
refuse 'nc localhost 8080'
refuse 'docker unpause ambit-control-plane'
refuse 'lockf /tmp/ambit-kind.lock sh -c "make image install && test/step5.sh"'
refuse 'bash test/step5.sh'
refuse 'kind delete cluster --name ambit'
refuse 'kind delete cluster --name=ambit'
refuse 'kind export kubeconfig --name ambit'
refuse 'kind get kubeconfig -n ambit'
refuse 'curl http://console.localtest.me:8080/api/usage'
refuse 'curl -s https://console.localtest.me:8443/'
refuse 'curl http://CONSOLE.LocalTest.Me.:8080/'
refuse 'curl localhost:8080/healthz'
refuse 'wget -qO- http://127.0.0.1:8443/'
refuse 'curl http://[::1]:8080/'
refuse 'curl "http://[::ffff:127.0.0.1]:8080/"'
refuse 'curl http://localhost.:8080/'
refuse 'curl http://0.0.0.0:8080/'
refuse 'BASE=http://localhost:8080 npx playwright test e2e/shell.spec.ts'
refuse 'npx playwright test --base-url http://localhost:8080'
refuse 'AMBIT_E2E_CONTEXT=kind-ambit npx playwright test e2e/console.spec.ts'
refuse 'node -e "fetch(\"http://127.0.0.1:8080\")"'
refuse 'export BASE=http://localhost:8080; curl $BASE/x'
refuse 'docker exec ambit-control-plane crictl ps'
refuse 'docker stop ambit-control-plane'
refuse 'docker rm -f ambit-control-plane'
refuse 'docker kill ambit-control-plane'
expect 2 WebFetch 'http://console.localtest.me:8080/'
expect 2 mcp__playwright__browser_navigate 'http://localhost:8080/'
expect 2 mcp__example__http_request 'http://127.0.0.1:8080/'
expect 2 mcp__plugin_chrome-devtools-mcp_chrome-devtools__navigate_page 'http://[::1]:8443/'

# Allowed: an own kubeconfig, other clusters, text that only mentions the names, other ports and hosts.
allow 'KUBECONFIG=/tmp/own/kubeconfig kubectl get pods'
allow 'kubectl --kubeconfig /tmp/own/kubeconfig get pods'
allow 'kubectl --kubeconfig=/tmp/own/kubeconfig get pods'
allow 'export KUBECONFIG=/tmp/own/kubeconfig && kubectl get pods && helm ls'
allow 'lockf /tmp/ambit-kind.lock sh -c "KUBECONFIG=/tmp/own KIND_CLUSTER=ambit-w1 make image install && KUBECONFIG=/tmp/own test/step5.sh"'
allow 'KIND_CLUSTER=ambit-w1 KUBECONFIG=/tmp/own make kind-down'
allow 'KUBECONFIG=/tmp/own/.kube/config kubectl get pods'
allow 'kubectl config current-context'
allow 'kubectl --help'
allow 'test/agent-guard_test.sh'
allow 'kubectl config get-contexts | grep kind-ambit-worker'
allow 'kubectl version --client'
allow 'helm template charts/ambit'
allow 'helm lint charts/ambit'
allow 'kind create cluster --name ambit-w1 --kubeconfig /tmp/own/kubeconfig'
allow 'kind delete cluster --name ambit-w1'
allow 'kind get clusters'
allow 'curl http://localhost:18080/healthz'
allow 'curl http://console.localtest.me:18443/'
allow 'curl https://example.com/localhost:8080'
allow 'curl http://localhost:5173/'
allow 'npx playwright test e2e/shell.spec.ts'
allow 'docker ps'
allow 'docker exec ambit-w1-control-plane crictl ps'
allow 'docker rm -f ambit-w1-control-plane'
allow 'grep -rn "localhost:8080" docs/'
allow 'grep -rn "kind-ambit" docs/ internal/'
allow 'rg "kubectl --context kind-ambit" docs'
allow 'cat docs/maintainers/ui-testing.md | head -20'
allow 'echo "never run curl http://localhost:8080"'
allow 'git commit -m "refuse curl to console.localtest.me:8080 and kubectl on kind-ambit"'
allow 'gh pr create --body "docker exec ambit-control-plane is refused"'
allow 'sed -i s/localhost:8080/localhost:5173/ web/README.md'
allow 'go test ./...'
allow 'ls'
KUBECONFIG=/tmp/own/kubeconfig expect 0 Bash 'kubectl get pods'   # the session's own environment

: > "$home/off"; rm -f "$AMBIT_AGENT_GUARD_MARKER"   # marker off: nothing is refused
refuse_off() { expect 0 Bash "$1"; }
refuse_off 'kubectl --context kind-ambit get pods'
refuse_off 'kubectl get pods'
refuse_off 'kind delete cluster --name ambit'
refuse_off 'curl http://console.localtest.me:8080/'
refuse_off 'docker rm -f ambit-control-plane'
expect 0 WebFetch 'http://localhost:8080/'

[ "$fails" = 0 ] && echo "agent-guard tests passed" || { echo "$fails failed"; exit 1; }
