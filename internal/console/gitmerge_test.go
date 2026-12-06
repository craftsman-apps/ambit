package console

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Issue #611: a change in GitOps mode is built on the file in Git, not on the live object.

func TestMerge3(t *testing.T) {
	type m = map[string]any
	tests := []struct {
		name        string
		b, o, t     any
		want        any
		wantBad     []string
		description string
	}{
		{name: "nothing changed by the request: Git wins", b: m{"a": "1"}, o: m{"a": "1"}, t: m{"a": "2"}, want: m{"a": "2"}},
		{name: "request changed a field Git did not", b: m{"a": "1", "b": "x"}, o: m{"a": "9", "b": "x"}, t: m{"a": "1", "b": "y"}, want: m{"a": "9", "b": "y"}},
		{name: "both set the same value", b: m{"a": "1"}, o: m{"a": "9"}, t: m{"a": "9"}, want: m{"a": "9"}},
		{name: "both changed the field differently", b: m{"a": "1"}, o: m{"a": "9"}, t: m{"a": "5"}, wantBad: []string{"spec.a"}},
		{name: "a field that Git added stays", b: m{"a": "1"}, o: m{"a": "9"}, t: m{"a": "1", "cached": "0.5"}, want: m{"a": "9", "cached": "0.5"}},
		{name: "a field that Git removed stays removed", b: m{"a": "1", "b": "x"}, o: m{"a": "9", "b": "x"}, t: m{"a": "1"}, want: m{"a": "9"}},
		{name: "request removes a field that Git changed", b: m{"p": m{"in": "1"}}, o: m{}, t: m{"p": m{"in": "2"}}, wantBad: []string{"spec.p"}},
		{name: "nested: different fields of one object merge", b: m{"p": m{"in": "1", "out": "2"}}, o: m{"p": m{"in": "9", "out": "2"}}, t: m{"p": m{"in": "1", "out": "3"}}, want: m{"p": m{"in": "9", "out": "3"}}},
		{name: "a list is one value: two changes conflict", b: m{"g": []any{"a"}}, o: m{"g": []any{"a", "b"}}, t: m{"g": []any{"a", "c"}}, wantBad: []string{"spec.g"}},
		{name: "a list that only the request changed", b: m{"g": []any{"a"}}, o: m{"g": []any{"a", "b"}}, t: m{"g": []any{"a"}}, want: m{"g": []any{"a", "b"}}},
		{name: "empty list and absent are the same", b: m{}, o: m{"g": []any{"a"}}, t: m{"g": []any{}}, want: m{"g": []any{"a"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var bad []string
			got := merge3(tc.b, tc.o, tc.t, "spec", &bad)
			if !reflect.DeepEqual(bad, tc.wantBad) {
				t.Fatalf("conflicts %v, want %v", bad, tc.wantBad)
			}
			if tc.wantBad == nil && !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// fileRepo is a configuration repository with files; like GitHub's, OpenPullRequest refuses a Basis that is not the file now.
type fileRepo struct {
	recordingRepo
	files   map[string]string
	reads   int
	onRead  func(reads int) // runs after a read: another change can be merged between the read and the commit
	opened  int
	refused int
}

func (r *fileRepo) ReadFile(_ context.Context, _, path string) ([]byte, bool, error) {
	r.reads++
	c, ok := r.files[path]
	defer func() {
		if r.onRead != nil {
			r.onRead(r.reads)
		}
	}()
	return []byte(c), ok, nil
}

func (r *fileRepo) OpenPullRequest(ctx context.Context, branch, title, body string, f FileChange) (PullRequest, error) {
	if f.Basis != nil {
		c, ok := r.files[f.Path]
		if ok != f.Basis.Found || !bytes.Equal([]byte(c), f.Basis.Content) {
			r.refused++
			return PullRequest{}, ErrBaseMoved
		}
	}
	r.opened++
	return r.recordingRepo.OpenPullRequest(ctx, branch, title, body, f)
}

const gitModel = `apiVersion: ambitproject.dev/v1alpha1
kind: Model
metadata:
  name: gpt
  labels:
    team: x
    only-in-git: "yes"
spec:
  provider: OpenAI
  model: gpt-4.1
  displayName: GPT
  credentialsRef:
    name: ambit-llm-openai
  price:
    inputPerMillionTokens: "2"
    outputPerMillionTokens: "8"
    cachedInputPerMillionTokens: "0.5"
`

func priceFixtureRepo(t *testing.T, repo PullRequester, livePrice *v1.ModelPrice) (http.Handler, *Auth) {
	t.Helper()
	_, c, a := serversFixture(t)
	_ = c.Create(t.Context(), &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gpt", Namespace: testNS, Labels: map[string]string{"team": "x"}},
		Spec: v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1", DisplayName: "GPT", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-openai"}, Price: livePrice}})
	cat := &Catalog{Client: c, Namespace: testNS, GitOps: &GitOps{Repo: repo, Repository: "acme/config", Branch: "main", Dir: "ambit"}}
	return NewServer(a, testSPA, LoginOptions{}, cat), a
}

// The live Model has the price 2 / 8; Git has merged a cached-input price that Argo CD has not synced. A price edit that
// leaves the cached price out must not remove it, and must keep what else is in the file.
func TestPriceEditKeepsAChangeThatIsMergedAndNotSynced(t *testing.T) {
	repo := &fileRepo{files: map[string]string{"ambit/models/gpt.yaml": gitModel}}
	h, a := priceFixtureRepo(t, repo, &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8"})
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1.8", "outputPerMillionTokens": "7.2"})
	if r.Code != http.StatusAccepted || len(repo.files) != 1 || len(repo.recordingRepo.files) != 1 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	got := string(repo.recordingRepo.files[0].Content)
	for _, want := range []string{`cachedInputPerMillionTokens: "0.5"`, `inputPerMillionTokens: "1.8"`, `outputPerMillionTokens: "7.2"`, `only-in-git: "yes"`, "displayName: GPT"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
}

// Git changed the output price (merged, not synced) and the request sets it too: two changes of one field, so no pull request.
func TestPriceEditRefusesAFieldThatGitChangedToo(t *testing.T) {
	repo := &fileRepo{files: map[string]string{"ambit/models/gpt.yaml": strings.Replace(gitModel, `"8"`, `"9"`, 1)}}
	h, a := priceFixtureRepo(t, repo, &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8"})
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "2", "outputPerMillionTokens": "7.2"})
	if r.Code != http.StatusConflict || repo.opened != 0 || !strings.Contains(r.Body.String(), "spec.price.outputPerMillionTokens") {
		t.Fatalf("%d %s opened %d", r.Code, r.Body, repo.opened)
	}
}

// Removing the price when Git changed it: the request removes what Git changed, so no pull request.
func TestPriceRemoveRefusesAPriceThatGitChanged(t *testing.T) {
	repo := &fileRepo{files: map[string]string{"ambit/models/gpt.yaml": gitModel}}
	h, a := priceFixtureRepo(t, repo, &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8"})
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]bool{"remove": true})
	if r.Code != http.StatusConflict || repo.opened != 0 {
		t.Fatalf("%d %s opened %d", r.Code, r.Body, repo.opened)
	}
}

// A file that Git does not have is written from the live object, as before.
func TestPriceEditWithoutAFileInGitWritesTheObject(t *testing.T) {
	repo := &fileRepo{files: map[string]string{}}
	h, a := priceFixtureRepo(t, repo, nil)
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1", "outputPerMillionTokens": "4"})
	if r.Code != http.StatusAccepted || !strings.Contains(string(repo.recordingRepo.files[0].Content), "team: x") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// Another change lands on the base branch between the read of the file and the commit: the manifest is built again from the new file.
func TestProposeUpdateBuildsAgainWhenTheBaseMoves(t *testing.T) {
	path := "ambit/models/gpt.yaml"
	repo := &fileRepo{files: map[string]string{path: strings.Replace(gitModel, "    cachedInputPerMillionTokens: \"0.5\"\n", "", 1)}}
	repo.onRead = func(n int) {
		if n == 1 { // a merge that sets the cached price, after the first read
			repo.files[path] = gitModel
		}
	}
	h, a := priceFixtureRepo(t, repo, &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8"})
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1.8", "outputPerMillionTokens": "8"})
	if r.Code != http.StatusAccepted || repo.refused != 1 || repo.opened != 1 || !strings.Contains(string(repo.recordingRepo.files[0].Content), `cachedInputPerMillionTokens: "0.5"`) {
		t.Fatalf("%d %s refused %d opened %d", r.Code, r.Body, repo.refused, repo.opened)
	}
}

// A base that keeps moving ends in an answer to try again, not in a loop.
func TestProposeUpdateGivesUpWhenTheBaseKeepsMoving(t *testing.T) {
	path := "ambit/models/gpt.yaml"
	repo := &fileRepo{files: map[string]string{path: gitModel}}
	repo.onRead = func(n int) { repo.files[path] = gitModel + fmt.Sprintf("# %d\n", n) }
	h, a := priceFixtureRepo(t, repo, &v1.ModelPrice{InputPerMillionTokens: "2", OutputPerMillionTokens: "8"})
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1.8", "outputPerMillionTokens": "8"})
	if r.Code != http.StatusConflict || repo.opened != 0 || repo.reads != 3 {
		t.Fatalf("%d %s opened %d reads %d", r.Code, r.Body, repo.opened, repo.reads)
	}
}

// A field that the file leaves out gets its default, as in the cluster, so it is not seen as a change of Git.
func TestMergeManifestAppliesDefaultsToTheFile(t *testing.T) {
	g := &GitOps{Repo: &fileRepo{}, Branch: "main", Dir: "ambit"}
	raw := "apiVersion: ambitproject.dev/v1alpha1\nkind: Model\nmetadata:\n  name: gpt\nspec:\n  provider: OpenAI\n  model: gpt-4.1\n"
	before := v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1"}
	after := v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1", DisplayName: "GPT"}
	out, err := g.mergeManifest(t.Context(), "Model", "gpt", before, after, []byte(raw))
	if err != nil || !strings.Contains(string(out), "displayName: GPT") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestProposeUpdateReturnsTheConflictAsGitDiffers(t *testing.T) {
	repo := &fileRepo{files: map[string]string{"ambit/models/gpt.yaml": strings.Replace(gitModel, "GPT", "Other", 1)}}
	g := &GitOps{Repo: repo, Branch: "main", Dir: "ambit"}
	before := v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1", DisplayName: "GPT"}
	after := v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1", DisplayName: "Mine"}
	_, err := g.ProposeUpdate(t.Context(), "Model", "models", "gpt", "user10@example.com", before, after, nil, nil)
	var d *GitDiffers
	if !errors.As(err, &d) || len(d.Paths) != 1 || d.Paths[0] != "spec.displayName" {
		t.Fatalf("%v", err)
	}
}

// With GitHub's own client: the update is built on the file at the base commit, and a manifest built on another file is refused
// before a branch is made.
func TestGitHubUpdateIsBuiltOnTheFileAtTheBaseCommit(t *testing.T) {
	path := "ambit/accessrules/eng-time.yaml"
	file := "apiVersion: ambitproject.dev/v1alpha1\nkind: AccessRule\nmetadata:\n  name: eng-time\nspec:\n  groups: [eng]\n  models: [gemma]\n  servers: [{name: time}]\n"
	gh, fake := githubFixture(t, map[string]string{path: file})
	g := &GitOps{Repo: gh, Branch: "main", Dir: "ambit"}
	// the request read a rule without the server that Git has since got: it changes the groups only
	before := v1.AccessRuleSpec{Groups: []string{"eng"}, Models: []string{"gemma"}}
	after := v1.AccessRuleSpec{Groups: []string{"eng", "ml"}, Models: []string{"gemma"}}
	if _, err := g.ProposeUpdate(t.Context(), "AccessRule", "accessrules", "eng-time", "user10@example.com", before, after, nil, nil); err != nil {
		t.Fatal(err)
	}
	got := fake.fileCommits[path]
	if !strings.Contains(got, "name: time") || !strings.Contains(got, "- ml") {
		t.Fatalf("committed %q", got)
	}
	n := len(fake.branches)
	manifest, _ := Manifest("AccessRule", "eng-time", nil, nil, map[string]any{"groups": []string{"eng"}, "models": []string{"gemma"}})
	_, err := g.propose(t.Context(), "update", "AccessRule", "accessrules", "eng-time", "user10@example.com", manifest, &Basis{Content: []byte("an older file"), Found: true})
	if !errors.Is(err, ErrBaseMoved) || len(fake.branches) != n {
		t.Fatalf("err %v, branches %d -> %d", err, n, len(fake.branches))
	}
}
