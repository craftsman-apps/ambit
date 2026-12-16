package capture

import (
	"slices"
	"strings"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// Matches is the receiver's own check of a span against a window: the scope (as the gateway's filter tests it) and [start, end) on the
// call's start time. wire maps a Model name to the name the gateway sees (llm.requestModel, the served model).
func Matches(w *v1.CaptureWindow, c Call, wire map[string]string) bool {
	if c.Start.IsZero() || c.Start.Before(w.Spec.Start.Time) || !c.Start.Before(w.Spec.End.Time) {
		return false
	}
	s := w.Spec.Scope
	switch {
	case len(s.People) > 0:
		// The gateway tests (email) in [the listed addresses in lower case]: the same exact test.
		return c.Email != "" && slices.ContainsFunc(s.People, func(p string) bool { return strings.ToLower(p) == c.Email })
	case len(s.Groups) > 0:
		return slices.ContainsFunc(c.Groups, func(g string) bool { return slices.Contains(s.Groups, g) })
	case len(s.Agents) > 0:
		return c.Agent != "" && slices.Contains(s.Agents, c.Agent)
	case len(s.Servers) > 0:
		return c.Server != "" && slices.Contains(s.Servers, c.Server)
	case len(s.Models) > 0:
		// The controller leaves out a window whose model scope is not safe (see ModelScopeProblem); the receiver does the same, so that a call
		// that another window exports is not also stored here.
		if ModelScopeProblem(s.Models, wire) != "" {
			return false
		}
		return c.Model != "" && slices.ContainsFunc(s.Models, func(m string) bool { return wire[m] == c.Model })
	}
	return false
}

// Refusal reasons: each dropped span is counted under one of them.
const (
	NoSpanID      = "no span ID"
	UnknownWindow = "unknown window"
	OutsideWindow = "outside the scope or the time of the window"
	Erased        = "erased"
	NoSalt        = "no install salt"
)

// Windows is what the receiver knows about the windows: only those that exist as Active with startedBy set.
type Windows interface {
	// Active returns the windows that take spans (Active, or ended a few minutes ago) and were started by an admin, and the Model names as the gateway sees them.
	Active() (windows []v1.CaptureWindow, wire map[string]string)
}

// Matching returns the windows a call belongs to: the window the span names must exist as Active (or Ended, for a call that started before
// the end and finished after it), and the call is kept once for every such window whose scope and time it fits (windows overlap, and the receiver knows both). When none, the reason says why.
func Matching(ws Windows, c Call) ([]*v1.CaptureWindow, string) {
	// An OTLP span ID is 8 bytes (16 hex characters); a longer one would stay in every row of the call, which the row budget counts by its sealed bytes.
	if len(c.SpanID) != 16 || strings.Trim(c.SpanID, "0") == "" {
		return nil, NoSpanID
	}
	active, wire := ws.Active()
	named := false
	var out []*v1.CaptureWindow
	for i := range active {
		w := &active[i]
		if w.Spec.StartedBy == "" || (w.Status.State != v1.CaptureActive && w.Status.State != v1.CaptureEnded) {
			continue
		}
		named = named || w.Name == c.Window
		if Matches(w, c, wire) {
			out = append(out, w)
		}
	}
	switch {
	case !named:
		return nil, UnknownWindow
	case len(out) == 0:
		return nil, OutsideWindow
	}
	return out, ""
}
