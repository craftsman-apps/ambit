package console

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	limitlist "github.com/craftsman-apps/ambit/internal/budget"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// The answers of the console API for each kind of reader. Every value in the fixture that only some readers may see contains
// "private-", so TestViewsHoldNothingPrivate can search for it. TestViewsAnswers compares the complete answers with
// testdata/views/<reader>.json: after a change that is meant, run `go test ./internal/console -run TestViewsAnswers -update-views`
// and read the diff: each new line is a decision about who may see it.

var updateViews = flag.Bool("update-views", false, "write testdata/views from the current answers")

var viewsTime = metav1.NewTime(time.Date(2026, 10, 11, 8, 0, 0, 0, time.UTC))

const (
	viewerEmail   = "viewer@example.com"
	ownerEmail    = "owner@example.com"
	approverEmail = "approver@example.com"
	rootEmail     = "admin@example.com"
	privateDigest = "private-registry.example/x/y@sha256:" + "0000000000000000000000000000000000000000000000000000000000000000"
)

// viewsRepo is a Git host with one open pull request of a rule change and one of a server request.
type viewsRepo struct{ recordingRepo }

var viewsPRs = map[int]PullRequestState{
	7: {PullRequest: PullRequest{Number: 7, URL: "https://git.example/acme/config/pull/7", Title: "Ambit: add server billing", Branch: "ambit/add-server-billing-1700000000", Author: "private-pr-author"}},
	8: {PullRequest: PullRequest{Number: 8, URL: "https://git.example/acme/config/pull/8", Title: "Ambit: update access rule private-rule", Branch: "ambit/update-accessrule-private-rule-1700000000", Author: "private-pr-author"}},
}

func (r *viewsRepo) OpenPullRequests(context.Context) ([]PullRequest, error) {
	return []PullRequest{viewsPRs[7].PullRequest, viewsPRs[8].PullRequest}, nil
}
func (r *viewsRepo) PullRequestState(_ context.Context, n int) (PullRequestState, error) {
	switch st, ok := viewsPRs[n]; {
	case ok:
		return st, nil
	case n == 9: // a person's own pull request
		return PullRequestState{PullRequest: PullRequest{Number: 9, URL: "https://git.example/acme/config/pull/9", Branch: "private-own-branch"}}, nil
	}
	return PullRequestState{}, errors.New("Get https://private-git-address/repos: 404")
}
func (r *viewsRepo) PullRequestByBranch(context.Context, string) (PullRequestState, bool, error) {
	return PullRequestState{}, false, errors.New("dial tcp private-git-address:443: refused")
}

type viewsFixture struct {
	h       http.Handler
	c       client.Client
	auth    *Auth
	keys    *KeyService
	cat     *Catalog
	cookies map[string]*http.Cookie // viewer, owner, approver, admin
	agent   string                  // the owner's agent
	person  map[string]string       // by email
}

func (f *viewsFixture) cookie(email, role string, groups ...string) *http.Cookie {
	s := Session{ID: randomString(), Sub: "sub-" + role, Email: email, Name: role, Role: role, Groups: groups, Person: f.person[email],
		Exp: time.Now().Add(time.Hour).Unix(), SignedIn: t0.Unix()}
	f.auth.Sessions.AddSession(s)
	return &http.Cookie{Name: SessionCookie, Value: f.auth.codec.Encode(s)}
}

func viewsObjects() []client.Object {
	meta := func(name string, ann map[string]string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: testNS, UID: "uid-" + "1", CreationTimestamp: viewsTime, Annotations: ann}
	}
	ready := func(message string) []metav1.Condition {
		return []metav1.Condition{{Type: "Ready", Status: "True", Reason: "Ready", Message: message, LastTransitionTime: viewsTime}}
	}
	yes := true
	model := func(name string, st v1.ModelStatus) *v1.Model {
		st.Conditions = ready("private-model-message")
		return &v1.Model{ObjectMeta: meta(name, nil), Status: st, Spec: v1.ModelSpec{Provider: "Openrouter", Model: "vendor/" + name, DisplayName: name + " display",
			CredentialsRef: &v1.SecretRef{Name: "private-secret-" + name},
			Price:          &v1.ModelPrice{InputPerMillionTokens: "1", OutputPerMillionTokens: "2"}}}
	}
	crm := &v1.Server{ObjectMeta: meta("crm", map[string]string{requestedByKey: "private-requester@example.com", approvedByKey: "private-approver@example.com"}),
		Spec: v1.ServerSpec{DisplayName: "CRM", URL: "https://private-host.example/mcp", Connection: "jira", Transport: "streamable-http"},
		Status: v1.ServerStatus{
			Tools: []v1.Tool{
				{Name: "get", Description: "Read a customer", Fingerprint: "fp-get", ReadOnlyHint: &yes, Definition: `{"description":"private-definition"}`},
				{Name: "update", Description: "private-changed-description", Fingerprint: "fp-new", ReadOnlyHint: &yes, Definition: `{"description":"private-changed-description"}`},
				{Name: "private-new-tool", Description: "private-new-description", Fingerprint: "fp-x", DestructiveHint: &yes},
			},
			ApprovedTools: []v1.ToolPin{{Name: "get", Fingerprint: "fp-get"}, {Name: "update", Fingerprint: "fp-old"}},
			Conditions: append(ready("served from https://private-host.example/mcp through the gateway"),
				metav1.Condition{Type: "ToolsRead", Status: "False", Reason: "ReadFailed", Message: "private-read-message", LastTransitionTime: viewsTime}),
		}}
	local := &v1.Server{ObjectMeta: meta("local", map[string]string{addedByKey: "private-adder@example.com"}),
		Spec:   v1.ServerSpec{DisplayName: "Local", Image: privateDigest, Transport: "stdio"},
		Status: v1.ServerStatus{Tools: []v1.Tool{{Name: "echo", Description: "private-never-approved"}}, Conditions: ready("private-server-message")}}

	// eng may use nemotron and crm get; everyone may use gemma; private-rule is another team's.
	eng := &v1.AccessRule{ObjectMeta: meta("eng-rule", map[string]string{createdByKey: "private-creator@example.com"}),
		Spec: v1.AccessRuleSpec{DisplayName: "Engineering", Groups: []string{"eng", "private-group"}, Users: []string{"private-user@example.com"},
			Models: []string{"nemotron"}, Servers: []v1.ServerAccess{{Name: "crm", Tools: []string{"get"}, Arguments: []v1.ArgumentRule{{Name: "id", Max: "10"}}}}},
		Status: v1.AccessRuleStatus{Conditions: ready("private-rule-message")}}
	all := &v1.AccessRule{ObjectMeta: meta("all-rule", nil), Spec: v1.AccessRuleSpec{DisplayName: "Everyone", AllSignedIn: true, Models: []string{"gemma"}},
		Status: v1.AccessRuleStatus{Conditions: ready("applied")}}
	other := &v1.AccessRule{ObjectMeta: meta("private-rule", nil), Spec: v1.AccessRuleSpec{DisplayName: "private-rule-name", Groups: []string{"private-group"},
		Models: []string{"secretive"}, Servers: []v1.ServerAccess{{Name: "local"}}}, Status: v1.AccessRuleStatus{Conditions: ready("applied")}}

	request := func(name, server, by, url string, st v1.ServerRequestStatus) *v1.ServerRequest {
		return &v1.ServerRequest{ObjectMeta: meta(name, nil), Status: st,
			Spec: v1.ServerRequestSpec{ServerName: server, RequestedBy: by, Reason: "reason of " + name,
				Server: v1.ServerSpec{DisplayName: server + " display", URL: url, Transport: "streamable-http"}}}
	}
	mine := request("tickets-abcde", "tickets", viewerEmail, "https://tickets.example/mcp",
		v1.ServerRequestStatus{PullRequestBranch: "ambit/add-server-tickets-1700000000"})
	theirs := request("billing-fghij", "billing", "private-asker@example.com", "https://private-billing.example/mcp",
		v1.ServerRequestStatus{Decision: "Denied", DecidedBy: "private-decider@example.com", DecidedAt: &viewsTime, Comment: "private-comment",
			PullRequest: viewsPRs[7].URL})
	// Settings that the form does not send (a request written with kubectl): only the people who may approve read them.
	mine.Spec.Server.Args, mine.Spec.Server.MCPPort = []string{"--private-argument"}, 9000
	theirs.Spec.Server.Args = []string{"--decided-argument"}
	mine.Spec.Server.Env = []v1.ServerEnv{{Name: "MODE", Value: "private-mode"}, {Name: "TOKEN", SecretKeyRef: &v1.SecretKeyRef{Name: "private-env-secret", Key: "token"}}}
	theirs.Spec.Reason = "private-reason"
	theirs.Spec.Server.DisplayName = "private-billing-name"

	conn := &v1.Connection{ObjectMeta: meta("jira", nil), Spec: v1.ConnectionSpec{DisplayName: "Jira", AuthorizationURL: "https://jira.example/authorize",
		TokenURL: "https://private-token-host.example/token", RevocationURL: "http://127.0.0.1:1/private-revoke", ClientID: "private-client",
		ClientSecretRef: v1.SecretRef{Name: "private-conn-secret"}}}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "private-conn-secret", Namespace: "ambit-grants"}, Data: map[string][]byte{"clientSecret": []byte("private-value")}}
	return []client.Object{
		model("gemma", v1.ModelStatus{AllowAllSignedIn: true}),
		model("nemotron", v1.ModelStatus{AllowedGroups: []string{"eng", "private-group"}, AllowedUsers: []string{viewerEmail, "private-user@example.com"}}),
		model("secretive", v1.ModelStatus{AllowedGroups: []string{"private-group"}}),
		crm, local, eng, all, other, mine, theirs, conn, secret, scopeReady(),
	}
}

func newViewsFixture(t *testing.T) *viewsFixture {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(viewsObjects()...).
		WithStatusSubresource(&v1.Model{}, &v1.AccessRule{}, &v1.Server{}, &v1.ServerRequest{}).
		WithInterceptorFuncs(interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if obj.GetUID() == "" { // the fake client assigns none; an agent that runs by itself is bound to its account by it
				obj.SetUID(types.UID(obj.GetName() + "-uid"))
			}
			return c.Create(ctx, obj, opts...)
		}}).Build()
	grants := &GrantStore{Client: c, Namespace: "ambit-grants", Key: []byte("fedcba9876543210fedcba9876543210")}
	clk := &syncClock{t: t0}
	keys := &KeyService{Client: c, Namespace: testNS, Settings: KeySettings{Enabled: true, InactivityDays: 30, MaxDays: 365},
		Services: ServiceSettings{Enabled: true, MaxDays: 90, ExposureDays: 7}, Now: clk.Now, Grants: grants, Agents: defaultAgents, RecordKey: testRecordKey}
	if err := keys.StartTerm(context.Background()); err != nil {
		t.Fatal(err)
	}
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore()}
	approvers := &ApproverStore{Client: c, Namespace: testNS, Now: clk.Now}
	if err := approvers.Record(context.Background(), rootEmail, RoleAdmin); err != nil {
		t.Fatal(err)
	}
	conns := &Connections{Client: c, Namespace: testNS, PublicURL: "https://console.example.com", Codec: auth.codec, Store: grants, Keys: keys,
		Now: clk.Now}
	cat := &Catalog{Client: c, Namespace: testNS, Version: "v0", AccessMode: "enforce", Keys: keys, Approvers: approvers, Conns: conns,
		LLMURL: "http://llm.localtest.me:8080", MCPURL: "http://mcp.localtest.me:8080/mcp",
		Budgets: &Budgets{Client: c, Namespace: testNS, Valkey: Valkey{Addr: "127.0.0.1:1"}, Now: func() time.Time { return viewsTime.Time }},
		GitOps:  &GitOps{Repo: &viewsRepo{}, Repository: "private-org/config", Branch: "private-branch", Dir: "ambit"}}
	f := &viewsFixture{h: NewServer(auth, testSPA, LoginOptions{}, cat), c: c, auth: auth, keys: keys, cat: cat}
	// Each reader holds their address, so that they can own agents and grants.
	person := map[string]string{}
	for _, email := range []string{viewerEmail, ownerEmail, approverEmail, rootEmail} {
		id, err := keys.BindPerson(context.Background(), email, signIn1(srcAcme, "views-"+email), ViaConsole)
		if err != nil {
			t.Fatal(err)
		}
		person[email] = id
	}
	f.person = person
	f.cookies = map[string]*http.Cookie{
		"viewer":   f.cookie(viewerEmail, RoleViewer, "eng"),
		"owner":    f.cookie(ownerEmail, RoleViewer, "eng"),
		"approver": f.cookie(approverEmail, RoleApprover, "ambit-approvers"),
		"admin":    f.cookie(rootEmail, RoleAdmin, "ambit-admins"),
	}
	// Every reader has a broken grant whose error text names an address inside the installation.
	for _, email := range []string{viewerEmail, ownerEmail, approverEmail, rootEmail} {
		if err := grants.Put(context.Background(), &Grant{Email: email, Person: person[email], Connection: "jira", State: grantBrokenState,
			AccessToken: "access-token-value", ConnectedAt: t0, CheckedAt: t0,
			Error: `the provider refused to renew access: Post "http://private-token-host.svc/token": connection refused`}); err != nil {
			t.Fatal(err)
		}
	}
	r := do(t, f.h, "POST", "/api/agents", f.cookies["owner"], map[string]any{"displayName": "Owner Bot", "platform": "grok", "scope": []string{"crm/get"}})
	if r.Code != http.StatusCreated {
		t.Fatalf("create agent: %d %s", r.Code, r.Body)
	}
	f.agent = decodeAs[agentView](t, r.Body.String()).Name
	// An admin made an agent that runs by itself for the owner, with a key: the owner reads both.
	r = do(t, f.h, "POST", "/api/agents", f.cookies["admin"], map[string]any{"mode": "itself", "name": "nightly-report", "displayName": "Nightly report",
		"platform": "grok", "scope": []string{"crm/get"}, "owner": ownerEmail, "group": "eng"})
	if r.Code != http.StatusCreated {
		t.Fatalf("create agent that runs by itself: %d %s", r.Code, r.Body)
	}
	r = do(t, f.h, "POST", "/api/agents/nightly-report/keys", f.cookies["admin"], map[string]any{"name": "nightly", "days": 30})
	if r.Code != http.StatusCreated {
		t.Fatalf("create its key: %d %s", r.Code, r.Body)
	}
	return f
}

// viewRoutes are the GET routes whose answers are compared, as route pattern and the paths that are asked for.
func viewRoutes(agent, person string) map[string][]string {
	return map[string][]string{
		"/api/me":                        {"/api/me"},
		"/api/login-options":             {"/api/login-options"},
		"/api/me/access":                 {"/api/me/access"},
		"/api/me/budget":                 {"/api/me/budget"},
		"/api/models":                    {"/api/models"},
		"/api/access-rules":              {"/api/access-rules"},
		"/api/access-rules/{name}":       {"/api/access-rules/eng-rule", "/api/access-rules/private-rule", "/api/access-rules/no-such-rule"},
		"/api/servers":                   {"/api/servers"},
		"/api/server-requests":           {"/api/server-requests"},
		"/api/server-requests/approvers": {"/api/server-requests/approvers"},
		"/api/config":                    {"/api/config"},
		"/api/changes":                   {"/api/changes"},
		"/api/changes/{number}":          {"/api/changes/7", "/api/changes/8"},
		"/api/connections":               {"/api/connections"},
		"/api/settings/keys":             {"/api/settings/keys"},
		"/api/keys":                      {"/api/keys", "/api/keys?lastUsed=false"},
		"/api/agents":                    {"/api/agents", "/api/agents?all=true"},
		"/api/agents/{name}":             {"/api/agents/" + agent, "/api/agents/nightly-report", "/api/agents/no-such-agent"},
		"/api/usage/agents":              {"/api/usage/agents", "/api/usage/agents?all=true", "/api/usage/agents?agent=" + agent, "/api/usage/agents?agent=no-such-agent"},
		"/api/prices/licence":            {"/api/prices/licence"},
		"/api/people/{id}":               {"/api/people/" + person, "/api/people/p-zzzzzzzzzzzzzzzzzzzzzzzz"},
		"/api/apps/{name}/page":          {"/api/apps/jira/page", "/api/apps/no-such-app/page"},
	}
}

// adminOnlyRoutes answer 403 to every other reader.
var adminOnlyRoutes = []string{
	"/api/admin/key-events", "/api/admin/keys", "/api/admin/oauth/clients", "/api/admin/oauth/signing-key", "/api/admin/service-accounts",
	"/api/apps", "/api/apps/unfinished", "/api/audit", "/api/audit/gaps", "/api/audit/would-refuse", "/api/budgets", "/api/capture", "/api/capture/windows",
	"/api/capture/windows/{name}", "/api/capture/windows/{name}/download", "/api/capture/windows/{name}/steps/{step}/content",
	"/api/dependencies", "/api/evidence", "/api/evidence/access/snapshots", "/api/evidence/agent-stop/{file}", "/api/evidence/{file}",
	"/api/groups", "/api/model-secrets", "/api/models/unfinished", "/api/models/{name}/price", "/api/notifications", "/api/offboarding",
	"/api/offboarding/token", "/api/people/held", "/api/presets", "/api/savings", "/api/servers/{name}/access", "/api/sessions",
	"/api/sessions/most-refused", "/api/sessions/tool-health", "/api/sessions/{group}/{value}/{start}", "/api/usage",
	"/api/usage/breakdown", "/api/usage/summary",
}

// writeRoutes are the routes under /api/ that are not a plain GET, and who may call each: "admin", "approver" (admins too),
// "signed in" (for their own things; the handler checks whose), "key" (the key that the request shows) or "nobody".
var writeRoutes = map[string]string{
	"/api/":          "nobody", // answers 404
	"POST /api/keys": "signed in", "DELETE /api/keys/{id}": "signed in", "DELETE /api/keys/self": "key",
	"DELETE /api/connections/{name}": "signed in", "POST /api/connections/check": "admin",
	"POST /api/agents": "signed in", "PATCH /api/agents/{name}": "signed in", "DELETE /api/agents/{name}": "signed in",
	"POST /api/agents/{name}/keys": "signed in", "POST /api/agents/{name}/stop": "signed in", "POST /api/agents/{name}/start": "signed in",
	"PUT /api/agents/{name}/owner": "admin",
	"POST /api/cli/lookup":         "signed in", "POST /api/cli/requests/{id}/confirm": "signed in", "POST /api/cli/requests/{id}/deny": "signed in",
	"POST /api/test/model/{name}/call": "signed in", "POST /api/test/server/{name}/tools": "signed in", "POST /api/test/server/{name}/call": "signed in",
	"POST /api/server-requests": "signed in", "POST /api/server-requests/{name}/withdraw": "signed in",
	"POST /api/server-requests/{name}/approve": "approver", "POST /api/server-requests/{name}/deny": "approver",
	"POST /api/servers": "admin", "POST /api/servers/{name}/approve-tools": "admin",
	"PUT /api/servers/{name}/tool-reader": "admin", "DELETE /api/servers/{name}/tool-reader": "admin",
	"POST /api/access-rules": "admin", "PUT /api/access-rules/{name}": "admin", "DELETE /api/access-rules/{name}": "admin",
	"POST /api/budgets": "admin", "PUT /api/budgets/{name}": "admin", "DELETE /api/budgets/{name}": "admin",
	"POST /api/models": "admin", "DELETE /api/models/{name}": "admin", "PUT /api/models/{name}/price": "admin",
	"PUT /api/models/{name}/key": "admin", "DELETE /api/models/unfinished/{secret}": "admin",
	"POST /api/apps": "admin", "POST /api/apps/from-preset": "admin", "PUT /api/apps/{name}/bind": "admin", "DELETE /api/apps/{name}": "admin",
	"POST /api/apps/unfinished/{op}/finish": "admin", "DELETE /api/apps/unfinished/{op}": "admin",
	"DELETE /api/admin/keys/{id}": "admin", "DELETE /api/admin/oauth/clients/{id}": "admin",
	"POST /api/admin/oauth/signing-key/emergency-rotation": "admin",
	"POST /api/admin/service-accounts":                     "admin", "DELETE /api/admin/service-accounts/{name}": "admin", "POST /api/admin/service-accounts/{name}/keys": "admin",
	"POST /api/sso/check": "admin", "POST /api/sso/connectors": "admin",
	"POST /api/people/lookup": "admin", "POST /api/people/password": "admin", "POST /api/people/{email}/resolve": "admin",
	"POST /api/capture/erase": "admin", "POST /api/capture/reach": "admin", "POST /api/capture/password": "admin",
	"POST /api/capture/windows": "admin", "POST /api/capture/windows/{name}/stop": "admin", "POST /api/capture/windows/{name}/download": "admin",
	"POST /api/capture/windows/{name}/steps/{step}/content": "admin",
	"POST /api/test/keys/{id}/expire":                       "admin", "POST /api/test/keys/reset-limits": "admin", "POST /api/test/keys/repair": "admin",
	"POST /api/test/agents/{name}/list-only": "admin", "POST /api/test/agents/stop-fill": "admin", "POST /api/test/people/window-end": "admin",
}

// A route that the list says is for admins or approvers refuses everyone else.
func TestWriteRoutesRefuseThoseTheListLeavesOut(t *testing.T) {
	f := newViewsFixture(t)
	f.cat.Audit, f.cat.Evidence, f.cat.Budgets, f.cat.Dependencies = &Audit{}, &EvidenceExports{}, &Budgets{}, &Dependencies{}
	f.cat.SCIM, f.cat.Capture, f.cat.Erase, f.cat.People = &SCIM{}, &CaptureConsole{}, &CaptureErase{}, &People{}
	h := NewServer(f.auth, testSPA, LoginOptions{}, f.cat)
	fill := strings.NewReplacer("{name}", "x", "{step}", "x", "{id}", "x", "{op}", "x", "{secret}", "x", "{email}", "x@example.com")
	out := map[string][]string{"admin": {"viewer", "owner", "approver"}, "approver": {"viewer", "owner"}}
	for route, who := range writeRoutes {
		method, path, _ := strings.Cut(route, " ")
		for _, reader := range out[who] {
			// 404: a route of a part that is switched off, such as the test hooks.
			if r := do(t, h, method, fill.Replace(path), f.cookies[reader], map[string]any{}); r.Code != http.StatusForbidden && r.Code != http.StatusNotFound {
				t.Errorf("%s %s: got %d %s, want 403", reader, route, r.Code, r.Body)
			}
		}
	}
}

// routeRE finds every registration under /api/, with or without a method.
var routeRE = regexp.MustCompile(`\.Handle(?:Func)?\("(?:([A-Z]+) )?(/api/[^"]*)"`)

// A new GET route fails here until somebody says who may see its answer.
func TestEveryReadRouteHasADecision(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found, seen := 0, []string{}
	compared := viewRoutes("x", "p-x")
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range routeRE.FindAllStringSubmatch(string(src), -1) {
			method, path := m[1], m[2]
			if method != "GET" {
				route := strings.TrimSpace(method + " " + path)
				seen = append(seen, route)
				if writeRoutes[route] == "" {
					t.Errorf("%s registers %s: add it to writeRoutes in views_test.go with who may call it", file, route)
				}
				continue
			}
			found++
			if _, ok := compared[path]; !ok && !slices.Contains(adminOnlyRoutes, path) {
				t.Errorf("%s registers GET %s: add it to viewRoutes (its answers are compared) or to adminOnlyRoutes in views_test.go", file, path)
			}
		}
	}
	if found < len(adminOnlyRoutes) {
		t.Fatalf("only %d routes found: the search no longer matches the source", found)
	}
	for route := range writeRoutes {
		if !slices.Contains(seen, route) {
			t.Errorf("writeRoutes lists %s, which the source does not register", route)
		}
	}
}

func TestAdminRoutesRefuseEveryoneElse(t *testing.T) {
	f := newViewsFixture(t)
	// Every optional part is switched on, so that its routes exist; a refused request never reaches the part.
	f.cat.Audit, f.cat.Evidence, f.cat.Budgets, f.cat.Dependencies = &Audit{}, &EvidenceExports{}, &Budgets{}, &Dependencies{}
	f.cat.SCIM, f.cat.Capture, f.cat.Erase, f.cat.People = &SCIM{}, &CaptureConsole{}, &CaptureErase{}, &People{}
	h := NewServer(f.auth, testSPA, LoginOptions{}, f.cat)
	fill := strings.NewReplacer("{name}", "x", "{step}", "x", "{file}", "x.zip", "{group}", "session", "{value}", "x", "{start}", "1")
	for _, route := range adminOnlyRoutes {
		for _, who := range []string{"viewer", "owner", "approver"} {
			if r := do(t, h, "GET", fill.Replace(route), f.cookies[who], nil); r.Code != http.StatusForbidden {
				t.Errorf("%s GET %s: got %d %s, want 403", who, route, r.Code, r.Body)
			}
		}
	}
}

var zonedTimeRE = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d[+-]\d\d:\d\d`)

// answers asks every compared route as one reader and returns the answers by path, with the values that change from run to
// run replaced.
func (f *viewsFixture) answers(t *testing.T, who string) map[string]any {
	t.Helper()
	out := map[string]any{}
	for _, paths := range viewRoutes(f.agent, f.person[viewerEmail]) {
		for _, path := range paths {
			r := do(t, f.h, "GET", path, f.cookies[who], nil)
			var body any
			if strings.HasPrefix(r.Header().Get("Content-Type"), "application/json") {
				if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil {
					t.Fatalf("%s %s: %v: %s", who, path, err, r.Body)
				}
			} else {
				body = "(not JSON)"
			}
			if path == "/api/me" {
				m := body.(map[string]any)
				m["id"], m["exp"] = "ID", "EXP"
			}
			if strings.HasPrefix(path, "/api/agents") {
				replaceKey(body, "version", "VERSION")
				replaceKey(body, "prefix", "PREFIX")
				replaceKey(body, "id", "KEYID")
			}
			raw, _ := json.Marshal(map[string]any{"status": r.Code, "body": body})
			var clean any
			text := strings.ReplaceAll(string(raw), f.agent, "AGENT")
			for email, id := range f.person { // a new random ID in every run
				text = strings.ReplaceAll(text, id, "PERSON-"+email)
			}
			text = zonedTimeRE.ReplaceAllStringFunc(text, func(v string) string { // the machine's time zone
				at, err := time.Parse(time.RFC3339, v)
				if err != nil {
					t.Fatal(err)
				}
				return at.UTC().Format(time.RFC3339)
			})
			_ = json.Unmarshal([]byte(text), &clean)
			key := strings.ReplaceAll(path, f.agent, "AGENT")
			for email, id := range f.person {
				key = strings.ReplaceAll(key, id, "PERSON-"+email)
			}
			out[key] = clean
		}
	}
	return out
}

func replaceKey(v any, key, with string) {
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			if k == key {
				x[k] = with
			} else {
				replaceKey(c, key, with)
			}
		}
	case []any:
		for _, c := range x {
			replaceKey(c, key, with)
		}
	}
}

// withViewsBudget adds one Budget of group eng with counters for the viewer and the owner, so that the route table and the
// reduced-answer test see every field of /api/me/budget.
func (f *viewsFixture) withViewsBudget(t *testing.T) {
	t.Helper()
	if err := f.c.Create(context.Background(), aBudget("eng-budget", v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100), UserRequestsPerDay: ptr.To[int64](10)})); err != nil {
		t.Fatal(err)
	}
	now := viewsTime.Time
	data := map[string]string{
		"ambit:counters-since": "1",
		limitlist.Limit{Scope: "group", What: limitlist.Requests, Window: limitlist.Day, GroupKey: "group"}.Key(budgetDomain, "eng", "", now): "12",
	}
	user := limitlist.Limit{Scope: "user", What: limitlist.Requests, Window: limitlist.Day, GroupKey: "group", UserKey: "user"}
	data[user.Key(budgetDomain, "eng", viewerEmail, now)] = "3"
	data[user.Key(budgetDomain, "eng", ownerEmail, now)] = "4"
	f.cat.Budgets.Now = func() time.Time { return now }
	f.cat.Budgets.Valkey = Valkey{Addr: fakeValkey(t, data)}
}

func TestViewsAnswers(t *testing.T) {
	f := newViewsFixture(t)
	f.withViewsBudget(t)
	for _, who := range []string{"viewer", "owner", "approver", "admin"} {
		got, err := json.MarshalIndent(f.answers(t, who), "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join("testdata", "views", who+".json")
		if *updateViews {
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, append(got, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if string(want) != string(got)+"\n" {
			w, g := strings.Split(string(want), "\n"), strings.Split(string(got), "\n")
			i := 0
			for i < len(w) && i < len(g) && w[i] == g[i] {
				i++
			}
			t.Errorf("%s: the answers differ from %s at line %d.\nwant: %s\ngot:  %s", who, file, i+1,
				strings.Join(w[i:min(i+6, len(w))], "\n"), strings.Join(g[i:min(i+6, len(g))], "\n"))
		}
	}
}

func TestViewsHoldNothingPrivate(t *testing.T) {
	f := newViewsFixture(t)
	f.withViewsBudget(t)
	for _, who := range []string{"viewer", "owner", "approver"} {
		for path, answer := range f.answers(t, who) {
			raw, _ := json.Marshal(answer)
			// A refusal repeats the name that the reader asked for, which is theirs to know.
			text := strings.ReplaceAll(string(raw), "no access rule named private-rule", "")
			// An approver reads every server request to decide on it, the pull request of a request, and the repository it is in.
			if who == "approver" && (path == "/api/server-requests" || path == "/api/changes/7" || path == "/api/config") {
				continue
			}
			if i := strings.Index(text, "private-"); i >= 0 {
				t.Errorf("%s %s holds a private value: ...%s...", who, path, text[max(0, i-60):min(len(text), i+60)])
			}
		}
	}
}

// Asking for one thing by its name, a guessed name or a search gives the same as the lists.
func TestViewsDirectRequests(t *testing.T) {
	f := newViewsFixture(t)
	viewer, approver, admin := f.cookies["viewer"], f.cookies["approver"], f.cookies["admin"]
	same := func(who *http.Cookie, method, hidden, unknown, hiddenName, unknownName string, body any) {
		t.Helper()
		a, b := do(t, f.h, method, hidden, who, body), do(t, f.h, method, unknown, who, body)
		if a.Code != http.StatusNotFound || b.Code != http.StatusNotFound || strings.ReplaceAll(a.Body.String(), hiddenName, unknownName) != b.Body.String() {
			t.Errorf("%s %s: a hidden name must answer like an unknown one: %d %s / %d %s", method, hidden, a.Code, a.Body, b.Code, b.Body)
		}
	}
	for _, who := range []*http.Cookie{viewer, approver} {
		same(who, "GET", "/api/access-rules/private-rule", "/api/access-rules/no-such", "private-rule", "no-such", nil)
	}
	same(viewer, "POST", "/api/server-requests/billing-fghij/withdraw", "/api/server-requests/no-such/withdraw", "billing-fghij", "no-such", map[string]any{})
	for _, who := range []*http.Cookie{approver, admin} {
		r := do(t, f.h, "POST", "/api/server-requests/billing-fghij/withdraw", who, map[string]any{})
		if r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "only the person who asked can withdraw it") {
			t.Errorf("withdraw of another person's request: %d %s", r.Code, r.Body)
		}
	}
	// An approver may follow the pull request of a server request, and no other change.
	if r := do(t, f.h, "GET", "/api/changes/7", approver, nil); r.Code != http.StatusOK {
		t.Errorf("approver, request pull request: %d %s", r.Code, r.Body)
	}
	if r := do(t, f.h, "GET", "/api/changes/8", approver, nil); r.Code != http.StatusNotFound {
		t.Errorf("approver, rule pull request: %d %s", r.Code, r.Body)
	}
}

func TestViewsConnectionErrorsInPlainWords(t *testing.T) {
	f := newViewsFixture(t)
	for who, full := range map[string]bool{"viewer": false, "approver": false, "admin": true} {
		list := do(t, f.h, "GET", "/api/connections", f.cookies[who], nil).Body.String()
		if strings.Contains(list, "private-token-host") != full || !strings.Contains(list, "the provider refused to renew access") {
			t.Errorf("%s list: %s", who, list)
		}
		r := do(t, f.h, "DELETE", "/api/connections/jira", f.cookies[who], nil)
		if r.Code != http.StatusBadGateway || strings.Contains(r.Body.String(), "private-revoke") != full ||
			!strings.Contains(r.Body.String(), "the provider did not confirm the revocation, so the grant was kept") {
			t.Errorf("%s disconnect: %d %s", who, r.Code, r.Body)
		}
	}
}

// An address with a user name or password is refused wherever a server or an app is added.
func TestServerAddressWithUserInfoIsRefused(t *testing.T) {
	_, c, auth := serversFixture(t)
	old := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: "old-abcde", Namespace: testNS},
		Spec: v1.ServerRequestSpec{ServerName: "old", RequestedBy: viewerEmail, Server: v1.ServerSpec{URL: "https://bob:hunter2@host.example/mcp", Transport: "streamable-http"}}}
	if err := c.Create(t.Context(), old); err != nil {
		t.Fatal(err)
	}
	h := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS})
	admin, viewer := user(auth, rootEmail, RoleAdmin), user(auth, viewerEmail, RoleViewer)
	for _, url := range []string{"https://bob:hunter2@host.example/mcp", "https://token@host.example/mcp", "https://@host.example/mcp", "http://a:b@svc.ns.svc:8080/mcp"} {
		for path, who := range map[string]*http.Cookie{"/api/server-requests": viewer, "/api/servers": admin} {
			r := do(t, h, "POST", path, who, RequestInput{ServerName: "crm", URL: url})
			var e struct{ Error, Field string }
			_ = json.Unmarshal(r.Body.Bytes(), &e)
			if r.Code != http.StatusBadRequest || e.Field != "url" || !strings.Contains(e.Error, "user name or password") {
				t.Errorf("%s %s: %d %s", path, url, r.Code, r.Body)
			}
			if strings.Contains(r.Body.String(), "hunter2") {
				t.Errorf("%s repeats the password: %s", path, r.Body)
			}
		}
	}
	r := do(t, h, "POST", "/api/server-requests/old-abcde/approve", admin, map[string]any{"uid": string(old.UID)})
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "user name or password") || strings.Contains(r.Body.String(), "hunter2") {
		t.Errorf("approval of an old request: %d %s", r.Code, r.Body)
	}
	err := checkApp(AppInput{Name: "crm", DisplayName: "CRM", ClientID: "a", ClientSecret: "b", AuthorizationURL: "https://u:p@host.example/a", TokenURL: "https://host.example/t"})
	if err == nil || !strings.Contains(err.Error(), "user name or password") {
		t.Errorf("app address: %v", err)
	}
}

// The owner of an agent reads it in full, but not the address of the admin who made it or gave it a key.
func TestViewsAgentAnswersNameNoOtherPerson(t *testing.T) {
	f := newViewsFixture(t)
	for _, path := range []string{"/api/agents", "/api/agents/nightly-report"} {
		r := do(t, f.h, "GET", path, f.cookies["owner"], nil)
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "nightly-report") || strings.Contains(r.Body.String(), rootEmail) {
			t.Errorf("owner %s: %d %s", path, r.Code, r.Body)
		}
	}
	if r := do(t, f.h, "GET", "/api/agents/nightly-report", f.cookies["admin"], nil); !strings.Contains(r.Body.String(), rootEmail) {
		t.Errorf("admin: %s", r.Body)
	}
}

// The reason of a rule's state is a fixed word; a page needs it to say that a grant is not applied.
func TestViewsRuleKeepsItsReason(t *testing.T) {
	f := newViewsFixture(t)
	if r := do(t, f.h, "GET", "/api/access-rules/eng-rule", f.cookies["viewer"], nil); !strings.Contains(r.Body.String(), `"reason":"Ready"`) {
		t.Errorf("%d %s", r.Code, r.Body)
	}
}

// An address can move to another person. That person does not get the requests of the one who held it before.
func TestViewsRequestsStayWithThePersonWhoAsked(t *testing.T) {
	f := newViewsFixture(t)
	r := do(t, f.h, "POST", "/api/server-requests", f.cookies["viewer"], RequestInput{ServerName: "notes", URL: "https://notes.example/mcp"})
	if r.Code != http.StatusCreated {
		t.Fatalf("request: %d %s", r.Code, r.Body)
	}
	name := decodeAs[RequestView](t, r.Body.String()).Name
	if got := do(t, f.h, "GET", "/api/server-requests", f.cookies["viewer"], nil).Body.String(); !strings.Contains(got, name) {
		t.Errorf("their own request is missing: %s", got)
	}
	f.person[viewerEmail] = "p-the-next-holder"
	next := f.cookie(viewerEmail, RoleViewer, "eng")
	if got := do(t, f.h, "GET", "/api/server-requests", next, nil).Body.String(); strings.Contains(got, name) {
		t.Errorf("the next holder of the address reads it: %s", got)
	}
	if r := do(t, f.h, "POST", "/api/server-requests/"+name+"/withdraw", next, map[string]any{}); r.Code != http.StatusNotFound {
		t.Errorf("the next holder withdraws it: %d %s", r.Code, r.Body)
	}
}

// A request without the person annotation (made before the upgrade or with kubectl) has the address only. When the address
// moved to another person, the requests from before the move are not theirs.
func TestViewsOldRequestsStayWithTheEarlierHolder(t *testing.T) {
	f := newViewsFixture(t)
	moved := viewsTime.Add(time.Hour)
	if _, _, err := f.keys.changeOwner(context.Background(), viewerEmail, nil, func(o *Owner, _ bool) (bool, error) {
		o.Previous = append(o.Previous, PersonPrevious{Person: o.Person, Until: moved})
		o.Person = "p-abcdefghijklmnopqrstuvwx"
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	later := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: "wiki-later", Namespace: testNS, CreationTimestamp: metav1.NewTime(moved.Add(time.Hour))},
		Spec: v1.ServerRequestSpec{ServerName: "wiki", RequestedBy: viewerEmail, Server: v1.ServerSpec{URL: "https://wiki.example/mcp"}}}
	if err := f.c.Create(context.Background(), later); err != nil {
		t.Fatal(err)
	}
	f.person[viewerEmail] = "p-abcdefghijklmnopqrstuvwx"
	next := f.cookie(viewerEmail, RoleViewer, "eng")
	got := do(t, f.h, "GET", "/api/server-requests", next, nil).Body.String()
	if strings.Contains(got, "tickets-abcde") || !strings.Contains(got, "wiki-later") {
		t.Errorf("the present holder reads: %s", got)
	}
	if r := do(t, f.h, "POST", "/api/server-requests/tickets-abcde/withdraw", next, map[string]any{}); r.Code != http.StatusNotFound {
		t.Errorf("the present holder withdraws the earlier holder's request: %d %s", r.Code, r.Body)
	}
}

// The check of whose request it is does not pass when the request cannot be read.
func TestViewsWithdrawNeedsTheReadOfTheRequest(t *testing.T) {
	f := newViewsFixture(t)
	failed := false
	f.cat.Client = interceptor.NewClient(f.c.(client.WithWatch), interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if _, ok := obj.(*v1.ServerRequest); ok && !failed {
			failed = true
			return context.DeadlineExceeded
		}
		return c.Get(ctx, key, obj, opts...)
	}})
	r := do(t, f.h, "POST", "/api/server-requests/tickets-abcde/withdraw", f.cookies["owner"], map[string]any{})
	if r.Code != http.StatusInternalServerError {
		t.Errorf("withdraw after a failed read: %d %s", r.Code, r.Body)
	}
	var q v1.ServerRequest
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: testNS, Name: "tickets-abcde"}, &q); err != nil || q.Status.Decision != "" {
		t.Errorf("the request changed: %q %v", q.Status.Decision, err)
	}
}

// An approval copies every setting of the requested server, so the people who may approve read all of a waiting request's.
func TestViewsRequestSettingsForThoseWhoApprove(t *testing.T) {
	f := newViewsFixture(t)
	for _, who := range []string{"approver", "admin"} {
		got := do(t, f.h, "GET", "/api/server-requests", f.cookies[who], nil).Body.String()
		for _, want := range []string{"--private-argument", `"name":"MODE","value":"private-mode"`, `"secretKeyRef":{"name":"private-env-secret","key":"token"}`, `"mcpPort":9000`} {
			if !strings.Contains(got, want) {
				t.Errorf("%s does not read %s: %s", who, want, got)
			}
		}
	}
	if got := do(t, f.h, "GET", "/api/server-requests", f.cookies["viewer"], nil).Body.String(); strings.Contains(got, "settings") || strings.Contains(got, "private-") {
		t.Errorf("viewer: %s", got)
	}
}
