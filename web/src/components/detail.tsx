// The detail kit (issue 479): one way to look at one object, for Models, MCP servers and the pages that follow
// (Agents, Keys, Service accounts, Access rule form, Audit call panel). docs/maintainers/console-detail-kit.md says how to use it.
//
// The rule: a row click opens a quick-look panel on the right, the name opens the full page, and the panel is the top
// four sections of the page, drawn by the same components. The order of sections on every detail view:
//   1 header · 2 problem banner · 3 facts · 4 who can use it · 5 own sub-list · 6 test · 7 recent use · 8 history · 9 danger zone
// A section with no data in this release is left out, except "Who can use it", whose empty state is information.
//
// The pieces:
//   useQuickLook(kind, names)  list side: URL (?model=), Back, keyboard, row props
//   QuickLook                  the panel content (SideLayout is the column or the drawer around it)
//   Crumbs                     linked breadcrumbs for the top bar (Shell's crumb prop)
//   DetailPage, PageNav        the page layout and its in-page section links
//   DetailHeader, Menu         section 1
//   Problems, Facts, Section, Empty, DangerZone    sections 2 to 9
//   useDetail, DetailGate      loading, not found, not allowed, error and deleted states
import { createContext, useContext, useEffect, useLayoutEffect, useRef, useState, type ComponentProps, type ReactNode } from "react";
import { Link, useNavigate, useRouter, useRouterState, useSearch } from "@tanstack/react-router";
import type { UseQueryResult } from "@tanstack/react-query";
import { ApiError } from "@/api";
import { Button } from "@/components/ui/button";
import { useLayout } from "@/lib/panels";
import { cn } from "@/lib/utils";
import { deletedText, forbiddenKindText, forbiddenText, kinds, neighbour, notFoundText, type Kind } from "@/lib/detail";

// The link of the detail views, and a link that looks like the outline buttons next to it.
export const linkClass = "text-accent-text underline";
export const LinkButton = ({ children, ...p }: ComponentProps<typeof Link>) =>
  <Button asChild variant="outline" className="w-auto"><Link {...p}>{children}</Link></Button>;

const InPanel = createContext(false);
const DeletedContext = createContext({ deleted: false });
// True on a page whose object was deleted while it was open: buttons that change the object are disabled.
export const useDeleted = () => useContext(DeletedContext).deleted;

// Enter on a row asks for focus to move to the panel heading once the panel shows. The request names the panel it is for
// (the URL parameter of the kind and the object name), not a time limit (issue 609): a slow panel still gets its focus, and
// the request is dropped when that panel closes or another one opens or is chosen by mouse, so it cannot pull focus away later.
// The heading takes it only when the address names the same object.
const ROW_WAIT_MS = 10_000; // how long a closed panel's row is waited for when it is not in the list (issue 663)
type PanelFocus = { param: string; name: string };
const panelFocus: { request: PanelFocus | null } = { request: null };

const isField = (t: EventTarget | null) => t instanceof HTMLElement && !!t.closest("input, textarea, select, [contenteditable='true']");
// Focus goes back to the row after the next turn of the event loop. open() cancels a request that is still waiting: a busy
// page can run the timer late, after Enter on the row already opened the panel, and it would take focus from the new heading.
let rowFocusTimer: ReturnType<typeof setTimeout> | undefined;
// ifIdle: the request is dropped when, by the time the timer runs, the user has put the focus on something else (F8, issue 619).
const focusRow = (name: string, ifIdle = false) => {
  clearTimeout(rowFocusTimer);
  rowFocusTimer = setTimeout(() => {
    const a = document.activeElement;
    if (ifIdle && a && a !== document.body && !(a instanceof HTMLElement && a.dataset.row !== undefined && a.dataset.row !== name)) return;
    document.querySelector<HTMLElement>(`[data-row="${CSS.escape(name)}"]`)?.focus();
  }, 0);
};

// ---- List side: URL, Back, keyboard -------------------------------------------------------------------------------

// Quick look state of a list page, held in the query string (?model=<object name>).
//  - The first open adds a history entry; moving to another row replaces it, so one Back closes the panel.
//  - Enter or Space on a row opens it and moves focus to the panel heading. Up and Down, from a row or the heading, select the
//    previous or next row and the panel follows. Esc closes it and returns focus to the row. When the panel closes some
//    other way (the browser's Back button) while the focus was in it, the focus returns to the row too (F8).
//  - The rows are one Tab stop (roving tabindex, F3): the selected row, else the row that had the focus last, else the first.
//    With no panel open, Up and Down move the focus from row to row. Each row says what Enter does (aria-describedby on
//    RowHint, which SideLayout draws, F4).
//  - At phone width a panel is just a page: a row click opens the full page.
// The panel itself sits in the list's SideLayout (components/side-layout.tsx): beside the list when wide, in a drawer on
// a tablet, not drawn on a phone. SideLayout owns its width, its close-on-Esc drawer and its accessible name.
// opts.page false: the kind has no page, so a row click at phone width keeps the panel. opts.drop: query parameters
// that a row click removes (the access rules list drops ?edit=, so the form closes when another rule is chosen).
// opts.hint false: no panel shows for this result (Audit's invalid-key list), so a row says nothing about Enter.
// opts.bookmarkOpensPage: an address with ?<kind>= opened on a phone goes to the page (only the agents list asks for it).
export function useQuickLook(kind: Kind, names: string[], pagePath: (name: string) => string, opts: { page?: boolean; drop?: string[]; hint?: boolean; bookmarkOpensPage?: boolean } = {}) {
  const { param } = kinds[kind];
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const selected = typeof search[param] === "string" ? (search[param] as string) : undefined;
  const layout = useLayout();
  const navigate = useNavigate();
  const router = useRouter();
  // firstEntry(): the address was opened from outside (a bookmark), not reached by a link in the console, such as the Agents crumb of a page.
  const firstEntry = () => ((window.history.state as { __TSR_index?: number } | null)?.__TSR_index ?? 0) === 0;
// opts.bookmarkOpensPage (agents): an old bookmark (?agent=<name>) opened on a phone opens the page, because no panel is drawn
  // there (#574). Once, on arrival; a window that is made narrower later keeps its panel in the address.
  const bookmark = useRef(selected);
  useEffect(() => {
    if (opts.bookmarkOpensPage && bookmark.current !== undefined && opts.page !== false && layout === "phone" && firstEntry()) navigate({ to: pagePath(bookmark.current), replace: true } as never);
    bookmark.current = undefined;
  }, []); // eslint-disable-line react-hooks/exhaustive-deps
  // This list pushed the entry that shows the panel: closing goes Back instead of adding another entry.
  const pushed = useRouterState({ select: (s) => (s.location.state as { quickLook?: boolean }).quickLook === true });

  const open = (name: string, byKeyboard = false) => {
    clearTimeout(rowFocusTimer);
    if (opts.page !== false && layout === "phone") { navigate({ to: pagePath(name) } as never); return; }
    panelFocus.request = null; // a request for another panel ends when this one is chosen
    if (byKeyboard && name === selected) {
      // Esc was pressed and the Back it started has not committed: the panel is about to go. Open it again after it closed, so the
      // focus is not left on a heading that is removed a moment later (issue 609).
      if (closed.current === selected) { reopen.current = name; return; }
      document.querySelector<HTMLElement>("[data-detail-title]")?.focus(); return; // already open: nothing navigates, so move focus now
    }
    if (byKeyboard) panelFocus.request = { param, name };
    const without = (p: Record<string, unknown>) => Object.fromEntries(Object.entries(p).filter(([k]) => !opts.drop?.includes(k)));
    navigate({ search: ((p: Record<string, unknown>) => ({ ...without(p), [param]: name })) as never, replace: selected !== undefined, state: { quickLook: selected === undefined || pushed } as never, resetScroll: false });
  };
  // Esc can reach close() twice (this list and the tablet drawer both listen); the guard lets it run once per selection.
  const closed = useRef<string | undefined>(undefined);
  // Enter on the row of a panel that is closing: the row to open again once the panel is gone.
  const reopen = useRef<string | undefined>(undefined);
  // The row that takes focus once the panel is gone. Going Back is asynchronous (the popstate event comes later), and the
  // tablet drawer gives focus back to where it was before it opened when it closes: a timer set at Esc can run before that
  // and lose to it. This effect runs after the drawer's own clean-up, in the render where ?param is gone.
  const returnTo = useRef<string | undefined>(undefined);
  const closedAt = useRef(0); // when the row was asked for: a row that does not come back within ROW_WAIT_MS is not waited for
  // Until the address changes, the request to focus the row can be cancelled (issue 619): by the user moving the focus to a control
  // outside the panel (focusin), and by a Back that arrives with the same selection (onResolved). Both listeners end with it.
  const endWatch = useRef<(() => void) | undefined>(undefined);
  const stopWatching = () => { endWatch.current?.(); endWatch.current = undefined; waiting.current = false; };
  // True once the render without a panel has run and the row is still missing: a later move of the focus is the user's.
  const waiting = useRef(false);
  // The selection of the render that is running: the drawer gives focus back while it unmounts, in the render where ?param is gone,
  // and that is not the user moving on.
  const current = useRef(selected);
  current.current = selected;
  useEffect(() => {
    closed.current = undefined;
    if (panelFocus.request?.param === param && panelFocus.request.name !== selected) panelFocus.request = null; // its panel closed, or another one opened (a request of another list stays)
    if (selected !== undefined) { returnTo.current = undefined; reopen.current = undefined; stopWatching(); return; }
    const again = reopen.current;
    reopen.current = undefined;
    if (again !== undefined) { returnTo.current = undefined; stopWatching(); open(again, true); }
  }, [selected]); // eslint-disable-line react-hooks/exhaustive-deps
  // The panel is gone: focus goes to the row it was for. When that row is not in the list yet (the list is being read again), the
  // request stays and this runs again at every render, until the row appears (issue 663). It ends when the user moves on (`away`).
  useEffect(() => {
    const name = returnTo.current;
    if (selected !== undefined) return;
    if (name === undefined) { stopWatching(); return; } // the user moved on: the listeners are not needed any more
    if (Date.now() - closedAt.current > ROW_WAIT_MS) { returnTo.current = undefined; stopWatching(); return; } // the row did not come back: a later one is not the user's wish
    const row = document.querySelector<HTMLElement>(`[data-row="${CSS.escape(name)}"]`);
    if (!row) { waiting.current = true; return; }
    row.focus();
    returnTo.current = undefined;
    stopWatching();
  });
  useEffect(() => () => { stopWatching(); if (panelFocus.request?.param === param) panelFocus.request = null; }, []); // eslint-disable-line react-hooks/exhaustive-deps
  // F8: the panel closed (Back, or a link to another address) and nothing moved the focus: it fell to the page, or the tablet
  // drawer gave it back to the row that opened it, not the row that was selected last. It goes to the row that was open.
  // After a frame, so the drawer has finished giving the focus back.
  const lastSelected = useRef(selected);
  useEffect(() => {
    const was = lastSelected.current;
    lastSelected.current = selected;
    if (was === undefined || selected !== undefined) return;
    const id = requestAnimationFrame(() => {
      if (panelFocus.request?.name === was) return; // Enter reopened this panel: its heading will take the focus
      const a = document.activeElement;
      if (!a || a === document.body || (a instanceof HTMLElement && a.dataset.row !== undefined && a.dataset.row !== was)) focusRow(was, true);
    });
    return () => cancelAnimationFrame(id);
  }, [selected]);
  // F3: the one row that is in the Tab order.
  const [lastRow, setLastRow] = useState<string | undefined>(undefined);
  const tabStop = selected !== undefined && names.includes(selected) ? selected : lastRow !== undefined && names.includes(lastRow) ? lastRow : names[0];
  // F3, the rest: the links and buttons inside a row that is not the Tab stop are out of the Tab order too, so a list of N rows is
  // one stop and the links of that row, not 1 + 2N. They stay in the page: a click or the quick look's own link reaches them.
  useLayoutEffect(() => {
    for (const row of document.querySelectorAll<HTMLElement>("[data-row]")) {
      const off = row.dataset.row !== tabStop;
      for (const el of row.querySelectorAll<HTMLElement>("a[href], button, input, select, textarea, summary")) {
        if (off && el.getAttribute("tabindex") === null) { el.setAttribute("tabindex", "-1"); el.dataset.rowTab = ""; }
        else if (!off && el.dataset.rowTab !== undefined) { el.removeAttribute("tabindex"); delete el.dataset.rowTab; }
      }
    }
  });
  const close = () => {
    if (selected === undefined || closed.current === selected) return;
    closed.current = selected;
    returnTo.current = selected;
    closedAt.current = Date.now();
    panelFocus.request = null;
    const closing = selected;
    // A control the user chose: not the panel, not the drawer, and not a row itself (a link or button inside a row is a control).
    // While the row is waited for (`waiting`), a click anywhere outside the panel and the rows also ends the request.
    const away = (e: FocusEvent | PointerEvent) => {
      const t = e.target;
      if ((current.current !== undefined || waiting.current) && t instanceof HTMLElement && t.dataset.row === undefined && !t.closest("[data-quick-look], [role=dialog]")) { returnTo.current = undefined; reopen.current = undefined; }
    };
    document.addEventListener("focusin", away);
    document.addEventListener("pointerdown", away);
    const unsubscribe = router.subscribe("onResolved", () => {
      // Back is done and the panel is still open: the next Esc closes it, and no row is waiting for the focus.
      if ((router.state.location.search as Record<string, unknown>)[param] === closing) { closed.current = undefined; returnTo.current = undefined; reopen.current = undefined; stopWatching(); }
    });
    endWatch.current = () => { document.removeEventListener("focusin", away); document.removeEventListener("pointerdown", away); unsubscribe(); };
    if (pushed) router.history.back();
    else navigate({ search: ((p: Record<string, unknown>) => ({ ...p, [param]: undefined })) as never, replace: true, state: {} as never, resetScroll: false });
  };

  useEffect(() => {
    const noPanel = selected === undefined || (layout === "phone" && opts.page !== false); // on a phone the panel is not drawn
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || isField(e.target)) return;
      const t = e.target as HTMLElement;
      if (noPanel) {
        // No panel: the arrows move the focus from row to row (one Tab stop for the list).
        const row = t.closest<HTMLElement>("[data-row]");
        if ((e.key === "ArrowDown" || e.key === "ArrowUp") && row?.dataset.row !== undefined) {
          const next = neighbour(names, row.dataset.row, e.key === "ArrowDown" ? 1 : -1);
          if (next) { e.preventDefault(); document.querySelector<HTMLElement>(`[data-row="${CSS.escape(next)}"]`)?.focus(); }
        }
        return;
      }
      if (e.key === "Escape") {
        if (t.closest("details[open]")) return; // Esc closes an open menu first (the menu handles it)
        e.preventDefault(); close();
      } else if ((e.key === "ArrowDown" || e.key === "ArrowUp") && t.closest("[data-row], [data-detail-title]")) {
        e.preventDefault();
        const next = neighbour(names, selected, e.key === "ArrowDown" ? 1 : -1);
        if (next && next !== selected) {
          // In the tablet drawer (modal) focus stays in the panel: the new heading takes it. Elsewhere it follows to the row.
          open(next, layout === "tablet");
          if (layout !== "tablet") focusRow(next);
        }
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  });

  return {
    selected, open, close,
    // Spread on the row's <tr>: one row is in the Tab order (the others are reached with the arrows), it opens with Enter, Space
    // or a click; links and buttons inside keep their own click.
    rowProps: (name: string) => ({
      tabIndex: name === tabStop ? 0 : -1, "data-row": name, "aria-current": selected === name ? ("true" as const) : undefined, "aria-describedby": opts.hint === false ? undefined : opts.page !== false && layout === "phone" ? PAGE_HINT_ID : ROW_HINT_ID,
      onFocus: (e: React.FocusEvent) => { if (e.target === e.currentTarget) setLastRow(name); },
      onClick: (e: React.MouseEvent) => { if (!(e.target as HTMLElement).closest("a, button, input, select, textarea, summary")) open(name); },
      onKeyDown: (e: React.KeyboardEvent) => { if ((e.key === "Enter" || e.key === " ") && e.target === e.currentTarget) { e.preventDefault(); open(name, true); } },
    }),
    rowClass: (name: string) => cn("cursor-pointer border-b border-line-soft align-top hover:bg-sunken focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent",
      selected === name && "bg-selected shadow-[inset_2px_0_0_var(--color-accent)]"),
  };
}

// The panel content: a close button, a link to the full page, and the object's sections (1 to 4) inside. The list puts it
// in SideLayout's `side` and gives SideLayout the accessible name ("Quick look: <name>"), the width and the drawer.
// top: a bar above the toolbar (the servers panel says how many requests wait for an approver).
// fullPage: left out for a kind that has no page (an Audit call; All keys: the other person's key).
export function QuickLook({ fullPage, onClose, top, children }: { fullPage?: string; onClose: () => void; top?: ReactNode; children: ReactNode }) {
  const drawer = useLayout() === "tablet"; // the drawer has its own close button
  return (
    <div className="min-w-0" data-quick-look>
      <InPanel.Provider value={true}>
        {top}
        <div className="mb-3 flex items-center justify-between gap-2 text-small">
          {fullPage ? <Link to={fullPage} className="text-accent-text underline">Open full page →</Link> : <span />}
          {!drawer && <button type="button" onClick={onClose} className="rounded-md border border-line bg-surface px-2 py-0.5 text-ink focus-visible:outline-2 focus-visible:outline-accent">Close <span className="text-muted">Esc</span></button>}
        </div>
        {children}
      </InPanel.Provider>
    </div>
  );
}

// F4: what Enter does on a row, said once for the whole list (the rows point at it with aria-describedby). Not drawn on
// the page: a description may refer to hidden text. A kind with a page opens it on a phone, not a panel.
export const ROW_HINT_ID = "row-hint";
export const PAGE_HINT_ID = "row-hint-page";
export function RowHint() {
  return <><span id={ROW_HINT_ID} hidden>Enter opens a quick look. Up and Down reach the other rows.</span><span id={PAGE_HINT_ID} hidden>Enter opens the page. Up and Down reach the other rows.</span></>;
}

// ---- Page side ----------------------------------------------------------------------------------------------------

export type Crumb = { label: string; to?: string; search?: Record<string, string | undefined> };
// Linked breadcrumbs for the top bar: `Govern / Models / z-ai-glm-5-3`. The section word has no link; the list link
// can carry the list's filter, sort and selected row in `search`.
export function Crumbs({ items }: { items: Crumb[] }) {
  return (
    <nav aria-label="Breadcrumb">
      <ol className="flex flex-wrap items-center gap-x-1.5 text-muted">
        {items.map((c, i) => (
          <li key={i} className="flex items-center gap-x-1.5">
            {i > 0 && <span aria-hidden>/</span>}
            {c.to ? <Link to={c.to} search={c.search as never} className="underline hover:text-ink">{c.label}</Link>
              : i === items.length - 1 ? <span aria-current="page" className="font-mono text-ink">{c.label}</span> : <span>{c.label}</span>}
          </li>
        ))}
      </ol>
    </nav>
  );
}

// The page layout. nav: the sections, for the in-page links. A link in the address (#test) scrolls to its section
// once `ready` (the data is in), because the section does not exist before that.
export function DetailPage({ nav, ready, children }: { nav: [id: string, label: string][]; ready: boolean; children: ReactNode }) {
  useEffect(() => {
    const id = window.location.hash.slice(1);
    if (ready && id) document.getElementById(id)?.scrollIntoView();
  }, [ready]);
  return (
    <article className="max-w-4xl p-5">
      {children}
      {ready && nav.length > 0 && <PageNav items={nav} />}
    </article>
  );
}
export function PageNav({ items }: { items: [id: string, label: string][] }) {
  return (
    <nav aria-label="On this page" className="mt-8 border-t border-line pt-3 text-small">
      <ul className="flex flex-wrap gap-x-4 gap-y-1">
        {items.map(([id, label]) => <li key={id}><Link to="." hash={id} className="text-accent-text underline">{label}</Link></li>)}
      </ul>
    </nav>
  );
}

// ---- Sections -----------------------------------------------------------------------------------------------------

// The object's name as a heading. h1 on a page, h2 in the panel; tabIndex -1 so Enter on a row can move focus here.
// level and className: for a panel that is not a QuickLook shell (the access rules panel).
// takesFocus false: this heading is a placeholder (the loading skeleton), so it leaves the pending focus to the real one.
export function TitleHeading({ children, level, className, takesFocus = true }: { children: ReactNode; level?: 1 | 2; className?: string; takesFocus?: boolean }) {
  const inPanel = useContext(InPanel);
  const ref = useRef<HTMLHeadingElement>(null);
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  useEffect(() => {
    const want = panelFocus.request;
    if (takesFocus && (inPanel || level === 2) && want && search[want.param] === want.name) {
      // The user may have moved on while the panel loaded (typing in a field, another control): then the request ends and the focus stays.
      const a = document.activeElement;
      const mine = !a || a === document.body || (a instanceof HTMLElement && (a.dataset.row === want.name || !!a.closest("[data-quick-look], [role=dialog]")));
      panelFocus.request = null;
      if (mine) ref.current?.focus();
    }
  });
  const H = (level ?? (inPanel ? 2 : 1)) === 2 ? "h2" : "h1";
  return <H ref={ref} tabIndex={-1} data-detail-title className={cn(className ?? "text-h1 font-semibold tracking-tight", "outline-none focus-visible:outline-2 focus-visible:outline-accent")}>{children}</H>;
}

// Section 1. title: the display name; name: the object name (monospace, the one in the URL); status: a <Status>;
// actions: the main buttons, the same words and order on the row, the panel and the page; menu: <Menu> for the rest.
export function DetailHeader({ title, name, status, actions, menu }: { title?: string; name: string; status?: ReactNode; actions?: ReactNode; menu?: ReactNode }) {
  return (
    <header className="mb-4 flex flex-wrap items-start justify-between gap-3">
      <div className="min-w-0">
        <TitleHeading>{title || name}</TitleHeading>
        {title && title !== name && <p className="break-all font-mono text-small text-muted">{name}</p>}
        {status && <p className="mt-1">{status}</p>}
      </div>
      {(actions || menu) && <div className="flex flex-wrap items-center gap-2">{actions}{menu}</div>}
    </header>
  );
}

// The "⋯" menu of the actions that are not main ones. A native <details>: Tab, Enter and Space work without a script.
export function Menu({ children }: { children: ReactNode }) {
  return (
    <details className="relative">
      <summary aria-label="More actions" className="cursor-pointer list-none rounded-md border border-line bg-surface px-2.5 py-1.5 text-body font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent">⋯</summary>
      <div className="absolute right-0 z-(--z-raised) mt-1 flex min-w-40 flex-col gap-1 rounded-md border border-line bg-surface p-1.5 shadow-md">{children}</div>
    </details>
  );
}

// Section 2: what is wrong, one line each, most serious first. Nothing is drawn when nothing is wrong.
export function Problems({ items, tone = "warn" }: { items: string[]; tone?: "warn" | "bad" }) {
  if (items.length === 0) return null;
  return (
    <div className="mb-4 space-y-2" data-testid="problems">
      {items.map((t) => <p key={t} role="status" className={cn("rounded-md border p-2.5", tone === "bad" ? "border-bad" : "border-warn bg-warn-soft")}>{t}</p>)}
    </div>
  );
}

// Section 3: facts as a list of label and value.
export function Facts({ items, className }: { items: [label: string, value: ReactNode][]; className?: string }) {
  return (
    <dl className={cn("mb-5 grid grid-cols-[minmax(6rem,9rem)_1fr] gap-x-3 gap-y-2", className)}>
      {items.map(([label, value]) => <div key={label} className="contents"><dt className="text-muted">{label}</dt><dd className="min-w-0 [overflow-wrap:anywhere]">{value}</dd></div>)}
    </dl>
  );
}

type Q = Pick<UseQueryResult, "isLoading" | "isError" | "error" | "refetch">;
export const Lines = () => (
  <div className="space-y-2" aria-hidden>
    {[0, 1, 2].map((i) => <div key={i} className="h-4 rounded bg-line-soft motion-safe:animate-pulse" style={{ width: `${90 - i * 15}%` }} />)}
  </div>
);

// A section with an anchor (#id). query: when the section reads its own data, a failed read shows the message and a
// Retry button here and nowhere else, and a read in progress shows grey lines. A query that is switched off (enabled: false) is not loading: the section shows its children.
export function Section({ id, title, query, children }: { id: string; title: string; query?: Q; children: ReactNode }) {
  const inPanel = useContext(InPanel);
  const H = inPanel ? "h3" : "h2";
  return (
    <section id={id} aria-labelledby={`${id}-heading`} className="mb-6 scroll-mt-4" data-testid={`section-${id}`}>
      <H id={`${id}-heading`} className="mb-2 font-mono text-label uppercase tracking-[.12em] text-muted">{title}</H>
      {query?.isError ? <ErrorWithRetry error={query.error} onRetry={() => query.refetch()} />
        : query?.isLoading ? <div role="status" aria-label="Loading"><Lines /></div> : children}
    </section>
  );
}

// One sentence that says what an empty section means and what to do.
export const Empty = ({ children }: { children: ReactNode }) => <p className="text-muted">{children}</p>;

// Section 9. The confirm that names the object is the caller's: it is the last thing in the zone.
export function DangerZone({ children }: { children: ReactNode }) {
  return (
    <section id="danger" aria-labelledby="danger-heading" className="mb-6 scroll-mt-4 rounded-md border border-bad p-3" data-testid="section-danger">
      <h2 id="danger-heading" className="mb-2 font-mono text-label uppercase tracking-[.12em] text-bad">Danger zone</h2>
      {children}
    </section>
  );
}

// ---- States of the whole object -----------------------------------------------------------------------------------

// Not allowed is told in words, whatever the server said: a 403 never shows as "403" or as the raw message.
export const errorText = (e: unknown, what = "this") => e instanceof ApiError && e.status === 403 ? forbiddenText(what) : e instanceof Error ? e.message : String(e);

// onRetry: left out when a second read would say the same (no audit trail), so there is no button.
export function ErrorWithRetry({ error, onRetry, what }: { error: unknown; onRetry?: () => void; what?: string }) {
  return (
    <div className="flex flex-wrap items-center gap-3" role="alert">
      <p className="text-bad">{errorText(error, what)}</p>
      {onRetry && <Button type="button" variant="outline" className="w-auto" onClick={onRetry}>Retry</Button>}
    </div>
  );
}

// Loading: the header and three grey lines, never a blank area.
// level: 2 for a panel that is not inside QuickLook (the access rules panel), so the page keeps its one h1.
export function DetailSkeleton({ level }: { level?: 1 | 2 } = {}) {
  return (
    <div role="status" aria-label="Loading" aria-busy="true">
      <header className="mb-4"><TitleHeading level={level} takesFocus={false}>Loading…</TitleHeading></header>
      <Lines />
    </div>
  );
}

// What a read says about one object. Two ways to read it:
//   useDetail(list, find, key)  from a list answer (GET /api/models, GET /api/servers): a direct link to a page loads the
//                               whole list. Fine at today's sizes (tens of objects).
//   useDetail(one, key)         from a single-object answer (GET /api/agents/{name}): a 404 is "not found" (or "deleted",
//                               when the object was seen before), a 403 is "forbidden". F1 of issue 511.
// An object that was there and is gone is "deleted" (someone removed it while it was open); one never seen is "notFound".
// key: the object's name; the object seen before is forgotten when the key changes (Back from one page to another).
// A refused read (403) wins over the data kept from an earlier read; another failed refresh keeps showing that data.
export function useDetail<T>(list: UseQueryResult<T[]>, find: (x: T) => boolean, key: string): Detail<T>;
export function useDetail<T>(one: UseQueryResult<T>, key: string): Detail<T>;
export function useDetail<T>(q: UseQueryResult<T[]> | UseQueryResult<T>, a: ((x: T) => boolean) | string, b?: string): Detail<T> {
  const single = typeof a === "string";
  const key = single ? a : b!;
  const status = q.error instanceof ApiError ? q.error.status : 0;
  const missing = single && q.isError && status === 404; // the console says there is no such object (now)
  // After a 404, a refresh that fails some other way (a 500) does not bring the object back: the data kept from before the
  // 404 is not read again as "ok" (#574). Only an answer that succeeds does.
  const was404 = useRef(false);
  if (single) was404.current = missing || (was404.current && q.isError);
  const item = missing || (single && was404.current) ? undefined : single ? (q.data as T | undefined) : (q.data as T[] | undefined)?.find(a as (x: T) => boolean);
  const seen = useRef<{ key: string; item: T }>(undefined);
  if (item) seen.current = { key, item };
  const gone = seen.current?.key === key ? seen.current.item : undefined;
  const refused = q.isError && status === 403;
  const state: DetailState =
    q.isLoading ? "loading"
    : refused ? "forbidden"
    : !missing && !q.data ? "error"
    : item ? "ok" : gone ? "deleted" : "notFound";
  return { state, item: item ?? gone, error: q.error, retry: () => q.refetch() };
}
export type DetailState = "loading" | "error" | "forbidden" | "notFound" | "deleted" | "ok";
type Detail<T> = { state: DetailState; item: T | undefined; error: unknown; retry: () => void };

// Draws the states that replace the object, or the object. A deleted object still shows what was there, under a
// banner, with its actions off (useDeleted()). listHref: where "back to the list" goes.
// notFound: the sentence of the "not found" state, when the default ("There is no <kind> named <name>. It may have been deleted.") is
// not the right words (the Sessions replay: a session is found by its start time). listSearch: the list's search parameters, so that
// "Back to <list>" returns to the list as the person left it.
export function DetailGate({ state, kind, name, error, onRetry, listHref, listSearch, notFound, children }:
  { state: DetailState; kind: Kind; name: string; error: unknown; onRetry: () => void; listHref: string; listSearch?: Record<string, unknown>; notFound?: string; children: ReactNode }) {
  const back = <Link to={listHref} search={listSearch as never} className="text-accent-text underline">Back to {kinds[kind].listLabel}</Link>;
  if (state === "loading") return <DetailSkeleton />;
  // takesFocus false: a panel keeps its pending focus request through the error, so that the real heading takes it after a successful Retry.
  if (state === "error") return <div className="space-y-2"><TitleHeading takesFocus={false}>{name}</TitleHeading><ErrorWithRetry error={error} onRetry={onRetry} />{back}</div>;
  if (state === "forbidden") return <div className="space-y-2"><TitleHeading>{name}</TitleHeading><p role="alert">{forbiddenKindText(kind)}</p>{back}</div>;
  if (state === "notFound") return <div className="space-y-2"><TitleHeading>{name}</TitleHeading><p role="alert">{notFound ?? notFoundText(kind, name)}</p>{back}</div>;
  return (
    <DeletedContext.Provider value={{ deleted: state === "deleted" }}>
      {state === "deleted" && <p role="alert" className="mb-4 rounded-md border border-bad p-2.5" data-testid="deleted-banner">{deletedText(kind)} {back}</p>}
      {children}
    </DeletedContext.Provider>
  );
}
