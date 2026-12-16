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

// The capture files of the audit export (design 3.8): capture-windows.csv, capture-views.csv, capture-downloads.csv and capture-erasures.csv. They show that content was kept and
// that it was deleted, never the content: a window's scope, times, reason and counters (from the CaptureWindow objects, which stay after
// the window is deleted), the proof records of its deletion (ambit_capture_audit_v1), and the erasures. They have the period and email
// filters of calls.csv, the same formula guard, and their rows count toward evidence.exports.maxRows.

const captureWindowsFile, captureErasuresFile, captureViewsFile, captureDownloadsFile = "capture-windows.csv", "capture-erasures.csv", "capture-views.csv", "capture-downloads.csv"

// noPersonHash is what capture-windows.csv shows for a person of a people scope when there is no hash to show: capture has not made its
// install salt yet (nothing was ever captured), or this console has no key store.
const noPersonHash = "no hash yet"

// noSubjectHash is how the audit table keeps "no hash" (the column is FixedString(16)).
const noSubjectHash = "00000000000000000000000000000000"

var captureWindowsHeader = []string{"window", "scope_type", "scope", "start", "end", "retention_hours", "reason", "started_by", "started_at", "state",
	"stopped_by", "stopped_at", "stopped_why", "calls", "bytes", "people", "views", "downloads", "keys_destroyed_at", "rows_deleted_at", "rows_before_deletion", "rows_after_deletion"}

var captureErasuresHeader = []string{"time", "event", "admin", "subject_hash", "case", "rows_before", "rows_after", "detail", "erase_id"}

// The records of the admins' reading: one row for each view (a step or a session opened in the console) and for each download. items are
// the steps with stored text, bytes their plain size, people how many people the selection held (subject_hash is the person only when it was
// one person, and only as a hash: the email of the captured person is not in these files). Never the content.
var captureViewsHeader = []string{"time", "window", "admin", "admin_roles", "case", "steps", "items", "bytes", "people", "subject_hash",
	"client_address", "signed_in_at"}

var captureDownloadsHeader = []string{"time", "window", "admin", "admin_roles", "case", "session", "steps", "items", "bytes", "people", "subject_hash",
	"file", "file_id", "file_sha256", "client_address", "signed_in_at"}

// captureTableSQL tells whether the capture audit table exists (the console makes it when capture is first turned on).
const captureTableSQL = `SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = '` + capture.AuditTable + `'`

// captureProofsSQL reads the records of the deletion of every window: when its keys were destroyed, and its rows before and after.
const captureProofsSQL = "SELECT `window`, action, time, rows_before, rows_after FROM " + capture.AuditTable +
	" WHERE action IN ('keys-destroyed', 'rows-deleted') ORDER BY time"

const captureErasuresWhere = `action IN ('erase-started', 'erased', 'erased-late') AND time >= {from:DateTime64(9)} AND time < {to:DateTime64(9)}
  AND ({byPerson:UInt8} = 0 OR subject_hash = unhex({subjectHash:String}))`

// captureErasuresSQL reads the erasure records of [from, to): one for the start and one for the end of each erasure (an erasure that was not
// finished has only the first), and an erased-late record for each time rows of an erased person were found again and deleted. The subject is a hash; the email is never kept.
const captureErasuresSQL = "SELECT time, action, actor, lower(hex(subject_hash)), case_ref, rows_before, rows_after, detail, erase_id FROM " + capture.AuditTable +
	" WHERE " + captureErasuresWhere + " ORDER BY time"

// captureErasuresNoIDSQL is captureErasuresSQL for an audit table of an older release that has no erase_id column yet (the console adds it at its start): the
// column of the file is empty then.
const captureErasuresNoIDSQL = "SELECT time, action, actor, lower(hex(subject_hash)), case_ref, rows_before, rows_after, detail, '' FROM " + capture.AuditTable +
	" WHERE " + captureErasuresWhere + " ORDER BY time"

// captureEraseIDColumnSQL tells whether the audit table has the column erase_id.
const captureEraseIDColumnSQL = `SELECT count() FROM system.columns WHERE database = currentDatabase() AND table = '` + capture.AuditTable + `' AND name = 'erase_id'`

const captureErasuresCountSQL = "SELECT count() FROM " + capture.AuditTable + " WHERE " + captureErasuresWhere

// captureWindowStatsSQL counts the views and the downloads of every window (all the records that are kept, not only the period).
const captureWindowStatsSQL = "SELECT `window`, countIf(action = 'view'), countIf(action = 'download') FROM " + capture.AuditTable + " WHERE `window` != '' GROUP BY `window`"

// captureAccessWhere selects the views or downloads of [from, to). With an email it keeps the records where that person is the admin who
// read (the admin's own email is in the file), or the person whose content was read (found by the person's subject hash: the email of the
// captured person is not compared and not written).
const captureAccessWhere = `time >= {from:DateTime64(9)} AND time < {to:DateTime64(9)}
  AND ({byPerson:UInt8} = 0 OR lower(actor) = {email:String} OR ({subjectHash:String} != '' AND subject_hash = unhex({subjectHash:String})))`

const captureViewsSQL = "SELECT time, `window`, actor, actor_roles, case_ref, length(steps), items, bytes, subjects, lower(hex(subject_hash)), client_address, auth_time FROM " +
	capture.AuditTable + " WHERE action = 'view' AND " + captureAccessWhere + " ORDER BY time"

const captureDownloadsSQL = "SELECT time, `window`, actor, actor_roles, case_ref, session, length(steps), items, bytes, subjects, lower(hex(subject_hash)), " +
	"JSONExtractString(detail, 'file'), JSONExtractString(detail, 'file_id'), file_sha256, client_address, auth_time FROM " +
	capture.AuditTable + " WHERE action = 'download' AND " + captureAccessWhere + " ORDER BY time"

const captureAccessCountSQL = "SELECT countIf(action = 'view'), countIf(action = 'download') FROM " + capture.AuditTable + " WHERE " + captureAccessWhere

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
	stats := map[string][2]uint64{} // views and downloads of each window
	if tables > 0 {
		rows, err := c.Audit.DB.QueryContext(exportContext(ctx, params), captureWindowStatsSQL)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var window string
			var views, downloads uint64
			if err := rows.Scan(&window, &views, &downloads); err != nil {
				return nil, err
			}
			stats[window] = [2]uint64{views, downloads}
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
	// The scope of a people scope is shown as the people's subject hashes, never as emails (the same hash as in capture-views.csv and
	// capture-downloads.csv). It is read here, so that an error of the key store stops the export before any file is written.
	scopes := make(map[string][2]string, len(windows))
	for _, w := range windows {
		typ, text, err := c.captureScopeCells(ctx, w.Spec.Scope)
		if err != nil {
			return nil, err
		}
		scopes[w.Name] = [2]string{typ, text}
	}

	// The person's subject hash (the email is not in a record): erasures, and the views and downloads where the person was the one read, are
	// found by it. No hash (no key store, or nothing was ever captured, so there is no install salt): none of those records can match.
	eparams := clickhouse.Parameters{"from": params["from"], "to": params["to"], "byPerson": "0", "subjectHash": ""}
	skipErasures := false
	subjectHash := ""
	if person != "" && tables > 0 {
		eparams["byPerson"] = "1"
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
				subjectHash = h
			}
		}
		eparams["subjectHash"] = subjectHash
	}
	// Views and downloads: the records of the period, of one person when an email is given (as the admin who read or the person who was read).
	aparams := clickhouse.Parameters{"from": params["from"], "to": params["to"], "byPerson": "0", "email": "", "subjectHash": ""}
	if person != "" {
		aparams["byPerson"], aparams["email"], aparams["subjectHash"] = "1", person, subjectHash
	}
	if tables > 0 {
		var views, downloads uint64
		if err := c.Audit.DB.QueryRowContext(exportContext(ctx, aparams), captureAccessCountSQL).Scan(&views, &downloads); err != nil {
			return nil, err
		}
		ev.rows += int64(views + downloads)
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

	ev.queries[captureWindowsFile] = "the CaptureWindow objects (spec and status); for the deletion " + captureProofsSQL + "; for views and downloads " + captureWindowStatsSQL
	erasuresSQL := captureErasuresSQL
	if tables > 0 && !skipErasures {
		var hasID uint64
		if err := c.Audit.DB.QueryRowContext(exportContext(ctx, eparams), captureEraseIDColumnSQL).Scan(&hasID); err != nil {
			return nil, err
		}
		if hasID == 0 {
			erasuresSQL = captureErasuresNoIDSQL // an older table: the export is made, with an empty erase_id
		}
	}
	ev.queries[captureErasuresFile] = erasuresSQL
	ev.queries[captureViewsFile] = captureViewsSQL
	ev.queries[captureDownloadsFile] = captureDownloadsSQL
	ev.files = []exportFile{
		{name: captureWindowsFile, header: captureWindowsHeader, rows: func(_ context.Context, w *csvWriter) error {
			for _, win := range windows {
				if err := w.Row(captureWindowCells(win, proofs[win.Name], stats[win.Name], scopes[win.Name])...); err != nil {
					return err
				}
			}
			return nil
		}},
		{name: captureViewsFile, header: captureViewsHeader, rows: func(ctx context.Context, w *csvWriter) error {
			return c.writeCaptureAccess(ctx, w, captureViewsSQL, aparams, tables, false)
		}},
		{name: captureDownloadsFile, header: captureDownloadsHeader, rows: func(ctx context.Context, w *csvWriter) error {
			return c.writeCaptureAccess(ctx, w, captureDownloadsSQL, aparams, tables, true)
		}},
		{name: captureErasuresFile, header: captureErasuresHeader, rows: func(ctx context.Context, w *csvWriter) error {
			if skipErasures {
				return nil
			}
			rows, err := c.Audit.DB.QueryContext(exportContext(ctx, eparams), erasuresSQL)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var at time.Time
				var action, actor, hash, caseRef, detail, eraseID string
				var before, after uint64
				if err := rows.Scan(&at, &action, &actor, &hash, &caseRef, &before, &after, &detail, &eraseID); err != nil {
					return err
				}
				if hash == noSubjectHash {
					hash = "" // an erasure before anything was captured: there was no install salt, so no hash
				}
				if err := w.Row(csvTime(at), action, actor, hash, caseRef, before, after, detail, eraseID); err != nil {
					return err
				}
			}
			return rows.Err()
		}},
	}
	ev.notes = []string{
		"capture-windows.csv has one row per capture window that was in force in the period, or whose keys or rows were destroyed in it (from the CaptureWindow objects, which stay after the window is deleted): its scope (scope_type and scope; the people of a person scope are shown as subject hashes, the same hash as in capture-views.csv, never as emails, and as \"" + noPersonHash + "\" when capture has not made its install salt yet; the admin who started or stopped the window is shown by email), start and end, retention, reason, who started it and when (started_at is the time the window was made), who or what stopped it and why, the counters of what was kept (calls, bytes, people: from the console's last count), how many times admins viewed (views) and downloaded (downloads) its content (from the capture audit table; all records that are kept, not only the period), and the proof of its deletion. Never content. keys_destroyed_at is the time the window's keys were destroyed (from then on nothing of the window can be read); rows_deleted_at, rows_before_deletion and rows_after_deletion are the proof that the rows were deleted (rows_after_deletion must be 0). Empty keys_destroyed_at and rows_deleted_at: not done yet (the window's content has not expired), or the records are older than evidence.retention and were deleted.",
		"capture-views.csv has one row for each time an admin opened captured content in the console in the period (time, window, the admin and the admin's roles, the case reference the admin gave, how many steps and items were shown, their size in bytes before compression (the masked text as it was stored), how many people the selection held, the client address of the admin and the time of the admin's last fresh sign-in). subject_hash is the person whose content was shown when it was one person (a salted SHA-256 of the lower-case email, the same hash as in capture-erasures.csv and in the console), and empty when the selection held several people. The email of the captured person is not in these files: to find a person's rows, hash the email the same way, or look the person up in the console (Capture, People). The admin's own email is in the file. The record is written before the content is shown, so a row exists for every view, and a view whose record could not be written showed nothing. Never content. Records older than evidence.retention are deleted.",
		"capture-downloads.csv has one row for each download of captured content in the period, with the same columns as capture-views.csv and, besides: session (the replay address of the session for a download of one session, with the hash of the person in place of the email; empty for a whole window), file and file_id (the file name and its ID), and file_sha256 (the SHA-256 of the file that was sent: a copy that is found later can be matched to its row). The file itself is outside Ambit and no retention reaches it.",
		"capture-erasures.csv has the erasure records of the period: one with event erase-started when an admin asked, and one with event erased when the deletion was finished (an erasure with only the first was not finished, or its second record is outside the period; a finished erasure can have a second erased record, because every step is safe to repeat and two console pods may recover the same one). The person is a subject_hash (a salted SHA-256, never the email; empty when the erasure was made before anything was captured, so there was no hash); case is the case number the admin gave; rows_before and rows_after are the rows of the person that were in the capture table before and after the deletion; detail is a note of the console (empty for an erasure that an admin asked for and the console did to the end; for an erasure that the console finished after a restart it says that only the capture rows were done, so the person's Sessions rows need a new erasure with the email address); erase_id (the last column) is the ID of the erasure: an erased record ends the erase-started record with the same erase_id, which tells two erasures of one person apart (empty for a record that an older console wrote, and for erased-late). An erased-late record (event erased-late, admin ambit-console) says that rows of an erased person were found in the capture table after the erasure and deleted again; ClickHouse can still store a write that the receiver had given up on, and the console checks every erased person every 10 minutes. An erasure covers every window of the person at once, so the file has no window column. It does not cover a copy that an admin downloaded: that file is outside Ambit.",
	}
	if person != "" {
		ev.notes = append(ev.notes, "Limited to "+email+": capture-windows.csv has the windows whose scope lists that email (a person scope) or that this person started; a window of a group, agent, server or model scope is not selected by an email, even when it captured this person's calls (a group is whatever the identity provider says it is). capture-erasures.csv has the erasures of this person (by their subject hash). capture-views.csv and capture-downloads.csv have the records where this person is the admin who read, or the person whose content was read (found by the subject hash).")
	}
	return ev, nil
}

// captureWindowCells is one row of capture-windows.csv; scope is the scope's kind and its text (see captureScopeCells).
func captureWindowCells(w v1.CaptureWindow, p *captureProofs, st [2]uint64, scope [2]string) []any {
	if p == nil {
		p = &captureProofs{}
	}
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
	return []any{w.Name, scope[0], scope[1], csvTime(w.Spec.Start.Time), csvTime(w.Spec.End.Time), int64(w.Spec.Retention.Duration / time.Hour), w.Spec.Reason,
		w.Spec.StartedBy, csvTime(w.CreationTimestamp.Time), w.Status.State, w.Status.Stopped.By, opt(stoppedAt), w.Status.Stopped.Why,
		w.Status.Captured.Calls, w.Status.Captured.Bytes, w.Status.Captured.People, st[0], st[1], opt(p.keysDestroyed), opt(p.rowsDeleted), before, after}
}

// captureScopeCells is the scope's kind and its text for capture-windows.csv: the list of the scope, except that a person is shown as the
// subject hash (a salted SHA-256 of the lower-case email, the hash of capture-views.csv) and never as an email. A person without a hash
// (capture has not made its install salt yet, or this console has no key store) is shown as noPersonHash.
func (c *Catalog) captureScopeCells(ctx context.Context, s v1.CaptureScope) (string, string, error) {
	typ, text := scopeText(s)
	if typ != "people" {
		return typ, text, nil
	}
	shown := make([]string, 0, len(s.People))
	for _, p := range s.People {
		h := noPersonHash
		if c.Erase != nil && c.Erase.Keys != nil {
			got, err := c.Erase.Keys.SubjectHash(ctx, p)
			switch {
			case err == nil:
				h = got
			case !errors.Is(err, ErrCaptureNoSalt):
				return "", "", err
			}
		}
		shown = append(shown, h)
	}
	return typ, strings.Join(shown, ", "), nil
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

// writeCaptureAccess writes the rows of capture-views.csv or capture-downloads.csv. Without the audit table there is nothing to read.
func (c *Catalog) writeCaptureAccess(ctx context.Context, w *csvWriter, query string, params clickhouse.Parameters, tables uint64, download bool) error {
	if tables == 0 {
		return nil
	}
	rows, err := c.Audit.DB.QueryContext(exportContext(ctx, params), query)
	if err != nil {
		return err
	}
	defer rows.Close()
	opt := func(t time.Time) string { // the table keeps "no sign-in time" as the epoch
		if t.Unix() <= 0 {
			return ""
		}
		return csvTime(t)
	}
	for rows.Next() {
		var at, signedIn time.Time
		var window, admin, roles, caseRef, hash, address string
		var steps, people, items, bytes uint64
		var session, file, fileID, sum string
		var err error
		if download {
			err = rows.Scan(&at, &window, &admin, &roles, &caseRef, &session, &steps, &items, &bytes, &people, &hash, &file, &fileID, &sum, &address, &signedIn)
		} else {
			err = rows.Scan(&at, &window, &admin, &roles, &caseRef, &steps, &items, &bytes, &people, &hash, &address, &signedIn)
		}
		if err != nil {
			return err
		}
		if hash == noSubjectHash {
			hash = "" // the selection held several people
		}
		cells := []any{csvTime(at), window, admin, roles, caseRef}
		if download {
			cells = append(cells, sessionWithoutEmail(session, hash))
		}
		cells = append(cells, steps, items, bytes, people, hash)
		if download {
			cells = append(cells, file, fileID, sum)
		}
		cells = append(cells, address, opt(signedIn))
		if err := w.Row(cells...); err != nil {
			return err
		}
	}
	return rows.Err()
}

// sessionWithoutEmail is the replay address of a session ("kind/value/start") for the download file. The value of a person's session is
// the person's email: the file shows "person:" and the subject hash instead, so that the email of the captured person is not in it.
func sessionWithoutEmail(session, hash string) string {
	parts := strings.SplitN(session, "/", 3)
	if len(parts) != 3 || !strings.Contains(parts[1], "@") {
		return session
	}
	parts[1] = "person:" + hash
	return strings.Join(parts, "/")
}
