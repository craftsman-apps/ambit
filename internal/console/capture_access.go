package console

import (
	"compress/gzip"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
	"github.com/craftsman-apps/ambit/internal/console/notify"
	"github.com/klauspost/compress/zstd"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Reading and downloading captured content (design 3.6 and 3.7). The order is always the same:
//
//  1. only an admin, who signed in freshly (or holds the 15-minute grant of such a sign-in), with a case reference;
//  2. the items are reserved against the hourly limit, all at once under one lock, before anything is read;
//  3. the content is read and opened in memory (nothing has left the console);
//  4. the record is written to ambit_capture_audit_v1 (direct INSERT; a copy goes to otel_logs after it);
//  5. only when the record is written, the answer carries the content.
//
// A record that cannot be written means an answer without content bytes. The limit and the grant live in memory of this replica
// (the console runs one replica, like its sessions; docs/guides/content-capture.md says so).
const (
	// CaptureHourItems is the most content items (steps with stored content) one admin may view and download together in an hour.
	CaptureHourItems = 200
	// CaptureFileSteps and CaptureFileBytes are the most one download file may hold (bytes are the masked text before compression).
	CaptureFileSteps = 2000
	CaptureFileBytes = 64 << 20
	// captureCaseMax is the longest case reference.
	captureCaseMax = 200
	// captureTextMax caps one opened text, so that a damaged row cannot make the console allocate without limit (the receiver cuts at capture.maxItemBytes, at most 8 MiB).
	captureTextMax = 9 << 20
)

// CaptureRow is one stored row of ambit_capture_v1 as the console reads it.
type CaptureRow struct {
	TS          time.Time
	SubjectHash string // hex
	StepID      string
	CallID      string
	Part        string
	Seq         uint16
	MsgHash     string // hex; empty for a part that is not a prompt message
	Note        string
	Sealed      []byte
	PlainBytes  uint32
	Cut         bool
	Masked      uint16
	Expires     time.Time
}

// CaptureAccess is one record of ambit_capture_audit_v1 that the console writes for an admin's act: start, stop, view or download.
type CaptureAccess struct {
	Time        time.Time
	Actor       string
	Roles       string // admin, or admin,bootstrap
	Action      string // start, stop, view, download
	Window      string
	Session     string // the replay address of the session of a download; empty for a window or a step
	Steps       []string
	SubjectHash string // hex; empty when the selection holds several people or none
	Subject     string // the person's email as the admin saw it; shown to admins only
	Case        string
	Address     string
	AuthTime    time.Time // the admin's last fresh sign-in
	Items       uint32
	Bytes       uint64
	FileSHA256  string
	Subjects    uint32
	Downloads   uint32 // 1 for a download record: the window's count of copies outside the retention control
	Reason      string // why a window was stopped
	Detail      string // JSON: the scope, times and retention of a start; the file name and ID of a download
}

// CaptureAccessStore is the part of ClickHouse that views, downloads and the window list use.
type CaptureAccessStore interface {
	// InsertAccess writes the record. An error means the record does not exist.
	InsertAccess(ctx context.Context, a CaptureAccess) error
	// Count says what a selection holds, for the limits, before anything is read. steps nil means the whole window. Rows past their
	// retention are left out: expires_at must be after at. The caller gives one time for all the reads of one request (not the clock of the
	// database in each read), so a download reads the same rows in both of its passes.
	Count(ctx context.Context, window string, steps []string, at time.Time) (CaptureCount, error)
	// Rows reads the rows of the selection (not expired at at), oldest first.
	Rows(ctx context.Context, window string, steps []string, at time.Time) ([]CaptureRow, error)
	// StepIDs lists the steps of the selection that have rows (not expired at at), oldest first. It reads no text: a download reads the
	// rows of one step at a time, in this order.
	StepIDs(ctx context.Context, window string, steps []string, at time.Time) ([]string, error)
	// References reads the stored message that each reference points to (same window, subject and message hash; not expired at at).
	References(ctx context.Context, window string, want []CaptureRef, at time.Time) ([]CaptureRow, error)
	// WindowStats returns the views, downloads and deletion proof of every window.
	WindowStats(ctx context.Context) (map[string]CaptureWindowStats, error)
	// StepViews lists the earlier views of one step, newest first.
	StepViews(ctx context.Context, window, step string, limit int) ([]CaptureViewRef, error)
}

// CaptureCount is what a selection holds.
type CaptureCount struct {
	Steps      int    // steps with at least one row
	Items      int    // steps with content (a text or a reference to one)
	PlainBytes uint64 // the masked text before compression
	Subjects   int
	LastExpiry time.Time // the last moment the content of the selection exists
}

// CaptureRef names a stored message.
type CaptureRef struct{ SubjectHash, MsgHash string }

// CaptureViewRef is an earlier view of a step.
type CaptureViewRef struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
}

// CaptureWindowStats is what the audit table says about a window.
type CaptureWindowStats struct {
	Views, Downloads uint64
	// RowsDeleted is set when the proof record rows-deleted exists; RowsAfter is the count it proved (0 means all gone).
	RowsDeleted      bool
	RowsAfter        uint64
	DownloadsAtProof uint64
}

// CaptureSteps is what the console needs to know about steps: the step list of a session, and the details of steps by their span ID.
type CaptureSteps interface {
	// Session reads the steps of a session by the tail of its address ("group/value/start"), never with the other calls of the actor.
	Session(ctx context.Context, address string) (steps []SessionStep, found bool, err error)
	// StepsBySpan reads steps by their span ID (the call time is from..to, wide enough for the window).
	StepsBySpan(ctx context.Context, spans []string, from, to time.Time) (map[string]SessionStep, error)
	// Reach counts the people and calls of the last 7 days that a scope would capture (the Usage summary).
	Reach(ctx context.Context, scope v1.CaptureScope, wire map[string]string) (people, calls int64, err error)
}

// CaptureConsole is the admin side of capture: the windows, the records, the content and the limits.
type CaptureConsole struct {
	Windows *CaptureWindows
	Keys    *CaptureKeys
	Store   CaptureAccessStore
	// Steps is nil when the Sessions table is not there: the reach is not shown, and a download of a session is refused.
	Steps CaptureSteps
	// Emit queues the copy of a record for otel_logs (nil: no copy). The audit table is the record.
	Emit func(*logspb.LogRecord)
	// Notify is nil when notifications are off (a nil notifier does nothing).
	Notify CaptureNotifier
	// Password is the bootstrap admin's fresh password step; nil when the bootstrap admin is off.
	Password *PasswordStep
	// Erased lists the people erased from capture (permanent marks), nil: none known.
	Erased func(ctx context.Context) ([]ErasedPerson, error)
	// State reads what the controller published about the windows in force; nil: the windows do not say whether they capture.
	State func(ctx context.Context) (capture.State, error)

	Now func() time.Time
	// HourItems, FileSteps and FileBytes replace the limits above (tests only); zero keeps them.
	HourItems, FileSteps int
	FileBytes            uint64

	// ContentBuilds is how many views and downloads may build content at the same time (0: 2, or 1 when capture.maxItemBytes is 2Mi or more).
	// A step can hold 5 parts of capture.maxItemBytes, opened and encoded, in the memory of the console (limit 128Mi); a request that finds
	// every place taken is answered 503 with Retry-After and writes no record.
	ContentBuilds int

	limits   itemLimits
	dec      *zstd.Decoder
	decMu    sync.Mutex
	buildMu  sync.Mutex
	building int
}

// builds is the number of content builds that may run at once.
func (cc *CaptureConsole) builds() int {
	switch {
	case cc.ContentBuilds > 0:
		return cc.ContentBuilds
	case cc.Windows != nil && cc.Windows.Settings.MaxItemBytes >= 2<<20:
		return 1
	}
	return 2
}

// acquireBuild takes a place for one content build. It never waits: false means every place is taken. The release is safe to call twice.
func (cc *CaptureConsole) acquireBuild() (release func(), ok bool) {
	cc.buildMu.Lock()
	defer cc.buildMu.Unlock()
	if cc.building >= cc.builds() {
		return nil, false
	}
	cc.building++
	var once sync.Once
	return func() {
		once.Do(func() {
			cc.buildMu.Lock()
			cc.building--
			cc.buildMu.Unlock()
		})
	}, true
}

func (cc *CaptureConsole) now() time.Time {
	if cc.Now != nil {
		return cc.Now()
	}
	return time.Now()
}

func (cc *CaptureConsole) hourItems() int { return orInt(cc.HourItems, CaptureHourItems) }
func (cc *CaptureConsole) fileSteps() int { return orInt(cc.FileSteps, CaptureFileSteps) }
func (cc *CaptureConsole) fileBytes() uint64 {
	if cc.FileBytes != 0 {
		return cc.FileBytes
	}
	return CaptureFileBytes
}

func orInt(v, def int) int {
	if v != 0 {
		return v
	}
	return def
}

// itemLimits counts the content items of each admin over a sliding hour. One lock covers every admin, so two sessions of one admin and
// parallel requests cannot pass the limit together. It is per admin (email), not per session.
type itemLimits struct {
	mu   sync.Mutex
	by   map[string]*adminItems
	next uint64
}

type adminItems struct {
	events  []itemEvent
	reset   time.Time // a fresh sign-in after a refusal lifts the count up to here
	blocked time.Time // the time of the refusal that waits for a fresh sign-in
}

type itemEvent struct {
	id uint64
	at time.Time
	n  int
}

type itemReserve int

const (
	itemOK itemReserve = iota
	// overHour: the hour is full. firstRefusal is set once for each time the limit is reached (the page of the channel message).
	overHour
	// tooBig: the request alone is above the limit; no number of fresh sign-ins helps, the admin must ask for less.
	tooBig
)

// reserve takes n items for admin, or says why not. freshAt is the time of the requesting session's proof: a proof after the last
// refusal lifts the count (more than 200 items an hour needs a new fresh sign-in).
func (l *itemLimits) reserve(admin string, n, limit int, now, freshAt time.Time) (id uint64, res itemReserve, firstRefusal bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.by == nil {
		l.by = map[string]*adminItems{}
	}
	a := l.by[admin]
	if a == nil {
		a = &adminItems{}
		l.by[admin] = a
	}
	a.events = slices.DeleteFunc(a.events, func(e itemEvent) bool { return now.Sub(e.at) >= time.Hour })
	if !a.blocked.IsZero() && freshAt.After(a.blocked) {
		a.reset, a.blocked = freshAt, time.Time{}
	}
	if n > limit {
		return 0, tooBig, false
	}
	used := 0
	for _, e := range a.events {
		if e.at.After(a.reset) {
			used += e.n
		}
	}
	if used+n > limit {
		first := a.blocked.IsZero()
		a.blocked = now
		return 0, overHour, first
	}
	l.next++
	a.events = append(a.events, itemEvent{id: l.next, at: now, n: n})
	return l.next, itemOK, false
}

// release gives a reservation back (the content did not leave).
func (l *itemLimits) release(admin string, id uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if a := l.by[admin]; a != nil {
		a.events = slices.DeleteFunc(a.events, func(e itemEvent) bool { return e.id == id })
	}
}

// used says how many items the admin may still take in this hour (for the page).
func (l *itemLimits) left(admin string, limit int, now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.by[admin]
	if a == nil {
		return limit
	}
	used := 0
	for _, e := range a.events {
		if now.Sub(e.at) < time.Hour && e.at.After(a.reset) {
			used += e.n
		}
	}
	return max(limit-used, 0)
}

// AccessError is a refusal of a view or download with the status to send and a plain sentence.
type AccessError struct {
	Status int
	Code   string // fresh-sign-in, password-step, bulk-limit, too-large, no-content, gone, record-failed, bad-request, not-found
	Msg    string
}

func (e *AccessError) Error() string { return e.Msg }

func accErr(status int, code, format string, a ...any) *AccessError {
	return &AccessError{Status: status, Code: code, Msg: fmt.Sprintf(format, a...)}
}

// AccessRequest is one view or download.
type AccessRequest struct {
	Download bool
	Window   string
	// Step is the span ID of a view. For a download, Session is the address tail of the session ("" for the whole window).
	Step    string
	Session string
	Case    string
	Admin   Session
	Address string    // the caller's address, for the record
	FreshAt time.Time // the proof the admin used (the record's auth_time)
}

// AccessPart is one stored text of a step, as shown and as downloaded.
type AccessPart struct {
	Part   string `json:"part"`
	Text   string `json:"text"`
	Bytes  uint32 `json:"plain_bytes"`
	Cut    bool   `json:"cut"`
	Masked uint16 `json:"masked_places"`
	Note   string `json:"note,omitempty"` // why there is no text ("masking failed", "no key")
}

// AccessStep is one step of a view or a download.
type AccessStep struct {
	Step   string       `json:"step"`
	Parts  []AccessPart `json:"parts"`
	Reason string       `json:"reason,omitempty"` // why the step has no text
	// The next fields come from the Sessions table when it knows the step.
	Time    string `json:"ts,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Actor   string `json:"actor,omitempty"`
	Server  string `json:"server,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Model   string `json:"model,omitempty"`
	Outcome string `json:"outcome,omitempty"`
	CallID  string `json:"call_id,omitempty"`
}

// AccessResult is what a successful view or download holds.
type AccessResult struct {
	Window *v1.CaptureWindow
	Steps  []AccessStep
	Items  int
	Bytes  uint64
	// A download: the file is not held in memory. Send builds it again, one step at a time, and writes it to w; the bytes are the ones the
	// record names (Size and SHA256), and Send returns an error when they are not.
	Send     func(w io.Writer) error
	Size     int64
	FileName string
	SHA256   string
	Earlier  []CaptureViewRef // a view: who looked at the step before
	Left     int              // items this admin may still take this hour
	release  func()
}

// Close gives back the place of the build. A view or a download keeps its place until its answer is written, so the caller closes the
// result when the answer is done (also when it sent nothing).
func (r *AccessResult) Close() {
	if r != nil && r.release != nil {
		r.release()
	}
}

// Access does a view or a download. See the order at the top of the file. It takes a place for the build first; when every place is taken
// the answer is 503 and nothing is read or recorded. The caller closes a result (Close).
func (cc *CaptureConsole) Access(ctx context.Context, req AccessRequest) (*AccessResult, *AccessError) {
	release, ok := cc.acquireBuild()
	if !ok {
		return nil, accErr(http.StatusServiceUnavailable, "busy", "The console is reading other content right now. Nothing was shown and nothing was recorded. Try again in a few seconds.")
	}
	handed := false
	defer func() {
		if !handed { // an error, or a panic in the build
			release()
		}
	}()
	res, aerr := cc.build(ctx, req)
	if aerr != nil {
		return res, aerr
	}
	// A view holds its opened texts until the answer is encoded and written, and a download builds its file while it is sent: both keep the
	// place until the caller closes the result.
	res.release, handed = release, true
	return res, nil
}

func (cc *CaptureConsole) build(ctx context.Context, req AccessRequest) (*AccessResult, *AccessError) {
	admin := strings.ToLower(req.Admin.Email)
	caseRef := strings.TrimSpace(req.Case)
	if caseRef == "" || len([]rune(caseRef)) > captureCaseMax || strings.ContainsAny(caseRef, "\x00\r\n") {
		return nil, accErr(http.StatusBadRequest, "bad-request", "Give a case reference, at most %d characters, on one line.", captureCaseMax)
	}
	var w v1.CaptureWindow
	if err := cc.Windows.Client.Get(ctx, client.ObjectKey{Namespace: cc.Windows.Namespace, Name: req.Window}, &w); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, accErr(http.StatusNotFound, "not-found", "There is no capture window with this name.")
		}
		return nil, &AccessError{Status: http.StatusBadGateway, Code: "unavailable", Msg: "The capture window could not be read."}
	}
	if w.Status.State == v1.CaptureDeleted || w.Status.KeysDestroyedAt != nil {
		return nil, accErr(http.StatusGone, "gone", "The content of this window was deleted: its key is destroyed.")
	}
	priv, err := cc.Keys.PrivateKey(ctx, w.Name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, accErr(http.StatusGone, "gone", "The content of this window was deleted: its key is destroyed.")
		}
		return nil, &AccessError{Status: http.StatusBadGateway, Code: "unavailable", Msg: "The key of the window could not be read."}
	}
	// What is selected: one step, one session, or the whole window.
	var steps []string
	var sessionSteps []SessionStep
	switch {
	case !req.Download:
		if !validSpanID(req.Step) {
			return nil, accErr(http.StatusBadRequest, "bad-request", "The step is not a step ID.")
		}
		steps = []string{req.Step}
	case req.Session != "":
		if cc.Steps == nil {
			return nil, accErr(http.StatusServiceUnavailable, "unavailable", "The Sessions table is not available, so a session cannot be found. Download the whole window.")
		}
		found := false
		sessionSteps, found, err = cc.Steps.Session(ctx, req.Session)
		if err != nil {
			return nil, &AccessError{Status: http.StatusBadGateway, Code: "unavailable", Msg: "The audit store did not answer."}
		}
		if !found {
			return nil, accErr(http.StatusNotFound, "not-found", "No session starts at this address.")
		}
		for _, s := range sessionSteps {
			if s.SpanID != "" {
				steps = append(steps, s.SpanID)
			}
		}
		if len(sessionSteps) > cc.fileSteps() {
			return nil, accErr(http.StatusRequestEntityTooLarge, "too-large", "This session has %d steps, and a file holds at most %d. View its steps one at a time, or download the part you need from the window with a shorter time.", len(sessionSteps), cc.fileSteps())
		}
		if len(steps) == 0 {
			return nil, accErr(http.StatusNotFound, "no-content", "No step of this session has a step ID, so it has no stored content.")
		}
	}
	// One time for the whole request: the retention of every read below is measured at it.
	now := cc.now()
	count, err := cc.Store.Count(ctx, w.Name, steps, now)
	if err != nil {
		return nil, &AccessError{Status: http.StatusBadGateway, Code: "unavailable", Msg: "The capture store did not answer. Nothing was shown."}
	}
	if !req.Download && count.Items == 0 {
		return nil, accErr(http.StatusNotFound, "no-content", "No content is stored for this step (it is outside the window, past its retention, or the gateway or the masking kept it out).")
	}
	if req.Download {
		n := max(count.Steps, len(sessionSteps))
		switch {
		case n > cc.fileSteps():
			return nil, accErr(http.StatusRequestEntityTooLarge, "too-large", "This selection has %d steps, and a file holds at most %d. Download one session at a time instead of the whole window.", n, cc.fileSteps())
		case count.PlainBytes > cc.fileBytes():
			return nil, accErr(http.StatusRequestEntityTooLarge, "too-large", "This selection holds %d MB of text, and a file holds at most %d MB. Download one session at a time instead of the whole window.", count.PlainBytes>>20, cc.fileBytes()>>20)
		case count.Items == 0:
			return nil, accErr(http.StatusNotFound, "no-content", "No content is stored for this selection.")
		}
	}
	// Reserve the items before anything is read.
	id, res, first := cc.limits.reserve(admin, count.Items, cc.hourItems(), now, req.FreshAt)
	switch res {
	case tooBig:
		return nil, accErr(http.StatusRequestEntityTooLarge, "too-large", "This selection has %d items, and one admin may take at most %d items an hour. Choose a smaller part: one session, or one step.", count.Items, cc.hourItems())
	case overHour:
		if first {
			cc.notify(notify.CaptureEvent{Event: notify.CaptureBulkLimit, Actor: admin, ScopeKind: scopeKind(w.Spec.Scope), Window: w.Name, Items: cc.hourItems()})
		}
		return nil, accErr(http.StatusTooManyRequests, "bulk-limit", "You have reached the limit of %d content items an hour (views and downloads together). Sign in again to go on; the other admins were told.", cc.hourItems())
	}
	fail := func(e *AccessError) (*AccessResult, *AccessError) {
		cc.limits.release(admin, id)
		return nil, e
	}
	if req.Download {
		return cc.download(ctx, downloadJob{req: req, w: &w, priv: priv, sessionSteps: sessionSteps, count: count, admin: admin, caseRef: caseRef, now: now, id: id})
	}
	rows, err := cc.Store.Rows(ctx, w.Name, steps, now)
	if err != nil {
		return fail(&AccessError{Status: http.StatusBadGateway, Code: "unavailable", Msg: "The capture store did not answer. Nothing was shown."})
	}
	out, err := cc.open(ctx, priv, &w, rows, now)
	if err != nil {
		return fail(&AccessError{Status: http.StatusBadGateway, Code: "unavailable", Msg: "The stored content could not be opened. Nothing was shown."})
	}
	cc.addStepDetails(ctx, &w, out, nil)
	itemCount, byteCount := 0, uint64(0)
	for _, s := range out {
		if len(s.Parts) > 0 {
			itemCount++
		}
		for _, p := range s.Parts {
			byteCount += uint64(p.Bytes)
		}
	}
	// The count and the rows are two reads: a step that arrived between them must not leave with a reservation that did not count it.
	if itemCount > count.Items {
		return fail(accErr(http.StatusConflict, "changed", "The window received new content while it was read. Nothing was shown. Try again."))
	}
	rec := CaptureAccess{Time: now.UTC(), Actor: admin, Roles: roles(req.Admin), Action: "view", Window: w.Name, Case: caseRef, Address: req.Address, AuthTime: req.FreshAt,
		Items: uint32(itemCount), Bytes: byteCount, Subjects: uint32(count.Subjects)}
	for _, s := range out {
		rec.Steps = append(rec.Steps, s.Step)
	}
	subjects := map[string]bool{}
	for _, r := range rows {
		subjects[r.SubjectHash] = true
	}
	rec.SubjectHash, rec.Subject = oneSubject(subjects, firstActor(out))
	result := &AccessResult{Window: &w, Steps: out, Items: itemCount, Bytes: byteCount}
	if res, err := cc.Store.StepViews(ctx, w.Name, req.Step, 5); err == nil { // the earlier views; a failed read only leaves the line out
		result.Earlier = res
	}
	if e := cc.record(ctx, rec, &w, admin, itemCount); e != nil {
		return fail(e)
	}
	result.Left = cc.limits.left(admin, cc.hourItems(), now)
	return result, nil
}

// record writes the record of a view or a download, and only then lets its copy and its event go. An error means nothing may be shown.
func (cc *CaptureConsole) record(ctx context.Context, rec CaptureAccess, w *v1.CaptureWindow, admin string, items int) *AccessError {
	if err := cc.Store.InsertAccess(ctx, rec); err != nil {
		return &AccessError{Status: http.StatusServiceUnavailable, Code: "record-failed", Msg: "The record of this " + rec.Action + " could not be written, so nothing was shown. Try again when the audit store answers."}
	}
	if cc.Emit != nil {
		cc.Emit(AccessLogRecord(rec))
	}
	ev := notify.CaptureViewed
	if rec.Action == "download" {
		ev = notify.CaptureDownloaded
	}
	cc.notify(notify.CaptureEvent{Event: ev, Actor: admin, ScopeKind: scopeKind(w.Spec.Scope), Window: w.Name, Items: items})
	return nil
}

// downloadJob is what a download carries on from the checks of Access.
type downloadJob struct {
	req          AccessRequest
	w            *v1.CaptureWindow
	priv         *ecdh.PrivateKey
	sessionSteps []SessionStep
	count        CaptureCount
	admin        string
	caseRef      string
	now          time.Time
	id           uint64
}

// download builds the file twice, one step at a time, so that the console holds one step and not the file (design 3.7). The first pass
// writes into a hash only: it gives the size, the SHA-256, the counts for the record, and the SHA-256 of each line. The record is written.
// The second pass is the one that is sent. Both passes read with one time (j.now) for the retention, not the clock of the database, and the
// second pass compares each line with the first pass before it writes the line. When a line differs (a step arrived, or was erased, in
// between), the second pass ends with an error at once: the connection ends before the file is whole, and no line that the record does
// not describe is sent. The last check (size and SHA-256 of the whole file) stays as a second guard.
func (cc *CaptureConsole) download(ctx context.Context, j downloadJob) (*AccessResult, *AccessError) {
	w := j.w
	fail := func(e *AccessError) (*AccessResult, *AccessError) {
		cc.limits.release(j.admin, j.id)
		return nil, e
	}
	var ids []string // the steps of the file in file order; "" is a step of a session that has no step ID
	if len(j.sessionSteps) > 0 {
		for _, s := range j.sessionSteps {
			ids = append(ids, s.SpanID)
		}
	} else {
		var err error
		if ids, err = cc.Store.StepIDs(ctx, w.Name, nil, j.now); err != nil {
			return fail(&AccessError{Status: http.StatusBadGateway, Code: "unavailable", Msg: "The capture store did not answer. Nothing was shown."})
		}
	}
	if len(ids) > cc.fileSteps() {
		return fail(accErr(http.StatusRequestEntityTooLarge, "too-large", "The selection grew while it was read and is now over the limit of a file. Download one session at a time instead."))
	}
	spec := captureFileSpec{w: w, priv: j.priv, ids: ids, session: j.req.Session, admin: j.admin, now: j.now, caseRef: j.caseRef, fileID: randomHex(8),
		lastExpiry: j.count.LastExpiry, meta: cc.stepMeta(ctx, w, ids, j.sessionSteps), placeholders: len(j.sessionSteps) > 0, maxItems: j.count.Items}
	name := captureFileName(w.Name, j.req.Session)
	sw := &sumWriter{w: io.Discard, h: sha256.New()}
	spec.lines = &lineSums{}
	tally, aerr := cc.writeCaptureFile(ctx, spec, sw)
	if aerr != nil {
		return fail(aerr)
	}
	sum, size := hex.EncodeToString(sw.h.Sum(nil)), sw.n
	rec := CaptureAccess{Time: j.now.UTC(), Actor: j.admin, Roles: roles(j.req.Admin), Action: "download", Window: w.Name, Case: j.caseRef, Address: j.req.Address, AuthTime: j.req.FreshAt,
		Items: uint32(tally.items), Bytes: tally.bytes, Subjects: uint32(j.count.Subjects), Session: j.req.Session, Downloads: 1, Steps: tally.steps, FileSHA256: sum}
	rec.SubjectHash, rec.Subject = oneSubject(tally.subjects, tally.firstActor)
	d, _ := json.Marshal(map[string]any{"file": name, "file_id": spec.fileID, "scope": scopeJSON(w.Spec.Scope), "bytes_sent": size})
	rec.Detail = string(d)
	// The record first: when it cannot be written, nothing leaves.
	if e := cc.record(ctx, rec, w, j.admin, tally.items); e != nil {
		return fail(e)
	}
	send := func(dst io.Writer) error {
		out := &sumWriter{w: dst, h: sha256.New()}
		second := spec
		second.lines = spec.lines.second() // each line is compared with the first pass before it is written
		if _, e := cc.writeCaptureFile(ctx, second, out); e != nil {
			return e
		}
		if out.n != size || hex.EncodeToString(out.h.Sum(nil)) != sum {
			return errors.New("the file changed between the record and the sending")
		}
		return nil
	}
	return &AccessResult{Window: w, Items: tally.items, Bytes: tally.bytes, Send: send, Size: size, FileName: name, SHA256: sum, Left: cc.limits.left(j.admin, cc.hourItems(), j.now)}, nil
}

// sumWriter writes on and counts and hashes what passes.
type sumWriter struct {
	w io.Writer
	h interface {
		io.Writer
		Sum([]byte) []byte
	}
	n int64
}

func (s *sumWriter) Write(p []byte) (int, error) {
	n, err := s.w.Write(p)
	s.h.Write(p[:n])
	s.n += int64(n)
	return n, err
}

// captureFileSpec is everything that makes the bytes of one file; two passes with the same spec give the same file.
type captureFileSpec struct {
	w            *v1.CaptureWindow
	priv         *ecdh.PrivateKey
	ids          []string
	session      string
	admin        string
	now          time.Time
	caseRef      string
	fileID       string
	lastExpiry   time.Time
	meta         map[string]SessionStep
	placeholders bool // a session: a step without stored content stays in the file with a reason
	maxItems     int  // what the count said: more items than this means the window changed
	lines        *lineSums
}

var errLineChanged = errors.New("a line of the file differs from the one that was recorded")

// lineSums holds the SHA-256 of each line of the file (the header, then each step). The first pass of a download records them; the second
// pass (the one that is sent) compares each line with them before the line goes out, and stops at the first line that differs.
type lineSums struct {
	sums   [][sha256.Size]byte
	verify bool
	next   int
}

// check records the line, or compares it with the line of the first pass. An error means the line must not be sent.
func (l *lineSums) check(line []byte) error {
	sum := sha256.Sum256(line)
	if !l.verify {
		l.sums = append(l.sums, sum)
		return nil
	}
	if l.next >= len(l.sums) || l.sums[l.next] != sum {
		return errLineChanged
	}
	l.next++
	return nil
}

// second is the checker of the second pass: it compares with what this one recorded.
func (l *lineSums) second() *lineSums { return &lineSums{sums: l.sums, verify: true} }

// fileTally is what one pass counted, for the record.
type fileTally struct {
	items      int
	bytes      uint64
	steps      []string
	subjects   map[string]bool
	firstActor string
}

// writeCaptureFile writes the file: JSON lines in gzip. Line 1 is the header; each later line is one step. Each step is read, opened,
// written and dropped, so the memory is one step (up to its parts; one text is at most 8 MiB), not the file. The text is exactly what is
// stored (masked); there is no way to ask for anything else. The gzip header holds no time and no name, so the same input gives the
// same bytes.
func (cc *CaptureConsole) writeCaptureFile(ctx context.Context, f captureFileSpec, out io.Writer) (*fileTally, *AccessError) {
	unavailable := func(msg string) (*fileTally, *AccessError) {
		return nil, &AccessError{Status: http.StatusBadGateway, Code: "unavailable", Msg: msg}
	}
	zw, _ := gzip.NewWriterLevel(out, gzip.BestCompression)
	// json.Encoder writes a whole line in one Write (it builds the line first), so the checker sees each line whole, before the gzip stream
	// has it, and the line is not copied once more.
	enc := json.NewEncoder(lineChecker{w: zw, lines: f.lines})
	enc.SetEscapeHTML(false)
	put := enc.Encode
	until := f.lastExpiry
	if until.IsZero() {
		until = f.w.Spec.End.Time.Add(f.w.Spec.Retention.Duration)
	}
	header := map[string]any{
		"type": "header", "window": f.w.Name, "scope": scopeJSON(f.w.Spec.Scope), "downloaded_by": f.admin, "downloaded_at": f.now.UTC().Format(time.RFC3339),
		"case": f.caseRef, "file_id": f.fileID, "steps": len(f.ids), "retention_ends": until.UTC().Format("2006-01-02"),
		"note": "masked as stored; you must delete this copy when the retention ends: " + until.UTC().Format("2006-01-02"),
	}
	if f.session != "" {
		header["session"] = f.session
	}
	if err := put(header); err != nil {
		return nil, changedOrUnavailable(err)
	}
	t := &fileTally{subjects: map[string]bool{}}
	for _, id := range f.ids {
		var st AccessStep
		found := false
		if id != "" {
			rows, err := cc.Store.Rows(ctx, f.w.Name, []string{id}, f.now)
			if err != nil {
				return unavailable("The capture store did not answer. Nothing was shown.")
			}
			steps, err := cc.open(ctx, f.priv, f.w, rows, f.now)
			if err != nil {
				return unavailable("The stored content could not be opened. Nothing was shown.")
			}
			if len(steps) > 0 {
				st, found = steps[0], true
			}
			for _, r := range rows {
				t.subjects[r.SubjectHash] = true
			}
		}
		if !found {
			if !f.placeholders {
				return nil, accErr(http.StatusConflict, "changed", "The window changed while the file was built. Nothing was sent. Try again.")
			}
			st = AccessStep{Step: id, Parts: []AccessPart{}, Reason: "no content is stored for this step: it is outside the window or its scope, the gateway or the masking kept it out, or it is past its retention"}
		}
		applyStepDetails(f.meta, &st)
		if len(st.Parts) > 0 {
			t.items++
		}
		for _, p := range st.Parts {
			t.bytes += uint64(p.Bytes)
		}
		if t.items > f.maxItems {
			return nil, accErr(http.StatusConflict, "changed", "The window received new content while it was read. Nothing was shown. Try again.")
		}
		if t.bytes > cc.fileBytes() {
			return nil, accErr(http.StatusRequestEntityTooLarge, "too-large", "The selection grew while it was read and is now over the limit of a file. Download one session at a time instead.")
		}
		if t.firstActor == "" {
			t.firstActor = st.Actor
		}
		t.steps = append(t.steps, st.Step)
		line := map[string]any{"type": "step", "step": st.Step, "ts": st.Time, "kind": st.Kind, "actor": st.Actor, "server": st.Server, "tool": st.Tool, "model": st.Model,
			"outcome": st.Outcome, "call_id": st.CallID, "parts": st.Parts}
		if len(st.Parts) == 0 {
			line["reason"] = st.Reason
		}
		if err := put(line); err != nil {
			return nil, changedOrUnavailable(err)
		}
	}
	if err := zw.Close(); err != nil {
		return unavailable("The file could not be written. Nothing was sent.")
	}
	return t, nil
}

// lineChecker passes each line to the gzip writer once the line has passed the check of its pass.
type lineChecker struct {
	w     io.Writer
	lines *lineSums
}

func (c lineChecker) Write(p []byte) (int, error) {
	if c.lines != nil {
		if err := c.lines.check(p); err != nil {
			return 0, err
		}
	}
	return c.w.Write(p)
}

// changedOrUnavailable is the answer for a line that did not go out: a line that differs from the first pass is a window that changed.
func changedOrUnavailable(err error) *AccessError {
	if errors.Is(err, errLineChanged) {
		return accErr(http.StatusConflict, "changed", "The window changed while the file was sent. The file was cut short on purpose. Try again.")
	}
	return &AccessError{Status: http.StatusBadGateway, Code: "unavailable", Msg: "The file could not be written. Nothing was sent."}
}

// notify sends a capture event; a console without notifications has no notifier.
func (cc *CaptureConsole) notify(e notify.CaptureEvent) {
	if cc.Notify != nil {
		cc.Notify.Capture(e)
	}
}

func roles(s Session) string {
	if s.Bootstrap {
		return "admin,bootstrap"
	}
	return "admin"
}

// oneSubject names the person of the selection when it holds one: the hash from the rows, the email from the step's details.
func oneSubject(subjects map[string]bool, actor string) (hash, subject string) {
	if len(subjects) != 1 {
		return "", ""
	}
	for h := range subjects {
		hash = h
	}
	return hash, actor
}

// open decrypts the rows into steps. Rows that point to an earlier message get the text of that message.
func (cc *CaptureConsole) open(ctx context.Context, priv *ecdh.PrivateKey, w *v1.CaptureWindow, rows []CaptureRow, at time.Time) ([]AccessStep, error) {
	var refs []CaptureRef
	for _, r := range rows {
		if r.Note == capture.NoteReference {
			refs = append(refs, CaptureRef{r.SubjectHash, r.MsgHash})
		}
	}
	origin := map[CaptureRef]CaptureRow{}
	if len(refs) > 0 {
		found, err := cc.Store.References(ctx, w.Name, refs, at)
		if err != nil {
			return nil, err
		}
		for _, o := range found {
			origin[CaptureRef{o.SubjectHash, o.MsgHash}] = o
		}
	}
	byStep := map[string]*AccessStep{}
	var order []string
	for _, r := range rows {
		st := byStep[r.StepID]
		if st == nil {
			st = &AccessStep{Step: r.StepID, Parts: []AccessPart{}, CallID: r.CallID, Time: r.TS.UTC().Format(time.RFC3339Nano)}
			byStep[r.StepID] = st
			order = append(order, r.StepID)
		}
		p := AccessPart{Part: r.Part, Bytes: r.PlainBytes, Cut: r.Cut, Masked: r.Masked}
		src := r
		switch r.Note {
		case "":
		case capture.NoteReference:
			o, ok := origin[CaptureRef{r.SubjectHash, r.MsgHash}]
			if !ok {
				p.Note = "the earlier message of this prompt is past its retention"
				st.Parts = append(st.Parts, p)
				continue
			}
			src = o
		default:
			p.Note = r.Note
			st.Parts = append(st.Parts, p)
			continue
		}
		text, err := cc.openText(priv, w.Name, src)
		if err != nil {
			return nil, err
		}
		p.Text = text
		st.Parts = append(st.Parts, p)
	}
	out := make([]AccessStep, 0, len(order))
	for _, id := range order {
		st := byStep[id]
		sort.SliceStable(st.Parts, func(i, j int) bool { return partRank(st.Parts[i].Part) < partRank(st.Parts[j].Part) })
		if !slices.ContainsFunc(st.Parts, func(p AccessPart) bool { return p.Note == "" }) {
			st.Reason = "no text is stored for this step"
			if len(st.Parts) > 0 && st.Parts[0].Note != "" {
				st.Reason = "no text is stored for this step: " + st.Parts[0].Note
			}
		}
		out = append(out, *st)
	}
	return out, nil
}

// partRank orders the parts of a step as the call went: the prompt, then the answer, the tool calls, the arguments and the result.
func partRank(p string) int {
	return slices.Index([]string{capture.PartPrompt, capture.PartArguments, capture.PartToolCalls, capture.PartAnswer, capture.PartResult}, p)
}

func (cc *CaptureConsole) openText(priv *ecdh.PrivateKey, window string, r CaptureRow) (string, error) {
	msg := r.MsgHash
	if strings.Trim(msg, "0") == "" {
		msg = ""
	}
	plain, err := capture.Open(priv, capture.Where{Window: window, SubjectHash: r.SubjectHash, Step: r.StepID, Part: r.Part, Message: msg, Seq: r.Seq}, r.Sealed)
	if err != nil {
		return "", err
	}
	cc.decMu.Lock()
	defer cc.decMu.Unlock()
	if cc.dec == nil {
		if cc.dec, err = zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(captureTextMax)); err != nil {
			return "", err
		}
	}
	text, err := cc.dec.DecodeAll(plain, nil)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(text), "�"), nil
}

// stepMeta reads what the Sessions table knows about the steps (time, kind, actor, tool, outcome), by step ID. A step that the table does
// not know keeps what the capture row says.
func (cc *CaptureConsole) stepMeta(ctx context.Context, w *v1.CaptureWindow, ids []string, known []SessionStep) map[string]SessionStep {
	meta := map[string]SessionStep{}
	for _, s := range known {
		meta[s.SpanID] = s
	}
	if len(known) == 0 && cc.Steps != nil && len(ids) > 0 {
		if got, err := cc.Steps.StepsBySpan(ctx, ids, w.Spec.Start.Time.Add(-time.Minute), w.Spec.End.Time.Add(time.Hour)); err == nil {
			meta = got
		}
	}
	return meta
}

func applyStepDetails(meta map[string]SessionStep, s *AccessStep) {
	if m, ok := meta[s.Step]; ok {
		s.Time, s.Kind, s.Actor, s.Server, s.Tool, s.Model, s.Outcome = m.Time, m.Kind, cmpOrStr(m.Email, m.Actor), m.Server, m.Tool, m.Model, m.Outcome
		if m.CallID != "" {
			s.CallID = m.CallID
		}
	}
}

// addStepDetails fills the details of the steps of a view.
func (cc *CaptureConsole) addStepDetails(ctx context.Context, w *v1.CaptureWindow, steps []AccessStep, known []SessionStep) {
	ids := make([]string, 0, len(steps))
	for _, s := range steps {
		ids = append(ids, s.Step)
	}
	meta := cc.stepMeta(ctx, w, ids, known)
	for i := range steps {
		applyStepDetails(meta, &steps[i])
	}
}

func firstActor(steps []AccessStep) string {
	for _, s := range steps {
		if s.Actor != "" {
			return s.Actor
		}
	}
	return ""
}

func cmpOrStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func validSpanID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// captureFileName is ambit-capture-<window>-<session or all>.jsonl.gz. The session part is a short hash of its address: the address
// names the person (a base64 of the email), and a file name must not.
func captureFileName(window, session string) string {
	part := "all"
	if session != "" {
		sum := sha256.Sum256([]byte(session))
		part = hex.EncodeToString(sum[:4])
	}
	return "ambit-capture-" + window + "-" + part + ".jsonl.gz"
}

// scopeKind is people, groups, agents, servers or models.
func scopeKind(s v1.CaptureScope) string {
	kind, _ := scopeKindValues(s)
	return kind
}

func scopeKindValues(s v1.CaptureScope) (string, []string) {
	switch {
	case len(s.People) > 0:
		return "people", s.People
	case len(s.Groups) > 0:
		return "groups", s.Groups
	case len(s.Agents) > 0:
		return "agents", s.Agents
	case len(s.Servers) > 0:
		return "servers", s.Servers
	case len(s.Models) > 0:
		return "models", s.Models
	}
	return "", nil
}

func scopeJSON(s v1.CaptureScope) map[string]any {
	k, v := scopeKindValues(s)
	return map[string]any{"kind": k, "values": v}
}

// AccessLogRecord is the copy of a window record in otel_logs (kind capture-proof, like the proofs): who did what to which window. It holds
// no text, no subject, no case reference and no free text of the admin (a stop reason): the audit table has them.
func AccessLogRecord(a CaptureAccess) *logspb.LogRecord {
	return ProofRecord(CaptureProof{Time: a.Time, Action: a.Action, Window: a.Window, Actor: a.Actor})
}

// sendReader lets http.ServeContent send a file that is built while it is read: Read runs the build through a pipe, and Seek answers
// the size (ServeContent asks for it once, before it reads). Only reading from the start is possible.
type sendReader struct {
	pr   *io.PipeReader
	size int64
	err  error
	done chan struct{}
}

func newSendReader(send func(io.Writer) error, size int64) *sendReader {
	pr, pw := io.Pipe()
	r := &sendReader{pr: pr, size: size, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		r.err = send(pw)
		pw.CloseWithError(r.err) // nil closes with io.EOF
	}()
	return r
}

func (r *sendReader) Read(p []byte) (int, error) { return r.pr.Read(p) }

func (r *sendReader) Seek(offset int64, whence int) (int64, error) {
	switch {
	case whence == io.SeekEnd && offset == 0:
		return r.size, nil
	case whence == io.SeekStart && offset == 0:
		return 0, nil
	}
	return 0, errors.New("the file is sent from its start only")
}

// Close stops the build (the client went away) and waits for it.
func (r *sendReader) Close() error {
	r.pr.Close()
	<-r.done
	return nil
}

// Err is what the build ended with; call it after Close.
func (r *sendReader) Err() error {
	<-r.done
	return r.err
}
