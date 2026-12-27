package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// withRequestUIDs gives a ServerRequest created in the fake cluster a UID, as the API server does. The fake client
// assigns none, and approve and deny require the UID of the request that the page showed.
func withRequestUIDs(f interceptor.Funcs) interceptor.Funcs {
	prev := f.Create
	f.Create = func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if _, ok := obj.(*v1.ServerRequest); ok && obj.GetUID() == "" {
			obj.SetUID(types.UID("uid-" + randomString()))
		}
		if prev != nil {
			return prev(ctx, cl, obj, opts...)
		}
		return cl.Create(ctx, obj, opts...)
	}
	return f
}

func uidOfRequest(t *testing.T, c client.Client, name string) string {
	t.Helper()
	var q v1.ServerRequest
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: name}, &q); err != nil {
		t.Fatal(err)
	}
	if q.UID == "" {
		t.Fatalf("request %s has no UID in the fake cluster", name)
	}
	return string(q.UID)
}

func requestUIDOf(t *testing.T, body string) string {
	t.Helper()
	var v struct {
		UID string `json:"uid"`
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return v.UID
}

// Issue 1247: the list sends the UID of each request, approve and deny require it, and an old page without it is refused.
func TestDecisionRequiresTheRequestUID(t *testing.T) {
	h, c, a := serversFixture(t)
	user01 := user(a, "user01@example.com", RoleViewer, "eng")
	user11 := user(a, "user11@example.com", RoleApprover)
	r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest})
	if r.Code != http.StatusCreated {
		t.Fatalf("request: %d %s", r.Code, r.Body)
	}
	req := decodeAs[RequestView](t, r.Body.String())
	uid := requestUIDOf(t, r.Body.String())
	if uid == "" {
		t.Fatalf("the list/creation answer carries no uid: %s", r.Body)
	}
	list := do(t, h, "GET", "/api/server-requests", user11, nil)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"uid":"`+uid+`"`) {
		t.Fatalf("the list carries no uid: %d %s", list.Code, list.Body)
	}
	for _, verb := range []string{"approve", "deny"} {
		r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/"+verb, user11, map[string]any{"comment": "ok"})
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "UID") || !strings.Contains(r.Body.String(), "Reload the page") {
			t.Errorf("%s without uid: %d %s", verb, r.Code, r.Body)
		}
	}
	if _, ok := getServer(t, c, "everything"); ok {
		t.Fatal("a Server exists after decisions without the uid")
	}
	old := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user11, map[string]any{"comment": "ok", "uid": "another-request-uid"})
	if old.Code != http.StatusConflict || !strings.Contains(old.Body.String(), "replaced after you opened the page") {
		t.Fatalf("approve with another uid: %d %s", old.Code, old.Body)
	}
	ok := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user11, map[string]any{"comment": "ok", "uid": uid})
	if ok.Code != http.StatusOK {
		t.Fatalf("approve with uid: %d %s", ok.Code, ok.Body)
	}
}

// Issue 1247: a request replaced by another object with the same name is refused with a clear message.
func TestDecisionOnAReplacedRequestIsRefused(t *testing.T) {
	h, c, a := serversFixture(t)
	user01 := user(a, "user01@example.com", RoleViewer, "eng")
	user11 := user(a, "user11@example.com", RoleApprover)
	r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest})
	if r.Code != http.StatusCreated {
		t.Fatalf("request: %d %s", r.Code, r.Body)
	}
	req := decodeAs[RequestView](t, r.Body.String())
	uid := requestUIDOf(t, r.Body.String())
	if uid == "" {
		t.Fatal("the request carries no uid")
	}
	var old v1.ServerRequest
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: req.Name}, &old); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(t.Context(), &old); err != nil {
		t.Fatal(err)
	}
	replacement := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: testNS, UID: types.UID("replacement-uid")},
		Spec: v1.ServerRequestSpec{ServerName: "everything", RequestedBy: "user01@example.com", Server: v1.ServerSpec{Image: echoDigest, Transport: "stdio"}}}
	if err := c.Create(t.Context(), replacement); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"approve", "deny"} {
		r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/"+verb, user11, map[string]any{"uid": uid})
		if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "replaced after you opened the page") || !strings.Contains(r.Body.String(), "Reload the page") {
			t.Errorf("%s after replacement: %d %s", verb, r.Code, r.Body)
		}
	}
	if _, ok := getServer(t, c, "everything"); ok {
		t.Fatal("a Server exists after a decision on the old request")
	}
}

// Issue 1247: a model's base URL with a user name or password is refused next to its field, for every address form.
func TestAddModelRefusesUserInfoInBaseURL(t *testing.T) {
	for _, tc := range []struct {
		name     string
		url      string
		refused  bool
		secrets  []string
		wantText string
	}{
		{"user name only", "https://alice@vllm.example/v1", true, []string{"alice"}, "user name or password"},
		{"password only", "https://:s3cr3t@vllm.example/v1", true, []string{"s3cr3t"}, "user name or password"},
		{"percent escapes", "https://al%40ice:p%3Ass@vllm.example/v1", true, []string{"al%40ice", "p%3Ass"}, "user name or password"},
		{"space in password", "https://alice:pa ss@vllm.example/v1", true, []string{"alice", "pa ss"}, "user name or password"},
		{"IPv6 with credentials", "https://alice:s3cr3t@[2001:db8::1]:8443/v1", true, []string{"alice", "s3cr3t"}, "user name or password"},
		{"IPv6 without credentials", "https://[2001:db8::1]:8443/v1", false, nil, ""},
		{"at sign in the path", "https://vllm.example/v1/models/@team", false, nil, ""},
		{"upper case scheme with credentials", "HTTPS://alice:s3cr3t@vllm.example/v1", true, []string{"alice", "s3cr3t"}, "user name or password"},
		{"missing scheme with credentials", "alice:s3cr3t@vllm.example/v1", true, []string{"alice", "s3cr3t"}, "must look like"},
		{"scheme relative with credentials", "//alice:s3cr3t@vllm.example/v1", true, []string{"alice", "s3cr3t"}, "must look like"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := modelFixture(t, false, interceptor.Funcs{})
			in := enteredInput("op1abcde", "selfhosted")
			in.BaseURL = tc.url
			r := do(t, e.h, "POST", "/api/models", e.ck, in)
			if !tc.refused {
				if r.Code != http.StatusCreated {
					t.Fatalf("base URL %q: %d %s", tc.url, r.Code, r.Body)
				}
				if ms := e.models(t); len(ms) != 1 || ms[0].Spec.BaseURL != tc.url {
					t.Fatalf("model stored %+v, want base URL %q", ms, tc.url)
				}
				return
			}
			if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), tc.wantText) {
				t.Fatalf("base URL with user info: %d %s", r.Code, r.Body)
			}
			for _, secret := range tc.secrets {
				if strings.Contains(r.Body.String(), secret) || strings.Contains(e.logs.String(), secret) {
					t.Errorf("the refusal or log carries the credential %q: %s / %s", secret, r.Body, e.logs)
				}
			}
			if ms, secs := e.models(t), e.secrets(t); len(ms) != 0 || len(secs) != 0 {
				t.Fatalf("something was created: %v %v", ms, secs)
			}
		})
	}
}

// Issue 1247: the model page gets a sanitized base URL for admins, and other readers do not get it.
func TestModelViewCarriesASanitizedBaseURL(t *testing.T) {
	h, c, a := serversFixture(t)
	m := &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "selfhosted", Namespace: testNS},
		Spec: v1.ModelSpec{Provider: "OpenAI", Model: "local-model", BaseURL: "https://user:secret@vllm.example/v1",
			AdditionalEndpoints: []v1.ModelEndpoint{{BaseURL: "https://epuser:epsecret@vllm2.example/v1"}, {BaseURL: "http://plain.example/v1"}}}}
	if err := c.Create(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	r := do(t, h, "GET", "/api/models", user(a, "user10@example.com", RoleAdmin), nil)
	body := r.Body.String()
	for _, want := range []string{`"baseURL":"https://***@vllm.example/v1"`, `"additionalBaseURLs":["https://***@vllm2.example/v1","http://plain.example/v1"]`} {
		if r.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Fatalf("admin models missing %q: %d %s", want, r.Code, body)
		}
	}
	for _, secret := range []string{"user:secret", "epuser", "epsecret"} {
		if strings.Contains(body, secret) {
			t.Fatalf("admin models carry %q: %s", secret, body)
		}
	}
	r = do(t, h, "GET", "/api/models", user(a, "user01@example.com", RoleViewer, "eng"), nil)
	body = r.Body.String()
	for _, secret := range []string{"baseURL", "additionalBaseURLs", "user:secret", "epuser", "epsecret", "vllm.example", "vllm2.example", "plain.example"} {
		if strings.Contains(body, secret) {
			t.Fatalf("viewer models carry %q: %s", secret, body)
		}
	}
}

// Issue 1247: a decision without a UID is refused before the request is read, so it cannot touch a replacement.
func TestDecisionWithoutUIDIsRefusedBeforeTheLookup(t *testing.T) {
	for _, verb := range []string{"approve", "deny"} {
		t.Run(verb, func(t *testing.T) {
			gets, writes := 0, 0
			h, _, a := raceFixture(t, nil, interceptor.Funcs{
				Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*v1.ServerRequest); ok {
						gets++
					}
					return cl.Get(ctx, key, obj, opts...)
				},
				SubResourceUpdate: func(ctx context.Context, cl client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
					if _, ok := obj.(*v1.ServerRequest); ok {
						writes++
					}
					return cl.SubResource(sub).Update(ctx, obj, opts...)
				},
			})
			r := do(t, h, "POST", "/api/server-requests/anything/"+verb, user(a, "user11@example.com", RoleApprover), map[string]any{})
			if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "UID") || !strings.Contains(r.Body.String(), "Reload the page") {
				t.Fatalf("%s without uid: %d %s", verb, r.Code, r.Body)
			}
			if gets != 0 || writes != 0 {
				t.Fatalf("%s without uid read %d times and wrote status %d times", verb, gets, writes)
			}
		})
	}
}

// Issue 1247: a replacement request whose pull request is already merged is refused for its UID before followPR can
// decide it, with no status write.
func TestDecisionOnAReplacementWithAMergedPullRequestDoesNotWriteStatus(t *testing.T) {
	for _, verb := range []string{"approve", "deny"} {
		t.Run(verb, func(t *testing.T) {
			const branch = "ambit/add-server-everything-1700000000"
			repo := &stateRepo{states: map[string]PullRequestState{branch: {PullRequest: PullRequest{Number: 7, Branch: branch}, Merged: true, MergedAt: time.Now()}}}
			writes := 0
			h, c, a := raceFixture(t, &GitOps{Repo: repo, Repository: "acme/config", Branch: "main", Dir: "ambit"},
				interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, cl client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
					if _, ok := obj.(*v1.ServerRequest); ok {
						writes++
					}
					return cl.SubResource(sub).Update(ctx, obj, opts...)
				}})
			req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
			var old v1.ServerRequest
			if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: req.Name}, &old); err != nil {
				t.Fatal(err)
			}
			if err := c.Delete(t.Context(), &old); err != nil {
				t.Fatal(err)
			}
			replacement := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: testNS, UID: types.UID("replacement-uid")},
				Spec: v1.ServerRequestSpec{ServerName: "everything", RequestedBy: "user01@example.com", Server: v1.ServerSpec{Image: timeDigest, Transport: "stdio"}}}
			if err := c.Create(t.Context(), replacement); err != nil {
				t.Fatal(err)
			}
			var rep v1.ServerRequest
			if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: req.Name}, &rep); err != nil {
				t.Fatal(err)
			}
			rep.Status = v1.ServerRequestStatus{PullRequestBranch: branch, PullRequestBy: "user11@example.com"}
			if err := c.Status().Update(t.Context(), &rep); err != nil {
				t.Fatal(err)
			}
			r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/"+verb, user(a, "user11@example.com", RoleApprover), map[string]any{"uid": req.UID})
			if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "replaced after you opened the page") || !strings.Contains(r.Body.String(), "Reload the page") {
				t.Fatalf("%s on a replacement: %d %s", verb, r.Code, r.Body)
			}
			if writes != 0 || repo.calls != 0 {
				t.Fatalf("%s wrote status %d times and followed the pull request %d times", verb, writes, repo.calls)
			}
			got := requestOf(t, c, req.Name)
			if got.Status.Decision != "" || got.Status.PullRequestBranch != branch || got.Status.PullRequestBy != "user11@example.com" || got.Status.DecidedAt != nil {
				t.Fatalf("the replacement changed: %+v", got.Status)
			}
		})
	}
}

// Issue 1247: a replacement request with the same names cannot inherit the approval of the Server that the first
// request made.
func TestApprovalOnAReplacementRequestDoesNotInheritAnotherServersApproval(t *testing.T) {
	h, c, a := serversFixture(t)
	user01 := user(a, "user01@example.com", RoleViewer)
	req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: req.UID}); r.Code != http.StatusOK {
		t.Fatalf("first approval: %d %s", r.Code, r.Body)
	}
	var old v1.ServerRequest
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: req.Name}, &old); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(t.Context(), &old); err != nil {
		t.Fatal(err)
	}
	replacement := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: testNS, UID: types.UID("replacement-uid")},
		Spec: v1.ServerRequestSpec{ServerName: "everything", RequestedBy: "user01@example.com", Server: v1.ServerSpec{Image: timeDigest, Transport: "stdio"}}}
	if err := c.Create(t.Context(), replacement); err != nil {
		t.Fatal(err)
	}
	r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user(a, "user12@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, req.Name)})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "already exists for another request") || !strings.Contains(r.Body.String(), "deny this request") {
		t.Fatalf("replacement approval: %d %s", r.Code, r.Body)
	}
	got := requestOf(t, c, req.Name)
	if got.Status.Decision != "" || got.Status.PullRequestBy != "" || got.Status.DecidedAt != nil {
		t.Fatalf("the replacement was decided: %+v", got.Status)
	}
	srv, ok := getServer(t, c, "everything")
	if !ok || srv.Spec.Image != echoDigest || srv.Annotations[requestUIDKey] != req.UID {
		t.Fatalf("the first server changed: %+v %v", srv.Spec, srv.Annotations)
	}
}

// Issue 1247: recovery from a failed or duplicate create requires both the request name and the request UID annotation.
func TestServerRecoveryRequiresTheSameRequestUID(t *testing.T) {
	for _, tc := range []struct {
		name string
		ann  func(reqName, uid string) map[string]string
	}{
		{"different request UID", func(name, _ string) map[string]string {
			return map[string]string{requestKey: name, requestUIDKey: "old-request-uid"}
		}},
		{"missing request UID", func(name, _ string) map[string]string { return map[string]string{requestKey: name} }},
		{"another request", func(_, _ string) map[string]string {
			return map[string]string{requestKey: "other-request", requestUIDKey: "other-uid"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, c, a := serversFixture(t)
			req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
			if err := c.Create(t.Context(), &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "everything", Namespace: testNS, Annotations: tc.ann(req.Name, req.UID)},
				Spec: v1.ServerSpec{Image: timeDigest, Transport: "stdio"}}); err != nil {
				t.Fatal(err)
			}
			r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: req.UID})
			if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "already exists for another request") || !strings.Contains(r.Body.String(), "deny this request") {
				t.Fatalf("approval: %d %s", r.Code, r.Body)
			}
			got := requestOf(t, c, req.Name)
			if got.Status.Decision != "" || got.Status.PullRequestBy != "" || got.Status.DecidedAt != nil {
				t.Fatalf("the request was decided: %+v", got.Status)
			}
			if srv, ok := getServer(t, c, "everything"); !ok || srv.Spec.Image != timeDigest {
				t.Fatalf("the existing server changed: %+v", srv)
			}
		})
	}
	t.Run("create error with another server", func(t *testing.T) {
		h, c, a := raceFixture(t, nil, interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*v1.Server); ok {
				return errors.New("connection reset by peer")
			}
			return cl.Create(ctx, obj, opts...)
		}})
		req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
		if err := c.Create(t.Context(), &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "everything", Namespace: testNS, Annotations: map[string]string{requestKey: "other-request", requestUIDKey: "other-uid"}},
			Spec: v1.ServerSpec{Image: timeDigest, Transport: "stdio"}}); err != nil {
			t.Fatal(err)
		}
		r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: req.UID})
		if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "already exists for another request") {
			t.Fatalf("approval after a lost create: %d %s", r.Code, r.Body)
		}
		if got := requestOf(t, c, req.Name); got.Status.PullRequestBy != "" || got.Status.DecidedAt != nil || got.Status.Decision != "" {
			t.Fatalf("claim left behind: %+v", got.Status)
		}
	})
}

// A Server that 0.10.0 made has no request UID annotation. It is this request's Server only when the request name, the
// whole spec and the requester are the ones that this approval would write.
func TestApprovalFindsItsServerFromBeforeTheUIDAnnotation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*v1.Server)
		want   int
	}{
		{"the same request", func(*v1.Server) {}, http.StatusOK},
		{"another spec", func(s *v1.Server) { s.Spec.Image = timeDigest }, http.StatusConflict},
		{"another setting", func(s *v1.Server) { s.Spec.Args = []string{"--write"} }, http.StatusConflict},
		{"another requester", func(s *v1.Server) { s.Annotations[requestedByKey] = "user02@example.com" }, http.StatusConflict},
		{"added directly", func(s *v1.Server) { s.Annotations[addedByKey] = "user10@example.com" }, http.StatusConflict},
		{"another request", func(s *v1.Server) { s.Annotations[requestKey] = "other-request" }, http.StatusConflict},
		{"another UID", func(s *v1.Server) { s.Annotations[requestUIDKey] = "old-request-uid" }, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, c, a := serversFixture(t)
			req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
			srv := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "everything", Namespace: testNS, Annotations: map[string]string{
				requestedByKey: "user01@example.com", approvedByKey: "user12@example.com", requestKey: req.Name}},
				Spec: requestOf(t, c, req.Name).Spec.Server}
			tc.change(srv)
			if err := c.Create(t.Context(), srv); err != nil {
				t.Fatal(err)
			}
			r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: req.UID})
			if r.Code != tc.want {
				t.Fatalf("approval: %d %s", r.Code, r.Body)
			}
			decision := ""
			if tc.want == http.StatusOK {
				decision = "Approved"
			}
			if got := requestOf(t, c, req.Name).Status.Decision; got != decision {
				t.Fatalf("decision %q, want %q", got, decision)
			}
		})
	}
}

// proposalListRepo refuses to open a pull request and lists other open pull requests, for lost-answer recovery tests.
type proposalListRepo struct {
	recordingRepo
	open    []PullRequest
	openErr error
}

func (r *proposalListRepo) OpenPullRequest(context.Context, string, string, string, FileChange) (PullRequest, error) {
	return PullRequest{}, r.openErr
}
func (r *proposalListRepo) OpenPullRequests(context.Context) ([]PullRequest, error) {
	return r.open, nil
}

// Issue 1247: GitOps recovery from a lost answer takes only a pull request with the same request UID.
func TestGitOpsRecoveryRequiresTheSameRequestUID(t *testing.T) {
	for _, tc := range []struct {
		name string
		uid  string
	}{
		{"different request UID", "old-request-uid"},
		{"missing request UID", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &proposalListRepo{openErr: errors.New("connection reset by peer"),
				open: []PullRequest{{Number: 5, URL: "u5", Branch: "ambit/add-server-everything-1796471842", Author: "user11@example.com", RequestUID: tc.uid}}}
			g, f := gitopsRace(repo, interceptor.Funcs{})
			h, c, a := raceFixture(t, g, f)
			req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: timeDigest}).Body.String())
			r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: req.UID})
			if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "already adds everything for another request") || !strings.Contains(r.Body.String(), "deny this request") {
				t.Fatalf("approval: %d %s", r.Code, r.Body)
			}
			got := requestOf(t, c, req.Name)
			if got.Status.PullRequest != "" || got.Status.PullRequestBranch != "" || got.Status.PullRequestBy != "" || got.Status.DecidedAt != nil || got.Status.Decision != "" {
				t.Fatalf("the request is linked or claimed: %+v", got.Status)
			}
			if len(repo.files) != 0 {
				t.Fatalf("a pull request was opened: %+v", repo.files)
			}
		})
	}
}
