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
refuse 'lockf -k /tmp/ambit-kind.lock sh -c "make image install && test/step5.sh"'
refuse 'lockf -k -t 595 /tmp/ambit-kind.lock kubectl get pods'
refuse 'lockf -k -t 595 /tmp/ambit-kind.lock make image install'
refuse 'lockf -k -t 595 /tmp/ambit-kind.lock sh -c "make image install && test/step5.sh"'
refuse 'lockf -kt 595 /tmp/ambit-kind.lock kubectl get pods'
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
# An env prefix before `bash <script>` counts like one before `<script>` (#717).
allow 'KUBECONFIG=/tmp/own KIND_CLUSTER=w1 bash test/chart.sh'
allow 'KUBECONFIG=/tmp/own test/chart.sh'
allow 'export KUBECONFIG=/tmp/own && bash test/chart.sh'
allow 'KUBECONFIG=/tmp/own bash test/upgrade.sh'
allow 'env KUBECONFIG=/tmp/own bash test/x.sh'
allow "KUBECONFIG=/tmp/own sh -c 'bash test/x.sh'"
allow 'KUBECONFIG="/tmp/my own/config" bash test/x.sh'
allow 'FOO=1 KUBECONFIG=/tmp/own bash test/x.sh'
allow 'KUBECONFIG=/tmp/own bash -c "kubectl get pods; bash test/x.sh"'
refuse 'FOO=1 bash test/x.sh'
refuse 'KUBECONFIG=~/.kube/config bash test/chart.sh'
refuse 'KUBECONFIG=$HOME/.kube/config bash test/chart.sh'
refuse 'env KUBECONFIG=~/.kube/config bash test/x.sh'
refuse "KUBECONFIG=~/.kube/config sh -c 'bash test/x.sh'"
refuse 'KUBECONFIG="$HOME/.kube/config" bash test/x.sh'
refuse 'FOO=1 KUBECONFIG=~/.kube/config bash test/x.sh'
refuse 'KUBECONFIG=/tmp/own env -i bash test/x.sh'
refuse 'KUBECONFIG=/tmp/own env -u KUBECONFIG bash test/x.sh'
refuse 'KUBECONFIG=/tmp/own bash test/x.sh && bash test/y.sh'
refuse "KUBECONFIG=/tmp/own sh -c 'unset KUBECONFIG; kubectl get pods'"
refuse "KUBECONFIG=/tmp/own sh -c 'export KUBECONFIG=~/.kube/config; kubectl get pods'"
# An env prefix before a heredoc shell counts like one before `bash <script>` (#734): the heredoc body is checked with it.
refuse $'KUBECONFIG=~/.kube/config bash <<EOF\nkubectl get pods\nEOF'
refuse $'env KUBECONFIG=~/.kube/config bash <<EOF\nkubectl get pods\nEOF'
refuse $'FOO=1 bash <<EOF\nkubectl get pods\nEOF'
refuse $'FOO=1 bash <<EOF\ncurl http://localhost:8080/\nEOF'
refuse $'FOO=1 bash <<EOF\nbash test/x.sh\nEOF'
refuse $'KUBECONFIG=/tmp/own bash <<EOF\nunset KUBECONFIG; kubectl get pods\nEOF'
refuse $'KUBECONFIG=/tmp/own bash <<EOF\nexport KUBECONFIG=~/.kube/config; kubectl get pods\nEOF'
refuse $'KUBECONFIG=/tmp/own env -i bash <<EOF\nkubectl get pods\nEOF'
refuse $'KUBECONFIG=/tmp/own env -u KUBECONFIG bash <<EOF\nkubectl get pods\nEOF'
refuse $'KUBECONFIG=/tmp/own cat <<EOF | FOO=1 bash\nkubectl --context kind-ambit get pods\nEOF'
refuse $'KUBECONFIG=/tmp/own cat <<EOF | FOO=1 bash\nkubectl get pods\nEOF'   # the variable is for cat, not for bash
refuse $'KUBECONFIG=/tmp/own bash -c true; bash <<EOF -s\nkubectl get pods\nEOF'   # another shell of the line has the variable
refuse $'KUBECONFIG=/tmp/own bash -c true; FOO=1 bash <<EOF\nkubectl get pods\nEOF'
KUBECONFIG=/tmp/own/kubeconfig expect 2 Bash $'env -i bash <<EOF\nkubectl get pods\nEOF'   # the session's own file is not inherited
KUBECONFIG=/tmp/own/kubeconfig expect 2 Bash $'env -u KUBECONFIG bash <<EOF\nkubectl get pods\nEOF'
# Refused: a heredoc or -c script that a shell runs, a command after a quoted separator, `env -i` / `env -u`, numeric addresses,
# addresses and names built from variables of the same command.
refuse $'bash <<EOF\nkubectl get pods\nEOF'
refuse $'cat <<EOF | bash\nkubectl get pods\nEOF'
refuse $'KUBECONFIG=/tmp/own bash <<\'EOF\'\ncurl http://localhost:8080/\nEOF'
refuse "bash -c 'echo \"a;b\"; kubectl get pods'"
refuse 'echo "a; b" ; kubectl get pods'
refuse 'echo "$(kubectl get pods)"'
refuse 'echo "x" && kubectl --context kind-ambit get pods'
refuse 'eval "kubectl get pods"'
refuse 'xargs -I{} sh -c "kubectl get pod {}"'
refuse 'env -u FOO kubectl get pods'
refuse 'env -u FOO curl http://localhost:8080/'
refuse 'env KUBECONFIG=~/.kube/config kubectl get pods'
refuse "env -S 'kubectl get pods'"
refuse 'KUBECONFIG=/tmp/own env -i kubectl get pods'
refuse 'curl http://2130706433:8080/'
refuse 'curl http://0x7f000001:8080/'
refuse 'curl http://017700000001:8080/'
refuse 'curl http://0x7f.0.0.1:8080/'
refuse 'curl http://0177.0.0.1:8080/'
refuse 'nc 2130706433 8080'
refuse 'host=localhost; port=8080; curl $host:$port'
refuse 'host=localhost; curl http://${host}:8080/'
refuse 'port=8443; curl localhost:$port'
refuse 'export H=localtest.me; curl http://console.$H:8080/'
refuse 'k=kubectl; $k get pods'
refuse 'ctx=kind-ambit; KUBECONFIG=/tmp/own kubectl --context $ctx get pods'
KUBECONFIG=/tmp/own/kubeconfig expect 2 Bash 'env -i kubectl get pods'   # the session's own file is not inherited
KUBECONFIG=/tmp/own/kubeconfig expect 2 Bash 'env -i PATH=/usr/bin kubectl get pods'
KUBECONFIG=/tmp/own/kubeconfig expect 2 Bash 'env -u KUBECONFIG kubectl get pods'
KUBECONFIG=/tmp/own/kubeconfig expect 2 Bash 'unset KUBECONFIG; kubectl get pods'
KUBECONFIG=/tmp/own/kubeconfig expect 2 Bash 'KUBECONFIG=/tmp/own/kubeconfig env -i kubectl get pods'
expect 2 WebFetch 'http://2130706433:8080/'
expect 2 WebFetch 'http://console.localtest.me:8080/'
expect 2 mcp__playwright__browser_navigate 'http://localhost:8080/'
expect 2 mcp__example__http_request 'http://127.0.0.1:8080/'
expect 2 mcp__plugin_chrome-devtools-mcp_chrome-devtools__navigate_page 'http://[::1]:8443/'

# Allowed: an own kubeconfig, other clusters, text that only mentions the names, other ports and hosts.
allow 'KUBECONFIG=/tmp/own/kubeconfig kubectl get pods'
allow 'kubectl --kubeconfig /tmp/own/kubeconfig get pods'
allow 'kubectl --kubeconfig=/tmp/own/kubeconfig get pods'
allow 'export KUBECONFIG=/tmp/own/kubeconfig && kubectl get pods && helm ls'
allow 'lockf -k /tmp/ambit-kind.lock sh -c "KUBECONFIG=/tmp/own KIND_CLUSTER=ambit-w1 make image install && KUBECONFIG=/tmp/own test/step5.sh"'
allow 'lockf -k -t 595 /tmp/ambit-kind.lock sh -c "KUBECONFIG=/tmp/own KIND_CLUSTER=ambit-w1 make image install && KUBECONFIG=/tmp/own test/step5.sh"'
allow 'KUBECONFIG=/tmp/own KIND_CLUSTER=ambit-w1 lockf -k -t 595 /tmp/ambit-kind.lock make image install'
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
# Allowed: a separator or a heredoc that is only text; an own kubeconfig set with env.
allow $'bash <<EOF\necho hi\nEOF'
allow $'FOO=1 bash <<EOF\necho "run kubectl get pods; curl localhost:8080"\nEOF'
allow $'FOO=1 bash <<\'EOF\'\ncat notes.md\nEOF'
allow $'KUBECONFIG=/tmp/own bash <<EOF\nkubectl get pods\nEOF'
allow $'env KUBECONFIG=/tmp/own bash <<EOF\nkubectl get pods\nEOF'
allow $'FOO=1 KUBECONFIG=/tmp/own bash <<EOF\nkubectl get pods\nbash test/x.sh\nEOF'
allow $'cat <<EOF | FOO=1 KUBECONFIG=/tmp/own bash\nkubectl get pods\nEOF'
allow $'bash -c true; KUBECONFIG=/tmp/own bash <<EOF -s\nkubectl get pods\nEOF'
KUBECONFIG=/tmp/own/kubeconfig expect 0 Bash $'FOO=1 bash <<EOF\nkubectl get pods\nEOF'   # the session's own environment
allow 'echo "run kubectl get pods; then stop"'
allow "printf '%s\n' 'kubectl get pods | grep x'"
allow 'git commit -m "docs: kubectl get pods && helm ls; curl localhost:8080"'
allow $'cat <<\'EOF\'\nkubectl get pods\ncurl http://localhost:8080/\nEOF'
allow $'cat > notes.md <<EOF\nkubectl --context kind-ambit get pods; docker rm -f ambit-control-plane\nEOF'
allow $'gh pr create --body "$(cat <<\'EOF\'\nUse kubectl get pods; curl localhost:8080\nEOF\n)"'
allow $'cat <<-EOF\n\tkubectl get pods\n\tEOF\nls'
allow 'env KUBECONFIG=/tmp/own/kubeconfig kubectl get pods'
allow 'env -i KUBECONFIG=/tmp/own/kubeconfig PATH=/usr/bin kubectl get pods'
allow 'env -u FOO KUBECONFIG=/tmp/own/kubeconfig kubectl get pods'
allow "env -S 'kubectl --kubeconfig /tmp/own/kubeconfig get pods'"
allow 'unset KUBECONFIG; KUBECONFIG=/tmp/own/kubeconfig kubectl get pods'
allow 'curl http://2130706433:18080/'
allow 'curl http://3232235777:8080/'
allow 'nc 100000000 8080'
allow 'host=localhost; port=5173; curl $host:$port'
allow 'k=kubectl; $k config current-context'
allow 'ls'
KUBECONFIG=/tmp/own/kubeconfig expect 0 Bash 'kubectl get pods'   # the session's own environment
KUBECONFIG=/tmp/own/kubeconfig expect 0 Bash 'env -u FOO kubectl get pods'

: > "$home/off"; rm -f "$AMBIT_AGENT_GUARD_MARKER"   # marker off: nothing is refused
refuse_off() { expect 0 Bash "$1"; }
refuse_off 'kubectl --context kind-ambit get pods'
refuse_off 'kubectl get pods'
refuse_off 'kind delete cluster --name ambit'
refuse_off 'curl http://console.localtest.me:8080/'
refuse_off 'docker rm -f ambit-control-plane'
expect 0 WebFetch 'http://localhost:8080/'

[ "$fails" = 0 ] && echo "agent-guard tests passed" || { echo "$fails failed"; exit 1; }
