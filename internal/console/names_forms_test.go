package console

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Issue 474 for the account, agent and key forms: a display name with any characters, the name the console makes
// from it, a clash, and every mistake with its field and reason.

type apiProblem struct{ Error, Field string }

func problem(t *testing.T, body string) apiProblem {
	t.Helper()
	return decodeAs[apiProblem](t, body)
}

func TestServiceAccountFromADisplayName(t *testing.T) {
	f, _ := saFixture(t, nil)
	admin := f.cookie("admin@example.com", RoleAdmin)
	create := func(display string) (int, accountView) {
		r := f.call(t, "POST", "/api/admin/service-accounts", admin, map[string]any{"displayName": display, "group": "eng-ci", "description": "d"})
		return r.Code, decodeAs[struct{ Account accountView }](t, r.Body.String()).Account
	}
	for display, want := range map[string]string{
		"CI deploy (prod)":      "ci-deploy-prod",
		"Zürich Nightly/Report": "zurich-nightly-report",
		"release job #1 ✓":      "release-job-1",
	} {
		code, a := create(display)
		if code != http.StatusCreated || a.Name != want || a.DisplayName != display || a.Identity != want+"@svc.ambit.internal" {
			t.Errorf("%q: %d %+v; want name %q", display, code, a, want)
		}
	}
	// The same display name again: the name is taken, so a suffix is added. Names are never reused.
	code, a := create("CI deploy (prod)")
	if code != http.StatusCreated || !regexp.MustCompile(`^ci-deploy-prod-[a-z0-9]{4}$`).MatchString(a.Name) {
		t.Errorf("a name that clashes: %d %+v", code, a)
	}
	// Nothing usable in the name: a fallback word and a suffix.
	if code, a := create("日本語"); code != http.StatusCreated || !regexp.MustCompile(`^account-[a-z0-9]{4}$`).MatchString(a.Name) {
		t.Errorf("no usable characters: %d %+v", code, a)
	}
	// The list shows the display name; an account made with an explicit name has none.
	r := f.call(t, "POST", "/api/admin/service-accounts", admin, map[string]any{"name": "scripted", "group": "eng-ci"})
	if r.Code != http.StatusCreated {
		t.Fatalf("explicit name: %d %s", r.Code, r.Body)
	}
	l := decodeAs[accountsAnswer](t, f.call(t, "GET", "/api/admin/service-accounts", admin, nil).Body.String())
	seen := map[string]string{}
	for _, a := range l.Accounts {
		seen[a.Name] = a.DisplayName
	}
	if seen["ci-deploy-prod"] != "CI deploy (prod)" || seen["scripted"] != "" {
		t.Errorf("display names in the list: %v", seen)
	}
	// An explicit name that is taken is refused.
	if r := f.call(t, "POST", "/api/admin/service-accounts", admin, map[string]any{"name": "scripted", "group": "eng-ci"}); r.Code != http.StatusConflict {
		t.Errorf("explicit clash: %d %s", r.Code, r.Body)
	}
}

func TestServiceAccountErrorsNameTheirFieldAndSayWhy(t *testing.T) {
	f, _ := saFixture(t, nil)
	admin := f.cookie("admin@example.com", RoleAdmin)
	for _, c := range []struct {
		what  string
		body  map[string]any
		field string
		text  string
	}{
		{"no name", map[string]any{"group": "eng"}, "displayName", "Give a name."},
		{"a name with a control character", map[string]any{"displayName": "a\tb", "group": "eng"}, "displayName", "control character"},
		{"no group", map[string]any{"displayName": "X"}, "group", "Give a group"},
		{"a group with a space", map[string]any{"displayName": "X", "group": "my group"}, "group", "letters, digits and . _ @ / -"},
		{"a console role group", map[string]any{"displayName": "X", "group": "ambit-admins"}, "group", "console role"},
		{"a description that is too long", map[string]any{"displayName": "X", "group": "eng", "description": strings.Repeat("d", 201)}, "description", "at most 200 characters (you typed 201)"},
		{"a bad explicit name", map[string]any{"name": "Bad Name", "group": "eng"}, "name", "lowercase letters, digits and dashes"},
		{"a bad display name with an explicit name", map[string]any{"name": "scripted", "displayName": "a\tb", "group": "eng"}, "displayName", "control character"},
	} {
		r := f.call(t, "POST", "/api/admin/service-accounts", admin, c.body)
		p := problem(t, r.Body.String())
		if r.Code != http.StatusBadRequest || p.Field != c.field || !strings.Contains(p.Error, c.text) {
			t.Errorf("%s: %d %s; want field %q containing %q", c.what, r.Code, r.Body, c.field, c.text)
		}
	}
}

func TestKeyFormsAcceptAnyNameAndExplainEachMistake(t *testing.T) {
	f, _ := saFixture(t, nil)
	admin := f.cookie("admin@example.com", RoleAdmin)
	if r := f.call(t, "POST", "/api/admin/service-accounts", admin, map[string]any{"displayName": "CI", "group": "eng"}); r.Code != http.StatusCreated {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	ana := f.cookie("ana@acme.com", RoleViewer)
	// A key's name is a label: spaces, Unicode and symbols are fine, for a person's key and a service account's key.
	for _, name := range []string{"my laptop", "Büro-Laptop ☃", "gha / 2026-12 (prod)"} {
		if r := f.call(t, "POST", "/api/keys", ana, map[string]any{"name": name, "scope": "llm", "days": 30}); r.Code != http.StatusCreated {
			t.Errorf("personal key %q: %d %s", name, r.Code, r.Body)
		}
	}
	if r := f.call(t, "POST", "/api/admin/service-accounts/ci/keys", admin, map[string]any{"name": "Zürich ✓ / prod", "scope": "mcp", "days": 30}); r.Code != http.StatusCreated {
		t.Errorf("service account key: %d %s", r.Code, r.Body)
	}
	for _, c := range []struct {
		what  string
		body  map[string]any
		field string
		text  string
	}{
		{"no name", map[string]any{"name": " ", "scope": "llm", "days": 30}, "name", "Give a key name."},
		{"a name that is too long", map[string]any{"name": strings.Repeat("k", 101), "scope": "llm", "days": 30}, "name", "at most 100 characters (you typed 101)"},
		{"a name that is a pasted key", map[string]any{"name": "ambit_" + strings.Repeat("A", 43), "scope": "llm", "days": 30}, "name", "looks like a key"},
		{"no scope", map[string]any{"name": "k", "days": 30}, "scope", "Choose what the key is for"},
		{"an end date that is not offered", map[string]any{"name": "k", "scope": "llm", "days": 45}, "days", "30, 90 or 365 days"},
		{"an end date past the limit (service accounts allow 90 days here)", map[string]any{"name": "k", "scope": "llm", "days": 365}, "days", "longest end date"},
	} {
		for path, ck := range map[string]*http.Cookie{"/api/keys": ana, "/api/admin/service-accounts/ci/keys": admin} {
			if strings.HasPrefix(c.what, "an end date past") && path == "/api/keys" {
				continue
			}
			r := f.call(t, "POST", path, ck, c.body)
			p := problem(t, r.Body.String())
			if r.Code != http.StatusBadRequest || p.Field != c.field || !strings.Contains(p.Error, c.text) {
				t.Errorf("%s at %s: %d %s; want field %q containing %q", c.what, path, r.Code, r.Body, c.field, c.text)
			}
		}
	}
}

func TestAgentFormsFromADisplayName(t *testing.T) {
	f, _ := saFixture(t, nil)
	f.keys.Agents, f.keys.RecordKey = defaultAgents, testRecordKey
	if err := f.keys.Client.Create(context.Background(), scopeReady()); err != nil {
		t.Fatal(err)
	}
	bindTestPerson(t, f.keys, "admin@example.com")
	admin, ana := f.cookie("admin@example.com", RoleAdmin), f.cookie("ana@acme.com", RoleViewer)
	itself := func(display string) (int, agentView) {
		r := f.call(t, "POST", "/api/agents", admin, map[string]any{"displayName": display, "mode": "itself", "group": "ops"})
		return r.Code, decodeAs[agentView](t, r.Body.String())
	}
	code, a := itself("Nightly report: Zürich/Büro")
	if code != http.StatusCreated || a.Name != "nightly-report-zurich-buro" || a.DisplayName != "Nightly report: Zürich/Büro" || a.Identity != "nightly-report-zurich-buro@svc.ambit.internal" {
		t.Errorf("itself mode: %d %+v", code, a)
	}
	// The same display name again: the name is taken, so a suffix is added.
	code, b := itself("Nightly report: Zürich/Büro")
	if code != http.StatusCreated || !regexp.MustCompile(`^nightly-report-zurich-buro-[a-z0-9]{4}$`).MatchString(b.Name) {
		t.Errorf("a name that clashes: %d %+v", code, b)
	}
	// A service account of that name makes the agent's name taken too.
	f.call(t, "POST", "/api/admin/service-accounts", admin, map[string]any{"name": "report", "group": "ops"})
	if code, c := itself("Report"); code != http.StatusCreated || !regexp.MustCompile(`^report-[a-z0-9]{4}$`).MatchString(c.Name) {
		t.Errorf("a name taken by a service account: %d %+v", code, c)
	}
	// A person's agent keeps its name with six random letters, made like every other name (an accent is dropped: für
	// gives fur, #503); the display name keeps every character.
	r := f.call(t, "POST", "/api/agents", ana, map[string]any{"displayName": "Grok ✓ für Vertrieb", "platform": "grok"})
	p := decodeAs[agentView](t, r.Body.String())
	if r.Code != http.StatusCreated || p.DisplayName != "Grok ✓ für Vertrieb" || !regexp.MustCompile(`^grok-fur-vertrieb-[a-z0-9]{6}$`).MatchString(p.Name) {
		t.Errorf("person mode: %d %+v", r.Code, p)
	}
	for _, c := range []struct {
		what  string
		who   *http.Cookie
		body  map[string]any
		field string
		text  string
	}{
		{"no name", ana, map[string]any{"platform": "grok"}, "displayName", "Give a name."},
		{"a name that is too long", ana, map[string]any{"displayName": strings.Repeat("a", 101)}, "displayName", "at most 100 characters"},
		{"a bad platform", ana, map[string]any{"displayName": "X", "platform": "My Platform"}, "platform", "lower-case letters, digits"},
		{"a scope entry that is not a server", ana, map[string]any{"displayName": "X", "scope": []string{"a b"}}, "scope", "not a server name or server/tool"},
		{"no group", admin, map[string]any{"displayName": "X", "mode": "itself"}, "group", "Give a group"},
		{"a bad owner", admin, map[string]any{"displayName": "X", "mode": "itself", "group": "ops", "owner": "not an email"}, "owner", "email address"},
		{"a bad explicit name", admin, map[string]any{"displayName": "X", "mode": "itself", "group": "ops", "name": "Bad Name"}, "name", "lowercase letters, digits and dashes"},
	} {
		r := f.call(t, "POST", "/api/agents", c.who, c.body)
		p := problem(t, r.Body.String())
		if r.Code != http.StatusBadRequest || p.Field != c.field || !strings.Contains(p.Error, c.text) {
			t.Errorf("%s: %d %s; want field %q containing %q", c.what, r.Code, r.Body, c.field, c.text)
		}
	}
}

func TestAccessRuleFromADisplayName(t *testing.T) {
	h, c, auth := catalogFixture(t)
	admin := as(auth, RoleAdmin)
	in := func(display string) RuleInput {
		return RuleInput{DisplayName: display, Groups: []string{"eng"}, Models: []string{"nemotron-3-super"}}
	}
	r := do(t, h, "POST", "/api/access-rules", admin, in("Finance: payments / Zürich"))
	got := decodeAs[RuleView](t, r.Body.String())
	if r.Code != http.StatusCreated || got.Name != "finance-payments-zurich" || got.DisplayName != "Finance: payments / Zürich" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	var ar v1.AccessRule
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: "finance-payments-zurich"}, &ar); err != nil || ar.Spec.DisplayName != "Finance: payments / Zürich" {
		t.Fatalf("stored: %v %+v", err, ar.Spec)
	}
	// An update keeps the display name when none is sent, and changes it when one is.
	up := RuleInput{Groups: []string{"finance"}, Models: []string{"nemotron-3-super"}, Version: ruleV(t, c, "finance-payments-zurich")}
	if r := do(t, h, "PUT", "/api/access-rules/finance-payments-zurich", admin, up); r.Code != http.StatusOK || decodeAs[RuleView](t, r.Body.String()).DisplayName != "Finance: payments / Zürich" {
		t.Fatalf("update keeps: %d %s", r.Code, r.Body)
	}
	up.DisplayName = "Finance"
	if r := do(t, h, "PUT", "/api/access-rules/finance-payments-zurich", admin, up); r.Code != http.StatusOK || decodeAs[RuleView](t, r.Body.String()).DisplayName != "Finance" {
		t.Fatalf("update changes: %d %s", r.Code, r.Body)
	}
	// A new rule called "Finance" gets the plain name; the same display name again gets a suffix.
	other := RuleInput{DisplayName: "Finance", Groups: []string{"ops"}, Models: []string{"nemotron-3-super"}}
	if r := do(t, h, "POST", "/api/access-rules", admin, other); decodeAs[RuleView](t, r.Body.String()).Name != "finance" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	other.Groups = []string{"qa"}
	if r := do(t, h, "POST", "/api/access-rules", admin, other); r.Code != http.StatusCreated || !regexp.MustCompile(`^finance-[a-z0-9]{4}$`).MatchString(decodeAs[RuleView](t, r.Body.String()).Name) {
		t.Fatalf("a name that clashes: %d %s", r.Code, r.Body)
	}
	if r := do(t, h, "POST", "/api/access-rules", admin, RuleInput{DisplayName: "日本語", Groups: []string{"hr"}, Models: []string{"nemotron-3-super"}}); !regexp.MustCompile(`"name":"rule-[a-z0-9]{4}"`).MatchString(r.Body.String()) {
		t.Fatalf("no usable characters: %d %s", r.Code, r.Body)
	}
}

func TestAccessRuleErrorsNameTheirFieldAndSayWhy(t *testing.T) {
	h, _, auth := catalogFixture(t)
	admin := as(auth, RoleAdmin)
	ok := RuleInput{DisplayName: "X", Groups: []string{"eng"}, Models: []string{"nemotron-3-super"}}
	for _, c := range []struct {
		what   string
		change func(*RuleInput)
		field  string
		text   string
	}{
		{"no name", func(in *RuleInput) { in.DisplayName = " " }, "displayName", "Give a name."},
		{"a name that is too long", func(in *RuleInput) { in.DisplayName = strings.Repeat("n", 101) }, "displayName", "at most 100 characters"},
		{"a bad explicit name", func(in *RuleInput) { in.DisplayName, in.Name = "", "Not Valid" }, "name", "lowercase letters, digits and dashes"},
		{"nobody", func(in *RuleInput) { in.Groups = nil }, "who", "Choose who the rule lets in"},
		{"nothing to use", func(in *RuleInput) { in.Models = nil }, "canUse", "at least one model or MCP server"},
		{"a model that does not exist", func(in *RuleInput) { in.Models = []string{"nope"} }, "canUse", `no model named "nope"`},
		{"a bad group", func(in *RuleInput) { in.Groups = []string{"my group"} }, "who", "letters, digits and . _ @ / -"},
	} {
		in := ok
		c.change(&in)
		r := do(t, h, "POST", "/api/access-rules", admin, in)
		p := problem(t, r.Body.String())
		if r.Code != http.StatusBadRequest || p.Field != c.field || !strings.Contains(p.Error, c.text) {
			t.Errorf("%s: %d %s; want field %q containing %q", c.what, r.Code, r.Body, c.field, c.text)
		}
	}
}

// A person's agent name starts with the same slug as every other name (#503): Zürich is zurich, not z-rich.
func TestPersonAgentNameStemDropsAccents(t *testing.T) {
	for display, want := range map[string]string{"Zürich": "zurich", "Grok ✓ für Vertrieb": "grok-fur-vertrieb", "日本語": "agent", "x" + strings.Repeat("y", 40): "x" + strings.Repeat("y", 23)} {
		if got := agentSlug(display); got != want {
			t.Errorf("agentSlug(%q) = %q, want %q", display, got, want)
		}
	}
}
