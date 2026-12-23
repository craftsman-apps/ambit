package controller

import (
	"cmp"
	"slices"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// PersonGrant is one way one AccessRule lets a person in.
type PersonGrant struct {
	Rule  string `json:"rule"`
	Via   string `json:"via"` // "everyone", "group" or "address"
	Group string `json:"group,omitempty"`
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

// PersonAccessOf is Compile read for one person: the same merge of rules and the same Servers, one rule at a time, so that
// each grant names its rule. The gateway policy allows the union of the rules, which is what the lists add up to.
func PersonAccessOf(models []v1.Model, routers []string, servers []v1.Server, conns []v1.Connection, rules []v1.AccessRule, email string, groups []string) PersonAccess {
	out := PersonAccess{Models: map[string][]PersonGrant{}, Servers: map[string]PersonServer{}}
	known := map[string]bool{}
	for _, m := range models {
		known[m.Name] = true
	}
	for _, name := range routers {
		known[name] = true
	}
	kept, _ := BindServers(servers, conns)
	kept = slices.DeleteFunc(slices.Clone(kept), func(s v1.Server) bool { _, ok := target(s); return !ok })
	sorted := slices.Clone(rules)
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
			s.All = append(s.All, grantsOf(a.all, r.Name, email, groups)...)
			for tool, x := range a.tools {
				if grants := grantsOf(x, r.Name, email, groups); len(grants) > 0 {
					s.Tools[tool] = append(s.Tools[tool], grants...)
				}
			}
			if len(s.All) > 0 || len(s.Tools) > 0 {
				out.Servers[name] = s
			}
		}
	}
	return out
}
