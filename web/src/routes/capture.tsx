import { useEffect, useRef, useState } from "react";
import { Link, useParams } from "@tanstack/react-router";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ApiError, useMe } from "@/api";
import { Crumbs, DetailSkeleton, ErrorWithRetry, Facts, TitleHeading } from "@/components/detail";
import { Field, SubmitBar, proseInputClass, useCreateForm } from "@/components/form";
import { DownloadContent, PasswordStep } from "@/components/capture-content";
import { ErasePersonDialog } from "@/components/erase-person";
import { Shell } from "@/components/shell";
import { Button } from "@/components/ui/button";
import { Badge, MiniBar } from "@/components/viz";
import { forbiddenText } from "@/lib/detail";
import { bytes } from "@/lib/savings";
import { num } from "@/lib/sessions";
import {
  CaptureError, FORM_SENTENCES, formSentenceList, HOUR, MAX_REASON, MAX_VALUES, SCOPE_KINDS, dateOf, hoursWords, left, notCapturing, parseUTC, parseValues, scopeWords,
  startBody, startProblems, stateTone, stepUpHref, timeUsed, utcText, when, type CaptureLimits, type CaptureOverview, type Reach, type ScopeKind, type StartForm, type WindowView,
} from "@/lib/capture";
import { reachOf, startWindow, stopWindow, useCapture, useCaptureWindow } from "@/lib/capture-data";

// Settings / Content capture (0.8.0, P6b; design 4, screens 3 and 4). Admins only. The page starts and stops capture windows and lists them. The text
// of the sentences on the start form is in lib/capture.ts. Nothing on this page holds captured text: it holds counts, scopes and times.

const DRAFT = "ambit-capture-draft";
const back = "text-accent-text underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-text";
const notice = "grid gap-1 rounded-md border p-3";

function useAdmin() {
  const me = useMe();
  return { me: me.data, admin: me.data?.role === "admin" };
}

export function CapturePage() {
  const { me, admin } = useAdmin();
  const q = useCapture(admin);
  const [started, setStarted] = useState<WindowView | null>(null);
  return (
    <Shell crumb={<Crumbs items={[{ label: "Settings" }, { label: "Content capture" }]} />}>
      <section className="max-w-4xl space-y-4 p-5" data-testid="capture-page">
        <header>
          <TitleHeading>Content capture</TitleHeading>
          <p className="text-muted">Off by default. When a window is on, the prompts, answers, tool arguments and tool results of its scope are masked, encrypted and kept for a short time. Admins can read them after a fresh sign-in, and can download them. The captured person is not told.</p>
        </header>
        {me && !admin ? <p role="alert" data-testid="capture-forbidden">{forbiddenText("content capture")}</p>
          : q.isError ? <ErrorWithRetry error={q.error} what="Content capture" onRetry={() => q.refetch()} />
          : !q.data ? <DetailSkeleton />
          : <Body o={q.data} started={started} onStarted={setStarted} />}
      </section>
    </Shell>
  );
}

function Body({ o, started, onStarted }: { o: CaptureOverview; started: WindowView | null; onStarted: (w: WindowView) => void }) {
  const open = o.windows.filter((w) => w.state === "Active");
  const off = open.filter(notCapturing).length;
  const [erasing, setErasing] = useState(false);
  return (
    <>
      <div className={`${notice} ${o.enabled ? "border-line bg-surface" : "border-warn bg-warn-soft"}`} data-testid="capture-status" role="status">
        <span className="flex items-center gap-2"><i aria-hidden="true" className={`inline-block size-2.5 rounded-full ${open.length > off ? "bg-lock" : "bg-line"}`} /><b>{o.status}</b></span>
        {off > 0 && <span data-testid="capture-not-capturing">{off === 1 ? "1 active window is not capturing." : `${off} active windows are not capturing.`} Each one below says why.</span>}
        {o.enabled && <span className="text-small text-muted">Outside a window no content is stored.</span>}
        {!o.enabled && <span>Capture is turned off. An administrator of the cluster can turn it on with <code className="font-mono">capture.enabled</code> in the Helm values. Windows that already exist are listed below.</span>}
      </div>
      {started && (
        <div className={`${notice} border-lock bg-lock-soft`} role="status" data-testid="capture-started">
          <b>Window {started.name} started</b>
          <span>You started it just now. It captures until {when(started.end)}. It is recorded with your name and the reason.{" "}
            <Link to="/settings/capture/$name" params={{ name: started.name }} className={back}>Open the window</Link></span>
        </div>
      )}
      <Windows o={o} />
      {o.enabled && <StartCard o={o} onStarted={onStarted} />}
      {o.erased.filter((e) => e.unfinished).map((e, i) => (
        <p key={i} className="text-small text-warn" role="status" data-testid="capture-erasure-unfinished">An erasure that {e.by || "an admin"} started{e.at ? ` on ${dateOf(e.at)}` : ""} is not finished: the console stopped in the middle of it. The console finishes the capture part when it starts again. To finish all of it now, erase the person again with the same email address.</p>
      ))}
      {o.erased.length > 0 && (
        <p className="text-small text-muted" data-testid="capture-erased-count">{num(o.erased.length)} {o.erased.length === 1 ? "person was" : "people were"} erased from capture. Nothing of them is stored again, in any window.</p>
      )}
      <section className="space-y-2 rounded-md border border-line p-4" aria-labelledby="capture-erase-h" data-testid="capture-erase">
        <h2 id="capture-erase-h" className="text-h2 font-semibold">Erase a person</h2>
        <p className="text-small text-muted">Erase one person from the captured content, the Sessions table and the audit records, and keep a proof. When an email address belonged to more than one person, choose which person to erase.</p>
        <div><Button type="button" variant="outline" className="w-auto" onClick={() => setErasing(true)} data-testid="erase-open">Erase a person</Button></div>
      </section>
      {erasing && <ErasePersonDialog onClose={() => setErasing(false)} />}
    </>
  );
}

// ---- The list ----

function Windows({ o }: { o: CaptureOverview }) {
  const on = o.windows.filter((w) => w.state === "Active" && !notCapturing(w)).length;
  return (
    <section className="space-y-2 rounded-md border border-line p-3" aria-labelledby="windows-h">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h2 id="windows-h" className="text-h2 font-semibold">Windows</h2>
        <span className="font-mono text-label uppercase text-muted" data-testid="capture-count">{num(on)} on, {num(o.windows.length - on)} not on</span>
      </div>
      {o.windows.length === 0 ? <p className="text-muted" data-testid="capture-none">No capture window yet.</p> : (
        <ul className="grid gap-3" aria-label="Capture windows">
          {o.windows.map((w) => <li key={w.name} className="rounded-md border border-line p-3" data-testid="capture-window" data-state={w.state}><WindowSummary w={w} /></li>)}
        </ul>
      )}
    </section>
  );
}

function WindowSummary({ w, detail }: { w: WindowView; detail?: boolean }) {
  const now = Date.now();
  const used = timeUsed(w, now);
  const keepMs = w.retentionHours * HOUR;
  const until = Date.parse(w.contentUntil);
  const leftMs = until - now;
  const active = w.state === "Active";
  const deleted = w.state === "Deleted";
  const off = notCapturing(w);
  return (
    <div className="grid gap-2">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        {detail ? <span className="font-mono font-semibold">{w.name}</span>
          : <Link to="/settings/capture/$name" params={{ name: w.name }} className={`${back} font-mono font-semibold`}>{w.name}</Link>}
        {off ? <Badge tone="warn" title={w.stateWhy}>Active · not capturing</Badge> : <Badge tone={stateTone(w.state)} title={w.stateWhy}>{w.state}</Badge>}
      </div>
      {off ? (
        <div className={`${notice} border-warn bg-warn-soft`} data-testid="window-not-capturing">
          <b>Not capturing</b>
          <span className="[overflow-wrap:anywhere]" data-testid="window-not-capturing-why">{w.notCapturingWhy}</span>
          <span className="text-small">This window stores no content until it is in the gateway's filter.</span>
        </div>
      ) : <p className="text-small text-muted" data-testid="window-why">{w.stateWhy}</p>}
      {w.erased && w.erased.length > 0 && w.erased.map((e) => (
        <p key={e.value} className="text-small text-warn" data-testid="window-erased">{e.value} was erased on {dateOf(e.at) || "a date that is not known"} by {e.by || "an admin (not known)"}. Nothing of them is captured.</p>
      ))}
      <Facts className="mb-0" items={[
        ["Scope", <span className="[overflow-wrap:anywhere]">{scopeWords(w.scope)}</span>],
        ["Time (UTC)", <span className="font-mono">{when(w.start)} → {when(w.end)}</span>],
        ["Keep", `${hoursWords(w.retentionHours)} after each call`],
        ["Started by", <span className="[overflow-wrap:anywhere]">{w.startedBy}, {when(w.startedAt)}</span>],
        ["Reason", <span className="[overflow-wrap:anywhere]" data-testid="window-reason">{w.reason}</span>],
        ...(w.stoppedAt ? [["Stopped", <span className="[overflow-wrap:anywhere]">{w.stoppedBy ? `by ${w.stoppedBy}, ` : ""}{when(w.stoppedAt)}</span>] as [string, React.ReactNode]] : []),
      ]} />
      {!deleted && (
        <div className="grid gap-2 sm:grid-cols-2">
          {active && <Meter label="Time used" value={`${Math.round(used * 100)} %`} words={`${left(Date.parse(w.end) - now)} left`} part={used} tone="model" />}
          <Meter label="Content kept" value={leftMs > 0 ? `deleted in ${left(leftMs)}` : "deleted"} words={`of ${hoursWords(w.retentionHours)}`} part={keepMs > 0 && leftMs > 0 ? Math.min(1, leftMs / keepMs) : 0} tone="cap" />
        </div>
      )}
      <p className="text-small" data-testid="window-counts">
        <b>{num(w.calls)}</b> calls · <b>{bytes(w.bytes)}</b> · <b>{num(w.people)}</b> {w.people === 1 ? "person" : "people"} · <b data-testid="window-views">{num(w.views)}</b> {w.views === 1 ? "view" : "views"} · <b data-testid="window-downloads">{num(w.downloads)}</b> {w.downloads === 1 ? "download" : "downloads"}
      </p>
      {deleted && (
        <p className="text-small" data-testid="window-deleted">
          Keys destroyed {when(w.keysDestroyedAt)} · rows after deletion: <b>{w.rowsAfterDeletion ?? "not checked"}</b>
          {w.downloads > 0 && <> · {num(w.downloads)} {w.downloads === 1 ? "copy was" : "copies were"} downloaded. {w.downloads === 1 ? "It is" : "They are"} not covered by the deletion: the people who downloaded {w.downloads === 1 ? "it" : "them"} must delete {w.downloads === 1 ? "it" : "them"}.</>}
        </p>
      )}
      {!deleted && w.downloads > 0 && <p className="text-small text-muted">A downloaded copy is outside the retention. Each admin who downloaded one must delete it when the retention ends ({dateOf(w.contentUntil)}).</p>}
      {w.canStop && <StopNow w={w} />}
    </div>
  );
}

function Meter({ label, value, words, part, tone }: { label: string; value: string; words: string; part: number; tone: "model" | "cap" }) {
  return (
    <div className="grid gap-1">
      <span className="flex flex-wrap justify-between gap-x-2 text-small"><span className="text-muted">{label}</span><span><b>{value}</b> · {words}</span></span>
      <MiniBar parts={[{ value: Math.round(part * 1000), tone }]} max={1000} label={`${label}: ${value}, ${words}`} />
    </div>
  );
}

// ---- Stop now: a visible confirm, so that a misclick does not stop a window ----

function StopNow({ w }: { w: WindowView }) {
  const qc = useQueryClient();
  const [asking, setAsking] = useState(false);
  const stop = useMutation({
    mutationFn: () => stopWindow(w.name),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ["capture"] }); qc.invalidateQueries({ queryKey: ["capture-window", w.name] }); setAsking(false); },
  });
  useEffect(() => { if (asking) document.getElementById(`keep-${w.name}`)?.focus(); }, [asking, w.name]);
  const close = () => { setAsking(false); requestAnimationFrame(() => document.getElementById(`stop-${w.name}`)?.focus()); };
  if (!asking) return (
    <div className="flex flex-wrap items-center gap-3">
      <Button id={`stop-${w.name}`} type="button" variant="outline" className="w-auto border-bad text-bad" onClick={() => setAsking(true)} aria-label={`Stop now, window ${w.name}`}>Stop now</Button>
      <span className="text-small text-muted">Any admin can stop a window.</span>
    </div>
  );
  return (
    <div role="group" aria-label={`Confirm: stop window ${w.name}`} className="grid gap-2 rounded-md border border-bad p-3" data-testid="stop-confirm"
      onKeyDown={(e) => { if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); close(); } }}>
      <p><b>Stop window {w.name} now?</b> Capture stops at once. Content that is already stored stays until its retention ends. The stop is recorded with your name.</p>
      {stop.isError && <p role="alert" className="text-bad">{stop.error.message}</p>}
      <div className="flex flex-wrap gap-2">
        <Button id={`keep-${w.name}`} type="button" variant="outline" className="w-auto" onClick={close} disabled={stop.isPending}>Keep it running</Button>
        <Button type="button" className="w-auto bg-bad text-white hover:bg-bad" onClick={() => stop.mutate()} disabled={stop.isPending} data-testid="stop-yes">{stop.isPending ? "Stopping…" : "Yes, stop now"}</Button>
      </div>
    </div>
  );
}

// ---- The start form ----

function endDefault(limits: CaptureLimits): string {
  const hours = Math.min(24, limits.maxWindowHours);
  const t = Math.ceil((Date.now() + hours * HOUR) / (15 * 60_000)) * 15 * 60_000;
  return utcText(t);
}

function readDraft(limits: CaptureLimits): StartForm | null {
  try {
    const raw = sessionStorage.getItem(DRAFT);
    sessionStorage.removeItem(DRAFT);
    const d = raw ? JSON.parse(raw) : null;
    if (d && SCOPE_KINDS.some(([k]) => k === d.kind) && typeof d.values === "string" && typeof d.end === "string" && typeof d.keepHours === "string" && typeof d.reason === "string") return d as StartForm;
  } catch { /* the draft is a convenience */ }
  void limits;
  return null;
}

function StartCard({ o, onStarted }: { o: CaptureOverview; onStarted: (w: WindowView) => void }) {
  const limits = o.settings;
  const qc = useQueryClient();
  const restored = useRef<StartForm | null | undefined>(undefined);
  if (restored.current === undefined) restored.current = readDraft(limits);
  const [f, setF] = useState<StartForm>(() => restored.current ?? { kind: "people", values: "", end: endDefault(limits), keepHours: String(limits.retentionHours), reason: "" });
  const [passwordAsked, setPasswordAsked] = useState(false);
  const set = (p: Partial<StartForm>) => setF((x) => ({ ...x, ...p }));
  const values = parseValues(f.values, f.kind);
  const reach = useReach(f.kind, values);
  const problems = startProblems(f, limits, Date.now());
  const erasedNow = f.kind === "people" ? reach.data?.erased ?? [] : [];
  const all = [...problems, ...erasedNow.map((e) => ({ field: "values", label: "people", message: `${e.value} was erased from capture on ${dateOf(e.at) || "a date that is not known"} by ${e.by || "an admin (not known)"}. Erased people are never captured again.` }))];

  const signIn = () => {
    try { sessionStorage.setItem(DRAFT, JSON.stringify(f)); } catch { /* the form is empty after the sign-in */ }
    window.location.assign(stepUpHref("/settings/capture"));
  };
  const start = useMutation({
    mutationFn: async () => {
      try { return await startWindow(startBody(f)); } catch (e) {
        if (e instanceof CaptureError && e.needsSignIn) { signIn(); return new Promise<never>(() => {}); }
        if (e instanceof CaptureError && e.needsPassword) { setPasswordAsked(true); return new Promise<never>(() => {}); }
        throw e instanceof CaptureError ? new ApiError(e.message, e.status) : e;
      }
    },
    onSuccess: (w) => { onStarted(w); setF((x) => ({ ...x, values: "", reason: "" })); qc.invalidateQueries({ queryKey: ["capture"] }); },
  });
  const form = useCreateForm({ problems: all, fields: ["values", "end", "keep", "reason"], mutation: start, values: f, send: () => {
    // A start needs a sign-in of the last 5 minutes: the page sends the admin there first and keeps the form for the way back.
    if (!o.access.fresh) { if (o.access.bootstrap) setPasswordAsked(true); else signIn(); return; }
    start.mutate();
  } });
  const kind = SCOPE_KINDS.find(([k]) => k === f.kind)!;
  const end = parseUTC(f.end);
  const length = end ? end - Date.now() : 0;
  return (
    <section className="space-y-3 rounded-md border border-line p-4" aria-labelledby="start-h" data-testid="capture-start">
      <h2 id="start-h" className="text-h2 font-semibold">Start a capture window</h2>
      {restored.current && <p role="status" className="text-small text-muted" data-testid="capture-draft-back">You signed in again. Check the form and press Start.</p>}
      <form {...form.form} className="space-y-3" aria-label="Start a capture window">
        <div role="group" aria-label="Scope kind" className="flex flex-wrap gap-1.5">
          {SCOPE_KINDS.map(([k, label]) => (
            <button key={k} type="button" aria-pressed={f.kind === k} onClick={() => set({ kind: k as ScopeKind })} data-testid={`kind-${k}`}
              className="rounded-full border border-line bg-surface px-3 py-1 text-small hover:bg-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent aria-pressed:border-accent-text aria-pressed:bg-selected aria-pressed:font-medium aria-pressed:text-accent-text max-md:min-h-11">{label}</button>
          ))}
        </div>
        <Field name="values" label={kind[2]} error={form.errors.values} hint={<>One value on each line, or separated by commas. <span data-testid="values-count">{values.length} of {MAX_VALUES}</span>.</>}>
          {(p) => <textarea {...p} rows={3} className={proseInputClass} value={f.values} onChange={(e) => set({ values: e.target.value })} spellCheck={false} autoComplete="off" />}
        </Field>
        <div className="grid gap-3 sm:grid-cols-2">
          <Field name="end" label="End (UTC)" error={form.errors.end} hint={`The window starts now and is at most ${hoursWords(limits.maxWindowHours)} long.${length > 0 ? ` This one is ${left(length)}.` : ""}`}>
            {(p) => <input {...p} className={proseInputClass} value={f.end} onChange={(e) => set({ end: e.target.value })} placeholder="2026-12-08 18:00" autoComplete="off" inputMode="numeric" />}
          </Field>
          <Field name="keep" label="Keep content (hours)" error={form.errors.keep} hint={`After each call. At most ${hoursWords(limits.maxRetentionHours)} (set in Helm).`}>
            {(p) => <input {...p} className={proseInputClass} value={f.keepHours} onChange={(e) => set({ keepHours: e.target.value })} inputMode="decimal" autoComplete="off" />}
          </Field>
        </div>
        <Field name="reason" label="Reason or case number" error={form.errors.reason} hint={`At most ${MAX_REASON} characters, on one line. ${f.reason.trim().length} used. It is stored with the window and shown to every admin.`}>
          {(p) => <input {...p} className={proseInputClass} value={f.reason} onChange={(e) => set({ reason: e.target.value })} autoComplete="off" maxLength={MAX_REASON + 50} />}
        </Field>
        <ReachNote r={reach.data} loading={reach.loading} />
        <div className={`${notice} border-line bg-surface`} data-testid="capture-sentences">
          <b>What is stored, and what is not</b>
          <ul className="grid list-disc gap-1 pl-5 text-small">
            <li>New prompt messages, answers, tool arguments and tool results of the calls in scope, in this time. Masked, then encrypted. Any admin can read and download them after a fresh sign-in.</li>
            {formSentenceList(limits.maxItemKB).map((s) => <li key={s}>{s}</li>)}
          </ul>
        </div>
        <div className={`${notice} border-warn bg-warn-soft`} data-testid="capture-masking"><span>{FORM_SENTENCES.masking}</span></div>
        <p className="text-small text-muted">{FORM_SENTENCES.alone}</p>
        {!o.access.fresh && (
          <p className="text-small" data-testid="capture-needs-fresh">
            {o.access.bootstrap ? "To start a window, you type the password of this account again." : "To start a window, you sign in again first. The page sends you to the sign-in and brings you back with the form as it is."}
          </p>
        )}
        {passwordAsked && <PasswordStep onDone={() => { setPasswordAsked(false); qc.invalidateQueries({ queryKey: ["capture"] }).then(() => start.mutate()); }} onCancel={() => setPasswordAsked(false)} />}
        <SubmitBar label={o.access.fresh ? "Start capture" : o.access.bootstrap ? "Type the password and start" : "Sign in again and start"} verb="start the window" pending={start.isPending} problems={all} formError={form.formError} />
      </form>
    </section>
  );
}

function useReach(kind: ScopeKind, values: string[]): { data?: Reach; loading: boolean } {
  const [state, setState] = useState<{ key: string; data?: Reach; failed?: boolean }>({ key: "" });
  const key = values.length > 0 && values.length <= MAX_VALUES ? JSON.stringify([kind, values]) : "";
  useEffect(() => {
    if (!key) return;
    let live = true;
    const t = setTimeout(() => {
      reachOf({ [kind]: values }).then((d) => live && setState({ key, data: d }), () => live && setState({ key, failed: true }));
    }, 400);
    return () => { live = false; clearTimeout(t); };
  }, [key]); // eslint-disable-line react-hooks/exhaustive-deps
  if (!key) return { loading: false };
  return state.key === key ? { data: state.data, loading: false } : { data: state.data, loading: true };
}

function ReachNote({ r, loading }: { r?: Reach; loading: boolean }) {
  return (
    <div className={`${notice} border-line bg-surface`} data-testid="capture-reach" aria-live="polite">
      <b>Expected reach (last 7 days of usage)</b>
      {loading ? <span className="text-muted">Counting…</span>
        : !r ? <span className="text-muted">Choose a scope to see how many calls it would have captured.</span>
        : !r.available ? <span className="text-muted">The usage figures are not available now.</span>
        : <span data-testid="reach-figure">{num(r.people ?? 0)} {r.people === 1 ? "person" : "people"} · {num(r.calls ?? 0)} {r.calls === 1 ? "call" : "calls"}</span>}
    </div>
  );
}

// ---- One window: /settings/capture/<name> (the address that notifications link to) ----

export function CaptureWindowPage() {
  const { name } = useParams({ strict: false }) as { name?: string };
  const { me, admin } = useAdmin();
  const q = useCaptureWindow(name ?? "", admin && !!name);
  const gone = q.error instanceof CaptureError && q.error.status === 404;
  return (
    <Shell crumb={<Crumbs items={[{ label: "Settings" }, { label: "Content capture", to: "/settings/capture" }, { label: name ?? "Window" }]} />}>
      <article className="max-w-4xl space-y-4 p-5" data-testid="capture-window-page">
        <TitleHeading>{name ?? "Window"}</TitleHeading>
        {me && !admin ? <p role="alert" data-testid="capture-forbidden">{forbiddenText("content capture")}</p>
          : gone ? <div className="space-y-2" data-testid="capture-window-missing"><p role="alert">There is no capture window with this name. It may be deleted, or the link may be wrong.</p><Link to="/settings/capture" className={back}>Back to Content capture</Link></div>
          : q.isError ? <ErrorWithRetry error={q.error} what="This window" onRetry={() => q.refetch()} />
          : !q.data ? <DetailSkeleton />
          : <div className="space-y-3"><div className="rounded-md border border-line p-3"><WindowSummary w={q.data} detail /></div>
              {q.data.state !== "Deleted" && q.data.calls > 0 && <DownloadContent window={q.data.name} label="Download the whole window" steps="every step with stored content, at most 2,000 steps and 64 MB" />}
              <p className="text-small text-muted">Captured sessions have the badge “Content captured” on the <Link to="/sessions" className={back}>Sessions</Link> page. Open one to read its content.</p>
              <Link to="/settings/capture" className={back}>Back to Content capture</Link></div>}
      </article>
    </Shell>
  );
}

