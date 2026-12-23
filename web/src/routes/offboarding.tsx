import { useId, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Button } from "@/components/ui/button";
import { Shell, Status } from "@/components/shell";
import { Drawer } from "@/components/drawer";
import { inputClass } from "@/components/form";
import { FindPerson } from "@/components/person-link";
import { stepUpHref } from "@/lib/capture";
import { getHeld, PeopleError, resolveHeld, sendPeoplePassword, viaWords, type HeldView, type ResolveRequest } from "@/lib/people";

type GrantResult = { connection: string; revokedAtProvider: boolean; error?: string };
type OffboardingRecord = { email: string; person?: string; at: string; trigger: string; grants: GrantResult[]; sessionsEnded: number; gatewayBlocked: boolean; keysDeleted: number; keysError?: string; completeSuccess: boolean };
type Offboarding = { scimURL: string; records: OffboardingRecord[] };

async function get<T>(url: string): Promise<T> {
  const r = await fetch(url, { credentials: "same-origin" });
  if (!r.ok) throw new Error((await r.json().catch(() => null))?.error ?? `${url} returned ${r.status}`);
  return r.json();
}

function whenText(s?: string): string {
  if (!s) return "—";
  const d = new Date(s);
  return Number.isNaN(d.getTime()) ? s : d.toLocaleString();
}

const linkClass = "text-accent-text underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-text";

function PeoplePasswordStep({ onDone, onCancel }: { onDone: () => void; onCancel: () => void }) {
  const [pw, setPw] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const id = useId();
  const send = async () => {
    if (!pw || busy) return;
    setBusy(true); setErr("");
    try {
      await sendPeoplePassword(pw);
      setPw("");
      onDone();
    } catch (e) {
      setPw("");
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div role="group" aria-label="Type your password again" className="grid gap-2 rounded-md border border-line p-3" data-testid="people-password-step"
      onKeyDown={(e) => { if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); onCancel(); } if (e.key === "Enter") { e.preventDefault(); void send(); } }}>
      <label htmlFor={id} className="font-semibold">Type the password of this account again</label>
      <p className="text-small text-muted">This account signs in with a local password. Ambit asks for it again before an admin decides on a held address. It is checked once and not kept.</p>
      <input id={id} autoFocus type="password" autoComplete="current-password" value={pw} onChange={(e) => setPw(e.target.value)} className={inputClass}
        aria-describedby={err ? `${id}-err` : undefined} aria-invalid={err ? true : undefined} data-testid="people-password" />
      {err && <p id={`${id}-err`} role="alert" className="text-small text-bad" data-testid="people-password-error">{err}</p>}
      <div className="flex flex-wrap gap-2">
        <Button type="button" className="w-auto" disabled={!pw || busy} onClick={() => void send()}>{busy ? "Checking…" : "Check password"}</Button>
        <Button type="button" variant="outline" className="w-auto" onClick={onCancel}>Cancel</Button>
      </div>
    </div>
  );
}

function HeldDialog({ h, held, onClose, onDecided }: { h: HeldView; held: HeldView[]; onClose: () => void; onDecided: (msg: string) => void }) {
  const qc = useQueryClient();
  const [checked, setChecked] = useState(false);
  const [confirm, setConfirm] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<PeopleError | null>(null);
  const [notice, setNotice] = useState("");
  const [needPw, setNeedPw] = useState(false);
  const retry = useRef<(() => void) | null>(null);
  const bulkId = useId();
  const sameSource = held.filter((x) => x.source === h.source);
  const here = () => window.location.pathname + window.location.search;

  const run = async (body: ResolveRequest) => {
    setBusy(true); setError(null); setNotice(""); setNeedPw(false);
    retry.current = () => { void run(body); };
    try {
      const res = await resolveHeld(h.email, body);
      await qc.invalidateQueries({ queryKey: ["people", "held"] });
      let msg = "";
      if (body.decision === "same-person") msg = "Decided: the same person. The address is no longer held.";
      else if (body.decision === "not-this-account") msg = "Decided: this account is refused and the current person stays.";
      else if (body.decision === "new-person") msg = "Decided: a new person. The former person's keys, agents, app connections and sessions were handled as shown.";
      else {
        const n = res.count ?? 0;
        msg = `Decided ${n} address${n === 1 ? "" : "es"} of this source.`;
        if (res.skipped?.length) msg += ` Skipped (an earlier account): ${res.skipped.join(", ")}.`;
      }
      if (body.decision === "new-person" && !res.done) {
        setNotice(`The decision is not finished yet${res.step ? ` (${res.step})` : ""}. The address stays held; Ambit finishes it on the next repair.`);
        retry.current = null;
        return;
      }
      if (body.decision === "same-person-all-of-source" && res.skipped?.includes(h.email)) {
        setNotice(msg);
        retry.current = null;
        return;
      }
      retry.current = null;
      onDecided(msg);
    } catch (e) {
      const pe = e instanceof PeopleError ? e : new PeopleError(e instanceof Error ? e.message : String(e), 0);
      setError(pe);
      if (pe.needsPassword) setNeedPw(true);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Drawer side="right" label={`Held address ${h.email}`} onClose={onClose} className="w-full max-w-lg flex-col overflow-y-auto" id="held-dialog">
      <div className="flex min-h-full flex-col">
        <header className="flex items-start justify-between gap-3 border-b border-line p-4">
          <div className="min-w-0">
            <h2 className="break-all text-lg font-semibold" data-testid="held-dialog-title">{h.email}</h2>
            <p className="break-all text-small text-muted">Identity provider: {h.source}</p>
          </div>
          <Button type="button" variant="outline" className="w-auto" onClick={onClose} data-autofocus data-testid="held-close">Close</Button>
        </header>
        <div className="grid gap-4 p-4" data-testid="held-dialog">
          <dl className="grid grid-cols-[140px_1fr] gap-x-3 gap-y-1.5 text-small max-[390px]:grid-cols-1">
            <dt className="text-muted">Known account ID</dt><dd className="break-all" data-testid="held-known">{h.knownSubject || "an earlier account"}</dd>
            <dt className="text-muted">Refused account ID</dt><dd className="break-all" data-testid="held-refused">{h.subject}</dd>
            <dt className="text-muted">Known first sign-in</dt><dd>{whenText(h.knownFirst)}</dd>
            <dt className="text-muted">Known last sign-in</dt><dd>{whenText(h.knownLast)}</dd>
            <dt className="text-muted">Refused sign-in</dt><dd data-testid="held-at">{whenText(h.at)} · {viaWords(h.via)}</dd>
          </dl>
          <section className="grid gap-1.5" aria-label="What this address owns">
            <h3 className="font-semibold">What this address owns</h3>
            <p className="text-small" data-testid="held-counts">{h.keys} key{h.keys === 1 ? "" : "s"} · {h.agents} agent{h.agents === 1 ? "" : "s"} · {h.connections} app connection{h.connections === 1 ? "" : "s"}</p>
            <p className="break-words text-small"><span className="text-muted">Access rules:</span>{" "}
              {h.rules.length === 0 ? "none" : h.rules.map((r, i) => <span key={r}>{i > 0 && ", "}<a className={linkClass} href={`/access-rules?rule=${encodeURIComponent(r)}`} data-testid="held-rule-link">{r}</a></span>)}
            </p>
            <p className="break-words text-small"><span className="text-muted">Capture windows:</span>{" "}
              {h.windows.length === 0 ? "none" : h.windows.map((w, i) => <span key={w}>{i > 0 && ", "}<a className={linkClass} href={`/settings/capture/${encodeURIComponent(w)}`} data-testid="held-window-link">{w}</a></span>)}
            </p>
          </section>
          {h.formerPerson && (
            <p role="note" className="rounded-md border border-warn bg-warn-soft p-3 text-small" data-testid="held-former-person">
              This refused account is one of the address's earlier accounts. "The same person" is not available for it. Choose
              "Not this account" to refuse it and keep the current person, or "A new person" to give the address to this account.
            </p>
          )}
          {h.deciding && <p role="status" className="text-small" data-testid="held-deciding">A decision on this address is running. The address stays held until it finishes.</p>}
          {notice && <p role="status" className="rounded-md border border-line p-3 text-small" data-testid="held-notice">{notice}</p>}
          {error && (
            <div role="alert" className="grid gap-2 rounded-md border border-bad p-3 text-small" data-testid="held-error" data-code={error.code}>
              <p>{error.message}</p>
              {error.needsSignIn && (
                <span><Button type="button" variant="outline" className="w-auto" onClick={() => window.location.assign(stepUpHref(here()))} data-testid="held-sign-in-again">Sign in again</Button></span>
              )}
            </div>
          )}
          {needPw && <PeoplePasswordStep onDone={() => { setNeedPw(false); retry.current?.(); }} onCancel={() => setNeedPw(false)} />}

          {!h.formerPerson && (
            <section className="grid gap-2 rounded-md border border-line p-3" aria-label="The same person">
              <h3 className="font-semibold">The same person</h3>
              <p className="text-small text-muted">The identity provider changed the account ID of this person. Keys, agents and app connections stay.</p>
              <div><Button type="button" className="w-auto" disabled={busy || h.deciding} onClick={() => void run({ decision: "same-person", at: h.at })} data-testid="held-same-person">The same person</Button></div>
            </section>
          )}

          <section className="grid gap-2 rounded-md border border-line p-3" aria-label="A new person">
            <h3 className="font-semibold">A new person</h3>
            <p className="text-small text-muted">Ambit offboards the former person first: their keys are deleted, their agents are stopped or put on the orphan clock, their app connections are revoked, and their sessions are ended. Then the new account can sign in.</p>
            <label className="flex items-start gap-2 text-small">
              <input type="checkbox" checked={checked} onChange={(e) => setChecked(e.target.checked)} data-testid="held-rules-check" className="mt-0.5 size-4" />
              <span>I checked the access rules that name this address</span>
            </label>
            <div><Button type="button" className="w-auto" disabled={!checked || busy || h.deciding} onClick={() => void run({ decision: "new-person", rulesChecked: true, at: h.at })} data-testid="held-new-person">A new person</Button></div>
          </section>

          <section className="grid gap-2 rounded-md border border-line p-3" aria-label="Not this account">
            <h3 className="font-semibold">Not this account</h3>
            <p className="text-small text-muted">Refuse this account and keep the current person. The address stays with the current person and its accounts. This account's later sign-ins are refused without holding the address again or ending the person's sessions again.</p>
            <div><Button type="button" className="w-auto" disabled={busy || h.deciding} onClick={() => void run({ decision: "not-this-account", at: h.at })} data-testid="held-not-this-account">Not this account</Button></div>
          </section>

          <section className="grid gap-2 rounded-md border border-line p-3" aria-label="Every held address of this identity provider" data-testid="held-bulk">
            <h3 className="font-semibold">Every held address of this identity provider</h3>
            <p className="break-words text-small text-muted">The identity provider changed its account IDs: the same person for every held address of <span className="break-all font-medium text-ink">{h.source}</span>.</p>
            <p className="text-small text-muted">{sameSource.length} held address{sameSource.length === 1 ? "" : "es"} of this source. Addresses whose refused account is an earlier account are skipped and listed in the answer.</p>
            <label htmlFor={bulkId} className="text-small font-medium">Type the source to confirm</label>
            <input id={bulkId} value={confirm} onChange={(e) => setConfirm(e.target.value)} className={inputClass} autoComplete="off" data-testid="held-bulk-confirm" placeholder={h.source} />
            <div><Button type="button" className="w-auto whitespace-normal" disabled={confirm !== h.source || busy || h.deciding} onClick={() => void run({ decision: "same-person-all-of-source", confirm, at: h.at })} data-testid="held-bulk-button">The same person for every held address of this source</Button></div>
          </section>
        </div>
      </div>
    </Drawer>
  );
}

// Offboarding (journey A4): the identity provider deactivates someone over SCIM; Ambit revokes every
// grant they authorized at its provider, ends their sessions, blocks their tokens, and keeps this record.
// FX8b: admins also see the addresses held for a decision and decide in the dialog.
export function OffboardingPage() {
  const q = useQuery({ queryKey: ["offboarding"], queryFn: () => get<Offboarding>("/api/offboarding") });
  const heldQ = useQuery({ queryKey: ["people", "held"], staleTime: 0, refetchInterval: 60_000, queryFn: getHeld });
  const navigate = useNavigate({ from: "/settings/offboarding" });
  const search = useSearch({ from: "/settings/offboarding" });
  const [token, setToken] = useState<string | null>(null);
  const [flash, setFlash] = useState<string | null>(null);
  const held = heldQ.data?.held ?? [];
  const selected = held.find((h) => h.email === search.held);
  const review = (email: string) => { setFlash(null); navigate({ search: (p: Record<string, unknown>) => ({ ...p, held: email }) as never }); };
  const closeReview = () => navigate({ search: (p: Record<string, unknown>) => ({ ...p, held: undefined }) as never });
  const decided = (msg: string) => { setFlash(msg); closeReview(); };
  return (
    <Shell crumb="Settings / Offboarding">
      <section className="max-w-4xl space-y-5 p-5">
        <div>
          <h1 className="text-h1 font-semibold tracking-tight">Offboarding</h1>
          <p className="text-muted">When your identity provider deactivates someone, Ambit asks each app to revoke the grants they authorized, ends their console sessions, and blocks their gateway tokens at once. A revocation that an app does not confirm is listed below with its error.</p>
        </div>

        <FindPerson />

        <section className="space-y-3 rounded-md border border-line p-4" aria-labelledby="held-h" data-testid="held-addresses">
          <div>
            <h2 id="held-h" className="font-semibold">Held addresses</h2>
            <p className="text-small text-muted">An address is held when a sign-in arrived with another account of the same identity provider. Its keys and tokens are refused until an admin decides.</p>
          </div>
          {flash && <p role="status" className="text-small text-ok" data-testid="held-result">{flash}</p>}
          {heldQ.isPending && <p role="status" className="text-muted">Loading held addresses…</p>}
          {heldQ.isError && <p role="alert" className="text-bad" data-testid="held-list-error">{heldQ.error instanceof Error ? heldQ.error.message : "The held addresses could not be read."}</p>}
          {!heldQ.isPending && !heldQ.isError && held.length === 0 && <p className="text-muted" data-testid="held-none">No address is held.</p>}
          {held.length > 0 && (
            <ul className="grid gap-2" data-testid="held-list">
              {held.map((h) => (
                <li key={h.email} className="flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-md border border-line-soft p-3" data-testid={`held-item-${h.email}`}>
                  <div className="min-w-0 flex-1 basis-60">
                    <p className="break-all font-semibold">{h.email}</p>
                    <p className="break-all text-small text-muted">{h.source} · refused {whenText(h.at)} ({viaWords(h.via)}){h.deciding ? " · a decision is running" : ""}</p>
                  </div>
                  <Button type="button" variant="outline" className="w-auto" onClick={() => review(h.email)} aria-label={`Review held address ${h.email}`} data-testid={`held-review-${h.email}`}>Review</Button>
                </li>
              ))}
            </ul>
          )}
        </section>

        {q.isError && <p className="text-bad">{q.error.message}</p>}
        {q.data && (
          <div className="space-y-2 rounded-md border border-line p-4">
            <h2 className="font-semibold">Connect your identity provider (SCIM 2.0)</h2>
            <dl className="grid grid-cols-[120px_1fr] gap-x-3 gap-y-1.5">
              <dt className="text-muted">Base URL</dt><dd className="font-mono">{q.data.scimURL}</dd>
              <dt className="text-muted">Bearer token</dt>
              <dd>{token ? <span className="break-all font-mono">{token}</span>
                : <Button variant="outline" className="w-auto" onClick={() => get<{ token: string }>("/api/offboarding/token").then((t) => setToken(t.token))}>Show token</Button>}</dd>
            </dl>
            <p className="text-small text-muted">In Okta or Entra ID, add a SCIM app with this URL and token, and turn on "Deactivate users".</p>
          </div>
        )}
        <div>
          <h2 className="mb-2 font-mono text-label uppercase tracking-[.12em] text-muted">Records</h2>
          {q.data?.records.length === 0 && <p className="text-muted">Nobody has been offboarded yet.</p>}
          {q.data?.records.map((r) => (
            <div key={r.email + r.at} className="mb-3 rounded-md border border-line p-3" data-testid={`record-${r.email}`}>
              <p className="flex items-center justify-between"><span><b>{r.email}</b> · {new Date(r.at).toLocaleString()} · <span className="font-mono text-small">{r.trigger}</span></span>
                <Status ready={r.completeSuccess ? "True" : "False"} text={r.completeSuccess ? "Complete" : "Needs attention"} /></p>
              <ul className="mt-1 text-body">
                <li>Person: <span className="font-mono" data-testid={`record-person-${r.email}`}>{r.person || "not recorded"}</span></li>
                {r.grants.map((g) => (
                  <li key={g.connection}>{g.connection}: {g.revokedAtProvider ? "revoked at the provider" : g.error ? <span className="text-bad">{g.error}</span> : "forgotten (the provider has no revocation endpoint)"}</li>
                ))}
                {r.grants.length === 0 && <li className="text-muted">No app grants.</li>}
                <li>{r.sessionsEnded} console session(s) ended · gateway tokens {r.gatewayBlocked ? "blocked" : <span className="text-bad">not blocked</span>}</li>
                <li>Keys deleted: {r.keysDeleted}{r.keysError && <span className="text-bad"> · {r.keysError}</span>}</li>
              </ul>
            </div>
          ))}
        </div>
      </section>
      {search.held && selected && <HeldDialog key={`${selected.email}:${selected.at}`} h={selected} held={held} onClose={closeReview} onDecided={decided} />}
    </Shell>
  );
}
