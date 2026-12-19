package console

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/craftsman-apps/ambit/internal/oauth"
	"github.com/craftsman-apps/ambit/internal/refusal"
)

// Refused requests of the console are recorded in one place: refusals (below) wraps the console's handler, reads the status
// of every answer, and writes a record (internal/refusal) for a 401 or 403 of the API, with the person, the role and the
// route. A handler that knows more tells it through a note in the request's context: the area and the reason (a refused
// device sign-in, a refused key creation), or that the refusal is recorded already (an app request decision, a console
// test press). The record is also a line in the pod log, and goes to the collector when the console has one.

type noteKey struct{}

// refusalNote is what a handler says about the answer it gives. It is read after the handler has returned.
type refusalNote struct {
	mu     sync.Mutex
	area   string // "" means console-api
	reason string
	actor  string // the person the handler names (the grant of a device sign-in)
	role   string // the role of that person, as the grant says
	fixed  bool   // the person is the handler's, not the browser session's (a bearer grant): the session is not read
	skip   bool   // recorded already, in its own kind
}

func noteOf(ctx context.Context) *refusalNote {
	n, _ := ctx.Value(noteKey{}).(*refusalNote)
	return n
}

// noteRefused says that the answer is a refusal of area for reason, whatever its status: it is recorded as such.
func noteRefused(ctx context.Context, area, reason, actor string) {
	if n := noteOf(ctx); n != nil {
		n.mu.Lock()
		n.area, n.reason = area, reason
		if actor != "" {
			n.actor = actor
		}
		n.mu.Unlock()
	}
}

// noteActor says that the person of this answer is actor ("" when unknown) with role, not the person of the browser session: the
// request is authorized by a bearer grant, and a cookie that comes with it is not read.
func noteActor(ctx context.Context, actor, role string) {
	if n := noteOf(ctx); n != nil {
		n.mu.Lock()
		n.actor, n.role, n.fixed = actor, role, true
		n.mu.Unlock()
	}
}

// noteRecorded says that the refusal has its own record (app-approval, console-test): the wrapper writes none.
func noteRecorded(ctx context.Context) {
	if n := noteOf(ctx); n != nil {
		n.mu.Lock()
		n.skip = true
		n.mu.Unlock()
	}
}

// statusWriter remembers the status of the answer.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// FlushError lets http.ResponseController see the error of the flush through this middleware; Flush keeps the
// http.Flusher interface for callers that do not ask for the error.
func (w *statusWriter) FlushError() error {
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *statusWriter) Flush() {
	_ = w.FlushError()
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// recorder is the refusal recorder of this console: its records go to the collector the app records use.
func (c *Catalog) recorder() *refusal.Recorder {
	c.refusalOnce.Do(func() {
		if c.Refusals == nil {
			c.Refusals = &refusal.Recorder{}
			if c.AppAudit != nil {
				c.Refusals.Send = c.AppAudit.exp.Send
			}
		}
	})
	return c.Refusals
}

// refusals records the 401 and 403 answers of the console's API and the refusals its handlers note. A nil catalog is a console
// without an API (tests): nothing is recorded.
func (c *Catalog) refusals(a *Auth, next http.Handler) http.Handler {
	if c == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		note := &refusalNote{}
		r = r.WithContext(context.WithValue(r.Context(), noteKey{}, note))
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		note.mu.Lock()
		defer note.mu.Unlock()
		if note.skip {
			return
		}
		status := sw.status
		noted := note.reason != ""
		if !noted && ((status != http.StatusUnauthorized && status != http.StatusForbidden) || !strings.HasPrefix(r.URL.Path, "/api/")) {
			return
		}
		if !noted && r.Method == http.MethodGet && r.URL.Path == "/api/me" {
			return // the login page asks who is signed in; "nobody" is its normal answer
		}
		ev := refusal.Event{Area: note.area, Reason: note.reason, Actor: note.actor, Route: r.Pattern, Status: status}
		if s, ok := a.Current(r); ok && !note.fixed {
			ev.Actor, ev.Role = s.Email, s.Role
		} else if note.fixed {
			ev.Role = note.role
		}
		if ev.Area == "" {
			ev.Area = refusal.ConsoleAPI
		}
		if ev.Reason == "" {
			ev.Reason = map[bool]string{true: "not-signed-in", false: "not-allowed"}[status == http.StatusUnauthorized]
		}
		ev.Source = callerAddress(r)
		c.recorder().Refused(ev)
	})
}

// callerAddress is the address of the caller as the gateway wrote it in the oauth.ClientAddrHeader header (policy
// ambit-console-client-address replaces any value the caller sent). It is "" when there is no valid address in the header
// (the console reached without the gateway, for example with kubectl port-forward): r.RemoteAddr is the gateway's, and is not
// recorded as the caller's. A pod that reaches the console's port directly can write any address here.
func callerAddress(r *http.Request) string {
	if ip := net.ParseIP(strings.TrimSpace(r.Header.Get(oauth.ClientAddrHeader))); ip != nil {
		return ip.String()
	}
	return ""
}

// noteCreateRefusal marks the answer to a failed key or agent creation as a refusal when the key service refused it by
// policy (offboarded, limits, keys or agents off); a mistake in the input is not one.
func noteCreateRefusal(ctx context.Context, area string, err error) {
	reason := ""
	switch {
	case errors.Is(err, ErrOffboarded):
		reason = "offboarded"
	case errors.Is(err, ErrKeysOff):
		reason = "keys-off"
	case errors.Is(err, ErrDeviceSignInOff):
		reason = "device-sign-in-off"
	case errors.Is(err, ErrAgentsOff):
		reason = "agents-off"
	case errors.Is(err, ErrServicesOff):
		reason = "service-accounts-off"
	case errors.Is(err, ErrTooMany), errors.Is(err, ErrTooFast), errors.Is(err, ErrTooManyAccountKeys), errors.Is(err, ErrTooManyAgentKeys), errors.Is(err, ErrTooManyAccounts):
		reason = "key-limit"
	case errors.Is(err, ErrAgentLimit):
		reason = "agent-limit"
	case errors.Is(err, ErrAgentNotActive):
		reason = "agent-not-active"
	case errors.Is(err, ErrNotAllowed):
		reason = "not-allowed"
	case errors.Is(err, ErrSignInAgain):
		reason = "sign-in-again"
	}
	if reason != "" {
		noteRefused(ctx, area, reason, "")
	}
}
