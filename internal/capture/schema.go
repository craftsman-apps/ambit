package capture

import "fmt"

// The two tables of capture. The console creates them (it has CREATE TABLE) when capture is on; the receiver's own ClickHouse user
// has INSERT on them and nothing else, so ambit-capture can never read back what it wrote.
// TLSPolicy is the AgentgatewayPolicy of the chart that gives the hop from the gateway to ambit-capture its CA and TLS host name. The controller
// writes the tracing block only while it exists and is accepted.
const TLSPolicy = "ambit-capture-tls"

// RowCost is what a row counts against capture.maxBytesPerWindow besides its sealed bytes: the other columns, and a reference row or a row
// that says "no key" or "masking failed" has no sealed bytes at all. The receiver and the console count the same way, and both read this
// constant (docs/performance.md says how the value was measured: about 29 bytes for each row on disk, so 32).
const RowCost = 32

// CAConfigMap is the ConfigMap with the CA that the policy names (made by the console).
const CAConfigMap = "ambit-capture-ca"

// ClientSecret is the Secret with the client certificate that the gateway presents to ambit-capture (made by the console); the policy names it as
// backend.tls.mtlsCertificateRef.
const ClientSecret = "ambit-capture-client"

// ReceiverHost is the host name in the certificate of ambit-capture, and the sni the policy must name.
func ReceiverHost(service, namespace string) string {
	return service + "." + namespace + ".svc.cluster.local"
}

const (
	CaptureTable = "ambit_capture_v1"
	AuditTable   = "ambit_capture_audit_v1"
	// ReceiverUser is the ClickHouse user of ambit-capture.
	ReceiverUser = "ambit_capture"
)

// CaptureColumns are the columns the receiver writes, in the order of its RowBinary rows (see Row).
var CaptureColumns = []string{"ts", "`window`", "subject_hash", "step_id", "call_id", "part", "seq", "msg_hash", "note", "sealed",
	"plain_bytes", "cut", "masked_places", "expires_at"}

// CaptureDDL is the content table. One partition per window and day: deleting a whole window drops its partitions. subject_hash holds
// no email (SHA-256 of the subject with an install salt). A row with a note and no sealed text says why there is no content; a
// row with note "reference" points to the prompt message stored before under the same window, subject and msg_hash.
func CaptureDDL() string {
	return `CREATE TABLE IF NOT EXISTS ` + CaptureTable + ` (
  ts DateTime64(9),
  ` + "`window`" + ` LowCardinality(String),
  subject_hash FixedString(16),
  step_id String,
  call_id String,
  part LowCardinality(String),
  seq UInt16,
  msg_hash FixedString(16),
  note LowCardinality(String),
  sealed String,
  plain_bytes UInt32,
  cut UInt8,
  masked_places UInt16,
  expires_at DateTime
) ENGINE = MergeTree
PARTITION BY (` + "`window`" + `, toYYYYMMDD(ts))
ORDER BY (` + "`window`" + `, subject_hash, ts, step_id, part, seq)
TTL expires_at`
}

// AuditDDL is the capture audit trail (views, downloads and the window events, design 3.7). It is a separate table so that a full
// capture table never stops the audit trail; the receiver cannot write to it. Its rows live as long as the audit records
// (evidence.retention, in days).
func AuditDDL(retentionDays int) string {
	return fmt.Sprintf(`CREATE TABLE IF NOT EXISTS `+AuditTable+` (
  time DateTime64(9),
  actor String,
  actor_roles LowCardinality(String),
  action LowCardinality(String),
  `+"`window`"+` LowCardinality(String),
  session String,
  steps Array(String),
  subject_hash FixedString(16),
  subject String,
  case_ref String,
  client_address String,
  auth_time DateTime64(3),
  items UInt32,
  bytes UInt64,
  file_sha256 String,
  subjects UInt32,
  rows_before UInt64,
  rows_after UInt64,
  downloads UInt32,
  reason String,
  detail String,
  erase_id String
) ENGINE = MergeTree
ORDER BY (`+"`window`"+`, time)
TTL toDateTime(time) + INTERVAL %d DAY`, retentionDays)
}
