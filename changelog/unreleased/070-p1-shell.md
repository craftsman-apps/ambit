- The console has a new left menu. A narrow rail with four sections (Govern, Evidence, You, Settings) sits next to a list
  of the pages of one section; the section of the current page is always the one shown. Every page has an icon, and a
  section shows a dot when something waits for you (a server request) or needs attention (an access rule that is not
  applied, a degraded model or server). The account (name, role, color mode, Sign out) and a new Help menu (documentation,
  website, GitHub, report an issue, release notes and the installed version) are at the bottom of the rail. The menu order is
  now Models, Access rules, MCP servers, like the Overview cards. The two Keys pages are called "My keys" and "All keys",
  and the Settings page "Evidence" is called "Evidence export". The counts next to Models, Access rules and MCP servers are gone.
- You can change the width of the console panels: drag the edge of the page list (or use the arrow keys on it), double click
  to reset; drag it below its minimum, or use the button, to collapse it to the rail. The right column of the Access rules
  and MCP servers pages resizes the same way. Both widths and the collapsed state are remembered in the browser.
- The console works on tablets and phones. From 768 to 1279 pixels the menu is a rail whose page lists open on click, tap or
  Enter, and the right column is a drawer over the list. Under 768 pixels a Menu button in the top bar opens the menu as a
  drawer, tables scroll inside themselves, and the page does not scroll sideways.
- `GET /api/config` of the console also returns `version`, the installed Ambit version.
