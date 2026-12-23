package controller

import (
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestPassRetryAtMostFiveMinutes(t *testing.T) {
	limiter := passRetry()
	req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "ambit-system", Name: "all"}}
	for i := range 40 {
		if d := limiter.When(req); d > 5*time.Minute {
			t.Fatalf("call %d waits %v, more than 5 minutes", i+1, d)
		}
	}
}
