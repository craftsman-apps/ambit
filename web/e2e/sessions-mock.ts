// Made-up answers of GET /api/sessions and GET /api/sessions/{group}/{value}/{start} for the Sessions specs and docs-screenshots.mjs.
// Every name is invented (people at corp.example). The mock cuts sessions the way docs/audit.md says (the client session ID, else a gap of
// more than 30 minutes; the same actor and entrance only), so a spec can check what the page does with a realistic answer.
// No runtime import of Playwright: docs-screenshots.mjs runs this file with plain node.
import type { Page, Route } from "@playwright/test";

type Step = Record<string, any>;
export type MockState = {
  me?: object; listStatus?: number; replayStatus?: number; listDelayMs?: number; empty?: boolean; filling?: boolean;
  captured?: boolean; old?: boolean; noCard?: boolean; unnamed?: boolean; evil?: boolean; keyName?: boolean; wouldRefuse?: boolean; many?: boolean; long?: boolean; hostile?: boolean; odd?: boolean; // extra sessions: 2,000 steps; a tool name that holds HTML; a name with + @ / and Unicode
  steps?: Step[];
};

const B = Date.UTC(2026, 11, 7, 9, 14, 2);
export const iso = (ms: number, nano = 123456) => new Date(ms).toISOString().replace(/\.\d{3}Z$/, `.${String(Math.floor(ms % 1000)).padStart(3, "0")}${String(nano).padStart(6, "0")}Z`);
export const b64 = (v: string) => (v === "" ? "_" : btoa(String.fromCharCode(...new TextEncoder().encode(v))).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, ""));
const base = (): Step => ({ time: "", kind: "llm", actor: "release-bot", actorKind: "agent", email: "", keyId: "abcdefghij23", agent: "release-bot", identity: "key", ingress: "private", clientSession: "", sessionSource: "",
  provider: "openai", model: "openai/gpt-4.1-mini", router: "", server: "", tool: "", outcome: "ok", refusal: "", limit: "", status: "200", mcpErrorCode: 0, promptGuard: "", durationMs: 0, inputTokens: 0, outputTokens: 0,
  requestBytes: 0, callId: "", spanId: "", agentMode: "", platform: "", clientProgram: "" });
const mk = (o: Step): Step => ({ ...base(), ...o });
const MODEL_CS = "3f9c2a71d0b84e65", MCP_CS = "9d41c07be25a6f30";

// release-bot: one run, two sessions. Its model calls carry the client session (as Codex and opencode send it); its tool calls carry only the
// MCP session, so the same minutes hold two sessions of one actor (P0). 24 model calls, 14 tool calls, 3 refused, 1 failed.
function releaseBot(): Step[] {
  const out: Step[] = [];
  for (let i = 0; i < 24; i++) {
    const refused = i === 18;
    out.push(mk({ time: iso(B + i * 93_000), clientSession: MODEL_CS, sessionSource: "client", agentMode: "itself", platform: "agentcore", clientProgram: "opencode", durationMs: refused ? 14 : 1500 + ((i * 331) % 1900), requestBytes: 21_000 + i * 800,
      inputTokens: refused ? 0 : 18_000 + i * 560, outputTokens: refused ? 0 : 380 + ((i * 97) % 600), promptGuard: i === 5 ? "mask" : "",
      ...(refused ? { outcome: "refused", status: "429", limit: "group:dollars:day" } : {}) }));
  }
  const tools: [string, string, Step][] = [
    ["github", "search_code", { guard: { masking: { count: 2 } }, durationMs: 410, requestBytes: 212 }], ["github", "get_file", { durationMs: 95 }], ["jira", "search_issues", { durationMs: 640 }],
    ["github", "create_pull_request", { outcome: "failed", mcpErrorCode: -32603, durationMs: 3100, guard: { withheld: { reason: "masking-failed" } } }],
    ["linear", "create_issue", { outcome: "refused", status: "403", refusal: "no-rule", durationMs: 12 }], ["github", "get_file", { durationMs: 120 }],
    ["postgres-ro", "query", { outcome: "refused", durationMs: 3, guard: { injection: { action: "rejected", rules: ["limit-sql"] } } }],
    ["jira", "search_issues", { durationMs: 380 }], ["github", "get_file", { durationMs: 210 }], ["github", "get_file", { durationMs: 450 }], ["jira", "get_issue", { durationMs: 150 }],
    ["github", "search_code", { durationMs: 830, guard: { compression: { mode: "shorten", bytesIn: 38_000, bytesOut: 9_800 } } }], ["github", "get_file", { durationMs: 260 }], ["jira", "search_issues", { durationMs: 340 }],
  ];
  tools.forEach(([server, tool, o], j) => out.push(mk({ time: iso(B + 3_000 + j * 160_000 + 7), kind: "mcp", clientSession: MCP_CS, sessionSource: "mcp", agentMode: "itself", platform: "agentcore", provider: "", model: "", server, tool, callId: `c-rb-${j}`, spanId: `s-rb-${j}`, ...o })));
  return out;
}
// A person with no session ID (the gap rule): 6 model calls in 11 minutes, 4 refused by a dollar limit.
const opsPerson = (): Step[] => Array.from({ length: 6 }, (_, i) => mk({ time: iso(Date.UTC(2026, 11, 7, 6, 55, 3) + i * 128_000), actor: "ops.019@corp.example", actorKind: "person", email: "ops.019@corp.example", keyId: "", agent: "", identity: "jwt",
  durationMs: 900 + i * 210, inputTokens: i < 2 ? 18_000 : 0, outputTokens: i < 2 ? 700 : 0, ...(i >= 2 && i < 6 ? { outcome: "refused", status: "429", limit: "group:dollars:day" } : {}) }));
// An agent that works for a person, on the public entrance, MCP session only: 52 tool calls, 1 failed.
const triage = (): Step[] => Array.from({ length: 52 }, (_, i) => mk({ time: iso(Date.UTC(2026, 11, 7, 7, 30, 40) + i * 31_000), kind: "mcp", actor: "triage-agent", agent: "triage-agent", email: "dev.017@corp.example", ingress: "public", agentMode: "person", platform: "claude-ai", clientSession: MCP_CS.split("").reverse().join(""),
  sessionSource: "mcp", provider: "", model: "", server: i % 3 ? "jira" : "github", tool: i % 3 ? "search_issues" : "get_file", callId: `c-tr-${i}`, durationMs: 80 + (i * 37) % 700, ...(i === 21 ? { outcome: "failed", mcpErrorCode: -32603, durationMs: 2400 } : {}) }));
// A person using Codex: model calls with the client session, tool calls with another session.
const codex = (): Step[] => [...Array.from({ length: 31 }, (_, i) => mk({ time: iso(Date.UTC(2026, 11, 7, 8, 2, 11) + i * 75_000), actor: "dev.042@corp.example", actorKind: "person", email: "dev.042@corp.example", keyId: "", agent: "", identity: "jwt", clientSession: "019b4c2e7a3d4f10", sessionSource: "client", clientProgram: "codex",
  model: "openai/gpt-5-codex", durationMs: 1200 + (i * 211) % 2500, inputTokens: 9_000 + i * 310, outputTokens: 300 + (i * 53) % 400 })),
  ...Array.from({ length: 9 }, (_, i) => mk({ time: iso(Date.UTC(2026, 11, 7, 8, 3, 0) + i * 250_000 + 9), kind: "mcp", actor: "dev.042@corp.example", actorKind: "person", email: "dev.042@corp.example", keyId: "", agent: "", identity: "jwt", clientSession: "c3d9a1f08b2e7746", sessionSource: "mcp",
    provider: "", model: "", server: "github", tool: "get_file", callId: `c-dev-${i}`, durationMs: 120 + i * 40 }))];
const long = (): Step[] => Array.from({ length: 2000 }, (_, i) => mk({ time: iso(Date.UTC(2026, 11, 6, 12, 0, 0) + i * 1000), actor: "batch-agent", agent: "batch-agent", clientSession: "5e5e5e5e5e5e5e5e", sessionSource: "client", clientProgram: "claude-code", kind: i % 2 ? "mcp" : "llm",
  provider: i % 2 ? "" : "openai", model: i % 2 ? "" : "openai/gpt-4.1-mini", server: i % 2 ? "jira" : "", tool: i % 2 ? "search_issues" : "", callId: i % 2 ? `c-b-${i}` : "", durationMs: 50 + (i * 17) % 900, inputTokens: i % 2 ? 0 : 2000, outputTokens: i % 2 ? 0 : 100,
  ...(i % 211 === 0 ? { outcome: "refused", status: "403", refusal: "no-rule" } : {}) }));
// An agent whose names hold HTML: the page must show them as text.
const hostile = (): Step[] => [mk({ time: iso(Date.UTC(2026, 11, 7, 5, 0, 0)), kind: "mcp", actor: "<img src=x onerror=window.__xss=1>", agent: "<img src=x onerror=window.__xss=1>", server: "<b>srv</b>", tool: "<img src=x onerror=window.__xss=1>",
  clientSession: "aaaaaaaaaaaaaaaa", sessionSource: "client", provider: "", model: "", callId: "c-x", durationMs: 40 })];
// A person whose name holds + @ / and Unicode.
export const ODD = "dév+bot@corp.example/ä-日本語";
const odd = (): Step[] => [mk({ time: iso(Date.UTC(2026, 11, 7, 4, 0, 0)), actor: ODD, actorKind: "person", email: ODD, keyId: "", agent: "", identity: "jwt", durationMs: 700, inputTokens: 100, outputTokens: 10 })];

// A tool whose name holds a key, a session with an audit-only "would refuse" step, and a session of 101 calls (one more than a page of steps).
const keyName = (): Step[] => [mk({ time: iso(Date.UTC(2026, 11, 7, 3, 0, 0)), kind: "mcp", actor: "key-tool-agent", agent: "key-tool-agent", server: "wiki", tool: "ambit_abcdefghijklmnopqrstuvwxyz", clientSession: "bbbbbbbbbbbbbbbb", sessionSource: "client", provider: "", model: "", callId: "c-k" })];
const would = (): Step[] => [mk({ time: iso(Date.UTC(2026, 11, 7, 2, 0, 0)), actor: "audit-only-agent", agent: "audit-only-agent", clientSession: "cccccccccccccccc", sessionSource: "client", outcome: "would-refuse" })];
const many = (): Step[] => Array.from({ length: 101 }, (_, i) => mk({ time: iso(Date.UTC(2026, 11, 7, 1, 0, 0) + i * 1000), actor: "many-agent", agent: "many-agent", clientSession: "dddddddddddddddd", sessionSource: "client" }));
// A call that names nobody (no person, no key, no agent): its group value is "" (the address has _ for it).
const unnamed = (): Step[] => [mk({ time: iso(Date.UTC(2026, 11, 7, 0, 30, 0)), actor: "", actorKind: "none", email: "", keyId: "", agent: "", identity: "", durationMs: 30, inputTokens: 5, outputTokens: 1 })];
export const world = (s: MockState = {}): Step[] => s.steps ?? [...(s.unnamed ? unnamed() : []), ...(s.keyName ? keyName() : []), ...(s.wouldRefuse ? would() : []), ...(s.many ? many() : []),...releaseBot(), ...opsPerson(), ...triage(), ...codex(), ...(s.long ? long() : []), ...(s.hostile ? hostile() : []), ...(s.odd ? odd() : [])];

const valueOf = (by: string, s: Step) => ({ "agent-run": s.actor, person: s.email, agent: s.agent, key: s.keyId, provider: s.provider, server: s.server, tool: s.kind === "mcp" ? `${s.server} · ${s.tool}` : " · ", "client-session": s.clientSession }[by] ?? "");
const t = (s: Step) => Date.parse(s.time);
type Sess = { group: string; value: string; steps: Step[]; start: string };
// The same cutting as the API: one session is the steps of one actor and entrance with one client session, or a run with gaps of at most 30 minutes.
export function cut(steps: Step[], by: string): Sess[] {
  const buckets = new Map<string, Step[]>();
  for (const s of [...steps].sort((a, b) => t(a) - t(b))) {
    const k = JSON.stringify([valueOf(by, s), s.actor, s.ingress, s.clientSession]);
    buckets.set(k, [...(buckets.get(k) ?? []), s]);
  }
  const out: Sess[] = [];
  for (const list of buckets.values()) {
    let run: Step[] = [];
    const flush = () => { if (run.length) out.push({ group: by, value: valueOf(by, run[0]), steps: run, start: run[0].time }); run = []; };
    for (const s of list) { if (run.length && !s.clientSession && t(s) - t(run[run.length - 1]) > 1_800_000) flush(); run.push(s); }
    flush();
  }
  return out;
}
const rowOf = (x: Sess) => {
  const st = x.steps, uniq = (f: (s: Step) => string) => [...new Set(st.map(f).filter(Boolean))].slice(0, 3);
  const first = (f: (s: Step) => string) => st.map(f).find(Boolean) ?? "";
  const t0 = t(st[0]), span = t(st[st.length - 1]) - t0 + 1; // the API counts in 12 equal parts of the session's time
  const calls = Array.from({ length: 12 }, () => 0);
  for (const s of st) calls[Math.floor(((t(s) - t0) * 12) / span)]++;
  const mode = first((s) => s.agentMode), g = (f: (s: Step) => boolean) => st.filter(f).length;
  return { group: x.group, value: x.value, address: `/api/sessions/${x.group}/${b64(x.value)}/${x.start}`, actorKind: st[0].actorKind, start: st[0].time, end: st[st.length - 1].time, steps: st.length,
    modelCalls: st.filter((s) => s.kind === "llm").length, toolCalls: st.filter((s) => s.kind === "mcp").length, refused: st.filter((s) => s.outcome === "refused").length, failed: st.filter((s) => s.outcome === "failed").length,
    tokens: st.reduce((n, s) => n + s.inputTokens + s.outputTokens, 0), servers: uniq((s) => s.server), models: uniq((s) => s.model), source: st[0].sessionSource,
    inputTokens: st.reduce((n, s) => n + s.inputTokens, 0), outputTokens: st.reduce((n, s) => n + s.outputTokens, 0), ingress: st[0].ingress || "private",
    agent: first((s) => s.agent), agentMode: mode, person: mode === "itself" ? "" : first((s) => s.email), platform: first((s) => s.platform), clientProgram: first((s) => s.clientProgram),
    guard: { masked: g((s) => !!s.guard?.masking), withheld: g((s) => !!s.guard?.withheld), injection: g((s) => !!s.guard?.injection), compressed: g((s) => !!s.guard?.compression) }, calls };
};
export type Answer = { status: number; body?: unknown; csv?: string };
const ME = { email: "user10@example.com", name: "user10", role: "admin", groups: ["eng"], bootstrap: false };

// The answer to one /api call, or undefined for a call this mock does not know. Pure: the Playwright mock and a local server both use it.
export function answer(s: MockState, steps: Step[], u: URL): Answer | undefined {
  const p = u.pathname, q = u.searchParams;
  if (p === "/api/me") return { status: 200, body: s.me ?? ME };
  if (p === "/api/config") return { status: 200, body: { mode: "direct", accessMode: "enforce", version: "0.8.0" } };
  if (p === "/api/keys" || p === "/api/admin/keys") return { status: 200, body: { settings: { enabled: true, inactivityDays: 30, maxDays: 90, lastUsedAvailable: false }, keys: [] } };
  if (p === "/api/agents") return { status: 200, body: { agents: [], settings: { enabled: true, maxTotal: 50, maxPerPerson: 10, keyMaxDays: 90 } } };
  if (p === "/api/sessions") {
    if (s.listStatus) return { status: s.listStatus, body: { error: s.listStatus === 403 ? "only admins can see this" : s.listStatus === 503 ? "the sessions table does not exist yet" : "the audit store did not answer" } };
    if (q.get("format") === "csv") return { status: 200, csv: "x\r\n" };
    const by = q.get("by") ?? "agent-run", outcome = q.get("outcome") ?? "any", text = (q.get("q") ?? "").toLowerCase();
    const limit = Number(q.get("limit") ?? 50), offset = Number(q.get("offset") ?? 0);
    let rows = s.empty ? [] : cut(steps, by).filter((x) => outcome === "any" || x.steps.some((y) => y.outcome === outcome))
      .filter((x) => !text || x.steps.some((y) => [y.email, y.agent, y.keyId, y.server, y.tool, y.model].join("\n").toLowerCase().includes(text))).map(rowOf);
    rows = rows.sort((a, b) => (a.end < b.end ? 1 : a.end > b.end ? -1 : 0));
    if (s.old) rows = rows.map((r) => { const { inputTokens, outputTokens, ingress, agent, agentMode, person, platform, clientProgram, guard, calls, ...rest } = r; return rest as typeof r; }); // an API from before the card fields
    if (s.noCard) rows = rows.map((r) => { const { agent, agentMode, person, platform, clientProgram, guard, calls, ...rest } = r; return rest as typeof r; }); // the console could not read the card fields of the page
    if (s.evil) rows = rows.map((r) => (r.value === "release-bot" ? { ...r, platform: "<img src=x onerror=window.__xss=1>", agentMode: "person", person: "<b>x</b>@corp.example", clientProgram: "<script>alert(1)</script>" } : r));
    if (s.captured && rows[0]) rows[0] = { ...rows[0], captured: true }; // P5, P6: the API says a capture window covered the session
    return { status: 200, body: { period: { from: "2026-12-06T12:00:00.000000000Z", to: "2026-12-08T12:00:00.000000000Z" }, by, outcome, limit, offset, hasMore: rows.length > offset + limit, since: "2026-11-10T00:00:00.000000000Z", filling: !!s.filling, ...(s.noCard ? { cardFieldsMissing: true } : {}), sessions: rows.slice(offset, offset + limit) } };
  }
  const m = p.match(/^\/api\/sessions\/([^/]+)\/([^/]+)\/([^/]+)$/);
  if (m) {
    if (s.replayStatus) return { status: s.replayStatus, body: { error: s.replayStatus === 404 ? "no session starts there" : s.replayStatus === 403 ? "only admins can see this" : "the audit store did not answer" } };
    const [, group, seg, start] = m;
    const hit = cut(steps, group).find((x) => b64(x.value) === seg && x.start === start);
    if (!hit) return { status: 404, body: { error: "no session starts there" } };
    const first = t(hit.steps[0]), last = t(hit.steps[hit.steps.length - 1]);
    let out = hit.steps.map((x) => ({ ...x }));
    const strip = (x: Step) => { const { agentMode, platform, clientProgram, ...rest } = x; return rest; }; // the replay API has no such fields: only the list has them
    if (q.get("all") === "1") {
      const lo = Math.floor(first / 60_000) * 60_000, hi = (Math.floor(last / 60_000) + 1) * 60_000;
      const mine = new Set(hit.steps);
      out = steps.filter((x) => x.actor === hit.steps[0].actor && t(x) >= lo && t(x) < hi).sort((a, b) => t(a) - t(b)).map((x) => ({ ...x, inSession: mine.has(x) }));
    }
    return { status: 200, body: { group, value: hit.value, start: hit.steps[0].time, end: hit.steps[hit.steps.length - 1].time, all: q.get("all") === "1", truncated: false, steps: out.map(strip) } };
  }
  return undefined;
}

// Answers every /api call. Returns the list of what was asked (path and query), so a spec can check what the page sends.
export async function mockSessions(page: Page, s: MockState = {}): Promise<string[]> {
  const seen: string[] = [];
  const steps = world(s);
  await page.route(/\/(api|auth)\//, async (route: Route) => {
    const u = new URL(route.request().url());
    seen.push(u.pathname + u.search);
    if (u.pathname === "/api/sessions" && s.listDelayMs) await new Promise((r) => setTimeout(r, s.listDelayMs));
    const a = answer(s, steps, u);
    if (!a) return route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(u.pathname.startsWith("/api/") ? [] : {}) });
    if (a.csv !== undefined) return route.fulfill({ status: a.status, contentType: "text/csv; charset=utf-8", headers: { "Content-Disposition": 'attachment; filename="sessions.csv"' }, body: a.csv });
    return route.fulfill({ status: a.status, contentType: "application/json", body: JSON.stringify(a.body) });
  });
  return seen;
}
