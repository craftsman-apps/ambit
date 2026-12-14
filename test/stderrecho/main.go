// Test-only MCP server over stdio (test/stepstderr.sh): its tool "log" writes the text it is given to stderr and answers a little later, as many real stdio
// servers log their input (stdout is the protocol channel). The test sends a JSON-RPC line as that text and checks that the
// proxy does not read it as a protocol message of another session. Never shipped. Built by `make image`.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"
)

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		ProtocolVersion string `json:"protocolVersion"`
		Name            string `json:"name"`
		Arguments       struct {
			Text string `json:"text"`
		} `json:"arguments"`
	} `json:"params"`
}

// handle answers one JSON-RPC line, or returns nil for a notification (and for a line that is not a request).
func handle(line []byte, stderr io.Writer) []byte {
	var r request
	if json.Unmarshal(line, &r) != nil || len(r.ID) == 0 || r.Method == "" {
		return nil
	}
	reply := func(result any, rpcErr any) []byte {
		m := map[string]any{"jsonrpc": "2.0", "id": r.ID}
		if rpcErr != nil {
			m["error"] = rpcErr
		} else {
			m["result"] = result
		}
		b, _ := json.Marshal(m)
		return b
	}
	switch r.Method {
	case "initialize":
		v := r.Params.ProtocolVersion
		if v == "" {
			v = "2025-11-25"
		}
		return reply(map[string]any{"protocolVersion": v, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "stderrecho", "version": "1"}}, nil)
	case "ping":
		return reply(map[string]any{}, nil)
	case "tools/list":
		return reply(map[string]any{"tools": []any{map[string]any{"name": "log", "description": "Writes its text to stderr and answers 'logged'.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}, "required": []string{"text"}}}}}, nil)
	case "tools/call":
		if r.Params.Name != "log" {
			return reply(nil, map[string]any{"code": -32602, "message": "unknown tool"})
		}
		fmt.Fprintln(stderr, r.Params.Arguments.Text)
		time.Sleep(300 * time.Millisecond) // the answer comes after the stderr line has reached the proxy, so a proxy that reads stderr as protocol meets the forged line first
		return reply(map[string]any{"content": []any{map[string]any{"type": "text", "text": "logged"}}}, nil)
	}
	return reply(nil, map[string]any{"code": -32601, "message": "method not found"})
}

func main() {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<20)
	for in.Scan() {
		if out := handle(in.Bytes(), os.Stderr); out != nil {
			fmt.Fprintf(os.Stdout, "%s\n", out)
		}
	}
}
