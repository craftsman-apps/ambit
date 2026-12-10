// Pure helpers of the access rule list, panel and form (issue 485). No React, so `node --test` runs them.
import type { ArgumentRule, ServerAccess } from "@/api";

// A client works best with about 40 tools or fewer (journey U5).
export const TOOL_BUDGET = 40;

export type LimitKind = "oneOf" | "notContains" | "min" | "max";
// One condition per row: a limit with several conditions (possible in YAML) becomes several rows with the same
// argument name, which means the same thing (all must hold), so editing one row never drops another.
export const split = (a: ArgumentRule): ArgumentRule[] => {
  const out: ArgumentRule[] = [];
  if (a.oneOf) out.push({ name: a.name, oneOf: a.oneOf });
  if (a.notContains) out.push({ name: a.name, notContains: a.notContains });
  if (a.min) out.push({ name: a.name, min: a.min });
  if (a.max) out.push({ name: a.name, max: a.max });
  return out.length ? out : [a];
};
export const kindOf = (a: ArgumentRule): LimitKind => (a.oneOf ? "oneOf" : a.notContains ? "notContains" : a.min !== undefined ? "min" : "max");
export const valueOf = (a: ArgumentRule) => a.oneOf?.join(", ") ?? a.notContains?.join(", ") ?? a.min ?? a.max ?? "";
export const build = (name: string, kind: LimitKind, value: string): ArgumentRule => {
  const list = value.split(",").map((v) => v.trim()).filter(Boolean);
  return kind === "min" || kind === "max" ? { name, [kind]: value.trim() } : { name, [kind]: list };
};

// "time: get_current_time" or "everything: all tools"; argument limits follow in brackets.
export const limitText = (a: ArgumentRule) => split(a).map((x) => x.oneOf ? `${x.name} one of ${x.oneOf.join("/")}` : x.notContains ? `${x.name} without ${x.notContains.join("/")}` : `${x.name} ≤ ${x.max}`).join("; ");
export const serverText = (sa: ServerAccess) => `${sa.name}: ${sa.tools?.length ? sa.tools.join(", ") : "all tools"}${sa.arguments?.length ? ` (${sa.arguments.map(limitText).join("; ")})` : ""}`;
// The part of serverText after the server name, for a panel that shows the name as a link.
export const serverAccessText = (sa: ServerAccess) => serverText(sa).slice(sa.name.length);

// Where Cancel and Save go back to: the list with the same filter, and the rule selected. A filter other than
// "attention" is the default and is left out of the address.
export type ListSearch = { filter?: string; rule?: string };
export const listSearch = (filter: string | undefined, rule: string | undefined): ListSearch => ({
  filter: filter === "attention" ? "attention" : undefined, rule: rule || undefined,
});

// What the new-rule page starts with when it is opened from a model or a server page (?model=, ?server=) or from a card of the Sessions page
// (?server=&tool=). A name that is not in the list is ignored, so a stale link gives an empty form and not a rule that fails on Save.
// With a tool, the rule is for that one tool ("only these tools"), never for all tools of the server: when the server does not list the tool
// (`toolsOf` gives the names of its tools), the server is not chosen either, because "all tools" is a much wider grant than the link asked for.
export function prefill(search: { model?: string; server?: string; tool?: string }, models: string[], servers: string[], toolsOf?: (server: string) => string[] | undefined) {
  const known = !!search.server && servers.includes(search.server);
  const one = known && search.tool ? toolsOf?.(search.server!)?.includes(search.tool) : undefined;
  return {
    models: search.model && models.includes(search.model) ? [search.model] : [],
    servers: !known ? [] : search.tool === undefined ? [{ name: search.server } as ServerAccess] : one ? [{ name: search.server, tools: [search.tool] } as ServerAccess] : [],
  };
}
