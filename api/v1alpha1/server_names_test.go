package v1alpha1

import "testing"

func TestServerNameRefused(t *testing.T) {
	img := func(transport string) ServerSpec { return ServerSpec{Image: "ghcr.io/org/x@sha256:" + "a"[:1], Transport: transport} }
	for _, c := range []struct {
		what string
		name string
		spec ServerSpec
		want bool
	}{
		{"streamable-http image, -proxy", "jira-proxy", img("streamable-http"), true},
		{"sse image, -headless", "jira-headless", img("sse"), true},
		{"streamable-http image, plain name", "jira", img("streamable-http"), false},
		{"a name that only contains the word", "proxy-jira", img("streamable-http"), false},
		{"stdio image: no Services", "jira-proxy", img("stdio"), false},
		{"stdio image, -headless: only the proxy Service mcp-jira-headless-proxy", "jira-headless", img("stdio"), false},
		{"sse image, -proxy", "jira-proxy", img("sse"), true},
		{"streamable-http image, -headless", "jira-headless", img("streamable-http"), true},
		{"no transport (the default is stdio)", "jira-proxy", img(""), false},
		{"no transport, -headless", "jira-headless", img(""), false},
		{"remote URL, sse, -headless: no pod", "jira-headless", ServerSpec{URL: "https://x/mcp", Transport: "sse"}, false},
		{"remote URL, no transport", "jira-proxy", ServerSpec{URL: "https://x/mcp"}, false},
		{"remote URL: no pod", "jira-proxy", ServerSpec{URL: "https://x/mcp", Transport: "streamable-http"}, false},
	} {
		if got := ServerNameRefused(c.name, c.spec); got != c.want {
			t.Errorf("%s: %v, want %v", c.what, got, c.want)
		}
	}
	if !ReservedServerNameEnding("a-proxy") || !ReservedServerNameEnding("a-headless") || ReservedServerNameEnding("a") || ReservedServerNameEnding("proxy") {
		t.Error("ReservedServerNameEnding")
	}
}
