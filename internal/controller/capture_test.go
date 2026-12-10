package controller

import (
	"fmt"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/craftsman-apps/ambit/internal/capture"
)

// Review F8: the access-log policy holds at most maxLogFields attributes. With the audit-only fields at their full room (auditRoom's
// formula), the four fixed audit fields and the three refusal reasons, the capture mark is the last one: 64, not 65.
func TestAccessLogHoldsTheCaptureMarkInTheFreeSlot(t *testing.T) {
	base := baseConfigMap(testBase)
	probe, err := accessLogPolicy(base, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	add, _, _ := unstructured.NestedSlice(probe.Object, "spec", "frontend", "accessLog", "attributes", "add")
	room := maxLogFields - (len(add) - 2) - fixedLogFields // as auditRoom
	var fields []any
	for i := range room {
		fields = append(fields, map[string]any{"name": fmt.Sprintf("ambit.wouldRefuse.%d", i+1), "expression": `"x"`})
	}
	for _, n := range []string{"ambit.wouldRefuseTool", "ambit.refusal", "ambit.limit", "ambit.limit_group"} {
		fields = append(fields, map[string]any{"name": n, "expression": `"x"`})
	}
	p, err := accessLogPolicy(base, "audit", "v1", fields)
	if err != nil {
		t.Fatal(err)
	}
	if err := applyCapture(p, &captureBlock{tracing: map[string]any{}, mark: map[string]any{"name": capture.MarkAttr, "expression": `"w"`}}); err != nil {
		t.Fatal(err)
	}
	got, _, _ := unstructured.NestedSlice(p.Object, "spec", "frontend", "accessLog", "attributes", "add")
	if len(got) != maxLogFields {
		t.Fatalf("%d attributes with the audit fields at full room and the mark, want exactly %d", len(got), maxLogFields)
	}
}
