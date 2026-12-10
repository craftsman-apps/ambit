package capture

import (
	"slices"
	"testing"

	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
)

func TestFromSpanReadsTheAttributes(t *testing.T) {
	arr := &commonv1.KeyValue{Key: AttrGroups, Value: &commonv1.AnyValue{Value: &commonv1.AnyValue_ArrayValue{ArrayValue: &commonv1.ArrayValue{Values: []*commonv1.AnyValue{
		{Value: &commonv1.AnyValue_StringValue{StringValue: "eng"}}, {Value: &commonv1.AnyValue_StringValue{StringValue: "ops, east"}}}}}}}
	size := &commonv1.KeyValue{Key: AttrCompletion + SizeSuffix, Value: &commonv1.AnyValue{Value: &commonv1.AnyValue_IntValue{IntValue: 9000}}}
	c := FromSpan(span(7, t0, arr, size, str(AttrCompletion, `"abc"`), str(AttrPrompt, `""`), str(AttrToolResult, "null"), str(AttrCallID, "c-1")))
	if c.SpanID != "0000000000000007" || c.CallID != "c-1" || !slices.Equal(c.Groups, []string{"eng", "ops, east"}) {
		t.Fatalf("call = %+v", c)
	}
	if len(c.Fields) != 1 || c.Fields[0].Part != PartAnswer || !c.Fields[0].Cut() || c.Fields[0].Size != 9000 {
		t.Fatalf("fields = %+v", c.Fields)
	}
}

func TestFromSpanGroupsAsText(t *testing.T) {
	for in, want := range map[string][]string{`["eng","ops"]`: {"eng", "ops"}, "eng": {"eng"}, "ops, east": {"ops, east"}, "": nil} {
		if got := FromSpan(span(1, t0, str(AttrGroups, in))).Groups; !slices.Equal(got, want) {
			t.Errorf("groups %q = %q, want %q", in, got, want)
		}
	}
}

// The call ID goes into rows that have no content, so only the gateway's own form is kept.
func TestFromSpanKeepsOnlyAWellFormedCallID(t *testing.T) {
	for in, want := range map[string]string{"7f3a9c-12": "7f3a9c-12", "x": "x", "": "", "my secret is hunter2": "", "a\nb": "", "<script>": ""} {
		if got := FromSpan(span(1, t0, str(AttrCallID, in))).CallID; got != want {
			t.Errorf("call ID %q = %q, want %q", in, got, want)
		}
	}
}
