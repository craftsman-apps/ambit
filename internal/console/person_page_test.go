package console

import (
	"context"
	"encoding/json"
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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

const nextPerson = "p-abcdefghijklmnopqrstuvwx"

// signedIn gives the reader's record the groups of a sign-in, as the console does.
func (f *viewsFixture) signedIn(t *testing.T, email string, groups ...string) {
	t.Helper()
	if err := f.keys.Refresh(context.Background(), Session{Email: email, Person: f.person[email], Groups: groups, SignedIn: t0.Unix() + 60}); err != nil {
		t.Fatal(err)
	}
}

func (f *viewsFixture) personPage(t *testing.T, path string) (int, PersonPage, string) {
	t.Helper()
	r := do(t, f.h, "GET", "/api/people/"+path, f.cookies["admin"], nil)
	var p PersonPage
	if r.Code == http.StatusOK {
		if err := json.Unmarshal(r.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
	}
	return r.Code, p, r.Body.String()
}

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
	for _, path := range []string{"/api/people/" + viewerEmail, "/api/people/nobody@example.com", "/api/apps/jira", "/api/apps/no-such-app"} {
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

func TestPersonPageShowsWhatThePersonCanUse(t *testing.T) {
	f := newViewsFixture(t)
	f.signedIn(t, viewerEmail, "eng")
	code, p, body := f.personPage(t, viewerEmail)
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
	if _, o, _ := f.personPage(t, ownerEmail); len(o.Agents) != 2 {
		t.Errorf("the owner's agents: %+v", o.Agents)
	}
}

func TestPersonPageAddresses(t *testing.T) {
	f := newViewsFixture(t)
	if _, err := f.keys.BindPerson(context.Background(), "a+b@example.com", signIn1(srcAcme, "plus"), ViaConsole); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"a+b@example.com", "a%2Bb%40example.com", "A+B@Example.COM"} {
		if code, p, body := f.personPage(t, path); code != http.StatusOK || p.Email != "a+b@example.com" {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
	for _, path := range []string{"nobody@example.com", "nightly-report@svc.ambit.internal", "not-an-address", "a%2Fb@example.com"} {
		code, _, body := f.personPage(t, path)
		if code != http.StatusNotFound || !strings.Contains(body, noSuchPerson) {
			t.Errorf("%s: %d %s", path, code, body)
		}
	}
}

func TestPersonPageShowsOnlyThePresentHolder(t *testing.T) {
	f := newViewsFixture(t)
	f.signedIn(t, ownerEmail, "eng")
	f.move(t, ownerEmail, t0.Add(time.Hour))
	code, p, body := f.personPage(t, ownerEmail)
	if code != http.StatusOK || p.Person != nextPerson || len(p.Agents) != 0 || len(p.Connections) != 0 || len(p.Keys) != 0 {
		t.Errorf("the present holder reads the earlier one's things: %d %s", code, body)
	}
}

func TestPersonPageOfAnOffboardedPerson(t *testing.T) {
	f := newViewsFixture(t)
	f.signedIn(t, viewerEmail, "eng")
	if _, err := f.keys.OffboardKeys(context.Background(), viewerEmail, "scim DELETE"); err != nil {
		t.Fatal(err)
	}
	code, p, body := f.personPage(t, viewerEmail)
	if code != http.StatusOK || p.State != "offboarded" || len(p.Models)+len(p.Servers)+len(p.Keys) != 0 {
		t.Errorf("%d %s", code, body)
	}
}

func TestPersonPageOfAnErasedPerson(t *testing.T) {
	f := newViewsFixture(t)
	marks := &CaptureKeys{Kube: kubefake.NewClientset(), Namespace: testNS}
	f.cat.Erased = marks
	// Before capture was ever on there is nothing to hash with, and nobody is erased.
	if code, _, body := f.personPage(t, viewerEmail); code != http.StatusOK {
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
	if code, _, body := f.personPage(t, viewerEmail); code != http.StatusNotFound || !strings.Contains(body, noSuchPerson) {
		t.Errorf("an erased person: %d %s", code, body)
	}
	// An earlier holder was erased: the holder of now is still shown.
	moved := t0.Add(time.Hour)
	f.move(t, ownerEmail, moved)
	mark(ownerEmail, time.Time{}, moved)
	if code, _, body := f.personPage(t, ownerEmail); code != http.StatusOK {
		t.Errorf("after the erasure of an earlier holder: %d %s", code, body)
	}
	// The app page leaves the erased person out.
	r := do(t, f.h, "GET", "/api/apps/jira", f.cookies["admin"], nil)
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
	f.personPage(t, "nobody@example.com")
	do(t, f.h, "GET", "/api/people/"+viewerEmail, f.cookies["viewer"], nil)
	f.personPage(t, viewerEmail)
	f.personPage(t, viewerEmail)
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
	r := do(t, f.h, "GET", "/api/apps/jira", f.cookies["admin"], nil)
	if r.Code != http.StatusOK {
		t.Fatal(r.Code, r.Body.String())
	}
	a := decodeAs[AppPage](t, r.Body.String())
	people := []string{}
	for _, p := range a.People {
		people = append(people, p.Email)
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
	if r := do(t, f.h, "GET", "/api/apps/no-such-app", f.cookies["admin"], nil); r.Code != http.StatusNotFound {
		t.Error(r.Code, r.Body)
	}
}

// The two pages have a dot in their address (an email, or an app name): the web app answers, not the file server.
func TestPersonAndAppPageAddressesReachTheWebApp(t *testing.T) {
	f := newViewsFixture(t)
	for _, path := range []string{"/people/user@example.com", "/settings/apps/jira.cloud"} {
		if r := do(t, f.h, "GET", path, f.cookies["admin"], nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "<") {
			t.Errorf("%s: %d %s", path, r.Code, r.Body)
		}
	}
}
