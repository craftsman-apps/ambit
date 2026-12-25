package console

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

func getServer(t *testing.T, c client.Client, name string) (v1.Server, bool) {
	t.Helper()
	var s v1.Server
	err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: name}, &s)
	return s, err == nil
}

// An admin adds a server with no second person: it exists at once, and Audit says "added", with the admin and role.
func TestAdminAddsServerDirectly(t *testing.T) {
	h, c, a, sink := appAuditFixture(t, nil)
	admin := user(a, "admin@ambit.local", RoleAdmin)
	r := do(t, h, "POST", "/api/servers", admin, RequestInput{ServerName: "everything", Image: echoDigest, Reason: "reference server"})
	if r.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", r.Code, r.Body)
	}
	srv, ok := getServer(t, c, "everything")
	if !ok || srv.Spec.Image != echoDigest || srv.Spec.Transport != "stdio" || srv.Annotations[addedByKey] != "admin@ambit.local" ||
		srv.Annotations[approvedByKey] != "" || srv.Annotations[requestedByKey] != "" || srv.Annotations[requestKey] != "" || srv.Annotations[requestUIDKey] != "" {
		t.Fatalf("server %+v %v", srv.Spec, srv.Annotations)
	}
	got := sink.last()
	for k, want := range map[string]string{"ambit.app.action": "added", "ambit.actor": "admin@ambit.local", "ambit.actor.role": "admin",
		"mcp.target": "everything", "ambit.app.image": echoDigest, "ambit.app.comment": "reference server", "@severity": "INFO"} {
		if got[k] != want {
			t.Errorf("added: %s = %q, want %q", k, got[k], want)
		}
	}
	if _, has := got["ambit.app.request"]; has {
		t.Errorf("a direct add has no request: %v", got)
	}
	if got, want := eventReasons(t, c, "everything"), []string{"ServerAddedDirectly"}; !slices.Equal(got, want) {
		t.Errorf("events %v, want %v", got, want)
	}
	list := decodeAs[[]ServerView](t, do(t, h, "GET", "/api/servers", admin, nil).Body.String())
	i := slices.IndexFunc(list, func(v ServerView) bool { return v.Name == "everything" })
	if i < 0 || list[i].AddedBy != "admin@ambit.local" || list[i].ApprovedBy != "" {
		t.Fatalf("list %+v", list)
	}
}

// A URL server defaults to streamable-http, as a request does.
func TestAdminAddsServerByURL(t *testing.T) {
	h, c, a, _ := appAuditFixture(t, nil)
	if r := do(t, h, "POST", "/api/servers", user(a, "admin@ambit.local", RoleAdmin), RequestInput{ServerName: "jira", URL: "https://mcp.example.com/v1/mcp"}); r.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", r.Code, r.Body)
	}
	if srv, _ := getServer(t, c, "jira"); srv.Spec.URL != "https://mcp.example.com/v1/mcp" || srv.Spec.Transport != "streamable-http" {
		t.Fatalf("server %+v", srv.Spec)
	}
}

// Only an admin adds directly. An approver or a viewer is refused, nothing is created, and the attempt is recorded.
func TestNonAdminCannotAddDirectly(t *testing.T) {
	h, c, a, sink := appAuditFixture(t, nil)
	for _, role := range []string{RoleApprover, RoleViewer} {
		who := role + "@example.com"
		r := do(t, h, "POST", "/api/servers", user(a, who, role), RequestInput{ServerName: "everything", Image: echoDigest})
		if r.Code != http.StatusForbidden {
			t.Fatalf("%s add: %d %s", role, r.Code, r.Body)
		}
		got := sink.last()
		if got["ambit.app.action"] != "add-refused" || got["ambit.actor"] != who || got["ambit.actor.role"] != role ||
			got["ambit.app.refused_reason"] != "role "+role+" may not add servers directly" || got["@severity"] != "WARN" {
			t.Errorf("%s refusal: %v", role, got)
		}
	}
	if _, ok := getServer(t, c, "everything"); ok {
		t.Fatal("a refused add created the server")
	}
	if r := do(t, h, "POST", "/api/servers", nil, RequestInput{ServerName: "everything", Image: echoDigest}); r.Code != http.StatusUnauthorized {
		t.Fatalf("not signed in: %d", r.Code)
	}
}

func TestDirectAddChecksTheInput(t *testing.T) {
	h, c, a, _ := appAuditFixture(t, nil)
	admin := user(a, "admin@ambit.local", RoleAdmin)
	if r := do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "waiting", Image: echoDigest}); r.Code != http.StatusCreated {
		t.Fatalf("request: %d", r.Code)
	}
	for _, tc := range []struct {
		in   RequestInput
		want string
	}{
		{RequestInput{ServerName: "everything", Image: "ghcr.io/stacklok/dockyard/npx/server-everything:2026.8.31"}, "Pin the image by digest"},
		{RequestInput{ServerName: "time", Image: timeDigest}, "already exists"},
		{RequestInput{ServerName: "waiting", Image: echoDigest}, "waiting for an approver"},
		{RequestInput{ServerName: "everything", Image: echoDigest, URL: "https://mcp.example.com/mcp"}, "either an image or a URL"},
	} {
		if r := do(t, h, "POST", "/api/servers", admin, tc.in); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), tc.want) {
			t.Errorf("%+v: %d %s", tc.in, r.Code, r.Body)
		}
	}
	if _, ok := getServer(t, c, "everything"); ok {
		t.Fatal("an invalid add created the server")
	}
}

// In GitOps mode a direct add opens the pull request; nothing is created, and Audit still says "added" with the link.
func TestDirectAddInGitOpsModeOpensAPullRequest(t *testing.T) {
	repo := &recordingRepo{}
	h, c, a, sink := appAuditFixture(t, &GitOps{Repo: repo, Repository: "acme/config", Branch: "main", Dir: "ambit"})
	r := do(t, h, "POST", "/api/servers", user(a, "admin@ambit.local", RoleAdmin), RequestInput{ServerName: "everything", Image: echoDigest})
	if r.Code != http.StatusAccepted {
		t.Fatalf("add: %d %s", r.Code, r.Body)
	}
	if len(repo.files) != 1 || !strings.Contains(string(repo.files[0].Content), "ambitproject.dev/added-by: admin@ambit.local") {
		t.Fatalf("pull request files %+v", repo.files)
	}
	if _, ok := getServer(t, c, "everything"); ok {
		t.Fatal("the server exists before the merge")
	}
	if got := sink.last(); got["ambit.app.action"] != "added" || got["ambit.app.pull_request"] != "https://github.com/acme/config/pull/1" {
		t.Errorf("record: %v", got)
	}
}

// Requests keep the two-person rule: an admin's own request waits for another approver, who may be another admin.
func TestAdminRequestNeedsAnotherApprover(t *testing.T) {
	h, c, a, sink := appAuditFixture(t, nil)
	admin, other := user(a, "admin@ambit.local", RoleAdmin), user(a, "admin2@example.com", RoleAdmin)
	req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", admin, RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", admin, DecisionInput{UID: req.UID}); r.Code != http.StatusForbidden {
		t.Fatalf("self-approval: %d %s", r.Code, r.Body)
	}
	if got := sink.last(); got["ambit.app.action"] != "approve-refused" || got["ambit.app.refused_reason"] != "own request" {
		t.Errorf("refusal: %v", got)
	}
	if _, ok := getServer(t, c, "everything"); ok {
		t.Fatal("the server exists without a second person")
	}
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", other, DecisionInput{UID: req.UID}); r.Code != http.StatusOK {
		t.Fatalf("another admin: %d %s", r.Code, r.Body)
	}
}

// The requester takes back a waiting request: recorded like a decision, the name is free again, and nobody else can do it.
func TestRequesterWithdrawsAWaitingRequest(t *testing.T) {
	h, c, a, sink := appAuditFixture(t, nil)
	user01, user02 := user(a, "user01@example.com", RoleViewer), user(a, "user02@example.com", RoleViewer)
	approver, admin := user(a, "user11@example.com", RoleApprover), user(a, "admin@ambit.local", RoleAdmin)
	req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest, Reason: "tests"}).Body.String())

	// Not the requester: refused and recorded, whatever the role (an approver denies instead). A person who may not read the
	// request gets the answer of a name that does not exist.
	for ck, want := range map[*http.Cookie]int{user02: http.StatusNotFound, approver: http.StatusForbidden, admin: http.StatusForbidden} {
		if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/withdraw", ck, DecisionInput{}); r.Code != want {
			t.Fatalf("withdraw by another person: %d %s", r.Code, r.Body)
		}
		if got := sink.last(); got["ambit.app.action"] != "withdraw-refused" || got["ambit.app.refused_reason"] != "not the requester" {
			t.Errorf("refusal: %v", got)
		}
	}
	if r := do(t, h, "POST", "/api/server-requests/nothing-x1/withdraw", user01, DecisionInput{}); r.Code != http.StatusNotFound {
		t.Fatalf("unknown request: %d", r.Code)
	}

	r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/withdraw", user01, DecisionInput{Comment: "wrong image"})
	if r.Code != http.StatusOK {
		t.Fatalf("withdraw: %d %s", r.Code, r.Body)
	}
	if v := decodeAs[RequestView](t, r.Body.String()); v.Decision != "Withdrawn" || v.DecidedBy != "user01@example.com" || v.DecidedAt == nil || v.Comment != "wrong image" {
		t.Fatalf("view %+v", v)
	}
	got := sink.last()
	for k, want := range map[string]string{"ambit.app.action": "withdrawn", "ambit.actor": "user01@example.com", "ambit.actor.role": "viewer",
		"mcp.target": "everything", "ambit.app.request": req.Name, "ambit.app.comment": "wrong image"} {
		if got[k] != want {
			t.Errorf("withdrawn: %s = %q, want %q", k, got[k], want)
		}
	}
	// It cannot be approved, denied or withdrawn again, and no server exists.
	for _, step := range []struct {
		verb string
		ck   *http.Cookie
	}{{"approve", approver}, {"deny", approver}, {"withdraw", user01}} {
		in := DecisionInput{}
		if step.verb != "withdraw" {
			in.UID = req.UID
		}
		if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/"+step.verb, step.ck, in); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "already withdrawn") {
			t.Errorf("%s after withdraw: %d %s", step.verb, r.Code, r.Body)
		}
	}
	if _, ok := getServer(t, c, "everything"); ok {
		t.Fatal("a withdrawn request created a server")
	}
	if r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest}); r.Code != http.StatusCreated {
		t.Fatalf("ask again: %d %s", r.Code, r.Body)
	}
}

func TestDecidedRequestCannotBeWithdrawn(t *testing.T) {
	h, _, a, _ := appAuditFixture(t, nil)
	user01, approver := user(a, "user01@example.com", RoleViewer), user(a, "user11@example.com", RoleApprover)
	req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", approver, DecisionInput{UID: req.UID}); r.Code != http.StatusOK {
		t.Fatalf("approve: %d", r.Code)
	}
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/withdraw", user01, DecisionInput{}); r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "already approved") {
		t.Fatalf("withdraw after approve: %d %s", r.Code, r.Body)
	}
}

// A person who signs in as a viewer after being an approver no longer counts, and a viewer's sign-in writes nothing.
func TestDemotedApproverNoLongerCounts(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(groupScheme(t)).Build()
	store := &ApproverStore{Client: c, Namespace: testNS}
	ctx := t.Context()
	if err := store.Record(ctx, "user05@example.com", RoleViewer); err != nil { // never listed: no ConfigMap is made
		t.Fatal(err)
	}
	var cm corev1.ConfigMap
	if err := c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: approversConfigMap}, &cm); err == nil {
		t.Fatal("a viewer's sign-in wrote the list")
	}
	for _, who := range []string{"user11@example.com", "user12@example.com"} {
		if err := store.Record(ctx, who, RoleApprover); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Record(ctx, "User11@Example.com", RoleViewer); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Others(ctx, "someone@example.com"); err != nil || len(got) != 1 || got[0].Email != "user12@example.com" {
		t.Fatalf("%+v %v", got, err)
	}
}

// Email casing from the identity provider must not turn a person into someone else: no self-approval, and the requester can withdraw.
func TestOwnRequestIgnoresEmailCasing(t *testing.T) {
	h, _, a := serversFixture(t)
	asked := user(a, "user11@example.com", RoleApprover)
	req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", asked, RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
	again := user(a, "User11@Example.com", RoleApprover) // the same person, signed in with other casing
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", again, DecisionInput{UID: req.UID}); r.Code != http.StatusForbidden {
		t.Fatalf("self-approval with other casing: %d %s", r.Code, r.Body)
	}
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/withdraw", again, DecisionInput{}); r.Code != http.StatusOK {
		t.Fatalf("withdraw with other casing: %d %s", r.Code, r.Body)
	}
}

// The refused attempt names the server the person wanted, when the body says so.
func TestRefusedDirectAddNamesTheServer(t *testing.T) {
	h, _, a, sink := appAuditFixture(t, nil)
	do(t, h, "POST", "/api/servers", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest})
	if got := sink.last(); got["ambit.app.action"] != "add-refused" || got["mcp.target"] != "everything" {
		t.Errorf("%v", got)
	}
	do(t, h, "POST", "/api/servers", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "Not A Name!", Image: echoDigest})
	if got := sink.last(); got["ambit.app.action"] != "add-refused" || got["mcp.target"] != "" {
		t.Errorf("%v", got)
	}
}

// The warning: who else could decide on a request. The caller never counts, a viewer is never recorded, and a person not
// seen for 90 days no longer counts.
func TestApproversAnswerWhoElseCouldDecide(t *testing.T) {
	_, _, a := serversFixture(t)
	c := fake.NewClientBuilder().WithScheme(groupScheme(t)).Build() // knows ConfigMaps
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	store := &ApproverStore{Client: c, Namespace: testNS, Now: func() time.Time { return now }}
	h := NewServer(a, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS, Approvers: store})
	admin, user01 := user(a, "admin@ambit.local", RoleAdmin), user(a, "user01@example.com", RoleViewer)
	ask := func(ck *http.Cookie) []ApproverView {
		r := do(t, h, "GET", "/api/server-requests/approvers", ck, nil)
		if r.Code != http.StatusOK {
			t.Fatalf("approvers: %d %s", r.Code, r.Body)
		}
		return decodeAs[ApproversView](t, r.Body.String()).Approvers
	}
	if err := store.Record(t.Context(), "admin@ambit.local", RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if got := ask(admin); len(got) != 0 { // the only admin: nobody else can decide
		t.Fatalf("the only admin sees %+v", got)
	}
	if got := ask(user01); len(got) != 1 || got[0].Email != "admin@ambit.local" || got[0].Role != RoleAdmin {
		t.Fatalf("a viewer sees %+v", got)
	}
	now = now.Add(24 * time.Hour)
	if err := store.Record(t.Context(), "User11@Example.com", RoleApprover); err != nil {
		t.Fatal(err)
	}
	if got := ask(admin); len(got) != 1 || got[0].Email != "user11@example.com" || got[0].Role != RoleApprover {
		t.Fatalf("admin sees %+v", got)
	}
	// Signing in again updates the person, it does not list them twice; the admin is dropped after 90 days.
	now = now.Add(91 * 24 * time.Hour)
	if err := store.Record(t.Context(), "user11@example.com", RoleApprover); err != nil {
		t.Fatal(err)
	}
	if got := ask(user01); len(got) != 1 || got[0].Email != "user11@example.com" {
		t.Fatalf("after 90 days %+v", got)
	}
}

func TestApproversWithoutAStoreIsEmpty(t *testing.T) {
	h, _, a := serversFixture(t)
	r := do(t, h, "GET", "/api/server-requests/approvers", user(a, "user01@example.com", RoleViewer), nil)
	if r.Code != http.StatusOK || strings.TrimSpace(r.Body.String()) != `{"approvers":[]}` {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// Withdrawn must be a decision the CRD accepts, and a second decision must still be refused (real API server; make test-go).
func TestWithdrawnIsAcceptedByTheCRD(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{filepath.Join("..", "..", "charts", "ambit-crds", "templates", "ambit"), filepath.Join("..", "..", "deploy", "crds")}}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	_ = clientgoscheme.AddToScheme(clientgoscheme.Scheme)
	_ = v1.AddToScheme(clientgoscheme.Scheme)
	cl, err := client.New(cfg, client.Options{Scheme: clientgoscheme.Scheme})
	if err != nil {
		t.Fatal(err)
	}
	if err := cl.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: testNS}}); err != nil {
		t.Fatal(err)
	}
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore()}
	h := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: cl, Namespace: testNS})
	user01, approver := user(auth, "user01@example.com", RoleViewer), user(auth, "user11@example.com", RoleApprover)
	req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/withdraw", user01, DecisionInput{Comment: "wrong image"}); r.Code != http.StatusOK {
		t.Fatalf("withdraw: %d %s", r.Code, r.Body)
	}
	var q v1.ServerRequest
	if err := cl.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: req.Name}, &q); err != nil || q.Status.Decision != "Withdrawn" || q.Status.DecidedBy != "user01@example.com" {
		t.Fatalf("%+v %v", q.Status, err)
	}
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", approver, DecisionInput{UID: req.UID}); r.Code != http.StatusConflict {
		t.Fatalf("approve after withdraw: %d %s", r.Code, r.Body)
	}
}
