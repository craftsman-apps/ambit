package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/apprecord"
	"github.com/craftsman-apps/ambit/internal/controller"
	"github.com/craftsman-apps/ambit/internal/identity"
	"github.com/craftsman-apps/ambit/internal/oauth"
	"github.com/craftsman-apps/ambit/internal/presets"
	"github.com/craftsman-apps/ambit/internal/refusal"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Catalog serves models and access rules. In Direct mode admins edit rules here;
// rules managed in Git (Argo CD tracking annotation) are read-only.
type Catalog struct {
	Client    client.Client
	Namespace string
	// GitOps is set in GitOps mode: changes become pull requests instead of cluster writes.
	GitOps *GitOps
	// OwnSecrets are the names that the install's values give to Ambit's own Secrets (AMBIT_OWN_SECRETS); a server may not take a
	// value from them or from the Secrets of v1.OwnSecretRefused.
	OwnSecrets []string
	// Version is the installed Ambit version, reported by /api/config.
	Version string
	// ArgoApplication (namespace/name) is the Argo CD Application that syncs the repository; the change
	// timeline reads its sync status. Empty skips that step.
	ArgoApplication string
	// ruleMu makes "list rules, compare, create/update/propose" one step, so two requests cannot both pass the
	// duplicate check. It is enough because the console runs one replica (console.replicas must be 1).
	ruleMu        sync.Mutex
	containsCache sync.Map // "commit...revision" pairs known to be contained
	modelOps      sync.Map // operation IDs of Add model requests still running (one console replica)
	// PublicURL and Connectors let the Connect SSO page build the callback URL and refuse IDs in use.
	PublicURL  string
	Connectors []Connector
	HTTP       *http.Client // for reaching identity providers; nil uses a 10-second client
	// Keys serves personal API keys; nil leaves the key routes out. LLMURL and MCPURL are the gateway URLs shown in
	// the setup text for each tool, which the web UI builds from them. LastUsed overrides the audit lookup of each key's last use (tests).
	Keys *KeyService
	// Erase serves POST /api/capture/erase; nil leaves the route out (capture is off).
	Erase *CaptureErase
	// Capture serves the capture windows, their content and the downloads (capture_api.go); nil leaves the routes out (no audit store).
	Capture *CaptureConsole
	// Hydra is the admin API of OAuth sign-in (docs/oauth.md); nil without it.
	Hydra *oauth.HydraAdmin
	// OAuthIssuer and OAuthResource are the issuer (https://<authHost>) and the MCP URL of the public route: what the probe tokens of a key rotation name.
	OAuthIssuer, OAuthResource string
	// OAuthGrantDays is oauth.maxGrantDays, for the person page; 0: a grant has no age limit, or sign-in for apps is off.
	OAuthGrantDays int
	// HydraPublic is Hydra's public address (for the public key list of the status call).
	HydraPublic string
	LLMURL      string
	MCPURL      string
	LastUsed    func(ctx context.Context, ids []string, from time.Time) (map[string]time.Time, error)
	// Groups remembers group names seen at sign-in for the access rule form; nil suggests only names in rules.
	Groups *GroupStore
	// Approvers remembers who signed in as an approver or admin, for the request form's warning; nil means nobody is known.
	Approvers *ApproverStore
	// Erased reads who was erased from capture: the person and App pages leave them out. It holds with capture off too.
	Erased *CaptureKeys
	// Conns serves "My connections" and the connect flow; nil when no grants namespace is configured.
	Conns *Connections
	// SCIM receives users from the identity provider and offboards deactivated ones; nil without Conns.
	SCIM *SCIM
	// People decides the addresses that are held because another account of their source signed in (people_api.go); nil leaves the routes out.
	People *People
	// CLI is the device sign-in of `ambit key create`; nil makes a new one (tests replace it to set the clock).
	CLI     *CLISignIn
	cliOnce sync.Once
	// Refusals records the 401 and 403 answers of the API and the other refusals of this console (internal/refusal). nil makes one that
	// sends to AppAudit (and logs); tests replace it.
	Refusals    *refusal.Recorder
	refusalOnce sync.Once
	// TestCalls serves the test buttons of the server page; nil switches them off (console.testCalls.enabled, keys off).
	TestCalls *TestCalls
	// Audit searches the gateway's access logs; nil when evidence is off.
	Audit *Audit
	// AppAudit sends MCP app requests, decisions and refused attempts to the collector; nil when evidence is off.
	AppAudit *AppRecorder
	// Evidence serves Settings → Evidence (ZIP exports for an auditor); nil when evidence.exports.enabled is false.
	Evidence *EvidenceExports
	// Budgets shows today's use of each Budget; nil when limits are off.
	Budgets *Budgets
	// Dependencies reports what Ambit relies on and whether it answers; nil hides the page.
	Dependencies *Dependencies
	// Prices suggests model prices (LiteLLM's list); nil offers no suggestions.
	Prices *PriceSource
	// Tools reads per-user servers' tools with one consenting admin's grant; nil without Conns.
	Tools *ToolReader
	// Presets is the app preset catalog (presets.All, plus the test presets when enabled).
	Presets []presets.Preset
	// AccessMode is the --access-mode value of this install ("enforce" or "audit"); /api/config uses it only
	// until the controller has published ambit-access-mode.
	AccessMode string
	// erasureCache keeps the pubkeys ConfigMap's salt and marks for the own-budget route for about 30 seconds.
	erasureCache erasureCache
}

// Config tells the console UI how changes are applied.
type Config struct {
	Mode       string `json:"mode"` // "direct" or "gitops"
	Namespace  string `json:"namespace"`
	Repository string `json:"repository,omitempty"`
	Branch     string `json:"branch,omitempty"`
	// AccessMode is "enforce" or "audit" as the controller published it; the Since times are RFC 3339. Pending is
	// a change that agentgateway has not applied yet, shown to admins only.
	AccessMode   string       `json:"accessMode"`
	ModeSince    string       `json:"modeSince,omitempty"`
	RulesVersion string       `json:"rulesVersion,omitempty"`
	RulesSince   string       `json:"rulesSince,omitempty"`
	Pending      *PendingMode `json:"pending,omitempty"`
	// Version is the installed Ambit version (the chart's appVersion); the Help menu shows it and links its release notes.
	Version string `json:"version,omitempty"`
	// TestCalls says that the test buttons work: the console can call the gateway and keys are on.
	TestCalls bool `json:"testCalls,omitempty"`
	// TestModels says that the model page's "Send test call" works too: the install has an LLM address for the console.
	TestModels bool `json:"testModels,omitempty"`
}

// PendingMode is the controller's "pending" entry of ambit-access-mode.
type PendingMode struct {
	Mode         string `json:"mode"`
	RulesVersion string `json:"rulesVersion"`
	Step         string `json:"step"`
	Error        string `json:"error,omitempty"`
	// Objects are the objects agentgateway rejected (<Kind>/<name>), when Error names them.
	Objects []string `json:"objects,omitempty"`
}

// Proposed is the answer to a change in GitOps mode (HTTP 202): nothing changed yet.
type Proposed struct {
	PullRequest PullRequest `json:"pullRequest"`
}

type ModelView struct {
	Name          string   `json:"name"`
	DisplayName   string   `json:"displayName"`
	Model         string   `json:"model"`
	Provider      string   `json:"provider"`
	AllowedGroups []string `json:"allowedGroups"`
	AllowedUsers  []string `json:"allowedUsers"`
	AllSignedIn   bool     `json:"allSignedIn"`
	Ready         string   `json:"ready"`
	Message       string   `json:"message"`
	// Price in dollars per million tokens; nil when the model has none.
	Price *v1.ModelPrice `json:"price"`
	// KeySecret is the Secret of credentialsRef ("" with the gateway's cloud identity). ConsoleKey: the console created
	// it for this model, so an admin can change the key here (always false for other roles).
	KeySecret  string `json:"keySecret"`
	ConsoleKey bool   `json:"consoleKey"`
	// BaseURL is the model's base address with a user name and password hidden (#1247); admins only.
	BaseURL string `json:"baseURL,omitempty"`
	// AdditionalBaseURLs are the base addresses of its additionalEndpoints, with a user name and password hidden; admins only.
	AdditionalBaseURLs []string `json:"additionalBaseURLs,omitempty"`
}

type RuleView struct {
	Name        string            `json:"name"`
	DisplayName string            `json:"displayName"`
	Groups      []string          `json:"groups"`
	Users       []string          `json:"users"`
	AllSignedIn bool              `json:"allSignedIn"`
	Models      []string          `json:"models"`
	Servers     []v1.ServerAccess `json:"servers"`
	Ready       string            `json:"ready"`
	Reason      string            `json:"reason"`
	Message     string            `json:"message"`
	GitManaged  bool              `json:"gitManaged"`
	CreatedBy   string            `json:"createdBy"`
	// Version names the object and the generation of its spec that the view shows (objectVersion). The edit form sends it back (RuleInput.Version).
	Version string `json:"version"`
}

// Effective is the policy the gateway enforces for one model, after merging every rule.
type Effective struct {
	Model     string `json:"model"`
	ModelName string `json:"modelName"`
	CEL       string `json:"cel"`
}

// EffectiveServer is the part of the MCP policy the gateway enforces for one server.
type EffectiveServer struct {
	Server string `json:"server"`
	CEL    string `json:"cel"`
}

type RuleDetail struct {
	RuleView
	Effective        []Effective       `json:"effective"`
	EffectiveServers []EffectiveServer `json:"effectiveServers"`
}

type RuleInput struct {
	// DisplayName is any text, 1 to 100 characters. Name is the object name: made from DisplayName unless the caller
	// sends one (an API call, a script). An update keeps the display name when none is sent.
	DisplayName string   `json:"displayName"`
	Name        string   `json:"name"`
	Groups      []string `json:"groups"`
	Users       []string `json:"users"` // email addresses; lowercased and trimmed before saving
	AllSignedIn bool     `json:"allSignedIn"`
	Models      []string `json:"models"`
	// Servers replaces the rule's servers; left out (nil) keeps them, for clients that edit models only.
	Servers []v1.ServerAccess `json:"servers"`
	// Version (an update only) is the version of the rule that the form was opened on (RuleView.Version). Required: an update
	// without it is refused with 400. When the rule has changed since (its spec, or it was deleted and made again), the update is
	// refused with 409, so a form that is out of date cannot write back old values of fields the person did not touch.
	Version string `json:"version,omitempty"`
}

const (
	createdByKey = "ambitproject.dev/created-by"
	updatedByKey = "ambitproject.dev/updated-by"
)

var (
	nameRE  = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	groupRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@/-]*$`)          // same pattern as the CRD
	toolRE  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)                 // same pattern as the CRD
	userRE  = regexp.MustCompile(`^[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}$`) // same pattern as the CRD
)

func (c *Catalog) register(mux *http.ServeMux, auth *Auth) {
	read := func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			s, ok := auth.Current(r)
			if !ok {
				writeErr(w, http.StatusUnauthorized, "not signed in")
				return
			}
			h(w, r, s)
		}
	}
	// allow wraps a change: the caller must hold one of roles (any signed-in user when none are
	// given) and send JSON.
	allow := func(denied string, h func(http.ResponseWriter, *http.Request, Session), roles ...string) http.HandlerFunc {
		return read(func(w http.ResponseWriter, r *http.Request, s Session) {
			if len(roles) > 0 && !slices.Contains(roles, s.Role) {
				writeErr(w, http.StatusForbidden, denied)
				return
			}
			if r.Method != http.MethodDelete {
				// A cross-site form cannot send application/json without a CORS preflight.
				if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
					writeErr(w, http.StatusUnsupportedMediaType, "send application/json")
					return
				}
			}
			h(w, r, s)
		})
	}
	c.registerKeys(mux, auth, read, allow)
	c.registerTestCalls(mux, allow)
	c.registerCapture(mux, allow, auth)
	c.registerCaptureConsole(mux, auth, read, allow)
	c.registerPeople(mux, auth, read, allow)
	write := func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return allow("only admins can change access rules", h, RoleAdmin)
	}
	// decide lets approvers and admins decide; anyone else's attempt is refused and recorded (action is approve or deny).
	decide := func(refused string, h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return allow("", func(w http.ResponseWriter, r *http.Request, s Session) {
			if s.Role != RoleApprover && s.Role != RoleAdmin {
				c.refuseRequest(r.Context(), s, refused, r.PathValue("name"), "role "+s.Role+" may not decide on server requests")
				writeErr(w, http.StatusForbidden, "only approvers and admins can decide on server requests")
				return
			}
			h(w, r, s)
		})
	}
	mux.HandleFunc("GET /api/models", read(c.listModels))
	mux.HandleFunc("GET /api/access-rules", read(c.listRules))
	mux.HandleFunc("GET /api/access-rules/{name}", read(c.getRule))
	mux.HandleFunc("POST /api/access-rules", write(c.createRule))
	mux.HandleFunc("PUT /api/access-rules/{name}", write(c.updateRule))
	mux.HandleFunc("DELETE /api/access-rules/{name}", write(c.deleteRule))
	budget := func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return allow("only admins can change budgets", h, RoleAdmin)
	}
	mux.HandleFunc("POST /api/budgets", budget(c.createBudget))
	mux.HandleFunc("PUT /api/budgets/{name}", budget(c.updateBudget))
	mux.HandleFunc("DELETE /api/budgets/{name}", budget(c.deleteBudget))
	mux.HandleFunc("GET /api/servers", read(c.listServers))
	mux.HandleFunc("POST /api/servers/{name}/approve-tools", allow("", func(w http.ResponseWriter, r *http.Request, s Session) {
		if s.Role != RoleAdmin {
			c.refuseTools(r.Context(), s, r.PathValue("name"), "role "+s.Role+" may not approve tool definitions")
			writeErr(w, http.StatusForbidden, "only admins can change access rules")
			return
		}
		c.approveTools(w, r, s)
	}))
	mux.HandleFunc("GET /api/server-requests", read(c.listRequests))
	mux.HandleFunc("POST /api/server-requests", allow("", c.createRequest))
	mux.HandleFunc("GET /api/server-requests/approvers", read(c.listApprovers))
	mux.HandleFunc("POST /api/server-requests/{name}/withdraw", allow("", c.withdrawRequest))
	mux.HandleFunc("POST /api/servers", allow("", c.addServer))
	mux.HandleFunc("POST /api/server-requests/{name}/approve", decide(AppApproveRefused, c.approveRequest))
	mux.HandleFunc("POST /api/server-requests/{name}/deny", decide(AppDenyRefused, c.denyRequest))
	mux.HandleFunc("GET /api/me/access", read(c.myAccess))
	mux.HandleFunc("GET /api/me/budget", read(c.myBudget))
	mux.HandleFunc("GET /api/config", read(c.config))
	mux.HandleFunc("GET /api/changes", read(c.changes))
	mux.HandleFunc("GET /api/changes/{number}", read(c.change))
	mux.HandleFunc("POST /api/sso/check", allow("only admins can connect sign-in providers", c.checkSSO, RoleAdmin))
	mux.HandleFunc("POST /api/sso/connectors", allow("only admins can connect sign-in providers", c.connectSSO, RoleAdmin))
	if c.Conns != nil {
		c.Conns.register(mux, auth)
		apps := func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
			return allow("only admins can manage apps", h, RoleAdmin)
		}
		adminRead := func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
			return read(func(w http.ResponseWriter, r *http.Request, s Session) {
				if s.Role != RoleAdmin {
					writeErr(w, http.StatusForbidden, "only admins can manage apps")
					return
				}
				h(w, r, s)
			})
		}
		mux.HandleFunc("GET /api/apps", adminRead(c.listApps))
		mux.HandleFunc("GET /api/presets", adminRead(c.listPresets))
		mux.HandleFunc("GET /api/apps/unfinished", adminRead(c.unfinished))
		// Under /page so that an app named "unfinished" has a page too.
		mux.HandleFunc("GET /api/apps/{name}/page", adminRead(c.appPage))
		mux.HandleFunc("GET /api/servers/{name}/access", adminRead(c.serverAccess))
		mux.HandleFunc("POST /api/apps/from-preset", apps(c.addFromPreset))
		mux.HandleFunc("POST /api/apps/unfinished/{op}/finish", apps(c.finishUnfinished))
		mux.HandleFunc("DELETE /api/apps/unfinished/{op}", apps(c.removeUnfinished))
		mux.HandleFunc("PUT /api/apps/{name}/bind", apps(c.bindApp))
		mux.HandleFunc("POST /api/apps", apps(c.createApp))
		mux.HandleFunc("DELETE /api/apps/{name}", apps(c.deleteApp))
	}
	admin := func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return read(func(w http.ResponseWriter, r *http.Request, s Session) {
			if s.Role != RoleAdmin {
				writeErr(w, http.StatusForbidden, "only admins can see this")
				return
			}
			h(w, r, s)
		})
	}
	mux.HandleFunc("GET /api/groups", admin(c.listGroups))
	if c.Keys != nil { // the person records are kept with the personal keys
		mux.HandleFunc("GET /api/people/{id}", admin(c.personPage))
		mux.HandleFunc("POST /api/people/lookup", allow("only admins can see this", c.personLookup, RoleAdmin))
	}
	if c.Tools != nil {
		mux.HandleFunc("PUT /api/servers/{name}/tool-reader", allow("only admins can choose a tool reader", func(w http.ResponseWriter, r *http.Request, s Session) {
			if err := c.Tools.SetReader(r.Context(), s, r.PathValue("name")); err != nil {
				writeConsentErr(w, err)
				return
			}
			slog.Info("tool reader set", "server", r.PathValue("name"), "reader", s.Email)
			w.WriteHeader(http.StatusNoContent)
		}, RoleAdmin))
		mux.HandleFunc("DELETE /api/servers/{name}/tool-reader", allow("only admins can clear a tool reader", func(w http.ResponseWriter, r *http.Request, s Session) {
			if err := c.Tools.ClearReader(r.Context(), r.PathValue("name")); err != nil {
				writeConsentErr(w, err)
				return
			}
			slog.Info("tool reader cleared", "server", r.PathValue("name"), "by", s.Email)
			w.WriteHeader(http.StatusNoContent)
		}, RoleAdmin))
	}
	if c.Audit != nil {
		c.Audit.register(mux, admin)
		c.Audit.registerSteps(mux, admin)
		mux.HandleFunc("GET /api/audit/would-refuse", admin(c.wouldRefuse))
	}
	if c.Evidence != nil {
		c.registerEvidence(mux, admin)
	}
	if c.Budgets != nil {
		c.Budgets.register(mux, admin)
	}
	if c.Dependencies != nil {
		c.Dependencies.register(mux, admin)
	}
	mux.HandleFunc("GET /api/models/{name}/price", admin(c.modelPrice))
	mux.HandleFunc("PUT /api/models/{name}/price", allow("only admins can change prices", c.setModelPrice, RoleAdmin))
	modelAdmin := func(h func(http.ResponseWriter, *http.Request, Session)) http.HandlerFunc {
		return allow("only admins can add models", h, RoleAdmin)
	}
	mux.HandleFunc("POST /api/models", modelAdmin(c.addModel))
	mux.HandleFunc("GET /api/model-secrets", admin(c.secretNames))
	mux.HandleFunc("GET /api/models/unfinished", admin(c.unfinishedModels))
	mux.HandleFunc("DELETE /api/models/unfinished/{secret}", modelAdmin(c.removeModelKey))
	mux.HandleFunc("PUT /api/models/{name}/key", allow("only admins can change model keys", c.changeModelKey, RoleAdmin))
	mux.HandleFunc("DELETE /api/models/{name}", allow("only admins can delete models", c.deleteModel, RoleAdmin))
	mux.HandleFunc("GET /api/prices/licence", read(func(w http.ResponseWriter, r *http.Request, _ Session) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte(LiteLLMLicence))
	}))
	if c.SCIM != nil {
		c.SCIM.register(mux)
		mux.HandleFunc("GET /api/offboarding", admin(func(w http.ResponseWriter, r *http.Request, _ Session) {
			recs, err := c.SCIM.Records(r.Context())
			if err != nil {
				serverErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"scimURL": strings.TrimSuffix(c.PublicURL, "/") + "/scim/v2", "records": recs})
		}))
		mux.HandleFunc("GET /api/offboarding/token", admin(func(w http.ResponseWriter, _ *http.Request, s Session) {
			slog.Info("SCIM token shown", "to", s.Email)
			writeJSON(w, http.StatusOK, map[string]string{"token": c.SCIM.Token})
		}))
	}
}

func (c *Catalog) config(w http.ResponseWriter, r *http.Request, s Session) {
	cfg := Config{Mode: "direct", Namespace: c.Namespace, Version: c.Version}
	if c.GitOps != nil {
		cfg = Config{Mode: "gitops", Namespace: c.Namespace, Repository: c.GitOps.Repository, Branch: c.GitOps.Branch, Version: c.Version}
	}
	cfg.TestCalls = c.TestCalls != nil && c.Keys != nil && c.Keys.Settings.Enabled
	cfg.TestModels = cfg.TestCalls && c.TestCalls.Gateway.llmHC != nil
	cm := c.accessModeData(r)
	cfg.AccessMode = cm.Data["mode"]
	if cfg.AccessMode == "" {
		cfg.AccessMode = c.AccessMode
	}
	if cfg.AccessMode == "" {
		cfg.AccessMode = "enforce"
	}
	cfg.ModeSince, cfg.RulesVersion, cfg.RulesSince = cm.Data["modeSince"], cm.Data["rulesVersion"], cm.Data["rulesSince"]
	if p := cm.Data["pending"]; p != "" && s.Role == RoleAdmin {
		var pm PendingMode
		if err := json.Unmarshal([]byte(p), &pm); err != nil {
			slog.Warn("ambit-access-mode has a pending entry that is not JSON", "err", err)
		} else {
			cfg.Pending = &pm
		}
	}
	if !decides(s) {
		writeJSON(w, http.StatusOK, catalogConfig(cfg))
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

// accessModeData is the data of ambit-access-mode. /api/config loads with every page and the flag still tells the
// mode, so a failed read is logged and gives no data, not an error page.
func (c *Catalog) accessModeData(r *http.Request) corev1.ConfigMap {
	var cm corev1.ConfigMap
	err := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: controller.AccessModeConfigMap}, &cm)
	if err != nil && !apierrors.IsNotFound(err) {
		slog.Error("read the published access mode; using the install's flag", "err", err)
		return corev1.ConfigMap{}
	}
	return cm
}

// publishedRulesVersion is the rules version the controller published; empty before it has.
func (c *Catalog) publishedRulesVersion(r *http.Request) string {
	return c.accessModeData(r).Data["rulesVersion"]
}

const changesForAdmins = "only admins can see the open configuration changes"

// changes lists the console's open pull requests, so admins see what is waiting for review.
func (c *Catalog) changes(w http.ResponseWriter, r *http.Request, s Session) {
	if !seesAll(s) {
		writeErr(w, http.StatusForbidden, changesForAdmins)
		return
	}
	if c.GitOps == nil {
		writeJSON(w, http.StatusOK, []PullRequest{})
		return
	}
	prs, err := c.GitOps.Repo.OpenPullRequests(r.Context())
	if err != nil {
		slog.Error("list pull requests", "err", err)
		writeErr(w, http.StatusBadGateway, "could not read pull requests from "+c.GitOps.Repository+": "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, prs)
}

// propose opens a pull request for one object and answers 202; manifest nil deletes it.
func (c *Catalog) propose(w http.ResponseWriter, r *http.Request, s Session, verb, kind, plural, name string, spec any, labels, annotations map[string]string) {
	pr, err := c.proposeOnce(r, s, verb, kind, plural, name, spec, labels, annotations)
	c.writeProposed(w, r, s, verb, kind, name, pr, err)
}

// proposeUpdate opens a pull request that changes one object from the spec the request read (before) to the spec it made (after),
// on top of the file in Git (issue #611): a change that is merged and not synced yet stays.
func (c *Catalog) proposeUpdate(w http.ResponseWriter, r *http.Request, s Session, kind, plural, name string, before, after any, labels, annotations map[string]string) {
	pr, err := c.GitOps.ProposeUpdate(r.Context(), kind, plural, name, s.Email, before, after, labels, annotations)
	c.writeProposed(w, r, s, "update", kind, name, pr, err)
}

func (c *Catalog) proposeOnce(r *http.Request, s Session, verb, kind, plural, name string, spec any, labels, annotations map[string]string) (PullRequest, error) {
	var manifest []byte
	if spec != nil {
		var err error
		if manifest, err = Manifest(kind, name, labels, annotations, spec); err != nil {
			return PullRequest{}, err
		}
	}
	return c.GitOps.Propose(r.Context(), verb, kind, plural, name, s.Email, manifest)
}

// writeProposed answers for the pull request that a change made, or for the refusal. Each refusal is recorded (with the person,
// from the session) under a fixed reason. The 502 for a read that failed is recorded too (gitops-read-failed): the change was
// not done, and the owner rule is that every refused request is recorded. The 502 for another failure of the Git host is not.
func (c *Catalog) writeProposed(w http.ResponseWriter, r *http.Request, s Session, verb, kind, name string, pr PullRequest, err error) {
	refuse := func(code int, reason, msg string) {
		noteRefused(r.Context(), refusal.ConsoleAPI, reason, "")
		slog.Warn("pull request refused", "kind", kind, "name", name, "verb", verb, "by", s.Email, "reason", reason, "err", err)
		writeErr(w, code, msg)
	}
	var invalid *InvalidChange
	var differs *GitDiffers
	switch {
	case errors.As(err, &invalid):
		// A file in Git that the console cannot change safely, or that the merged manifest is refused because of, is a refusal that is
		// recorded; the problems of a manifest that the person's input causes are the person's mistakes in the form, not recorded.
		if invalid.Reason != "" {
			refuse(http.StatusBadRequest, invalid.Reason, invalid.Error())
			return
		}
		writeErr(w, http.StatusBadRequest, invalid.Error())
	case errors.As(err, &differs):
		refuse(http.StatusConflict, "gitops-conflict", "The repository "+c.GitOps.Repository+" has a change to "+name+" that is merged and not applied to the cluster yet, and it conflicts with this one (fields: "+strings.Join(differs.Paths, ", ")+"). Wait for the sync, then try again.")
	case errors.Is(err, ErrNotInGit):
		refuse(http.StatusConflict, "gitops-not-in-git", "The repository "+c.GitOps.Repository+" has no file for "+name+": it was made outside Git, or a pull request that deletes it is merged and not applied yet. The console does not write it back.")
	case errors.Is(err, ErrBaseMoved):
		refuse(http.StatusConflict, "gitops-base-moved", "The repository "+c.GitOps.Repository+" changed while the pull request was prepared. Try again.")
	case errors.Is(err, ErrAlreadyInRepo):
		refuse(http.StatusConflict, "gitops-already-in-git", "The repository "+c.GitOps.Repository+" already has a file for "+name+": a pull request for it may be merged and not yet applied. Wait for the sync, or choose another name.")
	case errors.Is(err, ErrNameRace):
		refuse(http.StatusConflict, "gitops-name-race", "Another pull request in "+c.GitOps.Repository+" already adds "+name+". Wait for it, or choose another name.")
	case errors.Is(err, ErrGitRead):
		slog.Error("read the file of the object in the repository", "kind", kind, "name", name, "by", s.Email, "err", err)
		noteRefused(r.Context(), refusal.ConsoleAPI, "gitops-read-failed", "")
		writeErr(w, http.StatusBadGateway, "could not read the file of "+name+" in "+c.GitOps.Repository+": "+err.Error())
	case err != nil:
		slog.Error("open pull request", "kind", kind, "name", name, "by", s.Email, "err", err)
		writeErr(w, http.StatusBadGateway, "could not open a pull request in "+c.GitOps.Repository+": "+err.Error())
	default:
		slog.Info("pull request opened", "kind", kind, "name", name, "verb", verb, "by", s.Email, "url", pr.URL)
		writeJSON(w, http.StatusAccepted, Proposed{PullRequest: pr})
	}
}

func (c *Catalog) load(r *http.Request) ([]v1.Model, []v1.AccessRule, error) {
	var ms v1.ModelList
	var rs v1.AccessRuleList
	if err := c.Client.List(r.Context(), &ms, client.InNamespace(c.Namespace)); err != nil {
		return nil, nil, err
	}
	if err := c.Client.List(r.Context(), &rs, client.InNamespace(c.Namespace)); err != nil {
		return nil, nil, err
	}
	sort.Slice(ms.Items, func(i, j int) bool { return ms.Items[i].Name < ms.Items[j].Name })
	sort.Slice(rs.Items, func(i, j int) bool { return rs.Items[i].Name < rs.Items[j].Name })
	return ms.Items, rs.Items, nil
}

func (c *Catalog) listModels(w http.ResponseWriter, r *http.Request, s Session) {
	ms, _, err := c.load(r)
	if err != nil {
		serverErr(w, err)
		return
	}
	consoleKeys := map[string]bool{} // model name -> its console key Secret exists
	if s.Role == RoleAdmin {
		var secs metav1.PartialObjectMetadataList
		secs.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("SecretList"))
		if err := c.Client.List(r.Context(), &secs, client.InNamespace(c.Namespace), client.HasLabels{modelSecretLabel}); err != nil {
			serverErr(w, err)
			return
		}
		for _, sec := range secs.Items {
			if isConsoleKey(&sec, sec.Labels[modelSecretLabel]) {
				consoleKeys[sec.Labels[modelSecretLabel]] = true
			}
		}
	}
	out := []ModelView{}
	for _, m := range ms {
		cond := meta.FindStatusCondition(m.Status.Conditions, "Ready")
		v := ModelView{Name: m.Name, DisplayName: m.Spec.DisplayName, Model: m.Spec.Model, Provider: m.Spec.Provider,
			AllowedGroups: nonNil(m.Status.AllowedGroups), AllowedUsers: nonNil(m.Status.AllowedUsers), AllSignedIn: m.Status.AllowAllSignedIn, Ready: "Unknown", Price: m.Spec.Price,
			BaseURL: apprecord.HideUserInfo(m.Spec.BaseURL), AdditionalBaseURLs: sanitizedAdditionalBaseURLs(m)}
		if ref := m.Spec.CredentialsRef; ref != nil {
			v.KeySecret = ref.Name
			v.ConsoleKey = ref.Name == llmSecretPrefix+m.Name && consoleKeys[m.Name]
		}
		if cond != nil {
			v.Ready, v.Message = string(cond.Status), cond.Message
		}
		out = append(out, v)
	}
	if seesAll(s) {
		writeJSON(w, http.StatusOK, out)
		return
	}
	own := []CatalogModel{}
	for _, v := range out {
		own = append(own, catalogModel(v, s))
	}
	writeJSON(w, http.StatusOK, own)
}

func ruleView(ar v1.AccessRule) RuleView {
	v := RuleView{Name: ar.Name, DisplayName: ar.Spec.DisplayName, Groups: nonNil(ar.Spec.Groups), Users: nonNil(ar.Spec.Users), AllSignedIn: ar.Spec.AllSignedIn, Models: nonNil(ar.Spec.Models),
		Servers: ar.Spec.Servers,
		Ready:   "Unknown", GitManaged: gitManaged(ar.Annotations), CreatedBy: ar.Annotations[createdByKey], Version: objectVersion(&ar)}
	if cond := meta.FindStatusCondition(ar.Status.Conditions, "Ready"); cond != nil {
		v.Ready, v.Reason, v.Message = string(cond.Status), cond.Reason, cond.Message
	}
	if v.Servers == nil {
		v.Servers = []v1.ServerAccess{}
	}
	return v
}

func (c *Catalog) listRules(w http.ResponseWriter, r *http.Request, s Session) {
	_, rs, err := c.load(r)
	if err != nil {
		serverErr(w, err)
		return
	}
	if !seesAll(s) {
		own := []CatalogRule{}
		for _, ar := range rs {
			if ruleApplies(ar.Spec, s) {
				own = append(own, catalogRule(ruleView(ar), s))
			}
		}
		writeJSON(w, http.StatusOK, own)
		return
	}
	out := []RuleView{}
	for _, ar := range rs {
		out = append(out, ruleView(ar))
	}
	writeJSON(w, http.StatusOK, out)
}

func (c *Catalog) getRule(w http.ResponseWriter, r *http.Request, s Session) {
	ms, rs, err := c.load(r)
	if err != nil {
		serverErr(w, err)
		return
	}
	// A rule that does not apply to the reader answers like one that does not exist.
	i := slices.IndexFunc(rs, func(ar v1.AccessRule) bool {
		return ar.Name == r.PathValue("name") && (seesAll(s) || ruleApplies(ar.Spec, s))
	})
	if i < 0 {
		writeErr(w, http.StatusNotFound, "no access rule named "+r.PathValue("name"))
		return
	}
	if !seesAll(s) { // the merged expression names the groups and people of every rule
		writeJSON(w, http.StatusOK, catalogRule(ruleView(rs[i]), s))
		return
	}
	// The same Compile the controller runs, so the console shows exactly what the gateway enforces.
	res := controller.Compile(ms, nil, rs, controller.RouteRef{Name: "ambit-llm"})
	d := RuleDetail{RuleView: ruleView(rs[i]), Effective: []Effective{}, EffectiveServers: []EffectiveServer{}}
	if len(rs[i].Spec.Servers) > 0 {
		servers, err := c.servers(r)
		if err != nil {
			serverErr(w, err)
			return
		}
		for _, sa := range rs[i].Spec.Servers {
			d.EffectiveServers = append(d.EffectiveServers, EffectiveServer{Server: sa.Name, CEL: controller.ServerCEL(servers, rs, sa.Name)})
		}
	}
	for _, name := range rs[i].Spec.Models {
		mi := slices.IndexFunc(ms, func(m v1.Model) bool { return m.Name == name })
		if mi < 0 {
			continue
		}
		d.Effective = append(d.Effective, Effective{Model: name, ModelName: ms[mi].Spec.Model, CEL: controller.CEL(res.Access[name])})
	}
	writeJSON(w, http.StatusOK, d)
}

// validate checks a rule from the form. hasServers is true when the rule will grant MCP tools.
func (c *Catalog) validate(r *http.Request, in RuleInput, hasServers bool) error {
	switch {
	case in.AllSignedIn && (len(in.Groups) > 0 || len(in.Users) > 0):
		return badField("who", "Everyone signed in already includes every group and person. Remove the groups and people, or choose them instead.")
	case !in.AllSignedIn && len(in.Groups) == 0 && len(in.Users) == 0:
		return badField("who", "Choose who the rule lets in: a group, a person, or everyone signed in.")
	case len(in.Users) > 50:
		return badField("who", "Name at most 50 people. Use a group for more.")
	case len(in.Models) == 0 && !hasServers:
		return badField("canUse", "Choose at least one model or MCP server the rule gives access to.")
	}
	if len(in.Servers) > 0 {
		servers, err := c.servers(r)
		if err != nil {
			return err
		}
		for _, sa := range in.Servers {
			if !slices.ContainsFunc(servers, func(x v1.Server) bool { return x.Name == sa.Name }) {
				return badField("canUse", "There is no server named %q. Reload the page.", sa.Name)
			}
			if sa.Tools != nil && len(sa.Tools) == 0 {
				return badField("canUse", "Server %q: choose at least one tool, or all tools.", sa.Name)
			}
			for _, t := range sa.Tools {
				if !toolRE.MatchString(t) {
					return badField("canUse", "Server %q: %q is not a valid tool name.", sa.Name, t)
				}
			}
			if err := minAboveMax(sa.Arguments); err != nil {
				return fmt.Errorf("server %q: %w", sa.Name, err)
			}
		}
	}
	for _, g := range in.Groups {
		if !groupRE.MatchString(g) {
			return badField("who", "The group %q may only have letters, digits and . _ @ / -.", g)
		}
	}
	for _, u := range in.Users {
		if c, ok := identity.CanonicalEmail(u); !ok || c != u || len(u) > 254 || !userRE.MatchString(u) {
			return badField("who", "%q is not an email address (lowercase letters, digits and . _ %% + - only).", u)
		}
	}
	ms, _, err := c.load(r)
	if err != nil {
		return err
	}
	for _, m := range in.Models {
		if !slices.ContainsFunc(ms, func(x v1.Model) bool { return x.Name == m }) {
			return badField("canUse", "There is no model named %q. Reload the page.", m)
		}
	}
	return nil
}

// minAboveMax refuses a minimum above a maximum for the same argument. The guard applies every limit whose name equals
// the argument's without regard to case, also across entries (the editor saves one condition per entry), and the CRD
// compares min and max only inside one entry.
// Input the CRD refuses anyway (more than 20 entries, a bound longer than its pattern allows) is left to the API server,
// so this check stays small whatever a request holds.
func minAboveMax(args []v1.ArgumentRule) error {
	if len(args) > 20 {
		return nil
	}
	for _, lo := range args {
		for _, hi := range args {
			if lo.Min == "" || hi.Max == "" || len(lo.Min) > 23 || len(hi.Max) > 23 || !strings.EqualFold(lo.Name, hi.Name) {
				continue
			}
			l, okL := new(big.Rat).SetString(lo.Min)
			h, okH := new(big.Rat).SetString(hi.Max)
			if okL && okH && l.Cmp(h) > 0 {
				return fmt.Errorf("argument %s: at least %s and at most %s together allow no value; no number can meet both", lo.Name, lo.Min, hi.Max)
			}
		}
	}
	return nil
}

// canonicalUsers lowercases and trims the emails, the form the rule stores and the gateway compares.
func canonicalUsers(in *RuleInput) {
	for i, u := range in.Users {
		in.Users[i] = strings.ToLower(strings.TrimSpace(u))
	}
}

func decode(w http.ResponseWriter, r *http.Request) (RuleInput, bool) {
	var in RuleInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return in, false
	}
	return in, true
}

func (c *Catalog) createRule(w http.ResponseWriter, r *http.Request, s Session) {
	in, ok := decode(w, r)
	if !ok {
		return
	}
	canonicalUsers(&in)
	c.ruleMu.Lock()
	defer c.ruleMu.Unlock()
	if in.Name != "" && !nameRE.MatchString(in.Name) {
		writeFieldErr(w, badField("name", "The object name must be lowercase letters, digits and dashes, starting and ending with a letter or digit, at most 63 characters."))
		return
	}
	if in.DisplayName != "" || in.Name == "" {
		var ferr *fieldError
		if in.DisplayName, ferr = checkDisplayName("displayName", "name", in.DisplayName); ferr != nil {
			writeFieldErr(w, ferr)
			return
		}
	}
	if err := c.validate(r, in, len(in.Servers) > 0); err != nil {
		writeInputErr(w, err)
		return
	}
	derived := in.Name == ""
	var candidates []string
	if derived {
		candidates = nameCandidates(in.DisplayName, 63, "rule", randomSuffixes(3))
		name, err := pickName(candidates, func(n string) (bool, error) {
			err := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: n}, &v1.AccessRule{})
			return err == nil, client.IgnoreNotFound(err)
		})
		if err != nil {
			if errors.Is(err, errNoFreeName) {
				writeFieldErr(w, badField("displayName", "%s", errNoFreeName.Error()))
			} else {
				serverErr(w, err)
			}
			return
		}
		in.Name = name
		candidates = candidates[slices.Index(candidates, name):]
	}
	ar := &v1.AccessRule{
		ObjectMeta: metav1.ObjectMeta{Name: in.Name, Namespace: c.Namespace, Annotations: map[string]string{createdByKey: s.Email}},
		Spec:       v1.AccessRuleSpec{DisplayName: in.DisplayName, Groups: in.Groups, Users: in.Users, AllSignedIn: in.AllSignedIn, Models: in.Models, Servers: in.Servers},
	}
	if c.GitOps != nil {
		var existing v1.AccessRule
		if err := c.Client.Get(r.Context(), client.ObjectKeyFromObject(ar), &existing); err == nil {
			writeErr(w, http.StatusConflict, "an access rule named "+in.Name+" already exists")
			return
		}
		if !c.refuseDuplicate(w, r, ar.Spec, "") {
			return
		}
		pr, err := c.proposeOnce(r, s, "create", "AccessRule", "accessrules", in.Name, ar.Spec, ar.Labels, ar.Annotations)
		// A derived name that another change took after the console looked: the next candidate is tried.
		for i := 1; derived && (errors.Is(err, ErrNameRace) || errors.Is(err, ErrAlreadyInRepo)) && i < len(candidates); i++ {
			in.Name = candidates[i]
			// A name that a live rule has (not yet in Git) is not free: a pull request for it would replace that rule.
			if gerr := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: in.Name}, &v1.AccessRule{}); gerr == nil {
				err = ErrNameRace
				continue
			} else if !apierrors.IsNotFound(gerr) {
				serverErr(w, gerr)
				return
			}
			if !c.refuseDuplicate(w, r, ar.Spec, "") {
				return
			}
			pr, err = c.proposeOnce(r, s, "create", "AccessRule", "accessrules", in.Name, ar.Spec, ar.Labels, ar.Annotations)
		}
		if derived && (errors.Is(err, ErrNameRace) || errors.Is(err, ErrAlreadyInRepo)) {
			writeFieldErr(w, badField("displayName", "%s", errNoFreeName.Error()))
			return
		}
		c.writeProposed(w, r, s, "create", "AccessRule", in.Name, pr, err)
		return
	}
	if !c.refuseDuplicate(w, r, ar.Spec, "") {
		return
	}
	err := c.Client.Create(r.Context(), ar)
	// Another writer can take a name that the console derived after it looked: the next candidate is tried.
	for i := 1; derived && apierrors.IsAlreadyExists(err) && i < len(candidates); i++ {
		in.Name = candidates[i]
		ar.Name, ar.ResourceVersion = in.Name, ""
		if !c.refuseDuplicate(w, r, ar.Spec, "") {
			return
		}
		err = c.Client.Create(r.Context(), ar)
	}
	if err != nil {
		if apierrors.IsAlreadyExists(err) && derived {
			writeFieldErr(w, badField("displayName", "%s", errNoFreeName.Error()))
			return
		}
		if apierrors.IsAlreadyExists(err) {
			writeErr(w, http.StatusConflict, "an access rule named "+in.Name+" already exists")
			return
		}
		apiErr(w, err)
		return
	}
	slog.Info("access rule created", "rule", in.Name, "by", s.Email, "groups", in.Groups, "users", in.Users, "allSignedIn", in.AllSignedIn, "models", in.Models, "servers", in.Servers)
	writeJSON(w, http.StatusCreated, ruleView(*ar))
}

func (c *Catalog) editable(w http.ResponseWriter, r *http.Request) (*v1.AccessRule, bool) {
	var ar v1.AccessRule
	if err := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: r.PathValue("name")}, &ar); err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, http.StatusNotFound, "no access rule named "+r.PathValue("name"))
		} else {
			serverErr(w, err)
		}
		return nil, false
	}
	// In GitOps mode every change is a pull request, so Git-managed rules are editable here too.
	if c.GitOps == nil && gitManaged(ar.Annotations) {
		writeErr(w, http.StatusConflict, "this rule is managed in Git; change it with a pull request")
		return nil, false
	}
	return &ar, true
}

func (c *Catalog) updateRule(w http.ResponseWriter, r *http.Request, s Session) {
	in, ok := decode(w, r)
	if !ok {
		return
	}
	canonicalUsers(&in)
	c.ruleMu.Lock()
	defer c.ruleMu.Unlock()
	ar, ok := c.editable(w, r)
	if !ok {
		return
	}
	before := *ar.Spec.DeepCopy()
	if refuseStale(w, r, s, "access rule", ar.Name, in.Version, objectVersion(ar)) {
		return
	}
	servers := ar.Spec.Servers
	if in.Servers != nil {
		servers = in.Servers
	}
	if err := c.validate(r, in, len(servers) > 0); err != nil {
		writeInputErr(w, err)
		return
	}
	display := ar.Spec.DisplayName
	if in.DisplayName != "" {
		var ferr *fieldError
		if display, ferr = checkDisplayName("displayName", "name", in.DisplayName); ferr != nil {
			writeFieldErr(w, ferr)
			return
		}
	}
	ar.Spec = v1.AccessRuleSpec{DisplayName: display, Groups: in.Groups, Users: in.Users, AllSignedIn: in.AllSignedIn, Models: in.Models, Servers: servers}
	if !c.refuseDuplicate(w, r, ar.Spec, ar.Name) {
		return
	}
	if c.GitOps != nil {
		c.proposeUpdate(w, r, s, "AccessRule", "accessrules", ar.Name, before, ar.Spec, ar.Labels, consoleAnnotations(ar.Annotations))
		return
	}
	if ar.Annotations == nil {
		ar.Annotations = map[string]string{}
	}
	ar.Annotations[updatedByKey] = s.Email
	if err := c.Client.Update(r.Context(), ar); err != nil {
		if apierrors.IsConflict(err) { // changed between the read and the write (a status update counts too): nothing was saved
			writeConflictAnswer(w, r, s, "access rule", ar.Name)
			return
		}
		apiErr(w, err)
		return
	}
	slog.Info("access rule updated", "rule", ar.Name, "by", s.Email, "groups", in.Groups, "users", in.Users, "allSignedIn", in.AllSignedIn, "models", in.Models, "servers", servers)
	writeJSON(w, http.StatusOK, ruleView(*ar))
}

func (c *Catalog) deleteRule(w http.ResponseWriter, r *http.Request, s Session) {
	ar, ok := c.editable(w, r)
	if !ok {
		return
	}
	if c.GitOps != nil {
		c.propose(w, r, s, "delete", "AccessRule", "accessrules", ar.Name, nil, nil, nil)
		return
	}
	if err := c.Client.Delete(r.Context(), ar); err != nil && !apierrors.IsNotFound(err) {
		apiErr(w, err)
		return
	}
	slog.Info("access rule deleted", "rule", ar.Name, "by", s.Email)
	w.WriteHeader(http.StatusNoContent)
}

// consoleAnnotations keeps only Ambit's own annotations for Git; Argo CD and kubectl add theirs.
func consoleAnnotations(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		if strings.HasPrefix(k, v1.GroupVersion.Group+"/") {
			out[k] = v
		}
	}
	return out
}

func gitManaged(annotations map[string]string) bool {
	_, ok := annotations["argocd.argoproj.io/tracking-id"]
	return ok
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// objectVersion is what an edit form sends back to say which object it was opened on: the object's UID (a deleted object that is
// made again with the same name is another object) and the generation of its spec (counted by the API server for a change of the
// spec, not for a status or metadata change).
func objectVersion(o metav1.Object) string {
	return string(o.GetUID()) + "." + strconv.FormatInt(o.GetGeneration(), 10)
}

// refuseStale refuses a save from a form that was opened on another version of the object than the one now, and a save that names
// no version at all: 409 and 400, each recorded (with the person) and logged with the object. It reports whether it refused. The
// message is the same for every kind: the person reloads and makes the change again; a script reads the object first and sends
// the version that it read.
func refuseStale(w http.ResponseWriter, r *http.Request, s Session, kind, name, sent, now string) bool {
	switch {
	case sent == "":
		noteRefused(r.Context(), refusal.ConsoleAPI, "version-missing", "")
		slog.Warn("save refused: no version of the object was sent", "kind", kind, "name", name, "by", s.Email)
		writeErr(w, http.StatusBadRequest, "This request has no version of the "+kind+". Reload the page and make your change again. A script reads the "+kind+" first and sends its version.")
	case sent != now:
		noteRefused(r.Context(), refusal.ConsoleAPI, "stale-form", "")
		slog.Warn("form refused: the object changed after it was opened", "kind", kind, "name", name, "by", s.Email)
		writeErr(w, http.StatusConflict, "This "+kind+" was changed after you opened the form. Reload the page and make your change again.")
	default:
		return false
	}
	return true
}

// writeConflictAnswer: Kubernetes refused the write because the object changed after it was read (a status update by the
// controller is enough). Nothing was saved; trying again reads the object again.
func writeConflictAnswer(w http.ResponseWriter, r *http.Request, s Session, kind, name string) {
	noteRefused(r.Context(), refusal.ConsoleAPI, "write-conflict", "")
	slog.Warn("save refused: the object changed while it was being saved", "kind", kind, "name", name, "by", s.Email)
	writeErr(w, http.StatusConflict, "This "+kind+" changed while it was being saved. Nothing was saved; try again.")
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func serverErr(w http.ResponseWriter, err error) {
	if errors.Is(err, context.Canceled) {
		return // the browser left the page; nobody reads this answer
	}
	slog.Error("catalog", "err", err)
	writeErr(w, http.StatusInternalServerError, "the console could not reach Kubernetes; try again")
}

// apiErr passes the API server's validation message (e.g. the CRD's CEL rule) to the user.
func apiErr(w http.ResponseWriter, err error) {
	if apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) {
		writeErr(w, http.StatusBadRequest, strings.TrimSpace(err.Error()))
		return
	}
	if apierrors.IsForbidden(err) {
		writeErr(w, http.StatusForbidden, "the console is not allowed to do that in Kubernetes: "+err.Error())
		return
	}
	serverErr(w, err)
}
