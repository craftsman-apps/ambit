---
title: Look at one model or MCP server in the console
description: Click a row for a quick look, click the name for the full page, and test a model or an MCP server with a call you copy.
---

# Look at one model or MCP server in the console

**What you get:** a way to see one object (a model or an MCP server) with its status, who can use it and a test call, without leaving the list. The same two steps work on every list page that has them.

## The click rule

| You do | You get |
|---|---|
| Click a row | A **quick look** opens on the right. The list stays on the screen. |
| Click the name in the row | The **full page** of the object opens. |
| Click **Test** in the row | The full page opens at its test section. |
| Click **Open full page** in the quick look | The same page as the name. |

The quick look is the top of the page, drawn by the same code, so the two never show different facts. It has four sections: the header (display name, the object name in monospace, the status and the main actions), the problem banner (for example `Degraded: the provider rejected the key`), the facts, and **Who can use it**. The page adds the sections below them.

![Models with a quick look on the right: the facts of GLM 5.3 and the access rule that lets people in.](../assets/console/console-quick-look.png)

On a wide screen (1280 px or wider) the quick look is a column beside the list; you can drag its left edge to change its width. On a tablet (768 to 1279 px) it opens as a drawer over the list, with its own close button, and Esc closes it. On a phone (under 768 px) a row click opens the full page, because a side panel would be a page anyway.

## Address and Back button

- The quick look is in the address: `/models?model=z-ai-glm-5-3`, `/servers?server=github`. You can share the address.
- The full page is `/models/<name>` or `/servers/<name>`. The name in the address is always the object name, never the display name. A section has an anchor, for example `/models/z-ai-glm-5-3#test`.
- Opening a quick look adds one step to the browser history. Moving to another row replaces that step. So one press of **Back** closes the quick look, however many rows you looked at.
- The top bar shows `Govern / Models / z-ai-glm-5-3`. **Models** is a link: it returns to the list with the row selected.

## Keyboard

| Key | What it does |
|---|---|
| Tab | Reaches the list as one stop (the selected row, else the row you had last, else the first), then the links and buttons in that row. The other rows are reached with Up and Down. |
| Enter or Space on a row | Opens the quick look and moves focus to its heading. |
| Enter on the name | Opens the full page. |
| Up and Down | With focus on a row: move to the previous or next row. While a quick look is open, and focus is on a row or on the quick look heading: select the previous or next row, and the quick look follows. |
| Esc | Closes the quick look and returns focus to the row. |

## The model page

`/models/<name>` has these sections, in this order:

1. **Header:** display name, object name, status, and the actions **Test**, **Edit price** and **Change key** (admins). **⋯** holds **Delete…**.
2. **Problem banner:** the reason when the model is Degraded, and when its `spec.baseURL` or `spec.additionalEndpoints[].baseURL` contains a user name or password. The list shows the reason of a Degraded model under the status; the notice about the address is only on this page.
3. **Facts:** the name clients send, the provider, the base URL and the additional base URLs when it has them (admins), and (admins) where the key comes from. The console never shows a key value.
4. **Who can use it:** each access rule that names the model, as a link. If none does, the page says the model is closed to everyone until a rule names it, and offers **New access rule**. A person who is not an admin sees only the rules that include them; with none, the page says the model is not open to them.
5. **Price** and **Budgets that apply:** the price, and the budgets of the groups that can use the model (admins).
6. **Test this model:** the **Send test call** button and a call to copy.
7. **Recent use** (admins): the calls, the tokens and the estimated cost of the last 7 days (UTC days, today included), with the refused and failed calls named. **Open in Audit** opens Audit with the same model and the same days, so the number of calls there is the same. The figures come from the [usage summary](../usage.md). A console with no audit trail says "Not known: the console has no audit trail." Someone who is not an admin sees "Only admins can see recent use."
8. **Danger zone** (admins): **Delete**. It asks you to confirm and names the model.

### Test a model

The **Send test call** button makes a key that works only for this model, sends one small call, deletes the key, and shows the answer under the button: **Answered** with the first line of the reply, **Refused** (no access rule lets you use the model, or a limit is reached), or **Failed** (the provider answered with an error). The console sends the call once and never repeats it. It may cost a few tokens. The press is in Audit, marked Console test. The button is off for a model whose name is a pattern (a wildcard), and when the install turns the test buttons off (`console.testCalls.enabled=false`); the page says so. See [Console test keys](../api-keys.md#console-test-keys).

![The Test this model section after one press of Send test call: the answer "Answered. mock-echo answered in 0.0 s: pong." under the button.](../assets/console/console-model-test-call.png)

Below it, the snippet has the address of your gateway and the **name clients send** (not the object name) filled in:

```sh
read -s KEY; echo    # paste the ambit_ key, press Enter (it is not shown)

curl -s -w '\nHTTP %{http_code}\n' http://llm.localtest.me:8080/v1/chat/completions \
  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"model":"z-ai/glm-5.3","max_tokens":50,"messages":[{"role":"user","content":"Say hello in five words."}]}'
```

![The model page opened at its test section: the call to copy with z-ai/glm-5.3 in it, and the table of answers.](../assets/console/console-model-test.png)

![The model page, Recent use: 1,200 calls in 7 days with the refused and failed ones named, the tokens, the estimated cost, and Open in Audit.](../assets/console/console-model-recent-use.png)

Make the key on the **Keys** page. The call is small and may cost a few tokens. It shows in **Audit** like any other call. The answer:

| Answer | Meaning |
|---|---|
| 200 | It works. |
| 401 | The key is wrong, expired, or has no model scope. |
| 403 or unknown model | No access rule allows this model for the key's owner. |
| 502 or a provider error | The provider refused the call: a wrong model ID or no credit. |

## The MCP server page

`/servers/<name>` has these sections:

1. **Header:** display name, object name, status and **Test**.
2. **Problem banner:** `Degraded` with its reason, tools that changed since approval (the gateway hides them and refuses calls to them), and tool pinning off.
3. **Facts:** the image or URL, the transport, whether each person signs in with their own account, whether the server is on the public front door (it is also served there only when the install's front door is on), how many tools it has, and who approved it. A person who is not an admin sees no image, URL or approver, and only the approved tools, with the number that wait ([What each person sees](../console.md#what-each-person-sees)).
4. **Who can use it:** each access rule that names the server, with the tools it allows (for a person who is not an admin, the rules that include them).
5. **Tools:** each tool with its state (**Approved**; **Changed or new: waiting for approval**; **Not pinned**). For a server that needs each person's account, an admin can use **Use my account to read tools** here. When a tool is new or changed, a box above the list shows each such tool with every field that an approval covers: the description, the title, the input schema, the output schema and the annotations. For a changed tool, each field says how many lines were added and removed, and shows those lines (`+` added, `-` removed) with 3 lines around them; **Show all** shows the whole text. A field that did not change says **unchanged** and shows only a count of lines (**Show all** opens it). A tool that was approved before the console kept definitions (or a definition that is too large to keep) says so: all of its fields are shown as new. **Approve changed tools** (admins) is in this box and nowhere else; the quick look only links here (**Review changed tools**). The button approves the definitions that the page showed when it first showed them: when the server changed them since, the button is off, the page says so, and **Show the new definitions** shows them so that you read them before you approve. A tool whose definition the controller has not recorded yet, or that is not shown (above 32 KiB, or the total for the server is full), is not approved by the button: it stays hidden, the page names it and says why, and the button (**Approve the shown tools**) approves the others. A tool above 32 KiB waits until the MCP server makes it shorter; one that fits but found no room is shown after a later read of the tools, when there is room (it can stay waiting while many large tools wait). A cluster admin can approve a tool that is too large with a status patch, which is a blind approval: see [Upgrading](../upgrading.md). A hidden character (a zero-width space, a direction mark) is shown as `\u{200B}`. A script sends the `toolsVersion` that it read from `GET /api/servers` (the field `toolChanges` of that answer has what the page shows).
6. **Test this server:** two buttons and a call to copy. **List tools** asks the server for its tools. **Call a tool** calls the tool you choose in the list next to it. The list holds only tools the server marks as read-only, and the call sends no arguments. If the server marks no tool as read-only, there is no button and the page says why. The console makes a key for each press, uses it once and deletes it (see [Console test keys](../api-keys.md#console-test-keys)). The answer is under the buttons: **Answered**, **Refused** (the gateway said no to you; that is a real answer) or **Failed**, with one line of text. A tool that needs arguments is not a failure: the test sends none, so when the tool says that a required argument is missing, the answer is "Reached <tool>. It needs arguments that the test does not send." The call got to the tool, and your rules allowed it. The Time server's `get_current_time` needs a time zone, so **Call a tool** on it ends this way. Each press is in Audit. The buttons are off when the install turns them off (`console.testCalls.enabled=false`). Below them is a call to copy. It opens an MCP session, lists the tools and calls one tool with no arguments, only a tool the server marks as read-only. If there is none, it does not call a tool: add a call for a tool you know is safe. Clients see a tool as `<server>_<tool>`.
7. **Recent use** (admins): the calls of the last 7 days (UTC days, today included) and the calls per tool, with the refused and failed ones. A call with no tool name (one the gateway refused before it read the tool) is a row of its own, so the total is the number Audit shows. A tool name opens Audit for that server and tool; **Open in Audit** opens it for the server. Without an audit trail the section says "Not known: the console has no audit trail."
8. **History:** who asked for the server, who approved or denied it and when, from the requests the console kept. A server added directly or through Git has no request; the page says so. A person who is not an admin or an approver sees only their own requests.

![The page of the MCP server time: how it runs, who can use it, the tools and the test call.](../assets/console/console-server-page.png)

The test buttons, each after one press on the Time server (real answers of the gateway):

![List tools: "Answered. 1 read-only tool: get_current_time." The list holds the tools the signed-in person may use.](../assets/console/console-server-list-tools.png)

![Call a tool on get_current_time: "Reached get_current_time. It needs arguments that the test does not send."](../assets/console/console-server-call-tool.png)

![Call a tool on convert_time, which no access rule allows: "Refused. convert_time is not allowed for you."](../assets/console/console-server-call-refused.png)

The old expanding row of the MCP servers list is gone: the quick look and the page replace it. The column on the right of the MCP servers list shows the requests that wait for an approver. With a server selected, the same column shows its quick look, with a bar that says how many requests wait and a **Show** button that returns to the queue. On a wide screen, **Show** or Esc returns to the queue, and focus goes back to the row. On a tablet, the column is a drawer: **Show** opens the queue in it, and the button **Waiting for an approver** opens it too. On a phone, the queue is a section below the list.

Adding a server is a page of its own, `/servers/new`, not part of the column. An admin sees **Add server** (the server is added at once and recorded in Audit) and **Request a server**; everyone else sees only **Request a server**, and another approver decides. The page warns when no other approver is known, and a person can withdraw their own waiting request there or from the queue. See [Ask for an MCP app and approve it](request-an-app.md).

The console has no way to remove a server yet, so the page has no danger zone.

## Access rules: the panel and the form pages

On **Access rules**, a click on a row opens the rule's panel: who it lets in, what they can use, its status and the policy the gateway enforces. A person who is not an admin sees only the rules that apply to them, without the policy text. Every model and MCP server name in the panel is a link to its page (`/models/<name>`, `/servers/<name>`).

![Access rules with the panel of the rule engineering: the model and server names are links.](../assets/console/menu.png)

**New rule** and **Edit** (admins) open a full-width page, because the form has room-hungry parts: the tool list of each MCP server and the argument limits.

- **New rule** is `/access-rules/new`. Give the rule a name (any characters; the console shows the Kubernetes name it makes from it), choose who it lets in, and choose the models and MCP tools. **Create rule** saves it.
- **Edit** is `/access-rules/<name>/edit`, where `<name>` is the object name. The form has the same fields as the new page, without the name.
- **Cancel** and **Save changes** return to the list with the same filter, and the rule selected. After a rule with a new server is saved, the list says that agents can use a server only when their own scope lists it.
- **New rule with this model** (or **with this MCP server**), on a model or server that no rule names, opens the new page with that model or server already chosen: `/access-rules/new?model=<name>`.
- The old address `/access-rules?edit=<name>` still works: it opens the edit page.

![The edit page of the rule eng-time: who, the models, and the tools of the time server with an argument limit.](../assets/console/rule-form-edit.png)

Mistakes are shown next to the field with the reason, and the button says what is still to do. A rule that is managed in Git shows the same behaviour as in the panel: read-only in direct mode, and **Save changes** opens a pull request in GitOps mode. A rule that someone deleted while you edit it keeps its form, under a banner, with **Save changes** off. The page is for admins only.

## Decide on a held address

When your identity provider gives an email address to another account, the sign-in is refused and the address is held. You see it in the Overview's **Needs you** list (line **An email address is on hold for an admin's decision**) and on **Settings → Offboarding**, in the **Held addresses** section.

![The Overview with a held address in Needs you.](../assets/console/overview-held-light.png)

1. Choose **Review** on the held address (keyboard: Tab to the button and press Enter).
2. Read the dialog: the identity provider, the refused account ID, the known account ID (or **an earlier account** when only its hash is kept), the known first and last sign-in, the time and way of the refused sign-in, the counts of keys, agents and app connections, and the AccessRules and capture windows that name the address (links open them).
3. Choose one action:
   - **The same person**, when the identity provider changed the account ID of the same person. It stays off for a hold by an earlier account of the address.
   - **A new person**, after ticking **I checked the access rules that name this address**. This offboards the former person first (keys deleted, agents stopped or put on the orphan clock, app connections revoked, sessions ended).
   - **Not this account**, to refuse that account and keep the current person. Its later sign-ins stay refused without a new hold.
   - **The same person for every held address of this source**, after typing the source into the field to confirm. Earlier accounts are skipped and named in the answer.
4. If your sign-in is older than 5 minutes, the dialog shows why and offers **Sign in again**; it returns you to the same dialog. The bootstrap admin types its password again in the dialog. Every error shows its reason.

![The held-address dialog in light.](../assets/console/held-dialog-light.png)

![The held-address dialog in dark.](../assets/console/held-dialog-dark.png)

The refused person's next sign-in shows the refusal sentence on the login page:

![The login page with the sign-in refusal sentence.](../assets/console/sign-in-refused-light.png)

The API and every decision are in [Offboarding](../offboarding.md#an-address-that-arrives-with-another-account).

## Erase a person from capture

1. Open **Settings → Content capture** and choose **Erase a person** (keyboard: Tab to the button and press Enter).
2. Give the **email address of the person** and the **reason or case number**. If the address belonged to more than one person, choose "the current person (since <date>)" or "the former person (until <date>)".
3. Read the sentence: "Ambit keeps a one-way hash of this person's identity provider account IDs, so that it can tell when this email address later arrives with another account. Ambit cannot read the account ID from the hash."
4. Choose **Erase the person**. The result shows the rows deleted and the statements for an admin of ClickHouse to run. Every error shows its reason; a sign-in of more than 5 minutes offers **Sign in again**, and the bootstrap admin types the password again in the dialog.

The captured content is stored per email address: erasing one person of an address that had two persons erases the captured content of both and marks the address as never captured again. The Sessions rows and the statements are limited to the chosen person and their period. The API and the exact rules are in [Offboarding](../offboarding.md#erasing-a-person-from-capture) and [Capture the content of calls](content-capture.md#erase-a-person).

![The erasure dialog with the current/former choice and the one-way hash sentence.](../assets/console/erase-dialog-light.png)

![The erasure dialog on a phone (390 pixels wide).](../assets/console/erase-dialog-phone-light.png)

## What the pages say when something is not normal

| Situation | What you see |
|---|---|
| Loading | The header and three grey lines. |
| No such object | `There is no model named z-ai-glm-5-3. It may have been deleted.` and a link back to the list. |
| Not allowed | `Only admins can see ...` in plain words. |
| A section could not be read | The message and a **Retry** button inside that section. The other sections stay. |
| Deleted while the page is open | A banner, and the actions are off. |
| A section with nothing in it | One sentence that says what it means and what to do. |

A model has no **History** yet. A section that has no data in this release is left out.
