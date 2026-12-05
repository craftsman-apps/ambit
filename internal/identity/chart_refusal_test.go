package identity

import "testing"

// #564: the access log's base names the hosts whose 401 and 403 answers are the gateway's own refusals; the controller builds
// ambit.refusal from them. The public host is set only with the front door.
func TestAccessLogBaseNamesTheRefusalHosts(t *testing.T) {
	data := func(args ...string) map[string]any {
		return get(t, find(t, render(t, args...), "ConfigMap", "ambit-access-log-base"), "data").(map[string]any)
	}
	d := data()
	if d["llmHost"] == "" || d["mcpHost"] == "" || d["publicHost"] != "" {
		t.Errorf("default: %v %v %v", d["llmHost"], d["mcpHost"], d["publicHost"])
	}
	d = data("--set", "frontDoor.enabled=true", "--set", "frontDoor.host=mcp-public.example.com", "--set", "frontDoor.tls.certificateSecret=tls",
		"--set", "evidence.enabled=true", "--set", "limits.enabled=true", "--set", "protection.enabled=true")
	if d["publicHost"] != "mcp-public.example.com" {
		t.Errorf("front door: publicHost %v", d["publicHost"])
	}
	d = data("--set", "mcp.enabled=false")
	if d["mcpHost"] != "" {
		t.Errorf("MCP off: mcpHost %v", d["mcpHost"])
	}
}
