import type { CSSProperties } from "react";
import { compact } from "@/lib/overview";
import { cn } from "@/lib/utils";

// The per-day bar chart of the Overview and the Usage page (one chart, two users). One list item per UTC day; a bar is a
// stack of segments (the first segment is on top). The exact numbers are in each item's aria-label and, on the Usage
// page, in its "Daily figures" table, so colour is never the only way to read it.
//   prev   the same day of the previous period: drawn as a dashed outline over the bar
//   attrs  extra data-* attributes of the item (the Overview's tests read them)

export type BarSegment = { key: string; value: number; className?: string; style?: CSSProperties };
export type BarDay = {
  day: string; total: number; today?: boolean; segments: BarSegment[]; prev?: number; label: string; attrs?: Record<string, string | number>;
};

const MONTH_DAY = (d: string) => new Date(`${d}T00:00:00Z`).toLocaleDateString("en-US", { month: "short", day: "numeric", timeZone: "UTC" });
const WEEKDAY = (d: string) => new Date(`${d}T00:00:00Z`).toLocaleDateString("en-US", { weekday: "short", day: "numeric", timeZone: "UTC" });
export const dayName = (d: string, count = 7) => (count <= 7 ? WEEKDAY(d) : MONTH_DAY(d));

export function DayBars({ days, ariaLabel, testId, itemTestId, height = "h-24" }: {
  days: BarDay[]; ariaLabel: string; testId: string; itemTestId: string; height?: string;
}) {
  const n = days.length;
  const max = Math.max(1, ...days.map((d) => Math.max(d.total, d.prev ?? 0)));
  // Up to 14 bars carry their number and a name each; with more, every few days has a name and the numbers are in the table.
  const values = n <= 14;
  const step = values ? 1 : Math.ceil(n / 8);
  const dense = n > 62; // bars under 5 px wide: side and bottom borders would be wider than the bar, so a segment keeps only its top line (the outline stays visible at 3:1 or more)
  return (
    <ul className={n <= 14 ? "grid items-end gap-1.5 sm:gap-3" : n <= 62 ? "grid items-end gap-px" : "grid items-end gap-0"} style={{ gridTemplateColumns: `repeat(${n}, minmax(0, 1fr))` }}
      aria-label={ariaLabel} data-testid={testId}>
      {days.map((d, k) => {
        const named = (n - 1 - k) % step === 0; // counted from the last day, so the last day always has its name
        return (
          <li key={d.day} data-testid={`${itemTestId}-${d.day}`} data-total={d.total} {...d.attrs} aria-label={d.label}
            className="flex min-w-0 flex-col items-center gap-1 text-center text-small">
            {values && <span className="tabular-nums text-muted" aria-hidden="true">{compact(d.total)}</span>}
            <span className={`relative flex ${height} w-full ${n <= 14 ? "max-w-12" : ""} flex-col justify-end border-b border-line`} aria-hidden="true">
              {d.segments.filter((s) => s.value > 0).map((s) => (
                <span key={s.key} className={cn("block min-h-px", s.className, dense && "border-x-0! border-b-0!")} style={{ ...s.style, height: `${(s.value / max) * 100}%` }} />
              ))}
              {d.prev !== undefined && d.prev > 0 && (
                <span data-testid="bar-previous" className={cn("pointer-events-none absolute inset-x-0 bottom-0 border-dashed border-ink/60", dense ? "border-t-2" : "border-2")}
                  style={{ height: `${(d.prev / max) * 100}%` }} />
              )}
            </span>
            <span className={`relative block ${values ? "h-9" : "h-5"} w-full text-muted ${!named ? "invisible" : !values && ((n - 1 - k) / step) % 2 === 1 ? "max-sm:invisible" : ""}`} aria-hidden="true">
              {/* with many bars a name is wider than its slot: it is centred on the slot and may be wider */}
              <span className={values ? "" : "absolute left-1/2 top-0 -translate-x-1/2 whitespace-nowrap"}>{dayName(d.day, n)}{d.today && <span className="block">so far</span>}</span>
            </span>
          </li>
        );
      })}
    </ul>
  );
}
