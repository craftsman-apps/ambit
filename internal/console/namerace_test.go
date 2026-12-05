package console

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// raceRepo is a Git host with a fixed list of open pull requests; it can refuse the first branches as taken.
type raceRepo struct {
	recordingRepo
	open        []PullRequest
	taken       int // the next this many OpenPullRequest calls find the branch already there
	number      int // number of the pull request that is opened
	deleted     []string
	openedNames []string
}

func (r *raceRepo) OpenPullRequest(ctx context.Context, branch, title, body string, f FileChange) (PullRequest, error) {
	r.openedNames = append(r.openedNames, f.Path)
	if r.taken > 0 {
		r.taken--
		return PullRequest{}, ErrBranchExists
	}
	pr, err := r.recordingRepo.OpenPullRequest(ctx, branch, title, body, f)
	pr.Number = r.number
	return pr, err
}
func (r *raceRepo) OpenPullRequests(context.Context) ([]PullRequest, error) { return r.open, nil }
func (r *raceRepo) DeleteBranch(_ context.Context, b string) error {
	r.deleted = append(r.deleted, b)
	return nil
}

func raceGitOps(r *raceRepo) *GitOps {
	return &GitOps{Repo: r, Repository: "acme/config", Branch: "main", Dir: "ambit"}
}

func TestProposeAddLosesToAnOlderPullRequestOfTheSameName(t *testing.T) {
	older := PullRequest{Number: 4, Branch: "ambit/create-accessrule-ml-time-1759300000"}
	manifest, _ := Manifest("AccessRule", "ml-time", nil, nil, map[string]any{"groups": []string{"ml"}, "models": []string{"gemma"}})
	for _, tc := range []struct {
		name     string
		open     []PullRequest
		verb     string
		lost     bool
		wantDrop bool
	}{
		{"older same name", []PullRequest{older}, "create", true, true},
		{"newer same name stays", []PullRequest{{Number: 9, Branch: older.Branch}}, "create", false, false},
		{"other name that starts the same", []PullRequest{{Number: 4, Branch: "ambit/create-accessrule-ml-time-2-1759300000"}}, "create", false, false},
		{"other verb", []PullRequest{{Number: 4, Branch: "ambit/delete-accessrule-ml-time-1759300000"}}, "create", false, false},
		{"an update is not an add", []PullRequest{older}, "update", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &raceRepo{open: tc.open, number: 6}
			_, err := raceGitOps(repo).Propose(t.Context(), tc.verb, "AccessRule", "accessrules", "ml-time", "user10@example.com", manifest)
			if (err == ErrNameRace) != tc.lost || (err != nil && !tc.lost) {
				t.Fatalf("err %v, want lost=%v", err, tc.lost)
			}
			if tc.wantDrop != (len(repo.deleted) == 1) {
				t.Fatalf("deleted branches %v", repo.deleted)
			}
		})
	}
}

func TestProposeBranchTakenInTheSameSecondIsANameRace(t *testing.T) {
	repo := &raceRepo{taken: 1, number: 6}
	manifest, _ := Manifest("AccessRule", "ml-time", nil, nil, map[string]any{"groups": []string{"ml"}, "models": []string{"gemma"}})
	if _, err := raceGitOps(repo).Propose(t.Context(), "create", "AccessRule", "accessrules", "ml-time", "user10@example.com", manifest); err != ErrNameRace {
		t.Fatalf("err %v", err)
	}
}

func TestCreateRuleInGitOpsTriesTheNextDerivedNameAndRefusesAnExplicitOne(t *testing.T) {
	_, c, a := serversFixture(t)
	repo := &raceRepo{taken: 1, number: 6}
	h := NewServer(a, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS, GitOps: raceGitOps(repo)})
	admin := user(a, "user10@example.com", RoleAdmin)

	r := do(t, h, "POST", "/api/access-rules", admin, RuleInput{DisplayName: "ML research", Groups: []string{"ml-research"}, Servers: []v1.ServerAccess{{Name: "time"}}})
	if r.Code != http.StatusAccepted || len(repo.openedNames) != 2 || repo.openedNames[0] == repo.openedNames[1] {
		t.Fatalf("derived: %d %s; tried %v", r.Code, r.Body, repo.openedNames)
	}

	repo.taken, repo.openedNames = 1, nil
	r = do(t, h, "POST", "/api/access-rules", admin, RuleInput{Name: "ml-time", Groups: []string{"ml-research"}, Servers: []v1.ServerAccess{{Name: "time"}}})
	if r.Code != http.StatusConflict || len(repo.openedNames) != 1 {
		t.Fatalf("explicit: %d %s; tried %v", r.Code, r.Body, repo.openedNames)
	}
}

func TestCreateRuleRefusesAGrantThatAnotherWriterAddedWhileTheNameWasRetried(t *testing.T) {
	spec := v1.AccessRuleSpec{Groups: []string{"ml-research"}, Servers: []v1.ServerAccess{{Name: "time"}}}
	first := true
	e := modelFixture(t, false, interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if ar, ok := obj.(*v1.AccessRule); ok && first {
			first = false
			// Another writer takes this name, and also adds a rule with the same grant under another name.
			_ = cl.Create(ctx, &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: "other-writer", Namespace: testNS}, Spec: ar.Spec})
			return apierrors.NewAlreadyExists(schema.GroupResource{Group: v1.GroupVersion.Group, Resource: "accessrules"}, ar.Name)
		}
		return cl.Create(ctx, obj, opts...)
	}}, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: testNS},
		Spec:   v1.ServerSpec{Image: timeDigest, Transport: "stdio", DisplayName: "Time"},
		Status: v1.ServerStatus{Tools: []v1.Tool{{Name: "get_current_time"}}}})
	r := do(t, e.h, "POST", "/api/access-rules", e.ck, RuleInput{DisplayName: "ML research", Groups: spec.Groups, Servers: spec.Servers})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "already grants exactly this") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

func TestDropSecretKeepsASecretThatAModelUses(t *testing.T) {
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ambit-llm-gpt", Namespace: testNS, UID: "u1"}}
	model := &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gpt", Namespace: testNS}, Spec: v1.ModelSpec{CredentialsRef: &v1.SecretRef{Name: sec.Name}}}
	e := modelFixture(t, false, interceptor.Funcs{}, sec, model)
	e.cat.dropSecret(sec, ModelAddInput{Operation: "op1abcde"})
	if len(e.secrets(t)) != 1 {
		t.Fatal("the Secret of a Model that another writer made was deleted")
	}
	if err := e.cl.Delete(t.Context(), model); err != nil {
		t.Fatal(err)
	}
	e.cat.dropSecret(sec, ModelAddInput{Operation: "op1abcde"})
	if len(e.secrets(t)) != 0 {
		t.Fatal("a Secret that no Model uses was kept")
	}
}

func TestOperationModelNameReadsTheBranchOfARetriedPullRequest(t *testing.T) {
	e := modelFixture(t, true, interceptor.Funcs{})
	e.cat.GitOps.Repo = listingRepo{PullRequester: e.cat.GitOps.Repo, open: []PullRequest{
		{Number: 5, Branch: "ambit/add-model-gpt-op1abcde-r1759300000"},
		{Number: 6, Branch: "ambit/add-model-claude-op2abcde"},
	}}
	for op, want := range map[string]string{"op1abcde": "gpt", "op2abcde": "claude", "op3abcde": ""} {
		if got, err := e.cat.operationModelName(t.Context(), ModelAddInput{Operation: op}); err != nil || got != want {
			t.Errorf("operation %s: %q %v, want %q", op, got, err, want)
		}
	}
}

// proxiedGitHub points a GitHub client at the fake through a handler that can answer some requests itself.
func proxiedGitHub(t *testing.T, answer func(w http.ResponseWriter, r *http.Request) bool) *GitHub {
	t.Helper()
	gh, fake := newFakeGitHub(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !answer(w, r) {
			fake.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	gh.API = srv.URL
	return gh
}

func TestOpenPullRequestsReadsEveryPage(t *testing.T) {
	var pages []string
	gh := proxiedGitHub(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != "GET" || !strings.HasSuffix(r.URL.Path, "/pulls") {
			return false
		}
		pages = append(pages, r.URL.Query().Get("page"))
		var prs []map[string]any
		switch r.URL.Query().Get("page") {
		case "1": // 100 newer pull requests that are not the console's
			for i := 0; i < 100; i++ {
				prs = append(prs, map[string]any{"number": 500 - i, "head": map[string]string{"ref": "renovate/x"}})
			}
		case "2":
			prs = []map[string]any{{"number": 3, "html_url": "u3", "head": map[string]string{"ref": "ambit/create-accessrule-a-1"}}}
		}
		json.NewEncoder(w).Encode(prs)
		return true
	})
	prs, err := gh.OpenPullRequests(t.Context())
	if err != nil || len(prs) != 1 || prs[0].Number != 3 || len(pages) != 2 {
		t.Fatalf("%+v %v pages %v", prs, err, pages)
	}
}

func TestOpenPullRequestAnswers422OnTheBranchAsBranchExists(t *testing.T) {
	gh := proxiedGitHub(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/git/refs") {
			w.WriteHeader(http.StatusUnprocessableEntity)
			io.WriteString(w, `{"message":"Reference already exists"}`)
			return true
		}
		return false
	})
	_, err := gh.OpenPullRequest(t.Context(), "ambit/create-accessrule-a-1", "t", "b", FileChange{Path: "ambit/accessrules/a.yaml", Content: []byte("a")})
	if !errors.Is(err, ErrBranchExists) {
		t.Fatalf("err %v", err)
	}
}

func TestCreateRuleInGitOpsSkipsADerivedNameThatALiveRuleHas(t *testing.T) {
	repo := &raceRepo{taken: 1, number: 6}
	e := modelFixture(t, false, interceptor.Funcs{Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if _, ok := obj.(*v1.AccessRule); ok && len(repo.openedNames) > 0 {
			return nil // every name looked at after the lost race belongs to a live rule that Git does not have yet
		}
		return cl.Get(ctx, key, obj, opts...)
	}}, &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: testNS},
		Spec:   v1.ServerSpec{Image: timeDigest, Transport: "stdio", DisplayName: "Time"},
		Status: v1.ServerStatus{Tools: []v1.Tool{{Name: "get_current_time"}}}})
	e.cat.GitOps = raceGitOps(repo)
	r := do(t, e.h, "POST", "/api/access-rules", e.ck, RuleInput{DisplayName: "ML research", Groups: []string{"ml-research"}, Servers: []v1.ServerAccess{{Name: "time"}}})
	if r.Code != http.StatusBadRequest || len(repo.openedNames) != 1 {
		t.Fatalf("%d %s; tried %v", r.Code, r.Body, repo.openedNames)
	}
}
