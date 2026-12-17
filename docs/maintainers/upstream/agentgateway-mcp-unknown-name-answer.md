# Draft upstream report: MCP: a name with an unknown target is answered differently from an authorization denial (agentgateway v1.8)

**Draft, not filed: the owner decides.** Nothing has been posted. agentgateway's rules forbid issues written by AI: the owner
takes the facts below and writes the report in their own words. Ambit issue: #949.

## What users see

An MCP call with a name that does not exist is answered differently from an authorization denial, and the answer differs
by protocol version:

- A name the caller may not use is answered as HTTP 400 with the JSON-RPC error `-32602` and the message
  `unknown resource`. The gateway does this on purpose: `Error::external_message` in
  `crates/agentgateway/src/mcp/mod.rs` maps every `Error::Authorization` to `unknown resource`, so a client cannot tell
  an existing name it may not use from a name that does not exist.
- A name whose server prefix does not resolve is not an authorization error. `parse_resource_name` in
  `crates/agentgateway/src/mcp/handler.rs` returns `UpstreamError::InvalidRequest("unknown service <target>")`; a name
  without the delimiter returns `"invalid resource name"`. For resources, `parse_resource_uri` in the same file returns
  `"unknown service <service>"` for an unknown target and `"invalid resource URI"` for a URI without the `service+`
  prefix. `Session::handle_error` in `crates/agentgateway/src/mcp/session.rs` then turns that into:
  - before protocol version 2026-07-28: `InvalidRequest` falls into the generic branch and becomes `Error::SendError`:
    HTTP 500 with JSON-RPC `-32603` and the message `failed to send message`;
  - on 2026-07-28: `Error::InvalidParams`: HTTP 400 with JSON-RPC `-32602` and the message
    `invalid request parameters: unknown service <target>`.

That applies to every method whose name carries a server prefix: `tools/call`, `prompts/get`, `resources/read`,
`resources/subscribe` and `resources/unsubscribe` (on protocol versions that have them; 2026-07-28 removed subscribe
and unsubscribe and answers them with method not found before name resolution), and the task methods.

So a client can probe whether a configured target exists (the status, the error code and, on 2026-07-28, the target name
in the message differ between an unknown target and a denied one). It can also tell a name it may not use from a name
that does not exist whenever the name has a server prefix that does not resolve.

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
error for an unresolved name to HTTP 400 `-32602` `unknown resource` with the request id, and the guard leaves an
unknown tool name on a pinned server to the gateway's access check. Audit records such calls as refused with the reason
`unknown-name`. Ambit's upgrade note and changelog describe the answer clients now get; the parts of the workaround can
be removed when agentgateway answers unresolved names the same way.
