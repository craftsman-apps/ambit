package controller

import (
	"cmp"
	"slices"
	"strings"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/pricing"
	"k8s.io/apimachinery/pkg/api/meta"
)

// PersonGrant is one way one AccessRule lets a person in.
type PersonGrant struct {
	Rule  string `json:"rule"`
	Via   string `json:"via"` // "everyone", "group" or "address"
	Group string `json:"group,omitempty"`
	// Limited: the rule lets the tool be called only with certain arguments.
	Limited bool `json:"limited,omitempty"`
}

// PersonServer is what a person may use of one server.
type PersonServer struct {
	All   []PersonGrant            // the grants of every tool
	Tools map[string][]PersonGrant // the grants of a tool that a rule names
}

// PersonAccess is what the rules let one person use, and why. Models includes the ModelRouters.
type PersonAccess struct {
	Models  map[string][]PersonGrant
	Servers map[string]PersonServer
}

// grantsOf are the ways a lets the person in; none when it does not. It decides as CEL(a) does for a person.
func grantsOf(a Access, rule, email string, groups []string) []PersonGrant {
	a = normalize(a)
	var out []PersonGrant
	if a.AllSignedIn {
		out = append(out, PersonGrant{Rule: rule, Via: "everyone"})
	}
	for _, g := range a.Groups {
		if slices.Contains(groups, g) {
			out = append(out, PersonGrant{Rule: rule, Via: "group", Group: g})
		}
	}
	if email != "" && slices.Contains(a.Users, email) {
		out = append(out, PersonGrant{Rule: rule, Via: "address"})
	}
	return out
}

// PersonAccessInput is the person and the objects that the reconciler compiles the gateway policy from.
type PersonAccessInput struct {
	Models  []v1.Model
	Routers []v1.ModelRouter
	Servers []v1.Server
	Conns   []v1.Connection
	Rules   []v1.AccessRule // with their status: it says which limited grants the controller left out
	// OwnSecrets are the Secrets that the install's values give to Ambit itself (AMBIT_OWN_SECRETS).
	OwnSecrets []string
	// DollarGroups are the groups with a dollar budget while limits are on; a model without a price is refused to them.
	DollarGroups []string
	Email        string
	Groups       []string
}

// PersonAccessOf is Compile read for one person: the same merge of rules and the same Servers, one rule at a time, so that
// each grant names its rule. The gateway policy allows the union of the rules, which is what the lists add up to. Audit
// mode, in which nothing is refused by a rule, is not read here.
func PersonAccessOf(in PersonAccessInput) PersonAccess {
	models, routers, email, groups := in.Models, in.Routers, in.Email, in.Groups
	out := PersonAccess{Models: map[string][]PersonGrant{}, Servers: map[string]PersonServer{}}
	known := map[string]bool{}
	refuseUnpriced := slices.ContainsFunc(in.DollarGroups, func(g string) bool { return slices.Contains(groups, g) })
	prices := pricing.ByModel(models)
	for _, m := range models {
		if _, priced := prices[m.Spec.Model]; priced || !refuseUnpriced {
			known[m.Name] = true
		}
	}
	for _, r := range routers {
		known[r.Name] = true
	}
	kept, _ := BindServers(in.Servers, in.Conns)
	kept, _ = RefuseOwnSecrets(kept, append(slices.Clone(in.OwnSecrets), v1.ReferencedSecrets(models, in.Conns)...))
	kept, _ = GateFrontDoor(kept)
	kept = slices.DeleteFunc(slices.Clone(kept), func(s v1.Server) bool { _, ok := target(s); return !ok || !joins(s) })
	sorted := slices.Clone(in.Rules)
	for i, r := range sorted {
		if c := meta.FindStatusCondition(r.Status.Conditions, "Ready"); c != nil && c.Reason == reasonArgumentLimits {
			without, _ := WithoutArgumentLimits(sorted[i : i+1])
			sorted[i] = without[0]
		}
	}
	slices.SortFunc(sorted, func(a, b v1.AccessRule) int { return cmp.Compare(a.Name, b.Name) })
	for _, r := range sorted {
		if grants := grantsOf(merge(Access{}, r.Spec), r.Name, email, groups); len(grants) > 0 {
			names := slices.Clone(r.Spec.Models)
			slices.Sort(names)
			for _, name := range slices.Compact(names) {
				if known[name] {
					out.Models[name] = append(out.Models[name], grants...)
				}
			}
		}
		for name, a := range accessByServer(kept, []v1.AccessRule{r}) {
			s := out.Servers[name]
			if s.Tools == nil {
				s.Tools = map[string][]PersonGrant{}
			}
			grantsFor := func(x Access, tool string) []PersonGrant {
				grants := grantsOf(x, r.Name, email, groups)
				for i := range grants {
					grants[i].Limited = limitedGrant(r.Spec, name, tool)
				}
				return grants
			}
			s.All = append(s.All, grantsFor(a.all, "")...)
			for tool, x := range a.tools {
				if grants := grantsFor(x, tool); len(grants) > 0 {
					s.Tools[tool] = append(s.Tools[tool], grants...)
				}
			}
			if len(s.All) > 0 || len(s.Tools) > 0 {
				out.Servers[name] = s
			}
		}
	}
	// A router answers only through a model: one whose default and served routes are all closed to the person refuses every
	// request. A router that the gateway does not serve answers nobody (its status says so).
	byObject := map[string]v1.Model{}
	for _, m := range models {
		byObject[m.Name] = m
	}
	for _, r := range routers {
		ready := meta.FindStatusCondition(r.Status.Conditions, "Ready")
		served := ready == nil || !slices.Contains(unservedRouter, ready.Reason)
		classified := r.Spec.Classifier.Type == "LLM" && (ready == nil || !strings.Contains(ready.Message, msgNoClassifier))
		routes, _, _, _ := keptRoutes(r, byObject, classified)
		usable := len(out.Models[r.Spec.Default]) > 0 ||
			slices.ContainsFunc(routes, func(rt v1.RouterRoute) bool { return len(out.Models[rt.Model]) > 0 })
		if !served || !usable {
			delete(out.Models, r.Name)
		}
	}
	return out
}

// limitedGrant says whether every entry of the rule that gives the tool of the server ("" for all tools) has argument limits.
func limitedGrant(spec v1.AccessRuleSpec, server, tool string) bool {
	limited := false
	for _, sa := range spec.Servers {
		if sa.Name != server || tool == "" && len(sa.Tools) > 0 || tool != "" && !slices.Contains(sa.Tools, tool) {
			continue
		}
		if len(sa.Arguments) == 0 {
			return false
		}
		limited = true
	}
	return limited
}
