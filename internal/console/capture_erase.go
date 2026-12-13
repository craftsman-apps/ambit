package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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

// ErrCaptureNeverOn: capture was never turned on, so the capture audit table does not exist, no record of an erasure can be written, and there is
// nothing of the person to erase. The erase route answers 409 with this text.
var ErrCaptureNeverOn = errors.New("Capture was never turned on in this install, so there is nothing to erase and no record of an erasure can be written. " +
	"Turn capture on (capture.enabled) before you erase a person from it; the other stores are cleaned by the statements in docs/offboarding.md.")

// ResumedDetail is the detail of an erased record that the console wrote after a restart: only the capture rows were deleted again.
const ResumedDetail = "finished by the console after a restart: the rows in the capture table only; the person's Sessions rows are deleted only by a new erasure that names their email address; the admin and the case are in the erase-started record"

// CaptureEraseStore is what an erasure uses of ClickHouse, besides the proof records.
type CaptureEraseStore interface {
	InsertProof(ctx context.Context, p CaptureProof) error
	// Ready says whether the capture audit table exists (it does not when capture was never turned on).
	Ready(ctx context.Context) (bool, error)
	// EraseRecords returns the newest erase-started record of each person (hex subject hash), and whether an erased record came after it.
	EraseRecords(ctx context.Context) (map[string]ErasedPerson, error)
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
	// Database is the database of the audit tables, for the statements that the answer prints (default "otel").
	Database string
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
	if ready, err := e.Store.Ready(ctx); err != nil {
		return nil, err
	} else if !ready {
		return nil, ErrCaptureNeverOn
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
	// The order of the writes: (1) the key erasing.<hash> in the ConfigMap, (2) the record erase-started, (3) the mark erased.<hash>, (4) the
	// deletions, (5) the record erased, (6) the key is removed. The console stopped after any of them is finished at its next start from the
	// key (Resume); nothing is deleted before the record (2) exists, and a failed (2) removes the key again.
	if !noCapture {
		if err := e.Keys.MarkErasing(ctx, hash); err != nil {
			return nil, fmt.Errorf("note the erasure: %w", err)
		}
	}
	if err := e.record(ctx, CaptureProof{Time: now().UTC(), Action: ProofEraseStarted, Actor: admin, SubjectHash: hash, Reason: reason}); err != nil {
		if !noCapture {
			if cerr := e.Keys.ClearErasing(context.WithoutCancel(ctx), hash); cerr != nil {
				slog.Warn("capture: the note of an erasure that did not start could not be removed (the next start finishes it)", "err", cerr)
			}
		}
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
	if !noCapture {
		if err := e.Keys.ClearErasing(ctx, hash); err != nil { // the erasure is done: a key that stays is removed at the next start
			slog.Warn("capture: the note of a finished erasure could not be removed", "err", err)
		}
	}
	db := chIdentifier(e.Database)
	return &EraseResult{CaptureRows: before, SessionRows: steps, Statements: []string{
		"ALTER TABLE " + db + ".otel_logs DELETE WHERE LogAttributes['jwt.email'] = '" + email + "';",
		"ALTER TABLE " + db + ".ambit_calls_daily_v3 DELETE WHERE email = '" + email + "';",
	}, Note: "Run the statements as an admin of the ClickHouse: they remove the person from the audit records and the usage summary, which Ambit does not delete from by itself " +
		"(docs/offboarding.md). A call that has no email, only the token's subject, is found by LogAttributes['jwt.sub'] and subject. Calls that were in a window stay in the " +
		"customer's own ClickHouse backups until the backups expire. The Sessions backfill runs once, when the table is made, so it cannot bring erased rows back (unless the Sessions table is dropped and made again: then run the otel_logs statement first)."}, nil
}

// chIdentifier is a database name for a statement: "otel" when none is set, and in backticks when it is not a plain name.
func chIdentifier(db string) string {
	if db == "" {
		db = "otel"
	}
	if plainName.MatchString(db) {
		return db
	}
	return "`" + strings.NewReplacer("\\", "\\\\", "`", "\\`").Replace(db) + "`"
}

var plainName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Resume finishes the capture part of every erasure that the console started and did not finish (it stopped between the first write and the
// last one of Erase). Only the console's own note counts: the key erasing.<hash> in the ConfigMap, which only the console writes. A row in the
// audit table alone is not enough, because more people than the console can write to ClickHouse. For each such person it sets the erased mark
// again, waits for the receiver, deletes the person's rows by their hash and writes the record erased in the name of the console (it never
// copies an admin or a case from a row it read). A person whose erased record is there already is only cleaned from the notes, so a second
// start repeats nothing. It returns how many erasures it finished.
//
// The person's email is not kept, so the Sessions rows and the statements of the answer are left: the erased record says so (ResumedDetail),
// and an erasure that is asked again does them.
func (e *CaptureErase) Resume(ctx context.Context) (int, error) {
	notes, err := e.Keys.ErasingMarks(ctx)
	if err != nil || len(notes) == 0 {
		return 0, err
	}
	ready, err := e.Store.Ready(ctx)
	if err != nil || !ready {
		return 0, err // no audit table: nothing can be proved, and Erase makes the note only after it found the table
	}
	recs, err := e.Store.EraseRecords(ctx)
	if err != nil {
		return 0, err
	}
	var errs []error
	var todo []string
	for _, h := range notes {
		if p, ok := recs[h]; ok && !p.Unfinished {
			// The erased record is written already (the console stopped before it removed the note).
			if err := e.Keys.ClearErasing(ctx, h); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		// One person whose mark cannot be written does not hold back the others; the error is returned at the end, and the next try does them all again.
		if err := e.Keys.MarkErased(ctx, h); err != nil {
			errs = append(errs, fmt.Errorf("mark the person as erased: %w", err))
			continue
		}
		todo = append(todo, h)
	}
	if len(todo) == 0 {
		return 0, errors.Join(errs...)
	}
	select { // the receiver reads the marks every 5 seconds: the same wait as in Erase
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-time.After(e.Settle):
	}
	now := time.Now
	if e.Now != nil {
		now = e.Now
	}
	done := 0
	for _, h := range todo {
		before, after, err := e.Store.EraseSubject(ctx, h)
		if err == nil && after != 0 {
			err = fmt.Errorf("%d rows of a person are still in the capture table after the deletion; it is tried again", after)
		}
		if err == nil {
			err = e.record(ctx, CaptureProof{Time: now().UTC(), Action: ProofErased, Actor: "ambit-console", SubjectHash: h, RowsBefore: before, RowsAfter: after, Detail: ResumedDetail})
		}
		if err == nil {
			err = e.Keys.ClearErasing(ctx, h)
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		done++
	}
	return done, errors.Join(errs...)
}

// RunResume calls Resume until it works once (ClickHouse may not answer at the start), with the wait of the window sweep between tries.
func (e *CaptureErase) RunResume(ctx context.Context) {
	for failed := 0; ctx.Err() == nil; failed++ {
		n, err := e.Resume(ctx)
		if err == nil {
			if n > 0 {
				slog.Warn("capture: erasures that were not finished before the restart are finished", "erasures", n)
			}
			return
		}
		wait := captureRetry(failed)
		if failed == 0 || wait == 5*time.Minute {
			slog.Error("capture: an unfinished erasure could not be finished", "err", err, "retry in", wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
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
		case errors.Is(err, ErrCaptureNeverOn):
			writeErr(w, http.StatusConflict, err.Error())
		case errors.Is(err, context.Canceled):
			// the browser left before the first record was written; nothing happened
		case err != nil:
			slog.Error("capture erase", "err", err)
			// The admin gets the text of the error: an erasure that did not finish is asked again, and the reason says what to look at.
			writeErr(w, http.StatusInternalServerError, "The erasure did not finish: "+err.Error()+". Ask again: every step is safe to repeat.")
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
