package console

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

type dedupNoopExec struct{}

func (dedupNoopExec) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

// The console calls DedupAllowed until it says the running collector has the synchronous configuration, and logs one
// warning (not one per retry) when that read fails.
func TestRunDedupWindowsWaitsForCollector(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	var calls atomic.Int32
	a := &Audit{DedupAllowed: func(context.Context) (bool, error) {
		n := calls.Add(1)
		if n < 3 {
			return false, errors.New("collector deployment not readable")
		}
		return true, nil
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	a.runDedupWindows(ctx, dedupNoopExec{}, time.Millisecond)
	if n := calls.Load(); n != 3 {
		t.Fatalf("DedupAllowed called %d times, want 3", n)
	}
	if n := strings.Count(logs.String(), "level=WARN"); n != 1 {
		t.Errorf("%d warnings for repeated read failures, want 1:\n%s", n, logs.String())
	}
}

// Waiting for the collector logs one warning after a few minutes, not one line for each retry.
func TestRunDedupWindowsLogsWaitingOnce(t *testing.T) {
	oldAfter := dedupGateWaitLogAfter
	dedupGateWaitLogAfter = 5 * time.Millisecond
	t.Cleanup(func() { dedupGateWaitLogAfter = oldAfter })
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	a := &Audit{DedupAllowed: func(context.Context) (bool, error) { return false, nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	a.runDedupWindows(ctx, dedupNoopExec{}, time.Millisecond)
	if n := strings.Count(logs.String(), "level=WARN"); n != 1 {
		t.Errorf("%d waiting warnings, want 1:\n%s", n, logs.String())
	} else if !strings.Contains(logs.String(), "collector is not ready") {
		t.Errorf("waiting warning does not name the collector:\n%s", logs.String())
	}
}

func dedupDeployment(replicas, updated, ready, available int32, cm string, gen int64) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "ambit-otel-collector", Namespace: testNS, Generation: gen},
		Spec: appsv1.DeploymentSpec{Replicas: &replicas, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{{Name: "config", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: cm}}}}},
		}}},
		Status: appsv1.DeploymentStatus{ObservedGeneration: gen, Replicas: replicas, UpdatedReplicas: updated, ReadyReplicas: ready, AvailableReplicas: available,
			Conditions: []appsv1.DeploymentCondition{{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionTrue,
				Reason: "NewReplicaSetAvailable", LastUpdateTime: metav1.NewTime(time.Now().Add(-2 * time.Minute))}}},
	}
}

func dedupDeploymentProgressingAt(d *appsv1.Deployment, at time.Time) *appsv1.Deployment {
	d.Status.Conditions[0].LastUpdateTime = metav1.NewTime(at)
	return d
}

func TestCollectorReadyForDedup(t *testing.T) {
	ctx := context.Background()
	cm := func(name, cfg string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testNS}, Data: map[string]string{"config.yaml": cfg}}
	}
	good := "exporters:\n  clickhouse:\n    async_insert: false\n    connection_params: { async_insert: \"0\" }\n"
	old := "exporters:\n  clickhouse:\n    async_insert: true\n"
	recent := dedupDeploymentProgressingAt(dedupDeployment(2, 2, 2, 2, "c-new", 3), time.Now().Add(-10*time.Second))
	noCondition := dedupDeployment(2, 2, 2, 2, "c-new", 3)
	noCondition.Status.Conditions = nil
	cases := []struct {
		name string
		objs []*corev1.ConfigMap
		dep  *appsv1.Deployment
		want bool
	}{
		{"new config and rollout done", []*corev1.ConfigMap{cm("c-new", good)}, dedupDeployment(2, 2, 2, 2, "c-new", 3), true},
		{"old config", []*corev1.ConfigMap{cm("c-old", old)}, dedupDeployment(2, 2, 2, 2, "c-old", 3), false},
		{"rollout still in progress", []*corev1.ConfigMap{cm("c-new", good)}, dedupDeployment(2, 1, 2, 2, "c-new", 3), false},
		{"rollout complete inside the termination grace period", []*corev1.ConfigMap{cm("c-new", good)}, recent, false},
		{"rollout condition missing", []*corev1.ConfigMap{cm("c-new", good)}, noCondition, false},
		{"old generation observed", []*corev1.ConfigMap{cm("c-new", good)}, dedupDeployment(2, 2, 2, 2, "c-new", 4), false},
	}
	// "old generation observed": the controller has not seen the newest Deployment generation.
	cases[5].dep.Status.ObservedGeneration = 3
	for _, tc := range cases {
		k := fake.NewSimpleClientset(tc.dep)
		for _, m := range tc.objs {
			if _, err := k.CoreV1().ConfigMaps(testNS).Create(ctx, m, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		got, err := CollectorReadyForDedup(ctx, k, testNS)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
	// The connection parameter alone (async_insert: false absent) also counts; a missing ConfigMap is an error.
	k := fake.NewSimpleClientset(dedupDeployment(2, 2, 2, 2, "c-gone", 3))
	if _, err := CollectorReadyForDedup(ctx, k, testNS); err == nil {
		t.Error("a missing ConfigMap must return an error")
	}
	k = fake.NewSimpleClientset(dedupDeployment(1, 1, 1, 1, "c-cp", 1))
	if _, err := k.CoreV1().ConfigMaps(testNS).Create(ctx, cm("c-cp", "exporters:\n  clickhouse:\n    connection_params: { async_insert: \"false\" }\n"), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, err := CollectorReadyForDedup(ctx, k, testNS); err != nil || !got {
		t.Errorf("connection_params async_insert=false alone: %v, %v", got, err)
	}
}
