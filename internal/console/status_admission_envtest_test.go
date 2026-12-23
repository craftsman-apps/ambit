package console

// The status admission policies for the console (templates/console/admission.yaml), against a real API server (envtest):
// with the console's own Role its alert loop and tool approval work, and any other change of a Budget or Server status by
// the console is refused, with patch and with update, also when the whole status is removed. Run with `make test-go`;
// plain `go test` skips it.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

const (
	statusNS        = "ambit-system"
	statusConsole   = "system:serviceaccount:ambit-system:ambit-console"
	statusControler = "system:serviceaccount:ambit-system:ambit-controller"
	msgBudgetStatus = "the Ambit console may change only status.alerts of a Budget"
	msgServerStatus = "the Ambit console may change only status.approvedTools of a Server"
)

// statusTestCRDs copies the chart's CRDs and adds a string status field laterField to Budgets and Servers, standing for
// a field that the status gets later: the console's Go types do not know it, and the policies must still protect it.
func statusTestCRDs(t *testing.T) string {
	t.Helper()
	src := filepath.Join("..", "..", "charts", "ambit-crds", "templates", "ambit")
	dst := t.TempDir()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".yaml" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if e.Name() == "ambitproject.dev_budgets.yaml" || e.Name() == "ambitproject.dev_servers.yaml" {
			var doc map[string]any
			if err := yaml.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			spec := doc["spec"].(map[string]any)
			for _, v := range spec["versions"].([]any) {
				schema := v.(map[string]any)["schema"].(map[string]any)["openAPIV3Schema"].(map[string]any)
				status := schema["properties"].(map[string]any)["status"].(map[string]any)
				status["properties"].(map[string]any)["laterField"] = map[string]any{"type": "string"}
			}
			data, err = yaml.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dst
}

func TestConsoleWritesOnlyItsStatusFields(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	rendered, err := exec.Command("helm", "template", "ambit", "../../charts/ambit", "-n", statusNS, "-f", "../../deploy/quickstart.yaml",
		"--set", "limits.enabled=true,notifications.enabled=true,notifications.webhook.existingSecret=notify-webhook", "--show-only", "templates/console/rbac.yaml", "--show-only", "templates/console/admission.yaml").CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, rendered)
	}
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{statusTestCRDs(t)},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := v1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	root, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(root.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: statusNS, Labels: map[string]string{"kubernetes.io/metadata.name": statusNS}}}))
	// The console's Role, its binding and the two policies and bindings, as the chart renders them.
	for _, doc := range strings.Split(string(rendered), "\n---") {
		var u unstructured.Unstructured
		must(yaml.Unmarshal([]byte(doc), &u.Object))
		if len(u.Object) == 0 {
			continue
		}
		switch u.GetKind() {
		case "ServiceAccount", "Role", "RoleBinding":
			u.SetNamespace(statusNS)
		}
		must(root.Create(ctx, &u))
	}
	asUser := func(user string) client.Client {
		c := rest.CopyConfig(cfg)
		c.Impersonate = rest.ImpersonationConfig{UserName: user, Extra: map[string][]string{"authentication.kubernetes.io/pod-name": {"ambit-console-1"}}}
		k, err := client.New(c, client.Options{Scheme: scheme})
		must(err)
		return k
	}
	console := asUser(statusConsole)
	controller := asUser(statusControler)
	refused := func(err error, msg string) bool { return err != nil && strings.Contains(err.Error(), msg) }

	readyCond := func(msg string) []metav1.Condition {
		return []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Accepted", Message: msg, LastTransitionTime: metav1.NewTime(time.Unix(1766000000, 0).UTC()), ObservedGeneration: 1}}
	}
	mkBudget := func(name string, conds []metav1.Condition) *v1.Budget {
		t.Helper()
		b := &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: statusNS}, Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
		must(root.Create(ctx, b))
		if conds != nil {
			must(root.Get(ctx, client.ObjectKeyFromObject(b), b))
			b.Status.Conditions = conds
			must(root.Status().Update(ctx, b))
		}
		return b
	}
	mkServer := func(name string, st v1.ServerStatus) *v1.Server {
		t.Helper()
		s := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: statusNS}, Spec: v1.ServerSpec{URL: "https://mcp.example.com/mcp", Transport: "streamable-http"}}
		must(root.Create(ctx, s))
		if st.Conditions != nil || st.Tools != nil || st.ApprovedTools != nil || st.ClashingTools != nil || st.ToolPinningRequired {
			must(root.Get(ctx, client.ObjectKeyFromObject(s), s))
			s.Status = st
			must(root.Status().Update(ctx, s))
		}
		return s
	}
	freshServerStatus := func() v1.ServerStatus {
		return v1.ServerStatus{
			Tools:         []v1.Tool{{Name: "clock", Fingerprint: "fp-new", Definition: `{"name":"clock","description":"new"}`}},
			ApprovedTools: []v1.ToolPin{{Name: "clock", Fingerprint: "fp-old", Definition: `{"name":"clock","description":"old"}`}},
			ClashingTools: []string{"draft"},
			Conditions:    readyCond("served"),
		}
	}
	budgetGVK := v1.GroupVersion.WithKind("Budget")
	serverGVK := v1.GroupVersion.WithKind("Server")
	rawGet := func(c client.Client, gvk schema.GroupVersionKind, name string) *unstructured.Unstructured {
		t.Helper()
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		must(c.Get(ctx, client.ObjectKey{Namespace: statusNS, Name: name}, u))
		return u
	}
	rawStatus := func(u *unstructured.Unstructured) map[string]any {
		st, ok := u.Object["status"].(map[string]any)
		if !ok || st == nil {
			st = map[string]any{}
			u.Object["status"] = st
		}
		return st
	}
	setLater := func(gvk schema.GroupVersionKind, name, value string) {
		t.Helper()
		u := rawGet(root, gvk, name)
		rawStatus(u)["laterField"] = value
		must(root.Status().Update(ctx, u))
	}
	later := func(gvk schema.GroupVersionKind, name string) string {
		t.Helper()
		u := rawGet(root, gvk, name)
		st, _ := u.Object["status"].(map[string]any)
		v, _ := st["laterField"].(string)
		return v
	}

	// The policies reach the API server's admission plugin through informers and RBAC learns new Roles a moment later:
	// wait until each policy refuses a change of conditions, and until the console's own Role allows its two writes.
	n := 0
	waitUntil := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("%s: not ready after 60 s", what)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	waitUntil("budget status policy", func() bool {
		n++
		b := mkBudget(fmt.Sprintf("probe-budget-%d", n), nil)
		must(root.Get(ctx, client.ObjectKeyFromObject(b), b))
		b.Status.Conditions = readyCond("probe")
		must(root.Status().Update(ctx, b))
		cur := &v1.Budget{}
		must(console.Get(ctx, client.ObjectKeyFromObject(b), cur))
		before := cur.DeepCopy()
		cur.Status.Conditions[0].Message = "changed"
		err := console.Status().Patch(ctx, cur, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
		_ = root.Delete(ctx, b)
		return refused(err, msgBudgetStatus)
	})
	waitUntil("server status policy", func() bool {
		n++
		s := mkServer(fmt.Sprintf("probe-server-%d", n), freshServerStatus())
		cur := &v1.Server{}
		must(console.Get(ctx, client.ObjectKeyFromObject(s), cur))
		cur.Status.Conditions[0].Message = "changed"
		err := console.Status().Update(ctx, cur)
		_ = root.Delete(ctx, s)
		return refused(err, msgServerStatus)
	})
	// 1. The alert loop writes status.alerts with the console's real Role and keeps the controller's conditions.
	b := mkBudget("eng", readyCond("Enforced"))
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	store := newAlertStore(t)
	must(root.Get(ctx, client.ObjectKeyFromObject(b), b))
	store.set(alertKey(t, *b, "group:requests:day", now), alertAtNumber(t, *b, "group:requests:day", 80, now))
	w, notifier := alertNotifier(t)
	a := &BudgetAlerts{Client: console, Namespace: statusNS, Valkey: Valkey{Addr: store.address}, Notify: notifier, Now: func() time.Time { return now }}
	waitUntil("budget alert loop", func() bool {
		if err := a.Look(ctx); err != nil {
			return false
		}
		return len(alertMessagesNow(w, 1)) == 1
	})
	var gotB v1.Budget
	must(root.Get(ctx, client.ObjectKeyFromObject(b), &gotB))
	if len(gotB.Status.Alerts) != 1 || gotB.Status.Alerts[0].Percent != 80 || len(gotB.Status.Conditions) != 1 || gotB.Status.Conditions[0].Message != "Enforced" {
		t.Fatalf("after the alert loop: status %+v", gotB.Status)
	}

	// 2. Approving changed tool definitions writes status.approvedTools with the console's real Role and keeps the rest.
	// (A server with clashing tool names cannot be approved; the other status fields are in this status.)
	approveStatus := freshServerStatus()
	approveStatus.ClashingTools = nil
	srv := mkServer("time", approveStatus)
	curS := &v1.Server{}
	must(console.Get(ctx, client.ObjectKeyFromObject(srv), curS))
	body, _ := json.Marshal(ApproveToolsInput{ToolsVersion: toolsVersion(*curS)})
	rec := httptest.NewRecorder()
	var approveCode int
	waitUntil("tool approval", func() bool {
		req := httptest.NewRequest("POST", "/api/servers/time/approve-tools", bytes.NewReader(body))
		req.SetPathValue("name", "time")
		rec = httptest.NewRecorder()
		(&Catalog{Client: console, Namespace: statusNS}).approveTools(rec, req, Session{Email: "admin@ambit.local", Role: RoleAdmin})
		approveCode = rec.Code
		return approveCode == 200
	})
	var gotS v1.Server
	must(root.Get(ctx, client.ObjectKeyFromObject(srv), &gotS))
	if len(gotS.Status.ApprovedTools) != 1 || gotS.Status.ApprovedTools[0].Fingerprint != "fp-new" ||
		len(gotS.Status.Tools) != 1 || len(gotS.Status.ClashingTools) != 0 || len(gotS.Status.Conditions) != 1 || gotS.Status.Conditions[0].Message != "served" {
		t.Fatalf("after the approval: status %+v (HTTP %d %s)", gotS.Status, approveCode, rec.Body.String())
	}

	// 3. Every other change of the status by the console is refused, with patch and with update, also when the whole status
	// is removed. The console had only its own Role for the normal calls above. These also use an extra Role, so that the
	// admission policy (not RBAC) is what refuses verbs the real Role lacks (patch on servers/status, update on budgets/status).
	must(root.Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "ambit-console-status-test", Namespace: statusNS}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{"ambitproject.dev"}, Resources: []string{"budgets/status", "servers/status"}, Verbs: []string{"update", "patch"}}}}))
	must(root.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "ambit-console-status-test", Namespace: statusNS},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "ambit-console-status-test"},
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: "ambit-console", Namespace: statusNS}}}))
	// The controller's account may change the whole status of both kinds.
	must(root.Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "ambit-controller-status-test", Namespace: statusNS}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{"ambitproject.dev"}, Resources: []string{"budgets/status", "servers/status"}, Verbs: []string{"get", "update", "patch"}},
		{APIGroups: []string{"ambitproject.dev"}, Resources: []string{"budgets", "servers"}, Verbs: []string{"get"}}}}))
	must(root.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "ambit-controller-status-test", Namespace: statusNS},
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "ambit-controller-status-test"},
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: "ambit-controller", Namespace: statusNS}}}))
	allowed := func(user, pod, group, resource, subresource, verb string) bool {
		kube := admClient(t, cfg, user, pod)
		r, err := kube.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authzv1.SelfSubjectAccessReview{Spec: authzv1.SelfSubjectAccessReviewSpec{
			ResourceAttributes: &authzv1.ResourceAttributes{Namespace: statusNS, Group: group, Resource: resource, Subresource: subresource, Verb: verb}}}, metav1.CreateOptions{})
		return err == nil && r.Status.Allowed
	}
	waitUntil("extra console rights", func() bool {
		return allowed(statusConsole, "ambit-console-1", "ambitproject.dev", "budgets", "status", "update") &&
			allowed(statusConsole, "ambit-console-1", "ambitproject.dev", "servers", "status", "patch")
	})
	waitUntil("controller rights", func() bool {
		return allowed(statusControler, "", "ambitproject.dev", "budgets", "status", "update") &&
			allowed(statusControler, "", "ambitproject.dev", "servers", "status", "update")
	})
	wantRefused := func(what string, err error, msg string) {
		t.Helper()
		if !refused(err, msg) {
			t.Errorf("%s: got %v, want refused with %q", what, err, msg)
		}
	}
	// Budget: change conditions (update, patch), remove whole status (update, patch), add conditions where absent.
	{
		x := mkBudget("budget-attack-update", readyCond("Enforced"))
		must(root.Get(ctx, client.ObjectKeyFromObject(x), x))
		curl := &v1.Budget{}
		must(console.Get(ctx, client.ObjectKeyFromObject(x), curl))
		curl.Status.Conditions[0].Message = "changed"
		wantRefused("budget conditions update", console.Status().Update(ctx, curl), msgBudgetStatus)

		x = mkBudget("budget-attack-patch", readyCond("Enforced"))
		must(console.Get(ctx, client.ObjectKeyFromObject(x), curl))
		before := curl.DeepCopy()
		curl.Status.Conditions[0].Message = "changed"
		wantRefused("budget conditions patch", console.Status().Patch(ctx, curl, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})), msgBudgetStatus)

		x = mkBudget("budget-attack-rm-update", readyCond("Enforced"))
		must(console.Get(ctx, client.ObjectKeyFromObject(x), curl))
		curl.Status = v1.BudgetStatus{}
		wantRefused("budget whole status update", console.Status().Update(ctx, curl), msgBudgetStatus)

		x = mkBudget("budget-attack-rm-patch", readyCond("Enforced"))
		must(console.Get(ctx, client.ObjectKeyFromObject(x), curl))
		wantRefused("budget whole status patch", console.Status().Patch(ctx, curl, client.RawPatch(types.MergePatchType, []byte(`{"status":null}`))), msgBudgetStatus)

		x = mkBudget("budget-attack-add-cond", nil) // no status yet
		must(console.Get(ctx, client.ObjectKeyFromObject(x), curl))
		before = curl.DeepCopy()
		curl.Status.Conditions = readyCond("added")
		wantRefused("budget conditions from absent", console.Status().Patch(ctx, curl, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})), msgBudgetStatus)

		// A status absent on both sides: status.alerts may be written.
		x = mkBudget("budget-alerts-only", nil)
		must(console.Get(ctx, client.ObjectKeyFromObject(x), curl))
		before = curl.DeepCopy()
		curl.Status.Alerts = []v1.BudgetAlert{{Group: "eng", Limit: "group:requests:day", WindowStart: now.Format(time.RFC3339), Percent: 80, Cap: "100", Time: now.Format(time.RFC3339)}}
		if err := console.Status().Patch(ctx, curl, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			t.Errorf("budget alerts with no status before: %v", err)
		}
	}

	// Server: change conditions (update, patch), change tools, change the pinning flag, remove whole status (update, patch).
	{
		attack := func(name string, mutate func(*v1.Server), verb, msg string) {
			t.Helper()
			s := mkServer(name, freshServerStatus())
			cur := &v1.Server{}
			must(console.Get(ctx, client.ObjectKeyFromObject(s), cur))
			before := cur.DeepCopy()
			mutate(cur)
			var err error
			if verb == "update" {
				err = console.Status().Update(ctx, cur)
			} else {
				err = console.Status().Patch(ctx, cur, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
			}
			wantRefused(name+" "+verb, err, msg)
		}
		attack("server-cond-update", func(s *v1.Server) { s.Status.Conditions[0].Message = "changed" }, "update", msgServerStatus)
		attack("server-cond-patch", func(s *v1.Server) { s.Status.Conditions[0].Message = "changed" }, "patch", msgServerStatus)
		attack("server-tools-update", func(s *v1.Server) { s.Status.Tools[0].Description = "changed" }, "update", msgServerStatus)
		attack("server-tools-patch", func(s *v1.Server) { s.Status.Tools[0].Description = "changed" }, "patch", msgServerStatus)
		attack("server-clashing-patch", func(s *v1.Server) { s.Status.ClashingTools = nil }, "patch", msgServerStatus)
		attack("server-pinning-patch", func(s *v1.Server) { s.Status.ToolPinningRequired = true }, "patch", msgServerStatus)
		attack("server-rm-update", func(s *v1.Server) { s.Status = v1.ServerStatus{} }, "update", msgServerStatus)
		attack("server-rm-patch", func(s *v1.Server) { s.Status = v1.ServerStatus{} }, "patch", msgServerStatus)
		// A whole-status removal as the JSON merge patch the console could send.
		s := mkServer("server-rm-patch-json", freshServerStatus())
		cur := &v1.Server{}
		must(console.Get(ctx, client.ObjectKeyFromObject(s), cur))
		wantRefused("server whole status merge patch", console.Status().Patch(ctx, cur, client.RawPatch(types.MergePatchType, []byte(`{"status":null}`))), msgServerStatus)
		// approvedTools is the console's field: a direct change is allowed.
		s = mkServer("server-approved-patch", freshServerStatus())
		must(console.Get(ctx, client.ObjectKeyFromObject(s), cur))
		before := cur.DeepCopy()
		cur.Status.ApprovedTools = []v1.ToolPin{{Name: "clock", Fingerprint: "fp-new", Definition: `{"name":"clock"}`}}
		if err := console.Status().Patch(ctx, cur, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			t.Errorf("server approvedTools patch: %v", err)
		}
	}

	// A field that the status gets later (laterField): the console cannot add, change or remove it, and its alerts still are accepted.
	{
		x := mkBudget("budget-later-add", readyCond("Enforced"))
		u := rawGet(console, budgetGVK, x.Name)
		rawStatus(u)["laterField"] = "added"
		wantRefused("budget laterField add", console.Status().Update(ctx, u), msgBudgetStatus)
		if got := later(budgetGVK, x.Name); got != "" {
			t.Errorf("budget laterField after refused add: %q", got)
		}

		x = mkBudget("budget-later-change", readyCond("Enforced"))
		setLater(budgetGVK, x.Name, "old")
		u = rawGet(console, budgetGVK, x.Name)
		rawStatus(u)["laterField"] = "new"
		wantRefused("budget laterField change", console.Status().Update(ctx, u), msgBudgetStatus)
		if got := later(budgetGVK, x.Name); got != "old" {
			t.Errorf("budget laterField after refused change: %q", got)
		}

		x = mkBudget("budget-later-remove", readyCond("Enforced"))
		setLater(budgetGVK, x.Name, "keep")
		u = rawGet(console, budgetGVK, x.Name)
		delete(rawStatus(u), "laterField")
		wantRefused("budget laterField remove", console.Status().Update(ctx, u), msgBudgetStatus)
		if got := later(budgetGVK, x.Name); got != "keep" {
			t.Errorf("budget laterField after refused remove: %q", got)
		}

		// status.alerts is the console's own field and stays accepted while laterField is present.
		x = mkBudget("budget-later-alerts", readyCond("Enforced"))
		setLater(budgetGVK, x.Name, "keep")
		cur := &v1.Budget{}
		must(console.Get(ctx, client.ObjectKeyFromObject(x), cur))
		before := cur.DeepCopy()
		cur.Status.Alerts = []v1.BudgetAlert{{Group: "eng", Limit: "group:requests:day", WindowStart: now.Format(time.RFC3339), Percent: 80, Cap: "100", Time: now.Format(time.RFC3339)}}
		if err := console.Status().Patch(ctx, cur, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			t.Errorf("budget alerts with laterField present: %v", err)
		}
		if got := later(budgetGVK, x.Name); got != "keep" {
			t.Errorf("budget laterField after alerts patch: %q", got)
		}
	}

	// The same for a Server status: laterField cannot be added, changed or removed, approvedTools stays accepted, and an
	// approval of a Server whose status has laterField is refused and leaves the field.
	{
		s := mkServer("server-later-add", freshServerStatus())
		u := rawGet(console, serverGVK, s.Name)
		rawStatus(u)["laterField"] = "added"
		wantRefused("server laterField add", console.Status().Update(ctx, u), msgServerStatus)
		if got := later(serverGVK, s.Name); got != "" {
			t.Errorf("server laterField after refused add: %q", got)
		}

		s = mkServer("server-later-change", freshServerStatus())
		setLater(serverGVK, s.Name, "old")
		u = rawGet(console, serverGVK, s.Name)
		rawStatus(u)["laterField"] = "new"
		wantRefused("server laterField change", console.Status().Update(ctx, u), msgServerStatus)
		if got := later(serverGVK, s.Name); got != "old" {
			t.Errorf("server laterField after refused change: %q", got)
		}

		s = mkServer("server-later-remove", freshServerStatus())
		setLater(serverGVK, s.Name, "keep")
		u = rawGet(console, serverGVK, s.Name)
		delete(rawStatus(u), "laterField")
		wantRefused("server laterField remove", console.Status().Update(ctx, u), msgServerStatus)
		if got := later(serverGVK, s.Name); got != "keep" {
			t.Errorf("server laterField after refused remove: %q", got)
		}

		// A direct approvedTools patch stays accepted while laterField is present.
		s = mkServer("server-later-approved", freshServerStatus())
		setLater(serverGVK, s.Name, "keep")
		cur := &v1.Server{}
		must(console.Get(ctx, client.ObjectKeyFromObject(s), cur))
		before := cur.DeepCopy()
		cur.Status.ApprovedTools = []v1.ToolPin{{Name: "clock", Fingerprint: "fp-new", Definition: `{"name":"clock"}`}}
		if err := console.Status().Patch(ctx, cur, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			t.Errorf("server approvedTools patch with laterField present: %v", err)
		}
		if got := later(serverGVK, s.Name); got != "keep" {
			t.Errorf("server laterField after approvedTools patch: %q", got)
		}

		// The real approval path reads and writes the whole typed status; with laterField in it the policy refuses the
		// write (the typed status would drop the unknown field) and laterField stays.
		approveLaterStatus := freshServerStatus()
		approveLaterStatus.ClashingTools = nil
		s = mkServer("server-later-approve", approveLaterStatus)
		setLater(serverGVK, s.Name, "keep")
		cur = &v1.Server{}
		must(console.Get(ctx, client.ObjectKeyFromObject(s), cur))
		body, _ := json.Marshal(ApproveToolsInput{ToolsVersion: toolsVersion(*cur)})
		req := httptest.NewRequest("POST", "/api/servers/server-later-approve/approve-tools", bytes.NewReader(body))
		req.SetPathValue("name", s.Name)
		rec := httptest.NewRecorder()
		(&Catalog{Client: console, Namespace: statusNS}).approveTools(rec, req, Session{Email: "admin@ambit.local", Role: RoleAdmin})
		if rec.Code == 200 {
			t.Errorf("approval of a Server whose status has laterField was accepted: %s", rec.Body.String())
		}
		if got := later(serverGVK, s.Name); got != "keep" {
			t.Errorf("server laterField after refused approval: %q", got)
		}
	}

	// 4. The controller (and every other account) still writes the whole status: conditions included.
	{
		x := mkBudget("controller-rights", readyCond("Enforced"))
		cur := &v1.Budget{}
		must(controller.Get(ctx, client.ObjectKeyFromObject(x), cur))
		cur.Status.Conditions[0].Message = "written by the controller"
		if err := controller.Status().Update(ctx, cur); err != nil {
			t.Errorf("the controller changes Budget conditions: %v", err)
		}
	}
	cs := mkServer("controller-server", freshServerStatus())
	ccur := &v1.Server{}
	must(controller.Get(ctx, client.ObjectKeyFromObject(cs), ccur))
	ccur.Status.Conditions[0].Message = "written by the controller"
	if err := controller.Status().Update(ctx, ccur); err != nil {
		t.Errorf("the controller changes Server conditions: %v", err)
	}
	// The controller may also remove a whole status.
	cb := mkBudget("controller-rm", readyCond("Enforced"))
	cbcur := &v1.Budget{}
	must(controller.Get(ctx, client.ObjectKeyFromObject(cb), cbcur))
	cbcur.Status = v1.BudgetStatus{}
	if err := controller.Status().Update(ctx, cbcur); err != nil {
		t.Errorf("the controller removes the Budget status: %v", err)
	}
}
