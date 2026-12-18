import { useEffect, useId, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Button } from "@/components/ui/button";
import { Drawer } from "@/components/drawer";
import { inputClass } from "@/components/form";
import { PasswordStep } from "@/components/capture-content";
import { CaptureError, ERASURE_TEXT, MAX_REASON, dateOf, stepUpHref } from "@/lib/capture";
import { erasePeopleOf, erasePerson, type ErasePerson, type EraseResult } from "@/lib/capture-data";
import { num } from "@/lib/sessions";

// Erase one person (FX8c): a dialog of Settings → Content capture. When the address belonged to more than one person the
// admin chooses the current person or the former person (the Audit API gives the people of the address; never an account ID).
// Every error is shown with its reason; a fresh sign-in and the bootstrap admin's password step work as for a start.
export function ErasePersonDialog({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const emailId = useId(), reasonId = useId();
  const [email, setEmail] = useState("");
  const [reason, setReason] = useState("");
  const [people, setPeople] = useState<ErasePerson[]>([]);
  const [person, setPerson] = useState("");
  const [emailErr, setEmailErr] = useState("");
  const [reasonErr, setReasonErr] = useState("");
  const [personErr, setPersonErr] = useState("");
  const [error, setError] = useState<CaptureError | null>(null);
  const [needPw, setNeedPw] = useState(false);
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<EraseResult | null>(null);

  useEffect(() => {
    const who = email.trim();
    if (!who.includes("@")) { setPeople([]); setPerson(""); return; }
    let live = true;
    const t = setTimeout(() => {
      void erasePeopleOf(who).then((ps) => {
        if (!live) return;
        setPeople(ps);
        setPerson((cur) => (ps.length > 1 && ps.some((p) => p.person === cur) ? cur : ""));
      });
    }, 300);
    return () => { live = false; clearTimeout(t); };
  }, [email]);

  const submit = async () => {
    if (busy) return;
    const who = email.trim();
    const why = reason.trim();
    let bad = false;
    if (!who || !/^[^\s@]+@[^\s@]+$/.test(who)) { setEmailErr("Give the email address of the person (one email address)."); bad = true; } else setEmailErr("");
    if (!why) { setReasonErr("Give the reason or the case number."); bad = true; }
    else if (why.length > MAX_REASON) { setReasonErr(`The reason is at most ${MAX_REASON} characters. It has ${why.length}.`); bad = true; }
    else setReasonErr("");
    if (people.length > 1 && !person) { setPersonErr("This address belonged to more than one person. Choose the current or the former person."); bad = true; } else setPersonErr("");
    if (bad) return;
    setBusy(true); setError(null);
    try {
      const res = await erasePerson({ email: who, ...(person ? { person } : {}), reason: why });
      setResult(res);
      setNeedPw(false);
      qc.invalidateQueries({ queryKey: ["capture"] });
    } catch (e) {
      const ce = e instanceof CaptureError ? e : new CaptureError(e instanceof Error ? e.message : String(e), 0);
      setError(ce);
      if (ce.needsPassword) setNeedPw(true);
    } finally {
      setBusy(false);
    }
  };

  const signIn = () => window.location.assign(stepUpHref("/settings/capture"));

  return (
    <Drawer side="right" label="Erase a person" onClose={onClose} className="w-full max-w-lg flex-col overflow-y-auto" id="erase-dialog">
      <div className="flex min-h-full flex-col">
        <header className="flex items-start justify-between gap-3 border-b border-line p-4">
          <div className="min-w-0">
            <h2 className="text-lg font-semibold">Erase a person</h2>
            <p className="text-small text-muted">Erases the person's captured content, Sessions rows and the records in the audit trail, and keeps a proof.</p>
          </div>
          <Button type="button" variant="outline" className="w-auto" onClick={onClose} data-autofocus data-testid="erase-close">Close</Button>
        </header>
        <div className="grid gap-4 p-4" data-testid="erase-dialog">
          {result ? (
            <div className="grid gap-3" data-testid="erase-result" role="status">
              <p className="font-semibold">The person was erased.</p>
              <p className="text-small">Captured rows deleted: <b>{num(result.captureRows)}</b> · Sessions rows deleted: <b>{num(result.sessionRows)}</b>.</p>
              <p className="text-small text-muted">{result.note}</p>
              <div className="grid gap-1">
                <span className="font-semibold">Statements for an admin of the ClickHouse</span>
                <pre className="m-0 max-h-64 overflow-auto whitespace-pre-wrap rounded-sm border border-line bg-surface p-2 font-mono text-small [overflow-wrap:anywhere]" tabIndex={0} data-testid="erase-statements">{result.statements.join("\n")}</pre>
              </div>
              <div><Button type="button" className="w-auto" onClick={onClose} data-testid="erase-done">Close</Button></div>
            </div>
          ) : (
            <form className="grid gap-4" aria-label="Erase a person" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
              <div className="grid gap-1">
                <label htmlFor={emailId} className="font-semibold">Email address of the person</label>
                <input id={emailId} className={inputClass} value={email} onChange={(e) => { setEmail(e.target.value); setEmailErr(""); setError(null); }} autoComplete="off" spellCheck={false}
                  aria-describedby={emailErr ? `${emailId}-err` : undefined} aria-invalid={emailErr ? true : undefined} data-testid="erase-email" />
                {emailErr && <p id={`${emailId}-err`} role="alert" className="text-small text-bad" data-testid="erase-email-error">{emailErr}</p>}
              </div>
              <div className="grid gap-1">
                <label htmlFor={reasonId} className="font-semibold">Reason or case number</label>
                <input id={reasonId} className={inputClass} value={reason} maxLength={MAX_REASON + 50} onChange={(e) => { setReason(e.target.value); setReasonErr(""); setError(null); }} autoComplete="off"
                  aria-describedby={reasonErr ? `${reasonId}-err` : undefined} aria-invalid={reasonErr ? true : undefined} data-testid="erase-reason" />
                <span className="text-small text-muted">At most {MAX_REASON} characters. Do not write the person's email address in it.</span>
                {reasonErr && <p id={`${reasonId}-err`} role="alert" className="text-small text-bad" data-testid="erase-reason-error">{reasonErr}</p>}
              </div>
              {people.length > 1 && (
                <fieldset className="grid gap-2 rounded-md border border-line p-3" data-testid="erase-people">
                  <legend className="font-semibold">Which person of this address?</legend>
                  <p className="text-small text-muted">This email address belonged to more than one person. Choose the person to erase.</p>
                  <p className="text-small text-muted" data-testid="erase-address-limit">Captured content is kept per email address: erasing either person erases the captured content of the whole address and marks the address as never captured again.</p>
                  {people.map((p) => {
                    const label = p.current ? `the current person (since ${dateOf(p.since)})` : `the former person (until ${dateOf(p.until)})`;
                    return (
                      <label key={p.person} className="flex items-start gap-2 text-small">
                        <input type="radio" name="erase-person" value={p.person} checked={person === p.person} onChange={() => { setPerson(p.person); setPersonErr(""); }}
                          className="mt-0.5 size-4" data-testid={`erase-person-${p.current ? "current" : "former"}`} />
                        <span>{label}<span className="block break-all font-mono text-muted">{p.person}</span></span>
                      </label>
                    );
                  })}
                  {personErr && <p role="alert" className="text-small text-bad" data-testid="erase-person-error">{personErr}</p>}
                </fieldset>
              )}
              <p className="rounded-md border border-line bg-surface p-3 text-small" data-testid="erase-text">{ERASURE_TEXT}</p>
              {error && (
                <div role="alert" className="grid gap-2 rounded-md border border-bad p-3 text-small" data-testid="erase-error" data-code={error.code}>
                  <p>{error.message}</p>
                  {error.needsSignIn && <span><Button type="button" variant="outline" className="w-auto" onClick={signIn} data-testid="erase-sign-in-again">Sign in again</Button></span>}
                  {error.needsPassword && !needPw && <span><Button type="button" variant="outline" className="w-auto" onClick={() => setNeedPw(true)} data-testid="erase-type-password">Type the password</Button></span>}
                </div>
              )}
              {needPw && <PasswordStep onDone={() => { setNeedPw(false); void submit(); }} onCancel={() => setNeedPw(false)} />}
              <div className="flex flex-wrap gap-2">
                <Button type="submit" className="w-auto" disabled={busy} data-testid="erase-submit">{busy ? "Erasing…" : "Erase the person"}</Button>
                <Button type="button" variant="outline" className="w-auto" onClick={onClose}>Cancel</Button>
              </div>
            </form>
          )}
        </div>
      </div>
    </Drawer>
  );
}
