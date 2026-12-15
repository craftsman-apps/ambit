package console

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/craftsman-apps/ambit/internal/capture"
)

// ClickHouseCaptureStore reads captured content and writes the records of the admins' acts (CaptureAccessStore). The console is the only
// reader of ambit_capture_v1: ambit-capture has INSERT only.

var _ CaptureAccessStore = ClickHouseCaptureStore{}

var hex32 = regexp.MustCompile(`^[0-9a-f]{32}$`)

// stepFilter is " AND step_id IN (?,?)" and its arguments; empty for the whole window.
func stepFilter(steps []string) (string, []any) {
	if steps == nil {
		return "", nil
	}
	args := make([]any, len(steps))
	for i, s := range steps {
		args[i] = s
	}
	return " AND step_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(steps)), ",") + ")", args
}

// captureLive keeps the rows that are not past their retention at one moment the caller gives (its argument), not at the clock of the database:
// a download reads the file twice and both reads must see the same rows.
const captureLive = " AND expires_at > ?"

func (s ClickHouseCaptureStore) InsertAccess(ctx context.Context, a CaptureAccess) error {
	at := a.AuthTime
	if at.IsZero() {
		at = time.Unix(0, 0)
	}
	steps := a.Steps
	if steps == nil {
		steps = []string{}
	}
	// The record must be on disk when the insert answers: a server profile with async_insert and wait_for_async_insert=0 would answer first.
	ctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"async_insert": 0, "wait_for_async_insert": 1}))
	_, err := s.DB.ExecContext(ctx, "INSERT INTO "+capture.AuditTable+" (time, actor, actor_roles, action, `window`, session, steps, subject_hash, subject, case_ref, client_address, auth_time, "+
		"items, bytes, file_sha256, subjects, downloads, reason, detail) VALUES (?, ?, ?, ?, ?, ?, ?, unhex(?), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		a.Time.UTC(), a.Actor, a.Roles, a.Action, a.Window, a.Session, steps, padHash(a.SubjectHash), a.Subject, a.Case, a.Address, at.UTC(),
		a.Items, a.Bytes, a.FileSHA256, a.Subjects, a.Downloads, a.Reason, a.Detail)
	if err != nil {
		return fmt.Errorf("write the %s record: %w", a.Action, err)
	}
	return nil
}

func (s ClickHouseCaptureStore) Count(ctx context.Context, window string, steps []string, at time.Time) (CaptureCount, error) {
	where, args := stepFilter(steps)
	rows, err := s.DB.QueryContext(ctx, "SELECT uniqExact(step_id), uniqExactIf(step_id, note IN ('', ?)), sum(toUInt64(plain_bytes)), uniqExact(subject_hash), toUnixTimestamp(max(expires_at)) FROM "+
		capture.CaptureTable+" WHERE `window` = ?"+captureLive+where, append([]any{capture.NoteReference, window, at.UTC()}, args...)...)
	if err != nil {
		return CaptureCount{}, err
	}
	defer rows.Close()
	var c CaptureCount
	var last int64
	if rows.Next() {
		var n, items, subjects uint64
		if err := rows.Scan(&n, &items, &c.PlainBytes, &subjects, &last); err != nil {
			return CaptureCount{}, err
		}
		c.Steps, c.Items, c.Subjects = int(n), int(items), int(subjects)
	}
	if last > 0 {
		c.LastExpiry = time.Unix(last, 0)
	}
	return c, rows.Err()
}

const captureRowColumns = "toUnixTimestamp64Nano(ts), lower(hex(subject_hash)), step_id, call_id, part, seq, lower(hex(msg_hash)), note, sealed, plain_bytes, cut, masked_places, toUnixTimestamp(expires_at)"

func scanCaptureRows(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]CaptureRow, error) {
	var out []CaptureRow
	for rows.Next() {
		var r CaptureRow
		var ns, exp int64
		var sealed string
		var cut uint8
		if err := rows.Scan(&ns, &r.SubjectHash, &r.StepID, &r.CallID, &r.Part, &r.Seq, &r.MsgHash, &r.Note, &sealed, &r.PlainBytes, &cut, &r.Masked, &exp); err != nil {
			return nil, err
		}
		r.TS, r.Cut, r.Sealed, r.Expires = time.Unix(0, ns), cut != 0, []byte(sealed), time.Unix(exp, 0)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s ClickHouseCaptureStore) Rows(ctx context.Context, window string, steps []string, at time.Time) ([]CaptureRow, error) {
	where, args := stepFilter(steps)
	rows, err := s.DB.QueryContext(ctx, "SELECT "+captureRowColumns+" FROM "+capture.CaptureTable+" WHERE `window` = ?"+captureLive+where+" ORDER BY ts, step_id, part, seq",
		append([]any{window, at.UTC()}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCaptureRows(rows)
}

func (s ClickHouseCaptureStore) StepIDs(ctx context.Context, window string, steps []string, at time.Time) ([]string, error) {
	where, args := stepFilter(steps)
	rows, err := s.DB.QueryContext(ctx, "SELECT step_id FROM "+capture.CaptureTable+" WHERE `window` = ?"+captureLive+where+" GROUP BY step_id ORDER BY min(ts), step_id",
		append([]any{window, at.UTC()}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s ClickHouseCaptureStore) References(ctx context.Context, window string, want []CaptureRef, at time.Time) ([]CaptureRow, error) {
	seen := map[CaptureRef]bool{}
	var pairs []string
	for _, w := range want {
		if !hex32.MatchString(w.SubjectHash) || !hex32.MatchString(w.MsgHash) || seen[w] { // hex that ClickHouse gave: nothing else is put into the statement
			continue
		}
		seen[w] = true
		pairs = append(pairs, "(unhex('"+w.SubjectHash+"'), unhex('"+w.MsgHash+"'))")
	}
	if len(pairs) == 0 {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT "+captureRowColumns+" FROM "+capture.CaptureTable+" WHERE `window` = ? AND note = '' AND length(sealed) > 0"+captureLive+
		" AND (subject_hash, msg_hash) IN ("+strings.Join(pairs, ",")+") ORDER BY ts", window, at.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCaptureRows(rows)
}

func (s ClickHouseCaptureStore) WindowStats(ctx context.Context) (map[string]CaptureWindowStats, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT `window`, countIf(action = 'view'), sumIf(downloads, action = 'download'), countIf(action = 'rows-deleted'), maxIf(rows_after, action = 'rows-deleted'), "+
		"maxIf(downloads, action = 'rows-deleted') FROM "+capture.AuditTable+" WHERE `window` != '' GROUP BY `window`")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]CaptureWindowStats{}
	for rows.Next() {
		var w string
		var st CaptureWindowStats
		var proofs uint64
		if err := rows.Scan(&w, &st.Views, &st.Downloads, &proofs, &st.RowsAfter, &st.DownloadsAtProof); err != nil {
			return nil, err
		}
		st.RowsDeleted = proofs > 0
		out[w] = st
	}
	return out, rows.Err()
}

func (s ClickHouseCaptureStore) StepViews(ctx context.Context, window, step string, limit int) ([]CaptureViewRef, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT actor, time FROM "+capture.AuditTable+" WHERE `window` = ? AND action = 'view' AND has(steps, ?) ORDER BY time DESC LIMIT ?", window, step, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CaptureViewRef
	for rows.Next() {
		var v CaptureViewRef
		if err := rows.Scan(&v.By, &v.At); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
