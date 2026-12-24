package console

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/apprecord"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func pendingRequest(name, url string) *v1.ServerRequest {
	return &v1.ServerRequest{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNS},
		Spec: v1.ServerRequestSpec{ServerName: "old", RequestedBy: viewerEmail, Server: v1.ServerSpec{URL: url, Transport: "streamable-http"}}}
}

// Addresses that a URL parser refuses, or that show another host than they name, are not approved and not taken.
func TestApprovalRefusesAnAddressThatIsNotValid(t *testing.T) {
	_, c, auth := serversFixture(t)
	h := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS})
	admin, viewer := user(auth, rootEmail, RoleAdmin), user(auth, viewerEmail, RoleViewer)
	for i, tc := range []struct{ url, want string }{
		{"https://bob:p^w@host.example/mcp", "user name or password"},
		{"https://bob:hunter%zz@host.example/mcp", "user name or password"},
		{"https://host.example:99999/mcp", "not a valid address"},
		{"https://good.example/\u202egnp.mcp", "xn--"},
		{"https://go\u200bod.example/mcp", "xn--"},
		{"https://g\u043eod.example/mcp", "xn--"},
	} {
		name := "old-" + strconv.Itoa(i)
		q := pendingRequest(name, tc.url)
		if err := c.Create(t.Context(), q); err != nil {
			t.Fatal(err)
		}
		r := do(t, h, "POST", "/api/server-requests/"+name+"/approve", admin, map[string]any{"uid": string(q.UID)})
		var e struct{ Error, Field string }
		_ = json.Unmarshal(r.Body.Bytes(), &e)
		if r.Code != http.StatusBadRequest || e.Field != "url" || !strings.Contains(e.Error, tc.want) {
			t.Errorf("approve %q: %d %s", tc.url, r.Code, r.Body)
		}
		for _, secret := range []string{"hunter", "p^w"} {
			if strings.Contains(r.Body.String(), secret) {
				t.Errorf("approve %q repeats %q: %s", tc.url, secret, r.Body)
			}
		}
		if r := do(t, h, "POST", "/api/server-requests", viewer, RequestInput{ServerName: "crm", URL: tc.url}); r.Code != http.StatusBadRequest {
			t.Errorf("request %q: %d %s", tc.url, r.Code, r.Body)
		}
	}
}

// The request list and the audit record hold no password of an address.
func TestAddressesLoseTheirPasswordInListAndRecord(t *testing.T) {
	_, c, auth := serversFixture(t)
	const address = "https://bob:p^w@host.example/mcp"
	if err := c.Create(t.Context(), pendingRequest("old-abcde", address)); err != nil {
		t.Fatal(err)
	}
	h := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS})
	r := do(t, h, "GET", "/api/server-requests", user(auth, rootEmail, RoleAdmin), nil)
	if strings.Contains(r.Body.String(), "p^w") || !strings.Contains(r.Body.String(), "https://***@host.example/mcp") {
		t.Errorf("list: %s", r.Body)
	}
	for in, want := range map[string]string{
		address:                              "https://***@host.example/mcp",
		"http://a:b@c@svc:8080/x?y=@z":       "http://***@svc:8080/x?y=@z",
		"https://host.example/a@b":           "https://host.example/a@b",
		"https://bob:pa/ss@host.example/mcp": "https://***@host.example/mcp",
		"bob:hunter2@host.example/mcp":       "***@host.example/mcp",
		"":                                   "",
	} {
		rec := apprecord.Record(apprecord.Event{Time: time.Now(), Action: apprecord.ApproveRefused, URL: in})
		got := ""
		for _, kv := range rec.Attributes {
			if kv.Key == "ambit.app.url" {
				got = kv.Value.GetStringValue()
			}
		}
		if got != want {
			t.Errorf("record of %q holds %q, want %q", in, got, want)
		}
	}
}

type unreachable struct{ host string }

func (u unreachable) Connect(context.Context) (driver.Conn, error) {
	return nil, errors.New("dial tcp: lookup " + u.host + ": no such host")
}
func (u unreachable) Driver() driver.Driver { return nil }

// Only an admin reads what the audit store said when it did not answer.
func TestAgentUseErrorInPlainWords(t *testing.T) {
	f := newViewsFixture(t)
	f.cat.Audit = &Audit{DB: sql.OpenDB(unreachable{"private-clickhouse.ambit-system.svc"})}
	h := NewServer(f.auth, testSPA, LoginOptions{}, f.cat)
	for _, who := range []string{"viewer", "owner", "approver", "admin"} {
		r := do(t, h, "GET", "/api/usage/agents", f.cookies[who], nil)
		if strings.Contains(r.Body.String(), "private-clickhouse") != (who == "admin") {
			t.Errorf("%s: %d %s", who, r.Code, r.Body)
		}
		if who == "owner" && (r.Code != http.StatusBadGateway || !strings.Contains(r.Body.String(), "the audit store did not answer")) {
			t.Errorf("%s: %d %s", who, r.Code, r.Body)
		}
	}
}

// An approver learns nothing about a pull request that is not of a server request: not that it exists, not its kind,
// and not what the Git host said.
func TestChangeNumberOutsideRequestsLooksUnknown(t *testing.T) {
	f := newViewsFixture(t)
	for _, n := range []string{"8", "9", "99"} {
		r := do(t, f.h, "GET", "/api/changes/"+n, f.cookies["approver"], nil)
		if r.Code != http.StatusNotFound || strings.TrimSpace(r.Body.String()) != `{"error":"no pull request #`+n+` of a server request"}` {
			t.Errorf("#%s: %d %s", n, r.Code, r.Body)
		}
	}
	f.cat.GitOps.Repo = &timelineRepoFails{}
	r := do(t, f.h, "GET", "/api/changes/7", f.cookies["approver"], nil)
	if r.Code != http.StatusBadGateway || strings.Contains(r.Body.String(), "private-") {
		t.Errorf("failed read: %d %s", r.Code, r.Body)
	}
	if r := do(t, f.h, "GET", "/api/changes/7", f.cookies["admin"], nil); !strings.Contains(r.Body.String(), "private-git-address") {
		t.Errorf("admin: %s", r.Body)
	}
}

type timelineRepoFails struct{ viewsRepo }

func (r *timelineRepoFails) PullRequestState(context.Context, int) (PullRequestState, error) {
	return PullRequestState{}, errors.New("Get https://private-git-address/repos: 502")
}

// The status text of an applied server is for admins, as in the server list.
func TestChangeOfAServerKeepsItsStatusTextForAdmins(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = v1.AddToScheme(scheme)
	q := pendingRequest("crm-abcde", "https://crm.example/mcp")
	q.Status.PullRequest = "https://git.example/acme/config/pull/12"
	srv := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "crm", Namespace: testNS},
		Status: v1.ServerStatus{Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Message: "private-status-text"}}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(argoApp("Synced", "merge1"), q, srv).Build()
	repo := &timelineRepo{state: PullRequestState{PullRequest: PullRequest{Number: 12, URL: q.Status.PullRequest, Branch: "ambit/add-server-crm-1759300000"}, Merged: true, MergeCommit: "merge1"}}
	auth := &Auth{codec: Codec{Key: []byte("0123456789abcdef0123456789abcdef")}, ttl: time.Hour, Sessions: NewSessionStore()}
	h := NewServer(auth, testSPA, LoginOptions{}, &Catalog{Client: c, Namespace: testNS, ArgoApplication: "argocd/ambit-config",
		GitOps: &GitOps{Repo: repo, Repository: "acme/config", Branch: "main", Dir: "ambit"}})
	for role, reads := range map[string]bool{RoleApprover: false, RoleAdmin: true} {
		r := do(t, h, "GET", "/api/changes/12", user(auth, "user10@example.com", role), nil)
		if r.Code != http.StatusOK || strings.Contains(r.Body.String(), "private-status-text") != reads {
			t.Errorf("%s: %d %s", role, r.Code, r.Body)
		}
	}
}

// Settings are read while there is something to decide, and not afterwards.
func TestRequestSettingsOnlyWhileUndecided(t *testing.T) {
	f := newViewsFixture(t)
	var q v1.ServerRequestList
	if err := f.c.List(t.Context(), &q); err != nil {
		t.Fatal(err)
	}
	for i := range q.Items {
		q.Items[i].Status.Decision = "Denied"
		if err := f.c.Status().Update(t.Context(), &q.Items[i]); err != nil {
			t.Fatal(err)
		}
	}
	if got := do(t, f.h, "GET", "/api/server-requests", f.cookies["approver"], nil).Body.String(); strings.Contains(got, `"settings"`) || strings.Contains(got, "private-mode") {
		t.Errorf("after the decision: %s", got)
	}
}

// People without a deciding role do not learn when the access rules changed.
func TestConfigTellsNoRuleTimesToEveryone(t *testing.T) {
	for _, field := range []string{"RulesVersion", "RulesSince"} {
		if _, ok := reflect.TypeOf(CatalogConfig{}).FieldByName(field); ok {
			t.Errorf("CatalogConfig has %s", field)
		}
	}
}

// jsonNames are the names that t can put into an answer, with the names of what is inside them.
func jsonNames(t reflect.Type, prefix string, seen []reflect.Type) []string {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Map || t.Kind() == reflect.Array {
		t = t.Elem()
	}
	marshaler := reflect.TypeOf((*json.Marshaler)(nil)).Elem()
	if t.Kind() != reflect.Struct || slices.Contains(seen, t) || t.Implements(marshaler) || reflect.PointerTo(t).Implements(marshaler) {
		return nil
	}
	var out []string
	for i := range t.NumField() {
		field := t.Field(i)
		tag := field.Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if tag == "-" || !field.IsExported() && !field.Anonymous {
			continue
		}
		if field.Anonymous && name == "" {
			out = append(out, jsonNames(field.Type, prefix, append(seen, t))...)
			continue
		}
		if name == "" {
			name = field.Name
		}
		out = append(out, prefix+name)
		out = append(out, jsonNames(field.Type, prefix+name+".", append(seen, t))...)
	}
	return out
}

// A new field of an answer that a person without the admin role reads fails here, also one that no test data fills and
// one inside a type of the Kubernetes API. Add it to the list only when that person may read it.
func TestEveryFieldOfTheReducedAnswersIsListed(t *testing.T) {
	var got []string
	for _, v := range []any{CatalogModel{}, CatalogRule{}, CatalogServer{}, CatalogConfig{}, agentView{}, KeyView{}, ConnectionView{},
		RequestView{}, MyAccess{}, MyBudget{}, TestResult{}, agentUse{}} {
		typ := reflect.TypeOf(v)
		got = append(got, jsonNames(typ, typ.Name()+".", nil)...)
	}
	slices.Sort(got)
	want := strings.Fields(answerFields)
	for _, name := range got {
		if !slices.Contains(want, name) {
			t.Errorf("new field %s", name)
		}
	}
	for _, name := range want {
		if !slices.Contains(got, name) {
			t.Errorf("listed and gone: %s", name)
		}
	}
}

const answerFields = `
CatalogModel.allSignedIn CatalogModel.allowedGroups CatalogModel.allowedUsers CatalogModel.displayName CatalogModel.model CatalogModel.name CatalogModel.price CatalogModel.price.cacheWriteInputPerMillionTokens CatalogModel.price.cachedInputPerMillionTokens CatalogModel.price.inputPerMillionTokens CatalogModel.price.outputPerMillionTokens CatalogModel.provider CatalogModel.ready
CatalogRule.allSignedIn CatalogRule.displayName CatalogRule.gitManaged CatalogRule.groups CatalogRule.models CatalogRule.name CatalogRule.ready CatalogRule.reason CatalogRule.servers CatalogRule.servers.arguments CatalogRule.servers.arguments.max CatalogRule.servers.arguments.min CatalogRule.servers.arguments.name CatalogRule.servers.arguments.notContains CatalogRule.servers.arguments.oneOf CatalogRule.servers.name CatalogRule.servers.tools CatalogRule.users
CatalogServer.changedTools CatalogServer.connection CatalogServer.displayName CatalogServer.frontDoor CatalogServer.gitManaged CatalogServer.name CatalogServer.newTools CatalogServer.ready CatalogServer.rules CatalogServer.toolPinningOff CatalogServer.tools CatalogServer.tools.description CatalogServer.tools.destructiveHint CatalogServer.tools.name CatalogServer.tools.readOnlyHint CatalogServer.toolsRead CatalogServer.toolsReadAt CatalogServer.toolsReadReason CatalogServer.transport
CatalogConfig.accessMode CatalogConfig.mode CatalogConfig.modeSince CatalogConfig.namespace CatalogConfig.testCalls CatalogConfig.testModels CatalogConfig.version
agentView.connectionConsent agentView.created agentView.createdBy agentView.displayName agentView.group agentView.identity agentView.keys agentView.keys.agent agentView.keys.consoleTest agentView.keys.created agentView.keys.expires agentView.keys.exposed agentView.keys.id agentView.keys.issuedBy agentView.keys.lastUsed agentView.keys.name agentView.keys.owner agentView.keys.prefix agentView.keys.scope agentView.keys.sourceRanges agentView.keys.status agentView.keys.stopsBecause agentView.keys.until agentView.manageable agentView.mode agentView.name agentView.orphanedAt agentView.owner agentView.platform agentView.rev agentView.scope agentView.state agentView.stopNotConfirmedAt agentView.stopRequestedAt agentView.stopUnlisted agentView.stoppedAt agentView.version
KeyView.agent KeyView.consoleTest KeyView.created KeyView.expires KeyView.exposed KeyView.id KeyView.issuedBy KeyView.lastUsed KeyView.name KeyView.owner KeyView.prefix KeyView.scope KeyView.sourceRanges KeyView.status KeyView.stopsBecause KeyView.until
ConnectionView.checkedAt ConnectionView.connectURL ConnectionView.connectedAt ConnectionView.displayName ConnectionView.error ConnectionView.name ConnectionView.revocable ConnectionView.servers ConnectionView.state
RequestView.approvingBy RequestView.comment RequestView.connection RequestView.decidedAt RequestView.decidedBy RequestView.decision RequestView.displayName RequestView.image RequestView.name RequestView.note RequestView.pullRequest RequestView.reason RequestView.requestedAt RequestView.requestedBy RequestView.serverName RequestView.settings RequestView.settings.args RequestView.settings.env RequestView.settings.env.name RequestView.settings.env.secretKeyRef RequestView.settings.env.secretKeyRef.key RequestView.settings.env.secretKeyRef.name RequestView.settings.env.value RequestView.settings.mcpPort RequestView.settings.resultCompression RequestView.settings.resultCompression.minBytes RequestView.settings.resultCompression.mode RequestView.state RequestView.transport RequestView.uid RequestView.url
MyAccess.groups MyAccess.models MyAccess.servers MyAccess.servers.allTools MyAccess.servers.rules MyAccess.servers.server MyAccess.servers.tools
MyBudget.budgets MyBudget.budgets.enforced MyBudget.budgets.group MyBudget.budgets.limits MyBudget.budgets.limits.countedSince MyBudget.budgets.limits.kind MyBudget.budgets.limits.limit MyBudget.budgets.limits.per MyBudget.budgets.limits.percent MyBudget.budgets.limits.resetsAt MyBudget.budgets.limits.state MyBudget.budgets.limits.used MyBudget.budgets.limits.window MyBudget.countsMissing
TestResult.keyId TestResult.kind TestResult.ms TestResult.outcome TestResult.text
agentUse.calls agentUse.lastUsed agentUse.name agentUse.refused agentUse.tools agentUse.tools.calls agentUse.tools.server agentUse.tools.tool agentUse.toolsMore
`
