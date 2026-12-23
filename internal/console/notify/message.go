package notify

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

var scopeKinds = map[string]bool{"people": true, "groups": true, "agents": true, "servers": true, "models": true}

// clean keeps only the characters that an email address, a window name or a path may hold, so that nothing in a message
// can mention a whole channel (<!channel>, @channel), add a link or break the line. The rest becomes "?". An "@" stays only
// between two letters or digits (an email address); at the start, or after a sign, it would start a mention.
func clean(s string, max int, extra string) string {
	alnum := func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' }
	rs := []rune(s)
	var b strings.Builder
	for i, r := range rs {
		switch {
		case alnum(r), strings.ContainsRune("-_.+"+extra, r):
			b.WriteRune(r)
		case r == '@' && i > 0 && i+1 < len(rs) && alnum(rs[i-1]) && alnum(rs[i+1]):
			b.WriteRune(r)
		default:
			b.WriteByte('?')
		}
		if b.Len() >= max {
			break
		}
	}
	return b.String()
}

// build makes the message of one trigger or capture event. Needs-you text states only a count: names of servers stay in the console.
func (n *Notifier) build(ev Event, count int, now time.Time, c CaptureEvent) Message {
	m := Message{Event: ev, Time: now.UTC(), Count: count, Link: n.cfg.PublicURL + "/servers"}
	switch ev {
	case ServerRequestWaiting:
		m.Text = "An MCP server request waits for approval."
		if count > 1 {
			m.Text = fmt.Sprintf("%d MCP server requests came in and wait for approval.", count)
		}
		return m
	case ServerToolsChanged:
		m.Text = "The tools of an MCP server changed. The gateway hides them until an admin approves them again."
		if count > 1 {
			m.Text = fmt.Sprintf("The tools of MCP servers changed %d times. The gateway hides changed tools until an admin approves them again.", count)
		}
		return m
	case AddressHeld:
		m.Text = "An email address is on hold because it arrived with another account. An admin must decide in Ambit."
		m.Link = n.cfg.PublicURL + "/settings/offboarding"
		return m
	}
	m.Actor = clean(c.Actor, 254, "")
	m.Scope = "unknown"
	if scopeKinds[c.ScopeKind] {
		m.Scope = c.ScopeKind
	}
	m.Window = clean(c.Window, 63, "")
	m.Link = n.cfg.PublicURL + CaptureWindowPath + url.PathEscape(m.Window)
	who := "An admin"
	if m.Actor != "" {
		who = m.Actor
	}
	what := fmt.Sprintf("capture window %s (scope: %s)", m.Window, m.Scope)
	switch ev {
	case CaptureStarted:
		m.Text = fmt.Sprintf("%s started %s.", who, what)
	case CaptureStopped:
		m.Text = fmt.Sprintf("%s stopped %s.", who, what)
	case CaptureEnded:
		m.Text = fmt.Sprintf("The %s ended.", what)
	case CaptureViewed:
		m.Text = fmt.Sprintf("%s viewed %s in %s.", who, content(c.Items), what)
	case CaptureDownloaded:
		m.Text = fmt.Sprintf("%s downloaded %s from %s.", who, content(c.Items), what)
	case CaptureBulkLimit:
		m.Text = fmt.Sprintf("%s reached the limit of content items per hour in %s.", who, what)
	default:
		m.Text = fmt.Sprintf("%s: %s.", ev, what)
	}
	return m
}

// buildBudget makes the message of one Budget threshold. The Budget's name is the only name in it and passes clean, so
// it cannot mention a channel, add a link or break the line. It holds no person, no email and no amount.
func (n *Notifier) buildBudget(e BudgetEvent, now time.Time) Message {
	name := clean(e.Budget, 253, "")
	what := "request"
	if e.What == "dollars" {
		what = "dollar"
	}
	when, unit := "for today", "day"
	switch e.Window {
	case "week":
		when, unit = "for this week", "week"
	case "month":
		when, unit = "for this month", "month"
	}
	return Message{
		Text: fmt.Sprintf("Budget %s: %d%% of the group's %s limit %s is used. The %s ends %s UTC.",
			name, e.Percent, what, when, unit, e.Ends.UTC().Format("2006-01-02 15:04")),
		Event: e.Event, Time: now.UTC(), Count: 1, Link: n.cfg.PublicURL + "/budgets",
		Budget: name, Percent: e.Percent, Limit: clean(e.Limit, 63, ":"),
	}
}

func content(n int) string {
	switch {
	case n == 1:
		return "1 item of captured content"
	case n > 1:
		return fmt.Sprintf("%d items of captured content", n)
	}
	return "captured content"
}
