package console

import (
	"context"
	"net/http"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// #502: two writers pick the same name at the same moment. The console reads the cluster, picks a free name, and writes;
// another writer can take the name between the read and the write.

func waitingRequests(t *testing.T, c client.Client) map[string]string { // object name -> server name
	t.Helper()
	var l v1.ServerRequestList
	if err := c.List(t.Context(), &l, client.InNamespace(testNS)); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, q := range l.Items {
		if q.Status.Decision == "" {
			out[q.Name] = q.Spec.ServerName
		}
	}
	return out
}

// otherRequest is another admin's request for the same server name, written behind the console's back.
func otherRequest(t *testing.T, c client.Client, serverName string) {
	t.Helper()
	q := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: "other-" + serverName, Namespace: testNS},
		Spec: v1.ServerRequestSpec{ServerName: serverName, RequestedBy: "user02@example.com", Server: v1.ServerSpec{Image: echoDigest, Transport: "stdio"}}}
	if err := c.Create(t.Context(), q); err != nil {
		t.Fatal(err)
	}
}

func TestServerRequestsRaceForOneNameLeaveOneWaiting(t *testing.T) {
	race := func(t *testing.T, in RequestInput) (*int, client.Client, func() int) {
		t.Helper()
		var c client.Client
		done := false
		h, c, a := raceFixture(t, nil, interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			err := cl.Create(ctx, obj, opts...)
			if q, ok := obj.(*v1.ServerRequest); ok && !done && err == nil { // the other writer's request lands just after ours
				done = true
				otherRequest(t, c, q.Spec.ServerName)
			}
			return err
		}})
		code := 0
		return &code, c, func() int {
			r := do(t, h, "POST", "/api/server-requests", user(a, "user01@example.com", RoleViewer), in)
			code = r.Code
			return r.Code
		}
	}

	t.Run("a name from the caller: the second request is refused", func(t *testing.T) {
		_, c, post := race(t, RequestInput{ServerName: "jira-cloud", Image: echoDigest})
		if code := post(); code != http.StatusBadRequest {
			t.Fatalf("status %d", code)
		}
		if got := waitingRequests(t, c); len(got) != 1 || got["other-jira-cloud"] != "jira-cloud" {
			t.Fatalf("waiting: %v (our request must be taken back)", got)
		}
	})

	t.Run("a name from the display name: the next name is used", func(t *testing.T) {
		_, c, post := race(t, RequestInput{DisplayName: "Jira Cloud", Image: echoDigest})
		if code := post(); code != http.StatusCreated {
			t.Fatalf("status %d", code)
		}
		got := waitingRequests(t, c)
		names := map[string]bool{}
		for _, server := range got {
			names[server] = true
		}
		if len(got) != 2 || len(names) != 2 || !names["jira-cloud"] {
			t.Fatalf("waiting: %v (two requests, two server names)", got)
		}
		for _, server := range got {
			if server != "jira-cloud" && !strings.HasPrefix(server, "jira-cloud-") {
				t.Fatalf("server name %q", server)
			}
		}
	})
}

func TestRuleNameTakenAfterTheLookupGetsTheNextName(t *testing.T) {
	var c client.Client
	done := false
	h, c, a := raceFixture(t, nil, interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if ar, ok := obj.(*v1.AccessRule); ok && !done {
			done = true // another admin creates the same name just before this write
			other := &v1.AccessRule{ObjectMeta: metav1.ObjectMeta{Name: ar.Name, Namespace: testNS}, Spec: v1.AccessRuleSpec{AllSignedIn: true, Models: []string{"gemma"}}}
			if err := c.Create(ctx, other); err != nil {
				t.Fatal(err)
			}
		}
		return cl.Create(ctx, obj, opts...)
	}})
	for _, n := range []string{"gemma", "nemotron"} {
		if err := c.Create(t.Context(), &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: testNS}, Spec: v1.ModelSpec{Provider: "OpenAI", Model: n}}); err != nil {
			t.Fatal(err)
		}
	}
	admin := user(a, "admin@example.com", RoleAdmin)

	r := do(t, h, "POST", "/api/access-rules", admin, RuleInput{DisplayName: "Eng Rule", Groups: []string{"eng"}, Models: []string{"nemotron"}})
	if r.Code != http.StatusCreated {
		t.Fatalf("a derived name: %d %s", r.Code, r.Body)
	}
	var l v1.AccessRuleList
	if err := c.List(t.Context(), &l, client.InNamespace(testNS)); err != nil || len(l.Items) != 2 {
		t.Fatalf("%v %d rules", err, len(l.Items))
	}
	mine := 0
	for _, ar := range l.Items {
		if len(ar.Spec.Groups) == 1 && ar.Spec.Groups[0] == "eng" {
			mine++
			if !strings.HasPrefix(ar.Name, "eng-rule-") {
				t.Fatalf("the rule is named %q, want eng-rule-<suffix>", ar.Name)
			}
		}
	}
	if mine != 1 {
		t.Fatalf("%d rules of this request", mine)
	}

	// A name from the caller keeps its answer: 409.
	done = false
	if r := do(t, h, "POST", "/api/access-rules", admin, RuleInput{Name: "fixed-name", Groups: []string{"ops"}, Models: []string{"nemotron"}}); r.Code != http.StatusConflict {
		t.Fatalf("an explicit name: %d %s", r.Code, r.Body)
	}
}

func TestModelNameTakenAfterTheLookupGetsTheNextName(t *testing.T) {
	var e *modelEnv
	done := false
	e = modelFixture(t, false, interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if m, ok := obj.(*v1.Model); ok && !done && m.Name == "my-model" {
			done = true // another admin adds "my-model" between the console's lookup and its write
			if err := e.cl.Create(ctx, &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "my-model", Namespace: testNS}, Spec: v1.ModelSpec{Provider: "OpenAI", Model: "x"}}); err != nil {
				t.Fatal(err)
			}
		}
		return cl.Create(ctx, obj, opts...)
	}})
	rec := do(t, e.h, "POST", "/api/models", e.ck, displayInput("op1abcde", "My Model"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	ms, secs := e.models(t), e.secrets(t)
	names := map[string]bool{}
	for _, m := range ms {
		names[m.Name] = true
	}
	if len(ms) != 2 || !names["my-model"] || !names["my-model-op1a"] {
		t.Fatalf("models %v", names)
	}
	if len(secs) != 1 || secs[0].Name != "ambit-llm-my-model-op1a" {
		t.Fatalf("the key Secret must follow the name that was used, and none is left for the other: %+v", secs)
	}
	e.noKey(t, rec)

	// A name from the caller keeps its answer: 409.
	if rec := do(t, e.h, "POST", "/api/models", e.ck, enteredInput("op2abcde", "my-model")); rec.Code != http.StatusConflict {
		t.Fatalf("an explicit name: %d %s", rec.Code, rec.Body)
	}
}

// #502 item 3: the retry of an operation finds its own model, also when the plain name became free in the meantime.
func TestModelOperationRetryKeepsItsSuffixedName(t *testing.T) {
	for _, gitops := range []bool{false} {
		taken := &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "my-model", Namespace: testNS}, Spec: v1.ModelSpec{Provider: "OpenAI", Model: "x"}}
		e := modelFixture(t, gitops, interceptor.Funcs{}, taken)
		if rec := do(t, e.h, "POST", "/api/models", e.ck, displayInput("op1abcde", "My Model")); rec.Code != http.StatusCreated {
			t.Fatalf("first: %d %s", rec.Code, rec.Body)
		}
		if err := e.cl.Delete(t.Context(), taken); err != nil { // the other model is deleted: the plain name is free again
			t.Fatal(err)
		}
		rec := do(t, e.h, "POST", "/api/models", e.ck, displayInput("op1abcde", "My Model"))
		if rec.Code != http.StatusOK {
			t.Fatalf("retry: %d %s", rec.Code, rec.Body)
		}
		if ms, secs := e.models(t), e.secrets(t); len(ms) != 1 || ms[0].Name != "my-model-op1a" || len(secs) != 1 {
			t.Fatalf("a retry must not make a second model and Secret: %+v / %d secrets", ms, len(secs))
		}
	}
}

func TestModelOperationRetryFindsItsOpenPullRequest(t *testing.T) {
	e := modelFixture(t, true, interceptor.Funcs{})
	e.cat.GitOps.Repo = listingRepo{PullRequester: e.cat.GitOps.Repo, open: []PullRequest{{Number: 7, URL: "u7", Branch: "ambit/add-model-my-model-op1a-op1abcde"}}}
	rec := do(t, e.h, "POST", "/api/models", e.ck, displayInput("op1abcde", "My Model")) // the plain name "my-model" is free
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), "u7") {
		t.Fatalf("the retry must answer with its own pull request: %d %s", rec.Code, rec.Body)
	}
	if e.gh.pulls != 0 || len(e.secrets(t)) != 0 {
		t.Fatal("a second pull request or Secret was made")
	}
}
