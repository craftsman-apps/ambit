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
	OAuthSignIn    = "oauth-sign-in"   // the sign-in at the company's identity provider, for a hosted agent (ambit-auth)
	OAuthConsent   = "oauth-consent"   // the consent page (ambit-auth)
	OAuthToken     = "oauth-token"     // a token or refresh that Hydra asked ambit-auth about
	OAuthLimit     = "oauth-limit"     // ambit-auth's own rate limit
	OAuthAuthorize = "oauth-authorize" // the request that starts a sign-in (/oauth2/auth), refused for its parameters
	OAuthRegister  = "oauth-register"  // a client registration that ambit-auth refused
	ConsoleSignIn  = "console-sign-in" // the console's own sign-in (/auth/callback)
	ConsoleAPI     = "console-api"     // a console API request: not signed in, or the role is not enough
	CLISignIn      = "cli-sign-in"     // `ambit key create` through the console
	KeyCreate      = "key-create"      // a key that the console would not make
	AgentCreate    = "agent-create"    // an agent, or an agent key, that the console would not make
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

// Recorder writes the pod log line and, when Send is set, the record. The same refusal is recorded at most 5 times at once and
// then once every 10 seconds; the ones left out are counted into the next record (Suppressed), so a loop of requests cannot
// flood the collector and the count is not lost. Left-out refusals also write one pod log line every 10 seconds, with the count.
//
// What "the same refusal" means: a refusal that names a person is the same when area, reason, person, route, agent and client are
// the same. A refusal without a person (nobody can make up new ones) is the same when area and reason are the same, whatever the
// address or the route: a caller cannot make new keys with new addresses, and cannot use up the budget of the people.
type Recorder struct {
	Send func(*logspb.LogRecord) // nil: the pod log only
	Log  *slog.Logger            // nil: slog.Default()
	Now  func() time.Time        // nil: time.Now

	mu     sync.Mutex
	people map[string]*seen // refusals that name a person: at most maxKeys, then one shared entry
	anon   map[string]*seen // refusals without a person: one entry for each area and reason
}

type seen struct {
	lim        *rate.Limiter
	suppressed int
	last       time.Time
	logged     time.Time // the last pod log line of this refusal, a record's or a summary
}

const (
	maxKeys  = 4096 // distinct refusals of people tracked at once; more share one entry
	burst    = 5
	interval = 10 * time.Second
)

func (r *Recorder) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Recorder) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

// Refused logs and records ev. It never blocks and never fails: the answer to the caller does not depend on it.
func (r *Recorder) Refused(ev Event) {
	ev, ok := r.Admit(ev)
	if !ok {
		return
	}
	r.log().Warn("refused", "area", ev.Area, "reason", ev.Reason, "person", ev.Actor, "role", ev.Role, "route", ev.Route, "status", ev.Status,
		"agent", ev.Agent, "grant", ev.Grant, "client", ev.Client, "source", ev.Source, "suppressed", ev.Suppressed)
	if r.Send != nil {
		r.Send(Record(ev))
	}
}

// Admit applies the limit to ev without writing a record: it returns ev with its time and the count of the refusals left out
// since the last one (Suppressed), and false when ev must not be recorded now (then it writes the sampled pod log line). The actor
// is never a key: an identity provider could send an address that holds one, and a record must not.
func (r *Recorder) Admit(ev Event) (Event, bool) {
	now := r.now()
	ev.Time = now
	ev.Suppressed = 0
	if strings.Contains(ev.Actor, "ambit_") {
		ev.Actor = "(not shown)"
	}
	ok, summary, n := r.allow(&ev, now)
	if summary {
		r.log().Warn("refused: repeats are not recorded", "area", ev.Area, "reason", ev.Reason, "person", ev.Actor, "notRecordedSinceLastRecord", n)
	}
	return ev, ok
}

// allow says whether ev is recorded now, and puts the count of the ones left out since the last record into ev. When it is not
// recorded, summary says that a pod log line is due (the first left-out refusal after a record, then at most one every interval), with n left out so far.
func (r *Recorder) allow(ev *Event, now time.Time) (ok, summary bool, n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var e *seen
	if ev.Actor == "" {
		if r.anon == nil {
			r.anon = map[string]*seen{}
		}
		key := ev.Area + "\x00" + ev.Reason
		if e = r.anon[key]; e == nil {
			e = &seen{lim: rate.NewLimiter(rate.Every(interval), burst)}
			r.anon[key] = e
		}
	} else {
		if r.people == nil {
			r.people = map[string]*seen{}
		}
		key := ev.Area + "\x00" + ev.Reason + "\x00" + ev.Actor + "\x00" + ev.Route + "\x00" + ev.Agent + "\x00" + ev.Client
		if e = r.people[key]; e == nil {
			if len(r.people) >= maxKeys {
				for k, v := range r.people { // forget what has been quiet for a while
					if now.Sub(v.last) > 10*interval {
						delete(r.people, k)
					}
				}
			}
			if len(r.people) >= maxKeys {
				key = "(many)" // a flood of different people's refusals: they share one budget
				if e = r.people[key]; e == nil {
					e = &seen{lim: rate.NewLimiter(rate.Every(interval), burst)}
					r.people[key] = e
				}
			} else {
				e = &seen{lim: rate.NewLimiter(rate.Every(interval), burst)}
				r.people[key] = e
			}
		}
	}
	e.last = now
	if !e.lim.AllowN(now, 1) {
		e.suppressed++
		if e.suppressed == 1 || now.Sub(e.logged) >= interval { // the first one after a record, then one line every interval
			e.logged = now
			return false, true, e.suppressed
		}
		return false, false, e.suppressed
	}
	ev.Suppressed, e.suppressed = e.suppressed, 0
	e.logged = now
	return true, false, 0
}
