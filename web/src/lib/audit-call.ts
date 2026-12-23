// What one Audit call is, as the console says it: the row, the call panel and the CSV share these. Pure, so `node --test` runs them.
import { platformText } from "./agents.ts"; // relative with .ts: node --test cannot resolve the @/ alias
import { guardLabel, outcomeLabel, type Outcome } from "./audit-mode.ts";

export type Call = { time: string; email: string; route: string; method: string; server: string; tool: string; model: string; status: string; error: string; inputTokens: number; outputTokens: number; countsUnknown?: boolean; router: string; label: string; labelReason: string;
  // Audit-only mode: the verdict written when the request was served, the rules it was judged by, and its class.
  accessMode?: string; mark?: string; rulesVersion?: string; outcome?: Outcome;
  // The request path (/v1/models is a model list), and for a request with an invalid key the address it came from.
  path?: string; identity?: string; clientAddress?: string; keyId?: string;
  // What the prompt guard did: reject, audit (would refuse), mask, allow, or empty.
  promptGuard?: string;
  // What the guard did to the tool result (#203); absent when it did not compress it or its record did not arrive.
  compression?: Compression;
  // What the injection guard found in the tool result (protection.injectionGuard): the strongest action and the rule names; never the text.
  injection?: Injection;
  // How many places the guard masked personal data in the tool result (#565); absent when it masked none or its record did not arrive. Never the data.
  masking?: { count: number };
  // Why the guard withheld the result (#565): a fixed name, see withheldText. The call itself has only an MCP error code.
  withheld?: { reason: string };
  // The agent whose key or token made the call (docs/agents.md, experimental). The platform is what the owner declared, never a proof.
  agent?: string; agentMode?: "person" | "itself"; agentOwnerAtIssue?: string; agentOwnerNow?: string; platformDeclared?: string;
  grantId?: string; tokenIssuer?: string; ingress?: "private" | "public";
  // True for a call made by a console test button (a key the console made for one press).
  consoleTest?: boolean;
  // The call's ID (ambit.call_id), absent before 0.5.0: the call panel and links name a call by it.
  callId?: string;
  // The random person ID (ambit.person), absent for a call without a person or before 0.9.0. It is not the identity provider's account ID.
  person?: string;
  // Why the gateway refused the call (ambit.refusal, a code; empty for a call nobody refused), which Budget limit refused a 429
  // (ambit.limit and ambit.limit_group), the displayed prefix of an invalid key, and the agent whose deleted key it was (key history).
  refusal?: string; limit?: string; limitGroup?: string; keyPrefix?: string; keyAgent?: string };
export type Injection = { action: "found" | "masked" | "rejected"; mode: string; rules: string[] };
export type Compression = { mode: string; bytesIn: number; bytesOut: number; match: string;
  parts: { part: number; type: string; bytesIn: number; bytesOut: number; omitted: number }[] };
export const injectionTag: Record<Injection["action"], { text: string; help: string; tone: string }> = {
  found: { text: "injection found", help: "Prompt-injection text was found in the result (audit mode: the result was not changed)", tone: "text-warn" },
  masked: { text: "injection masked", help: "Prompt-injection text was replaced or removed before the client got the result", tone: "text-warn" },
  rejected: { text: "injection refused", help: "The result was withheld because it held prompt-injection text", tone: "text-bad" },
};
// Why the guard withheld a result, in words. The names are in docs/audit.md.
export const withheldText: Record<string, string> = {
  "not-json-object": "The result was not a JSON object, so it could not be checked for personal data",
  "hidden-characters": "The result had more hidden characters than the prompt-injection check can remove",
  "masking-failed": "The check for personal data failed, so the result was not passed on",
  "keys-collide": "Two keys of the result would have the same name after masking",
  "injection-rejected": "The result matched the prompt-injection check (a rule, or the webhook), and the mode withholds",
  "injection-too-many": "The result had too many matches for the prompt-injection check to handle",
  "injection-webhook-failed": "The prompt-injection webhook did not answer (FailClosed)",
  "unchecked-kind": "Ambit cannot check this kind of result",
};
export const kb = (n: number) => n < 1024 ? `${n} bytes` : `${(n / 1024).toFixed(1)} KB`;
export const modeHelp: Record<string, string> = { shorten: "shorten: parts were left out", lossless: "lossless: same information, fewer bytes" };
// "Result shortened: 37.2 KB → 9.8 KB (shorten, logs, 14 parts left out)", one line per compressed text.
export const compressionLines = (z: Compression) => z.parts.map((p) => `${z.parts.length > 1 ? `Text ${p.part + 1}: r` : "R"}esult ${z.mode === "shorten" ? "shortened" : "compressed"}: ${kb(p.bytesIn)} → ${kb(p.bytesOut)} (${z.mode}, ${p.type}${z.mode === "shorten" ? `, ${p.omitted} ${p.omitted === 1 ? "part" : "parts"} left out` : ""})`);
// A routed call shows the router and the model that answered, e.g. "auto → mock/echo (coding)".
export const target = (c: Call) => c.identity === "invalid key" ? `from ${c.clientAddress || "an unknown address"}` : c.router ? `${c.router} → ${c.model}${c.label || c.labelReason ? ` (${c.label || c.labelReason})` : ""}` : (c.server || c.model);
// "Agent grok-bot-x7k2pq (person mode), declared platform Grok Bot, owner at issue a@b; owner now c@d" (the owner now only when it differs).
// The platform is what the owner declared; Ambit does not check it.
export const agentLine = (c: Call) => [`${c.agent} (${c.agentMode === "itself" ? "itself mode" : "person mode"})`,
  c.platformDeclared ? `declared platform: ${platformText(c.platformDeclared)}` : "",
  c.agentOwnerAtIssue ? `owner at issue: ${c.agentOwnerAtIssue}` : "",
  c.agentOwnerNow && c.agentOwnerNow !== c.agentOwnerAtIssue ? `owner now: ${c.agentOwnerNow}` : ""].filter(Boolean).join(" · ");

// A refusal by policy: no or bad token, a rule or offboarding said no, over budget, or a tool the
// person may not use (logged as "authorization denied for tool" since agentgateway v1.7.0, "Unknown tool" before)
// or that changed since it was approved. A guard refusal is "mcp: mcpGuardrails rejected: <reason>"; a result that the guard's
// injection check refused has only the code -32001 (agentgateway's permission denied), shown as "MCP error -32001".
// A 429 is a refusal only when the gateway's budget said so ("rate limit exceeded"); without that
// reason it came from the model provider (its own limit), which is a failure, not a policy decision.
// A call with a refusal reason (ambit.refusal) is a refusal when its answer failed too (an error, or a status of 400 and up: an MCP
// refusal is an error inside a 200); the reason alone is not enough, for a call the new rules served just after a rules change can
// still carry one. A 429 with a Budget limit (ambit.limit) is a refusal.
export const refused = (c: Call) => ["401", "403"].includes(c.status) || (c.status === "429" && (/rate limit/i.test(c.error) || !!c.limit))
  || /Unknown tool|authorization denied for tool|changed since it was approved|^mcp: mcpGuardrails rejected: |^MCP error -32001$/.test(c.error)
  || (!!c.refusal && (c.error !== "" || Number(c.status) >= 400));
export const failed = (c: Call) => !refused(c) && (c.error !== "" || Number(c.status) >= 400);
export const utc = (t: string) => new Date(t).toISOString().replace("T", " ").slice(0, 19);
// The fraction of a second as nine digits, as the API wrote it ("123456789"; the API leaves trailing zeros out, so ".5" is "500000000").
const nanos = (t: string) => (/\.(\d+)/.exec(t)?.[1] ?? "").padEnd(9, "0").slice(0, 9);
// The time to the nanosecond ("2026-12-04 09:58:00.123456789"): the name of a call that has no call ID (#555). Any offset in the
// API's time is turned to UTC; the fraction is the same in every zone.
export const exactTime = (t: string) => `${utc(t)}.${nanos(t)}`;
export const what = (c: Call) => c.method ? `${c.method}${c.tool ? ` · ${c.tool}` : ""}` : c.path === "/v1/models" ? "Model list"
  : c.identity === "invalid key" ? c.path || c.route : c.model || /llm$/.test(c.route) ? "LLM request" : c.route;
// In audit-only mode the server classifies a record (outcome); the page's own reading applies to every other record.
export const outcome = (c: Call) => {
  const o = guardLabel(c.promptGuard, c.status) ?? outcomeLabel(c.outcome, c.status);
  if (o) return o.text.replace(/ \(\d+\)$/, "");
  return refused(c) ? "Refused by policy" : failed(c) ? "Failed" : "OK";
};

// ---- The call panel (#480) ----

const identityText: Record<string, string> = { key: "A personal or agent key", "service account": "A service account key", jwt: "A sign-in token", "invalid key": "An invalid key" };
// What the prompt guard did, in words.
export const guardText: Record<string, string> = { reject: "Refused the request", audit: "Would have refused it (audit-only mode)", mask: "Masked text in it", allow: "Let it through" };

// Who made the call: a person, a service account or an agent. The owner of an agent is told twice, when its key was made and now.
export const whoText = (c: Call) => c.identity === "invalid key" ? "No person: the key was wrong, revoked or expired"
  : c.agent ? `Agent ${c.agent} (${c.agentMode === "itself" ? "itself mode" : "person mode"})`
  : c.identity === "service account" ? `Service account ${c.email || ""}`.trim() : c.email || "No person";

// Why the gateway refused a call, in words: the code the gateway wrote (ambit.refusal), for a person who reads Audit.
export const refusalText: Record<string, string> = {
  "invalid-key": "The key was not valid: it is unknown, deleted, revoked or expired",
  "no-credentials": "The request had no key and no valid token",
  offboarded: "The person was offboarded (deactivated)",
  "address-held": "The email address belonged to another account before, and an admin has not yet confirmed who holds it now",
  "agent-stopped": "The agent was stopped",
  "source-range": "The key may not be used from this address (its source ranges)",
  "mcp-version": "The request used an MCP version the gateway does not speak (it speaks 2025-11-25 and older)",
  "event-stream": "The request asked for an open event stream, which the gateway does not offer",
  "unknown-name": "The server or tool name does not exist",
  "agent-scope": "The agent's key or token does not list this server or tool (its scope)",
  "console-test": "A console test key may only be used for its one test target",
  "no-rule": "No access rule lets this person use the model, server or tool",
  "unpriced-model": "The model has no price, and the person's group has a dollar limit",
  denied: "The gateway refused the call; none of the reasons Ambit can name applies",
};
// Which Budget limit refused a 429 (ambit.limit is "<group|user>:<requests|dollars>:<minute|day|week|month>", several joined by a comma when
// more than one limit has the number the gateway reported).
export const limitText = (c: Pick<Call, "limit" | "limitGroup">) => !c.limit ? undefined : c.limit.split(",").map((l) => {
  const [scope, unit, window] = l.split(":");
  return `${scope === "group" ? "The group's" : "The person's"} ${unit} limit per ${window}`;
}).join(" or ") + (c.limitGroup ? ` (group ${c.limitGroup})` : "");
// A call made with a key that is not valid names the key by its displayed prefix, and the agent whose key a stop probably deleted (a hint: only the prefix is known).
export const keyText = (c: Call) => c.identity === "invalid key" && c.keyPrefix
  ? `starts with ${c.keyPrefix}${c.keyAgent ? `; probably a key of agent ${c.keyAgent} that a stop deleted (the first 10 characters match, which is not proof)` : ""}` : undefined;

// The facts of a call that need no link, as label and text. A fact with no value is left out; the caller adds the server and
// model (links), the outcome, the injection findings and the compression lines.
export function callFacts(c: Call): [label: string, value: string][] {
  const f: [string, string | undefined][] = [
    ["Time (UTC)", c.callId ? utc(c.time) : exactTime(c.time)], // a call with no call ID is named by this time: all of it
    ["Who", whoText(c)],
    ["Person", c.person],
    ["Owner when the key was made", c.agent ? c.agentOwnerAtIssue || "not recorded" : undefined],
    ["Owner now", c.agent ? c.agentOwnerNow || "not known (the agent was removed)" : undefined],
    ["Declared platform", c.platformDeclared ? `${platformText(c.platformDeclared)} (what the owner said; Ambit does not check it)` : undefined],
    ["Called with", [identityText[c.identity ?? ""], c.keyId && `key ID ${c.keyId}`, c.tokenIssuer && `issuer ${c.tokenIssuer}`].filter(Boolean).join(", ") || undefined],
    ["Grant", c.grantId],
    ["Test", c.consoleTest ? "Made by a test button in the console, with a key that lived for this one test" : undefined],
    ["Entrance", c.ingress === "public" ? "Public" : c.ingress === "private" ? "Private" : undefined],
    ["What", what(c)],
    ["Request path", c.path],
    ["From address", c.identity === "invalid key" ? c.clientAddress || "unknown" : undefined],
    ["Tokens", c.countsUnknown ? "not known" : c.inputTokens || c.outputTokens ? `${c.inputTokens} in / ${c.outputTokens} out` : undefined],
    ["Why refused", c.refusal && refused(c) ? refusalText[c.refusal] ?? c.refusal : undefined],
    ["Which limit", limitText(c)],
    ["The key", keyText(c)],
    ["Audit-only verdict", c.mark ? `${c.mark}${c.rulesVersion ? ` (rules version ${c.rulesVersion})` : ""}` : c.rulesVersion ? `rules version ${c.rulesVersion}` : undefined],
    ["Prompt guard", c.promptGuard ? guardText[c.promptGuard] ?? c.promptGuard : undefined],
    ["Result withheld by the guard", c.withheld ? withheldText[c.withheld.reason] ?? c.withheld.reason : undefined],
    ["Personal data masked", c.masking ? `${c.masking.count} ${c.masking.count === 1 ? "place" : "places"} in the result (the data is not recorded)` : undefined],
    ["Call ID", c.callId],
  ];
  return f.filter((x): x is [string, string] => !!x[1]);
}

// What names a call in the address and in a row. The gateway gives a call ID to MCP tool calls only; any other call (an LLM
// request, a refused call, a protocol message) is named by its time, as the API wrote it ("at-2026-12-04T09:58:00.123456789Z"),
// to the nanosecond (owner decision, #555). Two calls with the same nanosecond share a name: the panel shows both.
export const callKey = (c: Call) => c.callId || `at-${c.time}`;
// The period that holds exactly one nanosecond, for the API to find a call by its time: [from, to). The nanosecond is the
// name (owner decision, #555); a busy millisecond cannot push the call out of the answer.
export function callWindow(time: string): { from: string; to: string } {
  const sec = Math.floor(Date.parse(time) / 1000);
  let ns = BigInt(sec) * 1_000_000_000n + BigInt(nanos(time));
  const at = (n: bigint) => `${new Date(Number(n / 1_000_000_000n) * 1000).toISOString().slice(0, 19)}.${(n % 1_000_000_000n).toString().padStart(9, "0")}Z`;
  return { from: at(ns), to: at(ns + 1n) };
}
