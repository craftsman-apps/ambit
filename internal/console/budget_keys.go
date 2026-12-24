package console

import (
	"strings"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	limitlist "github.com/craftsman-apps/ambit/internal/budget"
)

// keyPattern is one way a limit of a Budget writes a counter key in the current window: a group limit writes one exact key,
// a person limit writes a prefix, the person and the window's suffix. Patterns are built from every effective Budget so that
// a reader can tell which group a key belongs to (issue #1259).
type keyPattern struct {
	group  string
	scope  string // "group" or "user"
	limit  limitlist.Limit
	exact  string // group scope only
	prefix string // user scope only: through "<UserKey>_"
	suffix string // "_<window start>"
}

func patternsOf(effective []v1.Budget, now time.Time) []keyPattern {
	limits := limitlist.Compile(effective)
	var out []keyPattern
	add := func(group string, l limitlist.Limit) {
		suffix := suffixOf(l.Window, now)
		p := keyPattern{group: group, scope: l.Scope, limit: l, suffix: suffix}
		if l.Scope == "group" {
			p.exact = l.Key(budgetDomain, group, "", now)
		} else {
			p.prefix = strings.TrimSuffix(l.Key(budgetDomain, group, "", now), suffix)
		}
		out = append(out, p)
	}
	// The Budgets page shows today's people and spend of every group, also when the Budget has no daily limit of that kind.
	today := []limitlist.Limit{
		{Scope: "group", What: limitlist.Requests, Window: limitlist.Day, GroupKey: "group"},
		{Scope: "user", What: limitlist.Requests, Window: limitlist.Day, GroupKey: "group", UserKey: "user"},
		{Scope: "group", What: limitlist.Dollars, Window: limitlist.Day, GroupKey: "spend_group", UnitsPerDollar: 100000},
		{Scope: "user", What: limitlist.Dollars, Window: limitlist.Day, GroupKey: "spend_group", UserKey: "spend_user", UnitsPerDollar: 100000},
	}
	for _, b := range effective {
		for _, l := range limits[b.Spec.Group] {
			add(b.Spec.Group, l)
		}
		for _, l := range today {
			add(b.Spec.Group, l)
		}
	}
	return out
}

// match says whether key is a key of this pattern and returns the person part of a person limit ("" for a group limit).
func (p keyPattern) match(key string) (string, bool) {
	if p.scope == "group" {
		return "", key == p.exact
	}
	rest, ok := strings.CutPrefix(key, p.prefix)
	if !ok {
		return "", false
	}
	user, ok := strings.CutSuffix(rest, p.suffix)
	if !ok || user == "" {
		return "", false
	}
	return user, true
}

// assignCounters gives each key to one group: among the Budgets whose limits can write that key, the group with the longest
// name takes it. A group name can run into another group's name, user key and person (for example a group
// "eng_spend_week_user_ops" next to "eng"); the longer group name gets the key, so a person never appears on another group's
// card.
func assignCounters(raw counters, effective []v1.Budget, now time.Time) map[string]counters {
	patterns := patternsOf(effective, now)
	out := map[string]counters{}
	for key, value := range raw {
		owner, longest := "", -1
		for _, p := range patterns {
			if _, ok := p.match(key); !ok || len(p.group) <= longest {
				continue
			}
			owner, longest = p.group, len(p.group)
		}
		if owner == "" {
			continue
		}
		if out[owner] == nil {
			out[owner] = counters{}
		}
		out[owner][key] = value
	}
	return out
}

// keyIsMine says whether key can only be written by this group's limit l for this person ("" for a group limit) and by no
// other limit of any effective Budget. A group name or email with underscores can make two keys of different groups or people
// equal; the count under such a key may belong to someone else, so callers show the use as unknown.
func keyIsMine(patterns []keyPattern, key, group string, l limitlist.Limit, user string) bool {
	self := false
	for _, p := range patterns {
		u, ok := p.match(key)
		if !ok {
			continue
		}
		if p.group == group && sameLimitKey(p.limit, l) && u == user {
			self = true
			continue
		}
		return false
	}
	return self
}

func sameLimitKey(a, b limitlist.Limit) bool {
	return a.Scope == b.Scope && a.What == b.What && a.Window == b.Window && a.GroupKey == b.GroupKey && a.UserKey == b.UserKey
}
