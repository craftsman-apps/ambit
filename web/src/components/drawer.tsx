import { useEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { cn } from "@/lib/utils";

const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex="0"], summary';

// A panel that slides over the page from one side (issue #481): the menu on a phone (left) and the right column on
// a tablet (right). It is a modal dialog for screen readers: focus moves in (to the element marked data-autofocus,
// else the first control) and stays inside, Esc, a click on the dimmed page, or `onClose` closes it, focus goes back
// to where it was before, and the page behind does not scroll. If focus is already inside when it opens (the content
// moved it, for example to its heading), it stays there. Esc calls preventDefault, so content that also listens for
// Esc (for example the detail kit) can skip an event that the drawer already used.
export function Drawer({ side, label, onClose, children, className, id }: {
  side: "left" | "right"; label: string; onClose: () => void; children: ReactNode; className?: string; id?: string;
}) {
  // Where focus was before the drawer: read while rendering, before the content's own effects move it.
  const [before] = useState(() => document.activeElement as HTMLElement | null);
  const box = useRef<HTMLDivElement>(null);
  // The element the content focused itself, kept so that React StrictMode's second run of the effect (development
  // only: it runs cleanup, which gives focus back, and sets up again) puts focus on it again.
  const claimed = useRef<HTMLElement | null>(null);
  const close = useRef(onClose);
  close.current = onClose;
  const key = (e: KeyboardEvent) => {
    if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); close.current(); return; }
    if (e.key !== "Tab") return;
    const items = [...(box.current?.querySelectorAll<HTMLElement>(FOCUSABLE) ?? [])].filter((el) => el.offsetParent !== null && el.tabIndex >= 0); // not a control that tabIndex -1 takes out of the Tab order
    if (!items.length) return;
    const [a, z] = [items[0], items[items.length - 1]];
    const active = document.activeElement;
    const inside = box.current?.contains(active);
    // Focus that fell out of the drawer (the focused button was removed) comes back in.
    if (!inside) { e.preventDefault(); (e.shiftKey ? z : a).focus(); }
    // Focus on something that is not a tab stop (a heading with tabIndex -1) counts by its place: before the first
    // control, Shift+Tab wraps; after the last control, Tab wraps.
    else if (e.shiftKey && (active === a || a.compareDocumentPosition(active as Node) & Node.DOCUMENT_POSITION_PRECEDING)) { e.preventDefault(); z.focus(); }
    else if (!e.shiftKey && (active === z || z.compareDocumentPosition(active as Node) & Node.DOCUMENT_POSITION_FOLLOWING)) { e.preventDefault(); a.focus(); }
  };
  useEffect(() => {
    document.addEventListener("keydown", key);
    const body = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const now = document.activeElement as HTMLElement | null;
    if (box.current?.contains(now)) claimed.current = now;
    else if (claimed.current?.isConnected) claimed.current.focus();
    else {
      (box.current?.querySelector<HTMLElement>("[data-autofocus]") ?? box.current?.querySelector<HTMLElement>(FOCUSABLE))?.focus();
    }
    return () => { document.removeEventListener("keydown", key); document.body.style.overflow = body; before?.focus?.(); };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  // In <body>, so no stacking context of a page ancestor (a transform, an opacity) can put the menu above the drawer.
  return createPortal(
    <div className="fixed inset-0 z-(--z-drawer)">
      <div className="absolute inset-0 bg-scrim" onClick={onClose} aria-hidden="true" data-testid="drawer-scrim" />
      <div ref={box} id={id} role="dialog" aria-modal="true" aria-label={label}
        className={cn("absolute inset-y-0 flex bg-sunken shadow-xl", side === "left" ? "left-0 border-r border-line" : "right-0 border-l border-line", className)}>
        {children}
      </div>
    </div>,
    document.body,
  );
}
