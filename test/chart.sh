#!/usr/bin/env bash
# Rendering checks for chart rules a cluster test would only find late. No cluster needed.
set -euo pipefail
cd "$(dirname "$0")/.."
out=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml)
check() { export -n out; uv run --no-project --with pyyaml python -c "import sys,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
def one(kind,name): return [x for x in docs if x['kind']==kind and __import__('fnmatch').fnmatch(x['metadata']['name'],name)][0]
$1" <<<"$out" || { echo "FAIL chart: $2"; exit 1; }; }
check 'd=one("Deployment","ambit-router"); s=d["spec"]; t=s["template"]["spec"]
assert "replicas" not in s
assert t["terminationGracePeriodSeconds"]==35
assert t["containers"][0]["lifecycle"]["preStop"]["sleep"]["seconds"]==5' "router Deployment: no replicas, grace 35 s, preStop sleep 5 s"
check 'r=one("Role","ambit-router")["rules"]
assert all(x.get("resourceNames") and set(x["resourceNames"])<={"ambit-router-config","ambit-router-credentials"} for x in r), r' "router RBAC names its two objects only"
check 'n=one("NetworkPolicy","ambit-router")["spec"]["ingress"]
assert any(f.get("podSelector",{}).get("matchLabels",{}).get("gateway.networking.k8s.io/gateway-name")=="ambit" for i in n for f in i.get("from",[]))' "only the gateway reaches port 9000"
# While the counter store is away, a model call of a person with a Budget is answered at once (#1268): the ratelimit
# service does not wait for a connection, and gives a silent one up after 3 s. docs/upgrading.md gives the same two
# values as a step before the upgrade; other values there would be a field conflict for a server-side upgrade.
check 'e={x["name"]:x.get("value") for x in one("Deployment","ambit-ratelimit")["spec"]["template"]["spec"]["containers"][0]["env"]}
assert e.get("REDIS_POOL_ON_EMPTY_BEHAVIOR")=="ERROR" and e.get("REDIS_TIMEOUT")=="3s", e' "the ratelimit service does not wait for a counter store that is away"
grep -q 'set env deploy/ambit-ratelimit REDIS_POOL_ON_EMPTY_BEHAVIOR=ERROR REDIS_TIMEOUT=3s$' docs/upgrading.md ||
  { echo "FAIL chart: docs/upgrading.md does not give the chart's two ratelimit values as the step before the upgrade"; exit 1; }
check 'n=one("NetworkPolicy","ambit-otel-collector")["spec"]
assert n["podSelector"]["matchLabels"]=={"app.kubernetes.io/name":"ambit-otel-collector"} and n["policyTypes"]==["Ingress"], n
otlp=[i for i in n["ingress"] if i["ports"]==[{"port":4317}]]
assert len(otlp)==1 and len(otlp[0]["from"])==2, n
names=set(otlp[0]["from"][0]["podSelector"]["matchExpressions"][0]["values"]) | set(otlp[0]["from"][1]["podSelector"]["matchExpressions"][0]["values"])
assert names=={"ambit","ambit-guard","ambit-controller","ambit-console","ambit-auth","ambit-hydra"}, names  # the public gateway only with the front door
assert all("from" not in i for i in n["ingress"] if i["ports"]!=[{"port":4317}]) and [i["ports"] for i in n["ingress"] if "from" not in i]==[[{"port":8888},{"port":13133}]], n' "the collector's OTLP port admits Ambit's own senders only; the metrics and health ports stay open"
check 'n=one("NetworkPolicy","ambit-console")["spec"]
assert n["podSelector"]=={"matchLabels":{"app.kubernetes.io/name":"ambit-console"}} and n["policyTypes"]==["Ingress"], n
assert n["ingress"]==[{"from":[{"podSelector":{"matchLabels":{"gateway.networking.k8s.io/gateway-name":"ambit"}}}],"ports":[{"port":8080}]},{"ports":[{"port":8084}]}], n
# no other policy that selects the console opens 8080 (policies add up). A policy selects the console by an empty selector, by
# matchLabels, or by matchExpressions; a rule opens 8080 when it lists no ports, a port entry without a port number (every port of
# the protocol), the number 8080, the container port name "http", or a range that contains 8080.
pod=one("Deployment","ambit-console")["spec"]["template"]["metadata"]["labels"]
def selects(sel):
    if any(pod.get(k)!=v for k,v in sel.get("matchLabels",{}).items()): return False
    for e in sel.get("matchExpressions",[]):
        has,v,op=e["key"] in pod,pod.get(e["key"]),e["operator"]
        if (op=="In" and v not in e.get("values",[])) or (op=="NotIn" and v in e.get("values",[])) or (op=="Exists" and not has) or (op=="DoesNotExist" and has): return False
    return True
def opens(p):
    if "port" not in p: return True
    if p["port"] in (8080,"http"): return True
    return isinstance(p["port"],int) and p.get("endPort") is not None and p["port"]<=8080<=p["endPort"]
for d in docs:
    if d["kind"]!="NetworkPolicy" or d["metadata"]["name"]=="ambit-console" or "Ingress" not in d["spec"].get("policyTypes",["Ingress"]) or not selects(d["spec"]["podSelector"]): continue
    for i in d["spec"].get("ingress",[]):
        assert i.get("ports") and not any(opens(p) for p in i["ports"]), d
# the check itself: each kind of rule that opens 8080 is seen as one
assert all(opens(p) for p in ({"port":8080},{"port":"http"},{"protocol":"TCP"},{"port":8000,"endPort":8090})) and not any(opens(p) for p in ({"port":8082},{"port":8084},{"port":8081,"endPort":8090},{"port":"metrics"}))
assert selects({}) and selects({"matchExpressions":[{"key":"app.kubernetes.io/name","operator":"In","values":["ambit-console"]}]}) and selects({"matchExpressions":[{"key":"app.kubernetes.io/name","operator":"NotIn","values":["dex"]}]}) and not selects({"matchLabels":{"app.kubernetes.io/name":"dex"}})' "the console's port 8080 admits the private Gateway's pods only; no other policy of the console opens it"
check 'def sel(s,pod):
    if any(pod.get(k)!=v for k,v in s.get("matchLabels",{}).items()): return False
    for e in s.get("matchExpressions",[]):
        has,v,op=e["key"] in pod,pod.get(e["key"]),e["operator"]
        if (op=="In" and v not in e.get("values",[])) or (op=="NotIn" and v in e.get("values",[])) or (op=="Exists" and not has) or (op=="DoesNotExist" and has): return False
    return True
def admits(pols,src,dst,port):
    # same-namespace pod to pod; NetworkPolicies add up. A rule without ports admits every port, a rule without from every source.
    for d in pols:
        if d["kind"]!="NetworkPolicy" or "Ingress" not in d["spec"].get("policyTypes",["Ingress"]) or not sel(d["spec"]["podSelector"],dst): continue
        for i in d["spec"].get("ingress",[]):
            if i.get("ports") is not None and not any(q.get("port") in (port,None) for q in i["ports"]): continue
            if "from" not in i or any("podSelector" in f and "namespaceSelector" not in f and sel(f["podSelector"],src) for f in i["from"]): return True
    return False
def isolated(pols,dst): return any(d["kind"]=="NetworkPolicy" and sel(d["spec"]["podSelector"],dst) for d in pols)
def proxy(n): return {"app":"mcpserver","app.kubernetes.io/name":"mcpserver","app.kubernetes.io/instance":n,"toolhive":"true","toolhive-name":n}
def backend(n): return {"app":n,"toolhive":"true"}
gw={"gateway.networking.k8s.io/gateway-name":"ambit"}
ctl={"app.kubernetes.io/name":"ambit-controller"}; con={"app.kubernetes.io/name":"ambit-console"}
# a proxy pod: the Gateway, the controller and the console reach port 8080, nothing else does, not even another proxy
assert all(admits(docs,s,proxy("a"),8080) for s in (gw,ctl,con))
assert not any(admits(docs,s,proxy("a"),p) for s in (proxy("b"),backend("b"),backend("a"),{}) for p in (8080,9000))
assert not any(admits(docs,s,proxy("a"),9000) for s in (gw,ctl,con))
# the pods of a ToolHive object of the customer (an MCPRemoteProxy or a VirtualMCPServer has app.kubernetes.io/name, no server pod): selected, with the same limit
for n in ("mcpremoteproxy","virtualmcpserver"):
    other={"app.kubernetes.io/name":n,"toolhive":"true"}
    assert isolated(docs,other) and all(admits(docs,s,other,8080) for s in (gw,ctl,con)) and not any(admits(docs,s,other,p) for s in (proxy("a"),backend("a"),{}) for p in (8080,9000)), n
# a pod that runs a server image: isolated, and no chart policy admits a proxy pod (the policy of each Server, from the controller, does)
for b in (backend("b"),dict(backend("b"),**{"toolhive-name":"b"})):
    assert isolated(docs,b), b
    assert not any(admits(docs,s,b,p) for s in (proxy("a"),proxy("b"),gw,ctl,con,backend("a"),{}) for p in (80,8080,9000)), b
# every ToolHive pod is selected by exactly one of the two policies
sp={d["metadata"]["name"]:d["spec"]["podSelector"] for d in docs if d["kind"]=="NetworkPolicy" and d["metadata"]["name"] in ("ambit-mcp-servers","ambit-mcp-servers-backends")}
assert set(sp)=={"ambit-mcp-servers","ambit-mcp-servers-backends"}, sp
for pod in (proxy("a"),backend("a"),{"app.kubernetes.io/name":"mcpremoteproxy","toolhive":"true"},{"toolhive":"true"}):
    assert sum(sel(s,pod) for s in sp.values())==1, pod
# the check itself: a policy that admits every proxy pod to the server pods is seen
bad=docs+[{"kind":"NetworkPolicy","spec":{"podSelector":{"matchLabels":{"toolhive":"true"}},"ingress":[{"from":[{"podSelector":{"matchLabels":{"app.kubernetes.io/name":"mcpserver"}}}]}]}}]
assert admits(bad,proxy("a"),backend("b"),9000) and admits(bad,proxy("a"),proxy("b"),8080)' "MCP servers: a proxy pod admits the Gateway, the controller and the console on 8080 and no other proxy; a ToolHive pod of your own keeps that limit; the pods of a server image admit no proxy pod (the controller adds the one of its own server)"
check 'p=one("AgentgatewayPolicy","ambit-console-client-address")["spec"]
assert p["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","name":"ambit-console"}], p
t=p["traffic"]["transformation"]["request"]
assert t=={"set":[{"name":"x-ambit-client-address","value":"string(source.address)"}]}, t' "the console route: the Gateway writes the caller address, replacing any value the caller sent"
check 'p=one("AgentgatewayPolicy","ambit-mcp-unknown-names")["spec"]
assert p["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","name":"ambit-mcp"}], p
c=p["traffic"]["transformation"]["conditional"]
assert len(c)==2, c
names="proxy.error.message == \"mcp: failed to send message: invalid request: invalid resource name\" || proxy.error.message.startsWith(\"mcp: failed to send message: invalid request: unknown service \") || proxy.error.message == \"mcp: invalid request parameters: invalid resource name\" || proxy.error.message.startsWith(\"mcp: invalid request parameters: unknown service \")"
# has(), not != null: a served call has no proxy.error, and reading it fails the answer with 503
seen="has(metadata.ambit_unknown_id) && has(proxy.error) && has(proxy.error.message) && ("
rid="(type(metadata.ambit_unknown_id) == double ? int(metadata.ambit_unknown_id) : metadata.ambit_unknown_id)"
assert c[0]["condition"]=="mcp.methodName == \"tools/call\"", c[0]
assert c[1]["condition"]=="mcp.methodName in [\"prompts/get\", \"resources/read\", \"resources/subscribe\", \"resources/unsubscribe\", \"tasks/get\", \"tasks/update\", \"tasks/cancel\", \"completion/complete\", \"skills/get\", \"resources/directory/read\", \"subscriptions/listen\"] && !has(mcp.tool) && !has(mcp.prompt) && !has(mcp.resource) && !has(mcp.task)", c[1]
texts=["This tool is not available to you, or it does not exist. Ask your Ambit admin for access.", "unknown resource"]
hits=[seen+"proxy.error.message.startsWith(\"mcp: authorization denied for tool\") || "+names+")", seen+names+")"]
for x,hit,text in zip(c,hits,texts):
    assert x["policy"]["request"]["metadata"]=={"ambit_unknown_id":"json(request.body).id"}, x
    r=x["policy"]["response"]
    assert r["set"]==[{"name":":status","value":hit+" ? uint(400) : null"}], r
    assert r["body"]==hit+" ? {\"jsonrpc\": \"2.0\", \"id\": "+rid+", \"error\": {\"code\": -32602, \"message\": \""+text+"\"}} : null", r' "MCP refused names: a tool call that is denied or names nothing gets HTTP 400 -32602 with one text and the request id; for the other methods an unresolved name gets the gateway's denial answer"
mcp_off=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --set mcp.enabled=false)
! grep -q 'name: ambit-mcp-unknown-names' <<<"$mcp_off" || { echo "FAIL chart: mcp.enabled=false renders ambit-mcp-unknown-names"; exit 1; }
# One MCP version and no event stream (docs/mcp-gateway.md, "MCP versions"). The expressions are pinned here; what they answer
# is tested on a gateway (test/c8.sh, test/stepfd.sh).
check 'p=one("AgentgatewayPolicy","ambit-mcp-version")["spec"]
assert p["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","name":"ambit-mcp"}], p
assert set(p["traffic"])=={"directResponse"}, p
c=p["traffic"]["directResponse"]["conditional"]
assert [x["policy"]["status"] for x in c]==[405,400,400], c
V="[\"2025-11-25\", \"2025-06-18\", \"2025-03-26\", \"2024-11-05\"]"
declared="request.headers[\"mcp-protocol-version\"], json(request.body).params._meta[\"io.modelcontextprotocol/protocolVersion\"]"
assert c[0]["condition"]=="request.method == \"GET\" && !request.path.startsWith(\"/.well-known/\")", c[0]
init="coalesce(json(request.body).params.protocolVersion, \"\")"
newer="type("+init+") == string && "+init+" >= \"2026-07-28\""
discover="coalesce(json(request.body).method, \"\") == \"server/discover\""
assert c[1]["condition"]=="!(coalesce("+declared+", \"2025-11-25\") in "+V+") || ("+newer+") || "+discover, c[1]
assert c[2]["condition"]=="coalesce(json(request.body).method, \"\") == \"subscriptions/listen\"", c[2]
h=[{x["name"]:x["value"] for x in e["policy"]["headers"]} for e in c]
assert h[0]=={"allow":"\"POST, DELETE\"","x-ambit-refusal":"\"event-stream\""}, h
assert h[1]=={"content-type":"\"application/json\"","x-ambit-refusal":"\"mcp-version\""}, h
assert h[2]=={"content-type":"\"application/json\"","x-ambit-refusal":"\"event-stream\""}, h
rid="\"id\": coalesce(json(request.body).id, null)"
assert c[1]["policy"]["bodyExpression"]=="{\"jsonrpc\": \"2.0\", "+rid+", \"error\": {\"code\": -32022, \"message\": \"Unsupported protocol version. This gateway speaks MCP 2025-11-25 and older.\", \"data\": {\"supported\": "+V+", \"requested\": ("+newer+") ? "+init+" : coalesce("+declared+", \"\")}}}", c[1]
assert c[2]["policy"]["bodyExpression"]=="{\"jsonrpc\": \"2.0\", "+rid+", \"error\": {\"code\": -32601, \"message\": \"Method not found: subscriptions/listen. This gateway does not offer an event stream.\"}}", c[2]' "one MCP version: GET gets 405, a version outside the list gets 400 -32022 with the list, subscriptions/listen is refused"
! grep -q 'name: ambit-mcp-version' <<<"$mcp_off" || { echo "FAIL chart: mcp.enabled=false renders ambit-mcp-version"; exit 1; }
check 's=one("Service","ambit-router")["spec"]["ports"][0]
assert s["port"]==9000 and s["appProtocol"]=="kubernetes.io/h2c"' "router Service is h2c on 9000"
check 'sa=one("AgentgatewayParameters","ambit")["spec"]["serviceAccount"]["metadata"]["annotations"]
assert sa=={"ambitproject.dev/test":"kind"}, sa' "gateway ServiceAccount carries gateway.serviceAccount.annotations"
etp() { helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml "$@" | sed -n '/kind: AgentgatewayParameters/,/^---/p' | grep -E 'externalTrafficPolicy' | tr -d ' '; }
[ -z "$(etp)" ] || { echo "FAIL chart: the default gateway Service has no externalTrafficPolicy field"; exit 1; }
! helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml --set gateway.service.externalTrafficPolicy=local >/dev/null 2>&1 || { echo "FAIL chart: a bad gateway.service.externalTrafficPolicy must fail the render"; exit 1; }
[ "$(etp --set gateway.service.externalTrafficPolicy=Local)" = 'externalTrafficPolicy:Local' ] || { echo "FAIL chart: gateway.service.externalTrafficPolicy=Local reaches the Service"; exit 1; }
[ -z "$(etp --set gateway.service.type=ClusterIP --set gateway.service.externalTrafficPolicy=Local)" ] || { echo "FAIL chart: no externalTrafficPolicy on a ClusterIP gateway Service"; exit 1; }
none=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml)
! grep -q 'serviceAccount:' <<<"$(sed -n '/kind: AgentgatewayParameters/,/^---/p' <<<"$none")" || { echo "FAIL chart: no serviceAccount overlay without annotations"; exit 1; }
check 'r=one("AgentgatewayPolicy","ambit-llm-route-headers")["spec"]["traffic"]["transformation"]["request"]["remove"]
assert set(r)=={"x-ambit-route","x-ambit-route-reason","x-ambit-config","x-ambit-classifier-input-tokens","x-ambit-classifier-output-tokens"}, r' "Gateway strips every header ambit-router sets, so a client cannot forge them"
# Every Gateway removes a client's copy of the router headers: "ambit" through the LLM policy or ambit-route-headers, "ambit-public" through ambit-route-headers.
hdr='r=[p["spec"]["traffic"]["transformation"]["request"]["remove"] for p in docs if p["kind"]=="AgentgatewayPolicy" and p["spec"].get("traffic",{}).get("phase")=="PreRouting" and "transformation" in p["spec"]["traffic"] and any(t["name"]==GW and t["kind"]=="Gateway" for t in p["spec"]["targetRefs"])]
assert len(r)==1 and set(r[0])>={"x-ambit-route","x-ambit-route-reason","x-ambit-config","x-ambit-classifier-input-tokens","x-ambit-classifier-output-tokens"}, (GW, r)'
nollm=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml --set llm.enabled=false)
bothgw=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml -f test/frontdoor/values.yaml)
for c in 'ambit out' 'ambit nollm' 'ambit bothgw' 'ambit-public bothgw'; do
  set -- $c
  uv run --no-project --with pyyaml python -c "import sys,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
GW='$1'
$hdr" <<<"${!2}" || { echo "FAIL chart: Gateway $1 removes the router headers ($2)"; exit 1; }
done
# A refused request is recorded as it came in, so the record fields that read these headers do so only for a request that was routed to a backend (an LLM call refused after routing keeps its label).
uv run --no-project --with pyyaml python -c "import sys,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
c=[x for x in docs if x['kind']=='ConfigMap' and x['metadata']['name']=='ambit-access-log-base'][0]
a={x['name']:x['expression'] for x in yaml.safe_load(c['data']['spec.yaml'])['frontend']['accessLog']['attributes']['add']}
for n,h in [('ambit.route','x-ambit-route'),('ambit.routeReason','x-ambit-route-reason'),('ambit.classifier.input_tokens','x-ambit-classifier-input-tokens'),('ambit.classifier.output_tokens','x-ambit-classifier-output-tokens')]:
    assert a[n]=='has(backend.name) ? request.headers[\"'+h+'\"] : \"\"', (n, a[n])" <<<"$bothgw" || { echo "FAIL chart: the access log reads the router headers only after routing"; exit 1; }
grep -q -- '--router-deployment=ambit-router' <<<"$out" || { echo "FAIL chart: controller flag"; exit 1; }
off=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --set routing.router.enabled=false)
! grep -q 'name: ambit-router$' <<<"$off" || { echo "FAIL chart: routing.router.enabled=false renders no ambit-router"; exit 1; }
! grep -q -- '--router-deployment' <<<"$off" || { echo "FAIL chart: no controller flag when off"; exit 1; }
# Quick start: the gateways accept tokens from Ambit's own Dex (llm/mcp.jwt.dex), fetched in-cluster.
qs=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml)
# `qs=... check_qs` exports qs to the function; a value over 128 KB in the environment makes exec of uv fail on Linux, so it is not exported.
check_qs() { export -n qs; uv run --no-project --with pyyaml python -c "import sys,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
def one(kind,name): return [x for x in docs if x['kind']==kind and __import__('fnmatch').fnmatch(x['metadata']['name'],name)][0]
$1" <<<"$qs" || { echo "FAIL chart: $2"; exit 1; }; }
check_qs 'for n in ("ambit-llm-auth","ambit-mcp-auth"):
  p=one("AgentgatewayPolicy",n)["spec"]["traffic"]["jwtAuthentication"]["providers"]
  assert p==[{"issuer":"http://console.localtest.me:8080/dex","audiences":["ambit-cli"],"jwks":{"remote":{"url":"http://ambit-dex.ambit-system.svc:5556/dex/keys"}}}], (n,p)' "jwt.dex points both gateways at Dex"
check_qs 'c=yaml.safe_load(one("Secret","ambit-dex-config")["stringData"]["config.yaml"])
assert c["oauth2"]["passwordConnector"]=="local", c["oauth2"]
assert c["staticClients"]==[{"id":"ambit-cli","name":"Ambit CLI","public":True}], c.get("staticClients")' "jwt.dex: Dex has the public ambit-cli client and the password grant"
check_qs 'e=one("Deployment","ambit-console")["spec"]["template"]["spec"]["containers"][0]["env"]
assert {"name":"AMBIT_DEX_URL","value":"http://ambit-dex:5556/dex"} in e' "console reaches Dex in-cluster"
check_qs 'e=one("Deployment","ambit-console")["spec"]["template"]["spec"]["containers"][0]["env"]
assert {"name":"AMBIT_LLM_URL","value":"http://llm.localtest.me:8080"} in e and {"name":"AMBIT_MCP_URL","value":"http://mcp.localtest.me:8080/mcp"} in e, e
assert not [x for x in e if x["name"]=="AMBIT_TEST_HOOKS"], "test hooks must be off by default"' "console gets the LLM and MCP URLs for key snippets"
ext=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set console.url=https://console.example.com --set llm.host=llm.example.com --set mcp.host=mcp.example.com --set gateway.tls.enabled=false)
qs=$ext check_qs 'e=one("Deployment","ambit-console")["spec"]["template"]["spec"]["containers"][0]["env"]
assert {"name":"AMBIT_LLM_URL","value":"https://llm.example.com"} in e and {"name":"AMBIT_MCP_URL","value":"https://mcp.example.com/mcp"} in e, e' "snippet URLs take https from console.url even when the gateway does not terminate TLS"
check 'e=one("Deployment","ambit-console")["spec"]["template"]["spec"]["containers"][0]["env"]
assert {"name":"AMBIT_TEST_HOOKS","value":"true"} in e' "kind values enable the test hooks"
check 'c=yaml.safe_load(one("Secret","ambit-dex-config")["stringData"]["config.yaml"])
assert "passwordConnector" not in c["oauth2"] and "staticClients" not in c, c' "no password grant or ambit-cli without jwt.dex"
# The Gateway passes to Dex only the methods and parameters that Ambit's sign-in uses. The route, refusals and the
# policy expressions are pinned here; test/step1.sh checks them on a gateway.
dex_check() { # dex_check LABEL RENDER: the route and policies of that chart render
  uv run --no-project --with pyyaml python -c '
import sys,yaml,json
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
def one(kind,name): return [x for x in docs if x["kind"]==kind and x["metadata"]["name"]==name][0]
DEX_FILTER=[{"type":"RequestHeaderModifier","requestHeaderModifier":{"remove":["Range"],"set":[{"name":"Content-Type","value":"application/x-www-form-urlencoded"}]}}]
DEX_BACK=[{"name":"ambit-dex","port":5556}]
params=["back","client_id","code_challenge","code_challenge_method","connector_id","hmac","login","max_age","nonce","password","prompt","redirect_uri","remember_me","req","response_type","scope","state"]
names="["+",".join(json.dumps(x) for x in params)+"]"
q="(request.pathAndQuery.contains(\"?\") ? request.pathAndQuery.split(\"?\", 2)[1] : \"\")"
names_expr=q+".matches(\"^([^%]|%[0-9A-Fa-f]{2})*$\") && "+q+".split(\"&\").all(p, p == \"\" || (url.decode(p.split(\"=\", 2)[0]).replace(\"+\", \" \") in "+names+"))"
seg="request.path.split(\"/\")[3]"
login=("request.path.split(\"/\").size() == 5 && request.path.split(\"/\")[0] == \"\" && request.path.split(\"/\")[1] == \"dex\" && request.path.split(\"/\")[2] == \"auth\" && request.path.split(\"/\")[4] == \"login\" && "+seg+" != \"\" && "+seg+".matches(\"^([^%]|%[0-9A-Fa-f]{2})+$\") && !(coalesce(url.decode("+seg+"), \".\") in [\".\", \"..\"]) && !coalesce(url.decode("+seg+"), \"/\").contains(\"/\")")
body_expr="request.method != \"POST\" || (("+login+") && size(request.body) <= 8192 && string(request.body).matches(\"^([^%]|%[0-9A-Fa-f]{2})*$\") && string(request.body).split(\"&\").all(p, p == \"\" || (url.decode(p.split(\"=\", 2)[0]).replace(\"+\", \" \") in "+names+")))"
limit="size(request.pathAndQuery) <= 2048"
r=one("HTTPRoute","ambit-console")["spec"]
rules=r["rules"]
assert [x.get("name") for x in rules]==["dex-pages","dex-auth","dex-callback","dex-assets",None], [x.get("name") for x in rules]
pages,auth,callback,assets,console=rules
def matches(rule): return sorted((m.get("method",""),m["path"]["type"],m["path"]["value"]) for m in rule["matches"])
assert matches(pages)==[("GET","Exact","/dex/.well-known/openid-configuration"),("GET","Exact","/dex/approval"),("GET","Exact","/dex/keys"),("HEAD","Exact","/dex/.well-known/openid-configuration"),("HEAD","Exact","/dex/keys"),("POST","Exact","/dex/approval")], matches(pages)
assert matches(auth)==[("GET","PathPrefix","/dex/auth"),("HEAD","PathPrefix","/dex/auth"),("POST","PathPrefix","/dex/auth")], matches(auth)
assert matches(callback)==[("GET","PathPrefix","/dex/callback"),("POST","PathPrefix","/dex/callback")], matches(callback)
assert matches(assets)==[("GET","PathPrefix","/dex/static"),("GET","PathPrefix","/dex/theme"),("HEAD","PathPrefix","/dex/static"),("HEAD","PathPrefix","/dex/theme"),("POST","Exact","/dex/token")], matches(assets)
for rule in (pages,auth,callback,assets):
    assert all(m.get("method") in ("GET","HEAD","POST") for m in rule["matches"]), rule
    assert rule["filters"]==DEX_FILTER and rule["backendRefs"]==DEX_BACK and len(rule["backendRefs"])==1, rule
assert console["matches"]==[{"path":{"type":"PathPrefix","value":"/"}}] and console["backendRefs"]==[{"name":"ambit-console","port":8080}], console
# no regex path match is used on this route (all path types are those of the console route before) and no other route of
# the render reaches Dex (the front door, extra hosts, GitOps and OAuth values included)
for rule in rules:
    assert all(m["path"]["type"] in ("Exact","PathPrefix") for m in rule["matches"]), rule
dexnamed=[]
for d in docs:
    if d["kind"] not in ("HTTPRoute","GRPCRoute","TLSRoute","TCPRoute","UDPRoute"): continue
    for ru in d["spec"].get("rules",[]):
        if any(b.get("name")=="ambit-dex" for b in ru.get("backendRefs",[])):
            dexnamed.append((d["metadata"]["name"],ru.get("name")))
assert sorted(dexnamed)==[("ambit-console","dex-assets"),("ambit-console","dex-auth"),("ambit-console","dex-callback"),("ambit-console","dex-pages")], dexnamed
# every rule whose backend is Dex is covered by a policy of length and parameter names
pols={d["metadata"]["name"]:d["spec"] for d in docs if d["kind"]=="AgentgatewayPolicy"}
assert "ambit-dex-refused" not in pols
authp=pols["ambit-dex-auth-request"]
assert authp["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","name":"ambit-console","sectionName":"dex-auth"}], authp["targetRefs"]
assert authp["traffic"]=={"authorization":{"action":"Require","policy":{"matchExpressions":[limit,names_expr,body_expr]}}}, authp["traffic"]
assert "directResponse" not in authp["traffic"] and "size(request.body) <= 8192" in body_expr, authp["traffic"]
lenp=pols["ambit-dex-address-limit"]
assert lenp["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","name":"ambit-console","sectionName":x} for x in ("dex-pages","dex-assets")], lenp["targetRefs"]
assert lenp["traffic"]=={"authorization":{"action":"Require","policy":{"matchExpressions":[limit]}}}, lenp["traffic"]
cbp=pols["ambit-dex-callback-length"]
assert cbp["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","name":"ambit-console","sectionName":"dex-callback"}], cbp["targetRefs"]
assert cbp["traffic"]=={"authorization":{"action":"Require","policy":{"matchExpressions":["size(request.pathAndQuery) <= 8192"]}}}, cbp["traffic"]
dex_rules={x["name"] for x in (pages,auth,callback,assets)}
covered={t["sectionName"] for p in (authp,lenp,cbp) for t in p["targetRefs"]}
assert covered==dex_rules, covered
dex_targets={t["sectionName"] for p in pols.values() for t in p.get("targetRefs",[]) if t.get("sectionName") in ("dex-pages","dex-auth","dex-callback","dex-assets")}
assert dex_targets==dex_rules, dex_targets' <<<"$2" || { echo "FAIL chart: Dex route, refusals or policies ($1)"; exit 1; }
}
check 'r=one("HTTPRoute","ambit-console")["spec"]
assert len(r["rules"])==5, r["rules"]' "Dex on the console host: the route has the four Dex rules and the console rule"
dex_check out "$out"
check 'c=yaml.safe_load(one("Secret","ambit-dex-config")["stringData"]["config.yaml"])
assert c["oauth2"]["grantTypes"]==["authorization_code","refresh_token"], c["oauth2"]' "Dex: no password, token exchange or device code grant without gateway tokens"
check 'n=one("NetworkPolicy","ambit-dex")["spec"]
assert n["podSelector"]=={"matchLabels":{"app.kubernetes.io/name":"dex"}} and n["policyTypes"]==["Ingress"], n
web=[i for i in n["ingress"] if i["ports"]==[{"port":5556}]]; grpc=[i for i in n["ingress"] if i["ports"]==[{"port":5557}]]
assert len(n["ingress"])==2 and len(web)==1 and len(grpc)==1, n
got=sorted(tuple(f["podSelector"]["matchLabels"].items())[0] for f in web[0]["from"])
assert got==sorted([("app.kubernetes.io/name","agentgateway"),("app.kubernetes.io/name","ambit-console"),("app.kubernetes.io/name","dex"),("gateway.networking.k8s.io/gateway-name","ambit")]), got
assert all(set(f)=={"podSelector"} for f in web[0]["from"]), web  # no namespace selector, no IP block: this namespace only
assert grpc[0]["from"]==[{"podSelector":{"matchLabels":{"app.kubernetes.io/name":"ambit-console"}}}], grpc' "Dex's web port is open to the private Gateway, the agentgateway controller, the console and Dex itself only; its gRPC port to the console only"
# Dex's gRPC API (port 5557): Dex listens on the pod's loopback address, the container dex-api passes the console's calls with its
# service account token (audience ambit-dex-api, TokenReview), the console sends the token from a projected volume.
check 'c=yaml.safe_load(one("Secret","ambit-dex-config")["stringData"]["config.yaml"])
assert c["grpc"]=={"addr":"127.0.0.1:5559"}, c["grpc"]
p=one("Deployment","ambit-dex")["spec"]["template"]["spec"]; cs={c["name"]:c for c in p["containers"]}
args=cs["dex"]["args"]
assert args[args.index("--grpc-addr")+1]=="127.0.0.1:5559" and "0.0.0.0:5557" not in args, args
assert not any(x.get("containerPort") in (5557,5559) for x in cs["dex"]["ports"]), cs["dex"]["ports"]  # the pod port 5557 is the proxy'"'"'s
a=cs["dex-api"]
assert a["command"]==["/ambit-auth","dex-api-proxy","--listen=:5557","--upstream=127.0.0.1:5559"], a["command"]
assert a["image"]==one("Deployment","ambit-console")["spec"]["template"]["spec"]["containers"][0]["image"], a["image"]  # the image that carries ambit-auth
assert a["ports"][0]=={"name":"grpc","containerPort":5557}, a["ports"]
assert not any(k in a for k in ("readinessProbe","livenessProbe","startupProbe")), a  # a blocked proxy port must not make the Dex pod NotReady
assert a["resources"]=={"requests":{"cpu":"10m","memory":"16Mi"},"limits":{"memory":"64Mi"}}, a["resources"]
assert a["securityContext"]=={"allowPrivilegeEscalation":False,"readOnlyRootFilesystem":True,"capabilities":{"drop":["ALL"]}}, a["securityContext"]
assert {"name":"AMBIT_NAMESPACE","valueFrom":{"fieldRef":{"fieldPath":"metadata.namespace"}}} in a["env"] and {"name":"GOMEMLIMIT","value":"51MiB"} in a["env"], a["env"]
assert not a.get("volumeMounts"), a  # no secret, no config
assert p.get("automountServiceAccountToken") is not False, p  # the proxy asks the API server with the pod'"'"'s own token
assert one("Service","ambit-dex")["spec"]["ports"]==[{"name":"http","port":5556,"targetPort":"http"},{"name":"grpc","port":5557,"targetPort":"grpc"}]
c=one("Deployment","ambit-console")["spec"]["template"]["spec"]; k=c["containers"][0]
v=[x for x in c["volumes"] if x["name"]=="dex-api-token"][0]
assert v["projected"]["sources"]==[{"serviceAccountToken":{"audience":"ambit-dex-api","expirationSeconds":3600,"path":"token"}}], v
m=[x for x in k["volumeMounts"] if x["name"]=="dex-api-token"][0]
assert m=={"name":"dex-api-token","mountPath":"/var/run/ambit/dex-api","readOnly":True}, m
assert {"name":"AMBIT_DEX_TOKEN_FILE","value":m["mountPath"]+"/token"} in k["env"] and {"name":"AMBIT_DEX_GRPC","value":"ambit-dex:5557"} in k["env"], k["env"]' "Dex's gRPC API: loopback address in the args and the config, the proxy container dex-api on pod port 5557 (Service 5557 reaches it), the console's projected token for audience ambit-dex-api and its env"
check_qs 'c=yaml.safe_load(one("Secret","ambit-dex-config")["stringData"]["config.yaml"])
assert c["oauth2"]["grantTypes"]==["authorization_code","refresh_token","password"] and c["oauth2"]["passwordConnector"]=="local", c["oauth2"]' "jwt.dex with local accounts: the password grant is listed, token exchange and device code are not"
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set llm.jwt.issuer=https://idp.example.com >/dev/null 2>&1 || { echo "FAIL chart: jwt.dex with jwt.issuer must be refused"; exit 1; }
nopw=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set bootstrapAdmin.enabled=false)
uv run --no-project --with pyyaml python -c "import sys,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
c=yaml.safe_load([d for d in docs if d['kind']=='Secret' and d['metadata']['name']=='ambit-dex-config'][0]['stringData']['config.yaml'])
assert c['oauth2']['grantTypes']==['authorization_code','refresh_token'] and 'passwordConnector' not in c['oauth2'], c['oauth2']
assert [x['id'] for x in c['staticClients']]==['ambit-cli'], c['staticClients']" <<<"$nopw" || { echo "FAIL chart: without local accounts, keep the Dex client ambit-cli but no password grant"; exit 1; }
# Personal API keys (spec 3.1-3.5): both gateways accept keys and JWTs, a Require rule decides, headers are removed.
for g in llm mcp; do
check_qs "p=one('AgentgatewayPolicy','ambit-$g-auth')['spec']['traffic']
assert p['jwtAuthentication']['mode']=='Permissive', p
k=p['apiKeyAuthentication']
assert k['mode']=='Permissive' and k['secretSelector']['matchLabels']=={'ambitproject.dev/key':'true','ambitproject.dev/key-$g':'true'}, k
assert 'x-api-key' in k['location']['expression'], k
a=p['authorization']; assert a['action']=='Require', a
r=one('HTTPRoute','ambit-$g')['spec']['rules'][0]['filters'][0]['requestHeaderModifier']['remove']
assert set(r)=={'X-Ambit-User','X-Ambit-Person','x-api-key','authorization'}, r" "$g gateway: keys + JWT, Require, credential headers removed"
done
check_qs "a=yaml.safe_load(one('ConfigMap','ambit-access-log-base')['data']['spec.yaml'])['frontend']['accessLog']['attributes']['add']
n={x['name']:x['expression'] for x in a}
assert set(['jwt.email','jwt.groups','jwt.sub','ambit.person','ambit.key_id','ambit.identity'])<=set(n), n
assert n['ambit.identity'].endswith(': \"jwt\")'), n['ambit.identity']
p=n['ambit.person']
assert 'apiKey.person' in p and 'apiKey.keyId' in p and 'request.headers' in p and len(a) <= 64, p" "audit records one identity, the person, the key id and how it was decided"
off=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set apiKeys.enabled=false)
! grep -q apiKeyAuthentication <<<"$off" || { echo "FAIL chart: apiKeys.enabled=false must not render apiKeyAuthentication"; exit 1; }
grep -q 'action: Require' <<<"$off" || { echo "FAIL chart: keys off keeps the Require rules"; exit 1; }
noemail=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set llm.jwt.requireEmail=false --set mcp.jwt.requireEmail=false)
# requireEmail=true starts the JWT branch with has(jwt.sub) && has(jwt.email); false checks an email only to refuse the
# service account domain
! grep -q 'has(jwt.sub) && has(jwt.email)' <<<"$(sed -n '/name: ambit-llm-auth/,/^---/p' <<<"$noemail")" || { echo "FAIL chart: requireEmail=false must not require an email"; exit 1; }
grep -q -- '--require-email=false' <<<"$noemail" || { echo "FAIL chart: controller flag"; exit 1; }
check_qs "pols={x['metadata']['name']:x['spec'] for x in docs if x['kind']=='ValidatingAdmissionPolicy'}
# No Lease-holder check in admission: the API server's parameter cache can go stale and lock out every key write.
assert set(pols)=={'ambit-keys-writer','ambit-key-lease','ambit-agent-ack-writer','ambit-access-mode-writer','ambit-access-log-fence','ambit-sa-token-secrets','ambit-capture-writer','ambit-capture-keys-writer','ambit-capture-state-writer','ambit-mcpserver-pod-settings','ambit-router-scale-only','ambit-component-accounts','ambit-workload-host-settings','ambit-mcpserver-proxy-accounts','ambit-mcpserver-secrets','ambit-toolhive-workload-secrets','ambit-toolhive-secret-refs','ambit-workload-creators','ambit-console-server-status'}, list(pols)
assert all(('paramKind' in p)==(n=='ambit-mcpserver-secrets') for n,p in pols.items()), pols
w=pols['ambit-keys-writer']
assert w['failurePolicy']=='Fail', w
rs=w['matchConstraints']['resourceRules'][0]
assert set(rs['resources'])=={'secrets','configmaps'} and set(rs['operations'])=={'CREATE','UPDATE','DELETE'}, rs
import json
we=json.dumps(w)
for s in ['system:serviceaccount:ambit-system:ambit-console','authentication.kubernetes.io/pod-name','system:serviceaccount:kube-system:namespace-controller','system:serviceaccount:kube-system:generic-garbage-collector']:
  assert s in we, s
assert [v['expression'] for v in w['validations']]==['variables.console || variables.cleanup'], w['validations']
assert w['validations'][0]['message']=='only the Ambit console may write personal API key objects', w
sel=['ambitproject.dev/key','ambitproject.dev/key-owner-record','ambitproject.dev/key-event','ambitproject.dev/agent','ambitproject.dev/agent-stops','ambitproject.dev/oauth-rotation','ambitproject.dev/audit-gaps']
bs={x['metadata']['name']:x['spec'] for x in docs if x['kind']=='ValidatingAdmissionPolicyBinding'}
assert set(bs)=={'ambit-keys-writer-%d'%i for i in range(7)}|{'ambit-key-lease','ambit-agent-ack-writer','ambit-keys-writer-stops-name','ambit-access-mode-writer','ambit-access-log-fence','ambit-sa-token-secrets','ambit-capture-writer','ambit-capture-keys-writer','ambit-capture-state-writer','ambit-mcpserver-pod-settings','ambit-router-scale-only','ambit-component-accounts','ambit-workload-host-settings','ambit-mcpserver-proxy-accounts','ambit-mcpserver-secrets','ambit-toolhive-workload-secrets','ambit-toolhive-secret-refs','ambit-workload-creators','ambit-console-server-status'}, list(bs)
assert all(('paramRef' in b)==(n=='ambit-mcpserver-secrets') for n,b in bs.items()), bs
bs.pop('ambit-key-lease'); bs.pop('ambit-agent-ack-writer'); bs.pop('ambit-keys-writer-stops-name'); bs.pop('ambit-access-mode-writer'); bs.pop('ambit-access-log-fence'); bs.pop('ambit-capture-writer'); bs.pop('ambit-capture-keys-writer'); bs.pop('ambit-capture-state-writer')
bs.pop('ambit-sa-token-secrets'); bs.pop('ambit-mcpserver-pod-settings'); bs.pop('ambit-router-scale-only'); bs.pop('ambit-component-accounts'); bs.pop('ambit-workload-host-settings'); bs.pop('ambit-mcpserver-proxy-accounts'); bs.pop('ambit-mcpserver-secrets'); bs.pop('ambit-toolhive-workload-secrets'); bs.pop('ambit-toolhive-secret-refs'); bs.pop('ambit-workload-creators'); bs.pop('ambit-console-server-status')
for n,b in bs.items():
  i=int(n[-1])
  assert b['policyName']=='ambit-keys-writer' and b['validationActions']==['Deny'], b
  assert b['matchResources']['namespaceSelector']=={'matchLabels':{'kubernetes.io/metadata.name':'ambit-system'}}, b
  assert b['matchResources']['objectSelector']=={'matchExpressions':[{'key':sel[i],'operator':'Exists'}]}, b" "admission: console-only writes to key objects (seven label bindings), cleanup exempt, no Lease-holder check"
check_qs "p=one('ValidatingAdmissionPolicy','ambit-key-lease')['spec']
assert p['failurePolicy']=='Fail' and 'paramKind' not in p, p
r=p['matchConstraints']['resourceRules'][0]
assert r['apiGroups']==['coordination.k8s.io'] and r['resources']==['leases'] and set(r['operations'])=={'UPDATE','DELETE'} and r['resourceNames']==['ambit-key-writer'], r
e=p['validations'][0]['expression']
for s in ['system:serviceaccount:ambit-system:ambit-console','system:serviceaccount:kube-system:namespace-controller','system:serviceaccount:kube-system:generic-garbage-collector']: assert s in e, s
assert p['validations'][0]['message']=='only the Ambit console may change the key Lease', p
b=one('ValidatingAdmissionPolicyBinding','ambit-key-lease')['spec']
assert b['policyName']=='ambit-key-lease' and b['validationActions']==['Deny'] and 'paramRef' not in b, b
assert b['matchResources']['namespaceSelector']=={'matchLabels':{'kubernetes.io/metadata.name':'ambit-system'}}, b" "admission: only the console changes the key Lease"
check_qs "r=one('Role','ambit-console')['rules']
rule=[x for x in r if x['apiGroups']==[''] and set(x['resources'])=={'secrets','configmaps'} and not x.get('resourceNames')]
assert any(set(x['verbs'])=={'get','list','watch','create','update','patch','delete'} for x in rule), r
l=[x for x in r if x['apiGroups']==['coordination.k8s.io']]
assert len(l)==1 and l[0]['resources']==['leases'] and set(l[0]['verbs'])=={'get','create','update'}, l" "console Role: key objects and Lease (no Lease delete)"
# Audit gaps: the console watches the pods of the release namespace, only with the audit trail on, and never cluster-wide.
check_qs "r=one('Role','ambit-console')['rules']
assert [x for x in r if 'pods' in x['resources']]==[{'apiGroups':[''],'resources':['pods'],'verbs':['get','list','watch']}], r
assert not [x for x in r if any(res == '*' or res.startswith('pods/') for res in x['resources'])], r
assert not any(d['kind']=='ClusterRoleBinding' and any(s['name']=='ambit-console' for s in d['subjects']) and any('pods' in x.get('resources',[]) for x in one('ClusterRole',d['roleRef']['name'])['rules']) for d in docs)" "console Role: pods get, list, watch in the release namespace only, no wildcard and no pods/ subresource"
helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml --set evidence.enabled=false |
  uv run --no-project --with pyyaml python -c "import sys,yaml
r=[x for x in yaml.safe_load_all(sys.stdin) if x and x['kind']=='Role' and x['metadata']['name']=='ambit-console'][0]['rules']
assert not any('pods' in x['resources'] for x in r), r" || { echo "FAIL chart: without the audit trail the console has no right on pods"; exit 1; }
# The step-up password check reads the Secret the console made for the bootstrap admin: by name only, never list or watch by name.
check_qs "r=one('Role','ambit-console')['rules']
named=[x for x in r if x['apiGroups']==[''] and x.get('resources')==['secrets'] and x.get('resourceNames')]
a=[x for x in named if x['resourceNames']==['ambit-initial-admin']]
assert len(a)==1 and set(a[0]['verbs'])=={'get','update','delete'}, named
assert {n for x in named for n in x['resourceNames']}=={'ambit-console-keys','ambit-initial-admin','ambit-clickhouse','ambit-valkey','ambit-otel-collector-token','ambit-otel-collector-clickhouse'}, named
verbs={n:set(x['verbs']) for x in named for n in x['resourceNames']}
assert verbs['ambit-otel-collector-token']=={'get'} and verbs['ambit-otel-collector-clickhouse']=={'get','update'}, verbs  # the token is read, the gate key is written
assert all(not {'list','watch','create'}&set(x['verbs']) for x in named), named" "console Role: the rule for the bootstrap admin Secret names it (get, update, delete; no list or watch)"
# Budget alerts: the console gets patch on budgets/status and nothing else on it; only when budgets and notifications are on.
role_bs() { helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --set notifications.webhook.existingSecret=x "$@" --show-only templates/console/rbac.yaml | uv run --no-project --with pyyaml python -c 'import sys,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
r=[d for d in docs if d["kind"]=="Role" and d["metadata"]["name"]=="ambit-console"][0]["rules"]
bs=[x for x in r if "budgets/status" in (x.get("resources") or [])]
print(bs)'; }
[[ "$(role_bs --set limits.enabled=true --set notifications.enabled=true)" == "[{'apiGroups': ['ambitproject.dev'], 'resources': ['budgets/status'], 'verbs': ['patch']}]" ]] || { echo "FAIL chart: budgets and notifications on must render exactly the budgets/status patch rule: $(role_bs --set limits.enabled=true --set notifications.enabled=true)"; exit 1; }
[[ "$(role_bs --set limits.enabled=true --set notifications.enabled=false)" == "[]" ]] || { echo "FAIL chart: only budgets on must render no budgets/status rule: $(role_bs --set limits.enabled=true --set notifications.enabled=false)"; exit 1; }
[[ "$(role_bs --set limits.enabled=false --set notifications.enabled=true)" == "[]" ]] || { echo "FAIL chart: only notifications on must render no budgets/status rule: $(role_bs --set limits.enabled=false --set notifications.enabled=true)"; exit 1; }
# Status admission: the console may change only its fields of a Budget status (alerts) and a Server status (approvedTools).
lim=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set limits.enabled=true,notifications.enabled=true,notifications.webhook.existingSecret=x)
qs=$lim check_qs "p=one('ValidatingAdmissionPolicy','ambit-console-budget-status')['spec']
assert p['failurePolicy']=='Fail', p
r=p['matchConstraints']['resourceRules']
assert r==[{'apiGroups':['ambitproject.dev'],'apiVersions':['*'],'operations':['UPDATE'],'resources':['budgets/status']}], r
e=p['validations'][0]['expression']
assert e=='request.userInfo.username != \"system:serviceaccount:ambit-system:ambit-console\" || [object.?status.orValue({}), oldObject.?status.orValue({})].all(s, s.all(k, k == \"alerts\" || object.?status[?k].orValue(null) == oldObject.?status[?k].orValue(null)))', e
assert p['validations'][0]['message']=='the Ambit console may change only status.alerts of a Budget', p
b=one('ValidatingAdmissionPolicyBinding','ambit-console-budget-status')['spec']
assert b=={'policyName':'ambit-console-budget-status','validationActions':['Deny'],'matchResources':{'namespaceSelector':{'matchLabels':{'kubernetes.io/metadata.name':'ambit-system'}}}}, b
p=one('ValidatingAdmissionPolicy','ambit-console-server-status')['spec']
assert p['failurePolicy']=='Fail' and p['matchConstraints']['resourceRules']==[{'apiGroups':['ambitproject.dev'],'apiVersions':['*'],'operations':['UPDATE'],'resources':['servers/status']}], p
e=p['validations'][0]['expression']
assert e=='request.userInfo.username != \"system:serviceaccount:ambit-system:ambit-console\" || [object.?status.orValue({}), oldObject.?status.orValue({})].all(s, s.all(k, k == \"approvedTools\" || object.?status[?k].orValue(null) == oldObject.?status[?k].orValue(null)))', e
assert p['validations'][0]['message']=='the Ambit console may change only status.approvedTools of a Server', p
b=one('ValidatingAdmissionPolicyBinding','ambit-console-server-status')['spec']
assert b['policyName']=='ambit-console-server-status' and b['validationActions']==['Deny'] and b['matchResources']['namespaceSelector']=={'matchLabels':{'kubernetes.io/metadata.name':'ambit-system'}}, b" "admission: the console may change only the alerts of a Budget and the approved tools of a Server"
nolim=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --set limits.enabled=false,notifications.enabled=true,notifications.webhook.existingSecret=x --show-only templates/console/rbac.yaml --show-only templates/console/admission.yaml)
! grep -q 'budgets/status' <<<"$nolim" || { echo "FAIL chart: limits.enabled=false renders a budgets/status policy or rule"; exit 1; }
! grep -q 'ambit-console-budget-status' <<<"$nolim" || { echo "FAIL chart: limits.enabled=false renders the console budget status policy"; exit 1; }
grep -q 'ambit-console-server-status' <<<"$nolim" || { echo "FAIL chart: the console Server status policy must render with limits off too"; exit 1; }
nonotif=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --set limits.enabled=true,notifications.enabled=false --show-only templates/console/admission.yaml)
! grep -q 'budgets/status' <<<"$nonotif" || { echo "FAIL chart: notifications.enabled=false renders a budgets/status policy or rule"; exit 1; }
! grep -q 'ambit-console-budget-status' <<<"$nonotif" || { echo "FAIL chart: notifications.enabled=false renders the console budget status policy"; exit 1; }
grep -q 'ambit-console-server-status' <<<"$nonotif" || { echo "FAIL chart: the console Server status policy must render with notifications off too"; exit 1; }
check_qs "d=one('Deployment','ambit-console')['spec']
assert d['strategy']=={'type':'RollingUpdate','rollingUpdate':{'maxSurge':0,'maxUnavailable':1}} and d['replicas']==1, d
e={x['name']:x for x in d['template']['spec']['containers'][0]['env']}
assert e['AMBIT_KEYS_ENABLED']['value']=='true' and e['AMBIT_KEYS_INACTIVITY_DAYS']['value']=='30' and e['AMBIT_KEYS_MAX_DAYS']['value']=='365', e
assert e['AMBIT_KEYS_DEVICE_SIGNIN']['value']=='true', e
assert e['AMBIT_POD_NAME']['valueFrom']['fieldRef']['fieldPath']=='metadata.name', e" "console: RollingUpdate maxSurge 0, key settings, pod name"
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set console.replicas=2 >/dev/null 2>&1 || { echo "FAIL chart: console.replicas>1 must be refused"; exit 1; }
# Notifications: off renders nothing of them; on mounts the Secret as a file (the address is never an env value) and needs the Secret's name.
check 'e={x["name"] for x in one("Deployment","ambit-console")["spec"]["template"]["spec"]["containers"][0]["env"]}
assert not any(n.startswith("AMBIT_NOTIFY") for n in e), e' "notifications are off by default"
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set notifications.enabled=true >/dev/null 2>&1 || { echo "FAIL chart: notifications.enabled without a Secret must be refused"; exit 1; }
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set 'notifications.events={bogus}' >/dev/null 2>&1 || { echo "FAIL chart: an unknown notification event must be refused"; exit 1; }
helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set notifications.enabled=true,notifications.webhook.existingSecret=hook,notifications.rateLimitPerHour=2 --set-json 'notifications.events=["capture_viewed"]' |
  uv run --no-project --with pyyaml python -c "import sys,yaml
d=[x for x in yaml.safe_load_all(sys.stdin) if x and x['kind']=='Deployment' and x['metadata']['name']=='ambit-console'][0]['spec']['template']['spec']
c=d['containers'][0]; e={x['name']:x for x in c['env']}
assert e['AMBIT_NOTIFY_ENABLED']['value']=='true' and e['AMBIT_NOTIFY_URL_FILE']['value']=='/etc/ambit/notifications/url', e
assert e['AMBIT_NOTIFY_EVENTS']['value']=='capture_viewed' and e['AMBIT_NOTIFY_RATE_PER_HOUR']['value']=='2', e
assert all('valueFrom' not in x and 'hook' not in str(x) for n,x in e.items() if n.startswith('AMBIT_NOTIFY')), e
assert {'name':'notifications','mountPath':'/etc/ambit/notifications','readOnly':True} in c['volumeMounts'], c['volumeMounts']
assert [v for v in d['volumes'] if v['name']=='notifications'][0]['secret']=={'secretName':'hook','items':[{'key':'url','path':'url'}]}, d['volumes']
assert any(p['name']=='metrics' for p in c['ports']), c['ports']" || { echo "FAIL chart: notifications render"; exit 1; }
# No service account may create a service-account token Secret in the release or the grants namespace; always rendered.
check_qs "p=one('ValidatingAdmissionPolicy','ambit-sa-token-secrets')['spec']
b=one('ValidatingAdmissionPolicyBinding','ambit-sa-token-secrets')['spec']
r=p['matchConstraints']['resourceRules']; assert len(r)==1 and set(r[0]['operations'])=={'CREATE','UPDATE'} and r[0]['resources']==['secrets'], r
assert p['failurePolicy']=='Fail' and 'paramKind' not in p, p
e=p['validations'][0]['expression']
assert e=='object.type != \"kubernetes.io/service-account-token\" || !request.userInfo.username.startsWith(\"system:serviceaccount:\") || (request.operation == \"UPDATE\" && request.userInfo.username in [\"system:serviceaccount:kube-system:generic-garbage-collector\", \"system:serviceaccount:kube-system:legacy-service-account-token-cleaner\"])', e
assert b['policyName']=='ambit-sa-token-secrets' and b['validationActions']==['Deny'], b
assert b['matchResources']['namespaceSelector']['matchExpressions']==[{'key':'kubernetes.io/metadata.name','operator':'In','values':['ambit-system','ambit-system-grants']}], b" "admission: service accounts may not create token Secrets in the release and grants namespaces"
check_qs "b=one('ValidatingAdmissionPolicyBinding','ambit-sa-token-secrets')['spec']
assert b['matchResources']['namespaceSelector']['matchExpressions'][0]['values']==['ambit-system','ambit-system-grants'], b" "token Secrets: default namespaces"
helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set 'agentgateway.rbac.gatewayNamespaces={ambit-system,gw2}' --set connections.grantsNamespace=123 |
  uv run --no-project --with pyyaml python -c "import sys,yaml
b=[x for x in yaml.safe_load_all(sys.stdin) if x and x['kind']=='ValidatingAdmissionPolicyBinding' and x['metadata']['name']=='ambit-sa-token-secrets'][0]['spec']
assert b['matchResources']['namespaceSelector']['matchExpressions'][0]['values']==['ambit-system','123','gw2'], b" || { echo "FAIL chart: token Secrets policy must cover the grants and extra gateway namespaces as strings"; exit 1; }
# The ToolHive operator's namespaces are covered too, and the cluster scope (every namespace) is refused instead of left uncovered.
helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set 'toolhive-operator.operator.rbac.allowedNamespaces={ambit-system,th2}' |
  uv run --no-project --with pyyaml python -c "import sys,yaml
b=[x for x in yaml.safe_load_all(sys.stdin) if x and x['kind']=='ValidatingAdmissionPolicyBinding' and x['metadata']['name']=='ambit-sa-token-secrets'][0]['spec']
assert b['matchResources']['namespaceSelector']['matchExpressions'][0]['values']==['ambit-system','ambit-system-grants','th2'], b" || { echo "FAIL chart: token Secrets policy must cover the ToolHive operator's namespaces"; exit 1; }
# ToolHive's own update check and anonymous usage metrics are off by default, in the operator Deployment.
check 'c=one("Deployment","toolhive-operator")["spec"]["template"]["spec"]["containers"][0]; env={e["name"]:e.get("value") for e in c["env"]}
assert env.get("TOOLHIVE_SKIP_UPDATE_CHECK")=="true" and env.get("TOOLHIVE_USAGE_METRICS_ENABLED")=="false", env' "toolhive-operator switches off ToolHive update check and usage metrics by default"
# mcp.enabled must be a boolean: Helm switches the ToolHive subchart on for any other value, where the scope refusal would not see it.
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set-json mcp.enabled=0 --set toolhive-operator.operator.rbac.scope=cluster >/dev/null 2>&1 || { echo "FAIL chart: mcp.enabled=0 (not a boolean) must be refused"; exit 1; }
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set-json 'mcp.enabled=""' >/dev/null 2>&1 || { echo "FAIL chart: mcp.enabled=\"\" (not a boolean) must be refused"; exit 1; }
for v in cluster null; do
  msg=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set mcp.enabled=true --set toolhive-operator.operator.rbac.scope=$v 2>&1) && { echo "FAIL chart: toolhive-operator.operator.rbac.scope=$v must be refused"; exit 1; }
  grep -qF 'toolhive-operator.operator.rbac.scope' <<<"$msg" && grep -qF 'Set toolhive-operator.operator.rbac.scope=namespace' <<<"$msg" || { echo "FAIL chart: the refusal of scope=$v must name the value and the fix"; exit 1; }
done
helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set mcp.enabled=false --set toolhive-operator.operator.rbac.scope=cluster >/dev/null || { echo "FAIL chart: without mcp.enabled the ToolHive scope is not used and must not be refused"; exit 1; }
# The ToolHive operator may not run as the account default: ClickHouse and the collector run as default too, and would hold the operator's rights.
for sa in '{"create":null,"name":""}' '{"create":false,"name":""}' '{"create":false,"name":"default"}'; do
  msg=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set-json "toolhive-operator.operator.serviceAccount=$sa" 2>&1) && { echo "FAIL chart: toolhive-operator.operator.serviceAccount=$sa must be refused"; exit 1; }
  grep -qF 'toolhive-operator.operator.serviceAccount: the ToolHive operator would run as the account default' <<<"$msg" && grep -qF 'Set toolhive-operator.operator.serviceAccount.create=true' <<<"$msg" && grep -qF 'toolhive-operator.operator.serviceAccount.name' <<<"$msg" || { echo "FAIL chart: the refusal of serviceAccount=$sa must name the value and the fix: $msg"; exit 1; }
done
# The account is the one the policies use (the subchart's fullname when it makes the account): a fullnameOverride of default reaches it too.
msg=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set-json 'toolhive-operator.fullnameOverride="default"' --set-json 'toolhive-operator.operator.serviceAccount={"create":true,"name":""}' 2>&1) && { echo "FAIL chart: toolhive-operator.fullnameOverride=default with an account made by the subchart must be refused"; exit 1; }
grep -qF 'toolhive-operator.operator.serviceAccount: the ToolHive operator would run as the account default' <<<"$msg" && grep -qF 'Set toolhive-operator.operator.serviceAccount.create=true' <<<"$msg" && grep -qF 'toolhive-operator.operator.serviceAccount.name' <<<"$msg" || { echo "FAIL chart: the refusal of fullnameOverride=default must name the value and the fix: $msg"; exit 1; }
# The agentgateway controller may not run as default when the subchart makes and binds the account (create=false keeps the unbound default and stays allowed).
for v in "--set-json agentgateway.serviceAccount={\"create\":true,\"name\":\"default\"}" "--set-json agentgateway.fullnameOverride=\"default\" --set-json agentgateway.serviceAccount={\"create\":true,\"name\":\"\"}"; do
  # shellcheck disable=SC2086
  msg=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml $v 2>&1) && { echo "FAIL chart: $v must be refused"; exit 1; }
  grep -qF 'agentgateway.serviceAccount: the agentgateway controller would run as the account default' <<<"$msg" && grep -qF 'Set agentgateway.serviceAccount.name' <<<"$msg" || { echo "FAIL chart: the refusal of $v must name the value and the fix: $msg"; exit 1; }
done
helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set-json 'agentgateway.serviceAccount={"create":false,"name":""}' >/dev/null || { echo "FAIL chart: agentgateway.serviceAccount.create=false (no account, no binding) must not be refused"; exit 1; }
helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set-json 'toolhive-operator.operator.serviceAccount={"create":false,"name":"th-sa"}' >/dev/null || { echo "FAIL chart: an existing account of the operator (create=false, a name) must not be refused"; exit 1; }
helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set-json 'toolhive-operator.operator.serviceAccount={"create":true,"name":""}' >/dev/null || { echo "FAIL chart: an account made by the subchart must not be refused"; exit 1; }
helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set mcp.enabled=false --set-json 'toolhive-operator.operator.serviceAccount={"create":null,"name":""}' >/dev/null || { echo "FAIL chart: without mcp.enabled the ToolHive account is not used and must not be refused"; exit 1; }
# The Pod Security level of the grants namespace where lookup finds nothing (a render without a cluster, as Argo CD does): the value, default baseline.
psl() { helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml "$@" --show-only templates/connections.yaml | sed -n 's/^ *pod-security.kubernetes.io\/enforce: //p'; }
[ "$(psl)" = '"baseline"' ] || { echo "FAIL chart: the grants namespace's Pod Security level is baseline by default"; exit 1; }
[ "$(psl --set connections.podSecurityLevel=restricted)" = '"restricted"' ] || { echo "FAIL chart: connections.podSecurityLevel=restricted must reach the grants namespace"; exit 1; }
[ "$(psl --set connections.podSecurityLevel=null)" = '"baseline"' ] || { echo "FAIL chart: an unset connections.podSecurityLevel is baseline"; exit 1; }
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set connections.podSecurityLevel=strict >/dev/null 2>&1 || { echo "FAIL chart: connections.podSecurityLevel must be privileged, baseline or restricted"; exit 1; }
# Issue 836: the control plane of agentgateway. Its xDS port (9978) is open only to the pods of a Gateway (in the release namespace and in
# each namespace of agentgateway.rbac.gatewayNamespaces; in every namespace when the list is empty), ambit-controller and ambit-console;
# the metrics and health ports stay open. The pods are the controller's (the subchart's labels). AGW_UNSAFE_ADMIN_BIND_ADDRESS and AGW_XDS_AUTH are never set (xDS authentication stays on its default).
agwnp() { helm template ambit charts/ambit -n "${NSX:-ambit-system}" -f deploy/quickstart.yaml "$@" | uv run --no-project --with pyyaml python -c "import sys,yaml,json
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
p=[x for x in docs if x['kind']=='NetworkPolicy' and x['metadata']['name']=='ambit-agentgateway-controller']
assert len(p)==1, len(p)
p=p[0]; sp=p['spec']
gw={'podSelector':{'matchExpressions':[{'key':'gateway.networking.k8s.io/gateway-name','operator':'Exists'}]}}
def ns(n): return {'namespaceSelector':{'matchLabels':{'kubernetes.io/metadata.name':n}},**gw}
ctl={'podSelector':{'matchLabels':{'app.kubernetes.io/name':'ambit-controller'}}}; con={'podSelector':{'matchLabels':{'app.kubernetes.io/name':'ambit-console'}}}
assert sp['policyTypes']==['Ingress'], sp
assert sp['podSelector']=={'matchLabels':{'agentgateway':'agentgateway','app.kubernetes.io/name':json.loads('${NAMEX:-\"agentgateway\"}')}}, sp['podSelector']
assert 'egress' not in sp and len(sp['ingress'])==2, sp
xds,open_=sp['ingress']
pp=json.loads('${AGWPORTS:-[9978,9092,9093]}')
assert xds['ports']==[{'port':pp[0]}] and 'from' not in open_ and open_['ports']==[{'port':pp[1]},{'port':pp[2]}], sp['ingress']
$AGWWANT" || { echo "FAIL chart: ambit-agentgateway-controller: $AGWMSG"; exit 1; }; }
AGWWANT="assert xds['from']==[gw,ctl,con], xds['from']" AGWMSG="the default policy" agwnp
AGWWANT="assert xds['from']==[gw,ns('gw2'),ctl,con], xds['from']" AGWMSG="an extra Gateway namespace has its own entry" agwnp --set 'agentgateway.rbac.gatewayNamespaces={ambit-system,gw2}'
AGWWANT="assert xds['from']==[gw,{'namespaceSelector':{},**gw},ctl,con], xds['from']" AGWMSG="an empty list (allowed on purpose) admits the Gateway pods of every namespace" agwnp --set-json 'agentgateway.rbac.gatewayNamespaces=[]' --set agentgateway.rbac.allowAllGatewayNamespaces=true
NSX=tenant-a AGWWANT="assert xds['from']==[gw,ns('gw2'),ctl,con] and p['metadata'].get('namespace') in (None,'tenant-a'), xds['from']" AGWMSG="another release namespace" agwnp --set 'agentgateway.rbac.gatewayNamespaces={tenant-a,gw2}' --set 'toolhive-operator.operator.rbac.allowedNamespaces={tenant-a}'
NAMEX='\"agw\"' AGWWANT="assert xds['from']==[gw,ctl,con]" AGWMSG="the subchart's nameOverride is in the selector" agwnp --set agentgateway.nameOverride=agw
NAMEX='\"agw\"' AGWWANT="assert xds['from']==[gw,ctl,con]" AGWMSG="the subchart's nameOverride is trimmed of a trailing hyphen as the subchart does" agwnp --set agentgateway.nameOverride=agw-
AGWPORTS='[19978,19092,19093]' AGWWANT="pass" AGWMSG="the policy follows the port values" agwnp --set agentgateway.controller.service.ports.agwGrpc=19978 --set agentgateway.controller.service.ports.metrics=19092 --set agentgateway.controller.service.ports.health=19093
# The policy selects the pods that the subchart's Deployment makes (labels and ports), and that Deployment sets no unsafe admin address.
check_qs "d=one('Deployment','ambit-agentgateway')['spec']['template']
assert d['metadata']['labels']['agentgateway']=='agentgateway' and d['metadata']['labels']['app.kubernetes.io/name']=='agentgateway', d['metadata']['labels']
ports={p['name']:p['containerPort'] for p in d['spec']['containers'][0]['ports']}
assert ports=={'grpc-xds-agw':9978,'health':9093,'metrics':9092}, ports
assert 'AGW_UNSAFE_ADMIN_BIND_ADDRESS' not in yaml.safe_dump(docs)
assert 'AGW_XDS_AUTH' not in yaml.safe_dump(docs)" "agentgateway controller: the pod labels and ports that the network policy names; AGW_UNSAFE_ADMIN_BIND_ADDRESS and AGW_XDS_AUTH are unset"
# The agentgateway controller writes in the release namespace only (no cluster-wide write binding), and the chart refuses a list without it.
check_qs "w=[(x['kind'],x['metadata'].get('namespace')) for x in docs if x['kind'] in ('RoleBinding','ClusterRoleBinding') and x['metadata']['name']=='agentgateway-write-role-ambit-system']
assert w==[('RoleBinding','ambit-system')], w" "agentgateway writes only in the release namespace"
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set 'agentgateway.rbac.gatewayNamespaces={other}' >/dev/null 2>&1 || { echo "FAIL chart: agentgateway.rbac.gatewayNamespaces without the release namespace must be refused"; exit 1; }
# No Role or ClusterRole that is bound to the console's service account (not only the Role named ambit-console: also the grants namespace's
# Role and any later one) gets deletecollection, or a wildcard, on Secrets or ConfigMaps (admission policies that match by name do not see
# deletecollection). The check also finds the bindings: a Role bound to the console that this test did not know would be caught.
check_qs "bound=set()
for b in docs:
  if b['kind'] in ('RoleBinding','ClusterRoleBinding') and any(s.get('kind')=='ServiceAccount' and s.get('name')=='ambit-console' for s in b.get('subjects') or []):
    bound.add((b['roleRef']['kind'],b['roleRef']['name']))
assert ('Role','ambit-console') in bound and ('Role','ambit-console-grants') in bound, bound
for kind,name in sorted(bound):
  roles=[x for x in docs if x['kind']==kind and x['metadata']['name']==name]
  assert roles, (kind,name)
  for role in roles:
    for r in role['rules']:
      if set(r.get('resources',[]))&{'secrets','configmaps','*'} and (set(r['verbs'])&{'deletecollection','*'} or '*' in r.get('resources',[])): raise AssertionError((name,r))" "every Role bound to the console: no deletecollection or wildcard on Secrets or ConfigMaps"
# The notifications Secret is fenced against the console's service account, and only when notifications are on.
helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set notifications.enabled=true,notifications.webhook.existingSecret=hook |
  uv run --no-project --with pyyaml python -c "import sys,yaml
docs=[x for x in yaml.safe_load_all(sys.stdin) if x]
p=[x for x in docs if x['kind']=='ValidatingAdmissionPolicy' and x['metadata']['name']=='ambit-notify-secret-writer'][0]['spec']
b=[x for x in docs if x['kind']=='ValidatingAdmissionPolicyBinding' and x['metadata']['name']=='ambit-notify-secret-writer'][0]['spec']
r=p['matchConstraints']['resourceRules']; assert len(r)==1, r
assert r[0]['resources']==['secrets'] and r[0]['resourceNames']==['hook'] and r[0]['operations']==['CREATE','UPDATE','DELETE'], r
assert p['failurePolicy']=='Fail' and 'paramKind' not in p, p
assert 'system:serviceaccount:ambit-system:ambit-console' in p['validations'][0]['expression'] and '!=' in p['validations'][0]['expression'], p
assert b['policyName']=='ambit-notify-secret-writer' and b['validationActions']==['Deny'], b
assert b['matchResources']['namespaceSelector']=={'matchLabels':{'kubernetes.io/metadata.name':'ambit-system'}}, b" || { echo "FAIL chart: notifications Secret policy"; exit 1; }
off=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml); ! grep -q ambit-notify-secret-writer <<<"$off" || { echo "FAIL chart: no notifications Secret policy without notifications"; exit 1; }
# An upgrade that keeps old values has no event list: that means every event, not none. A Secret name Kubernetes cannot hold is refused.
noev=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set notifications.enabled=true,notifications.webhook.existingSecret=hook --set-json 'notifications.events=null')
grep -q 'AMBIT_NOTIFY_EVENTS, value: "" }' <<<"$noev" || { echo "FAIL chart: no notifications.events list must mean every event"; exit 1; }
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set notifications.enabled=true,notifications.webhook.existingSecret=Bad_Name >/dev/null 2>&1 || { echo "FAIL chart: a Secret name that Kubernetes cannot hold must be refused"; exit 1; }
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --kube-version 1.29.0 >/dev/null 2>&1 || { echo "FAIL chart: Kubernetes < 1.30 must be refused"; exit 1; }
helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --kube-version v1.30.4-eks-a737599 >/dev/null || { echo "FAIL chart: vendor-suffixed 1.30 must render"; exit 1; }
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set apiKeys.maxDays=60 >/dev/null 2>&1 || { echo "FAIL chart: maxDays must be 30, 90 or 365"; exit 1; }
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set apiKeys.inactivityDays=0 >/dev/null 2>&1 || { echo "FAIL chart: inactivityDays 1-365"; exit 1; }
# NOTES warn when a gateway accepts JWTs without an email (offboarding cannot block them). Client-side dry run: no cluster.
notes() { KUBECONFIG=/dev/null helm install ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --dry-run=client "$@" | sed -n '/^NOTES:/,$p'; }
warn='JWTs without an email are accepted; offboarding cannot block them before they expire'
! grep -qF "$warn" <<<"$(notes)" || { echo "FAIL chart: no requireEmail warning by default"; exit 1; }
for g in llm mcp; do
  grep -qF "$warn" <<<"$(notes --set $g.jwt.requireEmail=false)" || { echo "FAIL chart: NOTES must warn when $g.jwt.requireEmail=false"; exit 1; }
done
# Helm replaces toolhive-operator.operator.env as a whole: a list without TOOLHIVE_SKIP_UPDATE_CHECK switches ToolHive's update check and usage metrics on, and NOTES warn.
toolwarn='toolhive-operator.operator.env does not contain TOOLHIVE_SKIP_UPDATE_CHECK'
! grep -qF "$toolwarn" <<<"$(notes)" || { echo "FAIL chart: no ToolHive opt-out warning by default"; exit 1; }
grep -qF "$toolwarn" <<<"$(notes --set mcp.enabled=true --set-json 'toolhive-operator.operator.env=[{"name":"HTTPS_PROXY","value":"http://proxy.example:8080"}]')" || { echo "FAIL chart: NOTES must warn when the operator env list has only HTTPS_PROXY"; exit 1; }
! grep -qF "$toolwarn" <<<"$(notes --set mcp.enabled=true --set-json 'toolhive-operator.operator.env=[{"name":"TOOLHIVE_SKIP_UPDATE_CHECK","value":"false"},{"name":"TOOLHIVE_USAGE_METRICS_ENABLED","value":"true"}]')" || { echo "FAIL chart: no ToolHive opt-out warning when both entries are set to the opposite values"; exit 1; }
! grep -qF "$toolwarn" <<<"$(notes --set mcp.enabled=false --set-json 'toolhive-operator.operator.env=[{"name":"HTTPS_PROXY","value":"http://proxy.example:8080"}]')" || { echo "FAIL chart: no ToolHive opt-out warning when mcp.enabled=false"; exit 1; }
# #934: with agentgateway RBAC on (agentgateway.rbac.create true or unset) and the subchart's service account, an empty or unset
# agentgateway.rbac.gatewayNamespaces (helm upgrade --reuse-values from before 0.8.0) is refused, unless agentgateway.rbac.allowAllGatewayNamespaces
# is true (then NOTES warn). The truth test of agentgateway.rbac.create is the subchart's (ambit.agentgateway.rbacOn, _agentgateway.tpl):
# false turns it off, the string "false" does not, an unset value is on.
gwwarn='agentgateway.rbac.gatewayNamespaces is empty or not set'
allwarn='agentgateway.rbac.allowAllGatewayNamespaces is true'
! grep -qF "$gwwarn" <<<"$(notes)" && ! grep -qF "$allwarn" <<<"$(notes)" || { echo "FAIL chart: no gatewayNamespaces message by default"; exit 1; }
agwrender() { helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml "$@" 2>&1; }
for v in '[]' 'null'; do
  r=$(agwrender --set-json "agentgateway.rbac.gatewayNamespaces=$v") && { echo "FAIL chart: agentgateway.rbac.gatewayNamespaces=$v with RBAC on must be refused"; exit 1; }
  grep -qF "$gwwarn" <<<"$r" && grep -qF 'agentgateway.rbac.allowAllGatewayNamespaces=true' <<<"$r" && grep -qF '{ambit-system}' <<<"$r" || { echo "FAIL chart: the refusal for gatewayNamespaces=$v must name the value, the release namespace and the way out: $r"; exit 1; }
  # on purpose: renders, NOTES warn, and the subchart's binding is the cluster-wide one
  agwrender --set-json "agentgateway.rbac.gatewayNamespaces=$v" --set agentgateway.rbac.allowAllGatewayNamespaces=true >/dev/null || { echo "FAIL chart: allowAllGatewayNamespaces=true with gatewayNamespaces=$v must render"; exit 1; }
  grep -qF "$allwarn" <<<"$(notes --set-json "agentgateway.rbac.gatewayNamespaces=$v" --set agentgateway.rbac.allowAllGatewayNamespaces=true)" || { echo "FAIL chart: NOTES must warn when every namespace is allowed on purpose ($v)"; exit 1; }
  # RBAC off (boolean false) or no service account: nothing binds the role, so it renders; the string "false" is a truth value for the subchart: refused
  agwrender --set-json "agentgateway.rbac.gatewayNamespaces=$v" --set agentgateway.rbac.create=false >/dev/null || { echo "FAIL chart: gatewayNamespaces=$v with agentgateway.rbac.create=false must render"; exit 1; }
  agwrender --set-json "agentgateway.rbac.gatewayNamespaces=$v" --set agentgateway.serviceAccount.create=false >/dev/null || { echo "FAIL chart: gatewayNamespaces=$v with agentgateway.serviceAccount.create=false must render"; exit 1; }
  ! agwrender --set-json "agentgateway.rbac.gatewayNamespaces=$v" --set-string agentgateway.rbac.create=false >/dev/null || { echo "FAIL chart: gatewayNamespaces=$v with agentgateway.rbac.create=\"false\" (a string, a truth value for the subchart) must be refused"; exit 1; }
  # a value set to null removes the subchart's default: the subchart then renders nothing of its RBAC or its account, so nothing needs the list
  agwrender --set-json "agentgateway.rbac.gatewayNamespaces=$v" --set-json agentgateway.rbac.create=null >/dev/null || { echo "FAIL chart: gatewayNamespaces=$v with agentgateway.rbac.create=null (the subchart renders no RBAC) must render"; exit 1; }
  agwrender --set-json "agentgateway.rbac.gatewayNamespaces=$v" --set-json agentgateway.serviceAccount.create=null >/dev/null || { echo "FAIL chart: gatewayNamespaces=$v with agentgateway.serviceAccount.create=null (the subchart makes no account) must render"; exit 1; }
  # only the boolean true is an opt-in: the text "false" (or "true") is not
  ! agwrender --set-json "agentgateway.rbac.gatewayNamespaces=$v" --set-string agentgateway.rbac.allowAllGatewayNamespaces=false >/dev/null || { echo "FAIL chart: allowAllGatewayNamespaces as the text \"false\" must not allow every namespace"; exit 1; }
done
# the subchart renders no cluster-wide write binding in the cases that render
agwbind() { agwrender "$@" | uv run --no-project --with pyyaml python -c "import sys,yaml
print(sum(1 for d in yaml.safe_load_all(sys.stdin) if d and d['kind']=='ClusterRoleBinding' and d['metadata']['name'].endswith('write-role-ambit-system')))"; }
[ "$(agwbind --set-json 'agentgateway.rbac.gatewayNamespaces=[]' --set agentgateway.rbac.allowAllGatewayNamespaces=true)" = 1 ] && [ "$(agwbind --set-json 'agentgateway.rbac.gatewayNamespaces=[]' --set agentgateway.rbac.create=false)" = 0 ] && [ "$(agwbind --set-json 'agentgateway.rbac.gatewayNamespaces=[]' --set agentgateway.serviceAccount.create=false)" = 0 ] && [ "$(agwbind)" = 0 ] || { echo "FAIL chart: the cluster-wide write binding of the agentgateway subchart exists only for an empty list that is allowed on purpose"; exit 1; }
# a non-empty list never needs the value; with RBAC off the release namespace is not required either (as before)
agwrender --set 'agentgateway.rbac.gatewayNamespaces={ambit-system,gw2}' >/dev/null || { echo "FAIL chart: a list with the release namespace must render"; exit 1; }
agwrender --set 'agentgateway.rbac.gatewayNamespaces={other}' --set agentgateway.rbac.create=false >/dev/null || { echo "FAIL chart: gatewayNamespaces without the release namespace and RBAC off must render"; exit 1; }
! agwrender --set 'agentgateway.rbac.gatewayNamespaces={other}' --set-string agentgateway.rbac.create=false >/dev/null || { echo "FAIL chart: the release namespace check uses the subchart's truth test (the string \"false\" is on)"; exit 1; }
# The collector is ready only when its pipelines run: the exporter created otel_logs and the OTLP receiver
# listens. Without a probe, helm --wait passed while it still started, and the first calls' records were lost.
check_qs 'd=one("Deployment","ambit-otel-collector")["spec"]["template"]["spec"]["containers"][0]
assert d["readinessProbe"]["httpGet"]["port"]=="health" and {"name":"health","containerPort":13133} in d["ports"], d
c=yaml.safe_load(one("ConfigMap","ambit-otel-collector-*")["data"]["config.yaml"])
assert c["extensions"]["health_check"]["endpoint"]=="0.0.0.0:13133", c.get("extensions")
assert "health_check" in c["service"]["extensions"], c["service"]' "collector is ready only when its pipelines run"
# OTLP export of the audit records (evidence.export.otlp, docs/audit.md): off by default, and then the render has no second exporter,
# no export pipeline, no connector and no header variable.
ex() { helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml --set evidence.enabled=true "$@"; }
exq() { uv run --no-project --with pyyaml python -c "import sys,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
def one(kind,name): return [x for x in docs if x['kind']==kind and __import__('fnmatch').fnmatch(x['metadata']['name'],name)][0]
c=yaml.safe_load(one('ConfigMap','ambit-otel-collector-*')['data']['config.yaml'])
dep=one('Deployment','ambit-otel-collector')['spec']['template']['spec']
$1" <<<"$2" || { echo "FAIL chart: $3"; exit 1; }; }
exq 'e=c["exporters"]["clickhouse"]
assert e["async_insert"] is False and e["connection_params"]=={"async_insert":"0"}, e
assert e["sending_queue"]["batch"]=={"enabled":False}, e["sending_queue"]' "$(ex)" "the collector sends synchronous inserts (async_insert=0 on the connection), so ClickHouse block deduplication drops only a repeated block"
# Two collectors (R2): replicas from evidence.collector.replicas (default 2), preferred node rules only (a one-node
# install starts), preStop 5 s, termination grace 60 s, PodDisruptionBudget, and the ClickHouse exporter retries without a
# time limit. New pod first: no old pod stops before a new one is available (maxUnavailable 0, also above three replicas).
exq 'd=one("Deployment","ambit-otel-collector")["spec"]; t=d["template"]["spec"]; col=t["containers"][0]
assert d["replicas"]==2 and d["strategy"]=={"rollingUpdate":{"maxUnavailable":0}}, d
assert t["terminationGracePeriodSeconds"]==60 and col["lifecycle"]=={"preStop":{"sleep":{"seconds":5}}}, (t.get("terminationGracePeriodSeconds"),col.get("lifecycle"))
aff=t["affinity"]["podAntiAffinity"]["preferredDuringSchedulingIgnoredDuringExecution"]
assert len(aff)==2 and sorted(x["weight"] for x in aff)==[50,100], aff
assert all(x["podAffinityTerm"]["topologyKey"]=="kubernetes.io/hostname" for x in aff), aff
assert {next(iter(x["podAffinityTerm"]["labelSelector"]["matchLabels"].values())) for x in aff}=={"ambit-otel-collector","ambit-clickhouse"}, aff
pdb=one("PodDisruptionBudget","ambit-otel-collector")["spec"]
assert "minAvailable" not in pdb and pdb["maxUnavailable"]==1 and pdb["unhealthyPodEvictionPolicy"]=="AlwaysAllow" and pdb["selector"]["matchLabels"]=={"app.kubernetes.io/name":"ambit-otel-collector"}, pdb
assert c["exporters"]["clickhouse"]["retry_on_failure"]=={"enabled":True,"max_elapsed_time":0}, c["exporters"]["clickhouse"]
assert c["exporters"]["clickhouse"]["sending_queue"]["batch"]=={"enabled":False}, c["exporters"]["clickhouse"]["sending_queue"]' "$(ex)" "two collectors: replicas 2, preferred spread and away from ClickHouse, preStop 5 s, grace 60 s, PDB, retry without a time limit"
# An upgrade keeps the old pod 60 s after a new one is Ready, so that it writes the records that waited; an install does not wait.
exq 'd=one("Deployment","ambit-otel-collector")["spec"]
assert d.get("minReadySeconds")==60, d.get("minReadySeconds")' "$(ex --is-upgrade)" "an upgrade keeps the old collector pod for 60 s after a new one is Ready"
exq 'd=one("Deployment","ambit-otel-collector")["spec"]
assert "minReadySeconds" not in d, d["minReadySeconds"]' "$(ex)" "an install does not wait 60 s for the collector"
exq 'd=one("Deployment","ambit-otel-collector")["spec"]
assert d["replicas"]==1 and not [x for x in docs if x["kind"]=="PodDisruptionBudget" and x["metadata"]["name"]=="ambit-otel-collector"], d' "$(ex --set evidence.collector.replicas=1)" "evidence.collector.replicas=1 renders one collector and no PodDisruptionBudget"
! ex --set evidence.collector.replicas=0 >/dev/null 2>&1 || { echo "FAIL chart: evidence.collector.replicas=0 must be refused"; exit 1; }
# The metrics scrape, the network policy and the alerts select every collector pod by its label.
al2=$(ex --set alerts.enabled=true)
exq_al() { uv run --no-project --with pyyaml python -c "import sys,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
def one(kind,name): return [x for x in docs if x['kind']==kind and __import__('fnmatch').fnmatch(x['metadata']['name'],name)][0]
$1" <<<"$2" || { echo "FAIL chart: $3"; exit 1; }; }
exq_al 'n=one("NetworkPolicy","ambit-otel-collector")["spec"]; pm=one("PodMonitor","ambit-otel-collector")["spec"]
assert n["podSelector"]["matchLabels"]=={"app.kubernetes.io/name":"ambit-otel-collector"} and pm["selector"]["matchLabels"]=={"app.kubernetes.io/name":"ambit-otel-collector"}, (n,pm)
rules={x["alert"]:x for g in one("PrometheusRule","ambit")["spec"]["groups"] for x in g["rules"]}
assert "replicas_available" in rules["AmbitAuditCollectorDown"]["expr"] and "pod=~\"ambit-otel-collector-.+\"" in rules["AmbitAuditSenderRefused"]["expr"], rules["AmbitAuditCollectorDown"]' "$al2" "with two collectors, the network policy and PodMonitor select all collector pods and the alerts keep their pod and deployment selectors"
exq 'p=c["service"]["pipelines"]
assert list(p)==["logs"] and p["logs"]["exporters"]==["clickhouse"], p
assert list(c["exporters"])==["clickhouse"] and "connectors" not in c and "transform/export" not in c["processors"], c
assert not any(e["name"].startswith("AMBIT_EXPORT") for e in dep["containers"][0]["env"]) and all(v["name"]!="export-ca" for v in dep["volumes"])' "$(ex)" "the default render has no second exporter"
ON=(--set evidence.export.otlp.enabled=true --set evidence.export.otlp.endpoint=siem.example.com:4317 --set evidence.export.otlp.headers[0].name=Authorization --set evidence.export.otlp.headers[0].secret=siem-token --set evidence.export.otlp.headers[0].key=header --set evidence.export.otlp.tls.caSecret=siem-ca)
on=$(ex "${ON[@]}")
exq 'p=c["service"]["pipelines"]
assert p["logs"]["exporters"]==["clickhouse","forward/export"] and p["logs"]["processors"]==["memory_limiter","transform/session","batch"], p["logs"]
assert p["logs/export-clean"]=={"receivers":["forward/export"],"processors":["memory_limiter/export","transform/nonfinite"],"exporters":["forward/export-clean","forward/export-count"]}, p["logs/export-clean"]
assert p["logs/export-count"]=={"receivers":["forward/export-count"],"processors":["filter/count","transform/count"],"exporters":["count/export"]}, p["logs/export-count"]
assert p["logs/export"]=={"receivers":["forward/export-clean"],"processors":["transform/export","batch/export","groupbyattrs/export"],"exporters":["otlp/export"]}, p["logs/export"]
e=c["exporters"]["otlp/export"]
assert e["tls"]=={"insecure":False,"ca_file":"/etc/ambit/export-ca/ca.crt"} and e["sending_queue"]["queue_size"]==8388608 and e["sending_queue"]["block_on_overflow"] is False, e
assert e["headers"]=={"Authorization":"${env:AMBIT_EXPORT_HEADER_0}"}, e
env=[x for x in dep["containers"][0]["env"] if x["name"]=="AMBIT_EXPORT_HEADER_0"][0]
assert env["valueFrom"]["secretKeyRef"]=={"name":"siem-token","key":"header","optional":True}, env
# the CA of the export: an optional Secret volume for the init container, and an empty directory for the CA file it writes (docs/audit.md, #883).
# The main config alone always names that file as ca_file (the path of 0.8.x): a collector that starts without the init container never uses the system roots
assert {"name":"export-ca-secret","secret":{"secretName":"siem-ca","optional":True,"items":[{"key":"ca.crt","path":"ca.crt"}]}} in dep["volumes"], dep["volumes"]
assert {"name":"export-ca","emptyDir":{"sizeLimit":"1Mi"}} in dep["volumes"], dep["volumes"]
assert dep["containers"][0]["args"]==["--config=/etc/otel/config.yaml"], dep["containers"][0]["args"]
assert dep["containers"][0]["volumeMounts"].count({"name":"export-ca","mountPath":"/etc/ambit/export-ca","readOnly":True})==1 and all(m["name"]!="export-ca-secret" for m in dep["containers"][0]["volumeMounts"]), dep["containers"][0]["volumeMounts"]
ic=dep["initContainers"]; assert [x["name"] for x in ic]==["export-ca"], ic
ic=ic[0]; ct=dep["containers"]
assert ic["command"]==["/ambit-controller","export-ca"] and ic["args"]==["--ca-file=/etc/ambit/export-ca-secret/ca.crt","--out=/etc/ambit/export-ca/ca.crt"] and ic["args"][1]=="--out="+e["tls"]["ca_file"], ic
assert ic["securityContext"]=={"allowPrivilegeEscalation":False,"readOnlyRootFilesystem":True,"capabilities":{"drop":["ALL"]},"runAsUser":65532,"runAsGroup":65532}, ic["securityContext"]
assert dep["securityContext"]["runAsNonRoot"] is True and dep["securityContext"]["seccompProfile"]=={"type":"RuntimeDefault"}, dep["securityContext"]
assert ic["resources"]=={"requests":{"cpu":"10m","memory":"16Mi"},"limits":{"memory":"64Mi"}}, ic["resources"]
assert ic["image"]==ic["image"].split(":")[0]+":"+ic["image"].split(":")[1] and "ambit-console" in ic["image"], ic["image"]
assert ic["volumeMounts"]==[{"name":"export-ca-secret","mountPath":"/etc/ambit/export-ca-secret","readOnly":True},{"name":"export-ca","mountPath":"/etc/ambit/export-ca"}], ic["volumeMounts"]
st=c["processors"]["transform/export"]; assert st["error_mode"]=="propagate", st
g=st["log_statements"]; assert [x["context"] for x in g]==["resource","scope","log"], g
assert g[0]["statements"][0].startswith("keep_keys(resource.attributes") and g[1]["statements"][0]=="keep_keys(scope.attributes, [])", g
s=g[2]["statements"]; assert s[0].startswith("keep_keys(log.attributes") and s[-1]=="set(log.body, \"\")" and any("IsString(log.attributes" in x for x in s), s
ml=c["processors"]["memory_limiter"]; me=c["processors"]["memory_limiter/export"]
assert me["limit_percentage"]-me["spike_limit_percentage"] < ml["limit_percentage"]-ml["spike_limit_percentage"], (ml, me)  # the export is refused first
import json,re
l=yaml.safe_load(open("charts/ambit/files/otel-export-fields.yaml"))
assert json.loads(re.match(r"keep_keys\(log.attributes, (.*)\)$",s[0]).group(1))==l["attributes"]  # the list in the chart is the one in the render
assert not any(k.startswith("ambit.capture") for k in l["attributes"]+l["resource"])  # the capture mark and capture fields are never exported
assert not any(re.search("prompt|completion|arguments|result",k) for k in l["attributes"] if k!="ambit.promptGuard")' "$on" "the export render: own pipeline from a forward connector, the allow-list before the exporter, header from a Secret, CA from a Secret"
exq 'assert dep["containers"][0]["resources"]["limits"]["memory"]=="512Mi", dep["containers"][0]["resources"]' "$on" "with the export the default collector memory limit stays 512Mi"
exq 'assert dep["containers"][0]["resources"]["limits"]["memory"]=="512Mi"' "$(ex "${ON[@]}" --set evidence.collector.resources.limits.memory=256Mi)" "with the export an older 256Mi limit becomes 512Mi"
exq 'assert dep["containers"][0]["resources"]["limits"]["memory"]=="768Mi"' "$(ex "${ON[@]}" --set evidence.collector.resources.limits.memory=768Mi)" "a memory limit set by the user is kept"
exq 'assert dep["containers"][0]["resources"]["limits"]["memory"]=="512Mi"' "$(ex)" "without the export the collector limit stays 512Mi"
# the protocol picks the exporter
exq 'assert "otlphttp/export" in c["exporters"] and c["service"]["pipelines"]["logs/export"]["exporters"]==["otlphttp/export"], c' "$(ex "${ON[@]}" --set evidence.export.otlp.protocol=http --set-string evidence.export.otlp.endpoint=https://siem.example.com:4318)" "protocol http uses the otlphttp exporter"
# a header value never is a value of the chart: the render holds the Secret's name only (the test passes a token as a value that must not exist)
! ex "${ON[@]}" --set evidence.export.otlp.headers[0].value=tok-12345 >/dev/null 2>&1 || { echo "FAIL chart: a header value in the values must be refused"; exit 1; }
! ex "${ON[@]}" --set evidence.export.otlp.protocol=udp >/dev/null 2>&1 || { echo "FAIL chart: protocol must be grpc or http"; exit 1; }
! ex "${ON[@]}" --set 'evidence.export.otlp.endpoint=siem.example.com:4317@x' >/dev/null 2>&1 || { echo "FAIL chart: an endpoint with @ must be refused"; exit 1; }
! ex "${ON[@]}" --set evidence.export.otlp.protocol=http --set 'evidence.export.otlp.endpoint=HTTP://siem.example.com:4318' >/dev/null 2>&1 || { echo "FAIL chart: HTTP:// (upper case) needs tls.insecure"; exit 1; }
! ex "${ON[@]}" --set evidence.export.otlp.protocol=http --set 'evidence.export.otlp.endpoint=http://siem.example.com:4318' >/dev/null 2>&1 || { echo "FAIL chart: http:// needs tls.insecure"; exit 1; }
ex "${ON[@]}" --set evidence.export.otlp.protocol=http --set 'evidence.export.otlp.endpoint=http://siem.example.com:4318' --set evidence.export.otlp.tls.insecure=true >/dev/null || { echo "FAIL chart: http:// with tls.insecure=true must render"; exit 1; }
! ex "${ON[@]}" --set 'evidence.export.otlp.endpoint=https://siem.example.com:4317' >/dev/null 2>&1 || { echo "FAIL chart: grpc endpoint is host:port"; exit 1; }
# #777: a gRPC endpoint is host:port with a numeric port (the collector does not start without it, and the audit path stops with it).
# The message is plain and names the value; the check is only for protocol grpc and only with the export on.
for ep in collector.example.com collector.example.com: collector.example.com:abc :4317 collector.example.com:0 collector.example.com:70000 '[::1]' '[::1]:' ::1:4317 'a:b:4317' '[fe80::1%eth0]:4317' '[fe80::1%25eth0]:4317'; do  # a zone ID: grpc-go cannot dial it, so the collector would not start
  epout=$(ex "${ON[@]}" --set-string "evidence.export.otlp.endpoint=$ep" 2>&1) && { echo "FAIL chart: grpc endpoint '$ep' must be refused"; exit 1; }
  grep -q "evidence.export.otlp.endpoint with protocol grpc must be host:port with a numeric port" <<<"$epout" || { echo "FAIL chart: grpc endpoint '$ep' is refused without the plain message: $epout"; exit 1; }
done
for ep in collector.example.com:4317 '[::1]:4317' '[2001:db8::1]:4317' 10.0.0.5:4317 siem:1 siem:65535; do
  ex "${ON[@]}" --set-string "evidence.export.otlp.endpoint=$ep" >/dev/null || { echo "FAIL chart: grpc endpoint '$ep' must render"; exit 1; }
done
exq 'assert c["exporters"]["otlp/export"]["endpoint"]=="[::1]:4317"' "$(ex "${ON[@]}" --set-string 'evidence.export.otlp.endpoint=[::1]:4317')" "an IPv6 grpc endpoint reaches the exporter as it is"
# http: the base address (a port is optional there); an http:// URL with a port works with tls.insecure
for ep in https://siem.example.com:4318 https://siem.example.com 'https://[::1]:4318' https://siem.example.com:4318/otlp HTTPS://SIEM.example.com:4318; do
  ex "${ON[@]}" --set evidence.export.otlp.protocol=http --set-string "evidence.export.otlp.endpoint=$ep" >/dev/null || { echo "FAIL chart: http endpoint '$ep' must render"; exit 1; }
done
ex "${ON[@]}" --set evidence.export.otlp.protocol=http --set evidence.export.otlp.tls.insecure=true --set-string 'evidence.export.otlp.endpoint=http://10.0.0.5:4318' >/dev/null || { echo "FAIL chart: http://10.0.0.5:4318 with tls.insecure must render"; exit 1; }
# an http endpoint that the collector cannot parse stops it at start (it builds the URL when the exporter starts): refused with a plain message
for ep in 10.0.0.1:4318 siem.example.com:4318 '[::1]:4318' https://siem:abc https://siem:0 https://siem:70000 'https://[fe80::1%eth0]:4318' 'https://siem/%zz' ftp://siem.example.com https://siem.example.com:4318? 'https://siem.example.com:4318/a b' https://; do
  epout=$(ex "${ON[@]}" --set evidence.export.otlp.protocol=http --set-string "evidence.export.otlp.endpoint=$ep" 2>&1) && { echo "FAIL chart: http endpoint '$ep' must be refused"; exit 1; }
  grep -q "evidence.export.otlp.endpoint with protocol http must be" <<<"$epout" || grep -q "does not match pattern" <<<"$epout" || { echo "FAIL chart: http endpoint '$ep' is refused without the plain message: $epout"; exit 1; }
done
# export off: the endpoint is not checked, and the render is the default one
[ "$(ex --set evidence.export.otlp.endpoint=collector.example.com)" = "$(ex)" ] || { echo "FAIL chart: with the export off, an export endpoint changes the render"; exit 1; }
# #777: a header Secret that is missing must not stop the pod (the audit path to ClickHouse); #883: nor must a CA Secret (its volume is optional and the init container makes a CA that trusts nothing)
exq 'env=[x for x in dep["containers"][0]["env"] if x["name"]=="AMBIT_EXPORT_HEADER_0"][0]
assert env["valueFrom"]["secretKeyRef"].get("optional") is True, env
assert [x for x in dep["volumes"] if x["name"]=="export-ca-secret"][0]["secret"].get("optional") is True, dep["volumes"]
assert [x for x in dep["containers"][0]["env"] if x["name"]=="CLICKHOUSE_PASSWORD"][0]["valueFrom"]["secretKeyRef"].get("optional") is not True' "$on" "a missing export header Secret does not stop the collector; the ClickHouse password stays required"
# #881, #883, #884: alerts, ports and the second metrics endpoint. The warning for a failed export exists only with the export on; the alert for a collector with no pod does not depend on it.
exq 'names=[x["alert"] for g in one("PrometheusRule","ambit")["spec"]["groups"] for x in g["rules"]]
assert "AmbitAuditCollectorDown" in names and "AmbitAuditLogsDropped" in names and "AmbitAuditExportFailing" not in names, names
pm=one("PodMonitor","ambit-otel-collector")["spec"]["podMetricsEndpoints"]; assert [e["port"] for e in pm]==["metrics"], pm
assert [i["ports"] for i in one("NetworkPolicy","ambit-otel-collector")["spec"]["ingress"] if "from" not in i]==[[{"port":8888},{"port":13133}]]
assert all(p["name"]!="export-metrics" for p in dep["containers"][0]["ports"]), dep["containers"][0]["ports"]' "$(ex --set alerts.enabled=true)" "without the export: no export alert, one metrics endpoint, no port 8889"
exq 'names=[x["alert"] for g in one("PrometheusRule","ambit")["spec"]["groups"] for x in g["rules"]]
assert "AmbitAuditCollectorDown" in names and "AmbitAuditLogsDropped" in names and "AmbitAuditExportFailing" in names, names
rules={x["alert"]:x for g in one("PrometheusRule","ambit")["spec"]["groups"] for x in g["rules"]}
assert "exporter=\"clickhouse\"" in rules["AmbitAuditLogsDropped"]["expr"] and "receiver=\"otlp\"" in rules["AmbitAuditLogsDropped"]["expr"], rules["AmbitAuditLogsDropped"]
assert rules["AmbitAuditExportFailing"]["labels"]["severity"]=="warning" and rules["AmbitAuditCollectorDown"]["labels"]["severity"]=="critical"
pm=one("PodMonitor","ambit-otel-collector")["spec"]["podMetricsEndpoints"]; assert pm[0]["port"]=="metrics" and pm[1:]==[{"port":"export-metrics"}], pm
assert [i["ports"] for i in one("NetworkPolicy","ambit-otel-collector")["spec"]["ingress"] if "from" not in i]==[[{"port":8888},{"port":13133},{"port":8889}]]
assert {"name":"export-metrics","containerPort":8889} in dep["containers"][0]["ports"], dep["containers"][0]["ports"]
p=c["service"]["pipelines"]; assert p["metrics/export"]=={"receivers":["count/export"],"processors":["delta_to_cumulative"],"exporters":["prometheus/export"]}, p
assert c["exporters"]["prometheus/export"]["endpoint"]=="0.0.0.0:8889" and "count/export" in p["logs/export-count"]["exporters"], c["exporters"]["prometheus/export"]' "$(ex "${ON[@]}" --set alerts.enabled=true)" "with the export: the export alert, the second metrics endpoint, port 8889 and the count pipeline"
# TLS on, no CA Secret: the CA of the collector image is used (no init container, no CA volume, one --config)
exq 'assert c["exporters"]["otlp/export"]["tls"]=={"insecure":False}, c["exporters"]["otlp/export"]
assert all(not v["name"].startswith("export-ca") for v in dep["volumes"]) and all(not m["name"].startswith("export-ca") for m in dep["containers"][0]["volumeMounts"])
assert "initContainers" not in dep and dep["containers"][0]["args"]==["--config=/etc/otel/config.yaml"], dep' "$(ex "${ON[@]}" --set evidence.export.otlp.tls.caSecret=)" "export with TLS and no CA Secret has no init container, no CA volume and one --config"
# #1034: the checksum of the config (the first 10 hex characters of its sha256) is in the name of its ConfigMap, and the pod reads that ConfigMap: a config change always
# starts pods with the matching config. Adding the CA Secret changes the config, so it changes the name; the same values give the same name.
cmname() { uv run --no-project --with pyyaml python -c "import sys,yaml,hashlib
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
cm=[d for d in docs if d['kind']=='ConfigMap' and d['metadata']['name'].startswith('ambit-otel-collector-')]; assert len(cm)==1, [d['metadata']['name'] for d in cm]
dep=[d for d in docs if d['kind']=='Deployment' and d['metadata']['name']=='ambit-otel-collector'][0]['spec']['template']
vol=[v for v in dep['spec']['volumes'] if v['name']=='config'][0]['configMap']['name']
assert vol==cm[0]['metadata']['name'], (vol, cm[0]['metadata']['name'])
assert vol=='ambit-otel-collector-'+hashlib.sha256(cm[0]['data']['config.yaml'].encode()).hexdigest()[:10], ('the name is not the first 10 hex characters of the sha256 of the config', vol)
assert dep['metadata']['annotations']['checksum/config'], dep['metadata']
print(vol, 'ca_file' in cm[0]['data']['config.yaml'])"; }
cm_nocaexp=$(cmname <<<"$(ex "${ON[@]}" --set evidence.export.otlp.tls.caSecret=)")
cm_caexp=$(cmname <<<"$on")
[[ "$cm_nocaexp" == *" False" && "$cm_caexp" == *" True" && "${cm_nocaexp% *}" != "${cm_caexp% *}" ]] || { echo "FAIL chart: adding tls.caSecret must give the collector a ConfigMap with another name ($cm_nocaexp / $cm_caexp)"; exit 1; }
[[ "$(cmname <<<"$(ex "${ON[@]}")")" == "$cm_caexp" ]] || { echo "FAIL chart: the same values must give the same ConfigMap name"; exit 1; }
[[ "$(cmname <<<"$(ex)")" =~ ^ambit-otel-collector-[0-9a-f]{10}\ False$ ]] || { echo "FAIL chart: the collector's ConfigMap name is ambit-otel-collector-<10 hex characters>"; exit 1; }
# The http protocol: the same CA file, named by the main config of the http exporter (never the system roots)
exq 'e=c["exporters"]["otlphttp/export"]
assert e["tls"]=={"insecure":False,"ca_file":"/etc/ambit/export-ca/ca.crt"} and dep["initContainers"][0]["args"][1]=="--out="+e["tls"]["ca_file"], e
assert c["service"]["pipelines"]["logs/export"]["exporters"]==["otlphttp/export"] and dep["containers"][0]["args"]==["--config=/etc/otel/config.yaml"]' "$(ex "${ON[@]}" --set evidence.export.otlp.protocol=http --set evidence.export.otlp.endpoint=https://siem.example.com:4318)" "an http export: the main config alone names the CA file, and the init container writes it"
# #778 and #779: the export statements clear the top-level fields that can hold text, and keep only scalar values under an allowed name
exq 'g=c["processors"]["transform/export"]["log_statements"]
res,sc,lg=[x["statements"] for x in g]
ss_=c["processors"]["transform/session"]["log_statements"][0]["statements"]
for want in ("set(resource.schema_url, \"\")","set(resource.dropped_attributes_count, 0)"): assert want in res, res
for want in ("set(scope.name, \"\")","set(scope.version, \"\")","set(scope.schema_url, \"\")","set(scope.dropped_attributes_count, 0)"): assert want in sc, sc
for want in ("set(log.severity_text, \"\")","set(log.event_name, \"\")","set(log.dropped_attributes_count, 0)","set(log.body, \"\")"): assert want in lg, lg
import json,re
l=yaml.safe_load(open("charts/ambit/files/otel-export-fields.yaml"))
assert l["lists"]==["jwt.groups","ambit.promptGuard"] and set(l["lists"])<=set(l["attributes"]), l["lists"]
assert not any("IsMap" in x for x in lg), "IsMap alone is replaced by the scalar check"
# #1034: a name listed twice and a number that is not finite are handled by transform/nonfinite (the pipeline before), without writing the attributes as JSON
ng=c["processors"]["transform/nonfinite"]["log_statements"]
assert [x.get("error_mode") for x in ng]==[None,"silent",None,None,"silent",None,None], [(x["context"],x.get("error_mode")) for x in ng]
assert not any("ParseJSON(String(log.attributes))" in x or "ParseJSON(String(resource.attributes))" in x for x in lg+res+ss_+ng[0]["statements"]+ng[3]["statements"]), "no statement parses the whole attribute map from JSON text"
assert ng[2]["statements"][:4]==["merge_maps(resource.cache, resource.attributes, \"upsert\")","delete_matching_keys(resource.attributes, \".*\") where Len(resource.attributes) != Len(resource.cache)","set(resource.attributes[\"ambit.export.nonfinite\"], true) where Len(resource.attributes) != Len(resource.cache)","delete_matching_keys(resource.cache, \".*\")"], ng[2]["statements"][:4]
assert ng[5]["statements"][:4]==["merge_maps(log.cache, log.attributes, \"upsert\")","delete_matching_keys(log.attributes, \".*\") where Len(log.attributes) != Len(log.cache)","set(log.attributes[\"ambit.export.nonfinite\"], true) where Len(log.attributes) != Len(log.cache)","delete_matching_keys(log.cache, \".*\")"], ng[5]["statements"][:4]
assert ng[0]["statements"][1]=="set(resource.attributes[\"ambit.export.nonfinite\"], true)" and ng[3]["statements"][1]=="set(log.attributes[\"ambit.export.nonfinite\"], true)", ng  # the mark is set first, and removed by the group that can fail when the attributes can be written as JSON
assert "delete_key(resource.attributes, \"ambit.export.nonfinite\") where Len(String(resource.attributes)) >= 0" in ng[1]["statements"] and "delete_key(log.attributes, \"ambit.export.nonfinite\") where Len(String(log.attributes)) >= 0" in ng[4]["statements"], ng
for k in l["lists"]:
    assert "set(log.attributes[\"ambit.export.nonfinite.%s\"], true) where IsList(log.attributes[\"%s\"])"%(k,k) in ng[3]["statements"], k
    assert "delete_key(log.attributes, \"ambit.export.nonfinite.%s\") where Len(String(log.attributes[\"%s\"])) >= 0"%(k,k) in ng[4]["statements"], k
    assert "delete_key(log.attributes, \"%s\") where log.attributes[\"ambit.export.nonfinite.%s\"] != nil"%(k,k) in ng[5]["statements"], k
for k in l["attributes"]:
    st=[x for x in lg if x.startswith("delete_key(log.attributes, \"%s\") where not ("%k)]
    assert len(st)==1, (k, st)
    for t in ("IsString","IsBool","IsInt","IsDouble"): assert t in st[0], (k, st[0])
    assert ("IsList" in st[0]) == (k in l["lists"]), (k, st[0])
    assert ("Len(String(" in st[0]) == (k in l["lists"]), (k, st[0])  # a list is limited in length (8192 characters as text)
    # #884, #1034: a number that is not finite is removed for every name (by transform/nonfinite, not by transform/export)
    assert len([x for x in ng[5]["statements"] if x.startswith("delete_key(log.attributes, \"%s\") where IsDouble("%k) and "!=" in x])==1, k
    assert not [x for x in lg if x.startswith("delete_key(log.attributes, \"%s\") where IsDouble("%k)], k
for k in ["service.name","service.namespace"]:
    st=[x for x in res if x.startswith("delete_key(resource.attributes, \"%s\") where not ("%k)]
    assert len(st)==1 and all(t in st[0] for t in ("IsString","IsBool","IsInt","IsDouble")), (k, st)
    assert len([x for x in ng[2]["statements"] if x.startswith("delete_key(resource.attributes, \"%s\") where IsDouble("%k)])==1 and not [x for x in res if "IsDouble(" in x and "where IsDouble(" in x], k
# #884: the trace ID, the span ID and the flags are cleared; strings are cut; key_strindex is dropped by a copy of the maps
for want in ("set(log.trace_id, TraceID(0x00000000000000000000000000000000))","set(log.span_id, SpanID(0x0000000000000000))","set(log.flags, 0)","truncate_all(log.attributes, 256)",
             "merge_maps(log.cache, log.attributes, \"upsert\")","merge_maps(log.attributes, log.cache, \"upsert\")"): assert want in lg, (want, lg)
for want in ("truncate_all(resource.attributes, 256)","merge_maps(resource.attributes, resource.cache, \"upsert\")"): assert want in res, (want, res)
# the count connector counts the records that transform/nonfinite marked (a number that is not finite at any depth, in the record or its resource)
cc=c["connectors"]["count/export"]["logs"]["ambit.export.nonfinite_records"]["conditions"]; assert cc==["log.attributes[\"ambit.export.nonfinite\"] != nil"], cc
# the mark is removed from the resource again (the count connector copies the resource into its metric)
assert ng[6]["statements"]==["delete_key(resource.attributes, \"ambit.export.nonfinite\")"], ng[6]
' "$on" "the export statements clear the top-level fields that can hold text and keep only scalars (a list of strings for the list fields)"
! ex --set evidence.export.otlp.enabled=true >/dev/null 2>&1 || { echo "FAIL chart: the export needs an endpoint"; exit 1; }
! helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml --set evidence.enabled=false "${ON[@]}" >/dev/null 2>&1 || { echo "FAIL chart: the export needs evidence.enabled"; exit 1; }
# Audit-only mode (#81): one value, refused unless enforce or audit, and audit only with the audit store.
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set access.mode=Audit >/dev/null 2>&1 || { echo "FAIL chart: access.mode must be enforce or audit"; exit 1; }
! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set access.mode=audit --set evidence.enabled=false >/dev/null 2>&1 || { echo "FAIL chart: access.mode=audit needs evidence.enabled=true"; exit 1; }
# The gate's timeout must be a positive duration: 0 would mean "no gate", not "no limit".
for v in 0s 0 0m0s -5s 2 abc; do
  ! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set-string access.activationTimeout=$v >/dev/null 2>&1 || { echo "FAIL chart: access.activationTimeout=$v must be refused"; exit 1; }
done
for v in -1s abc; do
  ! helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set-string access.activationSettle=$v >/dev/null 2>&1 || { echo "FAIL chart: access.activationSettle=$v must be refused"; exit 1; }
done
helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set-string access.activationTimeout=1m30s --set-string access.activationSettle=0s >/dev/null || { echo "FAIL chart: activationTimeout 1m30s with activationSettle 0s must render"; exit 1; }
check_qs 'c=one("Deployment","ambit-controller")["spec"]["template"]["spec"]["containers"][0]["command"]
assert "--access-mode=enforce" in c and "--activation-timeout=120s" in c and "--activation-settle=3s" in c, c
e=one("Deployment","ambit-console")["spec"]["template"]["spec"]["containers"][0]["env"]
assert {"name":"AMBIT_ACCESS_MODE","value":"enforce"} in e, e' "enforce by default: controller flags and console setting"
qs=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set access.mode=audit) check_qs 'c=one("Deployment","ambit-controller")["spec"]["template"]["spec"]["containers"][0]["command"]
assert "--access-mode=audit" in c, c
e=one("Deployment","ambit-console")["spec"]["template"]["spec"]["containers"][0]["env"]
assert {"name":"AMBIT_ACCESS_MODE","value":"audit"} in e, e' "access.mode=audit reaches the controller and the console"
qs=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set protection.enabled=true) check_qs 'm=one("AgentgatewayPolicy","ambit-mcp-guard")["spec"]["backend"]["mcp"]["guardrails"]["processors"][0]["methods"]
assert m=={"tools/list":"Response","tools/call":"Full","resources/read":"Response","prompts/get":"Response"}, m' "the guard masks tool results, resource reads and prompts (issue 297)"
# The controller writes the access-log policy (same name); the chart renders only its static part, unchanged.
check_qs 'assert not [x for x in docs if x["kind"]=="AgentgatewayPolicy" and x["metadata"]["name"]=="ambit-access-log"]
s=yaml.safe_load(one("ConfigMap","ambit-access-log-base")["data"]["spec.yaml"])
assert s["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"Gateway","name":"ambit"}], s
assert [x["name"] for x in s["frontend"]["accessLog"]["attributes"]["add"]]==["jwt.email","jwt.groups","jwt.sub","ambit.person","ambit.key_id","ambit.console_test","ambit.identity","ambit.key_prefix","ambit.agent","ambit.agent_mode","ambit.agent_owner_at_issue","ambit.platform_declared","ambit.grant_id","ambit.token_issuer","ambit.router","ambit.session.client","ambit.session.mcp","ambit.session.program","ambit.request_bytes","ambit.counts_unknown","ambit.route","ambit.routeReason","ambit.classifier.input_tokens","ambit.classifier.output_tokens"], s
assert len(s["frontend"]["accessLog"]["attributes"]["add"]) <= 64, len(s["frontend"]["accessLog"]["attributes"]["add"])
assert s["frontend"]["accessLog"]["attributes"]["remove"]==["mcp.error.message","mcp.session.id","agentgateway.session"], s
ex={x["name"]:x["expression"] for x in s["frontend"]["accessLog"]["attributes"]["add"]}
prog=ex["ambit.session.program"]  # a fixed list: the words come from the chart, the headers are only looked at, and no header value is copied
assert all(w in prog for w in ["claude-code","opencode","codex","x-claude-code-session-id","x-opencode-session-id","x-session-id","session-id","thread-id"]) and "user-agent" not in prog.lower() and "substring" not in prog, prog
assert ex["ambit.session.client"]=="sha256.encode(request.agent.session).substring(0, 16)" and ex["ambit.session.mcp"]=="sha256.encode(mcp.sessionId).substring(0, 16)", ex  # hashed in the gateway: the raw ID is not in its pod log
assert s["frontend"]["accessLog"]["otlp"]=={"protocol":"GRPC","backendRef":{"name":"ambit-otel-collector","port":4317}}, s' "access-log base ConfigMap, no chart AgentgatewayPolicy ambit-access-log"
# The collector hashes the session IDs (and the gateway's raw mcp.session.id) before ClickHouse (the raw value is replaced in place, never copied); runtime test: test/collector-session.sh.
check_qs 'c=yaml.safe_load(one("ConfigMap","ambit-otel-collector-*")["data"]["config.yaml"])
assert c["service"]["pipelines"]["logs"]["processors"]==["memory_limiter","transform/session","batch"], c["service"]["pipelines"]
t=c["processors"]["transform/session"]; st=t["log_statements"][0]["statements"]
assert t["error_mode"]=="ignore" and t["log_statements"][0]["context"]=="log" and len(st)==14, t
# #884, #1034: a name that is listed twice: delete_key removes one entry of each of the four session names from a copy that holds only those names; an entry that is left
# means a name was listed twice, and delete_matching_keys then removes every entry of the four names. The test is on what is left, not on a value (an unset value
# is nil too); it does not write the attributes as JSON (a number that is not finite cannot be written)
SN="^(ambit[.]session[.]client|ambit[.]session[.]mcp|mcp[.]session[.]id|agentgateway[.]session)$"
assert st[:2]==["set(log.cache, log.attributes)","keep_matching_keys(log.cache, \"%s\")"%SN], st[:2]  # a copy that holds only the session names (linear in the number of attributes, no JSON)
assert st[2:6]==["delete_key(log.cache, \"%s\")"%k for k in ("ambit.session.client","ambit.session.mcp","mcp.session.id","agentgateway.session")], st[2:6]
assert st[6]=="delete_matching_keys(log.attributes, \"%s\") where Len(log.cache) > 0"%SN, st[6]
assert not any("ParseJSON(" in x or "merge_maps(" in x for x in st), st
assert "delete_key(log.attributes, \"agentgateway.session\")" in st, st  # always deleted, never kept as a hash
for k in ("ambit.session.client","ambit.session.mcp","mcp.session.id"):
    sets=[x for x in st if x.startswith("set(log.attributes[") and f"\"{k}\"" in x]; dels=[x for x in st if x.startswith("delete_key(log.attributes,") and f"\"{k}\"" in x]
    assert len(sets)==1 and sets[0].startswith(f"set(log.attributes[\"{k}\"], Substring(SHA256(log.attributes[\"{k}\"]), 0, 16))"), sets
    assert "IsString(" in sets[0] and "!= \"\"" in sets[0], sets  # an empty value is not hashed
    assert f"not IsMatch(log.attributes[\"{k}\"], \"^[0-9a-f]{{16}}$\")" in sets[0], sets  # the gateway'"'"'s hash is not hashed again
    assert len(dels)==1 and "^[0-9a-f]{16}$" in dels[0] and "not IsString(" in dels[0], dels  # fail closed: anything but a 16-hex text is deleted' "the collector hashes the session IDs in place and fails closed"
noev=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set evidence.enabled=false)
! grep -q 'name: ambit-access-log-base' <<<"$noev" || { echo "FAIL chart: no access-log base without evidence"; exit 1; }
# The audit trail is on by default (0.9.0, RP1): a render with no values has ClickHouse (limit 2048Mi, a 10Gi volume), the collector
# and the access-log base; evidence.enabled=false removes all of them and the objects that only they use.
EVR='ambit-clickhouse|ambit-otel-collector|ambit-otel-collector-[0-9a-f]{10}|ambit-access-log-base'
evnames() { uv run --no-project --with pyyaml python -c "import sys,yaml,re
for d in yaml.safe_load_all(sys.stdin):
    if d and re.fullmatch('$EVR', d['metadata']['name']): print(d['kind']+'/'+d['metadata']['name'])" | sort; }
evdef=$(helm template ambit charts/ambit -n ambit-system) || { echo "FAIL chart: a render with no values must work"; exit 1; }
for want in StatefulSet/ambit-clickhouse Deployment/ambit-otel-collector ConfigMap/ambit-access-log-base Service/ambit-clickhouse Service/ambit-otel-collector; do
  grep -qx "$want" <<<"$(evnames <<<"$evdef")" || { echo "FAIL chart: a render with no values must have $want (audit on by default)"; exit 1; }
done
out=$evdef check 'ch=one("StatefulSet","ambit-clickhouse")["spec"]
c=ch["template"]["spec"]["containers"][0]
assert c["resources"]["limits"]["memory"]=="2048Mi" and c["resources"]["requests"]["memory"]=="512Mi", c["resources"]
assert ch["volumeClaimTemplates"][0]["spec"]["resources"]["requests"]["storage"]=="10Gi", ch["volumeClaimTemplates"]' "default render: ClickHouse limit 2048Mi, volume 10Gi"
# FX14-b, FX14-c (docs/audit.md, docs/install.md): the collector's receiver asks for a bearer token; every Go sender has the token file; the collector writes with
# its own ClickHouse user that the console makes. Default render (bundled ClickHouse, evidence on), and a render with every sender.
out=$evdef check 'c=yaml.safe_load(one("ConfigMap","ambit-otel-collector-*")["data"]["config.yaml"])
assert c["receivers"]["otlp"]["protocols"]["grpc"]["auth"]=={"authenticator":"bearertokenauth"}, c["receivers"]
assert c["extensions"]["bearertokenauth"]=={"filename":"/var/run/ambit/collector-token/token"}, c["extensions"]
assert c["service"]["extensions"]==["health_check","bearertokenauth"], c["service"]["extensions"]
assert c["service"]["telemetry"]["metrics"]["level"]=="detailed", c["service"]["telemetry"]
assert c["exporters"]["clickhouse"]["username"]=="ambit_collector" and c["exporters"]["clickhouse"]["database"]=="otel", c["exporters"]["clickhouse"]
pod=one("Deployment","ambit-otel-collector")["spec"]["template"]["spec"]
tok=[v for v in pod["volumes"] if v["name"]=="collector-token"][0]["secret"]
assert tok=={"secretName":"ambit-otel-collector-token"}, tok  # not optional: the collector starts once the console has made the token
assert {"name":"collector-token","mountPath":"/var/run/ambit/collector-token","readOnly":True} in pod["containers"][0]["volumeMounts"]
env={e["name"]:e for e in pod["containers"][0]["env"]}
assert env["CLICKHOUSE_PASSWORD"]["valueFrom"]["secretKeyRef"]=={"name":"ambit-otel-collector-clickhouse","key":"password"}, env["CLICKHOUSE_PASSWORD"]
assert env["AMBIT_COLLECTOR_CLICKHOUSE_READY"]["valueFrom"]["secretKeyRef"]=={"name":"ambit-otel-collector-clickhouse","key":"ready"}, env["AMBIT_COLLECTOR_CLICKHOUSE_READY"]' "the collector's receiver asks for the token; it writes as ambit_collector, with a password and a gate that are not optional"
out=$evdef check 'p=one("AgentgatewayPolicy","ambit-otel-collector-auth")["spec"]
assert p=={"targetRefs":[{"group":"","kind":"Service","name":"ambit-otel-collector"}],"backend":{"auth":{"secretRef":{"name":"ambit-otel-collector-token","key":"token"}}}}, p
base=yaml.safe_load(one("ConfigMap","ambit-access-log-base")["data"]["spec.yaml"])
o=base["frontend"]["accessLog"]["otlp"]
assert o["backendRef"]=={"name":"ambit-otel-collector","port":4317} and "url" not in o, o  # a url gets no backend policy: the token would not be sent' "the gateways send the token through an AgentgatewayPolicy on the collector Service, and the access log keeps backendRef"
out=$evdef check 'sts=one("StatefulSet","ambit-clickhouse")["spec"]["template"]["spec"]["containers"][0]
env={e["name"]:e for e in sts["env"]}
assert env["CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT"]["value"]=="1", env  # the console makes the collector user with it
assert env["CLICKHOUSE_USER"]["value"]=="ambit"' "bundled ClickHouse: access management for the console's user"
# every ClickHouse password in an env of a workload is required: an unset variable gives a users.xml user an empty password, and a missing Secret must keep the pod from starting
CAP=(--set capture.enabled=true --set evidence.enabled=true)
cap=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml "${CAP[@]}")
out=$cap check 'found=[]
for d in docs:
    if d["kind"] not in ("Deployment","StatefulSet"): continue
    for c in d["spec"]["template"]["spec"].get("containers",[]):
        for e in c.get("env",[]):
            r=(e.get("valueFrom") or {}).get("secretKeyRef")
            if r and (r["name"] in ("ambit-clickhouse","ambit-capture-clickhouse","ambit-otel-collector-clickhouse") or ("CLICKHOUSE" in e["name"] and "PASSWORD" in e["name"])):
                found.append((d["metadata"]["name"],e["name"]))
                assert r.get("optional") is not True, (d["metadata"]["name"],e["name"],r)
names={n for _,n in found}
assert {"CLICKHOUSE_PASSWORD","AMBIT_CAPTURE_CLICKHOUSE_PASSWORD","AMBIT_COLLECTOR_CLICKHOUSE_READY"}<=names, found' "every ClickHouse password variable (the three users) is not optional"
# The server's own config has both reports on; Ambit's file in config.d switches them off and removes the address.
check 'import xml.etree.ElementTree as ET
r=ET.fromstring(one("ConfigMap","ambit-clickhouse-config")["data"]["ambit-low-memory.xml"]).find("send_crash_reports")
assert r is not None and r.findtext("enabled")=="false" and r.findtext("send_logical_errors")=="false" and r.find("endpoint").attrib=={"remove":"1"}, r' "ClickHouse sends no crash reports and no reports of logical errors to its maker"
# every Go sender has the token file: the guard, the controller, the console, ambit-auth and the front of the Hydra pods (an optional Secret volume: no sender waits for the console to start)
snd=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/frontdoor/values.yaml -f test/oauth/values.yaml --set evidence.enabled=true,protection.enabled=true,mcp.enabled=true)
# The Dex route and its policies hold for every Gateway and values set: quick start, extra hosts, the front door,
# GitOps and OAuth values.
gitdex=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml -f test/gitops/values-gitops.yaml --set gitops.github.appID=1) || { echo "FAIL chart: the GitOps values must render"; exit 1; }
for c in out qs ext bothgw snd; do
  dex_check "$c" "${!c}"
done
dex_check gitdex "$gitdex"
out=$snd check 'want={"ambit-guard","ambit-controller","ambit-console","ambit-auth","ambit-hydra"}
got=set()
for d in docs:
    if d["kind"] not in ("Deployment","StatefulSet"): continue
    pod=d["spec"]["template"]["spec"]
    for c in pod["containers"]:
        env={e["name"]:e.get("value") for e in c.get("env",[])}
        if "AMBIT_OTLP_ENDPOINT" not in env: continue
        got.add((d["metadata"]["name"],c["name"]))
        assert env.get("AMBIT_OTEL_TOKEN_FILE")=="/var/run/ambit/collector-token/token", (d["metadata"]["name"],c["name"],env)
        assert {"name":"collector-token","mountPath":"/var/run/ambit/collector-token","readOnly":True} in c.get("volumeMounts",[]), (d["metadata"]["name"],c["name"])
        v=[v for v in pod["volumes"] if v["name"]=="collector-token"]
        assert v and v[0]["secret"]=={"secretName":"ambit-otel-collector-token","optional":True}, (d["metadata"]["name"],v)
assert {n for n,_ in got}==want, (got,want)' "every sender has the token file and an optional token volume"
# the alert for a refused sender
al=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml --set alerts.enabled=true,evidence.enabled=true)
out=$al check 'r=[x for g in one("PrometheusRule","ambit")["spec"]["groups"] for x in g["rules"] if x["alert"]=="AmbitAuditSenderRefused"]
assert len(r)==1 and r[0]["for"]=="15m" and r[0]["labels"]["severity"]=="warning" and "UNAUTHENTICATED" in r[0]["expr"], r' "alert AmbitAuditSenderRefused renders"
out=$al check 'pm=one("PodMonitor","ambit-otel-collector")["spec"]["podMetricsEndpoints"][0]
rc=pm["metricRelabelings"]
assert pm["port"]=="metrics" and rc[0]["targetLabel"]=="__name__" and rc[0]["replacement"].startswith("rpc_server_call_duration") and [x.get("action") for x in rc[1:]]==["labelmap","labeldrop"], pm' "the collector PodMonitor gives rpc.server.call.duration and its status label their underscore names (Prometheus 3 keeps the dots)"
# The controller alert and its PodMonitor exist without evidence too: they read the controller's own reconcile metrics.
alnoev=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml --set alerts.enabled=true,evidence.enabled=false)
out=$alnoev check 'names=[x["alert"] for g in one("PrometheusRule","ambit")["spec"]["groups"] for x in g["rules"]]
assert "AmbitControllerFailing" in names, names
pm=one("PodMonitor","ambit-controller")["spec"]["podMetricsEndpoints"]; assert [e["port"] for e in pm]==["metrics"], pm' "without evidence: AmbitControllerFailing and the ambit-controller PodMonitor render"
# external ClickHouse: no values for the collector keep today's render (the console's user and Secret, no gate); with them the collector uses its own user and Secret
EXT=(--set evidence.enabled=true --set evidence.clickhouse.external.host=ch.example.com --set evidence.clickhouse.external.user=console_user --set evidence.clickhouse.external.passwordSecret=x-console-pw)
ext=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml "${EXT[@]}")
out=$ext check 'c=yaml.safe_load(one("ConfigMap","ambit-otel-collector-*")["data"]["config.yaml"])
assert c["exporters"]["clickhouse"]["username"]=="console_user", c["exporters"]["clickhouse"]
env={e["name"]:e for e in one("Deployment","ambit-otel-collector")["spec"]["template"]["spec"]["containers"][0]["env"]}
assert env["CLICKHOUSE_PASSWORD"]["valueFrom"]["secretKeyRef"]=={"name":"x-console-pw","key":"password"} and "AMBIT_COLLECTOR_CLICKHOUSE_READY" not in env, env
cenv={e["name"] for e in one("Deployment","ambit-console")["spec"]["template"]["spec"]["containers"][0]["env"]}
assert "AMBIT_CLICKHOUSE_COLLECTOR_USER" not in cenv, cenv
assert not [d for d in docs if d["kind"]=="StatefulSet" and d["metadata"]["name"]=="ambit-clickhouse"]' "external ClickHouse without collector values: the collector uses the console's user and Secret, as before"
extc=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml "${EXT[@]}" --set evidence.clickhouse.external.collector.user=ambit_collector --set evidence.clickhouse.external.collector.passwordSecret=x-collector-pw)
out=$extc check 'c=yaml.safe_load(one("ConfigMap","ambit-otel-collector-*")["data"]["config.yaml"])
assert c["exporters"]["clickhouse"]["username"]=="ambit_collector", c["exporters"]["clickhouse"]
env={e["name"]:e for e in one("Deployment","ambit-otel-collector")["spec"]["template"]["spec"]["containers"][0]["env"]}
assert env["CLICKHOUSE_PASSWORD"]["valueFrom"]["secretKeyRef"]=={"name":"x-collector-pw","key":"password"} and "AMBIT_COLLECTOR_CLICKHOUSE_READY" not in env, env
cenv={e["name"]:e.get("value") for e in one("Deployment","ambit-console")["spec"]["template"]["spec"]["containers"][0]["env"]}
assert cenv["AMBIT_CLICKHOUSE_COLLECTOR_USER"]=="ambit_collector" and cenv["AMBIT_CLICKHOUSE_PASSWORD"] is None, cenv  # the console keeps its own user and password' "external ClickHouse with collector.user: the collector uses its own user and Secret; the console keeps its own"
! helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml "${EXT[@]}" --set evidence.clickhouse.external.collector.user=ambit_collector >/dev/null 2>&1 || { echo "FAIL chart: evidence.clickhouse.external.collector.user without collector.passwordSecret must not render"; exit 1; }
msg=$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml "${EXT[@]}" --set evidence.clickhouse.external.collector.passwordSecret=x-collector-pw 2>&1 >/dev/null) && { echo "FAIL chart: evidence.clickhouse.external.collector.passwordSecret without collector.user must not render"; exit 1; }
grep -q "collector.passwordSecret is set without evidence.clickhouse.external.collector.user" <<<"$msg" || { echo "FAIL chart: the error for a collector.passwordSecret without collector.user does not name the fix: $msg"; exit 1; }
evoff=$(helm template ambit charts/ambit -n ambit-system --set evidence.enabled=false) || { echo "FAIL chart: a render with evidence.enabled=false must work"; exit 1; }
[ -z "$(evnames <<<"$evoff")" ] || { echo "FAIL chart: evidence.enabled=false must remove ClickHouse, the collector and the access-log base"; exit 1; }
# Without evidence the gateway's pod log must still not hold the raw MCP session ID: a small policy replaces it by the hash. With
# evidence, ambit-access-log (the controller's) does it, and agentgateway uses only one access-log policy per Gateway.
sl() { helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml "$@"; }
out=$(sl --set evidence.enabled=false) check 'p=one("AgentgatewayPolicy","ambit-session-log")["spec"]
assert p["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"Gateway","name":"ambit"}], p
a=p["frontend"]["accessLog"]["attributes"]
assert a["remove"]==["mcp.session.id","agentgateway.session"] and a["add"]==[{"name":"ambit.session.mcp","expression":"sha256.encode(mcp.sessionId).substring(0, 16)"}] and "otlp" not in p["frontend"]["accessLog"], p' "no evidence: the policy ambit-session-log hashes the MCP session ID in the gateway log"
! grep -q 'name: ambit-session-log' <<<"$(sl --set evidence.enabled=true)" || { echo "FAIL chart: ambit-session-log with evidence.enabled (a second access-log policy)"; exit 1; }
check_qs 'r=one("Role","ambit-controller")["rules"]
def can(g,res,verbs): return any(g in x["apiGroups"] and res in x["resources"] and set(verbs)<=set(x["verbs"]) and not x.get("resourceNames") for x in r)
assert can("","events",["get","list","watch"]), r
assert can("agentgateway.dev","agentgatewaypolicies/status",["get","list","watch"]) and can("agentgateway.dev","agentgatewaymodels/status",["get","list","watch"]), r
assert not [x for x in r if {"pods/exec","pods/portforward"} & set(x["resources"])], r' "controller reads Events and agentgateway status, no pod exec or port-forward"
# Every right of the controller is pinned, so that a change to them is read by a person. Pods: read only, for the proxy
# repair (issue 1265); no logs, exec, attach or delete.
out=$(helm template ambit charts/ambit -n ambit-system) check 'G=["get","list","watch"]; W=G+["create","update","patch","delete"]
A="ambitproject.dev"; AG="agentgateway.dev"
got=[(x["apiGroups"],x["resources"],x["verbs"],x.get("resourceNames")) for x in one("Role","ambit-controller")["rules"]]
want=[([A],["models","servers","accessrules","budgets","modelrouters","connections"],G,None),
 ([A],["models/status","servers/status","accessrules/status","budgets/status","modelrouters/status"],["get","update","patch"],None),
 ([AG],["agentgatewaymodels","agentgatewaybackends","agentgatewaypolicies"],W,None),
 ([AG],["agentgatewaymodels/status","agentgatewaypolicies/status"],G,None),
 ([""],["events"],G,None),
 ([""],["pods"],G,None),
 ([""],["configmaps"],G,None),
 ([""],["configmaps"],["create"],None),
 ([""],["configmaps"],["update","patch"],["ambit-ratelimit-config","ambit-router-config","ambit-access-mode","ambit-agent-stops-ack","ambit-capture-state"]),
 (["gateway.networking.k8s.io"],["httproutes"],G,None),
 ([""],["secrets"],["patch"],["kgateway-xds-cert"]),
 (["coordination.k8s.io"],["leases"],W,None),
 ([""],["events"],["create","patch"],None),
 (["toolhive.stacklok.dev"],["mcpservers"],W,None),
 (["networking.k8s.io"],["networkpolicies"],W,None)]
assert got==want, got
assert not [d for d in docs if d["kind"]=="ClusterRoleBinding" and any(s["name"]=="ambit-controller" for s in d.get("subjects",[]))]
assert [d["roleRef"]["name"] for d in docs if d["kind"]=="RoleBinding" and any(s["name"]=="ambit-controller" for s in d.get("subjects",[]))]==["ambit-controller"]' "the controller's rights: pods read only, and nothing else changed"
audit_warn='access.mode is audit: every signed-in request to a model or MCP tool is allowed'
! grep -qF "$audit_warn" <<<"$(notes)" || { echo "FAIL chart: no audit warning in enforce mode"; exit 1; }
grep -qF "$audit_warn" <<<"$(notes --set access.mode=audit)" || { echo "FAIL chart: NOTES must warn in audit mode"; exit 1; }
# Prompt guard (llm.promptGuard): off renders nothing; each mode renders one AgentgatewayPolicy on the LLM route and the
# access-log field; bad values are refused at render time (values.schema.json and the template).
pg() { helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml "$@"; }
check 'assert not [x for x in docs if x["metadata"]["name"]=="ambit-llm-guard"]
assert not [e for e in one("Deployment","ambit-router")["spec"]["template"]["spec"]["containers"][0]["env"] if e["name"]=="AMBIT_PROMPT_GUARD"]
assert "ambit.promptGuard" not in one("ConfigMap","ambit-access-log-base")["data"]["spec.yaml"]' "prompt guard off by default: no policy, no access-log field"
pgcheck() { local saved=$out; out=$(pg --set llm.promptGuard.enabled=true "${@:3}") || { echo "FAIL chart: render: $2"; exit 1; }; check "$1" "$2"; out=$saved; }
guard='g=one("AgentgatewayPolicy","ambit-llm-guard")["spec"]; r=g["backend"]["ai"]["promptGuard"]["request"]
assert g["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","name":"ambit-llm"}], g
assert "response" not in g["backend"]["ai"]["promptGuard"] and "streaming" not in g["backend"]["ai"]["promptGuard"], g
log=yaml.safe_load(one("ConfigMap","ambit-access-log-base")["data"]["spec.yaml"])["frontend"]["accessLog"]["attributes"]["add"]
assert {"name":"ambit.promptGuard","expression":"guardrails.map(g, g.phase + \":\" + g.guard + \":\" + g.action)"} in log, log
import json
def refusal(m): return {"message":json.dumps({"error":{"code":"prompt_guard","message":m,"type":"permission_error"},"type":"error"},separators=(",",":")),"headers":[{"name":"content-type","value":"application/json"}]}
env=one("Deployment","ambit-router")["spec"]["template"]["spec"]["containers"][0]["env"]
rg=[json.loads(e["value"]) for e in env if e["name"]=="AMBIT_PROMPT_GUARD"]'
pgcheck "$guard"'
assert r==[{"regex":{"action":"Audit","builtins":["CreditCard","Ssn","Email","PhoneNumber"]},"response":refusal("The prompt was refused by the prompt guard of this gateway.")}], r
assert rg==[{"mode":"audit","builtins":["CreditCard","Ssn","Email","PhoneNumber"],"patterns":[],"webhook":{}}], rg' \
  "prompt guard on: audit mode and the four built-ins by default, one policy on ambit-llm, the access-log field, a JSON refusal body, the rules on ambit-router"
pgcheck "$guard"'
assert r==[{"regex":{"action":"Reject","builtins":["Email"],"matches":["(?i)ignore (all )?previous instructions","AKIA[0-9A-Z]{16}","\\d{3}-\\d{4}"]},"response":refusal("No.")}], r
assert rg==[{"mode":"reject","builtins":["Email"],"patterns":["(?i)ignore (all )?previous instructions","AKIA[0-9A-Z]{16}","\\d{3}-\\d{4}"],"webhook":{}}], rg' \
  "prompt guard reject: built-ins, custom patterns (escapes kept) and the message; ambit-router gets the same rules" \
  --set llm.promptGuard.mode=reject --set 'llm.promptGuard.builtins={Email}' --set llm.promptGuard.rejectMessage=No. \
  --set-json 'llm.promptGuard.patterns=["(?i)ignore (all )?previous instructions","AKIA[0-9A-Z]{16}","\\d{3}-\\d{4}"]'
pgcheck "$guard"'
assert r[0]["regex"]["action"]=="Mask" and r[0]["regex"]["matches"]==["secret-[0-9]+"] and "builtins" not in r[0]["regex"], r' \
  "prompt guard mask: patterns only" --set llm.promptGuard.mode=mask --set-json 'llm.promptGuard.builtins=[]' --set-json 'llm.promptGuard.patterns=["secret-[0-9]+"]'
pgcheck "$guard"'
assert r[1]=={"webhook":{"action":"Reject","backendRef":{"name":"guard-hook","namespace":"guards","port":9000},"failureMode":"FailOpen"}}, r
assert rg[0]["webhook"]=={"url":"http://guard-hook.guards.svc:9000/request","failureMode":"FailOpen"}, rg' \
  "prompt guard webhook after the patterns, Reject in mask mode, namespace, port and failure mode; ambit-router calls the same webhook" \
  --set llm.promptGuard.mode=mask --set llm.promptGuard.webhook.service=guard-hook --set llm.promptGuard.webhook.namespace=guards \
  --set llm.promptGuard.webhook.port=9000 --set llm.promptGuard.webhook.failureMode=FailOpen
pgcheck "$guard"'
assert r==[{"webhook":{"action":"Audit","backendRef":{"name":"guard-hook","port":8000},"failureMode":"FailClosed"}}], r
assert rg[0]["webhook"]["url"]=="http://guard-hook.ambit-system.svc:8000/request", rg' \
  "prompt guard webhook only, audit mode: action Audit, the release namespace" --set-json 'llm.promptGuard.builtins=[]' --set llm.promptGuard.webhook.service=guard-hook
long=$(printf 'a%.0s' $(seq 1 1025))
for bad in "--set llm.promptGuard.mode=block" "--set-json llm.promptGuard.builtins=[\"Iban\"]" "--set llm.promptGuard.patterns[0]=$long" \
    "--set llm.promptGuard.pattern=x" "--set llm.promptGuard.webhook.failureMode=Open" "--set llm.promptGuard.webhook.port=0" "--set llm.promptGuard.webhook.service=Guard_Hook" \
    "--set-json llm.promptGuard.builtins=[]" "--set llm.promptGuard.patterns[0]=(?=lookahead)" "--set llm.promptGuard.patterns[0]=a(b"; do
  # shellcheck disable=SC2086
  ! pg --set llm.promptGuard.enabled=true $bad >/dev/null 2>&1 || { echo "FAIL chart: prompt guard values must be refused: $bad"; exit 1; }
done
echo "PASS prompt guard: bad mode, built-in, long or invalid pattern, unknown key, failure mode, port, Service name, and nothing to check are refused"
# Injection guard (protection.injectionGuard, #82): off by default; the guard gets the whole value in AMBIT_INJECTION_GUARD.
ig() { helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set protection.enabled=true "$@"; }
! grep -q AMBIT_INJECTION_GUARD <<<"$(ig)" || { echo "FAIL chart: the injection guard must be off by default"; exit 1; }
! grep -q AMBIT_INJECTION_GUARD <<<"$(ig --set protection.injectionGuard.enabled=false --set protection.injectionGuard.mode=reject)" || { echo "FAIL chart: enabled=false renders the injection guard"; exit 1; }
igv=$(ig --set protection.injectionGuard.enabled=true --set protection.injectionGuard.mode=mask --set 'protection.injectionGuard.disabledBuiltins[0]=role-prefix' \
  --set 'protection.injectionGuard.patterns[0]=(?i)secret handshake' --set protection.injectionGuard.webhook.service=inj-hook --set protection.injectionGuard.webhook.namespace=guards \
  --set protection.injectionGuard.webhook.port=9000 --set protection.injectionGuard.webhook.timeout=500ms --set protection.injectionGuard.webhook.failureMode=FailOpen)
uv run --no-project --with pyyaml python -c "import sys,json,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
d=[x for x in docs if x['kind']=='Deployment' and x['metadata']['name']=='ambit-guard'][0]
v=[e['value'] for e in d['spec']['template']['spec']['containers'][0]['env'] if e['name']=='AMBIT_INJECTION_GUARD'][0]
assert json.loads(v)=={'mode':'mask','builtins':True,'disabledBuiltins':['role-prefix'],'patterns':['(?i)secret handshake'],
  'webhook':{'url':'http://inj-hook.guards.svc:9000/request','timeout':'500ms','failureMode':'FailOpen'}}, v" <<<"$igv" || { echo "FAIL chart: the guard's AMBIT_INJECTION_GUARD value"; exit 1; }
igd=$(ig --set protection.injectionGuard.enabled=true)
grep -q 'AMBIT_INJECTION_GUARD' <<<"$igd" && grep -q 'mode.*audit' <<<"$igd" && grep -q 'builtins.*true' <<<"$igd" || { echo "FAIL chart: injectionGuard.enabled=true must give audit mode with the built-in rules"; exit 1; }
longp=$(printf 'a%.0s' $(seq 1 1025))
# every built-in rule switched off, and nothing else to check: refused (the names come from the schema)
allrules=$(python3 -c "import json;print(' '.join('--set protection.injectionGuard.disabledBuiltins[%d]=%s'%(i,n) for i,n in enumerate(json.load(open('charts/ambit/values.schema.json'))['properties']['protection']['properties']['injectionGuard']['properties']['disabledBuiltins']['items']['enum'])))")
for bad in "--set protection.injectionGuard.mode=block" "--set protection.injectionGuard.disabledBuiltins[0]=no-such-rule" "--set protection.injectionGuard.patterns[0]=$longp" \
    "--set protection.injectionGuard.patterns[0]=(?<=a)b" "--set protection.injectionGuard.patterns[0]=a(b" "--set protection.injectionGuard.builtins=false" \
    "--set protection.injectionGuard.webhook.timeout=soon" "--set protection.injectionGuard.webhook.failureMode=Open" "--set protection.injectionGuard.webhook.port=0" \
    "--set protection.injectionGuard.webhook.service=Guard_Hook" "--set protection.injectionGuard.rules=x" "--set protection.injectionGuard.webhook.timeout=0s" \
    "--set protection.injectionGuard.webhook.timeout=0.0ms" "--set protection.injectionGuard.patterns[0]=^" "--set protection.injectionGuard.patterns[0]=a*" "$allrules"; do
  # shellcheck disable=SC2086
  ! ig --set protection.injectionGuard.enabled=true $bad >/dev/null 2>&1 || { echo "FAIL chart: injection guard values must be refused: $bad"; exit 1; }
done
echo "PASS injection guard: off by default; the value reaches the guard; bad mode, rule name, long or invalid pattern, nothing to check, webhook timeout, failure mode, port and Service name are refused"
# helm upgrade --reuse-values from 0.1.0 (#81): the old release's values replace the chart's defaults, so every key
# added since 0.1.0 is missing. Render every template with the chart's own values.yaml swapped for 0.1.0's.
old=$(mktemp -d); trap 'rm -rf "$old"' EXIT
cp -R charts/ambit "$old/ambit"
git show v0.1.0:charts/ambit/values.yaml >"$old/ambit/values.yaml"
reuse=$(helm template ambit "$old/ambit" -n ambit-system -f deploy/quickstart.yaml --set 'agentgateway.rbac.gatewayNamespaces={ambit-system}' 2>&1) || { echo "FAIL chart: render with the values of 0.1.0 only: $reuse"; exit 1; }
# The values of 0.1.0 have no agentgateway.rbac.gatewayNamespaces: the chart refuses that (#934), so these renders set it.
reuse_agw=$(helm template ambit "$old/ambit" -n ambit-system -f deploy/quickstart.yaml 2>&1) && { echo "FAIL chart: the values of 0.1.0 only have no gatewayNamespaces, which must be refused"; exit 1; }
grep -qF 'agentgateway.rbac.gatewayNamespaces is empty or not set' <<<"$reuse_agw" || { echo "FAIL chart: the refusal for the values of 0.1.0 must name agentgateway.rbac.gatewayNamespaces: $reuse_agw"; exit 1; }
grep -q -- '--users-require-verified-email=true' <<<"$reuse" || { echo "FAIL chart: values of 0.1.0 only must keep users on verified emails"; exit 1; }
grep -q -- '--access-mode=enforce' <<<"$reuse" && grep -q -- '--activation-timeout=120s' <<<"$reuse" && grep -q -- '--activation-settle=3s' <<<"$reuse" || { echo "FAIL chart: values of 0.1.0 only must give enforce and the default timings"; exit 1; }
! grep -q 'access.mode is audit' <<<"$(helm template ambit "$old/ambit" -n ambit-system -f deploy/quickstart.yaml --set 'agentgateway.rbac.gatewayNamespaces={ambit-system}' --show-only templates/NOTES.txt 2>&1)" || { echo "FAIL chart: no audit warning with the values of 0.1.0 only"; exit 1; }
igold=$(helm template ambit "$old/ambit" -n ambit-system -f deploy/quickstart.yaml --set 'agentgateway.rbac.gatewayNamespaces={ambit-system}' --set protection.enabled=true --set protection.injectionGuard.enabled=true 2>&1) || { echo "FAIL chart: injectionGuard.enabled=true with the values of 0.1.0 only: $igold"; exit 1; }
grep -q 'AMBIT_INJECTION_GUARD' <<<"$igold" && grep -q 'mode.*audit' <<<"$igold" || { echo "FAIL chart: the values of 0.1.0 only plus injectionGuard.enabled must give audit mode with the built-in rules"; exit 1; }
# The public front door (frontDoor.*): off by default, and when on, HTTPS only, one host, one route, keys only.
fdv=(-f deploy/quickstart.yaml -f test/frontdoor/values.yaml)
fdt() { helm template ambit charts/ambit -n ambit-system "${fdv[@]}" "$@"; }
dflt=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set limits.enabled=true)
uv run --no-project --with pyyaml python -c "import sys,yaml
d=[x for x in yaml.safe_load_all(sys.stdin) if x and x['kind']=='NetworkPolicy' and x['metadata']['name']=='ambit-ratelimit'][0]
r=d['spec']['ingress']
assert r==[{'from':[{'podSelector':{'matchLabels':{'gateway.networking.k8s.io/gateway-name':'ambit'}}}],'ports':[{'port':8081}]}], r  # no port 8080 rule without the front door, none open to all pods" <<<"$dflt" || { echo "FAIL chart: the ratelimit network policy opens only port 8081, to the gateway pods, without the front door"; exit 1; }
! grep -q '/json: the public front door' <<<"$dflt" || { echo "FAIL chart: the ratelimit Service publishes port 8080 only with the front door"; exit 1; }
# no pipe into grep -q: with pipefail an early match ends the first grep with SIGPIPE, and ! would read that as "no match"
! grep -q 'ambit-public' <<<"$(grep -v 'ambit-public-session-key' <<<"$dflt")" || { echo "FAIL chart: nothing of the front door is rendered by default"; exit 1; }
! grep -q 'ambit.ingress' <<<"$dflt" || { echo "FAIL chart: no ambit.ingress attribute without the front door"; exit 1; }
! grep -q -- '--public-gateway' <<<"$dflt" || { echo "FAIL chart: no controller flag without the front door"; exit 1; }
fd=$(fdt) || { echo "FAIL chart: the front door values must render"; exit 1; }
! fdt --set frontDoor.service.externalTrafficPolicy=local >/dev/null 2>&1 || { echo "FAIL chart: a bad frontDoor.service.externalTrafficPolicy must fail the render"; exit 1; }
[ "$fd" = "$(fdt --set frontDoor.service.externalTrafficPolicy=Local)" ] || { echo "FAIL chart: the default front door render must equal an explicit Local"; exit 1; }
# with_fd runs a command with fd set for it only. A prefix assignment (fd=$x cmd) would put the render in the environment of uv, and one
# environment string may not pass 128 KiB (E2BIG: "Argument list too long"); the front door render is about that size.
with_fd() { local fd=$1; shift; "$@"; }
check_fd() { uv run --no-project --with pyyaml python -c "import sys,yaml,json
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
def one(kind,name): return [x for x in docs if x['kind']==kind and __import__('fnmatch').fnmatch(x['metadata']['name'],name)][0]
$1" <<<"$fd" || { echo "FAIL chart: $2"; exit 1; }; }
check_fd 'g=one("Gateway","ambit-public")["spec"]
l=g["listeners"]
assert len(l)==1 and l[0]["protocol"]=="HTTPS" and l[0]["tls"]["mode"]=="Terminate" and l[0]["hostname"]=="mcp-public.localtest.me", l
assert l[0]["tls"]["certificateRefs"]==[{"name":"ambit-public-tls"}], l
assert l[0]["allowedRoutes"]=={"namespaces":{"from":"Same"},"kinds":[{"group":"gateway.networking.k8s.io","kind":"HTTPRoute"}]}, l
assert g["infrastructure"]["parametersRef"]["name"]=="ambit-public", g' "public Gateway: one HTTPS listener bound to the host, same-namespace HTTPRoutes only, no HTTP listener"
check_fd 'on=[x["metadata"]["name"] for x in docs if x["kind"] in ("HTTPRoute","GRPCRoute","TLSRoute","TCPRoute","UDPRoute") and any(p["name"]=="ambit-public" for p in x["spec"].get("parentRefs",[]))]
assert on==["ambit-mcp-public"], on
r=one("HTTPRoute","ambit-mcp-public")["spec"]
assert r["hostnames"]==["mcp-public.localtest.me"] and len(r["rules"])==1, r
assert r["rules"][0]["matches"]==[{"path":{"type":"Exact","value":"/mcp"}}], r
assert r["rules"][0]["backendRefs"]==[{"group":"agentgateway.dev","kind":"AgentgatewayBackend","name":"ambit-mcp-public"}], r
assert set(r["rules"][0]["filters"][0]["requestHeaderModifier"]["remove"])=={"X-Ambit-User","x-api-key","authorization"}, r  # the 0.8.x public list; see C2
for x in docs:
  if x["kind"]=="HTTPRoute" and x["metadata"]["name"]!="ambit-mcp-public":
    assert all(p["name"]!="ambit-public" for p in x["spec"].get("parentRefs",[])), x["metadata"]["name"]
    assert "mcp-public.localtest.me" not in x["spec"].get("hostnames",[]), x["metadata"]["name"]' "only the route ambit-mcp-public is attached to ambit-public: exact /mcp on the public host; no private route names it"
check_fd 'p=one("AgentgatewayPolicy","ambit-mcp-public-auth")["spec"]
t=p["traffic"]
assert p["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","name":"ambit-mcp-public"}], p
assert "jwtAuthentication" not in t, "no token is accepted on the public route"
assert t["apiKeyAuthentication"]["secretSelector"]["matchLabels"]=={"ambitproject.dev/key":"true","ambitproject.dev/key-mcp":"true"}, t
e=t["authorization"]["policy"]["matchExpressions"]
assert t["authorization"]["action"]=="Require" and len(e)==3 and "sourceRanges" in e[0] and "cidr(r).containsIP(source.address)" in e[0], e
assert e[1]=="!has(apiKey.consoleTest)", e  # a console test key never passes the public front door
assert "has(apiKey.keyId)" in e[2] and "Bearer ambit_" in e[2] and "timestamp(apiKey.until)" in e[2], e' "public route: keys only (no JWT), a valid unexpired MCP key is required"
check_fd 'p=one("AgentgatewayPolicy","ambit-public-limits")["spec"]
assert p["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"Gateway","name":"ambit-public"}], p
g=p["traffic"]["rateLimit"]["global"]
assert g["domain"]=="ambit-public" and g["backendRef"]=={"name":"ambit-ratelimit","port":8081} and g["failureMode"]=="FailOpen", g
assert [d["entries"][0]["name"] for d in g["descriptors"]]==["fd_credential"], g  # the source limit is counted before authentication (below)
assert "x-forwarded" not in json.dumps(g).lower(), g
s=one("AgentgatewayPolicy","ambit-public-source-limit")["spec"]
assert s["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"Gateway","name":"ambit-public"}], s
e=s["traffic"]["extAuth"]
assert s["traffic"]["phase"]=="PreRouting" and set(s["traffic"])=={"phase","extAuth"}, s
assert e["backendRef"]=={"name":"ambit-ratelimit","port":8080} and e["failureMode"]=="FailOpen", e
assert e["http"]["path"]=="\"/json\"" and "string(source.address)" in e["http"]["body"] and "fd_source" in e["http"]["body"] and "\"domain\": \"ambit-public\"" in e["http"]["body"], e
assert e["http"]["allowedRequestHeaders"]==["user-agent"], e  # never the Authorization header: it holds the key of the caller
assert "x-forwarded" not in json.dumps(e).lower(), e
svc=[p["port"] for p in one("Service","ambit-ratelimit")["spec"]["ports"]]
assert svc==[8081,8080], svc  # port 8080 (/json) is published only with the front door
assert p["traffic"]["rateLimit"]["local"]==[{"requests":200,"unit":"Seconds"}], p
c=yaml.safe_load(one("ConfigMap","ambit-ratelimit-front-door")["data"]["front-door.yaml"])
assert c=={"domain":"ambit-public","descriptors":[{"key":"fd_credential","rate_limit":{"unit":"minute","requests_per_unit":600}},{"key":"fd_bucket","value":"mcp","descriptors":[{"key":"fd_source","rate_limit":{"unit":"minute","requests_per_unit":120}}]}]}, c
assert e["http"]["body"].count("\"fd_bucket\", \"value\": \"mcp\"}")==1 and "request." not in e["http"]["body"], e  # without OAuth every request is in the mcp bucket
v=one("Deployment","ambit-ratelimit")["spec"]["template"]["spec"]["volumes"][0]
assert [s["configMap"]["name"] for s in v["projected"]["sources"]]==["ambit-ratelimit-config","ambit-ratelimit-front-door"], v
ing=one("NetworkPolicy","ambit-ratelimit")["spec"]["ingress"]
n=ing[0]["from"]
assert {"podSelector":{"matchLabels":{"gateway.networking.k8s.io/gateway-name":"ambit-public"}}} in n, n
# port 8080 (/json, no authentication) is for the public gateway pods only, never for every pod (#417)
assert ing[0]["from"]==[{"podSelector":{"matchLabels":{"gateway.networking.k8s.io/gateway-name":"ambit"}}},{"podSelector":{"matchLabels":{"gateway.networking.k8s.io/gateway-name":"ambit-public"}}}], ing  # port 8081: both gateways
assert ing[0]["ports"]==[{"port":8081}] and ing[1]=={"from":[{"podSelector":{"matchLabels":{"gateway.networking.k8s.io/gateway-name":"ambit-public"}}}],"ports":[{"port":8080}]} and len(ing)==2, ing
assert all("from" in r for r in ing), ing' "limits: per key (after authentication) and per source address (before authentication, every request) shared through the ratelimit service, plus a per-pod limit; the ratelimit service admits the public gateway pods"
check_fd 'v=one("ValidatingAdmissionPolicy","ambit-public-routes")["spec"]
assert v["failurePolicy"]=="Fail" and set(v["matchConstraints"]["resourceRules"][0]["resources"])=={"httproutes","grpcroutes","tlsroutes","tcproutes","udproutes"}, v
e=v["validations"][0]["expression"]
for part in ["ambit-mcp-public","mcp-public.localtest.me","size(object.spec.rules) == 1","path.type == \"Exact\"","path.value == \"/mcp\"","backendRefs[0].name == \"ambit-mcp-public\"","size(object.spec.parentRefs) == 1"]: assert part in e, (part, e)
b=one("ValidatingAdmissionPolicyBinding","ambit-public-routes")["spec"]
assert b["policyName"]=="ambit-public-routes" and b["validationActions"]==["Deny"], b' "admission policy: no other route may name the public Gateway"
check_fd 'a=one("AgentgatewayParameters","ambit-public")["spec"]["service"]["spec"]
assert a["type"]=="ClusterIP" and "externalTrafficPolicy" not in a, a
c=one("Deployment","ambit-controller")["spec"]["template"]["spec"]["containers"][0]["command"]
assert "--public-gateway=ambit-public" in c, c
s=yaml.safe_load(one("ConfigMap","ambit-access-log-base")["data"]["spec.yaml"])["frontend"]["accessLog"]["attributes"]["add"]
assert {"name":"ambit.ingress","expression":"\"private\""} in s, s
# Nothing rendered by the chart is a load balancer except through the gateways Parameters; no Service names the public gateway.
assert all(x["spec"].get("type","ClusterIP")=="ClusterIP" for x in docs if x["kind"]=="Service"), [x["metadata"]["name"] for x in docs if x["kind"]=="Service" and x["spec"].get("type","ClusterIP")!="ClusterIP"]
# The only policies aimed at the public Gateway or its route are the chart'"'"'s six; the controller adds its access-log and offboarding policies.
t=sorted(x["metadata"]["name"] for x in docs if x["kind"]=="AgentgatewayPolicy" and any(r["kind"] in ("Gateway","HTTPRoute") and r["name"] in ("ambit-public","ambit-mcp-public") for r in x["spec"].get("targetRefs",[])))
assert t==["ambit-mcp-public-auth","ambit-mcp-unknown-names","ambit-mcp-version","ambit-public-limits","ambit-public-source-limit","ambit-route-headers"], t
u=one("AgentgatewayPolicy","ambit-mcp-unknown-names")["spec"]["targetRefs"]
assert [r["name"] for r in u]==["ambit-mcp","ambit-mcp-public"], u
v=one("AgentgatewayPolicy","ambit-mcp-version")["spec"]["targetRefs"]
assert v==u, v' "public gateway: ClusterIP in the test values, controller flag, ambit.ingress in the access-log base, only six chart policies target it, the unknown-name and version policies on both MCP routes, on the whole route"
check_fd 'g=one("AgentgatewayPolicy","ambit-mcp-guard")["spec"]["targetRefs"]
assert [t["name"] for t in g]==["ambit-mcp","ambit-mcp-public"], g
n=one("NetworkPolicy","ambit-mcp-servers-front-door")["spec"]
assert n["podSelector"]["matchLabels"]=={"toolhive":"true","ambitproject.dev/front-door":"true"}, n
assert n["ingress"]==[{"from":[{"podSelector":{"matchLabels":{"gateway.networking.k8s.io/gateway-name":"ambit-public"}}}],"ports":[{"port":8080}]}], n
base=one("NetworkPolicy","ambit-mcp-servers")["spec"]["ingress"]
assert not any("ambit-public" in json.dumps(i) for i in base), base
b=one("NetworkPolicy","ambit-console-broker")["spec"]["ingress"]
assert not any("ambit-public" in json.dumps(i) for i in b), b
gd=one("NetworkPolicy","ambit-guard")["spec"]["ingress"][0]["from"]
assert {"podSelector":{"matchLabels":{"gateway.networking.k8s.io/gateway-name":"ambit-public"}}} in gd, gd' "public gateway: the guard covers the public backend; only front-door server pods and the guard admit the public gateway pods; the token broker does not"
check_fd 'n=one("NetworkPolicy","ambit-otel-collector")["spec"]["ingress"][0]["from"][0]["podSelector"]["matchExpressions"][0]["values"]
assert n==["ambit","ambit-public"], n' "front door: the public gateway may send its access log to the collector"
# The load balancer defaults of the real thing (type LoadBalancer): the client address is kept and the source ranges are passed on.
lb=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml -f test/frontdoor/values.yaml --set frontDoor.service.type=LoadBalancer --set 'frontDoor.service.loadBalancerSourceRanges={203.0.113.0/24}' --set 'frontDoor.service.annotations.service\.beta\.kubernetes\.io/aws-load-balancer-type=nlb')
with_fd "$lb" check_fd 'a=one("AgentgatewayParameters","ambit-public")["spec"]["service"]
assert a["spec"]["type"]=="LoadBalancer" and a["spec"]["externalTrafficPolicy"]=="Local" and a["spec"]["loadBalancerSourceRanges"]==["203.0.113.0/24"], a
assert a["metadata"]["annotations"]=={"service.beta.kubernetes.io/aws-load-balancer-type":"nlb"}, a' "LoadBalancer: externalTrafficPolicy Local, source ranges and annotations reach the Service"
pp=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml -f test/frontdoor/values.yaml --set frontDoor.clientAddress=proxyProtocol)
with_fd "$pp" check_fd 'p=one("AgentgatewayPolicy","ambit-public-proxy-protocol")["spec"]
assert p["frontend"]["proxyProtocol"]=={"mode":"Strict","version":"All"}, p
e=one("AgentgatewayPolicy","ambit-public-source-limit")["spec"]["traffic"]["extAuth"]["http"]
assert "string(source.address)" in e["body"], e' "clientAddress proxyProtocol: the Gateway requires the PROXY protocol"
# evidence.retention: the console and the collector read one rule. null, "" and 0 keep everything (the console removes no raw record
# and no Usage or Sessions row, the collector sets no TTL); any other value reaches both as written.
RW=$(mktemp)
for pair in "null:0" '"":0' "0:0" "720h:720h" "8760h:8760h"; do
  v=${pair%:*}; want=${pair##*:}
  printf 'evidence: { enabled: true, retention: %s }\n' "$v" > "$RW"
  r=$(fdt -f "$RW")
  [[ $(grep -c "name: AMBIT_EVIDENCE_RETENTION, value: \"$want\"" <<<"$r") -ge 1 && $(grep -c "name: AMBIT_EVIDENCE_RETENTION" <<<"$r") == $(grep -c "name: AMBIT_EVIDENCE_RETENTION, value: \"$want\"" <<<"$r") ]] \
    || { echo "FAIL chart: evidence.retention $v must give the console \"$want\""; exit 1; }
  grep -q "^        ttl: $want\$" <<<"$r" || { echo "FAIL chart: evidence.retention $v must give the collector ttl $want"; exit 1; }
done
rm -f "$RW"
# Refusals: each message names the value.
refuse() { local why=$1; shift; ! ${RT:-fdt} "$@" >/dev/null 2>"$W2" || { echo "FAIL chart: $why must be refused"; exit 1; }; grep -q "$MSG" "$W2" || { echo "FAIL chart: $why: wrong message: $(head -c 300 "$W2")"; exit 1; }; }
W2=$(mktemp)
MSG='frontDoor.host' refuse "no host" --set frontDoor.host=
MSG='certificateSecret' refuse "no certificate" --set frontDoor.tls.certificateSecret=
MSG='also a private host name' refuse "the console's host name" --set frontDoor.host=console.localtest.me
MSG='also a private host name' refuse "the MCP host name" --set frontDoor.host=mcp.localtest.me
MSG='limits.enabled' refuse "no shared limits" --set limits.enabled=false
MSG='protection.enabled' refuse "no guard" --set protection.enabled=false
MSG='evidence.enabled' refuse "no audit" --set evidence.enabled=false
MSG='apiKeys.enabled' refuse "no API keys" --set apiKeys.enabled=false
MSG='mcp.enabled' refuse "no MCP" --set mcp.enabled=false
MSG='clientAddress' refuse "trusting X-Forwarded-For" --set frontDoor.clientAddress=xForwardedFor
MSG='NodePort' refuse "the PROXY protocol on a node port" --set frontDoor.clientAddress=proxyProtocol --set frontDoor.service.type=NodePort
MSG='failureMode' refuse "a bad failure mode" --set frontDoor.rateLimit.failureMode=Maybe
MSG='perSourcePerMinute' refuse "a zero limit" --set frontDoor.rateLimit.perSourcePerMinute=0
# OAuth sign-in (oauth.*): Hydra and its network. Off by default; when on, the routes are exact, no Secret is rendered,
# and every refusal names its value.
oav=("${fdv[@]}" -f test/oauth/values.yaml)
oat() { helm template ambit charts/ambit -n ambit-system "${oav[@]}" "$@"; }
RT=oat  # refuse() below renders with the OAuth values
uv run --no-project --with pyyaml python -c "import sys,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
bad=[(d['kind'],d['metadata']['name']) for d in docs if d['kind']!='ValidatingAdmissionPolicy' and any(x in d['metadata']['name'] for x in ('ambit-hydra','ambit-auth'))]
g=[l['name'] for d in docs if d['kind']=='Gateway' and d['metadata']['name']=='ambit-public' for l in d['spec']['listeners']]
assert not bad and g==['https'], (bad,g)
c=[d for d in docs if d['kind']=='Deployment' and d['metadata']['name']=='ambit-console'][0]['spec']['template']['spec']
assert 'hydra-admin' not in yaml.safe_dump(c), 'the console has no Hydra token without OAuth'" <<<"$fd" || { echo "FAIL chart: nothing of OAuth is rendered by default"; exit 1; }
oa=$(oat) || { echo "FAIL chart: the OAuth values must render"; exit 1; }
for c in fd oa; do
  dex_check "$c" "${!c}"
done
! grep -q AGW_UNSAFE_ADMIN_BIND_ADDRESS <<<"$oa" || { echo "FAIL chart: AGW_UNSAFE_ADMIN_BIND_ADDRESS must stay unset (OAuth render)"; exit 1; }
! grep -q AGW_XDS_AUTH <<<"$oa" || { echo "FAIL chart: AGW_XDS_AUTH must stay unset (OAuth render)"; exit 1; }
check_oa() { uv run --no-project --with pyyaml python -c "import sys,yaml,json
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
def one(kind,name): return [x for x in docs if x['kind']==kind and __import__('fnmatch').fnmatch(x['metadata']['name'],name)][0]
$1" <<<"$oa" || { echo "FAIL chart: $2"; exit 1; }; }
# #907: the policies of Dex and Hydra select the agentgateway controller by the name label of the subchart, also with
# agentgateway.nameOverride (the controller's pod has another name label then). The pod template of the subchart's Deployment is the truth.
for ov in "" "agw" "agw-"; do
  o=$(oat ${ov:+--set agentgateway.nameOverride=$ov} --set dex.enabled=true) || { echo "FAIL chart: render with nameOverride '$ov'"; exit 1; }
  uv run --no-project --with pyyaml python -c "import sys,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
pod=[d for d in docs if d['kind']=='Deployment' and d['spec']['template']['metadata']['labels'].get('agentgateway')=='agentgateway']
assert len(pod)==1, [d['metadata']['name'] for d in pod]
labels=pod[0]['spec']['template']['metadata']['labels']
def sel(s): return all(labels.get(k)==v for k,v in s.get('matchLabels',{}).items()) and not s.get('matchExpressions')
for name,port in (('ambit-dex',5556),('ambit-hydra',4444),('ambit-agentgateway-controller',9978)):
    p=[d for d in docs if d['kind']=='NetworkPolicy' and d['metadata']['name']==name][0]
    if name=='ambit-agentgateway-controller': assert sel(p['spec']['podSelector']), (name,labels); continue
    ok=[i for i in p['spec']['ingress'] if {'port':port} in i['ports'] and any(sel(f['podSelector']) for f in i['from'])]
    assert ok, (name,'does not admit the agentgateway controller pod',labels)
" <<<"$o" || { echo "FAIL chart: with agentgateway.nameOverride='$ov' the network policies of Dex and Hydra must admit the controller pod"; exit 1; }
done
# Every workload that sends records (AMBIT_OTLP_ENDPOINT) and every Gateway is admitted by the collector's NetworkPolicy: a new sender
# that is not in its list would have its records dropped on a cluster that enforces NetworkPolicy.
check_oa 'n=one("NetworkPolicy","ambit-otel-collector")["spec"]["ingress"][0]["from"]
gw=set(n[0]["podSelector"]["matchExpressions"][0]["values"]); names=set(n[1]["podSelector"]["matchExpressions"][0]["values"])
senders=[d for d in docs if d["kind"]=="Deployment" and any(e.get("name")=="AMBIT_OTLP_ENDPOINT" for c in d["spec"]["template"]["spec"]["containers"] for e in c.get("env",[]))]
assert {d["metadata"]["name"] for d in senders}>={"ambit-guard","ambit-controller","ambit-console","ambit-auth"}, [d["metadata"]["name"] for d in senders]
# the front of Hydra'"'"'s pods (container hydra-public) records its refusals too
senders+=[d for d in docs if d["kind"]=="StatefulSet" and any(e.get("name")=="AMBIT_OTLP_ENDPOINT" for c in d["spec"]["template"]["spec"]["containers"] for e in c.get("env",[]))]
assert "ambit-hydra" in {d["metadata"]["name"] for d in senders}, [d["metadata"]["name"] for d in senders]
for d in senders:
    l=d["spec"]["template"]["metadata"]["labels"]["app.kubernetes.io/name"]
    assert l in names, (d["metadata"]["name"], l, names)
gateways={d["metadata"]["name"] for d in docs if d["kind"]=="Gateway"}
assert gateways<=gw and gw<=gateways, (gateways, gw)' "the collector's NetworkPolicy admits every workload that sends records and every Gateway"
check_oa 'l=one("Gateway","ambit-public")["spec"]["listeners"]
assert [(x["name"],x["hostname"],x["protocol"]) for x in l]==[("https","mcp-public.localtest.me","HTTPS"),("https-auth","auth.localtest.me","HTTPS")], l
assert all(x["tls"]["mode"]=="Terminate" and x["tls"]["certificateRefs"]==[{"name":"ambit-public-tls"}] for x in l), l' "public Gateway: a second HTTPS listener for the sign-in host, same certificate, no HTTP listener"
check_oa 'on=sorted(x["metadata"]["name"] for x in docs if x["kind"] in ("HTTPRoute","GRPCRoute","TLSRoute","TCPRoute","UDPRoute") and any(p["name"]=="ambit-public" for p in x["spec"].get("parentRefs",[])))
assert on==["ambit-auth-app","ambit-auth-hydra","ambit-mcp-public"], on
r=one("HTTPRoute","ambit-auth-hydra")["spec"]
assert r["parentRefs"]==[{"name":"ambit-public","sectionName":"https-auth"}] and r["hostnames"]==["auth.localtest.me"], r
assert len(r["rules"])==1, r
m=sorted((x["method"],x["path"]["type"],x["path"]["value"]) for x in r["rules"][0]["matches"])
assert m==[("GET","Exact","/.well-known/jwks.json"),("POST","Exact","/oauth2/revoke"),("POST","Exact","/oauth2/token")], m
assert r["rules"][0]["backendRefs"]==[{"name":"ambit-hydra-public","port":4444}], r
# Hydra'"'"'s registration, discovery, userinfo, admin and health paths have no route.
backends=[b["name"] for x in docs if x["kind"]=="HTTPRoute" for ru in x["spec"]["rules"] for b in ru.get("backendRefs",[])]
assert "ambit-hydra-admin" not in backends, backends' "exact routes to Hydra: token, revoke and JWKS only; the admin Service has no route"
check_oa 'v=one("ValidatingAdmissionPolicy","ambit-public-routes")["spec"]["validations"][0]["expression"]
assert "ambit-auth-hydra" in v and "/oauth2/token" in v and "ambit-hydra-public" in v, v' "the route policy admits the Hydra route as the chart writes it, and no other"
check_oa 's=one("StatefulSet","ambit-hydra")["spec"]; p=s["template"]["spec"]
assert s["podManagementPolicy"]=="OrderedReady" and s["replicas"]==2, s
assert [c["name"] for c in p["initContainers"]]==["check-database","migrate"] and [c["name"] for c in p["containers"]]==["hydra","hydra-public","hydra-keys","hydra-admin"]
for c in p["initContainers"]+p["containers"]:
  assert c["securityContext"]=={"allowPrivilegeEscalation":False,"readOnlyRootFilesystem":True,"capabilities":{"drop":["ALL"]}}, c["name"]
  if "hydra" in c["image"]: assert "@sha256:" in c["image"], c["image"]
assert p["securityContext"]["runAsNonRoot"] is True and p["automountServiceAccountToken"] is False, p["securityContext"]
# The front container of Hydra checks /oauth2/auth with the same MCP URL as ambit-auth (#908).
ar=[e["value"] for c in one("Deployment","ambit-auth")["spec"]["template"]["spec"]["containers"] for e in c.get("env",[]) if e["name"]=="AMBIT_AUTH_RESOURCE"]; assert len(ar)==1 and ar[0].startswith("https://") and ar[0].endswith("/mcp"), ar
ar=ar[0]
# The DSN and the system secret come from Secrets only, never as a value (the proxy reads only its namespace).
for c in p["initContainers"]+p["containers"]:
  for e in c.get("env",[]): assert ("valueFrom" in e and "secretKeyRef" in e["valueFrom"] and "value" not in e) or (c["name"]=="hydra-admin" and e=={"name":"AMBIT_NAMESPACE","valueFrom":{"fieldRef":{"fieldPath":"metadata.namespace"}}}) or (c["name"]=="hydra-public" and e in ({"name":"AMBIT_OTLP_ENDPOINT","value":"ambit-otel-collector:4317"},{"name":"AMBIT_OTEL_TOKEN_FILE","value":"/var/run/ambit/collector-token/token"},{"name":"AMBIT_AUTH_RESOURCE","value":ar})) or (c["name"]=="hydra" and e in ({"name":"SERVE_PUBLIC_HOST","value":"127.0.0.1"},{"name":"SERVE_PUBLIC_PORT","value":"4443"},{"name":"SQA_OPT_OUT","value":"true"})), (c["name"],e)
hy=[c for c in p["containers"] if c["name"]=="hydra"][0]
assert {e["name"] for e in hy["env"]}=={"DSN","SECRETS_SYSTEM","SERVE_PUBLIC_HOST","SERVE_PUBLIC_PORT","SQA_OPT_OUT"}, hy["env"]
assert [c for c in p["containers"] if c["name"]=="hydra-keys"][0]["readinessProbe"]["httpGet"]["path"]=="/readyz"' "Hydra pods start one at a time, check the database first, migrate, run read-only and non-root, and take every secret from a Secret"
check_oa 'import json
cm=one("ConfigMap","ambit-hydra")["data"]["hydra.yml"]; c=yaml.safe_load(cm)
low=cm.lower()
assert "dsn" not in low and "secrets" not in low and "password" not in low, "the config holds no secret"
assert c["strategies"]["access_token"]=="jwt" and c["ttl"]["access_token"]=="15m" and c["ttl"]["auth_code"]=="1m" and c["ttl"]["refresh_token"]=="720h", c["ttl"]
assert c["oauth2"]["pkce"]=={"enforced":True,"enforced_for_public_clients":True}, c["oauth2"]
assert c["oidc"]["dynamic_client_registration"]=={"enabled":False}, c["oidc"]
assert c["webfinger"]["jwks"]["broadcast_keys"]==["hydra.jwt.access-token"], c["webfinger"]
assert c["urls"]["self"]["issuer"]=="https://auth.localtest.me" and c["urls"]["login"]=="https://auth.localtest.me/login", c["urls"]
assert c["log"]["leak_sensitive_values"] is False and c["oauth2"]["expose_internal_errors"] is False
# a changed config rolls the pods
assert len(one("StatefulSet","ambit-hydra")["spec"]["template"]["metadata"]["annotations"]["checksum/config"])==64' "Hydra's configuration: 15-minute JWT tokens, PKCE for everyone, no dynamic registration, one published key set, no secret in it"
# The sign-in server must always ask for PKCE: the two settings are written in the template as true, not taken from a value,
# and Hydra reads them only from that file.
[[ $(grep -rho '"pkce" (dict[^)]*)' charts/ambit/templates) == '"pkce" (dict "enforced" true "enforced_for_public_clients" true)' ]] ||
  { echo "FAIL chart: the sign-in server must always ask for PKCE: the template must set both settings to true, not from a value"; exit 1; }
check_oa 'h=[c for c in one("StatefulSet","ambit-hydra")["spec"]["template"]["spec"]["containers"] if c["name"]=="hydra"][0]
assert h["args"]==["serve","all","--config","/etc/hydra/hydra.yml"] and "envFrom" not in h, h' "the sign-in server must always ask for PKCE: Hydra takes its settings from hydra.yml only"
sec_off=$(sed -n '/^kind: Secret$/,/^---/p' <<<"$fd" | grep -c '^  name:' || true)
sec_on=$(sed -n '/^kind: Secret$/,/^---/p' <<<"$oa" | grep -c '^  name:' || true)
[[ "$sec_off" == "$sec_on" ]] || { echo "FAIL chart: OAuth must render no Secret (the chart holds no key, password or DSN): $sec_off before, $sec_on after"; exit 1; }
check_oa 'for n in ("ambit-hydra-public","ambit-hydra-admin"):
  s=one("Service",n)["spec"]; assert s.get("type","ClusterIP")=="ClusterIP" and len(s["ports"])==1, s
n=one("NetworkPolicy","ambit-hydra")["spec"]
assert n["policyTypes"]==["Ingress"] and n["podSelector"]=={"matchLabels":{"app.kubernetes.io/name":"ambit-hydra"}}, n
pub=[i for i in n["ingress"] if i["ports"]==[{"port":4444}]][0]; adm=[i for i in n["ingress"] if i["ports"]==[{"port":4445}]][0]
assert sorted(list(f["podSelector"]["matchLabels"].values())[0] for f in pub["from"])==["agentgateway","ambit-auth","ambit-console","ambit-public"], pub
assert sorted(list(f["podSelector"]["matchLabels"].values())[0] for f in adm["from"])==["ambit-auth","ambit-console"], adm
assert len(n["ingress"])==2, n
pdb=one("PodDisruptionBudget","ambit-hydra")["spec"]; assert pdb["minAvailable"]==1' "Hydra: ClusterIP Services, the admin port only for ambit-auth and the console, the public port only for the public Gateway, the controller, ambit-auth and the console (the public key list)"
check_oa 'p=one("StatefulSet","ambit-hydra")["spec"]["template"]["spec"]; cs={c["name"]:c for c in p["containers"]}
c=yaml.safe_load(one("ConfigMap","ambit-hydra")["data"]["hydra.yml"])
assert c["serve"]["admin"]=={"host":"127.0.0.1","port":4446} and c["serve"]["public"]=={"port":4444}, c["serve"]
# the public API moves to the loopback address by the pod template (not the ConfigMap, which a pod of the old revision reads too)
assert {"name":"SERVE_PUBLIC_HOST","value":"127.0.0.1"} in cs["hydra"]["env"] and {"name":"SERVE_PUBLIC_PORT","value":"4443"} in cs["hydra"]["env"], cs["hydra"]["env"]
# Hydra has no port of the pod and no readiness probe (the kubelet reaches the pod address only); the front is in front of it.
# #900: its liveness goes through the front (port 4444, path /health/alive): a Hydra that hangs is restarted after 6 failed probes
# 10 s apart (3 s timeout); the startup probe gives a slow start 2 minutes (60 probes, 2 s apart) before the liveness probe begins.
assert "ports" not in cs["hydra"] and "readinessProbe" not in cs["hydra"], cs["hydra"]
assert cs["hydra"]["livenessProbe"]=={"httpGet":{"path":"/health/alive","port":4444},"periodSeconds":10,"timeoutSeconds":3,"failureThreshold":6}, cs["hydra"].get("livenessProbe")
assert cs["hydra"]["startupProbe"]=={"httpGet":{"path":"/health/alive","port":4444},"periodSeconds":2,"timeoutSeconds":3,"failureThreshold":60}, cs["hydra"].get("startupProbe")
assert all("livenessProbe" not in c for n,c in cs.items() if n=="hydra-public"), "the front has none"
f=cs["hydra-public"]; assert f["command"]==["/ambit-auth","hydra-public-front","--listen=:4444","--public=http://127.0.0.1:4443"] and f["ports"]==[{"name":"public","containerPort":4444}], f
assert f["readinessProbe"]["httpGet"]=={"path":"/health/ready","port":"public"} and f["lifecycle"]["preStop"]["sleep"]["seconds"]==5, f
assert f["securityContext"]["readOnlyRootFilesystem"] is True and [m["name"] for m in f.get("volumeMounts",[])] in ([],["collector-token"]), f  # no service account token, no secret, no CA: only the bearer token of the collector (an optional Secret volume, with evidence)
assert {"name":"AMBIT_OTLP_ENDPOINT","value":"ambit-otel-collector:4317"} in f["env"], f  # quickstart has evidence on
assert one("Service","ambit-hydra-public")["spec"]["ports"]==[{"name":"public","port":4444,"targetPort":"public"}]
assert one("StatefulSet","ambit-hydra")["spec"]["updateStrategy"]=={"type":"RollingUpdate"} and one("StatefulSet","ambit-hydra")["spec"]["podManagementPolicy"]=="OrderedReady"
assert "--admin=http://127.0.0.1:4446" in cs["hydra-keys"]["command"], cs["hydra-keys"]["command"]
a=cs["hydra-admin"]; assert a["command"]==["/ambit-auth","hydra-admin-proxy","--listen=:4445","--admin=http://127.0.0.1:4446"] and a["ports"]==[{"name":"admin","containerPort":4445}], a
# Only the proxy has a token for the API server (TokenReview); Hydra and hydra-keys have none.
api="/var/run/secrets/kubernetes.io/serviceaccount"
assert a["volumeMounts"]==[{"name":"kube-api","mountPath":api,"readOnly":True}], a["volumeMounts"]
assert not any(m["mountPath"]==api or m["name"]=="kube-api" for n in ("hydra","hydra-keys") for m in cs[n].get("volumeMounts",[])), cs
kv=[v for v in p["volumes"] if v["name"]=="kube-api"][0]["projected"]["sources"]
assert "audience" not in kv[0]["serviceAccountToken"] and kv[1]["configMap"]["name"]=="kube-root-ca.crt", kv
assert one("Service","ambit-hydra-admin")["spec"]["ports"]==[{"name":"admin","port":4445,"targetPort":"admin"}]
subj=one("ClusterRoleBinding","ambit-system-ambit-console-tokenreview")["subjects"]
assert sorted(x["name"] for x in subj)==["ambit-console","ambit-hydra"] and all(x["namespace"]=="ambit-system" for x in subj), subj
# The two callers send a token for the proxy (audience ambit-hydra-admin), read from a projected volume.
for d in ("ambit-auth","ambit-console"):
  t=one("Deployment",d)["spec"]["template"]["spec"]; k=[x for x in t["containers"] if x["name"] in ("ambit-auth","console")][0]
  env={e["name"]:e.get("value") for e in k["env"]}
  f=env["AMBIT_AUTH_HYDRA_ADMIN_TOKEN_FILE" if d=="ambit-auth" else "AMBIT_HYDRA_ADMIN_TOKEN_FILE"]
  assert f=="/var/run/ambit/hydra-admin/token", (d,f)
  assert {"name":"hydra-admin-token","mountPath":"/var/run/ambit/hydra-admin","readOnly":True} in k["volumeMounts"], d
  v=[x for x in t["volumes"] if x["name"]=="hydra-admin-token"][0]["projected"]["sources"]
  assert v==[{"serviceAccountToken":{"audience":"ambit-hydra-admin","expirationSeconds":3600,"path":"token"}}], (d,v)' "Hydra's admin API: on loopback only, reached through the proxy hydra-admin (the Service and the network policy stay on port 4445), which alone may check tokens; ambit-auth and the console send a token with the audience ambit-hydra-admin"
check_oa 'r=one("HTTPRoute","ambit-auth-app")["spec"]
assert r["parentRefs"]==[{"name":"ambit-public","sectionName":"https-auth"}] and r["hostnames"]==["auth.localtest.me"] and len(r["rules"])==1, r
m=sorted((x["method"],x["path"]["type"],x["path"]["value"]) for x in r["rules"][0]["matches"])
assert m==[("GET","Exact","/.well-known/oauth-authorization-server"),("GET","Exact","/callback"),("GET","Exact","/consent"),("GET","Exact","/error"),("GET","Exact","/login"),("GET","Exact","/oauth2/auth"),("POST","Exact","/consent"),("POST","Exact","/register")], m
assert r["rules"][0]["backendRefs"]==[{"name":"ambit-auth","port":8080}], r
# the two routes do not overlap: /oauth2/token, /oauth2/revoke and the key list are Hydra'"'"'s only
assert not any(x["path"]["value"] in ("/oauth2/token","/oauth2/revoke","/.well-known/jwks.json") for x in r["rules"][0]["matches"])
p=one("AgentgatewayPolicy","ambit-auth-public-headers")["spec"]
assert p["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","name":"ambit-auth-app"},{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","name":"ambit-auth-hydra"}], p
t=p["traffic"]["transformation"]["request"]
assert t["set"]==[{"name":"x-ambit-client-address","value":"string(source.address)"}] and set(t["remove"])=={"x-forwarded-for","x-real-ip","forwarded","baggage"}, t
v=one("ValidatingAdmissionPolicy","ambit-public-routes")["spec"]["validations"][0]["expression"]
assert "ambit-auth-app" in v and "GET /login" in v, v' "ambit-auth: exact pages on the sign-in host, the Gateway writes the client address and removes forwarded headers, the route policy admits only this route"
check_oa 'd=one("Deployment","ambit-auth")["spec"]; p=d["template"]["spec"]
assert d["replicas"]==2 and p["securityContext"]["runAsNonRoot"] is True, d
c=p["containers"][0]; assert c["command"]==["/ambit-auth","serve"] and c["securityContext"]["readOnlyRootFilesystem"] is True, c
env={e["name"]:e for e in c["env"]}
for n in ("AMBIT_AUTH_IDP_CLIENT_SECRET","AMBIT_AUTH_COOKIE_SECRET"): assert "secretKeyRef" in env[n]["valueFrom"] and "value" not in env[n], n
assert env["AMBIT_AUTH_PUBLIC_URL"]["value"]=="https://auth.localtest.me" and env["AMBIT_AUTH_RESOURCE"]["value"]=="https://mcp-public.localtest.me/mcp", env
assert env["AMBIT_AUTH_REGISTRATION_HOSTS"]["value"]=="chatgpt.com,claude.ai" and env["AMBIT_AUTH_MAX_CLIENTS"]["value"]=="500" and env["AMBIT_AUTH_REGISTER_PER_HOUR"]["value"]=="10", env
assert env["AMBIT_AUTH_VALKEY_ADDRESS"]["value"]=="ambit-valkey:6379" and "AMBIT_AUTH_VALKEY_TLS" not in env, env
pr=p["volumes"][0]["projected"]["sources"][0]["serviceAccountToken"]; assert pr["audience"]=="ambit-console", pr
role=one("Role","ambit-auth")["rules"]
assert role==[{"apiGroups":[""],"resources":["configmaps"],"resourceNames":["ambit-offboarded","ambit-agent-stops","ambit-oauth-rotation"],"verbs":["get"]}], role
n=one("NetworkPolicy","ambit-auth")["spec"]["ingress"]
assert n[0]["ports"]==[{"port":8080}] and n[0]["from"][0]["podSelector"]["matchLabels"]=={"gateway.networking.k8s.io/gateway-name":"ambit-public"}, n
assert n[1]["ports"]==[{"port":8081}] and n[1]["from"][0]["podSelector"]["matchLabels"]=={"app.kubernetes.io/name":"ambit-hydra"}, n
vk=[x for x in docs if x["kind"]=="NetworkPolicy" and x["metadata"]["name"]=="ambit-valkey"][0]["spec"]["ingress"][0]["from"]
assert {"podSelector":{"matchLabels":{"app.kubernetes.io/name":"ambit-auth"}}} in vk, vk' "ambit-auth: two replicas, secrets from Secrets only, a token for the console only, reads three ConfigMaps by name, pages reachable from the public Gateway only, the hook from Hydra only, allowed to reach Valkey"
off_dcr=$(oat --set oauth.registration.dynamic.enabled=false)
! grep -q 'value: /register' <<<"$off_dcr" && ! grep -q 'path: { type: Exact, value: /register }' <<<"$off_dcr" || { echo "FAIL chart: no /register route when dynamic registration is off"; exit 1; }
grep -q 'AMBIT_AUTH_REGISTRATION' <<<"$off_dcr" || { echo "FAIL chart: ambit-auth must be told that registration is off"; exit 1; }
MSG='oauth.signIn.issuer' refuse "no identity provider" --set oauth.signIn.issuer=
MSG='oauth.signIn.issuer' refuse "an http identity provider" --set oauth.signIn.issuer=http://idp.example.com
MSG='end with a slash' refuse "an issuer with a final slash" --set oauth.signIn.issuer=https://idp.example.com/
MSG='oauth.signIn.clientID' refuse "no client ID" --set oauth.signIn.clientID=
MSG='oauth.signIn.clientSecret' refuse "no client secret" --set oauth.signIn.clientSecret.name=
MSG='oauth.cookieSecret' refuse "no cookie secret" --set oauth.cookieSecret.name=
MSG='limits.enabled' refuse "OAuth without shared limits" --set limits.enabled=false
MSG='redirectHosts' refuse "dynamic registration without hosts" --set 'oauth.registration.dynamic.redirectHosts={}'
bearer_old=$(oat --set oauth.rateLimit.bearerPerMinute=null)
grep -q 'requests_per_unit: 1200' <<<"$bearer_old" || { echo "FAIL chart: a release from before bearerPerMinute (--reuse-values has no such value) must get 1200"; exit 1; }
MSG='oauth.rateLimit.bearerPerMinute must be a whole number' refuse "no bearer limit" --set oauth.rateLimit.bearerPerMinute=0
MSG='oauth.rateLimit.bearerPerMinute must be a whole number' refuse "a bearer limit that the ratelimit service cannot hold" --set oauth.rateLimit.bearerPerMinute=4294967296
MSG='oauth.rateLimit.bearerPerMinute must be a whole number' refuse "a fractional bearer limit" --set oauth.rateLimit.bearerPerMinute=1200.5
starts_old=$(oat --set oauth.rateLimit.signInStartsPerMinute=null)
grep -q 'AMBIT_AUTH_SIGNIN_STARTS_PER_MINUTE, value: "40"' <<<"$starts_old" || { echo "FAIL chart: a release from before signInStartsPerMinute (--reuse-values has no such value) must give ambit-auth 40"; exit 1; }
grep -q 'AMBIT_AUTH_SIGNIN_STARTS_PER_MINUTE, value: "7"' <<<"$(oat --set oauth.rateLimit.signInStartsPerMinute=7)" || { echo "FAIL chart: oauth.rateLimit.signInStartsPerMinute must reach ambit-auth"; exit 1; }
MSG='oauth.rateLimit.signInStartsPerMinute must be a whole number' refuse "no sign-in start limit" --set oauth.rateLimit.signInStartsPerMinute=0
MSG='oauth.rateLimit.signInStartsPerMinute must be a whole number' refuse "a fractional sign-in start limit" --set oauth.rateLimit.signInStartsPerMinute=40.5
vk_args() { grep -o 'args: \[--save, "", --appendonly, [^]]*\]' <<<"$1"; }
[ "$(vk_args "$(oat)")" = 'args: [--save, "", --appendonly, "yes", --appendfsync, always, --dir, /data, --maxmemory, "96mb", --maxmemory-policy, "volatile-ttl", --aclfile, /etc/valkey/users.acl]' ] || { echo "FAIL chart: the bundled Valkey must default to 96mb and volatile-ttl and load its ACL file: $(vk_args "$(oat)")"; exit 1; }
[ "$(vk_args "$(oat --set limits.valkey.maxMemory=127mb --set limits.valkey.maxMemoryPolicy=noeviction)")" = 'args: [--save, "", --appendonly, "yes", --appendfsync, always, --dir, /data, --maxmemory, "127mb", --maxmemory-policy, "noeviction", --aclfile, /etc/valkey/users.acl]' ] || { echo "FAIL chart: limits.valkey.maxMemory 127mb and maxMemoryPolicy noeviction must reach Valkey"; exit 1; }
# The bundled Valkey requires a password: its pod holds only the users.acl file from Secret ambit-valkey (no password in args or env);
# ratelimit and ambit-auth take the password from that Secret; the console makes the Secret when the Valkey is bundled.
check_oa 'vk=one("StatefulSet","ambit-valkey")["spec"]["template"]["spec"]; c=vk["containers"][0]
a=c["args"]; assert "--aclfile" in a and a[a.index("--aclfile")+1]=="/etc/valkey/users.acl", a
assert "password" not in " ".join(a).lower() and not c.get("env"), c
assert any(m["mountPath"]=="/etc/valkey" and m["readOnly"] for m in c.get("volumeMounts",[])), c.get("volumeMounts")
vol=[v for v in vk["volumes"] if v.get("name")=="acl"][0]["secret"]
assert vol["secretName"]=="ambit-valkey" and not vol.get("optional") and vol.get("items")==[{"key":"users.acl","path":"users.acl"}], vol
rl=one("Deployment","ambit-ratelimit")["spec"]["template"]["spec"]["containers"][0]
en=[x["name"] for x in rl["env"]]; e={x["name"]:x for x in rl["env"]}
assert e["REDIS_AUTH"]=={"name":"REDIS_AUTH","value":"default:$(VALKEY_PASSWORD)"}, e.get("REDIS_AUTH")
sk=e["VALKEY_PASSWORD"]["valueFrom"]["secretKeyRef"]; assert sk=={"name":"ambit-valkey","key":"password"} and "optional" not in sk, sk
assert en.index("VALKEY_PASSWORD") < en.index("REDIS_AUTH"), en
au={x["name"]:x for x in one("Deployment","ambit-auth")["spec"]["template"]["spec"]["containers"][0]["env"]}
sk=au["AMBIT_AUTH_VALKEY_PASSWORD"]["valueFrom"]["secretKeyRef"]; assert sk=={"name":"ambit-valkey","key":"password"} and "optional" not in sk, sk
con={x["name"]:x for x in one("Deployment","ambit-console")["spec"]["template"]["spec"]["containers"][0]["env"]}
assert con["AMBIT_VALKEY_BUNDLED"]=={"name":"AMBIT_VALKEY_BUNDLED","value":"true"} and "AMBIT_VALKEY_PASSWORD" not in con, con.get("AMBIT_VALKEY_BUNDLED")' "bundled Valkey has --aclfile and a users.acl Secret volume (not optional), no password in args or env; ratelimit and ambit-auth read ambit-valkey/password, the console is told the Valkey is bundled"
oavk=$(oat --set limits.valkey.external.address=vk.example:6379 --set limits.valkey.external.tls=false --set limits.valkey.external.passwordSecret=x-valkey-password)
uv run --no-project --with pyyaml python -c "import sys,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
def one(kind,name): return [x for x in docs if x['kind']==kind and x['metadata']['name']==name][0]
assert not [x for x in docs if x['metadata']['name']=='ambit-valkey']
rl={x['name']:x for x in one('Deployment','ambit-ratelimit')['spec']['template']['spec']['containers'][0]['env']}
assert 'VALKEY_PASSWORD' not in rl and rl['REDIS_AUTH']['valueFrom']['secretKeyRef']=={'name':'x-valkey-password','key':'password'}, rl
au={x['name']:x for x in one('Deployment','ambit-auth')['spec']['template']['spec']['containers'][0]['env']}
assert au['AMBIT_AUTH_VALKEY_PASSWORD']['valueFrom']['secretKeyRef']=={'name':'x-valkey-password','key':'password'}, au
con={x['name']:x for x in one('Deployment','ambit-console')['spec']['template']['spec']['containers'][0]['env']}
assert 'AMBIT_VALKEY_BUNDLED' not in con and con['AMBIT_VALKEY_PASSWORD']['valueFrom']['secretKeyRef']=={'name':'x-valkey-password','key':'password'}, con
for n in ('ambit-ratelimit','ambit-auth','ambit-console'):
  d=one('Deployment',n)
  envs=[e for c in d['spec']['template']['spec']['containers'] for e in c.get('env',[])]
  assert not [e for e in envs if e['name'] in ('VALKEY_PASSWORD','AMBIT_VALKEY_BUNDLED') or (e.get('valueFrom',{}).get('secretKeyRef',{}).get('name')=='ambit-valkey')], n" <<<"$oavk" || { echo "FAIL chart: with an external Valkey the ratelimit, ambit-auth and console Deployments keep their 0.8.2 settings and name no bundled Secret"; exit 1; }
oavk_nopw=$(oat --set limits.valkey.external.address=vk.example:6379 --set limits.valkey.external.tls=false --set limits.valkey.external.passwordSecret=)
uv run --no-project --with pyyaml python -c "import sys,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
def one(kind,name): return [x for x in docs if x['kind']==kind and x['metadata']['name']==name][0]
assert not [x for x in docs if x['metadata']['name']=='ambit-valkey']
for n in ('ambit-ratelimit','ambit-auth','ambit-console'):
  d=one('Deployment',n)
  envs=[e for c in d['spec']['template']['spec']['containers'] for e in c.get('env',[])]
  assert not [e for e in envs if e['name'] in ('REDIS_AUTH','VALKEY_PASSWORD','AMBIT_AUTH_VALKEY_PASSWORD','AMBIT_VALKEY_PASSWORD','AMBIT_VALKEY_BUNDLED')], (n, envs)
  assert not [e for e in envs if e.get('valueFrom',{}).get('secretKeyRef',{}).get('name')=='ambit-valkey'], n
  assert 'valkey-ca' not in yaml.safe_dump(d), n
con={e['name']:e for c in one('Deployment','ambit-console')['spec']['template']['spec']['containers'] for e in c.get('env',[])}
assert con['AMBIT_VALKEY_ADDR']['value']=='vk.example:6379', con.get('AMBIT_VALKEY_ADDR')
au={e['name']:e for c in one('Deployment','ambit-auth')['spec']['template']['spec']['containers'] for e in c.get('env',[])}
assert au['AMBIT_AUTH_VALKEY_ADDRESS']['value']=='vk.example:6379', au.get('AMBIT_AUTH_VALKEY_ADDRESS')
rl={e['name']:e for c in one('Deployment','ambit-ratelimit')['spec']['template']['spec']['containers'] for e in c.get('env',[])}
assert rl['REDIS_URL']['value']=='vk.example:6379', rl.get('REDIS_URL')" <<<"$oavk_nopw" || { echo "FAIL chart: an external Valkey without a passwordSecret keeps the 0.8.2 ratelimit, ambit-auth and console Deployments (no password env, no ambit-valkey)"; exit 1; }
oavk_tls=$(oat --set limits.valkey.external.address=vk.example:6379 --set limits.valkey.external.tls=true --set limits.valkey.external.passwordSecret=x-valkey-password --set limits.valkey.external.caSecret=x-valkey-ca)
uv run --no-project --with pyyaml python -c "import sys,yaml
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
def one(kind,name): return [x for x in docs if x['kind']==kind and x['metadata']['name']==name][0]
def pod(n): return one('Deployment',n)['spec']['template']['spec']
assert not [x for x in docs if x['metadata']['name']=='ambit-valkey']
rl={e['name']:e for c in pod('ambit-ratelimit')['containers'] for e in c.get('env',[])}
assert rl['REDIS_TLS']=={'name':'REDIS_TLS','value':'true'} and rl['REDIS_TLS_CACERT']=={'name':'REDIS_TLS_CACERT','value':'/etc/ambit/valkey-ca/ca.crt'}, rl
assert 'VALKEY_PASSWORD' not in rl and rl['REDIS_AUTH']['valueFrom']['secretKeyRef']=={'name':'x-valkey-password','key':'password'}, rl
assert any(v.get('name')=='valkey-ca' and v.get('secret',{}).get('secretName')=='x-valkey-ca' for v in pod('ambit-ratelimit')['volumes']), pod('ambit-ratelimit')['volumes']
au={e['name']:e for c in pod('ambit-auth')['containers'] for e in c.get('env',[])}
assert au['AMBIT_AUTH_VALKEY_TLS']=={'name':'AMBIT_AUTH_VALKEY_TLS','value':'true'} and au['AMBIT_AUTH_VALKEY_CA']=={'name':'AMBIT_AUTH_VALKEY_CA','value':'/etc/ambit/valkey-ca/ca.crt'}, au
assert au['AMBIT_AUTH_VALKEY_PASSWORD']['valueFrom']['secretKeyRef']=={'name':'x-valkey-password','key':'password'}, au
assert any(v.get('name')=='valkey-ca' and v.get('secret',{}).get('secretName')=='x-valkey-ca' for v in pod('ambit-auth')['volumes']), pod('ambit-auth')['volumes']
con={e['name']:e for c in pod('ambit-console')['containers'] for e in c.get('env',[])}
assert con['AMBIT_VALKEY_TLS']=={'name':'AMBIT_VALKEY_TLS','value':'true'} and con['AMBIT_VALKEY_CA']=={'name':'AMBIT_VALKEY_CA','value':'/etc/ambit/valkey-ca/ca.crt'}, con
assert con['AMBIT_VALKEY_PASSWORD']['valueFrom']['secretKeyRef']=={'name':'x-valkey-password','key':'password'} and 'AMBIT_VALKEY_BUNDLED' not in con, con
assert any(v.get('name')=='valkey-ca' and v.get('secret',{}).get('secretName')=='x-valkey-ca' for v in pod('ambit-console')['volumes']), pod('ambit-console')['volumes']
for n in ('ambit-ratelimit','ambit-auth','ambit-console'):
  d=one('Deployment',n)
  envs=[e for c in d['spec']['template']['spec']['containers'] for e in c.get('env',[])]
  assert not [e for e in envs if e.get('valueFrom',{}).get('secretKeyRef',{}).get('name')=='ambit-valkey'], n" <<<"$oavk_tls" || { echo "FAIL chart: an external Valkey with TLS and CA keeps the 0.8.2 ratelimit, ambit-auth and console Deployments (TLS, CA and external passwordSecret, no bundled Secret)"; exit 1; }
MSG='limits.valkey.maxMemory must be a size' refuse "a Valkey memory size without a unit" --set limits.valkey.maxMemory=96
MSG='limits.valkey.maxMemory must be a size' refuse "a Valkey memory size in Kubernetes units" --set limits.valkey.maxMemory=96Mi
MSG='below the container' refuse "a Valkey memory size at the container limit" --set limits.valkey.maxMemory=128mb
MSG='below the container' refuse "a Valkey memory size above the container limit" --set limits.valkey.maxMemory=200mb
MSG='below the container' refuse "a Valkey memory size of 1gb" --set limits.valkey.maxMemory=1gb
MSG='below the container' refuse "a Valkey memory size of 131072kb" --set limits.valkey.maxMemory=131072kb
for pol in volatile-lru volatile-lfu volatile-random allkeys-lru allkeys-lfu allkeys-random lru; do
  MSG='limits.valkey.maxMemoryPolicy must be volatile-ttl' refuse "the Valkey policy $pol" --set limits.valkey.maxMemoryPolicy=$pol
done
MSG='lower-case host name' refuse "a wildcard registration host" --set 'oauth.registration.dynamic.redirectHosts={*.example.com}'
MSG='lower-case host name' refuse "a registration host with a scheme" --set 'oauth.registration.dynamic.redirectHosts={https://chatgpt.com}'
MSG='optional path' refuse "a registration path with a dot segment" --set 'oauth.registration.dynamic.redirectHosts={chatgpt.com/a/../b}'
MSG='optional path' refuse "a registration path with a trailing slash" --set 'oauth.registration.dynamic.redirectHosts={chatgpt.com/a/}'
MSG='optional path' refuse "a registration path with a query" --set 'oauth.registration.dynamic.redirectHosts={chatgpt.com/a?b=c}'
MSG='perSourcePerHour' refuse "a registration limit of 0" --set oauth.registration.dynamic.perSourcePerHour=0
MSG='maxClients' refuse "a client cap of 0" --set oauth.registration.dynamic.maxClients=0
# S2-1: the global registration limit x (hours that a never-used client stays + 1) must not exceed the cap of clients
MSG='globalPerHour (300) x (neverUsedClientHours (1) + 1) = 600 is more than maxClients (500)' refuse "a global registration limit that can fill the cap" --set oauth.registration.dynamic.globalPerHour=300
MSG='globalPerHour (200) x (neverUsedClientHours (3) + 1) = 800 is more than maxClients (500)' refuse "a never-used client that stays so long that the global limit fills the cap" --set oauth.registration.dynamic.neverUsedClientHours=3
MSG='globalPerHour (200) x (neverUsedClientHours (1) + 1) = 400 is more than maxClients (300)' refuse "a cap that the defaults can fill" --set oauth.registration.dynamic.maxClients=300
MSG='neverUsedClientHours must be a whole number, 1 to 720' refuse "a negative number of hours for a never-used client" --set oauth.registration.dynamic.neverUsedClientHours=-1
MSG='globalPerHour must be a whole number, 1 to 100000' refuse "a negative global registration limit" --set oauth.registration.dynamic.globalPerHour=-1
MSG='globalPerHour must be a whole number, 1 to 100000' refuse "an explicit zero global registration limit (it is not replaced by the default)" --set oauth.registration.dynamic.globalPerHour=0
MSG='globalPerHour must be a whole number, 1 to 100000' refuse "a fractional global registration limit" --set oauth.registration.dynamic.globalPerHour=150.5
# ... and values that obey the rule render: 100 an hour x (4 + 1) = 500, and 1000 an hour with a cap of 5000 x 2
exact=$(oat --set oauth.registration.dynamic.globalPerHour=100 --set oauth.registration.dynamic.neverUsedClientHours=4) || { echo "FAIL chart: 100 an hour x (4 + 1) = 500 = maxClients must render"; exit 1; }
grep -q 'AMBIT_AUTH_NEVER_USED_CLIENT_HOURS, value: "4"' <<<"$exact" && grep -q 'AMBIT_AUTH_REGISTER_GLOBAL_PER_HOUR, value: "100"' <<<"$exact" || { echo "FAIL chart: the global limit and the never-used hours do not reach ambit-auth"; exit 1; }
oat --set oauth.registration.dynamic.globalPerHour=1000 --set oauth.registration.dynamic.maxClients=5000 >/dev/null || { echo "FAIL chart: 1000 an hour x 2 with a cap of 5000 must render"; exit 1; }
echo "PASS chart: the global registration limit times the hours of a never-used client must not exceed the client cap (defaults 200 an hour, 1 hour, cap 500)"
check_oa 'r=one("HTTPRoute","ambit-mcp-public")["spec"]
assert [x["name"] for x in r["rules"]]==["keys","oauth"], r["rules"]
k,o=r["rules"]
assert k["matches"]==[{"path":{"type":"Exact","value":"/mcp"},"headers":[{"name":"x-api-key","type":"RegularExpression","value":".*"}]},{"path":{"type":"Exact","value":"/mcp"},"headers":[{"name":"Authorization","type":"RegularExpression","value":"^Bearer ambit_.*"}]}], k["matches"]
assert o["matches"]==[{"path":{"type":"Exact","value":"/mcp"}},{"method":"GET","path":{"type":"Exact","value":"/.well-known/oauth-protected-resource/mcp"}}], o["matches"]
for x in (k,o):
  assert x["backendRefs"]==[{"group":"agentgateway.dev","kind":"AgentgatewayBackend","name":"ambit-mcp-public"}], x
  assert set(x["filters"][0]["requestHeaderModifier"]["remove"])=={"X-Ambit-User","x-api-key","authorization"}, x  # the 0.8.x public list; see C2
ka=one("AgentgatewayPolicy","ambit-mcp-public-auth")["spec"]["targetRefs"]
assert ka==[{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","name":"ambit-mcp-public","sectionName":"keys"}], ka
p=one("AgentgatewayPolicy","ambit-mcp-public-oauth")["spec"]
assert p["targetRefs"]==[{"group":"gateway.networking.k8s.io","kind":"HTTPRoute","name":"ambit-mcp-public","sectionName":"oauth"}], p["targetRefs"]
j=p["traffic"]["jwtAuthentication"]
assert j["mode"]=="Strict" and len(j["providers"])==1, j
pr=j["providers"][0]
assert pr["issuer"]=="https://auth.localtest.me" and pr["audiences"]==["https://mcp-public.localtest.me/mcp"], pr
assert pr["jwks"]["remote"]=={"url":"http://ambit-hydra-public.ambit-system.svc:4444/.well-known/jwks.json","cacheDuration":"5m"}, pr["jwks"]
assert pr["validation"]["requiredClaims"]==["aud","exp","sub"], pr
assert j["mcp"]["resourceMetadata"]["resource"]=="https://mcp-public.localtest.me/mcp" and j["mcp"]["resourceMetadata"]["authorization_servers"]==["https://auth.localtest.me"], j["mcp"]
ex=p["traffic"]["authorization"]["policy"]["matchExpressions"]
assert p["traffic"]["authorization"]["action"]=="Require" and "false" not in ex and any("ambit_grant" in e for e in ex) and any("svc.ambit.internal" in e for e in ex), ex
v=one("ValidatingAdmissionPolicy","ambit-public-routes")["spec"]["validations"][0]["expression"]
assert "\"oauth\"" in v and "oauth-protected-resource/mcp" in v, v
c=[x for x in one("Deployment","ambit-controller")["spec"]["template"]["spec"]["containers"][0]["command"]]
assert "--agent-token-issuer=https://auth.localtest.me" in c, c' "the public MCP route: a keys rule and a token rule (more specific match first), each with its own policy; tokens of the sign-in host only, for this MCP URL, a person and an agent and a grant; the controller reads agent claims from that issuer"
check_oa 'e=[x for x in one("Deployment","ambit-console")["spec"]["template"]["spec"]["containers"][0]["env"]]
assert {"name":"AMBIT_OAUTH_ADDR","value":":8085"} in e and {"name":"AMBIT_HYDRA_ADMIN","value":"http://ambit-hydra-admin:4445"} in e, e
assert {"name":"AMBIT_OAUTH_ISSUER","value":"https://auth.localtest.me"} in e and {"name":"AMBIT_OAUTH_RESOURCE","value":"https://mcp-public.localtest.me/mcp"} in e, e
assert {"name":"oauth","port":8085,"targetPort":"oauth"} in one("Service","ambit-console")["spec"]["ports"]
n=one("NetworkPolicy","ambit-console-oauth")["spec"]["ingress"]
assert n==[{"from":[{"podSelector":{"matchLabels":{"app.kubernetes.io/name":"ambit-auth"}}}],"ports":[{"port":8085}]}], n
r=one("ClusterRole","ambit-system-ambit-console-tokenreview")["rules"]
assert r==[{"apiGroups":["authentication.k8s.io"],"resources":["tokenreviews"],"verbs":["create"]}], r' "the console: an internal API on its own port for ambit-auth only (network policy and a token check), and the right to check tokens and nothing else of the authentication API"
# Dex may check the console'"'"'s token (TokenReview) with OAuth sign-in on and off: the binding is not the console'"'"'s, which exists only with OAuth.
DEX_TR='r=one("ClusterRole","ambit-system-ambit-dex-tokenreview")["rules"]
assert r==[{"apiGroups":["authentication.k8s.io"],"resources":["tokenreviews"],"verbs":["create"]}], r
b=one("ClusterRoleBinding","ambit-system-ambit-dex-tokenreview")
assert b["roleRef"]["name"]=="ambit-system-ambit-dex-tokenreview" and b["subjects"]==[{"kind":"ServiceAccount","name":"ambit-dex","namespace":"ambit-system"}], b'
check_oa "$DEX_TR" "ambit-dex may create TokenReviews with OAuth sign-in on, and nothing more of the authentication API"
check "$DEX_TR" "ambit-dex may create TokenReviews with OAuth sign-in off (the binding does not depend on it)"
check_qs "$DEX_TR" "ambit-dex may create TokenReviews on the quick start"
check_oa 'v=one("ValidatingAdmissionPolicy","ambit-oauth-block-fence")["spec"]
e=v["validations"][0]["expression"]
assert all(sa in e for sa in ("ambit-controller","ambit-console","ambit-auth")), e
assert "ambit-oauth-emergency-block" in v["matchConditions"][0]["expression"] and "oldObject" in v["matchConditions"][0]["expression"], v
b=one("ValidatingAdmissionPolicyBinding","ambit-oauth-block-fence")["spec"]
assert b["validationActions"]==["Deny"] and b["policyName"]=="ambit-oauth-block-fence", b' "the emergency block policy is written by an operator only: Ambit's controller, console and sign-in server are refused (admission), checked by the old object's name on a delete"
[[ "$fd" != *ambit-oauth-block-fence* ]] || { echo "FAIL chart: the block fence is rendered without OAuth"; exit 1; }
check_oa 'ex=one("AgentgatewayPolicy","ambit-mcp-public-oauth")["spec"]["traffic"]["authorization"]["policy"]["matchExpressions"]
aud=[e for e in ex if "jwt.aud" in e]
assert len(aud)==1 and aud[0].count("https://mcp-public.localtest.me/mcp")==2 and "jwt.aud == [" in aud[0], ex' "the token rule requires the audience to be exactly the MCP URL (not only to contain it)"
blk=$(oat --set oauth.emergencyBlock=true)
# (not "oa=$blk check_oa": a variable set for one call is exported, and the rendered chart is more than the 128 KB that Linux allows in one)
( oa=$blk; check_oa 'ex=one("AgentgatewayPolicy","ambit-mcp-public-oauth")["spec"]["traffic"]["authorization"]["policy"]["matchExpressions"]
assert "false" in ex, ex
k=one("AgentgatewayPolicy","ambit-mcp-public-auth")["spec"]["traffic"]["authorization"]["policy"]["matchExpressions"]
assert "false" not in k, "the keys rule must not be touched"' "oauth.emergencyBlock adds a false clause to the token rule only, never to the key rule" )
none=$(helm template ambit charts/ambit -n ambit-system "${fdv[@]}")
! grep -q 'ambit-mcp-public-oauth\|sectionName: keys\|ambit-console-oauth\|ambit-console-tokenreview' <<<"$none" || { echo "FAIL chart: nothing of OAuth in the front door's objects without OAuth"; exit 1; }
# Rate limits of the sign-in host: separate buckets, counted at the Gateway before the route and the credential, by the address of the connection.
check_oa 'e=one("AgentgatewayPolicy","ambit-public-source-limit")["spec"]["traffic"]["extAuth"]["http"]["body"]
b=e.split("\"fd_bucket\", \"value\": ",1)[1].split("}, {\"key\": \"fd_source\"",1)[0]
for want in ("\"/oauth2/token\"","\"/oauth2/revoke\"","\"/register\"","\"/.well-known/\"","\"/mcp\"","\"x-api-key\"","\"authorization\""):  # every other path of the sign-in host is the sign-in bucket
    assert want in b, (want, b)
for bucket in ("token","registration","signin","discovery","mcp","bearer"):
    assert "\"%s\"" % bucket in b, (bucket, b)
assert b.count("destination.hostname")==6 and "\"auth.localtest.me\"" in b and "\"mcp-public.localtest.me\"" in b, b  # the host is part of the choice: the sign-in buckets only on the sign-in host (security review N8)
assert b.index("destination.hostname")<b.index("\"/oauth2/token\""), b
assert "request.host" not in b, b  # the normalized host name (lower case, no port, no trailing dot, no user information), not the caller'"'"'s spelling (#940)
assert "string(source.address)" in e and "x-forwarded" not in e.lower() and "x-ambit-client-address" not in e.lower() and "forwarded" not in b.lower(), e
c=yaml.safe_load(one("ConfigMap","ambit-ratelimit-front-door")["data"]["front-door.yaml"])
got={d["value"]:(d["descriptors"][0]["key"],d["descriptors"][0]["rate_limit"]["unit"],d["descriptors"][0]["rate_limit"]["requests_per_unit"]) for d in c["descriptors"] if d["key"]=="fd_bucket"}
assert got=={"mcp":("fd_source","minute",120),"discovery":("fd_source","minute",600),"signin":("fd_source","minute",300),"token":("fd_source","minute",600),"registration":("fd_source","hour",10),"bearer":("fd_source","minute",1200)}, got
# #436: the bearer bucket is only for a header that is, as a whole, "Bearer" and a token in the shape of a JWT, and only without x-api-key, on the MCP host and the path /mcp.
# The shape is the security point (the bucket is chosen before the token is checked): the key rule reads "Bearer " off the header with a replace of every occurrence,
# so "Bearer Bearer ambit_..." is a key and must stay in the mcp bucket. The same regular expression, tried here on the cases that matter.
import re
rx=re.search(r"matches\(\"(\^\(\?i:Bearer\) eyJ[^\"]*)\"\)", b).group(1).replace("\\\\","\\")
seg=b.rsplit("\"discovery\" : ",1)[1]  # the condition of the bearer bucket: the MCP host, the path /mcp, no key header, a header in the shape
assert seg.count("destination.hostname")==2 and "mcp-public.localtest.me" in seg and "auth.localtest.me" not in seg.replace("mcp-public.localtest.me","") and "request.path == \"/mcp\"" in seg and "!(\"x-api-key\" in request.headers)" in seg and ".matches(" in seg and seg.rstrip().endswith("\"bearer\" : \"mcp\""), seg
good="Bearer eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.c2lnLW5hdHVyZQ"
for h,want in ((good,True),("Bearer eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.",True),("Bearer ambit_0123456789abcdef",False),("Bearer Bearer ambit_0123456789abcdef",False),("Bearer Bearer "+good[7:],False),("Bearer abc",False),
               ("Bearer ",False),("bearer "+good[7:],True),("BEARER "+good[7:],True),("bEaReR Bearer ambit_0123456789abcdef",False),(good+" x",False),(good+", Bearer ambit_k",False),("Bearer  "+good[7:],False),("Bearer xeyJ.a.b",False),("Bearer eyJ.a",False),(good[7:],False)):
    assert bool(re.search(rx,h))==want, (h,want,rx)
assert "type(request.headers[\"authorization\"]) == string" in seg and "size(request.headers[\"authorization\"]) <= 8192" in seg, seg  # a repeated header (a list) and a huge one stay in the mcp bucket
assert "ambit_" not in "eyJ"  # no key starts with eyJ: a header in the shape is never a key
env={e["name"]:e["value"] for e in one("Deployment","ambit-auth")["spec"]["template"]["spec"]["containers"][0]["env"] if "value" in e}
g=one("AgentgatewayPolicy","ambit-public-limits")["spec"]["traffic"]["rateLimit"]["global"]["descriptors"][0]["entries"][0]["expression"]
assert "jwt.ambit_agent" in g and "apiKey.keyId" in g and g.endswith("\"none\")"), g  # a token counts for its agent, not in one counter for every token; no credential: no counter
assert c["descriptors"][0]=={"key":"fd_credential","value":"none","rate_limit":{"unlimited":True}} and c["descriptors"][1]["key"]=="fd_credential" and "value" not in c["descriptors"][1], c["descriptors"][:2]
assert env["AMBIT_AUTH_DISCOVERY_PER_MINUTE"]=="600" and env["AMBIT_AUTH_SIGNIN_PER_MINUTE"]=="300" and env["AMBIT_AUTH_REGISTER_PER_HOUR"]=="10" and env["AMBIT_AUTH_REGISTER_GLOBAL_PER_HOUR"]=="200" and env["AMBIT_AUTH_NEVER_USED_CLIENT_HOURS"]=="1" and env["AMBIT_AUTH_MAX_CLIENTS"]=="500", env' "the source limit has five buckets (mcp, discovery, sign-in, token, registration): the Gateway reads the path and two header names, never a client address header; ambit-auth gets the same numbers"
set_rl=$(oat --set oauth.rateLimit.signInPerMinute=77 --set oauth.registration.dynamic.perSourcePerHour=3)
bearer_rl=$(oat --set oauth.rateLimit.bearerPerMinute=77)
grep -q 'requests_per_unit: 77' <<<"$bearer_rl" && ! grep -q 'requests_per_unit: 1200' <<<"$bearer_rl" || { echo "FAIL chart: oauth.rateLimit.bearerPerMinute must reach the ratelimit config"; exit 1; }
grep -q 'requests_per_unit: 77' <<<"$set_rl" && grep -q 'requests_per_unit: 3 }' <<<"$set_rl" && grep -q 'AMBIT_AUTH_SIGNIN_PER_MINUTE, value: "77"' <<<"$set_rl" || { echo "FAIL chart: the bucket values must reach the ratelimit config and ambit-auth"; exit 1; }
MSG='oauth.rateLimit.signInPerMinute' refuse "a sign-in limit of 0" --set oauth.rateLimit.signInPerMinute=0
MSG='whole number' refuse "a sign-in limit with a fraction" --set oauth.rateLimit.signInPerMinute=77.5
MSG='oauth.rateLimit.tokenPerMinute' refuse "a token limit of 0" --set oauth.rateLimit.tokenPerMinute=0
MSG='oauth.rateLimit.discoveryPerMinute' refuse "a discovery limit of 0" --set oauth.rateLimit.discoveryPerMinute=0
# The Hydra janitor: a daily CronJob on the same database Secret, with Hydra's own lifetimes, one run at a time, no secret in it; off with
# oauth.janitor.enabled=false, and not there at all without OAuth.
check_oa 'j=one("CronJob","ambit-hydra-janitor")["spec"]
assert j["schedule"]=="17 * * * *" and j["concurrencyPolicy"]=="Forbid", j
t=j["jobTemplate"]["spec"]; p=t["template"]["spec"]; c=p["containers"][0]
assert t["activeDeadlineSeconds"]==1800 and t["backoffLimit"]==2 and p["restartPolicy"]=="Never", t
assert c["args"][-4:]==["--batch-size","1000","--limit","100000"], c["args"]
assert c["args"][:6]==["janitor","-e","-c","/etc/hydra/hydra.yml","--tokens","--requests"] and "--grants" in c["args"] and "--keep-if-younger" in c["args"], c["args"]
assert c["image"]==[x for x in one("StatefulSet","ambit-hydra")["spec"]["template"]["spec"]["containers"] if x["name"]=="hydra"][0]["image"], "the janitor runs the image of Hydra"
assert [e["name"] for e in c["env"]]==["DSN"] and "secretKeyRef" in c["env"][0]["valueFrom"] and "value" not in c["env"][0], c["env"]
assert c["securityContext"]["readOnlyRootFilesystem"] is True and p["securityContext"]["runAsNonRoot"] is True and p["automountServiceAccountToken"] is False, p
assert {v["name"] for v in p["volumes"]}=={"config","ca","tmp"} and [v for v in p["volumes"] if v["name"]=="config"][0]["configMap"]["name"]=="ambit-hydra", p["volumes"]' "the Hydra janitor: a daily CronJob, one run at a time, the image and database Secret of Hydra, Hydra's own lifetimes, read-only and non-root, no secret value"
off_j=$(oat --set oauth.janitor.enabled=false)
! grep -q 'ambit-hydra-janitor' <<<"$off_j" || { echo "FAIL chart: oauth.janitor.enabled=false must render no janitor"; exit 1; }
! grep -q 'ambit-hydra-janitor' <<<"$fd" || { echo "FAIL chart: no janitor without OAuth"; exit 1; }
small=$(oat --set oauth.janitor.limit=3 | sed -n '/^kind: CronJob/,/^---/p')
grep -q '"--batch-size", "3"\|--batch-size, "3", --limit, "3"' <<<"$small" || { echo "FAIL chart: a batch is never larger than the limit (Hydra refuses it)"; exit 1; }
sch=$(oat --set oauth.janitor.schedule='5 4 * * 0' --set oauth.janitor.timeoutMinutes=10 | sed -n '/^kind: CronJob/,/^---/p')
grep -q 'schedule: "5 4 \* \* 0"' <<<"$sch" && grep -q 'activeDeadlineSeconds: 600' <<<"$sch" || { echo "FAIL chart: the janitor schedule and time limit are values"; exit 1; }
MSG='maxGrantDays' refuse "a grant life of 400 days" --set oauth.maxGrantDays=400
one_r=$(oat --set oauth.hydra.replicas=1)
! grep -q 'name: ambit-hydra$' <(sed -n '/kind: PodDisruptionBudget/,/^---/p' <<<"$one_r") || { echo "FAIL chart: one Hydra pod needs no PodDisruptionBudget"; exit 1; }
MSG='frontDoor.enabled' refuse "OAuth without the front door" --set frontDoor.enabled=false
MSG='frontDoor.authHost' refuse "OAuth without a sign-in host" --set frontDoor.authHost=
MSG='own' refuse "the sign-in host named like the MCP host" --set frontDoor.authHost=mcp-public.localtest.me
MSG='own' refuse "the sign-in host named like the console" --set frontDoor.authHost=console.localtest.me
MSG='oauth.database.dsnSecret' refuse "no DSN Secret" --set oauth.database.dsnSecret.name=
MSG='oauth.database.caSecret' refuse "no CA Secret" --set oauth.database.caSecret.key=
MSG='oauth.hydra.systemSecret' refuse "no system Secret" --set oauth.hydra.systemSecret.name=
MSG='accessTokenMinutes' refuse "a token that lives two hours" --set oauth.accessTokenMinutes=120
MSG='refreshTokenIdleDays' refuse "no refresh life" --set oauth.refreshTokenIdleDays=0
MSG='oauth.hydra.replicas' refuse "no Hydra pod" --set oauth.hydra.replicas=0
MSG='agents.stopRetentionMinutes' refuse "a stop entry that does not outlive the access tokens" --set oauth.accessTokenMinutes=30 --set agents.stopRetentionMinutes=30
MSG='agents.tokenIssuer' refuse "another agent token issuer than the sign-in host" --set agents.tokenIssuer=https://other.example.com
# Workload accounts (docs/install.md, "Pod Security and service accounts"): nine admission policies, each with its exact
# expressions; the router policy only with the router, the Secrets policy only with mcp.enabled; the grants namespace carries the Pod Security level.
# The render comes as WA_RENDER=... before the call; it is copied and unset so that it is not in the environment of uv (a value over
# 128 KB makes exec fail on Linux).
wa() { local r=${WA_RENDER:-$qs}; unset WA_RENDER; uv run --no-project --with pyyaml python -c "import sys,yaml,json
docs=[d for d in yaml.safe_load_all(sys.stdin) if d]
def one(kind,name): return [x for x in docs if x['kind']==kind and __import__('fnmatch').fnmatch(x['metadata']['name'],name)][0]
pols={x['metadata']['name']:x['spec'] for x in docs if x['kind']=='ValidatingAdmissionPolicy' and x['metadata']['name'] in ('ambit-mcpserver-pod-settings','ambit-router-scale-only','ambit-component-accounts','ambit-workload-host-settings','ambit-mcpserver-proxy-accounts','ambit-mcpserver-secrets','ambit-toolhive-workload-secrets','ambit-toolhive-secret-refs','ambit-workload-creators')}
bnd={x['metadata']['name']:x['spec'] for x in docs if x['kind']=='ValidatingAdmissionPolicyBinding' and x['metadata']['name'] in ('ambit-mcpserver-pod-settings','ambit-router-scale-only','ambit-component-accounts','ambit-workload-host-settings','ambit-mcpserver-proxy-accounts','ambit-mcpserver-secrets','ambit-toolhive-workload-secrets','ambit-toolhive-secret-refs','ambit-workload-creators')}
def var(p,n): return [v['expression'] for v in pols[p]['variables'] if v['name']==n][0]
$1" <<<"$r" || { echo "FAIL chart: $2"; exit 1; }; }
# Policy 9 names the same creators and namespaces as policies 3, 5 and 7, whatever the installer renames.
WA_SAME9="for n in ('ambitSA','gatewayCreators'): assert var('ambit-workload-creators',n)==var('ambit-component-accounts',n), n
assert var('ambit-workload-creators','operator')==var('ambit-mcpserver-proxy-accounts','operator')==var('ambit-toolhive-workload-secrets','operator')
assert bnd['ambit-workload-creators']['matchResources']==bnd['ambit-component-accounts']['matchResources']"
wa "assert set(pols)=={'ambit-mcpserver-pod-settings','ambit-router-scale-only','ambit-component-accounts','ambit-workload-host-settings','ambit-mcpserver-proxy-accounts','ambit-mcpserver-secrets','ambit-toolhive-workload-secrets','ambit-toolhive-secret-refs','ambit-workload-creators'}, list(pols)
assert set(bnd)==set(pols), list(bnd)
for n,p in pols.items():
  assert p['failurePolicy']=='Fail' and ('paramKind' in p)==(n=='ambit-mcpserver-secrets'), n
  assert bnd[n]['policyName']==n and bnd[n]['validationActions']==['Deny'] and ('paramRef' in bnd[n])==(n=='ambit-mcpserver-secrets'), bnd[n]
sel='{ matchExpressions: [{ key: kubernetes.io/metadata.name, operator: In, values: [\"ambit-system\", \"ambit-system-grants\"] }] }'
sa=json.dumps(['system:serviceaccount:ambit-system:','system:serviceaccount:ambit-system-grants:'],separators=(',',':'))+'.exists(p, request.userInfo.username.startsWith(p))'
m=pols['ambit-mcpserver-pod-settings']
assert m['matchConstraints']['resourceRules']==[{'apiGroups':['toolhive.stacklok.dev'],'apiVersions':['*'],'operations':['CREATE','UPDATE'],'resources':['mcpservers']}], m
assert var('ambit-mcpserver-pod-settings','ambitSA')==sa
assert var('ambit-mcpserver-pod-settings','controller')=='request.userInfo.username == \"system:serviceaccount:ambit-system:ambit-controller\"'
assert var('ambit-mcpserver-pod-settings','template')=='object.spec.podTemplateSpec'
assert var('ambit-mcpserver-pod-settings','temporaryFolderOnly')=='has(variables.template.spec) && variables.template.all(k, k == \"spec\") && variables.template.spec.all(k, k in [\"volumes\", \"containers\"]) && has(variables.template.spec.volumes) && size(variables.template.spec.volumes) == 1 && variables.template.spec.volumes.all(v, v.all(k, k in [\"name\", \"emptyDir\"]) && has(v.name) && v.name == \"ambit-tmp\" && has(v.emptyDir) && v.emptyDir.all(k, k == \"sizeLimit\") && has(v.emptyDir.sizeLimit) && v.emptyDir.sizeLimit.matches(\"^([1-9][0-9]{0,2}|10[01][0-9]|102[0-4])Mi$\")) && has(variables.template.spec.containers) && size(variables.template.spec.containers) == 1 && variables.template.spec.containers.all(c, c.all(k, k in [\"name\", \"volumeMounts\"]) && has(c.name) && c.name == \"mcp\" && has(c.volumeMounts) && size(c.volumeMounts) == 1 && c.volumeMounts.all(m, m.all(k, k in [\"name\", \"mountPath\"]) && has(m.name) && m.name == \"ambit-tmp\" && has(m.mountPath) && size(m.mountPath) <= 256 && m.mountPath.matches(\"^(/[A-Za-z0-9._-]+)+$\") && !m.mountPath.split(\"/\").exists(e, e == \".\" || e == \"..\") && !(m.mountPath.split(\"/\")[1] in [\"bin\", \"boot\", \"dev\", \"etc\", \"lib\", \"lib32\", \"lib64\", \"libx32\", \"proc\", \"run\", \"sbin\", \"sys\", \"usr\"]) && m.mountPath != \"/var\" && m.mountPath != \"/var/run\" && !m.mountPath.startsWith(\"/var/run/\")))'
assert [v['expression'] for v in m['validations']]==['!variables.ambitSA || (!object.?spec.?serviceAccount.hasValue() && !object.?spec.?podTemplateSpec.hasValue() && !object.?spec.?volumes.hasValue()) || (variables.controller && !object.?spec.?serviceAccount.hasValue() && !object.?spec.?volumes.hasValue() && variables.temporaryFolderOnly) || (request.operation == \"UPDATE\" && object.?spec.?serviceAccount == oldObject.?spec.?serviceAccount && object.?spec.?podTemplateSpec == oldObject.?spec.?podTemplateSpec && object.?spec.?volumes == oldObject.?spec.?volumes)'], m['validations']
assert 'serviceAccount, podTemplateSpec or volumes' in m['validations'][0]['message']
assert bnd['ambit-mcpserver-pod-settings']['matchResources']['namespaceSelector']=={'matchExpressions':[{'key':'kubernetes.io/metadata.name','operator':'In','values':['ambit-system','ambit-system-grants']}]}, bnd
r=pols['ambit-router-scale-only']
assert r['matchConstraints']['resourceRules']==[{'apiGroups':['apps'],'apiVersions':['v1'],'operations':['UPDATE'],'resources':['deployments'],'resourceNames':['ambit-router']}], r
assert [v['expression'] for v in r['validations']]==['request.userInfo.username != \"system:serviceaccount:ambit-system:ambit-controller\" || (object.spec.template == oldObject.spec.template && object.spec.selector == oldObject.spec.selector && object.spec.?strategy == oldObject.spec.?strategy && object.spec.?minReadySeconds == oldObject.spec.?minReadySeconds && object.spec.?revisionHistoryLimit == oldObject.spec.?revisionHistoryLimit && object.spec.?progressDeadlineSeconds == oldObject.spec.?progressDeadlineSeconds && object.spec.?paused == oldObject.spec.?paused && object.metadata.?finalizers == oldObject.metadata.?finalizers && object.metadata.?ownerReferences == oldObject.metadata.?ownerReferences && object.metadata.?labels == oldObject.metadata.?labels && object.metadata.?annotations == oldObject.metadata.?annotations && object.spec.?replicas.orValue(0) <= 2)'], r['validations']
assert bnd['ambit-router-scale-only']['matchResources']['namespaceSelector']=={'matchLabels':{'kubernetes.io/metadata.name':'ambit-system'}}, bnd
c=pols['ambit-component-accounts']
assert c['matchConstraints']['resourceRules']==[
 {'apiGroups':['apps'],'apiVersions':['v1'],'operations':['CREATE','UPDATE'],'resources':['deployments','statefulsets','daemonsets','replicasets']},
 {'apiGroups':['batch'],'apiVersions':['v1'],'operations':['CREATE','UPDATE'],'resources':['jobs','cronjobs']},
 {'apiGroups':[''],'apiVersions':['v1'],'operations':['CREATE','UPDATE'],'resources':['pods','pods/ephemeralcontainers','replicationcontrollers']}], c
assert var('ambit-component-accounts','ambitSA')==sa
comp=json.loads(var('ambit-component-accounts','components'))
assert sorted(comp)==sorted(['ambit-console','ambit-controller','ambit-dex','ambit-router','ambit-guard','ambit-hydra','ambit-auth','ambit-capture','ambit-agentgateway','toolhive-operator','ambit']), comp
assert json.loads(var('ambit-component-accounts','gatewayAccounts'))==['ambit']
assert json.loads(var('ambit-component-accounts','gatewayCreators'))==['system:serviceaccount:ambit-system:ambit-agentgateway']
assert var('ambit-component-accounts','spec')=='request.kind.kind == \"Pod\" ? object.spec : request.kind.kind == \"CronJob\" ? object.spec.jobTemplate.spec.template.spec : object.spec.template.spec'
assert var('ambit-component-accounts','oldSpec')=='request.operation != \"UPDATE\" ? variables.spec : request.kind.kind == \"Pod\" ? oldObject.spec : request.kind.kind == \"CronJob\" ? oldObject.spec.jobTemplate.spec.template.spec : oldObject.spec.template.spec'
assert var('ambit-component-accounts','account')=='variables.spec.?serviceAccountName.orValue(\"\")'
assert var('ambit-component-accounts','oldAccount')=='request.operation != \"UPDATE\" ? \"\" : variables.oldSpec.?serviceAccountName.orValue(\"\")'
assert var('ambit-component-accounts','sameTemplate')=='request.operation == \"UPDATE\" && ( request.kind.kind == \"Pod\" ? object.spec == oldObject.spec : request.kind.kind == \"CronJob\" ? object.spec.jobTemplate == oldObject.spec.jobTemplate : object.spec.template == oldObject.spec.template)'
assert [v['expression'] for v in c['validations']]==['!variables.ambitSA || (!(variables.account in variables.components) && !(variables.oldAccount in variables.components)) || (variables.account in variables.gatewayAccounts && (variables.oldAccount == \"\" || variables.oldAccount in variables.gatewayAccounts) && request.userInfo.username in variables.gatewayCreators) || (variables.account == variables.oldAccount && variables.sameTemplate)'], c['validations']
assert bnd['ambit-component-accounts']['matchResources']['namespaceSelector']==bnd['ambit-mcpserver-pod-settings']['matchResources']['namespaceSelector']
h=pols['ambit-workload-host-settings']
assert h['matchConstraints']==c['matchConstraints'], h['matchConstraints']
assert var('ambit-workload-host-settings','ambitSA')==sa
assert var('ambit-workload-host-settings','spec')==var('ambit-component-accounts','spec')
assert var('ambit-workload-host-settings','containers')=='variables.spec.containers + variables.spec.?initContainers.orValue([]) + variables.spec.?ephemeralContainers.orValue([])'
assert [v['expression'] for v in h['validations']]==['!variables.ambitSA || ( !variables.spec.?hostNetwork.orValue(false) && !variables.spec.?hostPID.orValue(false) && !variables.spec.?hostIPC.orValue(false) && !variables.spec.?securityContext.?windowsOptions.?hostProcess.orValue(false) && variables.spec.?volumes.orValue([]).all(v, !has(v.hostPath)) && variables.containers.all(c, !c.?securityContext.?privileged.orValue(false) && !c.?securityContext.?windowsOptions.?hostProcess.orValue(false) && c.?ports.orValue([]).all(p, p.?hostPort.orValue(0) == 0) && c.?securityContext.?capabilities.?add.orValue([]).all(a, a in [\"AUDIT_WRITE\",\"CHOWN\",\"DAC_OVERRIDE\",\"FOWNER\",\"FSETID\",\"KILL\",\"MKNOD\",\"NET_BIND_SERVICE\",\"SETFCAP\",\"SETGID\",\"SETPCAP\",\"SETUID\",\"SYS_CHROOT\"])))'], h['validations']
assert bnd['ambit-workload-host-settings']['matchResources']==bnd['ambit-component-accounts']['matchResources']
x=pols['ambit-mcpserver-proxy-accounts']
assert x['matchConstraints']['resourceRules']==[
 {'apiGroups':['apps'],'apiVersions':['v1'],'operations':['CREATE','UPDATE','DELETE'],'resources':['statefulsets']},
 {'apiGroups':[''],'apiVersions':['v1'],'operations':['CREATE','UPDATE','DELETE'],'resources':['services']},
 {'apiGroups':[''],'apiVersions':['v1'],'operations':['CONNECT'],'resources':['pods/attach']}], x['matchConstraints']
assert var('ambit-mcpserver-proxy-accounts','ambitSA')==sa
assert var('ambit-mcpserver-proxy-accounts','parts')=='request.userInfo.username.split(\":\")'
assert var('ambit-mcpserver-proxy-accounts','operator')=='\"system:serviceaccount:ambit-system:toolhive-operator\"'
assert var('ambit-mcpserver-proxy-accounts','proxy')=='variables.ambitSA && size(variables.parts) == 4 && variables.parts[3].endsWith(\"-proxy-runner\") && request.userInfo.username != variables.operator'
assert var('ambit-mcpserver-proxy-accounts','server')=='variables.parts[3].substring(0, size(variables.parts[3]) - 13)' and len('-proxy-runner')==13
assert var('ambit-mcpserver-proxy-accounts','target')=='request.operation == \"DELETE\" ? oldObject : object'
assert var('ambit-mcpserver-proxy-accounts','podSpec')=='object.spec.template.spec'
assert var('ambit-mcpserver-proxy-accounts','claimTemplates')=='object.spec.?volumeClaimTemplates.orValue([])'
assert var('ambit-mcpserver-proxy-accounts','svcSelector')=='object.spec.?selector.orValue({})'
assert var('ambit-mcpserver-proxy-accounts','svcType')=='object.spec.?type.orValue(\"ClusterIP\")'
assert var('ambit-mcpserver-proxy-accounts','svcExternalIPs')=='has(object.spec.externalIPs)'
assert var('ambit-mcpserver-proxy-accounts','newMetas')=='request.operation == \"DELETE\" ? [] : [object.spec.template.metadata]'
assert var('ambit-mcpserver-proxy-accounts','podMetas')=='variables.newMetas + (request.operation == \"CREATE\" ? [] : [oldObject.spec.template.metadata])'
own=[v for v in x['validations'] if v['message']=='the StatefulSet of an MCP server may not use a Secret that Ambit uses itself']
assert len(own)==1 and all(t in own[0]['expression'] for t in ['variables.allContainers','secretKeyRef','secretRef','imagePullSecrets','v.secret','s.secret','variables.ownNames','variables.ownPrefixes']), own
assert var('ambit-mcpserver-proxy-accounts','allContainers')=='variables.podSpec.containers + variables.podSpec.?initContainers.orValue([])'
assert var('ambit-mcpserver-proxy-accounts','ownPrefixes').startswith('[\"ambit-capture-\"') and 'ambit-console-keys' in var('ambit-mcpserver-proxy-accounts','ownNames')
assert [v['expression'] for v in x['validations'] if v is not own[0]]==[
 '!variables.proxy || request.kind.kind == \"PodAttachOptions\" || variables.target.metadata.name in (request.kind.kind == \"Service\" ? [\"mcp-\" + variables.server, \"mcp-\" + variables.server + \"-headless\"] : [variables.server])',
 '!variables.proxy || request.kind.kind != \"Service\" || (!variables.server.endsWith(\"-proxy\") && !variables.server.endsWith(\"-headless\"))',
 '!variables.proxy || request.kind.kind != \"PodAttachOptions\" || (request.name.startsWith(variables.server + \"-\") && request.name.substring(size(variables.server) + 1).matches(\"^[0-9]+$\"))',
 '!variables.proxy || request.kind.kind != \"StatefulSet\" || request.operation == \"DELETE\" || (variables.podSpec.?serviceAccountName.orValue(\"\") == variables.server + \"-sa\" && size(variables.claimTemplates) == 0 && !variables.podSpec.?volumes.orValue([]).exists(v, has(v.persistentVolumeClaim) || has(v.ephemeral)))',
 '!variables.proxy || request.kind.kind != \"StatefulSet\" || variables.podMetas.all(m, m.?labels.orValue({}).all(k, k == \"app\" || k == \"toolhive\" || k.startsWith(\"toolhive-\")) && m.?labels.orValue({})[?\"app\"].orValue(\"\") == variables.server) && variables.newMetas.all(m, m.?annotations.orValue({}).all(k, k in [\"kubectl.kubernetes.io/restartedAt\", \"toolhive.stacklok.dev/mcpserver-generation\"]))',
 '!variables.proxy || request.kind.kind != \"StatefulSet\" || variables.newMetas.all(m, m.?labels.orValue({})[?\"toolhive\"].orValue(\"\") == \"true\")',
 '!variables.proxy || request.kind.kind != \"StatefulSet\" || request.operation == \"DELETE\" || variables.podSpec.?volumes.orValue([]).all(v, has(v.emptyDir) || has(v.configMap) || has(v.downwardAPI) || has(v.projected) || has(v.secret))',
 '!variables.proxy || request.kind.kind != \"Service\" || request.operation == \"DELETE\" || (variables.svcSelector == {\"app\": variables.server} && !variables.svcExternalIPs && variables.svcType in [\"ClusterIP\", \"NodePort\"])',
 '!variables.proxy || request.kind.kind != \"Service\" || ((request.operation == \"CREATE\" || oldObject.metadata.?ownerReferences.orValue([]).all(o, o.kind == \"StatefulSet\" && o.name == variables.server)) && (request.operation == \"DELETE\" || object.metadata.?ownerReferences.orValue([]).all(o, o.kind == \"StatefulSet\" && o.name == variables.server)))'], x['validations']
# D5 (#1025): an allow list of volume types, with its own message
vol=[v for v in x['validations'] if 'volumes.orValue([]).all(v, has(v.emptyDir)' in v['expression']]
assert len(vol)==1 and vol[0]['message']=='the StatefulSet of an MCP server may have only emptyDir, configMap, downwardAPI, projected and secret volumes', vol
assert not [v for v in x['validations'] if 'has(v.csi)' in v['expression']]
assert bnd['ambit-mcpserver-proxy-accounts']['matchResources']==bnd['ambit-component-accounts']['matchResources']
q=pols['ambit-mcpserver-secrets']
assert q['paramKind']=={'apiVersion':'toolhive.stacklok.dev/v1beta1','kind':'MCPServer'}, q['paramKind']
assert q['matchConstraints']['resourceRules']==[{'apiGroups':['apps'],'apiVersions':['v1'],'operations':['CREATE','UPDATE'],'resources':['statefulsets']}], q['matchConstraints']
assert q['matchConstraints']['namespaceSelector']==bnd['ambit-mcpserver-secrets']['matchResources']['namespaceSelector']==bnd['ambit-component-accounts']['matchResources']['namespaceSelector'], q['matchConstraints']
for n in ('ambitSA','parts','operator','proxy','server'):
  assert var('ambit-mcpserver-secrets',n)==var('ambit-mcpserver-proxy-accounts',n), n
assert var('ambit-mcpserver-secrets','podSpec')=='object.spec.template.spec'
assert var('ambit-mcpserver-secrets','containers')=='variables.podSpec.containers + variables.podSpec.?initContainers.orValue([])'
assert [v['expression'] for v in q['validations']]==['!variables.proxy || params.metadata.name != variables.server || ( size(variables.podSpec.?imagePullSecrets.orValue([])) == 0 && variables.podSpec.?volumes.orValue([]).all(v, has(v.emptyDir) || has(v.configMap) || has(v.downwardAPI) || (has(v.projected) && v.projected.?sources.orValue([]).all(s, has(s.configMap) || has(s.downwardAPI) || (has(s.serviceAccountToken) && !has(s.serviceAccountToken.audience)) || has(s.clusterTrustBundle)))) && variables.containers.all(c, c.?envFrom.orValue([]).all(e, !has(e.secretRef)) && c.?env.orValue([]).all(e, !has(e.valueFrom) || !has(e.valueFrom.secretKeyRef) || params.?spec.?secrets.orValue([]).exists(s, s.name == e.valueFrom.secretKeyRef.name && s.key == e.valueFrom.secretKeyRef.key))))'], q['validations']
assert bnd['ambit-mcpserver-secrets']['paramRef']=={'selector':{},'parameterNotFoundAction':'Allow'}, bnd['ambit-mcpserver-secrets']
assert bnd['ambit-mcpserver-secrets']['matchResources']==bnd['ambit-component-accounts']['matchResources']
t=pols['ambit-toolhive-workload-secrets']
assert t['matchConstraints']['resourceRules']==[
 {'apiGroups':['apps'],'apiVersions':['v1'],'operations':['CREATE','UPDATE'],'resources':['deployments','statefulsets','daemonsets','replicasets']},
 {'apiGroups':['batch'],'apiVersions':['v1'],'operations':['CREATE','UPDATE'],'resources':['jobs','cronjobs']},
 {'apiGroups':[''],'apiVersions':['v1'],'operations':['CREATE','UPDATE'],'resources':['pods','pods/ephemeralcontainers','replicationcontrollers','serviceaccounts']}], t['matchConstraints']
for n in ('ambitSA','parts','operator','ownNames','ownPrefixes'):
  assert var('ambit-toolhive-workload-secrets',n)==var('ambit-mcpserver-proxy-accounts',n), n
assert var('ambit-toolhive-workload-secrets','writer')=='variables.ambitSA && (request.userInfo.username == variables.operator || (size(variables.parts) == 4 && variables.parts[3].endsWith(\"-proxy-runner\")))'
assert var('ambit-toolhive-workload-secrets','spec')==var('ambit-component-accounts','spec')
assert var('ambit-toolhive-workload-secrets','containers')=='variables.spec.containers + variables.spec.?initContainers.orValue([]) + variables.spec.?ephemeralContainers.orValue([])'
assert var('ambit-toolhive-workload-secrets','account')=='request.kind.kind == \"ServiceAccount\"'
vs=t['validations']
assert len(vs)==2 and vs[0]['message']=='a workload that the ToolHive operator or an MCP server proxy writes may not use a Secret that Ambit uses itself', vs
E0='!variables.writer || variables.account || (variables.containers.all(c, c.?env.orValue([]).all(e, !has(e.valueFrom) || !has(e.valueFrom.secretKeyRef) || !(e.valueFrom.secretKeyRef.?name.orValue(\"\") in variables.ownNames || variables.ownPrefixes.exists(p, e.valueFrom.secretKeyRef.?name.orValue(\"\").startsWith(p)))) && c.?envFrom.orValue([]).all(e, !has(e.secretRef) || !(e.secretRef.?name.orValue(\"\") in variables.ownNames || variables.ownPrefixes.exists(p, e.secretRef.?name.orValue(\"\").startsWith(p))))) && variables.spec.?imagePullSecrets.orValue([]).all(r, !(r.?name.orValue(\"\") in variables.ownNames || variables.ownPrefixes.exists(p, r.?name.orValue(\"\").startsWith(p)))) && variables.spec.?volumes.orValue([]).all(v, (!has(v.secret) || !(v.secret.?secretName.orValue(\"\") in variables.ownNames || variables.ownPrefixes.exists(p, v.secret.?secretName.orValue(\"\").startsWith(p)))) && (!has(v.projected) || v.projected.?sources.orValue([]).all(s, !has(s.secret) || !(s.secret.?name.orValue(\"\") in variables.ownNames || variables.ownPrefixes.exists(p, s.secret.?name.orValue(\"\").startsWith(p)))))))'
def own(e): return '(%s in variables.ownNames || variables.ownPrefixes.exists(p, %s.startsWith(p)))'%(e,e)
PLUG=['(!has(v.%s) || !%s)'%(t,own('v.%s.?%s.orValue(\"\")'%(t,f))) for t,f in [('csi','nodePublishSecretRef.?name'),('flexVolume','secretRef.?name'),('cephfs','secretRef.?name'),('rbd','secretRef.?name'),('iscsi','secretRef.?name'),('azureFile','secretName'),('cinder','secretRef.?name'),('scaleIO','secretRef.?name'),('storageos','secretRef.?name')]]
assert vs[0]['expression']==E0[:-2]+' && '+' && '.join(PLUG)+'))', vs[0]['expression']
assert vs[1]['message']=='a service account that the ToolHive operator or an MCP server proxy writes may not list a Secret that Ambit uses itself'
assert vs[1]['expression']=='!variables.writer || !variables.account || (dyn(object).?imagePullSecrets.orValue([]).all(r, !(r.?name.orValue(\"\") in variables.ownNames || variables.ownPrefixes.exists(p, r.?name.orValue(\"\").startsWith(p)))) && dyn(object).?secrets.orValue([]).all(r, !(r.?name.orValue(\"\") in variables.ownNames || variables.ownPrefixes.exists(p, r.?name.orValue(\"\").startsWith(p)))))', vs[1]['expression']
assert bnd['ambit-toolhive-workload-secrets']['matchResources']==bnd['ambit-component-accounts']['matchResources']
r8=pols['ambit-toolhive-secret-refs']
assert r8['matchConstraints']['resourceRules']==[{'apiGroups':['toolhive.stacklok.dev'],'apiVersions':['*'],'operations':['CREATE','UPDATE'],'resources':['mcpservers','embeddingservers','mcpexternalauthconfigs','mcpoidcconfigs','mcpregistries','mcpremoteproxies','mcpserverentries','mcptelemetryconfigs','mcpwebhookconfigs','virtualmcpservers']}], r8['matchConstraints']
assert var('ambit-toolhive-secret-refs','server')=='request.kind.kind == \"MCPServer\"'
assert var('ambit-toolhive-secret-refs','unchanged')=='request.operation == \"UPDATE\" && object.?spec == oldObject.?spec'
assert [v['expression'] for v in r8['validations']]==['variables.server || variables.unchanged']+['!variables.server || variables.unchanged || '+e for e in ['!object.?spec.?sessionStorage.?passwordRef.hasValue()','!object.?spec.?sessionStorage.?tls.?caCertSecretRef.hasValue()','size(object.?spec.?resourceOverrides.?proxyDeployment.?imagePullSecrets.orValue([])) == 0','!object.?spec.?oidcConfigRef.hasValue()','!object.?spec.?externalAuthConfigRef.hasValue()','!object.?spec.?authServerRef.hasValue()','!object.?spec.?webhookConfigRef.hasValue()','!object.?spec.?telemetryConfigRef.hasValue()']], r8['validations']
assert all('Ambit does not use' in (v.get('message') or v['messageExpression']) for v in r8['validations'])
for f in ['spec.sessionStorage.passwordRef','spec.sessionStorage.tls.caCertSecretRef','spec.resourceOverrides.proxyDeployment.imagePullSecrets','spec.oidcConfigRef','spec.externalAuthConfigRef','spec.authServerRef','spec.webhookConfigRef','spec.telemetryConfigRef']:
  assert sum(1 for v in r8['validations'] if f in v.get('message',''))==1, f
assert bnd['ambit-toolhive-secret-refs']['matchResources']==bnd['ambit-component-accounts']['matchResources']
# 9. ambit-workload-creators: the allow list per creator (the ToolHive operator, the account of an MCP server proxy, the agentgateway controller)
w=pols['ambit-workload-creators']
assert w['matchConstraints']==c['matchConstraints'], w['matchConstraints']
for n in ('ambitSA','spec','oldSpec','account','oldAccount','sameTemplate','gatewayCreators'):
  assert var('ambit-workload-creators',n)==var('ambit-component-accounts',n), n
for n in ('parts','operator'):
  assert var('ambit-workload-creators',n)==var('ambit-mcpserver-proxy-accounts',n), n
assert var('ambit-workload-creators','operator')=='\"system:serviceaccount:ambit-system:toolhive-operator\"'
assert var('ambit-workload-creators','proxy')=='variables.ambitSA && size(variables.parts) == 4 && variables.parts[3].endsWith(\"-proxy-runner\") && request.userInfo.username != variables.operator && !(request.userInfo.username in variables.gatewayCreators)'
assert var('ambit-workload-creators','server')=='variables.proxy ? variables.parts[3].substring(0, size(variables.parts[3]) - 13) : \"\"'
assert var('ambit-workload-creators','keeps')=='variables.sameTemplate && (request.kind.kind in [\"Pod\", \"Job\", \"CronJob\", \"DaemonSet\"] || dyn(object).spec.?replicas == dyn(oldObject).spec.?replicas)'
assert var('ambit-workload-creators','name')=='object.metadata.name'
assert [v['name'] for v in w['variables']]==['ambitSA','parts','operator','gatewayCreators','proxy','server','spec','oldSpec','account','oldAccount','sameTemplate','keeps','name'], [v['name'] for v in w['variables']]
assert [v['expression'] for v in w['validations']]==[
 'request.userInfo.username != variables.operator || variables.keeps || ((request.operation == \"CREATE\" || variables.oldAccount == variables.account) && ( (request.kind.kind == \"Deployment\" && variables.account == variables.name + \"-proxy-runner\") || (request.kind.kind == \"StatefulSet\" && request.operation == \"CREATE\" && variables.account == variables.name + \"-sa\" && dyn(object).spec.?replicas.orValue(1) == 0)))',
 '!variables.proxy || (request.kind.kind == \"StatefulSet\" && variables.name == variables.server && request.namespace == variables.parts[2] && variables.account == variables.server + \"-sa\")',
 '!(request.userInfo.username in variables.gatewayCreators) || variables.keeps || (request.kind.kind in [\"Deployment\", \"DaemonSet\"] && variables.account == variables.name && (request.operation == \"CREATE\" || variables.oldAccount == variables.account) && !variables.account.endsWith(\"-proxy-runner\") && !variables.account.endsWith(\"-sa\"))',
 '!variables.ambitSA || request.userInfo.username == variables.operator || (!variables.account.endsWith(\"-proxy-runner\") && !variables.oldAccount.endsWith(\"-proxy-runner\")) || (variables.account == variables.oldAccount && variables.sameTemplate)'], w['validations']
assert [v['message'] for v in w['validations']]==[
 'the ToolHive operator may start only the proxy Deployment <server> as <server>-proxy-runner and the StatefulSet <server> as <server>-sa with 0 replicas',
 'the account of an MCP server proxy may start only the StatefulSet of its own server, in its own namespace, as <server>-sa',
 'the agentgateway controller may start only the workload of a gateway: a Deployment or DaemonSet that runs as the account of its own name (not one that ends in -proxy-runner or -sa)',
 'only the ToolHive operator may start a workload as the account of an MCP server proxy (<server>-proxy-runner)'], w['validations']
assert bnd['ambit-workload-creators']['matchResources']==bnd['ambit-component-accounts']['matchResources']
ns=one('Namespace','ambit-system-grants')
assert ns['metadata']['labels']['pod-security.kubernetes.io/enforce']=='baseline', ns" "workload accounts: the nine policies, their expressions and bindings, and the grants namespace level"
# The router policy only where the router exists; the other eight with MCP (the Secrets policy only with it).
for flag in "--set llm.enabled=false" "--set routing.router.enabled=false"; do
  WA_RENDER=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml $flag) wa "assert set(pols)=={'ambit-mcpserver-pod-settings','ambit-component-accounts','ambit-workload-host-settings','ambit-mcpserver-proxy-accounts','ambit-mcpserver-secrets','ambit-toolhive-workload-secrets','ambit-toolhive-secret-refs','ambit-workload-creators'} and set(bnd)==set(pols), (list(pols),list(bnd))" "workload accounts: no router policy with $flag"
done
# The default render (no values file): the seven policies that always apply, and neither the router policy (llm.enabled is false) nor the Secrets policy (mcp.enabled is false).
WA_RENDER=$(helm template ambit charts/ambit -n ambit-system) wa "assert set(pols)=={'ambit-mcpserver-pod-settings','ambit-component-accounts','ambit-workload-host-settings','ambit-mcpserver-proxy-accounts','ambit-toolhive-workload-secrets','ambit-toolhive-secret-refs','ambit-workload-creators'}, list(pols)" "workload accounts: the default render has seven policies"
# Another release name, more gateway namespaces and a grants namespace that looks like a number.
WA_RENDER=$(helm template zz charts/ambit -n ambit-system -f deploy/quickstart.yaml --set 'agentgateway.rbac.gatewayNamespaces={ambit-system,gw2}' --set 'toolhive-operator.operator.rbac.allowedNamespaces={ambit-system,th2}' --set routing.router.replicas=3 --set connections.grantsNamespace=123 --set agentgateway.serviceAccount.name=agw-sa --set toolhive-operator.operator.serviceAccount.name=th-sa) wa "
sel=bnd['ambit-component-accounts']['matchResources']['namespaceSelector']['matchExpressions'][0]['values']
assert sel==['ambit-system','123','gw2','th2'], sel
assert bnd['ambit-mcpserver-proxy-accounts']['matchResources']['namespaceSelector']['matchExpressions'][0]['values']==sel
assert var('ambit-mcpserver-proxy-accounts','ambitSA')==var('ambit-component-accounts','ambitSA')
assert var('ambit-mcpserver-proxy-accounts','operator')=='\"system:serviceaccount:ambit-system:th-sa\"', var('ambit-mcpserver-proxy-accounts','operator')
assert var('ambit-toolhive-workload-secrets','operator')=='\"system:serviceaccount:ambit-system:th-sa\"', var('ambit-toolhive-workload-secrets','operator')
assert var('ambit-toolhive-workload-secrets','ambitSA')==var('ambit-component-accounts','ambitSA')
assert bnd['ambit-toolhive-workload-secrets']['matchResources']['namespaceSelector']['matchExpressions'][0]['values']==sel
assert json.loads(var('ambit-component-accounts','ambitSA').split('.exists')[0])==['system:serviceaccount:ambit-system:','system:serviceaccount:123:','system:serviceaccount:gw2:','system:serviceaccount:th2:']
assert pols['ambit-router-scale-only']['validations'][0]['expression'].endswith('object.spec.?replicas.orValue(0) <= 3)')
comp=json.loads(var('ambit-component-accounts','components'))
assert {'zz-agentgateway','agw-sa','toolhive-operator','th-sa'}<=set(comp) and 'default' not in comp, comp
assert json.loads(var('ambit-component-accounts','gatewayCreators'))==['system:serviceaccount:ambit-system:agw-sa']
assert var('ambit-workload-creators','operator')=='\"system:serviceaccount:ambit-system:th-sa\"' and json.loads(var('ambit-workload-creators','gatewayCreators'))==['system:serviceaccount:ambit-system:agw-sa']
assert bnd['ambit-workload-creators']['matchResources']['namespaceSelector']['matchExpressions'][0]['values']==sel
$WA_SAME9" "workload accounts: release name, extra gateway namespaces, a numeric grants namespace and renamed subchart accounts"
# With the front door the account of its gateway is protected as well; every ServiceAccount that the chart and its subcharts
# render (with OAuth, the guard and MCP on) is in the list.
WA_RENDER=$oa wa "assert json.loads(var('ambit-component-accounts','gatewayAccounts'))==['ambit','ambit-public']
comp=set(json.loads(var('ambit-component-accounts','components')))
sas={x['metadata']['name'] for x in docs if x['kind']=='ServiceAccount'}
assert sas<=comp, sorted(sas-comp)" "workload accounts: every rendered ServiceAccount is a protected component account"
# A release name that contains "agentgateway" gives the agentgateway account the release name itself (its fullname helper).
WA_RENDER=$(helm template my-agentgateway charts/ambit -n ambit-system -f deploy/quickstart.yaml) wa "comp=set(json.loads(var('ambit-component-accounts','components')))
sas={x['metadata']['name'] for x in docs if x['kind']=='ServiceAccount'}
assert sas<=comp and 'my-agentgateway' in sas, sorted(sas-comp)
assert json.loads(var('ambit-component-accounts','gatewayCreators'))==['system:serviceaccount:ambit-system:my-agentgateway']
assert json.loads(var('ambit-workload-creators','gatewayCreators'))==['system:serviceaccount:ambit-system:my-agentgateway']
$WA_SAME9" "workload accounts: a release name that contains agentgateway"
# ... and one that contains toolhive-operator: the operator's account is the one that the subchart renders
WA_RENDER=$(helm template my-toolhive-operator charts/ambit -n ambit-system -f deploy/quickstart.yaml) wa "sas={x['metadata']['name'] for x in docs if x['kind']=='ServiceAccount'}
op=var('ambit-workload-creators','operator').strip('\"').split(':')[-1]
assert op in sas and op.startswith('toolhive-operator'), (op, sorted(sas))
$WA_SAME9" "workload accounts: a release name that contains toolhive-operator"
# Without an account made by the agentgateway chart, its controller runs as "default": that account makes the gateway workloads.
WA_RENDER=$(helm template zz charts/ambit -n ambit-system -f deploy/quickstart.yaml --set agentgateway.serviceAccount.create=false) wa "comp=json.loads(var('ambit-component-accounts','components'))
assert 'default' not in comp, comp
assert json.loads(var('ambit-component-accounts','gatewayCreators'))==['system:serviceaccount:ambit-system:default']
assert json.loads(var('ambit-workload-creators','gatewayCreators'))==['system:serviceaccount:ambit-system:default']
$WA_SAME9" "workload accounts: the agentgateway controller without its own account"
# ... the subchart reads the value as a truth value, so the text "false" keeps the account (and null removes it)
WA_RENDER=$(helm template zz charts/ambit -n ambit-system -f deploy/quickstart.yaml --set-string agentgateway.serviceAccount.create=false) wa "comp=json.loads(var('ambit-component-accounts','components'))
assert json.loads(var('ambit-component-accounts','gatewayCreators'))==['system:serviceaccount:ambit-system:zz-agentgateway'], var('ambit-component-accounts','gatewayCreators')
assert json.loads(var('ambit-workload-creators','gatewayCreators'))==['system:serviceaccount:ambit-system:zz-agentgateway']
$WA_SAME9" "workload accounts: the text false for agentgateway.serviceAccount.create keeps the account"
WA_RENDER=$(helm template zz charts/ambit -n ambit-system -f deploy/quickstart.yaml --set-json agentgateway.serviceAccount.create=null) wa "assert json.loads(var('ambit-component-accounts','gatewayCreators'))==['system:serviceaccount:ambit-system:default']
assert json.loads(var('ambit-workload-creators','gatewayCreators'))==['system:serviceaccount:ambit-system:default']
$WA_SAME9" "workload accounts: agentgateway.serviceAccount.create=null removes the account"
# With Capture on, its account is covered too.
WA_RENDER=$(helm template ambit charts/ambit -n ambit-system -f deploy/quickstart.yaml --set capture.enabled=true --set evidence.enabled=true) wa "comp=set(json.loads(var('ambit-component-accounts','components')))
sas={x['metadata']['name'] for x in docs if x['kind']=='ServiceAccount'}
assert 'ambit-capture' in sas and sas<=comp, sorted(sas-comp)" "workload accounts: the Capture account is protected"
# RBAC guard for the workload account policies: only these roles write to workload, pod, namespace, token or admission APIs. A new
# role (or new rights on one of these APIs) must be reviewed against the policies, and a new role with workload rights needs its entry in the allow
# list of policy 9 (ambit-workload-creators) or a reason why it needs none, so this test fails until the list is changed.
# It also sees the rights that let an account become another account or reach beyond its namespace (issue 804): impersonate on
# users, groups and serviceaccounts, bind and escalate on roles and clusterroles, nodes/proxy, certificatesigningrequests/approval,
# serviceaccounts create, and (#935) impersonate on uids and userextras/*, pods/exec (also the wildcard */exec), persistentvolumes create,
# nodes patch, and rolebindings or clusterrolebindings create outside the pinned ToolHive rules, and the mutating admission policies and
# their bindings (a wildcard counts, in the API group that the right belongs to). The rules of the ToolHive operator's
# role are pinned as a whole: a new ToolHive chart that changes them fails here until a person has read the change.
ROLE_GUARD="W={'create','update','patch','delete','deletecollection','*'}
RES={'pods','pods/exec','pods/ephemeralcontainers','pods/attach','serviceaccounts/token','deployments','statefulsets','daemonsets','replicasets','replicationcontrollers','deployments/scale','statefulsets/scale','replicasets/scale','replicationcontrollers/scale','jobs','cronjobs','namespaces','apiservices','validatingadmissionpolicies','validatingadmissionpolicybindings','validatingwebhookconfigurations','mutatingwebhookconfigurations','mutatingadmissionpolicies','mutatingadmissionpolicybindings','*'}
got={}
for d in docs:
  if d['kind'] in ('Role','ClusterRole'):
    for r in d.get('rules',[]):
      v=set(r.get('verbs',[])); res=set(r.get('resources',[])); hit=sorted(res&RES)
      if hit and (v&W or 'impersonate' in v): got.setdefault(d['metadata']['name'],[]).append((sorted(v),hit,r.get('apiGroups'),r.get('resourceNames')))
want={'agentgateway-ambit-system-deployer','toolhive-operator-manager-role','ambit-controller','ambit-dex'}
assert set(got)==want, ('a role with write rights on workload, pod, namespace, token or admission APIs: review it against the policies, and give it an allow list in policy 9 (ambit-workload-creators) or say why it needs none', sorted(got))
assert got['ambit-controller']==[(['get','list','patch','watch'],['deployments'],['apps'],['ambit-router'])], got['ambit-controller']
assert all(g[2]==['dex.coreos.com'] for g in got['ambit-dex']), got['ambit-dex']
assert [g[1] for g in got['agentgateway-ambit-system-deployer']]==[['daemonsets','deployments']], got['agentgateway-ambit-system-deployer']
def right(r):
  v=set(r.get('verbs',[])); res=set(r.get('resources',[])); g=set(r.get('apiGroups',[])); out=set()
  # Kubernetes matches a resource entry that is *, the name itself, or */<subresource> for the subresource of the name
  def hit(resources): return any(x=='*' or x in resources or (x.startswith('*/') and any('/' in y and y.split('/',1)[1]==x[2:] for y in resources)) for x in res)
  def a(groups,resources,verbs): return bool(g&(groups|{'*'})) and hit(resources) and bool(v&(verbs|{'*'}))
  if a({''},{'users','groups','serviceaccounts'},{'impersonate'}): out.add('impersonate')
  # impersonate on uids and on userextras/<key> (the resource entry userextras/* is a prefix, not a subresource wildcard)
  if bool(g&{'','authentication.k8s.io','*'}) and bool(v&{'impersonate','*'}) and any(x in ('*','uids') or x.startswith('userextras/') or x.startswith('*/') or x=='userextras' for x in res): out.add('impersonate uids or userextras')
  if a({'rbac.authorization.k8s.io'},{'roles','clusterroles'},{'bind','escalate'}): out.add('bind or escalate')
  if a({''},{'nodes/proxy'},{'get','create','update','patch','delete'}): out.add('nodes/proxy')
  if a({'certificates.k8s.io'},{'certificatesigningrequests/approval'},{'update','patch'}): out.add('certificatesigningrequests/approval')
  if a({''},{'serviceaccounts'},{'create'}): out.add('serviceaccounts create')
  if a({''},{'pods/exec'},{'create','get'}): out.add('pods/exec')  # also the wildcard */exec; a WebSocket exec may need get only
  if a({''},{'persistentvolumes'},{'create'}): out.add('persistentvolumes create')
  if a({''},{'nodes'},{'update','patch'}): out.add('nodes patch')
  if a({'rbac.authorization.k8s.io'},{'rolebindings','clusterrolebindings'},{'create'}): out.add('rolebindings create')
  return out
rights={}
for d in docs:
  if d['kind'] in ('Role','ClusterRole'):
    for r in d.get('rules',[]):
      for x in right(r): rights.setdefault(d['metadata']['name'],set()).add(x)
# the agentgateway controller and the ToolHive operator make the accounts of the gateways and MCP servers they start; nothing else here may
assert rights=={'agentgateway-ambit-system-deployer':{'serviceaccounts create'},'toolhive-operator-manager-role':{'serviceaccounts create','rolebindings create'}}, rights
# every binding points at a Role or ClusterRole of this render (not at cluster-admin, admin, edit or system:*), no role is aggregated,
# and the roles that the ToolHive subchart renders are these two
roles={(d['kind'],d['metadata']['name']) for d in docs if d['kind'] in ('Role','ClusterRole')}
for d in docs:
  if d['kind'] in ('RoleBinding','ClusterRoleBinding'): assert (d['roleRef']['kind'],d['roleRef']['name']) in roles, ('binding to a role outside the render', d['metadata']['name'], d['roleRef'])
  if d['kind'] in ('Role','ClusterRole'):
    assert 'aggregationRule' not in d, ('aggregated role', d['metadata']['name'])
    assert not [k for k in d['metadata'].get('labels',{}) if k.startswith('rbac.authorization.k8s.io/aggregate-to-')], ('role that joins an aggregate', d['metadata']['name'])
assert {r for r in roles if r[1].startswith('toolhive-')}=={('ClusterRole','toolhive-operator-manager-role'),('Role','toolhive-operator-leader-election-role')}, sorted(r for r in roles if r[1].startswith('toolhive-'))
th=sorted((','.join(sorted(r['apiGroups'])),','.join(sorted(r['resources'])),','.join(sorted(r['verbs']))) for d in docs if d['kind']=='ClusterRole' and d['metadata']['name']=='toolhive-operator-manager-role' for r in d['rules'] if not r.get('resourceNames') and not r.get('nonResourceURLs'))
assert th==sorted(PIN) and sum(1 for d in docs if d['kind']=='ClusterRole' and d['metadata']['name']=='toolhive-operator-manager-role')==1 and all(not r.get('resourceNames') and not r.get('nonResourceURLs') for d in docs if d['kind']=='ClusterRole' and d['metadata']['name']=='toolhive-operator-manager-role' for r in d['rules']), [x for x in th if x not in PIN]+[x for x in PIN if x not in th]"
TH_PIN="PIN=[
  ('','configmaps,persistentvolumeclaims,secrets,serviceaccounts,services','create,delete,get,list,patch,update,watch'),
  ('','pods','get,list,watch'),
  ('','pods/attach','create,get'),
  ('','pods/log','get'),
  ('apiextensions.k8s.io','customresourcedefinitions','get,list,watch'),
  ('apiextensions.k8s.io','customresourcedefinitions/status','patch,update'),
  ('apps','deployments,statefulsets','create,delete,get,list,patch,update,watch'),
  ('coordination.k8s.io','leases','create,delete,get,list,patch,update,watch'),
  ('events.k8s.io','events','create,patch'),
  ('gateway.networking.k8s.io','gateways,httproutes','get,list,watch'),
  ('rbac.authorization.k8s.io','rolebindings,roles','create,delete,get,list,patch,update,watch'),
  ('toolhive.stacklok.dev','*','get,list,update'),
  ('toolhive.stacklok.dev','embeddingservers,mcpauthzconfigs,mcpexternalauthconfigs,mcpgroups,mcpoidcconfigs,mcpregistries,mcpremoteproxies,mcpservers,mcptoolconfigs,mcpwebhookconfigs,virtualmcpservers','create,delete,get,list,patch,update,watch'),
  ('toolhive.stacklok.dev','embeddingservers/finalizers,mcpauthzconfigs/finalizers,mcpexternalauthconfigs/finalizers,mcpgroups/finalizers,mcpoidcconfigs/finalizers,mcpregistries/finalizers,mcpremoteproxies/finalizers,mcpservers/finalizers,mcptelemetryconfigs/finalizers,mcptoolconfigs/finalizers,mcpwebhookconfigs/finalizers,virtualmcpservers/finalizers','update'),
  ('toolhive.stacklok.dev','embeddingservers/status,mcpauthzconfigs/status,mcpexternalauthconfigs/status,mcpgroups/status,mcpoidcconfigs/status,mcpregistries/status,mcpremoteproxies/status,mcpserverentries/status,mcpservers/status,mcptelemetryconfigs/status,mcptoolconfigs/status,mcpwebhookconfigs/status,virtualmcpservers/status','get,patch,update'),
  ('toolhive.stacklok.dev','mcpserverentries,virtualmcpcompositetooldefinitions','get,list,watch'),
  ('toolhive.stacklok.dev','mcptelemetryconfigs','get,list,patch,update,watch'),
]"
WA_RENDER=$oa wa "$TH_PIN
$ROLE_GUARD" "workload accounts: only the agentgateway deployer, the ToolHive operator, the Ambit controller (the router, by name) and Dex have write rights on workload, pod, namespace or admission APIs; no role can impersonate, bind, escalate, reach nodes/proxy or approve certificate requests, and only the deployer and the ToolHive operator create service accounts; the ToolHive operator's rules are pinned"
# One mutation for each right: the guard must refuse the render once a role holds it. A rule in a new Role, and a changed ToolHive rule.
mutant() { printf '%s\n---\napiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata: { name: zz-mutant }\nrules:\n  - { apiGroups: [%s], resources: [%s], verbs: [%s] }\n' "$oa" "$1" "$2" "$3"; }
for m in "''|users|impersonate" "''|groups|impersonate" "''|serviceaccounts|impersonate" "''|uids|impersonate" "authentication.k8s.io|uids|impersonate" "''|'userextras/*'|impersonate" "authentication.k8s.io|userextras/scopes|impersonate" "authentication.k8s.io|'*/scopes'|impersonate" \
  "''|'*/exec'|create" "''|'*/exec'|get" "''|pods/exec|get" "''|pods/exec|create" "''|persistentvolumes|create" "''|nodes|patch" "rbac.authorization.k8s.io|rolebindings|create" "rbac.authorization.k8s.io|clusterrolebindings|create" \
  "admissionregistration.k8s.io|mutatingadmissionpolicies|create" "admissionregistration.k8s.io|mutatingadmissionpolicybindings|update" "rbac.authorization.k8s.io|roles|bind" "rbac.authorization.k8s.io|clusterroles|escalate" "''|nodes/proxy|get" "''|'*/proxy'|get" "certificates.k8s.io|'*/approval'|update" \
  "certificates.k8s.io|certificatesigningrequests/approval|update" "apiregistration.k8s.io|apiservices|create" "apps|deployments/scale|update" "apps|statefulsets/scale|patch" "''|serviceaccounts|create" "'*'|'*'|'*'" "apps|deployments|create"; do
  IFS='|' read -r g r v <<<"$m"
  if (WA_RENDER=$(mutant "$g" "$r" "$v") wa "$TH_PIN
$ROLE_GUARD" mutant) >/dev/null 2>&1; then echo "FAIL chart: the role guard must refuse a role with $v on $r ($g)"; exit 1; fi
done
# A new role with workload rights fails the guard with a message that names policy 9, where its allow list belongs.
guard_msg=$( (WA_RENDER=$(mutant apps deployments create) wa "$TH_PIN
$ROLE_GUARD" mutant) 2>&1 || true)
grep -qF 'ambit-workload-creators' <<<"$guard_msg" || { echo "FAIL chart: the role guard's message must name policy 9 (ambit-workload-creators): $guard_msg"; exit 1; }
# Bindings and roles of other kinds: a binding to a built-in role, an aggregated role, a role that joins an aggregate, another ToolHive role.
mutdoc() { printf '%s\n---\n%s\n' "$oa" "$1"; }
sa='subjects: [{ kind: ServiceAccount, name: ambit-controller, namespace: ambit-system }]'
for m in "apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: { name: zz-mutant }
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin }
$sa" "apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: { name: zz-mutant, namespace: ambit-system }
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: system:node }
$sa" "apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: { name: zz-mutant }
aggregationRule: { clusterRoleSelectors: [{ matchLabels: { zz: yes } }] }
rules: []" "apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: { name: zz-mutant, labels: { rbac.authorization.k8s.io/aggregate-to-edit: 'true' } }
rules: []" "apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: { name: toolhive-operator-extra }
rules: []"; do
  if (WA_RENDER=$(mutdoc "$m") wa "$TH_PIN
$ROLE_GUARD" mutant) >/dev/null 2>&1; then echo "FAIL chart: the role guard must refuse: $m"; exit 1; fi
done
th_changed=$(uv run --no-project --with pyyaml python -c "import sys,yaml
docs=list(yaml.safe_load_all(sys.stdin))
for d in docs:
  if d and d['kind']=='ClusterRole' and d['metadata']['name']=='toolhive-operator-manager-role':
    [r['verbs'].append('delete') for r in d['rules'] if r['resources']==['pods']]
print(yaml.safe_dump_all(docs))" <<<"$oa")
if (WA_RENDER=$th_changed wa "$TH_PIN
$ROLE_GUARD" mutant) >/dev/null 2>&1; then echo "FAIL chart: the role guard must refuse a changed ToolHive operator rule"; exit 1; fi
# agentgateway.agentgatewayModels.enabled is removed (the model API is always on in agentgateway v1.8): a value that is still set is ignored.
models_off=$(sl --set agentgateway.agentgatewayModels.enabled=false) || { echo "FAIL chart: a leftover agentgateway.agentgatewayModels.enabled=false must still render"; exit 1; }
grep -q 'kind: AgentgatewayModel' <<<"$models_off" && grep -q 'agentgatewaymodels' <<<"$models_off" || { echo "FAIL chart: with agentgateway.agentgatewayModels.enabled=false the model route and the controller's rights on agentgatewaymodels must still be rendered"; exit 1; }
# A policy's cross-namespace backendRef needs a ReferenceGrant, as a route's does (AGW_BACKEND_REF_GRANT_MODE; the default asks for routes only).
grep -A1 -E 'name: AGW_BACKEND_REF_GRANT_MODE$' <<<"$models_off" | grep -q 'value: "route-and-policy"' || { echo "FAIL chart: the agentgateway controller must run with AGW_BACKEND_REF_GRANT_MODE=route-and-policy"; exit 1; }
! grep -rq 'agentgatewayModels' charts/ambit/values.yaml || { echo "FAIL chart: agentgatewayModels is still in values.yaml"; exit 1; }
# C1: the console learns the upstream issuer of each oidc connector whose Dex user ID is the provider's "sub" (AMBIT_DEX_CONNECTOR_ISSUERS), nothing else.
issuers() { helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml --set-json "sso.connectors=$1" --show-only templates/console/deployment.yaml | sed -n 's/^ *- { name: AMBIT_DEX_CONNECTOR_ISSUERS, value: \(.*\) }$/\1/p'; }
want_issuers() { # want_issuers <name> <connectors json> <expected env value or empty>
  local got; got=$(issuers "$2")
  [ "$got" = "$3" ] || { echo "FAIL chart: AMBIT_DEX_CONNECTOR_ISSUERS for $1: got '$got', want '$3'"; exit 1; }
}
want_issuers "oidc without userIDKey" '[{"id":"okta","name":"Okta","type":"oidc","config":{"issuer":"https://acme.okta.test"}}]' '"{\"okta\":\"https://acme.okta.test\"}"'
want_issuers "oidc with userIDKey sub" '[{"id":"okta","type":"oidc","config":{"issuer":"https://acme.okta.test","userIDKey":"sub"}}]' '"{\"okta\":\"https://acme.okta.test\"}"'
want_issuers "oidc with issuerAlias" '[{"id":"okta","type":"oidc","config":{"issuer":"https://disco.okta.test","issuerAlias":"https://acme.okta.test"}}]' '"{\"okta\":\"https://acme.okta.test\"}"'
want_issuers "oidc with userIDKey email" '[{"id":"okta","type":"oidc","config":{"issuer":"https://acme.okta.test","userIDKey":"email"}}]' ''
want_issuers "oidc with a secret reference as issuer" '[{"id":"okta","type":"oidc","config":{"issuer":"$ISSUER"}}]' ''
want_issuers "github" '[{"id":"gh","type":"github","config":{"clientID":"x"}}]' ''
want_issuers "saml" '[{"id":"saml","type":"saml","config":{"ssoURL":"https://x.test"}}]' ''
want_issuers "ldap" '[{"id":"ldap","type":"ldap","config":{"host":"ldap.test:636"}}]' ''
want_issuers "a mix" '[{"id":"gh","type":"github","config":{}},{"id":"okta","type":"oidc","config":{"issuer":"https://acme.okta.test"}},{"id":"b","type":"oidc","config":{"issuer":"https://b.test","userIDKey":"email"}}]' '"{\"okta\":\"https://acme.okta.test\"}"'
want_issuers "no connectors" '[]' ''
# M-1: a Dex google connector is the provider's Google sub at Google's issuer; a microsoft connector is the object ID at the
# tenant's Entra issuer (only a literal tenant GUID names that issuer); an oidc connector configured with userIDKey oid at
# Entra's issuer maps to the same canonical source; an issuer with a trailing slash is normalised to one source.
want_issuers "google" '[{"id":"g","type":"google","config":{"clientID":"x"}}]' '"{\"g\":\"https://accounts.google.com\"}"'
want_issuers "microsoft with a tenant GUID" '[{"id":"ms","type":"microsoft","config":{"clientID":"x","tenant":"11111111-2222-3333-4444-555555555555"}}]' '"{\"ms\":\"https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/v2.0\"}"'
want_issuers "microsoft with an upper-case tenant GUID" '[{"id":"ms","type":"microsoft","config":{"clientID":"x","tenant":"AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"}}]' '"{\"ms\":\"https://login.microsoftonline.com/aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee/v2.0\"}"'
want_issuers "microsoft without a tenant" '[{"id":"ms","type":"microsoft","config":{"clientID":"x"}}]' ''
want_issuers "microsoft with common" '[{"id":"ms","type":"microsoft","config":{"clientID":"x","tenant":"common"}}]' ''
want_issuers "microsoft with a domain tenant" '[{"id":"ms","type":"microsoft","config":{"clientID":"x","tenant":"acme.example"}}]' ''
want_issuers "entra oidc with oid" '[{"id":"entra","type":"oidc","config":{"issuer":"https://login.microsoftonline.com/AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE/v2.0","userIDKey":"oid"}}]' '"{\"entra\":\"https://login.microsoftonline.com/aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee/v2.0\"}"'
want_issuers "entra oidc with oid and upper-case host" '[{"id":"entra","type":"oidc","config":{"issuer":"https://LOGIN.MICROSOFTONLINE.COM/AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE/v2.0","userIDKey":"oid"}}]' '"{\"entra\":\"https://login.microsoftonline.com/aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee/v2.0\"}"'
want_issuers "entra oidc with sub" '[{"id":"entra","type":"oidc","config":{"issuer":"https://login.microsoftonline.com/AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE/v2.0"}}]' ''
want_issuers "entra oidc with sub and upper-case host" '[{"id":"entra","type":"oidc","config":{"issuer":"https://LOGIN.MICROSOFTONLINE.COM/AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE/v2.0"}}]' ''
want_issuers "oidc issuer with a trailing slash" '[{"id":"okta","type":"oidc","config":{"issuer":"https://acme.okta.test/"}}]' '"{\"okta\":\"https://acme.okta.test\"}"'
# C2: X-Ambit-Person is removed from client requests on every route that removes X-Ambit-User (and from the guard's disallowed headers).
# Exception: the public route ambit-mcp-public keeps the 0.8.x 3-header remove list in 0.9.0 because an upgrade from 0.8.x
# applies that HTTPRoute while the frozen 0.8.x ambit-public-routes policy, which requires this exact list, is still present;
# the 0.9.0 policy admits both lists. Nothing on the public route reads X-Ambit-Person.
out_orig=$out
out="$(printf '%s\n---\n%s\n' "$out_orig" "$(helm template ambit charts/ambit -n ambit-system -f charts/ambit/values-kind.yaml -f test/frontdoor/values.yaml -f test/oauth/values.yaml)")"
check 'removed=[]
bad=[]
public_old=[]
def walk(x, route=None):
    if isinstance(x,dict):
        if x.get("kind")=="HTTPRoute": route=x.get("metadata",{}).get("name")
        r=x.get("remove")
        if isinstance(r,list) and "X-Ambit-User" in r:
            removed.append(r)
            if route=="ambit-mcp-public" and "X-Ambit-Person" not in r:
                public_old.append(r)
                if set(r)!={"X-Ambit-User","x-api-key","authorization"}: bad.append(r)
            elif "X-Ambit-Person" not in r: bad.append(r)
        d=x.get("disallowedRequestHeaders")
        if isinstance(d,list) and "x-ambit-user" in d and "x-ambit-person" not in d: bad.append(d)
        for v in x.values(): walk(v, route)
    elif isinstance(x,list):
        for v in x: walk(v, route)
walk(docs)
assert len(removed)>=5 and len(public_old)==2 and not bad, (len(removed),len(public_old),bad)' "C2: X-Ambit-Person is removed where X-Ambit-User is removed (except the 0.8.x public route list)"
out=$out_orig
# The bundled Valkey keeps its counters on a volume (0.10.0). It is a StatefulSet of one, so an update stops the old pod before it
# starts the new one; the Service selects a label that the Deployment of earlier releases does not have, so that pod gets no
# traffic while the upgrade replaces it. The volume never holds the password: users.acl is mounted outside /data.
vkcheck() { # vkcheck WANT(volume fsync | none | absent) DESCRIPTION SET...
  local want=$1 what=$2; shift 2
  helm template ambit charts/ambit -n ambit-system "$@" | uv run --no-project --with pyyaml python -c '
import sys, yaml
want = sys.argv[1]
docs = [d for d in yaml.safe_load_all(sys.stdin) if d]
named = {(d["kind"], d["metadata"]["name"]): d for d in docs}
assert ("Deployment", "ambit-valkey") not in named
if want == "absent":
    assert not [n for k, n in named if n.startswith("ambit-valkey")], [k for k in named if k[1].startswith("ambit-valkey")]
    assert not [d for d in docs if d["kind"] == "Deployment" and d["metadata"]["name"] == "ambit-ratelimit" and d["spec"]["template"]["metadata"].get("annotations")]
    sys.exit()
sts = named["StatefulSet", "ambit-valkey"]["spec"]; pod = sts["template"]["spec"]; c = pod["containers"][0]
labels = sts["template"]["metadata"]["labels"]; selector = named["Service", "ambit-valkey"]["spec"]["selector"]
assert sts["podManagementPolicy"] == "Parallel"
assert sts["replicas"] == 1 and sts.get("updateStrategy", {}).get("type", "RollingUpdate") == "RollingUpdate" and "volumeClaimTemplates" not in sts
assert selector.items() <= labels.items() and not selector.items() <= {"app.kubernetes.io/name": "ambit-valkey"}.items(), selector
assert named["Deployment", "ambit-ratelimit"]["spec"]["template"]["metadata"]["annotations"] == {"ambitproject.dev/store": "statefulset"}
mounts = {m["name"]: m["mountPath"] for m in c["volumeMounts"]}
assert mounts["acl"] == "/etc/valkey" and pod["securityContext"]["fsGroup"] == 999
claims = [n for k, n in named if k == "PersistentVolumeClaim" and n.startswith("ambit-valkey")]
args = c["args"]
if want == "none":
    assert not claims and "data" not in mounts and args[args.index("--appendonly") + 1] == "no" and "--dir" not in args, (claims, args)
    assert c["resources"]["limits"]["memory"] == "128Mi"
    sys.exit()
claim = named["PersistentVolumeClaim", "ambit-valkey-data"]["spec"]
size, fsync = want.split()
assert claim["accessModes"] == ["ReadWriteOnce"] and claim["resources"]["requests"]["storage"] == size and "storageClassName" not in claim, claim
assert mounts["data"] == "/data" and [v for v in pod["volumes"] if v["name"] == "data"][0]["persistentVolumeClaim"] == {"claimName": "ambit-valkey-data"}
assert args[args.index("--appendonly") + 1] == "yes" and args[args.index("--appendfsync") + 1] == fsync and args[args.index("--dir") + 1] == "/data", args
assert c["resources"]["limits"]["memory"] == "256Mi"' "$want" || { echo "FAIL chart: bundled Valkey, $what"; exit 1; }
}
vkcheck absent "limits off" --set limits.enabled=false
vkcheck absent "external Valkey" --set limits.enabled=true --set limits.valkey.external.address=vk.example:6379
vkcheck "1Gi everysec" "volume on, OAuth off" --set limits.enabled=true
vkcheck "2Gi everysec" "volume size from the values" --set limits.enabled=true --set limits.valkey.persistence.size=2Gi
vkcheck "1Gi always" "volume on, OAuth on" "${oav[@]}"
vkcheck "1Gi always" "OAuth on as a text value" "${oav[@]}" --set-string oauth.enabled=True
vkcheck none "volume off" --set limits.enabled=true --set limits.valkey.persistence.enabled=false
vkcheck none "volume off, OAuth on" "${oav[@]}" --set limits.valkey.persistence.enabled=false
# helm upgrade --reuse-values from 0.9.0 has no limits.valkey.persistence: the volume is on.
vkcheck "1Gi everysec" "values of 0.9.0" --set limits.enabled=true --set limits.valkey.persistence=null

rm -f "$W2"
echo "PASS chart"
