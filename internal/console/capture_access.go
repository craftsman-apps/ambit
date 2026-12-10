package console

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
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
	// retention are left out (expires_at must be after now).
	Count(ctx context.Context, window string, steps []string) (CaptureCount, error)
	// Rows reads the rows of the selection (not expired), oldest first.
	Rows(ctx context.Context, window string, steps []string) ([]CaptureRow, error)
	// References reads the stored message that each reference points to (same window, subject and message hash).
	References(ctx context.Context, window string, want []CaptureRef) ([]CaptureRow, error)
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

	Now func() time.Time
	// HourItems, FileSteps and FileBytes replace the limits above (tests only); zero keeps them.
	HourItems, FileSteps int
	FileBytes            uint64

	limits itemLimits
	dec    *zstd.Decoder
	decMu  sync.Mutex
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
	Window   *v1.CaptureWindow
	Steps    []AccessStep
	Items    int
	Bytes    uint64
	File     []byte // a download: the gzip file, exactly as it is sent
	FileName string
	SHA256   string
	Earlier  []CaptureViewRef // a view: who looked at the step before
	Left     int              // items this admin may still take this hour
}

// Access does a view or a download. See the order at the top of the file.
func (cc *CaptureConsole) Access(ctx context.Context, req AccessRequest) (*AccessResult, *AccessError) {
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
	count, err := cc.Store.Count(ctx, w.Name, steps)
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
	now := cc.now()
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
	rows, err := cc.Store.Rows(ctx, w.Name, steps)
	if err != nil {
		return fail(&AccessError{Status: http.StatusBadGateway, Code: "unavailable", Msg: "The capture store did not answer. Nothing was shown."})
	}
	built, err := cc.open(ctx, priv, &w, rows)
	if err != nil {
		return fail(&AccessError{Status: http.StatusBadGateway, Code: "unavailable", Msg: "The stored content could not be opened. Nothing was shown."})
	}
	// Steps without stored content stay in a session file, with a reason; the order is the session's.
	out := built
	if req.Download && len(sessionSteps) > 0 {
		out = nil
		byStep := map[string]AccessStep{}
		for _, b := range built {
			byStep[b.Step] = b
		}
		for _, s := range sessionSteps {
			b, ok := byStep[s.SpanID]
			if !ok || s.SpanID == "" {
				b = AccessStep{Step: s.SpanID, Parts: []AccessPart{}, Reason: "no content is stored for this step: it is outside the window or its scope, the gateway or the masking kept it out, or it is past its retention"}
			}
			out = append(out, b)
		}
	}
	cc.addStepDetails(ctx, &w, out, sessionSteps)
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
	if req.Download && (len(out) > cc.fileSteps() || byteCount > cc.fileBytes()) {
		return fail(accErr(http.StatusRequestEntityTooLarge, "too-large", "The selection grew while it was read and is now over the limit of a file. Download one session at a time instead."))
	}
	rec := CaptureAccess{Time: now.UTC(), Actor: admin, Roles: roles(req.Admin), Action: "view", Window: w.Name, Case: caseRef, Address: req.Address, AuthTime: req.FreshAt,
		Items: uint32(itemCount), Bytes: byteCount, Subjects: uint32(count.Subjects)}
	for _, s := range out {
		rec.Steps = append(rec.Steps, s.Step)
	}
	rec.SubjectHash, rec.Subject = oneSubject(rows, out)
	result := &AccessResult{Window: &w, Steps: out, Items: itemCount, Bytes: byteCount}
	if !req.Download {
		if res, err := cc.Store.StepViews(ctx, w.Name, req.Step, 5); err == nil { // the earlier views; a failed read only leaves the line out
			result.Earlier = res
		}
	} else {
		rec.Action, rec.Session, rec.Downloads = "download", req.Session, 1
		fileID := randomHex(8)
		name := captureFileName(w.Name, req.Session)
		file, sum, err := buildCaptureFile(&w, out, admin, now, caseRef, fileID, count.LastExpiry, req.Session)
		if err != nil {
			return fail(&AccessError{Status: http.StatusInternalServerError, Code: "unavailable", Msg: "The file could not be built. Nothing was sent."})
		}
		rec.FileSHA256 = sum
		d, _ := json.Marshal(map[string]any{"file": name, "file_id": fileID, "scope": scopeJSON(w.Spec.Scope), "bytes_sent": len(file)})
		rec.Detail = string(d)
		result.File, result.FileName, result.SHA256 = file, name, sum
	}
	// The record first: when it cannot be written, nothing leaves.
	if err := cc.Store.InsertAccess(ctx, rec); err != nil {
		return fail(&AccessError{Status: http.StatusServiceUnavailable, Code: "record-failed", Msg: "The record of this " + rec.Action + " could not be written, so nothing was shown. Try again when the audit store answers."})
	}
	if cc.Emit != nil {
		cc.Emit(AccessLogRecord(rec))
	}
	ev := notify.CaptureViewed
	if req.Download {
		ev = notify.CaptureDownloaded
	}
	cc.notify(notify.CaptureEvent{Event: ev, Actor: admin, ScopeKind: scopeKind(w.Spec.Scope), Window: w.Name, Items: itemCount})
	result.Left = cc.limits.left(admin, cc.hourItems(), now)
	return result, nil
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
func oneSubject(rows []CaptureRow, steps []AccessStep) (hash, subject string) {
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r.SubjectHash] = true
		hash = r.SubjectHash
	}
	if len(seen) != 1 {
		return "", ""
	}
	for _, s := range steps {
		if s.Actor != "" {
			return hash, s.Actor
		}
	}
	return hash, ""
}

// open decrypts the rows into steps. Rows that point to an earlier message get the text of that message.
func (cc *CaptureConsole) open(ctx context.Context, priv *ecdh.PrivateKey, w *v1.CaptureWindow, rows []CaptureRow) ([]AccessStep, error) {
	var refs []CaptureRef
	for _, r := range rows {
		if r.Note == capture.NoteReference {
			refs = append(refs, CaptureRef{r.SubjectHash, r.MsgHash})
		}
	}
	origin := map[CaptureRef]CaptureRow{}
	if len(refs) > 0 {
		found, err := cc.Store.References(ctx, w.Name, refs)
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

// addStepDetails fills what the Sessions table knows about each step (time, kind, actor, tool, outcome). A step that the table does not
// know keeps what the capture row says.
func (cc *CaptureConsole) addStepDetails(ctx context.Context, w *v1.CaptureWindow, steps []AccessStep, known []SessionStep) {
	meta := map[string]SessionStep{}
	for _, s := range known {
		meta[s.SpanID] = s
	}
	if len(known) == 0 && cc.Steps != nil && len(steps) > 0 {
		ids := make([]string, 0, len(steps))
		for _, s := range steps {
			ids = append(ids, s.Step)
		}
		if got, err := cc.Steps.StepsBySpan(ctx, ids, w.Spec.Start.Time.Add(-time.Minute), w.Spec.End.Time.Add(time.Hour)); err == nil {
			meta = got
		}
	}
	for i := range steps {
		if m, ok := meta[steps[i].Step]; ok {
			s := &steps[i]
			s.Time, s.Kind, s.Actor, s.Server, s.Tool, s.Model, s.Outcome = m.Time, m.Kind, cmpOrStr(m.Email, m.Actor), m.Server, m.Tool, m.Model, m.Outcome
			if m.CallID != "" {
				s.CallID = m.CallID
			}
		}
	}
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

// buildCaptureFile makes the download: JSON lines, gzip. Line 1 is the header; each later line is one step. The text is exactly what is
// stored (masked); there is no way to ask for anything else. The gzip header holds no time and no name, so the same input gives the
// same bytes and the SHA-256 of the record is the SHA-256 of the file.
func buildCaptureFile(w *v1.CaptureWindow, steps []AccessStep, admin string, now time.Time, caseRef, fileID string, lastExpiry time.Time, session string) ([]byte, string, error) {
	until := lastExpiry
	if until.IsZero() {
		until = w.Spec.End.Time.Add(w.Spec.Retention.Duration)
	}
	var out bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&out, gzip.BestCompression) // the lines go straight into gzip: no second copy of the text
	enc := json.NewEncoder(zw)
	enc.SetEscapeHTML(false)
	header := map[string]any{
		"type": "header", "window": w.Name, "scope": scopeJSON(w.Spec.Scope), "downloaded_by": admin, "downloaded_at": now.UTC().Format(time.RFC3339),
		"case": caseRef, "file_id": fileID, "steps": len(steps), "retention_ends": until.UTC().Format("2006-01-02"),
		"note": "masked as stored; you must delete this copy when the retention ends: " + until.UTC().Format("2006-01-02"),
	}
	if session != "" {
		header["session"] = session
	}
	if err := enc.Encode(header); err != nil {
		return nil, "", err
	}
	for _, s := range steps {
		line := map[string]any{"type": "step", "step": s.Step, "ts": s.Time, "kind": s.Kind, "actor": s.Actor, "server": s.Server, "tool": s.Tool, "model": s.Model,
			"outcome": s.Outcome, "call_id": s.CallID, "parts": s.Parts}
		if len(s.Parts) == 0 {
			line["reason"] = s.Reason
		}
		if err := enc.Encode(line); err != nil {
			return nil, "", err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(out.Bytes())
	return out.Bytes(), hex.EncodeToString(sum[:]), nil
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
