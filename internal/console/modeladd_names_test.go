package console

import (
	"net/http"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func displayInput(op, display string) ModelAddInput {
	in := enteredInput(op, "")
	in.DisplayName = display
	return in
}

// Issue 474: the name is a display name with any characters; the console makes the object name and the key Secret
// name from it.
func TestAddModelDerivesTheObjectNameFromTheDisplayName(t *testing.T) {
	for _, c := range []struct{ display, name string }{
		{"z-ai/glm-5.3", "z-ai-glm-5-3"},
		{"GPT 5.2 (OpenAI)", "gpt-5-2-openai"},
		{"Zürich Modell", "zurich-modell"},
		{"  Spaces   around  ", "spaces-around"},
		{"Llama 3.1 · 70B ☃", "llama-3-1-70b"},
	} {
		e := modelFixture(t, false, interceptor.Funcs{})
		rec := do(t, e.h, "POST", "/api/models", e.ck, displayInput("op1abcde", c.display))
		if rec.Code != http.StatusCreated {
			t.Fatalf("%q: %d %s", c.display, rec.Code, rec.Body)
		}
		ms, secs := e.models(t), e.secrets(t)
		if len(ms) != 1 || ms[0].Name != c.name || ms[0].Spec.DisplayName != strings.TrimSpace(c.display) {
			t.Fatalf("%q: model %+v", c.display, ms)
		}
		if len(secs) != 1 || secs[0].Name != "ambit-llm-"+c.name || ms[0].Spec.CredentialsRef.Name != secs[0].Name {
			t.Fatalf("%q: the key Secret follows the object name: %+v", c.display, secs)
		}
		if !strings.Contains(rec.Body.String(), `"name":"`+c.name+`"`) || !strings.Contains(rec.Body.String(), `"displayName":`) {
			t.Fatalf("%q: the answer must carry the object name: %s", c.display, rec.Body)
		}
	}
}

func TestAddModelWithNothingUsableInTheNameGetsAFallbackNameWithASuffix(t *testing.T) {
	e := modelFixture(t, false, interceptor.Funcs{})
	if rec := do(t, e.h, "POST", "/api/models", e.ck, displayInput("op1abcde", "日本語モデル")); rec.Code != http.StatusCreated {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if ms := e.models(t); len(ms) != 1 || ms[0].Name != "model-op1a" || ms[0].Spec.DisplayName != "日本語モデル" {
		t.Fatalf("%+v", ms)
	}
}

func TestAddModelNameThatIsTakenGetsASuffixFromTheOperation(t *testing.T) {
	taken := &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "z-ai-glm-5-3", Namespace: testNS}, Spec: v1.ModelSpec{Provider: "OpenAI", Model: "x"}}
	for _, gitops := range []bool{false, true} {
		e := modelFixture(t, gitops, interceptor.Funcs{}, taken.DeepCopy())
		rec := do(t, e.h, "POST", "/api/models", e.ck, displayInput("op1abcde", "z-ai/glm-5.3"))
		if rec.Code != http.StatusCreated && rec.Code != http.StatusAccepted {
			t.Fatalf("gitops=%v: %d %s", gitops, rec.Code, rec.Body)
		}
		var key *corev1.Secret
		for _, s := range e.secrets(t) {
			key = &s
		}
		if key == nil || key.Name != "ambit-llm-z-ai-glm-5-3-op1a" {
			t.Fatalf("gitops=%v: the key Secret follows the suffixed name: %+v", gitops, key)
		}
		if !gitops {
			if got := e.models(t); len(got) != 2 {
				t.Fatalf("both models exist: %+v", got)
			} else if got[0].Name == got[1].Name {
				t.Fatalf("names clash: %+v", got)
			}
			// A retry of the same form (same operation) finds its own model; it does not add a third.
			if rec := do(t, e.h, "POST", "/api/models", e.ck, displayInput("op1abcde", "z-ai/glm-5.3")); rec.Code != http.StatusOK {
				t.Fatalf("retry: %d %s", rec.Code, rec.Body)
			}
			if len(e.models(t)) != 2 {
				t.Fatal("the retry added a model")
			}
		}
	}
}

func TestAddModelNameThatIsTakenByAKeySecretGetsASuffix(t *testing.T) {
	// A key left from a deleted model ("Keys without a model") must not be overwritten or reused.
	left := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ambit-llm-old", Namespace: testNS, Annotations: map[string]string{operationKey: "opother1"}},
		Data: map[string][]byte{"Authorization": []byte("old")}}
	e := modelFixture(t, false, interceptor.Funcs{}, left)
	if rec := do(t, e.h, "POST", "/api/models", e.ck, displayInput("op1abcde", "Old")); rec.Code != http.StatusCreated {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if ms := e.models(t); len(ms) != 1 || ms[0].Name != "old-op1a" {
		t.Fatalf("%+v", ms)
	}
}

func TestAddModelNameThatIsTakenByAnOpenPullRequestGetsASuffix(t *testing.T) {
	e := modelFixture(t, true, interceptor.Funcs{})
	e.cat.GitOps.Repo = listingRepo{PullRequester: e.cat.GitOps.Repo, open: []PullRequest{{Number: 5, URL: "u5", Branch: "ambit/add-model-dup-opzzzzzz"}}}
	if rec := do(t, e.h, "POST", "/api/models", e.ck, displayInput("op1abcde", "Dup")); rec.Code != http.StatusAccepted {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var names []string
	for _, s := range e.secrets(t) {
		names = append(names, s.Name)
	}
	if strings.Join(names, ",") != "ambit-llm-dup-op1a" {
		t.Fatalf("%v", names)
	}
}

func TestAddModelAnExplicitObjectNameStillWorksAndIsRefusedWhenTaken(t *testing.T) {
	e := modelFixture(t, false, interceptor.Funcs{})
	if rec := do(t, e.h, "POST", "/api/models", e.ck, enteredInput("op1abcde", "gpt-mini")); rec.Code != http.StatusCreated {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if ms := e.models(t); ms[0].Name != "gpt-mini" || ms[0].Spec.DisplayName != "" {
		t.Fatalf("a script that sends only a name keeps it: %+v", ms[0])
	}
	if rec := do(t, e.h, "POST", "/api/models", e.ck, enteredInput("op2abcde", "gpt-mini")); rec.Code != http.StatusConflict {
		t.Fatalf("a taken explicit name is refused: %d %s", rec.Code, rec.Body)
	}
}

// Every mistake names its field and says what to do.
func TestAddModelErrorsNameTheirFieldAndSayWhy(t *testing.T) {
	for _, c := range []struct {
		what   string
		change func(*ModelAddInput)
		field  string
		text   string
	}{
		{"no name", func(in *ModelAddInput) { in.DisplayName = "  " }, "displayName", "Give a name."},
		{"a name with a line break", func(in *ModelAddInput) { in.DisplayName = "a\nb" }, "displayName", "line break"},
		{"a name that is too long", func(in *ModelAddInput) { in.DisplayName = strings.Repeat("x", 101) }, "displayName", "at most 100 characters (you typed 101)"},
		{"a bad explicit object name", func(in *ModelAddInput) { in.Name = "Not Valid/" }, "name", "lowercase letters, digits and dashes"},
		{"no provider", func(in *ModelAddInput) { in.Provider = "" }, "provider", "Choose a provider"},
		{"no model ID", func(in *ModelAddInput) { in.Model = " " }, "model", "Give the model ID"},
		{"no key", func(in *ModelAddInput) { in.APIKey = "" }, "key", ""},
		{"no way of giving the key", func(in *ModelAddInput) { in.Credentials = ""; in.APIKey = "" }, "credentials", "Choose how the provider key is given"},
		{"a Secret that is not ambit-llm-*", func(in *ModelAddInput) { in.Credentials = "existing"; in.APIKey = ""; in.SecretName = "other" }, "secretName", "ambit-llm-"},
		{"the cloud identity for a provider that has none", func(in *ModelAddInput) { in.Credentials = "cloud"; in.APIKey = "" }, "credentials", "only for Bedrock and Vertex AI"},
	} {
		e := modelFixture(t, false, interceptor.Funcs{})
		in := displayInput("op1abcde", "Fine name")
		c.change(&in)
		rec := do(t, e.h, "POST", "/api/models", e.ck, in)
		got := decodeAs[struct{ Error, Field string }](t, rec.Body.String())
		if rec.Code != http.StatusBadRequest || got.Field != c.field || !strings.Contains(got.Error, c.text) || got.Error == "" {
			t.Errorf("%s: %d field=%q error=%q; want field %q containing %q", c.what, rec.Code, got.Field, got.Error, c.field, c.text)
		}
		if len(e.models(t))+len(e.secrets(t)) != 0 {
			t.Errorf("%s: something was written", c.what)
		}
	}
}
