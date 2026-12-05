import { useState } from "react";
import { useServers, type ServerView } from "@/api";
import { Field } from "@/components/form";
import { field } from "@/routes/keys";
import { knownPlatforms, toggleScope } from "@/lib/agents";

// The two fields that the New agent form and the Change agent page share (issue 482).
const plural = (n: number, w: string) => `${n} ${w}${n === 1 ? "" : "s"}`;

// The tools an agent may use: a whole server, or single tools. Empty means no tool.
export function ScopePicker({ value, onChange }: { value: string[]; onChange: (v: string[]) => void }) {
  const servers = useServers();
  const list: ServerView[] = servers.data ?? [];
  const known = new Set(list.flatMap((s) => [s.name, ...s.tools.map((t) => `${s.name}/${t.name}`)]));
  const unknown = value.filter((e) => !known.has(e)); // kept, so saving does not drop an entry the list cannot show
  return (
    <fieldset className="space-y-2" aria-label="Tools the agent may use">
      <legend className="mb-1 text-muted">Tools it may use</legend>
      <p className="text-small text-muted">The agent can use only what AccessRules allow for it (for an itself-mode agent, its service account's group) <strong>and</strong> this list names. In audit-only mode the AccessRules are not enforced, but this list is. Nothing ticked means no tool. A scope never gives more than the owner has.</p>
      {servers.isError && <p className="text-bad" role="alert">{servers.error.message}</p>}
      {servers.data && list.length === 0 && <p className="text-muted">There are no MCP servers yet.</p>}
      <div className="space-y-1">
        {list.map((s) => {
          const whole = value.includes(s.name);
          const picked = value.filter((e) => e.startsWith(`${s.name}/`)).length;
          return (
            <div key={s.name} className="rounded-md border border-line-soft px-2.5 py-1.5">
              <label className="flex items-center gap-2">
                <input type="checkbox" className="size-6" aria-label={`All tools of ${s.name}`} checked={whole} onChange={() => onChange(toggleScope(value, s.name))} />
                <span className="font-mono">{s.name}</span>
                <span className="text-small text-muted">{whole ? "all tools" : picked ? plural(picked, "tool") : ""}</span>
              </label>
              {/* the disclosure is its own control: a checkbox inside a <summary> is two controls in one */}
              <details open={picked > 0} className="ml-8 mt-1">
                <summary className="cursor-pointer text-small text-accent-text underline">Single tools of {s.name}</summary>
                <div className="mt-1 space-y-0.5">
                  {s.tools.length === 0 && <p className="text-small text-muted">No tools are known yet. Tick the server to allow all of its tools.</p>}
                  {s.tools.map((t) => (
                    <label key={t.name} className="flex items-center gap-2">
                      <input type="checkbox" className="size-6" disabled={whole} checked={whole || value.includes(`${s.name}/${t.name}`)} onChange={() => onChange(toggleScope(value, `${s.name}/${t.name}`))} />
                      <span className="font-mono text-small">{t.name}</span>
                    </label>))}
                </div>
              </details>
            </div>);
        })}
      </div>
      {unknown.length > 0 && <p className="text-small text-muted">Also in the scope, not in the list above: <span className="font-mono">{unknown.join(", ")}</span>.{" "}
        <button type="button" className="underline" onClick={() => onChange(value.filter((e) => known.has(e)))}>Remove them</button></p>}
    </fieldset>
  );
}

// The platform the agent says it is. It is never checked: no rule, limit or bill uses it.
export function PlatformField({ value, onChange, error }: { value: string; onChange: (v: string) => void; error?: string }) {
  const isKnown = knownPlatforms.some(([v]) => v === value);
  const [custom, setCustom] = useState(!isKnown);
  return (
    <div className="space-y-1">
      <Field name="platformChoice" label="Declared platform">
        {(p) => <select {...p} className={field} value={custom ? "__custom" : value} onChange={(e) => { if (e.target.value === "__custom") { setCustom(true); onChange(""); } else { setCustom(false); onChange(e.target.value); } }}>
          {knownPlatforms.map(([v, t]) => <option key={v} value={v}>{t}</option>)}
          <option value="__custom">Another platform…</option>
        </select>}
      </Field>
      {custom && <Field name="platform" label="Platform name" error={error}>
        {(p) => <input {...p} className={field} value={value} maxLength={40} onChange={(e) => onChange(e.target.value)} placeholder="my-platform" />}
      </Field>}
      <p className="text-small text-muted">What the owner says the agent is. Ambit does not check it, and no rule, limit or bill uses it. Audit shows it as “declared”.</p>
    </div>
  );
}
