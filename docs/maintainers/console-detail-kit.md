# The console detail kit

This page is for people who add a detail view to the console (Agents, Keys, Service accounts, the Access rule form, the Audit call panel). The kit is `web/src/components/detail.tsx`, with the shared pure helpers in `web/src/lib/detail.ts`. What belongs to one kind of object (its banners, its rules list, its test snippet) lives in `web/src/lib/<kind>-detail.ts`, never in the shared file, so that parallel packages do not edit the same file. The model page (`web/src/routes/model-detail.tsx`, `lib/model-detail.ts`) and the MCP server page (`web/src/routes/server-detail.tsx`, `lib/server-detail.ts`) are the two examples. The rule is in [Look at one model or MCP server in the console](../guides/console.md).

## The rule

A row click opens a quick-look panel on the right. The name opens the full page. The panel is sections 1 to 4 of the page, drawn by the same component, so the two cannot show different facts. The order of sections on every detail view:

| # | Section | Kit part |
|---|---|---|
| 1 | Header: display name, object name, status, main actions, `⋯` menu | `DetailHeader`, `Menu` |
| 2 | Problem banner | `Problems` |
| 3 | Facts | `Facts` |
| 4 | Access ("Who can use it") | `Section` |
| 5 | Own sub-list (price, tools, keys) | `Section` |
| 6 | Test | `Section` |
| 7 | Recent use | `Section` |
| 8 | History | `Section` |
| 9 | Danger zone, always last | `DangerZone` |

A section with no data in the current release is left out. "Who can use it" is not: its empty state is information.

## Add a view in six steps

1. **Name the kind** in `kinds` (`web/src/lib/detail.ts`): the query parameter (`?agent=`), the list's name for the "Back to" link, and the word for the texts. Put the helpers of your kind in `web/src/lib/<kind>-detail.ts`. Import the shared ones with a relative path ending in `.ts` (`./detail.ts`), because `node --test` cannot resolve the `@/` alias.
2. **Write `<Kind>Top`**: sections 1 to 4 as one component. The page and the quick look both render it. Pass the page's own actions as props; the panel gets only the links (Test, Open full page).
3. **Write `<Kind>QuickLook`**: `useDetail` finds the object in the list answer, `DetailGate` draws loading, not found, not allowed, error and deleted, and `QuickLook` is the shell:

   ```tsx
   export function AgentQuickLook({ name, onClose }: { name: string; onClose: () => void }) {
     const d = useDetail(useAgents(), (a) => a.name === name, name);
     return (
       <QuickLook key={name} fullPage={`/agents/${encodeURIComponent(name)}`} onClose={onClose}>
         <DetailGate state={d.state} kind="agent" name={name} error={d.error} onRetry={d.retry} listHref="/agents">
           {d.item && <AgentTop a={d.item} />}
         </DetailGate>
       </QuickLook>
     );
   }
   ```

   `key={name}` on `QuickLook` makes the panel start clean when the person moves to another row. The third argument of `useDetail` is the same name: the hook remembers the last object it saw so that it can tell "deleted while open" (it was there, now it is gone: a banner, actions off) from "not found" (never seen: the person typed a wrong name). When the key changes (Back from one page to another), the remembered object is forgotten, so the second page never shows the first one's data as deleted.

   `DetailGate` takes two optional props for a page that is not like the others. `notFound` is the sentence of the "not found" state; the default is "There is no <kind> named <name>. It may have been deleted." (the Sessions replay says "No session starts at this time …", because a session is found by its start time). `listSearch` is the list's search parameters; the "Back to <list>" link carries them, so the person returns to the list as they left it (the Sessions replay passes the list's filters). Every kind has a `kinds` entry in `lib/detail.ts` for the words of the states, also a kind that has a page and no quick look (`session`). The Sessions replay draws all its states with `DetailGate`, the refused read (admin only) included, which the gate tells as its "forbidden" state; a bad address in the replay's URL is drawn as "not found" with the problem as its words (the `notFound` prop). Do not copy the gate's states into a page.

   `QuickLook` takes `top`: a bar above the toolbar for a message that belongs to the list, not to the object (the MCP servers panel says how many requests wait for an approver). A panel that is not drawn by `QuickLook` (the access rules panel is part of the page's own layout) uses `TitleHeading level={2}` for its heading, so Enter on a row still moves focus to it, and `DetailSkeleton level={2}` while it loads.
4. **Write `<Kind>Page`**: `Shell` with `Crumbs`, then `DetailPage`, `DetailGate`, `<Kind>Top`, and sections 5 to 9 with `Section` (give each an `id`: it is the anchor, `#keys`). A section that reads its own data passes its query as `query`: a read in progress shows grey lines, a failed read shows the message and a Retry button inside that section only, and a query that is switched off (`enabled: false`, for data only admins can read) is not loading, so the section shows its children (say there why nothing is shown). Disable every button that changes the object with `useDeleted()`: it is true when the object was deleted while the page was open. Show an error with `errorText(error, "what")`: a 403 is told in words (`Only admins can see …`), never as a number or as the server's raw message.
   Kinds in use: `model`, `server`, `agent`, `key` (key page and quick look: `web/src/routes/key-detail.tsx`), `account` (service account page: `web/src/routes/service-account-detail.tsx`), `call` and `rule` (a quick look only: no page) and `session` (the Sessions replay: a page, no quick look). `fullPage` of `QuickLook` is optional: a kind whose objects have no page for the viewer (an admin's quick look of another person's key) passes none, and no "Open full page" link is drawn.
5. **Wire the list**: `const ql = useQuickLook("agent", names, pagePath)`; put `{...ql.rowProps(name)}` and `className={ql.rowClass(name)}` on the row; link the name to the page; put the list in the page's `SideLayout` (the shell's right column, `web/src/components/side-layout.tsx`, which documents its props) and the panel in its `side`:

   ```tsx
   <SideLayout kind="agents" label={`Quick look: ${ql.selected ?? ""}`} open={ql.selected !== undefined} onClose={ql.close} phone="hidden"
     side={ql.selected !== undefined ? <AgentQuickLook name={ql.selected} onClose={ql.close} /> : null}>
     {/* the list */}
   </SideLayout>
   ```

   `SideLayout` is the shell of the panel: beside the list on a wide screen (its width can be dragged and is remembered per `kind`), a drawer over the list on a tablet (it draws the close button and the Esc handling), and on a phone `phone="hidden"` draws nothing, because a row click opens the page there. `side={null}` draws no column at all. A list that has other content for the column when nothing is selected (MCP servers: the approver queue) passes that content as `side` and the quick look only while a row is selected, and uses `phone="below"`. A kind with no page yet (access rules) passes `{ page: false }` to `useQuickLook` and `phone="below"`, so on a phone the panel stays under the list. `{ drop: ["edit"] }` names the query parameters that a row click removes (the access rules list drops `?edit=`, so its form closes when another rule is chosen). `{ bookmarkOpensPage: true }` (the agents list) makes an address with `?agent=<name>` that is opened on a phone go to the agent's page, because no panel is drawn there; the other lists keep showing the list only. Pass `ownClose` only when the panel has its own Close control and moves focus into itself; `QuickLook` hides its Close button in the tablet drawer, so the drawer's button is the only one.
6. **Add the routes** in `main.tsx`: `validateSearch` for `?agent=` on the list and `/agents/$name` for the page.

## What the kit does for you

- **URL and Back.** The quick look is in the query string. The first open adds a history entry, moving to another row replaces it, so one Back closes the panel (`useQuickLook`). A direct link to a page or to a quick look works.
- **Keyboard.** The rows are one Tab stop (roving `tabIndex`): the selected row, else the row that had the focus last, else the first. With no panel open, Up and Down move the focus from row to row; Enter or Space opens the panel and moves focus to its heading; with a panel open, Up and Down (from a row or the heading) select the previous or next row; Esc closes and returns focus to the row. When the panel closes in another way (the browser's Back button) and the focus fell to the page, or the tablet drawer gave it back to another row, the focus goes to the row that was open. Pass the names of the rows that are drawn to `useQuickLook`, so a selected row that is not drawn yet takes no Tab stop. Each row points with `aria-describedby` at a hidden line, drawn once by `SideLayout` (`RowHint`), that says what Enter does ("Enter opens a quick look. Up and Down reach the other rows."; "Enter opens the page. ..." on a phone, for a kind with a page). `{ hint: false }` leaves the description out when the list shows a result that has no panel (Audit's invalid-key results). The links and buttons inside a row that is not the Tab stop are taken out of the Tab order (`tabindex=-1`, set by the hook), so the list is one stop plus the links of that row. At phone width (under 768 px) a row click opens the page.
- **Shared reads.** A page that needs the budgets or the gateway addresses uses `useBudgets({ enabled })` and `useGatewayUrls()` from `api.ts`, so every page shares one query key (`["budgets"]`, `["keys", false]`) and one request.
- **States.** Loading (header and three grey lines), not found (`There is no model named x. It may have been deleted.`), not allowed (`ApiError` with status 403 is told in words: use `errorText`), an API error with Retry inside the section, deleted while open (a banner; `useDeleted()` is true).
- **Breadcrumbs.** `Crumbs` for the top bar: the section word has no link, the list link can carry `search` (the selected row).
- **Anchors.** `DetailPage` scrolls to `#section` once the data is in.

## Rules that every view follows

- The URL holds the object name or the key ID, never a display name or a key value.
- The same actions, in the same words and order, on the row, the panel and the page.
- Delete is last, in the danger zone, with a confirm that names the object.
- Two ways to read the object. Models and MCP servers have no single-object endpoint: `useDetail(list, find, key)` finds the object in the list answer, so a direct link to a page loads the whole list (fine at today's sizes; add `GET /api/<kind>/{name}` when lists grow). Agents have one (`GET /api/agents/{name}`): `useDetail(useAgent(name), name)` reads it, a 404 is "not found" (or "deleted", when the object was seen before) and a 403 is "not allowed". The quick look of a row needs the list only, so a row click costs no extra request.
- Tests: `web/scripts/detail-kit.test.mjs` (shared helpers), `web/scripts/<kind>-detail.test.mjs` (`node --test`), and the Playwright specs `web/e2e/detail-kit.spec.ts` (the contract: URL, Back, keyboard, states, WCAG AA with axe) and `web/e2e/<kind>-detail.spec.ts` (the content of the kind). They share the mocked answers in `web/e2e/detail-mock.ts`; add your objects there and your kind's rows to the contract tests. Every API answer is a mock: run one with `npx playwright test e2e/detail-kit.spec.ts`: Playwright starts a local Vite server that has no `/api` proxy (see [ui-testing.md](ui-testing.md)). Run Playwright only with an explicit file path, never with a bare word filter, and never `e2e/console.spec.ts` without your own cluster.
