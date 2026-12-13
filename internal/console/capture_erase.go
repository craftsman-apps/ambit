package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/craftsman-apps/ambit/internal/capture"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
)

// ProofEraseStarted is the record that comes before any deletion of an erasure.
const ProofEraseStarted = "erase-started"

// emailForStatements: what may be written into a SQL statement between single quotes.
//
// It needs one @: the shared subject of calls without an identity ("unknown") is not a person and must not be erased and marked.
var emailForStatements = regexp.MustCompile(`^[^'"\\\x00-\x1f\x7f\s@]{1,100}@[^'"\\\x00-\x1f\x7f\s@]{1,100}$`)

// CaptureEraseStore is what an erasure uses of ClickHouse, besides the proof records.
type CaptureEraseStore interface {
	InsertProof(ctx context.Context, p CaptureProof) error
	// EraseSubject deletes the rows of one person (subject hash) in every window and returns how many rows there were before and after.
	EraseSubject(ctx context.Context, subjectHash string) (before, after uint64, err error)
	// EraseSteps deletes the person's rows in the Sessions table (ambit_steps_v1) and returns how many there were.
	EraseSteps(ctx context.Context, email string) (uint64, error)
}

// CaptureErase erases one person from capture (keys design A: one key pair per window, so a person's rows are told apart by the subject
// hash and are deleted; no key is destroyed for one person).
type CaptureErase struct {
	Keys  *CaptureKeys
	Store CaptureEraseStore
	Emit  func(*logspb.LogRecord)
	// Settle is how long to wait after the marker: ambit-capture reads the marker every 5 seconds (the last one is kept when a read fails), checks
	// it again before each write (the keys it uses are at most 20 seconds old, or it stores nothing), and it waits at most 20 seconds for an insert, so after
	// this wait the receiver writes no row of the person any more. ClickHouse may still commit an insert that the receiver gave up: see the follow-up issue.
	Settle time.Duration
	Now    func() time.Time
}

// EraseResult is what the admin sees after an erasure.
type EraseResult struct {
	// CaptureRows and SessionRows are the rows deleted from ambit_capture_v1 and ambit_steps_v1.
	CaptureRows uint64 `json:"captureRows"`
	SessionRows uint64 `json:"sessionRows"`
	// Statements delete the person from the stores that Ambit does not delete from by itself (docs/offboarding.md); an admin of the
	// ClickHouse runs them.
	Statements []string `json:"statements"`
	Note       string   `json:"note"`
}

// Erase does the erasure. admin and email are lower-cased. The first record is written before anything is deleted: when it cannot be
// written, nothing happens. Every step is safe to repeat, so an erasure that failed in the middle is finished by asking again.
func (e *CaptureErase) Erase(ctx context.Context, admin, email, reason string) (*EraseResult, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	reason = strings.TrimSpace(reason)
	if !emailForStatements.MatchString(email) {
		return nil, inputErr("Give the person's email address (one @, at most 100 characters on each side, no quote, backslash or space).")
	}
	if reason == "" || len([]rune(reason)) > 200 {
		return nil, inputErr("Give a reason or a case number, at most 200 characters.")
	}
	if strings.Contains(strings.ToLower(reason), email) {
		return nil, inputErr("Do not write the person's email address in the reason: it would stay in the record of the erasure. Use a case number.")
	}
	hash, err := e.Keys.SubjectHash(ctx, email)
	noCapture := errors.Is(err, ErrCaptureNoSalt) // nothing was ever captured: only the Sessions rows and the statements are left to do
	if err != nil && !noCapture {
		return nil, err
	}
	now := time.Now
	if e.Now != nil {
		now = e.Now
	}
	admin = strings.ToLower(strings.TrimSpace(admin))
	if err := e.record(ctx, CaptureProof{Time: now().UTC(), Action: ProofEraseStarted, Actor: admin, SubjectHash: hash, Reason: reason}); err != nil {
		return nil, err
	}
	// From here on the erasure goes on when the browser leaves: a half-finished erasure would leave the marker and the rows.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	var before, after uint64
	if !noCapture {
		if err := e.Keys.MarkErased(ctx, hash); err != nil {
			return nil, fmt.Errorf("mark the person as erased: %w", err)
		}
		time.Sleep(e.Settle)
		if before, after, err = e.Store.EraseSubject(ctx, hash); err != nil {
			return nil, err
		}
		if after != 0 {
			return nil, fmt.Errorf("%d rows of the person are still in the capture table after the deletion; ask again", after)
		}
	}
	steps, err := e.Store.EraseSteps(ctx, email)
	if err != nil {
		return nil, err
	}
	if err := e.record(ctx, CaptureProof{Time: now().UTC(), Action: ProofErased, Actor: admin, SubjectHash: hash, Reason: reason, RowsBefore: before, RowsAfter: after}); err != nil {
		return nil, err
	}
	return &EraseResult{CaptureRows: before, SessionRows: steps, Statements: []string{
		"ALTER TABLE otel.otel_logs DELETE WHERE LogAttributes['jwt.email'] = '" + email + "';",
		"ALTER TABLE otel.ambit_calls_daily_v3 DELETE WHERE email = '" + email + "';",
	}, Note: "Run the statements as an admin of the ClickHouse: they remove the person from the audit records and the usage summary, which Ambit does not delete from by itself " +
		"(docs/offboarding.md). A call that has no email, only the token's subject, is found by LogAttributes['jwt.sub'] and subject. Calls that were in a window stay in the " +
		"customer's own ClickHouse backups until the backups expire. The Sessions backfill runs once, when the table is made, so it cannot bring erased rows back (unless the Sessions table is dropped and made again: then run the otel_logs statement first)."}, nil
}

func (e *CaptureErase) record(ctx context.Context, p CaptureProof) error {
	if err := e.Store.InsertProof(ctx, p); err != nil {
		return err
	}
	if e.Emit != nil {
		e.Emit(ProofRecord(p))
	}
	return nil
}

// registerCapture adds POST /api/capture/erase (admins only). The route exists when the console can reach the capture store.
func (c *Catalog) registerCapture(mux *http.ServeMux, allow func(string, func(http.ResponseWriter, *http.Request, Session), ...string) http.HandlerFunc, auth *Auth) {
	if c.Erase == nil {
		return
	}
	mux.HandleFunc("POST /api/capture/erase", allow("only admins can erase a person from capture", func(w http.ResponseWriter, r *http.Request, s Session) {
		if _, ok := c.needFresh(w, s, auth); !ok { // the same fresh sign-in as a start and the first content (5c review L2)
			return
		}
		var in struct {
			Email  string `json:"email"`
			Reason string `json:"reason"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, "send {\"email\": ..., \"reason\": ...}")
			return
		}
		res, err := c.Erase.Erase(r.Context(), s.Email, in.Email, in.Reason)
		var bad *CaptureInputError
		switch {
		case errors.As(err, &bad):
			writeErr(w, http.StatusBadRequest, bad.Msg)
		case err != nil:
			serverErr(w, err)
		default:
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, res)
		}
	}, RoleAdmin))
}

// ClickHouse side of an erasure.

func (s ClickHouseCaptureStore) EraseSubject(ctx context.Context, subjectHash string) (before, after uint64, err error) {
	const where = " WHERE subject_hash = unhex(?)"
	if err = s.row(ctx, &before, "SELECT count() FROM "+capture.CaptureTable+where, subjectHash); err != nil {
		return
	}
	if _, err = s.DB.ExecContext(ctx, "ALTER TABLE "+capture.CaptureTable+" DELETE"+where+" SETTINGS mutations_sync = 2", subjectHash); err != nil {
		return 0, 0, fmt.Errorf("delete the rows of the person: %w", err)
	}
	err = s.row(ctx, &after, "SELECT count() FROM "+capture.CaptureTable+where, subjectHash)
	return
}

func (s ClickHouseCaptureStore) EraseSteps(ctx context.Context, email string) (uint64, error) {
	var exists uint64
	if err := s.row(ctx, &exists, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = ?", stepsTable); err != nil || exists == 0 {
		return 0, err // no Sessions table: nothing to delete
	}
	var n uint64
	const where = " WHERE email = ? OR actor = ?"
	if err := s.row(ctx, &n, "SELECT count() FROM "+stepsTable+where, email, email); err != nil {
		return 0, err
	}
	if _, err := s.DB.ExecContext(ctx, "ALTER TABLE "+stepsTable+" DELETE"+where+" SETTINGS mutations_sync = 2", email, email); err != nil {
		return 0, fmt.Errorf("delete the Sessions rows of the person: %w", err)
	}
	return n, nil
}
