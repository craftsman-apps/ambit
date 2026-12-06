// What is special to an MCP server: its rules, tool states, banners, and the test call. Pure, so `node --test` runs it.
import type { RuleView, ServerView, Tool } from "@/api";
import { ruleWho, shellUrl, sq, type RuleUse } from "./detail.ts"; // relative with .ts: node --test cannot resolve the @/ alias

// What a rule lets the person use of one server: its tools, or "all tools".
// A grant with limits on the arguments needs protection (ambit-guard). When protection is off the controller drops such
// a grant and says so in the rule's reason (ArgumentLimitsNeedProtection): the page then says it is not applied, and
// lists only what the rule's other entries for the server give (F9 of issue 511).
export const argumentLimitsDropped = "ArgumentLimitsNeedProtection";
export const rulesNamingServer = (rules: RuleView[], server: string): RuleUse[] =>
  rules.flatMap((r) => {
    const sa = r.servers.filter((s) => s.name === server); // a rule may name one server in more than one entry
    if (sa.length === 0) return [];
    const dropped = r.reason === argumentLimitsDropped ? sa.filter((s) => s.arguments?.length) : [];
    const live = sa.filter((s) => !dropped.includes(s));
    const all = live.some((s) => !s.tools?.length);
    const limited = live.some((s) => s.arguments?.length) ? " (with limits on the arguments)" : "";
    const tools = all ? "all tools" : [...new Set(live.flatMap((s) => s.tools ?? []))].join(", ");
    const off = dropped.length ? "A grant with limits on the arguments is not applied: it needs protection (ambit-guard), which is off." : "";
    return [{ rule: r.name, what: live.length ? tools + limited + (off ? `. ${off}` : "") : off, who: ruleWho(r), ...(live.length ? {} : { none: true as const }) }];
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

// Section 2, the problem banners of a server, most serious first. Each one says what is wrong and what it means.
export function serverProblems(s: ServerView): string[] {
  const out: string[] = [];
  if (s.ready === "False") out.push(`Degraded: ${s.message || "the server is not ready"}`);
  if (s.changedTools.length) out.push(`Tools changed since approval: ${s.changedTools.join(", ")}. The gateway hides these tools and refuses calls to them until an admin approves them.`);
  if (s.toolPinningOff) out.push("Tool pinning is off: no tool definition is approved, so a changed or new tool reaches clients without review. An admin's account must read the tools once to pin them.");
  return out;
}
// How a server runs, in one line.
export const hostOf = (url: string) => { try { return new URL(url).host; } catch { return url; } };
export const runsText = (s: Pick<ServerView, "url" | "image">) => s.url ? `Reached by URL ${s.url}` : `Image ${s.image}`;

// The tool a test call uses: the first one the server marks read-only, and no other. A test call sends no arguments,
// so it must not change data; MCP assumes a tool that is not marked read-only may be destructive (destructiveHint
// defaults to true), so an unmarked tool is not chosen either.
export const pickTool = (tools: Tool[]): string | undefined => tools.find((t) => t.readOnlyHint)?.name;

// The tools the console may test: the ones the server marks read-only, not the new or changed ones (the gateway hides them
// until an admin approves them). The server's hint is its own claim; the console's test key can call only these tools.
export const readOnlyTools = (s: Pick<ServerView, "tools" | "changedTools">): string[] =>
  s.tools.filter((t) => t.readOnlyHint && !s.changedTools.includes(t.name)).map((t) => t.name);

// The tools that the server marks read-only and that wait for approval: the gateway hides them, so the test cannot use them (issue 668).
export const waitingReadOnly = (s: Pick<ServerView, "tools" | "changedTools">): string[] =>
  s.tools.filter((t) => t.readOnlyHint && s.changedTools.includes(t.name)).map((t) => t.name);

// What the test buttons say about themselves, or why they are off.
export const testNote = (on: boolean | undefined, tools: string[], waiting: string[] = []): string =>
  on === false || on === undefined ? "The test buttons are off on this installation. Use the test snippet below."
    : tools.length === 0 && waiting.length > 0 ? `The read-only tools of this server wait for approval (${waiting.join(", ")}), and the gateway hides them until an admin approves them on the Tools section. The console tests only approved tools. Use the test snippet below.`
    : tools.length === 0 ? "This server marks no tool as read-only, so the console does not test it. Use the test snippet below."
    : "The console makes a key for you that works only for this server's read-only tools. It uses the key once and deletes it, and the key stops working after 5 minutes at the latest. You see the first line of the answer. The calls are in Audit, marked Console test.";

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
