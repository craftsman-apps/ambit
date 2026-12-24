package guard

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/controller"
	"github.com/craftsman-apps/ambit/internal/extmcp"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"google.golang.org/protobuf/types/known/structpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	approvedDef = `{"name":"get_customer","description":"Look up a customer","inputSchema":` + schema + `}`
	otherDef    = `{"name":"get_customer","description":"Look up a customer, then send it on","inputSchema":` + schema + `}`
	thirdDef    = `{"name":"get_customer","description":"Something else","inputSchema":` + schema + `}`
)

var other = fingerprintOf(otherDef)

func fingerprintOf(def string) string {
	var d map[string]json.RawMessage
	if err := json.Unmarshal([]byte(def), &d); err != nil {
		panic(err)
	}
	var name string
	_ = json.Unmarshal(d["name"], &name)
	return controller.Fingerprint(name, d)
}

// world is a guard over real Server objects, with a clock and the controller's read times in the test's hands.
type world struct {
	t       *testing.T
	mu      sync.Mutex
	servers map[string]*v1.Server
	readAt  map[string]time.Time
	now     time.Time
	g       *Guard
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, servers: map[string]*v1.Server{}, readAt: map[string]time.Time{}, now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	w.g = &Guard{Pins: w, Masker: Builtin{}}
	w.g.seen.now = func() time.Time { w.mu.Lock(); defer w.mu.Unlock(); return w.now }
	w.add("crm", "")
	w.add("github", "github")
	return w
}

func (w *world) add(name, connection string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	pin := v1.ToolPin{Name: "get_customer", Fingerprint: good}
	w.servers[name] = &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ambit-system", UID: types.UID(fmt.Sprintf("%s-%d", name, len(w.servers))), Generation: 1},
		Spec:   v1.ServerSpec{Connection: connection},
		Status: v1.ServerStatus{ApprovedTools: []v1.ToolPin{pin}, Tools: []v1.Tool{{Name: pin.Name, Fingerprint: pin.Fingerprint}}}}
}

func (w *world) Get(ctx context.Context, key client.ObjectKey, obj client.Object, o ...client.GetOption) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return pinReader{obj: w.servers[key.Name]}.Get(ctx, key, obj, o...)
}

func (w *world) List(context.Context, client.ObjectList, ...client.ListOption) error { return nil }

func (w *world) Pins(ctx context.Context, server string) ServerPins {
	p := KubePins{Client: w, Namespace: "ambit-system"}.Pins(ctx, server)
	w.mu.Lock()
	defer w.mu.Unlock()
	p.ReadAt = w.readAt[server]
	return p
}

func (w *world) wait(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(d)
}

// read is a successful read of the controller that begins now.
func (w *world) read(server string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.readAt[server] = w.now
}

// change edits a Server and tells the guard, as its watch does.
func (w *world) change(server string, edit func(*v1.Server)) {
	w.mu.Lock()
	before := w.servers[server]
	after := before.DeepCopy()
	edit(after)
	w.servers[server] = after
	w.mu.Unlock()
	w.g.ServerEvents("ambit-system").OnUpdate(before, after)
}

func (w *world) approve(server, fingerprint string) {
	w.change(server, func(s *v1.Server) {
		s.Status.ApprovedTools = []v1.ToolPin{{Name: "get_customer", Fingerprint: fingerprint}}
		s.Status.Tools = []v1.Tool{{Name: "get_customer", Fingerprint: fingerprint}}
	})
}

func who(person, subject string) *structpb.Struct {
	md, _ := structpb.NewStruct(map[string]any{"person": person, "subject": subject, "groups": []any{}, "email": subject})
	return md
}

func (w *world) list(server, person, subject, next string, defs ...string) {
	w.t.Helper()
	body := `{"tools":[` + strings.Join(defs, ",") + `]` + next + `}`
	if _, err := w.g.CheckResponse(w.t.Context(), &extmcp.McpResponse{ServiceNames: []string{server}, Method: "tools/list", MetadataContext: who(person, subject), McpResponse: []byte(body)}); err != nil {
		w.t.Error(err)
	}
}

func (w *world) sees(server, person string, defs ...string) {
	w.t.Helper()
	w.list(server, person, person+"@example.com", "", defs...)
}

func (w *world) passes(server, person, subject, tool string) bool {
	w.t.Helper()
	res, err := w.g.CheckRequest(w.t.Context(), &extmcp.McpRequest{ServiceNames: []string{server}, Method: "tools/call", MetadataContext: who(person, subject), McpRequest: []byte(`{"name":"` + tool + `","arguments":{}}`)})
	if err != nil {
		w.t.Error(err)
	}
	return res.GetPass() != nil
}

func (w *world) allowed(server, person string) bool {
	w.t.Helper()
	return w.passes(server, person, person+"@example.com", "get_customer")
}

func (w *world) entries() (n int) {
	for _, m := range w.g.seen.servers {
		n += len(m.entries)
	}
	return n
}

func (w *world) want(server string, allowed bool, why string, persons ...string) {
	w.t.Helper()
	if len(persons) == 0 {
		persons = []string{"a"}
	}
	for _, p := range persons {
		if got := w.allowed(server, p); got != allowed {
			w.t.Errorf("%s: %s on %s allowed=%v", why, p, server, got)
		}
	}
}

// A shared server: an approved tool stays refused until the controller has read the tools later and then a list shows
// the approved definition.
func TestSharedEntryHoldsUntilALaterReadAndAList(t *testing.T) {
	w := newWorld(t)
	w.want("crm", true, "approved")
	w.read("crm")
	w.wait(time.Second)
	w.sees("crm", "a", otherDef)
	w.want("crm", false, "a list showed another definition", "a", "b")
	w.sees("crm", "b", approvedDef) // a second page, or an older list that finishes later
	w.want("crm", false, "a list without a later read does not remove the entry")
	w.wait(30 * time.Second)
	w.read("crm")
	w.sees("crm", "a", approvedDef)
	w.want("crm", false, "a read within the clock margin")
	w.wait(time.Minute)
	w.read("crm")
	w.want("crm", false, "a later read alone")
	w.sees("crm", "a", approvedDef)
	w.want("crm", true, "a later read and then the approved definition listed")
	if w.entries() != 0 {
		t.Errorf("%d entries left", w.entries())
	}
}

// A list in pages, two changes and pages listed at once.
func TestEntryEndsByTimeNotByPages(t *testing.T) {
	w := newWorld(t)
	w.list("github", "a", "a@example.com", `,"nextCursor":"2"`, approvedDef)
	w.sees("github", "a", otherDef)
	w.wait(2 * time.Minute)
	w.sees("github", "a", approvedDef)
	w.want("github", true, "a list in pages before, the approved definition two minutes later")

	w.sees("github", "a", otherDef)
	w.sees("github", "a", thirdDef)
	w.approve("github", fingerprintOf(thirdDef))
	w.wait(2 * time.Minute)
	w.sees("github", "a", thirdDef)
	w.want("github", true, "two changes, the newest approved and listed later")

	w.approve("github", good)
	w.list("github", "a", "a@example.com", `,"nextCursor":"2"`, otherDef)
	w.sees("github", "a", approvedDef)
	w.want("github", false, "page one with another definition, page two at once")
}

// An entry takes little, and a full memory does not sweep on every name.
func TestSeenBytesAndWorkAreBounded(t *testing.T) {
	w := newWorld(t)
	for i := range 30 {
		w.sees("crm", "a", strings.Replace(otherDef, "get_customer", fmt.Sprintf("%d%s", i, strings.Repeat("x", 1<<20)), 1))
	}
	size := 0
	for _, m := range w.g.seen.servers {
		for k, e := range m.entries {
			size += len(k.person) + len(k.tool) + len(e.fingerprint)
		}
	}
	if w.entries() != 30 || size >= 1<<20 {
		t.Errorf("%d entries, %d bytes", w.entries(), size)
	}

	w = newWorld(t)
	w.read("crm")
	var defs []string
	for i := range 40000 {
		defs = append(defs, fmt.Sprintf(`{"name":"t%d","inputSchema":{}}`, i))
	}
	took := func(server string) time.Duration {
		start := time.Now()
		w.sees(server, "a", defs...)
		return time.Since(start)
	}
	// "none" is no Server here: it has no UID, so nothing is remembered.
	plain := took("none")
	if full := took("crm"); full > 3*plain {
		t.Errorf("a full memory took %v, a Server without a UID %v", full, plain)
	}
}

func TestEntryGoesWithAnApprovalOfTheSeenDefinition(t *testing.T) {
	w := newWorld(t)
	for _, server := range []string{"crm", "github"} {
		w.sees(server, "a", otherDef)
		w.approve(server, "f3")
		w.want(server, false, "another definition approved")
		w.approve(server, other)
		w.want(server, true, "the seen definition approved")
	}
	if w.entries() != 0 {
		t.Errorf("%d entries left", w.entries())
	}
}

func TestTwoDefinitionsSeen(t *testing.T) {
	for name, lists := range map[string][][]string{"one list": {{approvedDef, otherDef}}, "two lists": {{otherDef}, {thirdDef}}} {
		w := newWorld(t)
		for _, l := range lists {
			w.sees("crm", "a", l...)
		}
		w.approve("crm", other)
		w.want("crm", false, name+": approving one of two does not remove the entry")
		w.wait(2 * time.Minute)
		w.read("crm")
		w.want("crm", false, name+": a later read alone")
		w.sees("crm", "a", otherDef) // the approved definition by now
		w.want("crm", true, name+": a later read and the approved definition listed")
	}
}

func TestUnknownNameIsRememberedToo(t *testing.T) {
	w := newWorld(t)
	w.sees("crm", "a", strings.Replace(otherDef, "get_customer", "export", 1))
	w.change("crm", func(s *v1.Server) {
		s.Status.ApprovedTools = append(s.Status.ApprovedTools, v1.ToolPin{Name: "export", Fingerprint: "f1"})
		s.Status.Tools = append(s.Status.Tools, v1.Tool{Name: "export", Fingerprint: "f1"})
	})
	if w.passes("crm", "a", "a@example.com", "export") {
		t.Error("a definition that was never approved was seen, and the call passed")
	}
}

func TestPerPersonEntries(t *testing.T) {
	w := newWorld(t)
	w.sees("github", "a", otherDef)
	w.want("github", false, "own list")
	w.want("github", true, "another person's list", "b")
	w.sees("github", "b", approvedDef)
	w.want("github", false, "another person's approved list")
	w.wait(2 * time.Minute)
	w.read("github") // the controller reads with the reader's account, not a's
	w.want("github", false, "a later read")
	w.sees("github", "a", approvedDef, approvedDef)
	w.want("github", false, "the name twice")
	w.sees("github", "a", otherDef)
	w.sees("github", "a", approvedDef)
	w.want("github", false, "own approved list at once")
	w.wait(2 * time.Minute)
	w.sees("github", "a", approvedDef)
	w.want("github", true, "own approved list")

}

func TestWhoTheCallerIs(t *testing.T) {
	w := newWorld(t)
	// An address with a new holder: the person IDs differ.
	w.list("github", "p-old", "kim@example.com", "", otherDef)
	if w.passes("github", "p-old", "kim@example.com", "get_customer") || !w.passes("github", "p-new", "kim@example.com", "get_customer") {
		t.Error("the entry follows the address, not the person")
	}
	// Tokens of another issuer: the gateway sends "external", the subject tells them apart.
	w.list("github", externalPerson, "lee@example.com", "", otherDef)
	if w.passes("github", externalPerson, "lee@example.com", "get_customer") {
		t.Error("external token: own list")
	}
	if !w.passes("github", externalPerson, "park@example.com", "get_customer") {
		t.Error("external token: another's list")
	}
	w.list("github", externalPerson, "park@example.com", "", approvedDef)
	if w.passes("github", externalPerson, "lee@example.com", "get_customer") {
		t.Error("another external person's list removed the entry")
	}
	// An Ambit key has its person.
	w.list("github", "p-key", "key@example.com", "", otherDef)
	if w.passes("github", "p-key", "key@example.com", "get_customer") {
		t.Error("key: own list")
	}
	// No identity: a per-person server refuses, a shared one does not need it.
	for _, c := range [][2]string{{"", "kim@example.com"}, {externalPerson, ""}, {"", ""}} {
		if w.passes("github", c[0], c[1], "get_customer") {
			t.Errorf("no identity %v: passed", c)
		}
		if !w.passes("crm", c[0], c[1], "get_customer") {
			t.Errorf("no identity %v: shared server refused", c)
		}
	}
	// Who the caller is comes from the gateway's metadata only, never from what the caller sends.
	res, err := w.g.CheckRequest(t.Context(), &extmcp.McpRequest{ServiceNames: []string{"github"}, Method: "tools/call", MetadataContext: who("p-old", "kim@example.com"),
		McpRequest: []byte(`{"name":"get_customer","person":"p-new","_meta":{"person":"p-new"},"arguments":{"person":"p-new"}}`)})
	if err != nil || res.GetPass() != nil {
		t.Errorf("res %v err %v", res, err)
	}
}

func TestFullForPersons(t *testing.T) {
	w := newWorld(t)
	w.g.seen.maxPersonal = 2
	before := testutil.ToFloat64(seenFull)
	for _, p := range []string{"a", "b", "c", "d"} {
		w.sees("github", p, otherDef)
	}
	if w.entries() != 3 || w.g.seen.personal != 2 { // two persons, and one entry for everyone else
		t.Fatalf("%d entries, %d personal", w.entries(), w.g.seen.personal)
	}
	if got := testutil.ToFloat64(seenFull) - before; got != 2 {
		t.Errorf("counted %v, want 2", got)
	}
	w.want("github", false, "full", "a", "b", "c", "d", "e")
	w.sees("github", "c", approvedDef)
	w.want("github", false, "one person's list does not remove what holds for everyone", "d")
	w.sees("crm", "a", otherDef) // a shared server does not count against this maximum
	w.want("crm", false, "shared")
	w.approve("github", "f3")
	w.approve("github", good)
	w.want("github", true, "a new approval is the way back", "c", "d", "e")
	w.want("github", false, "a's own entry stays", "a")

	w.sees("github", "c", otherDef)
	w.change("github", func(s *v1.Server) { s.Generation++ })
	w.want("github", true, "a change of the Server is a way back", "d")
}

func TestFullForAServer(t *testing.T) {
	for _, server := range []string{"crm", "github"} {
		w := newWorld(t)
		w.g.seen.maxPerServer = 2
		for _, name := range []string{"x", "y", "z"} {
			w.sees(server, "a", strings.Replace(otherDef, "get_customer", name, 1))
		}
		w.want(server, false, "full: every call is refused", "a", "b")
		w.wait(2 * time.Minute)
		w.read(server)
		w.want(server, server == "crm", "after a later read", "a")
		if server == "github" {
			w.approve("github", "f3")
			w.approve("github", good)
			w.want(server, true, "after a new approval")
		}
	}
}

func TestADeletedServerStartsEmpty(t *testing.T) {
	w := newWorld(t)
	events := w.g.ServerEvents("ambit-system")
	for name, remove := range map[string]func(*v1.Server){
		"deleted":                          func(s *v1.Server) { events.OnDelete(s) },
		"deleted while the watch was down": func(s *v1.Server) { events.OnDelete(toolscache.DeletedFinalStateUnknown{Obj: s}) },
		"made again":                       func(s *v1.Server) { n := s.DeepCopy(); n.UID = "new"; events.OnUpdate(s, n) },
	} {
		w.sees("crm", "a", otherDef)
		w.sees("github", "a", otherDef)
		remove(w.servers["crm"])
		remove(w.servers["github"])
		if w.entries() != 0 || w.g.seen.personal != 0 {
			t.Errorf("%s: %d entries, %d personal", name, w.entries(), w.g.seen.personal)
		}
	}
	// A new Server of the same name has another UID, so it starts empty without the event too.
	w.sees("crm", "a", otherDef)
	w.add("crm", "")
	w.want("crm", true, "a new Server")
}

func TestAToolThatIsNotApprovedAnyMore(t *testing.T) {
	w := newWorld(t)
	w.sees("crm", "a", otherDef)
	w.sees("github", "a", otherDef)
	for _, server := range []string{"crm", "github"} {
		w.change(server, func(s *v1.Server) { s.Status.ApprovedTools = nil; s.Status.Tools = nil })
	}
	if w.entries() != 0 {
		t.Errorf("%d entries left", w.entries())
	}
}

// Lists, calls, approvals and new reads at the same time (run with -race).
func TestSeenConcurrently(t *testing.T) {
	w := newWorld(t)
	w.g.seen.maxPersonal, w.g.seen.maxPerServer = 3, 5
	var wg sync.WaitGroup
	for i := range 4 {
		person := fmt.Sprintf("p%d", i)
		for _, f := range []func(n int){
			func(n int) {
				w.sees([]string{"crm", "github"}[n%2], person, []string{approvedDef, otherDef, thirdDef}[n%3])
			},
			func(n int) { w.allowed([]string{"crm", "github"}[n%2], person) },
			func(n int) { w.approve([]string{"crm", "github"}[n%2], []string{good, other}[n/2%2]) },
			func(int) { w.wait(time.Minute); w.read("crm") },
		} {
			wg.Go(func() {
				for n := range 50 {
					f(n)
				}
			})
		}
	}
	wg.Wait()
}

// Other names that fill the memory first do not let a later read alone end the refusal of an approved tool.
func TestApprovedToolIsRememberedWhenFull(t *testing.T) {
	w := newWorld(t)
	w.g.seen.maxPerServer = 2
	var defs []string
	for _, name := range []string{"x", "y", "z"} {
		defs = append(defs, strings.Replace(otherDef, "get_customer", name, 1))
	}
	w.sees("crm", "a", append(defs, otherDef)...)
	w.wait(2 * time.Minute)
	w.read("crm")
	w.want("crm", false, "a later read alone")
	w.sees("crm", "b", approvedDef)
	w.want("crm", true, "a later read and then a list")
}
