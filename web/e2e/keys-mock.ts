// Mocked answers for the key pages (My keys, All keys, Service accounts): see detail-mock.ts for how these specs run.
// The state lives in the setup call: a DELETE removes the key or the account, so the next read shows it.
import { type Page, type Route } from "@playwright/test";
import { setup, type Setup } from "./detail-mock";

const ago = (days: number, hour = 9) => new Date(Date.UTC(2026, 11, 5 - days, hour, 0, 0)).toISOString().replace(".000", "");
const ahead = (days: number) => ago(-days);

export const urls = { llm: "http://llm.localtest.me:8080", mcp: "http://mcp.localtest.me:8080/mcp" };
export const key = (o: Record<string, unknown> & { id: string; name: string }) => ({
  prefix: "ambit_" + o.id.slice(0, 4), scope: "both", created: ago(30), expires: ahead(60), until: ahead(60), lastUsed: ago(1), status: "active", stopsBecause: "end-date", ...o });

export const ids = { laptop: "aaaaaaaaaaaa", gha: "bbbbbbbbbbbb", grok: "cccccccccccc", cli: "dddddddddddd", stopped: "eeeeeeeeeeee", old: "ffffffffffff", mine: "gggggggggggg", mineSoon: "hhhhhhhhhhhh", mineAgent: "iiiiiiiiiiii" };
export const allKeys = () => [
  key({ id: ids.laptop, name: "Ana's laptop", owner: "ana@example.com", scope: "llm" }),
  key({ id: ids.gha, name: "gha-2026-12", owner: "ci-deploy@svc.ambit.internal", issuedBy: "user10@example.com", lastUsed: ago(40), expires: ahead(20), until: ahead(20) }),
  key({ id: ids.grok, name: "grok key", owner: "bob@example.com", scope: "mcp", agent: "grok-bot", sourceRanges: ["203.0.113.0/24"] }),
  key({ id: ids.cli, name: "cli key", owner: "user10@example.com", status: "stops-soon", stopsBecause: "inactivity", until: ahead(3) }),
  key({ id: ids.stopped, name: "stopped one", owner: "carol@example.com", status: "stopped", stopsBecause: "inactivity", until: ago(1), lastUsed: null }),
  key({ id: ids.old, name: "never used", owner: "dan@example.com", created: ago(45), lastUsed: null }),
];
// user01's own keys (My keys as a viewer).
export const myKeys = () => [
  key({ id: ids.mine, name: "work laptop", prefix: "ambit_Wk7q", scope: "both" }),
  key({ id: ids.mineSoon, name: "old script", prefix: "ambit_Os3x", scope: "llm", status: "stops-soon", stopsBecause: "inactivity", until: ahead(4), lastUsed: ago(33) }),
  key({ id: ids.mineAgent, name: "agent key", prefix: "ambit_Ag9z", scope: "mcp", agent: "grok-bot" }),
];

const cliDetail = { via: "cli", machine: "dev-box", name: "cli key", scope: "both", days: 90, request: "req-abc", from: "10.0.0.7", forwardedFor: "203.0.113.5" };
const settingsLine = (inactivity: number, exposure: number) => `enabled=true inactivityDays=${inactivity} maxDays=365 serviceAccounts.enabled=true serviceAccounts.maxDays=90 serviceAccounts.exposureDays=${exposure}`;
const ev = (at: string, o: Record<string, unknown>) => ({ at, actor: "user10@example.com", action: "create", keyId: "", email: "", detail: "", ...o });
export const events = () => [
  ev(ago(0, 8), { action: "cleanup-delete", actor: "ambit-console", keyId: "zzzzzzzzzzzz", email: "erin@example.com", detail: "because=inactivity", keyName: "erin's key", keyPrefix: "ambit_Er1n" }),
  ev(ago(1, 7), { action: "revoke", keyId: ids.laptop, email: "ana@example.com", actor: "user10@example.com" }),
  ev(ago(2, 6), { action: "settings-changed", actor: "ambit-console", detail: settingsLine(14, 7) }),
  ev(ago(2, 5), { action: "cli-signin-confirm", keyId: "", detail: JSON.stringify(cliDetail) }),
  ev(ago(2, 4), { action: "create", keyId: ids.cli, email: "user10@example.com", detail: JSON.stringify(cliDetail) }),
  ev(ago(2, 3), { action: "cli-signin-open", keyId: "", detail: JSON.stringify(cliDetail) }),
  ev(ago(3, 9), { action: "create", keyId: ids.laptop, email: "ana@example.com", actor: "ana@example.com" }),
  ev(ago(4, 9), { action: "sa-create", email: "ci-deploy@svc.ambit.internal", detail: "group=eng-ci" }),
  ev(ago(4, 8), { action: "create", keyId: ids.gha, email: "ci-deploy@svc.ambit.internal" }),
  ev(ago(9, 9), { action: "settings-changed", actor: "ambit-console", detail: settingsLine(30, 7) }),
];

export const account = (o: Record<string, unknown> & { name: string }) => ({
  displayName: "", identity: o.name + "@svc.ambit.internal", group: "eng-ci", groupSeen: "", description: "", created: ago(20), createdBy: "user10@example.com", keys: [], warnings: [], ...o });
export const accounts = () => [
  account({ name: "ci-deploy", displayName: "CI deploy (production)", description: "GitHub Actions, repository web, release job", groupSeen: ago(2).slice(0, 10), keys: [allKeys()[1]],
    warnings: [`Key "gha-2026-12" not used for 40 days.`] }),
  account({ name: "nightly-eval", group: "ml", groupSeen: ago(61).slice(0, 10), keys: [], warnings: [`Group "ml" was last seen at a sign-in on ${ago(61).slice(0, 10)} (61 days ago). If it was deleted in the identity provider, no person has it any more; check that the account still needs it. The account keeps its keys, and rules that name the group still apply to it.`] }),
  account({ name: "two-keys", displayName: "Two keys", groupSeen: null, keys: [key({ id: "jjjjjjjjjjjj", name: "k1", owner: "two-keys@svc.ambit.internal", issuedBy: "user10@example.com" }), key({ id: "kkkkkkkkkkkk", name: "k2", owner: "two-keys@svc.ambit.internal", issuedBy: "user10@example.com" })] }),
];

export type KeysSetup = Setup & { myKeys?: object[]; allKeys?: object[]; events?: object[]; accounts?: object[]; keysEnabled?: boolean; settings?: object };

export async function keysSetup(page: Page, o: KeysSetup = {}) {
  await page.clock.setFixedTime(new Date("2026-12-05T12:00:00Z")); // "Not used for N days" counts from this day
  await setup(page, o);
  const role = o.role ?? "admin";
  const admin = role === "admin";
  const state = { mine: o.myKeys ?? myKeys(), all: o.allKeys ?? allKeys(), accounts: o.accounts ?? accounts(), events: o.events ?? events() };
  const json = (route: Route, body: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  const denied = (route: Route) => json(route, { error: "only admins can see this" }, 403);
  const settings = { enabled: o.keysEnabled ?? true, inactivityDays: 14, maxDays: 365, lastUsedAvailable: true, ...(o.settings ?? {}) };
  await page.route("**/api/**", async (route) => {
    const req = route.request();
    const p = new URL(req.url()).pathname;
    const m = req.method();
    if (m === "GET" && p === "/api/me/access") return json(route, { groups: ["eng"], models: ["gpt", "z-ai-glm-5-3"], servers: [] });
    if (m === "GET" && p === "/api/keys") return json(route, { settings, keys: state.mine, urls });
    if (m === "GET" && p === "/api/admin/keys") return admin ? json(route, { settings: { ...settings, serviceAccounts: { enabled: true, maxDays: 90, exposureDays: 7 } }, keys: state.all }) : denied(route);
    if (m === "GET" && p === "/api/admin/key-events") return admin ? json(route, { events: state.events }) : denied(route);
    if (m === "GET" && p === "/api/admin/service-accounts") return admin ? json(route, { settings: { enabled: true, maxDays: 90, exposureDays: 7, lastUsedAvailable: true }, accounts: state.accounts, urls }) : denied(route);
    const del = p.match(/^\/api\/(admin\/)?keys\/([a-z2-7]{12})$/);
    if (m === "DELETE" && del) {
      o.seen?.push({ method: m, path: p });
      state.mine = state.mine.filter((k) => (k as { id: string }).id !== del[2]);
      state.all = state.all.filter((k) => (k as { id: string }).id !== del[2]);
      return route.fulfill({ status: 204 });
    }
    const acct = p.match(/^\/api\/admin\/service-accounts\/([a-z0-9-]+)$/);
    if (m === "DELETE" && acct) {
      o.seen?.push({ method: m, path: p });
      state.accounts = state.accounts.filter((a) => (a as { name: string }).name !== acct[1]);
      return route.fulfill({ status: 204 });
    }
    return route.fallback();
  });
  return state;
}
