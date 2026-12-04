// Pure helpers of the detail kit and of the model and MCP server pages. No React, so `node --test` runs them.
import type { RuleView, ServerView, Tool } from "@/api";

// The kinds of object that have a quick look and a page. param: the list's query parameter; list: the list's path.
export const kinds = {
  model: { param: "model", list: "/models", listLabel: "Models", word: "model" },
  server: { param: "server", list: "/servers", listLabel: "MCP servers", word: "MCP server" },
  // An access rule has a quick look (its panel) and no page yet.
  rule: { param: "rule", list: "/access-rules", listLabel: "Access rules", word: "access rule" },
} as const;
export type Kind = keyof typeof kinds;

// "There is no model named z-ai-glm-5-3. It may have been deleted."
export const notFoundText = (kind: Kind, name: string) => `There is no ${kinds[kind].word} named ${name}. It may have been deleted.`;
export const deletedText = (kind: Kind) => `This ${kinds[kind].word} was deleted. Its actions are off.`;
// A refused read is told in words; the raw "403" or "only admins can see this" never reaches the person.
export const forbiddenText = (what: string) => `Only admins can see ${what}.`;

// The row that comes before (-1) or after (+1) the selected one. It stops at the ends and does not wrap, so a person
// who holds the key down does not loop. With nothing selected, Down picks the first row and Up the last.
export function neighbour(names: string[], current: string | undefined, step: -1 | 1): string | undefined {
  if (names.length === 0) return undefined;
  const i = current === undefined ? -1 : names.indexOf(current);
  if (i < 0) return step === 1 ? names[0] : names[names.length - 1];
  return names[Math.min(names.length - 1, Math.max(0, i + step))];
}

// What a rule lets the person use of one server: its tools, or "all tools".
export type RuleUse = { rule: string; what: string; who: string };
const who = (r: RuleView) => (r.allSignedIn ? "Everyone signed in" : [...r.groups, ...r.users].join(", ") || "nobody");
export const rulesNamingModel = (rules: RuleView[], model: string): RuleUse[] =>
  rules.filter((r) => r.models.includes(model)).map((r) => ({ rule: r.name, what: "this model", who: who(r) }));
export const rulesNamingServer = (rules: RuleView[], server: string): RuleUse[] =>
  rules.flatMap((r) => {
    const sa = r.servers.find((s) => s.name === server);
    return sa ? [{ rule: r.name, what: sa.tools?.length ? sa.tools.join(", ") : "all tools", who: who(r) }] : [];
  });

// The state of one tool of a server. The controller lists a tool in changedTools when its definition differs from the
// approved one or it is new; the gateway hides it. With tool pinning off, no definition is approved at all.
export type ToolState = "approved" | "changed" | "not-pinned";
export const toolState = (s: ServerView, tool: string): ToolState =>
  s.toolPinningOff ? "not-pinned" : s.changedTools.includes(tool) ? "changed" : "approved";
export const toolStateText: Record<ToolState, string> = {
  approved: "Approved",
  changed: "Changed or new: waiting for approval",
  "not-pinned": "Not pinned: no definition was approved",
};

// The empty "Who can use it": the sentence says what it means. In audit-only mode nothing is closed, only marked.
export const noRuleText = (kind: Kind, audit: boolean) => audit
  ? `No access rule names this ${kinds[kind].word}. In audit-only mode it is let through and marked as would be refused.`
  : `No access rule names this ${kinds[kind].word}. It is closed to everyone until an access rule names it.`;

// Section 2, the problem banners of a server, most serious first. Each one says what is wrong and what it means.
export function serverProblems(s: ServerView): string[] {
  const out: string[] = [];
  if (s.ready === "False") out.push(`Degraded: ${s.message || "the server is not ready"}`);
  if (s.changedTools.length) out.push(`Tools changed since approval: ${s.changedTools.join(", ")}. The gateway hides these tools and refuses calls to them until an admin approves them.`);
  if (s.toolPinningOff) out.push("Tool pinning is off: no tool definition is approved, so a changed or new tool reaches clients without review. An admin's account must read the tools once to pin them.");
  return out;
}
export const modelProblems = (m: { ready: string; message: string }): string[] =>
  m.ready === "False" ? [`Degraded: ${m.message || "the model is not ready"}`] : [];

// The one-line reason the Models list shows under a Degraded status (a pure string, so the table stays short).
export const degradedReason = (m: { ready: string; message: string }) => m.ready === "False" ? m.message || "not ready" : "";

// Where the key of a model comes from; the value is never shown.
export const keySource = (m: { keySecret: string; consoleKey: boolean }) =>
  m.keySecret ? (m.consoleKey ? `Secret ${m.keySecret}, created by the console` : `Secret ${m.keySecret}, managed outside the console`) : "The gateway's cloud identity";

// How a server runs, in one line.
export const hostOf = (url: string) => { try { return new URL(url).host; } catch { return url; } };
export const runsText = (s: Pick<ServerView, "url" | "image">) => s.url ? `Reached by URL ${s.url}` : `Image ${s.image}`;

// Text inside single quotes for a shell: a single quote in it is closed, escaped and opened again.
const sq = (s: string) => s.replace(/'/g, `'\\''`);

// A gateway address in a snippet: left as it is when it holds only URL characters, quoted for the shell otherwise.
export const shellUrl = (u: string) => (/^[A-Za-z0-9:/._~@%+-]+$/.test(u) ? u : `'${sq(u)}'`);

// The tool a test call uses: the first one the server marks read-only, else the first one it does not mark as
// destructive. A test call sends no arguments, so it must not be a tool that changes data.
export const pickTool = (tools: Tool[]): string | undefined =>
  (tools.find((t) => t.readOnlyHint) ?? tools.find((t) => !t.destructiveHint))?.name;

// The test call under "Test this model". The key is typed hidden, never put in the text; the model is the name clients
// send, never the object name.
export const modelSnippet = (llm: string, clientName: string) =>
  `read -s KEY; echo    # paste the ambit_ key, press Enter (it is not shown)\n\n` +
  `curl -s -w '\\nHTTP %{http_code}\\n' ${shellUrl(llm + "/v1/chat/completions")} \\\n` +
  `  -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \\\n` +
  `  -d '${sq(JSON.stringify({ model: clientName, max_tokens: 50, messages: [{ role: "user", content: "Say hello in five words." }] }))}'`;

export const modelResults: { code: string; means: string }[] = [
  { code: "200", means: "It works. The call is in Audit." },
  { code: "401", means: "The key is wrong, expired, or has no model scope." },
  { code: "403 or unknown model", means: "No access rule allows this model for the key's owner." },
  { code: "502 or a provider error", means: "The provider refused the call: a wrong model ID or no credit." },
];

// The test under "Test this server": initialize, list the tools, call one. Clients see a tool as <server>_<tool>.
export function serverSnippet(mcp: string, server: string, tool?: string) {
  const h = `-H "Authorization: Bearer $KEY" -H "Mcp-Session-Id: $SID" -H 'Content-Type: application/json' -H "$ACCEPT"`;
  const call = tool ? sq(JSON.stringify({ jsonrpc: "2.0", id: 3, method: "tools/call", params: { name: `${server}_${tool}`, arguments: {} } })) : "";
  return [
    `read -s KEY; echo    # paste the ambit_ key, press Enter (it is not shown)`,
    ``,
    `MCP=${shellUrl(mcp)}`,
    `ACCEPT='Accept: application/json, text/event-stream'`,
    `SID=$(curl -s -D - -o /dev/null "$MCP" -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' -H "$ACCEPT" \\`,
    `  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"ambit-console","version":"1"}}}' \\`,
    `  | awk 'tolower($1)=="mcp-session-id:"{print $2}' | tr -d '\\r')`,
    `curl -s -o /dev/null "$MCP" ${h} -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'`,
    `curl -s "$MCP" ${h} -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'`,
    ...(call ? [`curl -s "$MCP" ${h} -d '${call}'`] : []),
  ].join("\n");
}

export const serverResults: { code: string; means: string }[] = [
  { code: "tools/list shows the tool", means: "It works. The key's owner may use the tool." },
  { code: "401", means: "The key is wrong, expired, or has no MCP scope." },
  { code: "The tool is missing from the list", means: "No access rule names this tool for the key's owner, or the tool changed and waits for approval." },
  { code: "A tool call is refused", means: "A rule limits the arguments, or the server's own sign-in (My connections) is missing." },
];
