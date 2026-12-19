#!/usr/bin/env bash
# Test of live_pods and live_pod in test/lib.sh (issue #957): pods that are being deleted (deletion timestamp) are left out of the
# list a step reads right after a restart. A stub kubectl feeds a fixed pod list to the real kubectl, which applies the go-template
# of live_pods (no cluster is used).
set -uo pipefail
cd "$(dirname "$0")/.."
fails=0
stub=$(mktemp -d); trap 'kill "${srv:-}" 2>/dev/null; rm -rf "$stub"' EXIT
export FAKE=$stub/pods.json NS=ambit-system KUBECONFIG=$stub/kubeconfig
# A small local API server answers the discovery calls and returns the pods of $FAKE for "get pods"; the real kubectl applies the template.
python3 -I - "$stub" "$FAKE" <<'PY' &
import http.server, json, sys
stub, fake = sys.argv[1], sys.argv[2]
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def do_GET(self):
        p = self.path.split("?")[0]
        if p == "/api": d = {"kind": "APIVersions", "versions": ["v1"]}
        elif p == "/apis": d = {"kind": "APIGroupList", "groups": []}
        elif p == "/api/v1": d = {"kind": "APIResourceList", "groupVersion": "v1", "resources": [{"name": "pods", "namespaced": True, "kind": "Pod", "verbs": ["get", "list"]}]}
        elif p.endswith("/pods"): d = json.load(open(fake))
        else: d = {}
        b = json.dumps(d).encode(); self.send_response(200); self.send_header("Content-Type", "application/json"); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
s = http.server.HTTPServer(("127.0.0.1", 0), H)
open(stub + "/port", "w").write(str(s.server_port)); s.serve_forever()
PY
srv=$!; disown
for _ in $(seq 1 50); do [[ -s "$stub/port" ]] && break; sleep 0.1; done
printf 'apiVersion: v1\nkind: Config\nclusters: [{name: c, cluster: {server: "http://127.0.0.1:%s"}}]\ncontexts: [{name: x, context: {cluster: c, user: u}}]\nusers: [{name: u, user: {}}]\ncurrent-context: x\n' "$(cat "$stub/port")" > "$KUBECONFIG"
pod() { printf '{"kind":"Pod","apiVersion":"v1","metadata":{"name":"%s"%s},"spec":{},"status":{"phase":"Running"}}' "$1" "${2:+,\"deletionTimestamp\":\"2026-12-19T00:00:00Z\"}"; }
list() { local IFS=,; printf '{"kind":"List","apiVersion":"v1","items":[%s]}' "$*" > "$FAKE"; }
check() { # check NAME GOT WANT
  [[ "$2" == "$3" ]] || { echo "FAIL $1: got '$2', want '$3'"; fails=$((fails + 1)); }
}
run() { (export BASE=http://console.localtest.me:38080 AMBIT_ALLOW_DEFAULT_PORT=1; source test/lib.sh; FINISHED=1; "$@"); }

list "$(pod old-1 t)" "$(pod new-1)" "$(pod new-2)"
check "old pod first, new pods after" "$(run live_pods "$NS" -l a=b | tr '\n' ' ')" "new-1 new-2 "
check "live_pod skips the old pod" "$(run live_pod "$NS" -l a=b)" "new-1"
list "$(pod old-1 t)"
check "only a pod being deleted: empty list" "$(run live_pods "$NS" -l a=b)" ""
check "only a pod being deleted: live_pod is empty" "$(run live_pod "$NS" -l a=b)" ""
list
check "no pods" "$(run live_pods "$NS")" ""
[[ $fails == 0 ]] && echo "PASS lib-live-pods_test" || exit 1
