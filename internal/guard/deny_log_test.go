package guard

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/craftsman-apps/ambit/internal/extmcp"
)

// G3: a tools/call whose body cannot be read is refused with a log line (it had none): the server, no part of the call.
func TestUnreadableCallIsRefusedWithALogLine(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	g := &Guard{Pins: pins, Masker: Builtin{}}
	res, err := g.CheckRequest(t.Context(), &extmcp.McpRequest{ServiceNames: []string{"crm"}, Method: "tools/call", McpRequest: []byte(`{"name":"get_customer","arguments":{"id":"RRN 900101-1234567`)})
	if err != nil || res.GetError() == nil || res.GetError().Code != extmcp.AuthorizationError_PERMISSION_DENIED {
		t.Fatalf("want a refusal: %v %v", res, err)
	}
	line := buf.String()
	if !strings.Contains(line, "tool call could not be read; call refused") || !strings.Contains(line, "server=crm") {
		t.Errorf("log: %q", line)
	}
	if strings.Contains(line, "900101") || strings.Contains(line, "get_customer") {
		t.Errorf("the log line holds part of the call: %q", line)
	}
}
