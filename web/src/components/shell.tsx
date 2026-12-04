import { useEffect, useRef, useState, type ReactNode } from "react";
import { Navigate, useRouterState } from "@tanstack/react-router";
import { useMe } from "@/api";
import { AccessModeBanner } from "@/components/access-mode-banner";
import { Drawer } from "@/components/drawer";
import { MenuIcon } from "@/components/icons";
import { KeyBanner } from "@/components/key-banner";
import { Menu } from "@/components/menu";
import { useLayout } from "@/lib/panels";

// The console shell (issue #493): the menu (sections rail and page list, see menu.tsx), the top bar with the
// breadcrumb, and the page. Under 768 px the menu is a drawer that a button in the top bar opens.
// Each page renders its own Shell, so choosing a page in the phone drawer replaces the Shell that held the Menu button.
// The next Shell gets the focus then (a screen reader starts at the new page).
let focusMainNext = false;

export function Shell({ crumb, children }: { crumb: ReactNode; children: ReactNode }) {
  const me = useMe();
  const layout = useLayout();
  const [drawer, setDrawer] = useState(false);
  const path = useRouterState({ select: (s) => s.location.pathname });
  const wasPhone = useRef(layout === "phone");
  const main = useRef<HTMLElement>(null);
  useEffect(() => { if (focusMainNext && main.current) { focusMainNext = false; main.current.focus(); } }, []);
  useEffect(() => { setDrawer(false); }, [path]);
  useEffect(() => { if (layout !== "phone" && wasPhone.current) setDrawer(false); wasPhone.current = layout === "phone"; }, [layout]);
  if (me.isPending) return null;
  if (!me.data) return <Navigate to="/login" />;
  const u = me.data;
  return (
    <div className="flex min-h-screen text-body">
      {layout !== "phone" && <Menu mode={layout} />}
      <div className="flex min-w-0 flex-1 flex-col">
        <header className="flex items-center gap-2 border-b border-line bg-surface px-4 py-2">
          {layout === "phone" && (
            <button type="button" aria-label="Menu" aria-expanded={drawer} aria-controls="menu-drawer" onClick={() => setDrawer(true)}
              className="-ml-2 grid size-11 place-items-center rounded-md text-ink hover:bg-hover focus-visible:outline-2 focus-visible:outline-accent-text">
              <MenuIcon className="size-5" />
            </button>
          )}
          <div className="min-w-0 truncate text-muted">{crumb}</div>
        </header>
        <AccessModeBanner admin={u.role === "admin"} />
        <KeyBanner />
        <main ref={main} tabIndex={-1} className="min-w-0 flex-1 bg-surface outline-none">{children}</main>
      </div>
      {layout === "phone" && drawer && (
        <Drawer id="menu-drawer" side="left" label="Menu" onClose={() => setDrawer(false)} className="w-[min(312px,calc(100vw-48px))]">
          <Menu mode="drawer" onNavigate={() => { focusMainNext = true; setDrawer(false); }} onClose={() => setDrawer(false)} />
        </Drawer>
      )}
    </div>
  );
}

export function Status({ ready, text }: { ready: string; text?: string }) {
  const tone = ready === "True" ? "bg-ok" : ready === "False" ? "bg-bad" : "bg-warn";
  const label = text ?? (ready === "True" ? "Ready" : ready === "False" ? "Degraded" : "Pending");
  return (
    <span className={`inline-flex items-center gap-1.5 whitespace-nowrap ${ready === "False" ? "text-bad" : ""}`}>
      <i className={`block size-[7px] rounded-full ${tone}`} aria-hidden />
      {label}
    </span>
  );
}
