package controller

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ServerProtocolVersion is the MCP version Ambit asks servers in. It is asked in first and only: a server that speaks
// several versions over stdio keeps the one of the first request after its start for every client.
const ServerProtocolVersion = "2025-11-25"

// ConnectServer opens a session with an MCP server in ServerProtocolVersion.
func ConnectServer(ctx context.Context, c *mcp.Client, t mcp.Transport) (*mcp.ClientSession, error) {
	return c.Connect(ctx, t, &mcp.ClientSessionOptions{ProtocolVersion: ServerProtocolVersion})
}

// refusesProtocolVersion reports that the server answered that it does not accept the version it was asked in.
func refusesProtocolVersion(err error) bool {
	var e *jsonrpc.Error
	return errors.As(err, &e) && e.Code == mcp.CodeUnsupportedProtocolVersion
}
