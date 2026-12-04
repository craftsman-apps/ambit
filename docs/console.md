# The console

The console is the web page where you manage Ambit: models, access rules, MCP servers, budgets, keys and agents, and where you read the audit log. This page explains how it is laid out and how to change the layout. It works on a laptop, a tablet and a phone, in a light and a dark color mode, and every control can be reached with the keyboard.

## The menu

![The console at 1280 pixels wide: a narrow rail with four sections on the left, the pages of Govern next to it, and the list of access rules with the rule details on the right.](assets/console/menu.png)

The menu has two parts:

- **The rail** (the narrow column) shows four sections: **Govern**, **Evidence**, **You** and **Settings**. Evidence and Settings are for admins. People who are not admins see Govern and You.
- **The page list** next to it shows the pages of one section.

| Section | Pages |
|---|---|
| Govern | Overview, Models, Access rules, MCP servers, Budgets (admins) |
| Evidence (admins) | Audit, Usage, Savings |
| You | My connections, My keys, Agents |
| Settings (admins) | Sign-in, Apps, All keys, Service accounts, Offboarding, Evidence export, Dependencies |

**My keys** lists your own keys. **All keys** (Settings) lists the keys of everyone. **Evidence export** (Settings) makes the ZIP files for an auditor; **Evidence** is the section with the Audit, Usage and Savings pages.

The page list always shows the section of the page you are on. To look at another section, choose its button in the rail; this does not change the page. When you open a page of another section (with a link in a page, or with the browser's address), the list changes to that section. The menu remembers the last section you looked at.

A small dot on a section button means something needs you:

- an **amber** dot: something waits for you (for example a server request that waits for an approver);
- a **red** dot: something needs attention (an access rule that is not applied, a model or server that is degraded, a server whose tools changed).

The dot is never the only sign. The page shows a badge (**1 new**, or a red sign with a number), and a screen reader hears the words: "MCP servers, 1 request waiting for an approver", "Govern, 1 thing needs you".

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
