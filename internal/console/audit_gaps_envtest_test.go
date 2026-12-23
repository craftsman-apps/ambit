package console

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// Against a real API server: two watchers and one event give one record, and a watcher that starts again gives no second.
func TestAuditGapsAgainstTheAPIServer(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS not set (run make test-go)")
	}
	env := &envtest.Environment{}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer env.Stop()
	c, err := client.New(cfg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	kube := kubernetes.NewForConfigOrDie(cfg)
	ctx := context.Background()
	const ns = "ambit-system"
	if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatal(err)
	}
	pod := func(name, app string) *corev1.Pod {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{"app.kubernetes.io/name": app}},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "x"}}}}
		if err := c.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
		p.Status = gapPod(name, app).Status
		if err := c.Status().Update(ctx, p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	pod("col", "ambit-otel-collector")
	guard := pod("guard", "ambit-guard")

	var sent atomic.Int32
	start := func() context.CancelFunc {
		wctx, cancel := context.WithCancel(ctx)
		w := &AuditGaps{Kube: kube, Client: c, Namespace: ns, Deliver: func(context.Context, *logspb.LogRecord) error { sent.Add(1); return nil }}
		done := make(chan struct{})
		go func() { defer close(done); w.Run(wctx) }()
		return func() { cancel(); <-done }
	}
	stopA, stopB := start(), start()
	wait := func(what string, f func() bool) {
		for end := time.Now().Add(30 * time.Second); !f(); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("waiting for %s", what)
			}
		}
	}
	saved := func() string {
		var cm corev1.ConfigMap
		_ = c.Get(ctx, client.ObjectKey{Namespace: ns, Name: gapStateMap}, &cm)
		return cm.Data[gapStateKey]
	}
	wait("the first look", func() bool { return saved() != "" })

	guard.Status.ContainerStatuses[0].LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, FinishedAt: metav1.Now()}}
	guard.Status.ContainerStatuses[0].RestartCount = 1
	if err := c.Status().Update(ctx, guard); err != nil {
		t.Fatal(err)
	}
	wait("the record", func() bool { return sent.Load() > 0 })
	time.Sleep(2 * gapTick)
	stopA()
	stopB()
	stop := start() // reads the last end state of the container again
	defer stop()
	time.Sleep(2 * gapTick)
	if n := sent.Load(); n != 1 {
		t.Errorf("%d records, want 1; state %s", n, saved())
	}
}
