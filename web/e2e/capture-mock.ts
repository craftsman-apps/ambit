// Made-up answers of the capture API (GET /api/capture, windows, reach, POST content, download, password) for the capture specs. Every name is
// invented (people at corp.example) and the text is invented. Register it after mockSessions (sessions-mock.ts): the route added last answers first,
// and a path this mock does not know goes on to the earlier mock. Nothing here reaches a console.
import type { Page, Route } from "@playwright/test";
import { world } from "./sessions-mock.ts";

export const HOSTILE_TEXT = [
  "Please summarise: <script>window.__xss=1</script> and <img src=x onerror=window.__xss=1>",
  "=cmd|' /C calc'!A0",
  "[click here](javascript:window.__xss=1) **bold** # heading",
  "write to <EMAIL_ADDRESS> about card <CREDIT_CARD>",
].join("\n");

const T0 = Date.UTC(2026, 11, 7, 9, 0, 0);
const iso = (ms: number) => new Date(ms).toISOString().replace(/\.\d{3}Z$/, "Z");
const day = 86_400_000;

export const win = (o: Record<string, unknown> & { name: string }) => ({
  state: "Active", stateWhy: "Capturing until 2026-12-09T09:00:00Z.", scope: { agents: ["release-bot"] }, scopeKind: "agents", start: iso(T0), end: iso(T0 + 2 * day), retentionHours: 168,
  reason: "Case 4411: data sent to an unknown MCP server", startedBy: "sec.lead-1@corp.example", startedAt: iso(T0 - 8 * 60_000), calls: 412, bytes: 19_300_000, people: 1, views: 3, downloads: 1,
  contentUntil: iso(T0 + 9 * day), canStop: true, ...o });
export const ACTIVE = win({ name: "cw-4411" });
export const DELETED = win({ name: "cw-4398", state: "Deleted", stateWhy: "Deleted: the key is destroyed and the rows are gone.", scope: { groups: ["contractors"] }, scopeKind: "groups",
  start: iso(T0 - 10 * day), end: iso(T0 - 9 * day), reason: "Case 4398: contractor export", startedBy: "ops.admin-4@corp.example", startedAt: iso(T0 - 10 * day - 600_000), calls: 88, bytes: 2_100_000, people: 4, views: 2, downloads: 2,
  contentUntil: iso(T0 - 2 * day), canStop: false, keysDestroyedAt: iso(T0 - 2 * day), rowsAfterDeletion: 0 });
export const STOPPED = win({ name: "cw-4402", state: "Stopped", stateWhy: "Stopped by ops.admin-4@corp.example at 2026-12-07T08:00:00Z: enough was seen.", scope: { people: ["dev.042@corp.example"] }, scopeKind: "people",
  calls: 20, bytes: 400_000, views: 0, downloads: 0, canStop: false, stoppedBy: "ops.admin-4@corp.example", stoppedAt: iso(T0 - 3_600_000) });

// An Active window that the controller cannot put into the gateway's filter: the console answers capturing=false with the reason, and the
// state text it writes.
export const NOT_APPLIED_WHY = "The window is not in the gateway's filter: 12 windows are active and the filter can hold 10.";
export const NOT_APPLIED = win({ name: "cw-4420", scope: { models: ["gpt-mini"] }, scopeKind: "models", capturing: false, notCapturingWhy: NOT_APPLIED_WHY,
  stateWhy: `Not capturing: ${NOT_APPLIED_WHY} This window stores no content until it is in the gateway's filter.`, reason: "Case 4420: model review", calls: 0, bytes: 0, people: 0, views: 0, downloads: 0 });
export const APPLIED = win({ name: "cw-4411", capturing: true });

export type CaptureMock = {
  windows?: object[]; enabled?: boolean; fresh?: boolean; bootstrap?: boolean; hourItems?: number; maxItemKB?: number; erased?: { value: string; at: string; by: string }[];
  contentStatus?: number; contentCode?: string; contentText?: string; downloadStatus?: number; downloadCode?: string; startStatus?: number; startCode?: string; startError?: string;
  stopFails?: boolean; reachAvailable?: boolean; delayMs?: number;
};
export type CaptureSeen = { calls: string[]; started: any[]; stopped: string[]; contentCases: string[]; downloads: any[]; contentUrls: string[]; passwords: number; reaches: any[]; windows: any[] };

const json = (route: Route, status: number, body: unknown, headers: Record<string, string> = {}) => route.fulfill({ status, contentType: "application/json", headers, body: JSON.stringify(body) });

export function overview(c: CaptureMock, windows: any[]) {
  const active = windows.filter((w) => w.state === "Active");
  const on = active.filter((w) => w.capturing !== false).length;
  return {
    enabled: c.enabled !== false,
    settings: { retentionHours: 168, maxRetentionHours: 720, maxWindowHours: 168, maxActiveWindows: 3, maxItemKB: c.maxItemKB ?? 256, hourItems: 200, grantMinutes: 15, freshSeconds: 300, fileSteps: 2000, fileMB: 64 },
    status: c.enabled === false ? "Content capture is off." : on > 0 ? `${on} window${on === 1 ? "" : "s"} on · the next one ends in 1 day 22 h` : active.length > 0 ? "Off. No content is stored: no active window is in the gateway's filter." : "No window is on. No content is stored.",
    active: active.length,
    access: { bootstrap: !!c.bootstrap, fresh: c.fresh !== false, ...(c.fresh === false ? { freshCode: c.bootstrap ? "password-step" : "fresh-sign-in" } : { freshUntil: iso(Date.now() + 240_000) }), itemsLeft: c.hourItems ?? 200 },
    windows, erased: (c.erased ?? []).map((e) => ({ at: e.at, by: e.by })),
  };
}

// The steps of the Sessions mock with the capture fields: two tool calls of release-bot have content in window cw-4411.
export function capturedWorld() {
  let n = 0;
  return world({}).map((s) => {
    if (s.actor === "release-bot" && s.kind === "mcp" && s.server === "github" && s.tool === "search_code" && n < 2) { n++; return { ...s, captured: true, captureWindow: "cw-4411", spanId: `aaaa00000000000${n}` }; }
    if (s.actor === "release-bot" && s.kind === "mcp" && s.tool === "get_file" && n === 2) { n++; return { ...s, captured: true, captureWindow: "cw-4411", spanId: "aaaa000000000003" }; }
    return s;
  });
}

export async function mockCapture(page: Page, c: CaptureMock = {}): Promise<CaptureSeen> {
  const seen: CaptureSeen = { calls: [], started: [], stopped: [], contentCases: [], downloads: [], contentUrls: [], passwords: 0, reaches: [], windows: [] };
  const windows: any[] = seen.windows;
  windows.push(...(c.windows ?? [ACTIVE, DELETED]).map((w) => ({ ...w })));
  let fresh = c.fresh !== false;
  let views = 0;
  await page.route(/\/api\/capture/, async (route) => {
    const req = route.request();
    const u = new URL(req.url());
    const p = u.pathname, m = req.method();
    seen.calls.push(`${m} ${p}${u.search}`);
    if (c.delayMs) await new Promise((r) => setTimeout(r, c.delayMs));
    if (p === "/api/capture" && m === "GET") return json(route, 200, overview({ ...c, fresh }, windows));
    if (p === "/api/capture/reach" && m === "POST") {
      const body = req.postDataJSON();
      seen.reaches.push(body);
      const people: string[] = body.people ?? [];
      const erased = (c.erased ?? []).filter((e) => people.includes(e.value));
      if (c.reachAvailable === false) return json(route, 200, { available: false, days: 7, erased });
      const kind = Object.keys(body)[0];
      return json(route, 200, kind === "servers" ? { available: true, days: 7, people: 37, calls: 9120, erased } : { available: true, days: 7, people: 1, calls: 412, erased });
    }
    if (p === "/api/capture/password" && m === "POST") {
      seen.passwords++;
      if (req.postDataJSON().password !== "right-password") return json(route, 403, { error: "The password is not right.", code: "wrong-password" });
      fresh = true;
      return json(route, 200, { ok: true, freshUntil: iso(Date.now() + 300_000) });
    }
    if (p === "/api/capture/windows" && m === "POST") {
      const body = req.postDataJSON();
      seen.started.push(body);
      if (!fresh) return json(route, 403, { error: c.bootstrap ? "Type the password again." : "Sign in again.", code: c.bootstrap ? "password-step" : "fresh-sign-in", stepUp: "/auth/login?stepup=1" });
      if (c.startStatus) return json(route, c.startStatus, { error: c.startError ?? "The window could not be started.", code: c.startCode ?? "input" });
      const w = win({ name: "cw-new0000001", scope: body.scope, scopeKind: Object.keys(body.scope)[0], end: body.end, retentionHours: body.retentionHours, reason: body.reason, calls: 0, bytes: 0, people: 0, views: 0, downloads: 0, startedBy: "user10@example.com", startedAt: iso(Date.now()), start: iso(Date.now()) });
      windows.unshift(w);
      return json(route, 201, w);
    }
    let r = p.match(/^\/api\/capture\/windows\/([^/]+)$/);
    if (r && m === "GET") {
      const w = windows.find((x) => x.name === r![1]);
      return w ? json(route, 200, w) : json(route, 404, { error: "There is no capture window with this name.", code: "not-found" });
    }
    r = p.match(/^\/api\/capture\/windows\/([^/]+)\/stop$/);
    if (r && m === "POST") {
      seen.stopped.push(r[1]);
      if (c.stopFails) return json(route, 502, { error: "The window could not be stopped. Try again.", code: "unavailable" });
      const w = windows.find((x) => x.name === r![1]);
      if (w) Object.assign(w, { state: "Stopped", canStop: false, stateWhy: "Stopped by user10@example.com just now.", stoppedBy: "user10@example.com", stoppedAt: iso(Date.now()) });
      return json(route, 200, { window: w, recorded: true });
    }
    r = p.match(/^\/api\/capture\/windows\/([^/]+)\/steps\/([^/]+)\/content$/);
    if (r && m !== "POST") return json(route, 405, { error: "Content is read with POST. Send the case reference in the body, not in the URL." }, { Allow: "POST" });
    if (r) {
      const body = route.request().postDataJSON() ?? {};
      seen.contentUrls.push(u.pathname + u.search); // the case reference is in the body, never in the URL
      seen.contentCases.push(body.case ?? "");
      if (c.contentStatus) return json(route, c.contentStatus, { error: c.contentStatus === 429 ? "You have read 200 steps in the last hour." : "Reading content needs a sign-in of the last 5 minutes.", code: c.contentCode ?? "fresh-sign-in", stepUp: "/auth/login?stepup=1" }, c.contentStatus === 429 ? { "Retry-After": "60" } : {});
      views++;
      return json(route, 200, { window: r[1], step: { step: r[2], parts: [
        { part: "arguments", text: c.contentText ?? HOSTILE_TEXT, plain_bytes: 300, cut: false, masked_places: 2 },
        { part: "result", text: "Found 3 matches in shop/api:\nsrc/refunds/notify.go:41  // contact <EMAIL_ADDRESS> on failure", plain_bytes: 90, cut: false, masked_places: 1 },
      ] }, viewedBy: "user10@example.com", viewedAt: iso(Date.now()), case: body.case, recorded: true,
      earlier: views > 1 ? [{ by: "user10@example.com", at: iso(Date.now() - 60_000) }] : [{ by: "sec.lead-1@corp.example", at: iso(T0 + 3_600_000) }], itemsLeft: 199 - views, grantUntil: iso(Date.now() + 900_000) });
    }
    r = p.match(/^\/api\/capture\/windows\/([^/]+)\/download$/);
    if (r && m !== "POST") return json(route, 405, { error: "Content is read with POST. Send the case reference in the body, not in the URL." }, { Allow: "POST" });
    if (r) {
      const body = route.request().postDataJSON() ?? {};
      seen.contentUrls.push(u.pathname + u.search);
      seen.downloads.push(body);
      if (c.downloadStatus) return json(route, c.downloadStatus, { error: c.downloadStatus === 413 ? "This selection has 2,001 steps. A file holds at most 2,000." : "Reading content needs a sign-in of the last 5 minutes.", code: c.downloadCode ?? "fresh-sign-in" });
      const name = `ambit-capture-${r[1]}-${body.session ? "3f9c2a71" : "all"}.jsonl.gz`;
      return route.fulfill({ status: 200, contentType: "application/gzip", headers: { "Content-Disposition": `attachment; filename="${name}"` }, body: "not a real gzip file: a mock" });
    }
    return route.fallback();
  });
  return seen;
}
