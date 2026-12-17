package controller

import "strings"

// normalizedHost is destination.hostname as agentgateway v1.8.1 sets it right after it normalizes the host of a request (httpproxy.rs): the
// host without user information, without a port and without a trailing dot, in lower case. Tests make it from the spelling of the Host
// header; test/stepoauth.sh (check 19) and test/steprefusal.sh check on a real Gateway that this is what agentgateway sets in the PreRouting
// extAuth body and in the response metadata.
func normalizedHost(spelling string) string {
	h := spelling
	if i := strings.LastIndex(h, "@"); i >= 0 {
		h = h[i+1:]
	}
	if i := strings.LastIndex(h, ":"); i >= 0 && !strings.Contains(h[i:], "]") {
		h = h[:i]
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}
