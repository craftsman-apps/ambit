import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Link, useRouterState } from "@tanstack/react-router";
import { useConfig, useMe, type Me } from "@/api";
import { Button } from "@/components/ui/button";
import { ResizeHandle, WidthButtons } from "@/components/resize-handle";
import { ThemeSwitch } from "@/components/theme-switch";
import { Mark } from "@/components/wordmark";
import {
  ActivityIcon, ArchiveIcon, BlocksIcon, BookOpenIcon, BotIcon, BugIcon, ChartColumnIcon, CircleAlertIcon, CircleHelpIcon,
  CircleUserRoundIcon, ExternalLinkIcon, FileSearchIcon, FingerprintIcon, GithubIcon, GlobeIcon, KeyRoundIcon, KeySquareIcon, LandmarkIcon, LockIcon,
  LayoutDashboardIcon, PanelLeftCloseIcon, PanelLeftOpenIcon, PiggyBankIcon, PlugIcon, RouteIcon, ScrollTextIcon, ServerIcon, SettingsIcon,
  ShieldCheckIcon, SparklesIcon, TagIcon, UserCogIcon, UserMinusIcon, WalletIcon, XIcon,
} from "@/components/icons";
import { useAttention, type SectionId } from "@/lib/attention";
import { clamp, isNumber, isRailSaved, useStored } from "@/lib/panels";
import { cn } from "@/lib/utils";

// ---- What the menu lists (issue #493, design C "sections rail") ----

type IconType = typeof SettingsIcon;
type Page = { to: string; label: string; icon: IconType; admin?: boolean };
type Section = { id: SectionId; label: string; icon: IconType; admin?: boolean; pages: Page[] };

// The order here is the order everywhere: the menu, the Overview cards (Models, Access rules, MCP servers).
export const SECTIONS: Section[] = [
  { id: "govern", label: "Govern", icon: LandmarkIcon, pages: [
    { to: "/", label: "Overview", icon: LayoutDashboardIcon },
    { to: "/models", label: "Models", icon: SparklesIcon },
    { to: "/access-rules", label: "Access rules", icon: ShieldCheckIcon },
    { to: "/servers", label: "MCP servers", icon: ServerIcon },
    { to: "/budgets", label: "Budgets", icon: WalletIcon, admin: true },
  ] },
  { id: "evidence", label: "Evidence", icon: FileSearchIcon, admin: true, pages: [
    { to: "/audit", label: "Audit", icon: ScrollTextIcon },
    { to: "/sessions", label: "Sessions", icon: RouteIcon },
    { to: "/usage", label: "Usage", icon: ChartColumnIcon },
    { to: "/savings", label: "Savings", icon: PiggyBankIcon },
  ] },
  { id: "you", label: "You", icon: CircleUserRoundIcon, pages: [
    { to: "/connections", label: "My connections", icon: PlugIcon },
    { to: "/keys", label: "My keys", icon: KeyRoundIcon },
    { to: "/agents", label: "Agents", icon: BotIcon },
  ] },
  { id: "settings", label: "Settings", icon: SettingsIcon, admin: true, pages: [
    { to: "/settings/sign-in", label: "Sign-in", icon: FingerprintIcon },
    { to: "/settings/apps", label: "Apps", icon: BlocksIcon },
    { to: "/settings/keys", label: "All keys", icon: KeySquareIcon },
    { to: "/settings/service-accounts", label: "Service accounts", icon: UserCogIcon },
    { to: "/settings/offboarding", label: "Offboarding", icon: UserMinusIcon },
    { to: "/settings/evidence", label: "Evidence export", icon: ArchiveIcon },
    { to: "/settings/capture", label: "Content capture", icon: LockIcon },
    { to: "/settings/dependencies", label: "Dependencies", icon: ActivityIcon },
  ] },
];

const isSection = (v: unknown): v is SectionId => SECTIONS.some((s) => s.id === v);
export const sectionOf = (path: string) =>
  SECTIONS.find((s) => s.pages.some((p) => (p.to === "/" ? path === "/" : path === p.to || path.startsWith(p.to + "/"))))?.id;

// ---- Badges: "waiting for you" (amber, a round dot, text "new") and "needs attention" (red, a diamond, an alert icon), never colour alone (list: lib/attention.ts) ----

type Badge = { warn: number; soon: number; near: number; bad: number; words: string };

function useBadges(): Record<string, Badge> {
  const out: Record<string, Badge> = {};
  for (const i of useAttention()) {
    const b = (out[i.path] ??= { warn: 0, soon: 0, near: 0, bad: 0, words: "" });
    if (i.severity === "fails") b.bad += i.count; else if (i.severity === "waits") b.warn += i.count; else if (i.severity === "soon") b.soon += i.count; else b.near += i.count;
    b.words = [b.words, i.words].filter(Boolean).join(", ");
  }
  return out;
}

const sectionBadge = (s: Section, badges: Record<string, Badge>) =>
  s.pages.reduce((a, p) => ({ warn: a.warn + (badges[p.to]?.warn ?? 0), soon: a.soon + (badges[p.to]?.soon ?? 0), near: a.near + (badges[p.to]?.near ?? 0), bad: a.bad + (badges[p.to]?.bad ?? 0) }), { warn: 0, soon: 0, near: 0, bad: 0 });
const sectionWords = (n: number) => (n ? `${n === 1 ? "1 thing needs" : `${n} things need`} you` : "");

// ---- Small parts ----

// Tooltip for a rail button (WCAG 1.4.13): on hover and keyboard focus, the pointer can move onto it, Esc closes it.
// It is drawn with position: fixed so the scrolling rail does not cut it off. The button already has the same
// words as its name, so the tooltip is only for people who see the icon and wonder.
function Tip({ text, children }: { text: string; children: ReactNode }) {
  const box = useRef<HTMLSpanElement>(null);
  const [at, setAt] = useState<{ x: number; y: number } | null>(null);
  const show = () => {
    const r = box.current?.getBoundingClientRect();
    if (r) setAt({ x: r.right, y: r.top + r.height / 2 });
  };
  useEffect(() => {
    if (!at) return;
    // preventDefault says "this Esc was used": a page that leaves on Esc (the Session replay) leaves it alone.
    const esc = (e: KeyboardEvent) => { if (e.key === "Escape") { e.preventDefault(); setAt(null); } };
    document.addEventListener("keydown", esc);
    return () => document.removeEventListener("keydown", esc);
  }, [at]);
  return (
    <span ref={box} className="inline-flex" onMouseEnter={show} onMouseLeave={() => setAt(null)}
      onFocus={(e) => e.target.matches(":focus-visible") && show()} onBlur={() => setAt(null)}>
      {children}
      {at && (
        <span role="tooltip" style={{ left: at.x, top: at.y }} className="fixed z-(--z-tooltip) -translate-y-1/2 pl-2">
          <span className="block whitespace-nowrap rounded-md bg-tip px-2.5 py-1 text-small font-medium text-tip-ink shadow-lg">{text}</span>
        </span>
      )}
    </span>
  );
}

const ring = "focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent-text";
const railButton = cn("grid size-10 max-md:size-11 place-items-center rounded-lg text-muted hover:bg-hover hover:text-ink", ring);

function PageBadge({ b }: { b?: Badge }) {
  if (!b) return null;
  return (
    <span className="ml-auto flex shrink-0 items-center gap-1" aria-hidden="true">
      {b.warn > 0 && <span className="rounded bg-warn-soft px-1.5 font-mono text-small text-warn">{b.warn} new</span>}
      {b.soon > 0 && <span className="rounded bg-warn-soft px-1.5 font-mono text-small text-warn">{b.soon} soon</span>}
      {b.near > 0 && <span className="rounded bg-warn-soft px-1.5 font-mono text-small text-warn">{b.near} near</span>}
      {b.bad > 0 && <span className="inline-flex items-center gap-0.5 rounded bg-bad-soft px-1.5 font-mono text-small text-bad"><CircleAlertIcon className="size-3" />{b.bad}</span>}
    </span>
  );
}

function PageLinks({ section, badges, onNavigate, large }: { section: Section; badges: Record<string, Badge>; onNavigate: () => void; large: boolean }) {
  const me = useMe().data;
  const heading = useId();
  return (
    <>
      <h2 id={heading} className="px-[18px] pb-2 pt-3.5 text-body font-semibold">{section.label}</h2>
      <ul aria-labelledby={heading}>
        {section.pages.filter((p) => !p.admin || me?.role === "admin").map((p) => (
          <li key={p.to}>
            <Link to={p.to} onClick={onNavigate} activeOptions={{ exact: p.to === "/", includeSearch: false }}
              className={cn("group mx-2 my-px flex items-center gap-2.5 rounded-md px-2.5 py-1.5 text-muted hover:bg-hover hover:text-ink", ring, large && "min-h-11")}
              activeProps={{ className: "bg-surface font-medium text-ink shadow-[0_0_0_1px_var(--color-line)]" }}>
              <p.icon className="size-4 shrink-0 group-aria-[current=page]:text-accent-text" />
              <span className="whitespace-nowrap">{p.label}</span>
              <PageBadge b={badges[p.to]} />
              {badges[p.to] && <span className="sr-only">, {badges[p.to].words}</span>}
            </Link>
          </li>
        ))}
      </ul>
    </>
  );
}

// A button in the rail that opens a small panel to the right of it: Esc or a click outside closes it and Esc
// returns focus to the button. It is a panel, not role="menu": it holds a switch and plain links.
function RailPanel({ label, icon: Icon, children, onOpen }: { label: string; icon: IconType; children: ReactNode; onOpen: () => void }) {
  const [open, setOpen] = useState(false);
  const wrap = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const id = useId();
  useEffect(() => {
    if (!open) return;
    const away = (e: PointerEvent) => !wrap.current?.contains(e.target as Node) && setOpen(false);
    document.addEventListener("pointerdown", away);
    return () => document.removeEventListener("pointerdown", away);
  }, [open]);
  return (
    <div ref={wrap} className="relative flex w-full justify-center"
      onKeyDown={(e) => { if (e.key === "Escape" && open) { e.stopPropagation(); setOpen(false); button.current?.focus(); } }}>
      <Tip text={label}>
        <button ref={button} type="button" aria-label={label} aria-expanded={open} aria-controls={id} className={railButton}
          onClick={() => { if (!open) onOpen(); setOpen(!open); }}>
          <Icon className="size-[18px]" />
        </button>
      </Tip>
      {open && (
        <div id={id} className="absolute bottom-0 left-[calc(100%+8px)] z-(--z-rail-panel) w-[min(260px,calc(100vw-88px))] rounded-lg border border-line bg-surface p-3 text-body shadow-xl"
          onClick={(e) => (e.target as HTMLElement).closest("a") && setOpen(false)}>
          {children}
        </div>
      )}
    </div>
  );
}

const SITE = "https://ambitproject.dev";
const REPO = "https://github.com/craftsman-apps/ambit";

// Plain links: the console sends nothing to these sites, so an install without internet access still works.
function HelpLinks() {
  const version = useConfig().data?.version;
  const release = version && /^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/.test(version) ? `${REPO}/releases/tag/v${version}` : `${REPO}/releases`;
  const links = [
    { label: "Documentation", href: `${SITE}/docs`, icon: BookOpenIcon },
    { label: "Website", href: SITE, icon: GlobeIcon },
    { label: "GitHub", href: REPO, icon: GithubIcon },
    { label: "Report an issue", href: `${REPO}/issues/new/choose`, icon: BugIcon },
    { label: "Release notes", href: release, icon: TagIcon },
  ];
  return (
    <>
      <ul>
        {links.map((l) => (
          <li key={l.label}>
            <a href={l.href} target="_blank" rel="noopener noreferrer"
              className={cn("flex min-h-9 items-center gap-2.5 rounded-md px-2 py-1.5 text-ink hover:bg-hover max-md:min-h-11", ring)}>
              <l.icon className="size-4 text-muted" />
              <span>{l.label}</span><span className="sr-only">(opens in a new tab)</span>
              <ExternalLinkIcon className="ml-auto size-3.5 text-muted" />
            </a>
          </li>
        ))}
      </ul>
      {version && <p className="mt-1 border-t border-line-soft px-2 pt-2 font-mono text-small text-muted" data-testid="ambit-version">Ambit {version}</p>}
    </>
  );
}

function AccountPanel({ me }: { me: Me }) {
  return (
    <div className="space-y-3">
      <div className="min-w-0">
        <p className="truncate font-medium" title={me.email}>{me.email}</p>
        <p className="mt-0.5"><span className="rounded-md border border-line px-1.5 py-0.5 font-mono text-small">{me.role}</span></p>
      </div>
      <ThemeSwitch />
      <form method="post" action="/auth/logout">
        <Button variant="outline" type="submit" className="py-1.5">Sign out</Button>
      </form>
    </div>
  );
}

// ---- The menu ----

const MIN = 160, MAX = 320, DEFAULT = 208;
type Saved = { width: number; collapsed: boolean };
const isSaved = (v: unknown): v is Saved =>
  !!v && typeof v === "object" && isNumber((v as Saved).width) && typeof (v as Saved).collapsed === "boolean";

// wide: the saved width and state. tablet: the rail (page lists open as layers) until the person expands it; only the collapsed
// flag is saved, apart from the wide state (#707), because the tablet layout has no resize handle: its list always has the
// default width (an old record that has a width is read and the width is ignored; #712). drawer: both columns, in a dialog.
export type MenuMode = "wide" | "tablet" | "drawer";

export function Menu({ mode, onNavigate = () => {}, onClose }: { mode: MenuMode; onNavigate?: () => void; onClose?: () => void }) {
  const me = useMe().data;
  const badges = useBadges();
  const path = useRouterState({ select: (s) => s.location.pathname });
  const current = sectionOf(path);
  const [last, setLast] = useStored<SectionId>("ambit-menu-section", "govern", isSection);
  const [savedWide, setSavedWide] = useStored<Saved>("ambit-menu", { width: DEFAULT, collapsed: false }, isSaved);
  const [savedTablet, setSavedTablet] = useStored<{ collapsed: boolean }>("ambit-menu-tablet", { collapsed: true }, isRailSaved);
  const tablet = mode === "tablet";
  const saved: Saved = tablet ? { width: DEFAULT, collapsed: savedTablet.collapsed } : savedWide;
  const setSaved = (v: Saved) => (tablet ? setSavedTablet({ collapsed: v.collapsed }) : setSavedWide(v));
  const [shown, setShown] = useState<SectionId>(current ?? last);
  const [layer, setLayer] = useState<{ sec: SectionId; pinned: boolean } | null>(null);
  const nav = useRef<HTMLElement>(null);
  const layerBox = useRef<HTMLDivElement>(null);
  const buttons = useRef<Partial<Record<SectionId, HTMLButtonElement | null>>>({});

  const collapsed = mode !== "drawer" && saved.collapsed;
  const width = mode === "drawer" ? 248 : clamp(saved.width, MIN, MAX); // a stored value out of range (an edited or damaged one) cannot hide the page
  const sections = SECTIONS.filter((s) => !s.admin || me?.role === "admin");

  // The section of the current page is the one shown, after every navigation (rule 1 of #493).
  useEffect(() => { setLayer(null); if (current) setShown(current); }, [path, current]);
  // A layer does not outlive a change of layout or of the docked state. When the focus was in it, the layer's removal drops the
  // focus to <body>: it goes to the section button first, as Esc does.
  const focusInLayer = useRef(false);
  useLayoutEffect(() => {
    if (layer && focusInLayer.current) buttons.current[layer.sec]?.focus();
    focusInLayer.current = false;
    setLayer(null);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mode, collapsed]);
  useEffect(() => {
    if (layer?.pinned) layerBox.current?.querySelector<HTMLElement>("a")?.focus();
  }, [layer?.sec, layer?.pinned]);
  useEffect(() => {
    if (!layer) return;
    const away = (e: PointerEvent) => !nav.current?.contains(e.target as Node) && setLayer(null);
    // Esc closes a layer wherever the focus is (WCAG 1.4.13); focus goes back to the button only when it was in the menu.
    const esc = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.preventDefault(); // this Esc closed the layer: a page that leaves on Esc (the Session replay) leaves it alone
      if (nav.current?.contains(document.activeElement)) buttons.current[layer.sec]?.focus();
      setLayer(null);
    };
    document.addEventListener("pointerdown", away);
    document.addEventListener("keydown", esc);
    return () => { document.removeEventListener("pointerdown", away); document.removeEventListener("keydown", esc); };
  }, [layer]);

  const pick = (id: SectionId) => {
    if (!collapsed) { setShown(id); setLast(id); return; }
    setLayer(layer?.pinned && layer.sec === id ? null : { sec: id, pinned: true });
  };
  const done = () => { setLayer(null); onNavigate(); };
  const resize = (w: number) => setSaved(w < MIN - 24 ? { ...saved, collapsed: true } : { width: clamp(w, MIN, MAX), collapsed: false });
  const section = SECTIONS.find((s) => s.id === (collapsed ? layer?.sec : shown)) ?? SECTIONS[0];
  const large = mode === "drawer";

  return (
    <nav ref={nav} aria-label="Console" className={cn("relative flex h-full bg-sunken", mode === "drawer" ? "w-full" : "sticky top-0 z-(--z-menu) h-dvh shrink-0 border-r border-line")}
      onMouseLeave={() => setLayer((l) => (l && !l.pinned ? null : l))}
>
      <div className="flex w-16 shrink-0 flex-col items-center border-r border-line pb-2.5">
        <div className="flex h-[52px] items-center"><Mark /></div>
        {mode !== "drawer" && (
          <Tip text={collapsed ? "Expand menu" : "Collapse menu"}>
            <button type="button" aria-label={collapsed ? "Expand menu" : "Collapse menu"} aria-expanded={!collapsed} aria-controls="menu-pages"
              className={railButton} onClick={() => { setLayer(null); setSaved({ ...saved, collapsed: !collapsed }); }}>
              {collapsed ? <PanelLeftOpenIcon className="size-[18px]" /> : <PanelLeftCloseIcon className="size-[18px]" />}
            </button>
          </Tip>
        )}
        <div className="mt-2 flex w-full min-h-0 flex-col items-center gap-1 overflow-y-auto border-t border-line pt-2.5">
          {sections.map((s) => {
            const b = sectionBadge(s, badges);
            const words = sectionWords(b.warn + b.soon + b.near + b.bad);
            const on = collapsed ? layer?.sec === s.id : shown === s.id;
            return (
              <Tip key={s.id} text={words ? `${s.label}, ${words}` : s.label}>
                <button type="button" ref={(el) => { buttons.current[s.id] = el; }}
                  aria-pressed={collapsed ? undefined : on} aria-expanded={collapsed ? on : undefined} aria-controls={collapsed ? "menu-layer" : "menu-pages"}
                  onClick={() => pick(s.id)}
                  onMouseEnter={() => collapsed && setLayer((l) => (l?.pinned ? l : { sec: s.id, pinned: false }))}
                  className={cn("grid w-[60px] justify-items-center gap-0.5 rounded-lg py-1 text-muted", ring, on ? "text-ink" : "hover:text-ink", large && "min-h-11")}>
                  <span className={cn("relative grid h-8 w-10 place-items-center rounded-lg", on ? "bg-accent text-accent-ink" : "hover:bg-hover",
                    !on && current === s.id && "text-accent-text")}>
                    <s.icon className="size-[18px]" />
                    {(b.warn > 0 || b.soon > 0 || b.near > 0 || b.bad > 0) && (
                      <i aria-hidden="true" data-mark={b.bad ? "attention" : "waiting"}
                        className={cn("absolute ring-2 forced-colors:bg-[CanvasText]", on ? "ring-accent" : "ring-sunken",
                          // The two marks differ by shape as well as by color (WCAG 1.4.1, #506): "needs attention" is a larger diamond, "waiting" a small round dot.
                          b.bad ? "right-1.5 top-0.5 size-2.5 rotate-45 rounded-[2px] bg-bad" : "right-1.5 top-0.5 size-2 rounded-full bg-warn")} />
                    )}
                  </span>
                  <span className="text-label font-medium">{s.label}</span>
                  {words && <span className="sr-only">, {words}</span>}
                </button>
              </Tip>
            );
          })}
        </div>
        <div className="mt-auto flex w-full flex-col items-center gap-0.5 pt-2">
          <RailPanel label="Help" icon={CircleHelpIcon} onOpen={() => setLayer(null)}><HelpLinks /></RailPanel>
          {me && <RailPanel label="Account" icon={CircleUserRoundIcon} onOpen={() => setLayer(null)}><AccountPanel me={me} /></RailPanel>}
        </div>
      </div>

      {!collapsed && (
        <div id="menu-pages" style={{ width: mode === "drawer" ? undefined : width }} className={cn("relative flex min-w-0 flex-col", mode === "drawer" && "flex-1")}>
          {onClose && (
            <button type="button" aria-label="Close menu" data-autofocus onClick={onClose}
              className={cn("absolute right-1.5 top-2 grid size-11 place-items-center rounded-md text-muted hover:bg-hover hover:text-ink", ring)}>
              <XIcon />
            </button>
          )}
          <div className="min-h-0 flex-1 overflow-y-auto pb-3"><PageLinks section={section} badges={badges} onNavigate={done} large={large} /></div>
          {mode === "wide" && (
            <div className="px-2 pt-2">
              <WidthButtons label="Menu" value={width} min={MIN} max={MAX} onSize={resize} onReset={() => setSaved({ width: DEFAULT, collapsed: false })} />
            </div>
          )}
        </div>
      )}

      {collapsed && layer && (
        <div id="menu-layer" ref={layerBox} onFocus={() => { focusInLayer.current = true; }} className="absolute inset-y-0 left-16 z-(--z-menu) w-[220px] overflow-y-auto border-r border-line bg-sunken pb-3 shadow-xl"
          onBlur={(e) => {
            if (!e.currentTarget.contains(e.relatedTarget as Node)) focusInLayer.current = false;
            if (layer.pinned && !e.currentTarget.contains(e.relatedTarget as Node) && e.relatedTarget !== buttons.current[layer.sec]) setLayer(null);
          }}>
          <PageLinks section={section} badges={badges} onNavigate={done} large={false} />
        </div>
      )}

      {mode === "wide" && (
        <ResizeHandle label="Resize menu" value={collapsed ? 0 : width} min={MIN} max={MAX} grow={1} collapsible
          valueText={collapsed ? "Collapsed to a rail" : `${width} pixels`} onSize={resize} onReset={() => setSaved({ width: DEFAULT, collapsed: false })}
          className="-right-1" />
      )}
    </nav>
  );
}
