package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"
	authnv1 "k8s.io/api/authentication/v1"
)

// AdminAudience is the audience of the projected service account tokens that ambit-auth and the console send to Hydra's admin
// API (the proxy hydra-admin in Hydra's pods checks it).
const AdminAudience = "ambit-hydra-admin"

// podNameExtra is the user extra that the API server adds for a token bound to a pod.
const podNameExtra = "authentication.kubernetes.io/pod-name"

// ServiceAccountGuard lets a request through only with a service account token that the API server accepts (TokenReview) for
// Audience, that belongs to one of Subjects and that the API server reports as bound to a pod (the user extra
// authentication.kubernetes.io/pod-name: a projected token of a pod, or a token requested for a pod with
// `kubectl create token --bound-object-kind Pod`; a token bound to no pod is refused). Anything else gets 401; when the API
// server cannot be asked, 503.
//
// An accepted token is kept for guardKeep (at most until the token expires), keyed by its SHA-256: the callers send the same
// token on every admin call, and a TokenReview for each would let a burst of calls use up the client's rate limit. A refusal or
// an error is never kept. So a token stays accepted for up to guardKeep after its pod is deleted.
//
// A refusal is logged with its reason, the audience the guard expects, the number of refusals of that reason left out since the
// last line (at most one line for each reason in guardLogEvery) and the API server's text when it gives one; the token is replaced
// in that text before it is cut, and never logged otherwise.
//
// Calls with the same new token at the same moment share one TokenReview (singleflight). A review of a token that is not kept costs
// the API server a call, so each source address has its own limit on them (guardReviewRate): a caller that sends many invalid tokens
// is refused with 429 (RefusedBusy) at once, instead of using up the budget of the client that the real callers share. A kept token
// never reaches the review or this limit.
type ServiceAccountGuard struct {
	Review   func(context.Context, *authnv1.TokenReview) error
	Audience string
	Subjects []string
	Now      func() time.Time // tests; nil is time.Now
	// Refuse answers a refused request; nil answers with the HTTP status codes described above (the Dex proxy answers in gRPC).
	Refuse func(w http.ResponseWriter, r *http.Request, why Refusal)
	log    *slog.Logger // tests; nil is slog.Default()
}

// Refusal is the reason that the guard refuses a request.
type Refusal int

const (
	RefusedNoToken      Refusal = iota // no token, or one that cannot be a token
	RefusedBadToken                    // the API server does not accept it (unknown, expired, or made for another audience)
	RefusedOtherAccount                // accepted, but not for one of Subjects, or not bound to a pod
	RefusedCannotCheck                 // the API server could not be asked
	RefusedBusy                        // too many reviews of new tokens from this source address
)

func (g ServiceAccountGuard) refuse(w http.ResponseWriter, r *http.Request, why Refusal) {
	if g.Refuse != nil {
		g.Refuse(w, r, why)
		return
	}
	// A refused caller must connect again: it does not keep one of the proxy's places while it sends nothing (until the idle timeout).
	w.Header().Set("Connection", "close")
	switch why {
	case RefusedNoToken:
		http.Error(w, "no token", http.StatusUnauthorized)
	case RefusedCannotCheck:
		http.Error(w, "cannot check the token", http.StatusServiceUnavailable)
	case RefusedBusy:
		w.Header().Set("Retry-After", "1")
		http.Error(w, "too many requests", http.StatusTooManyRequests)
	default:
		http.Error(w, "not allowed", http.StatusUnauthorized)
	}
}

const (
	guardKeep    = 30 * time.Second
	guardMaxKept = 64 // the callers have one token each per pod: more means something else; all are dropped
	// Reviews of tokens that are not kept, for each source address: a real caller needs one for each new token (a pod start, a
	// rotation by the kubelet), many calls with one token make one review. A fixed value (no Helm value) with room for a restart.
	guardReviewRate    = 5   // a second
	guardReviewBurst   = 10  // at once
	guardMaxSources    = 256 // source addresses tracked; more means something else: all are dropped (they start with a full burst)
	guardReviewTimeout = 10 * time.Second
	// At most one log line for each reason in this time, however often a caller repeats its refused call; the next line says how
	// many refusals of that reason were left out since the last one.
	guardLogEvery    = 10 * time.Second
	guardLogErrorMax = 200 // characters of the API server's text logged as an error value
)

// The reasons a refusal is logged with. The token and nothing of it is ever logged; the API server's text (Status.Error, or the
// error of the review call) is cut to guardLogErrorMax characters and written as a value.
const (
	reasonNoToken          = "no token"
	reasonNotAuthenticated = "not authenticated"
	reasonWrongAudience    = "wrong audience"
	reasonOtherAccount     = "other account"
	reasonNoPod            = "no pod"
	reasonCannotCheck      = "cannot check"
	reasonBusy             = "busy"
)

// guardRefusal is both the answer to a caller (why) and what its log line says (reason, detail).
type guardRefusal struct {
	why    Refusal
	reason string
	detail string
}

// cutReviewError keeps the first guardLogErrorMax characters of text from the API server.
func cutReviewError(text string) string {
	if utf8.RuneCountInString(text) <= guardLogErrorMax {
		return text
	}
	return string([]rune(text)[:guardLogErrorMax])
}

// redactToken replaces the caller's token in text from the API server, before the text is cut.
func redactToken(text, tok string) string {
	if tok == "" {
		return text
	}
	return strings.ReplaceAll(text, tok, "[token]")
}

// reasonLog is the log state of one refusal reason.
type reasonLog struct {
	last time.Time
	left int // refusals of this reason left out since the last log line
}

// Wrap guards one handler. Wrap each handler of a server separately only when they need no common state: the kept tokens and the
// review limits are the guard's own (see Middleware).
func (g ServiceAccountGuard) Wrap(h http.Handler) http.Handler { return g.Middleware()(h) }

// Middleware makes one guard (one set of kept tokens and one set of review limits) for every handler that it wraps: the console's
// internal API has three routes, and an address must not get the review limit three times.
func (g ServiceAccountGuard) Middleware() func(http.Handler) http.Handler {
	now := g.Now
	if now == nil {
		now = time.Now
	}
	logger := g.log
	if logger == nil {
		logger = slog.Default()
	}
	var mu sync.Mutex
	kept := map[[32]byte]time.Time{}      // SHA-256 of the token: until when it is accepted
	sources := map[string]*rate.Limiter{} // reviews of new tokens, by the caller's address
	logged := map[string]*reasonLog{}     // each reason: its last log line and the refusals left out since
	var flight singleflight.Group         // one review for the calls with the same new token
	// logRefusal says why a caller was refused: one line for each reason in guardLogEvery. Repeated refusals in that time are
	// left out and counted; the next line of that reason gives the count since the last one.
	logRefusal := func(r guardRefusal) {
		t := now()
		mu.Lock()
		e := logged[r.reason]
		if e == nil {
			e = &reasonLog{}
			logged[r.reason] = e
		}
		if !e.last.IsZero() && t.Sub(e.last) < guardLogEvery {
			e.left++
			mu.Unlock()
			return
		}
		left := e.left
		e.last, e.left = t, 0
		mu.Unlock()
		attrs := []any{"reason", r.reason, "audience", g.Audience, "left_out", left}
		if d := cutReviewError(r.detail); d != "" {
			attrs = append(attrs, "error", d)
		}
		logger.Warn("service account token refused", attrs...)
	}
	allow := func(src string) bool {
		mu.Lock()
		defer mu.Unlock()
		l := sources[src]
		if l == nil {
			if len(sources) >= guardMaxSources {
				clear(sources)
			}
			l = rate.NewLimiter(rate.Limit(guardReviewRate), guardReviewBurst)
			sources[src] = l
		}
		return l.AllowN(now(), 1)
	}
	// check asks the API server about a token that is not kept, and keeps it when it is accepted. It runs once for all calls with the
	// same token that arrive together, so the context is its own: one caller that goes away must not fail the others.
	check := func(tok string, key [32]byte, src string) guardRefusal {
		// A call that missed the kept tokens but joined this flight late (after another flight kept the token) must not review it again.
		mu.Lock()
		keptUntil, hit := kept[key]
		mu.Unlock()
		if hit && now().Before(keptUntil) {
			return guardRefusal{why: accepted}
		}
		if !allow(src) {
			return guardRefusal{RefusedBusy, reasonBusy, ""}
		}
		ctx, cancel := context.WithTimeout(context.Background(), guardReviewTimeout)
		defer cancel()
		tr := &authnv1.TokenReview{Spec: authnv1.TokenReviewSpec{Token: tok, Audiences: []string{g.Audience}}}
		if err := g.Review(ctx, tr); err != nil {
			return guardRefusal{RefusedCannotCheck, reasonCannotCheck, redactToken(err.Error(), tok)}
		}
		errText := redactToken(tr.Status.Error, tok)
		if !tr.Status.Authenticated {
			return guardRefusal{RefusedBadToken, reasonNotAuthenticated, errText}
		}
		if !slices.Contains(tr.Status.Audiences, g.Audience) {
			return guardRefusal{RefusedBadToken, reasonWrongAudience, errText}
		}
		if !slices.Contains(g.Subjects, tr.Status.User.Username) {
			return guardRefusal{RefusedOtherAccount, reasonOtherAccount, errText}
		}
		if len(tr.Status.User.Extra[podNameExtra]) == 0 {
			return guardRefusal{RefusedOtherAccount, reasonNoPod, errText}
		}
		until := now().Add(guardKeep)
		if exp, ok := tokenExpiry(tok); ok && exp.Before(until) {
			until = exp
		}
		mu.Lock()
		if len(kept) >= guardMaxKept {
			clear(kept)
		}
		kept[key] = until
		mu.Unlock()
		return guardRefusal{why: accepted}
	}
	return func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || tok == "" || len(tok) > 16<<10 {
				logRefusal(guardRefusal{why: RefusedNoToken, reason: reasonNoToken})
				g.refuse(w, r, RefusedNoToken)
				return
			}
			key := sha256.Sum256([]byte(tok))
			mu.Lock()
			until, hit := kept[key]
			if hit && !now().Before(until) {
				delete(kept, key)
				hit = false
			}
			mu.Unlock()
			if !hit {
				src, _, err := net.SplitHostPort(r.RemoteAddr)
				if err != nil {
					src = r.RemoteAddr
				}
				v, _, _ := flight.Do(string(key[:]), func() (any, error) { return check(tok, key, src), nil })
				if ref := v.(guardRefusal); ref.why != accepted {
					logRefusal(ref)
					g.refuse(w, r, ref.why)
					return
				}
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			h.ServeHTTP(w, r)
		})
	}
}

// accepted is what a review answers for a token that passes (not one of the refusals).
const accepted Refusal = -1

// tokenExpiry reads the exp claim of a JWT without checking it: only to keep an accepted review no longer than the token lives
// (the API server checked the token itself).
func tokenExpiry(tok string) (time.Time, bool) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, false
	}
	var c struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(b, &c) != nil || c.Exp == 0 {
		return time.Time{}, false
	}
	return time.Unix(c.Exp, 0), true
}

// AdminProxy is the only way into Hydra's admin API from outside its pod: Hydra listens on the pod's loopback address, and this
// handler passes a request on only through the guard (ambit-auth's and the console's tokens). The token never reaches Hydra.
func AdminProxy(target *url.URL, g ServiceAccountGuard) http.Handler {
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Header.Del("Authorization")
		},
		// A Hydra that stalls ends a call after 30 seconds instead of holding its connection place (WriteTimeout of the server does not
		// end the wait for Hydra).
		Transport: &http.Transport{IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: 30 * time.Second},
		// Not the default error log: it quotes the address, and the query holds Hydra's challenges.
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Error("hydra admin proxy", "path", r.URL.Path, "err", stripURL(err))
			http.Error(w, "Hydra did not answer", http.StatusBadGateway)
		},
	}
	return g.Wrap(rp)
}
