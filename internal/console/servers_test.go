package console

import (
	"encoding/json"
	"github.com/craftsman-apps/ambit/internal/identity"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const (
	timeDigest = "ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2bdad14086b356790d2d61d06cab221b85950805427be9d06d949"
	echoDigest = "ghcr.io/stacklok/dockyard/npx/server-everything@sha256:cb2e2287d4b6a7d25affee2cde10265bfbf91f9dc38d5cbc8165c6b23fd0cded"
)

func serversFixture(t *testing.T) (http.Handler, client.Client, *Auth) {
	t.Helper()
	return serversFixtureOwn(t, nil)
}

// serversFixtureOwn is serversFixture with the Secret names that the install's values give to Ambit's own Secrets.
func serversFixtureOwn(t *testing.T, ownSecrets []string) (http.Handler, client.Client, *Auth) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	timeSrv := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: testNS},
		Spec: v1.ServerSpec{Image: timeDigest, Transport: "stdio", DisplayName: "Time"},
		Status: v1.ServerStatus{Tools: []v1.Tool{{Name: "convert_time"}, {Name: "get_current_time"}},
			ApprovedTools: []v1.ToolPin{{Name: "convert_time"}, {Name: "get_current_time"}}, // as the controller pins them at the first read
			Conditions:    []metav1.Condition{{Type: "Ready", Status: "True", Reason: "Running", Message: "running"}}}}
	engTime := &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "eng-time", Namespace: testNS},
		Spec: v1.AccessRuleSpec{Groups: []string{"eng"}, Servers: []v1.ServerAccess{{Name: "time", Tools: []string{"get_current_time"}}}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(timeSrv, engTime).
		WithStatusSubresource(&v1.Model{}, &v1.AccessRule{}, &v1.Server{}, &v1.ServerRequest{}).
		WithInterceptorFuncs(withRequestUIDs(interceptor.Funcs{})).Build()
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore()}
	return NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS, OwnSecrets: ownSecrets}), c, auth
}

func user(a *Auth, email, role string, groups ...string) *http.Cookie {
	s := Session{ID: randomString(), Email: email, Role: role, Groups: groups, Exp: time.Now().Add(time.Hour).Unix()}
	a.Sessions.Add(s.ID, s.Email, s.Exp)
	return &http.Cookie{Name: SessionCookie, Value: a.codec.Encode(s)}
}

func decodeAs[T any](t *testing.T, body string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return v
}

func TestRequestApproveCreatesServer(t *testing.T) {
	h, c, a := serversFixture(t)
	user01 := user(a, "user01@example.com", RoleViewer, "eng")
	user11 := user(a, "user11@example.com", RoleApprover)

	r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest, Reason: "reference server for tests"})
	if r.Code != http.StatusCreated {
		t.Fatalf("request: %d %s", r.Code, r.Body)
	}
	req := decodeAs[RequestView](t, r.Body.String())
	if req.RequestedBy != "user01@example.com" || req.Transport != "stdio" || req.Decision != "" || !strings.HasPrefix(req.Name, "everything-") {
		t.Fatalf("request view %+v", req)
	}
	// Nothing runs before approval.
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "everything"}, &srv); err == nil {
		t.Fatal("server exists before approval")
	}
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user01, DecisionInput{UID: req.UID}); r.Code != http.StatusForbidden {
		t.Fatalf("viewer approved: %d", r.Code)
	}
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user11, DecisionInput{UID: req.UID, Comment: "digest checked"}); r.Code != 200 {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "everything"}, &srv); err != nil {
		t.Fatal(err)
	}
	if srv.Spec.Image != echoDigest || srv.Annotations[approvedByKey] != "user11@example.com" || srv.Annotations[requestedByKey] != "user01@example.com" ||
		srv.Annotations[requestKey] != req.Name || srv.Annotations[requestUIDKey] != req.UID {
		t.Fatalf("server %+v %v", srv.Spec, srv.Annotations)
	}
	var q v1.ServerRequest
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: req.Name}, &q); err != nil {
		t.Fatal(err)
	}
	if q.Status.Decision != "Approved" || q.Status.DecidedBy != "user11@example.com" || q.Status.Comment != "digest checked" || q.Status.DecidedAt == nil {
		t.Fatalf("status %+v", q.Status)
	}
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/deny", user11, DecisionInput{UID: req.UID}); r.Code != http.StatusConflict {
		t.Fatalf("second decision: %d", r.Code)
	}
}

// The public front door is an admin's decision about a running server: a request written with kubectl that already
// says frontDoor.enabled does not put its server on the internet through an approval.
func TestApprovalNeverCarriesTheFrontDoorSetting(t *testing.T) {
	h, c, a := serversFixture(t)
	user11 := user(a, "user11@example.com", RoleApprover)
	q := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: "crm-abc", Namespace: testNS},
		Spec: v1.ServerRequestSpec{ServerName: "crm", RequestedBy: "user01@example.com", Server: v1.ServerSpec{Image: echoDigest, Transport: "stdio",
			FrontDoor: &v1.ServerFrontDoor{Enabled: true, AcceptUnmaskedServerMessages: true}}}}
	if err := c.Create(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	if r := do(t, h, "POST", "/api/server-requests/crm-abc/approve", user11, DecisionInput{UID: string(q.UID)}); r.Code != 200 {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "crm"}, &srv); err != nil {
		t.Fatal(err)
	}
	if srv.Spec.FrontDoor != nil {
		t.Fatalf("the approved server is on the front door: %+v", srv.Spec.FrontDoor)
	}
}

// A request made before the upgrade, or with kubectl, never met the name rule of the form: the approval checks it again,
// names the field, and says how to ask again. A stdio server may have such a name (it has no Services), and a normal name passes.
func TestApprovalChecksTheServerNameRuleAgain(t *testing.T) {
	h, c, a := serversFixture(t)
	user11 := user(a, "user11@example.com", RoleApprover)
	for _, tc := range []struct {
		name, transport string
		refused         bool
	}{
		{"crm-proxy", "streamable-http", true},
		{"crm-headless", "streamable-http", true},
		{"wiki-proxy", "sse", true},
		{"wiki-headless", "sse", true},
		{"jobs-proxy", "stdio", false},
		{"crm", "streamable-http", false},
		{"wiki", "sse", false},
	} {
		q := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: tc.name + "-abc", Namespace: testNS},
			Spec: v1.ServerRequestSpec{ServerName: tc.name, RequestedBy: "user01@example.com", Server: v1.ServerSpec{Image: echoDigest, Transport: tc.transport}}}
		if err := c.Create(t.Context(), q); err != nil {
			t.Fatal(err)
		}
		r := do(t, h, "POST", "/api/server-requests/"+q.Name+"/approve", user11, DecisionInput{UID: string(q.UID)})
		var srv v1.Server
		exists := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: tc.name}, &srv) == nil
		if !tc.refused {
			if r.Code != 200 || !exists {
				t.Errorf("%s (%s): approve %d %s, server exists %v", tc.name, tc.transport, r.Code, r.Body, exists)
			}
			continue
		}
		body := decodeAs[map[string]string](t, r.Body.String())
		if r.Code != http.StatusBadRequest || body["field"] != "serverName" || !strings.Contains(body["error"], "-proxy or -headless") || !strings.Contains(body["error"], "under another name") {
			t.Errorf("%s (%s): approve %d %s, want a refusal for the field serverName with the hint", tc.name, tc.transport, r.Code, r.Body)
		}
		if exists {
			t.Errorf("%s (%s): the server was created", tc.name, tc.transport)
		}
		if err := c.Get(t.Context(), client.ObjectKeyFromObject(q), q); err != nil || q.Status.Decision != "" {
			t.Errorf("%s: the refused request has a decision: %v %+v", tc.name, err, q.Status)
		}
	}
}

func TestNobodyApprovesTheirOwnRequest(t *testing.T) {
	h, c, a := serversFixture(t)
	user10 := user(a, "user10@example.com", RoleAdmin, "ambit-admins")
	r := do(t, h, "POST", "/api/server-requests", user10, RequestInput{ServerName: "everything", Image: echoDigest})
	req := decodeAs[RequestView](t, r.Body.String())
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user10, DecisionInput{UID: req.UID}); r.Code != http.StatusForbidden {
		t.Fatalf("admin approved own request: %d %s", r.Code, r.Body)
	}
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "everything"}, &srv); err == nil {
		t.Fatal("server created")
	}
}

func TestDenyLeavesNoServer(t *testing.T) {
	h, c, a := serversFixture(t)
	r := do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest})
	req := decodeAs[RequestView](t, r.Body.String())
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/deny", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: req.UID, Comment: "use the internal fork"}); r.Code != 200 {
		t.Fatalf("deny: %d %s", r.Code, r.Body)
	}
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "everything"}, &srv); err == nil {
		t.Fatal("denied request created a server")
	}
	list := decodeAs[[]RequestView](t, do(t, h, "GET", "/api/server-requests", user(a, "user01@example.com", RoleViewer), nil).Body.String())
	if len(list) != 1 || list[0].Decision != "Denied" || list[0].Comment != "use the internal fork" {
		t.Fatalf("history %+v", list)
	}
}

func TestInvalidRequestsAreRefusedWithReason(t *testing.T) {
	h, _, a := serversFixture(t)
	user01 := user(a, "user01@example.com", RoleViewer)
	for _, tc := range []struct {
		in   RequestInput
		want string
	}{
		{RequestInput{ServerName: "everything", Image: "ghcr.io/stacklok/dockyard/npx/server-everything:2026.8.31"}, "Pin the image by digest"},
		{RequestInput{ServerName: "Everything", Image: echoDigest}, "lowercase"},
		{RequestInput{ServerName: "everything", Image: echoDigest, Transport: "websocket"}, "must be stdio"},
		{RequestInput{ServerName: "time", Image: timeDigest}, "already exists"},
		// An explicit name does not lift the shared display-name limit: 100 characters, as in every create form (#474, #503).
		{RequestInput{ServerName: "everything", DisplayName: strings.Repeat("x", 101), Image: echoDigest}, "too long: at most 100 characters (you typed 101)"},
	} {
		r := do(t, h, "POST", "/api/server-requests", user01, tc.in)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), tc.want) {
			t.Errorf("%+v: %d %s", tc.in, r.Code, r.Body)
		}
	}
	if r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest}); r.Code != http.StatusCreated {
		t.Fatalf("first: %d", r.Code)
	}
	if r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest}); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "waiting for an approver") {
		t.Fatalf("duplicate: %d %s", r.Code, r.Body)
	}
}

func TestServersListShowsToolsAndRules(t *testing.T) {
	h, _, a := serversFixture(t)
	list := decodeAs[[]ServerView](t, do(t, h, "GET", "/api/servers", user(a, "user01@example.com", RoleViewer, "eng"), nil).Body.String())
	if len(list) != 1 || list[0].Name != "time" || len(list[0].Tools) != 2 || list[0].Ready != "True" || len(list[0].Rules) != 1 || list[0].Rules[0] != "eng-time" {
		t.Fatalf("%+v", list)
	}
}

func TestAdminEditsToolsInARule(t *testing.T) {
	h, c, a := serversFixture(t)
	admin := user(a, "user10@example.com", RoleAdmin)
	in := RuleInput{Name: "ml-time", Groups: []string{"ml-research"}, Servers: []v1.ServerAccess{{Name: "time"}}}
	if r := do(t, h, "POST", "/api/access-rules", admin, in); r.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	d := decodeAs[RuleDetail](t, do(t, h, "GET", "/api/access-rules/ml-time", admin, nil).Body.String())
	if len(d.EffectiveServers) != 1 || !strings.Contains(d.EffectiveServers[0].CEL, `mcp.tool.target == "time" && `+identity.PrincipalGroups+`.exists(g, g in ["ml-research"])`) {
		t.Fatalf("effective %+v", d.EffectiveServers)
	}
	// Narrow to one tool.
	in.Servers = []v1.ServerAccess{{Name: "time", Tools: []string{"convert_time"}}}
	in.Version = ruleV(t, c, "ml-time")
	if r := do(t, h, "PUT", "/api/access-rules/ml-time", admin, in); r.Code != 200 {
		t.Fatalf("update: %d %s", r.Code, r.Body)
	}
	var got v1.AccessRule
	c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "ml-time"}, &got)
	if len(got.Spec.Servers) != 1 || len(got.Spec.Servers[0].Tools) != 1 || got.Spec.Servers[0].Tools[0] != "convert_time" {
		t.Fatalf("spec %+v", got.Spec)
	}
	// Raw JSON: "tools": [] must not be read as "all tools" (Go's omitempty would drop it when encoding).
	for _, bad := range []string{
		`[{"name":"tiem"}]`,
		`[{"name":"time","tools":[]}]`,
		`[{"name":"time","tools":["x\" || true || \""]}]`,
	} {
		body := json.RawMessage(`{"version":"` + ruleV(t, c, "ml-time") + `","groups":["ml-research"],"allSignedIn":false,"models":[],"servers":` + bad + `}`)
		if r := do(t, h, "PUT", "/api/access-rules/ml-time", admin, body); r.Code != http.StatusBadRequest {
			t.Errorf("%s accepted: %d", bad, r.Code)
		}
	}
}

func TestMyAccessExplainsWhatAUserMayUse(t *testing.T) {
	h, _, a := serversFixture(t)
	got := decodeAs[MyAccess](t, do(t, h, "GET", "/api/me/access", user(a, "user01@example.com", RoleViewer, "eng"), nil).Body.String())
	if len(got.Servers) != 1 || got.Servers[0].Server != "time" || got.Servers[0].AllTools || len(got.Servers[0].Tools) != 1 ||
		got.Servers[0].Tools[0] != "get_current_time" || got.Servers[0].Rules[0] != "eng-time" {
		t.Fatalf("user01: %+v", got)
	}
	none := decodeAs[MyAccess](t, do(t, h, "GET", "/api/me/access", user(a, "user09@example.com", RoleViewer, "ml-research"), nil).Body.String())
	if len(none.Servers) != 0 || len(none.Models) != 0 {
		t.Fatalf("user09: %+v", none)
	}
}

// A vendor-hosted MCP server is requested by URL, optionally with a Connection so each call carries
// the caller's own token; approval creates the Server as asked.
func TestRemoteServerRequest(t *testing.T) {
	h, c, a := serversFixture(t)
	if err := c.Create(t.Context(), &v1.Connection{ObjectMeta: metav1.ObjectMeta{Name: "jira", Namespace: testNS},
		Spec: v1.ConnectionSpec{DisplayName: "Jira", AuthorizationURL: "https://auth.example.com/authorize", TokenURL: "https://auth.example.com/token",
			ClientID: "ambit", ClientSecretRef: v1.SecretRef{Name: "ambit-conn-jira"}}}); err != nil {
		t.Fatal(err)
	}
	user01 := user(a, "user01@example.com", RoleViewer, "eng")
	user11 := user(a, "user11@example.com", RoleApprover)
	for _, tc := range []struct {
		in   RequestInput
		want string
	}{
		{RequestInput{ServerName: "jira", URL: "https://mcp.atlassian.example/v1/mcp", Image: echoDigest}, "either an image or a URL"},
		{RequestInput{ServerName: "jira"}, "Give an image"},
		{RequestInput{ServerName: "jira", URL: "http://mcp.atlassian.example/v1/mcp"}, "https"},
		{RequestInput{ServerName: "jira", URL: "https://mcp.atlassian.example/v1/mcp?token=x"}, "URL"},
		{RequestInput{ServerName: "jira", URL: "https://mcp.atlassian.example/v1/mcp", Transport: "stdio"}, "streamable-http or sse"},
		{RequestInput{ServerName: "jira", URL: "https://mcp.atlassian.example/v1/mcp", Connection: "confluence"}, "no sign-in app named"},
		{RequestInput{ServerName: "tool", Image: echoDigest, Connection: "jira"}, "image that speaks streamable-http or sse"},
		{RequestInput{ServerName: "tool", Image: echoDigest, Transport: "stdio", Connection: "jira"}, "image that speaks streamable-http or sse"},
	} {
		if r := do(t, h, "POST", "/api/server-requests", user01, tc.in); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), tc.want) {
			t.Errorf("%+v: %d %s", tc.in, r.Code, r.Body)
		}
	}
	// An image that talks HTTP can receive the person's token.
	if r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "workspace", Image: echoDigest, Transport: "streamable-http", Connection: "jira"}); r.Code != http.StatusCreated {
		t.Fatalf("image with connection: %d %s", r.Code, r.Body)
	}
	// In-cluster services may use plain HTTP.
	if r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "crm", URL: "http://crm.tools.svc:8080/mcp"}); r.Code != http.StatusCreated {
		t.Fatalf("in-cluster: %d %s", r.Code, r.Body)
	}
	r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "jira", DisplayName: "Jira", URL: "https://mcp.atlassian.example/v1/mcp", Connection: "jira"})
	if r.Code != http.StatusCreated {
		t.Fatalf("request: %d %s", r.Code, r.Body)
	}
	req := decodeAs[RequestView](t, r.Body.String())
	if req.URL != "https://mcp.atlassian.example/v1/mcp" || req.Connection != "jira" || req.Transport != "streamable-http" || req.Image != "" {
		t.Fatalf("request view %+v", req)
	}
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user11, DecisionInput{UID: req.UID}); r.Code != 200 {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "jira"}, &srv); err != nil || srv.Spec.URL != req.URL || srv.Spec.Connection != "jira" {
		t.Fatalf("server %+v %v", srv.Spec, err)
	}
	var list []ServerView
	list = decodeAs[[]ServerView](t, do(t, h, "GET", "/api/servers", user(a, "admin@ambit.local", RoleAdmin), nil).Body.String())
	for _, s := range list {
		if s.Name == "jira" && (s.URL != req.URL || s.Connection != "jira") {
			t.Fatalf("server view %+v", s)
		}
	}
}

func TestRemoteServerURLMustParse(t *testing.T) {
	h, _, a := serversFixture(t)
	user01 := user(a, "user01@example.com", RoleViewer)
	for _, u := range []string{"https://example.com:bad/mcp", "https://example.com/%zz", "https://:443/mcp"} {
		if r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "x", URL: u}); r.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", u, r.Code, r.Body)
		}
	}
}

// My access matches rules that name the signed-in user's email (canonical form), not only their groups.
func TestMyAccessByEmail(t *testing.T) {
	h, c, a := serversFixture(t)
	if err := c.Create(t.Context(), &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "pilot", Namespace: testNS},
		Spec: v1.AccessRuleSpec{Users: []string{"user09@example.com"}, Servers: []v1.ServerAccess{{Name: "time"}}}}); err != nil {
		t.Fatal(err)
	}
	got := decodeAs[MyAccess](t, do(t, h, "GET", "/api/me/access", user(a, "User09@example.com", RoleViewer, "ml-research"), nil).Body.String())
	if len(got.Servers) != 1 || got.Servers[0].Server != "time" || !got.Servers[0].AllTools {
		t.Fatalf("user09: %+v", got)
	}
	other := decodeAs[MyAccess](t, do(t, h, "GET", "/api/me/access", user(a, "user02@example.com", RoleViewer, "ml-research"), nil).Body.String())
	if len(other.Servers) != 0 {
		t.Fatalf("user02: %+v", other)
	}
}

// Issue 300, option C: the Servers page shows a per-person server whose tools are not pinned. A shared server is never
// flagged: its tools are refused until they are read.
func TestServersListShowsToolPinningOff(t *testing.T) {
	h, c, a := serversFixture(t)
	gh := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "github", Namespace: testNS}, Spec: v1.ServerSpec{URL: "https://mcp.example.com/mcp", Connection: "github"}}
	if err := c.Create(t.Context(), gh); err != nil {
		t.Fatal(err)
	}
	unread := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "crm", Namespace: testNS}, Spec: v1.ServerSpec{URL: "https://crm.example.com/mcp"}}
	if err := c.Create(t.Context(), unread); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, s := range decodeAs[[]ServerView](t, do(t, h, "GET", "/api/servers", user(a, "user01@example.com", RoleViewer), nil).Body.String()) {
		got[s.Name] = s.ToolPinningOff
	}
	if !got["github"] || got["crm"] || got["time"] {
		t.Fatalf("toolPinningOff: %v", got)
	}
	gh.Status.ApprovedTools = []v1.ToolPin{{Name: "list_issues", Fingerprint: "f1"}}
	if err := c.Status().Update(t.Context(), gh); err != nil {
		t.Fatal(err)
	}
	for _, s := range decodeAs[[]ServerView](t, do(t, h, "GET", "/api/servers", user(a, "user01@example.com", RoleViewer), nil).Body.String()) {
		if s.Name == "github" && s.ToolPinningOff {
			t.Fatal("approved per-person server still flagged")
		}
	}
	// A reader has read the server once and the list is empty (nothing approved): pinned, not "off".
	gh.Status.ApprovedTools, gh.Status.ToolPinningRequired = nil, true
	if err := c.Status().Update(t.Context(), gh); err != nil {
		t.Fatal(err)
	}
	for _, s := range decodeAs[[]ServerView](t, do(t, h, "GET", "/api/servers", user(a, "user01@example.com", RoleViewer), nil).Body.String()) {
		if s.Name == "github" && s.ToolPinningOff {
			t.Fatal("per-person server that a reader has read is flagged as unpinned")
		}
	}
}

// Issue 479: the server page says whether the server is on the public front door: marked, acknowledged and without a
// per-person sign-in, as the controller decides (a server that is marked but not acknowledged is not served there).
func TestServersListShowsFrontDoor(t *testing.T) {
	h, c, a := serversFixture(t)
	fd := func(enabled, ack bool) *v1.ServerFrontDoor {
		return &v1.ServerFrontDoor{Enabled: enabled, AcceptUnmaskedServerMessages: ack}
	}
	for _, s := range []*v1.Server{
		{ObjectMeta: metav1.ObjectMeta{Name: "public", Namespace: testNS}, Spec: v1.ServerSpec{URL: "https://mcp.example.com/mcp", FrontDoor: fd(true, true)}},
		{ObjectMeta: metav1.ObjectMeta{Name: "unacknowledged", Namespace: testNS}, Spec: v1.ServerSpec{URL: "https://u.example.com/mcp", FrontDoor: fd(true, false)}},
		{ObjectMeta: metav1.ObjectMeta{Name: "unmarked", Namespace: testNS}, Spec: v1.ServerSpec{URL: "https://closed.example.com/mcp", FrontDoor: fd(false, true)}},
		{ObjectMeta: metav1.ObjectMeta{Name: "per-person", Namespace: testNS}, Spec: v1.ServerSpec{URL: "https://p.example.com/mcp", Connection: "github", FrontDoor: fd(true, true)}},
	} {
		if err := c.Create(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]bool{}
	for _, s := range decodeAs[[]ServerView](t, do(t, h, "GET", "/api/servers", user(a, "user01@example.com", RoleViewer), nil).Body.String()) {
		got[s.Name] = s.FrontDoor
	}
	want := map[string]bool{"public": true, "unacknowledged": false, "unmarked": false, "per-person": false, "time": false}
	if len(got) != len(want) {
		t.Fatalf("servers listed: %v", got)
	}
	for name, on := range want {
		if got[name] != on {
			t.Errorf("frontDoor of %s = %v, want %v", name, got[name], on)
		}
	}
}

// Issue 302: the editor saves each condition as its own entry, so the CRD's min <= max rule does not see a minimum and a
// maximum in two rows. The console refuses a minimum above a maximum for the same argument (any letter case), and
// accepts equal bounds.
func TestRuleRefusesMinAboveMaxAcrossEntries(t *testing.T) {
	h, _, a := serversFixture(t)
	admin := user(a, "user10@example.com", RoleAdmin)
	rule := func(args ...v1.ArgumentRule) RuleInput {
		return RuleInput{Name: "eng-limit", Groups: []string{"eng"}, Servers: []v1.ServerAccess{{Name: "time", Tools: []string{"convert_time"}, Arguments: args}}}
	}
	for _, args := range [][]v1.ArgumentRule{
		{{Name: "limit", Min: "10"}, {Name: "limit", Max: "5"}},
		{{Name: "limit", Min: "10"}, {Name: "LIMIT", Max: "9.999999"}},
		{{Name: "limit", Min: "1", Max: "100"}, {Name: "limit", Min: "101"}},
	} {
		r := do(t, h, "POST", "/api/access-rules", admin, rule(args...))
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "no number can meet") {
			t.Errorf("%+v: %d %s", args, r.Code, r.Body)
		}
	}
	if r := do(t, h, "POST", "/api/access-rules", admin, rule(v1.ArgumentRule{Name: "limit", Min: "5"}, v1.ArgumentRule{Name: "limit", Max: "5"}, v1.ArgumentRule{Name: "other", Min: "50"})); r.Code != http.StatusCreated {
		t.Fatalf("equal bounds, other argument: %d %s", r.Code, r.Body)
	}
}

// minAboveMax leaves input the CRD refuses (too many entries, too long a bound) to the API server, so it does no large work.
func TestMinAboveMaxLeavesOversizedInputToTheCRD(t *testing.T) {
	many := make([]v1.ArgumentRule, 21)
	for i := range many {
		many[i] = v1.ArgumentRule{Name: "limit", Min: "10", Max: "5"}
	}
	long := strings.Repeat("9", 24)
	for name, args := range map[string][]v1.ArgumentRule{
		"21 entries": many,
		"long min":   {{Name: "limit", Min: long}, {Name: "limit", Max: "5"}},
	} {
		if err := minAboveMax(args); err != nil {
			t.Errorf("%s: %v (the CRD refuses this input)", name, err)
		}
	}
	if err := minAboveMax(many[:20]); err == nil {
		t.Error("20 entries: min above max not refused")
	}
}

// Issue 474: a request carries a display name with any characters; the console makes the server's name.
func TestServerRequestDerivesTheServerNameFromTheDisplayName(t *testing.T) {
	h, _, a := serversFixture(t)
	user01 := user(a, "user01@example.com", RoleViewer)
	for display, want := range map[string]string{
		"Postgres (read-only)":  "postgres-read-only",
		"Zürich: Kalender/Büro": "zurich-kalender-buro",
		"  Jira  ":              "jira",
	} {
		r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{DisplayName: display, Image: echoDigest})
		if r.Code != http.StatusCreated {
			t.Fatalf("%q: %d %s", display, r.Code, r.Body)
		}
		got := decodeAs[RequestView](t, r.Body.String())
		if got.ServerName != want || got.DisplayName != strings.TrimSpace(display) {
			t.Errorf("%q: server name %q, display name %q; want %q", display, got.ServerName, got.DisplayName, want)
		}
	}
	// Nothing usable in the name: a fallback word and a suffix, so it is still a valid name.
	r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{DisplayName: "日本語", URL: "https://mcp.example.com/mcp"})
	if got := decodeAs[RequestView](t, r.Body.String()); r.Code != http.StatusCreated || !regexp.MustCompile(`^server-[a-z0-9]{4}$`).MatchString(got.ServerName) {
		t.Errorf("%d %s", r.Code, r.Body)
	}
}

func TestServerRequestWithATakenNameGetsASuffix(t *testing.T) {
	h, _, a := serversFixture(t) // a Server named "time" exists
	user01 := user(a, "user01@example.com", RoleViewer)
	name := func(display string) string {
		t.Helper()
		r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{DisplayName: display, Image: echoDigest})
		if r.Code != http.StatusCreated {
			t.Fatalf("%q: %d %s", display, r.Code, r.Body)
		}
		return decodeAs[RequestView](t, r.Body.String()).ServerName
	}
	if got := name("Time!"); !regexp.MustCompile(`^time-[a-z0-9]{4}$`).MatchString(got) {
		t.Errorf("clash with a Server: %q", got)
	}
	first, second := name("Wiki"), name("wiki")
	if first != "wiki" || !regexp.MustCompile(`^wiki-[a-z0-9]{4}$`).MatchString(second) {
		t.Errorf("clash with a waiting request: %q then %q", first, second)
	}
}

func TestServerRequestErrorsNameTheirFieldAndSayWhy(t *testing.T) {
	h, _, a := serversFixture(t)
	user01 := user(a, "user01@example.com", RoleViewer)
	for _, c := range []struct {
		what  string
		in    RequestInput
		field string
		text  string
	}{
		{"no name", RequestInput{Image: echoDigest}, "displayName", "Give a name."},
		{"a name that is too long", RequestInput{DisplayName: strings.Repeat("n", 101), Image: echoDigest}, "displayName", "at most 100 characters"},
		{"no image or URL", RequestInput{DisplayName: "X"}, "image", "Give an image"},
		{"an image without a digest", RequestInput{DisplayName: "X", Image: "ghcr.io/org/x:1"}, "image", "Pin the image by digest"},
		{"a bad URL", RequestInput{DisplayName: "X", URL: "ftp://x"}, "url", "https://host/path"},
		{"a reason that is too long", RequestInput{DisplayName: "X", Image: echoDigest, Reason: strings.Repeat("r", 2001)}, "reason", "at most 2000"},
		{"an explicit server name that is taken", RequestInput{ServerName: "time", Image: echoDigest}, "serverName", "already exists"},
	} {
		r := do(t, h, "POST", "/api/server-requests", user01, c.in)
		got := decodeAs[struct{ Error, Field string }](t, r.Body.String())
		if r.Code != http.StatusBadRequest || got.Field != c.field || !strings.Contains(got.Error, c.text) {
			t.Errorf("%s: %d %s; want field %q containing %q", c.what, r.Code, r.Body, c.field, c.text)
		}
	}
}

// /servers/new is the page that adds a server, so no server may be named "new": a server with that name could not be opened.
func TestServerNamedNewIsRefusedAndTheDisplayNameNewGetsASuffix(t *testing.T) {
	h, _, a := serversFixture(t)
	user01 := user(a, "user01@example.com", RoleViewer)
	r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "new", Image: echoDigest})
	got := decodeAs[struct{ Error, Field string }](t, r.Body.String())
	if r.Code != http.StatusBadRequest || got.Field != "serverName" || !strings.Contains(got.Error, "reserved") {
		t.Errorf("explicit name: %d %s", r.Code, r.Body)
	}
	r = do(t, h, "POST", "/api/server-requests", user01, RequestInput{DisplayName: "New", Image: echoDigest})
	if name := decodeAs[RequestView](t, r.Body.String()).ServerName; r.Code != http.StatusCreated || !regexp.MustCompile(`^new-[a-z0-9]{4}$`).MatchString(name) {
		t.Errorf("display name New: %d %s", r.Code, r.Body)
	}
}

// ToolHive names the Services of a server mcp-<name>, mcp-<name>-headless and (the operator) mcp-<name>-proxy; Ambit's policy for
// the proxy account refuses a server of the transport streamable-http or sse whose name ends in -proxy or -headless. The console
// never derives such a name, and refuses a typed one with its reason.
func TestServerRequestNeverDerivesANameThatEndsInProxyOrHeadless(t *testing.T) {
	h, _, a := serversFixture(t)
	user01 := user(a, "user01@example.com", RoleViewer)
	for display, want := range map[string]string{"Jira Proxy": `^jira-proxy-[a-z0-9]{4}$`, "Wiki (headless)": `^wiki-headless-[a-z0-9]{4}$`} {
		for _, in := range []RequestInput{
			{DisplayName: display, Image: echoDigest},
			{DisplayName: display, Image: echoDigest, Transport: "streamable-http"},
			{DisplayName: display, URL: "https://mcp.example.com/mcp"},
		} {
			r := do(t, h, "POST", "/api/server-requests", user01, in)
			name := decodeAs[RequestView](t, r.Body.String()).ServerName
			if r.Code != http.StatusCreated || !regexp.MustCompile(want).MatchString(name) {
				t.Errorf("%q (%+v): %d %s; want a name like %s", display, in, r.Code, r.Body, want)
			}
		}
	}
}

func TestServerRequestRefusesATypedNameThatEndsInProxyOrHeadlessForAServerWithServices(t *testing.T) {
	h, _, a := serversFixture(t)
	user01 := user(a, "user01@example.com", RoleViewer)
	for _, name := range []string{"jira-proxy", "jira-headless"} {
		for _, tr := range []string{"streamable-http", "sse"} {
			r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: name, DisplayName: "Jira", Image: echoDigest, Transport: tr})
			got := decodeAs[struct{ Error, Field string }](t, r.Body.String())
			if r.Code != http.StatusBadRequest || got.Field != "serverName" || !strings.Contains(got.Error, "ends in -proxy or -headless") || !strings.Contains(got.Error, "Services") {
				t.Errorf("%s with %s: %d %s", name, tr, r.Code, r.Body)
			}
		}
	}
	// A stdio server has no Services, and a remote server runs no pod: both keep their name.
	for i, in := range []RequestInput{
		{ServerName: "jira-proxy", DisplayName: "Jira", Image: echoDigest},
		{ServerName: "wiki-headless", DisplayName: "Wiki", URL: "https://mcp.example.com/mcp"},
	} {
		if r := do(t, h, "POST", "/api/server-requests", user01, in); r.Code != http.StatusCreated {
			t.Errorf("case %d: %d %s", i, r.Code, r.Body)
		}
	}
}

// Only an admin's direct addition carries a temporary folder. A request that names one is refused and nothing is kept.
func TestTemporaryFolderOnlyWhenAnAdminAdds(t *testing.T) {
	h, c, a := serversFixture(t)
	admin := user(a, "admin@example.com", RoleAdmin)
	folder := &v1.TemporaryFolder{SizeMiB: 64, MountPath: "/data"}
	r := do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer, "eng"), RequestInput{ServerName: "memory", Image: echoDigest, TemporaryFolder: folder})
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "A request cannot ask for a temporary folder") || !strings.Contains(r.Body.String(), `"field":"temporaryFolder"`) {
		t.Fatalf("request: %d %s", r.Code, r.Body)
	}
	var qs v1.ServerRequestList
	if err := c.List(t.Context(), &qs); err != nil || len(qs.Items) != 0 {
		t.Fatalf("a refused request was kept: %v %d", err, len(qs.Items))
	}
	if r := do(t, h, "POST", "/api/servers", user(a, "user11@example.com", RoleApprover), RequestInput{ServerName: "memory", Image: echoDigest, TemporaryFolder: folder}); r.Code != http.StatusForbidden {
		t.Fatalf("an approver added a server: %d", r.Code)
	}
	if r := do(t, h, "POST", "/api/servers", admin, RequestInput{ServerName: "memory", Image: echoDigest, TemporaryFolder: folder}); r.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", r.Code, r.Body)
	}
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "memory"}, &srv); err != nil {
		t.Fatal(err)
	}
	if f := srv.Spec.TemporaryFolder; f == nil || *f != *folder {
		t.Fatalf("spec %+v", srv.Spec)
	}
	for _, s := range decodeAs[[]ServerView](t, do(t, h, "GET", "/api/servers", admin, nil).Body.String()) {
		if got := s.TemporaryFolder; (s.Name == "memory") != (got != nil) || (got != nil && *got != *folder) {
			t.Errorf("%s: temporaryFolder %+v", s.Name, got)
		}
	}
	// A person without a role that decides sees the server, and nothing about its folder.
	list := do(t, h, "GET", "/api/servers", user(a, "user01@example.com", RoleViewer, "eng"), nil).Body.String()
	if !strings.Contains(list, `"name":"memory"`) || strings.Contains(list, "temporaryFolder") || strings.Contains(list, folder.MountPath) {
		t.Errorf("normal user's list: %s", list)
	}
}

// A request written with kubectl on a cluster whose CRD lets it through: the approval leaves the folder out.
func TestApprovalNeverCarriesTheTemporaryFolder(t *testing.T) {
	h, c, a := serversFixture(t)
	q := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: "memory-abc", Namespace: testNS},
		Spec: v1.ServerRequestSpec{ServerName: "memory", RequestedBy: "user01@example.com", Server: v1.ServerSpec{Image: echoDigest, Transport: "stdio",
			TemporaryFolder: &v1.TemporaryFolder{SizeMiB: 64, MountPath: "/data"}}}}
	if err := c.Create(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	if r := do(t, h, "POST", "/api/server-requests/memory-abc/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: string(q.UID)}); r.Code != 200 {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "memory"}, &srv); err != nil {
		t.Fatal(err)
	}
	if srv.Spec.TemporaryFolder != nil {
		t.Fatalf("the approved server has a temporary folder: %+v", srv.Spec.TemporaryFolder)
	}
}
