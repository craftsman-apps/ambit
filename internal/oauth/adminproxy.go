package oauth

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
)

// AdminAudience is the audience of the projected service account tokens that ambit-auth and the console send to Hydra's admin
// API (the proxy hydra-admin in Hydra's pods checks it).
const AdminAudience = "ambit-hydra-admin"

// podNameExtra is the user extra that the API server adds for a token bound to a pod.
const podNameExtra = "authentication.kubernetes.io/pod-name"

// ServiceAccountGuard lets a request through only with a service account token that the API server accepts (TokenReview) for
// Audience, that belongs to one of Subjects and that is bound to a pod (a projected token, not one made with `kubectl create
// token`). Anything else gets 401; when the API server cannot be asked, 503.
type ServiceAccountGuard struct {
	Review   func(context.Context, *authnv1.TokenReview) error
	Audience string
	Subjects []string
}

func (g ServiceAccountGuard) Wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || tok == "" || len(tok) > 16<<10 {
			http.Error(w, "no token", http.StatusUnauthorized)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		tr := &authnv1.TokenReview{Spec: authnv1.TokenReviewSpec{Token: tok, Audiences: []string{g.Audience}}}
		if err := g.Review(ctx, tr); err != nil {
			slog.Error("token review failed", "err", err)
			http.Error(w, "cannot check the token", http.StatusServiceUnavailable)
			return
		}
		if !tr.Status.Authenticated || !slices.Contains(g.Subjects, tr.Status.User.Username) || !slices.Contains(tr.Status.Audiences, g.Audience) ||
			len(tr.Status.User.Extra[podNameExtra]) == 0 {
			http.Error(w, "not allowed", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		h.ServeHTTP(w, r)
	})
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
