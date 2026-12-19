import { useId, useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation } from "@tanstack/react-query";
import { Button } from "@/components/ui/button";
import { LockIcon } from "@/components/icons";
import { inputClass } from "@/components/form";
import { MAX_REASON, CaptureError, contentErrorWords, dateOf, noteWords, partWords, scopeWords, splitMasks, stepUpHref, when, type ContentPart, type ContentView, type WindowView } from "@/lib/capture";
import { downloadContent, saveFile, sendPassword, useCaptureWindow, viewContent } from "@/lib/capture-data";
import { num } from "@/lib/sessions";

// The captured content in the replay and on the window page (0.8.0, P6b). Everything here is plain text: a stored text is put on the page as a
// text node (React escapes it), never as HTML or Markdown. The text is kept in this component's state only; hiding it or leaving the page drops it.

const linkClass = "text-accent-text underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-text";

// The sign-in again: the page that needs it is the page the admin returns to.
const here = () => window.location.pathname + window.location.search;
export const signInAgain = () => window.location.assign(stepUpHref(here()));

// The bootstrap admin types the password again (a fresh password step). The password is checked once, kept nowhere and cleared at once.
export function PasswordStep({ onDone, onCancel }: { onDone: () => void; onCancel: () => void }) {
  const [pw, setPw] = useState("");
  const id = useId();
  const send = useMutation({ gcTime: 0, mutationFn: () => sendPassword(pw), onSuccess: () => { setPw(""); onDone(); }, onSettled: () => setPw("") });
  return (
    <div role="group" aria-label="Type your password again" className="grid gap-2 rounded-md border border-line p-3" data-testid="password-step"
      onKeyDown={(e) => { if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); onCancel(); } if (e.key === "Enter") { e.preventDefault(); if (pw && !send.isPending) send.mutate(); } }}>
      <label htmlFor={id} className="font-semibold">Type the password of this account again</label>
      <p className="text-small text-muted">This account signs in with a local password. Capture asks for it again when you start a window, read content or erase a person. It is checked once and not kept.</p>
      <input id={id} autoFocus type="password" autoComplete="current-password" value={pw} onChange={(e) => setPw(e.target.value)} className={inputClass} aria-describedby={send.isError ? `${id}-err` : undefined} aria-invalid={send.isError || undefined} />
      {send.isError && <p id={`${id}-err`} role="alert" className="text-bad">{send.error.message}</p>}
      <div className="flex flex-wrap gap-2">
        <Button type="button" className="w-auto" disabled={!pw || send.isPending} onClick={() => send.mutate()}>{send.isPending ? "Checking…" : "Check password"}</Button>
        <Button type="button" variant="outline" className="w-auto" onClick={onCancel}>Cancel</Button>
      </div>
    </div>
  );
}

// What a refused view or download needs: a new sign-in (a link), the password again (the field), or only words.
function Refusal({ error, onPassword }: { error: Error; onPassword: () => void }) {
  const e = error instanceof CaptureError ? error : new CaptureError(error.message, 0);
  const words = contentErrorWords(e);
  return (
    <div role="alert" className="grid gap-2 rounded-md border border-bad p-2.5" data-testid="content-refused" data-code={e.code}>
      <span>{words}</span>
      {(e.needsSignIn || e.code === "bulk-limit") && <span><Button type="button" variant="outline" className="w-auto" onClick={signInAgain}>Sign in again</Button></span>}
      {e.needsPassword && <span><Button type="button" variant="outline" className="w-auto" onClick={onPassword}>Type the password</Button></span>}
    </div>
  );
}

function CaseField({ value, onChange, id }: { value: string; onChange: (v: string) => void; id: string }) {
  return (
    <div className="grid gap-1">
      <label htmlFor={id} className="text-muted">Case reference (required, at most {MAX_REASON} characters)</label>
      <input id={id} className={inputClass} value={value} maxLength={MAX_REASON} onChange={(e) => onChange(e.target.value)} autoComplete="off" required aria-required="true" />
      <span className="text-small text-muted">Stored with the record of this view. It is shown to every admin.</span>
    </div>
  );
}

// The case reference is proposed from the window's reason (the admin can change it).
function useCaseProposal(window: string, enabled: boolean): string {
  const w = useCaptureWindow(window, enabled);
  return (w.data?.reason ?? "").replace(/\s+/g, " ").slice(0, MAX_REASON);
}

// ---- The content of one step, in place ----

export function ContentPanel({ window, step }: { window: string; step: string }) {
  const [open, setOpen] = useState(false);
  const [view, setView] = useState<ContentView | null>(null);
  const id = useId();
  const proposal = useCaseProposal(window, open && !view);
  const [caseRef, setCaseRef] = useState<string | null>(null); // null: not touched, the proposal shows
  const [needPw, setNeedPw] = useState(false);
  const shownCase = caseRef ?? proposal;
  const read = useMutation({ gcTime: 0, mutationFn: () => viewContent(window, step, shownCase.trim()), onSuccess: (v) => { setView(v); setNeedPw(false); } });
  const hide = () => { setView(null); setOpen(false); read.reset(); setCaseRef(null); };
  if (!open) return (
    <div><Button type="button" variant="outline" className="w-auto" onClick={() => setOpen(true)} aria-label={`Show content of this step (window ${window})`} data-testid="content-open"><LockIcon className="mr-1.5 size-3.5" />Show content</Button></div>
  );
  if (!view) return (
    <form className="grid gap-2 border-t border-dashed border-line pt-2" data-testid="content-ask" aria-label="Show the captured content of this step"
      onSubmit={(e) => { e.preventDefault(); if (shownCase.trim() && !read.isPending) read.mutate(); }}>
      <p className="text-small text-muted">This text may hold personal data of the captured person. Reading it is recorded with your name and the case reference. Window {window}.</p>
      <CaseField id={id} value={shownCase} onChange={setCaseRef} />
      {needPw && <PasswordStep onDone={() => { setNeedPw(false); read.mutate(); }} onCancel={() => setNeedPw(false)} />}
      {read.isError && !needPw && <Refusal error={read.error} onPassword={() => setNeedPw(true)} />}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" className="w-auto" disabled={!shownCase.trim() || read.isPending}>{read.isPending ? "Reading…" : "Show content"}</Button>
        <Button type="button" variant="outline" className="w-auto" onClick={hide}>Cancel</Button>
      </div>
    </form>
  );
  return <ContentText v={view} onHide={hide} />;
}

function ContentText({ v, onHide }: { v: ContentView; onHide: () => void }) {
  const s = v.step;
  return (
    <div className="grid gap-2 border-t border-dashed border-line pt-2" data-testid="content" aria-label="Captured content of this step">
      {s.parts.length === 0 && <p className="text-muted" data-testid="content-empty">{s.reason || "No content is stored for this step."}</p>}
      {s.parts.map((p, i) => <Part key={`${p.part}-${i}`} p={p} />)}
      <p className="text-small text-muted" data-testid="content-viewed">
        Viewed as {v.viewedBy} (admin) · case {v.case} · {when(v.viewedAt)} · this view is recorded. {num(v.itemsLeft)} more {v.itemsLeft === 1 ? "step" : "steps"} can be read this hour.
      </p>
      {v.earlier.length > 0 && (
        <p className="text-small text-muted" data-testid="content-earlier">Earlier views of this step: {v.earlier.map((e) => `${e.by}, ${when(e.at)}`).join("; ")}.</p>
      )}
      <div><Button type="button" variant="outline" className="w-auto" onClick={onHide}>Hide content</Button></div>
    </div>
  );
}

function Part({ p }: { p: ContentPart }) {
  const note = p.note ? noteWords[p.note] ?? p.note : "";
  return (
    <div className="grid gap-1" data-testid="content-part" data-part={p.part}>
      <span className="font-mono text-label uppercase text-muted">{partWords(p.part)}{p.masked_places > 0 && <> · {num(p.masked_places)} masked</>}{p.cut && <> · cut</>}</span>
      {note && <span className="text-small text-muted">{note}</span>}
      {p.text !== "" && (
        // The text is a React text node: it is escaped, so a tag or a link in it is shown as characters and nothing runs.
        <pre className="m-0 max-h-96 overflow-auto whitespace-pre-wrap rounded-sm border border-line bg-surface p-2 font-mono text-small [overflow-wrap:anywhere]" tabIndex={0} data-testid="content-text">
          {splitMasks(p.text).map((x, i) => x.mask ? <span key={i} className="rounded-sm bg-lock-soft px-0.5 text-lock">{x.text}</span> : x.text)}
        </pre>
      )}
      {p.cut && <span className="text-small text-warn">This text was cut when it was stored: it was longer than the limit.</span>}
    </div>
  );
}

// ---- The lock notice of a session: which windows hold its content ----

export function CaptureNotice({ windows }: { windows: string[] }) {
  return <div className="mt-3 grid gap-2" data-testid="capture-notice">{windows.map((w) => <WindowNotice key={w} name={w} />)}</div>;
}

function WindowNotice({ name }: { name: string }) {
  const q = useCaptureWindow(name, true);
  const w: WindowView | undefined = q.data;
  return (
    <div className="grid gap-1 rounded-md border border-lock bg-lock-soft p-3" data-testid="capture-notice-window">
      <b className="flex items-center gap-1.5"><LockIcon className="size-3.5" /> Content captured in window <Link to="/settings/capture/$name" params={{ name }} className="text-lock underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-lock">{name}</Link></b>
      {w ? <span>Scope: {scopeWords(w.scope)}. Started by {w.startedBy}. Readable by admins after a fresh sign-in. Deleted on {dateOf(w.contentUntil)}. Masked before storage; every view and download is recorded.</span>
        : q.isError ? <span className="text-muted">The window could not be read. Readable by admins after a fresh sign-in; every view and download is recorded.</span>
        : <span className="text-muted">Reading the window…</span>}
    </div>
  );
}

// ---- Download: one session or one whole window, with the confirm line ----

export function DownloadContent({ window, session, label, steps }: { window: string; session?: string; label: string; steps?: string }) {
  const [open, setOpen] = useState(false);
  const [caseRef, setCaseRef] = useState<string | null>(null); // null: not touched, the proposal shows
  const [needPw, setNeedPw] = useState(false);
  const [saved, setSaved] = useState("");
  const id = useId();
  const proposal = useCaseProposal(window, open);
  const w = useCaptureWindow(window, open);
  const shownCase = caseRef ?? proposal;
  const get = useMutation({ gcTime: 0, mutationFn: () => downloadContent(window, shownCase.trim(), session), onSuccess: (f) => { saveFile(f.name, f.blob); setSaved(f.name); setNeedPw(false); setOpen(false); setCaseRef(null); } });
  const until = dateOf(w.data?.contentUntil);
  return (
    <div className={open || saved ? "grid w-full gap-2" : "grid gap-2"}>
      <div><Button type="button" variant="outline" className="w-auto" onClick={() => { setOpen(!open); setSaved(""); get.reset(); }} aria-expanded={open} aria-label={`${label} (window ${window})`} data-testid="download-open">{label}</Button></div>
      {saved && <p role="status" className="text-small" data-testid="download-saved">Saved {saved}. The download is recorded with the SHA-256 of the file.</p>}
      {open && (
        <form className="grid gap-2 rounded-md border border-line p-3" data-testid="download-confirm" aria-label={`${label}: confirm`}
          onKeyDown={(e) => { if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); setOpen(false); } }}
          onSubmit={(e) => { e.preventDefault(); if (shownCase.trim() && !get.isPending) get.mutate(); }}>
          <p data-testid="download-line"><b>The copy is outside the retention control.</b> The file is one JSON-lines file, one line for each step, masked as stored{steps ? ` (${steps})` : ""}. It is no longer under the retention clock or the key destruction: you must delete it yourself{until ? ` when the retention ends on ${until}` : " when the retention ends"}. Each download is recorded (who, window, steps, bytes, case, SHA-256 of the file).</p>
          <CaseField id={id} value={shownCase} onChange={setCaseRef} />
          {needPw && <PasswordStep onDone={() => { setNeedPw(false); get.mutate(); }} onCancel={() => setNeedPw(false)} />}
          {get.isError && !needPw && <Refusal error={get.error} onPassword={() => setNeedPw(true)} />}
          <div className="flex flex-wrap gap-2">
            <Button type="submit" className="w-auto" disabled={!shownCase.trim() || get.isPending} data-testid="download-go">{get.isPending ? "Preparing…" : "I understand, download"}</Button>
            <Button type="button" variant="outline" className="w-auto" onClick={() => setOpen(false)}>Cancel</Button>
          </div>
        </form>
      )}
    </div>
  );
}
