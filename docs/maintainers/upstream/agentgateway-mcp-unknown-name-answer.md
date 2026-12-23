# Draft upstream report: MCP: a name with an unknown target is answered differently from an authorization denial (agentgateway v1.8)

**Draft, not filed: the owner decides.** Nothing has been posted. agentgateway's rules forbid issues written by AI: the owner
takes the facts below and writes the report in their own words. Ambit issue: #949.

## What users see

An MCP call whose name has a target that does not resolve gets a different answer from an authorization denial. The
gateway reports an authorization denial as `unknown resource` (HTTP 400, JSON-RPC `-32602`). The answer for an unknown
target is another error whose wire form differs by protocol version, so a client can tell a configured target from a
target it may not use.

## Cause

`parse_resource_name` and `parse_resource_uri` in `crates/agentgateway/src/mcp/handler.rs` return
`UpstreamError::InvalidRequest` for a name whose target is unknown (or has no target delimiter). `Session::handle_error`
in `crates/agentgateway/src/mcp/session.rs` turns that into a session or protocol error whose form depends on the
protocol version. An authorization denial is `Error::Authorization`, which `Error::external_message` in
`crates/agentgateway/src/mcp/mod.rs` deliberately reports as `unknown resource`.

This applies to the methods whose names carry a server target: `tools/call`, `prompts/get`, `resources/read`,
`resources/subscribe` and `resources/unsubscribe` (where that protocol version has them), `tasks/get`, `tasks/update`,
`tasks/cancel`, `completion/complete`, `skills/get`, `resources/directory/read` and `subscriptions/listen`.

## To ask

Should a name with an unknown target get the same answer as an authorization denial (`-32602`, HTTP 400,
`unknown resource`) on every protocol version, with the detail (which target or name) only in the gateway's log? That
would make the error indistinguishable for the client, as the authorization denial already is.

## Related points

- `mcpGuardrails` processors run at the request phase before `mcpAuthorization`. A rejection by a processor on a call
  the access rules would deny reaches the caller with the processor's error instead of the authorization denial. Could
  authorization run first, or run automatically when no rule references `mcpGuardrails`?
- An `ext_mcp` processor's `AuthorizationError` on a `tools/call` turns every code except `UNKNOWN` into a tool result
  with `isError: true` and HTTP 200 (`Error::jsonrpc_error_body` in `crates/agentgateway/src/mcp/mod.rs`), and
  `mcp_error` only fills the `data` of the JSON-RPC error (`translate_error` in
  `crates/agentgateway/src/mcp/guardrails/client.rs`). A processor therefore cannot refuse a call the way an
  authorization denial does. Could a code (for example `NOT_FOUND`) render like an authorization denial?

## What Ambit does

Ambit works around it while this is open (issue #949): a chart policy `ambit-mcp-unknown-names` rewrites the gateway's
error for an unresolved name to HTTP 400 `-32602` `unknown resource` with the request id (for a tool call, both this
answer and the gateway's denial get Ambit's own message, issue #1194), and the guard leaves an
unknown tool name on a pinned server, or a pin failure that no AccessRule allows, to the gateway's access check. Audit
records unknown names as refused with the reason `unknown-name`, and deferred pin failures with `no-rule`. Ambit's
upgrade note and changelog describe the answer clients now get; the parts of the workaround can be removed when
agentgateway answers unresolved names the same way.
