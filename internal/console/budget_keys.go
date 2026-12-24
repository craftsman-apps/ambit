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
	group    string
	scope    string // "group" or "user"
	limit    limitlist.Limit
	exact    string // group scope only
	prefix   string // user scope only: through "<UserKey>_"
	suffix   string // "_<window start>"
	display  bool   // one of the four daily patterns read for display only, not a limit of the Budget
	enforced bool   // the gateway takes the limits of this Budget
}

// limitID names one limit of one group's effective Budget.
type limitID struct {
	group string
	label string
}

func limitIDOf(group string, l limitlist.Limit) limitID {
	return limitID{group, l.Label()}
}

func patternsOf(effective []v1.Budget, now time.Time) []keyPattern {
	limits := limitlist.Compile(effective)
	enforced := limitlist.EnforcedBudgets(effective, limits)
	var out []keyPattern
	add := func(group string, l limitlist.Limit, display, on bool) {
		suffix := suffixOf(l.Window, now)
		p := keyPattern{group: group, scope: l.Scope, limit: l, suffix: suffix, display: display, enforced: on}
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
		on := enforced[b.Name]
		for _, l := range limits[b.Spec.Group] {
			add(b.Spec.Group, l, false, on)
		}
		for _, l := range today {
			add(b.Spec.Group, l, true, on)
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

// assignedCounters is the counters of each group and the limits whose use is not known because two enforced limits can
// write the same key.
type assignedCounters struct {
	byGroup map[string]counters
	unknown map[limitID]bool
}

// patternsCollide says whether two real key patterns can write the same key string. Group keys are exact, person keys are
// a prefix and a suffix around the person; two person patterns meet when one prefix is a prefix of the other (a group name
// that runs into the other group's name and user key) and their window suffixes end alike.
func patternsCollide(a, b keyPattern) bool {
	switch {
	case a.scope == "group" && b.scope == "group":
		return a.exact == b.exact
	case a.scope == "group":
		_, ok := b.match(a.exact)
		return ok
	case b.scope == "group":
		_, ok := a.match(b.exact)
		return ok
	}
	if a.prefix == b.prefix && a.suffix == b.suffix {
		return true
	}
	if (strings.HasPrefix(a.prefix, b.prefix) || strings.HasPrefix(b.prefix, a.prefix)) &&
		(strings.HasSuffix(a.suffix, b.suffix) || strings.HasSuffix(b.suffix, a.suffix)) {
		return true
	}
	return false
}

// assignCounters gives each key to one group: the limits of enforced Budgets come first, then all others, and a real limit
// before the four daily patterns read only for display; among the limits that can write the key the group with the longest
// name takes it. A group name can run into another group's name, user key and person (for example a group
// "eng_spend_week_user_ops" next to "eng"); the longer group name gets the key, so a person never appears on another group's
// card. When two enforced real limits can write the same key string their use is unknown on both cards, not 0: two limits
// that write the same key string share one counter in the store (so the gateway enforces exactly that count) and only an
// admin can make such a group name.
func assignCounters(raw counters, effective []v1.Budget, now time.Time) assignedCounters {
	patterns := patternsOf(effective, now)
	out := assignedCounters{byGroup: map[string]counters{}, unknown: map[limitID]bool{}}
	var enforcedReal []keyPattern
	for _, p := range patterns {
		if !p.display && p.enforced {
			enforcedReal = append(enforcedReal, p)
		}
	}
	for i := range enforcedReal {
		for j := i + 1; j < len(enforcedReal); j++ {
			a, b := enforcedReal[i], enforcedReal[j]
			if a.group == b.group || !patternsCollide(a, b) {
				continue
			}
			out.unknown[limitIDOf(a.group, a.limit)] = true
			out.unknown[limitIDOf(b.group, b.limit)] = true
		}
	}
	tiers := []struct{ display, enforced bool }{{false, true}, {false, false}, {true, true}, {true, false}}
	for key, value := range raw {
		owner := ""
		for _, tier := range tiers {
			groups := map[string]bool{}
			longest := -1
			for _, p := range patterns {
				if p.display != tier.display || p.enforced != tier.enforced {
					continue
				}
				if _, ok := p.match(key); !ok {
					continue
				}
				groups[p.group] = true
				if len(p.group) > longest {
					owner, longest = p.group, len(p.group)
				}
			}
			if len(groups) == 0 {
				owner = ""
				continue
			}
			if !tier.display && tier.enforced && len(groups) > 1 {
				for _, p := range patterns { // two enforced limits can write this key: not known for each of them
					if p.display == tier.display && p.enforced == tier.enforced {
						if _, ok := p.match(key); ok {
							out.unknown[limitIDOf(p.group, p.limit)] = true
						}
					}
				}
				owner = ""
			}
			break
		}
		if owner == "" {
			continue
		}
		if out.byGroup[owner] == nil {
			out.byGroup[owner] = counters{}
		}
		out.byGroup[owner][key] = value
	}
	return out
}

// keyIsMine says whether key can only be written by this group's limit l for this person ("" for a group limit) and by no
// other enforced real limit of any effective Budget. A group name or email with underscores can make two keys of different
// groups or people equal; the count under such a key may belong to someone else, so callers show the use as unknown. Two
// limits that write the same key string share one counter in the store (so the gateway enforces exactly the count read
// here) and only an admin can make such a group name.
func keyIsMine(patterns []keyPattern, key, group string, l limitlist.Limit, user string) bool {
	self := false
	for _, p := range patterns {
		if p.display || !p.enforced {
			continue // display patterns and limits the gateway does not enforce write no counter
		}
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
