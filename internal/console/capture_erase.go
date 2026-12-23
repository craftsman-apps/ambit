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
	"slices"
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
	// FindErasedIdentity returns the token (issuer, subject) pairs and the legacy raw-call keys (keys that map to exactly
	// one raw call) found for the email in ambit_steps_v1 (when it exists) and in all retained otel_logs, even when the
	// Sessions table does not exist yet.
	FindErasedIdentity(ctx context.Context, email string) (ErasedIdentity, error)
	// EraseSteps deletes the person's rows in the Sessions table (ambit_steps_v1) for the email, the pairs and the legacy
	// keys found for the person, and returns how many there were.
	EraseSteps(ctx context.Context, email string, identity ErasedIdentity) (uint64, error)
	// AddSubjectTombstones stores the salt fingerprint and the salted hashes of the erased subjects before the delete, so
	// the sweep and the creation copy delete rows of those subjects even when otel_logs no longer holds the email rows.
	// rowSubjectHashes are the raw subjects S still in the record (they match rows with any email); pairHashes,
	// subjectHashes and anyHashes are the pairs found in the records (they match rows with no email). scope is the erased
	// person's period (nil: no person record, the tombstones apply to the whole table). It fails when the state table does
	// not exist or when tombstones exist with another salt fingerprint.
	AddSubjectTombstones(ctx context.Context, saltFingerprint string, scope *EraseScope, rowSubjectHashes, pairHashes, subjectHashes, anyHashes []string) error
}

// ErasedSubject is a token subject found at an erasure, with its token issuer ("" when the record has none or it is unknown).
type ErasedSubject struct {
	Subject string
	Issuer  string
}

// ErasedKey is the hashed identifying columns of one raw call (sipHash128 of stepsKeyCols) and its token issuer.
type ErasedKey struct {
	Key    string
	Issuer string
}

// ErasedIdentity is what an erasure finds about the person before deleting any Sessions row: the token (issuer, subject)
// pairs and the legacy raw-call keys that map to exactly one raw call.
type ErasedIdentity struct {
	Subjects   []ErasedSubject
	LegacyKeys []ErasedKey
	// Scope is set when the address has a person record: the person chosen for the erasure, the raw subjects still in the
	// record for that person (S), and, when the address had more than one person, that person's period. nil: an address with no
	// person record (the 0.8.x behaviour).
	Scope *EraseScope
}

// EraseScope is the person part of an erasure (FX8c). Multi is true when the address had more than one person: the Sessions
// rows, the otel_logs statement and the usage summary statement are then limited to From..To and to the address, the person
// and the raw subjects S still kept for that person. With one person the statements stay as before; From..To still bounds
// the erased mark and the subject tombstones of a later Sessions copy or fill. From zero: no lower bound; To zero: no
// upper bound.
type EraseScope struct {
	Multi    bool
	Person   string
	From, To time.Time
	Subjects []string
}

// EraseKeptHashDetail is the Detail of the erased proof when the address had a person record: the identity provider account
// IDs are replaced by their one-way hash (owner decision D6 B).
const EraseKeptHashDetail = "Ambit keeps a one-way hash of this person's identity provider account IDs, so that it can tell when this email address later arrives with another account. Ambit cannot read the account ID from the hash."

// isASCII says whether v has only bytes below 128.
func isASCII(v string) bool {
	for i := 0; i < len(v); i++ {
		if v[i] >= 128 {
			return false
		}
	}
	return true
}

// emailComparison is the SQL comparison of a string column or attribute expression with the email parameter. An ASCII
// address (what the gateway logs, trim().lowerAscii()) compares exactly so ClickHouse can use its indexes (the bloom
// filter on attribute values in otel_logs, the (actor, ts) sort key in Sessions); a non-ASCII address compares with
// lowerUTF8 on both sides.
func emailComparison(col, email string) string {
	if isASCII(email) {
		return col + " = {email:String}"
	}
	return "lowerUTF8(" + col + ") = lowerUTF8({email:String})"
}

// stepsNanoTimeSQL is a time.Time as a ClickHouse DateTime64(9, 'UTC') literal (9 digits always).
func stepsNanoTimeSQL(t time.Time) string {
	return "toDateTime64('" + t.UTC().Format("2006-01-02 15:04:05.000000000") + "', 9, 'UTC')"
}

// CaptureErase erases one person from capture (keys design A: one key pair per window, so a person's rows are told apart by the subject
// hash and are deleted; no key is destroyed for one person).
type CaptureErase struct {
	Keys  *CaptureKeys
	Store CaptureEraseStore
	// People reads and updates the person record of an address (nil: no person records in this process or test).
	People *KeyService
	Emit   func(*logspb.LogRecord)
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

// eraseTarget is the person choice of an erasure: which person of the address (when it had more than one) and the period
// and raw subjects still in the record for that person.
type eraseTarget struct {
	hasRecord       bool
	person          string
	current         string
	currentSelected bool
	multi           bool
	since, until    time.Time
	subjects        []string
}

// sameEraseTarget says whether two resolved choices are the same person record state (the period, the persons and the raw
// subjects still kept for the chosen person).
func sameEraseTarget(a, b eraseTarget) bool {
	return a.hasRecord == b.hasRecord && a.person == b.person && a.currentSelected == b.currentSelected &&
		a.multi == b.multi && a.since.Equal(b.since) && a.until.Equal(b.until) && slices.Equal(a.subjects, b.subjects)
}

// resolveEraseTarget reads the persons of the address and resolves the admin's choice. With one person on the address (or
// no person record) nothing changes for the admin; with more than one person, person is required and must be the current
// person or one from previous.
func (e *CaptureErase) resolveEraseTarget(ctx context.Context, email, person string) (eraseTarget, error) {
	var t eraseTarget
	person = strings.TrimSpace(person)
	if e.People == nil {
		if person != "" {
			return t, inputErr("This address has no person with that ID. Leave the person empty.")
		}
		return t, nil
	}
	people, err := e.People.PeopleAt(ctx, email)
	if err != nil {
		return t, fmt.Errorf("read the person record of the address: %w", err)
	}
	if len(people) == 0 {
		if person != "" {
			return t, inputErr("This address has no person with that ID. Leave the person empty.")
		}
		return t, nil
	}
	t.hasRecord = true
	current := people[len(people)-1]
	t.current = current.Person
	const choose = "This address belonged to more than one person. Choose the current or the former person."
	if len(people) == 1 {
		if person != "" && person != current.Person {
			return t, inputErr("This address has one person. Leave the person empty or choose the current person.")
		}
		t.person, t.currentSelected, t.subjects = current.Person, true, append([]string(nil), current.Subjects...)
		return t, nil
	}
	t.multi = true
	if person == "" {
		return t, inputErr(choose)
	}
	var chosen *PersonAt
	for i := range people {
		if people[i].Person == person {
			chosen = &people[i]
			break
		}
	}
	if chosen == nil {
		return t, inputErr("This address has no person with that ID. Choose the current or the former person.")
	}
	t.person, t.currentSelected, t.subjects = chosen.Person, chosen.Current, append([]string(nil), chosen.Subjects...)
	if !chosen.Since.IsZero() {
		t.since = chosen.Since
	}
	if chosen.Current {
		t.until = time.Time{} // set to the erasure time by Erase
	} else {
		t.until = chosen.Until
	}
	return t, nil
}

// Erase does the erasure. admin and email are lower-cased. person selects the person to erase when the address had more than
// one person (the current person or one from previous); with one person it may be empty. The first record is written before
// anything is deleted: when it cannot be written, nothing happens. Every step is safe to repeat, so an erasure that failed in
// the middle is finished by asking again.
func (e *CaptureErase) Erase(ctx context.Context, admin, email, person, reason string) (*EraseResult, error) {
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
	now := time.Now
	if e.Now != nil {
		now = e.Now
	}
	target, err := e.resolveEraseTarget(ctx, email, person)
	if err != nil {
		return nil, err
	}
	startedAt := now()
	if target.currentSelected {
		target.until = startedAt.UTC()
	}
	var scope *EraseScope
	if target.hasRecord {
		scope = &EraseScope{Multi: target.multi, Person: target.person, From: target.since, To: target.until, Subjects: target.subjects}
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
	admin = strings.ToLower(strings.TrimSpace(admin))
	// Each erasure has an ID (in the key, and in both of its records), so that a record that finishes one erasure never ends another one of the
	// same person. The order of the writes: (1) the key erasing.<hash> in the ConfigMap, (2) the record erase-started, (3) the mark erased.<hash>, (4) the
	// deletions, (5) the record erased, (6) the current person's raw account IDs are cleared, (7) the key is removed. The console stopped after any of
	// them is finished at its next start from the key (Resume); nothing is deleted before the record (2) exists, and a failed (2) puts the earlier key
	// back (or removes it, when there was none). The raw subjects are cleared after (5) so an erasure whose proof write failed can be asked again
	// with the subjects still in the record; the unfinished note keeps the person ID, so a restart clears them too.
	id, err := newEraseID()
	if err != nil {
		return nil, err
	}
	if !e.begin(hash) {
		return nil, ErrErasureRunning
	}
	defer e.end(hash)
	notePerson := ""
	if target.hasRecord {
		notePerson = target.person
	}
	var notePeriod erasePeriod
	noteScoped := target.hasRecord
	if noteScoped {
		notePeriod = erasePeriod{From: target.since, To: target.until}
	}
	var prev string // the note of an earlier erasure that did not finish: it stays when this one does not start
	if prev, err = e.Keys.ReplaceErasingForScope(ctx, hash, id, notePerson, notePeriod, noteScoped); err != nil {
		return nil, fmt.Errorf("note the erasure: %w", err)
	}
	if err := e.record(ctx, CaptureProof{Time: startedAt.UTC(), Action: ProofEraseStarted, Actor: admin, SubjectHash: hash, Reason: reason, EraseID: id}); err != nil {
		if cerr := e.Keys.RestoreErasing(context.WithoutCancel(ctx), hash, id, prev); cerr != nil {
			slog.Warn("capture: the note of an erasure that did not start could not be put back (the next start finishes it)", "err", cerr)
		}
		return nil, err
	}
	// From here on the erasure goes on when the browser leaves: a half-finished erasure would leave the marker and the rows.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	var markErr error
	if target.hasRecord {
		markErr = e.Keys.MarkErasedPeriod(ctx, hash, target.since, target.until)
	} else {
		markErr = e.Keys.MarkErased(ctx, hash)
	}
	if markErr != nil {
		return nil, fmt.Errorf("mark the person as erased: %w", markErr)
	}
	time.Sleep(e.Settle)
	before, after, err := e.Store.EraseSubject(ctx, hash)
	if err != nil {
		return nil, err
	}
	if after != 0 {
		return nil, fmt.Errorf("%d rows of the person are still in the capture table after the deletion; ask again", after)
	}
	if e.People != nil {
		// A sign-in or an admin decision may have changed the persons of the address while the receiver was stopping:
		// never delete the Sessions rows with a scope that the record no longer has.
		fresh, ferr := e.resolveEraseTarget(ctx, email, person)
		if ferr != nil {
			return nil, ferr
		}
		if fresh.currentSelected {
			fresh.until = startedAt.UTC()
		}
		if !sameEraseTarget(target, fresh) {
			return nil, fmt.Errorf("the person record of this address changed while the erasure ran; ask again")
		}
	}
	// The pairs, legacy keys and tombstones are found and stored BEFORE the Sessions DELETE: a failed tombstone write must
	// not lose the link between the email and the subject (the tombstones are what the sweep and the creation copy use later).
	var identity ErasedIdentity
	if target.multi {
		// An address with more than one person: only the selected person's period and the raw subjects still in the record
		// for that person are used. The subjects found by email in the audit records may belong to the other person.
		identity = ErasedIdentity{Scope: scope}
	} else {
		identity, err = e.Store.FindErasedIdentity(ctx, email)
		if err != nil {
			return nil, err
		}
		identity.Scope = scope
	}
	// The raw subjects still in the record (S) match rows with any email, so they are stored apart from the pairs found in
	// the records (which match only rows with no email, as before). A later copy or fill cannot bring their rows back.
	pairHashes, subjectHashes, anyHashes := subjectTombstoneHashes(salt, identity.Subjects)
	seenS := map[string]bool{}
	var rowSubjectHashes []string
	for _, sub := range target.subjects {
		if sub == "" {
			continue
		}
		h := subjectTombstoneHash(salt, sub)
		if !seenS[h] {
			seenS[h] = true
			rowSubjectHashes = append(rowSubjectHashes, h)
		}
	}
	sort.Strings(rowSubjectHashes)
	if len(rowSubjectHashes)+len(pairHashes)+len(subjectHashes)+len(anyHashes) > 0 {
		var tombScope *EraseScope
		if scope != nil {
			tombScope = &EraseScope{From: scope.From, To: scope.To}
		}
		if err := e.Store.AddSubjectTombstones(ctx, captureSaltFingerprint(salt), tombScope, rowSubjectHashes, pairHashes, subjectHashes, anyHashes); err != nil {
			return nil, fmt.Errorf("store the subject tombstones of the erasure: %w", err)
		}
	}
	steps, err := e.Store.EraseSteps(ctx, email, identity)
	if err != nil {
		return nil, err
	}
	detail := ""
	if target.hasRecord {
		detail = EraseKeptHashDetail
	}
	if err := e.record(ctx, CaptureProof{Time: now().UTC(), Action: ProofErased, Actor: admin, SubjectHash: hash, Reason: reason, RowsBefore: before, RowsAfter: after, Detail: detail, EraseID: id}); err != nil {
		return nil, err
	}
	// D6 B: after an erase only the keyed hash of the identity provider account IDs stays in the owner record (current
	// person's identities; and a held account of any erased person keeps only its hash in the held dialog).
	if target.hasRecord {
		if err := e.People.ClearErasedSubject(ctx, email, target.person); err != nil {
			return nil, fmt.Errorf("clear the identity provider account IDs: %w", err)
		}
	}
	if err := e.Keys.ClearErasing(ctx, hash, id); err != nil { // the erasure is done: a key that stays is removed at the next start
		slog.Warn("capture: the note of a finished erasure could not be removed", "err", err)
	}
	db := chIdentifier(e.Database)
	statements := eraseStatementsFor(db, email, identity)
	return &EraseResult{CaptureRows: before, SessionRows: steps, Statements: statements, Note: "Run the statements as an admin of the ClickHouse: they remove the person from the audit records and the usage summary, which Ambit does not delete from by itself, " +
		"and the last two empty url.path and url.query, and the Body, of the access records that hold the address in a searched URL (docs/offboarding.md). A call that has no email, only the token's subject, is found by LogAttributes['jwt.sub'] and subject; the statements include the token subjects and issuers found for the person. Calls that were in a window stay in the " +
		"customer's own ClickHouse backups until the backups expire. The Sessions copy deletes erased rows after each copied day and each person-row fill pass deletes tombstoned subjects; the person-row fill never adds a row. A call made after the erasure is recorded again, so offboarding comes first. " +
		"The captured content is kept per email address: erasing one person of an address erases the captured content of the whole address and marks the address as never captured again."}, nil
}

// subjectTombstoneHashes splits the subjects found at an erasure into salted hashes: pairs with an issuer, every subject
// (for rows whose issuer is empty: cannot tell), and subjects whose erased pair had an empty issuer (match any issuer).
func subjectTombstoneHashes(salt []byte, subjects []ErasedSubject) (pairHashes, subjectHashes, anyHashes []string) {
	pseen, sseen, aseen := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, s := range subjects {
		if s.Subject == "" {
			continue
		}
		h := subjectTombstoneHash(salt, s.Subject)
		if !sseen[h] {
			sseen[h] = true
			subjectHashes = append(subjectHashes, h)
		}
		if s.Issuer == "" {
			if !aseen[h] {
				aseen[h] = true
				anyHashes = append(anyHashes, h)
			}
		} else {
			ph := subjectTombstonePairHash(salt, s.Subject, s.Issuer)
			if !pseen[ph] {
				pseen[ph] = true
				pairHashes = append(pairHashes, ph)
			}
		}
	}
	sort.Strings(pairHashes)
	sort.Strings(subjectHashes)
	sort.Strings(anyHashes)
	return
}

// sqlQuote is a string in a ClickHouse SQL statement (an erasure statement that an admin runs).
func sqlQuote(v string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(v) + "'"
}

// eraseStatements are the statements for the stores the console does not delete by itself. The two DELETE statements are
// issuer-aware and compare the email with lowerUTF8 on both sides; the subjects branch matches only rows with no email.
func eraseStatements(db, email string, subjects []ErasedSubject) []string {
	return eraseStatementsFor(db, email, ErasedIdentity{Subjects: subjects})
}

// eraseStatementsFor is eraseStatements with the person scope of FX8c. With a person record the otel_logs statement also
// matches LogAttributes['ambit.person'] and, when present, LogAttributes['jwt.sub'] IN S (S = the raw subjects still kept
// in the record for the person); with more than one person both DELETE statements are limited to that person's period, and the
// usage summary table is limited to the address with the UTC days of the period (the day of a change is erased for both
// persons), without the no-email subject branch. The printed statements are for the admin to run; they are never run by
// the console.
func eraseStatementsFor(db, email string, identity ErasedIdentity) []string {
	subjects := identity.Subjects
	scope := identity.Scope
	seenPair := map[ErasedSubject]bool{}
	var pairs []ErasedSubject
	for _, s := range subjects {
		if s.Subject == "" {
			continue
		}
		if !seenPair[s] {
			seenPair[s] = true
			pairs = append(pairs, s)
		}
	}
	personID := ""
	var sVals []string
	if scope != nil {
		personID = scope.Person
		seenS := map[string]bool{}
		for _, v := range scope.Subjects {
			if v != "" && !seenS[v] {
				seenS[v] = true
				sVals = append(sVals, v)
			}
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].Subject != pairs[j].Subject {
			return pairs[i].Subject < pairs[j].Subject
		}
		return pairs[i].Issuer < pairs[j].Issuer
	})
	sort.Strings(sVals)
	multi := scope != nil && scope.Multi
	otelOr := []string{}
	if personID != "" {
		otelOr = append(otelOr, "LogAttributes['ambit.person'] = "+sqlQuote(personID))
	}
	otelOr = append(otelOr, "lowerUTF8(LogAttributes['jwt.email']) = lowerUTF8("+sqlQuote(email)+")")
	if len(pairs) > 0 {
		parts := make([]string, 0, len(pairs))
		for _, p := range pairs {
			if p.Issuer == "" {
				parts = append(parts, "(LogAttributes['jwt.email'] = '' AND LogAttributes['jwt.sub'] = "+sqlQuote(p.Subject)+")")
			} else {
				// A record with an empty issuer (before 0.6.0) means "cannot tell", so it matches by subject alone, like a row
				// with an empty issuer in the Sessions table.
				parts = append(parts, "(LogAttributes['jwt.email'] = '' AND LogAttributes['jwt.sub'] = "+sqlQuote(p.Subject)+" AND (LogAttributes['ambit.token_issuer'] = '' OR LogAttributes['ambit.token_issuer'] = "+sqlQuote(p.Issuer)+"))")
			}
		}
		otelOr = append(otelOr, "("+strings.Join(parts, " OR ")+")")
	}
	if scope != nil && len(sVals) > 0 {
		q := make([]string, len(sVals))
		for i, v := range sVals {
			q[i] = sqlQuote(v)
		}
		otelOr = append(otelOr, "LogAttributes['jwt.sub'] IN ("+strings.Join(q, ", ")+")")
	}
	var periodOtel string
	if multi {
		var p []string
		if !scope.From.IsZero() {
			p = append(p, "Timestamp >= "+stepsNanoTimeSQL(scope.From))
		}
		if !scope.To.IsZero() {
			p = append(p, "Timestamp < "+stepsNanoTimeSQL(scope.To))
		}
		if len(p) > 0 {
			periodOtel = strings.Join(p, " AND ")
		}
	}
	otelWhere := strings.Join(otelOr, " OR ")
	if multi && periodOtel != "" {
		otelWhere = "(" + otelWhere + ") AND " + periodOtel
	}
	otel := "ALTER TABLE " + db + ".otel_logs DELETE WHERE " + otelWhere
	callsOr := []string{"lowerUTF8(email) = lowerUTF8(" + sqlQuote(email) + ")"}
	subjList := []string{}
	seenCallsSub := map[string]bool{}
	for _, p := range pairs {
		if !seenCallsSub[p.Subject] {
			seenCallsSub[p.Subject] = true
			subjList = append(subjList, p.Subject)
		}
	}
	if scope != nil {
		for _, v := range scope.Subjects {
			if v != "" && !seenCallsSub[v] {
				seenCallsSub[v] = true
				subjList = append(subjList, v)
			}
		}
	}
	sort.Strings(subjList)
	if !multi && len(subjList) > 0 {
		q := make([]string, len(subjList))
		for i, v := range subjList {
			q[i] = sqlQuote(v)
		}
		callsOr = append(callsOr, "(email = '' AND subject IN ("+strings.Join(q, ", ")+"))")
	}
	callsWhere := strings.Join(callsOr, " OR ")
	callsComment := ""
	if multi {
		var d []string
		if !scope.From.IsZero() {
			d = append(d, "day >= toDate('"+scope.From.UTC().Format("2006-01-02")+"')")
		}
		if !scope.To.IsZero() {
			d = append(d, "day <= toDate('"+scope.To.UTC().Format("2006-01-02")+"')")
		}
		if len(d) > 0 {
			callsWhere = "(" + callsWhere + ") AND " + strings.Join(d, " AND ")
		}
		callsComment = "-- The day of a change is erased for both persons: the days are the UTC days of the person's period.\n"
	}
	calls := callsComment + "ALTER TABLE " + db + ".ambit_calls_daily_v3 DELETE WHERE " + callsWhere
	return []string{otel + ";", calls + ";", eraseURLStatement(db, email) + ";", eraseBodyStatement(db, email) + ";"}
}

// addressBounds are what can stand on either side of an address in a URL: the separators of a URL, and the quotation marks,
// brackets, spaces and punctuation of a filter such as userName eq "ann@x.com". The apostrophe and the plus sign are not
// among them: both can be part of an address.
const addressBounds = `[]["/?&=#,;:<>()[:space:]]`

// eraseURLStatement empties url.path and url.query in the access records whose path or query holds the address as a whole
// value: between addressBounds, as written or percent-encoded (twice for a URL inside a URL), in any letter case,
// and as the base64 segment of a Sessions address. The rows stay: each is the record of what an admin did. It is not
// limited to a person's period. The comparison is a regular expression because its case folding also matches the letters
// for which lower-casing in Go and in ClickHouse differ.
func eraseURLStatement(db, email string) string {
	path, query := "LogAttributes['url.path']", "LogAttributes['url.query']"
	return "ALTER TABLE " + db + ".otel_logs UPDATE LogAttributes = mapApply((k, v) -> (k, if(k IN ('url.path', 'url.query'), '', v)), LogAttributes) WHERE " +
		addressAsValue(email, "arrayConcat("+decodedForms(path)+", "+decodedForms(query)+")") + " OR " +
		addressAsSegment(email, "splitByChar('/', "+path+")") + " " +
		"SETTINGS mutations_sync = 2"
}

// eraseBodyStatement empties the Body of the records that hold the address there, the same way: the gateway's access
// record has the method, the path and the status in it, and its attributes keep method and status. An access snapshot is
// not an access record: its Body is the list of the access rules, which the evidence export reads.
func eraseBodyStatement(db, email string) string {
	return "ALTER TABLE " + db + ".otel_logs UPDATE Body = '' WHERE LogAttributes['ambit.kind'] != 'access-snapshot' AND (" +
		addressAsValue(email, decodedForms("Body")) + " OR " +
		addressAsSegment(email, "splitByRegexp('[/ ]', Body)") + ") " +
		"SETTINGS mutations_sync = 2"
}

// decodedForms is a value as written and percent-decoded once and twice.
func decodedForms(v string) string {
	return "[" + v + ", decodeURLComponent(" + v + "), decodeURLComponent(decodeURLComponent(" + v + "))]"
}

// addressAsValue is true when one of the values holds the address between addressBounds. regexpQuoteMeta, so that the
// address stands in the statement as it is and can be edited by hand.
func addressAsValue(email, values string) string {
	return "arrayExists(x -> match(x, concat('(?i)(^|" + addressBounds + ")', regexpQuoteMeta(" + sqlQuote(email) + "), '($|" + addressBounds + ")')), " + values + ")"
}

// addressAsSegment is true when one of the segments is the base64 form of the address, as in a Sessions address.
func addressAsSegment(email, segments string) string {
	return "arrayExists(x -> match(tryBase64URLDecode(decodeURLComponent(x)), concat('(?i)^', regexpQuoteMeta(" + sqlQuote(email) + "), '$')), " + segments + ")"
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
// unfinished and is finished by the next start. A person whose erased record is there already finishes the clear of the current person's raw
// account IDs and removes the note, so a second start repeats nothing. It returns how many erasures it finished.
//
// The person's email is not kept, so the Sessions rows and the statements of the answer are left (and the raw account IDs stay in the
// owner record, so a new erasure can still print S): the erased record says so (ResumedDetail), and an erasure that is asked again does them.
// A note whose erased record exists already finishes the clearing of the current person's raw account IDs when the console stopped
// between that record and the clear.
func (e *CaptureErase) Resume(ctx context.Context) (int, error) {
	notes, err := e.Keys.ErasingNotes(ctx)
	if err != nil || len(notes) == 0 {
		return 0, err
	}
	noteMetas, err := e.Keys.ErasingNoteMeta(ctx)
	if err != nil {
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
			// The erased record is written already: the console stopped before it cleared the raw account IDs or removed the
			// note. Clear the subjects again only after a real erased proof (a capture-only recovery proof keeps S for the
			// Sessions rows and statements that a new erasure still has to do), then remove the note.
			if p.Detail != ResumedDetail {
				if err := e.finishErasedSubject(ctx, h, noteMetas[h].Person); err != nil {
					errs = append(errs, fmt.Errorf("clear the identity provider account IDs: %w", err))
					continue
				}
			}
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
		var markErr error
		if meta := noteMetas[h]; meta.Scoped {
			markErr = e.Keys.MarkErasedPeriod(ctx, h, meta.Period.From, meta.Period.To)
		} else {
			markErr = e.Keys.MarkErased(ctx, h)
		}
		if markErr != nil {
			e.end(h)
			errs = append(errs, fmt.Errorf("mark the person as erased: %w", markErr))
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
		// The raw account IDs stay until a new erasure that has the email address: the Sessions rows and the statements
		// of the answer are still to do, and S is needed for them (ResumedDetail says so).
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

// finishErasedSubject clears the raw identity provider account IDs of person when a restart finishes an erasure that had
// reached the erased record (owner decision D6 B). The note names the person, not the email; the owner record is found by
// hashing its email with the capture salt. It is a no-op when the erasure had no person to clear or cleared them already.
func (e *CaptureErase) finishErasedSubject(ctx context.Context, captureHash, person string) error {
	if person == "" || e.People == nil {
		return nil
	}
	salt, err := e.Keys.Salt(ctx)
	if err != nil {
		return err
	}
	owners, err := e.People.ownerRecords(ctx)
	if err != nil {
		return err
	}
	for _, o := range owners {
		if o.Kind != "" {
			continue
		}
		if capture.SubjectHash(salt, strings.ToLower(strings.TrimSpace(o.Email))) != captureHash {
			continue
		}
		return e.People.ClearErasedSubject(ctx, o.Email, person)
	}
	return nil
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
			Person string `json:"person"`
			Reason string `json:"reason"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, "send {\"email\": ..., \"person\": ..., \"reason\": ...} (person is only needed when the address had more than one person)")
			return
		}
		res, err := c.Erase.Erase(r.Context(), s.Email, in.Email, in.Person, in.Reason)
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

func (s ClickHouseCaptureStore) AddSubjectTombstones(ctx context.Context, saltFingerprint string, scope *EraseScope, rowSubjectHashes, pairHashes, subjectHashes, anyHashes []string) error {
	var exists uint64
	if err := s.row(ctx, &exists, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = ?", stepsState); err != nil {
		return err
	}
	if exists == 0 {
		return fmt.Errorf("the Sessions state table %s does not exist: cannot store the subject tombstones of the erasure", stepsState)
	}
	if len(rowSubjectHashes)+len(pairHashes)+len(subjectHashes)+len(anyHashes) == 0 {
		return nil
	}
	qctx := clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"log_queries": 0}))
	if saltFingerprint != "" {
		rows, err := s.DB.QueryContext(ctx, "SELECT argMax(value, at) FROM "+stepsState+" WHERE key = ?", stateTombstoneSalt)
		if err != nil {
			return fmt.Errorf("read the capture salt fingerprint of the subject tombstones: %w", err)
		}
		var fp string
		if rows.Next() {
			if err := rows.Scan(&fp); err != nil {
				rows.Close()
				return err
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if fp != "" && fp != saltFingerprint {
			return saltChangedError(fp, saltFingerprint)
		}
		if fp == "" {
			if _, err := s.DB.ExecContext(qctx, "INSERT INTO "+stepsState+" (key, value, at) VALUES (?, ?, now64(3, 'UTC'))", stateTombstoneSalt, saltFingerprint); err != nil {
				return fmt.Errorf("store the capture salt fingerprint: %w", err)
			}
		}
	}
	keys := make([]string, 0, len(rowSubjectHashes)+len(pairHashes)+len(subjectHashes)+len(anyHashes))
	for _, h := range rowSubjectHashes {
		keys = append(keys, stateTombstoneRow+h)
	}
	for _, h := range pairHashes {
		keys = append(keys, stateTombstonePair+h)
	}
	for _, h := range subjectHashes {
		keys = append(keys, stateTombstoneSubject+h)
	}
	for _, h := range anyHashes {
		keys = append(keys, stateTombstoneAny+h)
	}
	value := "1"
	if scope != nil {
		value = "period:" + formatErasePeriod(scope.From, scope.To)
	}
	for _, batch := range boundedChunks(keys, 100) {
		qc := clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"log_queries": 0}),
			clickhouse.WithParameters(clickhouse.Parameters{"keys": arrayLiteral(batch), "value": value}))
		if _, err := s.DB.ExecContext(qc, "INSERT INTO "+stepsState+" (key, value, at) SELECT arrayJoin({keys:Array(String)}), {value:String}, now64(3, 'UTC')"); err != nil {
			return err
		}
	}
	return nil
}

// FindErasedIdentity finds the token (issuer, subject) pairs of the person in the Sessions table (when it exists and has
// the columns) and in all retained otel_logs, even when the Sessions table does not exist yet. If the Sessions table has
// rows with no email and an empty subject (legacy rows), the same otel_logs scan also reads the raw calls of the person
// by email; the key scan for raw calls without an email is limited to the time range of those legacy rows, and skipped
// when there are none. A key is returned only when it maps to exactly one raw call in the whole otel_logs (of any
// person, with or without a subject). The comparisons of the email use an exact equality for ASCII addresses (the
// gateway logs trim().lowerAscii()) so the bloom filter of the attribute values can be used; non-ASCII addresses use
// lowerUTF8 on both sides. The SELECT lookups run with query logging off.
func (s ClickHouseCaptureStore) FindErasedIdentity(ctx context.Context, email string) (ErasedIdentity, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var out ErasedIdentity
	qctx := clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"log_queries": 0}),
		clickhouse.WithParameters(clickhouse.Parameters{"email": chString(email)}))
	seen := map[ErasedSubject]bool{}
	add := func(sub, issuer string) {
		if sub == "" {
			return
		}
		p := ErasedSubject{Subject: sub, Issuer: issuer}
		if !seen[p] {
			seen[p] = true
			out.Subjects = append(out.Subjects, p)
		}
	}
	var tables, hasSubject, hasIssuer uint64
	if err := s.row(ctx, &tables, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = ?", stepsTable); err != nil {
		return out, err
	}
	legacyExists := false
	var legacyLo, legacyHi time.Time
	if tables > 0 {
		if err := s.row(ctx, &hasSubject, "SELECT count() FROM system.columns WHERE database = currentDatabase() AND table = ? AND name = 'subject'", stepsTable); err != nil {
			return out, err
		}
		if err := s.row(ctx, &hasIssuer, "SELECT count() FROM system.columns WHERE database = currentDatabase() AND table = ? AND name = 'issuer'", stepsTable); err != nil {
			return out, err
		}
		if hasSubject > 0 {
			issuerCol := "''"
			if hasIssuer > 0 {
				issuerCol = "issuer"
			}
			rows, err := s.DB.QueryContext(qctx, "SELECT DISTINCT subject, "+issuerCol+" FROM "+stepsTable+
				" WHERE ("+emailComparison("email", email)+" OR "+emailComparison("actor", email)+") AND subject != ''")
			if err != nil {
				return out, fmt.Errorf("read the subjects of the person in Sessions: %w", err)
			}
			for rows.Next() {
				var sub, issuer string
				if err := rows.Scan(&sub, &issuer); err != nil {
					rows.Close()
					return out, err
				}
				add(sub, issuer)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return out, err
			}
		}
		legacyWhere := "email = '' AND actor_kind = 'agent'"
		if hasSubject > 0 {
			legacyWhere += " AND subject = ''"
		}
		var count uint64
		var lo, hi time.Time
		rows, err := s.DB.QueryContext(ctx, "SELECT count(), min(ts), max(ts) FROM "+stepsTable+" WHERE "+legacyWhere)
		if err != nil {
			return out, fmt.Errorf("read the range of the legacy Sessions rows: %w", err)
		}
		if rows.Next() {
			if err := rows.Scan(&count, &lo, &hi); err != nil {
				rows.Close()
				return out, err
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return out, err
		}
		if count > 0 {
			legacyExists = true
			legacyLo, legacyHi = lo.UTC(), hi.UTC()
		}
	}
	type candidate struct {
		ts time.Time
	}
	candidates := map[string]candidate{}
	// The email scan reads the token subjects of the person; legacy keys come only from the person's raw calls with no
	// email (a call with an email has that email in its Sessions row since 0.8.0, so it is not a legacy row).
	rows, err := s.DB.QueryContext(qctx, "SELECT DISTINCT subject, issuer FROM ("+stepsSelect(" AND "+emailComparison("LogAttributes['jwt.email']", email))+") WHERE subject != ''")
	if err != nil {
		return out, fmt.Errorf("read the subjects of the person in the audit records: %w", err)
	}
	for rows.Next() {
		var sub, iss string
		if err := rows.Scan(&sub, &iss); err != nil {
			rows.Close()
			return out, err
		}
		add(sub, iss)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	if legacyExists {
		wildSet, allSet, pairSet := map[string]bool{}, map[string]bool{}, map[ErasedSubject]bool{}
		for _, p := range out.Subjects {
			if p.Subject == "" {
				continue
			}
			allSet[p.Subject] = true
			if p.Issuer == "" {
				wildSet[p.Subject] = true
			} else {
				pairSet[p] = true
			}
		}
		var pairs []ErasedSubject
		pairSubSet := map[string]bool{}
		for p := range pairSet {
			if !wildSet[p.Subject] {
				pairs = append(pairs, p)
				pairSubSet[p.Subject] = true
			}
		}
		sort.Slice(pairs, func(i, j int) bool {
			if pairs[i].Subject != pairs[j].Subject {
				return pairs[i].Subject < pairs[j].Subject
			}
			return pairs[i].Issuer < pairs[j].Issuer
		})
		var wildSubs, pairSubs []string
		for s := range wildSet {
			wildSubs = append(wildSubs, s)
		}
		for s := range pairSubSet {
			pairSubs = append(pairSubs, s)
		}
		sort.Strings(wildSubs)
		sort.Strings(pairSubs)
		timeWhere := " AND LogAttributes['jwt.email'] = '' AND Timestamp >= " + stepsNanoTimeSQL(legacyLo) + " AND Timestamp <= " + stepsNanoTimeSQL(legacyHi)
		scan := func(cond string, params clickhouse.Parameters) error {
			p := clickhouse.Parameters{}
			for k, v := range params {
				p[k] = v
			}
			qc := clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"log_queries": 0}), clickhouse.WithParameters(p))
			q := "SELECT lower(hex(sipHash128(" + stepsKeyCols + "))) AS k, issuer, ts FROM (" + stepsSelect(timeWhere+" AND ("+cond+")") + ")"
			rows, err := s.DB.QueryContext(qc, q)
			if err != nil {
				return fmt.Errorf("read the raw calls of the person without an email: %w", err)
			}
			defer rows.Close()
			for rows.Next() {
				var k, iss string
				var ts time.Time
				if err := rows.Scan(&k, &iss, &ts); err != nil {
					return err
				}
				if _, ok := candidates[k]; !ok {
					candidates[k] = candidate{ts: ts.UTC()}
				}
			}
			return rows.Err()
		}
		for _, batch := range boundedChunks(wildSubs, 100) {
			if err := scan("has({ws:Array(String)}, LogAttributes['jwt.sub'])", clickhouse.Parameters{"ws": arrayLiteral(batch)}); err != nil {
				return out, err
			}
		}
		for _, batch := range boundedChunks(pairs, 100) {
			ps := make([]string, len(batch))
			pi := make([]string, len(batch))
			for i, p := range batch {
				ps[i], pi[i] = p.Subject, p.Issuer
			}
			if err := scan("arrayExists((ss, ii) -> ss = LogAttributes['jwt.sub'] AND ii = LogAttributes['ambit.token_issuer'], {ps:Array(String)}, {pi:Array(String)})",
				clickhouse.Parameters{"ps": arrayLiteral(ps), "pi": arrayLiteral(pi)}); err != nil {
				return out, err
			}
		}
		for _, batch := range boundedChunks(pairSubs, 100) {
			if err := scan("LogAttributes['ambit.token_issuer'] = '' AND has({ps:Array(String)}, LogAttributes['jwt.sub'])",
				clickhouse.Parameters{"ps": arrayLiteral(batch)}); err != nil {
				return out, err
			}
		}
		if len(candidates) > 0 {
			keys := make([]string, 0, len(candidates))
			for k := range candidates {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			belongs := func(rawEmail, rawSub, rawIss string) bool {
				if rawEmail != "" {
					if isASCII(email) {
						return rawEmail == email
					}
					return strings.ToLower(rawEmail) == email
				}
				if rawSub == "" {
					return false
				}
				if wildSet[rawSub] {
					return true
				}
				if rawIss == "" {
					return allSet[rawSub]
				}
				return pairSet[ErasedSubject{Subject: rawSub, Issuer: rawIss}]
			}
			type keyState struct {
				total     int
				allBelong bool
				issuers   map[string]bool
			}
			states := map[string]*keyState{}
			for _, batch := range boundedChunks(keys, 100) {
				tSet := map[time.Time]bool{}
				for _, k := range batch {
					tSet[candidates[k].ts.UTC()] = true
				}
				var tsLits, dateLits []string
				dates := map[string]bool{}
				buckets := map[string]bool{}
				for t := range tSet {
					tsLits = append(tsLits, stepsNanoTimeSQL(t))
					dates[t.Format("2006-01-02")] = true
					buckets[t.Truncate(5*time.Minute).Format("2006-01-02 15:04:05")] = true
				}
				sort.Strings(tsLits)
				bKeys := make([]string, 0, len(buckets))
				for b := range buckets {
					bKeys = append(bKeys, b)
				}
				sort.Strings(bKeys)
				var bucketLits []string
				for _, b := range bKeys {
					bucketLits = append(bucketLits, "toDateTime('"+b+"', 'UTC')")
				}
				dKeys := make([]string, 0, len(dates))
				for d := range dates {
					dKeys = append(dKeys, d)
				}
				sort.Strings(dKeys)
				for _, d := range dKeys {
					dateLits = append(dateLits, "toDate('"+d+"')")
				}
				filter := " AND Timestamp IN (" + strings.Join(tsLits, ", ") + ") AND toStartOfFiveMinutes(Timestamp) IN (" + strings.Join(bucketLits, ", ") + ") AND toDate(Timestamp) IN (" + strings.Join(dateLits, ", ") + ")"
				qc := clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"log_queries": 0}),
					clickhouse.WithParameters(clickhouse.Parameters{"keys": arrayLiteral(batch)}))
				q := "SELECT k, email, subject, issuer FROM (SELECT lower(hex(sipHash128(" + stepsKeyCols + "))) AS k, email, subject, issuer FROM (" + stepsSelect(filter) + ")) WHERE has({keys:Array(String)}, k)"
				rows, err := s.DB.QueryContext(qc, q)
				if err != nil {
					return out, fmt.Errorf("read the raw calls with the keys of the person: %w", err)
				}
				for rows.Next() {
					var k, rawEmail, rawSub, rawIss string
					if err := rows.Scan(&k, &rawEmail, &rawSub, &rawIss); err != nil {
						rows.Close()
						return out, err
					}
					st := states[k]
					if st == nil {
						st = &keyState{allBelong: true, issuers: map[string]bool{}}
						states[k] = st
					}
					st.total++
					if belongs(rawEmail, rawSub, rawIss) {
						st.issuers[rawIss] = true
					} else {
						st.allBelong = false
					}
				}
				rows.Close()
				if err := rows.Err(); err != nil {
					return out, err
				}
			}
			for _, k := range keys {
				st := states[k]
				if st == nil || st.total == 0 || !st.allBelong {
					continue
				}
				issuers := make([]string, 0, len(st.issuers))
				for iss := range st.issuers {
					issuers = append(issuers, iss)
				}
				sort.Strings(issuers)
				for _, iss := range issuers {
					out.LegacyKeys = append(out.LegacyKeys, ErasedKey{Key: k, Issuer: iss})
				}
			}
		}
	}
	sort.Slice(out.Subjects, func(i, j int) bool {
		if out.Subjects[i].Subject != out.Subjects[j].Subject {
			return out.Subjects[i].Subject < out.Subjects[j].Subject
		}
		return out.Subjects[i].Issuer < out.Subjects[j].Issuer
	})
	return out, nil
}

// eraseStepsBeforeDelete is a test hook called before each Sessions DELETE of EraseSteps (nil in production).
var eraseStepsBeforeDelete func(where string) error

// EraseSteps deletes the person's rows in ambit_steps_v1 with deterministic DELETEs (no temporary table or Join map; safe
// on Replicated tables), in batches of at most 100 values per statement, with server-side parameter arrays. The SELECT
// lookups run with query logging off; the DELETEs keep ClickHouse's normal logging. It matches: the email or actor equal
// to the email; rows with no email whose (issuer, subject) pair is in the pairs found (a subject whose erased pair had an
// empty issuer matches on no-email rows whatever the issuer; a row with an empty issuer means "cannot tell" and matches
// the subject); a person-actor row with empty subject by actor under the same issuer rule; and a legacy row with no email
// and empty subject by the unambiguous raw-call keys of the identity (only when the row's issuer matches or is empty).
// Rows deleted by an earlier statement are not counted again, so the count is the number of rows deleted.
func (s ClickHouseCaptureStore) EraseSteps(ctx context.Context, email string, identity ErasedIdentity) (uint64, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var exists uint64
	if err := s.row(ctx, &exists, "SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = ?", stepsTable); err != nil || exists == 0 {
		return 0, err // no Sessions table: nothing to delete
	}
	var n uint64
	hasSubject := false
	if err := s.row(ctx, &n, "SELECT count() FROM system.columns WHERE database = currentDatabase() AND table = ? AND name = 'subject'", stepsTable); err != nil {
		return 0, err
	}
	hasSubject = n > 0
	hasIssuer := false
	if err := s.row(ctx, &n, "SELECT count() FROM system.columns WHERE database = currentDatabase() AND table = ? AND name = 'issuer'", stepsTable); err != nil {
		return 0, err
	}
	hasIssuer = n > 0
	wildSet, allSet, pairSet := map[string]bool{}, map[string]bool{}, map[ErasedSubject]bool{}
	for _, p := range identity.Subjects {
		if p.Subject == "" {
			continue
		}
		allSet[p.Subject] = true
		if p.Issuer == "" {
			wildSet[p.Subject] = true
		} else {
			pairSet[p] = true
		}
	}
	var pairs []ErasedSubject
	pairSubSet := map[string]bool{}
	for p := range pairSet {
		if !wildSet[p.Subject] {
			pairs = append(pairs, p)
			pairSubSet[p.Subject] = true
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].Subject != pairs[j].Subject {
			return pairs[i].Subject < pairs[j].Subject
		}
		return pairs[i].Issuer < pairs[j].Issuer
	})
	var allSubs, wildSubs, pairSubs []string
	for s := range allSet {
		allSubs = append(allSubs, s)
	}
	for s := range wildSet {
		wildSubs = append(wildSubs, s)
	}
	for s := range pairSubSet {
		pairSubs = append(pairSubs, s)
	}
	sort.Strings(allSubs)
	sort.Strings(wildSubs)
	sort.Strings(pairSubs)
	scope := identity.Scope
	var total uint64
	del := func(where string, params clickhouse.Parameters) error {
		if scope != nil && !scope.Multi && !scope.To.IsZero() {
			// A single person's record is cleared up to the erasure time: a call made after it (in the settling wait) is
			// recorded again, and a new person bound meanwhile keeps its rows.
			where = "(" + where + ") AND ts < " + stepsNanoTimeSQL(scope.To)
		}
		p := clickhouse.Parameters{"email": chString(email)}
		if scope != nil {
			p["s"] = arrayLiteral(scope.Subjects)
		}
		for k, v := range params {
			p[k] = v
		}
		selCtx := clickhouse.Context(ctx, clickhouse.WithSettings(clickhouse.Settings{"log_queries": 0}), clickhouse.WithParameters(p))
		var cnt uint64
		if err := s.row(selCtx, &cnt, "SELECT count() FROM "+stepsTable+" WHERE "+where); err != nil {
			return err
		}
		if cnt == 0 {
			return nil
		}
		if eraseStepsBeforeDelete != nil {
			if err := eraseStepsBeforeDelete(where); err != nil {
				return err
			}
		}
		execCtx := clickhouse.Context(ctx, clickhouse.WithParameters(p))
		if _, err := s.DB.ExecContext(execCtx, "ALTER TABLE "+stepsTable+" DELETE WHERE "+where+" SETTINGS mutations_sync = 2"); err != nil {
			return fmt.Errorf("delete the Sessions rows of the person: %w", err)
		}
		total += cnt
		return nil
	}
	if scope != nil && scope.Multi {
		// An address with more than one person: only the selected person's period and (email = address OR actor = address OR
		// subject IN S). Rows of the other person outside the period, and with another raw subject, stay.
		conds := []string{emailComparison("email", email), emailComparison("actor", email)}
		if hasSubject && len(scope.Subjects) > 0 {
			conds = append(conds, "has({s:Array(String)}, subject)")
		}
		var period []string
		if !scope.From.IsZero() {
			period = append(period, "ts >= "+stepsNanoTimeSQL(scope.From))
		}
		if !scope.To.IsZero() {
			period = append(period, "ts < "+stepsNanoTimeSQL(scope.To))
		}
		where := "(" + strings.Join(conds, " OR ") + ")"
		if len(period) > 0 {
			where = strings.Join(period, " AND ") + " AND " + where
		}
		if err := del(where, nil); err != nil {
			return 0, err
		}
		return total, nil
	}
	if err := del(emailComparison("email", email)+" OR "+emailComparison("actor", email), nil); err != nil {
		return 0, err
	}
	// With one person: as before, plus subject IN S (the raw token subjects still in the record for that person, S).
	if scope != nil && hasSubject && len(scope.Subjects) > 0 {
		for _, batch := range boundedChunks(scope.Subjects, 100) {
			if err := del("has({t:Array(String)}, subject)", clickhouse.Parameters{"t": arrayLiteral(batch)}); err != nil {
				return 0, err
			}
		}
	}
	subjectMatchBatches := func(base string, field string, subs []string) error {
		for _, batch := range boundedChunks(subs, 100) {
			if err := del(base+" AND has({t:Array(String)}, "+field+")", clickhouse.Parameters{"t": arrayLiteral(batch)}); err != nil {
				return err
			}
		}
		return nil
	}
	pairMatchBatches := func(base string, field string) error {
		for _, batch := range boundedChunks(pairs, 100) {
			ps := make([]string, len(batch))
			pi := make([]string, len(batch))
			for i, p := range batch {
				ps[i], pi[i] = p.Subject, p.Issuer
			}
			where := base + " AND issuer != '' AND arrayExists((ss, ii) -> ss = " + field + " AND ii = issuer, {ps:Array(String)}, {pi:Array(String)})"
			if err := del(where, clickhouse.Parameters{"ps": arrayLiteral(ps), "pi": arrayLiteral(pi)}); err != nil {
				return err
			}
		}
		return nil
	}
	if hasSubject {
		if hasIssuer {
			if err := subjectMatchBatches("email = ''", "subject", wildSubs); err != nil {
				return 0, err
			}
			if err := pairMatchBatches("email = '' AND subject != ''", "subject"); err != nil {
				return 0, err
			}
			if err := subjectMatchBatches("email = '' AND issuer = ''", "subject", allSubs); err != nil {
				return 0, err
			}
			actorBase := "email = '' AND actor_kind = 'person' AND subject = ''"
			if err := subjectMatchBatches(actorBase, "actor", wildSubs); err != nil {
				return 0, err
			}
			if err := pairMatchBatches(actorBase, "actor"); err != nil {
				return 0, err
			}
			if err := subjectMatchBatches(actorBase+" AND issuer = ''", "actor", allSubs); err != nil {
				return 0, err
			}
		} else {
			if err := subjectMatchBatches("email = ''", "subject", allSubs); err != nil {
				return 0, err
			}
			actorBase := "email = '' AND actor_kind = 'person' AND subject = ''"
			if err := subjectMatchBatches(actorBase, "actor", allSubs); err != nil {
				return 0, err
			}
		}
	} else {
		actorBase := "email = '' AND actor_kind = 'person'"
		if hasIssuer {
			if err := subjectMatchBatches(actorBase, "actor", wildSubs); err != nil {
				return 0, err
			}
			if err := pairMatchBatches(actorBase, "actor"); err != nil {
				return 0, err
			}
			if err := subjectMatchBatches(actorBase+" AND issuer = ''", "actor", allSubs); err != nil {
				return 0, err
			}
		} else {
			if err := subjectMatchBatches(actorBase, "actor", allSubs); err != nil {
				return 0, err
			}
		}
	}
	// Legacy rows with no email and an empty subject: the keys that map to exactly one raw call, computed by
	// FindErasedIdentity, in bounded batches.
	keyExpr := "lower(hex(sipHash128(" + stepsKeyCols + ")))"
	for start := 0; start < len(identity.LegacyKeys); start += 100 {
		end := min(start+100, len(identity.LegacyKeys))
		batch := identity.LegacyKeys[start:end]
		kb := make([]string, len(batch))
		ib := make([]string, len(batch))
		for i, k := range batch {
			kb[i], ib[i] = k.Key, k.Issuer
		}
		params := clickhouse.Parameters{"keys": arrayLiteral(kb), "ki": arrayLiteral(ib)}
		base := "email = '' AND actor_kind = 'agent'"
		if hasSubject {
			base += " AND subject = ''"
		}
		where := base + " AND has({keys:Array(String)}, " + keyExpr + ")"
		if hasIssuer {
			where = base + " AND arrayExists((kk, ii) -> kk = " + keyExpr + " AND (issuer = '' OR ii = '' OR issuer = ii), {keys:Array(String)}, {ki:Array(String)})"
		}
		if err := del(where, params); err != nil {
			return 0, err
		}
	}
	return total, nil
}
