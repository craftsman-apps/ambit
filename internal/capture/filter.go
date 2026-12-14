// Package capture holds what the controller, the console and ambit-capture share about capture windows: which windows are
// in force, the gateway's tracing block that exports their calls, and (in the other files) the receiver.
//
// The gateway applies each window itself: its filter checks scope and time for every call (on the start time of the
// call), so a window ends at its end time even when the console or the controller is slow.
package capture

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

const (
	// MaxExpression is the longest CEL expression agentgateway's CRD accepts (maxLength of expression, filter).
	MaxExpression = 16384
	// WindowAttr is the span attribute that names the first window that matched the call.
	WindowAttr = "ambit.capture.window"
	// MarkAttr is the access-log attribute that says a call was in scope (a window name, or ""): loss counting compares the
	// records that carry it with the spans that arrived. It uses one of the 64 access-log attributes.
	MarkAttr = "ambit.capture"
	// Content attributes of a span. Each content field is cut in the gateway (one large span makes the receiver refuse its whole
	// export batch) and its full size is in <name>_size.
	AttrPrompt, AttrCompletion, AttrToolCalls, AttrToolArguments, AttrToolResult = "capture.prompt", "capture.completion",
		"capture.tool_calls", "capture.tool_arguments", "capture.tool_result"
	// The identity of the caller as the access log records it, for the receiver's own check of each span.
	AttrEmail, AttrGroups, AttrAgent, AttrServer, AttrModel, AttrCallID = "capture.email", "capture.groups", "capture.agent",
		"capture.server", "capture.model", "ambit.call_id"
	// SizeSuffix is added to a content attribute's name for the uncut size.
	SizeSuffix = "_size"
)

// Content is the content attributes with the CEL value each one holds.
var Content = []struct{ Attr, CEL string }{
	{AttrPrompt, "llm.prompt"}, {AttrCompletion, "llm.completion"}, {AttrToolCalls, "llm.toolCalls"},
	{AttrToolArguments, "mcp.tool.arguments"}, {AttrToolResult, "mcp.tool.result"},
}

// Identity is the CEL expressions of the caller, copied from the access-log policy's own attributes (jwt.email, jwt.groups,
// ambit.agent), so a scope matches exactly what the audit record says about the caller. CallID is empty without ambit-guard.
type Identity struct{ Email, Groups, Agent, CallID string }

// IdentityFromAccessLog reads the identity expressions from the attributes of the access-log policy (frontend.accessLog.attributes.add).
func IdentityFromAccessLog(add []any) (Identity, error) {
	got := map[string]string{}
	for _, a := range add {
		m, _ := a.(map[string]any)
		name, _ := m["name"].(string)
		expr, _ := m["expression"].(string)
		got[name] = expr
	}
	id := Identity{Email: got["jwt.email"], Groups: got["jwt.groups"], Agent: got["ambit.agent"], CallID: got["ambit.call_id"]}
	for what, expr := range map[string]string{"jwt.email": id.Email, "jwt.groups": id.Groups, "ambit.agent": id.Agent} {
		if expr == "" {
			return Identity{}, fmt.Errorf("the access-log policy has no attribute %s: capture scopes cannot be written", what)
		}
	}
	return id, nil
}

// Lead is how long before its start a window goes into the gateway's filter: the filter takes a few seconds to reach every
// gateway pod, and the filter itself checks the start time of each call, so an early filter captures nothing early.
const Lead = 10 * time.Second

// InForce: the window is Active, was started by an admin, and now is in [start - Lead, end). Only these make a tracing block.
func InForce(w *v1.CaptureWindow, now time.Time) bool {
	return Live(w, now) && !now.Add(Lead).Before(w.Spec.Start.Time)
}

// Live: the window is Active and started by an admin, and its end is not past. A window that has not started yet is Live too: the
// console counts it when it checks the filter length.
func Live(w *v1.CaptureWindow, now time.Time) bool {
	return w.Status.State == v1.CaptureActive && w.Spec.StartedBy != "" && now.Before(w.Spec.End.Time)
}

// Next is the next time the set of windows in force changes by itself: Lead before the start of a Live window that has not started, or the end
// of a window in force. ok is false when there is none.
func Next(ws []v1.CaptureWindow, now time.Time) (next time.Time, ok bool) {
	for i := range ws {
		w := &ws[i]
		if !Live(w, now) {
			continue
		}
		t := w.Spec.End.Time
		if now.Add(Lead).Before(w.Spec.Start.Time) {
			t = w.Spec.Start.Time.Add(-Lead)
		}
		if !ok || t.Before(next) {
			next, ok = t, true
		}
	}
	return next, ok
}

// Rendered is the gateway's expressions for a set of windows.
type Rendered struct {
	Filter   string            // the OR of every included window's test: a span is exported when it is true
	Window   string            // the name of the first window that matched, or "" (span attribute and access-log mark)
	Included []string          // window names in the expressions, oldest first
	Skipped  map[string]string // window name -> why it is not in the expressions (never silent)
}

// Render writes the expressions of the windows (the caller chooses which: those in force, or every Live one). At most maxActive
// windows are used, the oldest first; a window whose scope cannot be written is skipped, and so is every window that would
// push an expression past MaxExpression. wire maps a Model name to the name clients send.
func Render(ws []v1.CaptureWindow, id Identity, wire map[string]string, maxActive int) Rendered {
	sorted := slices.Clone(ws)
	// Oldest first; a window that is not stored yet (no creation time) is the newest.
	slices.SortFunc(sorted, func(a, b v1.CaptureWindow) int {
		return cmp.Or(cmp.Compare(btoi(a.CreationTimestamp.IsZero()), btoi(b.CreationTimestamp.IsZero())), a.CreationTimestamp.Time.Compare(b.CreationTimestamp.Time), cmp.Compare(a.Name, b.Name))
	})
	r := Rendered{Skipped: map[string]string{}}
	var tests []string
	for i := range sorted {
		w := &sorted[i]
		if len(r.Included) >= maxActive {
			r.Skipped[w.Name] = fmt.Sprintf("more than capture.maxActiveWindows (%d) windows are active", maxActive)
			continue
		}
		t, err := WindowTest(w, id, wire)
		if err != nil {
			r.Skipped[w.Name] = err.Error()
			continue
		}
		next := append(slices.Clone(tests), t)
		if utf8.RuneCountInString(orJoin(next)) > MaxExpression || utf8.RuneCountInString(chain(next, append(slices.Clone(r.Included), w.Name))) > MaxExpression {
			r.Skipped[w.Name] = fmt.Sprintf("the gateway's filter would be longer than %d characters", MaxExpression)
			continue
		}
		tests = next
		r.Included = append(r.Included, w.Name)
	}
	if len(tests) > 0 {
		r.Filter, r.Window = orJoin(tests), chain(tests, r.Included)
	}
	return r
}

// ErrNotIncluded: the window would not be in the gateway's expressions.
var ErrNotIncluded = errors.New("the gateway cannot take this window")

// Fits says whether candidate can join the windows that are already Live: the console asks before it starts a window. It fits when
// every window that is in the expressions now stays in them and the candidate joins (a window must never push another one out).
func Fits(live []v1.CaptureWindow, candidate v1.CaptureWindow, id Identity, wire map[string]string, maxActive int) error {
	before := Render(live, id, wire, maxActive)
	after := Render(append(slices.Clone(live), candidate), id, wire, maxActive)
	if slices.Contains(after.Included, candidate.Name) && len(after.Included) == len(before.Included)+1 {
		return nil
	}
	why := after.Skipped[candidate.Name]
	for name, w := range after.Skipped {
		if _, was := before.Skipped[name]; !was && why == "" {
			why = w
		}
	}
	return fmt.Errorf("%w: %s", ErrNotIncluded, why)
}

func orJoin(tests []string) string {
	parts := make([]string, len(tests))
	for i, t := range tests {
		parts[i] = "(" + t + ")"
	}
	return strings.Join(parts, " || ")
}

// chain is "(t1) ? "w1" : ((t2) ? "w2" : "")".
func chain(tests, names []string) string {
	out := ""
	for i, t := range tests {
		out += "(" + t + ") ? " + strconv.Quote(names[i]) + " : "
		if i < len(tests)-1 {
			out += "("
		}
	}
	return out + `""` + strings.Repeat(")", max(len(tests)-1, 0))
}

// WindowTest is the gateway's test for one window: the scope, and [start, end) on the call's start time. Values are quoted for CEL
// (the CRD also refuses the characters that could break out of a string; this is the second layer).
func WindowTest(w *v1.CaptureWindow, id Identity, wire map[string]string) (string, error) {
	scope, err := scopeTest(w.Spec.Scope, id, wire)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s && request.startTime >= timestamp(%s) && request.startTime < timestamp(%s)", scope,
		strconv.Quote(w.Spec.Start.UTC().Format(time.RFC3339)), strconv.Quote(w.Spec.End.UTC().Format(time.RFC3339))), nil
}

func quoteList(values []string, fold bool) string {
	q := make([]string, len(values))
	for i, v := range values {
		if fold {
			v = strings.ToLower(v)
		}
		q[i] = strconv.Quote(v)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

func scopeTest(s v1.CaptureScope, id Identity, wire map[string]string) (string, error) {
	switch {
	case len(s.People) > 0 && len(s.Groups)+len(s.Agents)+len(s.Servers)+len(s.Models) == 0:
		return fmt.Sprintf("(%s) in %s", id.Email, quoteList(s.People, true)), nil
	case len(s.Groups) > 0 && len(s.People)+len(s.Agents)+len(s.Servers)+len(s.Models) == 0:
		return fmt.Sprintf("(%s).exists(g, g in %s)", id.Groups, quoteList(s.Groups, false)), nil
	case len(s.Agents) > 0 && len(s.People)+len(s.Groups)+len(s.Servers)+len(s.Models) == 0:
		return fmt.Sprintf("(%s) in %s", id.Agent, quoteList(s.Agents, false)), nil
	case len(s.Servers) > 0 && len(s.People)+len(s.Groups)+len(s.Agents)+len(s.Models) == 0:
		return "has(mcp.tool) && mcp.tool.target in " + quoteList(s.Servers, false), nil
	case len(s.Models) > 0 && len(s.People)+len(s.Groups)+len(s.Agents)+len(s.Servers) == 0:
		// The same check as at the start: the Models can change after it (a window may start later than it was made).
		if why := ModelScopeProblem(s.Models, wire); why != "" {
			return "", errors.New(why)
		}
		var names []string
		for _, m := range s.Models {
			if n := wire[m]; n != "" && !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		if len(names) == 0 {
			return "", errors.New("none of the models exists")
		}
		sort.Strings(names)
		return "has(llm.requestModel) && llm.requestModel in " + quoteList(names, false), nil
	}
	return "", errors.New("a window has exactly one of people, groups, agents, servers or models")
}

// wireMatches follows agentgateway's match.model, as the controller does: exact, "*", a suffix wildcard "gpt-*" or a prefix wildcard
// "*-latest".
func wireMatches(pattern, name string) bool {
	switch {
	case pattern == "*":
		return true
	case strings.HasSuffix(pattern, "*"):
		return strings.HasPrefix(name, strings.TrimSuffix(pattern, "*"))
	case strings.HasPrefix(pattern, "*"):
		return strings.HasSuffix(name, strings.TrimPrefix(pattern, "*"))
	}
	return pattern == name
}

// ModelScopeProblem says, in plain words, why a model scope would record calls of a Model it does not name, or "" when it is safe.
// The gateway's filter compares the name that clients send (a Model's spec.model), so a wildcard name matches every model it covers,
// and a name that another Model also serves (exactly or by a wildcard) puts both Models into the window. wire maps Model object
// names to the name clients send; a name that is not in wire is left to the controller (it reports an unknown model).
func ModelScopeProblem(models []string, wire map[string]string) string {
	named := map[string]bool{}
	for _, m := range models {
		named[m] = true
	}
	for _, m := range models {
		w := wire[m]
		if w == "" {
			continue
		}
		if strings.Contains(w, "*") {
			return fmt.Sprintf("Model %s sends the name %q, which has a wildcard. A window follows the name that clients send, so it would also record the calls of every other model that this name matches. Choose a Model that has one exact name.", m, w)
		}
		var others []string
		for o, ow := range wire {
			if !named[o] && ow != "" && wireMatches(ow, w) {
				others = append(others, o)
			}
		}
		if len(others) > 0 {
			sort.Strings(others)
			for _, o := range others {
				if strings.Contains(wire[o], "*") {
					return fmt.Sprintf("Model %s sends the name %q, which Model %s also serves with the wildcard name %q. A window cannot tell the two apart, and a Model with a wildcard name cannot be in a window. Give Model %s a name without a wildcard.", m, w, o, wire[o], o)
				}
			}
			list := strings.Join(others, ", ")
			if len(others) > 5 {
				list = strings.Join(others[:5], ", ") + " and " + strconv.Itoa(len(others)-5) + " more"
			}
			return fmt.Sprintf("Model %s sends the name %q, which Model %s also serves. A window follows the name that clients send, so it would record the calls of both. Add the other Model to the window, or give the Models different names.", m, w, list)
		}
	}
	return ""
}

// Attributes are the span attributes of the tracing block: the content (each cut at itemBytes in the gateway, with the full size
// beside it; agentgateway's size() counts bytes and substring() counts characters, so a cut field may hold up to four times
// itemBytes of multibyte text: ambit-capture cuts again, by bytes), the identity the receiver checks, the call ID and the window.
func Attributes(r Rendered, id Identity, itemBytes int) []any {
	cut := func(expr string) string {
		return fmt.Sprintf("toJson(%s).with(s, s.size() > %d ? s.substring(0, %d) : s)", expr, itemBytes, itemBytes)
	}
	var add []any
	attr := func(name, expr string) { add = append(add, map[string]any{"name": name, "expression": expr}) }
	for _, c := range Content {
		attr(c.Attr, cut(c.CEL))
		attr(c.Attr+SizeSuffix, fmt.Sprintf("toJson(%s).size()", c.CEL))
	}
	attr(AttrEmail, id.Email)
	attr(AttrGroups, id.Groups)
	attr(AttrAgent, id.Agent)
	attr(AttrServer, `has(mcp.tool) ? mcp.tool.target : ""`)
	attr(AttrModel, `has(llm.requestModel) ? llm.requestModel : ""`)
	call := id.CallID
	if call == "" {
		call = `""`
	}
	attr(AttrCallID, call)
	attr(WindowAttr, r.Window)
	return add
}

// Tracing is the gateway's frontend.tracing block: it exports the calls of the windows to the capture service. Sampling is the
// measured recipe: without randomSampling and parentNotSampled, a client's traceparent ending in -00 switches capture off for its
// own calls and takes span.id out of the audit record. service is the Service of ambit-capture; the TLS policy on it is the chart's.
func Tracing(r Rendered, id Identity, service string, port int64, itemBytes int) map[string]any {
	return map[string]any{
		"backendRef":       map[string]any{"name": service, "port": port},
		"randomSampling":   "true",
		"parentNotSampled": "true",
		"clientSampling":   "true",
		"filter":           r.Filter,
		"attributes":       map[string]any{"add": Attributes(r, id, itemBytes)},
	}
}

// ProbeTracing is the tracing block of a window that must not be captured yet: it names the Service, so that agentgateway attaches the TLS
// policy of the Service, and its filter is false, so that no span is ever made and no content is ever exported. The real block
// (Tracing) is written only after agentgateway has attached the policy. It carries no attributes and no sampling fields.
func ProbeTracing(service string, port int64) map[string]any {
	return map[string]any{
		"backendRef": map[string]any{"name": service, "port": port},
		"filter":     "false",
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
