# Helpers of the public front door's tests (test/stepfd.sh, test/stepplatforms.sh). Source after test/lib.sh. The caller sets
# NS, W (from test/lib.sh), PUB (the public host name), PA and PB (local ports of two public gateway pods, see `forward`),
# and calls stop_forwards when it ends (the port-forward processes are in $W/forward.pids).
PY=(uv run --no-project python)
past() { date -u -v-1H +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -d '1 hour ago' +%Y-%m-%dT%H:%M:%SZ; }
# one local port per gateway pod
forward() { # forward POD -> prints the local port. kubectl port-forward ends when its connection idles for a while or a connection
  # to it is refused, so a small loop starts it again. Its process id goes to a file: this runs in a command substitution.
  local port; port=$("${PY[@]}" -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
  bash -c 'while :; do kubectl -n "$0" port-forward "pod/$1" "$2:8443" >/dev/null 2>&1; sleep 0.3; done' "$NS" "$1" "$port" >/dev/null 2>&1 &
  echo $! >> "$W/forward.pids"
  for _ in $(seq 1 30); do (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null && break; sleep 0.5; done
  echo "$port"
}
stop_forwards() { # each id is a loop: note its kubectl, stop the loop (or it starts another), then stop the kubectl
  local p c kids; for p in $(cat "$W/forward.pids" 2>/dev/null); do
    kids=$(pgrep -P "$p" 2>/dev/null || true)
    kill "$p" 2>/dev/null || true
    for c in $kids; do kill "$c" 2>/dev/null || true; done
  done
  : > "$W/forward.pids"
}
# wait_server_settled NAME: the front-door label has reached the proxy pod of server NAME and the rollout it starts has ended (issue #562).
# The label is a change of the proxy Deployment's pod template. The new proxy pod starts, ToolHive's proxy runner recreates the MCP
# server pod NAME-0, and only when the new proxy is Ready does the old proxy pod stop. A call that runs in between meets a proxy that
# is shutting down or an MCP server that has just started, and ToolHive answers "-32000 Timeout" for both. So: the template has the
# label, the Deployment is rolled out, the pods are one proxy pod (owned by a ReplicaSet NAME-<hash>) and one MCP server pod (owned by
# the StatefulSet NAME), both Ready and none being deleted, and the same pods and Deployment generation are there 8 seconds later
# (a reconcile that comes late starts one more rollout). Each kubectl call has a time limit: wait_for tests its deadline between calls.
server_state() { # SERVER: prints "settled <generation> <pod uids>" or "unsettled ..."
  kubectl --request-timeout=20s -n "$NS" get deploy,pods -o json | "${PY[@]}" -c '
import json, re, sys
s = sys.argv[1]
items = json.load(sys.stdin)["items"]
gen = [d["metadata"]["generation"] for d in items if d["kind"] == "Deployment" and d["metadata"]["name"] == s]
def owner(p, kind, ok):
    return any(o["kind"] == kind and ok(o["name"]) for o in p["metadata"].get("ownerReferences", []))
proxy = [p for p in items if p["kind"] == "Pod" and owner(p, "ReplicaSet", lambda n: re.fullmatch(re.escape(s) + "-[a-z0-9]+", n))]
mcp = [p for p in items if p["kind"] == "Pod" and owner(p, "StatefulSet", lambda n: n == s)]
ready = lambda p: not p["metadata"].get("deletionTimestamp") and any(c["type"] == "Ready" and c["status"] == "True" for c in p["status"].get("conditions", []))
ok = len(gen) == 1 and len(proxy) == 1 and len(mcp) == 1 and all(map(ready, proxy + mcp))
print("settled" if ok else "unsettled", gen, sorted(p["metadata"]["uid"] for p in proxy + mcp))' "$1"
}
server_pods_settled() { # SERVER: the state is "settled" and is the same 8 seconds later
  local a b; a=$(server_state "$1") && [[ "$a" == settled* ]] || return 1
  sleep 8; b=$(server_state "$1") && [[ "$a" == "$b" ]]
}
wait_server_settled() { # SERVER [CHECK]: CHECK is the check number of a tagged check that calls this helper
  local s=$1 ck=${2:-0} k="kubectl --request-timeout=20s -n $NS"
  wait_for 180 "[[ \$($k get deploy '$s' -o jsonpath='{.spec.template.metadata.labels.ambitproject\\.dev/front-door}') == true ]]" || fail "$ck the proxy Deployment of server $s has no front-door label in its pod template"
  $k rollout status "deploy/$s" --timeout=300s >/dev/null || fail "$ck the proxy of server $s did not finish its rollout"
  wait_for 240 "server_pods_settled '$s'" || fail "$ck the pods of server $s did not settle: $($k get pods --no-headers 2>&1 | awk -v s="$s-" 'index($1, s) == 1' | tr '\n' ';')"
}
# public_pods: PODS = the running public gateway pods that are not being deleted (an old pod of a rollout is still "Running")
public_pods() {
  PODS=($(kubectl -n "$NS" get pods -l gateway.networking.k8s.io/gateway-name=ambit-public -o json | "${PY[@]}" -c '
import json, sys
for p in json.load(sys.stdin)["items"]:
    if p["status"].get("phase") == "Running" and not p["metadata"].get("deletionTimestamp") and all(c.get("ready") for c in p["status"].get("containerStatuses", [])):
        print(p["metadata"]["name"])'))
}
# reforward: new forwards to the running public gateway pods; sets PODS, PA and PB
reforward() {
  stop_forwards
  public_pods
  PA=$(forward "${PODS[0]}"); PB=$(forward "${PODS[${#PODS[@]}-1]}")
}
pub() { # pub PORT PATH [curl args]: HTTP status of one request to the public Gateway; body in $W/pub, headers in $W/pubh
  local port=$1 path=$2; shift 2
  local c try
  for try in 1 2; do # 000: the port-forward was just restarted
    c=$(command curl -sS -o "${PUBOUT:-$W/pub}" -D "${PUBHDR:-$W/pubh}" -w '%{http_code}' --max-time 15 --cacert "$W/ca.pem" --resolve "$PUB:$port:127.0.0.1" "$@" "https://$PUB:$port$path" 2>"$W/pub.err" || true)
    [[ "$c" != 000 ]] && break
    sleep 1
  done
  echo "$c"
}
MCPH=(-H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
INIT='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"stepfd","version":"1"}}}'
pinit() { # pinit PORT [curl args]: opens an MCP session on the public Gateway; sets PCODE (the status) and PSID. No subshell: PSID must survive.
  local port=$1; shift
  PCODE=$(pub "$port" /mcp -X POST "${MCPH[@]}" -d "$INIT" "$@")
  PSID=$(awk 'tolower($1)=="mcp-session-id:"{print $2}' "$W/pubh" | tr -d '\r')
}
psend() { # psend PORT JSON [curl args]: one request in the open session; prints the status; the answer's JSON is in $W/pubj
  local port=$1 json=$2; shift 2
  local c; c=$(pub "$port" /mcp -X POST -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' -H "Mcp-Session-Id: $PSID" -d "$json" "$@")
  awk '/^data: /{print substr($0, 7); next} /^\{/{print}' "$W/pub" > "$W/pubj"
  echo "$c"
}
ptools() { # ptools PORT [curl args]: the tool names of a new session, space separated; "<status>" when it cannot be opened
  pinit "$@"
  local c=$PCODE
  [[ "$c" == 200 && -n "$PSID" ]] || { echo "<$c>"; return; }
  psend "$1" '{"jsonrpc":"2.0","method":"notifications/initialized"}' "${@:2}" >/dev/null
  c=$(psend "$1" '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' "${@:2}")
  [[ "$c" == 200 ]] || { echo "<$c>"; return; }
  "${PY[@]}" -c 'import json,sys;print(" ".join(sorted(t["name"] for t in json.load(open(sys.argv[1]))["result"]["tools"])))' "$W/pubj"
}
# pubk PORT PATH [curl args]: one request, classified: ok | limited | refused | other:<status>. A limit answers 429, or (agentgateway
# maps an error of an MCP request to a JSON-RPC error) 200 with an "error" in the body.
pubk() {
  local out c; out=$(mktemp "$W/pk.XXXXXX")
  c=$(PUBOUT=$out PUBHDR=/dev/null pub "$@")
  case $c in
    429) echo limited ;;
    403) echo refused ;;
    200) if grep -qi 'rate limit' "$out"; then echo limited; elif grep -q '"error"' "$out"; then echo "other:200-error"; else echo ok; fi ;;
    *) echo "other:$c" ;;
  esac
  rm -f "$out"
}
