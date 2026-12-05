# Audit

The **Audit** page (**Evidence → Audit**, admins only) lists the calls that went through the gateway: model requests and MCP tool calls, the refused ones too. It reads the audit trail in ClickHouse (`evidence.enabled: true`). Without it the page says that the audit store did not answer.

**What Audit records, and what it does not.** With audit on, every request that reaches a gateway as an HTTP request is a record, refused ones too, with who made it (when the credential was valid), what it asked for, the status and the reason the gateway or the guard gave. With audit off (the default install) no request is recorded durably. Two kinds of refusal never reach Audit: a connection that is refused before any HTTP request (no PROXY protocol header, a wrong TLS name; see [the public front door](front-door.md#load-balancers-and-the-client-address)), and a request that never reaches the gateway. **Delivery is best effort:** records travel from the gateway to ClickHouse through a collector that drops records under memory pressure or when its queue is full (the alert `AmbitAuditLogsDropped` fires, see [Alerts](alerts.md)), so a missing record does not prove that nothing happened. The guard's own records (compression, injection, masking and withheld results) are best effort in the same way.

## Search

Press **Search** with no filter to list **all calls** of the period, newest first. No email is needed. The period starts as yesterday and today (UTC); change **From** and **To** (both days are included).

The page shows 100 calls at a time. The line above the table gives the total ("250 calls, showing 101–200"). **Previous** and **Next** move between pages. Calls are ordered by time, newest first; a call that arrives while you page moves the later pages by one. Protocol messages (`tools/list`, `initialize` and the like) are left out; tick **Show protocol messages** to include them.

Every filter is optional. Filters work alone and together; a call must match all of the filters you give.

| Field | What it matches |
|---|---|
| **Email** | The person the call was made as. A call of a person-mode [agent](agents.md) counts as its owner's. Refusals that the gateway logged without an email are included |
| **Model** | The model the call used. For a call the gateway refused before it chose a model, the name the client asked for. For a call that went through a [router](routing.md), the router's name matches too |
| **MCP server** | The server of a tool call, by the name of the `McpServer` |
| **Tool** | The tool name. Combine it with a server: two servers can have a tool with the same name |
| **Outcome** | The same outcome as the Outcome column. **OK**; **Refused by policy** (no or bad sign-in, a rule, offboarding, a budget, an unpriced model, a tool the person may not use, a call that `ambit-guard` refused, or a result that the [injection guard](concepts.md#injection-guard) refused); **Failed** (any other error, or a status of 400 and up; this includes a JSON-RPC error that an MCP server answered, shown as `MCP error <code>`, which counted as OK before 0.7.0, and a result that the guard could not check); or **Would be refused (audit-only mode)** (served, and the rules would have refused it; shown only while [audit-only mode](guides/audit-only.md) is on or the page has such calls). Calls that audit-only mode marks in another way (no verdict, another model, mark missing) are in none of the first three |
| **Key** | The calls made with one key. See below |
| **Called with** | **Service accounts** (every call made with a [service account](service-accounts.md) key), **Personal and agent keys**, or **Sign-in tokens** |
| **Agent**, **Declared platform** | Calls of one [agent](agents.md), or of agents that declare one platform |
| **Entrance** | **Private** or **Public** (the [public front door](front-door.md)) |

If nothing matches, the page lists the filters it used ("No calls of the model mock/echo, with the outcome Refused by policy in this period."). A model or server that does not exist gives an empty result, not an error.

![Audit with the filters and the first page of 523 calls: the counts, the calls with their outcome, and Previous and Next.](assets/console/audit-search.png)

### Search by key

The **Key** field is a list. Each entry shows the key's **name**. When two keys have the same name, the entry also shows the owner and the first characters of the key (`Starts with`, as on the Keys page), only to tell them apart. The list holds personal keys, agent keys and service account keys.

No field in the console accepts a key, and the other fields refuse text that looks like one (a model, server, tool, email, agent or platform that holds `ambit_` and more characters is dropped, not kept in the box and not sent). The address holds the **key ID** (12 characters, for example `abcdefghij23`), never the key. A key in a search box or in a link would leak into the browser history, logs and shared links. If a link holds anything else under `key`, the console removes it from the address, does not send it, and says so. The API also refuses it (see below).

A key that was deleted is not in the list. Its calls are still in Audit: open a link with its ID, and the list shows "Key abcdefghij23 (not in the list)".

## The call panel

Each call is one line in the table: the time, what it was, the server or model, the outcome and the tokens, with short badges (service account, agent, public, injection, shortened). Click a row, or focus it with Tab and press Enter, to open the **call panel** on the right (on a tablet it is a drawer; on a phone it is under the table). **Esc** closes it, and **Up** and **Down** move to the call before or after. The panel holds every fact of the call:

- the time (UTC), and who made it: a person, a service account, or an agent with its mode, its declared platform (what the owner said; Ambit does not check it), the owner when the key was made, and the owner now;
- what it was called with (a personal or agent key, a service account key, a sign-in token) and the key ID, never a key;
- the entrance (private or public), the request, and the **MCP server** or **model**, each a link to its page;
- the outcome and the reason (a call that `ambit-guard` refused shows the guard's rule and reason, for example `rule limit-message: argument message must not contain secret`, and counts as **refused**; a result that the injection guard refused counts as **refused** too (`MCP error -32001`), and a result that the guard could not check counts as **failed** (`MCP error -32603`), each with the reason of the withhold from the guard's record), and, in [audit-only mode](guides/audit-only.md), the verdict and the version of the rules;
- what the prompt guard did, the injection rules that found something, the result compression lines, how many places the guard **masked** in the result, and the **reason** when the guard **withheld** the result (never the content of a result);
- the tokens, and the call ID.

![The call panel next to the Audit table: an MCP call with its injection finding and its compressed result.](assets/console/audit-call.png)

The call ID is in the address (`?call=<id>`), so you can send a link to one call. The page finds the call in the period of the search (the two days in the dates): if you open a link to an old call, set **From** and **To** to include it. The gateway gives a call ID to MCP tool calls. Any other call (a model request, a refused call, a call from before 0.5.0) has none; the panel names it by its time instead (`call=at-2026-12-04T09:58:00.123456789Z`), shows "no call ID", and a link to it finds it by that time.

## The search is in the address

Every field of the search, the period and the page are in the address of the page, so you can send a link, open it in another tab and get the same form and the same results. **Back** goes to the earlier search. The names are the same as in the API:

| Address | Meaning |
|---|---|
| `email`, `model`, `server`, `tool`, `outcome`, `agent`, `ingress` | The filters above. `outcome` is `allowed`, `refused`, `failed` or `would-refuse` |
| `key` | A key ID |
| `identity` | `service-account`, `key` or `jwt` |
| `platform` | The declared platform |
| `from`, `to` | Days (UTC), `2026-12-03` |
| `page` | The page, from 1 |
| `call` | A call ID: opens the call panel (see above). Searching again closes it |
| `protocol` | `true` shows protocol messages |
| `mode` | `invalid` (requests with an invalid key) or `approvals` (MCP app requests and approvals) |

A value that is not valid (a name with spaces in `agent`, a date that is not a date, a key that is not a key ID) is ignored. An address with no parameter does not search until you press **Search**.

Example: `/audit?server=github&outcome=refused&from=2026-12-03&to=2026-12-04` lists the refused calls to the server `github` on those two days.

## Export CSV

**Export CSV** exports exactly the current filters: all pages of the search, not only the page you see, up to the newest 10,000 calls. The export ends at the moment you press the button, so new calls do not shift its pages (a call the collector stores late, with an older time, can still move the pages by one). If **Only results with an injection finding** is ticked, the file holds only those calls. If there are more, the page says so; narrow the period or the filters. The last columns are `call_id`, `masked_places` (how many places the guard masked) and `withheld_reason`.

## Two other searches

Choose another **Search** mode to list the requests made with an **invalid key** (wrong, revoked or expired; they have no person), the **MCP app requests and approvals**, the **Refused sign-ins and console requests**, or the **Console test presses**. These take only the period (and, for approvals, refusals and presses, an email).

The refusals list shows each refusal that is not a call to a gateway: a refused sign-in of a hosted agent, a refused consent or token request, the sign-in rate limit, a console API request answered with `401` or `403`, a refused `ambit key create` sign-in, and a key or agent that the console would not make. Each row has the time, the area, the person (or, for `ambit-auth` refusals with no person, the caller's address), the console role, the route, the reason and the HTTP status. The areas and reasons are in [Compliance](compliance.md#refused-sign-ins-and-console-requests). **Export CSV** exports the list. Repeats of the same refusal in a loop are counted in the `suppressed` column of the next row, not written one by one.

## API

`GET /api/audit` (admins). Answers `200` with JSON, `400` for a wrong parameter, `502` when the audit store does not answer.

| Parameter | Value |
|---|---|
| `email` | A person's email. Empty or absent: everyone |
| `agent` | An agent's name (`a-z`, `0-9`, `.`, `_`, `-`, at most 64 characters) |
| `platform_declared` | A declared platform, same characters |
| `ingress` | `private` or `public` |
| `model`, `server`, `tool` | A name, at most 200 characters, exactly as the call rows show it |
| `outcome` | `allowed`, `refused`, `failed` or `would-refuse` |
| `call` | A call ID (the `callId` of a call): exactly one call, or none. Give a `from` and a `to` that include its time. The console uses it to open the call panel |
| `key` | A **key ID**: 12 characters from `a-z` and `2-7`. Take it from `GET /api/admin/keys` (`id`). Anything else, a key included, gives `400` and is not repeated in the answer. The text filters (`email`, `agent`, `platform_declared`, `model`, `server`, `tool`) refuse a value that holds a key (`ambit_` and more characters) in the same way |
| `identity` | `service-account`, `key` or `jwt` |
| `guard` | `any` lists only the calls the prompt guard acted on: it rejected them, would have rejected them (audit-only mode) or masked them. The Overview uses it to count guard findings |
| `protocol` | `false` leaves out protocol messages (`tools/list`, `initialize`). Absent: they are included |
| `from`, `to` | `2026-12-03` or RFC 3339; the end is not included. Default: the last 30 days |
| `limit` | Calls to return, 1 to 1000. Default 1000. The console asks for 100 |
| `offset` | Calls to skip, newest first. Default 0 |

`invalidKey=true`, `approvals=true`, `refusals=true` and `tests=true` are separate searches and do not mix with the filters above or with each other. They take no `limit` or `offset` (a request with one is answered 400): they show the newest 1000. `refusals=true` takes `email`, `from` and `to`, and answers `{refusals, email, from, to, limited}`: the newest 1000 refusals first, `limited` is `true` when there are more. Each refusal has `time`, `area`, `reason`, `actor`, `role`, `route`, `status`, `agent`, `grant`, `client`, `source` and `suppressed`. `tests=true` takes the same parameters and answers `{tests, email, from, to, limited}`: the presses of the test buttons of the server and model pages (including the presses the console refused before it made a key), newest 1000 first. Each press has `time`, `actor`, `role`, `object` (`server/<name>` or `model/<name>`), `action`, `tool`, `outcome`, `reason`, `keyId`, `keyDeleted` and `suppressed`.

The answer has `calls`, the `total` of calls that match (without `limit` and `offset`), `limit`, `offset`, and `limited`, which is `true` when more calls match than the answer holds. If only the count fails (for example a time-out on a very large period), the calls are still returned, `total` is `null` and `limited` is `true` when the answer is full. It also repeats the filters. Each call has `callId` (the gateway's ID of the call; absent for calls from before 0.5.0), `masking` (`{"count": 3}`: how many places the guard masked in the result; absent when nothing was masked or without `evidence.enabled`), `withheld` (`{"reason": "injection-rejected"}`: why the guard withheld the result, see [Withheld results](concepts.md#withheld-results); absent otherwise), `time`, `email`, `server`, `tool`, `model`, `status`, `error`, `keyId`, `identity`, the token counts and the fields described in [Agents](agents.md#audit).

```sh
# The refused calls of the last two days, 100 at a time (second page):
curl -s -b "$COOKIES" "$CONSOLE/api/audit?outcome=refused&from=2026-12-03&to=2026-12-05&limit=100&offset=100"

# Every call made with one key (the ID comes from GET /api/admin/keys):
curl -s -b "$COOKIES" "$CONSOLE/api/audit?key=abcdefghij23&from=2026-12-01&to=2026-12-08"

# Every call of every service account:
curl -s -b "$COOKIES" "$CONSOLE/api/audit?identity=service-account"
```

### Cost of a search without an email

A search with no email reads the whole period. The audit store keeps its records by time, so the period is the limit: every search has one, and the total is counted over the same period. A search of a few days is quick; a search of a whole year with no filter reads every record of the year. Narrow the period or add a filter for a large audit trail.
