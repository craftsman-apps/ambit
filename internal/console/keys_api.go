package console

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/craftsman-apps/ambit/internal/identity"
	"github.com/craftsman-apps/ambit/internal/refusal"
	"golang.org/x/time/rate"
)

type keySettingsView struct {
	Enabled        bool `json:"enabled"`
	InactivityDays int  `json:"inactivityDays"`
	MaxDays        int  `json:"maxDays"`
	// LastUsedAvailable is false when the console cannot tell a key's last use (no audit trail), so a screen that
	// waits for the first request can say nothing instead of waiting for ever.
	LastUsedAvailable bool `json:"lastUsedAvailable"`
}

// adminKeySettingsView is what All keys (admins) reads: the settings of both kinds of key, which are Helm values.
type adminKeySettingsView struct {
	keySettingsView
	ServiceAccounts serviceSettingsView `json:"serviceAccounts"`
}

// KeyView is what the console shows of a key: never the key itself or its hash.
type KeyView struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Prefix   string     `json:"prefix"`
	Scope    Scope      `json:"scope"`
	Created  time.Time  `json:"created"`
	Expires  time.Time  `json:"expires"`
	Until    time.Time  `json:"until"`
	Owner    string     `json:"owner,omitempty"` // admin list only
	LastUsed *time.Time `json:"lastUsed"`        // null when unknown
	// Status is active, stops-soon (within 7 days) or stopped (past until, not yet cleaned up). StopsBecause is
	// inactivity (until comes from the owner's last sign-in, before the end date) or end-date.
	Status       string `json:"status"`
	StopsBecause string `json:"stopsBecause"`
	// Service account keys only: the admin who issued the key, and when the exposure rule lowered its end date.
	IssuedBy string     `json:"issuedBy,omitempty"`
	Exposed  *time.Time `json:"exposed,omitempty"`
	// Agent keys only: the agent, and the CIDR ranges the key is accepted from (empty: from anywhere).
	Agent        string   `json:"agent,omitempty"`
	SourceRanges []string `json:"sourceRanges,omitempty"`
	// ConsoleTest is "server/<name>" on a console test key; only the admin list holds such keys.
	ConsoleTest string `json:"consoleTest,omitempty"`
}

const stopsSoon = 7 * 24 * time.Hour

func keyStatus(k Key, now time.Time) (status, because string) {
	because = "end-date"
	if k.Until.Before(k.Ceiling) {
		because = "inactivity"
	}
	switch {
	case !k.Until.After(now):
		return "stopped", because
	case k.Until.Sub(now) <= stopsSoon:
		return "stops-soon", because
	}
	return "active", because
}

func (c *Catalog) registerKeys(mux *http.ServeMux, auth *Auth, read func(func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc,
	allow func(string, func(http.ResponseWriter, *http.Request, Session), ...string) http.HandlerFunc) {
	if c.Keys == nil {
		return
	}
	adminRead := func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return read(func(w http.ResponseWriter, r *http.Request, s Session) {
			if s.Role != RoleAdmin {
				writeErr(w, http.StatusForbidden, "only admins can see this")
				return
			}
			h(w, r, s)
		})
	}
	mux.HandleFunc("GET /api/settings/keys", read(func(w http.ResponseWriter, r *http.Request, _ Session) {
		writeJSON(w, http.StatusOK, c.keySettings())
	}))
	mux.HandleFunc("GET /api/keys", read(c.myKeys))
	createKey := allow("", c.createKey)
	mux.HandleFunc("POST /api/keys", func(w http.ResponseWriter, r *http.Request) {
		if g, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok { // `ambit key create`: the grant of a device sign-in
			c.createKeyWithGrant(w, r, auth, g)
			return
		}
		createKey(w, r)
	})
	c.registerCLISignIn(mux, allow)
	mux.HandleFunc("DELETE /api/keys/{id}", allow("", func(w http.ResponseWriter, r *http.Request, s Session) { c.revokeKey(w, r, s, false) }))
	// The key itself is the only credential: no session wrapper, and the cookie is never read (D13).
	selfLimit := rate.NewLimiter(rate.Every(2*time.Second), 10) // 30 a minute after a burst of 10, per console process
	mux.HandleFunc("DELETE /api/keys/self", func(w http.ResponseWriter, r *http.Request) { c.revokeSelf(w, r, selfLimit) })
	mux.HandleFunc("GET /api/admin/keys", adminRead(c.allKeys))
	mux.HandleFunc("DELETE /api/admin/keys/{id}", allow("only admins can revoke other people's keys",
		func(w http.ResponseWriter, r *http.Request, s Session) { c.revokeKey(w, r, s, true) }, RoleAdmin))
	c.registerServiceAccounts(mux, adminRead, allow)
	c.registerAgents(mux, read, allow)
	c.registerOAuth(mux, adminRead, allow)
	mux.HandleFunc("GET /api/admin/key-events", adminRead(func(w http.ResponseWriter, r *http.Request, _ Session) {
		ev, err := c.Keys.Events(r.Context())
		if err != nil {
			keyErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"events": ev})
	}))
	if os.Getenv("AMBIT_TEST_HOOKS") == "true" { // test clusters only (chart: console.testHooks)
		mux.HandleFunc("POST /api/test/keys/{id}/expire", allow("only admins can use test hooks", c.expireKey, RoleAdmin))
		mux.HandleFunc("POST /api/test/keys/reset-limits", allow("only admins can use test hooks", func(w http.ResponseWriter, _ *http.Request, _ Session) {
			c.Keys.ResetLimitsForTest()
			w.WriteHeader(http.StatusNoContent)
		}, RoleAdmin))
		mux.HandleFunc("POST /api/test/agents/{name}/list-only", allow("only admins can use test hooks", func(w http.ResponseWriter, r *http.Request, _ Session) {
			var in struct {
				On bool `json:"on"`
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in) != nil {
				writeErr(w, http.StatusBadRequest, `send {"on": true|false}`)
				return
			}
			if err := c.Keys.TestListOnly(r.Context(), r.PathValue("name"), in.On); err != nil {
				keyErr(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}, RoleAdmin))
		mux.HandleFunc("POST /api/test/agents/stop-fill", allow("only admins can use test hooks", func(w http.ResponseWriter, r *http.Request, _ Session) {
			var in struct {
				N int `json:"n"`
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in) != nil || in.N < 0 || in.N > 1000 {
				writeErr(w, http.StatusBadRequest, `send {"n": 0..1000}`)
				return
			}
			if err := c.Keys.TestFillStopList(r.Context(), in.N); err != nil {
				keyErr(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}, RoleAdmin))
		mux.HandleFunc("POST /api/test/keys/repair", allow("only admins can use test hooks", func(w http.ResponseWriter, r *http.Request, _ Session) {
			if _, err := c.Keys.Repair(r.Context()); err != nil {
				keyErr(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}, RoleAdmin))
		// Ends the 30-day adoption window now and runs the repair once (M4 retires legacy objects; O3/UP1 use it).
		mux.HandleFunc("POST /api/test/people/window-end", allow("only admins can use test hooks", func(w http.ResponseWriter, r *http.Request, _ Session) {
			if err := c.Keys.EndPersonMigration(r.Context()); err != nil {
				keyErr(w, err)
				return
			}
			if _, err := c.Keys.Repair(r.Context()); err != nil {
				keyErr(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}, RoleAdmin))
	}
}

func (c *Catalog) keySettings() keySettingsView {
	s := c.Keys.Settings
	return keySettingsView{Enabled: s.Enabled, InactivityDays: s.InactivityDays, MaxDays: s.MaxDays, LastUsedAvailable: c.lastUsedFunc() != nil}
}

// keyErr maps the key service's errors to HTTP answers.
func keyErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrBadInput):
		writeInputErr(w, err)
	case errors.Is(err, ErrSignInAgain):
		writeErr(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, ErrKeysOff):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "reason": "keys-off"}) // the CLI words its next step by the reason
	case errors.Is(err, ErrDeviceSignInOff):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "reason": "device-sign-in-off"})
	case errors.Is(err, ErrServicesOff), errors.Is(err, ErrNameTaken), errors.Is(err, ErrAgentsOff),
		errors.Is(err, ErrAgentLimit), errors.Is(err, ErrAgentNotActive):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrStartTooSoon):
		w.Header().Set("Retry-After", "30")
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrNotStopped):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrNoAgent):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrNotAllowed):
		writeErr(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrKeysBehind):
		w.Header().Set("Retry-After", "5")
		writeErr(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, ErrNoAccount):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrTooManyAccounts), errors.Is(err, ErrTooManyAccountKeys), errors.Is(err, ErrTooManyAgentKeys):
		writeErr(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, ErrDeleteIncomplete):
		w.Header().Set("Retry-After", "15")
		writeErr(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, ErrOffboarded):
		writeErr(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrTooMany), errors.Is(err, ErrTooFast), errors.Is(err, ErrTestTooFast), errors.Is(err, ErrTestBusy), errors.Is(err, ErrTestInstallationBusy):
		w.Header().Set("Retry-After", "60")
		writeErr(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, ErrGatewayNotReady):
		w.Header().Set("Retry-After", "30")
		writeErr(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, ErrNotLeader):
		w.Header().Set("Retry-After", "15")
		writeErr(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	default:
		serverErr(w, err)
	}
}

// views turns keys into KeyViews, adding each key's last use (when lastUsed is set) when the audit can tell. A
// failed lookup is logged and leaves lastUsed null: the list is still useful.
func (c *Catalog) views(ctx context.Context, keys []Key, withOwner, lastUsed bool) []KeyView {
	last := map[string]time.Time{}
	if lookup := c.lastUsedFunc(); lookup != nil && lastUsed && len(keys) > 0 {
		ids := make([]string, len(keys))
		from := keys[0].Created
		for i, k := range keys {
			ids[i] = k.ID
			if k.Created.Before(from) {
				from = k.Created
			}
		}
		var err error
		if last, err = lookup(ctx, ids, from); err != nil {
			slog.Warn("last use of keys unknown", "err", err)
		}
	}
	out := make([]KeyView, 0, len(keys))
	now := c.Keys.now()
	for _, k := range keys {
		v := KeyView{ID: k.ID, Name: k.Name, Prefix: k.Prefix, Scope: k.Scope, Created: k.Created, Expires: k.Expires, Until: k.Until, IssuedBy: k.IssuedBy}
		if !k.Exposed.IsZero() {
			v.Exposed = &k.Exposed
		}
		if k.Agent != nil {
			v.Agent, v.SourceRanges = k.Agent.Name, k.Agent.SourceRanges
		}
		if k.Test != nil {
			v.ConsoleTest = k.Test.Object
		}
		v.Status, v.StopsBecause = keyStatus(k, now)
		if withOwner {
			v.Owner = k.Email
		}
		if t, ok := last[k.ID]; ok {
			v.LastUsed = &t
		}
		out = append(out, v)
	}
	return out
}

func (c *Catalog) lastUsedFunc() func(context.Context, []string, time.Time) (map[string]time.Time, error) {
	if c.LastUsed != nil {
		return c.LastUsed
	}
	if c.Audit != nil {
		return c.Audit.KeysLastUsed
	}
	return nil
}

func (c *Catalog) myKeys(w http.ResponseWriter, r *http.Request, s Session) {
	keys, err := c.Keys.ListFor(r.Context(), s)
	if err != nil {
		keyErr(w, err)
		return
	}
	// ?lastUsed=false (the banner on every page) skips the audit query. urls: the key's page shows the setup steps
	// again, with a placeholder where the key goes; the key itself is never sent again.
	lastUsed := r.URL.Query().Get("lastUsed") != "false"
	writeJSON(w, http.StatusOK, map[string]any{"settings": c.keySettings(), "keys": c.views(r.Context(), keys, false, lastUsed),
		"urls": map[string]string{"llm": c.LLMURL, "mcp": c.MCPURL}})
}

func (c *Catalog) allKeys(w http.ResponseWriter, r *http.Request, _ Session) {
	keys, err := c.Keys.ListAll(r.Context())
	if err != nil {
		keyErr(w, err)
		return
	}
	// ?lastUsed=false (the menu and the Overview, which read only the status) skips the audit query, as for /api/keys.
	lastUsed := r.URL.Query().Get("lastUsed") != "false"
	writeJSON(w, http.StatusOK, map[string]any{"settings": adminKeySettingsView{c.keySettings(), c.serviceSettings()}, "keys": c.views(r.Context(), keys, true, lastUsed)})
}

func (c *Catalog) createKey(w http.ResponseWriter, r *http.Request, s Session) {
	in, ok := decodeKeyRequest(w, r)
	if !ok {
		return
	}
	c.createdKey(w, r, s, in)
}

// decodeKeyRequest reads {name, scope, days}.
func decodeKeyRequest(w http.ResponseWriter, r *http.Request) (cliKeyRequest, bool) {
	var in cliKeyRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "send {name, scope, days} as JSON")
		return in, false
	}
	return in, true
}

func (c *Catalog) createdKey(w http.ResponseWriter, r *http.Request, s Session, in cliKeyRequest) {
	plain, k, err := c.Keys.Create(r.Context(), s, in.Name, in.Scope, in.Days)
	if err != nil {
		noteCreateRefusal(r.Context(), refusal.KeyCreate, err)
		keyErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store") // the answer holds the key, shown once
	writeJSON(w, http.StatusCreated, map[string]any{"key": plain, "view": c.views(r.Context(), []Key{k}, false, false)[0],
		"urls": map[string]string{"llm": c.LLMURL, "mcp": c.MCPURL}})
}

// createKeyWithGrant is POST /api/keys for the CLI: the bearer is the grant of a device sign-in, which works once, only
// here, and only for the key the person approved. The session cookie is not read. A grant that is unknown, used or
// expired, or of a person whose session ended since (sign-out, offboarding), is "sign-in expired".
func (c *Catalog) createKeyWithGrant(w http.ResponseWriter, r *http.Request, auth *Auth, grant string) {
	w.Header().Set("Cache-Control", "no-store")
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeErr(w, http.StatusUnsupportedMediaType, "send application/json")
		return
	}
	in, ok := decodeKeyRequest(w, r)
	if !ok {
		return
	}
	if c.Keys.Settings.DeviceSignInOff { // before the grant is used: with the switch off a grant makes no key
		noteCreateRefusal(r.Context(), refusal.CLISignIn, ErrDeviceSignInOff)
		keyErr(w, ErrDeviceSignInOff)
		return
	}
	noteActor(r.Context(), "", "") // the person is the grant's; a session cookie sent along is not read
	s, want, via, ok := c.cliSignIn().Consume(grant)
	noteActor(r.Context(), s.Email, s.Role) // empty when the grant is unknown
	sessionOK := func() bool { return auth.Sessions.Valid(s.ID) && time.Now().Unix() <= s.Exp }
	// The second sessionOK rechecks membership and expiry after the offboarding check, which may refresh the list.
	if !ok || !sessionOK() || identity.IsService(s.Email) || !auth.SessionAllowed(r.Context(), s) || !sessionOK() {
		noteRefused(r.Context(), refusal.CLISignIn, "grant-expired", "")
		writeErr(w, http.StatusUnauthorized, errCLIExpired)
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in != want {
		noteRefused(r.Context(), refusal.CLISignIn, "different-key", "")
		writeErr(w, http.StatusForbidden, "this sign-in approved a different key; run the command again")
		return
	}
	// The history of the new key links it to the request, and so to the address that started it.
	c.createdKey(w, r.WithContext(withCreateDetail(r.Context(), via.detail())), s, in)
}

func (c *Catalog) revokeKey(w http.ResponseWriter, r *http.Request, s Session, admin bool) {
	if err := c.Keys.Revoke(r.Context(), s, r.PathValue("id"), admin); err != nil {
		keyErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// expireKey is the acceptance-test hook: it moves a key's until to the given time.
func (c *Catalog) expireKey(w http.ResponseWriter, r *http.Request, _ Session) {
	var in struct {
		Until string `json:"until"`
	}
	until, err := time.Parse(time.RFC3339, "")
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) == nil {
		until, err = time.Parse(time.RFC3339, in.Until)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, `send {"until":"<RFC3339 time>"}`)
		return
	}
	if err := c.Keys.ExpireForTest(r.Context(), r.PathValue("id"), until); err != nil {
		keyErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var bearerKey = regexp.MustCompile(`^ambit_[0-9A-Za-z]{43}$`)

// revokeSelf is DELETE /api/keys/self: `ambit disconnect --revoke` sends the key as a bearer token, and that key
// is deleted. Malformed and unknown keys get the same answer.
func (c *Catalog) revokeSelf(w http.ResponseWriter, r *http.Request, limit *rate.Limiter) {
	w.Header().Set("Cache-Control", "no-store")
	if !limit.Allow() {
		w.Header().Set("Retry-After", "60")
		writeErr(w, http.StatusTooManyRequests, "too many requests; try again in a minute")
		return
	}
	const refused = "send your Ambit key as a bearer token"
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !bearerKey.MatchString(key) {
		writeErr(w, http.StatusUnauthorized, refused)
		return
	}
	if err := c.Keys.RevokeSelf(r.Context(), key); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErr(w, http.StatusUnauthorized, refused)
			return
		}
		keyErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
