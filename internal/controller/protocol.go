package controller

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ServerProtocolVersion is the MCP version Ambit asks servers in. It is asked in first and only: a server that speaks
// several versions over stdio keeps the one of the first request after its start for every client.
const ServerProtocolVersion = "2025-11-25"

// ErrVersionRefused: the server did not open a session in ServerProtocolVersion because it does not accept that version.
var ErrVersionRefused = errors.New("the server does not accept MCP " + ServerProtocolVersion)

// ConnectServer opens a session with an MCP server in ServerProtocolVersion or an older one. Only the refusal of the
// opening request counts as ErrVersionRefused.
func ConnectServer(ctx context.Context, c *mcp.Client, t mcp.Transport) (*mcp.ClientSession, error) {
	cs, err := c.Connect(ctx, t, &mcp.ClientSessionOptions{ProtocolVersion: ServerProtocolVersion})
	var e *jsonrpc.Error
	switch {
	case errors.As(err, &e) && e.Code == mcp.CodeUnsupportedProtocolVersion:
		return nil, fmt.Errorf("%w: %w", ErrVersionRefused, err)
	case err != nil:
		return nil, err
	}
	if v := cs.InitializeResult().ProtocolVersion; v > ServerProtocolVersion {
		cs.Close()
		return nil, fmt.Errorf("the server answered in MCP %q, newer than the %s it was asked in", v, ServerProtocolVersion)
	}
	return cs, nil
}
