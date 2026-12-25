---
title: "The console: manage models, rules, keys, agents and audit"
sidebar_label: The console
description: How the Ambit console is laid out, what its Overview says needs you, and how to change the layout. It works on laptop, tablet and phone, in light and dark mode.
---

# The console

The console is the web page where you manage Ambit: models, access rules, MCP servers, budgets, keys and agents, and where you read the audit log. This page explains how it is laid out and how to change the layout. It works on a laptop, a tablet and a phone, in a light and a dark color mode, and every control can be reached with the keyboard.

## The Overview

![The Overview at 1280 pixels wide: the "Needs you" list with five lines, the chart of calls for the last 7 days, and six cards: Health, Models, MCP servers, Refusals and guard, Agents and keys, Budgets.](assets/console/overview.png)

The Overview is the first page after you sign in. It answers three questions: does something need me, does Ambit work, and is anything unusual. It has no filters and no period control. Every number is also on another page, comes from the same source, and links to it, so the numbers are the same everywhere.

### Needs you

The top of the page lists what needs you. One line is one kind of problem, with a severity word and one button:

| Severity | Meaning | Examples |
|---|---|---|
| **Fails now** | Something is not working. | A part of Ambit does not answer; a model or an MCP server is not ready; an access rule is not applied; an agent's stop is not confirmed by every gateway; one of your connections is broken |
| **Waits for you** | Something waits for a decision. | MCP server requests (for admins and approvers); an MCP server whose tools changed; held email addresses; a model or app that was not added completely; an agent that lost its owner; an access change that is not active yet |
| **Stops soon** | A key stops within 7 days. | An agent key; a service account key; one of your own keys |
| **Near limit** | A limit is almost reached. | A budget at 80% or more of a group or personal limit (day, week or month) |

Lines are in this order: Fails now, Waits for you, Stops soon, Near limit. Several problems of one kind share one line, with up to three names (`4 MCP server requests wait for an approver: jira, linear, notion and 1 more`) and one button (`Review 4`). A single problem has its own line and the button **Open**. The button opens the page that has the problem.

The list shows at most 5 lines (3 on a phone). If more lines exist, **Show all 12 · 2 more lines: 1 Stops soon, 2 Near limit** opens them in place, and **Show fewer** closes them. If only one line would be hidden, it is shown. The number next to the title (`Needs you 12`) counts problems, not lines, and the dots and badges in the menu count the same problems. When nothing needs you, the list is one line: **Nothing needs you.** If a list could not be read, the strip does not say that: it says **Some checks could not be read: …** with the names, and **Retry** reads them again.

The three kinds that wait for an admin (MCP server requests, MCP servers whose tools changed and held addresses) can also be sent to a team channel: see [Notifications](notifications.md). A held address line names the address (for admins) and its button opens **Settings → Offboarding**.

Admins also see a note at the bottom when personal keys of other people stop within 7 days. It is a count only. It is not an action for you: each owner sees a notice on every page.

### The 7-day chart

The chart shows the calls of the last 7 days, one bar per day (UTC days): LLM calls as a filled bar and MCP tool calls as a lighter, outlined bar on top of it, with the total above each bar. Today is marked **so far**. Next to it are the estimated cost, the share of tokens without a model price, and the failed calls. **Open Usage** opens the Usage page. The numbers come from the same summary as Usage, so each day is the same number there. Only admins see the chart.

### The six cards

Every card has the same parts: a title and one status word, one number with its caption, up to four rows (or one line when all is well), and one link at the bottom. The cards of a row always have the same height.

| Card | The number | Rows |
|---|---|---|
| **Health** | Parts of Ambit that answer (checked every 30 seconds while the Overview is open) | The parts that do not answer |
| **Models** | Models, and how many no access rule names | Models that need attention |
| **MCP servers** | Servers, and requests that wait | Servers that are not ready, changed tools, requests |
| **Refusals and guard** | Calls refused in the last 24 hours | The newest refusals, and how many calls the prompt guard acted on |
| **Agents and keys** | Agents | Agent stops, owners, keys and connections that need you |
| **Budgets** | Budgets | Budgets at 80% or more of a group or personal limit (day, week or month) |

The status word is **OK**, **Check**, **Fails** or **Empty** (nothing exists yet). It is the worst problem in the card's area: **Fails** if any problem is "Fails now", **Check** for any other. Refusals and guard says **Check** when refused calls in the last 7 days are more than 25% (and at least 5) above the 7 days before. Colour is only a second sign: the word is always written. If a card cannot read its data, it shows the reason and **Retry**; the other cards stay.

### A new install

While there is no model, no access rule, no first call, or you still sign in as the bootstrap admin, the list **Set up Ambit** takes the place of **Needs you**: add a model, add an access rule, add an MCP server (optional), make the first call, connect your company sign-in. A finished step is crossed out. The list goes away when the steps that are not optional are done. The cards stay in their place and say **Empty**. Without the audit trail Ambit cannot see calls, so the first call does not hold the list back.

### If you are not an admin

You see your own areas: the models and MCP servers your access rules give you, your connections, keys and agents, what you can use, and your own budget in the **Your budget** card under **What you can use** ([Your own budget](budgets.md#your-own-budget)). There is no Health card, no Budgets card, no Refusals card and no chart. An approver also sees the server requests that wait. In 0.7.0 the chart of your own calls is not there yet. See [What each person sees](#what-each-person-sees).

![The Overview for a person who is not an admin: the Models, MCP servers and Agents and keys cards, What you can use, and Your budget with a group limit state, estimated dollars and request meters.](assets/console/overview-your-budget-light.png)

![The same Overview in the dark color mode.](assets/console/overview-your-budget-dark.png)

![The Overview at 390 pixels wide: one column, with the chart before the cards.](assets/console/overview-phone.png)

On a phone the cards are one column and show the title, the status word, the number and the link; the problems are in **Needs you**. The chart is shown with rounded totals. In the strip, in the cards and in the chart link, every button and link can be reached with the Tab key.

### Held addresses

![The Overview at 1280 pixels wide with a held address in the Needs you list: Waits for you, one email address is on hold for an admin's decision: alice@example.com, and the Review button.](assets/console/overview-held-light.png)

![The same Overview in the dark color mode.](assets/console/overview-held-dark.png)

When a sign-in arrives with an email address that already belonged to another account of the same identity provider, the address is **held** until an admin decides. On the Overview it is a **Waits for you** line (**An email address is on hold for an admin's decision**, with the addresses and a **Review** button). The line links to **Settings → Offboarding**, where the **Held addresses** section lists each held address with the identity provider, the time of the refused sign-in and a **Review** button. A notification with the text "An email address is on hold because it arrived with another account. An admin must decide in Ambit." goes to the channel set in [Notifications](notifications.md) once for each newly held address; it does not name the address.

![Settings, Offboarding: the Held addresses section with two addresses and their Review buttons, above the SCIM connection and the records.](assets/console/offboarding-held-light.png)

![Settings, Offboarding: one held address in the decision dialog at 1280 pixels wide: the known and refused account IDs, the known first and last sign-in, the time and way of the refused sign-in, the counts of keys, agents and app connections, links to the access rules and capture windows that name the address, and the actions "The same person", "A new person" (with the access-rules tick), "Not this account", and the bulk action for every held address of the identity provider.](assets/console/held-dialog-light.png)

![The decision dialog in the dark color mode.](assets/console/held-dialog-dark.png)

The dialog (a panel that opens from **Review**; Esc or **Close** closes it and returns focus to the button) shows:

- the **address**, the **identity provider** (source), the **known account ID** (or **an earlier account** when only its hash is kept), the **refused account ID**, the first and last sign-in of the known account, and the time and way of the refused sign-in (console sign-in or OAuth sign-in);
- what the address owns: **keys**, **agents** and **app connections** as counts, the **AccessRules** that name it in `users` as links, and the **capture windows** that name it as links;
- the actions:
  - **The same person**: the identity provider changed the account ID of the same person; the person ID, keys, agents and app connections stay.
  - **A new person**: offboards the former person first (keys deleted, agents stopped or put on the orphan clock, app connections revoked, sessions ended, the access rules it names checked). **A new person** stays disabled until the box **I checked the access rules that name this address** is ticked.
  - **Not this account**: refuses the refused account and keeps the current person; its later sign-ins are refused without holding the address again or ending the person's sessions again. A hold whose refused account is one of the address's earlier accounts shows a warning; "The same person" is not offered for it.
  - **Every held address of this identity provider**: the same-person decision for every held address of the source, enabled only after the source is typed into the field to confirm. Holds whose refused account is an earlier account are skipped and the answer says so.

Every action needs a sign-in of the last 5 minutes. When the console answers that the sign-in is too old, the dialog shows the reason and **Sign in again**, which goes through the sign-in and returns to the same open dialog. The bootstrap admin types its password again in the dialog (a wrong password shows its reason). Every other error is shown with its reason too. On a phone the dialog is 390 pixels wide with no sideways scroll; it works with the keyboard alone and passes WCAG AA in light and dark.

![The held-address dialog on a phone (390 pixels wide).](assets/console/held-dialog-phone-light.png)

![The held-address dialog on a phone in the dark color mode.](assets/console/held-dialog-phone-dark.png)

![The Held addresses section on a phone (390 pixels wide).](assets/console/offboarding-held-phone-light.png)

![The Held addresses section on a phone in the dark color mode.](assets/console/offboarding-held-phone-dark.png)

**The sign-in refusal page.** A sign-in that is refused because the address belonged to another account lands on the login page with the sentence "Sign-in refused: this email address belonged to another account before. An admin of Ambit must confirm that it now belongs to you." in the same plain layout as the login page (light and dark, 390 pixels wide, keyboard). It names no account ID and offers **Back to sign in**.

![The login page with the sign-in refusal sentence at 1280 pixels wide.](assets/console/sign-in-refused-light.png)

![The sign-in refusal page in the dark color mode.](assets/console/sign-in-refused-dark.png)

![The sign-in refusal page on a phone (390 pixels wide).](assets/console/sign-in-refused-phone-light.png)

![The sign-in refusal page on a phone in the dark color mode.](assets/console/sign-in-refused-phone-dark.png)

## What each person sees

The server decides what each person gets, not the page, so the same holds for a script that calls the console API with a console session. A person who is not an admin gets a catalogue without private fields, their own things, and the rules that apply to them; an approver also reads every server request. The argument limits of a rule are shown to the people the rule includes, so they are no place for private names. A server request that names no person (made before 0.10.0, or with `kubectl`) is matched by email address. It is hidden from a new holder of the address only when Ambit recorded that the address moved.

| What | A person who is not an admin | What only an admin also gets |
|---|---|---|
| **Models** | Name, provider, price, status, and which of their own groups (or their address) opens the model | The other groups and people, the key Secret, the provider's error text |
| **MCP servers** | Name, transport, status, and the approved tools with their approved text. Of the tools that wait for approval: the names of changed tools, and the number of new ones | The address or image, who asked and who approved, the text of tools that are not approved |
| **Access rules** | Only the rules that apply to them, with their own groups and address | The other rules, groups and people, who made a rule, the policy text |
| **Server requests** | Their own requests | (an approver and an admin see every request, with its address) |
| **Open configuration changes** (GitOps) | Nothing. An approver can follow the pull request of a server request | The list |
| **Settings in the API** | No repository and no branch | Both (approvers too) |
| **Errors of a test call or a connection** | A fixed text in plain words | The text of the server or provider |
| **Your budget** (`GET /api/me/budget`) | Their own use of each person limit, with estimated dollars; the state of each group limit (Available, Almost used or Reached), with no group limit, use or percent; when each limit resets; **Not enforced**; or **Use is not known** when the counter store is not read. Groups come from the session. No other person's use | The Budgets page with every group's use and each person's use (admins only) |

Keys, agents, usage and connections are each person's own, as before; who created an agent or issued its key is shown only when it was the reader. Where something is not open to the reader, a page says **Not open to you** (in audit-only mode, **No rule for you**).

On the Overview, a person who is not an admin sees **Your budget** under **What you can use**. It uses the same meter, state words and empty line as the Budgets page, refreshes every 30 seconds, and shows one plain sentence for how agents count: calls of an agent that acts for the person count as the person's own use; an agent that acts as itself counts as its service account. The response fields and the rules that keep another person's count out of it are in [Your own budget](budgets.md#your-own-budget).

A person who connects an app can see the address of its MCP server in the sign-in redirect to the provider, because OAuth sends
it there (the parameter `resource`).

The same pages for a person who is not an admin, then for an admin:

![MCP servers for a person who is not an admin: no column for the address or the approver, a server that no rule of theirs names says Not open to you, and the queue holds only their own requests.](assets/console/normal-user-servers.png)

![MCP servers for an admin: the address, the rules, who approved, and the queue of requests.](assets/console/admin-servers.png)

![An MCP server page for a person who is not an admin: the approved tools, and a box that says how many tools wait for an admin.](assets/console/normal-user-server-page.png)

![The same kind of page for an admin, with the image and who approved the server.](assets/console/admin-server-page.png)

## The person page

`/people/<person ID>` answers "what can this person use, and why". It is for admins only. Other people see "Only admins can see this page", the same words for every person.

The page is addressed by the [person ID](audit.md#person-ids) and not by the email address, so that the address is in no URL, no browser history and no access log. For an admin, a person's address on the Audit, Agents, Keys, server request and App pages opens the page. An admin who has only the address types it under **Settings → Offboarding → Open the page of a person**. There is no list of people. Scripts find the ID with `POST /api/people/lookup` and the body `{"email": "person@example.com"}`, then read `GET /api/people/{id}` (both admins only).

- **Header:** the address, the state (active, held or offboarded) and the groups. Ambit reads groups only when a person signs in: to the console (also with `ambit key create`), or for an app or agent that they connect (OAuth). The page shows the groups of the last sign-in of each kind with its date, and counts the rules of all of them. An agent that was connected before the last sign-in for apps and agents keeps the groups of its own sign-in, for up to `oauth.maxGrantDays`: the page then says that the person may be able to use more than it lists. Tokens of your own identity provider can carry other groups, which the page does not count. Keys, their inactivity limit and Budgets go by the console sign-in only. Without any sign-in the page says that the groups are not known, and it counts no rule that names a group.
- **What this person can use:** models, MCP servers and tools, each with the access rule that allows it, whether the rule names everyone, one of their groups or their address, and whether it allows the tool only with certain arguments. The answer comes from the same rule code that the gateway policy is compiled from. A held or offboarded person can use nothing. What the gateway does not serve is not listed: a refused server, an image server that has not answered yet, a grant with argument limits while protection is off, a model without a price when the groups of every sign-in of the person have a dollar budget, and a router that the gateway does not serve or whose models are all closed to the person. A router that is listed can still refuse a request that it routes to a model the person may not use. In [audit-only mode](guides/audit-only.md) the access rules refuse nothing, and the page says that the person can use more than the list shows. While a change of the rules is not active at the gateway, the page says that the list may differ from what the gateway allows. The page also says that agents can use a server only when their own scope lists it, with a link to the person's agents.
- **Keys, agents and app connections:** names, state, dates and the last use of keys and agents ("not known" without an audit trail). No key value and no token. Older keys, agents and app connections that carry no person ID may be missing.
- **Budgets:** each budget in force of the person's groups, and each that counted their use, with one line for each limit as on the [Budgets page](budgets.md#the-budgets-page). The windows are the current minute, day, week and month (UTC): a limit for each person shows this person's use and nobody else's, and a limit for the group shows the group's use. "Use not known" means that the counter store did not answer, or that another person had the address in that window. When the store does not answer, a budget of another group cannot be found, and the page says so.
- **Offboarding record**, when there is one, and a link to Audit filtered to the person.

Each opening of the page is recorded: see [Who opened the page of a person](audit.md#who-opened-the-page-of-a-person). The page does not read again by itself; reload it to see new data.

Only the present holder of an address has a page. An earlier holder, an erased person and an ID that Ambit does not know get the same answer: "Ambit has no page for this ID or address. Either it is not known, or the data of the person was erased. An erased person who is not offboarded can still use Ambit: check Settings → Offboarding." An erasure made with v0.8.3 or earlier also hides later holders of the address.

Limits: Ambit stores no display name, so the page shows the address. A person who has never signed in to Ambit has no person ID and so no page: this covers a user who exists only over SCIM, and one who uses only tokens of your own identity provider. An address that SCIM provisioned again has no page until its next person signs in.

![The person page for an admin: groups with the date of the last sign-in, the models and tools the person can use with the rule that allows each, their keys, agents, app connections and budgets.](assets/console/person-page.png)

## The App page

A row of **Settings → Apps** opens `/settings/apps/<name>`, for admins only. It shows what was set up at the provider (the preset's steps and the callback URL) and in Ambit (client ID, scopes, the three addresses, whether the app refers to a Secret for the client secret, the preset version), the servers that use the app and the people who connected it. The client secret is never shown. It has the actions of the Apps table: **Bind to its server**, **Remove** and, for an addition that stopped half way, **Finish**. Server names in **My connections** and on a server page link to it for admins.

![The App page: the provider steps and callback URL, the settings in Ambit, the servers that use the app and the people who connected it.](assets/console/app-page.png)

## The Usage page

![The Usage page at 1280 pixels wide: period buttons, six tiles with changes from the previous period, a chart of requests per day stacked by model with one model marked "no price", and the cards LLM by model, MCP tool calls and Who.](assets/console/usage.png)

**Evidence → Usage** (admins only) shows how the gateway was used. It reads the audit trail, so it needs `evidence.enabled`; without it the page says so. All days are UTC days. The numbers come from the usage summary (see [Usage](usage.md)), and the page never reads the raw records.

- **Period.** **24 h** (yesterday and today), **7 d**, **30 d** (the default) or **Custom** with a first and a last day (at most 1,100 days). The summary is per day, so a period is always whole days.
- **Compare with the previous period.** On by default. Every tile shows the change (`▲ 12%`) against the same number of days before, and the chart draws the previous period as a dashed outline over each bar. More refused calls are shown in red and fewer errors in green; every other change is grey, because a busier week is not a problem. Each change is also written for screen readers.
- **Filters.** Choose a kind (group, person, model, MCP server, tool, outcome, key, agent, entrance, called with, platform), give a value and press **Add filter**; each filter is a chip that you remove with its **×**. A **Filter** button on a table row adds that row as a filter. A key is picked **by name**: the address holds the key ID, and a key value is never accepted, neither in the field nor in the address. A mistake is shown with its reason next to the field. The period, the compare switch, the filters and the open tabs are all in the address, so a link shows the same page and Back works.
- **Six tiles.** Requests (model requests and tool calls), Tokens, Estimated cost, Refused, Errors and Average time. Requests, Refused and Errors have an **Audit** link with the same period and filters. When an Outcome filter is on, the Refused and Errors links are left out if they would open another slice than the figure shows. A model without a price is never counted as `$0`: the cost tile names it and says what share of the tokens has no price, and the chart hatches it and tags it **no price**.
- **Requests per day.** One bar per day, stacked by model (the five with most requests, then **Other models**), with MCP tool calls as an outlined segment on top. **Daily figures** opens every number of the chart as a table: each model, MCP tool calls, the previous period, refused and errors.
- **LLM by model.** Requests, refused, errors, tokens and cost for each model. A model name opens its page when the model exists.
- **MCP tool calls.** Tabs **Server** and **Tool**: calls, refused and errors. A server or tool opens the server page.
- **Who.** Tabs **Person**, **Group**, **Key**, **Agent** and **Entrance**. A person who is in two groups counts in both group rows. A call with no known person is shown as `(no person)`, and a call on the private entrance as `private`. These rows, the Other row, a person that has only a token subject (no email) and a value that looks like a key have no **Filter** button and no **Audit** link, because the filter would not find the same calls (or, for a key, must never be put in an address).
- **Download CSV** on the page and on each card gives the table that the card shows, for the same period and filters. The first line of the file names the period, the filters and the day counting began.
- **Audit links.** Every row and every tile of Refused, Errors and Requests opens [Audit](audit.md) with the same period and filters (`model`, `server`, `tool`, `outcome`, `key`, `agent`, `ingress`, `identity`, `platform_declared`, `email`). Audit has no group filter, so a group filter is left out of these links, and the page says so.

**Counted since.** The page says on which day the usage summary began (`Counted since 2026-10-20`). It has no history before that day: earlier days have no person, key, agent, tool or refusal figures, and the first day is partial. When the period (or, with compare, the previous period) starts on that day or earlier, the note turns into a warning that says so. A part of the address that is not valid, such as a pasted key, is removed from the address at once and named on the page.

**Personal data.** The summary holds each person's email and the ID of the key they used. It keeps them for the evidence retention, `evidence.retention` (default one year), the same as the audit records, and the Who card says so. See [Offboarding](offboarding.md#stored-usage-data-of-the-person) to delete one person's rows.

**When something is missing.**

| You see | It means |
|---|---|
| **Not known: the console has no audit trail** | `evidence.enabled` is off. |
| A note, and a table of LLM requests per group and day | The usage summary table does not exist yet (the console creates it after the collector created its tables). The tiles, chart, filters and CSV come when it exists. |
| **No calls in this period** | Nothing went through the gateway on these days. With filters the page says that no call matches them. |
| An error inside one card, with **Retry** | That one read failed. The other cards are not affected. |

On a phone (390 pixels) the tiles are two in a row, the tables scroll inside their card, and the chart names fewer days. The page works with the keyboard: the tabs move with the arrow keys, Home and End, and every control is a button, a link or a form field.

![The Usage page in the dark color mode.](assets/console/usage-dark.png)

![The Usage page on a phone: tiles two in a row, the chart, and the cards one under the other.](assets/console/usage-phone.png)

## The Sessions page

![The Sessions page at 1280 pixels wide: the period, grouping, outcome and search controls, a colour key, and one card for each session with its time, a bar for its length, calls, tokens and outcome, and words such as "1 refused" and "1 failed".](assets/console/sessions.png)

**Evidence → Sessions** (admins only) answers "what did this agent or person do in this time?". It groups the calls of the audit trail into **sessions** and shows one card for each, newest first. It needs `evidence.enabled`; without it the page says that the audit store did not answer. It shows **metadata only**: who, when, which model or tool, the outcome, the time taken and the size. It never shows the text of a prompt, an answer or a tool result. All times are UTC. How a session is cut, and the API behind the page, are in [Audit](audit.md#sessions-experimental).

**Choose what to see.** All the choices are in the address, so a link, a reload or the Back button keeps them.

| Choice | Values |
|---|---|
| **Period** | Last 24 hours (default), last 7 days, last 30 days. Grouped by provider, server or tool, at most 7 days |
| **Group by** | Agent run (default: the agent, else the key, else the person), Person, Agent, Key, Provider, Server, Tool, Client session |
| **Outcome** | All, Refused (sessions with at least one refused call), Failed |
| **Search** | A person, agent, key ID, server, tool or model name. It is a text, not a pattern, and never a key: a key is refused and removed from the address |
| **Card filter** | `server`, `tool`, `model`, `reason` (a refusal code, or `none`) and the days `from` and `to` (`2026-12-04`, the end not included). They come from a row of the two cards below, replace the period while they are set (the address keeps the period that was chosen, next to `from` and `to`), and are shown with a button **Show all sessions**, which returns to that period. A session matches when one of its calls has the outcome and all of these |

**A card** has the name of the group (an agent, a person), who made the calls (an agent says whom it acts for: **Agent (acts as itself)** or **Agent for <person>**), the kind of session (**Client session**: the agent program sent its own session ID, and the card says **Claude Code session**, **Codex session** or **opencode session** when the gateway could tell the program from the header; **MCP session**: the gateway's own session of an MCP connection; **30-minute gap**: no ID, so 30 minutes without calls ended the session), the start and end, the platform the agent declared, the models and servers used, and small charts: the length, the model and tool calls, the tokens (input and output), the outcome, and **Calls over time** (12 columns, each one twelfth of the session, scaled to the busiest one, which the card says). Below them are words: `2 refused`, `1 failed` or `all OK`, the number of calls, the entrance (**Private entrance** or **Public entrance**) and what the guard did to the calls of the session (`3 calls masked`, `1 call withheld`, `2 calls with an injection found`, `4 calls compressed`; only the kinds that happened). **Every chart has its exact number written beside it** (the calls over time have all 12 counts in the text for a screen reader), and the bars are scaled to the largest session on the page (the line above the list says the three maxima). A refused call and a failed call also have words, so colour is never the only sign. A card opens the replay. Press Tab to reach a card, and Enter to open it; Esc or Back on the replay returns to the card. A calls-over-time chart, the agent's platform and the program of a session are empty for calls that were stored before 0.8.0 (see [Audit](audit.md#where-sessions-are-stored)).

If the sessions table is still being filled with older calls, the page says so. If the console cannot read the extra details of a page (who the agent acts for, the guard counts and the calls over time), the page says that once, the cards show everything else, and a missing count is never shown as zero. If the table does not exist yet, or the audit store does not answer, the page says that, with a Retry button. A person who is not an admin sees "Only admins can see Sessions" and no data. **Export CSV** downloads the sessions of the same choices (at most 10,000).

### Tool health and Most refused

![The two cards at the top of the Sessions page: Tool health with the failed and slow calls of each tool, and Most refused with the tools and models people were refused most and the reason.](assets/console/sessions-cards.png)

Two cards sit above the list. Both are for admins and show **metadata only**. They count **whole UTC days**, like [Usage](usage.md#tool-health-and-most-refused-sessions-page-cards): "7 days" is the last seven days up to today, so the numbers can differ a little from a rolling "last 7 days" in the list. How each number is made, and the API, are in [Usage](usage.md#tool-health-and-most-refused-sessions-page-cards).

- **Tool health** lists the tools with at least one failed call, or at least one call that took more than 2 seconds. Each row has the tool and its server, the **failed** calls and their share of all calls of the tool, the calls over 2 s and over 10 s, and the **people affected** (people with at least one failed call, counted by the same rule as the **People** of Most refused: the email, else the token subject, whatever agent made the call; hover the number for the definition). Every bar has its exact number written beside it. A tool with fewer than 20 calls shows "2 of 7", not a percentage. Failed is amber, refused is red; the words are always there, so colour is never the only sign. **A row opens the Sessions list** with the sessions that have a failed call of that tool in the same days. If the tool has no failed call, the row opens the sessions with any call of it. A server or tool name that looks like a key is shown as a placeholder and is not linked.
- **Most refused** lists the tools and models that were refused most, one row for each reason: "No access rule lets this person use the model, server or tool", "A Budget limit was reached", "The prompt guard refused the request", "No reason was recorded" and so on (the same words as in [Audit](audit.md)). Each row has the number of refused calls, the people (counted by the email of the call, else its token subject, whatever agent made the call) and the sessions. A row opens the Sessions list with the sessions that have such a refused call. The number of sessions in the list is the number on the row. A server, tool or model name that looks like a key is shown as a placeholder and is not linked.

  Two buttons can be on a row, for admins only, and only when they fit:
  - **Add a rule** opens the new access rule form with the server and **exactly that one tool** chosen (or the model) A model row is matched to a Model by the Model's own name first, then by the provider model ID. When two or more Models have that provider model ID and the row names none of them, the form opens with no Model chosen: choose the Model in the form. It is not shown for a Budget limit or a prompt-guard refusal, because an access rule does not change those. If the server does not list the tool, the form opens with nothing chosen, never with all tools. A row whose server, tool or model name looks like a key gets no **Add a rule** link and shows a placeholder instead of the name: a key value is never put in an address or shown in the console.
  - **Request this app** opens the request flow of **Servers → Add** for a server that the console does not know, and the form starts with the server name of the row (page address `/servers/new?how=request&name=<server name>`). A name that the form does not accept (too long, a control character, or one that looks like a key) is not used: the form is empty and says why. A name that is already used by a server or a waiting request is put in the form, with a note that the console would add four letters or digits to the saved name. A model that the console does not know has no button.

When the filter of the list comes from a card, the page shows a line with the choice (server, tool, reason, days) and a button **Show all sessions** that removes it and shows the period you had chosen (Last 24 hours when you had chosen none). If a card has no data, it says "No failed or slow calls in this period." or "No refused calls in this period."; if the audit store does not answer, it says that, with a Retry button, and the list below still works. On a phone the cards stack and the rows wrap; nothing scrolls sideways.

![The cards in the dark color mode.](assets/console/sessions-cards-dark.png)

![The cards on a phone, 390 pixels wide.](assets/console/sessions-cards-phone.png)

**Not in 0.8.0:** the **Tool health table on each MCP server page**. It comes in a 0.8.x patch.

### The replay

![The replay of one session: the header with the time, steps, outcome and tokens, the switch "Show all calls of this agent in this time", the strip of steps and the timeline with a refused and a failed step.](assets/console/session-replay.png)

A card opens **the replay**: the steps of one session as a timeline. The header gives the actor, the time (with the length), the number of steps and how many were model calls and tool calls, the outcome, the tokens (input and output) and who made the calls (the agent, the person, the key ID and the entrance). Below it:

- **The strip.** One coloured segment for each step, in order. A segment is wider when the step took longer (a log scale, so 3 ms and 3 s both stay visible). Refused steps have a `✕` and failed steps a `!` under them. A session of more than 120 steps shows a segment for each run of steps.
- **The filters** All, Model, Tools, Refused and Guard, with the number of steps in each.
- **The timeline.** Each step has the time from the start of the session (`+03:12`), the kind (Model or Tool), what it was (the model, or `server · tool`), the outcome (`OK`, `Refused · 403`, `Failed · MCP error -32603`), the time taken and the tokens (each with a small bar), the size of the request, and the guard's marks: `prompt guard: mask`, `2 masked`, `withheld: masking-failed`, `injection rejected`, `compressed`. A refused step says **why** in words ("No access rule lets this person use the model, server or tool") with the reason code beside it. Only 100 steps are drawn at a time; **Show 100 more** draws the next ones, so a session of thousands of steps stays quick.

**Show all calls of this agent in this time.** This switch is **on by default**. Many agent programs (Codex and opencode, measured for 0.8.0) send their session ID only on model calls. The tool calls of the same run then carry only an MCP session ID, so the model calls and the tool calls of one run are **two sessions**. With the switch on, the replay adds every call of the same actor in the same minutes, in time order, and marks the calls of another session with `other session`. Switch it off to see only the calls of this one session. The header always counts the session itself, and a line says how many calls of other sessions are shown.

**Copy link.** The link is the address of the page: `/sessions/<group>/<name>/<start>`, plus `?all=0` when the switch is off. The name is base64url text, so a name with `+`, `@`, `/` or any letter works. **A link never holds a key**: a key ID may be in it, a key never. An address that holds a key is not used and is replaced by the list. The link opens only for admins, and a session older than the retention of the audit records says "No session starts at this time".

Names that come from the gateway (an agent, a server, a tool) are always shown as text, never as HTML.

![The Sessions page in the dark color mode.](assets/console/sessions-dark.png)

![The replay in the dark color mode.](assets/console/session-replay-dark.png)

![The replay on a phone, 390 pixels wide: the header, the switch, the strip and the first steps.](assets/console/session-replay-phone.png)

## Content capture

![Settings, Content capture at 1280 pixels wide: the status line, the list of windows (one active, one deleted with "rows after deletion: 0"), and the form to start a window with the expected reach and the sentences about what is stored.](assets/console/capture.png)

**Settings → Content capture** (admins only; with `capture.enabled`) lists the capture windows and starts new ones. The full steps are in [Capture the content of calls](guides/content-capture.md); this part describes the screens. An approver or a viewer sees the sentence "Only admins can see content capture." and the page asks the console for nothing.

- **The status line** says how many windows are on and that outside a window no content is stored. With capture off it says how to turn it on (`capture.enabled`).
- **Windows.** One block for each window, newest first: the name (`cw-` and random letters and digits; it opens the page of the window at `/settings/capture/<name>`), the state (**Active**, **Ended**, **Stopped** or **Deleted**) with the reason in words, the scope, the time in UTC, how long the content is kept, who started it and the reason, a bar for the time used and one for the retention that is left, the calls, size, people, **views and downloads**, and **Stop now** while the window is Active. An Active window that the controller has not put into the gateway's filter shows the badge **Active · not capturing** and a warning block with the reason (this window stores no content meanwhile: `ambit-capture` stores a call in a window only while the controller lists the window as capturing, also when the call fits the scope of the window and another window exports it); the status line at the top counts such windows, and the line "N on, M not on" does not count them as on. **Stop now** asks "Stop window cw-… now?" first, and Escape or **Keep it running** leaves it on. A **Deleted** window shows when its key was destroyed, **rows after deletion: 0** and how many downloaded copies exist (the deletion does not cover them). A person of the window's scope who was erased is named with the date and the admin.
- **Start a capture window.** The scope kind (Person, Group, Agent, Server, Model), 1 to 20 values, the end (UTC), the hours to keep the content and the reason or case number (at most 200 characters). The **expected reach** (last 7 days: "1 person · 412 calls") follows the scope. The form shows the five sentences about what a window does (agents of a person or group, the model that served a call, `[start, end)` on the call's start time, cut at `capture.maxItemBytes` (256 KB by default), 2 MiB never captured) and the sentence that masking is pattern-based. Right after capture is first turned on, the console needs a few seconds to make the audit table. A start in that time is not written and the form shows **Capture is starting. Try again in a few seconds.** (HTTP 503, `Retry-After: 5`, code `capture-starting`); press the button again. A start needs a sign-in of the last 5 minutes: if yours is older, the button says **Sign in again and start**, the page sends you through the sign-in, and brings you back with the form as it was. The bootstrap admin types its password in a box instead. A person who was erased from capture is named before you press the button, and the button stays "still to do".
- **Erase a person.** **Erase a person** opens the erasure dialog (a right-hand panel; Esc or **Close** closes it and returns focus to the button). It asks for the email address and the reason or case number and shows the one-way hash sentence: "Ambit keeps a one-way hash of this person's identity provider account IDs, so that it can tell when this email address later arrives with another account. Ambit cannot read the account ID from the hash." If the address belonged to more than one person, it asks "Which person of this address?" with "the current person (since <date>)" and "the former person (until <date>)"; otherwise there is no choice. Every error shows its reason (missing fields, the person choice, a server error, and a sign-in older than 5 minutes with **Sign in again**; the bootstrap admin types the password again). The result shows the captured rows and Sessions rows deleted and the statements for an admin of ClickHouse to run. The captured content is erased for the whole email address (both persons), as the dialog and the guide say.

![Settings, Content capture: the Erase a person dialog for an address that belonged to two persons, with the current/former choice and the one-way hash sentence.](assets/console/erase-dialog-light.png)

![The erasure dialog in the dark color mode.](assets/console/erase-dialog-dark.png)

![The erasure dialog on a phone (390 pixels wide).](assets/console/erase-dialog-phone-light.png)

![The erasure dialog on a phone in the dark color mode.](assets/console/erase-dialog-phone-dark.png)

![The same page in the dark color mode.](assets/console/capture-dark.png)

![The page on a phone, 390 pixels wide.](assets/console/capture-phone.png)

### Content in the replay

![The replay of a session with the content of one step open: the arguments and the result as plain text, with the masks coloured, and the line that says who viewed it.](assets/console/session-content.png)

A session with captured calls has the badge **Content captured** on its card in [Sessions](#the-sessions-page). In its replay:

- A **lock notice** under the header names the window (a link), its scope, who started it, when its content is deleted, and that every view and download is recorded.
- A step with the badge has **Show content**. It asks for a **case reference** (proposed from the window's reason) and shows the text **in place, as plain text**. A tag, a link, a formula or Markdown in the text is shown as characters and does nothing. The guard's marks (`<EMAIL_ADDRESS>`) are coloured. The line under the text says "Viewed as … (admin) · case … · … · this view is recorded", how many steps you can still read this hour, and the earlier views of the step. **Hide content** removes the text from the page.
- If the sign-in is too old, the page says so and offers **Sign in again**, which brings you back to the same replay. The bootstrap admin gets a box for the password. When you reach the limit of 200 steps in an hour, the page says so and shows no text.
- **Download content** saves the content of the session. First it shows the confirm line, "The copy is outside the retention control", and asks for the case reference.

![The confirm line before a download.](assets/console/capture-download.png)

![The replay with content in the dark color mode.](assets/console/session-content-dark.png)

## The menu

![The console at 1280 pixels wide: a narrow rail with four sections on the left, the pages of Govern next to it, and the list of access rules with the rule details on the right.](assets/console/menu.png)

The menu has two parts:

- **The rail** (the narrow column) shows four sections: **Govern**, **Evidence**, **You** and **Settings**. Evidence and Settings are for admins. People who are not admins see Govern and You.
- **The page list** next to it shows the pages of one section.

| Section | Pages |
|---|---|
| Govern | [Overview](#the-overview), Models, Access rules, MCP servers, Budgets (admins) |
| Evidence (admins) | Audit, Usage, Savings |
| You | My connections, My keys, Agents |
| Settings (admins) | Sign-in, Apps, All keys, Service accounts, Offboarding, Evidence export, Dependencies |

**My keys** lists your own keys. **All keys** (Settings) lists the keys of everyone. **Evidence export** (Settings) makes the ZIP files for an auditor; **Evidence** is the section with the Audit, Usage and Savings pages.

The page list always shows the section of the page you are on. To look at another section, choose its button in the rail; this does not change the page. When you open a page of another section (with a link in a page, or with the browser's address), the list changes to that section. The menu remembers the last section you looked at.

A small dot on a section button means something needs you:

- a small **round amber** dot: something waits for you (for example a server request that waits for an approver), a key stops soon or a budget is near its limit;
- a larger **red diamond**: something is not working (an access rule that is not applied, a model or server that is degraded, a part of Ambit that does not answer).

The mark is never the only sign: its shape differs (a round dot or a diamond). The page also shows a badge (**1 new**, **1 soon** for a key, **1 near** for a budget, or a red sign with a number), and a screen reader hears the words: "MCP servers, 1 request waiting for an approver", "Govern, 1 thing needs you". The badges and the **Needs you** list on the Overview are the same list, so their counts are equal.

## Make the menu narrower, or hide the page list

On a screen 1280 pixels wide or wider:

- **Drag** the right edge of the page list to change its width (160 to 320 pixels). **Double-click** the edge to set the default width (208 pixels).
- The edge is a control you can reach with the keyboard (it is named "Resize menu"): the arrow keys change the width by 16 pixels (64 with Shift), Home and End go to the smallest and the largest width.
- Without dragging: the page list has the buttons **Narrower**, **Wider** and **Reset** under its pages (32 pixels per press; **Reset** sets 208 pixels). They work with the keyboard and a single click or tap.
- **Collapse menu** (the button under the logo), or dragging the edge below the smallest width, hides the page list. Only the rail stays. **Expand menu** or dragging the rail open brings it back.

On a screen 768 to 1279 pixels wide, the menu starts as a rail, and the same button, **Expand menu**, docks the page list beside the page (the page becomes narrower; the list has the default width and no resize edge). **Collapse menu** returns to the rail with layers. The button says which state it is in (`aria-expanded`) and controls the page list (`aria-controls`); Enter or Space press it, and the focus stays on it.

Ambit remembers the state in this browser (local storage), **separately for the two widths**: collapsing the menu on a laptop does not change a wide monitor, and the other way round. It also remembers the width of the wide menu. Another browser, or another computer, starts with the defaults: open at 1280 pixels and wider, a rail from 768 to 1279 pixels.

When the page list is hidden (the rail), choose a section button to see its pages in a **layer** over the page. Click it, tap it, or press Enter on it: it does not need the mouse to hover. Esc closes the layer and puts the focus back on the section button; choosing a page, clicking outside or moving the focus out of the layer also closes it. Hovering over a rail button shows its name in a tooltip; Esc hides the tooltip.

![The console at 1024 pixels wide: only the rail is shown, and the pages of Evidence (Audit, Usage, Savings) are open in a layer over the page.](assets/console/menu-rail.png)

![The same screen in the dark color mode.](assets/console/menu-rail-dark.png)

The layer, the Help and Account panels and the tooltips are always above the page content, on every page and every width.

![The console at 1024 pixels wide with the menu expanded: the page list of Govern is docked beside the Access rules page.](assets/console/menu-expanded.png)

![The same screen in the dark color mode.](assets/console/menu-expanded-dark.png)

## Help and account

At the bottom of the rail:

- **Help** opens a small panel with links to the documentation, the website, the GitHub page of Ambit, the page to report an issue and the release notes of the version you have installed. It also shows the installed version (for example `Ambit 0.8.2`). The links open in a new tab. The console sends nothing to these sites: the links are plain links, so a cluster without internet access works as before.
- **Account** shows your email address and role, the color mode (System, Light or Dark) and **Sign out**. Your role is fixed when you sign in: a change of your groups at your identity provider applies at your next sign-in, at most `console.sessionHours` later, on every page. Ambit does not receive group changes over SCIM (its SCIM endpoint provisions users only). Adding a person to the offboarding list, or SCIM deactivation or deletion, ends their open console sessions and CLI device sign-ins within a few seconds ([Offboarding](offboarding.md)).

Esc closes either panel.

## Tablets and phones

![The console at 390 pixels wide: the menu is open as a drawer over the Access rules page, with the rail on the left and the pages of Govern next to it.](assets/console/menu-phone.png)

| Width | Menu | Right column of a list page |
|---|---|---|
| 1280 pixels and wider | Open; you can resize and collapse it | Beside the list; you can resize it |
| 768 to 1279 pixels | A rail; the pages of a section open in a layer. **Expand menu** docks the list beside the page | A drawer over the list, with a close button |
| Under 768 pixels | A **Menu** button in the top bar opens a drawer | Below the list |

- **The right column** (on Access rules: the details of a rule; on MCP servers: the requests that wait for an approver) is resizable like the menu. Drag its left edge, or focus it ("Resize rule details") and use the arrow keys; double-click resets it. The buttons **Narrower**, **Wider** and **Reset** at the top of the column do the same without dragging. Its width is remembered for each kind of column, not for each page.
- **The drawer** of the menu (phone) and of the right column (tablet) closes with the close button, Esc, a tap on the dimmed page, or by choosing a page. The focus moves into the drawer and stays in it while it is open, and goes back to the button, or to the row, that opened it.
- **Tables** that are wider than the screen scroll inside their own frame; the page itself never scrolls sideways, also not at 400 % zoom.
- Buttons and menu rows are at least 44 pixels high on a phone.

## Keyboard

The menu is plain links and buttons in Tab order; it uses no arrow keys, and no single-key shortcuts. The arrow keys are for the resize edges only.
