# The console detail kit

This page is for people who add a detail view to the console (Agents, Keys, Service accounts, the Access rule form, the Audit call panel). The kit is `web/src/components/detail.tsx`, with the pure helpers in `web/src/lib/detail.ts`. The model page (`web/src/routes/model-detail.tsx`) and the MCP server page (`web/src/routes/server-detail.tsx`) are the two examples. The rule is in [Look at one model or MCP server in the console](../guides/console.md).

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

1. **Name the kind** in `kinds` (`web/src/lib/detail.ts`): the query parameter (`?agent=`), the list path, the words for the texts.
2. **Write `<Kind>Top`**: sections 1 to 4 as one component. The page and the quick look both render it. Pass the page's own actions as props; the panel gets only the links (Test, Open full page).
3. **Write `<Kind>QuickLook`**: `useDetail` finds the object in the list answer, `DetailGate` draws loading, not found, not allowed, error and deleted, and `QuickLook` is the shell:

   ```tsx
   export function AgentQuickLook({ name, onClose }: { name: string; onClose: () => void }) {
     const d = useDetail(useAgents(), (a) => a.name === name);
     return (
       <QuickLook key={name} label={`Quick look: ${name}`} fullPage={`/agents/${encodeURIComponent(name)}`} onClose={onClose}>
         <DetailGate state={d.state} kind="agent" name={name} error={d.error} onRetry={d.retry} listHref="/agents">
           {d.item && <AgentTop a={d.item} />}
         </DetailGate>
       </QuickLook>
     );
   }
   ```

   `key={name}` makes the panel start clean when the person moves to another row.
4. **Write `<Kind>Page`**: `Shell` with `Crumbs`, then `DetailPage`, `DetailGate`, `<Kind>Top`, and sections 5 to 9 with `Section` (give each an `id`: it is the anchor, `#keys`). A section that reads its own data passes its query as `query`: a failed read shows the message and a Retry button inside that section only. Disable buttons with `useDeleted()`.
5. **Wire the list**: `const ql = useQuickLook("agent", names, pagePath)`; put `{...ql.rowProps(name)}` and `className={ql.rowClass(name)}` on the row; link the name to the page; render `{ql.selected && <AgentQuickLook name={ql.selected} onClose={ql.close} />}` inside a `quickLookGrid` container.
6. **Add the routes** in `main.tsx`: `validateSearch` for `?agent=` on the list and `/agents/$name` for the page.

## What the kit does for you

- **URL and Back.** The quick look is in the query string. The first open adds a history entry, moving to another row replaces it, so one Back closes the panel (`useQuickLook`). A direct link to a page or to a quick look works.
- **Keyboard.** Rows get `tabIndex`; Enter opens the panel and moves focus to its heading; Up and Down (from a row or the heading) select the previous or next row; Esc closes and returns focus to the row. At phone width (under 768 px) a row click opens the page.
- **States.** Loading (header and three grey lines), not found (`There is no model named x. It may have been deleted.`), not allowed (`ApiError` with status 403 is told in words: use `errorText`), an API error with Retry inside the section, deleted while open (a banner; `useDeleted()` is true).
- **Breadcrumbs.** `Crumbs` for the top bar: the section word has no link, the list link can carry `search` (the selected row).
- **Anchors.** `DetailPage` scrolls to `#section` once the data is in.

## Rules that every view follows

- The URL holds the object name or the key ID, never a display name or a key value.
- The same actions, in the same words and order, on the row, the panel and the page.
- Delete is last, in the danger zone, with a confirm that names the object.
- Single-object endpoints do not exist yet: `useDetail` reads the list answer. A direct link to a page loads the whole list. That is fine at today's sizes; add `GET /api/<kind>/{name}` when lists grow.
- Tests: `web/scripts/detail.test.mjs` (pure helpers, `node --test`) and `web/e2e/detail.spec.ts` (URL, Back, keyboard, states, WCAG AA with axe, all with mocked answers: run it with `AMBIT_URL=http://localhost:5198 npx playwright test e2e/detail.spec.ts` against a dev server that has no `/api` proxy). Add your kind to the same spec.
