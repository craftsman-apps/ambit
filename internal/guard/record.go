package guard

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/craftsman-apps/ambit/internal/otlplog"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
)

// RecordKind marks a guard record in otel_logs. The savings summary view filters on it.
const RecordKind = "compression"

// InjectionKind marks a record of the injection guard in otel_logs.
const InjectionKind = "injection"

// MaskingKind marks a record of personal data that the guard masked in a tool result.
const MaskingKind = "masking"

// WithheldKind marks a record of a tool result that the guard withheld: the call got an error instead of the result.
const WithheldKind = "withheld"

// The reasons of a WithheldRecord. They are part of the public API (docs/audit.md): add at the end, do not rename.
const (
	WithheldNotObject         = "not-json-object"          // the result is not a JSON object, so it could not be checked
	WithheldHiddenCharacters  = "hidden-characters"        // more hidden characters than the injection check can remove
	WithheldMaskingFailed     = "masking-failed"           // the masker failed (Presidio down or too slow)
	WithheldKeysCollide       = "keys-collide"             // two object keys mask to the same text
	WithheldInjectionRejected = "injection-rejected"       // the injection guard (mode reject) found a rule
	WithheldInjectionTooMany  = "injection-too-many"       // too many matches for the injection check
	WithheldInjectionWebhook  = "injection-webhook-failed" // the injection webhook failed with FailClosed
	WithheldUnchecked         = "unchecked-kind"           // its resultType is not "complete": the guard does not check such a result
)

// Drop reason of ambit_guard_record_dropped_total beside otlplog's queue_full and send_failed.
const dropNoGroups = "no_groups"

var recordDropped = promauto.NewCounterVec(prometheus.CounterOpts{Name: "ambit_guard_record_dropped_total",
	Help: "Compression records the guard did not deliver to the collector, by reason."}, []string{"reason"})

// CompressionRecord is what the guard writes for one compressed text: sizes and names only, never content.
// The Savings summaries read only the groups; the email, key ID and call ID let the Audit page show the record on
// the row of its call (#203).
type CompressionRecord struct {
	Server   string
	Tool     string // the tool's own name, as in the gateway's record
	Type     string
	Mode     string
	Part     int // index of the text in content[]
	BytesIn  int
	BytesOut int
	Omitted  int
	Groups   []string // empty: the caller has no group
	Email    string   // the caller, as the access log writes jwt.email; empty with compressionAudit.caller false
	KeyID    string   // the personal or service account key of the call; empty for a token
	CallID   string   // the call, as the access log writes ambit.call_id; empty from an older gateway policy
}

// InjectionRecord is what the guard writes for one finding of the injection guard in one result: names only, never the
// matched text. A rule that matches in several texts of one result is one finding.
type InjectionRecord struct {
	Server string
	Tool   string // the tool's own name, as in the gateway's record
	Mode   string // audit, reject or mask
	Action string // found, rejected or masked
	Rule   string // the name of the rule; pattern-N for your own pattern, webhook for the webhook
	Groups []string
	Email  string // the caller, as the access log writes jwt.email; empty with compressionAudit.caller false
	KeyID  string
	CallID string
}

// MaskingRecord is what the guard writes when it masks personal data in a result: the server, the tool, how many places were
// masked and who the caller is. Never the data and never the masks' positions.
type MaskingRecord struct {
	Server string
	Tool   string // the tool's own name, as in the gateway's record
	Method string // tools/call, resources/read or prompts/get
	Count  int    // the places masked in the result
	Groups []string
	Email  string // the caller, as the access log writes jwt.email; empty with compressionAudit.caller false
	KeyID  string
	CallID string
}

// MaskingSink receives masking records; a RecordSink may also be one (the Recorder is).
type MaskingSink interface {
	RecordMasking(MaskingRecord)
}

// WithheldRecord is what the guard writes when it withholds a result: why (one of the Withheld constants), who and which call.
// Never the result.
type WithheldRecord struct {
	Server string
	Tool   string // the tool's own name, as in the gateway's record
	Method string // tools/call, resources/read or prompts/get
	Reason string
	Groups []string
	Email  string // the caller, as the access log writes jwt.email; empty with compressionAudit.caller false
	KeyID  string
	CallID string
}

// WithheldSink receives withheld records; a RecordSink may also be one (the Recorder is).
type WithheldSink interface {
	RecordWithheld(WithheldRecord)
}

// InjectionSink receives injection records; a RecordSink may also be one (the Recorder is).
type InjectionSink interface {
	RecordInjection(InjectionRecord)
}

// RecordSink receives compression records. Record never blocks and never fails: a record that cannot be kept is dropped and counted.
type RecordSink interface {
	Record(CompressionRecord)
}

// Recorder sends records to the OpenTelemetry collector (otlplog), so they reach the same otel_logs table as the
// gateway's. The queue is bounded; a slow or absent collector costs records, never calls.
type Recorder struct{ exp *otlplog.Exporter }

// NewRecorder starts a recorder for the collector at endpoint (host:port, no TLS, as the gateway's own export).
// It does not connect until the first record, so a collector that starts later is no problem.
func NewRecorder(endpoint string) (*Recorder, error) {
	exp, err := otlplog.New(endpoint, "ambit-guard", recordDropped)
	if err != nil {
		return nil, err
	}
	return &Recorder{exp: exp}, nil
}

// Record queues r for sending. It returns at once.
func (r *Recorder) Record(rec CompressionRecord) { r.exp.Send(logRecord(rec, time.Now())) }

// RecordInjection queues r for sending. It returns at once.
func (r *Recorder) RecordInjection(rec InjectionRecord) {
	r.exp.Send(injectionLogRecord(rec, time.Now()))
}

// The guard finds these sinks by interface (guard.go): a renamed method would stop the records without a test failing.
var (
	_ MaskingSink  = (*Recorder)(nil)
	_ WithheldSink = (*Recorder)(nil)
)

// RecordMasking queues r for sending. It returns at once.
func (r *Recorder) RecordMasking(rec MaskingRecord) { r.exp.Send(maskingLogRecord(rec, time.Now())) }

// RecordWithheld queues r for sending. It returns at once.
func (r *Recorder) RecordWithheld(rec WithheldRecord) { r.exp.Send(withheldLogRecord(rec, time.Now())) }

// Close sends what is queued and stops, within otlplog.Timeout.
func (r *Recorder) Close() { r.exp.Close() }

// logRecord is the OTLP record of b. jwt.groups is a JSON array in a string, the format of the gateway's own
// records, so one extraction works for both.
func logRecord(b CompressionRecord, now time.Time) *logspb.LogRecord {
	groups := b.Groups
	if groups == nil {
		groups = []string{}
	}
	gj, _ := json.Marshal(groups)
	attrs := []*commonpb.KeyValue{str("ambit.kind", RecordKind), str("mcp.target", b.Server),
		str("ambit.compress.type", b.Type), str("ambit.compress.mode", b.Mode),
		str("ambit.compress.bytes_in", strconv.Itoa(b.BytesIn)), str("ambit.compress.bytes_out", strconv.Itoa(b.BytesOut)),
		str("ambit.compress.omitted", strconv.Itoa(b.Omitted)), str("ambit.compress.part", strconv.Itoa(b.Part)), str("jwt.groups", string(gj))}
	// Written only when known, so a query for a person or a call never matches an empty value (#203).
	for _, kv := range [][2]string{{"gen_ai.tool.name", b.Tool}, {"jwt.email", b.Email}, {"ambit.key_id", b.KeyID}, {"ambit.call_id", b.CallID}} {
		if kv[1] != "" {
			attrs = append(attrs, str(kv[0], kv[1]))
		}
	}
	return otlplog.Record(now, RecordKind, attrs...)
}

var str = otlplog.Str

// injectionLogRecord is the OTLP record of one injection finding. It has no text of the result.
func injectionLogRecord(b InjectionRecord, now time.Time) *logspb.LogRecord {
	groups := b.Groups
	if groups == nil {
		groups = []string{}
	}
	gj, _ := json.Marshal(groups)
	attrs := []*commonpb.KeyValue{str("ambit.kind", InjectionKind), str("mcp.target", b.Server),
		str("ambit.injection.mode", b.Mode), str("ambit.injection.action", b.Action), str("ambit.injection.rule", b.Rule), str("jwt.groups", string(gj))}
	for _, kv := range [][2]string{{"gen_ai.tool.name", b.Tool}, {"jwt.email", b.Email}, {"ambit.key_id", b.KeyID}, {"ambit.call_id", b.CallID}} {
		if kv[1] != "" {
			attrs = append(attrs, str(kv[0], kv[1]))
		}
	}
	return otlplog.Record(now, InjectionKind, attrs...)
}

// maskingLogRecord is the OTLP record of one masked result. It has no text of the result.
func maskingLogRecord(b MaskingRecord, now time.Time) *logspb.LogRecord {
	groups := b.Groups
	if groups == nil {
		groups = []string{}
	}
	gj, _ := json.Marshal(groups)
	attrs := []*commonpb.KeyValue{str("ambit.kind", MaskingKind), str("mcp.target", b.Server),
		str("ambit.masking.method", b.Method), str("ambit.masking.count", strconv.Itoa(b.Count)), str("jwt.groups", string(gj))}
	for _, kv := range [][2]string{{"gen_ai.tool.name", b.Tool}, {"jwt.email", b.Email}, {"ambit.key_id", b.KeyID}, {"ambit.call_id", b.CallID}} {
		if kv[1] != "" {
			attrs = append(attrs, str(kv[0], kv[1]))
		}
	}
	return otlplog.Record(now, MaskingKind, attrs...)
}

// withheldLogRecord is the OTLP record of one withheld result. It has no text of the result.
func withheldLogRecord(b WithheldRecord, now time.Time) *logspb.LogRecord {
	groups := b.Groups
	if groups == nil {
		groups = []string{}
	}
	gj, _ := json.Marshal(groups)
	attrs := []*commonpb.KeyValue{str("ambit.kind", WithheldKind), str("mcp.target", b.Server),
		str("ambit.withheld.method", b.Method), str("ambit.withheld.reason", b.Reason), str("jwt.groups", string(gj))}
	for _, kv := range [][2]string{{"gen_ai.tool.name", b.Tool}, {"jwt.email", b.Email}, {"ambit.key_id", b.KeyID}, {"ambit.call_id", b.CallID}} {
		if kv[1] != "" {
			attrs = append(attrs, str(kv[0], kv[1]))
		}
	}
	return otlplog.Record(now, WithheldKind, attrs...)
}
