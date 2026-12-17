package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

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
type ServiceAccountGuard struct {
	Review   func(context.Context, *authnv1.TokenReview) error
	Audience string
	Subjects []string
	Now      func() time.Time // tests; nil is time.Now
	// Refuse answers a refused request; nil answers with the HTTP status codes described above (the Dex proxy answers in gRPC).
	Refuse func(w http.ResponseWriter, r *http.Request, why Refusal)
}

// Refusal is the reason that the guard refuses a request.
type Refusal int

const (
	RefusedNoToken      Refusal = iota // no token, or one that cannot be a token
	RefusedBadToken                    // the API server does not accept it (unknown, expired, or made for another audience)
	RefusedOtherAccount                // accepted, but not for one of Subjects, or not bound to a pod
	RefusedCannotCheck                 // the API server could not be asked
)

func (g ServiceAccountGuard) refuse(w http.ResponseWriter, r *http.Request, why Refusal) {
	if g.Refuse != nil {
		g.Refuse(w, r, why)
		return
	}
	switch why {
	case RefusedNoToken:
		http.Error(w, "no token", http.StatusUnauthorized)
	case RefusedCannotCheck:
		http.Error(w, "cannot check the token", http.StatusServiceUnavailable)
	default:
		http.Error(w, "not allowed", http.StatusUnauthorized)
	}
}

const (
	guardKeep    = 30 * time.Second
	guardMaxKept = 64 // the callers have one token each per pod: more means something else; all are dropped
)

func (g ServiceAccountGuard) Wrap(h http.Handler) http.Handler {
	now := g.Now
	if now == nil {
		now = time.Now
	}
	var mu sync.Mutex
	kept := map[[32]byte]time.Time{} // SHA-256 of the token: until when it is accepted
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || tok == "" || len(tok) > 16<<10 {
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
		if hit {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			h.ServeHTTP(w, r)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		tr := &authnv1.TokenReview{Spec: authnv1.TokenReviewSpec{Token: tok, Audiences: []string{g.Audience}}}
		if err := g.Review(ctx, tr); err != nil {
			slog.Error("token review failed", "err", err)
			g.refuse(w, r, RefusedCannotCheck)
			return
		}
		if !tr.Status.Authenticated || !slices.Contains(tr.Status.Audiences, g.Audience) {
			g.refuse(w, r, RefusedBadToken)
			return
		}
		if !slices.Contains(g.Subjects, tr.Status.User.Username) || len(tr.Status.User.Extra[podNameExtra]) == 0 {
			g.refuse(w, r, RefusedOtherAccount)
			return
		}
		until = now().Add(guardKeep)
		if exp, ok := tokenExpiry(tok); ok && exp.Before(until) {
			until = exp
		}
		mu.Lock()
		if len(kept) >= guardMaxKept {
			clear(kept)
		}
		kept[key] = until
		mu.Unlock()
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		h.ServeHTTP(w, r)
	})
}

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
		// Not the default error log: it quotes the address, and the query holds Hydra's challenges.
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Error("hydra admin proxy", "path", r.URL.Path, "err", stripURL(err))
			http.Error(w, "Hydra did not answer", http.StatusBadGateway)
		},
	}
	return g.Wrap(rp)
}
