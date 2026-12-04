import { useEffect, useRef, type ReactNode } from "react";
import { cn } from "@/lib/utils";

const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex="0"]';

// A panel that slides over the page from one side (issue #481): the menu on a phone (left) and the right column on
// a tablet (right). It is a modal dialog for screen readers: focus moves in (to the element marked data-autofocus,
// else the first control) and stays inside, Esc, a click on the dimmed page, or `onClose` closes it, focus goes back
// to where it was before, and the page behind does not scroll.
export function Drawer({ side, label, onClose, children, className, id }: {
  side: "left" | "right"; label: string; onClose: () => void; children: ReactNode; className?: string; id?: string;
}) {
  const box = useRef<HTMLDivElement>(null);
  const close = useRef(onClose);
  close.current = onClose;
  useEffect(() => {
    const before = document.activeElement as HTMLElement | null;
    const body = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const first = box.current?.querySelector<HTMLElement>("[data-autofocus]") ?? box.current?.querySelector<HTMLElement>(FOCUSABLE);
    first?.focus();
    return () => { document.body.style.overflow = body; before?.focus?.(); };
  }, []);
  const key = (e: React.KeyboardEvent) => {
    if (e.key === "Escape") { e.stopPropagation(); close.current(); return; }
    if (e.key !== "Tab") return;
    const items = [...(box.current?.querySelectorAll<HTMLElement>(FOCUSABLE) ?? [])].filter((el) => el.offsetParent !== null || el === document.activeElement);
    if (!items.length) return;
    const [a, z] = [items[0], items[items.length - 1]];
    if (e.shiftKey && document.activeElement === a) { e.preventDefault(); z.focus(); }
    else if (!e.shiftKey && document.activeElement === z) { e.preventDefault(); a.focus(); }
  };
  return (
    <div className="fixed inset-0 z-50" onKeyDown={key}>
      <div className="absolute inset-0 bg-scrim" onClick={onClose} aria-hidden="true" data-testid="drawer-scrim" />
      <div ref={box} id={id} role="dialog" aria-modal="true" aria-label={label}
        className={cn("absolute inset-y-0 flex bg-sunken shadow-xl", side === "left" ? "left-0 border-r border-line" : "right-0 border-l border-line", className)}>
        {children}
      </div>
    </div>
  );
}
