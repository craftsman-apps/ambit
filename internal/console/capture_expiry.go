package console

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
	"github.com/craftsman-apps/ambit/internal/otlplog"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Proof records. Each says that something was destroyed, and when. A proof is written once: the audit table is the record, and the same
// record goes to otel_logs (kind capture-proof) through the collector.
const (
	ProofKeysDestroyed = "keys-destroyed"
	ProofRowsDeleted   = "rows-deleted"
	ProofErased        = "erased"
	// ProofErasedLate says that rows of an erased person were found again and deleted (SweepErased).
	ProofErasedLate = "erased-late"
	// CaptureProofKind marks the copies in otel_logs (LogAttributes['ambit.kind']).
	CaptureProofKind = "capture-proof"
)

// CaptureProof is one proof record.
type CaptureProof struct {
	Time   time.Time
	Action string
	Window string
	// Actor is the admin's email, or ambit-console for the automatic expiry.
	Actor string
	// SubjectHash is the hex subject hash of an erased person (erased only). The email is not kept: a proof of erasure must not hold what it erased.
	SubjectHash string
	// EraseID is the ID of the erasure that an erase-started or erased record belongs to (empty in the records of an older console). An erased
	// record ends only the erase-started with the same ID.
	EraseID string
	// Reason is the case number of an erasure.
	Reason     string
	RowsBefore uint64
	RowsAfter  uint64
	// Downloads is how many downloads of the window's content were recorded (rows-deleted).
	Downloads uint64
	// Detail is a plain sentence for the auditor (the column detail of the audit table); it is not copied to otel_logs.
	Detail string
}

// CaptureStore is the part of ClickHouse that the expiry and the erasure use. The console reads and deletes there; ambit-capture cannot.
type CaptureStore interface {
	HasProof(ctx context.Context, window, action string) (bool, error)
	InsertProof(ctx context.Context, p CaptureProof) error
	CountRows(ctx context.Context, window string) (uint64, error)
	CountDownloads(ctx context.Context, window string) (uint64, error)
	// DeleteRows deletes every row of the window and returns when the deletion is done (not only queued).
	DeleteRows(ctx context.Context, window string) error
}

// CaptureExpiry destroys what a window left when its content has expired: the keys, then the rows, then it writes the proof records and
// marks the window Deleted. Every step is safe to repeat, and a proof is written once, so a restart in the middle finishes the job.
type CaptureExpiry struct {
	Windows *CaptureWindows
	Keys    *CaptureKeys
	Store   CaptureStore
	// Emit sends the copy of a proof record to otel_logs (nil: no copy). It queues and never fails (a lost copy is counted by the exporter);
	// the audit table is the record.
	Emit func(*logspb.LogRecord)
	// Margin is waited after the last row can have expired, so that a call that the receiver was storing when the window ended is gone too.
	Margin time.Duration
}

// expiresAt is when the last row of the window has expired: retention after the last call that could be stored. A window that was stopped
// stores nothing after the stop (the receiver sees the state within seconds).
func expiresAt(w *v1.CaptureWindow, margin time.Duration) time.Time {
	last := w.Spec.End.Time
	if w.Status.State == v1.CaptureStopped && w.Status.Stopped.At != nil && w.Status.Stopped.At.Time.Before(last) {
		last = w.Status.Stopped.At.Time
	}
	return last.Add(w.Spec.Retention.Duration + margin)
}

// Run expires windows every minute until ctx ends.
//
// A pass that fails (for example the CaptureWindow CRD is missing because ambit-crds was not upgraded first) is tried again after a
// longer wait each time, up to 5 minutes, and logged the first time and at the longest wait, like the window sweep; the first success starts over.
func (e *CaptureExpiry) Run(ctx context.Context) {
	failed := 0
	for {
		wait := time.Minute
		if err := e.Once(ctx); err != nil {
			var logIt bool
			failed++
			wait, logIt = expiryRetry(failed)
			if logIt {
				slog.Error("capture expiry", "err", err, "retry in", wait)
			}
		} else {
			failed = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// expiryRetry is the wait after the failed-th failure in a row (1 is the first): at least the normal minute, doubling from the window sweep's
// 5 seconds, up to 5 minutes. Only the first failure and the longest wait are logged.
func expiryRetry(failed int) (wait time.Duration, logIt bool) {
	wait = max(time.Minute, captureRetry(failed-1))
	return wait, failed == 1 || wait == 5*time.Minute
}

// Once expires every window that is due.
func (e *CaptureExpiry) Once(ctx context.Context) error {
	ws, err := e.Windows.Windows(ctx)
	if err != nil {
		return err
	}
	now := e.Windows.now()
	var errs []error
	for i := range ws {
		w := &ws[i]
		if (w.Status.State != v1.CaptureEnded && w.Status.State != v1.CaptureStopped) || now.Before(expiresAt(w, e.Margin)) {
			continue
		}
		if err := e.expire(ctx, w, now); errors.Is(err, ErrDeleteRunning) {
			slog.Info("capture expiry: the rows of the window are still being deleted; checked again at the next pass", "window", w.Name)
		} else if err != nil {
			errs = append(errs, fmt.Errorf("window %s: %w", w.Name, err))
		}
	}
	return errors.Join(errs...)
}

// annRowsBefore keeps the number of rows the window held before their deletion: a restart after the deletion must still prove the original number.
const annRowsBefore = "ambitproject.dev/capture-rows-before"

func (e *CaptureExpiry) expire(ctx context.Context, w *v1.CaptureWindow, now time.Time) error {
	// 1. The keys: after this nothing of the window can be read, whatever happens to the rows. The time is kept in the status at once, so a
	// restart does not date the destruction later.
	if err := e.Keys.Destroy(ctx, w.Name); err != nil {
		return err
	}
	at := now
	if w.Status.KeysDestroyedAt != nil {
		at = w.Status.KeysDestroyedAt.Time
	} else if err := e.Windows.setKeysDestroyed(ctx, w.Name, now); err != nil {
		return err
	}
	if _, err := e.prove(ctx, CaptureProof{Time: at, Action: ProofKeysDestroyed, Window: w.Name, Actor: "ambit-console"}, nil); err != nil {
		return err
	}
	// 2. The rows (they carry a TTL too, but the TTL is lazy; the proof says they are gone).
	if _, err := e.prove(ctx, CaptureProof{Time: now, Action: ProofRowsDeleted, Window: w.Name, Actor: "ambit-console"}, func(p *CaptureProof) error {
		var err error
		if n, perr := strconv.ParseUint(w.Annotations[annRowsBefore], 10, 64); perr == nil {
			p.RowsBefore = n
		} else {
			if p.RowsBefore, err = e.Store.CountRows(ctx, w.Name); err != nil {
				return err
			}
			if err := e.Windows.annotate(ctx, w.Name, annRowsBefore, strconv.FormatUint(p.RowsBefore, 10)); err != nil {
				return err // without it a restart after the deletion could not prove the number
			}
		}
		if err := e.Store.DeleteRows(ctx, w.Name); err != nil {
			return err
		}
		if p.RowsAfter, err = e.Store.CountRows(ctx, w.Name); err != nil {
			return err
		}
		if p.Downloads, err = e.Store.CountDownloads(ctx, w.Name); err != nil {
			return err
		}
		if p.RowsAfter != 0 {
			return fmt.Errorf("%d rows are still there after the deletion", p.RowsAfter)
		}
		return nil
	}); err != nil {
		return err
	}
	// 3. The window itself stays as the record, marked Deleted.
	return e.Windows.markDeleted(ctx, w.Name, now)
}

// prove writes the proof once. work runs first when the proof is not there yet (it fills the counts). It returns whether this call wrote it.
func (e *CaptureExpiry) prove(ctx context.Context, p CaptureProof, work func(*CaptureProof) error) (bool, error) {
	has, err := e.Store.HasProof(ctx, p.Window, p.Action)
	if err != nil {
		return false, err
	}
	if has {
		return false, nil
	}
	if work != nil {
		if err := work(&p); err != nil {
			return false, err
		}
	}
	if err := e.Store.InsertProof(ctx, p); err != nil {
		return false, err
	}
	if e.Emit != nil {
		e.Emit(ProofRecord(p))
	}
	slog.Info("capture proof", "action", p.Action, "window", p.Window, "rowsBefore", p.RowsBefore, "rowsAfter", p.RowsAfter)
	return true, nil
}

// ProofRecord is the copy of a proof in otel_logs. It sets no jwt.email, so no query of gateway calls counts it.
func ProofRecord(p CaptureProof) *logspb.LogRecord {
	attrs := []*commonpb.KeyValue{otlplog.Str("ambit.kind", CaptureProofKind), otlplog.Str("ambit.capture.action", p.Action), otlplog.Str("ambit.capture.window", p.Window),
		otlplog.Str("ambit.actor", p.Actor)}
	// No subject hash: the hash of an email is linkable to a list of emails, and otel_logs is read by more people than the capture audit
	// table, which keeps it for the proof.
	if p.Reason != "" {
		attrs = append(attrs, otlplog.Str("ambit.capture.reason", p.Reason))
	}
	if p.Action == ProofRowsDeleted || p.Action == ProofErased {
		attrs = append(attrs, otlplog.Str("ambit.capture.rows_before", strconv.FormatUint(p.RowsBefore, 10)), otlplog.Str("ambit.capture.rows_after", strconv.FormatUint(p.RowsAfter, 10)),
			otlplog.Str("ambit.capture.downloads", strconv.FormatUint(p.Downloads, 10)))
	}
	rec := otlplog.Record(p.Time, CaptureProofKind, attrs...)
	rec.ObservedTimeUnixNano = uint64(time.Now().UnixNano())
	return rec
}

// markDeleted moves an Ended or Stopped window to Deleted. Safe to repeat.
func (c *CaptureWindows) markDeleted(ctx context.Context, name string, at time.Time) error {
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var w v1.CaptureWindow
		if err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: name}, &w); err != nil {
			return client.IgnoreNotFound(err)
		}
		if w.Status.State == v1.CaptureDeleted {
			return nil
		}
		if w.Status.State == v1.CaptureActive {
			return fmt.Errorf("window %s is Active again; its keys were destroyed anyway", name) // cannot happen: Spec is immutable, End passed
		}
		if w.Status.KeysDestroyedAt == nil {
			t := metav1.NewTime(at)
			w.Status.KeysDestroyedAt = &t
		}
		w.Status.State = v1.CaptureDeleted
		return c.Client.Status().Update(ctx, &w)
	})
}

// setKeysDestroyed keeps the time of the key destruction in the status (only the first time).
func (c *CaptureWindows) setKeysDestroyed(ctx context.Context, name string, at time.Time) error {
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var w v1.CaptureWindow
		if err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: name}, &w); err != nil {
			return client.IgnoreNotFound(err)
		}
		if w.Status.KeysDestroyedAt != nil {
			return nil
		}
		t := metav1.NewTime(at)
		w.Status.KeysDestroyedAt = &t
		return c.Client.Status().Update(ctx, &w)
	})
}

// annotate sets one annotation of a window (the console is the only writer of windows).
func (c *CaptureWindows) annotate(ctx context.Context, name, key, value string) error {
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var w v1.CaptureWindow
		if err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: name}, &w); err != nil {
			return err
		}
		if w.Annotations == nil {
			w.Annotations = map[string]string{}
		}
		w.Annotations[key] = value
		return c.Client.Update(ctx, &w)
	})
}

// ErrDeleteRunning: an earlier DELETE of the rows of this window is not done yet, so none is submitted. It is not a failure of the expiry: the
// next pass looks again, and the window stays as it is until the rows are gone.
var ErrDeleteRunning = errors.New("an earlier deletion of the rows is still running")

// ClickHouseCaptureStore is CaptureStore on the console's own ClickHouse connection.
type ClickHouseCaptureStore struct{ DB captureDB }

type captureDB interface {
	execer
	querier
}

func (s ClickHouseCaptureStore) HasProof(ctx context.Context, window, action string) (bool, error) {
	var n uint64
	err := s.row(ctx, &n, "SELECT count() FROM "+capture.AuditTable+" WHERE `window` = ? AND action = ?", window, action)
	return n > 0, err
}

// ErasedPerson is one person who was erased from capture: the hash of the erased mark, and the admin and time of the erase-started record.
type ErasedPerson struct {
	SubjectHash string // hex, as in the ConfigMap key erased.<hash>
	Actor       string // the admin who erased
	At          time.Time
	// EraseID is the ID of the newest erase-started record ("" for a record of an older console).
	EraseID string
	// Detail is the detail of the newest erased record (ResumedDetail for a capture-only recovery proof).
	Detail string
	// Unfinished: in EraseRecords, the newest erase-started record has no erased record after it. In ErasedPeople, the console has a note in the
	// ConfigMap of an erasure that it started and did not finish (the console stopped in the middle of it).
	Unfinished bool
}

// EraseRecords returns the newest erase-started record of each person, by hex subject hash, and whether it was finished. An erasure has an ID: the
// newest erase-started record is finished by an erased record with the same ID, and no other. A record of an older console has no ID: it is finished by
// a later erased record that has none either. The audit rows expire with evidence.retention; the erased mark in the ConfigMap does not, so
// ErasedPeople starts from the marks.
func (s ClickHouseCaptureStore) EraseRecords(ctx context.Context) (map[string]ErasedPerson, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT hex(subject_hash), argMaxIf(actor, time, action = ?), maxIf(time, action = ?) AS started, argMaxIf(erase_id, time, action = ?), argMaxIf(detail, time, action = ?), "+
		"maxIf(time, action = ? AND erase_id = '') AS legacy_finished, groupUniqArrayIf(erase_id, action = ? AND erase_id != '') AS finished_ids "+
		"FROM "+capture.AuditTable+" WHERE action IN (?, ?) GROUP BY subject_hash HAVING countIf(action = ?) > 0",
		ProofEraseStarted, ProofEraseStarted, ProofEraseStarted, ProofErased, ProofErased, ProofErased, ProofEraseStarted, ProofErased, ProofEraseStarted)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ErasedPerson{}
	for rows.Next() {
		var p ErasedPerson
		var legacy time.Time
		var ids []string
		if err := rows.Scan(&p.SubjectHash, &p.Actor, &p.At, &p.EraseID, &p.Detail, &legacy, &ids); err != nil {
			return nil, err
		}
		p.SubjectHash = strings.ToLower(p.SubjectHash)
		finished := p.EraseID == "" && legacy.After(p.At) || p.EraseID != "" && slices.Contains(ids, p.EraseID)
		p.Unfinished = !finished && p.SubjectHash != noSubjectHash
		out[p.SubjectHash] = p
	}
	return out, rows.Err()
}

// Ready says whether the capture audit table exists with its last column erase_id (the console makes the table when capture is first turned
// on, and adds that column after it: until then a record of an erasure cannot be written).
func (s ClickHouseCaptureStore) Ready(ctx context.Context) (bool, error) {
	var n uint64
	err := s.row(ctx, &n, "SELECT count() FROM system.columns WHERE database = currentDatabase() AND table = ? AND name = 'erase_id'", capture.AuditTable)
	return n > 0, err
}

// TableExists says whether the capture audit table exists (with or without erase_id).
func (s ClickHouseCaptureStore) TableExists(ctx context.Context) (bool, error) {
	var n uint64
	err := s.row(ctx, &n, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = ?", capture.AuditTable)
	return n > 0, err
}

// eraseRecords is what ErasedPeople needs of the audit table.
type eraseRecords interface {
	EraseRecords(ctx context.Context) (map[string]ErasedPerson, error)
}

// ErasedPeople lists the people with a permanent erased mark, for the start form and the window page, oldest first. The date and the admin
// come from the erase-started record while it still exists; when the record has expired, At is zero and Actor is empty (show
// "erased, date unknown"). A person whose erasure the console started and did not finish (its note in the ConfigMap) is listed with
// Unfinished set. The list starts from the ConfigMap, which only the console writes: a row of the audit table that has no mark and no note
// is not an erasure and is not listed.
func ErasedPeople(ctx context.Context, keys *CaptureKeys, records eraseRecords) ([]ErasedPerson, error) {
	marks, err := keys.ErasedMarks(ctx)
	if err != nil {
		return nil, err
	}
	notes, err := keys.ErasingMarks(ctx)
	if err != nil {
		return nil, err
	}
	// The marks are the source of truth: when the records cannot be read, the people stay listed, without a date and an admin.
	recs, err := records.EraseRecords(ctx)
	if err != nil {
		slog.Warn("capture: the records of the erasures could not be read; the erased people are listed without a date", "err", err)
		recs = nil
	}
	unfinished := make(map[string]bool, len(notes))
	for _, h := range notes {
		unfinished[h] = true
	}
	seen := make(map[string]bool, len(marks)+len(notes))
	out := make([]ErasedPerson, 0, len(marks)+len(notes))
	for _, h := range append(append([]string{}, marks...), notes...) {
		if seen[h] {
			continue
		}
		seen[h] = true
		p, ok := recs[h]
		if !ok {
			p = ErasedPerson{SubjectHash: h}
		}
		p.Unfinished = unfinished[h]
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

func (s ClickHouseCaptureStore) InsertProof(ctx context.Context, p CaptureProof) error {
	_, err := s.DB.ExecContext(ctx, "INSERT INTO "+capture.AuditTable+" (time, actor, actor_roles, action, `window`, subject_hash, case_ref, rows_before, rows_after, downloads, reason, detail, erase_id) "+
		"VALUES (?, ?, ?, ?, ?, unhex(?), ?, ?, ?, ?, ?, ?, ?)", p.Time.UTC(), p.Actor, proofRole(p.Actor), p.Action, p.Window, padHash(p.SubjectHash), p.Reason, p.RowsBefore, p.RowsAfter,
		uint32(p.Downloads), "", p.Detail, p.EraseID)
	if err != nil {
		return fmt.Errorf("write the %s record: %w", p.Action, err)
	}
	return nil
}

func proofRole(actor string) string {
	if actor == "ambit-console" {
		return "system"
	}
	return "admin"
}

// padHash is the subject hash for unhex: 32 hex characters, or 32 zeros when there is none (the column is FixedString(16)).
func padHash(h string) string {
	if h == "" {
		return noSubjectHash
	}
	return h
}

func (s ClickHouseCaptureStore) CountRows(ctx context.Context, window string) (uint64, error) {
	var n uint64
	err := s.row(ctx, &n, "SELECT count() FROM "+capture.CaptureTable+" WHERE `window` = ?", window)
	return n, err
}

// DeleteRows drops the partitions of the window (one for each day), and deletes what is left. ClickHouse refuses DROP PARTITION for a
// partition over max_partition_size_to_drop (50 GB by default; a window can hold up to 1 TiB). A refused drop is tried again with the limit set to 0 for
// the statement (a query setting since ClickHouse 23.12). A drop that is refused anyway (an older server, or a profile that forbids the setting) is not the
// end: the rows that are left are deleted with the synchronous ALTER ... DELETE, which has no size limit (it rewrites the parts, so it is slower).
func (s ClickHouseCaptureStore) DeleteRows(ctx context.Context, window string) error {
	rows, err := s.DB.QueryContext(ctx, "SELECT DISTINCT partition_id FROM system.parts WHERE database = currentDatabase() AND `table` = ? AND active AND startsWith(partition, ?)",
		capture.CaptureTable, "('"+window+"',")
	if err != nil {
		return fmt.Errorf("list the partitions of window %s: %w", window, err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var dropErrs []error
	for _, id := range ids { // a partition ID is a hash in hex: it holds no quote
		// The plain statement first: a profile that fixes the setting would refuse the second one for every partition.
		drop := "ALTER TABLE " + capture.CaptureTable + " DROP PARTITION ID '" + id + "'"
		if _, err := s.DB.ExecContext(ctx, drop); err != nil {
			if _, err2 := s.DB.ExecContext(ctx, drop+" SETTINGS max_partition_size_to_drop = 0"); err2 != nil {
				slog.Warn("capture: a partition of the window could not be dropped; its rows are deleted instead", "window", window, "partition", id, "err", err2)
				dropErrs = append(dropErrs, fmt.Errorf("drop the partition of window %s: %w", window, errors.Join(err, err2)))
			}
		}
	}
	if n, err := s.CountRows(ctx, window); err != nil || n == 0 {
		return err
	}
	// A DELETE of a very large window can take longer than the client waits for it, and ClickHouse keeps working on it. Another one would only queue
	// behind it: the next pass looks again (#913).
	if running, err := s.mutationRunning(ctx, capture.CaptureTable, "'"+window+"'"); err != nil {
		return err
	} else if running {
		return fmt.Errorf("%w: window %s", ErrDeleteRunning, window)
	}
	if _, err := s.DB.ExecContext(ctx, "ALTER TABLE "+capture.CaptureTable+" DELETE WHERE `window` = ? SETTINGS mutations_sync = 2", window); err != nil {
		return errors.Join(append(dropErrs, fmt.Errorf("delete the rows of window %s: %w", window, err))...)
	}
	return nil
}

func (s ClickHouseCaptureStore) CountDownloads(ctx context.Context, window string) (uint64, error) {
	var n uint64
	err := s.row(ctx, &n, "SELECT sum(downloads) FROM "+capture.AuditTable+" WHERE `window` = ? AND action = 'download'", window)
	return n, err
}

func (s ClickHouseCaptureStore) row(ctx context.Context, dst *uint64, q string, args ...any) error {
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(dst); err != nil {
			return err
		}
	}
	return rows.Err()
}
