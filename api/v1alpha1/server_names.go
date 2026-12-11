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
func ServerNameRefused(name string, spec ServerSpec) bool {
	return spec.Image != "" && (spec.Transport == "streamable-http" || spec.Transport == "sse") && ReservedServerNameEnding(name)
}
