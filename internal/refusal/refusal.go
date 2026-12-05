// Package refusal is the record of a refused request that is not a call to a gateway: a refused OAuth sign-in, consent
// or token request (ambit-auth), a console API request refused for its role, a refused CLI device sign-in, and a refused
// key or agent creation. The console and ambit-auth both build it here, so both use one set of names in otel_logs
// (LogAttributes['ambit.kind'] = 'refusal'). A record holds the person (when known), the area and a fixed reason, never a
// key, a token, a password, a code a person typed, or the content of a request.
package refusal

import (
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/craftsman-apps/ambit/internal/otlplog"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"golang.org/x/time/rate"
)

// Kind marks these records in otel_logs (LogAttributes['ambit.kind']).
const Kind = "refusal"

// Areas: where the refusal happened.
const (
	OAuthSignIn  = "oauth-sign-in" // the sign-in at the company's identity provider, for a hosted agent (ambit-auth)
	OAuthConsent = "oauth-consent" // the consent page (ambit-auth)
	OAuthToken   = "oauth-token"   // a token or refresh that Hydra asked ambit-auth about
	OAuthLimit   = "oauth-limit"   // ambit-auth's own rate limit
	ConsoleAPI   = "console-api"   // a console API request: not signed in, or the role is not enough
	CLISignIn    = "cli-sign-in"   // `ambit key create` through the console
	KeyCreate    = "key-create"    // a key that the console would not make
	AgentCreate  = "agent-create"  // an agent, or an agent key, that the console would not make
)

// Event is one refusal.
type Event struct {
	Time   time.Time
	Area   string
	Reason string // a fixed phrase, never text from the request
	Actor  string // the person's email when known
	Role   string // the console role when the person is signed in to the console
	Route  string // console-api: the route pattern, e.g. "PUT /api/access-rules/{name}"
	Status int    // the HTTP status the caller got; 0 when none
	Agent  string // oauth-token, oauth-consent: the agent's name
	Grant  string // oauth-token: the grant ID
	Client string // oauth-*: the OAuth client ID (public)
	Source string // the caller's address, where there is no person (rate limits, device sign-in)
	// Suppressed counts refusals of the same kind that were not recorded since the last record, because they came too often.
	Suppressed int
}

// Record is the OTLP record of ev. It never sets jwt.email, so no query of gateway calls counts it.
func Record(ev Event) *logspb.LogRecord {
	attrs := []*commonpb.KeyValue{otlplog.Str("ambit.kind", Kind), otlplog.Str("ambit.refusal.area", ev.Area), otlplog.Str("ambit.refusal", ev.Reason)}
	status, suppressed := "", ""
	if ev.Status != 0 {
		status = strconv.Itoa(ev.Status)
	}
	if ev.Suppressed != 0 {
		suppressed = strconv.Itoa(ev.Suppressed)
	}
	for _, kv := range [][2]string{{"ambit.actor", ev.Actor}, {"ambit.actor.role", ev.Role}, {"ambit.refusal.route", ev.Route},
		{"ambit.refusal.status", status}, {"ambit.agent", ev.Agent}, {"ambit.grant_id", ev.Grant}, {"ambit.refusal.client", ev.Client},
		{"ambit.refusal.source", ev.Source}, {"ambit.refusal.suppressed", suppressed}} {
		if kv[1] != "" {
			attrs = append(attrs, otlplog.Str(kv[0], kv[1]))
		}
	}
	t := ev.Time
	if t.IsZero() {
		t = time.Now()
	}
	rec := otlplog.Record(t.UTC(), Kind, attrs...)
	rec.SeverityNumber, rec.SeverityText = logspb.SeverityNumber_SEVERITY_NUMBER_WARN, "WARN"
	rec.ObservedTimeUnixNano = uint64(time.Now().UnixNano())
	return rec
}

// Recorder writes the pod log line and, when Send is set, the record. The same refusal (same area, reason, person, route
// and address) is recorded at most 5 times at once and then once every 10 seconds; the ones left out are counted into the
// next record (Suppressed), so a loop of requests cannot flood the collector and the count is not lost.
type Recorder struct {
	Send func(*logspb.LogRecord) // nil: the pod log only
	Log  *slog.Logger            // nil: slog.Default()
	Now  func() time.Time        // nil: time.Now

	mu   sync.Mutex
	seen map[string]*seen
}

type seen struct {
	lim        *rate.Limiter
	suppressed int
	last       time.Time
}

const (
	maxKeys  = 4096 // distinct refusals tracked at once; more share one entry
	burst    = 5
	interval = 10 * time.Second
)

func (r *Recorder) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Refused logs and records ev. It never blocks and never fails: the answer to the caller does not depend on it.
func (r *Recorder) Refused(ev Event) {
	ev, ok := r.Admit(ev)
	if !ok {
		return
	}
	log := r.Log
	if log == nil {
		log = slog.Default()
	}
	log.Warn("refused", "area", ev.Area, "reason", ev.Reason, "person", ev.Actor, "role", ev.Role, "route", ev.Route, "status", ev.Status,
		"agent", ev.Agent, "grant", ev.Grant, "client", ev.Client, "source", ev.Source, "suppressed", ev.Suppressed)
	if r.Send != nil {
		r.Send(Record(ev))
	}
}

// Admit applies the limit to ev without writing anything: it returns ev with its time and the count of the refusals left out
// since the last one (Suppressed), and false when ev must not be recorded now. The actor is never a key: an identity provider
// could send an address that holds one, and a record must not.
func (r *Recorder) Admit(ev Event) (Event, bool) {
	now := r.now()
	ev.Time = now
	ev.Suppressed = 0
	if strings.Contains(ev.Actor, "ambit_") {
		ev.Actor = "(not shown)"
	}
	return ev, r.allow(&ev, now)
}

// allow says whether ev is recorded now, and puts the count of the ones left out since the last record into ev.
func (r *Recorder) allow(ev *Event, now time.Time) bool {
	key := ev.Area + "\x00" + ev.Reason + "\x00" + ev.Actor + "\x00" + ev.Route + "\x00" + ev.Source + "\x00" + ev.Agent + "\x00" + ev.Client
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = map[string]*seen{}
	}
	e := r.seen[key]
	if e == nil {
		if len(r.seen) >= maxKeys {
			for k, v := range r.seen { // forget what has been quiet for a while
				if now.Sub(v.last) > 10*interval {
					delete(r.seen, k)
				}
			}
		}
		if len(r.seen) >= maxKeys {
			key = "(many)" // a flood of different refusals: they share one budget
			if e = r.seen[key]; e == nil {
				e = &seen{lim: rate.NewLimiter(rate.Every(interval), burst)}
				r.seen[key] = e
			}
		} else {
			e = &seen{lim: rate.NewLimiter(rate.Every(interval), burst)}
			r.seen[key] = e
		}
	}
	e.last = now
	if !e.lim.AllowN(now, 1) {
		e.suppressed++
		return false
	}
	ev.Suppressed, e.suppressed = e.suppressed, 0
	return true
}
