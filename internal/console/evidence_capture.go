package console

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
)

// The capture files of the audit export (design 3.8): capture-windows.csv and capture-erasures.csv. They show that content was kept and
// that it was deleted, never the content: a window's scope, times, reason and counters (from the CaptureWindow objects, which stay after
// the window is deleted), the proof records of its deletion (ambit_capture_audit_v1), and the erasures. They have the period and email
// filters of calls.csv, the same formula guard, and their rows count toward evidence.exports.maxRows.

const captureWindowsFile, captureErasuresFile = "capture-windows.csv", "capture-erasures.csv"

// noSubjectHash is how the audit table keeps "no hash" (the column is FixedString(16)).
const noSubjectHash = "00000000000000000000000000000000"

var captureWindowsHeader = []string{"window", "scope_type", "scope", "start", "end", "retention_hours", "reason", "started_by", "started_at", "state",
	"stopped_by", "stopped_at", "stopped_why", "calls", "bytes", "people", "keys_destroyed_at", "rows_deleted_at", "rows_before_deletion", "rows_after_deletion"}

var captureErasuresHeader = []string{"time", "event", "admin", "subject_hash", "case", "rows_before", "rows_after"}

// captureTableSQL tells whether the capture audit table exists (the console makes it when capture is first turned on).
const captureTableSQL = `SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = '` + capture.AuditTable + `'`

// captureProofsSQL reads the records of the deletion of every window: when its keys were destroyed, and its rows before and after.
const captureProofsSQL = "SELECT `window`, action, time, rows_before, rows_after FROM " + capture.AuditTable +
	" WHERE action IN ('keys-destroyed', 'rows-deleted') ORDER BY time"

const captureErasuresWhere = `action IN ('erase-started', 'erased') AND time >= {from:DateTime64(9)} AND time < {to:DateTime64(9)}
  AND ({byPerson:UInt8} = 0 OR subject_hash = unhex({subjectHash:String}))`

// captureErasuresSQL reads the erasure records of [from, to): one for the start and one for the end of each erasure (an erasure that was not
// finished has only the first). The subject is a hash; the email is never kept.
const captureErasuresSQL = "SELECT time, action, actor, lower(hex(subject_hash)), case_ref, rows_before, rows_after FROM " + capture.AuditTable +
	" WHERE " + captureErasuresWhere + " ORDER BY time"

const captureErasuresCountSQL = "SELECT count() FROM " + capture.AuditTable + " WHERE " + captureErasuresWhere

// captureEvidence is what the audit export adds for capture.
type captureEvidence struct {
	files   []exportFile
	queries map[string]string
	notes   []string
	rows    int64 // rows of the capture files, for the maxRows check
}

type captureProofs struct {
	keysDestroyed, rowsDeleted *time.Time
	before, after              uint64
}

// captureEvidence builds the capture part of the audit export for [from, to) (of one person when email is not empty). An install where
// capture was never turned on (no CaptureWindow object and no audit table) gets no capture file; it says so in a note.
func (c *Catalog) captureEvidence(ctx context.Context, from, to time.Time, email string, params clickhouse.Parameters) (*captureEvidence, error) {
	ev := &captureEvidence{queries: map[string]string{}}
	var list v1.CaptureWindowList
	if c.Client != nil {
		if err := c.Client.List(ctx, &list, client.InNamespace(c.Namespace)); err != nil && !meta.IsNoMatchError(err) {
			return nil, fmt.Errorf("list the capture windows: %w", err)
		}
	}
	var tables uint64
	if err := c.Audit.DB.QueryRowContext(exportContext(ctx, params), captureTableSQL).Scan(&tables); err != nil {
		return nil, err
	}
	if tables == 0 && len(list.Items) == 0 {
		ev.notes = []string{"No capture files: content capture (capture.enabled) was never turned on in this installation, so there is no capture window to show. calls.csv has the column capture_window, empty for every call."}
		return ev, nil
	}
	proofs := map[string]*captureProofs{}
	if tables > 0 {
		rows, err := c.Audit.DB.QueryContext(exportContext(ctx, params), captureProofsSQL)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var window, action string
			var at time.Time
			var before, after uint64
			if err := rows.Scan(&window, &action, &at, &before, &after); err != nil {
				return nil, err
			}
			p := proofs[window]
			if p == nil {
				p = &captureProofs{}
				proofs[window] = p
			}
			at = at.UTC()
			if action == "keys-destroyed" {
				p.keysDestroyed = &at
			} else {
				p.rowsDeleted, p.before, p.after = &at, before, after
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	// The windows of the period: the ones that were in force in it, and the ones whose keys or rows were destroyed in it.
	person := strings.ToLower(email)
	inPeriod := func(t *time.Time) bool { return t != nil && !t.Before(from) && t.Before(to) }
	var windows []v1.CaptureWindow
	for _, w := range list.Items {
		p := proofs[w.Name]
		if p == nil {
			p = &captureProofs{}
		}
		end := w.Spec.End.Time // a window that was stopped early ends at the stop
		if at := w.Status.Stopped.At; at != nil && at.Time.Before(end) {
			end = at.Time
		}
		inForce := w.Spec.Start.Time.Before(to) && end.After(from)
		if !inForce && !inPeriod(p.keysDestroyed) && !inPeriod(p.rowsDeleted) {
			continue
		}
		if person != "" && !slices.Contains(lowerAll(w.Spec.Scope.People), person) && strings.ToLower(w.Spec.StartedBy) != person {
			continue
		}
		windows = append(windows, w)
	}
	slices.SortFunc(windows, func(a, b v1.CaptureWindow) int {
		return cmp.Or(a.Spec.Start.Time.Compare(b.Spec.Start.Time), strings.Compare(a.Name, b.Name))
	})
	ev.rows = int64(len(windows))

	// Erasures: filtered by the person's subject hash (the email is not in a record).
	eparams := clickhouse.Parameters{"from": params["from"], "to": params["to"], "byPerson": "0", "subjectHash": ""}
	skipErasures := false
	if person != "" && tables > 0 {
		eparams["byPerson"] = "1"
		hash := ""
		switch {
		case c.Erase == nil || c.Erase.Keys == nil:
			skipErasures = true
		default:
			h, err := c.Erase.Keys.SubjectHash(ctx, person)
			switch {
			case errors.Is(err, ErrCaptureNoSalt):
				skipErasures = true // nothing was ever captured, so nobody has an erasure that the hash could match
			case err != nil:
				return nil, err
			default:
				hash = h
			}
		}
		eparams["subjectHash"] = hash
	}
	if tables > 0 && !skipErasures {
		var n uint64
		if err := c.Audit.DB.QueryRowContext(exportContext(ctx, eparams), captureErasuresCountSQL).Scan(&n); err != nil {
			return nil, err
		}
		ev.rows += int64(n)
	} else {
		skipErasures = true
	}

	ev.queries[captureWindowsFile] = "the CaptureWindow objects (spec and status) and, for the deletion, " + captureProofsSQL
	ev.queries[captureErasuresFile] = captureErasuresSQL
	ev.files = []exportFile{
		{name: captureWindowsFile, header: captureWindowsHeader, rows: func(_ context.Context, w *csvWriter) error {
			for _, win := range windows {
				if err := w.Row(captureWindowCells(win, proofs[win.Name])...); err != nil {
					return err
				}
			}
			return nil
		}},
		{name: captureErasuresFile, header: captureErasuresHeader, rows: func(ctx context.Context, w *csvWriter) error {
			if skipErasures {
				return nil
			}
			rows, err := c.Audit.DB.QueryContext(exportContext(ctx, eparams), captureErasuresSQL)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var at time.Time
				var action, actor, hash, caseRef string
				var before, after uint64
				if err := rows.Scan(&at, &action, &actor, &hash, &caseRef, &before, &after); err != nil {
					return err
				}
				if hash == noSubjectHash {
					hash = "" // an erasure before anything was captured: there was no install salt, so no hash
				}
				if err := w.Row(csvTime(at), action, actor, hash, caseRef, before, after); err != nil {
					return err
				}
			}
			return rows.Err()
		}},
	}
	ev.notes = []string{
		"capture-windows.csv has one row per capture window that was in force in the period, or whose keys or rows were destroyed in it (from the CaptureWindow objects, which stay after the window is deleted): its scope (scope_type and scope), start and end, retention, reason, who started it and when (started_at is the time the window was made), who or what stopped it and why, the counters of what was kept (calls, bytes, people: from the console's last count), and the proof of its deletion. Never content. keys_destroyed_at is the time the window's keys were destroyed (from then on nothing of the window can be read); rows_deleted_at, rows_before_deletion and rows_after_deletion are the proof that the rows were deleted (rows_after_deletion must be 0). Empty keys_destroyed_at and rows_deleted_at: not done yet (the window's content has not expired), or the records are older than evidence.retention and were deleted.",
		"capture-erasures.csv has the erasure records of the period: one with event erase-started when an admin asked, and one with event erased when the deletion was finished (an erasure with only the first was not finished, or its second record is outside the period). The person is a subject_hash (a salted SHA-256, never the email; empty when the erasure was made before anything was captured, so there was no hash); case is the case number the admin gave; rows_before and rows_after are the rows of the person that were in the capture table before and after the deletion. An erasure covers every window of the person at once, so the file has no window column. It does not cover a copy that an admin downloaded: that file is outside Ambit.",
	}
	if person != "" {
		ev.notes = append(ev.notes, "Limited to "+email+": capture-windows.csv has the windows whose scope lists that email (a person scope) or that this person started; a window of a group, agent, server or model scope is not selected by an email, even when it captured this person's calls (a group is whatever the identity provider says it is). capture-erasures.csv has the erasures of this person (by their subject hash).")
	}
	return ev, nil
}

func lowerAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.ToLower(s)
	}
	return out
}

// captureWindowCells is one row of capture-windows.csv.
func captureWindowCells(w v1.CaptureWindow, p *captureProofs) []any {
	if p == nil {
		p = &captureProofs{}
	}
	typ, scope := scopeText(w.Spec.Scope)
	opt := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return csvTime(*t)
	}
	var stoppedAt *time.Time
	if w.Status.Stopped.At != nil {
		t := w.Status.Stopped.At.Time
		stoppedAt = &t
	}
	var before, after any = "", ""
	if p.rowsDeleted != nil {
		before, after = p.before, p.after
	}
	return []any{w.Name, typ, scope, csvTime(w.Spec.Start.Time), csvTime(w.Spec.End.Time), int64(w.Spec.Retention.Duration / time.Hour), w.Spec.Reason,
		w.Spec.StartedBy, csvTime(w.CreationTimestamp.Time), w.Status.State, w.Status.Stopped.By, opt(stoppedAt), w.Status.Stopped.Why,
		w.Status.Captured.Calls, w.Status.Captured.Bytes, w.Status.Captured.People, opt(p.keysDestroyed), opt(p.rowsDeleted), before, after}
}

// scopeText is the scope's kind and its list (the scope has exactly one list).
func scopeText(s v1.CaptureScope) (string, string) {
	for _, l := range []struct {
		kind string
		list []string
	}{{"people", s.People}, {"groups", s.Groups}, {"agents", s.Agents}, {"servers", s.Servers}, {"models", s.Models}} {
		if len(l.list) > 0 {
			return l.kind, strings.Join(l.list, ", ")
		}
	}
	return "", ""
}
