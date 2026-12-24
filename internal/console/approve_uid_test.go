package console

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// withRequestUIDs gives a ServerRequest created in the fake cluster a UID, as the API server does. The fake client
// assigns none, and approve and deny require the UID of the request that the page showed.
func withRequestUIDs(f interceptor.Funcs) interceptor.Funcs {
	prev := f.Create
	f.Create = func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if _, ok := obj.(*v1.ServerRequest); ok && obj.GetUID() == "" {
			obj.SetUID(types.UID("uid-" + randomString()))
		}
		if prev != nil {
			return prev(ctx, cl, obj, opts...)
		}
		return cl.Create(ctx, obj, opts...)
	}
	return f
}

func uidOfRequest(t *testing.T, c client.Client, name string) string {
	t.Helper()
	var q v1.ServerRequest
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: name}, &q); err != nil {
		t.Fatal(err)
	}
	if q.UID == "" {
		t.Fatalf("request %s has no UID in the fake cluster", name)
	}
	return string(q.UID)
}

func requestUIDOf(t *testing.T, body string) string {
	t.Helper()
	var v struct {
		UID string `json:"uid"`
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return v.UID
}

// Issue 1247: the list sends the UID of each request, approve and deny require it, and an old page without it is refused.
func TestDecisionRequiresTheRequestUID(t *testing.T) {
	h, c, a := serversFixture(t)
	user01 := user(a, "user01@example.com", RoleViewer, "eng")
	user11 := user(a, "user11@example.com", RoleApprover)
	r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest})
	if r.Code != http.StatusCreated {
		t.Fatalf("request: %d %s", r.Code, r.Body)
	}
	req := decodeAs[RequestView](t, r.Body.String())
	uid := requestUIDOf(t, r.Body.String())
	if uid == "" {
		t.Fatalf("the list/creation answer carries no uid: %s", r.Body)
	}
	list := do(t, h, "GET", "/api/server-requests", user11, nil)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"uid":"`+uid+`"`) {
		t.Fatalf("the list carries no uid: %d %s", list.Code, list.Body)
	}
	for _, verb := range []string{"approve", "deny"} {
		r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/"+verb, user11, map[string]any{"comment": "ok"})
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "UID") || !strings.Contains(r.Body.String(), "Reload the page") {
			t.Errorf("%s without uid: %d %s", verb, r.Code, r.Body)
		}
	}
	if _, ok := getServer(t, c, "everything"); ok {
		t.Fatal("a Server exists after decisions without the uid")
	}
	old := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user11, map[string]any{"comment": "ok", "uid": "another-request-uid"})
	if old.Code != http.StatusConflict || !strings.Contains(old.Body.String(), "replaced after you opened the page") {
		t.Fatalf("approve with another uid: %d %s", old.Code, old.Body)
	}
	ok := do(t, h, "POST", "/api/server-requests/"+req.Name+"/approve", user11, map[string]any{"comment": "ok", "uid": uid})
	if ok.Code != http.StatusOK {
		t.Fatalf("approve with uid: %d %s", ok.Code, ok.Body)
	}
}

// Issue 1247: a request replaced by another object with the same name is refused with a clear message.
func TestDecisionOnAReplacedRequestIsRefused(t *testing.T) {
	h, c, a := serversFixture(t)
	user01 := user(a, "user01@example.com", RoleViewer, "eng")
	user11 := user(a, "user11@example.com", RoleApprover)
	r := do(t, h, "POST", "/api/server-requests", user01, RequestInput{ServerName: "everything", Image: echoDigest})
	if r.Code != http.StatusCreated {
		t.Fatalf("request: %d %s", r.Code, r.Body)
	}
	req := decodeAs[RequestView](t, r.Body.String())
	uid := requestUIDOf(t, r.Body.String())
	if uid == "" {
		t.Fatal("the request carries no uid")
	}
	var old v1.ServerRequest
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: req.Name}, &old); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(t.Context(), &old); err != nil {
		t.Fatal(err)
	}
	replacement := &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: testNS, UID: types.UID("replacement-uid")},
		Spec: v1.ServerRequestSpec{ServerName: "everything", RequestedBy: "user01@example.com", Server: v1.ServerSpec{Image: echoDigest, Transport: "stdio"}}}
	if err := c.Create(t.Context(), replacement); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"approve", "deny"} {
		r := do(t, h, "POST", "/api/server-requests/"+req.Name+"/"+verb, user11, map[string]any{"uid": uid})
		if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "replaced after you opened the page") || !strings.Contains(r.Body.String(), "Reload the page") {
			t.Errorf("%s after replacement: %d %s", verb, r.Code, r.Body)
		}
	}
	if _, ok := getServer(t, c, "everything"); ok {
		t.Fatal("a Server exists after a decision on the old request")
	}
}

// Issue 1247: a model's base URL with a user name or password is refused next to its field.
func TestAddModelRefusesUserInfoInBaseURL(t *testing.T) {
	e := modelFixture(t, false, interceptor.Funcs{})
	in := enteredInput("op1abcde", "selfhosted")
	in.BaseURL = "https://user:secret@vllm.example/v1"
	r := do(t, e.h, "POST", "/api/models", e.ck, in)
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "user name or password") || strings.Contains(r.Body.String(), "user:secret") {
		t.Fatalf("base URL with user info: %d %s", r.Code, r.Body)
	}
	if ms, secs := e.models(t), e.secrets(t); len(ms) != 0 || len(secs) != 0 {
		t.Fatalf("something was created: %v %v", ms, secs)
	}
}

// Issue 1247: the model page gets a sanitized base URL for admins, and other readers do not get it.
func TestModelViewCarriesASanitizedBaseURL(t *testing.T) {
	h, c, a := serversFixture(t)
	m := &v1.Model{ObjectMeta: metav1.ObjectMeta{Name: "selfhosted", Namespace: testNS},
		Spec: v1.ModelSpec{Provider: "OpenAI", Model: "local-model", BaseURL: "https://user:secret@vllm.example/v1"}}
	if err := c.Create(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	r := do(t, h, "GET", "/api/models", user(a, "user10@example.com", RoleAdmin), nil)
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"baseURL":"https://***@vllm.example/v1"`) || strings.Contains(r.Body.String(), "user:secret") {
		t.Fatalf("admin models: %d %s", r.Code, r.Body)
	}
	r = do(t, h, "GET", "/api/models", user(a, "user01@example.com", RoleViewer, "eng"), nil)
	if strings.Contains(r.Body.String(), "baseURL") || strings.Contains(r.Body.String(), "user:secret") {
		t.Fatalf("viewer models carry the base URL: %s", r.Body)
	}
}
