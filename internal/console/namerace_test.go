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
			if errors.Is(err, ErrNameRace) != tc.lost || (err != nil && !tc.lost) {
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
	if _, err := raceGitOps(repo).Propose(t.Context(), "create", "AccessRule", "accessrules", "ml-time", "user10@example.com", manifest); !errors.Is(err, ErrNameRace) {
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
			prs = []map[string]any{{"number": 3, "html_url": "u3", "head": map[string]any{"ref": "ambit/create-accessrule-a-1", "repo": ownRepo}, "base": map[string]any{"repo": ownRepo}}}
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

// lateWinnerRepo shows no open pull request while the console looks before it opens its own, and one older pull request of
// another operation afterwards: the race of two adds of one model name. file is what that pull request has for the model.
type lateWinnerRepo struct {
	PullRequester
	winner PullRequest
	file   string
	calls  int
	read   []string
	gone   []string
}

func (l *lateWinnerRepo) DeleteBranch(ctx context.Context, b string) error {
	l.gone = append(l.gone, b)
	return l.PullRequester.DeleteBranch(ctx, b)
}

func (l *lateWinnerRepo) OpenPullRequests(ctx context.Context) ([]PullRequest, error) {
	l.calls++
	if l.calls <= 1 {
		return nil, nil
	}
	return []PullRequest{l.winner}, nil
}
func (l *lateWinnerRepo) ReadFile(_ context.Context, ref, path string) ([]byte, bool, error) {
	l.read = append(l.read, ref+":"+path)
	return []byte(l.file), l.file != "", nil
}

func TestAddModelThatLosesTheNameInGitOpsRemovesItsOwnKeyUnlessTheWinnerUsesIt(t *testing.T) {
	for _, tc := range []struct {
		name     string
		winner   string
		wantKept bool
	}{
		{"the winner has its own credentials", "kind: Model\nmetadata:\n  name: dup\nspec:\n  credentialsRef:\n    name: ambit-llm-other\n", false},
		{"the winner uses this Secret", "kind: Model\nmetadata:\n  name: dup\nspec:\n  credentialsRef:\n    name: ambit-llm-dup\n", true},
		{"the winner's file cannot be read", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := modelFixture(t, true, interceptor.Funcs{})
			repo := &lateWinnerRepo{PullRequester: e.cat.GitOps.Repo, file: tc.winner, winner: PullRequest{Number: 1, URL: "u1", Branch: "ambit/add-model-dup-opzzzzzz"}}
			e.cat.GitOps.Repo = repo
			rec := do(t, e.h, "POST", "/api/models", e.ck, enteredInput("op1abcde", "dup"))
			if rec.Code != http.StatusConflict {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			if kept := len(e.secrets(t)) == 1; kept != tc.wantKept {
				t.Fatalf("Secret kept: %v, want %v", kept, tc.wantKept)
			}
			if len(repo.read) != 1 || repo.read[0] != "ambit/add-model-dup-opzzzzzz:ambit/models/dup.yaml" {
				t.Fatalf("the winner's file was read as %v", repo.read)
			}
			if len(repo.gone) != 1 || repo.gone[0] != "ambit/add-model-dup-op1abcde" { // only this request's own branch
				t.Fatalf("branches deleted: %v", repo.gone)
			}
		})
	}
}

func TestAnOperationIDThatLooksLikeTheRetryEndingOfABranchIsRefused(t *testing.T) {
	e := modelFixture(t, true, interceptor.Funcs{})
	if rec := do(t, e.h, "POST", "/api/models", e.ck, enteredInput("r1759300000", "dup")); rec.Code != http.StatusBadRequest {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !validOperation("op1abcde") || !validOperation("r1759a00000") || validOperation("r1759300000") {
		t.Fatal("validOperation")
	}
}

func TestReadFileReturnsTheFileAtABranch(t *testing.T) {
	gh := proxiedGitHub(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != "GET" || !strings.Contains(r.URL.Path, "/contents/") {
			return false
		}
		if strings.HasSuffix(r.URL.Path, "/gone.yaml") {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"message":"Not Found"}`)
			return true
		}
		if r.URL.Query().Get("ref") != "ambit/add-model-x-1" {
			t.Errorf("read at %q", r.URL.Query().Get("ref"))
		}
		json.NewEncoder(w).Encode(map[string]string{"encoding": "base64", "content": "a2luZDog\nTW9kZWwK"})
		return true
	})
	b, found, err := gh.ReadFile(t.Context(), "ambit/add-model-x-1", "ambit/models/x.yaml")
	if err != nil || !found || string(b) != "kind: Model\n" {
		t.Fatalf("%q %v %v", b, found, err)
	}
	if _, found, err := gh.ReadFile(t.Context(), "main", "ambit/models/gone.yaml"); err != nil || found {
		t.Fatalf("missing file: %v %v", found, err)
	}
}

func TestAddModelThatLosesADerivedNameInGitOpsTriesTheNextName(t *testing.T) {
	e := modelFixture(t, true, interceptor.Funcs{})
	repo := &lateWinnerRepo{PullRequester: e.cat.GitOps.Repo, file: "kind: Model\n", winner: PullRequest{Number: 1, URL: "u1", Branch: "ambit/add-model-dup-opzzzzzz"}}
	e.cat.GitOps.Repo = repo
	in := enteredInput("op1abcde", "")
	in.DisplayName = "Dup"
	rec := do(t, e.h, "POST", "/api/models", e.ck, in)
	var got Proposed
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != http.StatusAccepted || got.PullRequest.Title == "Ambit: add model dup" || !strings.HasPrefix(got.PullRequest.Title, "Ambit: add model dup-") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if secs := e.secrets(t); len(secs) != 1 || secs[0].Name == "ambit-llm-dup" {
		t.Fatalf("the Secret of the lost name was not removed, or the new one is missing: %v", secs)
	}
}

// listFailingRepo cannot list open pull requests after its own is open.
type listFailingRepo struct {
	raceRepo
	deleteErr error
}

func (l *listFailingRepo) OpenPullRequests(context.Context) ([]PullRequest, error) {
	return nil, errors.New("GitHub returned 502")
}
func (l *listFailingRepo) DeleteBranch(context.Context, string) error { return l.deleteErr }

func TestPullRequestStaysWhenTheRaceCheckCannotRunOrCleanUp(t *testing.T) {
	manifest, _ := Manifest("AccessRule", "ml-time", nil, nil, map[string]any{"groups": []string{"ml"}, "models": []string{"gemma"}})
	list := &listFailingRepo{raceRepo: raceRepo{number: 6}}
	if pr, err := (&GitOps{Repo: list, Repository: "acme/config", Branch: "main", Dir: "ambit"}).Propose(t.Context(), "create", "AccessRule", "accessrules", "ml-time", "user10@example.com", manifest); err != nil || pr.Number != 6 {
		t.Fatalf("list failure: %+v %v", pr, err)
	}
	g := &GitOps{Repo: &deleteFailingRepo{raceRepo: raceRepo{number: 6, open: []PullRequest{{Number: 4, Branch: "ambit/create-accessrule-ml-time-1759300000"}}}}, Repository: "acme/config", Branch: "main", Dir: "ambit"}
	if pr, err := g.Propose(t.Context(), "create", "AccessRule", "accessrules", "ml-time", "user10@example.com", manifest); err != nil || pr.Number != 6 {
		t.Fatalf("delete failure: %+v %v", pr, err)
	}
}

type deleteFailingRepo struct{ raceRepo }

func (d *deleteFailingRepo) DeleteBranch(context.Context, string) error {
	return errors.New("GitHub returned 502")
}

// An approval that loses its name to another pull request is refused with 409 and is not linked to that pull request,
// even when the same approver made it (the lookup of a lost answer would take it).
func TestApprovalThatLosesTheNameIsNotLinkedToAnotherPullRequest(t *testing.T) {
	older := PullRequest{Number: 4, URL: "u4", Author: "user11@example.com", Branch: "ambit/add-server-everything-1759300000"}
	repo := &raceRepo{taken: 1, number: 6, open: []PullRequest{older}}
	g, f := gitopsRace(repo, interceptor.Funcs{})
	h, c, a := raceFixture(t, g, f)
	name := decodeAs[RequestView](t, do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), RequestInput{ServerName: "everything", Image: echoDigest}).Body.String()).Name
	r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", user(a, "user11@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)})
	if r.Code != http.StatusConflict {
		t.Fatalf("approve: %d %s", r.Code, r.Body)
	}
	if q := requestOf(t, c, name); q.Status.PullRequest != "" || q.Status.PullRequestBy != "" || q.Status.DecidedAt != nil {
		t.Fatalf("the request is linked or still claimed: %+v", q.Status)
	}
	if r := do(t, h, "POST", "/api/server-requests/"+name+"/deny", user(a, "user12@example.com", RoleApprover), DecisionInput{UID: uidOfRequest(t, c, name)}); r.Code != http.StatusOK {
		t.Fatalf("deny after the refused approval: %d %s", r.Code, r.Body)
	}
}

func TestDirectServerAddThatLosesTheNameAnswers409(t *testing.T) {
	g, f := gitopsRace(&raceRepo{taken: 1, number: 6}, interceptor.Funcs{})
	h, _, a := raceFixture(t, g, f)
	if r := do(t, h, "POST", "/api/servers", user(a, "admin@ambit.local", RoleAdmin), RequestInput{ServerName: "everything", Image: echoDigest}); r.Code != http.StatusConflict {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// #626 item 3: a Model that names the key Secret is stored after the console read the Models and before it deletes the
// Secret. The Secret is put back, with its key.
func TestKeySecretIsPutBackWhenAModelStartsUsingItDuringTheDelete(t *testing.T) {
	var cl client.Client
	funcs := interceptor.Funcs{Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
		if _, ok := obj.(*corev1.Secret); ok {
			m := &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: testNS}, Spec: v1.ModelSpec{Provider: "OpenAI", Model: "x", CredentialsRef: &v1.SecretRef{Name: obj.GetName()}}}
			if err := cl.Create(ctx, m); err != nil {
				t.Fatal(err)
			}
		}
		return c.Delete(ctx, obj, opts...)
	}}
	e := modelFixture(t, false, funcs)
	cl = e.cl
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ambit-llm-my-model", Namespace: testNS}, Data: map[string][]byte{"apiKey": []byte("k-123")}}
	if err := e.cl.Create(t.Context(), sec); err != nil {
		t.Fatal(err)
	}
	e.cat.dropSecret(sec, enteredInput("op1abcde", "my-model"))
	secs := e.secrets(t)
	if len(secs) != 1 || string(secs[0].Data["apiKey"]) != "k-123" {
		t.Fatalf("the Secret was not put back with its key: %+v", secs)
	}

	// With no Model in the way the Secret is removed.
	e2 := modelFixture(t, false, interceptor.Funcs{})
	sec2 := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ambit-llm-my-model", Namespace: testNS}, Data: map[string][]byte{"apiKey": []byte("k-123")}}
	if err := e2.cl.Create(t.Context(), sec2); err != nil {
		t.Fatal(err)
	}
	e2.cat.dropSecret(sec2, enteredInput("op1abcde", "my-model"))
	if secs := e2.secrets(t); len(secs) != 0 {
		t.Fatalf("the Secret must be removed: %+v", secs)
	}
}

// A key that an admin changes in the same few milliseconds is not deleted and not undone: the delete needs the version that was read.
func TestKeySecretChangedDuringTheRemovalIsKeptWithTheNewKey(t *testing.T) {
	var cl client.Client
	funcs := interceptor.Funcs{Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
		if s, ok := obj.(*corev1.Secret); ok {
			var cur corev1.Secret
			if err := cl.Get(ctx, client.ObjectKeyFromObject(s), &cur); err != nil {
				t.Fatal(err)
			}
			cur.Data = map[string][]byte{"apiKey": []byte("k-new")} // an admin changes the key just before the delete
			if err := cl.Update(ctx, &cur); err != nil {
				t.Fatal(err)
			}
		}
		return c.Delete(ctx, obj, opts...)
	}}
	e := modelFixture(t, false, funcs)
	cl = e.cl
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ambit-llm-my-model", Namespace: testNS}, Data: map[string][]byte{"apiKey": []byte("k-123")}}
	if err := e.cl.Create(t.Context(), sec); err != nil {
		t.Fatal(err)
	}
	e.cat.dropSecret(sec, enteredInput("op1abcde", "my-model"))
	secs := e.secrets(t)
	if len(secs) != 1 || string(secs[0].Data["apiKey"]) != "k-new" {
		t.Fatalf("the changed Secret must stay with its new key: %+v", secs)
	}
}
