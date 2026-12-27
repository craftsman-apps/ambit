package console

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/apprecord"
	"github.com/craftsman-apps/ambit/internal/controller"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Annotations on a Server created by approving a ServerRequest.
const (
	requestedByKey = apprecord.AnnRequestedBy
	approvedByKey  = apprecord.AnnApprovedBy
	requestKey     = apprecord.AnnRequest
	requestUIDKey  = apprecord.AnnRequestUID
	addedByKey     = apprecord.AnnAddedBy
)

var (
	serverNameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,38}[a-z0-9])?$`) // 40 characters, as the CRD
	digestRE     = regexp.MustCompile(`^[^@\s]+@sha256:[a-f0-9]{64}$`)        // same pattern as the CRD
)

type ServerView struct {
	Name        string    `json:"name"`
	DisplayName string    `json:"displayName"`
	Image       string    `json:"image"`
	URL         string    `json:"url"`        // remote server; Image is empty
	Connection  string    `json:"connection"` // each call carries the caller's own token for this app
	Transport   string    `json:"transport"`
	Ready       string    `json:"ready"`
	Message     string    `json:"message"`
	Tools       []v1.Tool `json:"tools"`
	// Reader is the admin whose own account reads this per-user server's tools; ToolsReadAt is when the controller last changed the ToolsRead condition.
	Reader      string     `json:"reader,omitempty"`
	ToolsReadAt *time.Time `json:"toolsReadAt,omitempty"`
	// ToolsRead is the ToolsRead condition's status ("True", "False") and message; empty when the condition does not apply.
	ToolsRead        string `json:"toolsRead,omitempty"`
	ToolsReadMessage string `json:"toolsReadMessage,omitempty"`
	// ToolsReadReason is the reason of that condition (for example "ReadFailed", "DuplicateToolName").
	ToolsReadReason string `json:"toolsReadReason,omitempty"`
	RequestedBy     string `json:"requestedBy"`
	ApprovedBy      string `json:"approvedBy"`
	// AddedBy is the admin who added the server directly, with no request and no approval; then RequestedBy and ApprovedBy are empty.
	AddedBy    string `json:"addedBy"`
	GitManaged bool   `json:"gitManaged"`
	// Rules that name this server.
	Rules []string `json:"rules"`
	// ChangedTools changed since approval (or are new); the gateway hides and refuses them.
	ChangedTools []string `json:"changedTools"`
	// ToolChanges: the tools in ChangedTools with what the approval covers (the definition as the controller read it) and what differs from
	// the approved one, so that the admin reads the change and not only the names (#668).
	ToolChanges []ToolChange `json:"toolChanges"`
	// ToolsVersion names the tool definitions that the page shows (toolsVersion). Approving sends it back, so only what the admin read is approved.
	ToolsVersion string `json:"toolsVersion"`
	// ToolPinningOff: a per-person server that no admin's account has read yet and with no approved tool definitions.
	// Its tools are usable, but a changed or new tool is not detected (issue 300).
	ToolPinningOff bool `json:"toolPinningOff"`
	// FrontDoor: the server is marked for the public front door, acknowledged, and has no per-person sign-in (the
	// controller's OnFrontDoor; experimental in 0.8.x). It is served there only while the install's front door is on.
	FrontDoor bool `json:"frontDoor"`
	// TemporaryFolder is the folder the server can write to, when it has one.
	TemporaryFolder *v1.TemporaryFolder `json:"temporaryFolder,omitempty"`
}

type RequestView struct {
	UID         string     `json:"uid"`
	Name        string     `json:"name"`
	ServerName  string     `json:"serverName"`
	DisplayName string     `json:"displayName"`
	Image       string     `json:"image"`
	URL         string     `json:"url"`
	Connection  string     `json:"connection"`
	Transport   string     `json:"transport"`
	Reason      string     `json:"reason"`
	RequestedBy string     `json:"requestedBy"`
	RequestedAt time.Time  `json:"requestedAt"`
	Decision    string     `json:"decision"`
	DecidedBy   string     `json:"decidedBy"`
	DecidedAt   *time.Time `json:"decidedAt"`
	Comment     string     `json:"comment"`
	PullRequest string     `json:"pullRequest"`
	// State is "PullRequestOpen" or "PullRequestUnknown" while a GitOps approval waits for its pull request; Note
	// explains a request that went back to waiting ("pull request closed without merging").
	State string `json:"state"`
	Note  string `json:"note"`
	// ApprovingBy is who is approving the request right now (its claim, #526): the page shows it and offers no decision meanwhile.
	ApprovingBy string `json:"approvingBy"`
	// Settings are sent to approvers and admins only (see RequestSettings).
	Settings *RequestSettings `json:"settings,omitempty"`
}

// RequestInput asks for a server that runs in the cluster (Image) or one reached by URL, usually
// vendor-hosted (URL, optionally with a Connection for per-user tokens).
type RequestInput struct {
	ServerName  string `json:"serverName"`
	DisplayName string `json:"displayName"`
	Image       string `json:"image"`
	URL         string `json:"url"`
	Connection  string `json:"connection"`
	Transport   string `json:"transport"`
	Reason      string `json:"reason"`
	// TemporaryFolder is set only when an admin adds a server (addServer); a request cannot carry it.
	TemporaryFolder *v1.TemporaryFolder `json:"temporaryFolder,omitempty"`
}

// remoteURLRE is the CRD's pattern: no query or fragment, where tokens tend to leak.
var remoteURLRE = regexp.MustCompile(`^https?://[^/?#]+(/[^?#]*)?$`)

// hasUserInfo says whether the address has a user name or password before the host. Such an address is refused: addresses
// are stored, shown and written to the audit, so they are no place for a secret. It reads the text, because the CRD takes
// addresses that url.Parse refuses.
func hasUserInfo(raw string) bool {
	_, rest, _ := strings.Cut(raw, "://")
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	return strings.Contains(rest, "@")
}

// asciiOnly is the rest of the error of an address that validURL refuses.
const asciiOnly = " Use printable ASCII only: a host with other letters is written in its xn-- form."

const noUserInfo = "must not contain a user name or password (the part before @): an address is not a safe place for a secret"

// validURL parses a server or app URL fully: the pattern alone lets through a bad port ("host:bad"),
// a bad escape ("%zz") or an empty host, which later code would trip over. Only printable ASCII is taken: a space, a
// character that is not visible or a letter that looks like another one would show the approver another address.
func validURL(raw string) bool {
	if !remoteURLRE.MatchString(raw) || strings.ContainsFunc(raw, func(r rune) bool { return r < 0x21 || r > 0x7e }) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return true
}

// plainHTTPOK is true for hosts where plain HTTP does not cross a network: Kubernetes services
// inside the cluster, and localhost.
func plainHTTPOK(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	h := u.Hostname()
	return strings.HasSuffix(h, ".svc") || strings.HasSuffix(h, ".svc.cluster.local") || h == "localhost" || strings.HasSuffix(h, ".localhost")
}

type DecisionInput struct {
	Comment string `json:"comment"`
	// UID is the UID of the request that the page showed (RequestView.UID). Approve and deny require it: a request
	// replaced by another object with the same name is refused instead of deciding on the new one (#1247).
	UID string `json:"uid,omitempty"`
}

// MyAccess is what the signed-in user may use, so a denied user can see why (journey U3).
type MyAccess struct {
	Groups  []string       `json:"groups"`
	Models  []string       `json:"models"`
	Servers []ServerAccess `json:"servers"`
}

type ServerAccess struct {
	Server   string   `json:"server"`
	AllTools bool     `json:"allTools"`
	Tools    []string `json:"tools"`
	Rules    []string `json:"rules"`
}

func (c *Catalog) servers(r *http.Request) ([]v1.Server, error) {
	var l v1.ServerList
	if err := c.Client.List(r.Context(), &l, client.InNamespace(c.Namespace)); err != nil {
		return nil, err
	}
	sort.Slice(l.Items, func(i, j int) bool { return l.Items[i].Name < l.Items[j].Name })
	return l.Items, nil
}

func (c *Catalog) listServers(w http.ResponseWriter, r *http.Request, sess Session) {
	servers, err := c.servers(r)
	if err != nil {
		serverErr(w, err)
		return
	}
	_, rules, err := c.load(r)
	if err != nil {
		serverErr(w, err)
		return
	}
	out, own := []ServerView{}, []CatalogServer{}
	for _, s := range servers {
		v := ServerView{Name: s.Name, DisplayName: s.Spec.DisplayName, Image: s.Spec.Image, URL: s.Spec.URL, Connection: s.Spec.Connection, Transport: s.Spec.Transport,
			Ready: "Unknown", Tools: listedTools(s.Status.Tools), RequestedBy: s.Annotations[requestedByKey], ApprovedBy: s.Annotations[approvedByKey],
			AddedBy: s.Annotations[addedByKey], GitManaged: gitManaged(s.Annotations), Rules: []string{}, ChangedTools: changedTools(s), ToolChanges: toolChanges(s), ToolsVersion: toolsVersion(s),
			ToolPinningOff: controller.PerPersonUnpinned(s),
			FrontDoor:      controller.OnFrontDoor(s), TemporaryFolder: s.Spec.TemporaryFolder}
		if v.Tools == nil {
			v.Tools = []v1.Tool{}
		}
		if cond := meta.FindStatusCondition(s.Status.Conditions, "Ready"); cond != nil {
			v.Ready, v.Message = string(cond.Status), cond.Message
		}
		if seesAll(sess) && s.Spec.Connection != "" && c.Tools != nil {
			if who, ok, err := c.Tools.readerOf(r.Context(), &s); err != nil {
				slog.Warn("cannot look up the tool reader", "server", s.Name, "error", err)
			} else if ok {
				v.Reader = who
			}
		}
		if cond := meta.FindStatusCondition(s.Status.Conditions, "ToolsRead"); cond != nil && !cond.LastTransitionTime.IsZero() {
			v.ToolsReadAt = &cond.LastTransitionTime.Time
		}
		if cond := meta.FindStatusCondition(s.Status.Conditions, "ToolsRead"); cond != nil {
			v.ToolsRead, v.ToolsReadMessage, v.ToolsReadReason = string(cond.Status), cond.Message, cond.Reason
		}
		for _, ar := range rules {
			if (seesAll(sess) || ruleApplies(ar.Spec, sess)) && slices.ContainsFunc(ar.Spec.Servers, func(sa v1.ServerAccess) bool { return sa.Name == s.Name }) {
				v.Rules = append(v.Rules, ar.Name)
			}
		}
		if !seesAll(sess) {
			own = append(own, catalogServer(s, v, v.Rules))
			continue
		}
		out = append(out, v)
	}
	if !seesAll(sess) {
		writeJSON(w, http.StatusOK, own)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func changedTools(s v1.Server) []string {
	out := []string{}
	if len(s.Status.ApprovedTools) == 0 {
		return out
	}
	pinned := map[string]string{}
	for _, p := range s.Status.ApprovedTools {
		pinned[p.Name] = p.Fingerprint
	}
	for _, t := range s.Status.Tools {
		if pinned[t.Name] != t.Fingerprint {
			out = append(out, t.Name)
		}
	}
	return out
}

// ToolChange is one changed or new tool for the approval screen: every field that the approval covers, each with its value now and, when
// there is an earlier definition, its approved value, and whether it differs. A value is JSON text (a string is quoted), so that a number
// keeps all its digits on the way to the page.
type ToolChange struct {
	Name   string      `json:"name"`
	Kind   string      `json:"kind"` // "new" or "changed"
	Fields []ToolField `json:"fields"`
	// NoEarlier: the approved definition was not recorded (it was approved before definitions were recorded, or it was too large): nothing
	// is said about what differs, and every field is marked as changed.
	NoEarlier bool `json:"noEarlier,omitempty"`
	// TooLarge: the definition is too large to be shown (its size in bytes); the approval is refused until the server shortens the tool.
	TooLarge int `json:"tooLarge,omitempty"`
	// NotRecorded: the controller recorded no definition for this tool.
	NotRecorded bool `json:"notRecorded,omitempty"`
}

// ToolField: Name is "description", "title", "inputSchema", "outputSchema", "annotations.<title|readOnlyHint|destructiveHint|idempotentHint|openWorldHint>"
// or "invalid" (the fields that could not be read).
type ToolField struct {
	Name    string `json:"name"`
	Now     string `json:"now"`
	Was     string `json:"was,omitempty"`
	Changed bool   `json:"changed"`
}

var toolFieldOrder = []string{"description", "title", "inputSchema", "outputSchema", "annotations.title", "annotations.readOnlyHint", "annotations.destructiveHint", "annotations.idempotentHint", "annotations.openWorldHint", "invalid"}

// definitionFields reads a definition (the controller's JSON) into its fields; ok is false when it is empty, too large, or not readable.
func definitionFields(def string) (map[string]string, bool) {
	var top map[string]json.RawMessage
	if def == "" || omitted(def) || json.Unmarshal([]byte(def), &top) != nil {
		return nil, false
	}
	out := map[string]string{}
	for k, v := range top {
		if k != "annotations" {
			out[k] = string(v)
		}
	}
	var ann map[string]json.RawMessage
	_ = json.Unmarshal(top["annotations"], &ann)
	for k, v := range ann {
		out["annotations."+k] = string(v)
	}
	return out, true
}

func omittedBytes(def string) int {
	var o struct {
		Bytes int `json:"bytes"`
	}
	_ = json.Unmarshal([]byte(def), &o)
	return o.Bytes
}

// toolChanges describes each tool of changedTools. A pin is found by name; the guard takes the last pin of a name, so does this.
func toolChanges(s v1.Server) []ToolChange {
	out := []ToolChange{}
	changed := changedTools(s)
	if len(changed) == 0 {
		return out
	}
	pins := map[string]v1.ToolPin{}
	for _, p := range s.Status.ApprovedTools {
		pins[p.Name] = p
	}
	for _, t := range s.Status.Tools {
		if !slices.Contains(changed, t.Name) {
			continue
		}
		c := ToolChange{Name: t.Name, Kind: "changed", Fields: []ToolField{}}
		pin, pinned := pins[t.Name]
		if !pinned {
			c.Kind = "new"
		}
		now, ok := definitionFields(t.Definition)
		switch {
		case omitted(t.Definition):
			c.TooLarge = omittedBytes(t.Definition)
		case !ok:
			c.NotRecorded = true
		}
		was, hadWas := definitionFields(pin.Definition)
		c.NoEarlier = pinned && !hadWas
		for _, name := range toolFieldOrder {
			v, here := now[name]
			if !here {
				continue
			}
			f := ToolField{Name: name, Now: v}
			if hadWas {
				f.Was = was[name]
				f.Changed = was[name] != v
			} else {
				f.Changed = true
			}
			c.Fields = append(c.Fields, f)
		}
		if hadWas && ok && !slices.ContainsFunc(c.Fields, func(f ToolField) bool { return f.Changed }) {
			// the fingerprint differs and nothing that is shown does: say so rather than show a change with no change in it
			c.Fields = append(c.Fields, ToolField{Name: "invalid", Now: `"the fingerprint changed; no shown field differs"`, Changed: true})
		}
		out = append(out, c)
	}
	return out
}

func omitted(def string) bool {
	return strings.HasPrefix(def, `{"bytes":`) && strings.Contains(def, `"omitted"`)
}

// listedTools is the tool list of a server for the page: without the definitions, which are large and which only toolChanges (for the tools
// that wait for approval) carries.
func listedTools(tools []v1.Tool) []v1.Tool {
	out := make([]v1.Tool, len(tools))
	for i, t := range tools {
		t.Definition = ""
		out[i] = t
	}
	return out
}

// toolsVersion names what the approval screen shows: the SHA-256 of the list of each tool's name and fingerprint, and of each approved
// tool's name and fingerprint (what the screen shows as changed depends on both), in the order of the status (the guard takes the last
// pin of a name, so the order counts). The page sends it back when an admin approves, so the approval covers the definitions that the
// admin read and not those that came after (a server can change a tool, or another admin can approve, between the page and the click).
func toolsVersion(s v1.Server) string {
	pairs := func(n int, get func(i int) (string, string)) [][2]string {
		out := make([][2]string, 0, n)
		for i := 0; i < n; i++ {
			a, b := get(i)
			out = append(out, [2]string{a, b})
		}
		return out
	}
	b, _ := json.Marshal(map[string][][2]string{ // a map of string pairs always encodes, with its keys in order
		"approved": pairs(len(s.Status.ApprovedTools), func(i int) (string, string) {
			return s.Status.ApprovedTools[i].Name, s.Status.ApprovedTools[i].Fingerprint
		}),
		// The fingerprint and whether the page can show the definition: the approval covers the shown tools only, so a tool that was not shown
		// (omitted or not recorded) must not become shown between the page and the click with the same fingerprint.
		"tools": pairs(len(s.Status.Tools), func(i int) (string, string) {
			t := s.Status.Tools[i]
			state := "shown"
			switch {
			case omitted(t.Definition):
				state = "omitted"
			case t.Definition == "":
				state = "none"
			}
			return t.Name, t.Fingerprint + "/" + state
		}),
	})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ApproveToolsInput is the body of the approval: the version of the tool definitions that the admin read (ServerView.ToolsVersion).
type ApproveToolsInput struct {
	ToolsVersion string `json:"toolsVersion"`
}

// approveTools re-pins a server's tools to their current definitions (journey A6), after an admin has
// read the changed descriptions. It writes status, like the controller: this is a decision, not config.
func (c *Catalog) approveTools(w http.ResponseWriter, r *http.Request, s Session) {
	var srv v1.Server
	if err := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: r.PathValue("name")}, &srv); err != nil {
		c.refuseTools(r.Context(), s, r.PathValue("name"), "no such server")
		writeErr(w, http.StatusNotFound, "no server named "+r.PathValue("name"))
		return
	}
	var in ApproveToolsInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil { // also an empty body: the refusal is recorded like the others
		c.recordApp(r.Context(), AppEvent{Action: AppToolsRefused, Actor: s.Email, Role: s.Role, Server: srv.Name, Reason: "the request has no valid body"}, &srv)
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error()+". Reload the page, read the changed tools and approve again.")
		return
	}
	switch {
	case in.ToolsVersion == "":
		c.recordApp(r.Context(), AppEvent{Action: AppToolsRefused, Actor: s.Email, Role: s.Role, Server: srv.Name, Reason: "no version of the tool definitions was sent"}, &srv)
		writeErr(w, http.StatusBadRequest, "This request has no version of the tool definitions. Reload the page, read the changed tools and approve again.")
		return
	case in.ToolsVersion != toolsVersion(srv):
		c.recordApp(r.Context(), AppEvent{Action: AppToolsRefused, Actor: s.Email, Role: s.Role, Server: srv.Name, Reason: "the tool definitions changed after the page was read"}, &srv)
		writeErr(w, http.StatusConflict, "The tools of "+srv.Name+" changed after you opened the page. Reload the page, read the changed tools and approve again.")
		return
	}
	changed := changedTools(srv)
	if len(changed) == 0 {
		c.recordApp(r.Context(), AppEvent{Action: AppToolsRefused, Actor: s.Email, Role: s.Role, Server: srv.Name, Reason: "no tool is waiting for approval"}, &srv)
		writeErr(w, http.StatusConflict, "no tool of "+srv.Name+" is waiting for approval")
		return
	}
	if clash := controller.ClashingNames(srv.Status.Tools); len(clash) > 0 || len(srv.Status.ClashingTools) > 0 { // the controller leaves such names out; a status from an older version may have them in Tools
		c.recordApp(r.Context(), AppEvent{Action: AppToolsRefused, Actor: s.Email, Role: s.Role, Server: srv.Name, Reason: "a tool name is listed twice with different definitions"}, &srv)
		writeErr(w, http.StatusConflict, "The tool list of "+srv.Name+" has a tool name twice with different definitions, so no definition can be approved. Wait for the controller to read the tools again; if this stays so, the MCP server must list each tool name once.")
		return
	}
	// An approval covers every field of a definition, so it covers only the tools whose definition was recorded and shown. A changed tool
	// whose definition is too large to show, or was not recorded, stays waiting: it keeps its earlier pin (or has none, if it is new), so the
	// guard keeps hiding it, and the other tools are approved. A name with a waiting tool gets no new pin at all (names can repeat).
	blocked := map[string]string{} // name -> why it cannot be approved yet
	anyTooLarge := false
	for _, t := range srv.Status.Tools {
		if !slices.Contains(changed, t.Name) {
			continue
		}
		switch {
		case omitted(t.Definition):
			anyTooLarge = true
			if n := omittedBytes(t.Definition); n > 32<<10 {
				blocked[t.Name] = "its definition is too large to show (" + strconv.Itoa(n) + " bytes; the most that is shown for one tool is 32 KiB), so the MCP server must make it shorter"
			} else {
				blocked[t.Name] = "its definition (" + strconv.Itoa(n) + " bytes) is not shown because the total for this server is full; it is shown after a later read of the tools, when there is room, and may stay waiting while many large tools wait"
			}
		case t.Definition == "":
			blocked[t.Name] = "its definition is not recorded yet, so it is shown after the controller reads the tools again (within 10 minutes)"
		}
	}
	approved := slices.DeleteFunc(slices.Clone(changed), func(n string) bool { _, no := blocked[n]; return no })
	slices.Sort(approved)
	approved = slices.Compact(approved) // a name that is listed twice is named once
	waiting := slices.Sorted(maps.Keys(blocked))
	if waiting == nil {
		waiting = []string{} // JSON: [] and not null
	}
	if len(approved) == 0 {
		reason := "the definition of a changed tool was not recorded"
		if anyTooLarge {
			reason = "the definition of a changed tool is too large to show"
		}
		c.recordApp(r.Context(), AppEvent{Action: AppToolsRefused, Actor: s.Email, Role: s.Role, Server: srv.Name, Reason: reason}, &srv)
		msg := "No changed tool of " + srv.Name + " can be approved yet, so nothing was approved:"
		for _, n := range waiting {
			msg += " " + clean(n, 120) + ": " + blocked[n] + "."
		}
		msg += " If a definition is not recorded and this stays so, the CRD chart (ambit-crds) may be older than the controller: upgrade it. A cluster admin can approve a tool that is too large with a status patch (see the upgrade page): that is an approval of a definition that nobody has seen."
		writeErr(w, http.StatusConflict, msg)
		return
	}
	// Tools that wait are left out of the tools that are pinned: ApprovedAfter keeps the pin of a listed tool that is not shown, outside its
	// cap, so a changed tool keeps its earlier approval and a new one has none (the guard keeps hiding both), also when a name is listed twice.
	var shown []v1.Tool
	for _, t := range srv.Status.Tools {
		if _, no := blocked[t.Name]; !no {
			shown = append(shown, t)
		}
	}
	before := srv.Status.ApprovedTools
	srv.Status.ApprovedTools = controller.ApprovedAfter(before, srv.Status.Tools, shown) // also keeps the pins of tools not listed now (#677)
	dropped := controller.DroppedPins(before, srv.Status.ApprovedTools)                  // the oldest ones beyond the limit: the admin is told
	if err := c.Client.Status().Update(r.Context(), &srv); err != nil {
		if apierrors.IsConflict(err) { // the controller wrote the status after it was read: nothing was approved
			c.recordApp(r.Context(), AppEvent{Action: AppToolsRefused, Actor: s.Email, Role: s.Role, Server: srv.Name, Reason: "the tool definitions changed while the approval was saved"}, &srv)
			writeErr(w, http.StatusConflict, "The tools of "+srv.Name+" changed while the approval was saved. Nothing was approved. Reload the page, read the changed tools and approve again.")
			return
		}
		apiErr(w, err)
		return
	}
	slog.Info("tool definitions approved", "server", srv.Name, "tools", approved, "waiting", waiting, "droppedOldApprovals", dropped, "by", s.Email)
	c.recordApp(r.Context(), AppEvent{Action: AppToolsApproved, Actor: s.Email, Role: s.Role, Server: srv.Name, Tools: approved, Dropped: dropped}, &srv)
	writeJSON(w, http.StatusOK, map[string]any{"approved": approved, "waiting": waiting, "dropped": dropped})
}

// inRepoMessage answers an add of a Server whose file is already on the base branch: the add would replace it.
func inRepoMessage(repository, name, orElse string) string {
	return fmt.Sprintf("The repository %s already has servers/%s.yaml on its base branch, so adding it again would replace that file. A pull request for it may be merged and not yet applied: wait for the sync, or %s.", repository, name, orElse)
}

// inRepoAddMessage is the 409 of an add (app or model) that finds a file of its objects on the base branch.
func inRepoAddMessage(repository, name, orElse string) string {
	return fmt.Sprintf("The repository %s already has a file for %s on its base branch, so adding it would replace that file. A pull request for it may be merged and not yet applied: wait for the sync, or %s.", repository, name, orElse)
}

func requestView(q v1.ServerRequest) RequestView {
	v := RequestView{UID: string(q.UID), Name: q.Name, ServerName: q.Spec.ServerName, DisplayName: q.Spec.Server.DisplayName, Image: q.Spec.Server.Image,
		URL: apprecord.HideUserInfo(q.Spec.Server.URL), Connection: q.Spec.Server.Connection,
		Transport: q.Spec.Server.Transport, Reason: q.Spec.Reason, RequestedBy: q.Spec.RequestedBy, RequestedAt: q.CreationTimestamp.Time,
		Decision: q.Status.Decision, DecidedBy: q.Status.DecidedBy, Comment: q.Status.Comment, PullRequest: q.Status.PullRequest}
	v.ApprovingBy = claimedBy(&q)
	if q.Status.DecidedAt != nil && q.Status.Decision != "" { // before a decision it is the time of a claim
		t := q.Status.DecidedAt.Time
		v.DecidedAt = &t
	}
	return v
}

func (c *Catalog) requests(r *http.Request) ([]v1.ServerRequest, error) {
	var l v1.ServerRequestList
	if err := c.Client.List(r.Context(), &l, client.InNamespace(c.Namespace)); err != nil {
		return nil, err
	}
	// Newest first: the approver's queue and the history read top-down.
	sort.Slice(l.Items, func(i, j int) bool {
		if !l.Items[i].CreationTimestamp.Equal(&l.Items[j].CreationTimestamp) {
			return l.Items[j].CreationTimestamp.Before(&l.Items[i].CreationTimestamp)
		}
		return l.Items[i].Name < l.Items[j].Name
	})
	return l.Items, nil
}

func (c *Catalog) listRequests(w http.ResponseWriter, r *http.Request, s Session) {
	qs, err := c.requests(r)
	if err != nil {
		serverErr(w, err)
		return
	}
	var since time.Time
	if !decides(s) {
		if since, err = c.holderSince(r.Context(), s); err != nil {
			serverErr(w, err)
			return
		}
	}
	out := []RequestView{}
	for _, q := range qs {
		if !mayReadRequest(&q, s, since) {
			continue
		}
		// ponytail: one GitHub lookup per undecided request with a pull request, on every listing.
		state, note := c.followPR(r.Context(), &q)
		v := requestView(q)
		v.State, v.Note = state, note
		if decides(s) && q.Status.Decision == "" { // read while there is something to decide
			v.Settings = requestSettings(q.Spec.Server)
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func decodeInto(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

// validateRequest checks a request and, when it carries no server name, makes one from the display name (names.go).
// Every error names the form field it belongs to.
func (c *Catalog) validateRequest(r *http.Request, in *RequestInput) error {
	if in.ServerName != "" && !serverNameRE.MatchString(in.ServerName) {
		return badField("serverName", "The server name must be lowercase letters, digits and dashes, starting and ending with a letter or digit, at most 40 characters.")
	}
	if in.DisplayName != "" || in.ServerName == "" {
		var err *fieldError
		if in.DisplayName, err = checkDisplayName("displayName", "name", in.DisplayName); err != nil {
			return err
		}
	}
	switch {
	case in.Image == "" && in.URL == "":
		return badField("image", "Give an image (to run the server in the cluster) or a URL (for a server that already runs elsewhere).")
	case in.Image != "" && in.URL != "":
		return badField("url", "Give either an image or a URL, not both: an image runs the server in the cluster; a URL reaches one already running elsewhere.")
	case in.Image != "" && !digestRE.MatchString(in.Image):
		return badField("image", "Pin the image by digest, like ghcr.io/org/server@sha256:<64 hex characters>. A tag can later point to different code.")
	case hasUserInfo(in.URL):
		return badField("url", "The URL "+noUserInfo+".")
	case in.URL != "" && !validURL(in.URL):
		return badField("url", "The URL must look like https://host/path, without a query string or a fragment (#)."+asciiOnly)
	case in.URL != "" && strings.HasPrefix(in.URL, "http://") && !plainHTTPOK(in.URL):
		return badField("url", "Use https for a server outside the cluster. Plain http is only for services inside the cluster (*.svc).")
	case in.URL != "" && in.Transport == "stdio":
		return badField("transport", "A server reached by URL speaks streamable-http or sse. Choose one of them.")
	case in.Connection != "" && in.URL == "" && in.Transport != "streamable-http" && in.Transport != "sse":
		return badField("connection", "A sign-in for each user needs a server reached by URL, or an image that speaks streamable-http or sse (a stdio server cannot receive a token).")
	case !slices.Contains([]string{"", "stdio", "streamable-http", "sse"}, in.Transport):
		return badField("transport", "The transport must be stdio, streamable-http or sse.")
	case len(in.Reason) > 2000:
		return badField("reason", "The reason is too long: at most 2000 characters (you typed %d).", len(in.Reason))
	}
	if in.Connection != "" {
		var conn v1.Connection
		if err := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: in.Connection}, &conn); apierrors.IsNotFound(err) {
			return badField("connection", "There is no sign-in app named %q. An admin adds apps under Settings, Apps.", in.Connection)
		} else if err != nil {
			return err
		}
	}
	qs, err := c.requests(r)
	if err != nil {
		return err
	}
	taken := func(name string) (bool, error) {
		if name == reservedServerName { // a derived name from the display name "New" gets a suffix
			return true, nil
		}
		var existing v1.Server
		switch err := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: name}, &existing); {
		case err == nil:
			return true, nil
		case !apierrors.IsNotFound(err):
			return false, err
		}
		return slices.ContainsFunc(qs, func(q v1.ServerRequest) bool { return q.Spec.ServerName == name && q.Status.Decision == "" }), nil
	}
	if in.ServerName == reservedServerName {
		return badField("serverName", "The server name %q is reserved: the console page /servers/%s adds a server. Choose another name.", reservedServerName, reservedServerName)
	}
	if in.ServerName != "" && v1.ServerNameRefused(in.ServerName, v1.ServerSpec{Image: in.Image, Transport: defaultTransport(*in)}) {
		return badField("serverName", "The server name %q ends in -proxy or -headless. A server that runs from an image and speaks streamable-http or sse cannot have such a name: its Services would be named like those of another server. Choose another name.", in.ServerName)
	}
	if in.ServerName != "" { // an explicit name (an API call, a script): taken is an error
		if t, err := taken(in.ServerName); err != nil {
			return err
		} else if t {
			return badField("serverName", "A server named %q already exists, or a request for it is waiting for an approver.", in.ServerName)
		}
		return nil
	}
	// A derived name never ends in -proxy or -headless ("Jira Proxy" becomes jira-proxy-k3x9): the plain name would not start as a
	// server with Services (see v1.ServerNameRefused). A suffixed name ends in four random characters.
	candidates := slices.DeleteFunc(nameCandidates(in.DisplayName, 40, "server", randomSuffixes(3)), v1.ReservedServerNameEnding)
	name, err := pickName(candidates, taken)
	if errors.Is(err, errNoFreeName) {
		return badField("displayName", "%s", errNoFreeName.Error())
	}
	in.ServerName = name
	return err
}

// reservedServerName cannot be a server's name: its page (/servers/new) is the page that adds a server.
const reservedServerName = "new"

func defaultTransport(in RequestInput) string {
	switch {
	case in.Transport != "":
		return in.Transport
	case in.URL != "":
		return "streamable-http"
	}
	return "stdio"
}

// createRequest lets anyone signed in ask for a server; nothing runs until an approver approves.
func (c *Catalog) createRequest(w http.ResponseWriter, r *http.Request, s Session) {
	var in RequestInput
	if !decodeInto(w, r, &in) {
		return
	}
	if in.TemporaryFolder != nil {
		writeFieldErr(w, badField("temporaryFolder", "A request cannot ask for a temporary folder. Send the request without it, or ask an admin to add the server."))
		return
	}
	derived := in.ServerName == "" // the console picks the name; with a name from the caller, a taken name is an error
	transport := defaultTransport(in)
	var q *v1.ServerRequest
	for attempt := 0; ; attempt++ {
		if err := c.validateRequest(r, &in); err != nil {
			var fe *fieldError
			if errors.As(err, &fe) {
				writeFieldErr(w, fe)
			} else {
				serverErr(w, err)
			}
			return
		}
		q = &v1.ServerRequest{
			ObjectMeta: metav1.ObjectMeta{GenerateName: in.ServerName + "-", Namespace: c.Namespace, Annotations: map[string]string{requestedByPersonKey: s.Person}},
			Spec: v1.ServerRequestSpec{ServerName: in.ServerName, Reason: in.Reason, RequestedBy: s.Email,
				Server: v1.ServerSpec{Image: in.Image, URL: in.URL, Connection: in.Connection, Transport: transport, DisplayName: in.DisplayName}},
		}
		if err := c.Client.Create(r.Context(), q); err != nil {
			apiErr(w, err)
			return
		}
		// The request has a generated object name, so two requests for one server name do not clash in the API server.
		// Another request for the name may have been written between the check and the create: look again. Of two such
		// requests the one that is older (then the one whose name sorts first) stays; the other is withdrawn, so exactly one
		// waits. The console cannot delete a request, but it may write the status: Withdrawn keeps the request as a record.
		lost, err := c.losesTheName(r, q)
		if err == nil && !lost {
			break
		}
		if err == nil {
			c.withdrawLoser(r, q)
		}
		switch {
		case err != nil:
			serverErr(w, err)
		case !derived:
			writeFieldErr(w, badField("serverName", "A server named %q already exists, or a request for it is waiting for an approver.", in.ServerName))
		case attempt >= 2:
			writeFieldErr(w, badField("displayName", "%s", errNoFreeName.Error()))
		default:
			in.ServerName = "" // pick again
			continue
		}
		return
	}
	slog.Info("server requested", "request", q.Name, "server", in.ServerName, "image", in.Image, "url", in.URL, "connection", in.Connection, "by", s.Email)
	c.recordApp(r.Context(), requestEvent(AppRequested, s, q, in.Reason), q)
	writeJSON(w, http.StatusCreated, requestView(*q))
}

// losesTheName says whether another request for q's server name waits and is as old as q or older. Creation times have one-second
// steps, and the order of names does not follow the order of the writes, so a tie is not broken by name: the later writer always
// sees the earlier one (the client reads the API server, not a cache) and loses, and the earlier one stays. When two writers see
// each other, both lose: a derived name tries again, and a name from the caller is refused, so no duplicate waits.
func (c *Catalog) losesTheName(r *http.Request, q *v1.ServerRequest) (bool, error) {
	qs, err := c.requests(r)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(qs, func(o v1.ServerRequest) bool {
		if o.Name == q.Name || o.Spec.ServerName != q.Spec.ServerName || o.Status.Decision != "" {
			return false
		}
		return !q.CreationTimestamp.Before(&o.CreationTimestamp)
	}), nil
}

// withdrawLoser takes back a request that lost the race for its name, as its requester would have.
func (c *Catalog) withdrawLoser(r *http.Request, q *v1.ServerRequest) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	now := metav1.Now()
	q.Status.Decision, q.Status.DecidedBy, q.Status.DecidedAt = "Withdrawn", q.Spec.RequestedBy, &now
	q.Status.Comment = "Another request for the same server name was made at the same moment."
	if err := c.Client.Status().Update(ctx, q); err != nil {
		slog.Error("server request: could not take back a duplicate", "request", q.Name, "err", err)
	}
}

// pending loads a request that still waits for a decision by someone other than the requester, for the object with
// the UID that the page showed. A refused attempt is recorded as refused (approve-refused or deny-refused).
func (c *Catalog) pending(w http.ResponseWriter, r *http.Request, s Session, refused, uid string) (*v1.ServerRequest, bool) {
	if uid == "" {
		c.recordApp(r.Context(), AppEvent{Action: refused, Actor: s.Email, Role: s.Role, Request: r.PathValue("name"), Reason: "no uid"}, nil)
		writeErr(w, http.StatusBadRequest, "This page is out of date: it did not send the UID of the request. Reload the page, read the request and decide again.")
		return nil, false
	}
	var q v1.ServerRequest
	if !c.loadRequest(w, r, s, refused, &q) {
		return nil, false
	}
	// The page showed this request object. Compare its UID before followPR or any state check: a replacement object
	// with the same name is not this request, and must not be touched.
	if string(q.UID) != uid {
		c.recordApp(r.Context(), requestEvent(refused, s, &q, "request replaced"), &q)
		writeErr(w, http.StatusConflict, "This request was replaced after you opened the page. Reload the page, read the new request and decide again.")
		return nil, false
	}
	if !c.stillWaiting(w, r, s, &q, refused) {
		return nil, false
	}
	// Separation of duties: nobody approves their own request, admins included.
	if strings.EqualFold(q.Spec.RequestedBy, s.Email) {
		c.recordApp(r.Context(), requestEvent(refused, s, &q, "own request"), &q)
		writeErr(w, http.StatusForbidden, "you made this request, so another approver must decide on it")
		return nil, false
	}
	return &q, true
}

// waiting loads a request that still waits for a decision, whoever asks; the refusals are recorded as refused.
func (c *Catalog) waiting(w http.ResponseWriter, r *http.Request, s Session, refused string) (*v1.ServerRequest, bool) {
	var q v1.ServerRequest
	if !c.loadRequest(w, r, s, refused, &q) {
		return nil, false
	}
	if !c.stillWaiting(w, r, s, &q, refused) {
		return nil, false
	}
	return &q, true
}

// loadRequest reads the request named in the path into q and answers 404 or 500 when it cannot.
func (c *Catalog) loadRequest(w http.ResponseWriter, r *http.Request, s Session, refused string, q *v1.ServerRequest) bool {
	if err := c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: r.PathValue("name")}, q); err != nil {
		if apierrors.IsNotFound(err) {
			c.recordApp(r.Context(), AppEvent{Action: refused, Actor: s.Email, Role: s.Role, Request: r.PathValue("name"), Reason: "no such request"}, nil)
			writeErr(w, http.StatusNotFound, "no server request named "+r.PathValue("name"))
		} else {
			serverErr(w, err)
		}
		return false
	}
	return true
}

// stillWaiting checks that request q has no open pull request, no decision and no active claim; the refusals are recorded.
func (c *Catalog) stillWaiting(w http.ResponseWriter, r *http.Request, s Session, q *v1.ServerRequest, refused string) bool {
	state, _ := c.followPR(r.Context(), q)
	if state != "" {
		c.recordApp(r.Context(), requestEvent(refused, s, q, "the pull request is still open"), q)
		writeErr(w, http.StatusConflict, fmt.Sprintf("this request's pull request is still open (%s): approve or deny only after it is merged or closed", q.Status.PullRequest))
		return false
	}
	if q.Status.Decision != "" {
		c.recordApp(r.Context(), requestEvent(refused, s, q, "already "+strings.ToLower(q.Status.Decision)), q)
		writeErr(w, http.StatusConflict, fmt.Sprintf("this request was already %s by %s", strings.ToLower(q.Status.Decision), q.Status.DecidedBy))
		return false
	}
	if by := claimedBy(q); by != "" {
		c.recordApp(r.Context(), requestEvent(refused, s, q, "being approved by "+by), q)
		writeErr(w, http.StatusConflict, "this request is being approved by "+by+" right now; reload in a moment")
		return false
	}
	return true
}

// requestEvent is an event about request q. For a refused action, detail is the reason; otherwise it is the comment.
func requestEvent(action string, s Session, q *v1.ServerRequest, detail string) AppEvent {
	e := AppEvent{Action: action, Actor: s.Email, Role: s.Role, Server: q.Spec.ServerName, Request: q.Name, RequestedBy: q.Spec.RequestedBy,
		Image: q.Spec.Server.Image, URL: q.Spec.Server.URL, PullRequest: q.Status.PullRequest}
	if refusedAction(action) {
		e.Reason = detail
	} else {
		e.Comment = detail
	}
	return e
}

// refuseRequest records a refused decision on the request named name, with what is known of it.
func (c *Catalog) refuseRequest(ctx context.Context, s Session, action, name, reason string) {
	var q v1.ServerRequest
	if err := c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: name}, &q); err != nil {
		c.recordApp(ctx, AppEvent{Action: action, Actor: s.Email, Role: s.Role, Request: name, Reason: reason}, nil)
		return
	}
	c.recordApp(ctx, requestEvent(action, s, &q, reason), &q)
}

// refuseTools records a refused tool approval on the server named name.
func (c *Catalog) refuseTools(ctx context.Context, s Session, name, reason string) {
	var srv v1.Server
	var obj client.Object
	if c.Client.Get(ctx, client.ObjectKey{Namespace: c.Namespace, Name: name}, &srv) == nil {
		obj = &srv
	}
	c.recordApp(ctx, AppEvent{Action: AppToolsRefused, Actor: s.Email, Role: s.Role, Server: name, Reason: reason}, obj)
}

// An approval claims the request before it creates the Server (or opens the pull request): it writes who is approving
// into the request's status (pullRequestBy, with decidedAt as the time and no decision). The write carries the
// resourceVersion that was read, so a deny or withdraw written in between makes the claim fail; one that comes later
// finds the claim (waiting) and is refused. A decision cannot be undone once written (CRD rule), which is why the claim,
// which can be released, comes first. A claim older than claimTTL (the console stopped before it finished) is ignored.
const claimTTL = 10 * time.Minute

// claimedBy is who is approving the request right now, or "".
func claimedBy(q *v1.ServerRequest) string {
	st := q.Status
	if st.Decision != "" || st.PullRequestBy == "" || st.DecidedAt == nil || time.Since(st.DecidedAt.Time) > claimTTL {
		return ""
	}
	return st.PullRequestBy
}

// claim writes the claim for approver s on q. On a conflict (someone decided first) it answers and returns false.
// release puts the status back as it was; call it when the create fails.
func (c *Catalog) claim(w http.ResponseWriter, r *http.Request, s Session, q *v1.ServerRequest) (release func(), ok bool) {
	prev := q.Status
	now := metav1.Now()
	// The branch of an earlier, closed pull request goes too: followPR must not credit this approver for it.
	q.Status.PullRequestBy, q.Status.PullRequestBranch, q.Status.DecidedAt = s.Email, "", &now
	if err := c.Client.Status().Update(r.Context(), q); err != nil {
		q.Status = prev
		if apierrors.IsConflict(err) {
			c.recordApp(r.Context(), requestEvent(AppApproveRefused, s, q, "someone else decided first"), q)
			writeErr(w, http.StatusConflict, "someone else decided on this request first; reload")
		} else {
			apiErr(w, err)
		}
		return nil, false
	}
	return func() {
		// Not the request's context: a client that left must not leave the claim behind.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
		defer cancel()
		q.Status = prev
		if err := c.Client.Status().Update(ctx, q); err != nil {
			slog.Warn("could not release the claim on a server request; it expires by itself", "request", q.Name, "ttl", claimTTL, "err", err)
		}
	}, true
}

// ownServer says whether the Server srv exists, and whether it was made for request q: same request name and same
// request UID. A Server without the UID annotation was made by 0.10.0 or older: it is q's only when also its whole spec
// and the annotations that name the requester are the ones of srv, which this approval would write.
// A lookup that fails is an error: nothing is known.
// Not the request's context: a client that left must not decide the question by leaving.
func (c *Catalog) ownServer(ctx context.Context, srv *v1.Server, q *v1.ServerRequest) (found, ours bool, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var existing v1.Server
	if err := c.Client.Get(ctx, client.ObjectKeyFromObject(srv), &existing); err != nil {
		if apierrors.IsNotFound(err) {
			return false, false, nil
		}
		return false, false, err
	}
	if existing.Annotations[requestKey] != q.Name {
		return true, false, nil
	}
	if uid, ok := existing.Annotations[requestUIDKey]; ok {
		return true, uid == string(q.UID), nil
	}
	return true, equality.Semantic.DeepEqual(existing.Spec, srv.Spec) &&
		existing.Annotations[requestedByKey] == srv.Annotations[requestedByKey] &&
		existing.Annotations[addedByKey] == srv.Annotations[addedByKey], nil
}

// findProposal looks for the open pull request that adds the Server name for request UID, for an approval whose answer
// was lost.
func (c *Catalog) findProposal(ctx context.Context, name, by, uid string) (*PullRequest, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	return c.GitOps.FindProposed(ctx, "add", "Server", name, by, uid)
}

// refuseOtherServer answers 409 when a Server of the request's server name exists but was not made for this request.
func (c *Catalog) refuseOtherServer(w http.ResponseWriter, r *http.Request, s Session, q *v1.ServerRequest) {
	c.recordApp(r.Context(), requestEvent(AppApproveRefused, s, q, "a server with this name already exists for another request"), q)
	writeErr(w, http.StatusConflict, fmt.Sprintf("a server named %q already exists for another request; deny this request", q.Spec.ServerName))
}

// decide records the decision on the request. The request's status can change only once (CRD rule),
// and the resourceVersion check makes a second, concurrent decision fail instead of overwrite.
func (c *Catalog) decide(w http.ResponseWriter, r *http.Request, s Session, q *v1.ServerRequest, decision, comment string) bool {
	now := metav1.Now()
	q.Status = v1.ServerRequestStatus{Decision: decision, DecidedBy: s.Email, DecidedAt: &now, Comment: comment, PullRequest: q.Status.PullRequest}
	if err := c.Client.Status().Update(r.Context(), q); err != nil {
		if apierrors.IsConflict(err) {
			c.recordApp(r.Context(), requestEvent(map[string]string{"Approved": AppApproveRefused, "Denied": AppDenyRefused, "Withdrawn": AppWithdrawRefused}[decision], s, q, "someone else decided first"), q)
			writeErr(w, http.StatusConflict, "someone else decided on this request first; reload")
			return false
		}
		apiErr(w, err)
		return false
	}
	return true
}

// approvalRefusal is the reason a request cannot be approved as it is written, or nil. The request itself cannot be changed
// (its spec is fixed), so the way on is a new request.
func approvalRefusal(q *v1.ServerRequest, ownSecrets []string) *fieldError {
	if hasUserInfo(q.Spec.Server.URL) {
		return badField("url", "The URL of this request "+noUserInfo+". Deny this request, and ask the requester to make a new one without them.")
	}
	if u := q.Spec.Server.URL; u != "" && !validURL(u) {
		return badField("url", "The URL of this request is not a valid address."+asciiOnly+" Deny this request, and ask the requester to make a new one.")
	}
	if v1.ServerNameRefused(q.Spec.ServerName, q.Spec.Server) {
		return badField("serverName", "The server name %q ends in -proxy or -headless. A server that runs from an image and speaks streamable-http or sse cannot have such a name: its Services would be named like those of another server. Deny this request, and ask the requester to make a new request under another name.", q.Spec.ServerName)
	}
	// Only the name of the Secret is named here, never a value.
	if variable, secret, found := v1.ServerOwnSecret(q.Spec.Server, ownSecrets); found {
		return badField("env", "The environment variable %q takes its value from the Secret %q, which Ambit uses itself. A server may not use such a Secret. Deny this request, copy the value into a Secret with another name, and ask for the server again with that Secret.", variable, secret)
	}
	return nil
}

func (c *Catalog) approveRequest(w http.ResponseWriter, r *http.Request, s Session) {
	var in DecisionInput
	if !decodeInto(w, r, &in) {
		return
	}
	// Checked before the claim: the decision is written after the Server exists, and the CRD refuses a longer comment.
	if n := utf8.RuneCountInString(in.Comment); n > 2000 {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("The comment is too long: at most 2000 characters (you typed %d).", n))
		return
	}
	q, ok := c.pending(w, r, s, AppApproveRefused, in.UID)
	if !ok {
		return
	}
	// The rules of the request form, again: a request made before an upgrade, or with kubectl, never met them.
	own := c.OwnSecrets
	if q.Spec.Server.Env != nil { // the Secrets that Models and Connections name are Ambit's own, whatever their names
		var models v1.ModelList
		var conns v1.ConnectionList
		if err := c.Client.List(r.Context(), &models, client.InNamespace(c.Namespace)); err != nil {
			serverErr(w, err)
			return
		}
		if err := c.Client.List(r.Context(), &conns, client.InNamespace(c.Namespace)); err != nil {
			serverErr(w, err)
			return
		}
		own = append(slices.Clone(own), v1.ReferencedSecrets(models.Items, conns.Items)...)
	}
	if fe := approvalRefusal(q, own); fe != nil {
		c.recordApp(r.Context(), requestEvent(AppApproveRefused, s, q, fe.Msg), q)
		writeFieldErr(w, fe)
		return
	}
	srv := &v1.Server{
		ObjectMeta: metav1.ObjectMeta{Name: q.Spec.ServerName, Namespace: c.Namespace, Annotations: map[string]string{
			requestedByKey: q.Spec.RequestedBy, approvedByKey: s.Email, requestKey: q.Name, requestUIDKey: string(q.UID)}},
		Spec: q.Spec.Server,
	}
	// The public front door and the temporary folder are an admin's decisions, never part of what a person asked for: a
	// request written with kubectl cannot put its server on the internet, or give it a folder, through an approval.
	srv.Spec.FrontDoor = nil
	srv.Spec.TemporaryFolder = nil
	// Nobody approves what the page does not show. In GitOps mode the pull request shows the whole Server.
	if c.GitOps == nil {
		unshown, err := unshownSettings(srv.Spec)
		if err != nil {
			serverErr(w, err)
			return
		}
		if len(unshown) > 0 {
			msg := "This request has settings that the console does not show (" + strings.Join(unshown, ", ") + "), so it cannot be approved here. Upgrade the console, or deny the request."
			c.recordApp(r.Context(), requestEvent(AppApproveRefused, s, q, msg), q)
			writeErr(w, http.StatusConflict, msg)
			return
		}
	}
	if c.GitOps != nil {
		// GitOps mode: approval opens the pull request; merging it is the second review, and the
		// Server appears when Argo CD syncs.
		manifest, err := Manifest("Server", srv.Name, srv.Labels, srv.Annotations, srv.Spec)
		if err != nil {
			serverErr(w, err)
			return
		}
		release, ok := c.claim(w, r, s, q)
		if !ok {
			return
		}
		pr, err := c.GitOps.ProposeForRequest(r.Context(), "add", "Server", "servers", srv.Name, s.Email, string(q.UID), manifest)
		var invalid *InvalidChange
		if err != nil && !errors.Is(err, ErrAlreadyInRepo) && !errors.Is(err, ErrNameRace) && !errors.As(err, &invalid) {
			// The pull request may be committed although the answer was lost: look for it before the claim is released (#526).
			found, ferr := c.findProposal(r.Context(), srv.Name, s.Email, string(q.UID))
			switch {
			case errors.Is(ferr, ErrProposalForOtherRequest):
				release()
				c.recordApp(r.Context(), requestEvent(AppApproveRefused, s, q, "another pull request adds this server for another request"), q)
				writeErr(w, http.StatusConflict, "Another pull request in "+c.GitOps.Repository+" already adds "+srv.Name+" for another request. Wait for it to be merged or closed, then approve again, or deny this request.")
				return
			case ferr != nil:
				// Not known whether it exists: the claim stays and ends by itself, so no deny can succeed beside a pull request.
				writeErr(w, http.StatusBadGateway, "could not tell whether the pull request in "+c.GitOps.Repository+" was opened ("+err.Error()+"); this request stays claimed for up to "+claimTTL.String()+" and then waits again")
				return
			case found != nil:
				pr, err = *found, nil
			}
		}
		if err != nil {
			release()
			if errors.Is(err, ErrAlreadyInRepo) {
				c.recordApp(r.Context(), requestEvent(AppApproveRefused, s, q, "the repository already has a file for this server"), q)
				writeErr(w, http.StatusConflict, inRepoMessage(c.GitOps.Repository, srv.Name, "deny this request"))
				return
			}
			if errors.Is(err, ErrNameRace) {
				// Another pull request adds this server and was opened first; ours is closed. It is not this approval's: the
				// lookup of a lost answer must not link the request to it.
				c.recordApp(r.Context(), requestEvent(AppApproveRefused, s, q, "another pull request already adds this server"), q)
				writeErr(w, http.StatusConflict, "Another pull request in "+c.GitOps.Repository+" already adds "+srv.Name+". Wait for it to be merged or closed, then approve again, or deny this request.")
				return
			}
			writeErr(w, http.StatusBadGateway, "could not open a pull request in "+c.GitOps.Repository+": "+err.Error())
			return
		}
		// The decision stays empty until the pull request is merged (followPR); the claim ends here.
		q.Status.PullRequest, q.Status.PullRequestBranch, q.Status.PullRequestBy, q.Status.Comment, q.Status.DecidedAt = pr.URL, pr.Branch, s.Email, in.Comment, nil
		if err := c.Client.Status().Update(r.Context(), q); err != nil {
			if apierrors.IsConflict(err) {
				c.recordApp(r.Context(), requestEvent(AppApproveRefused, s, q, "someone else decided first"), q)
				writeErr(w, http.StatusConflict, "someone else decided on this request first; reload")
				return
			}
			apiErr(w, err)
			return
		}
		slog.Info("server request approved; pull request opened, waiting for the merge", "request", q.Name, "server", srv.Name, "approvedBy", s.Email, "url", pr.URL)
		c.recordApp(r.Context(), requestEvent(AppPullRequestOpened, s, q, in.Comment), q)
		writeJSON(w, http.StatusAccepted, Proposed{PullRequest: pr})
		return
	}
	release, ok := c.claim(w, r, s, q)
	if !ok {
		return
	}
	if err := c.Client.Create(r.Context(), srv); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			// The Server may be written although the answer was lost: look it up before the claim is released (#526).
			found, ours, lerr := c.ownServer(r.Context(), srv, q)
			if lerr != nil {
				// Not known whether it exists: the claim stays and ends by itself, so no deny can succeed beside the Server.
				writeErr(w, http.StatusBadGateway, "could not tell whether the server was created ("+err.Error()+"); this request stays claimed for up to "+claimTTL.String()+" and then waits again")
				return
			}
			if !found {
				release()
				apiErr(w, err)
				return
			}
			if !ours {
				release()
				c.refuseOtherServer(w, r, s, q)
				return
			}
			slog.Warn("the answer to the create of a server was lost, but the server exists; the approval goes on", "request", q.Name, "server", srv.Name, "err", err)
		} else {
			// A retry after the status update failed finds its own Server; anything else is a real clash. A Server that cannot be
			// read is not known to be a clash: the claim stays.
			found, ours, lerr := c.ownServer(r.Context(), srv, q)
			if lerr != nil {
				writeErr(w, http.StatusBadGateway, "could not read the server that exists under this name ("+lerr.Error()+"); this request stays claimed for up to "+claimTTL.String()+" and then waits again")
				return
			}
			if !found || !ours {
				release()
				c.refuseOtherServer(w, r, s, q)
				return
			}
		}
	}
	if !c.decide(w, r, s, q, "Approved", in.Comment) {
		return
	}
	slog.Info("server request approved", "request", q.Name, "server", q.Spec.ServerName, "image", q.Spec.Server.Image,
		"requestedBy", q.Spec.RequestedBy, "approvedBy", s.Email)
	c.recordApp(r.Context(), requestEvent(AppApproved, s, q, in.Comment), q)
	writeJSON(w, http.StatusOK, requestView(*q))
}

// withdrawRequest lets the requester take back a request that still waits. It is recorded like a decision (Withdrawn),
// so the request stays as the record. Only the requester may withdraw: an approver who disagrees denies.
func (c *Catalog) withdrawRequest(w http.ResponseWriter, r *http.Request, s Session) {
	var in DecisionInput
	if !decodeInto(w, r, &in) {
		return
	}
	// Whose request it is comes before every other check: a person who may not read the request learns nothing about it, and
	// gets the answer of a name that does not exist. A request that cannot be read stops here.
	since, err := c.holderSince(r.Context(), s)
	if err != nil {
		serverErr(w, err)
		return
	}
	var other v1.ServerRequest
	err = c.Client.Get(r.Context(), client.ObjectKey{Namespace: c.Namespace, Name: r.PathValue("name")}, &other)
	if err != nil && !apierrors.IsNotFound(err) {
		serverErr(w, err)
		return
	}
	if err == nil && !ownRequest(&other, s, since) {
		c.recordApp(r.Context(), requestEvent(AppWithdrawRefused, s, &other, "not the requester"), &other)
		if !mayReadRequest(&other, s, since) {
			writeErr(w, http.StatusNotFound, "no server request named "+r.PathValue("name"))
			return
		}
		writeErr(w, http.StatusForbidden, "only the person who asked can withdraw it")
		return
	}
	q, ok := c.waiting(w, r, s, AppWithdrawRefused)
	if !ok {
		return
	}
	if !c.decide(w, r, s, q, "Withdrawn", in.Comment) {
		return
	}
	slog.Info("server request withdrawn", "request", q.Name, "server", q.Spec.ServerName, "by", s.Email)
	c.recordApp(r.Context(), requestEvent(AppWithdrawn, s, q, in.Comment), q)
	writeJSON(w, http.StatusOK, requestView(*q))
}

// addServer lets an admin add a server directly, with no second person: the power an admin already has with kubectl,
// written to Audit as "added" so it shows. In GitOps mode it opens the pull request instead. A request from anyone else
// still needs another approver (createRequest).
func (c *Catalog) addServer(w http.ResponseWriter, r *http.Request, s Session) {
	if s.Role != RoleAdmin {
		// The server name is best effort: the refusal does not depend on the body.
		var asked RequestInput
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&asked)
		if !serverNameRE.MatchString(asked.ServerName) {
			asked.ServerName = ""
		}
		c.recordApp(r.Context(), AppEvent{Action: AppAddRefused, Actor: s.Email, Role: s.Role, Server: asked.ServerName, Reason: "role " + s.Role + " may not add servers directly"}, nil)
		writeErr(w, http.StatusForbidden, "only admins can add a server directly; ask for it with a server request")
		return
	}
	var in RequestInput
	if !decodeInto(w, r, &in) {
		return
	}
	if err := c.validateRequest(r, &in); err != nil {
		var fe *fieldError
		if errors.As(err, &fe) {
			writeFieldErr(w, fe)
		} else {
			serverErr(w, err)
		}
		return
	}
	srv := &v1.Server{
		ObjectMeta: metav1.ObjectMeta{Name: in.ServerName, Namespace: c.Namespace, Annotations: map[string]string{addedByKey: s.Email}},
		Spec: v1.ServerSpec{Image: in.Image, URL: in.URL, Connection: in.Connection, Transport: defaultTransport(in), DisplayName: in.DisplayName,
			TemporaryFolder: in.TemporaryFolder},
	}
	ev := AppEvent{Action: AppAdded, Actor: s.Email, Role: s.Role, Server: in.ServerName, Image: in.Image, URL: in.URL, Comment: in.Reason}
	if c.GitOps != nil {
		manifest, err := Manifest("Server", srv.Name, srv.Labels, srv.Annotations, srv.Spec)
		if err != nil {
			serverErr(w, err)
			return
		}
		pr, err := c.GitOps.Propose(r.Context(), "add", "Server", "servers", srv.Name, s.Email, manifest)
		if errors.Is(err, ErrAlreadyInRepo) {
			writeErr(w, http.StatusConflict, inRepoMessage(c.GitOps.Repository, srv.Name, "choose another name"))
			return
		}
		if errors.Is(err, ErrNameRace) {
			writeErr(w, http.StatusConflict, "Another pull request in "+c.GitOps.Repository+" already adds "+srv.Name+". Wait for it, or choose another name.")
			return
		}
		var invalid *InvalidChange
		if errors.As(err, &invalid) {
			writeErr(w, http.StatusBadRequest, invalid.Error())
			return
		}
		if err != nil {
			writeErr(w, http.StatusBadGateway, "could not open a pull request in "+c.GitOps.Repository+": "+err.Error())
			return
		}
		ev.PullRequest = pr.URL
		slog.Info("server added directly; pull request opened", "server", srv.Name, "by", s.Email, "url", pr.URL)
		c.recordApp(r.Context(), ev, nil)
		writeJSON(w, http.StatusAccepted, Proposed{PullRequest: pr})
		return
	}
	if err := c.Client.Create(r.Context(), srv); err != nil {
		if apierrors.IsAlreadyExists(err) {
			writeErr(w, http.StatusConflict, fmt.Sprintf("a server named %q already exists", srv.Name))
			return
		}
		apiErr(w, err)
		return
	}
	slog.Info("server added directly", "server", srv.Name, "image", in.Image, "url", in.URL, "connection", in.Connection, "by", s.Email)
	c.recordApp(r.Context(), ev, srv)
	writeJSON(w, http.StatusCreated, map[string]string{"name": srv.Name})
}

func (c *Catalog) denyRequest(w http.ResponseWriter, r *http.Request, s Session) {
	var in DecisionInput
	if !decodeInto(w, r, &in) {
		return
	}
	q, ok := c.pending(w, r, s, AppDenyRefused, in.UID)
	if !ok {
		return
	}
	if !c.decide(w, r, s, q, "Denied", in.Comment) {
		return
	}
	slog.Info("server request denied", "request", q.Name, "server", q.Spec.ServerName, "by", s.Email)
	c.recordApp(r.Context(), requestEvent(AppDenied, s, q, in.Comment), q)
	writeJSON(w, http.StatusOK, requestView(*q))
}

// myAccess lists what the rules grant the signed-in user, by groups or by email. Both come from the console
// sign-in; the gateway checks the client's own token or key, which normally match.
func (c *Catalog) myAccess(w http.ResponseWriter, r *http.Request, s Session) {
	models, rules, err := c.load(r)
	if err != nil {
		serverErr(w, err)
		return
	}
	servers, err := c.servers(r)
	if err != nil {
		serverErr(w, err)
		return
	}
	out := MyAccess{Groups: nonNil(s.Groups), Models: []string{}, Servers: []ServerAccess{}}
	bySrv := map[string]*ServerAccess{}
	for _, ar := range rules {
		if !ruleApplies(ar.Spec, s) {
			continue
		}
		for _, m := range ar.Spec.Models {
			if slices.ContainsFunc(models, func(x v1.Model) bool { return x.Name == m }) && !slices.Contains(out.Models, m) {
				out.Models = append(out.Models, m)
			}
		}
		for _, sa := range ar.Spec.Servers {
			if !slices.ContainsFunc(servers, func(x v1.Server) bool { return x.Name == sa.Name }) {
				continue
			}
			a := bySrv[sa.Name]
			if a == nil {
				a = &ServerAccess{Server: sa.Name, Tools: []string{}}
				bySrv[sa.Name] = a
			}
			a.Rules = append(a.Rules, ar.Name)
			a.AllTools = a.AllTools || len(sa.Tools) == 0
			for _, t := range sa.Tools {
				if !slices.Contains(a.Tools, t) {
					a.Tools = append(a.Tools, t)
				}
			}
		}
	}
	sort.Strings(out.Models)
	for _, a := range bySrv {
		sort.Strings(a.Tools)
		out.Servers = append(out.Servers, *a)
	}
	sort.Slice(out.Servers, func(i, j int) bool { return out.Servers[i].Server < out.Servers[j].Server })
	writeJSON(w, http.StatusOK, out)
}
