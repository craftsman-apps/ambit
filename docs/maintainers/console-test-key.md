# The console test key (design note, issue #484)

This page is for the people who review and maintain the console's test buttons: **Send test call** (model page), **List tools** and **Call a tool** (MCP server page). It is written before the code. It says how the short-lived test key is made and checked, what it can and cannot do, and what an attacker gains if the console is compromised. Operators get a shorter version in the API keys page (a section "Console test keys", added in the same pull request as the code).

**Design rule: fail closed.** If the console cannot prove that the gateway enforces the key's scope, it makes no test key. Every place where something can be missing (an old policy, a failed apply, a mode that relaxes rules) is covered by a check that refuses, not by a clause that is assumed.

## In plain words

Today a person who made a model or a server and an access rule must copy a snippet, find a key and run it in a terminal. The console cannot call the gateway for them, because the console has no key of the signed-in person.

The fix works like a visitor badge. When the person presses a test button, the console makes a **badge** (a gateway key) that opens **one door** (this model, or the read-only tools of this server), is made for **one visit** (it is deleted when the visit ends), and stops working after **5 minutes** in any case. The badge carries the person's own rights, so the guard at the door (the gateway) decides as for any key. The person never sees the badge.

The trade-off: a new code path in the console makes keys and uses them. We accept it because the console can already make any key for any person (it is the only writer of key Secrets), so a test key gives an attacker nothing new. It is narrower than what the console can do today. The price is a set of gateway changes (a scope check in every policy) and a readiness check; the sections below say what they are and why each is needed.

## What is built

| Part | Where |
|---|---|
| Three console endpoints (see [Public API](#public-api-changes)) | `internal/console/testcall.go` (new) |
| Test-key creation and removal | `internal/console/keyservice.go`: `createTestLocked`, `deleteTestKey` (new methods of `KeyService`) |
| Two key metadata fields, `consoleTest` and `consoleTestTargets`, and the scope clause | `internal/identity/identity.go` (the CEL), `internal/controller/reconciler.go` (adds the clause to the final objects), `routers.go`, chart `_identity.tpl`, `llm.yaml`, `mcp.yaml`, `frontdoor.yaml` |
| The readiness mark the console checks before it makes a key | `internal/controller/accesslog.go` (`ambit-access-mode`), `internal/console/testcall.go` |
| One new access-log attribute, `ambit.console_test`, and the Audit records of presses | chart `evidence/collector.yaml`, `internal/controller/accesslog.go`, `internal/console/audit.go`, a recorder like `AppRecorder` |
| The buttons and result texts | `web/src/routes/model-detail.tsx`, `server-detail.tsx`, `web/src/lib/model-detail.ts`, `server-detail.ts` |

### Step 2 as built (the model button)

- **Files:** `internal/console/testmodel.go` (the endpoint `POST /api/test/model/{name}/call` and the flow), `internal/controller/consoletest.go` (`AddConsoleTestLLMClause`, the inventory `ConsoleTestLLMMissing` and the live check `ConsoleTestLLMLiveMissing`), `charts/ambit/templates/llm.yaml` (the LLM route accepts a test key on `/v1/chat/completions` only).
- **The contract tag is now `consoleTestClause:2`**, so the first reconcile after the upgrade passes the activation gate. The mark `consoleTestLLM` is separate from `consoleTestMCP`; the model button reads only the first, the server buttons only the second.
- **Per object:** a model object (and each endpoint object) gets the clause for `"model:" + modelOf(object)`; a fallback copy (`ambitproject.dev/fallback-target`) gets the refusal and does not use `modelOf()` (fix C); every router line gets the refusal. The failover virtual model has no policy of its own; its targets are the objects above.
- **Flow (fix B):** the probe is `GET /v1/models?client_version=probe`, repeated only while the answer is 403 (every 500 ms, until the key is 10 seconds old); then one `POST /v1/chat/completions` with the Model's own name, `max_tokens` 32 and the fixed prompt "Reply with the single word: ok". The chat call is never repeated. The browser sends nothing but the Model's name in the path.
- **The console sends the chat call once.** The gateway may still try another endpoint or a fallback of the same Model when the provider fails (the retry and failover of the route); that is how every client call is served, and the fallback copies refuse a test key, so only endpoints of the same Model can answer. A router cannot take the call: the console sends the Model's own name, and the controller refuses a router whose name equals a Model's.
- **Readiness also needs the live LLM auth policy** (`ambit-llm-auth`) to carry the chat-path rule, and each live model object to have its authorization block with the clause, not only the objects the controller wrote.
- **A wildcard Model** (a name with `*`) is not tested: the console has no one name to send (409, and the button is off).
- **Audit-only mode:** a 200 carries an added sentence that the gateway answers even when the rules would refuse; the console does not compute what the rules would have said.
- **One connection for the press, and a plain 403 is not "no access rule".** The default gateway has two pods, and a new connection can reach a pod that has not loaded the key yet. The probe and the chat call use one keep-alive connection (one client per press, `MaxConnsPerHost` 1, closed at the end), so both reach the pod that answered the probe. If the chat call still gets a 403 that does not carry the gateway's denial of a Model (`model_authorization_denied`), the text says that the gateway did not accept the key and to try again; only the denial code gives the "No access rule" text. The call is still never repeated. The server press does the same: `initialize`, `tools/list` and `tools/call` use one connection, and a reply that is cut off is a failure, not half an answer, and a plain 403 on the call is "the gateway did not accept the test key" (only the JSON-RPC denial -32602 is "no access rule lets you use this tool"). If the gateway closes the connection after `initialize`, the next connection can reach another pod; the answer is then that same "did not accept" text.
- **The model button needs the LLM route.** The chart gives the console `AMBIT_TEST_LLM_URL` only when `llm.enabled` is true and `llm.host` is set. An address without a host name means "no model button"; the console starts either way. (`AMBIT_LLM_URL` stays always set: it is the address in the snippets.)
- **Known limits (accepted, from the review of step 2):**
  - *Router classifier.* The console never sends a router's name (a router's wire name cannot equal any Model's `spec.model`). A copied test key could name a router, and then the router's classifier runs one call before the router lines refuse the key. Any key of the same person can already do that, and the test key lives at most 5 minutes.
  - *Group limits of 6 a minute or less.* A press is one counted request for the per-minute limits of the person and the group (the probe is not counted). A person who has no rule can still use up to 6 requests a minute of the group's limit, the same as with a personal key, so the buttons cannot use up a group limit that is above 6 a minute.
  - *The live check reads every model object of the namespace.* One `List` of the AgentgatewayModels replaces one `Get` per model. An object that Ambit made and the controller no longer wants (for example one with a name from an older Ambit version) must carry the clause too. If the `List` fails, no object is proven, the controller removes the model-side mark, and the model button stays visible but a press answers 503 "the gateway is not ready" (a `console-refused` record, no key made).
  - *Rollback window.* When an older controller replaces this one, it writes its objects (without the clause) before it publishes `pending`, so for a few milliseconds the old mark can still pass the console's check. The same window exists for the MCP clause of step 1. It needs a controller-only downgrade, the key is already limited to 5 minutes, and the next check sees a different rules version. Closing it would need the controller to remove the mark before its first write; that is not in 0.7.0.
  - *Presses are on the Audit page.* The search mode **Console test presses** (`/api/audit?tests=true`) lists the records of `ambit.kind = console-test`: a press, or a press the console refused before it made a key. The mode **Calls** lists gateway records only (`ambit.kind` is empty). The same records are in the Audit export and the log store.
  - *The probe may be slow.* The 10-second wait applies to repeated 403 answers; a first probe that is slow and then answers 200 still leads to the one chat call. The whole press ends at 60 seconds.
  - *The e2e shows the model button against the real gateway only for an allowed model.* The refusal of another model, and of `/v1/models` without `client_version`, is shown by the chart test and the mock; a proof with a key of chosen model targets is not made yet. The server side is proven against the gateway with a key of chosen targets (`forge_test_key` in `test/lib.sh`: kubectl acts as the console's service account, so the console has no test hook): `test/stepkeys.sh` block 8c (the listed tool is answered, another tool and another server are refused, the key is refused after its `until` time) and `test/stepfd.sh` block 13 (the public Gateway refuses the key).

## How the key is made

1. The person presses a button. The browser sends `POST` with a JSON body and the session cookie (the same rules as every other console write: `Content-Type: application/json` is required and the cookie is `SameSite=Lax`). The body holds only `{"tool": "<name>"}` for **Call a tool** and is empty for the other two; unknown fields are refused.
2. The console checks, in this order, and stops at the first failure: signed in with a sign-in time (`ErrSignInAgain` otherwise); person not offboarded; keys switched on (`apiKeys.enabled`); test calls switched on; the object exists and **the person may see it** (the same function the model and server pages use); **this console holds the key Lease** (`ErrNotLeader`: the answer is 503, "try again in a few seconds"); the per-person and whole-installation limits (below, counted only after the Lease check, so a console that is not the writer never uses up a person's limit); **the gateway is ready** (next section); for **Call a tool**, the tool is in the server's read-only list (see [Scope](#scope)).
3. **Rights.** The console takes the person's email and groups exactly as `createLocked` does for a personal key: if the session's sign-in is newer than the owner record, the session's groups are written to the owner record first; the key then carries the **owner record's groups** (`o.Groups`), never the session's own groups. A session that is older than the owner record (the person signed in again elsewhere and lost a group) therefore gets the newer, smaller set. The key never carries a group that the person's personal keys would not carry.
4. Under the key lock the console creates a Secret `ambit-key-<id>` with `NewSecretKey()` (43 random base62 characters from `crypto/rand`; only the SHA-256 hash is stored). It is the same kind of Secret as every key, so the gateway loads it the same way and the same admission policy fences it (only the console's service account may write it).
5. The Secret differs from a personal key in these ways:
   - `until`, `expires` and `ceiling` are **now + 5 minutes**. The repair can never lengthen it (`recompute` takes the earlier of ceiling and sign-in age), and refresh and repair never rewrite a test key at all (they leave it or delete it).
   - **`consoleTest: true`**, a field that is **always present** on a test key, and **`consoleTestTargets`**, the list of the only targets the key may reach (see [Scope](#scope)). The mark and the list are separate on purpose: every check depends on the mark, so a list that is empty, missing or has the wrong type can only make the key refuse everything, never allow everything. The console never makes a test key with an empty list.
   - The key's scope label is `llm` for a model test and `mcp` for a server test, never `both`, so each gateway loads only the key that fits it.
   - The stored display prefix is the fixed text `console-test`, not the first characters of the key, so no part of the value is stored anywhere. The Secret has the label `ambitproject.dev/key-console-test: "true"` (internal; people who use `kubectl` will see it). The test label keeps the key out of the 20-key and 10-per-hour limits of personal keys and out of the person's own Keys list (admins see it, see [Early revoke](#early-revoke)).
6. The console calls the gateway with the key (see [No new trusted path](#no-new-trusted-path-into-the-gateway)), reads the answer, and **deletes the key** (see [Life](#life) for how the delete is made safe). The gateway sees the delete within a second (the measured median of a revocation in the API keys page: about 350 ms).
7. The key value exists only in a local variable of the request handler and in one outgoing request header. It is never put in a struct that is logged or returned, never in a URL, never in an error message (see [The key never leaves](#the-key-never-leaves-the-handler)).

**Waiting for the gateway to load the key.** With keys on, the gateway answers **403** for every failed check, an unknown key included (there is no separate 401). A new key can be unknown for a moment: the measured load time is under 1 s, up to 5 s in a 1,000-key test. The console therefore repeats a call that gets the gateway's own 403 every 500 ms until 10 seconds after the key was created. The console never repeats the real call. It uses a **readiness probe** that only the identity gate checks and that nothing counts, then sends the real call **once**:
- **MCP (step 1):** `initialize` has no per-tool check and Budgets do not count it, so the console repeats `initialize` (every 500 ms until 10 seconds after creation), then sends `tools/list` or `tools/call` once.
- **Model (step 2):** the probe is `GET /v1/models?client_version=probe` on the Codex models route. It answers `{"models":[]}` behind the same identity gate, reaches no model and is not counted by the per-minute Budgets. Test keys are **allowed on that one route** (it shows nothing). Repeating the chat call instead would count every retry against the person's and the group's per-minute limits, could use up the limit of a whole group, and could turn a "no rule" refusal into a "limit reached" text that the console caused itself. A real refusal then shows at once, with the right reason. (The issue lists "401 key problem"; with keys on it is a 403, and the results table below says so.)

## The gateway must be ready (fail closed)

A scope clause that is "added in the compile" can be missing in three situations: while the controller has not yet re-rendered the policies after an upgrade; when an apply fails and the old object stays; and in audit-only mode, where `RelaxForAudit` replaces a policy's whole expression. A design that only adds the clause is open in all three. Therefore:

1. **The clause is added last.** The reconciler adds the scope clause to the **final** object list, after `RelaxForAudit`, `CompileRouters` and `RefuseUnpriced`, just before apply. Audit-only mode relaxes AccessRule decisions, not a credential's own limits (like an agent's scope, which stays enforced in that mode).
2. **The inventory check runs at runtime and in tests.** One function walks the final list and reports every object that accepts an API key but carries neither the scope clause nor a refusal of `consoleTest` keys. The unit test runs it in enforce mode and in audit-only mode, for models, routers, endpoint objects, fallback copies, the MCP policies (private and public) and every other route of the chart.
3. **A readiness mark that proves the clause is in force.** The mark is bound to the clause in four ways:
   - **The clause is part of the rules version.** The rules version is computed over the final objects, with the clause (or, equally, a fixed contract tag such as `consoleTestClause:1` is added to the input of `RulesVersion`). Adding or removing the clause is then a change of the rules version. It passes the activation gate like any rules change: the controller waits until agentgateway has accepted the written generation, with no rejection since the write. Kubernetes writes that succeeded are not enough; activation is.
   - **The mark is written only in `publishMode`**, that is, after activation, together with the version it covers (the place and the method of `AgentScopeKey`). It is never written after apply alone. It is removed at the start of any cycle that changes objects and whenever an apply, the activation or the inventory check fails.
   - **Each part has its own mark**: `consoleTestMCP` (the MCP policies carry the clause) and `consoleTestLLM` (every model object, router line and LLM route carries it), each holding the rules version it covers. A console that offers server buttons reads only `consoleTestMCP`; a console that offers the model button also needs `consoleTestLLM`. A controller that knows only the MCP clause never writes the LLM mark, so the model button stays off.
   - **A downgrade cannot leave a mark that is trusted.** An older controller (after `helm rollback`, or only its image) computes a rules version without the clause, so its version can never equal the version in a mark written by a newer controller. The console makes no key unless the mark equals the rules version **currently** published in the same ConfigMap, and no change is pending. An older controller also never removes the mark, which is why the comparison with the current version is the check, not the presence of the mark.
   The console reads the marks on **every press**. The answer otherwise is 503: "The gateway rules are being updated. Try again in a minute. If this lasts, an administrator can run `ambit check` or read the conditions of the controller." (one failed apply of any object withholds the mark for everyone: that is fail closed, and the text tells the administrator where to look). The mark is about what agentgateway's controller accepted, not about each proxy pod; a rejection on one pod after an agentgateway upgrade is not checked again (the same limit as the agent scope).
   **The mark is protected like the agent acknowledgement:** a ValidatingAdmissionPolicy by name (like `ambit-agent-ack-writer`) lets only the controller (and the garbage collector and namespace controller) create or update the ConfigMap `ambit-access-mode`. Anyone may delete it, because a deleted mark refuses. The console's service account has every verb on ConfigMaps in the namespace, so without this policy it could write a false mark. The mark is the gate of two features (agent keys and test keys).
4. **Chart-level refusals deploy with the console.** Rules that live in the chart (below) are in force as soon as the chart is upgraded, so they hold during the upgrade window even before the readiness mark exists.

## How the key is checked

By the gateway, with the same checks as any key: the key is found by hash, `until` is compared with the request time (`ValidKey`), the offboarded block list and the agent stop list apply, the per-model and per-server AccessRule policy runs against the key's `email` and `groups`, and budgets and rate limits count the person. The console adds **no check of its own that replaces a gateway check**. Its own checks (visibility of the object, the read-only tool list, the limits, the readiness mark) can only refuse earlier; they never allow what the gateway would refuse. After the call the console only explains a refusal (see [Result texts](#result-texts)).

## Scope

The key may reach exactly one thing.

| Test | Targets in `consoleTestTargets` | Meaning |
|---|---|---|
| Send test call (model) | `["model:<Model name>"]` | Only that Model's policy lets the key through. The name is the Model's own name (the `ambitproject.dev/model` label, `modelOf()`), the same for the objects made for `additionalEndpoints` (`<model>`, `<model>-ep1`, ...), which share requests. |
| List tools | `["tool:<server>/<tool>", ...]`: one entry for each tool of that server that is marked read-only at the time of the press, read from the Server's `status.tools` (`readOnlyHint: true`) | The key may list and call only those tools. |
| Call a tool | `["tool:<server>/<tool>"]`: **only the one tool** that was asked for | The console first checks that the tool is in the read-only list and refuses otherwise, so the browser's choice of a tool name is never trusted. |

The tool rule is the one of the server page (PR #497): the console test uses only tools the server marks read-only, and sends no arguments. A server with **no read-only tool gets no test key at all** (both buttons are off and the page says why, as it does today): an empty list is never sent. Because the gateway filters `tools/list` by the same expression, **List tools shows the tools the test key may use** (the read-only ones); the text says "N read-only tools" and the page shows the full list as before. A tool's `readOnlyHint` is a claim by the server itself, so the guarantee is: the key cannot call a tool that the server does not mark read-only.

The clause has one form in every policy (a test key is one with the mark; anything with the mark and without a proper list for this target is refused):

```
!has(apiKey.consoleTest) ||
  (apiKey.consoleTest == true && has(apiKey.consoleTestTargets) && type(apiKey.consoleTestTargets) == list
   && <target> in apiKey.consoleTestTargets)

model policy:  <target> = "model:<Model name>"
MCP policy:    <target> = "tool:" + mcp.tool.target + "/" + mcp.tool.name
```

- It does nothing for a JWT, a personal key or an agent key (they have no `consoleTest`).
- **Router objects.** A router's virtual model has no authorization of its own: its access is in each target line (`when`). Every such line gets `!has(apiKey.consoleTest)`, so a test key matches no line and the router answers 400. A model test key is refused on routers by construction, not by an assumption about what the gateway does after the pick. Router lines are part of the inventory check.
- **Fallback copies** (`-fbN`, the objects with the label `ambitproject.dev/fallback-target`) get the refusal and do **not** use `modelOf()` (a copy carries the label of the fallback's Model, so `modelOf()` would accept a test key for that Model on another model's copy). All other objects use `modelOf()`. The inventory check and a test follow this rule. The console cannot see which target answered, because the gateway's 403 is the same for all; for a Model that has a fallback the result may add: "If the main model failed, its fallback may have refused the test key."
- **Routes that are not a model or the MCP backend** refuse a key that has `consoleTest` (a separate helper adds `!has(apiKey.consoleTest)` for them; `ambit.identity.gate` is shared by the LLM and MCP auth rules, so it is **not** changed: changing it would refuse test keys on the routes they are made for): the front door and any route added later that the inventory check finds, **except** the Codex models route, which allows test keys for the model readiness probe (step 2). The **LLM route** is shared by all model paths, so its auth rule adds `!has(apiKey.consoleTest) || request.path == "/v1/chat/completions"` (the one path the console sends): a test key cannot be used for `/v1/models`, `/v1/embeddings`, `/v1/responses` or `/v1/messages`. A test key is for the private gateway only.

## Life

- **5 minutes at most**, enforced by the gateway from `until` (`timestamp(apiKey.until) > request.startTime`), not by the console's clock. A call that starts after `until` is refused. The gateway checks `until` when a request starts: a stream that starts just before the end may continue after it. For the console's own calls the 60-second limit below bounds this; for a key copied out of the console it is accepted (the key still has one target and the person's rights).
- **Single use in practice**: the console deletes the key when the press ends. The delete is made to work in the common failure cases:
  - it uses its own context, `context.WithoutCancel(request context)` with a 10-second timeout, so a client that disconnects does not cancel it;
  - it deletes with the Secret's **UID as the only precondition** (not the resource version), so a refresh or repair that touched the Secret at the same moment cannot make it fail with a conflict, and refresh and repair never update a test key;
  - it is allowed **outside the leadership term**. A delete can only reduce access, so a console that has just lost the Lease still deletes the key it made. Rejecting a delete there would leave the key live for 5 minutes.
- If the delete still fails, the 5 minutes remain the limit, and **the repair at the start of each term and every hour deletes every Secret with the test label that is older than 2 minutes (by `metadata.creationTimestamp`, which the API server sets; the `created` annotation is written by the console and can be rewritten by a holder of its token) or whose `until` is later than 5 minutes after that time**. No press lasts longer than 60 seconds, so a test key older than 2 minutes is not from a press. The repair records each such deletion as a `repair-delete` key event (a rare event, kept like other key events). An offboarded person loses all keys including test keys.
- A key is never reused for a second button press. Each press makes a new key. For a person who never made a key, a press creates the owner record, as `createLocked` does (harmless).
- Timeouts: key creation 10 s; the gateway wait (above) 10 s; the gateway call 30 s for a model and 15 s per MCP request. The whole press never exceeds 60 s.
- At the end of an MCP test the console sends `DELETE` for the MCP session (`Mcp-Session-Id`), so the gateway and the upstream server (whose session may hold the person's Connection token) do not keep it open. A successful `initialize` opens sessions to every server of the MCP backend, not only the tested one (existing behaviour of the backend); the `DELETE` closes them.

## The person's own rights, never more

See step 3 of [How the key is made](#how-the-key-is-made): the key carries the owner record's email and groups, made with the same step as a personal key. The gateway applies AccessRules to those values. A person who may not use the model is refused by the gateway, and the console shows "refused" with the reason. There is **no bypass path**: the console never decides "allowed", and it always makes the call and lets the gateway answer, even when it already believes the person has no rule, so the refusal is real and is in Audit.

Service accounts and agents have no console session and cannot press the buttons. The key has an ordinary person's email, never `@svc.ambit.internal`.

## Who can create one

Any signed-in person, for an object they can see: the same visibility as the model and server pages (a person who gets 404 or "not allowed" on the page gets the same from the endpoints). It is **not an admin function**: a plain user who has just been given a rule needs to test it. An offboarded person, a session without a sign-in time, and a console that is not the key writer are refused. An administrator has no extra power here: an admin's test key carries the admin's own rights only, for one target.

The operator can switch the buttons off with `console.testCalls.enabled: false` (new chart value, default `true`). This stops new test keys; it does not contain a compromised console. `apiKeys.enabled: false` (the emergency stop for all keys) also switches the buttons off (the endpoints answer 409) and is the control that stops keys at the gateway.

## Early revoke

| Way | When |
|---|---|
| The console deletes the key at the end of every press | always, in the same request |
| The gateway stops it at `until` | at most 5 minutes after creation |
| Term-start and hourly repair delete test keys older than 2 minutes or with a wrong lifetime | after a crash, or after a mislabelled key |
| Admin revoke by key ID (`DELETE /api/admin/keys/{id}`) | on demand. **Admins see live test keys** in the admin key list, with a "Console test" tag; the person's own list does not show them. |
| Offboarding the person | every key of the person, test keys included |
| `apiKeys.enabled: false` | emergency stop for all keys, at the gateway |

## Rate limits

In the console, in memory (the same style as `ErrTooFast` for key creation), counted after the Lease check:

- **Per person: at most 6 presses per minute and 60 per hour, and 2 at the same time.** More is refused with 429: "Too many test calls. Try again in a minute."
- **For the whole installation: at most 20 live test keys and 60 creations per minute.** The answer is 429 and says that the limit is for the whole installation. Each press creates and deletes a Secret, and every gateway pod reloads its keys after each change; a flood from many people must not slow the loading of keys, and with it the speed of a revocation (stopping an agent, offboarding a person).

The counters are lost on a console restart (accepted: the gateway's own budgets and rate limits still count the person, because a test call is a normal call for them). A test key is not counted in the 20-key and 10-per-hour limits of personal keys, so the buttons cannot use up a person's real keys.

## What operators should know

- The runtime inventory check sees only the controller's objects; chart routes are covered by the unit test. **A policy an operator writes that selects the Ambit key labels would accept test keys** (they are ordinary keys with a mark). Such a policy must refuse keys that have `consoleTest`.
- The installation cap of 20 live test keys can be used up by 10 people who press at the same moment (2 each); then everyone else gets 429 for a short time. Accepted for 0.7.0.
- The press record goes through a non-blocking recorder, so a record can be dropped when the collector is down. The existing alert `AmbitConsoleAuditSendFailed` covers this.
- The gateway's own access log still has every call, so a dropped press record does not hide a call.
- After a rollback to the previous console version, test keys that are still live appear on the Keys page for at most 5 minutes. This is harmless.

## Audit

- **One Audit record per press**, written by the console through a recorder like the one of MCP app requests (`AppRecorder`, OTLP to the collector, `ambit.kind = console-test`, non-blocking). It holds the person, the object (model or server and tool), the key ID, the time of creation and deletion, and the outcome (answered, refused, provider failed, console limit, gateway not ready). It never holds the key or its hash. We do **not** write a key-event ConfigMap for each press: two ConfigMaps per press kept 400 days would put every press into etcd and slow the key History. If the installation has no Audit store, the console logs one line per press (person, object, key ID, outcome) and writes no event. A `repair-delete` event is the only key event this feature writes, and it is rare.
- **Every call** made with the key is in the access log like any call, with the person's email and `ambit.key_id`, and a new attribute **`ambit.console_test`**, built like the other key attributes: only for a valid key (`ValidKey`), from the key's metadata (`has(apiKey.consoleTest) ? "1" : ""`), so a request header cannot set it. It is added to the chart's access-log policy **and** to the policy the controller writes for the public Gateway. It is a map entry in ClickHouse `LogAttributes`: no table change.
- The Audit list and the call panel show a "Console test" tag. The Audit API adds a boolean `consoleTest` to the call row; the evidence export adds one column. The key ID is not secret; the call row links to the Audit records by key ID (the key itself is already deleted).
- A refused call is recorded as a refusal, so a person's tests of what they may not do are visible to auditors.

## The key never leaves the handler

The key value is created in `createTestLocked`, returned to the one handler that calls the gateway, and goes out in one header (`x-api-key`). The rules, each with a test:

1. **Response bodies**: the handler returns a fixed struct (`kind`, `outcome`, `text`, `ms`, `keyId`). Every text from outside (the model's reply, a provider error, a tool result, a gateway body) passes through a redaction that replaces anything that matches `ambit_[0-9A-Za-z]{10,}` with `[key]` and is cut to 300 characters (the first line of a reply, 200). The test runs against a **mock gateway** that echoes the request header back (not a mock model behind the real gateway: the real routes remove `x-api-key` and `authorization` before they reach a model or a server, so a model mock behind them sees no key; a separate test checks that those header filters stay in the chart).
2. **Logs**: the handler logs the person, the object, the status and the duration. It never logs a request, a header or a URL. The HTTP client has no debug transport. The test captures `slog` output and the mock gateway's access log and searches for the key.
3. **Browser storage**: the key is never sent to the browser, so it cannot be in `localStorage`, `sessionStorage`, IndexedDB, cookies or the URL. The Playwright test reads all of them after a press.
4. **At rest**: only the hash is in the Secret; the prefix annotation is `console-test`. A test reads the Secret and the Audit record and searches for the value and its first 10 characters.
5. **Errors**: the console wraps errors to fixed texts ("the gateway did not answer") and logs only the error class.
6. **Bodies are built with `json.Marshal`**, never by joining strings, for the chat request, the JSON-RPC requests and the response of the endpoints. The model name and the tool name come from the console's own records, not from the browser (apart from the tool name, which is checked against the read-only list first).
7. **Memory**: Go has no safe way to wipe a string. The variable goes out of scope at the end of the handler. Accepted: a process that can read the console's memory can already make any key.

## No new trusted path into the gateway

The console calls the gateway **as a client, with the test key and nothing else**. It never sends the session cookie, never sends an identity header, never uses a service-account token of its own, never calls an internal port (for example the controller's port 8083 or the router's port), and never skips a policy. The gateway cannot tell this call from the person's `curl`, which is the point of the design: a bug in the console can send a wrong request, but it cannot make the gateway accept it. No console endpoint accepts an API key as a login (only the existing self-revoke takes one, and it can only delete that key).

**Network path.** The console's pod calls the in-cluster Service `ambit` (the Gateway's Service) at the Gateway port, with the `Host` header set to `llm.host` or `mcp.host`, so the same HTTPRoute and the same policies are used. The address is **not a free setting**: the chart derives it from the Gateway Service and port and gives it to the console as an internal setting (`AMBIT_GATEWAY_URL`, not documented as an operator setting). The console refuses an address whose host is not a cluster Service name (`*.svc` or `*.svc.cluster.local`), and refuses `http` when `gateway.tls.enabled` is true. When TLS is on, the console uses the TLS port, sets the server name to the host and **verifies the certificate with the CA bundle it already mounts** (`SSL_CERT_DIR`); there is no setting to skip it. If the certificate cannot be verified, the result is "The console cannot reach the gateway securely: <reason>" and no key is made (the key is created only after the console has opened a connection to the gateway, TLS handshake included, without sending any credential). When TLS is off, plain HTTP goes to the in-cluster Service: every personal key of every client already crosses the same network in clear text in that setup, so the test key adds no new exposure.

**The HTTP client is its own.** It has `Proxy: nil` (the console honours `HTTPS_PROXY` for the price list; the key must never go through a proxy) and `CheckRedirect` returning `http.ErrUseLastResponse` (Go copies custom headers such as `x-api-key` to the target of a redirect). A test for each. The test does **not** use the public URLs `AMBIT_LLM_URL` and `AMBIT_MCP_URL`: from inside the cluster they can resolve to another place (in the kind quick start they resolve to `127.0.0.1`). The console's NetworkPolicy is not changed.

## What happens if the console is compromised

"Compromised" has two meanings, and the controls differ.

- **A bug or changed code in the console.** The attacker runs as the console. The table compares with what they can already do.
- **Only the service account token.** The attacker can write Secrets but does not control the console's code. They can add the test label to a long-lived key to hide it from the person's Keys page and from the key limits, and every call would be tagged "Console test", which looks harmless. This is why admins see test keys, and why the repair (which runs in the real console code) deletes any key that has the test label and a wrong lifetime and records it as `repair-delete`.

| Attacker action | Before this feature | With this feature |
|---|---|---|
| Make a key for any person, any scope, 90 days | Yes (the console is the only key writer) | Same. No change. |
| Read stored keys | No: only hashes are stored | Same. Test keys store no part of the value. |
| Read a live test key | n/a | Only by reading the console's memory during a press (seconds). The key is for one target and one person, and is deleted at the end. A process that can read the memory can make any key. |
| Make the console call the gateway as a person | n/a | Only with a valid session of that person. A stolen cookie can already make a full 90-day key on the Keys page, which is worse. |
| Widen a test key's scope after creation | n/a | No. The scope is in the Secret; changing a Secret needs the console's account, and then the attacker can make any key. |
| Call a tool that the server does not mark read-only | n/a | No: the gateway enforces the key's list. |
| Hide a long-lived key as a "test key" | n/a | Visible to admins; deleted and recorded by the repair within the hour. |
| Hide their use | n/a | No: the gateway writes the access log, not the console. The mark `ambit.console_test` comes from the key's metadata. |

The **worst case is not worse than today.** Controls: `apiKeys.enabled: false` stops every key at the gateway within seconds even if the console is down; `console.testCalls.enabled: false` stops a faulty console from making new test keys (it does not contain a compromise). What the feature adds is a new place where a bug can leak a key. The rules in "The key never leaves the handler" and their tests are the controls; the structure review checks that there is no second place where the key value is formatted into text.

## Result texts

The result is a short text in plain words and a status line. The model's first line of reply is shown as text, never as HTML.

| Gateway answer | Text |
|---|---|
| 200 | "Answered in 1.2 s: <first line of the reply>. A test call may cost a few tokens." |
| 403 (still 403 after the wait) | "Refused." followed by the reason the console can find from its own view. Causes and texts: no AccessRule allows you: "No access rule allows you to use <model>. Add yourself or one of your groups (<groups>) to a rule."; the model has no price and your group has a money budget: "This model has no price, so groups with a money budget are refused."; you are offboarded: "Your access is switched off."; a fallback model refused the test key: see [Scope](#scope); no cause found: "The gateway refused the call. The Audit page shows why." In audit-only mode: "Answered, but audit-only mode is on: your rules would have refused this call." |
| 429 | "Refused: a limit is reached (<budget or rate limit, as the gateway says>)." |
| 502, 504, provider error | "The provider failed: <provider's error, cut and cleaned>." |
| MCP `initialize` failed | "The gateway could not open a session with <server>." |
| MCP `tools/list` | "N read-only tools: a, b, c. (The full list is above.)" |
| MCP `tools/call` | "<tool> answered in 0.4 s: <first line>"; "<tool> is not allowed for you" (outcome refused) when the gateway answers 403, or HTTP 400 with the JSON-RPC error -32602 (what the real gateway answers for a tool the rules hide; measured on kind, 2026-12-05; another protocol error, for example a timeout, is "Failed"); "Reached <tool>. It needs arguments that the test does not send." (outcome `reached`, neutral) when the tool says that a required argument is missing (the words of the common MCP SDKs; a tool that words it differently is shown as its own error) |
| Console refuses (limits, keys off, not the writer, gateway not ready, cannot reach the gateway) | One fixed sentence for each, with the reason. |

## Tests (mapped to the issue's "Done means")

All tests use a mock gateway and a mock model. No real provider is called, and no request goes to any running Ambit.

| Requirement | Test |
|---|---|
| Scope: another model, server or tool is refused | Go: evaluate the compiled CEL for a test key against another model, another server and a tool that is not listed; a key with an empty, missing, or wrong-type target list and a key with `consoleTest: false`: all refused; the inventory check on the final object list in enforce mode **and** audit-only mode, including routers, endpoint objects, fallback copies and the public backend |
| Fail closed | Go: no key when the readiness mark is missing, removed after a failed apply, written by a controller whose rules version differs (downgrade), or while the clause is written but not yet active; the mark is written only in `publishMode`; the admission policy refuses a write of `ambit-access-mode` by the console; no key for a server with no read-only tool |
| Expiry: a call after 5 minutes is refused | Go: key with `until` in the past; the policy expression refuses; a fake clock for the console |
| Audit | Go: the Audit record of a press (success, refusal, delete failure); the access-log attribute is `1` for a test key and `""` otherwise and cannot be set by a header; the public gateway's policy has it |
| A person who may and one who may not | Go with envtest: two sessions, a model with a rule for one of them; the second gets "refused" with the right reason |
| Rights are never more | Go: a session with an older group set than the owner record gets the owner record's groups |
| Rate limits | Go: the 7th press in a minute is refused; two at once refused; the whole-installation limit; a console that is not the leader does not use up the limit; personal key limits are not used |
| The key never appears | Go: response body, `slog` output, Secret contents, Audit record; Playwright: `localStorage`, `sessionStorage`, IndexedDB, cookies and the URL after a press; the redaction |
| Deletion | Go: key deleted after success, gateway error, timeout, client disconnect, a conflicting refresh, and a lost term; the repair deletes a test key older than 2 minutes and one with a wrong lifetime |
| HTTP client | Go: no proxy is used although `HTTPS_PROXY` is set; a redirect is not followed and the header is not sent to the target; a non-cluster host and `http` with TLS on are refused |
| Result texts | Node unit tests for the texts; Playwright for the buttons (phone width, keyboard, light and dark) |

The CI e2e for these needs a cluster. Docker may be stopped on the developer's machine; the Go and Node tests above do not need one, and the final e2e runs in CI.

## Public API changes

Each is flagged in the pull request under "Public API".

1. **Console HTTP API** (new, any signed-in person): `POST /api/test/model/{name}`, `POST /api/test/server/{name}/tools`, `POST /api/test/server/{name}/call` (body `{"tool": "<name>"}`, unknown fields refused). They return `{kind, outcome, text, ms, keyId}` and never a key. **They are internal to the web app and marked unstable**; they are not part of the documented API for scripts.
2. **Key metadata** `consoleTest` and `consoleTestTargets`, and the Secret label `ambitproject.dev/key-console-test`: an **internal** contract between console, controller and chart, not documented as a public field.
3. **Access-log attribute** `ambit.console_test` (value `"1"` or `""`), the Audit API field `consoleTest` (boolean), and one evidence-export column: public, because auditors need them.
4. **Chart value** `console.testCalls.enabled` (default `true`): public. `AMBIT_GATEWAY_URL` is internal. The keys `consoleTestMCP` and `consoleTestLLM` of `ambit-access-mode` and the admission policy that protects that ConfigMap are internal.
5. **Audit record kind** `console-test` (internal, readable in the Audit export) and the key event `repair-delete`.

## Size, and a smaller option

The safe design is larger than the first draft: besides the console code it needs a final-list step in the reconciler, a readiness mark, router and route changes in the chart, an inventory check, and an Audit recorder. Each part is small, and the readiness mark and the inventory check are what make the rest safe. We think the feature is worth it, and build it in two steps so each is reviewable:

1. **Server tests first** (List tools, Call a tool), in its own pull request: one MCP policy, no routers, no endpoint objects. An MCP-only key is not loaded by the LLM gateway (the `key-llm` label), so this step makes **no LLM change**. It brings the whole safety frame (readiness mark `consoleTestMCP`, final-list clause, mark-and-list metadata, rights, deletion, limits, Audit, client).
2. **Model test second**, in a later pull request and only after it passes its own review: adds the per-model clause, the router lines, the endpoint-object naming, the fallback rule, the LLM path rule, the Codex-route probe and the mark `consoleTestLLM`. If it cannot be made safe in 0.7.0, the model button moves to the next release and the snippet stays.

**Smaller option, if the owner wants a smaller change in 0.7.0:** ship only step 1 and keep the copyable snippet for models. The model button is the one that costs the most review (routers, endpoints, fallbacks, one shared route) and, unlike a tool test, can cost money.

## Reviewer's answers to the five questions (taken into the design)

1. A second layer at route level: yes, as the chart-level refusals above, which deploy with the console. They cannot replace the per-object clause (a route cannot tell which model a request is for). The real second layer is the readiness mark.
2. Plain HTTP inside the cluster: TLS whenever `gateway.tls.enabled` is true, with no setting to skip it; plain HTTP to the in-cluster Service when TLS is off. No proxy, no redirects.
3. Pin the key to the console pod's IP: no. Source ranges are checked only on the MCP route, `source.address` depends on the front-door client-address settings, and the value is small. Reconsider if clusters with TLS off become common.
4. Tool arguments: none in 0.7.0; the endpoint accepts only `{"tool"}`.
5. Admins see live test keys, with a "Console test" tag, but not in the person's own list.
