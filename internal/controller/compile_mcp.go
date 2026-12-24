package controller

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
)

// MCPBackendName is the AgentgatewayBackend the chart's MCP route sends traffic to. It multiplexes
// every Server; clients see each tool as "<server>_<tool>".
const MCPBackendName = "ambit-mcp"

// PublicMCPBackendName is the backend of the public front door's route: only the Servers an admin put on the front door
// and acknowledged (Server spec.frontDoor). A server that is not a target of it does not exist for a public session.
// No request header decides this: the route names this backend, the private route names MCPBackendName.
const PublicMCPBackendName = "ambit-mcp-public"

// FrontDoorLabel is on the pods of a front-door server, so a network policy lets the public Gateway reach only these.
const FrontDoorLabel = "ambitproject.dev/front-door"

// onFrontDoor reports whether a Server is served through the public front door: marked, acknowledged, and without a
// Connection (a person's own app token is not handed to a hosted agent until the broker checks each agent's consent).
func onFrontDoor(s v1.Server) bool {
	f := s.Spec.FrontDoor
	return f != nil && f.Enabled && f.AcceptUnmaskedServerMessages && s.Spec.Connection == ""
}

// temporaryVolume names the volume of a Server's temporaryFolder.
const temporaryVolume = "ambit-tmp"

// ToolHive's proxy listens here; its Service is mcp-<name>-proxy.
const proxyPort = 8080

// The console's token broker: the gateway asks it for the calling user's token for a Connection.
const (
	BrokerService = "ambit-console"
	BrokerPort    = 8082
)

// serverAccess is who may use one server: on all its tools, and per tool.
type serverAccess struct {
	all   Access
	tools map[string]Access
}

func compileServers(servers []v1.Server, rules []v1.AccessRule) []*unstructured.Unstructured {
	if len(servers) == 0 {
		return nil
	}
	sorted := append([]v1.Server(nil), servers...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	access := accessByServer(sorted, rules)

	var out []*unstructured.Unstructured
	var public []v1.Server
	for _, s := range sorted {
		if _, ok := target(s); !ok {
			continue // a URL that does not parse (the console refuses these; kubectl can still write one): left out
		}
		if s.Spec.URL == "" {
			out = append(out, serverNetworkPolicy(s), mcpServer(s)) // the policy first: the server's pods never start without it
		}
		if s.Spec.Connection != "" {
			out = append(out, connectionPolicy(s))
		}
		if onFrontDoor(s) {
			public = append(public, s)
		}
	}
	out = append(out, mcpBackend(MCPBackendName, sorted, access)...)
	// Only the servers marked for the front door, with the same access rules restricted to them.
	if len(public) > 0 {
		out = append(out, mcpBackend(PublicMCPBackendName, public, access)...)
	}
	return out
}

// joins says whether a server is a target of the gateway: a remote one, or an image server that has answered once.
func joins(s v1.Server) bool {
	return s.Spec.URL != "" || meta.IsStatusConditionTrue(s.Status.Conditions, "Serving")
}

// mcpBackend is one multiplexing backend over servers, and the policy that decides who may call which tool on it.
func mcpBackend(name string, servers []v1.Server, access map[string]*serverAccess) []*unstructured.Unstructured {
	var refs []metav1.OwnerReference
	var targets []any
	var clauses []string
	for _, s := range servers {
		refs = append(refs, metav1.OwnerReference{APIVersion: v1.GroupVersion.String(), Kind: "Server", Name: s.Name, UID: s.UID})
		t, ok := target(s)
		if !ok {
			continue
		}
		// agentgateway opens each session by contacting every target: an image server joins once it has answered
		// (Serving, set by the reconciler), so a booting one does not slow every user's new session.
		if joins(s) {
			targets = append(targets, map[string]any{"name": s.Name, "static": t})
		}
		clauses = append(clauses, serverClauses(s.Name, access[s.Name])...)
	}
	expr := "false"
	if len(clauses) > 0 {
		// An agent's credential carries its own scope (a list of servers and tools): it narrows what the owner's rules allow.
		scope := agentScope()
		if name == PublicMCPBackendName {
			scope = publicAgentScope()
		}
		expr = "(" + strings.Join(clauses, " || ") + ") && (" + scope + ")"
	}
	// ponytail: one expression for every server and tool; CRD limit is 16384 characters, so split
	// into several Allow policies if a catalog ever grows past a few hundred rule entries.
	backend := generated("agentgateway.dev/v1alpha1", "AgentgatewayBackend", name, servers[0].Namespace, map[string]any{
		"mcp": map[string]any{
			// One broken server must not take away every other server's tools.
			"failureMode": "FailOpen",
			"prefixMode":  "Always",
			"targets":     targets,
		},
	})
	policy := generated("agentgateway.dev/v1alpha1", "AgentgatewayPolicy", name+"-access", servers[0].Namespace, map[string]any{
		"targetRefs": []any{map[string]any{"group": "agentgateway.dev", "kind": "AgentgatewayBackend", "name": name}},
		"backend": map[string]any{
			"mcp": map[string]any{"authorization": map[string]any{
				"action": "Allow",
				"policy": map[string]any{"matchExpressions": []any{expr}},
			}},
			// A session opens only after every target has answered: a down one must fail fast, not after ~10 s.
			// Only connection setup (including TLS) is limited; long tool calls and streams are not. 2 s leaves
			// room for a TLS handshake to a remote server in another region.
			"tcp": map[string]any{"connectTimeout": "2s"},
		},
	})
	refuse := mcpRefusePolicy(name, servers[0].Namespace)
	// agentgateway refuses an MCP backend without targets: none while no server runs (the reconciler deletes a
	// previous one). The policies stay, so the backend never comes back before its authorization.
	owners := []*unstructured.Unstructured{policy, refuse}
	if len(targets) > 0 {
		owners = append(owners, backend)
	}
	// Not controller refs: garbage-collected only when the last Server is gone. The public backend's policies have none: the
	// garbage collector could delete them before the backend, and an MCP backend without an authorization rule allows every
	// call (agentgateway). The reconciler deletes the backend first, then the policies.
	for _, o := range owners {
		if o.GetKind() == "AgentgatewayBackend" || name == MCPBackendName {
			o.SetOwnerReferences(refs)
		}
	}
	return owners
}

func accessByServer(servers []v1.Server, rules []v1.AccessRule) map[string]*serverAccess {
	access := map[string]*serverAccess{}
	for _, s := range servers {
		access[s.Name] = &serverAccess{tools: map[string]Access{}}
	}
	for _, r := range rules {
		for _, sa := range r.Spec.Servers {
			a := access[sa.Name]
			if a == nil {
				continue // reported as UnknownServer on the rule
			}
			if len(sa.Tools) == 0 {
				a.all = merge(a.all, r.Spec)
				continue
			}
			for _, tool := range sa.Tools {
				a.tools[tool] = merge(a.tools[tool], r.Spec)
			}
		}
	}
	return access
}

// ServerCEL is the part of the MCP access policy that covers one server, merged from every rule;
// "false" when nobody may use any of its tools. The console shows it next to a rule.
func ServerCEL(servers []v1.Server, rules []v1.AccessRule, name string) string {
	a := accessByServer(servers, rules)[name]
	if a == nil {
		return "false"
	}
	if c := serverClauses(name, a); len(c) > 0 {
		return strings.Join(c, " || ")
	}
	return "false"
}

// Endpoint is the address a server's calls go to: its url, or for an image the Service of ToolHive's proxy.
// A Connection bound to a server (serverURL) names this address, and the token broker and the tool reader
// compare against it.
func Endpoint(s v1.Server) string {
	if s.Spec.URL != "" {
		return s.Spec.URL
	}
	path := "/mcp"
	if s.Spec.Transport == "sse" {
		path = "/sse"
	}
	return fmt.Sprintf("http://mcp-%s-proxy.%s.svc:%d%s", s.Name, s.Namespace, proxyPort, path)
}

// target is where the gateway sends one server's MCP traffic: ToolHive's proxy, or the remote URL.
func target(s v1.Server) (map[string]any, bool) {
	protocol, path := "StreamableHTTP", "/mcp"
	if s.Spec.Transport == "sse" {
		protocol, path = "SSE", "/sse"
	}
	if s.Spec.URL == "" {
		// ToolHive's proxy Service by DNS name, not as a backendRef: agentgateway v1.6.0 rejects the whole shared
		// backend (every user's MCP traffic) while any referenced Service is missing, which this one is for a moment
		// around every create and delete. A host is resolved per connection, so only this server is affected.
		// <ns>.svc, not .svc.cluster.local: the pod's DNS search list completes it for any cluster domain.
		host := "mcp-" + s.Name + "-proxy." + s.Namespace + ".svc"
		return map[string]any{"host": host, "port": int64(proxyPort), "path": path, "protocol": protocol}, true
	}
	// The CRD pattern still lets through a bad port ("host:bad") or escape ("%zz").
	u, err := url.Parse(s.Spec.URL)
	if err != nil || u.Hostname() == "" {
		return nil, false
	}
	port, err := strconv.ParseInt(u.Port(), 10, 64)
	if err != nil && u.Port() != "" {
		return nil, false
	}
	t := map[string]any{"host": u.Hostname(), "protocol": protocol, "path": u.Path}
	if u.Path == "" {
		t["path"] = "/"
	}
	if u.Scheme == "https" {
		if port == 0 {
			port = 443
		}
		t["policies"] = map[string]any{"tls": map[string]any{}} // verify with the system CAs
	} else if port == 0 {
		port = 80
	}
	t["port"] = port
	return t, true
}

// connectionPolicy makes the gateway ask the console's broker (extAuth) for the calling user's own
// token for the app, naming the user by the request identity (key or JWT), and send it upstream as
// Authorization. The user's gateway JWT is never forwarded (the gateway removes it after validation).
// Without a grant the broker adds no token, so only this server drops out of the user's session.
// FailOpen: if the broker is down, these servers fail the same way instead of every session failing.
func connectionPolicy(s v1.Server) *unstructured.Unstructured {
	o := generated("agentgateway.dev/v1alpha1", "AgentgatewayPolicy", "ambit-conn-"+s.Name, s.Namespace, map[string]any{
		"targetRefs": []any{map[string]any{"group": "agentgateway.dev", "kind": "AgentgatewayBackend", "name": MCPBackendName, "sectionName": s.Name}},
		"backend": map[string]any{"extAuth": map[string]any{
			"backendRef":  map[string]any{"name": BrokerService, "port": int64(BrokerPort)},
			"failureMode": "FailOpen",
			"http": map[string]any{
				"path": strconv.Quote("/v1/connection/" + s.Spec.Connection), // a CEL string literal
				// x-ambit-agent comes from the verified credential, never from the client (allowedRequestHeaders is empty, and a
				// client's own header is not copied): the agent's name, or "-" for a person's own key or token. The broker refuses
				// a request without it, so a gateway of an older version gives no connection token to anyone.
				"addRequestHeaders":      map[string]any{"x-ambit-user": principal(), "x-ambit-person": personHeader(), "x-ambit-agent": agentHeader()},
				"allowedRequestHeaders":  []any{},
				"allowedResponseHeaders": []any{"authorization"},
			},
		}},
	})
	o.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: v1.GroupVersion.String(), Kind: "Server", Name: s.Name, UID: s.UID,
		Controller: ptr.To(true), BlockOwnerDeletion: ptr.To(true)}})
	return o
}

func merge(a Access, spec v1.AccessRuleSpec) Access {
	a.AllSignedIn = a.AllSignedIn || spec.AllSignedIn
	a.Groups = append(a.Groups, spec.Groups...)
	a.Users = append(a.Users, spec.Users...)
	return a
}

// normalize sorts and removes duplicate groups and users so the expression is stable.
func normalize(a Access) Access {
	sort.Strings(a.Groups)
	a.Groups = slices.Compact(a.Groups)
	sort.Strings(a.Users)
	a.Users = slices.Compact(a.Users)
	return a
}

// grants reports whether a grants anyone.
func (a Access) grants() bool { return a.AllSignedIn || len(a.Groups) > 0 || len(a.Users) > 0 }

// serverClauses gives one clause for whole-server access, then one per group of tools that share
// the same audience. Access is by the unprefixed tool name, which is what agentgateway evaluates.
func serverClauses(name string, a *serverAccess) []string {
	target := "mcp.tool.target == " + strconv.Quote(name)
	var out []string
	if who := normalize(a.all); who.grants() {
		out = append(out, withWho(target, who))
	}
	byWho := map[string][]string{}
	whoOf := map[string]Access{}
	for tool, acc := range a.tools {
		acc = normalize(acc)
		k := CEL(acc)
		byWho[k] = append(byWho[k], tool)
		whoOf[k] = acc
	}
	type clause struct{ first, text string }
	var cs []clause
	for k, tools := range byWho {
		sort.Strings(tools)
		q := make([]string, len(tools))
		for i, t := range tools {
			q[i] = strconv.Quote(t) // tool names are restricted by the CRD pattern
		}
		match := "mcp.tool.name == " + q[0]
		if len(q) > 1 {
			match = "mcp.tool.name in [" + strings.Join(q, ", ") + "]"
		}
		cs = append(cs, clause{tools[0], withWho(target+" && "+match, whoOf[k])})
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].first < cs[j].first })
	for _, c := range cs {
		out = append(out, c.text)
	}
	return out
}

func withWho(cond string, who Access) string {
	return cond + " && " + CEL(who)
}

func mcpServer(s v1.Server) *unstructured.Unstructured {
	spec := map[string]any{
		"image":     s.Spec.Image,
		"transport": s.Spec.Transport,
		"proxyPort": int64(proxyPort),
	}
	if s.Spec.Transport == "" {
		spec["transport"] = "stdio"
	}
	if s.Spec.MCPPort != 0 {
		spec["mcpPort"] = int64(s.Spec.MCPPort)
	}
	var env, secrets []any
	for _, e := range s.Spec.Env {
		if e.SecretKeyRef != nil {
			// ToolHive mounts the key into the container as the variable named targetEnvName.
			secrets = append(secrets, map[string]any{"name": e.SecretKeyRef.Name, "key": e.SecretKeyRef.Key, "targetEnvName": e.Name})
			continue
		}
		env = append(env, map[string]any{"name": e.Name, "value": e.Value})
	}
	if len(env) > 0 {
		spec["env"] = env
	}
	if len(secrets) > 0 {
		spec["secrets"] = secrets
	}
	if len(s.Spec.Args) > 0 {
		args := make([]any, len(s.Spec.Args)) // unstructured holds []any, not []string
		for i, a := range s.Spec.Args {
			args[i] = a
		}
		spec["args"] = args
	}
	if f := s.Spec.TemporaryFolder; f != nil {
		// ToolHive's own volumes field takes host paths only, so the folder goes through its pod template. The admission
		// policy ambit-mcpserver-pod-settings allows the controller exactly this shape.
		path := f.MountPath
		if path == "" {
			path = "/tmp"
		}
		spec["podTemplateSpec"] = map[string]any{"spec": map[string]any{
			"volumes": []any{map[string]any{"name": temporaryVolume, "emptyDir": map[string]any{"sizeLimit": fmt.Sprintf("%dMi", f.SizeMiB)}}},
			"containers": []any{map[string]any{"name": "mcp", // ToolHive's name for the container that runs the image
				"volumeMounts": []any{map[string]any{"name": temporaryVolume, "mountPath": path}}}},
		}}
	}
	if onFrontDoor(s) {
		// The label on ToolHive's proxy pod (the pod the gateway calls): the network policy ambit-mcp-servers-front-door
		// admits the public Gateway to pods that have it, and to no other server.
		spec["resourceOverrides"] = map[string]any{"proxyDeployment": map[string]any{"podTemplateMetadataOverrides": map[string]any{
			"labels": map[string]any{FrontDoorLabel: "true"}}}}
	}
	o := generated("toolhive.stacklok.dev/v1beta1", "MCPServer", s.Name, s.Namespace, spec)
	o.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: v1.GroupVersion.String(), Kind: "Server", Name: s.Name, UID: s.UID,
		Controller: ptr.To(true), BlockOwnerDeletion: ptr.To(true),
	}})
	return o
}

// NetworkPolicyPrefix names the network policy of each image Server. It cannot equal the chart's policies
// (ambit-mcp-servers, ambit-mcp-servers-backends, ambit-mcp-servers-front-door): none has a dash after "server".
const NetworkPolicyPrefix = "ambit-mcp-server-"

// serverNetworkPolicy admits the proxy pods of one image Server to the pods that run its image, and no other pod.
// ToolHive labels the proxy pods app.kubernetes.io/name=mcpserver and app.kubernetes.io/instance=<name>, and the pods of
// the image app=<name> (both with toolhive=true). The chart's policy ambit-mcp-servers-backends admits nothing to those
// pods; policies add up, so this is the only way in. A stdio server has no network path (the proxy attaches through
// the API server), so it has no rule. A streamable-http or sse server admits its mcpPort (8080 if none is set, as ToolHive does).
func serverNetworkPolicy(s v1.Server) *unstructured.Unstructured {
	spec := map[string]any{
		// DoesNotExist: a proxy pod is labeled app=mcpserver, so a Server named "mcpserver" would select every proxy pod.
		"podSelector": map[string]any{
			"matchLabels":      map[string]any{"app": s.Name, "toolhive": "true"},
			"matchExpressions": []any{map[string]any{"key": "app.kubernetes.io/name", "operator": "DoesNotExist"}},
		},
		"policyTypes": []any{"Ingress"},
		"ingress":     []any{}, // written even when empty, so a rule added by hand is overwritten
	}
	if t := s.Spec.Transport; t == "streamable-http" || t == "sse" {
		rule := map[string]any{"from": []any{map[string]any{"podSelector": map[string]any{"matchLabels": map[string]any{
			"app.kubernetes.io/name": "mcpserver", "app.kubernetes.io/instance": s.Name, "toolhive": "true"}}}}}
		port := int64(8080) // ToolHive's default when the MCPServer has no mcpPort
		if s.Spec.MCPPort != 0 {
			port = int64(s.Spec.MCPPort)
		}
		rule["ports"] = []any{map[string]any{"port": port}}
		spec["ingress"] = []any{rule}
	}
	o := generated("networking.k8s.io/v1", "NetworkPolicy", NetworkPolicyPrefix+s.Name, s.Namespace, spec)
	o.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: v1.GroupVersion.String(), Kind: "Server", Name: s.Name, UID: s.UID,
		Controller: ptr.To(true), BlockOwnerDeletion: ptr.To(true),
	}})
	return o
}

// generated builds an object with only Ambit's own labels (GitOps rule 1: no Argo CD metadata).
func generated(apiVersion, kind, name, ns string, spec map[string]any) *unstructured.Unstructured {
	o := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	o.SetAPIVersion(apiVersion)
	o.SetKind(kind)
	o.SetName(name)
	o.SetNamespace(ns)
	o.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "ambit"})
	return o
}

// EffectiveAccess summarises who may use one server, for the console's "pick tools" step.
type EffectiveAccess struct {
	AllSignedIn bool                `json:"allSignedIn"`
	Groups      []string            `json:"groups"`
	Users       []string            `json:"users"`
	AllTools    bool                `json:"allTools"`  // some rule grants every tool, including ones added later
	Tools       map[string][]string `json:"tools"`     // tool → groups granted it by name
	ToolUsers   map[string][]string `json:"toolUsers"` // tool → users granted it by name
}

// ServerAccess reads the same merged access the gateway policy is built from (accessByServer), and
// is empty for a Server the reconciler leaves out: refused by BindServers, or with a URL that does not parse.
func ServerAccess(servers []v1.Server, conns []v1.Connection, rules []v1.AccessRule, name string) EffectiveAccess {
	out := EffectiveAccess{Groups: []string{}, Users: []string{}, Tools: map[string][]string{}, ToolUsers: map[string][]string{}}
	kept, _ := BindServers(servers, conns)
	i := slices.IndexFunc(kept, func(s v1.Server) bool { return s.Name == name })
	if i < 0 {
		return out
	}
	if _, ok := target(kept[i]); !ok {
		return out
	}
	a := accessByServer(kept, rules)[name]
	groups, users := map[string]bool{}, map[string]bool{}
	add := func(x Access) {
		out.AllSignedIn = out.AllSignedIn || x.AllSignedIn
		for _, g := range x.Groups {
			groups[g] = true
		}
		for _, u := range x.Users {
			users[u] = true
		}
	}
	if a.all.grants() {
		out.AllTools = true
		add(a.all)
	}
	for tool, x := range a.tools {
		add(x)
		out.Tools[tool] = append([]string{}, x.Groups...)
		out.ToolUsers[tool] = append([]string{}, x.Users...)
	}
	for g := range groups {
		out.Groups = append(out.Groups, g)
	}
	for u := range users {
		out.Users = append(out.Users, u)
	}
	sort.Strings(out.Groups)
	sort.Strings(out.Users)
	return out
}

// OnFrontDoor reports whether a Server is served through the public front door.
func OnFrontDoor(s v1.Server) bool { return onFrontDoor(s) }

// PersonMayUse says whether the rules give a person (by email and groups) at least one tool of a server: the same merge the
// gateway policy is made from, read for one person. A service account (<name>@svc.ambit.internal) is never granted by allSignedIn.
func PersonMayUse(servers []v1.Server, conns []v1.Connection, rules []v1.AccessRule, name, email string, groups []string) bool {
	kept, _ := BindServers(servers, conns)
	i := slices.IndexFunc(kept, func(s v1.Server) bool { return s.Name == name })
	if i < 0 {
		return false
	}
	if _, ok := target(kept[i]); !ok {
		return false
	}
	a := accessByServer(kept, rules)[name]
	if a == nil {
		return false
	}
	covers := func(x Access) bool {
		if x.AllSignedIn && !strings.HasSuffix(email, "@svc.ambit.internal") {
			return true
		}
		return slices.Contains(x.Users, email) || slices.ContainsFunc(groups, func(g string) bool { return slices.Contains(x.Groups, g) })
	}
	if covers(a.all) {
		return true
	}
	for _, x := range a.tools {
		if covers(x) {
			return true
		}
	}
	return false
}
