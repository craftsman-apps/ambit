package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	k8stesting "k8s.io/client-go/testing"
	crtclient "sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// failOwnerUpdateClient makes owner-record updates fail while fail is true (the SCIM reactivation path must stay refused).
type failOwnerUpdateClient struct {
	crtclient.Client
	fail bool
}

func (f *failOwnerUpdateClient) Update(ctx context.Context, obj crtclient.Object, opts ...crtclient.UpdateOption) error {
	if f.fail && strings.HasPrefix(obj.GetName(), "ambit-key-owner-") {
		return errors.New("forced owner record update failure")
	}
	return f.Client.Update(ctx, obj, opts...)
}

// U10: SCIM offboarding records the person ID and sets released for a new SCIM user with an offboarded address; PATCH
// active=true of the same user keeps the person; PUT with another email keeps today's behaviour.
func TestU10_SCIMOffboardingPersonAndRelease(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	ctx := context.Background()
	s.Keys.PersonKey = testPersonKey
	const email = "user02@example.com"
	oldPerson := mustBind(t, s.Keys, email, signIn1(srcAcme, "idp-account-u10-1"))
	if got := mustBind(t, s.Keys, email, signIn1(srcOther, "idp-account-u10-2")); got != oldPerson {
		t.Fatalf("the second source linked to %q, want %q", got, oldPerson)
	}
	if _, _, err := s.Keys.Create(ctx, Session{Email: email, Person: oldPerson, SignedIn: time.Now().Unix()}, "laptop", ScopeLLM, 90); err != nil {
		t.Fatal(err)
	}
	rec := s.Offboard(ctx, email, "scim DELETE")
	if !rec.CompleteSuccess || rec.Person != oldPerson {
		t.Fatalf("record %+v", rec)
	}
	b, _ := json.Marshal(rec)
	if strings.Contains(string(b), "idp-account-u10-1") {
		t.Fatalf("the offboarding record holds the provider account ID: %s", b)
	}
	if keys, _ := s.Keys.ListAll(ctx); len(keys) != 0 {
		t.Fatalf("keys survived offboarding: %+v", keys)
	}
	// The offboard History event names the person.
	eventDetail := func(action string) string {
		ev, _ := keyChanges(s.Keys)
		for _, e := range ev {
			if e.Action == action {
				return e.Detail
			}
		}
		return ""
	}
	if got := eventDetail("offboard"); got != "person="+oldPerson {
		t.Fatalf("offboard event detail %q, want person=%s", got, oldPerson)
	}
	// A hold opened before the rehire must not refuse the new person's first sign-in.
	if _, _, err := s.Keys.changeOwner(ctx, email, nil, func(o *Owner, _ bool) (bool, error) {
		o.Held = &PersonHeld{Source: srcAcme, Subject: "idp-other-u10", SubjectHash: s.Keys.subjectHash(srcAcme, "idp-other-u10"), At: time.Now().UTC(), Via: ViaOAuth}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Keys.setHeldListed(ctx, email, true); err != nil {
		t.Fatal(err)
	}
	// A new SCIM user for the offboarded address: unblocked, released and no longer held.
	r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, map[string]any{"schemas": []string{scimUserSchema}, "userName": email,
		"active": true, "emails": []any{map[string]any{"value": email, "primary": true}}})
	if r.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	o := ownerOf(t, s.Keys, email)
	if !o.Released || o.Offboarded || o.Person != oldPerson || o.Held != nil || o.Resolving != nil {
		t.Fatalf("owner after create: %+v", o)
	}
	if b, err := s.Keys.blockedEmails(ctx); err != nil || b[email] {
		t.Fatalf("the released address is still blocked: %v %v", b[email], err)
	}
	if got := eventDetail("reactivate"); got != "person="+oldPerson {
		t.Fatalf("reactivate event detail %q, want person=%s", got, oldPerson)
	}
	if blocked(t, s.Keys.Client) != "[]" {
		t.Fatalf("the address is still blocked: %s", blocked(t, s.Keys.Client))
	}
	newPerson := mustBind(t, s.Keys, email, signIn1(srcAcme, "idp-account-u10-1"))
	o = ownerOf(t, s.Keys, email)
	if newPerson == oldPerson || o.Person != newPerson || o.Generation != 2 || o.Released || len(o.Previous) != 1 || o.Previous[0].Person != oldPerson {
		t.Fatalf("owner after release and sign-in: %+v", o)
	}
	if len(o.Identities) != 1 || o.Identities[0].Subject != "idp-account-u10-1" || o.Identities[0].SubjectHash != s.Keys.subjectHash(srcAcme, "idp-account-u10-1") {
		t.Fatalf("new person identities: %+v", o.Identities)
	}
	// M-1: the released bind records the former person's account hashes; the former account on another source is held.
	if len(o.Previous) != 1 || len(o.Previous[0].Accounts) != 2 {
		t.Fatalf("previous accounts: %+v, want the two former account hashes", o.Previous)
	}
	hashes := map[string]bool{}
	for _, a := range o.Previous[0].Accounts {
		hashes[a.SubjectHash] = true
	}
	for _, acct := range []struct{ src, sub string }{{srcAcme, "idp-account-u10-1"}, {srcOther, "idp-account-u10-2"}} {
		if !hashes[s.Keys.subjectHash(acct.src, acct.sub)] {
			t.Errorf("previous accounts lack %s:%s: %+v", acct.src, acct.sub, o.Previous[0].Accounts)
		}
	}
	if _, err := s.Keys.BindPerson(ctx, email, signIn1(srcOther, "idp-account-u10-2"), ViaOAuth); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("a former account on another source linked to the new person: %v", err)
	}
	if keys, _ := s.Keys.ListAll(ctx); len(keys) != 0 {
		t.Fatalf("the new person adopted a key of the former person: %+v", keys)
	}
}

// Opus N-2: a SCIM release (deactivate, then create) ends the capture windows that name the address, as "a new person" does.
func TestU10_SCIMReleaseEndsCaptureWindows(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	ctx := context.Background()
	s.Keys.PersonKey = testPersonKey
	win, _ := captureFixture(t, nil)
	win.Namespace = testNS
	s.Windows = win
	const email = "user08@example.com"
	mustBind(t, s.Keys, email, signIn1(srcAcme, "idp-account-u10-window"))
	id := provision(t, mux, email)
	req := goodRequest()
	req.Scope.People = []string{email}
	w, err := win.Start(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if r := patchActive(t, mux, id, false); r.Code != http.StatusOK {
		t.Fatalf("deactivate: %d %s", r.Code, r.Body)
	}
	if r := scimDo(t, mux, "DELETE", "/scim/v2/Users/"+id, scimToken, nil); r.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", r.Code, r.Body)
	}
	if r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, map[string]any{"schemas": []string{scimUserSchema}, "userName": email,
		"active": true, "emails": []any{map[string]any{"value": email, "primary": true}}}); r.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", r.Code, r.Body)
	}
	st := stateOf(t, win.Client, w.Name)
	if st.State != v1.CaptureStopped || st.Stopped.By != consoleActor || !strings.Contains(st.Stopped.Why, "given to a new person") {
		t.Fatalf("window after the SCIM release: %+v", st)
	}
}

// Opus N-a: EndNaming runs only when the SCIM release actually released the record; a retried PATCH with the release
// flag after a new bind does not end the new holder's capture window.
func TestU10_SCIMReleaseRetryAfterNewBindDoesNotEndNewWindow(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	ctx := context.Background()
	s.Keys.PersonKey = testPersonKey
	win, _ := captureFixture(t, nil)
	win.Namespace = testNS
	s.Windows = win
	const email = "user09@example.com"
	oldPerson := mustBind(t, s.Keys, email, signIn1(srcAcme, "idp-account-u10-retry"))
	r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, map[string]any{"schemas": []string{scimUserSchema}, "userName": email,
		"active": false, "emails": []any{map[string]any{"value": email, "primary": true}}})
	if r.Code != http.StatusCreated {
		t.Fatalf("create inactive: %d %s", r.Code, r.Body)
	}
	var created struct{ ID string }
	if err := json.Unmarshal(r.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("created user: %s (%v)", r.Body, err)
	}
	if r := patchActive(t, mux, created.ID, true); r.Code != http.StatusOK {
		t.Fatalf("activate: %d %s", r.Code, r.Body)
	}
	newPerson := mustBind(t, s.Keys, email, signIn1(srcAcme, "idp-account-u10-retry"))
	if newPerson == oldPerson {
		t.Fatalf("release did not start a new person: %q", newPerson)
	}
	req := goodRequest()
	req.Scope.People = []string{email}
	w, err := win.Start(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate the identity provider retrying the PATCH: the release flag stayed on the stored user after a failed save.
	u, err := s.load(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	u.ReleaseOnActivate = true
	if err := s.save(ctx, u); err != nil {
		t.Fatal(err)
	}
	if r := patchActive(t, mux, created.ID, true); r.Code != http.StatusOK {
		t.Fatalf("retried activate: %d %s", r.Code, r.Body)
	}
	if st := stateOf(t, win.Client, w.Name); st.State != v1.CaptureActive {
		t.Fatalf("the retried release ended the new holder's window: %+v", st)
	}
}

// U10: a new SCIM user created inactive for an offboarded address releases the owner record when it is later activated.
func TestU10_SCIMInactiveNewUserReleasesOnActivate(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	ctx := context.Background()
	s.Keys.PersonKey = testPersonKey
	const email = "user06@example.com"
	oldPerson := mustBind(t, s.Keys, email, signIn1(srcAcme, "idp-account-u10-inactive"))
	if rec := s.Offboard(ctx, email, "scim DELETE"); !rec.CompleteSuccess {
		t.Fatalf("offboard: %+v", rec)
	}
	r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, map[string]any{"schemas": []string{scimUserSchema}, "userName": email,
		"active": false, "emails": []any{map[string]any{"value": email, "primary": true}}})
	if r.Code != http.StatusCreated {
		t.Fatalf("create inactive: %d %s", r.Code, r.Body)
	}
	if strings.Contains(r.Body.String(), "releaseOnActivate") {
		t.Fatalf("the SCIM resource exposes the internal release flag: %s", r.Body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("created user: %s (%v)", r.Body, err)
	}
	if r := patchActive(t, mux, created.ID, true); r.Code != http.StatusOK {
		t.Fatalf("activate: %d %s", r.Code, r.Body)
	}
	o := ownerOf(t, s.Keys, email)
	if !o.Released || o.Offboarded || o.Person != oldPerson {
		t.Fatalf("owner after activating the new user: %+v", o)
	}
	newPerson := mustBind(t, s.Keys, email, signIn1(srcAcme, "idp-account-u10-inactive"))
	if newPerson == oldPerson {
		t.Fatalf("the new SCIM user kept the former person %s", oldPerson)
	}
}

// U10 (L-1): a new SCIM user created inactive for an address that was not offboarded before the request offboards it, and
// activating it releases the owner record so the next sign-in binds a new person.
func TestU10_SCIMInactiveNewUserForBoundAddressReleases(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	ctx := context.Background()
	s.Keys.PersonKey = testPersonKey
	const email = "user07@example.com"
	oldPerson := mustBind(t, s.Keys, email, signIn1(srcAcme, "idp-active-u10"))
	r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, map[string]any{"schemas": []string{scimUserSchema}, "userName": email,
		"active": false, "emails": []any{map[string]any{"value": email, "primary": true}}})
	if r.Code != http.StatusCreated {
		t.Fatalf("create inactive: %d %s", r.Code, r.Body)
	}
	var created struct{ ID string }
	if err := json.Unmarshal(r.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("created user: %s (%v)", r.Body, err)
	}
	if o := ownerOf(t, s.Keys, email); !o.Offboarded {
		t.Fatalf("the inactive create did not offboard the bound address: %+v", o)
	}
	if u, err := s.load(ctx, created.ID); err != nil || !u.ReleaseOnActivate {
		t.Fatalf("inactive create did not set the release flag: %+v %v", u, err)
	}
	if r := patchActive(t, mux, created.ID, true); r.Code != http.StatusOK {
		t.Fatalf("activate: %d %s", r.Code, r.Body)
	}
	o := ownerOf(t, s.Keys, email)
	if !o.Released || o.Offboarded || o.Person != oldPerson {
		t.Fatalf("owner after activating the new user: %+v", o)
	}
	if newPerson := mustBind(t, s.Keys, email, signIn1(srcAcme, "idp-active-u10")); newPerson == oldPerson {
		t.Fatalf("the activated new SCIM user kept the former person %s", oldPerson)
	}
}

// U10 (L-4 follow-up): releasing an address again after a new person has bound and a hold was set does not release the
// new person or clear the hold.
func TestU10_SCIMReleaseRetryAfterNewBindKeepsPerson(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	ctx := context.Background()
	s.Keys.PersonKey = testPersonKey
	const email = "user12@example.com"
	mustBind(t, s.Keys, email, signIn1(srcAcme, "idp-retry-old"))
	if r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, map[string]any{"schemas": []string{scimUserSchema}, "userName": email,
		"active": false, "emails": []any{map[string]any{"value": email, "primary": true}}}); r.Code != http.StatusCreated {
		t.Fatalf("create inactive: %d %s", r.Code, r.Body)
	}
	if err := s.activate(ctx, email, true); err != nil {
		t.Fatalf("first release: %v", err)
	}
	p2 := mustBind(t, s.Keys, email, signIn1(srcAcme, "idp-retry-new"))
	if _, err := s.Keys.BindPerson(ctx, email, signIn1(srcAcme, "idp-retry-other"), ViaOAuth); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("hold on the new person: %v", err)
	}
	if err := s.activate(ctx, email, true); err != nil {
		t.Fatalf("second release: %v", err)
	}
	o := ownerOf(t, s.Keys, email)
	if o.Person != p2 || o.Released || o.Generation != 2 || o.Held == nil || o.Held.Subject != "idp-retry-other" {
		t.Fatalf("a repeated release changed the new person: %+v", o)
	}
	found := false
	for _, e := range heldList(t, s.Keys) {
		if e == email {
			found = true
		}
	}
	if !found {
		t.Fatalf("the repeated release cleared the hold list: %v", heldList(t, s.Keys))
	}
}

// U10 (M-3): a SCIM PUT that renames a new inactive user does not carry ReleaseOnActivate to the new address; the new
// address is not released and its hold stays, and the old address stays offboarded.
func TestU10_SCIMReleaseFlagDoesNotFollowEmailChange(t *testing.T) {
	for _, mode := range []string{"put-active", "put-inactive-then-patch"} {
		t.Run(mode, func(t *testing.T) {
			mux, s, _, c := scimFixture(t)
			ctx := context.Background()
			s.Keys.PersonKey = testPersonKey
			const emailA, emailB = "rename-a@example.com", "rename-b@example.com"
			mustBind(t, s.Keys, emailA, signIn1(srcAcme, "idp-rename-a"))
			if rec := s.Offboard(ctx, emailA, "scim DELETE"); !rec.CompleteSuccess {
				t.Fatalf("offboard A: %+v", rec)
			}
			pB := mustBind(t, s.Keys, emailB, signIn1(srcAcme, "idp-rename-b"))
			if _, err := s.Keys.BindPerson(ctx, emailB, signIn1(srcAcme, "idp-rename-b2"), ViaOAuth); !errors.Is(err, ErrAddressReused) {
				t.Fatalf("hold B: %v", err)
			}
			if o := ownerOf(t, s.Keys, emailB); o.Held == nil {
				t.Fatalf("B is not held: %+v", o)
			}
			foundHeld := false
			for _, e := range heldList(t, s.Keys) {
				if e == emailB {
					foundHeld = true
				}
			}
			if !foundHeld {
				t.Fatalf("the held list lacks B: %v", heldList(t, s.Keys))
			}
			r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, map[string]any{"schemas": []string{scimUserSchema}, "userName": emailA,
				"active": false, "emails": []any{map[string]any{"value": emailA, "primary": true}}})
			if r.Code != http.StatusCreated {
				t.Fatalf("create inactive A: %d %s", r.Code, r.Body)
			}
			var created struct{ ID string }
			if err := json.Unmarshal(r.Body.Bytes(), &created); err != nil || created.ID == "" {
				t.Fatalf("created user: %s (%v)", r.Body, err)
			}
			put := map[string]any{"userName": emailB, "emails": []any{map[string]any{"value": emailB, "primary": true}}}
			if mode == "put-active" {
				put["active"] = true
			}
			if r := scimDo(t, mux, "PUT", "/scim/v2/Users/"+created.ID, scimToken, put); r.Code != http.StatusOK {
				t.Fatalf("PUT rename: %d %s", r.Code, r.Body)
			}
			if mode != "put-active" {
				if r := patchActive(t, mux, created.ID, true); r.Code != http.StatusOK {
					t.Fatalf("PATCH active=true: %d %s", r.Code, r.Body)
				}
			}
			oB := ownerOf(t, s.Keys, emailB)
			if oB.Released || oB.Held == nil || oB.Person != pB {
				t.Fatalf("renamed user changed B: %+v", oB)
			}
			foundHeld = false
			for _, e := range heldList(t, s.Keys) {
				if e == emailB {
					foundHeld = true
				}
			}
			if !foundHeld {
				t.Fatalf("the hold on B was cleared: %v", heldList(t, s.Keys))
			}
			oA := ownerOf(t, s.Keys, emailA)
			if !oA.Offboarded {
				t.Fatalf("A lost its offboarded state: %+v", oA)
			}
			if !strings.Contains(blocked(t, c), emailA) {
				t.Fatalf("A is no longer blocked: %s", blocked(t, c))
			}
			if u, err := s.load(ctx, created.ID); err != nil || u.ReleaseOnActivate {
				t.Fatalf("the release flag survived the rename: %+v %v", u, err)
			}
		})
	}
}

// U10 (L-4): a failing owner-record write keeps the gateway block and the held list: the address stays refused.
func TestU10_SCIMActivationFailsClosedOnOwnerWrite(t *testing.T) {
	t.Run("reactivate", func(t *testing.T) {
		mux, s, _, c := scimFixture(t)
		s.Keys.PersonKey = testPersonKey
		const email = "user10@example.com"
		id := provision(t, mux, email)
		mustBind(t, s.Keys, email, signIn1(srcAcme, "idp-activate-u10"))
		if r := patchActive(t, mux, id, false); r.Code != http.StatusOK {
			t.Fatalf("deactivate: %d %s", r.Code, r.Body)
		}
		failing := &failOwnerUpdateClient{Client: s.Keys.Client, fail: true}
		s.Keys.Client = failing
		if r := patchActive(t, mux, id, true); r.Code != http.StatusServiceUnavailable {
			t.Fatalf("activate with failing owner write: %d %s, want 503", r.Code, r.Body)
		}
		if !strings.Contains(blocked(t, c), email) {
			t.Fatalf("the address is not blocked after the failed reactivation: %s", blocked(t, c))
		}
		if o := ownerOf(t, s.Keys, email); !o.Offboarded {
			t.Fatalf("the owner record changed despite the failed write: %+v", o)
		}
	})
	t.Run("reactivate-for-new-user", func(t *testing.T) {
		mux, s, _, c := scimFixture(t)
		s.Keys.PersonKey = testPersonKey
		const email = "user11@example.com"
		mustBind(t, s.Keys, email, signIn1(srcAcme, "idp-activate-u10-new"))
		if rec := s.Offboard(context.Background(), email, "scim DELETE"); !rec.CompleteSuccess {
			t.Fatalf("offboard: %+v", rec)
		}
		s.Keys.Client = &failOwnerUpdateClient{Client: s.Keys.Client, fail: true}
		r := scimDo(t, mux, "POST", "/scim/v2/Users", scimToken, map[string]any{"schemas": []string{scimUserSchema}, "userName": email,
			"active": true, "emails": []any{map[string]any{"value": email, "primary": true}}})
		if r.Code != http.StatusServiceUnavailable {
			t.Fatalf("create active with failing owner write: %d %s, want 503", r.Code, r.Body)
		}
		if !strings.Contains(blocked(t, c), email) {
			t.Fatalf("the address is not blocked after the failed release: %s", blocked(t, c))
		}
		if o := ownerOf(t, s.Keys, email); !o.Offboarded || o.Released {
			t.Fatalf("the owner record changed despite the failed write: %+v", o)
		}
	})
}

func TestU10_SCIMPatchActiveKeepsThePerson(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	s.Keys.PersonKey = testPersonKey
	id := provision(t, mux, "user03@example.com")
	p := mustBind(t, s.Keys, "user03@example.com", signIn1(srcAcme, "idp-account-u10-2"))
	if r := patchActive(t, mux, id, false); r.Code != http.StatusOK {
		t.Fatalf("deactivate: %d %s", r.Code, r.Body)
	}
	if r := patchActive(t, mux, id, true); r.Code != http.StatusOK {
		t.Fatalf("reactivate: %d %s", r.Code, r.Body)
	}
	o := ownerOf(t, s.Keys, "user03@example.com")
	if o.Person != p || o.Released || o.Offboarded {
		t.Fatalf("owner after PATCH active=true: %+v", o)
	}
	if got := mustBind(t, s.Keys, "user03@example.com", signIn1(srcAcme, "idp-account-u10-2")); got != p {
		t.Fatalf("PATCH active=true changed the person: %q, want %q", got, p)
	}
	ev, _ := keyChanges(s.Keys)
	found := false
	for _, e := range ev {
		if e.Action == "reactivate" && e.Detail == "person="+p {
			found = true
		}
	}
	if !found {
		t.Fatalf("reactivate event does not name the person %s: %+v", p, ev)
	}
}

func TestU10_SCIMPutWithAnotherEmailKeepsTodaysBehaviour(t *testing.T) {
	mux, s, _, _ := scimFixture(t)
	ctx := context.Background()
	s.Keys.PersonKey = testPersonKey
	const oldEmail, newEmail = "user04@example.com", "user05@example.com"
	id := provision(t, mux, oldEmail)
	p := mustBind(t, s.Keys, oldEmail, signIn1(srcAcme, "idp-account-u10-3"))
	if _, _, err := s.Keys.Create(ctx, Session{Email: oldEmail, Person: p, SignedIn: time.Now().Unix()}, "laptop", ScopeLLM, 90); err != nil {
		t.Fatal(err)
	}
	r := scimDo(t, mux, "PUT", "/scim/v2/Users/"+id, scimToken, map[string]any{"userName": newEmail, "active": true,
		"emails": []any{map[string]any{"value": newEmail, "primary": true}}})
	if r.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", r.Code, r.Body)
	}
	keys, _ := s.Keys.List(ctx, oldEmail)
	if len(keys) != 0 {
		t.Fatalf("keys of the old email survived the email change: %+v", keys)
	}
	if ps, _ := s.Keys.PeopleAt(ctx, newEmail); len(ps) != 0 {
		t.Fatalf("the person ID moved to the new email: %+v", ps)
	}
	if ps, _ := s.Keys.PeopleAt(ctx, oldEmail); len(ps) != 1 || ps[0].Person != p {
		t.Fatalf("the old email lost its person: %+v", ps)
	}
}

// peopleEraseFixture is an address with two persons (old, then new) and a capture erasure over a fake store and keys.
type peopleEraseFixture struct {
	e                  *CaptureErase
	st                 *eraseStore
	keys               *CaptureKeys
	kube               *kubefake.Clientset
	ks                 *KeyService
	clk                *syncClock
	email, old, new    string
	t1, t2             time.Time
	oldKey, newAccount string
}

func newPeopleEraseFixture(t *testing.T, two bool) *peopleEraseFixture {
	t.Helper()
	keys, kube := newKeys()
	ctx := context.Background()
	if err := keys.Provision(ctx, "cw-a"); err != nil {
		t.Fatal(err)
	}
	ks, clk := personSvc(t)
	const email = "dev.042@corp.example"
	clk.Set(t0)
	old := mustBind(t, ks, email, signIn1(srcAcme, "idp-old"))
	f := &peopleEraseFixture{keys: keys, kube: kube, ks: ks, clk: clk, email: email, old: old, oldKey: "idp-old"}
	if two {
		// Release the address as SCIM create does, advance the clock, and bind the new person.
		if _, _, err := ks.changeOwner(ctx, email, nil, func(o *Owner, _ bool) (bool, error) { o.Released = true; return true, nil }); err != nil {
			t.Fatal(err)
		}
		f.t1 = t0.Add(24 * time.Hour)
		clk.Set(f.t1)
		f.new = mustBind(t, ks, email, signIn1(srcAcme, "idp-new"))
		f.newAccount = "idp-new"
		f.t2 = f.t1.Add(time.Hour)
	} else {
		f.new = old
		f.newAccount = "idp-old"
		f.t2 = t0.Add(time.Hour)
	}
	clk.Set(f.t2)
	st := &eraseStore{memStore: &memStore{rows: map[string]uint64{}}, bySubject: map[string]uint64{}, steps: map[string]uint64{}, stepsSubjects: map[string][]ErasedSubject{}}
	hash, _ := keys.SubjectHash(ctx, email)
	st.bySubject[hash] = 3
	st.steps[email] = 2
	f.st, f.e = st, &CaptureErase{Keys: keys, Store: st, People: ks, Now: clk.Now}
	return f
}

func lastScope(t *testing.T, st *eraseStore) EraseScope {
	t.Helper()
	if len(st.eraseIdentities) == 0 {
		t.Fatal("EraseSteps was not called")
	}
	id := st.eraseIdentities[len(st.eraseIdentities)-1]
	if id.Scope == nil {
		t.Fatalf("EraseSteps got no person scope: %+v", id)
	}
	return *id.Scope
}

// U13: an address with two persons needs a person choice; an address with one person leaves the admin nothing to choose.
func TestU13_EraseNeedsAPersonWhenAddressHadMoreThanOne(t *testing.T) {
	f := newPeopleEraseFixture(t, true)
	_, err := f.e.Erase(context.Background(), "admin@corp.example", f.email, "", "Case 1")
	var in *CaptureInputError
	if !errors.As(err, &in) || in.Msg != "This address belonged to more than one person. Choose the current or the former person." {
		t.Fatalf("err = %v, want the person choice input error", err)
	}
	if len(f.st.order) != 0 || len(f.st.proofs) != 0 {
		t.Fatalf("something happened before the input error: %v %+v", f.st.order, f.st.proofs)
	}
	// an unknown person is refused with an input error too
	if _, err := f.e.Erase(context.Background(), "admin@corp.example", f.email, "p-cccccccccccccccccccccccc", "Case 1"); !errors.As(err, &in) || in.Msg == "" {
		t.Fatalf("unknown person: %v", err)
	}
	if len(f.st.order) != 0 {
		t.Fatalf("unknown person: %v", f.st.order)
	}
}

// U13: erasing the former person deletes only its period and subjects; the current person's rows stay; the statements
// carry the period and the person ID; the captured content of the address is erased and not captured again.
func TestU13_EraseFormerPersonOnlyItsPeriod(t *testing.T) {
	f := newPeopleEraseFixture(t, true)
	res, err := f.e.Erase(context.Background(), "admin@corp.example", f.email, f.old, "Case 1")
	if err != nil {
		t.Fatal(err)
	}
	sc := lastScope(t, f.st)
	if !sc.Multi || sc.Person != f.old || !sc.From.IsZero() || !sc.To.Equal(f.t1) || len(sc.Subjects) != 0 {
		t.Fatalf("scope: %+v, want former person %s period zero..%v and no subjects", sc, f.old, f.t1)
	}
	joined := strings.Join(res.Statements, "\n")
	for _, want := range []string{
		"LogAttributes['ambit.person'] = '" + f.old + "'",
		"lowerUTF8(LogAttributes['jwt.email']) = lowerUTF8('" + f.email + "')",
		"Timestamp < " + stepsNanoTimeSQL(f.t1),
		"-- The day of a change is erased for both persons",
		"day <= toDate('" + f.t1.UTC().Format("2006-01-02") + "')",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("statements lack %q:\n%s", want, joined)
		}
	}
	for _, notWant := range []string{"Timestamp >= ", "day >= ", "jwt.sub IN"} {
		if strings.Contains(joined, notWant) {
			t.Errorf("statements hold %q for the first person:\n%s", notWant, joined)
		}
	}
	o := ownerOf(t, f.ks, f.email)
	if len(o.Identities) != 1 || o.Identities[0].Subject != "idp-new" || o.Identities[0].SubjectHash == "" {
		t.Fatalf("erasing the former person changed the current person's identities: %+v", o.Identities)
	}
	last := f.st.proofs[len(f.st.proofs)-1]
	if last.Action != ProofErased || last.Detail != EraseKeptHashDetail || !strings.Contains(last.Detail, "one-way hash") {
		t.Fatalf("proof: %+v", last)
	}
	// Captured content is keyed by the address hash: erasing either person erases it and marks the address as never captured again.
	hash, _ := f.keys.SubjectHash(context.Background(), f.email)
	if f.st.bySubject[hash] != 0 || res.CaptureRows != 3 {
		t.Fatalf("captured content of the address not erased: rows %d, res %+v", f.st.bySubject[hash], res)
	}
	if !erasedMark(f.keys, hash) {
		t.Fatal("the address was not marked as never captured again")
	}
	// The Sessions copy keeps the other person's rows: the mark carries this person's period (and the copied statement has no
	// no-email subject branch).
	marks, _ := f.keys.ErasedMarkScopes(context.Background())
	if ps := marks[hash]; len(ps) != 1 || !ps[0].From.IsZero() || !ps[0].To.Equal(f.t1) {
		t.Fatalf("erased mark periods: %+v, want zero..%v", ps, f.t1)
	}
	if strings.Contains(joined, "email = '' AND subject IN") {
		t.Errorf("the multi-person usage summary statement has the no-email subject branch:\n%s", joined)
	}
}

// U13: erasing the current person clears subject in every identity and keeps subjectHash; the same account can sign in
// again, while another account is held; the statements carry the period, the person ID and S; the proof names the kept hash.
func TestU13_EraseCurrentPersonClearsSubjectKeepsHash(t *testing.T) {
	f := newPeopleEraseFixture(t, true)
	res, err := f.e.Erase(context.Background(), "admin@corp.example", f.email, f.new, "Case 2")
	if err != nil {
		t.Fatal(err)
	}
	sc := lastScope(t, f.st)
	if !sc.Multi || sc.Person != f.new || !sc.From.Equal(f.t1) || !sc.To.Equal(f.t2) || len(sc.Subjects) != 1 || sc.Subjects[0] != "idp-new" {
		t.Fatalf("scope: %+v, want current person %s period %v..%v and S idp-new", sc, f.new, f.t1, f.t2)
	}
	joined := strings.Join(res.Statements, "\n")
	for _, want := range []string{
		"LogAttributes['ambit.person'] = '" + f.new + "'",
		"lowerUTF8(LogAttributes['jwt.email']) = lowerUTF8('" + f.email + "')",
		"LogAttributes['jwt.sub'] IN ('idp-new')",
		"Timestamp >= " + stepsNanoTimeSQL(f.t1),
		"Timestamp < " + stepsNanoTimeSQL(f.t2),
		"-- The day of a change is erased for both persons",
		"day >= toDate('" + f.t1.UTC().Format("2006-01-02") + "')",
		"day <= toDate('" + f.t2.UTC().Format("2006-01-02") + "')",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("statements lack %q:\n%s", want, joined)
		}
	}
	o := ownerOf(t, f.ks, f.email)
	if len(o.Identities) != 1 || o.Identities[0].Subject != "" || o.Identities[0].SubjectHash != f.ks.subjectHash(srcAcme, "idp-new") {
		t.Fatalf("identities after erasing the current person: %+v (want subject cleared, subjectHash kept)", o.Identities)
	}
	last := f.st.proofs[len(f.st.proofs)-1]
	if last.Action != ProofErased || last.Detail != EraseKeptHashDetail {
		t.Fatalf("proof: %+v", last)
	}
	// Reuse detection still works with only the hash: the same account signs in, another account is held.
	if got := mustBind(t, f.ks, f.email, signIn1(srcAcme, "idp-new")); got != f.new {
		t.Fatalf("the same account after erase bound person %q, want %q", got, f.new)
	}
	if _, err := f.ks.BindPerson(context.Background(), f.email, signIn1(srcAcme, "idp-other"), ViaConsole); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("another account after erase: %v, want ErrAddressReused", err)
	}
	if o := ownerOf(t, f.ks, f.email); o.Held == nil || o.Held.SubjectHash != f.ks.subjectHash(srcAcme, "idp-other") {
		t.Fatalf("the other account was not held: %+v", o.Held)
	}
	hash, _ := f.keys.SubjectHash(context.Background(), f.email)
	if f.st.bySubject[hash] != 0 || res.CaptureRows != 3 || !erasedMark(f.keys, hash) {
		t.Fatalf("captured content/erased mark: rows %d, res %+v", f.st.bySubject[hash], res)
	}
	if len(f.st.tombstoneRowSubjects) == 0 {
		t.Fatal("the raw subject S was not tombstoned")
	}
	marks, _ := f.keys.ErasedMarkScopes(context.Background())
	if ps := marks[hash]; len(ps) != 1 || !ps[0].From.Equal(f.t1) || !ps[0].To.Equal(f.t2) {
		t.Fatalf("erased mark periods: %+v, want %v..%v", ps, f.t1, f.t2)
	}
	if f.st.tombstoneScope == nil || !f.st.tombstoneScope.From.Equal(f.t1) || !f.st.tombstoneScope.To.Equal(f.t2) {
		t.Fatalf("tombstone scope: %+v, want %v..%v", f.st.tombstoneScope, f.t1, f.t2)
	}
	if strings.Contains(joined, "email = '' AND subject IN") {
		t.Errorf("the multi-person usage summary statement has the no-email subject branch:\n%s", joined)
	}
}

// U13: a failed proof write leaves the raw subjects in the record so asking again prints the same statements with S.
func TestU13_FailedProofKeepsSubjectsForRetry(t *testing.T) {
	f := newPeopleEraseFixture(t, true)
	f.st.failInsert = ProofErased
	if _, err := f.e.Erase(context.Background(), "admin@corp.example", f.email, f.new, "Case 2"); err == nil {
		t.Fatal("the erasure succeeded without its erased record")
	}
	o := ownerOf(t, f.ks, f.email)
	if len(o.Identities) != 1 || o.Identities[0].Subject != "idp-new" {
		t.Fatalf("the failed proof lost the raw subject: %+v", o.Identities)
	}
	hash, _ := f.keys.SubjectHash(context.Background(), f.email)
	metas, _ := f.keys.ErasingNoteMeta(context.Background())
	if metas[hash].Person != f.new || !metas[hash].Scoped || !metas[hash].Period.From.Equal(f.t1) || !metas[hash].Period.To.Equal(f.t2) {
		t.Fatalf("unfinished note meta %+v, want person %s period %v..%v", metas[hash], f.new, f.t1, f.t2)
	}
	res, err := f.e.Erase(context.Background(), "admin@corp.example", f.email, f.new, "Case 2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(res.Statements, "\n"), "LogAttributes['jwt.sub'] IN ('idp-new')") {
		t.Fatalf("retry statements lost S:\n%s", strings.Join(res.Statements, "\n"))
	}
	o = ownerOf(t, f.ks, f.email)
	if len(o.Identities) != 1 || o.Identities[0].Subject != "" || o.Identities[0].SubjectHash == "" {
		t.Fatalf("identities after the retry: %+v", o.Identities)
	}
}

// U13: a restart that finishes an unfinished erasure writes the scoped mark from the note, and leaves the raw subjects in
// the record for a new erasure that does the Sessions rows and statements.
func TestU13_ResumeKeepsPeriodAndSubjects(t *testing.T) {
	f := newPeopleEraseFixture(t, true)
	ctx := context.Background()
	hash, _ := f.keys.SubjectHash(ctx, f.email)
	if _, err := f.keys.ReplaceErasingForScope(ctx, hash, "e1", f.new, erasePeriod{From: f.t1, To: f.t2}, true); err != nil {
		t.Fatal(err)
	}
	if err := f.e.record(ctx, CaptureProof{Time: f.t2, Action: ProofEraseStarted, Actor: "admin@corp.example", SubjectHash: hash, Reason: "Case 2", EraseID: "e1"}); err != nil {
		t.Fatal(err)
	}
	if n, err := f.e.Resume(ctx); err != nil || n != 1 {
		t.Fatalf("Resume: %d %v", n, err)
	}
	marks, _ := f.keys.ErasedMarkScopes(ctx)
	if ps := marks[hash]; len(ps) != 1 || !ps[0].From.Equal(f.t1) || !ps[0].To.Equal(f.t2) {
		t.Fatalf("mark periods after Resume: %+v, want %v..%v", ps, f.t1, f.t2)
	}
	if notes, _ := f.keys.ErasingNotes(ctx); len(notes) != 0 {
		t.Fatalf("notes after Resume: %v", notes)
	}
	o := ownerOf(t, f.ks, f.email)
	if len(o.Identities) != 1 || o.Identities[0].Subject != "idp-new" {
		t.Fatalf("Resume of an unfinished erasure lost S: %+v", o.Identities)
	}
}

// U13: a restart after the erased record was written clears the raw subjects the pending clear missed.
func TestU13_ResumeFinishesClearingSubjects(t *testing.T) {
	f := newPeopleEraseFixture(t, true)
	ctx := context.Background()
	hash, _ := f.keys.SubjectHash(ctx, f.email)
	if _, err := f.keys.ReplaceErasingForScope(ctx, hash, "e1", f.new, erasePeriod{From: f.t1, To: f.t2}, true); err != nil {
		t.Fatal(err)
	}
	if err := f.keys.MarkErasedPeriod(ctx, hash, f.t1, f.t2); err != nil {
		t.Fatal(err)
	}
	for _, p := range []CaptureProof{
		{Time: f.t2, Action: ProofEraseStarted, Actor: "admin@corp.example", SubjectHash: hash, Reason: "Case 2", EraseID: "e1"},
		{Time: f.t2, Action: ProofErased, Actor: "admin@corp.example", SubjectHash: hash, Reason: "Case 2", Detail: EraseKeptHashDetail, EraseID: "e1"},
	} {
		if err := f.e.record(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := f.e.Resume(ctx); err != nil || n != 0 {
		t.Fatalf("Resume: %d %v", n, err)
	}
	o := ownerOf(t, f.ks, f.email)
	if len(o.Identities) != 1 || o.Identities[0].Subject != "" || o.Identities[0].SubjectHash == "" {
		t.Fatalf("identities after Resume: %+v", o.Identities)
	}
	if notes, _ := f.keys.ErasingNotes(ctx); len(notes) != 0 {
		t.Fatalf("notes after Resume: %v", notes)
	}
}

// U13 (M-2): a capture-only recovery proof keeps the raw subjects even when ClearErasing fails and Resume runs again; the
// note is removed on the second run.
func TestU13_ResumeCaptureOnlyKeepsSubjectsAfterClearFailure(t *testing.T) {
	f := newPeopleEraseFixture(t, true)
	ctx := context.Background()
	hash, _ := f.keys.SubjectHash(ctx, f.email)
	if _, err := f.keys.ReplaceErasingForScope(ctx, hash, "e1", f.new, erasePeriod{From: f.t1, To: f.t2}, true); err != nil {
		t.Fatal(err)
	}
	if err := f.keys.MarkErasedPeriod(ctx, hash, f.t1, f.t2); err != nil {
		t.Fatal(err)
	}
	if err := f.e.record(ctx, CaptureProof{Time: f.t2, Action: ProofEraseStarted, Actor: "admin@corp.example", SubjectHash: hash, Reason: "Case 2", EraseID: "e1"}); err != nil {
		t.Fatal(err)
	}
	failed := false
	f.kube.PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, k8sruntime.Object, error) {
		if !failed {
			failed = true
			return true, nil, errors.New("forced configmap update failure")
		}
		return false, nil, nil
	})
	if _, err := f.e.Resume(ctx); err == nil {
		t.Fatal("the first Resume succeeded despite the forced ClearErasing failure")
	}
	if notes, _ := f.keys.ErasingNotes(ctx); len(notes) != 1 {
		t.Fatalf("the note was lost after the failed ClearErasing: %v", notes)
	}
	o := ownerOf(t, f.ks, f.email)
	if len(o.Identities) != 1 || o.Identities[0].Subject != "idp-new" {
		t.Fatalf("the failed capture-only Resume cleared S: %+v", o.Identities)
	}
	if _, err := f.e.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	if notes, _ := f.keys.ErasingNotes(ctx); len(notes) != 0 {
		t.Fatalf("notes after the second Resume: %v", notes)
	}
	o = ownerOf(t, f.ks, f.email)
	if len(o.Identities) != 1 || o.Identities[0].Subject != "idp-new" {
		t.Fatalf("the second Resume cleared S after a ResumedDetail proof: %+v", o.Identities)
	}
}

// U13 (L-3): erasing a former person clears the held dialog's raw account ID when the hold is that person's account, and
// the view shows "an earlier account".
func TestU13_EraseFormerPersonClearsHeldSubject(t *testing.T) {
	keys, _ := newKeys()
	ctx := context.Background()
	if err := keys.Provision(ctx, "cw-a"); err != nil {
		t.Fatal(err)
	}
	ks, clk := personSvc(t)
	const email = "held-erase@example.com"
	clk.Set(t0)
	old := mustBind(t, ks, email, signIn1(srcAcme, "old-primary"))
	mustBind(t, ks, email, signIn1(srcOther, "old-held"))
	if _, _, err := ks.changeOwner(ctx, email, nil, func(o *Owner, _ bool) (bool, error) { o.Released = true; return true, nil }); err != nil {
		t.Fatal(err)
	}
	t1 := t0.Add(24 * time.Hour)
	clk.Set(t1)
	newPerson := mustBind(t, ks, email, signIn1(srcAcme, "new-primary"))
	if _, err := ks.BindPerson(ctx, email, signIn1(srcOther, "old-held"), ViaOAuth); !errors.Is(err, ErrAddressReused) {
		t.Fatalf("former account was not held: %v", err)
	}
	if o := ownerOf(t, ks, email); o.Held == nil || o.Held.Subject != "old-held" {
		t.Fatalf("hold before erase: %+v", o.Held)
	}
	t2 := t1.Add(time.Hour)
	clk.Set(t2)
	st := &eraseStore{memStore: &memStore{rows: map[string]uint64{}}, bySubject: map[string]uint64{}, steps: map[string]uint64{}, stepsSubjects: map[string][]ErasedSubject{}}
	hash, _ := keys.SubjectHash(ctx, email)
	st.bySubject[hash] = 1
	e := &CaptureErase{Keys: keys, Store: st, People: ks, Now: clk.Now}
	if _, err := e.Erase(ctx, "admin@corp.example", email, old, "Case 5"); err != nil {
		t.Fatal(err)
	}
	o := ownerOf(t, ks, email)
	if o.Person != newPerson || o.Held == nil || o.Held.Subject != "" || o.Held.SubjectHash != ks.subjectHash(srcOther, "old-held") {
		t.Fatalf("after erasing the former person: person %s held %+v", o.Person, o.Held)
	}
	if len(o.Identities) != 1 || o.Identities[0].Subject != "new-primary" {
		t.Fatalf("erasing the former person changed the current identities: %+v", o.Identities)
	}
	scheme := k8sruntime.NewScheme()
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	rules := clientfake.NewClientBuilder().WithScheme(scheme).Build()
	p := &People{Keys: ks, Client: rules, Namespace: ks.Namespace}
	v, err := p.view(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if v.Subject != earlierAccount || v.KnownSubject != earlierAccount || !v.FormerPerson {
		t.Fatalf("held view: %+v, want earlierAccount for subject and knownSubject, FormerPerson", v)
	}
}

// U13: a person bound to the address while the receiver was stopping makes the erasure ask again before any Sessions row
// is deleted with the old (one-person) scope.
func TestU13_EraseAbortsWhenPersonChanges(t *testing.T) {
	f := newPeopleEraseFixture(t, false)
	ctx := context.Background()
	f.st.onErase = func() {
		f.clk.Set(f.t2)
		if _, _, err := f.ks.changeOwner(ctx, f.email, nil, func(o *Owner, _ bool) (bool, error) { o.Released = true; return true, nil }); err != nil {
			t.Error(err)
			return
		}
		if _, err := f.ks.BindPerson(ctx, f.email, signIn1(srcAcme, "idp-second"), ViaOAuth); err != nil {
			t.Error(err)
		}
	}
	_, err := f.e.Erase(ctx, "admin@corp.example", f.email, f.old, "Case 3")
	if err == nil || !strings.Contains(err.Error(), "changed while the erasure ran") {
		t.Fatalf("err = %v, want the person-record change error", err)
	}
	if len(f.st.eraseIdentities) != 0 {
		t.Fatalf("EraseSteps ran after the person record changed: %+v", f.st.eraseIdentities)
	}
}

// U13: one person on the address is as today (no choice), plus subject IN S and the person ID in the statements.
func TestU13_EraseOnePersonAsToday(t *testing.T) {
	f := newPeopleEraseFixture(t, false)
	res, err := f.e.Erase(context.Background(), "admin@corp.example", f.email, "", "Case 3")
	if err != nil {
		t.Fatal(err)
	}
	sc := lastScope(t, f.st)
	if sc.Multi || sc.Person != f.old || len(sc.Subjects) != 1 || sc.Subjects[0] != "idp-old" {
		t.Fatalf("scope: %+v", sc)
	}
	joined := strings.Join(res.Statements, "\n")
	for _, want := range []string{"LogAttributes['ambit.person'] = '" + f.old + "'", "lowerUTF8(LogAttributes['jwt.email']) = lowerUTF8('" + f.email + "')", "LogAttributes['jwt.sub'] IN ('idp-old')"} {
		if !strings.Contains(joined, want) {
			t.Errorf("statements lack %q:\n%s", want, joined)
		}
	}
	for _, notWant := range []string{"Timestamp >= ", "Timestamp < ", "day of a change"} {
		if strings.Contains(joined, notWant) {
			t.Errorf("single-person statements hold %q:\n%s", notWant, joined)
		}
	}
	o := ownerOf(t, f.ks, f.email)
	if len(o.Identities) != 1 || o.Identities[0].Subject != "" || o.Identities[0].SubjectHash == "" {
		t.Fatalf("single-person erase did not clear subject while keeping the hash: %+v", o.Identities)
	}
	if last := f.st.proofs[len(f.st.proofs)-1]; last.Action != ProofErased || last.Detail != EraseKeptHashDetail {
		t.Fatalf("proof: %+v", last)
	}
	hash, _ := f.keys.SubjectHash(context.Background(), f.email)
	marks, _ := f.keys.ErasedMarkScopes(context.Background())
	if ps := marks[hash]; len(ps) != 1 || !ps[0].From.IsZero() || !ps[0].To.Equal(f.t2) {
		t.Fatalf("single-person mark periods: %+v, want zero..%v", ps, f.t2)
	}
	if f.st.tombstoneScope == nil || !f.st.tombstoneScope.From.IsZero() || !f.st.tombstoneScope.To.Equal(f.t2) {
		t.Fatalf("single-person tombstone scope: %+v, want zero..%v", f.st.tombstoneScope, f.t2)
	}
}

// U14: the Audit API call gets Person and the filter person; the choice is built only for an address with more than one
// person and never carries a raw account ID; calls.csv has person last.
func TestU14_AuditPersonFilterAndExport(t *testing.T) {
	const p = "p-aaaaaaaaaaaaaaaaaaaaaaaa"
	f, _, err := callFilter(url.Values{"person": {p}})
	if err != nil || f.Person != p {
		t.Fatalf("person filter: %+v %v", f, err)
	}
	if _, _, err := callFilter(url.Values{"person": {"not-a-person"}}); err == nil {
		t.Fatal("an invalid person filter was accepted")
	}
	if _, _, err := callFilter(url.Values{"person": {"ambit_" + strings.Repeat("Q", 43)}}); !errors.Is(err, errKeyValue) {
		t.Fatalf("a key-shaped person filter: %v", err)
	}
	for _, want := range []string{"{person:String}", "LogAttributes['ambit.person'] = {person:String}"} {
		if !strings.Contains(callsWhere, want) {
			t.Errorf("callsWhere lacks %q", want)
		}
	}
	if !strings.Contains(callsSQL, "LogAttributes['ambit.person']") || !strings.Contains(evidenceCallsColumns, "LogAttributes['ambit.person']") {
		t.Fatal("callsSQL or evidenceCallsColumns does not read ambit.person")
	}
	b, _ := json.Marshal(Call{Person: p})
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil || m["person"] != p {
		t.Fatalf("Call JSON: %s (%v)", b, err)
	}
	// Calls with a person hide the raw token subject; a call without one (another issuer, before 0.9.0) keeps it.
	keyCall := Call{Identity: "key", Person: p, Subject: "idp-account-id-raw-key"}
	oauthCall := Call{Identity: "jwt", Person: p, Subject: "idp-account-id-raw-oauth"}
	otherIssuer := Call{Identity: "jwt", Subject: "other-issuer-subject"}
	keyCall.maskSubject()
	oauthCall.maskSubject()
	otherIssuer.maskSubject()
	if keyCall.Subject != "" || oauthCall.Subject != "" || otherIssuer.Subject != "other-issuer-subject" {
		t.Fatalf("maskSubject: key %+v oauth %+v other %+v", keyCall, oauthCall, otherIssuer)
	}
	if b, _ := json.Marshal(oauthCall); strings.Contains(string(b), "idp-account-id-raw-oauth") || !strings.Contains(string(b), `"subject":""`) {
		t.Fatalf("Call JSON still carries the raw subject: %s", b)
	}
	if callsHeader[len(callsHeader)-1] != "person" {
		t.Fatalf("calls.csv last column is %q, want person", callsHeader[len(callsHeader)-1])
	}
	// The current/former choice: only for more than one person; no raw account ID and no subject in the answer.
	one := []PersonAt{{Person: p, Current: true, Subjects: []string{"idp-account-id-raw-secret"}}}
	if got := auditPeopleView(one); len(got) != 0 {
		t.Fatalf("one person offered a choice: %+v", got)
	}
	t1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	two := []PersonAt{
		{Person: "p-bbbbbbbbbbbbbbbbbbbbbbbb", Until: t1, Subjects: nil},
		{Person: p, Since: t1, Current: true, Subjects: []string{"idp-account-id-raw-secret"}},
	}
	got := auditPeopleView(two)
	if len(got) != 2 || got[0].Person != two[0].Person || got[0].Current || got[0].Until != t1.UTC().Format(time.RFC3339) ||
		got[1].Person != p || !got[1].Current || got[1].Since != t1.UTC().Format(time.RFC3339) {
		t.Fatalf("audit people view: %+v", got)
	}
	jb, _ := json.Marshal(got)
	if strings.Contains(string(jb), "idp-account-id-raw-secret") || strings.Contains(string(jb), "subject") {
		t.Fatalf("the Audit people answer holds a raw account ID: %s", jb)
	}
	// The HTTP handler refuses an invalid person filter before it reaches the store.
	a := OpenAudit(ClickHouse{Addr: "127.0.0.1:1", Password: "x"})
	mux := http.NewServeMux()
	a.register(mux, func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h(w, r, Session{Email: "user10@example.com", Role: RoleAdmin})
		}
	})
	for _, u := range []string{"/api/audit?person=bad", "/api/audit?person=ambit_" + strings.Repeat("Q", 43)} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", u, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", u, rec.Code, rec.Body.String())
		}
	}
	// A valid person filter reaches the store (which is not reachable here: 502, not 400).
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/audit?person="+p, nil))
	if rec.Code != http.StatusBadGateway {
		t.Errorf("valid person filter did not reach the store: %d %s", rec.Code, rec.Body.String())
	}
}

func erasedMark(k *CaptureKeys, hash string) bool {
	r := &capture.ConfigMapKeys{Client: k.Kube, Namespace: testNS}
	r.Load(canceled())
	return r.Erased(hash)
}
