package console

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/console/notify"
	"github.com/craftsman-apps/ambit/internal/controller"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"
)

// pauseBudgetStatusClient pauses the real controller's status Update of one Budget after it has read the old status,
// so a test can make the console loop write the alerts first and prove the controller's full status Update neither
// overwrites them nor loses its own conditions on retry.
type pauseBudgetStatusClient struct {
	client.Client
	name    string
	once    sync.Once
	arrived chan struct{}
	release chan struct{}
}

func (p *pauseBudgetStatusClient) Status() client.SubResourceWriter {
	return &pauseBudgetStatusWriter{SubResourceWriter: p.Client.Status(), p: p}
}

type pauseBudgetStatusWriter struct {
	client.SubResourceWriter
	p *pauseBudgetStatusClient
}

func (w *pauseBudgetStatusWriter) Update(ctx context.Context, obj client.Object, opts ...client.SubResourceUpdateOption) error {
	if obj.GetName() == w.p.name {
		w.p.once.Do(func() {
			if w.p.arrived != nil {
				close(w.p.arrived)
			}
			if w.p.release != nil {
				<-w.p.release
			}
		})
	}
	return w.SubResourceWriter.Update(ctx, obj, opts...)
}

func TestBudgetAlertsEnvtest(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "charts", "ambit-crds", "templates", "ambit"), filepath.Join("..", "..", "deploy", "crds")},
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
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	mkns := func(name string) {
		if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("two loops send one message and a restart sends nothing again", func(t *testing.T) {
		ns := "budget-alerts-two"
		mkns(ns)
		now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
		b := &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns},
			Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
		if err := c.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		store := newAlertStore(t)
		store.set(alertKey(t, *b, "group:requests:day", now), alertAtNumber(t, *b, "group:requests:day", 80, now))
		w, n := alertNotifier(t)
		nowVar := now
		one := &BudgetAlerts{Client: c, Namespace: ns, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
		two := &BudgetAlerts{Client: c, Namespace: ns, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		for _, a := range []*BudgetAlerts{one, two} {
			wg.Add(1)
			go func(a *BudgetAlerts) {
				defer wg.Done()
				<-start
				errs <- a.Look(ctx)
			}(a)
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		got := alertMessagesNow(w, 1)
		time.Sleep(100 * time.Millisecond)
		if len(w.messages()) != 1 || got[0].Event != notify.BudgetWarning || got[0].Percent != 80 {
			t.Fatalf("two loops sent %+v", w.messages())
		}
		var stored v1.Budget
		if err := c.Get(ctx, client.ObjectKeyFromObject(b), &stored); err != nil {
			t.Fatal(err)
		}
		if len(stored.Status.Alerts) != 1 || stored.Status.Alerts[0].Percent != 80 {
			t.Fatalf("alerts %+v", stored.Status.Alerts)
		}
		// A new loop (after a restart) sends nothing again.
		nowVar = nowVar.Add(time.Hour)
		restarted := &BudgetAlerts{Client: c, Namespace: ns, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
		if err := restarted.Look(ctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		if msgs := w.messages(); len(msgs) != 1 {
			t.Fatalf("restart sent %+v", msgs)
		}
	})

	t.Run("the controller and the loop write the status at the same time and both parts stay", func(t *testing.T) {
		ns := "budget-alerts-ctrl"
		mkns(ns)
		now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
		b := &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "ops", Namespace: ns},
			Spec: v1.BudgetSpec{Group: "ops", GroupDollarsPerDay: "5"}}
		if err := c.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		store := newAlertStore(t)
		store.set(alertKey(t, *b, "group:dollars:day", now), alertAtNumber(t, *b, "group:dollars:day", 80, now))
		w, n := alertNotifier(t)
		nowVar := now
		a := &BudgetAlerts{Client: c, Namespace: ns, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return nowVar }}
		paused := &pauseBudgetStatusClient{Client: c, name: "ops", arrived: make(chan struct{}), release: make(chan struct{})}
		r := &controller.Reconciler{Client: paused, Live: c, Namespace: ns, Route: controller.RouteRef{Name: "ambit-llm"},
			RateLimit: controller.RateLimit{Service: "ambit-ratelimit", Port: 8081, FailureMode: "FailOpen"}}
		ctrlErr := make(chan error, 1)
		go func() {
			_, err := r.Reconcile(ctx, reconcile.Request{})
			ctrlErr <- err
		}()
		select {
		case <-paused.arrived:
		case err := <-ctrlErr:
			if err == nil {
				t.Fatal("the controller finished without reaching the Budget status write")
			}
			t.Fatalf("the controller did not reach the Budget status write: %v", err)
		case <-time.After(60 * time.Second):
			t.Fatal("the controller did not reach the Budget status write")
		}
		// While the controller holds the old status, the loop writes the alert and sends its message.
		if err := a.Look(ctx); err != nil {
			t.Fatal(err)
		}
		if got := alertMessagesNow(w, 1); len(got) != 1 {
			t.Fatalf("messages %+v", got)
		}
		close(paused.release)
		<-ctrlErr // the controller's stale full status update conflicts
		// Like its own retry loop, the controller runs again on the fresh status: the conditions stay, the alerts stay.
		var haveConditions bool
		for range 10 {
			if _, err := r.Reconcile(ctx, reconcile.Request{}); err != nil {
				if strings.Contains(err.Error(), "conflict") {
					time.Sleep(10 * time.Millisecond)
					continue
				}
				t.Fatalf("controller reconcile: %v", err)
			}
			var stored v1.Budget
			if err := c.Get(ctx, client.ObjectKeyFromObject(b), &stored); err != nil {
				t.Fatal(err)
			}
			haveConditions = len(stored.Status.Conditions) > 0 && len(stored.Status.Alerts) == 1
			if haveConditions {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		var stored v1.Budget
		if err := c.Get(ctx, client.ObjectKeyFromObject(b), &stored); err != nil {
			t.Fatal(err)
		}
		if len(stored.Status.Conditions) == 0 || len(stored.Status.Alerts) != 1 || stored.Status.Alerts[0].Percent != 80 {
			t.Fatalf("status after both writes: conditions %+v alerts %+v", stored.Status.Conditions, stored.Status.Alerts)
		}
		// And a later loop patch keeps the controller's conditions.
		nowVar = nowVar.Add(time.Hour)
		store.set(alertKey(t, *b, "group:dollars:day", nowVar), alertAtNumber(t, *b, "group:dollars:day", 100, nowVar))
		if err := a.Look(ctx); err != nil {
			t.Fatal(err)
		}
		if err := c.Get(ctx, client.ObjectKeyFromObject(b), &stored); err != nil {
			t.Fatal(err)
		}
		if len(stored.Status.Conditions) == 0 || len(stored.Status.Alerts) != 2 {
			t.Fatalf("after later loop write: conditions %+v alerts %+v", stored.Status.Conditions, stored.Status.Alerts)
		}
	})

	t.Run("the CRD validates alertAtPercent", func(t *testing.T) {
		ns := "budget-alerts-crd"
		mkns(ns)
		valid := []int32{1, 50, 100}
		mk := func(name string, pct []int32) error {
			b := &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
				Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](10), AlertAtPercent: pct}}
			return c.Create(ctx, b)
		}
		if err := mk("ok", valid); err != nil {
			t.Fatalf("valid alertAtPercent rejected: %v", err)
		}
		for name, pct := range map[string][]int32{
			"too many":  {1, 2, 3, 4},
			"zero":      {0},
			"over":      {101},
			"duplicate": {80, 80},
		} {
			if err := mk("bad-"+strings.ReplaceAll(name, " ", "-"), pct); err == nil || !strings.Contains(err.Error(), "alertAtPercent") {
				t.Errorf("%s: want an alertAtPercent validation error, got %v", name, err)
			}
		}
	})

	t.Run("the CRD refuses dates with small letters", func(t *testing.T) {
		ns := "budget-alerts-dates"
		mkns(ns)
		b := &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "dates", Namespace: ns},
			Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](10)}}
		if err := c.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct{ name, start, stamp string }{
			{"small t and z in windowStart", "2026-12-01t00:00:00z", "2026-12-19T10:00:00Z"},
			{"small t and z in time", "2026-12-01T00:00:00Z", "2026-12-19t10:00:00z"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var cur v1.Budget
				if err := c.Get(ctx, client.ObjectKeyFromObject(b), &cur); err != nil {
					t.Fatal(err)
				}
				cur.Status.Alerts = []v1.BudgetAlert{{Group: "eng", Limit: "group:requests:day", WindowStart: tc.start,
					Percent: 80, Cap: "10", Time: tc.stamp}}
				err := c.Status().Update(ctx, &cur)
				if err == nil || !strings.Contains(err.Error(), "windowStart") && !strings.Contains(err.Error(), "time") {
					t.Fatalf("small letters accepted: %v", err)
				}
			})
		}
	})
}

// An ambit-crds chart that was not upgraded has a Budget CRD without status.alerts: the API server drops the field
// and answers the patch with success. The loop must not send a message every minute; it reads the Budget back, logs
// once and sends nothing until the CRD has status.alerts.
func TestBudgetAlertsEnvtestOldCRDWithoutAlerts(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "charts", "ambit-crds", "templates", "ambit", "ambitproject.dev_budgets.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var crd map[string]any
	if err := yaml.Unmarshal(raw, &crd); err != nil {
		t.Fatal(err)
	}
	versions := crd["spec"].(map[string]any)["versions"].([]any)
	schema := versions[0].(map[string]any)["schema"].(map[string]any)["openAPIV3Schema"].(map[string]any)
	statusProps := schema["properties"].(map[string]any)["status"].(map[string]any)["properties"].(map[string]any)
	if _, ok := statusProps["alerts"]; !ok {
		t.Fatal("the Budget CRD has no status.alerts to remove")
	}
	delete(statusProps, "alerts")
	out, err := yaml.Marshal(crd)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "budget-old.yaml"), out, 0o600); err != nil {
		t.Fatal(err)
	}
	env := &envtest.Environment{CRDDirectoryPaths: []string{dir}, ErrorIfCRDPathMissing: true}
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
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	ns := "budget-old-crd"
	if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 19, 10, 2, 11, 0, time.UTC)
	b := &v1.Budget{ObjectMeta: metav1.ObjectMeta{Name: "eng", Namespace: ns},
		Spec: v1.BudgetSpec{Group: "eng", GroupRequestsPerDay: ptr.To[int64](100)}}
	if err := c.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	store := newAlertStore(t)
	store.set(alertKey(t, *b, "group:requests:day", now), alertAtNumber(t, *b, "group:requests:day", 80, now))
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(old)
	w, n := alertNotifier(t)
	a := &BudgetAlerts{Client: c, Namespace: ns, Valkey: Valkey{Addr: store.address}, Notify: n, Now: func() time.Time { return now }}
	for range 2 {
		if err := a.Look(ctx); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if got := w.messages(); len(got) != 0 {
		t.Fatalf("old CRD sent messages %+v", got)
	}
	var stored v1.Budget
	if err := c.Get(ctx, client.ObjectKeyFromObject(b), &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored.Status.Alerts) != 0 {
		t.Fatalf("old CRD kept alerts %+v", stored.Status.Alerts)
	}
	if count := strings.Count(logs.String(), "did not keep the alerts"); count != 1 {
		t.Fatalf("missing-CRD log lines %d, want 1: %s", count, logs.String())
	}
}
