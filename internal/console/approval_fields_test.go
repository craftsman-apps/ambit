package console

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A new field of a server fails here until it is shown to the approver or dropped by the approval.
func TestEveryServerSettingIsShownBeforeApproval(t *testing.T) {
	spec := reflect.TypeOf(v1.ServerSpec{})
	for i := range spec.NumField() {
		name, _, _ := strings.Cut(spec.Field(i).Tag.Get("json"), ",")
		if !slices.Contains(shownServerFields, name) && !slices.Contains(droppedServerFields, name) {
			t.Errorf("ServerSpec.%s: show %q to the approver (RequestView or RequestSettings, and the card) and add it to shownServerFields, or drop it at approval", spec.Field(i).Name, name)
		}
	}
	// Nor is a new field inside a setting passed over: the card shows each of these.
	got := slices.DeleteFunc(jsonNames(reflect.TypeOf(v1.ServerSpec{}), "", nil), func(n string) bool {
		top, _, _ := strings.Cut(n, ".")
		return slices.Contains(droppedServerFields, top)
	})
	slices.Sort(got)
	if want := strings.Fields(nestedSettings); !slices.Equal(got, want) {
		t.Errorf("the settings of a server are now:\n%s\nShow each new one on the card (web/src/routes/servers.tsx), then list it here.", strings.Join(got, "\n"))
	}
	// And the list says the truth: each of its names is in the answer.
	q := v1.ServerRequest{Spec: v1.ServerRequestSpec{Server: v1.ServerSpec{Image: "i", URL: "u", Connection: "c", Transport: "sse", DisplayName: "d",
		Env: []v1.ServerEnv{{Name: "A"}}, Args: []string{"a"}, MCPPort: 1, ResultCompression: &v1.ResultCompression{}}}}
	answer := map[string]any{}
	for _, part := range []any{requestView(q), requestSettings(q.Spec.Server)} {
		raw, err := json.Marshal(part)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &answer); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range shownServerFields {
		if _, ok := answer[name]; !ok {
			t.Errorf("%q is in shownServerFields and in no answer", name)
		}
	}
}

// nestedSettings are the settings of a server that the approver sees, with what is inside them.
const nestedSettings = `args connection displayName env env.name env.secretKeyRef env.secretKeyRef.key env.secretKeyRef.name env.value image mcpPort
	resultCompression resultCompression.minBytes resultCompression.mode transport url`

func TestApprovalRefusesASettingThatIsNotShown(t *testing.T) {
	f := newViewsFixture(t)
	f.cat.GitOps = nil // direct mode
	q := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: "flags-abcde", Namespace: testNS}, Spec: v1.ServerRequestSpec{ServerName: "flags",
		RequestedBy: viewerEmail, Server: v1.ServerSpec{Image: privateDigest, Args: []string{"--verbose"}, Transport: "stdio"}}}
	if err := f.c.Create(t.Context(), q); err != nil {
		t.Fatal(err)
	}
	all := shownServerFields
	t.Cleanup(func() { shownServerFields = all })
	shownServerFields = slices.DeleteFunc(slices.Clone(all), func(n string) bool { return n == "args" })
	r := do(t, f.h, "POST", "/api/server-requests/flags-abcde/approve", f.cookies["admin"], map[string]any{"uid": "flags-abcde-uid"})
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "args") {
		t.Fatalf("a setting that is not shown: %d %s", r.Code, r.Body)
	}
	shownServerFields = all
	if r := do(t, f.h, "POST", "/api/server-requests/flags-abcde/approve", f.cookies["admin"], map[string]any{"uid": "flags-abcde-uid"}); r.Code != http.StatusOK {
		t.Fatalf("with every setting shown: %d %s", r.Code, r.Body)
	}
}
