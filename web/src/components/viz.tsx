import type { ReactNode } from "react";
import { barPercent, type Seg } from "@/lib/sessions";
import { cn } from "@/lib/utils";

// The small visuals of the Sessions pages ("Soft ink", tokens in index.css). One rule: a bar is scaled to a maximum that the page
// states, and the exact number is written beside it as text (never a visual alone). Every fill has a 1px outline in its edge colour.
// Reused by the Tool health and Most refused cards (P4) and the content panel (P6).

export type Tone = "model" | "tool" | "bad" | "warn" | "quiet" | "cap";
const fill: Record<Tone, string> = { model: "viz-model", tool: "viz-tool", bad: "viz-bad", warn: "viz-warn", quiet: "viz-quiet", cap: "viz-cap" };
export const toneWord: Record<Tone, string> = { model: "model calls", tool: "tool calls", bad: "refused", warn: "failed", quiet: "other", cap: "content captured" };

// A stacked bar. parts: each value is scaled to `max` (the bar is full when the parts add up to the maximum). label: the whole bar for a
// screen reader, with the exact numbers and the scale.
export function MiniBar({ parts, max, label, small, className }: { parts: { value: number; tone: Tone }[]; max: number; label: string; small?: boolean; className?: string }) {
  return (
    <span role="img" aria-label={label} className={cn("flex h-2 overflow-hidden rounded-full bg-viz-track", small && "inline-flex w-[72px] align-middle", className)}>
      {parts.filter((p) => p.value > 0).map((p, i) => <i key={i} className={cn("viz-mark block h-full min-w-[3px]", fill[p.tone])} style={{ flex: `0 1 ${barPercent(p.value, max)}%` }} />)}
    </span>
  );
}

// Small columns over time: one column for each count, each scaled to `max` (the highest count, which the caption of the card states).
// A zero is a thin line at the bottom, so an empty part is visible as empty. The exact counts are in the label for a screen reader.
export function MiniColumns({ counts, max, label, tone = "model" }: { counts: number[]; max: number; label: string; tone?: Tone }) {
  return (
    <span role="img" aria-label={label} className="flex h-6 items-end gap-0.5" data-testid="spark">
      {counts.map((n, i) => (
        <span key={i} className="flex h-full min-w-0 flex-1 items-end">
          {n > 0 ? <i className={cn("viz-mark block w-full rounded-t-[2px]", fill[tone])} style={{ height: `${Math.max(barPercent(n, max), 12)}%` }} /> : <i className="block h-px w-full bg-viz-track" />}
        </span>
      ))}
    </span>
  );
}

// A caption (name left, exact number right) over a bar: the unit of the cards.
export function Vz({ name, value, bar }: { name: string; value: ReactNode; bar: ReactNode }) {
  return (
    <span className="grid min-w-0 content-start gap-1">
      <span className="flex flex-wrap justify-between gap-x-2 text-label tabular-nums text-muted"><span>{name}</span><span>{value}</span></span>
      {bar}
    </span>
  );
}

export function Swatch({ tone }: { tone: Tone }) {
  return <i aria-hidden="true" className={cn("viz-mark mr-1.5 inline-block size-2.5 rounded-sm align-[-1px]", fill[tone])} />;
}

export function Badge({ tone, children, title }: { tone?: "bad" | "warn" | "ok" | "lock"; children: ReactNode; title?: string }) {
  return (
    <span title={title} className={cn("whitespace-nowrap rounded-[3px] border px-1.5 font-mono text-label", {
      "border-line text-muted": !tone, "border-bad bg-bad-soft text-bad": tone === "bad", "border-warn bg-warn-soft text-warn": tone === "warn",
      "border-ok bg-ok-soft text-ok": tone === "ok", "border-lock bg-lock-soft text-lock": tone === "lock" })}>{children}</span>
  );
}

// The lock of a session or a step whose content was captured (P5, P6). The pages draw it only when the API says so, which it does not do yet.
export function LockBadge() {
  return <Badge tone="lock" title="Content was captured for this call">Content captured</Badge>;
}

// The strip of the replay: one segment for each step (or each run of steps) in order, wider for a longer time taken. Refused and
// failed also have a sign under the segment, so colour is not the only signal.
export function Strip({ segs, label }: { segs: Seg[]; label: string }) {
  return (
    <div role="img" aria-label={label} className="flex items-start gap-0.5 max-sm:gap-px" data-testid="strip">
      {segs.map((s) => (
        <span key={s.from} title={s.title} className="grid min-w-0 justify-items-center gap-0.5" style={{ flex: `${s.weight} 1 0%` }}>
          <i className={cn("viz-mark block h-[22px] w-full rounded-sm", fill[s.tone])} />
          <em className={cn("block h-3 text-label font-semibold not-italic", s.tone === "bad" && "text-bad", s.tone === "warn" && "text-warn")}>{s.tone === "bad" ? "✕" : s.tone === "warn" ? "!" : ""}</em>
        </span>
      ))}
    </div>
  );
}
