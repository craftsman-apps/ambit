package oauth

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/craftsman-apps/ambit/internal/refusal"
)

// tokenHook is Hydra's oauth2.token_hook, called for every grant. It is the only thing that stops a *refresh*: the
// gateway refuses issued tokens by itself (docs/oauth.md, "Stopping a connection"). It answers 403 (Hydra then answers
// access_denied and keeps the refresh token) when the person is offboarded or the agent or grant is stopped, 503 when it
// cannot be sure (fail closed), and otherwise 200 with the person's current groups.
func (s *Server) tokenHook(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Session struct {
			Subject string         `json:"subject"`
			Extra   map[string]any `json:"extra"`
		} `json:"session"`
		Request struct {
			ClientID   string   `json:"client_id"`
			GrantTypes []string `json:"grant_types"`
		} `json:"request"`
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if json.Unmarshal(b, &in) != nil {
		mHook.WithLabelValues("bad_request").Inc()
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	agent, _ := in.Session.Extra["ambit_agent"].(string)
	grant, _ := in.Session.Extra["ambit_grant"].(string)
	email, _ := in.Session.Extra["email"].(string)
	person, _ := in.Session.Extra["ambit_person"].(string) // "" for a grant made before the claim existed
	refused := func(reason string, status int) {           // the person, the agent and the grant are in the request
		s.refuse(refusal.Event{Area: refusal.OAuthToken, Reason: reason, Actor: email, Agent: agent, Grant: grant, Client: in.Request.ClientID, Status: status})
		w.WriteHeader(status)
	}
	// Every grant of this server is made at the consent page and carries an agent, a grant and an email. A request
	// without them is not ours, or is damaged: it is refused, never allowed because nothing matched.
	if agent == "" || grant == "" || email == "" || len(in.Request.GrantTypes) == 0 {
		mHook.WithLabelValues("incomplete").Inc()
		s.log().Warn("token hook: incomplete request refused", "client_id", in.Request.ClientID)
		refused("incomplete", http.StatusForbidden)
		return
	}
	stopped, err := s.Deny.Stopped(agent, grant)
	if err != nil {
		mHook.WithLabelValues("unreadable").Inc()
		s.log().Error("token hook: cannot read the stop list: the request is refused", "err", err)
		refused("unreadable", http.StatusServiceUnavailable)
		return
	}
	off, err := s.Deny.Offboarded(email)
	if err != nil {
		mHook.WithLabelValues("unreadable").Inc()
		refused("unreadable", http.StatusServiceUnavailable)
		return
	}
	if stopped || off {
		res := "stopped"
		if off {
			res = "offboarded"
			if held, err := s.Deny.Held(email); err != nil {
				mHook.WithLabelValues("unreadable").Inc()
				refused("unreadable", http.StatusServiceUnavailable)
				return
			} else if held {
				res = "address-held" // waits for an admin's decision (an address that another account arrived with)
			}
		}
		mHook.WithLabelValues(strings.ReplaceAll(res, "-", "_")).Inc()
		s.log().Info("token hook: refused", "reason", res, "agent", agent, "grant", grant, "client_id", in.Request.ClientID)
		if res == "stopped" {
			res = "agent-stopped" // the name the gateway uses for the same cause
		}
		refused(res, http.StatusForbidden)
		return
	}
	refresh := false
	for _, g := range in.Request.GrantTypes {
		refresh = refresh || g == "refresh_token"
	}
	if refresh {
		// A grant made before the last emergency rotation of the signing keys is over: Hydra would sign a refreshed access token
		// with the key ID of the grant's first token, a key that no longer exists, and the person must connect the platform again anyway.
		rotated, err := s.Deny.RotatedAt()
		if err != nil {
			mHook.WithLabelValues("unreadable").Inc()
			s.log().Error("token hook: cannot read the time of the last key rotation: the request is refused", "err", err)
			refused("unreadable", http.StatusServiceUnavailable)
			return
		}
		// (A grant made in the second of the rotation, or any second before it, is over: the time is in whole seconds.)
		if gt, ok := GrantTime(grant); !ok || gt.After(s.now().Add(5*time.Minute)) || (!rotated.IsZero() && gt.Unix() <= rotated.Unix()) {
			mHook.WithLabelValues("grant_before_rotation").Inc()
			s.log().Info("token hook: the grant is older than the last key rotation: refused", "grant", grant)
			refused("grant-before-rotation", http.StatusForbidden)
			return
		}
		// A grant lives at most MaxGrantDays: the groups in the token are those of the sign-in, so this is how a group
		// that the person lost at the identity provider stops counting.
		if age, ok := GrantAge(grant, s.now()); !ok || (s.Cfg.MaxGrantDays > 0 && age > time.Duration(s.Cfg.MaxGrantDays)*24*time.Hour) {
			mHook.WithLabelValues("grant_too_old").Inc()
			s.log().Info("token hook: the grant is too old to be refreshed", "grant", grant)
			refused("grant-too-old", http.StatusForbidden)
			return
		}
	}
	// The agent must exist, be active and own this grant, and the owner must be current and not held: this is checked for a code
	// exchange too, not only a refresh (the cached lists can lag behind a hold committed just now).
	var scope []string // nil (no list in the token) is refused by the console; an empty consent is []
	if l, ok := in.Session.Extra["ambit_scope"].([]any); ok {
		scope = []string{}
		for _, x := range l {
			if v, ok := x.(string); ok {
				scope = append(scope, v)
			}
		}
	}
	active, err := s.Backend.Active(r.Context(), agent, grant, scope, person)
	if err != nil {
		mHook.WithLabelValues("agent_unreadable").Inc()
		s.log().Error("token hook: the agent could not be checked: the request is refused", "err", err)
		refused("agent-unreadable", http.StatusServiceUnavailable)
		return
	}
	if !active {
		mHook.WithLabelValues("agent_inactive").Inc()
		s.log().Info("token hook: the agent is not active", "agent", agent, "grant", grant)
		refused("agent-inactive", http.StatusForbidden)
		return
	}
	s.touchClient(r, in.Request.ClientID)
	if refresh {
		mHook.WithLabelValues("refreshed").Inc()
	} else {
		mHook.WithLabelValues("allowed").Inc()
	}
	w.WriteHeader(http.StatusNoContent)
}
