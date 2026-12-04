# The console test key (design note, issue #484)

This page is for the people who review and maintain the console's test buttons: **Send test call** (model page), **List tools** and **Call a tool** (MCP server page). It is written before the code. It says how the short-lived test key is made and checked, what it can and cannot do, and what an attacker gains if the console is compromised. Operators get a shorter version in the API keys page (a section "Console test keys", added in the same pull request as the code).

## In plain words

Today a person who made a model or a server and an access rule must copy a snippet, find a key and run it in a terminal. The console cannot call the gateway for them, because the console has no key of the signed-in person.

The fix works like a visitor badge. When the person presses a test button, the console makes a **badge** (a gateway key) that opens **one door** (this model, or the read-only tools of this server), is made for **one visit** (it is deleted when the visit ends), and stops working after **5 minutes** in any case. The badge carries the person's own rights, so the guard at the door (the gateway) decides as for any key. The person never sees the badge.

The trade-off: a new code path in the console makes keys and uses them. We accept it because the console can already make any key for any person (it is the only writer of key Secrets), so a test key gives an attacker nothing new. It is narrower than what the console can do today.

## What is built

| Part | Where |
|---|---|
| Three console endpoints (see [Public API](#public-api-changes)) | `internal/console/testcall.go` (new) |
| Test-key creation and removal | `internal/console/keyservice.go`: `createTestLocked`, `deleteTestKey` (new methods of `KeyService`, under the same lock and leader term as all key writes) |
| One new key metadata field, `consoleTest`, and its checks in the gateway policies | `internal/identity/identity.go`, `internal/controller/compile.go`, `compile_mcp.go`, `routers.go`, chart `_identity.tpl` |
| One new access-log attribute, `ambit.console_test` | chart `evidence/collector.yaml`, `internal/console/audit.go` |
| The buttons and result texts | `web/src/routes/model-detail.tsx`, `server-detail.tsx`, `web/src/lib/model-detail.ts`, `server-detail.ts` |

## How the key is made

1. The person presses a button. The browser sends `POST` with a JSON body and the session cookie (same rules as every other console write: `Content-Type: application/json` is required, the cookie is `SameSite=Lax`).
2. The console checks, in this order, and stops at the first failure: signed in with a sign-in time (`ErrSignInAgain` otherwise); person not offboarded; keys switched on (`apiKeys.enabled`); the object exists and **the person may see it** (the same function the model and server pages use); the per-person limit (below); this console holds the key Lease (`ErrNotLeader`: the answer is 503, "try again in a few seconds", as for any key write).
3. Under the key lock the console creates a Secret `ambit-key-<id>` with `NewSecretKey()` (43 random base62 characters, 256 bits from `crypto/rand`, only the SHA-256 hash is stored). It is the same kind of Secret as every key, so the gateway loads it the same way and the same admission policy fences it (only the console's service account may write it).
4. The Secret differs from a personal key in four ways:
   - `until` and `expires` are **now + 5 minutes**. `ceiling` is the same instant, so the hourly repair can never lengthen it (`recompute` takes the earlier of ceiling and sign-in age).
   - **`consoleTest`**: a list that names the only targets the key may reach (see [Scope](#scope)).
   - The key's **scope label** is `llm` for a model test and `mcp` for a server test, never `both`, so each gateway loads only the key that fits it.
   - The stored display prefix is the fixed text `console-test`, not the first characters of the key, so no part of the value is stored anywhere. The key is also labelled `ambitproject.dev/key-console-test: "true"`, which hides it from the Keys page and from the 20-key and 10-per-hour limits of personal keys.
5. The console calls the gateway with the key (see [No new trusted path](#no-new-trusted-path-into-the-gateway)), reads the answer, and **deletes the key** in a `defer` that runs on every exit (success, error, timeout, client disconnect). The gateway sees the delete within a second (measured median of a revocation in `api-keys.md`: about 350 ms).
6. The key value exists only in a local variable of the request handler and in one outgoing request header. It is never put in a struct that is logged or returned, never in a URL, never in an error message (see [The key never leaves](#the-key-never-leaves-the-handler)).

If the 401 arrives within the first 10 seconds, the console assumes the gateway has not loaded the new Secret yet and repeats the same call every 500 ms until 10 seconds after creation (measured load time of a new key: under 1 s, up to 5 s in a 1,000-key test). It never repeats after any other status, so a model call is never paid twice.

## How the key is checked

By the gateway, with the same checks as any key: the key is found by hash, `until` is compared with the request time (`ValidKey`), the offboarded block list and the agent stop list apply, the per-model and per-server AccessRule policy runs against the key's `email` and `groups`, and budgets and rate limits count the person. The console adds **no check of its own that replaces a gateway check**. The only console-side logic after the call is the explanation of a refusal (see [Results](#result-texts)).

The one new gateway check is the scope clause (next section). Everything else is unchanged.

## Scope

The key may reach exactly one thing.

| Test | `consoleTest` holds | Meaning |
|---|---|---|
| Send test call (model) | `["model:<Model object name>"]` | Only that Model's policy lets the key through. |
| List tools, Call a tool (server) | `["tool:<server>/<tool>", ...]`: **one entry for each tool of that server that is marked read-only** at the time of the test, read from the Server's `status.tools` (`readOnlyHint: true`) | The key may list and call only those tools. A tool that is not marked read-only, or a tool that is not on the list, is refused by the gateway. |

The second row keeps the rule of the server page (PR #497): the console test uses only tools the server marks read-only, and sends no arguments. The scope is not a rule in the browser: the gateway enforces it, so a key that is copied out of the console's memory still cannot call a write tool. A server with no read-only tool gets the **List tools** button only if the person's rules allow listing (the list is empty then), and no **Call a tool** button (the page says why, as it does today). Because the gateway filters `tools/list` by the same expression, **List tools shows the tools the test key may use** (the read-only ones). The result text says "N read-only tools" and links to the full list on the page.

The clause is added in one function, **after every other step of the compile**, to every `AgentgatewayModel` and to the MCP access policy:

```
model policy:  (<existing expression>) && (!has(apiKey.consoleTest) || ("model:<name>" in apiKey.consoleTest))
MCP policy:    (<existing expression>) && (!has(apiKey.consoleTest) || (type(apiKey.consoleTest) == list
                 && ("tool:" + mcp.tool.target + "/" + mcp.tool.name) in apiKey.consoleTest))
```

- It does nothing for a JWT, a personal key or an agent key (they have no `consoleTest`).
- A router object and a fallback copy are `AgentgatewayModel` objects with their own names, so a model test key is **refused** on them. The default is refuse: a target is reachable only when the list names it.
- The clause stays enforced in audit-only mode, like an agent's scope (`RelaxForAudit` keeps the agent-scope clause; it keeps this one the same way). Audit-only relaxes AccessRule decisions, not a credential's own limits. In that mode a test can show "answered" for a person whose rules would refuse; the result text then says so (the access log already carries `would be refused`).
- The public front door gate and every other route that is not a model or the MCP backend refuse a key that has `consoleTest` (`!has(apiKey.consoleTest)` joins `ambit.identity.gate` for those routes). A test key is for the private gateway only.
- **A test makes sure no object is missed**: a Go test renders every object the compile and the chart make for the gateway (including routers, fallback copies, the Codex models route, the public backend) and fails when an object that accepts an API key has neither the scope clause nor the refusal. `internal/identity/chart_test.go` already compares the chart's CEL with the Go CEL; the new fragment joins it.

## Life

- **5 minutes at most**, enforced by the gateway from `until` (`timestamp(apiKey.until) > request.startTime`), not by the console's clock. A call that starts after `until` gets 401. The test sets `until` in the past and calls the real policy expression to prove it.
- **Single use in practice**: the console deletes the key when the button's request ends. The 5 minutes is the upper limit if the delete does not happen (console crash, loss of the Lease, API server error). The repair that runs at each start of a term and every hour deletes every Secret that has the test label and is past `until`, and an owner who is offboarded loses all keys including test keys (`OffboardKeys`).
- A key is never reused for a second button press. Each press makes a new key.
- Timeouts: key creation 10 s, the gateway call 30 s for a model and 15 s per MCP request. The whole press never exceeds 60 s, so a key never outlives its own request by more than the delete.

## The person's own rights, never more

The key is made with the person's email and groups from their **current session** (the same source as a personal key's owner record, but fresher: the session's groups, not the groups at the last owner-record write). It has no group and no email the person does not have. The gateway applies AccessRules to those values. A person who may not use the model gets 403 from the gateway, and the console shows "refused" with the reason. There is **no bypass path**: the console never decides "allowed" and never sends a call the gateway has refused by another route. It always makes the call and lets the gateway answer, even when the console already believes the person has no rule, so the refusal is real and is in Audit.

Service accounts and agents have no console session and cannot press the buttons. The `consoleTest` key has an ordinary person's email, never `@svc.ambit.internal`.

## Who can create one

Any signed-in person, for an object they can see: the same visibility as the model and server pages (a person who gets 404 or "not allowed" on the page gets the same from the endpoints). It is **not an admin function**: a plain user who has just been given a rule needs to test it. An offboarded person, a session without a sign-in time, and a console that is not the key writer are refused. An administrator has no extra power here: an admin's test key carries the admin's own rights only, for one target.

The operator can switch the buttons off with `console.testCalls.enabled: false` (new chart value, default `true`). `apiKeys.enabled: false` (the emergency stop for all keys) also switches them off: the buttons show "Keys are switched off" and the endpoints answer 409.

## Early revoke

| Way | When |
|---|---|
| The console deletes the key at the end of every press | always, within the same request |
| The gateway stops it at `until` | at most 5 minutes after creation |
| Startup repair and hourly repair delete expired test keys | after a crash |
| Admin revoke by key ID (`DELETE /api/admin/keys/{id}`), which also finds hidden test keys | on demand |
| Offboarding the person | every key of the person, test keys included |
| `apiKeys.enabled: false`, or `console.testCalls.enabled: false` | emergency stop |

## Rate limit per person

In the console, in memory, per email (the same style as `ErrTooFast` for key creation): **at most 6 test presses per minute and 60 per hour, and at most 2 at the same time**. More is refused with 429 and the text "Too many test calls. Try again in a minute." The limit is lost on a console restart (accepted: the gateway's own budgets and rate limits still apply, because a test call is a normal call for them). A test key is not counted in the 20-key and 10-per-hour limits of personal keys, so the buttons cannot use up a person's real keys. The limit is not shared between console replicas: only the Lease holder writes keys, so only that pod creates test keys and holds the counters.

## Audit

- **Key events**: the existing key History gets `create` and `revoke` events for the test key (actor: the person; detail: `console test: model <name>` or `console test: server <name>`; the key's name is `console test: <object>`). The events never hold the key or its hash. Retention is as for other events.
- **Every call** made with the key is in the access log like any call, with the person's email and `ambit.key_id`, and a new attribute **`ambit.console_test`**, set from the key's metadata by the gateway (`has(apiKey.consoleTest) ? "1" : ""`), so the mark cannot be set by a request header. The attribute is a map entry in ClickHouse `LogAttributes`: no table change. The Audit list and the call panel show a "Console test" tag; the Audit API adds `consoleTest: true` to the call row; the evidence export adds one column. The key ID in the call row opens the key's History (the key itself is already deleted).
- A refused call is recorded as a refusal, so a person's tests of what they may not do are visible to auditors.
- The result panel shows the Audit call ID when the gateway gave one (MCP `tools/call`), and a link `Audit → key=<key ID>`. The key ID is not secret; it is already allowed in URLs.

## The key never leaves the handler

The key value is created in `createTestLocked`, returned to the one handler that calls the gateway, and goes out in one header (`x-api-key`). The rules, each with a test:

1. **Response bodies**: the handler returns a fixed struct (`kind`, `outcome`, `text`, `ms`, `keyId`). Every text from outside (the model's reply, a provider error, a tool result, a gateway body) passes through a redaction that replaces anything that matches `ambit_[0-9A-Za-z]{10,}` with `[key]` and is cut to 300 characters (the first line of the reply, 200). The test sends a model mock that echoes the Authorization header back and checks the response.
2. **Logs**: the handler logs the person, the object, the status and the duration. It never logs a request, a header or a URL. The HTTP client has no debug transport. The test captures `slog` output and the gateway mock's access log and searches for the key.
3. **Browser storage**: the key is never sent to the browser, so it cannot be in `localStorage`, `sessionStorage`, IndexedDB, cookies or the URL. The Playwright test reads all of them after a press.
4. **At rest**: only the hash is in the Secret; the prefix annotation is `console-test`. A test reads the Secret and the key event and searches for the value and its first 10 characters.
5. **Errors**: Go's `net/http` errors can contain the URL, not headers. The URL has no key. The console wraps errors to fixed texts ("the gateway did not answer") and logs only the error class.
6. **Memory**: Go has no safe way to wipe a string. The variable goes out of scope at the end of the handler. Accepted: a process that can read the console's memory can already make any key.

## No new trusted path into the gateway

The console calls the gateway **as a client, with the test key and nothing else**. It never sends the session cookie, never sends an identity header, never uses a service-account token of its own, never calls an internal port (for example the controller's port 8083 or the router's port), and never skips a policy. The gateway cannot tell this call from the person's curl, which is the point of the design: a bug in the console can send a wrong request, but it cannot make the gateway accept it.

Network path: the console's pod to the in-cluster Service `ambit` (the Gateway's Service) at `gateway.port`, with the `Host` header set to `llm.host` or `mcp.host`, so the same HTTPRoute and the same policies are used. The URL is read from a new setting `AMBIT_GATEWAY_URL` (the chart sets it; default `http://ambit.<namespace>.svc:<gateway.port>`). When `gateway.tls.enabled` and the HTTP port redirects to HTTPS, the console uses the TLS port, sets the server name to the host and **verifies the certificate with the CA bundle it already mounts** (`SSL_CERT_DIR`). It never turns certificate checks off. If the certificate cannot be verified, the result is "The console cannot reach the gateway securely: <reason>" and no key is sent (the key is created only after the console has opened a connection to the gateway, TLS handshake included, without sending any credential). The console's NetworkPolicy is not changed. Console to gateway is cluster-internal traffic.

The test does **not** use the public URLs `AMBIT_LLM_URL` and `AMBIT_MCP_URL`: from inside the cluster they can resolve to another place (in the kind quick start they resolve to `127.0.0.1`).

Accepted risk: when the cluster serves the private HTTP port, the key crosses the pod network in clear text for a moment. It is single-use, valid 5 minutes at most, and bound to one target.

## What happens if the console is compromised

The attacker has the console's service account. Compare with what they can already do:

| Attacker action | Before this feature | With this feature |
|---|---|---|
| Make a key for any person, any scope, 90 days | Yes (the console is the only key writer) | Same. No change. |
| Read stored keys | No: only hashes are stored | Same. Test keys have no prefix stored. |
| Read a live test key | n/a | Only by reading the console's memory during a press (seconds); the key is for one target, one person, deleted at the end. A process that can read the memory can make any key. |
| Make the console call the gateway as a person | n/a | Only with a valid session of that person. A stolen cookie can already make a full 90-day key on the Keys page, which is worse. |
| Widen a test key's scope after creation | n/a | No. The scope is in the Secret; changing a Secret needs the console's own account, and then the attacker can make any key. |
| Call a write tool through a test key | n/a | No: the key's scope has read-only tools only, and the gateway enforces it. |
| Hide their use | n/a | No: the gateway writes the access log, not the console. The mark `ambit.console_test` comes from the key's metadata. |

So the **worst case is not worse than today**. Two things reduce the risk further: a console that is compromised can be contained with `console.testCalls.enabled: false`, and `apiKeys.enabled: false` removes all keys at the gateway within seconds even if the console is down.

What the feature does add is a new place where a bug can leak a key. The rules in "The key never leaves the handler" and their tests are the controls; the structure review checks that there is no second place where the key value is formatted into text.

## Result texts

The result is a short text in plain words and a status line. The model's first line of reply is shown as text, never as HTML.

| Gateway answer | Text |
|---|---|
| 200 | "Answered in 1.2 s: <first line of the reply>. A test call may cost a few tokens." |
| 401 | "The gateway did not accept the test key. Wait a moment and try again. If it happens again, tell an administrator." |
| 403 | "Refused. No access rule allows you to use <model>." followed by the missing rule from the console's own AccessRule view (the explanation only, computed after the refusal): "Add yourself or one of your groups (<groups>) to a rule for this model." In audit-only mode: "Answered, but audit-only mode is on: your rules would have refused this call." |
| 429 | "Refused: a limit is reached (<budget or rate limit, as the gateway says>)." |
| 502, 504, provider error | "The provider failed: <provider's error, cut and cleaned>." |
| MCP initialize failed | "The gateway could not open a session with <server>." |
| MCP `tools/list` | "N read-only tools: a, b, c. (The full list is above.)" |
| MCP `tools/call` | "<tool> answered in 0.4 s: <first line>" or "<tool> is not allowed for you" or "<tool> needs arguments; the test sends none" |
| Console limit, keys off, not leader, cannot reach the gateway | One fixed sentence for each, with the reason. |

## Tests (mapped to the issue's "Done means")

All tests use a mock gateway and a mock model. No real provider is called, and no request goes to any running Ambit.

| Requirement | Test |
|---|---|
| Key's scope: another model, server or tool is refused | Go: evaluate the compiled CEL for a test key against another model, another server and a tool that is not listed; Go: the inventory test over all gateway objects |
| Expiry: a call after 5 minutes is refused | Go: key with `until` in the past; the policy expression refuses; a fake clock for the console |
| Audit records | Go: key events `create` and `revoke` with the console-test detail; the access-log attribute expression yields `1` for a test key and `""` for others and cannot be set by a header |
| A person who may and one who may not | Go with envtest: two sessions, a model with a rule for one of them; the second gets "refused" with the missing rule |
| Rate limit | Go: the 7th press in a minute is refused; two at once refused; personal key limits not used |
| The key never appears | Go: response body, `slog` output, Secret contents, key event; Playwright: `localStorage`, `sessionStorage`, IndexedDB, cookies and the URL after a press |
| Early revoke | Go: key deleted after success, after a gateway error, after a timeout, and after the client leaves |
| Result texts | Node unit tests for the texts; Playwright for the buttons (phone width, keyboard, light and dark) |

The CI e2e for these needs a cluster. Docker may be stopped on the developer's machine; the Go and Node tests above do not need one, and the final e2e runs in CI.

## Public API changes

Each is flagged in the pull request under "Public API".

1. **Console HTTP API** (new, any signed-in person): `POST /api/test/model/{name}`, `POST /api/test/server/{name}/tools`, `POST /api/test/server/{name}/call` (body `{"tool": "<name>"}`). They return `{kind, outcome, text, ms, keyId}` and never a key.
2. **Key metadata read by the gateway**: `consoleTest` (list of strings). Part of the contract between console, controller and chart, like `agentScope`.
3. **Access-log attribute** `ambit.console_test` and the Audit API field `consoleTest`; one new evidence-export column.
4. **Chart value** `console.testCalls.enabled` (default `true`) and console setting `AMBIT_GATEWAY_URL`.
5. **Key events**: no new action names; the detail text is new.

## Questions for the reviewer

1. Is the **scope clause on every gateway object** (with the inventory test as the safety net) enough, or do you want a second layer: a route-level refusal of `consoleTest` keys on any route that is not named in a short allow list?
2. **Plain HTTP inside the cluster** for the key: accepted with the reasons above, or should the console always use the TLS port when the chart has a certificate?
3. Should the console **pin the key to its own pod IP** (`sourceRanges`)? Recommendation: no. It adds little (a process that can read the memory can make any key), and the gateway may not see the pod IP when a proxy sits in front. It can be added later without a change of format.
4. **Tool arguments**: the test sends none. A read-only tool that needs arguments shows "needs arguments". Recommendation: leave it so in 0.7.0.
5. Should **admins** be able to see the hidden test keys in the Keys page (today only through the History and the admin revoke by ID)? Recommendation: no.
