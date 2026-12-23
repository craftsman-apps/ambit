package controller

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestToolReadPlanAndFailure(t *testing.T) {
	needEnv(t)
	ns := fmt.Sprintf("ambit-tools-refresh-%d", time.Now().UnixNano())
	namespace(t, ns)
	ctx := t.Context()
	s := &v1.Server{ObjectMeta: metav1.ObjectMeta{Name: "crm", Namespace: ns}, Spec: v1.ServerSpec{URL: "https://mcp.crm.test/mcp", Transport: "streamable-http"}}
	if err := envClient.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	now, reads := time.Now(), 0
	var fail error
	r := &Reconciler{Client: envClient, Live: envClient, Namespace: ns, Route: RouteRef{Name: "ambit-llm"}, Now: func() time.Time { return now },
		ListTools: func(context.Context, v1.Server) ([]v1.Tool, error) {
			reads++
			return []v1.Tool{{Name: "get_customer", Fingerprint: "f1"}}, fail
		}}
	pass := func() reconcile.Result {
		res, err := r.Reconcile(ctx, reconcile.Request{})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := pass(); res.RequeueAfter != 10*time.Minute {
		t.Fatalf("first pass: RequeueAfter %v", res.RequeueAfter)
	}
	now = now.Add(9 * time.Minute) // a pass for another reason
	if res := pass(); res.RequeueAfter != time.Minute || reads != 1 {
		t.Fatalf("at minute 9: RequeueAfter %v, %d reads", res.RequeueAfter, reads)
	}

	now = now.Add(time.Minute)
	fail = errors.New("connection refused")
	if res := pass(); res.RequeueAfter != toolsRetry {
		t.Fatalf("after a failed read: RequeueAfter %v", res.RequeueAfter)
	}
	failed := func() {
		t.Helper()
		c := toolsReadOf(t, s)
		if c == nil || c.Status != metav1.ConditionFalse || c.Reason != "ReadFailed" || c.Message != "the last attempt to read this server's tools failed; the list shown is from an earlier read" {
			t.Fatalf("ToolsRead %+v", c)
		}
		if len(s.Status.Tools) != 1 || !meta.IsStatusConditionTrue(s.Status.Conditions, "ToolsPinned") {
			t.Fatalf("the old list is gone: %+v", s.Status)
		}
	}
	failed()
	pass() // before the retry: the condition stays
	failed()
	now = now.Add(toolsRetry)
	fail = nil
	pass()
	if c := toolsReadOf(t, s); c != nil {
		t.Fatalf("after a good read: %+v", c)
	}
}
