package console

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// recordingRepo is a Git host that remembers what the console proposed.
type recordingRepo struct {
	files    []FileChange
	bodies   []string
	existing map[string]string // files that the repository has, by path (ReadFile)
}

func (r *recordingRepo) OpenPullRequest(_ context.Context, branch, title, body string, f FileChange) (PullRequest, error) {
	r.files = append(r.files, f)
	r.bodies = append(r.bodies, body)
	return PullRequest{Number: len(r.files), URL: "https://github.com/acme/config/pull/" + itoa(len(r.files)), Title: title, Branch: branch}, nil
}
func (r *recordingRepo) OpenPullRequests(context.Context) ([]PullRequest, error) { return nil, nil }
func (r *recordingRepo) PullRequestState(context.Context, int) (PullRequestState, error) {
	return PullRequestState{}, nil
}
func (r *recordingRepo) Contains(context.Context, string, string) (bool, error) { return false, nil }

func (r *recordingRepo) OpenPullRequestFiles(_ context.Context, branch, title, _ string, files []FileChange) (PullRequest, error) {
	r.files = append(r.files, files...)
	return PullRequest{Number: 1, Title: title, Branch: branch}, nil
}
func (r *recordingRepo) PullRequestByBranch(context.Context, string) (PullRequestState, bool, error) {
	return PullRequestState{}, false, nil
}
func (r *recordingRepo) DeleteBranch(context.Context, string) error { return nil }
func (r *recordingRepo) ReadFile(_ context.Context, _, path string) ([]byte, bool, error) {
	c, ok := r.existing[path]
	return []byte(c), ok, nil
}

func TestProposeObjectsOpensOnePullRequestAndValidatesEach(t *testing.T) {
	repo := &recordingRepo{}
	g := &GitOps{Repo: repo, Branch: "main", Dir: "ambit"}
	ok, _ := Manifest("AccessRule", "eng-time", nil, nil, map[string]any{"groups": []string{"eng"}, "models": []string{"gemma"}})
	ok2, _ := Manifest("AccessRule", "ml-time", nil, nil, map[string]any{"groups": []string{"ml"}, "models": []string{"gemma"}})
	pr, err := g.ProposeObjects(t.Context(), "ambit/add-x-1", "Ambit: add x", "user10@example.com", []ProposedObject{
		{Kind: "AccessRule", Plural: "accessrules", Name: "eng-time", Manifest: ok},
		{Kind: "AccessRule", Plural: "accessrules", Name: "ml-time", Manifest: ok2},
	})
	if err != nil || pr.Branch != "ambit/add-x-1" || len(repo.files) != 2 || repo.files[1].Path != "ambit/accessrules/ml-time.yaml" {
		t.Fatalf("pr %+v err %v files %v", pr, err, repo.files)
	}
	repo.files = nil
	bad, _ := Manifest("AccessRule", "bad", nil, nil, map[string]any{"nonsense": true})
	_, err = g.ProposeObjects(t.Context(), "ambit/add-y-1", "t", "p", []ProposedObject{{Kind: "AccessRule", Plural: "accessrules", Name: "eng-time", Manifest: ok}, {Kind: "AccessRule", Plural: "accessrules", Name: "bad", Manifest: bad}})
	var inv *InvalidChange
	if !errors.As(err, &inv) || len(repo.files) != 0 {
		t.Fatalf("want InvalidChange and no pull request, got %v files %v", err, repo.files)
	}
}

func gitopsFixture(t *testing.T) (http.Handler, client.Client, *Auth, *recordingRepo) {
	t.Helper()
	_, c, a := serversFixture(t)
	repo := &recordingRepo{}
	h := NewServer(a, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS,
		GitOps: &GitOps{Repo: repo, Repository: "acme/config", Branch: "main", Dir: "ambit"}})
	return h, c, a, repo
}

func TestGitOpsRuleChangesBecomePullRequests(t *testing.T) {
	h, c, a, repo := gitopsFixture(t)
	admin := user(a, "user10@example.com", RoleAdmin)
	if cfg := decodeAs[Config](t, do(t, h, "GET", "/api/config", admin, nil).Body.String()); cfg.Mode != "gitops" || cfg.Repository != "acme/config" {
		t.Fatalf("config %+v", cfg)
	}
	r := do(t, h, "POST", "/api/access-rules", admin, RuleInput{Name: "ml-time", Groups: []string{"ml-research"}, Servers: []v1.ServerAccess{{Name: "time"}}})
	if r.Code != http.StatusAccepted {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	if p := decodeAs[Proposed](t, r.Body.String()); p.PullRequest.Number != 1 || p.PullRequest.Title != "Ambit: create access rule ml-time" {
		t.Fatalf("proposed %+v", p)
	}
	var ar v1.AccessRule
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "ml-time"}, &ar); err == nil {
		t.Fatal("GitOps mode wrote to the cluster")
	}
	f := repo.files[0]
	if f.Path != "ambit/accessrules/ml-time.yaml" || !strings.Contains(string(f.Content), "- ml-research") ||
		!strings.Contains(string(f.Content), "ambitproject.dev/created-by: user10@example.com") || strings.Contains(string(f.Content), "namespace:") {
		t.Fatalf("file %s:\n%s", f.Path, f.Content)
	}

	// eng-time is synced from Git (Argo CD's annotation): in GitOps mode it is edited by pull request, not refused.
	c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng-time"}, &ar)
	ar.Annotations = map[string]string{"argocd.argoproj.io/tracking-id": "ambit-config:ambitproject.dev/AccessRule:ambit-system/eng-time"}
	c.Update(t.Context(), &ar)
	synced, _ := Manifest("AccessRule", "eng-time", nil, nil, ar.Spec) // the file that Argo CD synced
	repo.existing = map[string]string{"ambit/accessrules/eng-time.yaml": string(synced)}
	r = do(t, h, "PUT", "/api/access-rules/eng-time", admin, RuleInput{Version: ruleV(t, c, "eng-time"), Groups: []string{"eng", "finance"}})
	if r.Code != http.StatusAccepted || strings.Contains(string(repo.files[1].Content), "argocd") {
		t.Fatalf("update: %d %s\n%s", r.Code, r.Body, repo.files[1].Content)
	}
	if !strings.Contains(string(repo.files[1].Content), "get_current_time") {
		t.Fatalf("update dropped the rule's servers:\n%s", repo.files[1].Content)
	}
	if r := do(t, h, "DELETE", "/api/access-rules/eng-time", admin, nil); r.Code != http.StatusAccepted || repo.files[2].Content != nil {
		t.Fatalf("delete: %d %+v", r.Code, repo.files[2])
	}
	c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "eng-time"}, &ar)
	if len(ar.Spec.Groups) != 1 {
		t.Fatalf("cluster changed: %+v", ar.Spec)
	}
}

func TestGitOpsApprovalOpensAPullRequestInsteadOfCreatingTheServer(t *testing.T) {
	h, c, a, repo := gitopsFixture(t)
	r := do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest})
	req := decodeAs[RequestView](t, r.Body.String())
	r = do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: req.UID, Comment: "ok"})
	if r.Code != http.StatusAccepted {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	var srv v1.Server
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "everything"}, &srv); err == nil {
		t.Fatal("server created before the pull request was merged")
	}
	f := repo.files[0]
	if f.Path != "ambit/servers/everything.yaml" || !strings.Contains(string(f.Content), echoDigest) ||
		!strings.Contains(string(f.Content), "ambitproject.dev/approved-by: user11@example.com") ||
		!strings.Contains(string(f.Content), "ambitproject.dev/server-request-uid: "+req.UID) {
		t.Fatalf("file %s:\n%s", f.Path, f.Content)
	}
	if len(repo.bodies) != 1 || !strings.Contains(repo.bodies[0], "Request UID: "+req.UID) {
		t.Fatalf("pull request body does not carry the request UID: %v", repo.bodies)
	}
	var q v1.ServerRequest
	c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: req.Name}, &q)
	if q.Status.Decision != "" || q.Status.PullRequestBy != "user11@example.com" || q.Status.PullRequestBranch == "" || q.Status.PullRequest != "https://github.com/acme/config/pull/1" {
		t.Fatalf("request status %+v", q.Status)
	}
}

func TestDirectModeReportsItself(t *testing.T) {
	h, _, a := serversFixture(t)
	if cfg := decodeAs[Config](t, do(t, h, "GET", "/api/config", user(a, "x@example.com", RoleViewer), nil).Body.String()); cfg.Mode != "direct" {
		t.Fatalf("%+v", cfg)
	}
}

// A Bedrock Model that uses the gateway's AWS identity has no credentialsRef; writing it to Git must not add one.
func TestManifestOmitsMissingCredentialsRef(t *testing.T) {
	spec := v1.ModelSpec{Provider: "Bedrock", Model: "anthropic.claude-sonnet-4-5-20250929-v1:0",
		Price: &v1.ModelPrice{InputPerMillionTokens: "3", OutputPerMillionTokens: "15"}}
	b, err := Manifest("Model", "claude", nil, nil, spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "credentialsRef") || strings.Contains(string(b), "azure") || strings.Contains(string(b), "bedrock:") {
		t.Fatalf("manifest has fields the Model does not:\n%s", b)
	}
	v, err := validator() // the same check Propose runs before opening a pull request
	if err != nil {
		t.Fatal(err)
	}
	if p, _, err := v.File(t.Context(), bytes.NewReader(b)); err != nil || len(p) != 0 {
		t.Fatalf("manifest is not valid: %v %v", p, err)
	}
}

// branchRepo remembers the branch of each pull request.
type branchRepo struct {
	recordingRepo
	branches []string
}

func (r *branchRepo) OpenPullRequest(ctx context.Context, branch, title, body string, f FileChange) (PullRequest, error) {
	r.branches = append(r.branches, branch)
	return r.recordingRepo.OpenPullRequest(ctx, branch, title, body, f)
}

// #526 item 3: a retry in the same second gets another branch name, not a duplicate ref.
func TestProposeBranchNamesDifferInTheSameSecond(t *testing.T) {
	repo := &branchRepo{}
	g := &GitOps{Repo: repo, Repository: "acme/config", Branch: "main", Dir: "ambit"}
	m, _ := Manifest("Server", "everything", nil, nil, v1.ServerSpec{Image: echoDigest, Transport: "stdio"})
	for range 3 {
		if _, err := g.Propose(t.Context(), "add", "Server", "servers", "everything", "admin@example.com", m); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	for _, b := range repo.branches {
		if seen[b] {
			t.Fatalf("branch %q was used twice: %v", b, repo.branches)
		}
		seen[b] = true
	}
}

// The repository check refuses a wrong temporaryFolder: that is the admin's input, not a failed repository.
func TestGitOpsAddWithAWrongTemporaryFolderIsRefused(t *testing.T) {
	h, _, a, repo := gitopsFixture(t)
	r := do(t, h, "POST", "/api/servers", user(a, "admin@example.com", RoleAdmin), RequestInput{ServerName: "memory", Image: echoDigest,
		TemporaryFolder: &v1.TemporaryFolder{SizeMiB: 64, MountPath: "/etc/x"}})
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "mountPath") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if len(repo.files) != 0 {
		t.Fatalf("a pull request was opened: %+v", repo.files)
	}
}

// The request UID is the console's own line above the YAML block. A line inside the block is part of the manifest.
func TestRequestUIDIsReadOnlyAboveTheYAMLBlock(t *testing.T) {
	const block = "```yaml\nspec:\n  displayName: |\nRequest UID: from-the-manifest\n```\n"
	if got := requestUIDFromBody("Requested by user11@example.com in the Ambit console.\n\n" + block); got != "" {
		t.Errorf("read %q from the YAML block", got)
	}
	if got := requestUIDFromBody("Requested by user11@example.com in the Ambit console.\r\nRequest UID: uid-1\r\n\r\n" + block); got != "uid-1" {
		t.Errorf("read %q, want uid-1", got)
	}
}
