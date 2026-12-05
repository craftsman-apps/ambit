package guard

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/extmcp"
	"google.golang.org/protobuf/types/known/structpb"
)

type maskSink struct {
	mu   sync.Mutex
	recs []MaskingRecord
}

func (s *maskSink) Record(CompressionRecord) {}
func (s *maskSink) RecordMasking(r MaskingRecord) {
	s.mu.Lock()
	s.recs = append(s.recs, r)
	s.mu.Unlock()
}

func maskMeta() *structpb.Struct {
	m, _ := structpb.NewStruct(map[string]any{"groups": []any{"eng"}, "recordEmail": "kim@acme.example", "keyId": "k1", "callId": "c_abc", "tool": "get_customer"})
	return m
}

// G4: a masked tool result leaves one record with the person, the key, the call and the count, and no part of the data.
func TestMaskedResultIsRecordedWithThePersonAndTheCall(t *testing.T) {
	s := &maskSink{}
	g := &Guard{Pins: pins, Masker: Builtin{}, Records: s}
	res, err := g.CheckResponse(t.Context(), &extmcp.McpResponse{ServiceNames: []string{"crm"}, Method: "tools/call", MetadataContext: maskMeta(),
		McpResponse: []byte(`{"content":[{"type":"text","text":"RRN 900101-1234567, card 4111 1111 1111 1111, kim@acme.example"}]}`)})
	if err != nil || res.GetMutated() == nil {
		t.Fatalf("%v %v", res, err)
	}
	if len(s.recs) != 1 {
		t.Fatalf("records %+v", s.recs)
	}
	r := s.recs[0]
	if r.Server != "crm" || r.Tool != "get_customer" || r.Method != "tools/call" || r.Count != 3 || r.Email != "kim@acme.example" || r.KeyID != "k1" || r.CallID != "c_abc" || !slices.Equal(r.Groups, []string{"eng"}) {
		t.Errorf("record %+v", r)
	}
	lr := maskingLogRecord(r, time.Now())
	attrs := map[string]string{}
	for _, kv := range lr.Attributes {
		attrs[kv.Key] = kv.Value.GetStringValue()
		for _, raw := range []string{"900101", "4111", "kim@acme"} {
			if strings.Contains(kv.Value.GetStringValue(), raw) && kv.Key != "jwt.email" {
				t.Errorf("attribute %s holds data: %s", kv.Key, kv.Value.GetStringValue())
			}
		}
	}
	for k, v := range map[string]string{"ambit.kind": "masking", "mcp.target": "crm", "gen_ai.tool.name": "get_customer", "ambit.masking.count": "3",
		"ambit.masking.method": "tools/call", "jwt.email": "kim@acme.example", "ambit.key_id": "k1", "ambit.call_id": "c_abc"} {
		if attrs[k] != v {
			t.Errorf("%s = %q, want %q", k, attrs[k], v)
		}
	}
}

// A result with nothing to mask, and a result that is withheld, leave no masking record; a caller without an email still leaves one (evidence of the call ID).
func TestNoMaskingRecordWithoutMasking(t *testing.T) {
	s := &maskSink{}
	g := &Guard{Pins: pins, Masker: Builtin{}, Records: s}
	respond(t, g, "tools/call", `{"content":[{"type":"text","text":"nothing personal here"}]}`)
	if len(s.recs) != 0 {
		t.Errorf("records %+v", s.recs)
	}
	g.Masker = brokenMasker{}
	if _, withheld := respond(t, g, "tools/call", `{"content":[{"type":"text","text":"RRN 900101-1234567"}]}`); !withheld || len(s.recs) != 0 {
		t.Errorf("withheld %v records %+v", withheld, s.recs)
	}
}

func TestMaskingRecordWithoutCallerIsKeptWithoutEmail(t *testing.T) {
	s := &maskSink{}
	g := &Guard{Pins: pins, Masker: Builtin{}, Records: s}
	m, _ := structpb.NewStruct(map[string]any{"callId": "c_x"}) // compressionAudit.caller false: no recordEmail, no keyId
	g.CheckResponse(t.Context(), &extmcp.McpResponse{ServiceNames: []string{"crm"}, Method: "tools/call", MetadataContext: m,
		McpResponse: []byte(`{"content":[{"type":"text","text":"RRN 900101-1234567"}]}`)})
	if len(s.recs) != 1 || s.recs[0].Email != "" || s.recs[0].CallID != "c_x" || s.recs[0].Count != 1 {
		t.Errorf("records %+v", s.recs)
	}
}
