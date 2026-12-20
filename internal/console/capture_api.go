package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
	"github.com/craftsman-apps/ambit/internal/console/notify"
	"github.com/craftsman-apps/ambit/internal/refusal"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The API of capture in the console. Every route is for admins only (approvers and viewers get 403 on all of them, so they see no lock,
// no count and no text). See capture_access.go for what a view and a download do, and capture_stepup.go for the fresh sign-in.
//
//	GET  /api/capture                                        the status line, the limits, the windows, what this admin has proved
//	GET  /api/capture/windows                                the windows
//	POST /api/capture/windows                                start a window (a fresh sign-in is needed)
//	GET  /api/capture/windows/{name}                         one window
//	POST /api/capture/windows/{name}/stop                    stop it at once
//	POST /api/capture/reach {"<kind>": ["a","b"]}            the people and calls of the last 7 days that a scope would capture
//	POST /api/capture/windows/{name}/steps/{step}/content    the text of one step: {"case": "<case reference>"} (a fresh sign-in or the grant)
//	POST /api/capture/windows/{name}/download                one session ({"case": "...", "session": "group/value/start"}) or the whole window, as .jsonl.gz
//
// The case reference and the session address are in the body of the two content calls and never in the URL, so that they do not reach access
// logs, browser history or proxy logs. A GET to these two paths is answered 405 and its query is not read.
//	POST /api/capture/password                               the bootstrap admin types its password again
//	POST /api/capture/erase                                  erase one person (a fresh sign-in is needed)

// WindowView is a window as the API shows it.
type WindowView struct {
	Name           string          `json:"name"`
	State          string          `json:"state"`
	StateWhy       string          `json:"stateWhy"` // a plain sentence: why the window is in this state
	Scope          v1.CaptureScope `json:"scope"`
	ScopeKind      string          `json:"scopeKind"`
	Start          string          `json:"start"`
	End            string          `json:"end"`
	RetentionHours float64         `json:"retentionHours"`
	Reason         string          `json:"reason"`
	StartedBy      string          `json:"startedBy"`
	StartedAt      string          `json:"startedAt"`
	StoppedBy      string          `json:"stoppedBy,omitempty"`
	StoppedAt      string          `json:"stoppedAt,omitempty"`
	Calls          int64           `json:"calls"`
	Bytes          int64           `json:"bytes"`
	People         int64           `json:"people"`
	Views          uint64          `json:"views"`
	Downloads      uint64          `json:"downloads"`
	// ContentUntil is when the last content of the window is deleted (retention after the last call that could be stored).
	ContentUntil    string `json:"contentUntil"`
	KeysDestroyedAt string `json:"keysDestroyedAt,omitempty"`
	// RowsAfterDeletion is the number of rows the proof record counted after the deletion (0); absent before the deletion.
	RowsAfterDeletion *uint64 `json:"rowsAfterDeletion,omitempty"`
	CanStop           bool    `json:"canStop"`
	// Capturing is set for a window that is Active and inside its time, when the console knows the controller's state: true when the window is
	// in the gateway's filter, false when it is not (NotCapturingWhy says why, and StateWhy starts with "Not capturing"). Nothing is
	// stored for a window that is not capturing.
	Capturing       *bool  `json:"capturing,omitempty"`
	NotCapturingWhy string `json:"notCapturingWhy,omitempty"`
	// Erased names the people of a people scope who were erased from capture: nothing of them is stored.
	Erased []ErasedNote `json:"erased,omitempty"`
}

// ErasedNote says that a person of a window's scope was erased.
type ErasedNote struct {
	Value string `json:"value"`
	At    string `json:"at,omitempty"` // empty when the record of the erasure has expired
	By    string `json:"by,omitempty"`
}

// CaptureOverview is the answer of GET /api/capture.
type CaptureOverview struct {
	Enabled  bool           `json:"enabled"`
	Settings CaptureLimits  `json:"settings"`
	Status   string         `json:"status"` // the status line
	Active   int            `json:"active"`
	Access   CaptureProof2  `json:"access"`
	Windows  []WindowView   `json:"windows"`
	Erased   []ErasedAnswer `json:"erased"`
}

// CaptureLimits are the limits the start form shows.
type CaptureLimits struct {
	RetentionHours    float64 `json:"retentionHours"`
	MaxRetentionHours float64 `json:"maxRetentionHours"`
	MaxWindowHours    float64 `json:"maxWindowHours"`
	MaxActiveWindows  int     `json:"maxActiveWindows"`
	MaxItemKB         float64 `json:"maxItemKB"` // whole for the usual values (1Ki, 256Ki, 8Mi); 1536 bytes are 1.5
	HourItems         int     `json:"hourItems"`
	GrantMinutes      int     `json:"grantMinutes"`
	FreshSeconds      int     `json:"freshSeconds"`
	FileSteps         int     `json:"fileSteps"`
	FileMB            int     `json:"fileMB"`
}

// CaptureProof2 is what this admin's session has proved.
type CaptureProof2 struct {
	// Bootstrap is true for the local admin: it types its password again instead of signing in again.
	Bootstrap  bool   `json:"bootstrap"`
	Fresh      bool   `json:"fresh"`
	FreshCode  string `json:"freshCode,omitempty"` // fresh-sign-in or password-step, when not fresh
	FreshUntil string `json:"freshUntil,omitempty"`
	GrantUntil string `json:"grantUntil,omitempty"`
	ItemsLeft  int    `json:"itemsLeft"`
}

// ErasedAnswer is one erased person, without a name: the hash is what Ambit keeps.
type ErasedAnswer struct {
	At string `json:"at,omitempty"`
	By string `json:"by,omitempty"`
	// Unfinished is true while the erasure was started and not finished (the console stopped in the middle of it): the console finishes the capture
	// part at its next start. Read-only; absent (false) for an erasure that is done.
	Unfinished bool `json:"unfinished,omitempty"`
}

func rfc(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// view builds the API form of a window.
func (cc *CaptureConsole) view(w *v1.CaptureWindow, stats map[string]CaptureWindowStats, erased map[string]ErasedPerson) WindowView {
	st := stats[w.Name]
	v := WindowView{Name: w.Name, State: w.Status.State, Scope: w.Spec.Scope, ScopeKind: scopeKind(w.Spec.Scope), Start: rfc(w.Spec.Start.Time), End: rfc(w.Spec.End.Time),
		RetentionHours: w.Spec.Retention.Hours(), Reason: w.Spec.Reason, StartedBy: w.Spec.StartedBy, StartedAt: rfc(w.CreationTimestamp.Time),
		Calls: w.Status.Captured.Calls, Bytes: w.Status.Captured.Bytes, People: w.Status.Captured.People, Views: st.Views, Downloads: st.Downloads,
		ContentUntil: rfc(expiresAt(w, 0)), CanStop: w.Status.State == v1.CaptureActive}
	if w.Status.Stopped.At != nil {
		v.StoppedAt = rfc(w.Status.Stopped.At.Time)
	}
	v.StoppedBy = w.Status.Stopped.By
	if w.Status.KeysDestroyedAt != nil {
		v.KeysDestroyedAt = rfc(w.Status.KeysDestroyedAt.Time)
	}
	if st.RowsDeleted {
		after := st.RowsAfter
		v.RowsAfterDeletion = &after
	}
	switch w.Status.State {
	case v1.CaptureActive:
		v.StateWhy = "Capturing until " + rfc(w.Spec.End.Time) + "."
	case v1.CaptureEnded:
		v.StateWhy = "Ended at its end time, " + rfc(w.Spec.End.Time) + "."
	case v1.CaptureStopped:
		by := w.Status.Stopped.By
		if by == "ambit-console" || by == "" {
			by = "Ambit"
		}
		v.StateWhy = "Stopped by " + by
		if v.StoppedAt != "" {
			v.StateWhy += " at " + v.StoppedAt
		}
		if why := w.Status.Stopped.Why; why != "" {
			v.StateWhy += ": " + why
		}
		v.StateWhy += "."
	case v1.CaptureDeleted:
		v.StateWhy = "Deleted: the key is destroyed and the rows are gone."
	}
	if k, vals := scopeKindValues(w.Spec.Scope); k == "people" && cc.Keys != nil {
		for _, p := range vals {
			if h, err := cc.Keys.SubjectHash(context.Background(), p); err == nil {
				if e, ok := erased[h]; ok {
					v.Erased = append(v.Erased, ErasedNote{Value: p, At: rfc(e.At), By: e.Actor})
				}
			}
		}
	}
	return v
}

// captureState reads what the controller published about the windows in force (capture.State); nil when no reader is set. A state that
// is not there yet (the controller has not written it) is an empty state: no window is confirmed.
func (cc *CaptureConsole) captureState(ctx context.Context) *capture.State {
	if cc.State == nil {
		return nil
	}
	st, err := cc.State(ctx)
	if err != nil {
		slog.Warn("capture: the state of the windows could not be read", "err", err)
		return &capture.State{}
	}
	return &st
}

// markCapturing says on a window that is Active and inside its time whether the gateway runs its filter. Before the start and after the
// end the window is not in force, so nothing is said.
func (cc *CaptureConsole) markCapturing(v *WindowView, w *v1.CaptureWindow, st *capture.State) {
	if st == nil || w.Status.State != v1.CaptureActive {
		return
	}
	if now := cc.now(); now.Before(w.Spec.Start.Time) || !now.Before(w.Spec.End.Time) {
		return
	}
	yes, no := true, false
	if slices.Contains(st.Capturing, w.Name) {
		v.Capturing = &yes
		return
	}
	why := st.NotCapturing[w.Name]
	if why == "" {
		why = "The gateway has not confirmed this window yet."
	}
	v.Capturing, v.NotCapturingWhy = &no, why
	v.StateWhy = "Not capturing: " + why + " This window stores no content until it is in the gateway's filter."
}

func (cc *CaptureConsole) erasedByHash(ctx context.Context) (map[string]ErasedPerson, []ErasedPerson) {
	if cc.Erased == nil {
		return nil, nil
	}
	list, err := cc.Erased(ctx)
	if err != nil {
		slog.Warn("capture: the list of erased people could not be read", "err", err)
		return nil, nil
	}
	m := make(map[string]ErasedPerson, len(list))
	for _, e := range list {
		m[e.SubjectHash] = e
	}
	return m, list
}

func (cc *CaptureConsole) views(ctx context.Context) ([]WindowView, []ErasedPerson, error) {
	ws, err := cc.Windows.Windows(ctx)
	if err != nil {
		return nil, nil, err
	}
	stats, err := cc.Store.WindowStats(ctx)
	if err != nil {
		slog.Warn("capture: views and downloads of the windows could not be read", "err", err)
		stats = nil // the list still works; the counts show 0 and the window's own status says the rest
	}
	byHash, list := cc.erasedByHash(ctx)
	st := cc.captureState(ctx)
	out := make([]WindowView, 0, len(ws))
	for i := range ws {
		v := cc.view(&ws[i], stats, byHash)
		cc.markCapturing(&v, &ws[i], st)
		out = append(out, v)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt > out[j].StartedAt })
	return out, list, nil
}

// sameOrigin refuses a request that a page of another site made (a link or a form of another site cannot read the answer, but it could use up
// the hourly limit or fill the records). A request without the header (a command-line client) is not a browser's.
func sameOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return true
	}
	return false
}

// needFresh answers 403 and returns false unless the session signed in freshly (the same rule for a start, an erasure and the first content).
func (c *Catalog) needFresh(w http.ResponseWriter, s Session, auth *Auth) (time.Time, bool) {
	at, ferr := auth.Fresh(s)
	if ferr != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": ferr.Msg, "code": ferr.Code, "stepUp": "/auth/login?stepup=1"})
		return time.Time{}, false
	}
	return at, true
}

func (c *Catalog) registerCaptureConsole(mux *http.ServeMux, auth *Auth, read func(func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc,
	allow func(string, func(http.ResponseWriter, *http.Request, Session), ...string) http.HandlerFunc) {
	cc := c.Capture
	if cc == nil {
		return
	}
	admin := func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return read(func(w http.ResponseWriter, r *http.Request, s Session) {
			if s.Role != RoleAdmin {
				writeErr(w, http.StatusForbidden, "only admins can use content capture")
				return
			}
			h(w, r, s)
		})
	}
	post := func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return allow("only admins can use content capture", h, RoleAdmin)
	}
	noStore := func(w http.ResponseWriter) { w.Header().Set("Cache-Control", "no-store") }

	mux.HandleFunc("GET /api/capture", admin(func(w http.ResponseWriter, r *http.Request, s Session) {
		noStore(w)
		views, erased, err := cc.views(r.Context())
		if err != nil {
			serverErr(w, err)
			return
		}
		set := cc.Windows.Settings
		o := CaptureOverview{Enabled: set.Enabled, Windows: views, Erased: []ErasedAnswer{}, Settings: CaptureLimits{
			RetentionHours: set.Retention.Hours(), MaxRetentionHours: set.MaxRetention.Hours(), MaxWindowHours: set.MaxWindow.Hours(), MaxActiveWindows: set.MaxActive,
			MaxItemKB: set.maxItemKB(), HourItems: cc.hourItems(), GrantMinutes: int(GrantDuration.Minutes()), FreshSeconds: int(StepUpWindow.Seconds()), FileSteps: cc.fileSteps(), FileMB: int(cc.fileBytes() >> 20)}}
		for _, e := range erased {
			o.Erased = append(o.Erased, ErasedAnswer{At: rfc(e.At), By: e.Actor, Unfinished: e.Unfinished})
		}
		var next time.Time
		notCapturing := 0
		for _, v := range views {
			if v.State == v1.CaptureActive {
				o.Active++
				if v.Capturing != nil && !*v.Capturing {
					notCapturing++
					continue
				}
				if e, err := time.Parse(time.RFC3339, v.End); err == nil && (next.IsZero() || e.Before(next)) {
					next = e
				}
			}
		}
		switch {
		case !o.Enabled:
			o.Status = "Capture is turned off. No prompt, answer or tool content is stored."
		case o.Active == 0:
			o.Status = "Off. No prompt, answer or tool content is stored."
		case o.Active == notCapturing:
			o.Status = "Off. No prompt, answer or tool content is stored: no active window is in the gateway's filter."
		default:
			on := o.Active - notCapturing
			o.Status = fmt.Sprintf("%d %s on: the first ends in %s.", on, map[bool]string{true: "window", false: "windows"}[on == 1], humanUntil(next.Sub(cc.now())))
		}
		o.Access = cc.access(auth, s)
		writeJSON(w, http.StatusOK, o)
	}))
	mux.HandleFunc("GET /api/capture/windows", admin(func(w http.ResponseWriter, r *http.Request, s Session) {
		noStore(w)
		views, _, err := cc.views(r.Context())
		if err != nil {
			serverErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"windows": views})
	}))
	mux.HandleFunc("GET /api/capture/windows/{name}", admin(func(w http.ResponseWriter, r *http.Request, s Session) {
		noStore(w)
		var cw v1.CaptureWindow
		if err := cc.Windows.Client.Get(r.Context(), client.ObjectKey{Namespace: cc.Windows.Namespace, Name: r.PathValue("name")}, &cw); err != nil {
			if client.IgnoreNotFound(err) == nil {
				writeErr(w, http.StatusNotFound, "There is no capture window with this name.")
				return
			}
			serverErr(w, err)
			return
		}
		stats, _ := cc.Store.WindowStats(r.Context())
		byHash, _ := cc.erasedByHash(r.Context())
		v := cc.view(&cw, stats, byHash)
		cc.markCapturing(&v, &cw, cc.captureState(r.Context()))
		writeJSON(w, http.StatusOK, v)
	}))
	// Reach is a POST with a JSON body so that the emails of people are not in a URL or an access log.
	mux.HandleFunc("POST /api/capture/reach", post(func(w http.ResponseWriter, r *http.Request, s Session) {
		noStore(w)
		var scope v1.CaptureScope
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&scope); err != nil {
			writeErr(w, http.StatusBadRequest, `send {"people": [...]} (or groups, agents, servers, models)`)
			return
		}
		scope.People = lowerAll(scope.People)
		if n, err := scopeSize(scope); err != nil || n > 20 {
			writeErr(w, http.StatusBadRequest, "Give one kind of scope with 1 to 20 values.")
			return
		}
		erased := cc.erasedNotes(r.Context(), scope)
		if erased == nil {
			erased = []ErasedNote{}
		}
		if cc.Steps == nil {
			writeJSON(w, http.StatusOK, map[string]any{"available": false, "days": 7, "erased": erased})
			return
		}
		_, wire, err := cc.Windows.identityAndModels(r.Context())
		if err != nil {
			wire = nil
		}
		people, calls, err := cc.Steps.Reach(r.Context(), scope, wire)
		if err != nil {
			slog.Warn("capture: reach", "err", err)
			writeJSON(w, http.StatusOK, map[string]any{"available": false, "days": 7, "erased": erased})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"available": true, "days": 7, "people": people, "calls": calls, "erased": erased})
	}))

	mux.HandleFunc("POST /api/capture/windows", post(func(w http.ResponseWriter, r *http.Request, s Session) {
		noStore(w)
		if !cc.Windows.Settings.Enabled {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "Capture is turned off. An administrator of the cluster can turn it on with capture.enabled in the Helm values.", "code": "disabled"})
			return
		}
		freshAt, ok := c.needFresh(w, s, auth)
		if !ok {
			return
		}
		var in struct {
			Scope          v1.CaptureScope `json:"scope"`
			Start          string          `json:"start"`
			End            string          `json:"end"`
			RetentionHours float64         `json:"retentionHours"`
			Reason         string          `json:"reason"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, `send {"scope": {"people": [...]}, "end": "<time>", "reason": "<case>"}`)
			return
		}
		req := StartRequest{Scope: in.Scope, Reason: in.Reason, Admin: s.Email}
		req.Scope.People = lowerAll(in.Scope.People)
		var err error
		if in.Start != "" {
			if req.Start, err = time.Parse(time.RFC3339, in.Start); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The start is a time like 2026-12-08T09:00:00Z, or empty for now.", "code": "input"})
				return
			}
		}
		if req.End, err = time.Parse(time.RFC3339, in.End); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The end is a time like 2026-12-09T09:00:00Z.", "code": "input"})
			return
		}
		if in.RetentionHours < 0 || in.RetentionHours > 24*365 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The retention is a number of hours.", "code": "input"})
			return
		}
		req.Retention = time.Duration(in.RetentionHours * float64(time.Hour))
		if msg := cc.erasedInScope(r.Context(), req.Scope); msg != "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg, "code": "input"})
			return
		}
		info := &startInfo{admin: s, address: callerAddress(r), freshAt: freshAt}
		cw, err := cc.Windows.Start(context.WithValue(r.Context(), startInfoKey{}, info), req)
		var bad *CaptureInputError
		switch {
		case errors.As(err, &bad):
			if info.recorded { // the record says a window started: a second record says it did not
				cc.recordStopFailed(context.WithoutCancel(r.Context()), info, info.window)
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": bad.Msg, "code": "input"})
			return
		case errors.Is(err, ErrCaptureStarting):
			writeCaptureStarting(w)
			return
		case err != nil:
			if info.recorded {
				cc.recordStopFailed(context.WithoutCancel(r.Context()), info, info.window)
			}
			slog.Error("capture: start", "err", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "The window could not be started: " + err.Error(), "code": "start-failed"})
			return
		}
		cc.notify(notify.CaptureEvent{Event: notify.CaptureStarted, Actor: strings.ToLower(s.Email), ScopeKind: scopeKind(cw.Spec.Scope), Window: cw.Name})
		writeJSON(w, http.StatusCreated, cc.view(cw, nil, nil))
	}))
	mux.HandleFunc("POST /api/capture/windows/{name}/stop", post(func(w http.ResponseWriter, r *http.Request, s Session) {
		noStore(w)
		name := r.PathValue("name")
		var in struct {
			Reason string `json:"reason"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) // the reason is optional
		reason := strings.TrimSpace(in.Reason)
		if len([]rune(reason)) > 200 || strings.ContainsAny(reason, "\x00\r\n") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The reason is at most 200 characters on one line.", "code": "input"})
			return
		}
		var cw v1.CaptureWindow
		if err := cc.Windows.Client.Get(r.Context(), client.ObjectKey{Namespace: cc.Windows.Namespace, Name: name}, &cw); err != nil {
			if client.IgnoreNotFound(err) == nil {
				writeErr(w, http.StatusNotFound, "There is no capture window with this name.")
				return
			}
			serverErr(w, err)
			return
		}
		admin := strings.ToLower(s.Email)
		recorded := true
		if cw.Status.State == v1.CaptureActive {
			// Stopping is always safe: a record that cannot be written does not keep the window running.
			rec := CaptureAccess{Time: cc.now().UTC(), Actor: admin, Roles: roles(s), Action: "stop", Window: name, Reason: reason, Address: callerAddress(r)}
			if err := cc.Store.InsertAccess(r.Context(), rec); err != nil {
				recorded = false
				slog.Error("capture: the record of a stop could not be written; the window is stopped anyway", "window", name, "err", err)
			} else if cc.Emit != nil {
				cc.Emit(AccessLogRecord(rec))
			}
		}
		switch err := cc.Windows.Stop(r.Context(), name, admin, reason); {
		case errors.Is(err, ErrNotActive): // a second stop: nothing changes, nothing is recorded again
		case err != nil:
			serverErr(w, err)
			return
		default:
			cc.notify(notify.CaptureEvent{Event: notify.CaptureStopped, Actor: admin, ScopeKind: scopeKind(cw.Spec.Scope), Window: name})
		}
		if err := cc.Windows.Client.Get(r.Context(), client.ObjectKey{Namespace: cc.Windows.Namespace, Name: name}, &cw); err != nil {
			serverErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"window": cc.view(&cw, nil, nil), "recorded": recorded})
	}))

	// Content is a POST with a JSON body (like reach): the case reference and the session address are not in the URL. The JSON rule of post
	// also keeps a page of another site from sending the call. The old GET form is refused, with no record, and its query is not read.
	mux.HandleFunc("POST /api/capture/windows/{name}/steps/{step}/content", post(func(w http.ResponseWriter, r *http.Request, s Session) {
		c.captureContent(w, r, s, auth, false)
	}))
	mux.HandleFunc("POST /api/capture/windows/{name}/download", post(func(w http.ResponseWriter, r *http.Request, s Session) {
		c.captureContent(w, r, s, auth, true)
	}))
	usePost := admin(func(w http.ResponseWriter, r *http.Request, s Session) {
		noStore(w)
		w.Header().Set("Allow", "POST")
		writeErr(w, http.StatusMethodNotAllowed, "Content is read with POST. Send the case reference in the body, not in the URL.")
	})
	mux.HandleFunc("GET /api/capture/windows/{name}/steps/{step}/content", usePost)
	mux.HandleFunc("GET /api/capture/windows/{name}/download", usePost)

	mux.HandleFunc("POST /api/capture/password", post(func(w http.ResponseWriter, r *http.Request, s Session) {
		passwordStep(w, r, s, auth, cc.Password)
	}))
}

// passwordStep is the answer to "the local admin types the password again" (POST /api/capture/password and /api/people/password): the
// password is checked at once, never logged or kept, and a right one makes the session fresh for the next 5 minutes.
func passwordStep(w http.ResponseWriter, r *http.Request, s Session, auth *Auth, pw *PasswordStep) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.Bootstrap || pw == nil {
		writeErr(w, http.StatusBadRequest, "Only the local admin types a password again. Other admins sign in again.")
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, `send {"password": "..."}`)
		return
	}
	ok, retry, err := pw.Verify(r.Context(), in.Password)
	in.Password = ""
	switch {
	case err != nil:
		slog.Error("capture: the password step could not check the password") // no password, and no error text that could quote it
		writeErr(w, http.StatusBadGateway, "The password could not be checked. Try again.")
	case retry > 0:
		noteRefused(r.Context(), refusal.ConsoleSignIn, "password-step-limit", "") // a try inside the lock-out is a refusal too
		w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many wrong passwords. Try again in " + humanUntil(retry) + ".", "code": "too-many"})
	case !ok:
		noteRefused(r.Context(), refusal.ConsoleSignIn, "wrong-password", "") // one refusal record for each wrong try, like the other sign-in refusals
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "The password is not right.", "code": "wrong-password"})
	default:
		auth.Sessions.SetPassword(s.ID, auth.clock())
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "freshUntil": rfc(auth.clock().Add(StepUpWindow))})
	}
}

// access says what the admin's session has proved.
func (cc *CaptureConsole) access(auth *Auth, s Session) CaptureProof2 {
	a := CaptureProof2{Bootstrap: s.Bootstrap, ItemsLeft: cc.limits.left(strings.ToLower(s.Email), cc.hourItems(), cc.now())}
	if at, ferr := auth.Fresh(s); ferr != nil {
		a.FreshCode = ferr.Code
	} else {
		a.Fresh, a.FreshUntil = true, rfc(at.Add(StepUpWindow))
	}
	if p, ok := auth.Sessions.Proof(s.ID); ok && p.Grant.After(auth.clock()) {
		a.GrantUntil = rfc(p.Grant)
	}
	return a
}

func humanUntil(d time.Duration) string {
	d = d.Round(time.Minute)
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

// erasedNotes lists the people of a people scope who were erased from capture: nothing of them is stored again.
func (cc *CaptureConsole) erasedNotes(ctx context.Context, scope v1.CaptureScope) []ErasedNote {
	if len(scope.People) == 0 || cc.Keys == nil {
		return nil
	}
	byHash, _ := cc.erasedByHash(ctx)
	var out []ErasedNote
	for _, p := range scope.People {
		h, err := cc.Keys.SubjectHash(ctx, p)
		if err != nil {
			continue
		}
		if e, ok := byHash[h]; ok {
			out = append(out, ErasedNote{Value: p, At: rfc(e.At), By: e.Actor})
		}
	}
	return out
}

// erasedInScope refuses a people scope that names a person who was erased.
func (cc *CaptureConsole) erasedInScope(ctx context.Context, scope v1.CaptureScope) string {
	for _, e := range cc.erasedNotes(ctx, scope) {
		when := "a date that is not known"
		if e.At != "" {
			when = e.At[:10]
		}
		by := e.By
		if by == "" {
			by = "an admin (not known)"
		}
		return fmt.Sprintf("%s was erased from capture on %s by %s. Erased people are never captured again.", e.Value, when, by)
	}
	return ""
}

// startInfo carries what the record of a start needs from the request to Windows.Record.
type startInfo struct {
	admin    Session
	address  string
	freshAt  time.Time
	recorded bool
	window   string // the name the record gave the window
}

type startInfoKey struct{}

// RecordStart is CaptureWindows.Record: the audit record of a start, written before the window is created.
func (cc *CaptureConsole) RecordStart(ctx context.Context, w *v1.CaptureWindow) error {
	info, _ := ctx.Value(startInfoKey{}).(*startInfo)
	if info == nil {
		return errors.New("a start needs the admin's request")
	}
	kind, values := scopeKindValues(w.Spec.Scope)
	detail, _ := json.Marshal(map[string]any{"scope": scopeJSON(w.Spec.Scope), "start": rfc(w.Spec.Start.Time), "end": rfc(w.Spec.End.Time), "retention_hours": w.Spec.Retention.Hours()})
	rec := CaptureAccess{Time: cc.now().UTC(), Actor: strings.ToLower(info.admin.Email), Roles: roles(info.admin), Action: "start", Window: w.Name, Case: w.Spec.Reason,
		Subject: kind + ": " + strings.Join(values, ", "), Address: info.address, AuthTime: info.freshAt, Detail: string(detail)}
	if err := cc.Store.InsertAccess(ctx, rec); err != nil {
		if unknownTable(err) { // the console makes the audit table a few seconds after capture is turned on (#920)
			return fmt.Errorf("%w (the audit table is not there yet; no window was started)", ErrCaptureStarting)
		}
		return fmt.Errorf("the record of the start could not be written, so no window was started: %w", err)
	}
	info.recorded, info.window = true, w.Name
	if cc.Emit != nil {
		cc.Emit(AccessLogRecord(rec))
	}
	return nil
}

// unknownTable says that ClickHouse refused a statement because a table is not there (error code 60, UNKNOWN_TABLE).
func unknownTable(err error) bool {
	var ex *clickhouse.Exception
	return errors.As(err, &ex) && ex.Code == 60
}

// recordStopFailed says in the audit table that a window whose start was recorded did not start.
func (cc *CaptureConsole) recordStopFailed(ctx context.Context, info *startInfo, window string) {
	rec := CaptureAccess{Time: cc.now().UTC(), Actor: "ambit-console", Roles: "system", Action: "stop", Window: window, Reason: "the start did not finish", Address: info.address}
	if err := cc.Store.InsertAccess(ctx, rec); err != nil {
		slog.Error("capture: the record that a start failed could not be written", "err", err)
	}
}

// captureContent is a view (one step) or a download (one session or the whole window).
func (c *Catalog) captureContent(w http.ResponseWriter, r *http.Request, s Session, auth *Auth, download bool) {
	cc := c.Capture
	// A client that reads slowly must not keep a build place for hours: the whole answer has one deadline, fixed at the start.
	total := viewAnswerTimeout
	if download {
		total = downloadAnswerTimeout
	}
	w = &slowClientWriter{ResponseWriter: w, rc: http.NewResponseController(w), end: time.Now().Add(total), now: time.Now}
	w.Header().Set("Cache-Control", "no-store")
	// The answer is text of other people and a file: nothing on it may run or be framed, whatever the browser makes of it.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; sandbox")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !sameOrigin(r) {
		writeErr(w, http.StatusForbidden, "Content is opened from the Ambit console only.")
		return
	}
	// Conditional requests would write a record and send no file (or no body): refuse them before anything is read.
	for _, h := range []string{"If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since", "If-Range"} {
		if r.Header.Get(h) != "" {
			writeErr(w, http.StatusBadRequest, "Content is read without conditions.")
			return
		}
	}
	// The case reference and the session address come in the body. The query of the URL is never read.
	var in struct {
		Case    string `json:"case"`
		Session string `json:"session"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields() // a misspelled "session" would otherwise download the whole window
	err := dec.Decode(&in)
	if err == nil { // one JSON value and nothing after it (a long tail of spaces counts against the 16 KiB too)
		var tail json.RawMessage
		if e := dec.Decode(&tail); e != io.EOF {
			err = errors.New("more than one value")
		}
	}
	if err != nil || (!download && in.Session != "") {
		msg := `Send {"case": "<case reference>"} in the body.`
		if download {
			msg = `Send {"case": "<case reference>"} in the body, and "session" for one session.`
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg, "code": "bad-request"})
		return
	}
	// The first view or download needs a fresh sign-in; it gives a grant of 15 minutes, bound to this session.
	now := auth.clock()
	proof, _ := auth.Sessions.Proof(s.ID)
	freshAt := proof.Fresh
	if s.Bootstrap {
		freshAt = proof.Password
	}
	needGrant := !proof.Grant.After(now)
	if needGrant {
		var ok bool
		if freshAt, ok = c.needFresh(w, s, auth); !ok {
			return
		}
	}
	req := AccessRequest{Download: download, Window: r.PathValue("name"), Step: r.PathValue("step"), Session: in.Session, Case: in.Case, Admin: s,
		Address: callerAddress(r), FreshAt: freshAt}
	res, aerr := cc.Access(r.Context(), req)
	if aerr != nil {
		if aerr.Status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "60")
		}
		if aerr.Code == "busy" {
			w.Header().Set("Retry-After", "5")
		}
		writeJSON(w, aerr.Status, map[string]string{"error": aerr.Msg, "code": aerr.Code})
		return
	}
	defer res.Close() // a download keeps its place for the build until the file is sent
	// The session may have ended while the record was written (a sign-out or a revocation): then nothing leaves. The record stays.
	if _, alive := auth.Sessions.Proof(s.ID); !alive {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Your session ended. Nothing was shown. Sign in again.", "code": "session-ended"})
		return
	}
	// The grant starts with the first read that was answered: a request that was refused (no case reference, no content, a limit) does not open one.
	if needGrant {
		auth.Sessions.SetGrant(s.ID, now.Add(GrantDuration))
	}
	if download {
		h := w.Header()
		h.Set("Content-Type", "application/gzip")
		h.Set("Content-Disposition", `attachment; filename="`+res.FileName+`"`)
		// The file is built while it is sent (one step in memory). ServeContent needs a reader that can say its size; the length it announces
		// is the one of the record, so a file that came out different ends the connection before it is whole.
		r.Header.Del("Range")
		body := newSendReader(res.Send, res.Size)
		http.ServeContent(noRanges{w}, r, res.FileName, time.Time{}, body)
		body.Close()
		if err := body.Err(); err != nil && !errors.Is(err, io.ErrClosedPipe) { // a closed pipe is a client that went away
			slog.Error("capture: a download did not end as its record says", "window", res.Window.Name, "err", err)
		}
		return
	}
	step := AccessStep{Step: req.Step, Parts: []AccessPart{}}
	if len(res.Steps) > 0 {
		step = res.Steps[0]
	}
	grant := time.Time{}
	if p, ok := auth.Sessions.Proof(s.ID); ok {
		grant = p.Grant
	}
	earlier := res.Earlier
	if earlier == nil {
		earlier = []CaptureViewRef{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"window": res.Window.Name, "step": step, "viewedBy": strings.ToLower(s.Email), "viewedAt": rfc(now), "case": strings.TrimSpace(req.Case),
		"recorded": true, "earlier": earlier, "itemsLeft": res.Left, "grantUntil": rfc(grant)})
}

// The time that one answer of content may take, from the start of the request: a view, and a download (64 MB of text is about 12 MB of
// gzip, which a client needs about 7 KB/s for). contentWriteTimeout is how long one write may take inside that time.
const (
	viewAnswerTimeout     = 5 * time.Minute
	downloadAnswerTimeout = 30 * time.Minute
	contentWriteTimeout   = 5 * time.Minute
)

// slowClientWriter gives every write a deadline that is never later than the end of the answer, so a client that does not read, or reads
// very slowly, ends the answer and gives back its build place.
type slowClientWriter struct {
	http.ResponseWriter
	rc  *http.ResponseController
	end time.Time
	now func() time.Time
}

func (s *slowClientWriter) Write(p []byte) (int, error) {
	d := s.now().Add(contentWriteTimeout)
	if d.After(s.end) {
		d = s.end
	}
	_ = s.rc.SetWriteDeadline(d) // a writer that has no deadline (a test recorder) answers with an error that is ignored
	return s.ResponseWriter.Write(p)
}

func (s *slowClientWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// noRanges says that the file is not sent in ranges (ServeContent announces "bytes", but a range request is answered with the whole file).
type noRanges struct{ http.ResponseWriter }

func (n noRanges) WriteHeader(code int) {
	n.Header().Set("Accept-Ranges", "none")
	n.ResponseWriter.WriteHeader(code)
}
