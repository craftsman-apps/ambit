package console

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// raceFixture is a console on a fake cluster whose calls pass through f, so a test can do something else between
// the console's read of a request and its writes: the moment a deny or a withdraw arrives together with an approval.
func raceFixture(t *testing.T, gitops *GitOps, f interceptor.Funcs) (http.Handler, client.Client, *Auth) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	inner := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&v1.Server{}, &v1.ServerRequest{}).Build()
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore()}
	return NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: interceptor.NewClient(inner, withRequestUIDs(f)), Namespace: testNS, GitOps: gitops}), inner, auth
}

func requestOf(t *testing.T, c client.Client, name string) v1.ServerRequest {
	t.Helper()
	var q v1.ServerRequest
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: name}, &q); err != nil {
		t.Fatal(err)
	}
	return q
}

// decideBehindTheConsole writes a decision on the request the way a second console call would.
func decideBehindTheConsole(t *testing.T, c client.Client, name, decision string) {
	t.Helper()
	q := requestOf(t, c, name)
	now := metav1.Now()
	q.Status = v1.ServerRequestStatus{Decision: decision, DecidedBy: "someone@example.com", DecidedAt: &now}
	if err := c.Status().Update(t.Context(), &q); err != nil {
		t.Fatal(err)
	}
}

// #513: a deny or a withdraw is written after the approval read the request and before its first write. The approval
// must lose: no Server, and the request keeps the other decision.
func TestApprovalLosesToADecisionWrittenAfterItsRead(t *testing.T) {
	for _, decision := range []string{"Denied", "Withdrawn"} {
		t.Run(decision, func(t *testing.T) {
			var c client.Client
			var name string
			done := false
			h, c, a := raceFixture(t, nil, interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, cl client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				if !done { // the approval's first write, the claim
					done = true
					decideBehindTheConsole(t, c, name, decision)
				}
				return cl.SubResource(sub).Update(ctx, obj, opts...)
			}})
			req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
			name = req.Name
			r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)})
			if r.Code != http.StatusConflict {
				t.Fatalf("approve: %d %s", r.Code, r.Body)
			}
			if _, ok := getServer(t, c, "everything"); ok {
				t.Fatalf("a Server exists although the request says %s", decision)
			}
			if got := requestOf(t, c, name).Status.Decision; got != decision {
				t.Fatalf("decision %q, want %q", got, decision)
			}
		})
	}
}

// #513: a deny or a withdraw that comes while the Server is being created is refused, and the approval completes.
func TestDecisionDuringTheCreateIsRefused(t *testing.T) {
	var h http.Handler
	var a *Auth
	var name string
	var codes []int
	var bodies []string
	h, c, a := raceFixture(t, nil, interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if _, ok := obj.(*v1.Server); ok {
			for _, step := range []struct{ verb, who string }{{"deny", "user12@example.com"}, {"withdraw", "user01@example.com"}} {
				role := RoleApprover
				if step.verb == "withdraw" {
					role = RoleViewer
				}
				r := do(t, h, "POST", "/api/server-requests/"+name+"/"+step.verb, user(a, step.who, role), DecisionInput{UID: uidOfRequest(t, cl, name)})
				codes, bodies = append(codes, r.Code), append(bodies, r.Body.String())
			}
		}
		return cl.Create(ctx, obj, opts...)
	}})
	req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
	name = req.Name
	if r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)}); r.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	if len(codes) != 2 {
		t.Fatalf("the Server was created %d times", len(codes))
	}
	for i, code := range codes {
		if code != http.StatusConflict || !strings.Contains(bodies[i], "being approved by user11@example.com") {
			t.Errorf("decision during the create: %d %s", code, bodies[i])
		}
	}
	if _, ok := getServer(t, c, "everything"); !ok {
		t.Fatal("no Server")
	}
	if q := requestOf(t, c, name); q.Status.Decision != "Approved" || q.Status.DecidedBy != "user11@example.com" {
		t.Fatalf("status %+v", q.Status)
	}
}

// #513: when the create fails, the claim is released: the request waits again and can be denied or approved.
func TestFailedCreateReleasesTheClaim(t *testing.T) {
	fail := true
	h, c, a := raceFixture(t, nil, interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if _, ok := obj.(*v1.Server); ok && fail {
			return errors.New("the API server is not reachable")
		}
		return cl.Create(ctx, obj, opts...)
	}})
	req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
	approver := user(a, "user11@example.com", RoleApprover)
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", approver, DecisionInput{UID: req.UID}); r.Code < 500 {
		t.Fatalf("approve with a failing create: %d %s", r.Code, r.Body)
	}
	if q := requestOf(t, c, req.Name); q.Status.Decision != "" || q.Status.PullRequestBy != "" || q.Status.DecidedAt != nil {
		t.Fatalf("claim left behind: %+v", q.Status)
	}
	fail = false
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user(a, "user12@example.com", RoleApprover), DecisionInput{UID: req.UID}); r.Code != http.StatusOK {
		t.Fatalf("approve again: %d %s", r.Code, r.Body)
	}
}

// A claim that nobody finished (the console stopped) does not block the request for ever.
func TestOldClaimExpires(t *testing.T) {
	h, c, a := raceFixture(t, nil, interceptor.Funcs{})
	req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
	claim := func(age time.Duration) {
		q := requestOf(t, c, req.Name)
		at := metav1.NewTime(time.Now().Add(-age))
		q.Status = v1.ServerRequestStatus{PullRequestBy: "user11@example.com", DecidedAt: &at}
		if err := c.Status().Update(t.Context(), &q); err != nil {
			t.Fatal(err)
		}
	}
	deny := user(a, "user12@example.com", RoleApprover)
	claim(time.Minute)
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/deny", deny, DecisionInput{UID: req.UID}); r.Code != http.StatusConflict {
		t.Fatalf("deny of a fresh claim: %d %s", r.Code, r.Body)
	}
	claim(claimTTL + time.Minute)
	if r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/deny", deny, DecisionInput{UID: req.UID}); r.Code != http.StatusOK {
		t.Fatalf("deny of an old claim: %d %s", r.Code, r.Body)
	}
}

func gitopsRace(repo PullRequester, f interceptor.Funcs) (*GitOps, interceptor.Funcs) {
	return &GitOps{Repo: repo, Repository: "acme/config", Branch: "main", Dir: "ambit"}, f
}

// #513, GitOps mode: a decision written after the read stops the approval before the pull request is opened.
func TestGitOpsApprovalLosesToADecisionWrittenAfterItsRead(t *testing.T) {
	repo := &recordingRepo{}
	var c client.Client
	var name string
	done := false
	g, f := gitopsRace(repo, interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, cl client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
		if !done {
			done = true
			decideBehindTheConsole(t, c, name, "Withdrawn")
		}
		return cl.SubResource(sub).Update(ctx, obj, opts...)
	}})
	h, c, a := raceFixture(t, g, f)
	name = decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String()).Name
	if r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)}); r.Code != http.StatusConflict {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	if len(repo.files) != 0 {
		t.Fatalf("a pull request was opened for a withdrawn request: %v", repo.files)
	}
}

// refusingRepo is a Git host that cannot open pull requests.
type refusingRepo struct {
	recordingRepo
	err error
}

func (r *refusingRepo) OpenPullRequest(context.Context, string, string, string, FileChange) (PullRequest, error) {
	return PullRequest{}, r.err
}

// #513, GitOps mode: when the pull request cannot be opened, the claim is released.
func TestGitOpsFailedPullRequestReleasesTheClaim(t *testing.T) {
	g, f := gitopsRace(&refusingRepo{err: errors.New("GitHub returned 502")}, interceptor.Funcs{})
	h, c, a := raceFixture(t, g, f)
	name := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String()).Name
	if r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)}); r.Code != http.StatusBadGateway {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	if q := requestOf(t, c, name); q.Status.PullRequestBy != "" || q.Status.DecidedAt != nil || q.Status.PullRequest != "" {
		t.Fatalf("claim left behind: %+v", q.Status)
	}
	if r := do(t, h, "POST", "/api/server-requests/"+name+"/deny", user(a, "user12@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)}); r.Code != http.StatusOK {
		t.Fatalf("deny after the failed approval: %d %s", r.Code, r.Body)
	}
}

// #513, GitOps mode: a successful approval ends the claim and keeps what the pull request flow needs.
func TestGitOpsApprovalEndsItsClaim(t *testing.T) {
	g, f := gitopsRace(&recordingRepo{}, interceptor.Funcs{})
	h, c, a := raceFixture(t, g, f)
	name := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String()).Name
	if r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name), Comment: "ok"}); r.Code != http.StatusAccepted {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	q := requestOf(t, c, name)
	if q.Status.DecidedAt != nil || q.Status.Decision != "" || q.Status.PullRequestBy != "user11@example.com" || q.Status.PullRequestBranch == "" || q.Status.Comment != "ok" {
		t.Fatalf("status %+v", q.Status)
	}
}

// #514: an add must not replace servers/<name>.yaml that is already on the base branch, whether Argo CD synced it or not.
func TestAddOfAServerAlreadyInGitIsRefused(t *testing.T) {
	const path = "ambit/servers/everything.yaml"
	t.Run("the helper", func(t *testing.T) {
		gh, fake := githubFixture(t, map[string]string{path: "image: other"})
		g := &GitOps{Repo: gh, Branch: "main", Dir: "ambit"}
		m, _ := Manifest("Server", "everything", nil, nil, v1.ServerSpec{Image: echoDigest, Transport: "stdio"})
		if _, err := g.Propose(t.Context(), "add", "Server", "servers", "everything", "admin@example.com", m); !errors.Is(err, ErrAlreadyInRepo) {
			t.Fatalf("add over a file in Git: %v, want ErrAlreadyInRepo", err)
		}
		if len(fake.fileCommits) != 0 || len(fake.prs) != 0 || len(fake.branches) != 0 {
			t.Fatalf("nothing may be written: commits %v, prs %v, branches %v", fake.fileCommits, fake.prs, fake.branches)
		}
		// A server that is not in Git is added as before.
		if _, err := g.Propose(t.Context(), "add", "Server", "servers", "time-2", "admin@example.com", m); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("direct add", func(t *testing.T) {
		gh, fake := githubFixture(t, map[string]string{path: "image: other"})
		g, f := gitopsRace(gh, interceptor.Funcs{})
		h, _, a := raceFixture(t, g, f)
		r := do(t, h, "POST", "/api/servers", user(a, "admin@ambit.local", RoleAdmin), RequestInput{ServerName: "everything", Image: echoDigest})
		if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "servers/everything.yaml") {
			t.Fatalf("add: %d %s", r.Code, r.Body)
		}
		if len(fake.prs) != 0 || fake.fileCommits[path] != "" {
			t.Fatalf("pull requests %v, commits %v", fake.prs, fake.fileCommits)
		}
	})

	t.Run("approval", func(t *testing.T) {
		gh, fake := githubFixture(t, map[string]string{path: "image: other"})
		g, f := gitopsRace(gh, interceptor.Funcs{})
		h, c, a := raceFixture(t, g, f)
		name := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String()).Name
		r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)})
		if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "servers/everything.yaml") {
			t.Fatalf("approve: %d %s", r.Code, r.Body)
		}
		if len(fake.prs) != 0 || fake.fileCommits[path] != "" {
			t.Fatalf("pull requests %v, commits %v", fake.prs, fake.fileCommits)
		}
		// The request waits again, so an approver can deny it.
		if q := requestOf(t, c, name); q.Status.PullRequestBy != "" || q.Status.DecidedAt != nil {
			t.Fatalf("claim left behind: %+v", q.Status)
		}
		if r := do(t, h, "POST", "/api/server-requests/"+name+"/deny", user(a, "user12@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)}); r.Code != http.StatusOK {
			t.Fatalf("deny: %d %s", r.Code, r.Body)
		}
	})
}

// A comment that the CRD would refuse is refused before the Server is created, not after.
func TestApprovalWithATooLongCommentCreatesNothing(t *testing.T) {
	h, c, a := raceFixture(t, nil, interceptor.Funcs{})
	name := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String()).Name
	r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name), Comment: strings.Repeat("a", 2001)})
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "at most 2000") {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	if _, ok := getServer(t, c, "everything"); ok {
		t.Fatal("a Server was created")
	}
	if q := requestOf(t, c, name); q.Status.PullRequestBy != "" || q.Status.Decision != "" {
		t.Fatalf("status %+v", q.Status)
	}
}

// #526 item 1: a create that is committed while its response is lost must not release the claim: the console looks the
// object up again. Found: the approval goes on. Not found: the claim is released. Not known: the claim stays and ends by itself.
func TestLostCreateResponseIsLookedUpBeforeTheClaimIsReleased(t *testing.T) {
	t.Run("the Server exists: the approval completes", func(t *testing.T) {
		h, c, a := raceFixture(t, nil, interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*v1.Server); ok {
				if err := cl.Create(ctx, obj, opts...); err != nil {
					return err
				}
				return errors.New("connection reset by peer") // written, and the answer never came
			}
			return cl.Create(ctx, obj, opts...)
		}})
		name := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String()).Name
		if r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)}); r.Code != http.StatusOK {
			t.Fatalf("approve: %d %s", r.Code, r.Body)
		}
		if _, ok := getServer(t, c, "everything"); !ok {
			t.Fatal("no Server")
		}
		if q := requestOf(t, c, name); q.Status.Decision != "Approved" {
			t.Fatalf("status %+v", q.Status)
		}
	})
	t.Run("not known: the claim stays", func(t *testing.T) {
		lost := false // the lookups fail only after the create
		h, c, a := raceFixture(t, nil, interceptor.Funcs{
			Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*v1.Server); ok {
					lost = true
					return errors.New("connection reset by peer")
				}
				return cl.Create(ctx, obj, opts...)
			},
			Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*v1.Server); ok && lost {
					return errors.New("the API server is not reachable")
				}
				return cl.Get(ctx, key, obj, opts...)
			}})
		name := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String()).Name
		if r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)}); r.Code < 500 {
			t.Fatalf("approve: %d %s", r.Code, r.Body)
		}
		if q := requestOf(t, c, name); q.Status.PullRequestBy != "user11@example.com" || q.Status.DecidedAt == nil {
			t.Fatalf("the claim was released although the Server may exist: %+v", q.Status)
		}
		if r := do(t, h, "POST", "/api/server-requests/"+name+"/deny", user(a, "user12@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)}); r.Code != http.StatusConflict {
			t.Fatalf("deny while the claim stands: %d %s", r.Code, r.Body)
		}
	})
}

// lostRepo is a Git host that opens the pull request and then loses the answer.
type lostRepo struct {
	recordingRepo
	opened    []PullRequest
	listFails bool
}

func (r *lostRepo) OpenPullRequest(ctx context.Context, branch, title, body string, f FileChange) (PullRequest, error) {
	pr, err := r.recordingRepo.OpenPullRequest(ctx, branch, title, body, f)
	pr.Author, pr.RequestUID = requestedBy(body), requestUIDFromBody(body)
	r.opened = append(r.opened, pr)
	if err != nil {
		return pr, err
	}
	return PullRequest{}, errors.New("connection reset by peer")
}
func (r *lostRepo) OpenPullRequests(context.Context) ([]PullRequest, error) {
	if r.listFails {
		return nil, errors.New("GitHub is not reachable")
	}
	return r.opened, nil
}

func TestLostPullRequestResponseIsLookedUpBeforeTheClaimIsReleased(t *testing.T) {
	t.Run("the pull request exists: the approval goes on", func(t *testing.T) {
		repo := &lostRepo{}
		g, f := gitopsRace(repo, interceptor.Funcs{})
		h, c, a := raceFixture(t, g, f)
		name := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String()).Name
		if r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)}); r.Code != http.StatusAccepted {
			t.Fatalf("approve: %d %s", r.Code, r.Body)
		}
		q := requestOf(t, c, name)
		if q.Status.PullRequest == "" || q.Status.PullRequestBranch != repo.opened[0].Branch || q.Status.DecidedAt != nil || q.Status.PullRequestBy != "user11@example.com" {
			t.Fatalf("status %+v", q.Status)
		}
	})
	t.Run("another person's pull request for the same name is not taken", func(t *testing.T) {
		repo := &lostRepo{opened: []PullRequest{{Number: 5, Branch: "ambit/add-server-everything-1796471842", Author: "user12@example.com"}}}
		g, f := gitopsRace(repo, interceptor.Funcs{})
		h, c, a := raceFixture(t, g, f)
		name := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String()).Name
		// the lost answer of user11's approval: his own pull request is in the list as well, so it is found, and the other one is not
		if r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)}); r.Code != http.StatusAccepted {
			t.Fatalf("approve: %d %s", r.Code, r.Body)
		}
		if q := requestOf(t, c, name); q.Status.PullRequestBranch != repo.opened[1].Branch {
			t.Fatalf("took %q, want its own %q", q.Status.PullRequestBranch, repo.opened[1].Branch)
		}
	})
	t.Run("not known: the claim stays", func(t *testing.T) {
		repo := &lostRepo{listFails: true}
		g, f := gitopsRace(repo, interceptor.Funcs{})
		h, c, a := raceFixture(t, g, f)
		name := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String()).Name
		if r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)}); r.Code != http.StatusBadGateway {
			t.Fatalf("approve: %d %s", r.Code, r.Body)
		}
		if q := requestOf(t, c, name); q.Status.PullRequestBy != "user11@example.com" || q.Status.DecidedAt == nil {
			t.Fatalf("the claim was released although the pull request may exist: %+v", q.Status)
		}
	})
}

// Issue 1247: a request replaced between the read and the write is not decided by the stale write: the write carries
// the first UID and resourceVersion, the API server refuses it, and the replacement stays pending.
func TestRequestReplacedBetweenTheReadAndTheWriteIsNotDecided(t *testing.T) {
	for _, tc := range []struct {
		name   string
		gitops bool
		verb   string
	}{
		{"direct approve", false, "approve"},
		{"GitOps approve", true, "approve"},
		{"deny", false, "deny"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c client.Client
			var repo *recordingRepo
			var gitops *GitOps
			if tc.gitops {
				repo = &recordingRepo{}
				gitops = &GitOps{Repo: repo, Repository: "acme/config", Branch: "main", Dir: "ambit"}
			}
			var name, firstUID, firstRV, outgoingUID, outgoingRV string
			attempts := 0
			replaced := false
			h, c, a := raceFixture(t, gitops, interceptor.Funcs{SubResourceUpdate: func(ctx context.Context, cl client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				q, ok := obj.(*v1.ServerRequest)
				if !ok {
					return cl.SubResource(sub).Update(ctx, obj, opts...)
				}
				attempts++
				if replaced {
					t.Errorf("a second status write followed the refused one")
					return apierrors.NewConflict(schema.GroupResource{Group: v1.GroupVersion.Group, Resource: "serverrequests"}, q.Name, errors.New("request changed"))
				}
				outgoingUID, outgoingRV = string(q.UID), q.ResourceVersion
				// Replace the stored object between the handler's read and this write.
				var old v1.ServerRequest
				if err := c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: name}, &old); err != nil {
					t.Fatal(err)
				}
				if err := c.Delete(ctx, &old); err != nil {
					t.Fatal(err)
				}
				replacement := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNS, UID: "replacement-uid"},
					Spec: v1.ServerRequestSpec{ServerName: "everything", RequestedBy: "user01@example.com", Server: v1.ServerSpec{Image: timeDigest, Transport: "stdio"}}}
				if err := c.Create(ctx, replacement); err != nil {
					t.Fatal(err)
				}
				var cur v1.ServerRequest
				if err := c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: name}, &cur); err != nil {
					t.Fatal(err)
				}
				replaced = true
				// A real API server refuses a write whose UID or resourceVersion does not match the stored object. The
				// fake client can reuse resourceVersions, so enforce both preconditions here.
				if outgoingUID != firstUID || outgoingRV != firstRV {
					t.Errorf("the write carried uid %q resourceVersion %q, want %q and %q", outgoingUID, outgoingRV, firstUID, firstRV)
					return apierrors.NewConflict(schema.GroupResource{Group: v1.GroupVersion.Group, Resource: "serverrequests"}, q.Name, errors.New("precondition failed"))
				}
				if outgoingUID != string(cur.UID) || outgoingRV != cur.ResourceVersion {
					return apierrors.NewConflict(schema.GroupResource{Group: v1.GroupVersion.Group, Resource: "serverrequests"}, q.Name, errors.New("the request was replaced"))
				}
				return cl.SubResource(sub).Update(ctx, obj, opts...)
			}})
			req := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String())
			name = req.Name
			before := requestOf(t, c, name)
			firstUID, firstRV = string(before.UID), before.ResourceVersion
			r := do(t, h, "POST", "/api/server-requests/"+name+"/"+tc.verb, user(a, "user11@example.com", RoleApprover), DecisionInput{UID: req.UID})
			if r.Code != http.StatusConflict {
				t.Fatalf("%s: %d %s", tc.verb, r.Code, r.Body)
			}
			if !replaced || attempts != 1 {
				t.Fatalf("status writes: %d (replaced %v), want one", attempts, replaced)
			}
			if outgoingUID != firstUID || outgoingRV != firstRV {
				t.Fatalf("the write carried uid %q resourceVersion %q, want %q and %q", outgoingUID, outgoingRV, firstUID, firstRV)
			}
			got := requestOf(t, c, name)
			if string(got.UID) != "replacement-uid" || got.Status.Decision != "" || got.Status.PullRequestBy != "" || got.Status.DecidedAt != nil ||
				got.Status.PullRequest != "" || got.Status.PullRequestBranch != "" {
				t.Fatalf("the replacement changed: uid %s status %+v", got.UID, got.Status)
			}
			if _, ok := getServer(t, c, "everything"); ok {
				t.Fatal("a Server was created from the stale write")
			}
			if repo != nil && len(repo.files) != 0 {
				t.Fatalf("a pull request was opened from the stale write: %+v", repo.files)
			}
		})
	}
}

// #526 item 4: while an approval runs, the list says who is approving, so the page can show it and not offer the buttons.
func TestListNamesWhoIsApprovingARequest(t *testing.T) {
	h, c, a := raceFixture(t, nil, interceptor.Funcs{})
	name := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String()).Name
	list := func() RequestView {
		r := do(t, h, "GET", "/api/server-requests", user(a, "user12@example.com", RoleApprover), nil)
		if r.Code != http.StatusOK {
			t.Fatalf("list: %d %s", r.Code, r.Body)
		}
		l := decodeAs[[]RequestView](t, r.Body.String())
		if len(l) != 1 {
			t.Fatalf("list %+v", l)
		}
		return l[0]
	}
	if v := list(); v.ApprovingBy != "" {
		t.Fatalf("approving by %q before any claim", v.ApprovingBy)
	}
	claim := func(age time.Duration) {
		q := requestOf(t, c, name)
		at := metav1.NewTime(time.Now().Add(-age))
		q.Status = v1.ServerRequestStatus{PullRequestBy: "user11@example.com", DecidedAt: &at}
		if err := c.Status().Update(t.Context(), &q); err != nil {
			t.Fatal(err)
		}
	}
	claim(time.Minute)
	if v := list(); v.ApprovingBy != "user11@example.com" {
		t.Fatalf("approving by %q, want the claim's owner", v.ApprovingBy)
	}
	claim(claimTTL + time.Minute) // a claim that nobody finished is not an approval in progress
	if v := list(); v.ApprovingBy != "" {
		t.Fatalf("approving by %q for an old claim", v.ApprovingBy)
	}
}
