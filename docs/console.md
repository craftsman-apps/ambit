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
| **Waits for you** | Something waits for a decision. | MCP server requests (for admins and approvers); an MCP server whose tools changed; a model or app that was not added completely; an agent that lost its owner; an access change that is not active yet |
| **Stops soon** | A key stops within 7 days. | An agent key; a service account key; one of your own keys |
| **Near limit** | A limit is almost reached. | A budget at 80% or more of today's limit |

Lines are in this order: Fails now, Waits for you, Stops soon, Near limit. Several problems of one kind share one line, with up to three names (`4 MCP server requests wait for an approver: jira, linear, notion and 1 more`) and one button (`Review 4`). A single problem has its own line and the button **Open**. The button opens the page that has the problem.

The list shows at most 5 lines (3 on a phone). If more lines exist, **Show all 12 · 2 more lines: 1 Stops soon, 2 Near limit** opens them in place, and **Show fewer** closes them. If only one line would be hidden, it is shown. The number next to the title (`Needs you 12`) counts problems, not lines, and the dots and badges in the menu count the same problems. When nothing needs you, the list is one line: **Nothing needs you.** If a list could not be read, the strip does not say that: it says **Some checks could not be read: …** with the names, and **Retry** reads them again.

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
| **Budgets** | Budgets | Budgets at 80% or more of today's limit |

The status word is **OK**, **Check**, **Fails** or **Empty** (nothing exists yet). It is the worst problem in the card's area: **Fails** if any problem is "Fails now", **Check** for any other. Refusals and guard says **Check** when refused calls in the last 7 days are more than 25% (and at least 5) above the 7 days before. Colour is only a second sign: the word is always written. If a card cannot read its data, it shows the reason and **Retry**; the other cards stay.

### A new install

While there is no model, no access rule, no first call, or you still sign in as the bootstrap admin, the list **Set up Ambit** takes the place of **Needs you**: add a model, add an access rule, add an MCP server (optional), make the first call, connect your company sign-in. A finished step is crossed out. The list goes away when the steps that are not optional are done. The cards stay in their place and say **Empty**. Without the audit trail Ambit cannot see calls, so the first call does not hold the list back.

### If you are not an admin

You see your own areas: the models and MCP servers your access rules give you, your connections, keys and agents, and what you can use. There is no Health card, no Budgets card, no Refusals card and no chart. An approver also sees the server requests that wait. In 0.7.0 the chart of your own calls is not there yet.

![The Overview at 390 pixels wide: one column, with the chart before the cards.](assets/console/overview-phone.png)

On a phone the cards are one column and show the title, the status word, the number and the link; the problems are in **Needs you**. The chart is shown with rounded totals. In the strip, in the cards and in the chart link, every button and link can be reached with the Tab key.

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

- an **amber** dot: something waits for you (for example a server request that waits for an approver), a key stops soon or a budget is near its limit;
- a **red** dot: something is not working (an access rule that is not applied, a model or server that is degraded, a part of Ambit that does not answer).

The dot is never the only sign. The page shows a badge (**1 new**, **1 soon** for a key, **1 near** for a budget, or a red sign with a number), and a screen reader hears the words: "MCP servers, 1 request waiting for an approver", "Govern, 1 thing needs you". The badges and the **Needs you** list on the Overview are the same list, so their counts are equal.

## Make the menu narrower, or hide the page list

On a screen 1280 pixels wide or wider:

- **Drag** the right edge of the page list to change its width (160 to 320 pixels). **Double-click** the edge to set the default width (208 pixels).
- The edge is a control you can reach with the keyboard (it is named "Resize menu"): the arrow keys change the width by 16 pixels (64 with Shift), Home and End go to the smallest and the largest width.
- **Collapse menu** (the button under the logo), or dragging the edge below the smallest width, hides the page list. Only the rail stays. **Expand menu** or dragging the rail open brings it back.

Ambit remembers the width and the collapsed state in this browser (local storage). Another browser, or another computer, starts with the defaults.

When the page list is hidden, choose a section button to see its pages in a **layer** over the page. Click it, tap it, or press Enter on it: it does not need the mouse to hover. Esc closes the layer and puts the focus back on the section button; choosing a page, clicking outside or moving the focus out of the layer also closes it. Hovering over a rail button shows its name in a tooltip; Esc hides the tooltip.

![The console at 1024 pixels wide: only the rail is shown, and the pages of Evidence (Audit, Usage, Savings) are open in a layer over the page.](assets/console/menu-rail.png)

## Help and account

At the bottom of the rail:

- **Help** opens a small panel with links to the documentation, the website, the GitHub page of Ambit, the page to report an issue and the release notes of the version you have installed. It also shows the installed version (for example `Ambit 0.7.0`). The links open in a new tab. The console sends nothing to these sites: the links are plain links, so a cluster without internet access works as before.
- **Account** shows your email address and role, the color mode (System, Light or Dark) and **Sign out**.

Esc closes either panel.

## Tablets and phones

![The console at 390 pixels wide: the menu is open as a drawer over the Access rules page, with the rail on the left and the pages of Govern next to it.](assets/console/menu-phone.png)

| Width | Menu | Right column of a list page |
|---|---|---|
| 1280 pixels and wider | Open; you can resize and collapse it | Beside the list; you can resize it |
| 768 to 1279 pixels | A rail; the pages of a section open in a layer | A drawer over the list, with a close button |
| Under 768 pixels | A **Menu** button in the top bar opens a drawer | Below the list |

- **The right column** (on Access rules: the details and the form of a rule; on MCP servers: the requests that wait for an approver) is resizable like the menu. Drag its left edge, or focus it ("Resize rule details") and use the arrow keys; double-click resets it. Its width is remembered for each kind of column, not for each page.
- **The drawer** of the menu (phone) and of the right column (tablet) closes with the close button, Esc, a tap on the dimmed page, or by choosing a page. The focus moves into the drawer and stays in it while it is open, and goes back to the button, or to the row, that opened it.
- **Tables** that are wider than the screen scroll inside their own frame; the page itself never scrolls sideways, also not at 400 % zoom.
- Buttons and menu rows are at least 44 pixels high on a phone.

## Keyboard

The menu is plain links and buttons in Tab order; it uses no arrow keys, and no single-key shortcuts. The arrow keys are for the resize edges only.
