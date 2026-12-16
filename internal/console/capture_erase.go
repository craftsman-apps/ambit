package console

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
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

// ErrCaptureStarting: capture is turned on, but the capture audit table is not made yet (the console makes it a few seconds after it starts, or
// after capture is first turned on). Nothing was written; the same request works a few seconds later. The routes answer 503 with this text.
var ErrCaptureStarting = errors.New("Capture is starting. Try again in a few seconds.")

// ResumedDetail is the detail of an erased record that the console wrote after a restart: only the capture rows were deleted again.
const ResumedDetail = "finished by the console after a restart: the rows in the capture table only; the person's Sessions rows are deleted only by a new erasure that names their email address; the admin and the case are in the erase-started record"

// CaptureEraseStore is what an erasure uses of ClickHouse, besides the proof records.
type CaptureEraseStore interface {
	InsertProof(ctx context.Context, p CaptureProof) error
	// Ready says whether the capture audit table exists with its last column erase_id: a record of an erasure can be written. It is false when
	// capture was never turned on (no table) and, for a short time, when an older table has not got the column yet.
	Ready(ctx context.Context) (bool, error)
	// TableExists says whether the capture audit table exists, with or without the column erase_id.
	TableExists(ctx context.Context) (bool, error)
	// EraseRecords returns the newest erase-started record of each person (hex subject hash), and whether an erased record came after it.
	EraseRecords(ctx context.Context) (map[string]ErasedPerson, error)
	// EraseSubject deletes the rows of one person (subject hash) in every window and returns how many rows there were before and after.
	EraseSubject(ctx context.Context, subjectHash string) (before, after uint64, err error)
	// EraseLate deletes again the rows of erased people (hex subject hashes) that ClickHouse stored after their erasure, and says for each person
	// that had such rows how many there were and how many are left. A person whose rows are being deleted by an unfinished DELETE is left to it.
	EraseLate(ctx context.Context, hashes []string) ([]LateErasure, error)
	// EraseSteps deletes the person's rows in the Sessions table (ambit_steps_v1) and returns how many there were and the
	// token subjects (issuer, subject) it found for the person.
	EraseSteps(ctx context.Context, email string) (uint64, []ErasedSubject, error)
	// AddSubjectTombstones stores the salted hashes of the erased subjects (pairs, and subjects without a known issuer) so a
	// later subject fill deletes rows of those subjects even when otel_logs no longer holds the email rows.
	AddSubjectTombstones(ctx context.Context, pairHashes, anyHashes []string) error
}

// ErasedSubject is a token subject found at an erasure, with its token issuer ("" when the record has none or it is unknown).
type ErasedSubject struct {
	Subject string
	Issuer  string
}

// CaptureErase erases one person from capture (keys design A: one key pair per window, so a person's rows are told apart by the subject
// hash and are deleted; no key is destroyed for one person).
type CaptureErase struct {
	Keys  *CaptureKeys
	Store CaptureEraseStore
	Emit  func(*logspb.LogRecord)
	// Settle is how long to wait after the marker: ambit-capture reads the marker every 5 seconds (the last one is kept when a read fails), checks
	// it again before each write (the keys it uses are at most 20 seconds old, or it stores nothing), and it waits at most 20 seconds for an insert, so after
	// this wait the receiver writes no row of the person any more. ClickHouse may still commit an insert that the receiver gave up: SweepErased deletes
	// such a row later, so the result does not depend on that timing (#903).
	Settle time.Duration
	Now    func() time.Time
	// Enabled is capture.enabled: with it on, a capture audit table that is not there yet means "starting", not "never turned on".
	Enabled bool
	// Database is the database of the audit tables, for the statements that the answer prints (default "otel").
	Database string

	mu     sync.Mutex
	active map[string]bool // the people whose erasure or recovery runs in this process: the sweep leaves them to it
}

// ErrErasureRunning: an erasure of the same person runs in this console now.
var ErrErasureRunning = errors.New("An erasure of this person is running. Wait until it has finished, then ask again if the answer says it did not.")

// begin marks a person as being erased by this process; it is false when that is the case already.
func (e *CaptureErase) begin(hash string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active[hash] {
		return false
	}
	if e.active == nil {
		e.active = map[string]bool{}
	}
	e.active[hash] = true
	return true
}

func (e *CaptureErase) end(hash string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.active, hash)
}

func (e *CaptureErase) isActive(hash string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.active[hash]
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
		// Capture is on, or the table is there and only its last column is not (an older table that the console is bringing up to date, with capture
		// off too): try again in a few seconds. Only a table that is not there with capture off means that capture was never turned on (#913, #920).
		exists, err := e.Store.TableExists(ctx)
		if err != nil {
			return nil, err
		}
		if e.Enabled || exists {
			return nil, ErrCaptureStarting
		}
		return nil, ErrCaptureNeverOn
	}
	// Every erasure makes sure capture has an install salt (even when no capture window was ever opened) and writes the
	// erased mark, so nothing of the person is stored or copied back later.
	salt, err := e.Keys.EnsureSalt(ctx)
	if err != nil {
		return nil, err
	}
	hash := capture.SubjectHash(salt, email)
	now := time.Now
	if e.Now != nil {
		now = e.Now
	}
	admin = strings.ToLower(strings.TrimSpace(admin))
	// Each erasure has an ID (in the key, and in both of its records), so that a record that finishes one erasure never ends another one of the
	// same person. The order of the writes: (1) the key erasing.<hash> in the ConfigMap, (2) the record erase-started, (3) the mark erased.<hash>, (4) the
	// deletions, (5) the record erased, (6) the key is removed. The console stopped after any of them is finished at its next start from the
	// key (Resume); nothing is deleted before the record (2) exists, and a failed (2) puts the earlier key back (or removes it, when there was none).
	id, err := newEraseID()
	if err != nil {
		return nil, err
	}
	if !e.begin(hash) {
		return nil, ErrErasureRunning
	}
	defer e.end(hash)
	var prev string // the note of an earlier erasure that did not finish: it stays when this one does not start
	if prev, err = e.Keys.ReplaceErasing(ctx, hash, id); err != nil {
		return nil, fmt.Errorf("note the erasure: %w", err)
	}
	if err := e.record(ctx, CaptureProof{Time: now().UTC(), Action: ProofEraseStarted, Actor: admin, SubjectHash: hash, Reason: reason, EraseID: id}); err != nil {
		if cerr := e.Keys.RestoreErasing(context.WithoutCancel(ctx), hash, id, prev); cerr != nil {
			slog.Warn("capture: the note of an erasure that did not start could not be put back (the next start finishes it)", "err", cerr)
		}
		return nil, err
	}
	// From here on the erasure goes on when the browser leaves: a half-finished erasure would leave the marker and the rows.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	if err := e.Keys.MarkErased(ctx, hash); err != nil {
		return nil, fmt.Errorf("mark the person as erased: %w", err)
	}
	time.Sleep(e.Settle)
	before, after, err := e.Store.EraseSubject(ctx, hash)
	if err != nil {
		return nil, err
	}
	if after != 0 {
		return nil, fmt.Errorf("%d rows of the person are still in the capture table after the deletion; ask again", after)
	}
	steps, subjects, err := e.Store.EraseSteps(ctx, email)
	if err != nil {
		return nil, err
	}
	// Tombstones of the subject values found at the erasure: salted hashes in the state table, so a later subject fill deletes
	// rows of these subjects even when otel_logs no longer holds the email rows.
	pairHashes, anyHashes := subjectTombstoneHashes(salt, subjects)
	if len(pairHashes)+len(anyHashes) > 0 {
		if err := e.Store.AddSubjectTombstones(ctx, pairHashes, anyHashes); err != nil {
			return nil, fmt.Errorf("store the subject tombstones of the erasure: %w", err)
		}
	}
	if err := e.record(ctx, CaptureProof{Time: now().UTC(), Action: ProofErased, Actor: admin, SubjectHash: hash, Reason: reason, RowsBefore: before, RowsAfter: after, EraseID: id}); err != nil {
		return nil, err
	}
	if err := e.Keys.ClearErasing(ctx, hash, id); err != nil { // the erasure is done: a key that stays is removed at the next start
		slog.Warn("capture: the note of a finished erasure could not be removed", "err", err)
	}
	db := chIdentifier(e.Database)
	statements := eraseStatements(db, email, subjects)
	return &EraseResult{CaptureRows: before, SessionRows: steps, Statements: statements, Note: "Run the statements as an admin of the ClickHouse: they remove the person from the audit records and the usage summary, which Ambit does not delete from by itself " +
		"(docs/offboarding.md). A call that has no email, only the token's subject, is found by LogAttributes['jwt.sub'] and subject; the statements include the token subjects found for the person. Calls that were in a window stay in the " +
		"customer's own ClickHouse backups until the backups expire. The one-time subject fill updates rows already in the Sessions table and never adds a row, so it cannot bring erased rows back. If the Sessions table is dropped and made again, its one-time copy from otel_logs can: run the otel_logs statement first."}, nil
}

// subjectTombstoneHashes splits the subjects found at an erasure into the salted hashes of (subject, issuer) pairs (a known
// issuer) and of subjects without a known issuer (matched on rows with no email whatever their issuer).
func subjectTombstoneHashes(salt []byte, subjects []ErasedSubject) (pairHashes, anyHashes []string) {
	pseen, aseen := map[string]bool{}, map[string]bool{}
	for _, s := range subjects {
		if s.Subject == "" {
			continue
		}
		if s.Issuer != "" {
			h := subjectTombstonePairHash(salt, s.Subject, s.Issuer)
			if !pseen[h] {
				pseen[h] = true
				pairHashes = append(pairHashes, h)
			}
		} else {
			h := subjectTombstoneHash(salt, s.Subject)
			if !aseen[h] {
				aseen[h] = true
				anyHashes = append(anyHashes, h)
			}
		}
	}
	sort.Strings(pairHashes)
	sort.Strings(anyHashes)
	return
}

// sqlQuote is a string in a ClickHouse SQL statement (an erasure statement that an admin runs).
func sqlQuote(v string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(v) + "'"
}

// eraseStatements are the two statements for the stores the console does not delete by itself, with the person's subjects
// when EraseSteps found any (subject calls with no email are deleted only by their subject, on rows with no email).
func eraseStatements(db, email string, subjects []ErasedSubject) []string {
	seen := map[string]bool{}
	var subs []string
	for _, s := range subjects {
		if s.Subject != "" && !seen[s.Subject] {
			seen[s.Subject] = true
			subs = append(subs, s.Subject)
		}
	}
	sort.Strings(subs)
	otel := "ALTER TABLE " + db + ".otel_logs DELETE WHERE LogAttributes['jwt.email'] = " + sqlQuote(email)
	calls := "ALTER TABLE " + db + ".ambit_calls_daily_v3 DELETE WHERE email = " + sqlQuote(email)
	if len(subs) > 0 {
		list := make([]string, len(subs))
		for i, s := range subs {
			list[i] = sqlQuote(s)
		}
		in := strings.Join(list, ", ")
		otel += " OR (LogAttributes['jwt.email'] = '' AND LogAttributes['jwt.sub'] IN (" + in + "))"
		calls += " OR (email = '' AND subject IN (" + in + "))"
	}
	return []string{otel + ";", calls + ";"}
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
// last one of Erase). Only the console's own note counts: the key erasing.<hash> in the ConfigMap, which only the console writes, and which
// names the erasure by its ID. A row in the audit table alone is not enough, because more people than the console can write to ClickHouse. The
// note is also what makes this work when the audit rows have expired with evidence.retention (the erase-started record may be gone): the
// recovery never needs it. For each such person it sets the erased mark again, waits for the receiver, deletes the person's rows by their hash and
// writes the record erased in the name of the console (it never copies an admin or a case from a row it read), with the ID of the erasure it
// finishes; it removes the note only while the note still names that erasure, so an erasure that an admin started during the wait stays
// unfinished and is finished by the next start. A person whose erased record is there already is only cleaned from the notes, so a second start
// repeats nothing. It returns how many erasures it finished.
//
// The person's email is not kept, so the Sessions rows and the statements of the answer are left: the erased record says so (ResumedDetail),
// and an erasure that is asked again does them.
func (e *CaptureErase) Resume(ctx context.Context) (int, error) {
	notes, err := e.Keys.ErasingNotes(ctx)
	if err != nil || len(notes) == 0 {
		return 0, err
	}
	ready, err := e.Store.Ready(ctx)
	if err != nil {
		return 0, err
	}
	if !ready { // the notes were made after the table was there: it is being brought up to date (erase_id); RunResume tries again
		return 0, errors.New("the capture audit table is not ready yet; the unfinished erasures are finished when it is")
	}
	recs, err := e.Store.EraseRecords(ctx)
	if err != nil {
		return 0, err
	}
	hashes := make([]string, 0, len(notes))
	for h := range notes {
		hashes = append(hashes, h)
	}
	sort.Strings(hashes)
	var errs []error
	var todo []string
	for _, h := range hashes {
		if p, ok := recs[h]; ok && !p.Unfinished && p.EraseID == notes[h] {
			// The erased record is written already (the console stopped before it removed the note).
			if err := e.Keys.ClearErasing(ctx, h, notes[h]); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		// One person whose mark cannot be written does not hold back the others; the error is returned at the end, and the next try does them all again.
		if !e.begin(h) { // an erasure that an admin asked for in this process is on it; this note is tried again (the erasure may not start)
			errs = append(errs, errors.New("an erasure of a person runs in this console; its note is tried again"))
			continue
		}
		if err := e.Keys.MarkErased(ctx, h); err != nil {
			e.end(h)
			errs = append(errs, fmt.Errorf("mark the person as erased: %w", err))
			continue
		}
		todo = append(todo, h)
	}
	defer func() {
		for _, h := range todo {
			e.end(h)
		}
	}()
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
		id := notes[h]
		// A DELETE of the person that does not end must not hold the recovery of the others: the next try does this one again.
		dctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		before, after, err := e.Store.EraseSubject(dctx, h)
		cancel()
		if err == nil && after != 0 {
			err = fmt.Errorf("%d rows of a person are still in the capture table after the deletion; it is tried again", after)
		}
		if err == nil {
			err = e.record(ctx, CaptureProof{Time: now().UTC(), Action: ProofErased, Actor: "ambit-console", SubjectHash: h, RowsBefore: before, RowsAfter: after, Detail: ResumedDetail, EraseID: id})
		}
		if err == nil {
			err = e.Keys.ClearErasing(ctx, h, id)
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		done++
	}
	return done, errors.Join(errs...)
}

// LateErasure is a person (hex subject hash) whose rows were found in the capture table after their erasure, and deleted again.
type LateErasure struct {
	SubjectHash   string
	Before, After uint64
}

// ProofErasedLateDetail is the detail of an erased-late record.
const ProofErasedLateDetail = "rows of a person who was erased before were found in the capture table and deleted again: ClickHouse can still store a write that the receiver had given up on (it waits 20 seconds for a write)"

// SweepErased deletes again the rows of the erased people that ClickHouse stored after the erasure ran. The receiver stops writing a person's rows
// when the erased mark is read, and gives up on a write after 20 seconds, but ClickHouse may still commit a write that it had received: so the
// result of an erasure must not depend on that timing (#903). The sweep starts from the permanent marks of the ConfigMap, so it also covers a
// console that restarted between the erasure and the late write. It leaves alone a person whose rows are being deleted by a DELETE that is not done. For each person that had rows it writes one erased-late record (the count, never the rows).
// It returns how many people had rows.
//
// ponytail: one count of the capture table for every erased person on each run (every 10 minutes); to stop sweeping a person after some days, keep the time of the mark.
func (e *CaptureErase) SweepErased(ctx context.Context) (int, error) {
	marks, err := e.Keys.ErasedMarks(ctx)
	if err != nil || len(marks) == 0 {
		return 0, err
	}
	// A person whose erasure did not finish (a note, and no erasure running in this process) is swept too: the mark is set before any deletion, so the
	// rows are the rows of an erased person, and an unfinished erasure that keeps failing would otherwise keep late rows for as long as it fails. A person
	// whose erasure runs in this process is left to it, so that its answer counts the rows it deleted.
	var hashes []string
	for _, h := range marks {
		if subjectHashHex.MatchString(h) && !e.isActive(h) { // the erasure that runs here counts its own rows
			hashes = append(hashes, h)
		}
	}
	if len(hashes) == 0 {
		return 0, nil
	}
	if ready, err := e.Store.Ready(ctx); err != nil || !ready {
		if err == nil {
			slog.Warn("capture: the sweep for rows of erased people waits: the capture audit table is not ready (its column erase_id is added at the console's start)")
		}
		return 0, err
	}
	late, err := e.Store.EraseLate(ctx, hashes)
	now := time.Now
	if e.Now != nil {
		now = e.Now
	}
	var errs []error
	if err != nil {
		errs = append(errs, err)
	}
	for _, l := range late { // what was deleted is on record even when a later person failed
		if rerr := e.record(ctx, CaptureProof{Time: now().UTC(), Action: ProofErasedLate, Actor: "ambit-console", SubjectHash: l.SubjectHash, RowsBefore: l.Before, RowsAfter: l.After, Detail: ProofErasedLateDetail}); rerr != nil {
			errs = append(errs, rerr)
		}
	}
	return len(late), errors.Join(errs...)
}

var subjectHashHex = regexp.MustCompile(`^[0-9a-f]{32}$`)

// RunSweep calls SweepErased every interval until ctx ends. A failed run is logged and tried again at the next one.
func (e *CaptureErase) RunSweep(ctx context.Context, every time.Duration) {
	for {
		if n, err := e.SweepErased(ctx); err != nil {
			slog.Error("capture: the sweep for rows of erased people failed", "err", err)
		} else if n > 0 {
			slog.Warn("capture: rows of erased people were found in the capture table and deleted again", "people", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// newEraseID is the ID of one erasure: 8 random bytes in hex.
func newEraseID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// RunResume calls Resume until it works once (ClickHouse may not answer at the start), with the wait of the window sweep between tries. first, when it
// is not nil, is closed after the first attempt, whatever its result.
func (e *CaptureErase) RunResume(ctx context.Context, first chan<- struct{}) {
	for failed := 0; ctx.Err() == nil; failed++ {
		n, err := e.Resume(ctx)
		if failed == 0 && first != nil {
			close(first) // the first attempt is over: the sweep may start, so that it does not take the rows of an erasure that the recovery finishes
		}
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

// writeCaptureStarting answers a route that needs the capture audit table before ClickHouse has it: 503, so that the caller tries again.
func writeCaptureStarting(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": ErrCaptureStarting.Error(), "code": "capture-starting"})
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
		case errors.Is(err, ErrErasureRunning):
			writeErr(w, http.StatusConflict, err.Error())
		case errors.Is(err, ErrCaptureStarting):
			writeCaptureStarting(w)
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
	// A DELETE of this person that is not done (an earlier request whose client stopped waiting, or the sweep) is waited for, not queued again.
	for {
		var running bool
		if running, err = s.mutationRunning(ctx, capture.CaptureTable, subjectHash); err != nil {
			return 0, 0, err
		}
		if !running {
			break
		}
		select {
		case <-ctx.Done():
			return 0, 0, fmt.Errorf("an earlier deletion of the rows of the person is still running: %w", ctx.Err())
		case <-time.After(mutationPoll):
		}
	}
	if _, err = s.DB.ExecContext(ctx, "ALTER TABLE "+capture.CaptureTable+" DELETE"+where+" SETTINGS mutations_sync = 2", subjectHash); err != nil {
		return 0, 0, fmt.Errorf("delete the rows of the person: %w", err)
	}
	err = s.row(ctx, &after, "SELECT count() FROM "+capture.CaptureTable+where, subjectHash)
	return
}

// mutationPoll is how long EraseSubject waits between two looks at a DELETE of the person that is not done.
var mutationPoll = 2 * time.Second

// EraseLate counts the rows of the given people (hex subject hashes) in one query, and deletes those of each person who has some, unless an unfinished
// DELETE for that person exists (a second one would only queue behind it). A person whose deletion failed is left out; the first error is returned
// after the others were tried.
func (s ClickHouseCaptureStore) EraseLate(ctx context.Context, hashes []string) ([]LateErasure, error) {
	var out []LateErasure
	var errs []error
	for start := 0; start < len(hashes); start += 200 {
		chunk := hashes[start:min(start+200, len(hashes))]
		args := make([]any, len(chunk))
		for i, h := range chunk {
			args[i] = h
		}
		rows, err := s.DB.QueryContext(ctx, "SELECT lower(hex(subject_hash)), count() FROM "+capture.CaptureTable+" WHERE subject_hash IN ("+
			strings.TrimSuffix(strings.Repeat("unhex(?),", len(chunk)), ",")+") GROUP BY subject_hash", args...)
		if err != nil {
			return out, err
		}
		type found struct {
			hash string
			n    uint64
		}
		var have []found
		for rows.Next() {
			var f found
			if err := rows.Scan(&f.hash, &f.n); err != nil {
				rows.Close()
				return out, err
			}
			have = append(have, f)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return out, err
		}
		for _, f := range have {
			if running, err := s.mutationRunning(ctx, capture.CaptureTable, f.hash); err != nil {
				errs = append(errs, err)
				continue
			} else if running {
				slog.Info("capture: the rows of an erased person are left to a DELETE that is not done; the next sweep looks again")
				continue // its rows are on their way out; the next run looks again
			}
			var after uint64
			if _, err := s.DB.ExecContext(ctx, "ALTER TABLE "+capture.CaptureTable+" DELETE WHERE subject_hash = unhex(?) SETTINGS mutations_sync = 2", f.hash); err != nil {
				errs = append(errs, fmt.Errorf("delete the rows that an erased person has again: %w", err))
				continue
			}
			if err := s.row(ctx, &after, "SELECT count() FROM "+capture.CaptureTable+" WHERE subject_hash = unhex(?)", f.hash); err != nil {
				errs = append(errs, err)
				continue
			}
			out = append(out, LateErasure{SubjectHash: f.hash, Before: f.n, After: after})
		}
	}
	return out, errors.Join(errs...)
}

// mutationRunning says whether an ALTER ... DELETE of the table that is not done yet has needle in its text (a window name in quotes, or a hex subject
// hash). ClickHouse keeps running a mutation when the client that submitted it stopped waiting.
func (s ClickHouseCaptureStore) mutationRunning(ctx context.Context, table, needle string) (bool, error) {
	var n uint64
	err := s.row(ctx, &n, "SELECT count() FROM system.mutations WHERE database = currentDatabase() AND `table` = ? AND NOT is_done AND position(command, ?) > 0", table, needle)
	return n > 0, err
}

func (s ClickHouseCaptureStore) AddSubjectTombstones(ctx context.Context, pairHashes, anyHashes []string) error {
	var exists uint64
	if err := s.row(ctx, &exists, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = ?", stepsState); err != nil || exists == 0 {
		return err
	}
	qctx := clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"log_queries": 0}))
	for _, h := range pairHashes {
		if _, err := s.DB.ExecContext(qctx, "INSERT INTO "+stepsState+" (key, value, at) VALUES (?, '1', now64(3, 'UTC'))", stateTombstonePair+h); err != nil {
			return err
		}
	}
	for _, h := range anyHashes {
		if _, err := s.DB.ExecContext(qctx, "INSERT INTO "+stepsState+" (key, value, at) VALUES (?, '1', now64(3, 'UTC'))", stateTombstoneAny+h); err != nil {
			return err
		}
	}
	return nil
}

// EraseSteps deletes the person's rows in the Sessions table by email, actor and the subjects found for the person (in
// ambit_steps_v1 and in all retained otel_logs). The subject match applies only to rows with no email; an empty issuer
// means "cannot tell" and then the subject alone matches on rows with no email; otherwise the (issuer, subject) pair must
// match. A legacy row with no email and an empty subject is found by its raw call's identifying columns. The maps are
// temporary Join-engine tables, so no subject, issuer or email list is in the DELETE command; the count query and map
// inserts turn off query logging so the values do not land in system.query_log.
func (s ClickHouseCaptureStore) EraseSteps(ctx context.Context, email string) (uint64, []ErasedSubject, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var exists uint64
	if err := s.row(ctx, &exists, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = ?", stepsTable); err != nil || exists == 0 {
		return 0, nil, err // no Sessions table: nothing to delete
	}
	if running, err := s.mutationRunning(ctx, stepsTable, "ambit_steps_subject_map_"); err != nil {
		return 0, nil, err
	} else if running {
		return 0, nil, errors.New("the Sessions subject fill is still running in ClickHouse; wait for it to finish and ask again")
	}
	var n uint64
	hasSubject := false
	if err := s.row(ctx, &n, "SELECT count() FROM system.columns WHERE database = currentDatabase() AND table = ? AND name = 'subject'", stepsTable); err != nil {
		return 0, nil, err
	}
	hasSubject = n > 0
	hasIssuer := false
	if err := s.row(ctx, &n, "SELECT count() FROM system.columns WHERE database = currentDatabase() AND table = ? AND name = 'issuer'", stepsTable); err != nil {
		return 0, nil, err
	}
	hasIssuer = n > 0
	seen := map[ErasedSubject]bool{}
	var pairs []ErasedSubject
	addPair := func(sub, issuer string) {
		if sub == "" {
			return
		}
		p := ErasedSubject{Subject: sub, Issuer: issuer}
		if !seen[p] {
			seen[p] = true
			pairs = append(pairs, p)
		}
	}
	baseParams := clickhouse.Parameters{"email": chString(email)}
	qctx := clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"log_queries": 0}), clickhouse.WithParameters(baseParams))
	if hasSubject {
		issuerCol := "''"
		if hasIssuer {
			issuerCol = "issuer"
		}
		rows, err := s.DB.QueryContext(qctx, "SELECT DISTINCT subject, "+issuerCol+" FROM "+stepsTable+
			" WHERE (lowerUTF8(email) = {email:String} OR lowerUTF8(actor) = {email:String}) AND subject != ''")
		if err != nil {
			return 0, nil, fmt.Errorf("read the subjects of the person in Sessions: %w", err)
		}
		for rows.Next() {
			var sub, issuer string
			if err := rows.Scan(&sub, &issuer); err != nil {
				rows.Close()
				return 0, nil, err
			}
			addPair(sub, issuer)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return 0, nil, err
		}
	}
	rows, err := s.DB.QueryContext(qctx, "SELECT DISTINCT LogAttributes['jwt.sub'], LogAttributes['ambit.token_issuer'] FROM otel_logs"+
		" WHERE lowerUTF8(LogAttributes['jwt.email']) = {email:String} AND LogAttributes['jwt.sub'] != ''")
	if err != nil {
		return 0, nil, fmt.Errorf("read the subjects of the person in the audit records: %w", err)
	}
	for rows.Next() {
		var sub, issuer string
		if err := rows.Scan(&sub, &issuer); err != nil {
			rows.Close()
			return 0, nil, err
		}
		addPair(sub, issuer)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].Subject != pairs[j].Subject {
			return pairs[i].Subject < pairs[j].Subject
		}
		return pairs[i].Issuer < pairs[j].Issuer
	})
	subjectSeen := map[string]bool{}
	var subjects, pairSubs, pairIssuers, wildSubs []string
	for _, p := range pairs {
		if !subjectSeen[p.Subject] {
			subjectSeen[p.Subject] = true
			subjects = append(subjects, p.Subject)
		}
		if p.Issuer != "" {
			pairSubs = append(pairSubs, p.Subject)
			pairIssuers = append(pairIssuers, p.Issuer)
		} else {
			wildSubs = append(wildSubs, p.Subject)
		}
	}
	sort.Strings(subjects)
	where := " WHERE lowerUTF8(email) = {email:String} OR lowerUTF8(actor) = {email:String}"
	var maps []string
	leaveMaps := false
	defer func() {
		if !leaveMaps {
			for _, q := range maps {
				stepsDropMap(ctx, s.DB, q)
			}
		}
	}()
	if len(subjects) > 0 {
		params := clickhouse.Parameters{
			"email": chString(email), "subs": arrayLiteral(subjects), "pairSubs": arrayLiteral(pairSubs),
			"pairIssuers": arrayLiteral(pairIssuers), "wildSubs": arrayLiteral(wildSubs),
		}
		qctx = clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"log_queries": 0}), clickhouse.WithParameters(params))
		db, dbLit, err := stepsCurrentDatabase(ctx, s.DB)
		if err != nil {
			return 0, nil, err
		}
		makeMap := func(prefix, schema, engine string) (qualified, join string, err error) {
			raw, err := stepsMapName(prefix)
			if err != nil {
				return "", "", err
			}
			qualified, join = db+"."+raw, dbLit+"."+raw
			if _, err := s.DB.ExecContext(ctx, "CREATE TABLE "+qualified+" "+schema+" ENGINE = "+engine); err != nil {
				return "", "", err
			}
			maps = append(maps, qualified)
			return qualified, join, nil
		}
		subsQ, subsJ, err := makeMap("ambit_steps_erase_subs_", "(subject String, v UInt8)", "Join(ANY, LEFT, subject)")
		if err != nil {
			return 0, nil, err
		}
		if _, err := s.DB.ExecContext(qctx, "INSERT INTO "+subsQ+" (subject, v) SELECT arrayJoin({subs:Array(String)}), toUInt8(1) SETTINGS log_queries = 0"); err != nil {
			return 0, nil, err
		}
		pairQ, pairJ, err := makeMap("ambit_steps_erase_pair_", "(subject String, issuer String, v UInt8)", "Join(ANY, LEFT, subject, issuer)")
		if err != nil {
			return 0, nil, err
		}
		if _, err := s.DB.ExecContext(qctx, "INSERT INTO "+pairQ+" (subject, issuer, v) SELECT tupleElement(x, 1), tupleElement(x, 2), toUInt8(1) FROM (SELECT arrayJoin(arrayZip({pairSubs:Array(String)}, {pairIssuers:Array(String)})) AS x) SETTINGS log_queries = 0"); err != nil {
			return 0, nil, err
		}
		wildQ, wildJ, err := makeMap("ambit_steps_erase_wild_", "(subject String, v UInt8)", "Join(ANY, LEFT, subject)")
		if err != nil {
			return 0, nil, err
		}
		if _, err := s.DB.ExecContext(qctx, "INSERT INTO "+wildQ+" (subject, v) SELECT arrayJoin({wildSubs:Array(String)}), toUInt8(1) SETTINGS log_queries = 0"); err != nil {
			return 0, nil, err
		}
		keyQ, keyJ, err := makeMap("ambit_steps_erase_key_", "(k FixedString(16), v String)", "Join(ANY, LEFT, k)")
		if err != nil {
			return 0, nil, err
		}
		inner := stepsSelect(" AND lowerUTF8(LogAttributes['jwt.email']) = '' AND has({subs:Array(String)}, LogAttributes['jwt.sub'])")
		belongs := "if(has({wildSubs:Array(String)}, subject) OR issuer = '' OR arrayExists((ss, ii) -> ss = subject AND ii = issuer, {pairSubs:Array(String)}, {pairIssuers:Array(String)}), '1', '0')"
		keyInsert := "INSERT INTO " + keyQ + " (k, v) SELECT k, max(v) FROM (SELECT sipHash128(" + stepsKeyCols + ") AS k, " + belongs + " AS v FROM (" + inner + ")) GROUP BY k SETTINGS log_queries = 0"
		if _, err := s.DB.ExecContext(qctx, keyInsert); err != nil {
			return 0, nil, fmt.Errorf("map the calls of the person: %w", err)
		}
		key := "sipHash128(" + stepsKeyCols + ")"
		where += " OR (email = '' AND actor_kind = 'person' AND joinGet('" + subsJ + "', 'v', actor) = 1)"
		if hasSubject {
			if hasIssuer {
				where += " OR (email = '' AND (joinGet('" + pairJ + "', 'v', subject, issuer) = 1 OR joinGet('" + wildJ + "', 'v', subject) = 1 OR (issuer = '' AND joinGet('" + subsJ + "', 'v', subject) = 1)))"
			} else {
				where += " OR (email = '' AND joinGet('" + subsJ + "', 'v', subject) = 1)"
			}
		}
		where += " OR (email = '' AND joinGet('" + keyJ + "', 'v', " + key + ") = '1')"
	}
	if err := s.row(qctx, &n, "SELECT count() FROM "+stepsTable+where); err != nil {
		return 0, nil, err
	}
	settings := "mutations_sync = 2, log_queries = 0"
	engine, err := stepsTableEngine(ctx, s.DB)
	if err != nil {
		return 0, nil, err
	}
	if strings.HasPrefix(engine, "Replicated") {
		settings += ", allow_nondeterministic_mutations = 1"
	}
	if _, err := s.DB.ExecContext(qctx, "ALTER TABLE "+stepsTable+" DELETE"+where+" SETTINGS "+settings); err != nil {
		leaveMaps = true // a mutation that keeps running needs its maps
		return 0, nil, fmt.Errorf("delete the Sessions rows of the person: %w", err)
	}
	return n, pairs, nil
}
