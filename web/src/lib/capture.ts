// Content capture (0.8.0, P6b). Types of the capture API (docs/guides/content-capture.md) and the pure rules of the pages: the words of the
// start form, what is wrong with a form, the way to sign in again, and how a stored text is shown. Relative imports end in .ts because
// `node --test` cannot resolve the @/ alias.

// ---- The answers of the API ----

export type ScopeKind = "people" | "groups" | "agents" | "servers" | "models";
export type Scope = Partial<Record<ScopeKind, string[]>>;
export type ErasedNote = { value: string; at?: string; by?: string };
export type WindowState = "Active" | "Ended" | "Stopped" | "Deleted";
export type WindowView = {
  name: string; state: WindowState | string; stateWhy: string; scope: Scope; scopeKind: ScopeKind | string; start: string; end: string; retentionHours: number;
  reason: string; startedBy: string; startedAt: string; stoppedBy?: string; stoppedAt?: string; calls: number; bytes: number; people: number;
  views: number; downloads: number; contentUntil: string; keysDestroyedAt?: string; rowsAfterDeletion?: number; canStop: boolean; erased?: ErasedNote[];
  // Set only for an Active window inside its time: false when the controller has not put the window into the gateway's filter (notCapturingWhy says why).
  capturing?: boolean; notCapturingWhy?: string;
};
export type CaptureLimits = {
  retentionHours: number; maxRetentionHours: number; maxWindowHours: number; maxActiveWindows: number; maxItemKB: number; hourItems: number;
  grantMinutes: number; freshSeconds: number; fileSteps: number; fileMB: number;
};
export type CaptureProof = { bootstrap: boolean; fresh: boolean; freshCode?: string; freshUntil?: string; grantUntil?: string; itemsLeft: number };
export type CaptureOverview = {
  enabled: boolean; settings: CaptureLimits; status: string; active: number; access: CaptureProof; windows: WindowView[]; erased: { at?: string; by?: string; unfinished?: boolean }[];
};
export type Reach = { available: boolean; days: number; people?: number; calls?: number; erased: ErasedNote[] };
export type ContentPart = { part: string; text: string; plain_bytes: number; cut: boolean; masked_places: number; note?: string };
export type ContentStep = { step: string; parts: ContentPart[]; reason?: string };
export type ContentView = {
  window: string; step: ContentStep; viewedBy: string; viewedAt: string; case: string; recorded: boolean; earlier: { by: string; at: string }[];
  itemsLeft: number; grantUntil: string;
};

// ---- The words of the start form (P0, 2026-12-08). Each sentence is on the page and a test checks it. ----

export const FORM_SENTENCES = {
  agents: "A person scope and a group scope also capture the calls of the person's agents.",
  model: "A model scope matches the model that served the call, after a fallback: to capture everything sent to a model, list it and the models it falls back to.",
  time: "The window is from the start up to, but not including, the end. A call counts by its start time: a call that starts before the end is captured even if it ends after it.",
  result: "A tool result over 2 MiB is never captured: the gateway refuses it.",
  masking: "Masking finds patterns: emails, card numbers, national ID numbers, keys. Names, code and business text can stay readable.",
  alone: "The window starts at once. No second person approves it. The start, each stop, each view and each download are recorded with your name. The captured person is not told.",
} as const;
// The size at which an item is cut is capture.maxItemBytes of the install: the console says it in KB (maxItemKB), and the sentence is built from it.
export const cutSentence = (maxItemKB: number) => `An item over ${maxItemKB} KB is cut, and the text says where.`;
export const formSentenceList = (maxItemKB: number): string[] => [FORM_SENTENCES.agents, FORM_SENTENCES.model, FORM_SENTENCES.time, cutSentence(maxItemKB), FORM_SENTENCES.result];

export const SCOPE_KINDS: [ScopeKind, string, string][] = [
  ["people", "Person", "People (1 to 20), by email"], ["groups", "Group", "Groups (1 to 20)"], ["agents", "Agent", "Agents (1 to 20)"],
  ["servers", "Server", "MCP servers (1 to 20)"], ["models", "Model", "Models (1 to 20), by the model name"],
];
export const kindWord = (k: string) => SCOPE_KINDS.find(([v]) => v === k)?.[1] ?? k;
export const MAX_VALUES = 20;
export const MAX_REASON = 200;
export const HOUR = 3_600_000;

// Erasure (FX8c, owner decision D6 B): the approved sentence shown in the erasure dialog and in the docs.
export const ERASURE_TEXT = "Ambit keeps a one-way hash of this person's identity provider account IDs, so that it can tell when this email address later arrives with another account. Ambit cannot read the account ID from the hash.";

export const stateWords: Record<string, string> = { Active: "Active", Ended: "Ended", Stopped: "Stopped", Deleted: "Deleted" };
export const stateTone = (s: string): "ok" | undefined => (s === "Active" ? "ok" : undefined);
// An Active window that the controller cannot apply: it records nothing, so the page must not show it as on.
export const notCapturing = (w: Pick<WindowView, "state" | "capturing">): boolean => w.state === "Active" && w.capturing === false;

// ---- The start form ----

export type StartForm = { kind: ScopeKind; values: string; end: string; keepHours: string; reason: string };
export type StartBody = { scope: Scope; end: string; retentionHours: number; reason: string };

// The values of a scope: separated by commas or lines, trimmed, without blanks and repeats. A person is an email, so its case does not count.
export function parseValues(text: string, kind: ScopeKind = "groups"): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of text.split(/[\n,;]+/)) {
    let v = raw.trim();
    if (kind === "people") v = v.toLowerCase();
    if (v && !seen.has(v)) { seen.add(v); out.push(v); }
  }
  return out;
}

// The time of the form field type="datetime-local" is local time. The API takes UTC, and the page says UTC, so the field holds UTC text: "2026-12-08 18:00".
export function parseUTC(text: string): number | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2})$/.exec(text.trim());
  if (!m) return null;
  const t = Date.UTC(+m[1], +m[2] - 1, +m[3], +m[4], +m[5]);
  const d = new Date(t);
  // 2026-02-31 must not become March 3
  return d.getUTCFullYear() === +m[1] && d.getUTCMonth() === +m[2] - 1 && d.getUTCDate() === +m[3] && d.getUTCHours() === +m[4] ? t : null;
}
export const utcText = (t: number) => new Date(t).toISOString().slice(0, 16).replace("T", " ");
export const iso = (t: number) => new Date(t).toISOString().replace(/\.\d{3}Z$/, "Z");

export type Problem = { field: string; label: string; message: string; missing?: boolean }; // missing: nothing was typed yet, so the mistake shows after a blur or a press

// What is wrong with the form, in words. The server checks the same rules again; this is for the person's first look.
export function startProblems(f: StartForm, limits: CaptureLimits, now: number): Problem[] {
  const out: Problem[] = [];
  const values = parseValues(f.values, f.kind);
  if (values.length === 0) out.push({ field: "values", label: kindWord(f.kind).toLowerCase(), message: `Give 1 to ${MAX_VALUES} values.`, missing: true });
  else if (values.length > MAX_VALUES) out.push({ field: "values", label: kindWord(f.kind).toLowerCase(), message: `At most ${MAX_VALUES} values. You gave ${values.length}.` });
  else if (f.kind === "people" && values.some((v) => !/^[^\s@]+@[^\s@]+$/.test(v))) out.push({ field: "values", label: "people", message: "A person is an email address." });
  const end = parseUTC(f.end);
  if (!f.end.trim()) out.push({ field: "end", label: "end", message: "Give the end time (UTC), like 2026-12-08 18:00.", missing: true });
  else if (end === null) out.push({ field: "end", label: "end", message: "The end time is like 2026-12-08 18:00 (UTC)." });
  else if (end <= now) out.push({ field: "end", label: "end", message: "The end is already past. It must be later than now." });
  else if (end - now > limits.maxWindowHours * HOUR) out.push({ field: "end", label: "end", message: `A window is at most ${hoursWords(limits.maxWindowHours)} long. Choose an earlier end.` });
  const keep = Number(f.keepHours);
  if (f.keepHours.trim() === "" || !Number.isFinite(keep) || keep <= 0) out.push({ field: "keep", label: "keep", message: "Give the hours to keep the content.", missing: true });
  else if (keep > limits.maxRetentionHours) out.push({ field: "keep", label: "keep", message: `The content is kept at most ${hoursWords(limits.maxRetentionHours)}.` });
  const reason = f.reason.trim();
  if (!reason) out.push({ field: "reason", label: "reason", message: "Give the reason or the case number.", missing: true });
  else if (reason.length > MAX_REASON) out.push({ field: "reason", label: "reason", message: `The reason is at most ${MAX_REASON} characters. It has ${reason.length}.` });
  else if (/[\r\n]/.test(f.reason.trim())) out.push({ field: "reason", label: "reason", message: "The reason is on one line." });
  return out;
}

export function startBody(f: StartForm): StartBody {
  return { scope: { [f.kind]: parseValues(f.values, f.kind) }, end: iso(parseUTC(f.end) ?? 0), retentionHours: Number(f.keepHours), reason: f.reason.trim() };
}

export function hoursWords(h: number): string {
  if (h >= 48 && h % 24 === 0) return `${h / 24} days`;
  if (h === 24) return "24 hours";
  return `${h} hour${h === 1 ? "" : "s"}`;
}

export function scopeWords(s: Scope): string {
  for (const [k] of SCOPE_KINDS) {
    const v = s[k];
    if (v && v.length > 0) return `${kindWord(k)} ${v.join(", ")}`;
  }
  return "No scope";
}

// ---- The way to sign in again ----

// The console sends a person who needs a fresh sign-in to its own step-up address (the server also names it in the 403 answer). The return
// address is a path of this console, never a full address.
export function stepUpHref(path: string): string {
  const back = path.startsWith("/") && !path.startsWith("//") && !path.includes("\\") ? path : "/settings/capture";
  return `/auth/login?stepup=1&return=${encodeURIComponent(back)}`;
}

export class CaptureError extends Error {
  status: number; code: string; stepUp: string; retryAfter: number;
  constructor(message: string, status: number, code = "", stepUp = "", retryAfter = 0) { super(message); this.status = status; this.code = code; this.stepUp = stepUp; this.retryAfter = retryAfter; }
  get needsSignIn() { return this.status === 403 && this.code === "fresh-sign-in"; }
  get needsPassword() { return this.status === 403 && this.code === "password-step"; }
}

// ---- A stored text ----

export const partTitle: Record<string, string> = {
  "prompt-message": "Prompt message (new in this call)", answer: "Answer", "tool-calls": "Tool calls the model asked for", arguments: "Tool arguments (masked before storage)", result: "Tool result (masked before storage)",
};
export const partWords = (p: string) => partTitle[p] ?? p;
export const noteWords: Record<string, string> = {
  reference: "The same text as an earlier step of this window. It is shown there.", "masking failed": "The masking failed, so the text was not stored.", "no key": "The window had no key, so the text was not stored.",
};

// Text with a mask like <EMAIL_ADDRESS> is shown as it is, as plain text. This splits it only to mark the masks: every piece is shown as a text node.
export function splitMasks(text: string): { text: string; mask: boolean }[] {
  const out: { text: string; mask: boolean }[] = [];
  const re = /<[A-Z][A-Z0-9_]{1,40}>/g;
  let last = 0;
  for (let m = re.exec(text); m; m = re.exec(text)) {
    if (m.index > last) out.push({ text: text.slice(last, m.index), mask: false });
    out.push({ text: m[0], mask: true });
    last = m.index + m[0].length;
  }
  if (last < text.length) out.push({ text: text.slice(last), mask: false });
  return out;
}

// The words of a refusal of a view or a download, from the code of the answer.
export function contentErrorWords(e: CaptureError): string {
  switch (e.code) {
    case "fresh-sign-in": return "Reading content needs a sign-in of the last 5 minutes. Sign in again to go on.";
    case "password-step": return "Reading content needs the password again (the last 5 minutes). Type it to go on.";
    case "bulk-limit": return `${e.message} The limit protects against copying content in bulk. Sign in again to start a new count, or read fewer steps.`;
    case "too-large": return `${e.message} Download one session at a time, or one shorter part of it.`;
    case "gone": return "The content of this window was deleted.";
    case "record-failed": return "Nothing was shown: the record of this view could not be written. Try again in a minute.";
    case "unavailable": return "Nothing was shown: the capture store did not answer. Try again in a minute.";
  }
  return e.message;
}

export const fileNameOf = (window: string, session?: string) => `ambit-capture-${window}-${session ? "<session>" : "all"}.jsonl.gz`;

// The time of the API in the page's words: 2026-12-08 18:00 UTC.
export function when(t?: string): string {
  if (!t) return "";
  const m = /^(\d{4}-\d{2}-\d{2})T(\d{2}:\d{2})/.exec(t);
  return m ? `${m[1]} ${m[2]} UTC` : t;
}
export function dateOf(t?: string): string { return t ? t.slice(0, 10) : ""; }

// How much of a window's time is used, 0 to 1.
export function timeUsed(w: Pick<WindowView, "start" | "end" | "state">, now: number): number {
  const s = Date.parse(w.start), e = Date.parse(w.end);
  if (!(e > s)) return 0;
  return Math.min(1, Math.max(0, (now - s) / (e - s)));
}

// Time left in words: "1 day 22 h", "35 min".
export function left(ms: number): string {
  if (ms <= 0) return "none";
  const min = Math.round(ms / 60_000);
  if (min < 60) return `${Math.max(1, min)} min`;
  const h = Math.floor(min / 60);
  if (h < 48) return `${h} h ${min % 60} min`;
  return `${Math.floor(h / 24)} days ${h % 24} h`;
}
