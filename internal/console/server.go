package console

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"strings"

	"github.com/craftsman-apps/ambit/internal/identity"
	"github.com/craftsman-apps/ambit/internal/refusal"
)

// Connector is a sign-in option shown on the login page. It mirrors a Dex connector.
type Connector struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// LoginOptions tells the login page which buttons to show. It holds no secrets.
type LoginOptions struct {
	Bootstrap bool        `json:"bootstrap"`
	SSO       []Connector `json:"sso"`
	// Namespace is where the Secret ambit-initial-admin lives. Only its name is public, not its content.
	// Empty when the bootstrap admin is off.
	Namespace string `json:"namespace"`
}

// ParseConnectors reads AMBIT_SSO_CONNECTORS, a JSON list rendered by the chart.
func ParseConnectors(s string) ([]Connector, error) {
	out := []Connector{}
	if s == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil, fmt.Errorf("AMBIT_SSO_CONNECTORS is not valid JSON: %w", err)
	}
	for _, c := range out {
		if c.ID == "" {
			return nil, fmt.Errorf("AMBIT_SSO_CONNECTORS: a connector has no id")
		}
	}
	return out, nil
}

// NewServer routes the console. spa holds the built React app (index.html, assets/).
func NewServer(a *Auth, spa fs.FS, opts LoginOptions, catalog *Catalog) http.Handler {
	mux := http.NewServeMux()
	static := http.FileServerFS(spa)
	index := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFileFS(w, r, spa, "index.html")
	}

	// The Gateway routes only the Dex paths that browsers and the CLI use. The other paths under /dex/ are not Dex's here and
	// not the console's pages: 404, never the sign-in page and never an answer that looks like Dex's.
	mux.HandleFunc("/dex/", http.NotFound)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /auth/login", a.Login)
	mux.HandleFunc("GET /auth/callback", a.Callback)
	mux.HandleFunc("/auth/logout", a.Logout)
	mux.Handle("GET /assets/", static)
	mux.HandleFunc("GET /login", index)

	mux.HandleFunc("GET /api/login-options", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(opts)
	})
	if catalog != nil {
		catalog.register(mux, a)
	}
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		s, ok := a.Current(r)
		if !ok {
			http.Error(w, `{"error":"not signed in"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s)
	})
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := a.Current(r); !ok {
			http.Error(w, `{"error":"not signed in"}`, http.StatusUnauthorized)
			return
		}
		http.NotFound(w, r)
	})

	// Every other page belongs to the React app and needs a session.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
			return
		}
		// favicon.svg and other public build files. Not a session's address: it ends with a start time that has a dot.
		if strings.Contains(r.URL.Path, ".") && !hasPrefixOf(r.URL.Path, "/sessions/", "/people/", "/settings/apps/") {
			static.ServeHTTP(w, r)
			return
		}
		if _, ok := a.Current(r); !ok {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		index(w, r)
	})
	if catalog != nil {
		a.onRefused = func(r *http.Request, ev refusal.Event) { ev.Source = callerAddress(r); catalog.recorder().Refused(ev) }
		if catalog.Keys != nil {
			a.bind = catalog.Keys.BindPerson
			a.offboarded = func(ctx context.Context, email string) (bool, error) {
				list, err := readOffboardingList(ctx, catalog.Keys.Client, catalog.Keys.Namespace)
				if err != nil {
					return false, err
				}
				c, ok := identity.CanonicalEmail(email)
				return ok && list.emails[c], nil
			}
		}
	}
	return securityHeaders(catalog.refusals(a, mux), a.secure)
}

func hasPrefixOf(path string, prefixes ...string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(path, p) })
}

// securityHeaders applies to every console response. The CSP allows no inline script,
// and frame-ancestors 'none' stops other sites from framing the console (clickjacking).
func securityHeaders(next http.Handler, https bool) http.Handler {
	const csp = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; " +
		"connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer") // a key typed into an address must not reach a Referer header, even from the same origin
		if https {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}
