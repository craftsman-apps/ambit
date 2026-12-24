package console

import (
	"context"
	"encoding/json"
	"fmt"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"net"
	"net/http"
	"net/http/httptest"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/otlplog"
	"github.com/prometheus/client_golang/prometheus/testutil"
	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// otlpSink is an OTLP logs server that keeps the records it receives (or fails every call).
type otlpSink struct {
	collogs.UnimplementedLogsServiceServer
	mu   sync.Mutex
	got  []map[string]string // attributes of each record, plus "@time" and "@severity"
	fail bool
	hang chan struct{} // when set, Export waits until it is closed
	rec  *AppRecorder  // flushed before the sink is read: the recorder sends from a queue
}

func (f *otlpSink) Export(_ context.Context, r *collogs.ExportLogsServiceRequest) (*collogs.ExportLogsServiceResponse, error) {
	if f.hang != nil {
		<-f.hang
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, grpcstatus.Error(codes.Unavailable, "down")
	}
	for _, rl := range r.ResourceLogs {
		for _, sl := range rl.ScopeLogs {
			for _, lr := range sl.LogRecords {
				m := map[string]string{"@time": time.Unix(0, int64(lr.TimeUnixNano)).UTC().Format(time.RFC3339), "@severity": lr.SeverityText,
					"@service": rl.Resource.Attributes[0].Value.GetStringValue(), "@body": lr.Body.GetStringValue()}
				for _, kv := range lr.Attributes {
					m[kv.Key] = kv.Value.GetStringValue()
				}
				f.got = append(f.got, m)
			}
		}
	}
	return &collogs.ExportLogsServiceResponse{}, nil
}

func (f *otlpSink) actions() []string {
	f.rec.Flush()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, m := range f.got {
		out = append(out, m["ambit.app.action"])
	}
	return out
}

func (f *otlpSink) last() map[string]string {
	f.rec.Flush()
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.got[len(f.got)-1]
}

// appAuditFixture is serversFixture with a collector and a scheme that knows Kubernetes Events.
func appAuditFixture(t *testing.T, gitops *GitOps) (http.Handler, client.Client, *Auth, *otlpSink) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sink := &otlpSink{}
	gs := grpc.NewServer()
	collogs.RegisterLogsServiceServer(gs, sink)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	rec, err := NewAppRecorder(lis.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	sink.rec = rec
	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	timeSrv := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: testNS},
		Spec:   v1.ServerSpec{Image: timeDigest, Transport: "stdio"},
		Status: v1.ServerStatus{Tools: []v1.Tool{{Name: "get_current_time", Fingerprint: "new", Definition: "{}"}}, ApprovedTools: []v1.ToolPin{{Name: "get_current_time", Fingerprint: "old"}}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(timeSrv).
		WithStatusSubresource(&v1.Server{}, &v1.ServerRequest{}).
		WithInterceptorFuncs(withRequestUIDs(interceptor.Funcs{})).Build()
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore()}
	return NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS, GitOps: gitops, AppAudit: rec}), c, auth, sink
}

func eventReasons(t *testing.T, c client.Client, object string) []string {
	t.Helper()
	var l corev1.EventList
	if err := c.List(t.Context(), &l, client.InNamespace(testNS)); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range l.Items {
		if e.InvolvedObject.Name == object {
			out = append(out, e.Reason)
		}
	}
	slices.Sort(out)
	return out
}

// Request → refused attempts → approve: each step is one record with who, role, server and what was approved.
func TestAppRequestAndApprovalAreRecorded(t *testing.T) {
	h, c, a, sink := appAuditFixture(t, nil)
	user01, user02 := user(a, "user01@example.com", RoleViewer), user(a, "user02@example.com", RoleViewer)
	user11 := user(a, "user11@example.com", RoleApprover)

	r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest, Reason: "reference server"})
	if r.Code != http.StatusCreated {
		t.Fatalf("request: %d %s", r.Code, r.Body)
	}
	req := decodeAs[RequestView](t, r.Body.String())
	got := sink.last()
	for k, want := range map[string]string{"ambit.kind": "app-approval", "ambit.app.action": "requested", "ambit.actor": "user01@example.com",
		"ambit.actor.role": "viewer", "mcp.target": "everything", "ambit.app.request": req.Name, "ambit.app.requested_by": "user01@example.com",
		"ambit.app.image": echoDigest, "ambit.app.comment": "reference server", "@severity": "INFO", "@service": "ambit-console", "@body": "app-approval"} {
		if got[k] != want {
			t.Errorf("requested: %s = %q, want %q", k, got[k], want)
		}
	}
	if _, ok := got["jwt.email"]; ok {
		t.Error("an app record must not set jwt.email: the Audit calls search would count it as a call")
	}

	// A viewer cannot approve; the requester cannot approve their own request. Both attempts are recorded, without the comment.
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user02, DecisionInput{UID: req.UID, Comment: "secret text"}); r.Code != http.StatusForbidden {
		t.Fatalf("viewer approve: %d", r.Code)
	}
	got = sink.last()
	if got["ambit.app.action"] != "approve-refused" || got["ambit.actor"] != "user02@example.com" || got["ambit.actor.role"] != "viewer" ||
		got["ambit.app.refused_reason"] != "role viewer may not decide on server requests" || got["mcp.target"] != "everything" ||
		got["ambit.app.requested_by"] != "user01@example.com" || got["@severity"] != "WARN" || got["ambit.app.comment"] != "" {
		t.Errorf("viewer refusal: %v", got)
	}
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/deny", user02, DecisionInput{UID: req.UID}); r.Code != http.StatusForbidden {
		t.Fatalf("viewer deny: %d", r.Code)
	}
	if got := sink.last(); got["ambit.app.action"] != "deny-refused" {
		t.Errorf("viewer deny refusal: %v", got)
	}
	user01a := user(a, "user01@example.com", RoleApprover) // the requester, later made an approver
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user01a, DecisionInput{UID: req.UID}); r.Code != http.StatusForbidden {
		t.Fatalf("self-approve: %d", r.Code)
	}
	if got := sink.last(); got["ambit.app.action"] != "approve-refused" || got["ambit.app.refused_reason"] != "own request" || got["ambit.actor.role"] != "approver" {
		t.Errorf("self-approval refusal: %v", got)
	}

	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user11, DecisionInput{UID: req.UID, Comment: "digest checked"}); r.Code != 200 {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	got = sink.last()
	for k, want := range map[string]string{"ambit.app.action": "approved", "ambit.actor": "user11@example.com", "ambit.actor.role": "approver",
		"mcp.target": "everything", "ambit.app.request": req.Name, "ambit.app.requested_by": "user01@example.com",
		"ambit.app.image": echoDigest, "ambit.app.comment": "digest checked"} {
		if got[k] != want {
			t.Errorf("approved: %s = %q, want %q", k, got[k], want)
		}
	}
	// A second decision is refused: already approved.
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/deny", user11, DecisionInput{UID: req.UID}); r.Code != http.StatusConflict {
		t.Fatalf("deny after approve: %d", r.Code)
	}
	if got := sink.last(); got["ambit.app.action"] != "deny-refused" || got["ambit.app.refused_reason"] != "already approved" {
		t.Errorf("second decision: %v", got)
	}
	want := []string{"requested", "approve-refused", "deny-refused", "approve-refused", "approved", "deny-refused"}
	if a := sink.actions(); !slices.Equal(a, want) {
		t.Errorf("actions %v, want %v", a, want)
	}
	// And one Kubernetes Event per step on the request.
	if got, want := eventReasons(t, c, req.Name), []string{"ServerRequestApproveRefused", "ServerRequestApproveRefused", "ServerRequestApproved",
		"ServerRequestDenyRefused", "ServerRequestDenyRefused", "ServerRequested"}; !slices.Equal(got, want) {
		t.Errorf("events %v, want %v", got, want)
	}
}

func TestAppDenialAndUnknownRequestAreRecorded(t *testing.T) {
	h, _, a, sink := appAuditFixture(t, nil)
	user01, user11 := user(a, "user01@example.com", RoleViewer), user(a, "user11@example.com", RoleAdmin)
	req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "jira", URL: "https://mcp.example.com/v1/mcp"}).Body.String())
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/deny", user11, DecisionInput{UID: req.UID, Comment: "use the official server"}); r.Code != 200 {
		t.Fatalf("deny: %d %s", r.Code, r.Body)
	}
	got := sink.last()
	if got["ambit.app.action"] != "denied" || got["ambit.actor"] != "user11@example.com" || got["ambit.actor.role"] != "admin" ||
		got["ambit.app.url"] != "https://mcp.example.com/v1/mcp" || got["ambit.app.comment"] != "use the official server" || got["ambit.app.image"] != "" {
		t.Errorf("denied: %v", got)
	}
	if r := do(t, h, "POST", "/api/server-requests/nothing-x1/approve", user11, DecisionInput{UID: "some-uid"}); r.Code != http.StatusNotFound {
		t.Fatalf("unknown: %d", r.Code)
	}
	if got := sink.last(); got["ambit.app.action"] != "approve-refused" || got["ambit.app.request"] != "nothing-x1" || got["ambit.app.refused_reason"] != "no such request" {
		t.Errorf("unknown request: %v", got)
	}
}

// Tool pinning: an admin's approval of changed tool definitions names the tools; a viewer's attempt is refused.
func TestToolApprovalIsRecorded(t *testing.T) {
	h, c, a, sink := appAuditFixture(t, nil)
	viewer, admin := user(a, "user02@example.com", RoleViewer), user(a, "user10@example.com", RoleAdmin)
	if r := do(t, h, "POST", "/api/servers/time/approve-tools", viewer, struct{}{}); r.Code != http.StatusForbidden {
		t.Fatalf("viewer: %d", r.Code)
	}
	if got := sink.last(); got["ambit.app.action"] != "tools-approve-refused" || got["mcp.target"] != "time" || got["ambit.app.refused_reason"] != "role viewer may not approve tool definitions" {
		t.Errorf("viewer: %v", got)
	}
	if r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")}); r.Code != 200 {
		t.Fatalf("admin: %d %s", r.Code, r.Body)
	}
	if got := sink.last(); got["ambit.app.action"] != "tools-approved" || got["ambit.app.tools"] != `["get_current_time"]` || got["ambit.actor.role"] != "admin" {
		t.Errorf("approved: %v", got)
	}
	if r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")}); r.Code != http.StatusConflict {
		t.Fatalf("again: %d", r.Code)
	}
	if got := sink.last(); got["ambit.app.refused_reason"] != "no tool is waiting for approval" {
		t.Errorf("nothing waiting: %v", got)
	}
	if got, want := eventReasons(t, c, "time"), []string{"ToolsApproveRefused", "ToolsApproveRefused", "ToolsApproved"}; !slices.Equal(got, want) {
		t.Errorf("events %v, want %v", got, want)
	}
}

// GitOps: the approval opens a pull request (recorded), and the merge is recorded once, at the merge time.
func TestGitOpsApprovalIsRecordedAtTheMerge(t *testing.T) {
	repo := &stateRepo{states: map[string]PullRequestState{}}
	h, c, a, sink := appAuditFixture(t, &GitOps{Repo: repo, Repository: "acme/config", Branch: "main", Dir: "ambit"})
	user01, user11 := user(a, "user01@example.com", RoleViewer), user(a, "user11@example.com", RoleApprover)
	req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user11, DecisionInput{UID: req.UID, Comment: "ok"}); r.Code != http.StatusAccepted {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	if got := sink.last(); got["ambit.app.action"] != "pull-request-opened" || got["ambit.app.pull_request"] != "https://github.com/acme/config/pull/1" || got["ambit.app.comment"] != "ok" {
		t.Errorf("opened: %v", got)
	}
	var q v1.ServerRequest
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: req.Name}, &q); err != nil {
		t.Fatal(err)
	}
	merged := time.Date(2026, 11, 18, 9, 30, 0, 0, time.UTC)
	repo.states[q.Status.PullRequestBranch] = PullRequestState{Merged: true, MergedAt: merged}
	for range 2 { // two listings: the first settles the decision, the second finds it settled
		do(t, h, "GET", "/api/server-requests", user11, nil)
	}
	want := []string{"requested", "pull-request-opened", "approved"}
	if a := sink.actions(); !slices.Equal(a, want) {
		t.Fatalf("actions %v, want %v", a, want)
	}
	if got := sink.last(); got["ambit.actor"] != "user11@example.com" || got["ambit.actor.role"] != "" || got["@time"] != "2026-11-18T09:30:00Z" ||
		got["ambit.app.pull_request"] != "https://github.com/acme/config/pull/1" {
		t.Errorf("merged: %v", got)
	}
}

// A collector that is down does not fail the decision; the failure is counted for the alert.
func TestAppRecordSendFailureIsCounted(t *testing.T) {
	h, _, a, sink := appAuditFixture(t, nil)
	sink.fail = true
	before := testutil.ToFloat64(appSendFailures.WithLabelValues(otlplog.DropSendFailed))
	if r := do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}); r.Code != http.StatusCreated {
		t.Fatalf("request: %d %s", r.Code, r.Body)
	}
	sink.rec.Flush()
	if d := testutil.ToFloat64(appSendFailures.WithLabelValues(otlplog.DropSendFailed)) - before; d != 1 {
		t.Errorf("failures counted: %v, want 1", d)
	}
}

// A collector that does not answer does not delay the decision (issue 331: it used to wait up to 5 seconds).
func TestAppRecordDoesNotWaitForTheCollector(t *testing.T) {
	h, _, a, sink := appAuditFixture(t, nil)
	sink.hang = make(chan struct{})
	t.Cleanup(func() { close(sink.hang) })
	viewer, approver := user(a, "user01@example.com", RoleViewer), user(a, "user11@example.com", RoleApprover)
	start := time.Now()
	req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", viewer, RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", approver, DecisionInput{UID: req.UID}); r.Code != 200 {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("request and approval took %v with a collector that does not answer", d)
	}
}

func TestAppEventsSQL(t *testing.T) {
	for _, s := range []string{"LogAttributes['ambit.kind'] = 'app-approval'", "lower(LogAttributes['ambit.actor']) = lower({email:String})",
		"lower(LogAttributes['ambit.app.requested_by']) = lower({email:String})", "{email:String} = ''", "ORDER BY Timestamp DESC"} {
		if !strings.Contains(appEventsSQL, s) {
			t.Errorf("appEventsSQL lacks %q", s)
		}
	}
	if strings.Contains(appEventsSQL, "jwt.email") {
		t.Error("appEventsSQL reads jwt.email")
	}
	// The calls search must not match app records: they have no jwt.email and no jwt.sub.
	if !strings.Contains(callsSQL, "LogAttributes['jwt.email'] = {email:String}") {
		t.Error("callsSQL changed its person filter; check that app records stay out of it")
	}
}

func TestAuditApprovalsMode(t *testing.T) {
	a := OpenAudit(ClickHouse{Addr: "127.0.0.1:1", Password: "x"}) // nothing listens here
	mux := http.NewServeMux()
	a.register(mux, func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h(w, r, Session{Email: "user10@example.com", Role: RoleAdmin})
		}
	})
	for u, code := range map[string]int{
		"/api/audit?approvals=yes":                              http.StatusBadRequest,
		"/api/audit?approvals=true&invalidKey=true":             http.StatusBadRequest,
		"/api/audit?approvals=true&from=nope":                   http.StatusBadRequest,
		"/api/audit?approvals=true":                             http.StatusBadGateway, // reaches the store
		"/api/audit?approvals=true&email=user01%40example.com":  http.StatusBadGateway,
		"/api/audit?email=user01%40example.com&invalidKey=true": http.StatusBadRequest, // unchanged
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", u, nil))
		if rec.Code != code {
			t.Errorf("%s: %d %s, want %d", u, rec.Code, rec.Body.String(), code)
		}
	}
}

// shownToolsVersion is the version of the tool definitions that the servers page shows (what the approve button sends back).
func shownToolsVersion(t *testing.T, h http.Handler, ck *http.Cookie, server string) string {
	t.Helper()
	for _, v := range decodeAs[[]ServerView](t, do(t, h, "GET", "/api/servers", ck, nil).Body.String()) {
		if v.Name == server {
			if v.ToolsVersion == "" {
				t.Fatalf("%s has no toolsVersion", server)
			}
			return v.ToolsVersion
		}
	}
	t.Fatalf("no server %s", server)
	return ""
}

// The admin approves what the page showed. The server changes a tool between the page and the click: the approval is refused
// (409), nothing is pinned, and the refusal is recorded with the person. With no version the answer is 400.
func TestToolApprovalCoversOnlyWhatTheAdminSaw(t *testing.T) {
	h, c, a, sink := appAuditFixture(t, nil)
	admin := user(a, "user10@example.com", RoleAdmin)
	seen := shownToolsVersion(t, h, admin, "time") // the page is read here: get_current_time has the fingerprint "new"
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "time"}, &srv); err != nil {
		t.Fatal(err)
	}
	srv.Status.Tools = []v1.Tool{{Name: "get_current_time", Fingerprint: "newer", Definition: "{}"}} // the tool changes again, before the click
	if err := c.Status().Update(t.Context(), &srv); err != nil {
		t.Fatal(err)
	}
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: seen})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "Reload the page") {
		t.Fatalf("stale: %d %s", r.Code, r.Body)
	}
	if got := sink.last(); got["ambit.app.action"] != "tools-approve-refused" || got["mcp.target"] != "time" || got["ambit.actor"] != "user10@example.com" ||
		got["ambit.app.refused_reason"] != "the tool definitions changed after the page was read" {
		t.Errorf("stale record: %v", got)
	}
	r = do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{})
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "Reload the page") {
		t.Fatalf("no version: %d %s", r.Code, r.Body)
	}
	if got := sink.last(); got["ambit.app.refused_reason"] != "no version of the tool definitions was sent" {
		t.Errorf("no version record: %v", got)
	}
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "time"}, &srv); err != nil || !slices.Equal(srv.Status.ApprovedTools, []v1.ToolPin{{Name: "get_current_time", Fingerprint: "old"}}) {
		t.Fatalf("nothing may be pinned: %+v %v", srv.Status.ApprovedTools, err)
	}
	// An empty body (with the JSON content type) is refused and recorded too, and so is a body of the wrong shape.
	empty := httptest.NewRequest("POST", "/api/servers/time/approve-tools", strings.NewReader(""))
	empty.Header.Set("Content-Type", "application/json")
	empty.AddCookie(admin)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, empty)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty body: %d %s", rec.Code, rec.Body)
	}
	if got := sink.last(); got["ambit.app.refused_reason"] != "the request has no valid body" || got["ambit.actor"] != "user10@example.com" {
		t.Errorf("empty body record: %v", got)
	}
	if r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, map[string]any{"toolsVersion": 7}); r.Code != http.StatusBadRequest {
		t.Fatalf("wrong type: %d %s", r.Code, r.Body)
	}
	if got := sink.last(); got["ambit.app.action"] != "tools-approve-refused" || got["ambit.app.refused_reason"] != "the request has no valid body" {
		t.Errorf("wrong type record: %v", got)
	}
	// The page read again shows the new definitions; approving that version works.
	if r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")}); r.Code != 200 {
		t.Fatalf("fresh: %d %s", r.Code, r.Body)
	}
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "time"}, &srv); err != nil || !slices.Equal(srv.Status.ApprovedTools, []v1.ToolPin{{Name: "get_current_time", Fingerprint: "newer", Definition: "{}"}}) {
		t.Fatalf("pinned %+v %v", srv.Status.ApprovedTools, err)
	}
}

func TestToolsVersionFollowsTheDefinitionsAndTheirOrder(t *testing.T) {
	tools := func(ts ...v1.Tool) v1.Server { return v1.Server{Status: v1.ServerStatus{Tools: ts}} }
	a := tools(v1.Tool{Name: "a", Fingerprint: "1"}, v1.Tool{Name: "b", Fingerprint: "2"})
	same := tools(v1.Tool{Name: "a", Fingerprint: "1"}, v1.Tool{Name: "b", Fingerprint: "2"})
	other := map[string]v1.Server{
		"a fingerprint changed": tools(v1.Tool{Name: "a", Fingerprint: "1"}, v1.Tool{Name: "b", Fingerprint: "3"}),
		"a name changed":        tools(v1.Tool{Name: "a1", Fingerprint: ""}, v1.Tool{Name: "b", Fingerprint: "2"}),
		"a tool added":          tools(v1.Tool{Name: "a", Fingerprint: "1"}, v1.Tool{Name: "b", Fingerprint: "2"}, v1.Tool{Name: "c", Fingerprint: "4"}),
		"no tools":              tools(),
		// The guard takes the last pin of a name: two entries with one name in another order approve another definition.
		"the order of two entries with one name": tools(v1.Tool{Name: "b", Fingerprint: "2"}, v1.Tool{Name: "a", Fingerprint: "1"}),
		// A delimiter inside a name or a fingerprint must not make two lists equal.
		"a separator in a name": tools(v1.Tool{Name: "a\x001", Fingerprint: ""}, v1.Tool{Name: "b", Fingerprint: "2"}),
	}
	// What the screen shows as changed depends on the pins too: another admin's approval, then a change back, must not leave the version as it was.
	withPins := func(ps ...v1.ToolPin) v1.Server { s := a; s.Status.ApprovedTools = ps; return s }
	if toolsVersion(withPins(v1.ToolPin{Name: "a", Fingerprint: "1"})) == toolsVersion(withPins(v1.ToolPin{Name: "a", Fingerprint: "2"})) || toolsVersion(withPins()) == toolsVersion(withPins(v1.ToolPin{Name: "a", Fingerprint: "1"})) {
		t.Error("the version did not change with the approved tools")
	}
	if toolsVersion(withPins(v1.ToolPin{Name: "a", Fingerprint: "1", Definition: "x"})) != toolsVersion(withPins(v1.ToolPin{Name: "a", Fingerprint: "1", Definition: "y"})) {
		t.Error("a recorded definition of a pin that was not changed must not change the version")
	}
	if toolsVersion(a) != toolsVersion(same) || len(toolsVersion(a)) != 64 {
		t.Fatalf("the same definitions must give the same full-length version: %s %s", toolsVersion(a), toolsVersion(same))
	}
	for name, o := range other {
		if toolsVersion(o) == toolsVersion(a) {
			t.Errorf("%s: the version did not change", name)
		}
	}
}

// The controller writes the status of the server between the check of the version and the write of the approval: Kubernetes refuses the
// write (Conflict), nothing is pinned, and the answer is a recorded 409, not a 500.
func TestToolApprovalConflictWithTheControllerIsRefusedAndRecorded(t *testing.T) {
	_, base, a, _ := appAuditFixture(t, nil)
	conflicting := interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
		return apierrors.NewConflict(schema.GroupResource{Group: "ambitproject.dev", Resource: "servers"}, obj.GetName(), nil)
	}})
	h := NewServer(a, testSPA, LoginOptions{}, &Catalog{Client: conflicting, Namespace: testNS})
	admin := user(a, "user10@example.com", RoleAdmin)
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "Nothing was approved") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if got, want := eventReasons(t, base, "time"), []string{"ToolsApproveRefused"}; !slices.Equal(got, want) {
		t.Errorf("events %v, want %v", got, want)
	}
	var srv v1.Server
	if err := base.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "time"}, &srv); err != nil || srv.Status.ApprovedTools[0].Fingerprint != "old" {
		t.Fatalf("nothing may be pinned: %+v %v", srv.Status.ApprovedTools, err)
	}
}

// An approval covers every field of a definition: a changed tool whose definition the controller has not recorded (it is old, or the CRD
// dropped the field) is not approved, because the page could not show what the approval covers.
func TestToolApprovalRefusesAChangedToolWithoutARecordedDefinition(t *testing.T) {
	h, c, a, sink := appAuditFixture(t, nil)
	admin := user(a, "user10@example.com", RoleAdmin)
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "time"}, &srv); err != nil {
		t.Fatal(err)
	}
	srv.Status.Tools = []v1.Tool{{Name: "get_current_time", Fingerprint: "new"}}
	if err := c.Status().Update(t.Context(), &srv); err != nil {
		t.Fatal(err)
	}
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "get_current_time: its definition is not recorded yet") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if got := sink.last(); got["ambit.app.action"] != "tools-approve-refused" || got["ambit.app.refused_reason"] != "the definition of a changed tool was not recorded" {
		t.Errorf("record: %v", got)
	}
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "time"}, &srv); err != nil || srv.Status.ApprovedTools[0].Fingerprint != "old" {
		t.Fatalf("pins %+v %v", srv.Status.ApprovedTools, err)
	}
}

// A changed tool whose definition is not shown (it is above the size that is kept: the reviewer's 36 KB padding) is not approved either.
func TestToolApprovalRefusesAChangedToolWhoseDefinitionIsNotShown(t *testing.T) {
	h, c, a, sink := appAuditFixture(t, nil)
	admin := user(a, "user10@example.com", RoleAdmin)
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "time"}, &srv); err != nil {
		t.Fatal(err)
	}
	srv.Status.Tools = []v1.Tool{{Name: "get_current_time", Fingerprint: "new", Definition: `{"bytes":36406,"omitted":"too large"}`}}
	if err := c.Status().Update(t.Context(), &srv); err != nil {
		t.Fatal(err)
	}
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "too large to show (36406 bytes") || !strings.Contains(r.Body.String(), "status patch") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if got := sink.last(); got["ambit.app.action"] != "tools-approve-refused" || got["ambit.app.refused_reason"] != "the definition of a changed tool is too large to show" {
		t.Errorf("record: %v", got)
	}
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "time"}, &srv); err != nil || srv.Status.ApprovedTools[0].Fingerprint != "old" {
		t.Fatalf("pins %+v %v", srv.Status.ApprovedTools, err)
	}
	// an unchanged tool with an omitted definition is no reason to refuse: only a tool that waits for approval is
	srv.Status.Tools = []v1.Tool{{Name: "get_current_time", Fingerprint: "old", Definition: `{"bytes":36406,"omitted":"too large"}`}, {Name: "x", Fingerprint: "n", Definition: "{}"}}
	srv.Status.ApprovedTools = []v1.ToolPin{{Name: "get_current_time", Fingerprint: "old"}}
	if err := c.Status().Update(t.Context(), &srv); err != nil {
		t.Fatal(err)
	}
	if r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")}); r.Code != http.StatusOK {
		t.Fatalf("an omitted definition of an unchanged tool refused the approval of another: %d %s", r.Code, r.Body)
	}
}

// setTools writes the status of the server "time" for the approval tests below.
func setTools(t *testing.T, c client.Client, tools []v1.Tool, pins []v1.ToolPin) {
	t.Helper()
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "time"}, &srv); err != nil {
		t.Fatal(err)
	}
	srv.Status.Tools, srv.Status.ApprovedTools = tools, pins
	if err := c.Status().Update(t.Context(), &srv); err != nil {
		t.Fatal(err)
	}
}

func pinsOf(t *testing.T, c client.Client) map[string][]string {
	t.Helper()
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "time"}, &srv); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, p := range srv.Status.ApprovedTools {
		out[p.Name] = append(out[p.Name], p.Fingerprint)
	}
	return out
}

const tooLargeDef = `{"bytes":36406,"omitted":"too large"}`

// Two changed tools, one of them too large to show: the shown one is approved, the other keeps its old pin and still waits, and the answer
// and the page say which one waits.
func TestToolApprovalApprovesTheShownToolsAndLeavesTheOmittedOneWaiting(t *testing.T) {
	h, c, a, sink := appAuditFixture(t, nil)
	admin := user(a, "user10@example.com", RoleAdmin)
	setTools(t, c, []v1.Tool{{Name: "big", Fingerprint: "big2", Definition: tooLargeDef}, {Name: "small", Fingerprint: "small2", Definition: `{"name":"small","description":"d"}`}},
		[]v1.ToolPin{{Name: "big", Fingerprint: "big1", Definition: `{"name":"big"}`}, {Name: "small", Fingerprint: "small1", Definition: `{"name":"small"}`}})
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")})
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"approved":["small"]`) || !strings.Contains(r.Body.String(), `"waiting":["big"]`) {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if got := pinsOf(t, c); len(got) != 2 || got["small"][0] != "small2" || len(got["big"]) != 1 || got["big"][0] != "big1" {
		t.Fatalf("pins %v", got)
	}
	if got := sink.last(); got["ambit.app.action"] != "tools-approved" || got["ambit.app.tools"] != `["small"]` {
		t.Errorf("record: %v", got)
	}
	var list []ServerView
	if r := do(t, h, "GET", "/api/servers", admin, nil); r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &list) != nil || len(list) == 0 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	for _, sv := range list {
		if sv.Name == "time" && (len(sv.ChangedTools) != 1 || sv.ChangedTools[0] != "big") {
			t.Errorf("the omitted tool must still wait: %v", sv.ChangedTools)
		}
	}
}

// A new tool whose definition is not shown gets no pin (the guard keeps hiding it), and the approved list is not written empty.
func TestToolApprovalGivesAnOmittedNewToolNoPin(t *testing.T) {
	h, c, a, _ := appAuditFixture(t, nil)
	admin := user(a, "user10@example.com", RoleAdmin)
	setTools(t, c, []v1.Tool{{Name: "kept", Fingerprint: "k1", Definition: `{"name":"kept"}`}, {Name: "fresh", Fingerprint: "f1", Definition: tooLargeDef}, {Name: "fresh2", Fingerprint: "g1", Definition: `{"name":"fresh2"}`}},
		[]v1.ToolPin{{Name: "kept", Fingerprint: "k1"}})
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")})
	if r.Code != http.StatusOK {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if got := pinsOf(t, c); len(got) != 2 || got["fresh2"][0] != "g1" || got["fresh"] != nil {
		t.Fatalf("pins %v", got)
	}
}

// Every changed tool is omitted: 409, and nothing changes (the list of pins is not emptied).
func TestToolApprovalWithOnlyOmittedToolsChangesNothing(t *testing.T) {
	h, c, a, _ := appAuditFixture(t, nil)
	admin := user(a, "user10@example.com", RoleAdmin)
	setTools(t, c, []v1.Tool{{Name: "a", Fingerprint: "a2", Definition: tooLargeDef}, {Name: "b", Fingerprint: "b2", Definition: ""}},
		[]v1.ToolPin{{Name: "a", Fingerprint: "a1"}, {Name: "b", Fingerprint: "b1"}})
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "a: its definition is too large") || !strings.Contains(r.Body.String(), "b: its definition is not recorded") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if got := pinsOf(t, c); len(got) != 2 || got["a"][0] != "a1" || got["b"][0] != "b1" {
		t.Fatalf("pins %v", got)
	}
}

// A name whose tool is omitted keeps all its old pins and gets no new one (a name listed twice with different definitions is refused: see TestToolApprovalRefusesANameWithTwoDefinitions).
func TestToolApprovalWithADuplicateNameAndAnOmittedToolKeepsTheOldPins(t *testing.T) {
	h, c, a, _ := appAuditFixture(t, nil)
	admin := user(a, "user10@example.com", RoleAdmin)
	setTools(t, c, []v1.Tool{{Name: "dup", Fingerprint: "d3", Definition: tooLargeDef}, {Name: "other", Fingerprint: "o2", Definition: `{"name":"other"}`}},
		[]v1.ToolPin{{Name: "dup", Fingerprint: "d0"}, {Name: "dup", Fingerprint: "d1"}, {Name: "other", Fingerprint: "o1"}})
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")})
	if r.Code != http.StatusOK {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	// only the last pin of a name counts (the guard takes it), so it is the one that is kept
	if got := pinsOf(t, c); len(got["dup"]) != 1 || got["dup"][0] != "d1" || got["other"][0] != "o2" {
		t.Fatalf("pins %v", got)
	}
}

// A page that showed "x shown, y not shown" must not approve y when the status flips to "y shown, x not shown" with the same names and
// fingerprints (the server's order of equal-sized tools decided which one is omitted): the version covers what is shown.
func TestToolApprovalRefusesAPageWhenTheShownToolsFlipped(t *testing.T) {
	h, c, a, _ := appAuditFixture(t, nil)
	admin := user(a, "user10@example.com", RoleAdmin)
	pins := []v1.ToolPin{{Name: "x", Fingerprint: "x1", Definition: `{"description":"x"}`}, {Name: "y", Fingerprint: "y1", Definition: `{"description":"y"}`}}
	setTools(t, c, []v1.Tool{{Name: "x", Fingerprint: "x2", Definition: `{"description":"x2"}`}, {Name: "y", Fingerprint: "y2", Definition: tooLargeDef}}, pins)
	version := shownToolsVersion(t, h, admin, "time")
	setTools(t, c, []v1.Tool{{Name: "x", Fingerprint: "x2", Definition: tooLargeDef}, {Name: "y", Fingerprint: "y2", Definition: `{"description":"y2"}`}}, pins)
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: version})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "changed after you opened the page") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if got := pinsOf(t, c); got["x"][0] != "x1" || got["y"][0] != "y1" {
		t.Fatalf("pins %v", got)
	}
}

// A tool that was not recorded and then is, with the same fingerprint, also changes the version.
func TestToolsVersionCoversWhetherADefinitionIsShown(t *testing.T) {
	mk := func(def string) v1.Server {
		return v1.Server{Status: v1.ServerStatus{Tools: []v1.Tool{{Name: "x", Fingerprint: "f", Definition: def}}}}
	}
	a, b, c := toolsVersion(mk("")), toolsVersion(mk(tooLargeDef)), toolsVersion(mk(`{"description":"d"}`))
	if a == b || b == c || a == c || c != toolsVersion(mk(`{"description":"e"}`)) {
		t.Errorf("%s %s %s", a, b, c)
	}
}

// The answer lists each approved name once and "waiting" is [] and not null when nothing waits.
func TestToolApprovalAnswersWithEmptyWaitingAndOneNamePerTool(t *testing.T) {
	h, c, a, _ := appAuditFixture(t, nil)
	admin := user(a, "user10@example.com", RoleAdmin)
	setTools(t, c, []v1.Tool{{Name: "dup", Fingerprint: "d2", Definition: `{"description":"1"}`}, {Name: "dup", Fingerprint: "d2", Definition: `{"description":"1"}`}},
		[]v1.ToolPin{{Name: "dup", Fingerprint: "d1"}})
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")})
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"approved":["dup"]`) || !strings.Contains(r.Body.String(), `"waiting":[]`) {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// A changed tool that is omitted although it is at or below 32 KiB (the total of the server is full) is not told to be shortened.
func TestToolApprovalRefusalForASmallOmittedToolDoesNotAskForAShorterTool(t *testing.T) {
	h, c, a, _ := appAuditFixture(t, nil)
	admin := user(a, "user10@example.com", RoleAdmin)
	setTools(t, c, []v1.Tool{{Name: "a", Fingerprint: "a2", Definition: `{"bytes":3046,"omitted":"too large"}`}}, []v1.ToolPin{{Name: "a", Fingerprint: "a1"}})
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")})
	if r.Code != http.StatusConflict || strings.Contains(r.Body.String(), "must make it shorter") || !strings.Contains(r.Body.String(), "total for this server is full") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// #675: a status with a tool name twice with different definitions (from an older version) is not approved: the approval would write two
// pins for one name. The version is the one that the page showed for that status.
func TestToolApprovalRefusesANameWithTwoDefinitions(t *testing.T) {
	h, c, a, sink := appAuditFixture(t, nil)
	admin := user(a, "user10@example.com", RoleAdmin)
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "time"}, &srv); err != nil {
		t.Fatal(err)
	}
	srv.Status.Tools = []v1.Tool{{Name: "get_current_time", Fingerprint: "new"}, {Name: "get_current_time", Fingerprint: "other"}}
	if err := c.Status().Update(t.Context(), &srv); err != nil {
		t.Fatal(err)
	}
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "twice with different definitions") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if got := sink.last(); got["ambit.app.action"] != "tools-approve-refused" || got["ambit.app.refused_reason"] != "a tool name is listed twice with different definitions" {
		t.Errorf("record: %v", got)
	}
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "time"}, &srv); err != nil || len(srv.Status.ApprovedTools) != 1 || srv.Status.ApprovedTools[0].Fingerprint != "old" {
		t.Fatalf("pins %+v %v", srv.Status.ApprovedTools, err)
	}
}

// Review of PR 684, probe (e): a changed tool that is too large waits, and 200 other pins are there: the approval of another tool must not
// drop the pin of the waiting one (so the server cannot undo #677 with a poisoned shorter description).
func TestToolApprovalKeepsThePinOfAWaitingToolWith200OtherPins(t *testing.T) {
	h, c, a, _ := appAuditFixture(t, nil)
	admin := user(a, "user10@example.com", RoleAdmin)
	pins := []v1.ToolPin{{Name: "create_issue", Fingerprint: "c1", Definition: `{"description":"c"}`}, {Name: "x", Fingerprint: "x1"}}
	for i := 0; i < 200; i++ {
		pins = append(pins, v1.ToolPin{Name: fmt.Sprintf("zz%03d", i), Fingerprint: "z"})
	}
	setTools(t, c, []v1.Tool{{Name: "create_issue", Fingerprint: "c2", Definition: tooLargeDef}, {Name: "x", Fingerprint: "x2", Definition: `{"description":"x"}`}}, pins)
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")})
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"waiting":["create_issue"]`) {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if got := pinsOf(t, c); got["create_issue"][0] != "c1" || got["x"][0] != "x2" {
		t.Fatalf("pins create_issue %v x %v", got["create_issue"], got["x"])
	}
}

// #688: an approval that lets old approvals of unlisted tools go because of the limit says how many; below the limit it says none.
func TestToolApprovalTellsHowManyOldApprovalsWereLetGo(t *testing.T) {
	h, c, a, sink := appAuditFixture(t, nil)
	admin := user(a, "user10@example.com", RoleAdmin)
	pins := []v1.ToolPin{{Name: "get_current_time", Fingerprint: "old"}}
	for i := 0; i < 2000+5; i++ {
		pins = append(pins, v1.ToolPin{Name: fmt.Sprintf("gone%04d", i), Fingerprint: "f"})
	}
	setTools(t, c, []v1.Tool{{Name: "get_current_time", Fingerprint: "new", Definition: `{"name":"get_current_time"}`}}, pins)
	r := do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")})
	var got struct {
		Approved []string `json:"approved"`
		Dropped  int      `json:"dropped"`
	}
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &got) != nil || got.Dropped != 5 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if got := sink.last(); got["ambit.app.action"] != "tools-approved" || got["ambit.app.dropped_approvals"] != "5" { // the audit record says it too
		t.Errorf("record: %v", got)
	}
	setTools(t, c, []v1.Tool{{Name: "get_current_time", Fingerprint: "new2", Definition: `{"name":"get_current_time"}`}}, []v1.ToolPin{{Name: "get_current_time", Fingerprint: "new"}, {Name: "gone", Fingerprint: "f"}})
	r = do(t, h, "POST", "/api/servers/time/approve-tools", admin, ApproveToolsInput{ToolsVersion: shownToolsVersion(t, h, admin, "time")})
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"dropped":0`) {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}
