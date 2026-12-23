package console

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const scimToken = "scim-test-token-0123456789"

func scimFixture(t *testing.T) (*http.ServeMux, *SCIM, *fakeSaaS, client.Client) {
	t.Helper()
	saas := newFakeSaaS(t)
	conns, c := connFixture(t, saas)
	a := testAuthOnly()
	connectLegacy(t, conns, a, "user02@example.com", "user02")
	connectLegacy(t, conns, a, "user01@example.com", "user01")
	sessions := NewSessionStore()
	sessions.Add("s1", "user02@example.com", time.Now().Add(time.Hour).Unix())
	sessions.Add("s2", "user02@example.com", time.Now().Add(time.Hour).Unix())
	s := &SCIM{Client: c, Namespace: testNS, Token: scimToken, Conns: conns, Sessions: sessions, Keys: scimKeys(t, c)}
	mux := http.NewServeMux()
	s.register(mux)
	return mux, s, saas, c
}

func scimDo(t *testing.T, mux *http.ServeMux, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/scim+json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func provision(t *testing.T, mux *http.ServeMux, email string) string {
	t.Helper()
	r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, map[string]any{"schemas": []string{scimUserSchema}, "userName": email,
		"active": true, "emails": []any{map[string]any{"value": email, "primary": true}}})
	if r.Code != http.StatusCreated {
		t.Fatalf("create %s: %d %s", email, r.Code, r.Body)
	}
	var u struct{ ID string }
	json.Unmarshal(r.Body.Bytes(), &u)
	if !regexp.MustCompile(`^[a-f0-9]{32}$`).MatchString(u.ID) { // it becomes part of a Secret name
		t.Fatalf("id %q is not valid in a Kubernetes name", u.ID)
	}
	return u.ID
}

func blocked(t *testing.T, c client.Client) string {
	var cm corev1.ConfigMap
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: testNS, Name: OffboardedConfigMap}, &cm); err != nil {
		return ""
	}
	return cm.Data["emails"]
}

func TestSCIMNeedsTheToken(t *testing.T) {
	mux, _, _, _ := scimFixture(t)
	for _, tok := range []string{"", "wrong"} {
		if r := scimDo(t, mux, "GET", "/scim/v2/Users", tok, nil); r.Code != 401 {
			t.Fatalf("token %q: %d", tok, r.Code)
		}
	}
	if r := scimDo(t, mux, "GET", "/scim/v2/ServiceProviderConfig", scimToken, nil); r.Code != 200 || !strings.Contains(r.Body.String(), `"patch":{"supported":true}`) {
		t.Fatalf("config: %d %s", r.Code, r.Body)
	}
}

func TestSCIMProvisionAndFilter(t *testing.T) {
	mux, _, _, _ := scimFixture(t)
	id := provision(t, mux, "user02@example.com")
	r := scimDo(t, mux, "GET", `/scim/v2/Users?filter=userName+eq+%22USER02@example.com%22`, scimToken, nil)
	if !strings.Contains(r.Body.String(), `"totalResults":1`) || !strings.Contains(r.Body.String(), id) {
		t.Fatalf("filter: %s", r.Body)
	}
	if r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, map[string]any{"userName": "user02@example.com"}); r.Code != http.StatusConflict {
		t.Fatalf("duplicate: %d", r.Code)
	}
}

// Entra ID sends {"op":"Replace","path":"active","value":"False"}.
func TestDeactivationOffboardsEverything(t *testing.T) {
	mux, s, saas, c := scimFixture(t)
	id := provision(t, mux, "user02@example.com")
	r := scimDo(t, mux, "PATCH", "/scim/v2/Users/"+id, scimToken, map[string]any{"schemas": []string{scimPatchOp},
		"Operations": []any{map[string]any{"op": "Replace", "path": "active", "value": "False"}}})
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"active":false`) {
		t.Fatalf("patch: %d %s", r.Code, r.Body)
	}
	if len(saas.revoked) != 1 || saas.revoked[0] != "rt-user02" {
		t.Fatalf("revoked at provider: %v", saas.revoked)
	}
	if g, _ := s.Conns.Store.GetAny(t.Context(), "user02@example.com", "jira"); g != nil {
		t.Fatal("user02's grant kept")
	}
	if g, _ := s.Conns.Store.GetAny(t.Context(), "user01@example.com", "jira"); g == nil {
		t.Fatal("user01's grant was removed too")
	}
	if s.Sessions.Valid("s1") || s.Sessions.Valid("s2") {
		t.Fatal("user02's console sessions still valid")
	}
	if b := blocked(t, c); b != `["user02@example.com"]` {
		t.Fatalf("gateway block list %s", b)
	}
	recs, err := s.Records(t.Context())
	if err != nil || len(recs) != 1 || !recs[0].CompleteSuccess || recs[0].SessionsEnded != 2 || !recs[0].GatewayBlocked ||
		len(recs[0].Grants) != 1 || !recs[0].Grants[0].RevokedAtProvider || recs[0].Trigger != "scim PATCH active=false" {
		t.Fatalf("record %+v %v", recs, err)
	}
	// Okta reactivates with PUT: the gateway block is lifted.
	r = scimDo(t, mux, "PUT", "/scim/v2/Users/"+id, scimToken, map[string]any{"userName": "user02@example.com", "active": true,
		"emails": []any{map[string]any{"value": "user02@example.com", "primary": true}}})
	if r.Code != 200 || blocked(t, c) != `[]` {
		t.Fatalf("reactivate: %d, block list %s", r.Code, blocked(t, c))
	}
}

func TestDeleteOffboardsAnActiveUser(t *testing.T) {
	mux, _, saas, c := scimFixture(t)
	id := provision(t, mux, "user01@example.com")
	if r := scimDo(t, mux, "DELETE", "/scim/v2/Users/"+id, scimToken, nil); r.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", r.Code)
	}
	if len(saas.revoked) != 1 || saas.revoked[0] != "rt-user01" || blocked(t, c) != `["user01@example.com"]` {
		t.Fatalf("revoked %v block %s", saas.revoked, blocked(t, c))
	}
	if r := scimDo(t, mux, "GET", "/scim/v2/Users/"+id, scimToken, nil); r.Code != 404 {
		t.Fatalf("after delete: %d", r.Code)
	}
}

// --- offboarding and personal keys ---

func scimKeys(t *testing.T, c client.Client) *KeyService {
	t.Helper()
	k := &KeyService{Client: c, Namespace: testNS, Now: time.Now, Settings: KeySettings{Enabled: true, InactivityDays: 30, MaxDays: 365}}
	if err := k.StartTerm(context.Background()); err != nil {
		t.Fatal(err)
	}
	return k
}

func newKey(t *testing.T, s *SCIM, email string) {
	t.Helper()
	if _, _, err := s.Keys.Create(context.Background(), Session{Email: email, SignedIn: time.Now().Unix()}, "laptop", ScopeLLM, 90); err != nil {
		t.Fatal(err)
	}
}

func patchActive(t *testing.T, mux *http.ServeMux, id string, active bool) *httptest.ResponseRecorder {
	t.Helper()
	return scimDo(t, mux, "PATCH", "/scim/v2/Users/"+id, scimToken, map[string]any{"schemas": []string{scimPatchOp},
		"Operations": []any{map[string]any{"op": "replace", "path": "active", "value": active}}})
}

func userActive(t *testing.T, s *SCIM, id string) bool {
	t.Helper()
	u, err := s.load(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return u.Active
}

func TestOffboardingDeletesKeys(t *testing.T) {
	_, s, _, _ := scimFixture(t)
	ctx := context.Background()
	newKey(t, s, "user02@example.com")
	rec := s.Offboard(ctx, "User02@example.com", "scim PATCH active=false")
	if rec.KeysDeleted != 1 || !rec.CompleteSuccess || rec.KeysError != "" {
		t.Fatalf("%+v", rec)
	}
	if keys, _ := s.Keys.ListAll(ctx); len(keys) != 0 {
		t.Fatal("key survived offboarding")
	}
}

func TestOffboardingReportsKeyFailure(t *testing.T) {
	_, s, _, _ := scimFixture(t)
	s.Keys.EndTermForTest()
	rec := s.Offboard(context.Background(), "user02@example.com", "scim DELETE")
	if rec.CompleteSuccess || !rec.GatewayBlocked || rec.KeysError == "" {
		t.Fatalf("a key failure must mark the record incomplete, and the gateway block must still apply: %+v", rec)
	}
}

func TestSCIMDeactivationRetriesUntilKeysAreGone(t *testing.T) {
	mux, s, _, c := scimFixture(t)
	ctx := context.Background()
	id := provision(t, mux, "user02@example.com")
	newKey(t, s, "user02@example.com")
	s.Keys.EndTermForTest()
	if r := patchActive(t, mux, id, false); r.Code != http.StatusServiceUnavailable || !strings.Contains(r.Body.String(), scimErrSchema) {
		t.Fatalf("first: %d %s", r.Code, r.Body)
	}
	if !userActive(t, s, id) {
		t.Fatal("user saved inactive although keys remain")
	}
	if err := s.Keys.StartTerm(ctx); err != nil {
		t.Fatal(err)
	}
	if r := patchActive(t, mux, id, false); r.Code != 200 || !strings.Contains(r.Body.String(), `"active":false`) {
		t.Fatalf("second: %d %s", r.Code, r.Body)
	}
	if keys, _ := s.Keys.ListAll(ctx); len(keys) != 0 {
		t.Fatal("keys remain")
	}
	if userActive(t, s, id) {
		t.Fatal("user still active")
	}
	// the failed attempt is superseded: exactly one complete record for the person
	recs, _ := s.Records(ctx)
	complete := 0
	for _, r := range recs {
		if r.Email == "user02@example.com" && r.CompleteSuccess {
			complete++
		}
	}
	if complete != 1 {
		t.Fatalf("complete records: %d of %+v", complete, recs)
	}
	_ = c
}

func TestSCIMDeleteAndPutWithKeyFailureAre503(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	id := provision(t, mux, "user02@example.com")
	s.Keys.EndTermForTest()
	if r := scimDo(t, mux, "DELETE", "/scim/v2/Users/"+id, scimToken, nil); r.Code != 503 {
		t.Fatalf("delete: %d", r.Code)
	}
	if _, err := s.load(context.Background(), id); err != nil {
		t.Fatal("user deleted although keys remain")
	}
	r := scimDo(t, mux, "PUT", "/scim/v2/Users/"+id, scimToken, map[string]any{"userName": "user02@example.com", "active": false,
		"emails": []any{map[string]any{"value": "user02@example.com", "primary": true}}})
	if r.Code != 503 || !userActive(t, s, id) {
		t.Fatalf("put: %d", r.Code)
	}
}

func TestInactivePOSTWithKeyFailureIs503(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	s.Keys.EndTermForTest()
	body := map[string]any{"userName": "user03@example.com", "active": false, "emails": []any{map[string]any{"value": "user03@example.com", "primary": true}}}
	if r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, body); r.Code != 503 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if us, _ := s.all(context.Background()); len(us) != 0 {
		t.Fatal("user saved")
	}
	if err := s.Keys.StartTerm(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, body); r.Code != http.StatusCreated {
		t.Fatalf("retry: %d %s", r.Code, r.Body)
	}
}

// Right after a console restart the new pod answers before it holds the key Lease (about 15 s). Provisioning
// a person with nothing to undo writes no key object, so it must not answer 503 in that window.
func TestProvisionWithoutKeyTermIs201(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	s.Keys.EndTermForTest()
	provision(t, mux, "user03@example.com")
}

// An offboarded person's reactivation needs a key write: without the Lease it is a 503 and the user is not saved.
func TestReactivationWithoutKeyTermIs503(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	id := provision(t, mux, "user02@example.com")
	if r := patchActive(t, mux, id, false); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	s.Keys.EndTermForTest()
	if r := patchActive(t, mux, id, true); r.Code != 503 || userActive(t, s, id) {
		t.Fatalf("%d", r.Code)
	}
}

func TestSCIMReactivationAllowsNewKeys(t *testing.T) {
	mux, s, _, c := scimFixture(t)
	id := provision(t, mux, "user02@example.com")
	if r := patchActive(t, mux, id, false); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	if _, _, err := s.Keys.Create(context.Background(), Session{Email: "user02@example.com", SignedIn: time.Now().Unix()}, "x", ScopeLLM, 90); err == nil {
		t.Fatal("offboarded person created a key")
	}
	if r := patchActive(t, mux, id, true); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	newKey(t, s, "user02@example.com")
	if b := blocked(t, c); b != "[]" {
		t.Fatalf("still blocked: %s", b)
	}
}

func TestReactivationFailureIs503AndRetrySucceeds(t *testing.T) {
	mux, s, _, c := scimFixture(t)
	ctx := context.Background()
	id := provision(t, mux, "user02@example.com")
	if r := patchActive(t, mux, id, false); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	fail := true
	s.Keys.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if _, ok := obj.(*corev1.Secret); ok && fail {
			fail = false
			return errors.New("injected")
		}
		return c.Update(ctx, obj, opts...)
	}})
	if r := patchActive(t, mux, id, true); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("first: %d %s", r.Code, r.Body)
	}
	if userActive(t, s, id) {
		t.Fatal("user saved active although reactivation failed")
	}
	if r := patchActive(t, mux, id, true); r.Code != 200 {
		t.Fatalf("retry: %d %s", r.Code, r.Body)
	}
	if !userActive(t, s, id) || blocked(t, c) != "[]" {
		t.Fatal("retry did not finish")
	}
	if o, err := s.Keys.owner(ctx, "user02@example.com"); err != nil || o.Offboarded {
		t.Fatalf("owner flag not cleared: %+v %v", o, err)
	}
}

func TestUnusableEmailDoesNotLoop(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	id := provision(t, mux, "user02@example.com")
	u, _ := s.load(context.Background(), id)
	u.Email = "not an email"
	if err := s.save(context.Background(), u); err != nil {
		t.Fatal(err)
	}
	r := patchActive(t, mux, id, false)
	if r.Code != 200 || userActive(t, s, id) {
		t.Fatalf("an unusable email must not be retried forever: %d %s", r.Code, r.Body)
	}
}

func TestRehirePOSTUnblocksAndAllowsKeys(t *testing.T) {
	mux, s, _, c := scimFixture(t)
	ctx := context.Background()
	id := provision(t, mux, "user02@example.com")
	if r := scimDo(t, mux, "DELETE", "/scim/v2/Users/"+id, scimToken, nil); r.Code != 204 {
		t.Fatalf("delete: %d", r.Code)
	}
	if !strings.Contains(blocked(t, c), "user02@example.com") {
		t.Fatal("setup: not blocked after DELETE")
	}
	id = provision(t, mux, "user02@example.com")
	if strings.Contains(blocked(t, c), "user02@example.com") {
		t.Fatalf("rehired person still blocked: %s", blocked(t, c))
	}
	newKey(t, s, "user02@example.com")
	if !userActive(t, s, id) {
		t.Fatal("user not saved active")
	}
	_ = ctx
}

func TestRehirePOSTFailureIs503AndSavesNothing(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	id := provision(t, mux, "user02@example.com")
	scimDo(t, mux, "DELETE", "/scim/v2/Users/"+id, scimToken, nil)
	s.Keys.EndTermForTest()
	body := map[string]any{"userName": "user02@example.com", "active": true, "emails": []any{map[string]any{"value": "user02@example.com", "primary": true}}}
	if r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, body); r.Code != 503 {
		t.Fatalf("%d", r.Code)
	}
	if us, _ := s.all(context.Background()); len(us) != 0 {
		t.Fatal("user saved")
	}
}

func TestPUTChangingEmailAndDeactivatingOffboardsTheOldEmail(t *testing.T) {
	mux, s, _, c := scimFixture(t)
	ctx := context.Background()
	id := provision(t, mux, "old@example.com")
	newKey(t, s, "old@example.com")
	r := scimDo(t, mux, "PUT", "/scim/v2/Users/"+id, scimToken, map[string]any{"userName": "old@example.com", "active": false,
		"emails": []any{map[string]any{"value": "new@example.com", "primary": true}}})
	if r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if keys, _ := s.Keys.ListAll(ctx); len(keys) != 0 {
		t.Fatal("keys under the old email survived")
	}
	if b := blocked(t, c); !strings.Contains(b, "old@example.com") {
		t.Fatalf("old email not blocked: %s", b)
	}
}

func TestReactivationReplacesAnUnreadableOwnerRecord(t *testing.T) {
	mux, s, _, c := scimFixture(t)
	ctx := context.Background()
	id := provision(t, mux, "user02@example.com")
	newKey(t, s, "user02@example.com")
	if r := patchActive(t, mux, id, false); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	var sec corev1.Secret
	if err := c.Get(ctx, client.ObjectKey{Namespace: testNS, Name: "ambit-key-owner-" + ownerHash("user02@example.com")}, &sec); err != nil {
		t.Fatal(err)
	}
	sec.Data["owner.json"] = []byte("not json")
	if err := c.Update(ctx, &sec); err != nil {
		t.Fatal(err)
	}
	if r := patchActive(t, mux, id, true); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if o, err := s.Keys.owner(ctx, "user02@example.com"); err != nil || o.Offboarded {
		t.Fatalf("%+v %v", o, err)
	}
}

func TestRetryRecordKeepsTheGrantsRevokedByTheFirstAttempt(t *testing.T) {
	mux, s, saas, _ := scimFixture(t)
	ctx := context.Background()
	id := provision(t, mux, "user02@example.com")
	s.Keys.EndTermForTest()
	if r := patchActive(t, mux, id, false); r.Code != 503 {
		t.Fatalf("%d", r.Code)
	}
	if len(saas.revoked) != 1 {
		t.Fatalf("setup: %v", saas.revoked)
	}
	if err := s.Keys.StartTerm(ctx); err != nil {
		t.Fatal(err)
	}
	if r := patchActive(t, mux, id, false); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	recs, _ := s.Records(ctx)
	for _, r := range recs {
		if r.Email == "user02@example.com" && r.CompleteSuccess {
			if len(r.Grants) != 1 || !r.Grants[0].RevokedAtProvider {
				t.Fatalf("complete record lost the grant evidence: %+v", r)
			}
			return
		}
	}
	t.Fatalf("no complete record: %+v", recs)
}

func TestSetBlockedNoChangeDoesNotWrite(t *testing.T) {
	_, s, _, c := scimFixture(t)
	ctx := context.Background()
	if _, err := s.setBlocked(ctx, "user02@example.com", true); err != nil {
		t.Fatal(err)
	}
	writes := 0
	count := func(obj client.Object) {
		if _, ok := obj.(*corev1.ConfigMap); ok {
			writes++
		}
	}
	s.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			count(obj)
			return c.Update(ctx, obj, opts...)
		},
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			count(obj)
			return c.Create(ctx, obj, opts...)
		}})
	if _, err := s.setBlocked(ctx, "user03@example.com", false); err != nil { // absent: nothing to remove
		t.Fatal(err)
	}
	if _, err := s.setBlocked(ctx, "USER02@example.com", true); err != nil { // already present
		t.Fatal(err)
	}
	if writes != 0 {
		t.Fatalf("%d writes for a no-op", writes)
	}
}

func TestSetBlockedRetriesOnConflict(t *testing.T) {
	_, s, _, c := scimFixture(t)
	ctx := context.Background()
	if _, err := s.setBlocked(ctx, "user02@example.com", true); err != nil {
		t.Fatal(err)
	}
	conflicts := 1
	s.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if _, ok := obj.(*corev1.ConfigMap); ok && conflicts > 0 {
				conflicts--
				return apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, obj.GetName(), errors.New("injected"))
			}
			return c.Update(ctx, obj, opts...)
		}})
	if _, err := s.setBlocked(ctx, "user01@example.com", true); err != nil {
		t.Fatal(err)
	}
	if b := blocked(t, c); b != `["user01@example.com","user02@example.com"]` {
		t.Fatal(b)
	}
}

func TestConcurrentProvisioningSucceeds(t *testing.T) {
	mux, _, _, _ := scimFixture(t)
	var wg sync.WaitGroup
	codes := make([]int, 20)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e := fmt.Sprintf("user%d@example.com", i)
			codes[i] = scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, map[string]any{"userName": e, "active": true,
				"emails": []any{map[string]any{"value": e, "primary": true}}}).Code
		}()
	}
	wg.Wait()
	for i, c := range codes {
		if c != http.StatusCreated {
			t.Fatalf("user %d: %d", i, c)
		}
	}
}

func TestActivePatchOnActiveUserUnblocks(t *testing.T) {
	mux, s, _, c := scimFixture(t)
	ctx := context.Background()
	id := provision(t, mux, "user02@example.com")
	// a deactivation that answered 503 earlier left the person blocked while the stored user stayed active
	if _, err := s.setBlocked(ctx, "user02@example.com", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Keys.OffboardKeys(ctx, "user02@example.com", "test"); err != nil {
		t.Fatal(err)
	}
	if r := patchActive(t, mux, id, true); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if b := blocked(t, c); b != "[]" {
		t.Fatalf("still blocked: %s", b)
	}
	newKey(t, s, "user02@example.com")
}

func TestActivePatchOnActiveUserDoesNoWrites(t *testing.T) {
	mux, s, _, c := scimFixture(t)
	id := provision(t, mux, "user02@example.com")
	writes := 0
	count := func(obj client.Object) {
		if _, ok := obj.(*corev1.ConfigMap); ok {
			writes++
		}
	}
	f := interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			count(obj)
			return c.Update(ctx, obj, opts...)
		},
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			count(obj)
			return c.Create(ctx, obj, opts...)
		}}
	s.Client = interceptor.NewClient(c.(client.WithWatch), f)
	s.Keys.Client = s.Client
	if r := patchActive(t, mux, id, true); r.Code != 200 {
		t.Fatalf("%d", r.Code)
	}
	if writes != 0 {
		t.Fatalf("%d ConfigMap writes", writes)
	}
}

// SCIM emails are canonical like key owners and the gateway (lowerAscii): only A-Z are lower-cased.
func TestSCIMUsesCanonicalEmails(t *testing.T) {
	mux, s, _, c := scimFixture(t)
	ctx := context.Background()
	for _, email := range []string{"User03@example.com", "Ärzte@example.com"} {
		id := provision(t, mux, email)
		newKey(t, s, email)
		if r := patchActive(t, mux, id, false); r.Code != 200 {
			t.Fatalf("%s: %d %s", email, r.Code, r.Body)
		}
		canon, _ := identity.CanonicalEmail(email)
		if keys, _ := s.Keys.List(ctx, canon); len(keys) != 0 {
			t.Fatalf("%s: keys survived deactivation: %+v", email, keys)
		}
		if b := blocked(t, c); !strings.Contains(b, `"`+canon+`"`) {
			t.Fatalf("%s: block list %s does not hold %s", email, b, canon)
		}
		if r := patchActive(t, mux, id, true); r.Code != 200 {
			t.Fatalf("%s: %d %s", email, r.Code, r.Body)
		}
		if b := blocked(t, c); strings.Contains(b, `"`+canon+`"`) {
			t.Fatalf("%s: still blocked after reactivation: %s", email, b)
		}
	}
}

// Keys follow the identity: when the email changes, keys under the old email are deleted (the person creates new
// ones under the new email). A failure answers 503 and saves nothing, so the identity provider retries.
func TestPUTChangingEmailDeletesKeysOfTheOldEmail(t *testing.T) {
	mux, s, _, c := scimFixture(t)
	ctx := context.Background()
	id := provision(t, mux, "old@example.com")
	newKey(t, s, "old@example.com")
	put := func() *httptest.ResponseRecorder {
		return scimDo(t, mux, "PUT", "/scim/v2/Users/"+id, scimToken, map[string]any{"userName": "old@example.com", "active": true,
			"emails": []any{map[string]any{"value": "New@example.com", "primary": true}}})
	}
	keysClient := s.Keys.Client
	s.Keys.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
		return errors.New("injected")
	}})
	if r := put(); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("failure: %d %s", r.Code, r.Body)
	}
	if u, _ := s.load(ctx, id); u.Email != "old@example.com" {
		t.Fatal("email change saved although its keys were not deleted")
	}
	s.Keys.Client = keysClient
	if r := put(); r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if keys, _ := s.Keys.ListAll(ctx); len(keys) != 0 {
		t.Fatalf("keys under the old email survived: %+v", keys)
	}
	if b := blocked(t, c); strings.Contains(b, "example.com") {
		t.Fatalf("an email change blocked someone at the gateway: %s", b)
	}
	newKey(t, s, "new@example.com")
	if r := put(); r.Code != 200 { // the same PUT again changes nothing
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if keys, _ := s.Keys.ListAll(ctx); len(keys) != 1 {
		t.Fatalf("a PUT without an email change deleted keys: %+v", keys)
	}
}

// Codex round 2 MAJOR6: session revocation in the new-person offboarding is fenced at commit under the key lock: a run
// that lost the address does not end the sessions.
func TestSCIMSessionRevocationHonoursTheDecisionFence(t *testing.T) {
	_, s, _, _ := scimFixture(t)
	ctx := context.Background()
	// no grants: the grant step would fence first; here the session step is reached
	grants, err := s.Conns.Store.ListAny(ctx, "user02@example.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grants {
		if err := s.Conns.Store.Delete(ctx, g.Email, g.Connection); err != nil {
			t.Fatal(err)
		}
	}
	if !s.Sessions.Valid("s2") {
		t.Fatal("fixture session missing")
	}
	fenced := withDecisionFence(ctx, func() error { return errDecisionLost })
	rec := s.offboard(fenced, "user02@example.com", "test", false, nil)
	if rec.CompleteSuccess || rec.SessionsEnded != 0 {
		t.Fatalf("a fenced offboarding reported success: %+v", rec)
	}
	if !s.Sessions.Valid("s2") {
		t.Fatal("the sessions were revoked although the run had lost the address")
	}
}

// Security review L-3: SCIM offboarding lists and revokes grants again under the key lock after OffboardKeys, so a grant
// stored by a connection callback after the first grant step (before OffboardKeys set the offboarded flag) is revoked.
func TestOffboardingRevokesAGrantStoredBeforeOffboardKeys(t *testing.T) {
	_, s, saas, c := scimFixture(t)
	ctx := context.Background()
	const email = "user02@example.com"
	// start with no grants so the first grant step sees none
	grants, err := s.Conns.Store.ListAny(ctx, email)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range grants {
		if err := s.Conns.Store.Delete(ctx, g.Email, g.Connection); err != nil {
			t.Fatal(err)
		}
	}
	newKey(t, s, email) // owner record + key, so OffboardKeys updates the owner record
	inserted := false
	s.Keys.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if err := cl.Update(ctx, obj, opts...); err != nil {
			return err
		}
		if sec, ok := obj.(*corev1.Secret); ok && !inserted && strings.HasPrefix(sec.Name, "ambit-key-owner-") {
			inserted = true // a callback stored its grant after the first grant step, before OffboardKeys set Offboarded
			if err := s.Conns.Store.Put(ctx, &Grant{Email: email, Connection: "jira", AccessToken: "at-race", RefreshToken: "rt-race",
				Expiry: time.Now().Add(time.Hour), State: grantConnectedState}); err != nil {
				return err
			}
		}
		return nil
	}})
	rec := s.Offboard(ctx, email, "test")
	if !rec.CompleteSuccess || rec.KeysDeleted != 1 {
		t.Fatalf("offboarding record: %+v", rec)
	}
	var found bool
	for _, g := range rec.Grants {
		if g.Connection == "jira" && g.RevokedAtProvider && g.Error == "" {
			found = true
		}
	}
	if !found || len(rec.Grants) != 1 {
		t.Fatalf("the grant stored before OffboardKeys was not revoked in the record: %+v", rec.Grants)
	}
	if g, _ := s.Conns.Store.GetAny(ctx, email, "jira"); g != nil {
		t.Fatalf("the grant stored before OffboardKeys survived offboarding: %+v", g)
	}
	saas.mu.Lock()
	revoked := append([]string(nil), saas.revoked...)
	saas.mu.Unlock()
	if !slices.Contains(revoked, "rt-race") {
		t.Fatalf("the grant was not revoked at the provider: %v", revoked)
	}
}

// An incomplete offboarding of an earlier holder of the address is not part of the record of the person who holds it now.
func TestOffboardingCarriesOnlyTheSamePersonsGrants(t *testing.T) {
	_, s, _, _ := scimFixture(t)
	ctx := context.Background()
	record := func(person, connection string, at time.Time) {
		s.saveRecord(ctx, OffboardingRecord{Email: "user02@example.com", Person: person, At: at, Trigger: "scim DELETE",
			Grants: []GrantResult{{Connection: connection}}})
	}
	record("p-earlier", "github", t0)
	record("p-present", "jira", t0.Add(time.Hour))
	record("p-present", "slack", t0.Add(2*time.Hour))
	records, err := s.Records(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if !r.At.Equal(t0.Add(2 * time.Hour)) {
			continue
		}
		var apps []string
		for _, g := range r.Grants {
			apps = append(apps, g.Connection)
		}
		slices.Sort(apps)
		if !slices.Equal(apps, []string{"jira", "slack"}) {
			t.Errorf("the record of the present person names %v", apps)
		}
		return
	}
	t.Fatalf("no record: %+v", records)
}
