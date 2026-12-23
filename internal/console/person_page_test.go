package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/controller"
	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/grpc"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const nextPerson = "p-abcdefghijklmnopqrstuvwx"

// signedIn gives the reader's record the groups of a sign-in, as the console does.
func (f *viewsFixture) signedIn(t *testing.T, email string, groups ...string) {
	t.Helper()
	if err := f.keys.Refresh(context.Background(), Session{Email: email, Person: f.person[email], Groups: groups, SignedIn: t0.Unix() + 60}); err != nil {
		t.Fatal(err)
	}
}

// personPage asks for the page of a person ID, as the admin.
func (f *viewsFixture) personPage(t *testing.T, id string) (int, PersonPage, string) {
	t.Helper()
	r := do(t, f.h, "GET", "/api/people/"+id, f.cookies["admin"], nil)
	var p PersonPage
	if r.Code == http.StatusOK {
		if err := json.Unmarshal(r.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
	}
	return r.Code, p, r.Body.String()
}

// lookup asks for the person ID of an address, as the admin.
func (f *viewsFixture) lookup(t *testing.T, email string) (int, string, string) {
	t.Helper()
	r := do(t, f.h, "POST", "/api/people/lookup", f.cookies["admin"], map[string]any{"email": email})
	var found PersonRef
	if r.Code == http.StatusOK {
		if err := json.Unmarshal(r.Body.Bytes(), &found); err != nil {
			t.Fatal(err)
		}
	}
	return r.Code, found.Person, r.Body.String()
}

const unknownPerson = "p-zzzzzzzzzzzzzzzzzzzzzzzz"

func (f *viewsFixture) move(t *testing.T, email string, at time.Time) {
	t.Helper()
	if _, _, err := f.keys.changeOwner(context.Background(), email, nil, func(o *Owner, _ bool) (bool, error) {
		o.Previous = append(o.Previous, PersonPrevious{Person: o.Person, Until: at})
		o.Person = nextPerson
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPersonAndAppPagesAreForAdmins(t *testing.T) {
	f := newViewsFixture(t)
	for _, path := range []string{"/api/people/" + f.person[viewerEmail], "/api/people/" + unknownPerson, "/api/apps/jira/page", "/api/apps/no-such-app/page"} {
		var texts []string
		for _, who := range []string{"viewer", "owner", "approver"} {
			r := do(t, f.h, "GET", path, f.cookies[who], nil)
			if r.Code != http.StatusForbidden {
				t.Errorf("%s as %s: %d %s", path, who, r.Code, r.Body)
			}
			texts = append(texts, r.Body.String())
		}
		if len(slices.Compact(texts)) != 1 {
			t.Errorf("%s answers differently: %v", path, texts)
		}
		if r := do(t, f.h, "GET", path, nil, nil); r.Code != http.StatusUnauthorized {
			t.Errorf("%s with no session: %d", path, r.Code)
		}
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer ambit_aaaaaaaaaaaa_bbbbbbbbbbbbbbbbbbbbbbbb")
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s with an API key: %d", path, w.Code)
		}
	}
}

// The lookup is for admins too, and it answers every other reader the same way, whatever the address.
func TestPersonLookupIsForAdmins(t *testing.T) {
	f := newViewsFixture(t)
	var texts []string
	for _, email := range []string{viewerEmail, "nobody@example.com"} {
		for _, who := range []string{"viewer", "owner", "approver"} {
			r := do(t, f.h, "POST", "/api/people/lookup", f.cookies[who], map[string]any{"email": email})
			if r.Code != http.StatusForbidden {
				t.Errorf("%s as %s: %d %s", email, who, r.Code, r.Body)
			}
			texts = append(texts, r.Body.String())
		}
		if r := do(t, f.h, "POST", "/api/people/lookup", nil, map[string]any{"email": email}); r.Code != http.StatusUnauthorized {
			t.Errorf("no session: %d", r.Code)
		}
	}
	if len(slices.Compact(texts)) != 1 {
		t.Errorf("answers differ: %v", texts)
	}
	// A cross-site form cannot send JSON.
	req := httptest.NewRequest("POST", "/api/people/lookup", strings.NewReader("email="+viewerEmail))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(f.cookies["admin"])
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("a form: %d %s", w.Code, w.Body)
	}
}

func TestPersonPageShowsWhatThePersonCanUse(t *testing.T) {
	f := newViewsFixture(t)
	f.signedIn(t, viewerEmail, "eng")
	code, p, body := f.personPage(t, f.person[viewerEmail])
	if code != http.StatusOK {
		t.Fatal(code, body)
	}
	if p.State != "active" || !slices.Equal(p.Groups, []string{"eng"}) || p.GroupsAsOf == nil || p.Person != f.person[viewerEmail] {
		t.Errorf("header: %+v", p)
	}
	models := map[string][]controller.PersonGrant{}
	for _, m := range p.Models {
		models[m.Name] = m.Grants
	}
	if len(models) != 2 || models["gemma"][0].Via != "everyone" || models["nemotron"][0].Group != "eng" {
		t.Errorf("models: %+v", p.Models)
	}
	if len(p.Servers) != 1 || p.Servers[0].Name != "crm" || len(p.Servers[0].All) != 0 || len(p.Servers[0].Tools) != 1 || p.Servers[0].Tools[0].Name != "get" {
		t.Errorf("servers: %+v", p.Servers)
	}
	if len(p.Connections) != 1 || p.Connections[0].App != "jira" {
		t.Errorf("connections: %+v", p.Connections)
	}
	for _, secret := range []string{"access-token-value", "private-value"} {
		if strings.Contains(body, secret) {
			t.Errorf("the answer holds %q", secret)
		}
	}
	if _, o, _ := f.personPage(t, f.person[ownerEmail]); len(o.Agents) != 2 {
		t.Errorf("the owner's agents: %+v", o.Agents)
	}
}

// An address is looked up in the body of a request, in any letter case; the page itself takes a person ID only.
func TestPersonPageByIDAndTheLookup(t *testing.T) {
	f := newViewsFixture(t)
	if _, err := f.keys.BindPerson(context.Background(), "a+b@example.com", signIn1(srcAcme, "plus"), ViaConsole); err != nil {
		t.Fatal(err)
	}
	code, id, body := f.lookup(t, "A+B@Example.COM")
	if code != http.StatusOK || !personIDPattern.MatchString(id) {
		t.Fatal(code, body)
	}
	if code, p, body := f.personPage(t, id); code != http.StatusOK || p.Email != "a+b@example.com" {
		t.Errorf("%d %s", code, body)
	}
	for _, email := range []string{"nobody@example.com", "nightly-report@svc.ambit.internal", "not-an-address", ""} {
		code, _, body := f.lookup(t, email)
		if code != http.StatusNotFound || !strings.Contains(body, noSuchPerson) {
			t.Errorf("lookup %q: %d %s", email, code, body)
		}
	}
	for _, path := range []string{unknownPerson, "a+b@example.com", viewerEmail, "not-an-id"} {
		code, _, body := f.personPage(t, path)
		if code != http.StatusNotFound || !strings.Contains(body, noSuchPerson) {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
}

func TestPersonPageShowsOnlyThePresentHolder(t *testing.T) {
	f := newViewsFixture(t)
	f.signedIn(t, ownerEmail, "eng")
	earlier := f.person[ownerEmail]
	f.move(t, ownerEmail, t0.Add(time.Hour))
	// An earlier holder of the address answers as an unknown person does.
	if code, _, body := f.personPage(t, earlier); code != http.StatusNotFound || !strings.Contains(body, noSuchPerson) {
		t.Errorf("the earlier holder: %d %s", code, body)
	}
	if code, id, body := f.lookup(t, ownerEmail); code != http.StatusOK || id != nextPerson {
		t.Errorf("lookup: %d %s", code, body)
	}
	code, p, body := f.personPage(t, nextPerson)
	if code != http.StatusOK || p.Person != nextPerson || len(p.Agents) != 0 || len(p.Connections) != 0 || len(p.Keys) != 0 {
		t.Errorf("the present holder reads the earlier one's things: %d %s", code, body)
	}
}

// An address that was provisioned again has no present holder until the next sign-in.
func TestPersonPageOfAReleasedAddress(t *testing.T) {
	f := newViewsFixture(t)
	if _, _, err := f.keys.changeOwner(context.Background(), viewerEmail, nil, func(o *Owner, _ bool) (bool, error) {
		o.Released = true
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if code, _, body := f.personPage(t, f.person[viewerEmail]); code != http.StatusNotFound {
		t.Errorf("page: %d %s", code, body)
	}
	if code, _, body := f.lookup(t, viewerEmail); code != http.StatusNotFound {
		t.Errorf("lookup: %d %s", code, body)
	}
}

func TestPersonPageOfAnOffboardedPerson(t *testing.T) {
	f := newViewsFixture(t)
	f.signedIn(t, viewerEmail, "eng")
	if _, err := f.keys.OffboardKeys(context.Background(), viewerEmail, "scim DELETE"); err != nil {
		t.Fatal(err)
	}
	code, p, body := f.personPage(t, f.person[viewerEmail])
	if code != http.StatusOK || p.State != "offboarded" || len(p.Models)+len(p.Servers)+len(p.Keys) != 0 {
		t.Errorf("%d %s", code, body)
	}
}

func TestPersonPageOfAnErasedPerson(t *testing.T) {
	f := newViewsFixture(t)
	marks := &CaptureKeys{Kube: kubefake.NewClientset(), Namespace: testNS}
	f.cat.Erased = marks
	// Before capture was ever on there is nothing to hash with, and nobody is erased.
	if code, _, body := f.personPage(t, f.person[viewerEmail]); code != http.StatusOK {
		t.Fatal(code, body)
	}
	if _, err := marks.EnsureSalt(context.Background()); err != nil {
		t.Fatal(err)
	}
	mark := func(email string, from, to time.Time) {
		h, err := marks.SubjectHash(context.Background(), email)
		if err != nil {
			t.Fatal(err)
		}
		if err := marks.MarkErasedPeriod(context.Background(), h, from, to); err != nil {
			t.Fatal(err)
		}
	}
	// The holder of now was erased: gone, with the answer of an address that Ambit does not know.
	mark(viewerEmail, time.Time{}, t0.Add(48*time.Hour))
	if code, _, body := f.personPage(t, f.person[viewerEmail]); code != http.StatusNotFound || !strings.Contains(body, noSuchPerson) {
		t.Errorf("an erased person: %d %s", code, body)
	}
	if code, _, body := f.lookup(t, viewerEmail); code != http.StatusNotFound {
		t.Errorf("lookup of an erased person: %d %s", code, body)
	}
	// An earlier holder was erased: the holder of now is still shown.
	moved := t0.Add(time.Hour)
	f.move(t, ownerEmail, moved)
	mark(ownerEmail, time.Time{}, moved)
	if code, _, body := f.personPage(t, nextPerson); code != http.StatusOK {
		t.Errorf("after the erasure of an earlier holder: %d %s", code, body)
	}
	// The app page leaves the erased person out.
	r := do(t, f.h, "GET", "/api/apps/jira/page", f.cookies["admin"], nil)
	if r.Code != http.StatusOK || strings.Contains(r.Body.String(), viewerEmail) {
		t.Errorf("app page: %d %s", r.Code, r.Body)
	}
}

// Each opening writes one record: who looked, at whom (the person ID, never the address), when.
func TestPersonPageOpeningIsRecorded(t *testing.T) {
	f := newViewsFixture(t)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sink := &otlpSink{}
	gs := grpc.NewServer()
	collogs.RegisterLogsServiceServer(gs, sink)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	rec, err := NewAppRecorder(lis.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	f.cat.AppAudit = rec
	f.personPage(t, unknownPerson)
	f.lookup(t, viewerEmail) // a lookup is not an opening
	do(t, f.h, "GET", "/api/people/"+f.person[viewerEmail], f.cookies["viewer"], nil)
	f.personPage(t, f.person[viewerEmail])
	f.personPage(t, f.person[viewerEmail])
	rec.Flush()
	sink.mu.Lock()
	defer sink.mu.Unlock()
	var opened []map[string]string
	for _, record := range sink.got {
		if record["ambit.kind"] != "person-viewed" {
			continue
		}
		if record["@time"] < "2026" {
			t.Errorf("a record without a time: %v", record)
		}
		for name, value := range record {
			if strings.Contains(value, viewerEmail) {
				t.Errorf("%s holds the viewed address: %v", name, record)
			}
		}
		opened = append(opened, record)
	}
	if len(opened) != 2 || opened[0]["ambit.actor"] != rootEmail || opened[0]["ambit.actor.role"] != RoleAdmin || opened[0]["ambit.viewed.person"] != f.person[viewerEmail] {
		t.Errorf("records: %v", opened)
	}
}

func TestAppPage(t *testing.T) {
	f := newViewsFixture(t)
	wiki := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "issues", Namespace: testNS},
		Spec: v1.ServerSpec{DisplayName: "Issues", URL: "https://issues.example/mcp", Connection: "jira"}}
	if err := f.c.Create(context.Background(), wiki); err != nil {
		t.Fatal(err)
	}
	r := do(t, f.h, "GET", "/api/apps/jira/page", f.cookies["admin"], nil)
	if r.Code != http.StatusOK {
		t.Fatal(r.Code, r.Body.String())
	}
	a := decodeAs[AppPage](t, r.Body.String())
	people := []string{}
	for _, p := range a.People {
		people = append(people, p.Email)
		if p.Person != f.person[p.Email] {
			t.Errorf("%s: person %q", p.Email, p.Person)
		}
	}
	if a.Name != "jira" || !a.ClientSecretSet || a.CallbackURL != "/connections/callback" ||
		len(a.Servers) != 2 || a.Servers[0].Name != "crm" || a.Servers[1].Name != "issues" || !slices.Equal(people, []string{rootEmail, approverEmail, ownerEmail, viewerEmail}) {
		t.Errorf("app page: %+v", a)
	}
	for _, secret := range []string{"access-token-value", "private-value", "private-conn-secret"} {
		if strings.Contains(r.Body.String(), secret) {
			t.Errorf("the answer holds %q", secret)
		}
	}
	if r := do(t, f.h, "GET", "/api/apps/no-such-app/page", f.cookies["admin"], nil); r.Code != http.StatusNotFound {
		t.Error(r.Code, r.Body)
	}
	// "unfinished" is a valid app name: its page is not the list of the unfinished additions.
	named := &v1.Connection{ObjectMeta: metav1.ObjectMeta{Name: "unfinished", Namespace: testNS}}
	if err := f.c.Create(context.Background(), named); err != nil {
		t.Fatal(err)
	}
	if r := do(t, f.h, "GET", "/api/apps/unfinished/page", f.cookies["admin"], nil); r.Code != http.StatusOK || decodeAs[AppPage](t, r.Body.String()).Name != "unfinished" {
		t.Error(r.Code, r.Body)
	}
}

// An app name can have a dot: the web app answers its page address, not the file server.
func TestPersonAndAppPageAddressesReachTheWebApp(t *testing.T) {
	f := newViewsFixture(t)
	for _, path := range []string{"/people/" + unknownPerson, "/settings/apps/jira.cloud"} {
		if r := do(t, f.h, "GET", path, f.cookies["admin"], nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "<") {
			t.Errorf("%s: %d %s", path, r.Code, r.Body)
		}
	}
}

// An account that gets a released address is another person: nothing that the sign-ins of the former one wrote is theirs.
func TestPersonPageOfTheNextHolderHasNoFormerGroups(t *testing.T) {
	f := newViewsFixture(t)
	ctx := context.Background()
	f.signedIn(t, viewerEmail, "eng")
	if _, _, err := f.keys.changeOwner(ctx, viewerEmail, nil, func(o *Owner, _ bool) (bool, error) {
		o.Released = true
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	next, err := f.keys.BindPerson(ctx, viewerEmail, signIn1(srcAcme, "the-next-one"), ViaOAuth) // no console sign-in: nothing refreshes
	if err != nil {
		t.Fatal(err)
	}
	code, p, body := f.personPage(t, next)
	if code != http.StatusOK || len(p.Groups) != 0 || p.GroupsAsOf != nil {
		t.Errorf("%d %s", code, body)
	}
}

// A thing without a person ID is the holder's only while the console lets them use it: a person bound after the migration
// window, or without adoption, gets nothing of it.
func TestPersonPageLeavesOutUnmarkedThingsThatAreNotAdopted(t *testing.T) {
	f := newViewsFixture(t)
	ctx := context.Background()
	grant := &Grant{Email: viewerEmail, Connection: "jira", State: grantConnectedState} // made before person IDs
	if err := f.cat.Conns.Store.Put(ctx, grant); err != nil {
		t.Fatal(err)
	}
	if _, p, body := f.personPage(t, f.person[viewerEmail]); len(p.Connections) != 1 {
		t.Fatalf("an adopted connection is missing: %s", body)
	}
	listed := func() bool { // on the App page of the same app
		t.Helper()
		r := do(t, f.h, "GET", "/api/apps/jira/page", f.cookies["admin"], nil)
		if r.Code != http.StatusOK {
			t.Fatal(r.Code, r.Body)
		}
		return slices.ContainsFunc(decodeAs[AppPage](t, r.Body.String()).People, func(p AppPerson) bool { return p.Email == viewerEmail })
	}
	if !listed() {
		t.Error("an adopted connection is missing on the App page")
	}
	if _, _, err := f.keys.changeOwner(ctx, viewerEmail, nil, func(o *Owner, _ bool) (bool, error) {
		o.AdoptPerson = ""
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if code, p, body := f.personPage(t, f.person[viewerEmail]); code != http.StatusOK || len(p.Connections) != 0 {
		t.Errorf("%d %s", code, body)
	}
	if listed() {
		t.Error("a connection that is not adopted is on the App page")
	}
}

// oauthSignIn is the person call that ambit-auth makes after it verified a sign-in at the identity provider.
func (f *viewsFixture) oauthSignIn(t *testing.T, email string, groups ...string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"email": email, "issuer": srcAcme, "sub": "views-" + email, "groups": groups})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	(&OAuthAPI{Keys: f.keys}).person(w, httptest.NewRequest("POST", "/internal/oauth/v1/person", strings.NewReader(string(body))))
	if w.Code != http.StatusOK {
		t.Fatalf("person call: %d %s", w.Code, w.Body)
	}
}

// The groups of an OAuth sign-in are on the page, with their own date. Nothing that keys or Budgets read changes.
func TestPersonPageShowsTheGroupsOfAnOAuthSignIn(t *testing.T) {
	f := newViewsFixture(t)
	ctx := context.Background()
	state := func() string {
		o, err := f.keys.owner(ctx, viewerEmail)
		if err != nil {
			t.Fatal(err)
		}
		keys, err := f.keys.list(ctx, viewerEmail)
		if err != nil {
			t.Fatal(err)
		}
		var budgets v1.BudgetList
		if err := f.c.List(ctx, &budgets); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(map[string]any{"groups": o.Groups, "signedIn": o.SignedIn, "keys": keys, "budgets": budgets.Items})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	before := state()
	f.oauthSignIn(t, viewerEmail, "eng")
	if after := state(); after != before {
		t.Errorf("the OAuth sign-in changed\n%s\ninto\n%s", before, after)
	}
	code, p, body := f.personPage(t, f.person[viewerEmail])
	if code != http.StatusOK || len(p.Groups) != 0 || p.GroupsAsOf != nil || !slices.Equal(p.OAuthGroups, []string{"eng"}) || p.OAuthGroupsAsOf == nil {
		t.Fatalf("%d %s", code, body)
	}
	if !slices.ContainsFunc(p.Models, func(m PersonModel) bool { return m.Name == "nemotron" }) {
		t.Errorf("a model of the group is missing: %s", body)
	}
}

// The groups of an OAuth sign-in go with a new holder of the address and with an offboarding or an erasure.
func TestOAuthGroupsAreRemovedWithTheOldOnes(t *testing.T) {
	ctx := context.Background()
	for name, do := range map[string]func(*viewsFixture) error{
		"released, then a new holder": func(f *viewsFixture) error {
			if _, _, err := f.keys.changeOwner(ctx, viewerEmail, nil, func(o *Owner, _ bool) (bool, error) {
				o.Released = true
				return true, nil
			}); err != nil {
				return err
			}
			_, err := f.keys.BindPerson(ctx, viewerEmail, signIn1(srcAcme, "the-next-one"), ViaConsole)
			return err
		},
		"offboarded": func(f *viewsFixture) error {
			_, err := f.keys.OffboardKeys(ctx, viewerEmail, "scim DELETE")
			return err
		},
		"erased": func(f *viewsFixture) error { return f.keys.ClearErasedSubject(ctx, viewerEmail, f.person[viewerEmail]) },
	} {
		f := newViewsFixture(t)
		f.oauthSignIn(t, viewerEmail, "eng")
		if err := do(f); err != nil {
			t.Fatal(name, err)
		}
		o, err := f.keys.owner(ctx, viewerEmail)
		if err != nil || len(o.OAuthGroups) != 0 || !o.OAuthSignedIn.IsZero() {
			t.Errorf("%s: %v %v %v", name, o.OAuthGroups, o.OAuthSignedIn, err)
		}
	}
}

// A record that was bound to a new holder before the groups were cleared at a bind: they are not the new holder's.
func TestPersonPageIgnoresGroupsFromBeforeTheBind(t *testing.T) {
	f := newViewsFixture(t)
	f.signedIn(t, viewerEmail, "eng")
	if _, _, err := f.keys.changeOwner(context.Background(), viewerEmail, nil, func(o *Owner, _ bool) (bool, error) {
		o.Previous = append(o.Previous, PersonPrevious{Person: o.Person, Until: o.SignedIn.Add(time.Hour)})
		o.Person, o.BoundAt = nextPerson, o.SignedIn.Add(time.Hour)
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	code, p, body := f.personPage(t, nextPerson)
	if code != http.StatusOK || len(p.Groups) != 0 || p.GroupsAsOf != nil {
		t.Errorf("%d %s", code, body)
	}
}

// Agents have their last call, and the page says when that cannot be known.
func TestPersonPageShowsTheLastUseOfAgents(t *testing.T) {
	f := newViewsFixture(t)
	_, p, body := f.personPage(t, f.person[ownerEmail])
	if len(p.Agents) != 2 || p.Agents[0].UseKnown || p.Agents[1].UseKnown {
		t.Fatalf("without an audit trail: %s", body)
	}
	f.cat.Audit = &Audit{DB: sql.OpenDB(&useDB{view: time.Unix(0, 0), lastOf: f.agent})}
	_, p, body = f.personPage(t, f.person[ownerEmail])
	for _, a := range p.Agents {
		if !a.UseKnown || (a.LastUsed != nil) != (a.Name == f.agent) {
			t.Errorf("%s: %s", a.Name, body)
		}
	}
	f.cat.Audit = &Audit{DB: sql.OpenDB(&useDB{viewEr: errors.New("no answer")})}
	if code, p, body := f.personPage(t, f.person[ownerEmail]); code != http.StatusOK || p.Agents[0].UseKnown {
		t.Errorf("a store that does not answer: %d %s", code, body)
	}
}

// While a rule change is not active, the gateway has other rules than the ones the page reads, and the page says so.
func TestPersonPageSaysWhenARuleChangeIsNotActive(t *testing.T) {
	f := newViewsFixture(t)
	if _, p, body := f.personPage(t, f.person[viewerEmail]); p.RulesNotActive {
		t.Fatal(body)
	}
	var rules v1.AccessRuleList
	if err := f.c.List(context.Background(), &rules); err != nil || len(rules.Items) == 0 {
		t.Fatal(err)
	}
	for _, reason := range []string{"RulesNotActive", "ModeSwitchStalled"} {
		r := rules.Items[0]
		if err := f.c.Get(context.Background(), client.ObjectKeyFromObject(&r), &r); err != nil {
			t.Fatal(err)
		}
		r.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: reason, LastTransitionTime: viewsTime}}
		if err := f.c.Status().Update(context.Background(), &r); err != nil {
			t.Fatal(err)
		}
		if _, p, body := f.personPage(t, f.person[viewerEmail]); !p.RulesNotActive {
			t.Errorf("%s: %s", reason, body)
		}
	}
}

// An agent that was connected before the last sign-in for apps and agents keeps the groups of its own sign-in: the page says so.
func TestPersonPageSaysWhenAnAgentHasEarlierGroups(t *testing.T) {
	f := newViewsFixture(t)
	f.cat.OAuthGrantDays = 14
	now := t0
	f.keys.Now = func() time.Time { return now }
	warned := func(step string, want bool) {
		t.Helper()
		code, p, body := f.personPage(t, f.person[ownerEmail])
		if code != http.StatusOK || p.EarlierAgentGroups != want || p.GrantDays != 14 && want {
			t.Errorf("%s: %d %s", step, code, body)
		}
	}
	warned("only an agent made by hand", false)
	f.oauthSignIn(t, ownerEmail, "eng", "ops")
	now = now.Add(time.Minute)
	if _, err := f.keys.CreateAgent(context.Background(), Session{Email: ownerEmail, Person: f.person[ownerEmail], Role: RoleViewer, SignedIn: now.Unix()},
		AgentInput{DisplayName: "Connected", Platform: "grok", Grant: "g-abc-123456"}); err != nil {
		t.Fatal(err)
	}
	warned("one sign-in", false)
	now = now.Add(time.Hour)
	f.oauthSignIn(t, ownerEmail, "eng")
	warned("a later sign-in with other groups", true)
	if _, _, err := f.keys.changeOwner(context.Background(), ownerEmail, nil, func(o *Owner, _ bool) (bool, error) {
		o.OAuthGroups, o.OAuthSignedIn = nil, time.Time{}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	warned("no groups of a sign-in are recorded", true)
	now = now.Add(15 * 24 * time.Hour)
	warned("the grant is older than a grant may be", false)
	f.cat.OAuthGrantDays = 0
	if _, p, body := f.personPage(t, f.person[ownerEmail]); !p.EarlierAgentGroups || p.GrantDays != 0 {
		t.Errorf("grants without an age limit: %s", body)
	}
}

// The answer says which access mode the page's lists are for; "" when the published mode cannot be read.
func TestPersonPageHasTheAccessMode(t *testing.T) {
	f := newViewsFixture(t)
	ctx := context.Background()
	mode := func(step, want string) {
		t.Helper()
		code, p, body := f.personPage(t, f.person[viewerEmail])
		if code != http.StatusOK || p.AccessMode != want {
			t.Errorf("%s: %d %s", step, code, body)
		}
	}
	mode("the install's default", "enforce")
	var cm corev1.ConfigMap
	key := client.ObjectKey{Namespace: testNS, Name: controller.AccessModeConfigMap}
	if err := f.cat.Client.Get(ctx, key, &cm); apierrors.IsNotFound(err) {
		cm = corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}, Data: map[string]string{"mode": "audit"}}
		err = f.cat.Client.Create(ctx, &cm)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		if err != nil {
			t.Fatal(err)
		}
		cm.Data["mode"] = "audit"
		if err := f.cat.Client.Update(ctx, &cm); err != nil {
			t.Fatal(err)
		}
	}
	mode("published", "audit")
	f.cat.Client = interceptor.NewClient(f.cat.Client.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, k client.ObjectKey, o client.Object, opts ...client.GetOption) error {
			if k.Name == controller.AccessModeConfigMap {
				return errors.New("no answer")
			}
			return c.Get(ctx, k, o, opts...)
		}})
	mode("cannot be read", "")
}

// The App page reads the owner records, the erasure marks and the migration state once, however many people connected the app.
func TestAppPageReadsDoNotGrowWithThePeople(t *testing.T) {
	f := newViewsFixture(t)
	ctx := context.Background()
	kube := kubefake.NewClientset()
	f.cat.Erased = &CaptureKeys{Kube: kube, Namespace: testNS}
	if _, err := f.cat.Erased.EnsureSalt(ctx); err != nil {
		t.Fatal(err)
	}
	reads := 0
	counted := interceptor.NewClient(f.c.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, k client.ObjectKey, o client.Object, opts ...client.GetOption) error {
			reads++
			return c.Get(ctx, k, o, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, l client.ObjectList, opts ...client.ListOption) error {
			reads++
			return c.List(ctx, l, opts...)
		}})
	f.cat.Client, f.keys.Client, f.keys.Grants.Client = counted, counted, counted
	people := 0
	open := func(want int) int {
		t.Helper()
		for ; people < want; people++ {
			email := fmt.Sprintf("connected%d@example.com", people)
			id, err := f.keys.BindPerson(ctx, email, signIn1(srcAcme, email), ViaConsole)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.keys.Grants.Put(ctx, &Grant{Email: email, Person: id, Connection: "jira", State: grantBrokenState, ConnectedAt: t0, CheckedAt: t0}); err != nil {
				t.Fatal(err)
			}
		}
		reads = 0
		kube.ClearActions()
		r := do(t, f.h, "GET", "/api/apps/jira/page", f.cookies["admin"], nil)
		if r.Code != http.StatusOK {
			t.Fatal(r.Code, r.Body)
		}
		if got := len(decodeAs[AppPage](t, r.Body.String()).People); got != 4+want { // the fixture has four readers
			t.Fatalf("%d people listed, want %d", got, 4+want)
		}
		return reads + len(kube.Actions())
	}
	if few, many := open(3), open(30); few != many {
		t.Errorf("%d reads for 7 people, %d for 34", few, many)
	}
}

// A model without a price is refused to credentials whose groups have a dollar budget. The page hides it only when the groups
// of every known sign-in have one.
func TestPersonPageHidesAnUnpricedModelOnlyWhenEverySignInIsBudgeted(t *testing.T) {
	f := newViewsFixture(t)
	f.cat.Budgets = &Budgets{Client: f.c, Namespace: testNS}
	var gemma v1.Model
	if err := f.c.Get(context.Background(), client.ObjectKey{Namespace: testNS, Name: "gemma"}, &gemma); err != nil {
		t.Fatal(err)
	}
	gemma.Spec.Price = nil
	if err := f.c.Update(context.Background(), &gemma); err != nil {
		t.Fatal(err)
	}
	if err := f.c.Create(context.Background(), &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "ops", Namespace: testNS},
		Spec: v1.BudgetSpec{Group: "ops", UserDollarsPerDay: "5"}}); err != nil {
		t.Fatal(err)
	}
	listed := func() bool {
		t.Helper()
		code, p, body := f.personPage(t, f.person[viewerEmail])
		if code != http.StatusOK {
			t.Fatal(code, body)
		}
		return slices.ContainsFunc(p.Models, func(m PersonModel) bool { return m.Name == "gemma" })
	}
	f.oauthSignIn(t, viewerEmail, "eng", "ops")
	if listed() {
		t.Error("the only known sign-in has a dollar budget")
	}
	f.signedIn(t, viewerEmail, "eng")
	if !listed() {
		t.Error("a key of the console sign-in may call the model")
	}
}

// An erasure removes the groups of the console sign-in from the record. The person's keys keep what they carry, also after
// the repair that reads the record; the erasure of an earlier holder of the address changes nothing of the present one.
func TestErasureRemovesTheSignInGroups(t *testing.T) {
	f := newViewsFixture(t)
	ctx := context.Background()
	f.signedIn(t, viewerEmail, "eng")
	if _, _, err := f.keys.Create(ctx, Session{Email: viewerEmail, Person: f.person[viewerEmail], Groups: []string{"eng"}, SignedIn: t0.Unix() + 60}, "laptop", ScopeLLM, 30); err != nil {
		t.Fatal(err)
	}
	keys := func() string {
		l, err := f.keys.list(ctx, viewerEmail)
		if err != nil || len(l) == 0 {
			t.Fatal(len(l), err)
		}
		var b strings.Builder
		for _, k := range l {
			fmt.Fprintln(&b, k.ID, k.Groups, k.SignedIn, k.Until)
		}
		return b.String()
	}
	record := func() Owner {
		o, err := f.keys.owner(ctx, viewerEmail)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	if err := f.keys.ClearErasedSubject(ctx, viewerEmail, unknownPerson); err != nil {
		t.Fatal(err)
	}
	if o := record(); len(o.Groups) == 0 || o.SignedIn.IsZero() {
		t.Errorf("the erasure of another holder removed the groups: %v %v", o.Groups, o.SignedIn)
	}
	before := keys()
	if err := f.keys.ClearErasedSubject(ctx, viewerEmail, f.person[viewerEmail]); err != nil {
		t.Fatal(err)
	}
	if o := record(); len(o.Groups) != 0 || !o.SignedIn.IsZero() {
		t.Errorf("after the erasure: %v %v", o.Groups, o.SignedIn)
	}
	if _, err := f.keys.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if after := keys(); after != before {
		t.Errorf("keys changed:\n%s\n%s", before, after)
	}
}

// A console session from before an erasure carries the groups of its own sign-in: the erasure ends the sessions of the
// address, so that no key can be made from them.
func TestErasureEndsTheConsoleSessions(t *testing.T) {
	f := newViewsFixture(t)
	ctx := context.Background()
	f.keys.Sessions = f.auth.Sessions // as cmd/ambit-console wires it
	old, other := f.cookie(viewerEmail, RoleViewer, "eng", "ops"), f.cookie(ownerEmail, RoleViewer, "eng")
	f.signedIn(t, viewerEmail, "eng") // a newer sign-in, without ops
	if r := do(t, f.h, "GET", "/api/me", old, nil); r.Code != http.StatusOK {
		t.Fatal(r.Code, r.Body)
	}
	if err := f.keys.ClearErasedSubject(ctx, ownerEmail, unknownPerson); err != nil {
		t.Fatal(err)
	}
	if r := do(t, f.h, "GET", "/api/me", other, nil); r.Code != http.StatusOK {
		t.Errorf("the erasure of another holder ended a session: %d", r.Code)
	}
	if err := f.keys.ClearErasedSubject(ctx, viewerEmail, f.person[viewerEmail]); err != nil {
		t.Fatal(err)
	}
	if r := do(t, f.h, "GET", "/api/me", old, nil); r.Code != http.StatusUnauthorized {
		t.Errorf("an older session after the erasure: %d %s", r.Code, r.Body)
	}
}
