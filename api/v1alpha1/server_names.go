package v1alpha1

import "strings"

// ToolHive names the Services of a server that speaks streamable-http or sse mcp-<name> and mcp-<name>-headless, and the operator
// names the proxy Service of every server mcp-<name>-proxy. A server whose name ends in -proxy or -headless would make a Service
// with the name of another server's Service, and Ambit's admission policy for the proxy account refuses it (docs/install.md,
// "Pod Security and service accounts").
var reservedServerNameEndings = []string{"-proxy", "-headless"}

// ReservedServerNameEnding reports whether a server name ends in -proxy or -headless.
func ReservedServerNameEnding(name string) bool {
	for _, e := range reservedServerNameEndings {
		if strings.HasSuffix(name, e) {
			return true
		}
	}
	return false
}

// ServerNameRefused reports whether a Server of this name and spec cannot start: it runs from an image (ToolHive makes the
// Services only for a server that it runs), speaks streamable-http or sse, and has a name that ends in -proxy or -headless.
//
// Only these two transports (#916): in ToolHive 0.79.1 the operator makes mcp-<name> and mcp-<name>-headless only for them
// (ensureWorkloadObjects, transportTypeRequiresBackendServices). A stdio server has only the proxy Service mcp-<name>-proxy, which is
// the same as another server's Service only when that server is an sse or streamable-http server named <name>-proxy, and such a
// server is refused here. So a stdio server named x-proxy or x-headless makes mcp-x-proxy-proxy (or mcp-x-headless-proxy) and no name
// of another server. test/workload-accounts.sh starts such a server on a real ToolHive and fails when a release changes this.
func ServerNameRefused(name string, spec ServerSpec) bool {
	return spec.Image != "" && (spec.Transport == "streamable-http" || spec.Transport == "sse") && ReservedServerNameEnding(name)
}
