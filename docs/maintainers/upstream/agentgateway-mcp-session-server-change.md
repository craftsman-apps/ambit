# Draft upstream report: MCP sessions end when an MCP server is added or removed (agentgateway v1.8)

**Draft, not filed: the owner decides.** Nothing has been posted. agentgateway's rules forbid issues written by AI: the owner
takes the facts below and writes the report in their own words. Ambit issue: #943.

## What users see

With agentgateway v1.8 (Ambit 0.8.1), an open MCP session gets HTTP 404 `session not found` after a `Server` is created or
deleted (the servers of the gateway differ from those when the session started). A client that follows the MCP specification
(session management) starts a new session. A client that does not, stops working until it is restarted. With agentgateway
v1.7.0 (Ambit 0.8.0) an open session went on.

## Measurements (own kind cluster, one gateway pod)

- Open session, then delete a `Server`: v1.7.0 answers `tools/list` on the old session and on a new one; v1.8.1 answers
  `session not found` on the old session. After the `Server` is created again, v1.8.1 answers on the old session again and
  says `session not found` on the session that was opened while the `Server` was gone.
- `test/step4a.sh` check 11 (new sessions while a `Server` is deleted and created), repeated 6 times: v1.7.0 0 of 2,443
  probes failed; v1.8.1 7 of about 2,300 probes failed (`initialize` answered 200, the next `tools/list` answered
  `session not found`).
- The merge queue run of pull request 922 failed on this once in 865 probes. The probe now starts a new session once after
  `session not found` (as a client does); `docs/upgrading.md` and the changelog name the change.

## Cause (partly traced)

The 404 is `mcp::Error::UnknownSession`, returned by `get_or_resume_session` in
https://github.com/agentgateway/agentgateway/blob/v1.8.1/crates/agentgateway/src/mcp/session.rs#L1050 when the session's
backend id or `conditions_match` (L1062) differ, or when the relay cannot be built again. `conditions_match`
(crates/agentgateway/src/mcp/upstream/mod.rs, L602 in v1.8.1) is the same in v1.7.0 (L545), so the new behavior is in the
rebuild of the session's relay: v1.8 passes the previous relay (`with_inputs`, session.rs L223:
`inputs.build(ctx, Some(&self.relay))`). I did not find the exact line that rejects the session.

Related, read-only search of the agentgateway issues (no match for this case; nothing was opened, commented or reacted to
there): https://github.com/agentgateway/agentgateway/issues/4428 (GET /mcp 404 on a replica that did not handle initialize;
closed) and https://github.com/agentgateway/agentgateway/issues/3834 (a session ID that cannot be decoded returns 400
instead of 404; closed).

## To ask

Was the change to rebuilding the relay in v1.8 intended? Can a session that started before a server is added or removed
stay usable, or should clients always start a new session after the set of servers changes?

## What Ambit does

Ambit accepts the behavior and keeps it documented: `docs/upgrading.md`, the 0.8.2 changelog and `docs/mcp-gateway.md` say
that an open MCP session gets HTTP 404 `session not found` after a `Server` is created or deleted and that a client following
the MCP specification starts a new session.
