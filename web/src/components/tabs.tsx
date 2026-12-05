import type { ReactNode } from "react";
import { nextTabId } from "@/lib/tool-setup";
import { cn } from "@/lib/utils";

// One tab list with its panel (Keys: the tool setup; Usage: the breakdowns). Arrow keys, Home and End move between tabs;
// only the open tab is a tab stop. Tab ids are `${id}-tab-${tab}` and the panel is `${id}-panel`.
export function Tabs<T extends string>({ id, label, tabs, value, onChange, listClassName, panelClassName, children }: {
  id: string; label: string; tabs: readonly (readonly [T, string])[]; value: T; onChange: (t: T) => void;
  listClassName?: string; panelClassName?: string; children: ReactNode;
}) {
  return (
    <>
      <div role="tablist" aria-label={label} className={cn("flex flex-wrap gap-1 border-b border-line", listClassName)}
        onKeyDown={(e) => { const next = nextTabId(tabs.map(([t]) => t), value, e.key); if (!next) return; e.preventDefault(); onChange(next as T); document.getElementById(`${id}-tab-${next}`)?.focus(); }}>
        {tabs.map(([t, name]) => (
          <button key={t} id={`${id}-tab-${t}`} role="tab" type="button" aria-selected={t === value} aria-controls={`${id}-panel`} tabIndex={t === value ? 0 : -1} onClick={() => onChange(t)}
            className={cn("-mb-px border-b-2 px-3 py-1.5 text-body focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent max-md:min-h-11",
              t === value ? "border-accent font-medium text-ink" : "border-transparent text-muted hover:text-ink")}>{name}</button>
        ))}
      </div>
      <div role="tabpanel" id={`${id}-panel`} aria-labelledby={`${id}-tab-${value}`} tabIndex={0}
        className={cn("focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent", panelClassName)}>{children}</div>
    </>
  );
}
