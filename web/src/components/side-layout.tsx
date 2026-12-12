import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Drawer } from "@/components/drawer";
import { ResizeHandle, WidthButtons } from "@/components/resize-handle";
import { RowHint } from "@/components/detail";
import { XIcon } from "@/components/icons";
import { clamp, isNumber, useLayout, useStored } from "@/lib/panels";

// The right column of a list page (issues #472 and #481). A page gives it its list (children) and what belongs
// in the column (side); the layout decides how the column is shown at each width:
//
//   wide    1280 px and wider   beside the list, always. The user can drag its left edge (or use the arrow keys on
//                               the handle); the width is remembered per `kind`, not per page. Double click resets.
//   tablet  768 to 1279 px      a drawer over the list, shown while `open` is true. It has a close button and closes
//                               with Esc or a click outside, calling `onClose`; focus returns to where it was.
//   phone   under 768 px        `phone="below"`: a section under the list, always. `phone="hidden"`: not drawn (the
//                               quick-look panel of #479: on a phone a row opens its full page instead).
//
// Props: kind  the column kind, for example "rules", "servers", "models"; it names the remembered width.
//        label the accessible name of the column, for example "Rule details".
//        side  the column's content; null draws no column at all (a list with nothing selected yet).
//        open  whether the column has something to show on a tablet (a selected row, a form). Ignored elsewhere.
//        ownClose  the side content has its own close control (and moves focus into itself): the tablet drawer then
//              draws no close button of its own. Without it the drawer has a close button and focuses it, unless
//              focus is already inside the side content. Side content that must know whether it is in the drawer
//              calls useLayout() (lib/panels.ts): "tablet" means the drawer.
export function SideLayout({ kind, label, side, open, onClose, phone = "below", defaultWidth = 300, ownClose = false, children }: {
  kind: string; label: string; side: ReactNode; open: boolean; onClose: () => void; phone?: "below" | "hidden"; defaultWidth?: number; ownClose?: boolean; children: ReactNode;
}) {
  const layout = useLayout();
  const box = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useStored(`ambit-side-${kind}`, defaultWidth, isNumber);
  const min = 240;
  // The list keeps at least 360 px: the limit follows the width of the page area, which changes with the menu.
  const [room, setRoom] = useState(1000);
  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    const ro = new ResizeObserver(() => setRoom(el.clientWidth));
    ro.observe(el);
    setRoom(el.clientWidth);
    return () => ro.disconnect();
  }, []);
  const limit = () => Math.max(min, Math.min(640, room - 360));
  const w = clamp(width, min, limit());

  // One tree at every width, so the list keeps its state when the window is resized.
  return (
    <div ref={box} className={layout === "wide" ? "flex min-h-full" : "min-h-full"}>
      <div className="min-w-0 flex-1"><RowHint />{children}</div>
      {side !== null && layout === "wide" && (
        <aside aria-label={label} style={{ width: w }} className="relative shrink-0 border-l border-line bg-sunken p-5">
          <ResizeHandle label={`Resize ${label.toLowerCase()}`} value={w} min={min} max={limit()} grow={-1} className="-left-1"
            valueText={`${w} pixels`} onSize={(n) => setWidth(clamp(n, min, limit()))} onReset={() => setWidth(defaultWidth)} />
          <WidthButtons label={label} value={w} min={min} max={limit()} onSize={(n) => setWidth(clamp(n, min, limit()))} onReset={() => setWidth(defaultWidth)} />
          {side}
        </aside>
      )}
      {side !== null && layout === "phone" && phone === "below" && <aside aria-label={label} className="border-t border-line bg-sunken p-5">{side}</aside>}
      {side !== null && layout === "tablet" && open && (
        <Drawer side="right" label={label} onClose={onClose} className="w-[min(420px,calc(100vw-48px))] flex-col overflow-y-auto">
          {!ownClose && (
            <button type="button" aria-label={`Close ${label.toLowerCase()}`} data-autofocus onClick={onClose}
              className="absolute right-2 top-2 grid size-9 place-items-center rounded-md text-muted hover:bg-hover hover:text-ink focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent-text">
              <XIcon />
            </button>
          )}
          <div className={ownClose ? "p-5" : "p-5 pr-12"}>{side}</div>
        </Drawer>
      )}
    </div>
  );}
