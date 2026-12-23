package console

import (
	"slices"
	"strings"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/identity"
)

// Who sees what in the console API (docs/console.md). An admin gets every answer in full. Everyone else gets the answers
// that are made here. Each is its own type with only the allowed fields, so a field that is added to a full answer is not
// shown until somebody adds it here too. views_test.go compares the complete answers for each kind of reader.

func seesAll(s Session) bool { return s.Role == RoleAdmin }

// decides says whether the person decides on server requests: they read every request.
func decides(s Session) bool { return s.Role == RoleApprover || s.Role == RoleAdmin }

// mayReadRequest: your own requests, and every request when you decide on them.
func mayReadRequest(q *v1.ServerRequest, s Session) bool {
	return decides(s) || strings.EqualFold(q.Spec.RequestedBy, s.Email)
}

// ruleApplies says whether the rule lets the signed-in person in: everyone, one of their groups, or their email address.
func ruleApplies(spec v1.AccessRuleSpec, s Session) bool {
	return spec.AllSignedIn || len(ownGroups(spec.Groups, s)) > 0 || len(ownUsers(spec.Users, s)) > 0
}

// ownGroups are the groups in the list that the person is a member of.
func ownGroups(groups []string, s Session) []string {
	out := []string{}
	for _, g := range groups {
		if slices.Contains(s.Groups, g) {
			out = append(out, g)
		}
	}
	return out
}

// ownUsers is the person's own address when the list has it, and nobody else's.
func ownUsers(users []string, s Session) []string {
	email, ok := identity.CanonicalEmail(s.Email)
	if ok && slices.Contains(users, email) {
		return []string{email}
	}
	return []string{}
}

// CatalogModel is a model as a person who is not an admin reads it.
type CatalogModel struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Model       string `json:"model"`
	Provider    string `json:"provider"`
	// AllowedGroups and AllowedUsers hold the reader's own groups and address only. Both empty (and AllSignedIn false) means
	// "not open to you", which says nothing about other people.
	AllowedGroups []string       `json:"allowedGroups"`
	AllowedUsers  []string       `json:"allowedUsers"`
	AllSignedIn   bool           `json:"allSignedIn"`
	Ready         string         `json:"ready"`
	Price         *v1.ModelPrice `json:"price"`
}

func catalogModel(v ModelView, s Session) CatalogModel {
	return CatalogModel{Name: v.Name, DisplayName: v.DisplayName, Model: v.Model, Provider: v.Provider,
		AllowedGroups: ownGroups(v.AllowedGroups, s), AllowedUsers: ownUsers(v.AllowedUsers, s), AllSignedIn: v.AllSignedIn, Ready: v.Ready, Price: v.Price}
}

// CatalogRule is a rule that applies to the reader: who it lets in (of the reader's own names) and what it opens.
type CatalogRule struct {
	Name        string            `json:"name"`
	DisplayName string            `json:"displayName"`
	Groups      []string          `json:"groups"`
	Users       []string          `json:"users"`
	AllSignedIn bool              `json:"allSignedIn"`
	Models      []string          `json:"models"`
	Servers     []v1.ServerAccess `json:"servers"`
	Ready       string            `json:"ready"`
	GitManaged  bool              `json:"gitManaged"`
}

func catalogRule(v RuleView, s Session) CatalogRule {
	return CatalogRule{Name: v.Name, DisplayName: v.DisplayName, Groups: ownGroups(v.Groups, s), Users: ownUsers(v.Users, s),
		AllSignedIn: v.AllSignedIn, Models: v.Models, Servers: v.Servers, Ready: v.Ready, GitManaged: v.GitManaged}
}

// CatalogTool is an approved tool: its approved text and the server's own hints.
type CatalogTool struct {
	Name            string `json:"name"`
	Description     string `json:"description,omitempty"`
	ReadOnlyHint    *bool  `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
}

// CatalogServer is a server as a person who is not an admin reads it: no address, image, status text, person or
// unapproved tool text.
type CatalogServer struct {
	Name        string        `json:"name"`
	DisplayName string        `json:"displayName"`
	Connection  string        `json:"connection"`
	Transport   string        `json:"transport"`
	Ready       string        `json:"ready"`
	Tools       []CatalogTool `json:"tools"` // without the tools that wait for approval
	// ChangedTools are approved tools that changed since; NewTools counts the ones that were never approved, whose names are
	// not approved text.
	ChangedTools    []string   `json:"changedTools"`
	NewTools        int        `json:"newTools"`
	ToolsRead       string     `json:"toolsRead,omitempty"`
	ToolsReadReason string     `json:"toolsReadReason,omitempty"`
	ToolsReadAt     *time.Time `json:"toolsReadAt,omitempty"`
	GitManaged      bool       `json:"gitManaged"`
	ToolPinningOff  bool       `json:"toolPinningOff"`
	FrontDoor       bool       `json:"frontDoor"`
	Rules           []string   `json:"rules"` // the rules that apply to the reader
}

// catalogServer reduces v, the full view of srv. rules are the names of the rules that apply to the reader and name it.
func catalogServer(srv v1.Server, v ServerView, rules []string) CatalogServer {
	out := CatalogServer{Name: v.Name, DisplayName: v.DisplayName, Connection: v.Connection, Transport: v.Transport, Ready: v.Ready,
		Tools: []CatalogTool{}, ChangedTools: []string{}, ToolsRead: v.ToolsRead, ToolsReadReason: v.ToolsReadReason, ToolsReadAt: v.ToolsReadAt,
		GitManaged: v.GitManaged, ToolPinningOff: v.ToolPinningOff, FrontDoor: v.FrontDoor, Rules: rules}
	approved := map[string]bool{}
	for _, p := range srv.Status.ApprovedTools {
		approved[p.Name] = true
	}
	counted := map[string]bool{}
	for _, t := range v.Tools {
		switch {
		case !slices.Contains(v.ChangedTools, t.Name):
			out.Tools = append(out.Tools, CatalogTool{Name: t.Name, Description: t.Description, ReadOnlyHint: t.ReadOnlyHint, DestructiveHint: t.DestructiveHint})
		case counted[t.Name]: // a name can be listed twice
		case approved[t.Name]:
			out.ChangedTools = append(out.ChangedTools, t.Name)
		default:
			out.NewTools++
		}
		counted[t.Name] = true
	}
	return out
}

// CatalogConfig is Config for a person who does not decide on anything: without the Git repository and branch, which only
// the pages of admins and approvers name.
type CatalogConfig struct {
	Mode         string `json:"mode"`
	Namespace    string `json:"namespace"`
	AccessMode   string `json:"accessMode"`
	ModeSince    string `json:"modeSince,omitempty"`
	RulesVersion string `json:"rulesVersion,omitempty"`
	RulesSince   string `json:"rulesSince,omitempty"`
	Version      string `json:"version,omitempty"`
	TestCalls    bool   `json:"testCalls,omitempty"`
	TestModels   bool   `json:"testModels,omitempty"`
}

func catalogConfig(c Config) CatalogConfig {
	return CatalogConfig{Mode: c.Mode, Namespace: c.Namespace, AccessMode: c.AccessMode, ModeSince: c.ModeSince, RulesVersion: c.RulesVersion,
		RulesSince: c.RulesSince, Version: c.Version, TestCalls: c.TestCalls, TestModels: c.TestModels}
}

// Why a grant is broken. The text of a failed renewal also holds what the provider or the network said, which can name an
// address inside the installation: everyone but an admin reads only the kind.
const (
	grantServerChanged = "the app's server changed; reconnect"
	grantNotRenewable  = "access expired and the app gave no way to renew it; reconnect"
	grantRefused       = "the provider refused to renew access"
)

func grantErrorFor(s Session, msg string) string {
	switch {
	case seesAll(s), msg == "", msg == grantServerChanged, msg == grantNotRenewable:
		return msg
	case strings.HasPrefix(msg, grantRefused):
		return grantRefused + "; reconnect"
	}
	return "the connection is broken; reconnect"
}
