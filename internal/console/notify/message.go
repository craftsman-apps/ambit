package notify

import (
	"fmt"
	"strings"
	"time"
)

var scopeKinds = map[string]bool{"people": true, "groups": true, "agents": true, "servers": true, "models": true}

// clean keeps only the characters that an email address, a window name or a path may hold, so that nothing in a message
// can mention a whole channel (<!channel>), add a link or break the line. The rest becomes "?".
func clean(s string, max int, extra string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("-_.@+"+extra, r):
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
			m.Text = fmt.Sprintf("The tools of %d MCP servers changed. The gateway hides them until an admin approves them again.", count)
		}
		return m
	}
	m.Actor = clean(c.Actor, 254, "")
	m.Scope = "unknown"
	if scopeKinds[c.ScopeKind] {
		m.Scope = c.ScopeKind
	}
	m.Window = clean(c.Window, 63, "")
	path := "/"
	if strings.HasPrefix(c.Path, "/") && !strings.HasPrefix(c.Path, "//") {
		path = "/" + strings.TrimLeft(clean(c.Path, 200, "/"), "/")
	}
	m.Link = n.cfg.PublicURL + path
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

func content(n int) string {
	switch {
	case n == 1:
		return "1 item of captured content"
	case n > 1:
		return fmt.Sprintf("%d items of captured content", n)
	}
	return "captured content"
}
