import { useRef, type KeyboardEvent, type PointerEvent } from "react";
import { cn } from "@/lib/utils";

// A drag handle between two panels (issue #472). Every handle needs a WidthButtons next to it: dragging alone fails WCAG 2.5.7. It is a focusable separator: the arrow keys move it by 16 px
// (64 px with Shift), Home and End jump to the limits, a double click resets it. The parent owns the width.
//   grow   1 when dragging to the right makes the panel wider (the panel is left of the handle), -1 when dragging
//          to the left does (the panel is right of the handle).
//   collapsible  the panel can be 0 wide: an arrow key below the minimum collapses it, and one from 0 opens it at the minimum.
//   onSize receives the wanted width, not yet limited: the parent clamps it, or collapses the panel below the minimum.
export function ResizeHandle({ label, value, min, max, grow, collapsible, onSize, onReset, className, valueText }: {
  label: string; value: number; min: number; max: number; grow: 1 | -1; collapsible?: boolean;
  onSize: (width: number) => void; onReset: () => void; className?: string; valueText?: string;
}) {
  const drag = useRef<{ x: number; width: number } | null>(null);
  const down = (e: PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    drag.current = { x: e.clientX, width: value };
    e.preventDefault();
  };
  const move = (e: PointerEvent<HTMLDivElement>) => {
    if (drag.current) onSize(drag.current.width + grow * (e.clientX - drag.current.x));
  };
  const up = () => { drag.current = null; };
  const key = (e: KeyboardEvent<HTMLDivElement>) => {
    const step = (e.shiftKey ? 64 : 16) * grow;
    let next = { ArrowRight: value + step, ArrowLeft: value - step, Home: min, End: max }[e.key];
    if (next === undefined) return;
    e.preventDefault();
    if (collapsible && e.key.startsWith("Arrow")) next = value === 0 && next > 0 ? min : next < min ? 0 : next;
    onSize(next);
  };
  return (
    <div role="separator" aria-orientation="vertical" aria-label={label} aria-valuenow={value} aria-valuemin={collapsible ? 0 : min} aria-valuemax={max}
      aria-valuetext={valueText} tabIndex={0} data-testid="resize-handle"
      onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={up} onKeyDown={key} onDoubleClick={onReset}
      className={cn("group absolute inset-y-0 z-(--z-handle) w-2 cursor-col-resize touch-none outline-none", className)}>
      <span className="absolute inset-y-0 left-1/2 w-px -translate-x-1/2 bg-transparent transition-colors group-hover:bg-accent group-focus-visible:w-0.5 group-focus-visible:bg-accent group-active:bg-accent" />
    </div>
  );
}

// A way to change the width without dragging (WCAG 2.5.7, issue #506): two buttons that do what the arrow keys on the handle
// do, with a bigger step, and "wider" always means a wider panel. `onSize` receives the wanted width, not yet limited. "Reset" is the double click.
const STEP = 32;
export function WidthButtons({ label, value, min, max, onSize, onReset }: {
  label: string; value: number; min: number; max: number; onSize: (width: number) => void; onReset: () => void;
}) {
  const btn = "rounded-md border border-line bg-surface px-2 py-0.5 text-small text-ink hover:bg-hover focus-visible:outline-2 focus-visible:outline-accent aria-disabled:text-muted aria-disabled:hover:bg-surface";
  return (
    <div role="group" aria-label={`Width of ${label.toLowerCase()}`} className="mb-3 flex flex-wrap items-center justify-end gap-1 text-small text-muted" data-testid="width-buttons">
      <button type="button" className={btn} aria-disabled={value <= min} aria-label={`Make ${label.toLowerCase()} narrower`} onClick={() => value > min && onSize(value - STEP)}>Narrower</button>
      <button type="button" className={btn} aria-disabled={value >= max} aria-label={`Make ${label.toLowerCase()} wider`} onClick={() => value < max && onSize(value + STEP)}>Wider</button>
      <button type="button" className={btn} aria-label={`Reset width of ${label.toLowerCase()}`} onClick={onReset}>Reset</button>
    </div>
  );
}
