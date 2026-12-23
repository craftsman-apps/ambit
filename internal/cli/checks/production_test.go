package checks

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	ambitv1alpha1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/cli/helmx"
	"github.com/craftsman-apps/ambit/internal/cli/kube"
)

func vals(all map[string]any) *fakeHelm { return &fakeHelm{all: all, user: map[string]any{}} }

func TestP1Gateway(t *testing.T) {
	pdb := &policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Name: "ambit", Namespace: ns},
		Spec: policyv1.PodDisruptionBudgetSpec{Selector: &metav1.LabelSelector{MatchLabels: gwLabels}}}
	two := map[string]any{"gateway": map[string]any{"replicas": 2}}
	want(t, one(t, "P1", fx{helm: vals(map[string]any{"gateway": map[string]any{"replicas": 1}})}), Fail, "gateway.replicas is 1")
	want(t, one(t, "P1", fx{helm: vals(two)}), Fail, "no PodDisruptionBudget")
	want(t, one(t, "P1", fx{helm: vals(two), ctrlObjs: []runtime.Object{pdb}, kubeObjs: []runtime.Object{deploy("ambit", gwLabels, 1)}}), Fail, "1 gateway replicas are Ready")
	want(t, one(t, "P1", fx{helm: vals(two), ctrlObjs: []runtime.Object{pdb}, kubeObjs: []runtime.Object{deploy("ambit", gwLabels, 2)}}), Pass, "2 gateway replicas Ready")
	want(t, one(t, "P1", fx{helm: vals(two), ctrlDenied: true}), Unknown, "cannot list poddisruptionbudgets")
}

func TestP2Bootstrap(t *testing.T) {
	want(t, one(t, "P2", fx{helm: vals(map[string]any{"bootstrapAdmin": map[string]any{"enabled": true}})}), Fail, "bootstrapAdmin.enabled is true")
	want(t, one(t, "P2", fx{helm: vals(map[string]any{"bootstrapAdmin": map[string]any{"enabled": false}})}), Pass, "is false")
}

func TestP3TLS(t *testing.T) {
	v := map[string]any{"console": map[string]any{"url": "https://console.example.com", "host": "console.example.com"},
		"llm":     map[string]any{"enabled": true, "host": "llm.example.com"},
		"gateway": map[string]any{"tls": map[string]any{"enabled": true, "certificateSecret": "ambit-tls"}}}
	good := secret("ambit-tls", map[string][]byte{"tls.crt": certPEM(t, now.Add(90*24*time.Hour), "console.example.com", "llm.example.com"), "tls.key": []byte("not read")})
	short := secret("ambit-tls", map[string][]byte{"tls.crt": certPEM(t, now.Add(5*24*time.Hour), "console.example.com", "llm.example.com")})
	narrow := secret("ambit-tls", map[string][]byte{"tls.crt": certPEM(t, now.Add(90*24*time.Hour), "console.example.com")})
	want(t, one(t, "P3", fx{helm: vals(map[string]any{"console": map[string]any{"url": "http://console.localtest.me:8080"}})}), Fail, "does not use HTTPS")
	want(t, one(t, "P3", fx{helm: vals(v), ctrlObjs: []runtime.Object{good}}), Pass, "valid until 2027-01-12")
	want(t, one(t, "P3", fx{helm: vals(v), ctrlObjs: []runtime.Object{short}}), Fail, "expires on 2026-10-19")
	want(t, one(t, "P3", fx{helm: vals(v), ctrlObjs: []runtime.Object{narrow}}), Fail, "does not cover llm.example.com")
	want(t, one(t, "P3", fx{helm: vals(v)}), Fail, "does not exist")
	want(t, one(t, "P3", fx{helm: vals(v), ctrlDenied: true}), Unknown, "cannot get secrets in ambit-system")
}

func TestP4Evidence(t *testing.T) {
	on := map[string]any{"evidence": map[string]any{"enabled": true}}
	pods := []runtime.Object{readyPod("c", map[string]string{"app.kubernetes.io/name": "ambit-otel-collector"}),
		readyPod("ch", map[string]string{"app.kubernetes.io/name": "ambit-clickhouse"})}
	want(t, one(t, "P4", fx{helm: vals(map[string]any{})}), Fail, "evidence.enabled is false")
	want(t, one(t, "P4", fx{helm: vals(on)}), Fail, "no Ready pod for app.kubernetes.io/name=ambit-otel-collector")
	want(t, one(t, "P4", fx{helm: vals(on), kubeObjs: pods}), Pass, "records not checked; --deep checks them")
	want(t, one(t, "P4", fx{helm: vals(on), kubeObjs: pods, deep: true}), Unknown, "set AMBIT_TOKEN")
}

// Ruling S12: --deep makes one test call with AMBIT_TOKEN and watches the collector's counter of records sent to
// ClickHouse, before and after. No Secret is read, so an external ClickHouse is checked the same way.
func TestP4Deep(t *testing.T) {
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer user-token-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"OK"}}]}`)
	}))
	t.Cleanup(gw.Close)
	external := map[string]any{
		"console":  map[string]any{"url": gw.URL}, // the test gateway answers on the console's port
		"llm":      map[string]any{"host": "127.0.0.1"},
		"evidence": map[string]any{"enabled": true, "clickhouse": map[string]any{"external": map[string]any{"host": "ch.example.com"}}},
	}
	collector := []runtime.Object{readyPod("c", map[string]string{"app.kubernetes.io/name": "ambit-otel-collector"})}
	ready := []runtime.Object{model("local-test", "OpenAI", "ambit-llm-local", true)}
	// counter serves the counter: the first scrape (before the call) sees `first`, every later one `later`.
	counter := func(first, later string) http.HandlerFunc {
		var n atomic.Int32
		return func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/metrics" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			v := later
			if n.Add(1) == 1 {
				v = first
			}
			fmt.Fprintln(w, "# TYPE otelcol_exporter_sent_log_records_total counter")
			if v != "" {
				fmt.Fprintf(w, "otelcol_exporter_sent_log_records_total{exporter=\"clickhouse\",service_name=\"otelcol-contrib\"} %s\n", v)
			}
			fmt.Fprintln(w, `otelcol_exporter_sent_log_records_total{exporter="debug"} 900`)
		}
	}
	base := fx{helm: vals(external), kubeObjs: collector, ctrlObjs: ready, deep: true, token: "user-token-1", deepWait: 200 * time.Millisecond}
	with := func(f func(*fx)) fx { c := base; f(&c); return c }

	want(t, one(t, "P4", with(func(f *fx) { f.forward = counter("41", "42") })), Pass, pinnedP4Line)
	want(t, one(t, "P4", with(func(f *fx) { f.forward = counter("", "1") })), Pass, pinnedP4Line) // nothing sent before: 0
	want(t, one(t, "P4", with(func(f *fx) { f.forward = counter("41", "41") })), Fail, "sent no record to ClickHouse within 200ms of a test call")
	want(t, one(t, "P4", with(func(f *fx) { f.forward = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) } })), Unknown, "metrics endpoint does not answer: HTTP 503")
	want(t, one(t, "P4", with(func(f *fx) { f.forwardErr = forbidden })), Unknown, "cannot create pods/portforward in ambit-system")
	want(t, one(t, "P4", with(func(f *fx) { f.forward = counter("41", "42"); f.token = "wrong" })), Fail, "test call for the audit check failed: HTTP 401")
	want(t, one(t, "P4", with(func(f *fx) { f.forward = counter("41", "42"); f.ctrlObjs = nil })), Unknown, "no Ready Model")
}

// Final review, Task 13 #1: Ctrl+C ends the wait for the audit record at once (it used to wait up to 60 s).
func TestP4DeepStopsOnCancel(t *testing.T) {
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":"OK"}}]}`)
	}))
	t.Cleanup(gw.Close)
	f := fx{helm: vals(map[string]any{
		"console":  map[string]any{"url": gw.URL},
		"llm":      map[string]any{"host": "127.0.0.1"},
		"evidence": map[string]any{"enabled": true, "clickhouse": map[string]any{"external": map[string]any{"host": "ch.example.com"}}},
	}),
		kubeObjs: []runtime.Object{readyPod("c", map[string]string{"app.kubernetes.io/name": "ambit-otel-collector"})},
		ctrlObjs: []runtime.Object{model("local-test", "OpenAI", "ambit-llm-local", true)},
		deep:     true, token: "user-token-1", deepWait: 30 * time.Second,
		forward: func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintln(w, `otelcol_exporter_sent_log_records_total{exporter="clickhouse"} 41`) // never grows
		}}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	var chk Check
	for _, c := range Catalogue {
		if c.ID == "P4" {
			chk = c
		}
	}
	start := time.Now()
	r := runOne(ctx, f.env(t), chk)
	if time.Since(start) > 5*time.Second {
		t.Fatalf("P4 took %s after the cancel", time.Since(start))
	}
	want(t, r, Unknown, "interrupted")
}

func TestSentLogRecords(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `# HELP otelcol_exporter_sent_log_records_total Number of log record successfully sent to destination.
otelcol_exporter_sent_log_records_total{exporter="clickhouse",service_instance_id="a"} 7
otelcol_exporter_sent_log_records_total{exporter="clickhouse",service_instance_id="b"} 3
otelcol_exporter_sent_log_records{exporter="clickhouse"} 5
otelcol_exporter_send_failed_log_records_total{exporter="clickhouse"} 100
otelcol_exporter_sent_log_records_total{exporter="debug"} 100
`)
	}))
	t.Cleanup(s.Close)
	if n, err := sentLogRecords(context.Background(), http.DefaultClient, s.URL); err != nil || n != 15 {
		t.Fatalf("sentLogRecords = %v, %v; want 15", n, err)
	}
}

// P4 --deep reads the collector's metrics on collectorMetricsPort; the chart's collector config must keep them.
func TestCollectorExposesMetrics(t *testing.T) {
	b, err := os.ReadFile("../../../charts/ambit/files/otel-collector.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), fmt.Sprintf("prometheus: { host: 0.0.0.0, port: %d }", collectorMetricsPort)) {
		t.Fatalf("charts/ambit/files/otel-collector.yaml does not expose the collector's metrics on port %d", collectorMetricsPort)
	}
	d, err := os.ReadFile("../../../charts/ambit/templates/evidence/collector.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(d), "evidence.collector.replicas") || !strings.Contains(string(d), "replicas: {{ $collectorReplicas }}") {
		t.Fatal("the collector Deployment no longer reads evidence.collector.replicas; P4 --deep sums every Ready pod's counter")
	}
}

func TestP5Limits(t *testing.T) {
	all := map[string]any{"limits": map[string]any{"enabled": true, "failureMode": "FailOpen"}}
	want(t, one(t, "P5", fx{helm: vals(map[string]any{})}), Fail, "limits.enabled is false")
	want(t, one(t, "P5", fx{helm: &fakeHelm{all: all, user: map[string]any{"limits": map[string]any{"enabled": true}}}}), Warn, "the effective value is FailOpen")
	// A value equal to the default still counts as a decision when the user wrote it (spec 4.3 P5).
	want(t, one(t, "P5", fx{helm: &fakeHelm{all: all, user: map[string]any{"limits": map[string]any{"failureMode": "FailOpen"}}}}), Pass, "failureMode FailOpen")
}

func TestP6Valkey(t *testing.T) {
	want(t, one(t, "P6", fx{helm: vals(map[string]any{})}), NA, "limits.enabled is false")
	want(t, one(t, "P6", fx{helm: vals(map[string]any{"limits": map[string]any{"enabled": true}})}), Pass, "one pod with one volume")
	want(t, one(t, "P6", fx{helm: vals(map[string]any{"limits": map[string]any{"enabled": true, "valkey": map[string]any{"persistence": map[string]any{"enabled": false}}}})}), Warn, "loses the counts on a restart")
	want(t, one(t, "P6", fx{helm: vals(map[string]any{"limits": map[string]any{"enabled": true, "valkey": map[string]any{"external": map[string]any{"address": "valkey:6379"}}}})}), Pass, "external Valkey valkey:6379")
	// A release before 0.10.0 has no persistence value and no volume.
	installed := func(v string) *fakeHelm {
		h := vals(map[string]any{"limits": map[string]any{"enabled": true}})
		h.rel = map[string]*helmx.Release{"ambit": {ChartVersion: v, Status: "deployed"}}
		return h
	}
	want(t, one(t, "P6", fx{helm: installed("0.9.0")}), Warn, "loses the counts on a restart")
	want(t, one(t, "P6", fx{helm: installed("0.10.0")}), Pass, "one pod with one volume")
}

func TestP7Protection(t *testing.T) {
	srv := &ambitv1alpha1.Server{ObjectMeta: metav1.ObjectMeta{Name: "time", Namespace: ns}}
	want(t, one(t, "P7", fx{helm: vals(map[string]any{})}), NA, "no MCP Server")
	want(t, one(t, "P7", fx{helm: vals(map[string]any{}), ctrlObjs: []runtime.Object{srv}}), Fail, "protection.enabled is false")
	want(t, one(t, "P7", fx{helm: vals(map[string]any{"protection": map[string]any{"enabled": true}}), ctrlObjs: []runtime.Object{srv}}), Pass, "protection is on")
}

func TestP8Alerts(t *testing.T) {
	prom := crd("prometheusrules.monitoring.coreos.com", "monitoring.coreos.com", true, nil, "v1")
	want(t, one(t, "P8", fx{helm: vals(map[string]any{})}), NA, "not installed")
	want(t, one(t, "P8", fx{helm: vals(map[string]any{}), ctrlObjs: []runtime.Object{prom}}), Fail, "alerts.enabled is false")
	want(t, one(t, "P8", fx{helm: vals(map[string]any{"alerts": map[string]any{"enabled": true}}), ctrlObjs: []runtime.Object{prom}}), Pass, "alert rules are on")
}

func TestP9Console(t *testing.T) {
	one1 := map[string]any{"console": map[string]any{"replicas": 1}}
	want(t, one(t, "P9", fx{helm: vals(map[string]any{"console": map[string]any{"replicas": 2}})}), Fail, "console.replicas is 2")
	want(t, one(t, "P9", fx{helm: vals(one1), kubeObjs: []runtime.Object{deploy("ambit-console", nil, 1)}}), Pass, "one console replica")
	want(t, one(t, "P9", fx{helm: vals(one1), kubeObjs: []runtime.Object{deploy("ambit-console", nil, 0)}}), Fail, "0 Ready replicas")
	want(t, one(t, "P9", fx{helm: vals(one1)}), Fail, "no ambit-console Deployment") // missing is a failure, not unknown
}

func TestP10Credentials(t *testing.T) {
	irsa := map[string]any{"gateway": map[string]any{"serviceAccount": map[string]any{"annotations": map[string]any{"eks.amazonaws.com/role-arn": "arn:aws:iam::1:role/x"}}}}
	want(t, one(t, "P10", fx{helm: vals(map[string]any{})}), NA, "no Model")
	want(t, one(t, "P10", fx{helm: vals(map[string]any{}), ctrlObjs: []runtime.Object{model("m", "OpenAI", "ambit-llm-x", true)}}), Fail, "Secret ambit-llm-x does not exist")
	want(t, one(t, "P10", fx{helm: vals(map[string]any{}), ctrlObjs: []runtime.Object{model("m", "OpenAI", "ambit-llm-x", true), secret("ambit-llm-x", nil)}}), Pass, "1 Models use Secrets")
	want(t, one(t, "P10", fx{helm: vals(map[string]any{}), ctrlObjs: []runtime.Object{model("b", "Bedrock", "", true)}}), Warn, "has no credentialsRef")
	want(t, one(t, "P10", fx{helm: vals(irsa), ctrlObjs: []runtime.Object{model("b", "Bedrock", "", true)}}), Pass, "cloud identity")
}

// The pass line claims only what the counter shows: other traffic can also raise it (ruling S12).
const pinnedP4Line = "audit pipeline: the collector sent records to ClickHouse after the test call"

func TestP4DeepMessageClaim(t *testing.T) {
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"choices":[]}`) }))
	t.Cleanup(gw.Close)
	var n atomic.Int32
	f := fx{helm: vals(map[string]any{"console": map[string]any{"url": gw.URL}, "llm": map[string]any{"host": "127.0.0.1"},
		"evidence": map[string]any{"enabled": true}}),
		kubeObjs: []runtime.Object{readyPod("c", map[string]string{"app.kubernetes.io/name": "ambit-otel-collector"}),
			readyPod("ch", map[string]string{"app.kubernetes.io/name": "ambit-clickhouse"})},
		ctrlObjs: []runtime.Object{model("local-test", "OpenAI", "ambit-llm-local", true)}, deep: true, token: "t", deepWait: time.Second,
		forward: func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, "otelcol_exporter_sent_log_records_total{exporter=\"clickhouse\"} %d\n", n.Add(1))
		}}
	if r := one(t, "P4", f); r.Status != Pass || r.Message != pinnedP4Line {
		t.Fatalf("P4 = %s %q; want pass %q", r.Status, r.Message, pinnedP4Line)
	}
}

// #134: a provider's 429 or 5xx on the first Ready Model moves the test call to the next one (at most 3, in name
// order); a 401 or 403 from Ambit itself is a finding and is not retried.
func TestP4DeepTriesNextModel(t *testing.T) {
	// status answers per model id (the request body's "model").
	run := func(t *testing.T, status map[string]int, models ...runtime.Object) (Result, []string) {
		var asked []string
		gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct{ Model string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			asked = append(asked, body.Model)
			w.WriteHeader(status[body.Model])
			fmt.Fprint(w, `{"choices":[{"message":{"content":"OK"}}]}`)
		}))
		t.Cleanup(gw.Close)
		var n atomic.Int32
		f := fx{helm: vals(map[string]any{"console": map[string]any{"url": gw.URL}, "llm": map[string]any{"host": "127.0.0.1"},
			"evidence": map[string]any{"enabled": true}}),
			kubeObjs: []runtime.Object{readyPod("c", map[string]string{"app.kubernetes.io/name": "ambit-otel-collector"}),
				readyPod("ch", map[string]string{"app.kubernetes.io/name": "ambit-clickhouse"})},
			ctrlObjs: models, deep: true, token: "t", deepWait: 200 * time.Millisecond,
			forward: func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, "otelcol_exporter_sent_log_records_total{exporter=\"clickhouse\"} %d\n", n.Add(1))
			}}
		return one(t, "P4", f), asked
	}
	four := []runtime.Object{model("a", "OpenAI", "k", true), model("b", "OpenAI", "k", true), model("c", "OpenAI", "k", true), model("d", "OpenAI", "k", true)}

	r, asked := run(t, map[string]int{"a-id": 429, "b-id": 200}, four...)
	want(t, r, Pass, pinnedP4Line)
	if !strings.Contains(r.Message, "models tried: a-id: HTTP 429, b-id answered") || strings.Join(asked, ",") != "a-id,b-id" {
		t.Errorf("message %q, asked %v", r.Message, asked)
	}

	r, asked = run(t, map[string]int{"a-id": 502, "b-id": 503, "c-id": 429, "d-id": 200}, four...)
	want(t, r, Unknown, "every Ready Model tried answered 429 or 5xx")
	if !strings.Contains(r.Message, "a-id: HTTP 502, b-id: HTTP 503, c-id: HTTP 429") || len(asked) != 3 {
		t.Errorf("message %q, asked %v (want 3 models, d-id not asked)", r.Message, asked)
	}

	r, asked = run(t, map[string]int{"a-id": 403, "b-id": 200}, four...)
	want(t, r, Fail, "test call for the audit check failed: HTTP 403")
	if len(asked) != 1 {
		t.Errorf("a 403 was retried: asked %v", asked)
	}

	// A model that is not Ready is skipped; the first Ready one answers and the pass line is unchanged.
	r, asked = run(t, map[string]int{"b-id": 200}, model("a", "OpenAI", "k", false), model("b", "OpenAI", "k", true))
	if r.Status != Pass || r.Message != pinnedP4Line || strings.Join(asked, ",") != "b-id" {
		t.Errorf("%s %q asked %v", r.Status, r.Message, asked)
	}
}

// #108 C3: the _created series (a start time, which grows when the collector restarts) is not a count of records.
func TestSentLogRecordsIgnoresCreatedSeries(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `otelcol_exporter_sent_log_records_total{exporter="clickhouse"} 2
otelcol_exporter_sent_log_records_created{exporter="clickhouse"} 1.7633e+09
otelcol_exporter_sent_log_records_total_created{exporter="clickhouse"} 1.7633e+09
otelcol_exporter_sent_log_records_totalx{exporter="clickhouse"} 9
`)
	}))
	t.Cleanup(s.Close)
	if n, err := sentLogRecords(context.Background(), http.DefaultClient, s.URL); err != nil || n != 2 {
		t.Fatalf("sentLogRecords = %v, %v; want 2", n, err)
	}
}

// P13: baseline and restricted pass; a missing label, privileged and a value that is no level warn.
func TestP13PodSecurity(t *testing.T) {
	nsObj := func(labels map[string]string) []runtime.Object {
		return []runtime.Object{&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: labels}}}
	}
	for _, level := range []string{"baseline", "restricted"} {
		want(t, one(t, "P13", fx{kubeObjs: nsObj(map[string]string{kube.PodSecurityLabel: level})}), Pass, "level is "+level)
	}
	want(t, one(t, "P13", fx{kubeObjs: nsObj(nil)}), Warn, "no Pod Security level")
	want(t, one(t, "P13", fx{kubeObjs: nsObj(map[string]string{kube.PodSecurityLabel: "privileged"})}), Warn, "level is privileged")
	want(t, one(t, "P13", fx{kubeObjs: nsObj(map[string]string{kube.PodSecurityLabel: "strict"})}), Warn, "treats it as restricted")
	want(t, one(t, "P13", fx{kubeDenied: true}), Unknown, "cannot get namespaces")
}

// #935: the grants namespace (<namespace>-grants, or connections.grantsNamespace) is checked too. One without a level warns; one
// that does not exist is no problem (only MCP creates it); the worse of the two namespaces decides.
func TestP13PodSecurityGrantsNamespace(t *testing.T) {
	nsObj := func(name string, labels map[string]string) *corev1.Namespace {
		return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
	}
	base := map[string]string{kube.PodSecurityLabel: "baseline"}
	both := func(grantsLabels map[string]string) fx {
		return fx{kubeObjs: []runtime.Object{nsObj(ns, base), nsObj(ns+"-grants", grantsLabels)}}
	}
	r := one(t, "P13", both(base))
	want(t, r, Pass, "level of the grants namespace "+ns+"-grants is baseline")
	want(t, r, Pass, "level is baseline")
	r = one(t, "P13", both(nil))
	want(t, r, Warn, "the grants namespace "+ns+"-grants has no Pod Security level")
	if !strings.Contains(r.Next, "kubectl label namespace "+ns+"-grants ") || strings.Contains(r.Message, "the namespace has no") {
		t.Errorf("next %q, message %q", r.Next, r.Message)
	}
	want(t, one(t, "P13", both(map[string]string{kube.PodSecurityLabel: "privileged"})), Warn, "the grants namespace "+ns+"-grants: ")
	// the release namespace without a level still warns, and the grants namespace's pass does not hide it
	want(t, one(t, "P13", fx{kubeObjs: []runtime.Object{nsObj(ns, nil), nsObj(ns+"-grants", base)}}), Warn, "the namespace has no Pod Security level")
	// no grants namespace (MCP off): as before
	r = one(t, "P13", fx{kubeObjs: []runtime.Object{nsObj(ns, base)}})
	want(t, r, Pass, "level is baseline")
	if strings.Contains(r.Message, "grants") {
		t.Errorf("a missing grants namespace is not mentioned: %q", r.Message)
	}
	// a name from connections.grantsNamespace
	custom := fx{kubeObjs: []runtime.Object{nsObj(ns, base), nsObj("my-grants", nil), nsObj(ns+"-grants", base)},
		helm: vals(map[string]any{"connections": map[string]any{"grantsNamespace": "my-grants"}})}
	want(t, one(t, "P13", custom), Warn, "the grants namespace my-grants has no Pod Security level")
}

// P14: a list of namespaces for the agentgateway controller, and the namespace scope of the ToolHive operator, pass; an empty or
// missing list (helm upgrade --reuse-values from before 0.8.0) and the cluster scope warn.
func TestP14GatewayNamespaces(t *testing.T) {
	// The values of a release hold the subchart's defaults: both create flags are true (a null set by the user removes them).
	gw := func(v any) map[string]any {
		return map[string]any{"agentgateway": map[string]any{"rbac": map[string]any{"gatewayNamespaces": v, "create": true}, "serviceAccount": map[string]any{"create": true}}}
	}
	want(t, one(t, "P14", fx{helm: vals(gw([]any{"ambit-system"}))}), Pass, "write only in the namespaces that the values list")
	want(t, one(t, "P14", fx{helm: vals(gw([]any{}))}), Warn, "agentgateway.rbac.gatewayNamespaces is empty or not set")
	want(t, one(t, "P14", fx{helm: vals(gw(nil))}), Warn, "agentgateway.rbac.gatewayNamespaces is empty or not set")
	want(t, one(t, "P14", fx{helm: vals(map[string]any{})}), Pass, "write only in the namespaces") // no defaults: null removed them
	off := map[string]any{"agentgateway": map[string]any{"rbac": map[string]any{"create": false}}}
	want(t, one(t, "P14", fx{helm: vals(off)}), Pass, "write only in the namespaces")
	// no service account made by the subchart: no binding; allowed on purpose: still a warning, with its own words
	noSA := gw([]any{})
	noSA["agentgateway"].(map[string]any)["serviceAccount"] = map[string]any{"create": false}
	want(t, one(t, "P14", fx{helm: vals(noSA)}), Pass, "write only in the namespaces")
	on := gw([]any{})
	on["agentgateway"].(map[string]any)["rbac"].(map[string]any)["allowAllGatewayNamespaces"] = true
	want(t, one(t, "P14", fx{helm: vals(on)}), Warn, "allowAllGatewayNamespaces is true")
	cluster := gw([]any{"ambit-system"})
	cluster["mcp"] = map[string]any{"enabled": true}
	cluster["toolhive-operator"] = map[string]any{"operator": map[string]any{"rbac": map[string]any{"scope": "cluster"}}}
	r := one(t, "P14", fx{helm: vals(cluster)})
	want(t, r, Warn, `toolhive-operator.operator.rbac.scope is "cluster"`)
	if !strings.Contains(r.Next, "--set toolhive-operator.operator.rbac.scope=namespace") || strings.Contains(r.Next, "gatewayNamespaces") {
		t.Errorf("next step %q", r.Next)
	}
	cluster["toolhive-operator"] = map[string]any{"operator": map[string]any{"rbac": map[string]any{"scope": "namespace"}}}
	want(t, one(t, "P14", fx{helm: vals(cluster)}), Pass, "write only in the namespaces")
	want(t, one(t, "P14", fx{helm: &fakeHelm{err: forbidden}}), Unknown, "cannot get secrets")
}

// P4 --deep sums the ClickHouse exporter counter of every Ready collector pod: a record sent by the second pod counts.
func TestP4DeepSumsEveryCollectorPod(t *testing.T) {
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":"OK"}}]}`)
	}))
	t.Cleanup(gw.Close)
	labels := map[string]string{"app.kubernetes.io/name": "ambit-otel-collector"}
	newHandler := func(before, after int) http.HandlerFunc {
		var n atomic.Int32
		return func(w http.ResponseWriter, _ *http.Request) {
			v := after
			if n.Add(1) == 1 {
				v = before
			}
			fmt.Fprintf(w, "otelcol_exporter_sent_log_records_total{exporter=\"clickhouse\"} %d\n", v)
		}
	}
	f := fx{helm: vals(map[string]any{"console": map[string]any{"url": gw.URL}, "llm": map[string]any{"host": "127.0.0.1"},
		"evidence": map[string]any{"enabled": true, "clickhouse": map[string]any{"external": map[string]any{"host": "ch.example.com"}}}}),
		kubeObjs: []runtime.Object{readyPod("collector-a", labels), readyPod("collector-b", labels)},
		ctrlObjs: []runtime.Object{model("local-test", "OpenAI", "ambit-llm-local", true)}, deep: true, token: "t", deepWait: time.Second,
		forwardPod: func(pod string) http.HandlerFunc {
			if pod == "collector-b" {
				return newHandler(20, 21) // only the second pod's counter rises
			}
			return newHandler(10, 10)
		}}
	want(t, one(t, "P4", f), Pass, pinnedP4Line)
	// A metrics endpoint that does not answer is unknown even when the other pod works.
	f.forwardPod = func(pod string) http.HandlerFunc {
		if pod == "collector-b" {
			return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }
		}
		return newHandler(10, 11)
	}
	want(t, one(t, "P4", f), Unknown, "the collector's metrics endpoint does not answer: HTTP 503")
}

// P4 --deep does not fail when one collector pod goes away after the first scrape: the other pod's record counts.
func TestP4DeepSkipsACollectorThatGoesAway(t *testing.T) {
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":"OK"}}]}`)
	}))
	t.Cleanup(gw.Close)
	labels := map[string]string{"app.kubernetes.io/name": "ambit-otel-collector"}
	var cs *fake.Clientset
	newHandler := func(before, after int) http.HandlerFunc {
		var n atomic.Int32
		return func(w http.ResponseWriter, _ *http.Request) {
			v := after
			if n.Add(1) == 1 {
				v = before
			}
			fmt.Fprintf(w, "otelcol_exporter_sent_log_records_total{exporter=\"clickhouse\"} %d\n", v)
		}
	}
	gone := newHandler(10, 10)
	f := fx{helm: vals(map[string]any{"console": map[string]any{"url": gw.URL}, "llm": map[string]any{"host": "127.0.0.1"},
		"evidence": map[string]any{"enabled": true, "clickhouse": map[string]any{"external": map[string]any{"host": "ch.example.com"}}}}),
		kubeObjs: []runtime.Object{readyPod("collector-a", labels), readyPod("collector-b", labels)},
		ctrlObjs: []runtime.Object{model("local-test", "OpenAI", "ambit-llm-local", true)}, deep: true, token: "t", deepWait: time.Second,
		kubeSetup: func(c *fake.Clientset) { cs = c },
		forwardPod: func(pod string) http.HandlerFunc {
			if pod == "collector-a" {
				var n atomic.Int32
				return func(w http.ResponseWriter, _ *http.Request) {
					if n.Add(1) > 1 { // after the first scrape the pod goes away
						_ = cs.CoreV1().Pods(ns).Delete(context.Background(), "collector-a", metav1.DeleteOptions{})
						w.WriteHeader(503)
						return
					}
					gone(w, nil)
				}
			}
			return newHandler(20, 21)
		}}
	want(t, one(t, "P4", f), Pass, pinnedP4Line)
}

// P4 --deep does not count the old history of a collector pod whose first scrape fails: its baseline is set only after a
// scrape that answers.
func TestP4DeepDoesNotCountHistoryOfNewCollector(t *testing.T) {
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":"OK"}}]}`)
	}))
	t.Cleanup(gw.Close)
	labels := map[string]string{"app.kubernetes.io/name": "ambit-otel-collector"}
	var cs *fake.Clientset
	f := fx{helm: vals(map[string]any{"console": map[string]any{"url": gw.URL}, "llm": map[string]any{"host": "127.0.0.1"},
		"evidence": map[string]any{"enabled": true, "clickhouse": map[string]any{"external": map[string]any{"host": "ch.example.com"}}}}),
		kubeObjs: []runtime.Object{readyPod("collector-a", labels)},
		ctrlObjs: []runtime.Object{model("local-test", "OpenAI", "ambit-llm-local", true)}, deep: true, token: "t", deepWait: 200 * time.Millisecond,
		kubeSetup: func(c *fake.Clientset) { cs = c },
		forwardPod: func(pod string) http.HandlerFunc {
			if pod == "collector-a" {
				var n atomic.Int32
				return func(w http.ResponseWriter, _ *http.Request) {
					if n.Add(1) == 1 { // after the before-scrape, a second collector comes up with old history
						_, _ = cs.CoreV1().Pods(ns).Create(context.Background(), readyPod("collector-b", labels), metav1.CreateOptions{})
					}
					fmt.Fprintln(w, `otelcol_exporter_sent_log_records_total{exporter="clickhouse"} 10`)
				}
			}
			var m atomic.Int32
			return func(w http.ResponseWriter, _ *http.Request) {
				if m.Add(1) == 1 { // its first scrape fails
					w.WriteHeader(503)
					return
				}
				fmt.Fprintln(w, `otelcol_exporter_sent_log_records_total{exporter="clickhouse"} 99`)
			}
		}}
	want(t, one(t, "P4", f), Fail, "sent no record to ClickHouse within 200ms of a test call")
}
