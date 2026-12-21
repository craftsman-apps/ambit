// What is special to keys and their history: kinds, notes, filters and the History in words. Pure, so `node --test` runs it.
// The pages are routes/key-detail.tsx (My keys), routes/settings-keys.tsx (All keys) and routes/service-account-detail.tsx.

export type KeyLike = { id: string; name: string; prefix: string; scope: "llm" | "mcp" | "both"; created: string; expires: string; until: string;
  owner?: string; lastUsed: string | null; status: "active" | "stops-soon" | "stopped"; stopsBecause: "inactivity" | "end-date";
  issuedBy?: string; exposed?: string; agent?: string; sourceRanges?: string[]; consoleTest?: string };
export type KeyEventView = { at: string; actor: string; action: string; keyId: string; email: string; detail: string; keyName?: string; keyPrefix?: string };

export const SERVICE_DOMAIN = "@svc.ambit.internal";
export const CONSOLE_ACTOR = "ambit-console";
export const NOT_USED_DAYS = 30; // as the service account page: a key not used for this long is marked
export const scopeWords = { llm: "LLM", mcp: "MCP", both: "LLM and MCP" } as const;

// A key ID is 12 characters of lowercase letters and 2 to 7. Anything else in an address (a key, say) is not an ID and is never echoed.
export const keyIdOf = (v: unknown) => typeof v === "string" && /^[a-z2-7]{12}$/.test(v) ? v : undefined;
// The history state flag that /keys gets when the address held something that is not a key ID, and what the page says then.
export const addressDropped = "addressDropped";
export const addressDroppedText = "The address held something that is not a key ID, so the console removed it. The console never takes a key in an address; open a key from the list.";
// A service account name: lowercase letters, digits and "-".
export const accountNameOf = (v: unknown) => typeof v === "string" && /^[a-z0-9-]{1,60}$/.test(v) ? v : undefined;

export const day = (iso: string) => iso.slice(0, 10);
// "2026-12-04 06:17 UTC": one line, never wraps.
export const dayTime = (iso: string) => `${iso.slice(0, 10)} ${iso.slice(11, 16)} UTC`;

// ---- Keys ---------------------------------------------------------------------------------------------------------

export type KeyKind = "personal" | "agent" | "service account" | "console test";
export const keyKinds: KeyKind[] = ["personal", "agent", "service account", "console test"];
export const keyKind = (k: Pick<KeyLike, "agent" | "owner"> & { consoleTest?: string }): KeyKind => k.consoleTest ? "console test" : k.agent ? "agent" : k.owner?.endsWith(SERVICE_DOMAIN) ? "service account" : "personal";
// The service account name inside the identity (ci-deploy@svc.ambit.internal → ci-deploy); undefined for a person.
export const accountName = (owner?: string) => owner?.endsWith(SERVICE_DOMAIN) ? owner.slice(0, -SERVICE_DOMAIN.length) : undefined;

// Days since the key was last used, or since it was created when it never was; null when the console cannot tell.
export function unusedDays(k: Pick<KeyLike, "lastUsed" | "created" | "status">, lastUsedAvailable: boolean, now: number): number | null {
  if (!lastUsedAvailable || k.status === "stopped") return null;
  const from = Date.parse(k.lastUsed ?? k.created);
  return Number.isNaN(from) ? null : Math.floor((now - from) / 864e5);
}
// The marks a table row and the panel show next to the status.
export function keyNotes(k: KeyLike, lastUsedAvailable: boolean, now: number): string[] {
  const out: string[] = [];
  if (k.status === "stops-soon") out.push(`Stops soon: ${stopsBecause(k)}`);
  const n = unusedDays(k, lastUsedAvailable, now);
  if (n !== null && n >= NOT_USED_DAYS) out.push(`Not used for ${n} days`);
  if (k.exposed) out.push("End date lowered: its issuer was offboarded");
  return out;
}
export const stopsBecause = (k: Pick<KeyLike, "stopsBecause">) => k.stopsBecause === "inactivity" ? "its owner has not signed in" : "its end date comes";

export type KeyFilter = { kind: "" | KeyKind; status: "" | KeyLike["status"]; owner: string; q: string };
export const noFilter: KeyFilter = { kind: "", status: "", owner: "", q: "" };
export const filtering = (f: KeyFilter) => f.kind !== "" || f.status !== "" || f.owner.trim() !== "" || f.q.trim() !== "";
// The key name and the owner match as typed text, in any case. The key itself is never searched: nothing here holds it.
export function filterKeys(keys: KeyLike[], f: KeyFilter): KeyLike[] {
  const q = f.q.trim().toLowerCase(), owner = f.owner.trim().toLowerCase();
  return keys.filter((k) => (!f.kind || keyKind(k) === f.kind) && (!f.status || k.status === f.status)
    && (!owner || (k.owner ?? "").toLowerCase().includes(owner)) && (!q || k.name.toLowerCase().includes(q)));
}
export const countText = (shown: number, total: number) => shown === total ? `${total} ${total === 1 ? "key" : "keys"}` : `${shown} of ${total} keys`;

// ---- Settings, in words -------------------------------------------------------------------------------------------

export type KeySettingsAnswer = { enabled: boolean; inactivityDays: number; maxDays: number;
  serviceAccounts?: { enabled: boolean; maxDays: number; exposureDays: number } };
const days = (n: number) => `${n} ${n === 1 ? "day" : "days"}`;
export const exposureWords = (n: number) => n === 0 ? "The key stops at once" : `The key stops within ${days(n)}`;
export type SettingsGroup = { title: string; rows: [string, string][]; values: string[]; docs: string };
export function settingsGroups(s: KeySettingsAnswer): SettingsGroup[] {
  const out: SettingsGroup[] = [{ title: "Personal keys", docs: "https://ambitproject.dev/docs/api-keys#settings",
    values: ["apiKeys.enabled", "apiKeys.inactivityDays", "apiKeys.maxDays"], rows: [
      ["Status", s.enabled ? "On" : "Off: every key is refused"],
      ["Inactivity limit", `${days(s.inactivityDays)} without a console sign-in`],
      ["Longest end date", days(s.maxDays)]] }];
  if (s.serviceAccounts) {
    const a = s.serviceAccounts;
    out.push({ title: "Service account keys", docs: "https://ambitproject.dev/docs/service-accounts#settings",
      values: ["serviceAccounts.enabled", "serviceAccounts.maxDays", "serviceAccounts.exposureDays"], rows: [
        ["Status", a.enabled ? "On" : "Off: their keys are refused"],
        ["Longest end date", days(a.maxDays)],
        ["After the issuer is offboarded", exposureWords(a.exposureDays)]] });
  }
  return out;
}

// ---- History, in words --------------------------------------------------------------------------------------------

// "k=v k2=v2" as the settings-changed event and the agent events write it.
function pairs(detail: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const m of detail.matchAll(/([A-Za-z.]+)=(\S*)/g)) out[m[1]] = m[2];
  return out;
}
function json(detail: string): Record<string, unknown> | null {
  if (!detail.startsWith("{")) return null;
  try { return JSON.parse(detail) as Record<string, unknown>; } catch { return null; }
}
const onOff = (v: string) => v === "true" ? "on" : "off";
// What each setting is called in the settings-changed detail, and how a value reads.
const settingWords: Record<string, [string, (v: string) => string]> = {
  enabled: ["Personal keys", onOff],
  inactivityDays: ["Inactivity limit", (v) => days(Number(v))],
  maxDays: ["Longest end date", (v) => days(Number(v))],
  "serviceAccounts.enabled": ["Service accounts", onOff],
  "serviceAccounts.maxDays": ["Service account longest end date", (v) => days(Number(v))],
  "serviceAccounts.exposureDays": ["After the issuer is offboarded, the key stops", (v) => v === "0" ? "at once" : `within ${days(Number(v))}`],
};
// "Inactivity limit 30 days → 14 days": only what changed since the older settings-changed event. With no older one
// (the first record) every value is listed.
export function settingsChange(detail: string, older?: string): string {
  const now = pairs(detail), before = older === undefined ? {} : pairs(older);
  const parts: string[] = [];
  for (const [k, v] of Object.entries(now)) {
    const [label, word] = settingWords[k] ?? [k, (x: string) => x];
    if (older === undefined) parts.push(`${label} ${word(v)}`);
    else if (before[k] !== v) parts.push(before[k] === undefined ? `${label} ${word(v)}` : `${label} ${word(before[k])} → ${word(v)}`);
  }
  return parts.join("; ") || "No value changed";
}

const labels: Record<string, string> = { machine: "Computer", request: "Request", from: "Asked from", forwardedFor: "Forwarded for (not verified)" };
// The details of a command-line sign-in and of the key it made are JSON. Name, scope and days say what was asked for.
function cliDetail(o: Record<string, unknown>): string {
  const out: string[] = [];
  if (o.name) out.push(`Key name: ${String(o.name)}`);
  if (o.scope) out.push(`Scope: ${scopeWords[o.scope as keyof typeof scopeWords] ?? String(o.scope)}`);
  if (o.days) out.push(`End date in ${days(Number(o.days))}`);
  for (const k of Object.keys(labels)) if (o[k] !== "" && o[k] != null) out.push(`${labels[k]}: ${String(o[k])}`);
  return out.join("; ");
}

// Plain words for each action. A word with {…} is filled from the detail. Unknown actions (a newer console) show their code.
const actions: Record<string, string> = {
  create: "Key created", revoke: "Key revoked", "revoke-self": "Key revoked by the key itself",
  "offboard-delete": "Key deleted: its owner was offboarded", offboard: "Person offboarded: their keys are limited", reactivate: "Person reactivated",
  "cleanup-delete": "Key deleted", repair: "Key brought up to date", "repair-delete": "Key deleted by a repair: its owner is gone, offboarded or of another kind, or its record could not be read",
  refresh: "Keys refreshed at sign-in", "settings-changed": "Settings changed", exposed: "End date lowered: its issuer was offboarded",
  "sa-create": "Service account created", "sa-delete": "Service account deleted", "sa-delete-key": "Key deleted with its service account",
  "admin-password-changed": "Bootstrap admin password changed", "cli-signin-open": "Command-line sign-in opened", "cli-signin-confirm": "Command-line sign-in confirmed", "cli-signin-deny": "Command-line sign-in denied",
  "agent-create": "Agent created", "agent-update": "Agent changed", "agent-move": "Agent moved to another owner", "agent-delete": "Agent deleted",
  "agent-delete-key": "Agent key deleted with its agent", "agent-repair-delete": "Agent key deleted by a repair",
  "agent-stop": "Agent stopped", "agent-stop-key": "Agent key stopped", "agent-stop-unlisted": "Agent stopped: the stop list is full",
  "agent-stopped": "Agent stop confirmed by the gateways", "agent-stop-not-confirmed": "Agent stop not confirmed by the gateways",
  "agent-start": "Agent started", "agent-orphaned": "Agent has no owner", "agent-orphan-stop": "Agent stopped: it had no owner for too long",
  "oauth-signing-key-rotation": "OAuth signing key rotated", "oauth-client-delete": "OAuth client deleted",
  "person-bound": "Email address bound to an identity provider account", "person-linked": "Another identity provider added for the person",
  "address-held": "Email address held: it arrived with another account", "person-resolved": "Held email address decided by an admin",
  "repair-delete-person": "Key deleted by a repair: it belonged to an earlier person of the address",
};
export const actionCodes = Object.keys(actions);
// The name of an action code in the Action filter (a cleanup deletion has three sentences in the History; the filter has one).
export const actionLabel = (code: string) => code === "cleanup-delete" ? "Key deleted by the console" : actions[code] ?? (code.charAt(0).toUpperCase() + code.slice(1).replace(/-/g, " "));
// Why the console itself (the actor "Ambit (automatic)") did what it did.
const reasons: Record<string, string> = {
  repair: "an interrupted sign-in refresh was completed", "repair-delete": "a key record that cannot be read is removed",
  "settings-changed": "the console started with other Helm values", "agent-stopped": "the gateways confirmed the stop",
  "agent-stop-not-confirmed": "the gateways did not confirm the stop in time", "agent-orphan-stop": "an agent with no owner is stopped after a while",
  "agent-stop-unlisted": "the gateways' stop list has no room", refresh: "a person signed in", "offboard-delete": "the person was offboarded",
  "person-bound": "a person signed in with this address for the first time", "person-linked": "the person signed in at another identity provider",
  "address-held": "the address arrived with another account", "repair-delete-person": "the address belongs to another person now",
};

export type HistoryRow = { key: string; at: string; when: string; code: string; action: string; who: string; reason: string;
  keyId: string; keyName: string; keyPrefix: string; owner: string; detail: string };

// The rows of the History, newest first as the API sends them. keys: the keys that exist now (name and prefix for an
// event written before the events carried them).
export function historyRows(events: KeyEventView[], keys: Pick<KeyLike, "id" | "name" | "prefix">[]): HistoryRow[] {
  const byId = new Map(keys.map((k) => [k.id, k]));
  return events.map((e, i) => {
    const o = json(e.detail), p = o ? {} : pairs(e.detail);
    const k = byId.get(e.keyId);
    let action = actions[e.action] ?? (e.action.charAt(0).toUpperCase() + e.action.slice(1).replace(/-/g, " "));
    let detail = e.detail;
    if (e.action === "create" && o?.via === "cli") action = "Key created from the command line";
    if (e.action === "cleanup-delete") action = p.because === "inactivity" ? "Key deleted: its owner did not sign in" : p.because === "end-date" ? "Key deleted: its end date passed" : "Key deleted: it had stopped";
    if (o) detail = cliDetail(o);
    else if (e.action === "settings-changed") {
      const older = events.slice(i + 1).find((x) => x.action === "settings-changed");
      detail = settingsChange(e.detail, older?.detail);
    } else if (e.action === "cleanup-delete") detail = "";
    else if (e.action === "refresh") detail = p.keys ? `${p.keys} ${p.keys === "1" ? "key" : "keys"} got the owner's new groups` : "";
    else if (e.action === "exposed") detail = `Issued by ${p.issuedBy ?? "an admin"}; it now stops on ${(p.stops ?? "").slice(0, 10)}`;
    else if (e.action === "sa-create") detail = p.group ? `Group ${p.group}` : "";
    else if (e.action === "repair-delete") detail = "";
    else if (e.action.startsWith("agent-")) detail = agentDetail(e.detail);
    else if (e.action === "oauth-client-delete") detail = p.client ? `Client ${p.client}` : "";
    const auto = e.actor === CONSOLE_ACTOR;
    const reason = auto ? (e.action === "cleanup-delete" ? (p.because === "inactivity" ? "the owner has not signed in within the inactivity limit" : p.because === "end-date" ? "the key's end date passed" : "the key had stopped") : reasons[e.action] ?? "") : "";
    return { key: `${e.at}/${i}`, at: e.at, when: dayTime(e.at), code: e.action, action, who: auto ? "Ambit (automatic)" : e.actor, reason,
      keyId: e.keyId, keyName: k?.name ?? e.keyName ?? "", keyPrefix: k?.prefix ?? e.keyPrefix ?? "",
      owner: e.email || (e.action.startsWith("cli-signin") ? e.actor : ""), detail };
  });
}
// "agent=grok-bot changed=scope,ranges" → "Agent grok-bot; changed: scope, ranges"; free text after the pairs is kept.
function agentDetail(detail: string): string {
  const p = pairs(detail);
  const rest = detail.replace(/([A-Za-z.]+)=(\S*)\s*/g, "").trim();
  return [p.agent && `Agent ${p.agent}`, p.changed && `changed: ${p.changed.split(",").join(", ")}`, p.from && `from ${p.from}`, rest].filter(Boolean).join("; ");
}

export type HistoryFilter = { action: string; owner: string };
export const noHistoryFilter: HistoryFilter = { action: "", owner: "" };
export function filterHistory(rows: HistoryRow[], f: HistoryFilter): HistoryRow[] {
  const owner = f.owner.trim().toLowerCase();
  return rows.filter((r) => (!f.action || r.code === f.action) && (!owner || r.owner.toLowerCase().includes(owner)));
}
export const pageSize = 50;
export const pageOf = <T,>(rows: T[], page: number) => rows.slice(page * pageSize, (page + 1) * pageSize);
export const pageCount = (n: number) => Math.max(1, Math.ceil(n / pageSize));

// The events of one key: its own, and the command-line sign-in events of the request that made it (they have no key ID,
// they carry the request ID, as the key's create event does).
export function eventsOfKey(events: KeyEventView[], id: string): KeyEventView[] {
  const created = events.find((e) => e.keyId === id && e.action === "create");
  const request = created ? json(created.detail)?.request : undefined;
  return events.filter((e) => e.keyId === id || (request !== undefined && e.action.startsWith("cli-signin") && json(e.detail)?.request === request));
}
