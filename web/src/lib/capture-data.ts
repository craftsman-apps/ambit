import { useQuery } from "@tanstack/react-query";
import { CaptureError, type CaptureOverview, type ContentView, type Reach, type Scope, type WindowView } from "./capture.ts";

// The calls of the capture pages (admins only). The answers of the console carry a code ("fresh-sign-in", "bulk-limit", ...) that the page needs,
// so these calls keep it. Content is never put in the query cache: a view is a mutation that the page keeps in its own state.

async function failure(r: Response): Promise<CaptureError> {
  const body = await r.json().catch(() => null);
  const message = typeof body?.error === "string" && body.error !== "" ? body.error : r.status === 403 ? "You are not allowed to do this. Ask an admin." : `The console answered with an error (status ${r.status}).`;
  return new CaptureError(message, r.status, typeof body?.code === "string" ? body.code : "", typeof body?.stepUp === "string" ? body.stepUp : "", Number(r.headers.get("Retry-After") ?? 0));
}

async function call(method: string, url: string, body?: unknown): Promise<Response> {
  let r: Response;
  try {
    r = await fetch(url, { method, credentials: "same-origin", headers: body === undefined ? {} : { "Content-Type": "application/json" }, body: body === undefined ? undefined : JSON.stringify(body) });
  } catch {
    throw new CaptureError("Could not reach the console. Check your network connection and try again.", 0);
  }
  if (r.status === 401) { window.location.assign("/login"); throw new CaptureError("signed out", 401); }
  if (!r.ok) throw await failure(r);
  return r;
}
const json = async <T,>(method: string, url: string, body?: unknown): Promise<T> => (await call(method, url, body)).json();

const NO_CACHE = { staleTime: 0, gcTime: 0, retry: false } as const;
export const useCapture = (enabled: boolean) => useQuery({ queryKey: ["capture"], enabled, ...NO_CACHE, refetchInterval: 30_000, queryFn: () => json<CaptureOverview>("GET", "/api/capture") });
export const useCaptureWindow = (name: string, enabled: boolean) =>
  useQuery({ queryKey: ["capture-window", name], enabled, ...NO_CACHE, refetchInterval: 30_000, queryFn: () => json<WindowView>("GET", `/api/capture/windows/${encodeURIComponent(name)}`) });

export const startWindow = (b: { scope: Scope; start?: string; end: string; retentionHours: number; reason: string }) => json<WindowView>("POST", "/api/capture/windows", b);
export const stopWindow = (name: string, reason?: string) => json<{ window: WindowView; recorded: boolean }>("POST", `/api/capture/windows/${encodeURIComponent(name)}/stop`, reason ? { reason } : {});
export const reachOf = (scope: Scope) => json<Reach>("POST", "/api/capture/reach", scope);
export const sendPassword = (password: string) => json<{ ok: boolean; freshUntil: string }>("POST", "/api/capture/password", { password });

export type EraseResult = { captureRows: number; sessionRows: number; statements: string[]; note: string };
export type ErasePerson = { person: string; current: boolean; since?: string; until?: string };
// Erase one person (FX8c). person is required only when the address belonged to more than one person.
export const erasePerson = (b: { email: string; person?: string; reason: string }) => json<EraseResult>("POST", "/api/capture/erase", b);
// The current and former persons of an address, from the Audit API (the same people list the Audit filter offers). Empty when the address
// has one person or none, or when the answer cannot be read: the erasure API then still answers with its own input error.
export async function erasePeopleOf(email: string): Promise<ErasePerson[]> {
  if (!email.includes("@")) return [];
  try {
    const r = await fetch(`/api/audit?${new URLSearchParams({ email, limit: "1", offset: "0", protocol: "false" })}`, { credentials: "same-origin" });
    if (!r.ok) return [];
    const d = await r.json() as { people?: ErasePerson[] };
    return Array.isArray(d.people) ? d.people : [];
  } catch {
    return [];
  }
}

// The case reference and the session address go in the body of a POST and never in the URL, so that they are not in access logs, browser history or proxy logs.
export const viewContent = (window: string, step: string, caseRef: string) =>
  json<ContentView>("POST", `/api/capture/windows/${encodeURIComponent(window)}/steps/${encodeURIComponent(step)}/content`, { case: caseRef });

// The download: the file is the answer of the console, kept in memory and handed to the browser as a file. The page never reads it.
export async function downloadContent(window: string, caseRef: string, session?: string): Promise<{ name: string; blob: Blob }> {
  const r = await call("POST", `/api/capture/windows/${encodeURIComponent(window)}/download`, { case: caseRef, ...(session ? { session } : {}) });
  const name = /filename="([^"]+)"/.exec(r.headers.get("Content-Disposition") ?? "")?.[1] ?? `ambit-capture-${window}.jsonl.gz`;
  return { name, blob: await r.blob() };
}

export function saveFile(name: string, blob: Blob) {
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url; a.download = name; a.rel = "noopener";
  document.body.appendChild(a); a.click(); a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}
