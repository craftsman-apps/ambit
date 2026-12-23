// Pure helpers of the detail kit. No React, so `node --test` runs them. What belongs to one kind of object lives in
// lib/<kind>-detail.ts (model-detail.ts, server-detail.ts), not here: six packages add kinds, and a shared file is the
// place where their changes would collide.
import type { RuleView } from "@/api";

// The kinds of object that have a quick look and a page. param: the list's query parameter.
export const kinds = {
  model: { param: "model", listLabel: "Models", word: "model" },
  server: { param: "server", listLabel: "MCP servers", word: "MCP server" },
  agent: { param: "agent", listLabel: "Agents", word: "agent" },
  // An Audit call has a quick look (its panel, ?call=<call ID>) and no page.
  call: { param: "call", listLabel: "Audit", word: "call" },
  // An access rule has a quick look (its panel) and no page yet.
  rule: { param: "rule", listLabel: "Access rules", word: "access rule" },
  // A key: the page is My keys (/keys/<id>), the quick look is on All keys (?key=<id>). The URL holds the key ID.
  key: { param: "key", listLabel: "Keys", word: "key" },
  account: { param: "account", listLabel: "Service accounts", word: "service account" },
  // A session has a replay page (/sessions/<group>/<value>/<start>) and no quick look: its list shows cards that open the page.
  session: { param: "session", listLabel: "Sessions", word: "session" },
} as const;
export type Kind = keyof typeof kinds;

// "There is no model named z-ai-glm-5-3. It may have been deleted."
export const notFoundText = (kind: Kind, name: string) => `There is no ${kinds[kind].word} named ${name}. It may have been deleted.`;
export const deletedText = (kind: Kind) => `This ${kinds[kind].word} was deleted. Its actions are off.`;
// A refused read is told in words; the raw "403" or "only admins can see this" never reaches the person.
export const forbiddenText = (what: string) => `Only admins can see ${what}.`;
// The same for a kind of object: agents are not admin-only (a person sees their own), so they have their own words.
export const forbiddenKindText = (kind: Kind) => kind === "agent" ? "You can see only the agents you own. Admins can see every agent." : forbiddenText(`the ${kinds[kind].listLabel.toLowerCase()}`);

// The row that comes before (-1) or after (+1) the selected one. It stops at the ends and does not wrap, so a person
// who holds the key down does not loop. With nothing selected, Down picks the first row and Up the last.
export function neighbour(names: string[], current: string | undefined, step: -1 | 1): string | undefined {
  if (names.length === 0) return undefined;
  const i = current === undefined ? -1 : names.indexOf(current);
  if (i < 0) return step === 1 ? names[0] : names[names.length - 1];
  return names[Math.min(names.length - 1, Math.max(0, i + step))];
}

// What an access rule lets the person use of one object: the rule, what it names (this model, some tools, all tools),
// and who it lets in. The per-kind lists (rulesNamingModel, rulesNamingServer) build these.
export type RuleUse = { rule: string; what: string; who: string; none?: true }; // none: the rule names the object but no grant of it is applied
export const ruleWho = (r: RuleView) => (r.allSignedIn ? "Everyone signed in" : [...r.groups, ...r.users].join(", ") || "nobody");

// The empty "Who can use it": the sentence says what it means. In audit-only mode nothing is closed, only marked.
export const noRuleText = (kind: Kind, audit: boolean, admin = true) => !admin
  ? `No access rule includes you for this ${kinds[kind].word}. ${audit ? "In audit-only mode it is let through and marked as would be refused." : "It is not open to you. Ask an admin for a rule."}`
  : audit
  ? `No access rule names this ${kinds[kind].word}. In audit-only mode it is let through and marked as would be refused.`
  : `No access rule names this ${kinds[kind].word}. It is closed to everyone until an access rule names it.`;

// Text inside single quotes for a shell: a single quote in it is closed, escaped and opened again.
export const sq = (s: string) => s.replace(/'/g, `'\\''`);

// A gateway address in a snippet: left as it is when it holds only URL characters, quoted for the shell otherwise.
export const shellUrl = (u: string) => (/^[A-Za-z0-9:/._~@%+-]+$/.test(u) ? u : `'${sq(u)}'`);
