package console

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func priceFixture(t *testing.T, gitops bool) (http.Handler, client.Client, *Auth, *recordingRepo) {
	t.Helper()
	_, c, a := serversFixture(t)
	_ = c.Create(t.Context(), &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gpt", Namespace: testNS, Labels: map[string]string{"team": "x"}},
		Spec: v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1", DisplayName: "GPT", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-openai"}}})
	l, _ := ParseLiteLLM([]byte(sampleList), "built in", "", "")
	cat := &Catalog{Client: c, Namespace: testNS, Prices: &PriceSource{list: l}}
	repo := &recordingRepo{}
	if gitops {
		cat.GitOps = &GitOps{Repo: repo, Repository: "acme/config", Branch: "main", Dir: "ambit"}
		// the Model is in the repository as it is in the cluster
		var m v1.Model
		_ = c.Get(context.Background(), client.ObjectKey{Namespace: testNS, Name: "gpt"}, &m)
		file, _ := Manifest("Model", "gpt", m.Labels, nil, m.Spec)
		repo.existing = map[string]string{"ambit/models/gpt.yaml": string(file)}
	}
	return NewServer(a, testSPA, LoginOptions{}, cat), c, a, repo
}

func TestPriceSuggestionAndEdit(t *testing.T) {
	h, c, a, _ := priceFixture(t, false)
	admin := user(a, "user10@example.com", RoleAdmin)
	g := decodeAs[map[string]any](t, do(t, h, "GET", "/api/models/gpt/price", admin, nil).Body.String())
	s := g["suggestion"].(map[string]any)
	if g["price"] != nil || s["inputPerMillionTokens"] != "2" || s["outputPerMillionTokens"] != "8" {
		t.Fatalf("%v", g)
	}
	var m v1.Model
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "gpt"}, &m)
	if m.Spec.Price != nil {
		t.Fatal("a suggestion alone changed the price")
	}
	if r := do(t, h, "PUT", "/api/models/gpt/price", admin, map[string]string{"inputPerMillionTokens": "1.8", "outputPerMillionTokens": "7.2"}); r.Code != http.StatusOK {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "gpt"}, &m)
	if m.Spec.Price == nil || m.Spec.Price.InputPerMillionTokens != "1.8" || m.Spec.DisplayName != "GPT" {
		t.Fatalf("%+v", m.Spec)
	}
	if r := do(t, h, "PUT", "/api/models/gpt/price", admin, map[string]string{"inputPerMillionTokens": "-1", "outputPerMillionTokens": "1"}); r.Code != http.StatusBadRequest {
		t.Fatalf("negative price: %d", r.Code)
	}
	if r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user01@example.com", RoleViewer), map[string]string{"inputPerMillionTokens": "1", "outputPerMillionTokens": "1"}); r.Code != http.StatusForbidden {
		t.Fatalf("viewer: %d", r.Code)
	}
}

func TestRemovePriceKeepsOtherFields(t *testing.T) {
	h, c, a, _ := priceFixture(t, false)
	admin := user(a, "user10@example.com", RoleAdmin)
	do(t, h, "PUT", "/api/models/gpt/price", admin, map[string]string{"inputPerMillionTokens": "1", "outputPerMillionTokens": "1"})
	if r := do(t, h, "PUT", "/api/models/gpt/price", admin, map[string]bool{"remove": true}); r.Code != http.StatusOK {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	var m v1.Model
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "gpt"}, &m)
	if m.Spec.Price != nil || m.Spec.Model != "gpt-4.1" || m.Spec.CredentialsRef.Name != "ambit-llm-openai" || m.Labels["team"] != "x" {
		t.Fatalf("%+v %v", m.Spec, m.Labels)
	}
}

func TestPriceEditInGitOpsOpensAPullRequest(t *testing.T) {
	h, c, a, repo := priceFixture(t, true)
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1", "outputPerMillionTokens": "4"})
	if r.Code != http.StatusAccepted || len(repo.files) != 1 || repo.files[0].Path != "ambit/models/gpt.yaml" {
		t.Fatalf("%d %s %v", r.Code, r.Body, repo.files)
	}
	var m v1.Model
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "gpt"}, &m)
	if m.Spec.Price != nil {
		t.Fatal("GitOps mode changed the cluster")
	}
}

// The pull request rewrites the whole file: it must keep the object's labels (here team: x).
func TestPriceEditInGitOpsKeepsLabels(t *testing.T) {
	h, _, a, repo := priceFixture(t, true)
	r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1", "outputPerMillionTokens": "4"})
	if r.Code != http.StatusAccepted || len(repo.files) != 1 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if got := string(repo.files[0].Content); !strings.Contains(got, "labels:\n    team: x\n") {
		t.Fatalf("labels dropped:\n%s", got)
	}
}

// The controller writes a Model's status (for example "refused for groups …: no price") whenever budgets or rules
// change. A status write between the handler's read and its update is a conflict, but the admin's price applies to
// the newest object as well, so the handler retries instead of answering "the model changed while you edited it".
func TestPriceSaveRetriesAStatusConflict(t *testing.T) {
	_, c, a := serversFixture(t)
	_ = c.Create(t.Context(), &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gpt", Namespace: testNS},
		Spec: v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1", CredentialsRef: &v1.SecretRef{Name: "ambit-llm-openai"}}})
	conflicts := 1
	wc := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if conflicts > 0 {
				conflicts--
				return apierrors.NewConflict(schema.GroupResource{Group: "ambitproject.dev", Resource: "models"}, obj.GetName(), errors.New("status changed"))
			}
			return cl.Update(ctx, obj, opts...)
		},
	})
	h := NewServer(a, testSPA, LoginOptions{}, &Catalog{Client: wc, Namespace: testNS})
	if r := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "1", "outputPerMillionTokens": "4"}); r.Code != http.StatusOK {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	var m v1.Model
	_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "gpt"}, &m)
	if m.Spec.Price == nil || m.Spec.Price.OutputPerMillionTokens != "4" {
		t.Fatalf("price not saved: %+v", m.Spec.Price)
	}
}

// A Bedrock Model on the gateway's AWS identity keeps having no credentialsRef after a price edit in GitOps mode.
func TestPriceEditKeepsMissingCredentialsRef(t *testing.T) {
	h, c, a, repo := priceFixture(t, true)
	if err := c.Create(t.Context(), &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "claude", Namespace: testNS},
		Spec: v1.ModelSpec{Provider: "Bedrock", Model: "anthropic.claude-sonnet-4-5-20250929-v1:0"}}); err != nil {
		t.Fatal(err)
	}
	file, _ := Manifest("Model", "claude", nil, nil, v1.ModelSpec{Provider: "Bedrock", Model: "anthropic.claude-sonnet-4-5-20250929-v1:0"})
	repo.existing["ambit/models/claude.yaml"] = string(file)
	r := do(t, h, "PUT", "/api/models/claude/price", user(a, "user10@example.com", RoleAdmin), map[string]string{"inputPerMillionTokens": "3", "outputPerMillionTokens": "15"})
	if r.Code != http.StatusAccepted || len(repo.files) != 1 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if got := string(repo.files[0].Content); strings.Contains(got, "credentialsRef") || !strings.Contains(got, "provider: Bedrock") {
		t.Fatalf("manifest:\n%s", got)
	}
}

// #523: the cached-input price is set with the price, kept when a request does not mention it, cleared by an empty value,
// and a negative or malformed one is refused like the other prices.
func TestCachedInputPrice(t *testing.T) {
	h, c, a, _ := priceFixture(t, false)
	admin := user(a, "user10@example.com", RoleAdmin)
	put := func(body map[string]string) int {
		return do(t, h, "PUT", "/api/models/gpt/price", admin, body).Code
	}
	cached := func() string {
		var m v1.Model
		_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "gpt"}, &m)
		if m.Spec.Price == nil {
			return "<no price>"
		}
		return m.Spec.Price.CachedInputPerMillionTokens
	}
	if code := put(map[string]string{"inputPerMillionTokens": "3", "outputPerMillionTokens": "15", "cachedInputPerMillionTokens": "0.3"}); code != http.StatusOK || cached() != "0.3" {
		t.Fatalf("set: %d, cached %q", code, cached())
	}
	if code := put(map[string]string{"inputPerMillionTokens": "2", "outputPerMillionTokens": "10"}); code != http.StatusOK || cached() != "0.3" {
		t.Fatalf("a request without the field must keep it: %d, cached %q", code, cached())
	}
	for _, bad := range []string{"-0.3", "abc", "1234567", "0.1234567"} {
		if code := put(map[string]string{"inputPerMillionTokens": "2", "outputPerMillionTokens": "10", "cachedInputPerMillionTokens": bad}); code != http.StatusBadRequest {
			t.Errorf("cached price %q: %d, want 400", bad, code)
		}
	}
	if cached() != "0.3" {
		t.Errorf("a refused request changed the price: %q", cached())
	}
	if code := put(map[string]string{"inputPerMillionTokens": "2", "outputPerMillionTokens": "10", "cachedInputPerMillionTokens": ""}); code != http.StatusOK || cached() != "" {
		t.Fatalf("an empty value must clear it: %d, cached %q", code, cached())
	}
}

func TestCacheWritePrice(t *testing.T) {
	h, c, a, _ := priceFixture(t, false)
	admin := user(a, "user10@example.com", RoleAdmin)
	put := func(body map[string]string) int {
		return do(t, h, "PUT", "/api/models/gpt/price", admin, body).Code
	}
	price := func() v1.ModelPrice {
		var m v1.Model
		_ = c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "gpt"}, &m)
		if m.Spec.Price == nil {
			return v1.ModelPrice{}
		}
		return *m.Spec.Price
	}
	base := map[string]string{"inputPerMillionTokens": "3", "outputPerMillionTokens": "15"}
	with := func(k, v string) map[string]string {
		m := map[string]string{k: v}
		for k, v := range base {
			m[k] = v
		}
		return m
	}
	if code := put(with("cacheWriteInputPerMillionTokens", "3.75")); code != http.StatusOK || price().CacheWriteInputPerMillionTokens != "3.75" {
		t.Fatalf("set: %d, %+v", code, price())
	}
	if code := put(base); code != http.StatusOK || price().CacheWriteInputPerMillionTokens != "3.75" {
		t.Fatalf("a request without the field must keep it: %d, %+v", code, price())
	}
	for _, bad := range []string{"-0.3", "abc", "1234567", "0.1234567"} {
		if code := put(with("cacheWriteInputPerMillionTokens", bad)); code != http.StatusBadRequest {
			t.Errorf("cache-write price %q: %d, want 400", bad, code)
		}
	}
	if code := put(with("cacheWriteInputPerMillionTokens", "")); code != http.StatusOK || price().CacheWriteInputPerMillionTokens != "" {
		t.Fatalf("an empty value must clear it: %d, %+v", code, price())
	}
}

// A cluster whose Model definition is older than the console drops an unknown field and accepts the write: the console
// asks for strict validation, so the person sees an error instead of a price that was not saved.
func TestPriceIsNotLostOnAnOlderModelDefinition(t *testing.T) {
	_, c, a := serversFixture(t)
	_ = c.Create(t.Context(), &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gpt", Namespace: testNS},
		Spec: v1.ModelSpec{Provider: "OpenAI", Model: "gpt-4.1", DisplayName: "GPT"}})
	old := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if o := (&client.UpdateOptions{}).ApplyOptions(opts); o.FieldValidation != "Strict" {
			return c.Update(ctx, obj, opts...) // what the API server does without it: the field is dropped, the write succeeds
		}
		return apierrors.NewBadRequest(`strict decoding error: unknown field "spec.price.cacheWriteInputPerMillionTokens"`)
	}})
	h := NewServer(a, testSPA, LoginOptions{}, &Catalog{Client: old, Namespace: testNS, Prices: &PriceSource{}})
	w := do(t, h, "PUT", "/api/models/gpt/price", user(a, "user10@example.com", RoleAdmin),
		map[string]string{"inputPerMillionTokens": "3", "outputPerMillionTokens": "15", "cacheWriteInputPerMillionTokens": "3.75"})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "ambit-crds") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

// A price changes what a dollar limit counts, so a change made in the console leaves a record of who made it and of the
// old and new values of all four prices. A change that is not saved leaves none.
func TestPriceChangeIsLogged(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	h, _, a, _ := priceFixture(t, false)
	admin := user(a, "user10@example.com", RoleAdmin)
	put := func(body any) { do(t, h, "PUT", "/api/models/gpt/price", admin, body) }
	put(map[string]string{"inputPerMillionTokens": "3", "outputPerMillionTokens": "15", "cachedInputPerMillionTokens": "0.30", "cacheWriteInputPerMillionTokens": "3.75"})
	logs.Reset()
	put(map[string]string{"inputPerMillionTokens": "1", "outputPerMillionTokens": "2", "cachedInputPerMillionTokens": ""})
	for _, part := range []string{`msg="model price changed"`, "model=gpt", "by=user10@example.com",
		"old.input=3 old.output=15 old.cachedInput=0.30 old.cacheWrite=3.75", `new.input=1 new.output=2 new.cachedInput="" new.cacheWrite=3.75`} {
		if !strings.Contains(logs.String(), part) {
			t.Errorf("the log lacks %s: %s", part, logs.String())
		}
	}
	logs.Reset()
	put(map[string]any{"remove": true})
	if !strings.Contains(logs.String(), `new.input="" new.output="" new.cachedInput="" new.cacheWrite=""`) {
		t.Errorf("removal: %s", logs.String())
	}
	logs.Reset()
	put(map[string]string{"inputPerMillionTokens": "-1", "outputPerMillionTokens": "2"})
	if strings.Contains(logs.String(), "model price changed") {
		t.Errorf("a refused price was logged as changed: %s", logs.String())
	}
}
