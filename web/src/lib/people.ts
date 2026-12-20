// The held addresses of the person binding (docs/offboarding.md): the admin's list and decisions. The API answer
// carries a code ("fresh-sign-in", "password-step", ...) that the page needs for the step-up, so these calls keep it.

export type HeldView = {
  email: string;
  source: string;
  subject: string;
  knownSubject: string; // "an earlier account" when only its hash is kept
  knownFirst: string;
  knownLast: string;
  at: string;
  via: string;
  keys: number;
  agents: number;
  connections: number;
  rules: string[];
  windows: string[];
  deciding: boolean;
  formerPerson: boolean;
};

export type HeldList = { held: HeldView[] };
export type ResolveRequest = { decision: string; rulesChecked?: boolean; confirm?: string; at?: string };
export type ResolveResult = { decision: string; person?: string; count?: number; skipped?: string[]; done: boolean; step?: string };

export class PeopleError extends Error {
  status: number;
  code: string;
  stepUp: string;
  retryAfter: number;
  constructor(message: string, status: number, code = "", stepUp = "", retryAfter = 0) {
    super(message);
    this.status = status;
    this.code = code;
    this.stepUp = stepUp;
    this.retryAfter = retryAfter;
  }
  get needsSignIn() { return this.status === 403 && this.code === "fresh-sign-in"; }
  get needsPassword() { return this.status === 403 && this.code === "password-step"; }
}

async function failure(r: Response): Promise<PeopleError> {
  const body = await r.json().catch(() => null);
  let message = typeof body?.error === "string" && body.error !== "" ? body.error : "";
  if (message === "") {
    message = r.status === 403 ? "You are not allowed to do this. Ask an admin." : r.status === 404 ? "The address is not held any more. Reload the page." : `The console answered with an error (status ${r.status}).`;
  }
  return new PeopleError(message, r.status, typeof body?.code === "string" ? body.code : "", typeof body?.stepUp === "string" ? body.stepUp : "", Number(r.headers.get("Retry-After") ?? 0));
}

async function call(method: string, url: string, body?: unknown): Promise<Response> {
  let r: Response;
  try {
    r = await fetch(url, { method, credentials: "same-origin", headers: body === undefined ? {} : { "Content-Type": "application/json" }, body: body === undefined ? undefined : JSON.stringify(body) });
  } catch {
    throw new PeopleError("Could not reach the console. Check your network connection and try again.", 0);
  }
  if (r.status === 401) { window.location.assign("/login"); throw new PeopleError("signed out", 401); }
  if (!r.ok) throw await failure(r);
  return r;
}

const json = async <T,>(method: string, url: string, body?: unknown): Promise<T> => (await call(method, url, body)).json();

export const getHeld = () => json<HeldList>("GET", "/api/people/held");
export const resolveHeld = (email: string, body: ResolveRequest) => json<ResolveResult>("POST", `/api/people/${encodeURIComponent(email)}/resolve`, body);
export const sendPeoplePassword = (password: string) => json<{ ok: boolean; freshUntil: string }>("POST", "/api/people/password", { password });

export function viaWords(via: string): string {
  switch (via) {
    case "console-sign-in": return "Console sign-in";
    case "oauth-sign-in": return "OAuth sign-in";
    default: return via || "Unknown";
  }
}
