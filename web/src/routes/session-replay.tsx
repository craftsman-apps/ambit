import { useEffect, useRef, useState } from "react";
import { Link, useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { ApiError, useMe } from "@/api";
import { Crumbs, DetailSkeleton, ErrorWithRetry, Facts, TitleHeading } from "@/components/detail";
import { CaptureNotice, ContentPanel, DownloadContent } from "@/components/capture-content";
import { Shell } from "@/components/shell";
import { Button } from "@/components/ui/button";
import { Badge, LockBadge, MiniBar, Strip, Swatch } from "@/components/viz";
import { useOpened } from "@/components/sessions-nav";
import { useSession } from "@/lib/sessions-data";
import { forbiddenText } from "@/lib/detail";
import { bytes } from "@/lib/savings";
import {
  FILTERS, counts, groupLabel, guardBadges, length, logPercent, matches, ms, num, outcomeWords, range, readAll, readReplay, refusalWords, replayApi, sinceStart,
  sourceWords, stepKeys, stepKind, stepWhat, strip, took, valueLabel, withheldWords, isModel, isRefused, isFailed,
  type Step, type StepFilter,
} from "@/lib/sessions";

// Evidence / Sessions / one session (0.8.0, P3; design 4, screen 2): the steps of one session as a timeline. Metadata only: the times,
// the model or the tool, the outcome and the reason, the time taken, the size and the guard's marks. The address holds the group, the value
// and the start time (the value is base64url text, never a key) and the state of the switch "Show all calls of this agent in this time".
// Places for P6 are marked in the code: the "Download content" button and the content panel inside a step.

const STEP_PAGE = 100; // steps drawn at a time: a session of 5,000 steps is never drawn at once
const identityWords: Record<string, string> = { key: "Personal or agent key", "service account": "Service account key", jwt: "Sign-in token", "invalid key": "Invalid key" };
const back = "text-accent-text underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-text";

export function SessionReplayPage() {
  const opened = useOpened();
  const me = useMe().data;
  const admin = me?.role === "admin";
  const p = useParams({ strict: false }) as { group?: string; value?: string; start?: string };
  const rawAll = (useSearch({ strict: false }) as { all?: string }).all;
  const all = readAll(rawAll);
  const navigate = useNavigate();
  const parsed = readReplay(p.group ?? "", p.value ?? "", p.start ?? "");
  const replay = "replay" in parsed ? parsed.replay : undefined;
  const apiAddr = replay ? replayApi(replay, false).replace(/\?.*$/, "") : "";
  const fromList = useRef(opened.address === apiAddr);

  // A key in the address is never kept: the address is replaced by the list's, and the list says why.
  const keyInAddress = "problem" in parsed && parsed.problem.startsWith("A key value");
  useEffect(() => {
    if (!keyInAddress) return;
    opened.note = "A key value was in the address of a session. It was removed: a key is never accepted here.";
    navigate({ to: "/sessions", search: {} as never, replace: true });
  }, [keyInAddress]); // eslint-disable-line react-hooks/exhaustive-deps

  // Only all=0 and all=1 mean something. Any other value (a pasted key above all) is removed from the address at once.
  const badAll = rawAll !== undefined && rawAll !== "0" && rawAll !== "1";
  useEffect(() => {
    if (badAll) navigate({ search: { all: undefined } as never, replace: true });
  }, [badAll]); // eslint-disable-line react-hooks/exhaustive-deps
  const res = useSession(replay, all, admin);
  const listSearch = (() => { try { return JSON.parse(opened.list || "{}"); } catch { return {}; } })();
  // Esc leaves the replay as Back does, and the card that was opened gets the focus on the list. An Esc that something else used (the menu
  // closes a layer or a tooltip with it, a drawer or a dialog too) calls preventDefault on the way up; this listener is on window, after them.
  useEffect(() => {
    const esc = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented || /^(INPUT|SELECT|TEXTAREA)$/.test((e.target as HTMLElement).tagName)) return;
      opened.address = apiAddr;
      if (fromList.current) window.history.back(); else navigate({ to: "/sessions", search: listSearch });
    };
    window.addEventListener("keydown", esc);
    return () => window.removeEventListener("keydown", esc);
  }, [apiAddr]); // eslint-disable-line react-hooks/exhaustive-deps

  const name = replay ? valueLabel(replay.group, replay.value) : "Session";
  const crumb = <Crumbs items={[{ label: "Evidence" }, { label: "Sessions", to: "/sessions", search: listSearch }, { label: name }]} />;
  const toList = <Link to="/sessions" search={listSearch} className={back}>Back to Sessions</Link>;

  let body;
  if (me && !admin) body = <p role="alert" data-testid="replay-forbidden">{forbiddenText("Sessions")}</p>;
  else if ("problem" in parsed) body = <div className="space-y-2" data-testid="replay-bad-address"><TitleHeading>Session</TitleHeading><p role="alert">{parsed.problem}</p>{toList}</div>;
  else if (res.isError && res.error instanceof ApiError && res.error.status === 404)
    body = <div className="space-y-2" data-testid="replay-not-found"><TitleHeading>{name}</TitleHeading><p role="alert">No session starts at this time. The calls may be older than the retention of the audit records, or the link may be wrong.</p>{toList}</div>;
  else if (res.isError) body = <div className="space-y-2"><TitleHeading>{name}</TitleHeading><ErrorWithRetry error={res.error} what="Sessions" onRetry={() => res.refetch()} />{toList}</div>;
  else if (!res.data) body = <DetailSkeleton />;
  else body = <Replay key={replay!.seg + replay!.start} a={res.data} seg={replay!.seg} all={all} busy={res.isPlaceholderData} setAll={(v) => navigate({ search: { all: v ? undefined : "0" } as never, replace: true })} />;

  return (
    <Shell crumb={crumb}>
      <article className="max-w-4xl space-y-4 p-5" data-testid="session-replay">{body}</article>
    </Shell>
  );
}

type Answer = NonNullable<ReturnType<typeof useSession>["data"]>;

function Replay({ a, seg, all, busy, setAll }: { a: Answer; seg: string; all: boolean; busy: boolean; setAll: (v: boolean) => void }) {
  const own = a.steps.filter((s) => s.inSession !== false); // the session itself; the rest is the same actor's other calls (the switch)
  const others = a.steps.length - own.length;
  const head = own[0] ?? a.steps[0];
  const [filter, setFilter] = useState<StepFilter>("all");
  const [shown, setShown] = useState(STEP_PAGE);
  const grew = useRef(0); // the step that gets the focus after "Show more": the button may go away when the last steps are drawn
  useEffect(() => { setShown(STEP_PAGE); grew.current = 0; }, [filter, a]);
  useEffect(() => { if (grew.current > 0) { (document.querySelectorAll("[data-testid=step]")[grew.current] as HTMLElement | undefined)?.focus(); grew.current = 0; } }, [shown]);
  const [note, setNote] = useState("");
  const [link, setLink] = useState("");

  const dur = ms(a.end) - ms(a.start);
  const m = own.filter(isModel).length, t = own.filter((s) => s.kind === "mcp").length;
  const refused = own.filter(isRefused).length, failed = own.filter(isFailed).length, would = own.filter((s) => s.outcome === "would-refuse").length, ok = own.length - refused - failed - would;
  const tin = own.reduce((n, s) => n + s.inputTokens, 0), tout = own.reduce((n, s) => n + s.outputTokens, 0);
  const cs = own.find((s) => s.clientSession)?.clientSession;
  const c = counts(a.steps);
  const keys = stepKeys(a.steps); // computed on all steps: a filter or the switch does not change the key of a step
  const list = a.steps.map((s, i) => ({ s, key: keys[i] })).filter((x) => matches(filter, x.s));
  const maxMs = Math.max(0, ...a.steps.map((s) => s.durationMs)), maxTok = Math.max(0, ...a.steps.map((s) => s.inputTokens + s.outputTokens));
  const segs = strip(a.steps);
  const title = valueLabel(a.group, a.value);
  const windows = [...new Set(a.steps.filter((s) => s.captured && s.captureWindow).map((s) => s.captureWindow as string))];

  // The link is this page's own address: the group, the value, the start time and the switch. It never holds a key value (a key ID may be there).
  const copy = async () => {
    // Built from the state, never from the address bar: only the group, the name, the start time and the switch are in it.
    const url = `${window.location.origin}/sessions/${a.group}/${seg}/${a.start}${all ? "" : "?all=0"}`;
    setLink(url);
    try { await navigator.clipboard.writeText(url); setNote("Link copied."); setLink(""); } catch { setNote("The browser did not copy the link. Select it below and copy it."); }
  };

  return (
    <div aria-busy={busy || undefined}>
      <header className="mb-3">
        <TitleHeading>{title}</TitleHeading>
        <p className="text-muted">{groupLabel(a.group)} · {sourceWords(head?.sessionSource ?? "")}{cs && <> <code className="font-mono text-small">{cs}</code></>}</p>
      </header>

      <div className="rounded-md border border-line bg-surface p-3" data-testid="replay-facts">
        <Facts className="mb-0" items={[
          ["Time (UTC)", <><span className="font-mono">{range(a.start, a.end)}</span> ({length(dur)})</>],
          ["Steps", <><span data-testid="replay-steps">{num(own.length)}: {num(m)} model calls, {num(t)} tool calls</span>
            <MiniBar className="mt-1 max-w-md" parts={[{ value: m, tone: "model" }, { value: t, tone: "tool" }]} max={own.length} label={`${num(m)} model calls, ${num(t)} tool calls of ${num(own.length)} steps`} /></>],
          ["Outcome", <><span><span className={refused ? "font-medium text-bad" : ""}>{num(refused)} refused</span>, <span className={failed ? "text-warn" : ""}>{num(failed)} failed</span>{would > 0 && <>, <span className="text-warn">{num(would)} would be refused (audit-only mode)</span></>}, {num(ok)} OK</span>
            <MiniBar className="mt-1 max-w-md" parts={[{ value: ok, tone: "model" }, { value: would, tone: "quiet" }, { value: refused, tone: "bad" }, { value: failed, tone: "warn" }]} max={own.length} label={`${num(ok)} OK, ${would > 0 ? `${num(would)} would be refused, ` : ""}${num(refused)} refused, ${num(failed)} failed of ${num(own.length)} steps`} /></>],
          ["Tokens", <>{tin + tout > 0 ? <><span data-testid="replay-tokens">{num(tin)} in · {num(tout)} out</span>
            <MiniBar className="mt-1 max-w-md" parts={[{ value: tin, tone: "model" }, { value: tout, tone: "tool" }]} max={tin + tout} label={`${num(tin)} input and ${num(tout)} output tokens`} /></> : "None: no model calls"}</>],
          ["Who", <>{[head?.agent && `Agent ${head.agent}`, head?.email && head.email].filter(Boolean).join(" · ") || "Unknown caller"}</>],
          ["Called with", <>{[identityWords[head?.identity ?? ""] ?? "", head?.keyId && `key ${head.keyId}`, head?.ingress && `${head.ingress} entrance`].filter(Boolean).join(" · ") || "No credential"}</>],
        ]} />
      </div>

      {windows.length > 0 && <CaptureNotice windows={windows} />}

      <div className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-2" data-testid="replay-actions">
        {windows.map((w) => <DownloadContent key={w} window={w} session={`${a.group}/${seg}/${a.start}`} label="Download content"
          steps={`${num(own.filter((s) => s.captureWindow === w).length)} of ${num(own.length)} steps have content`} />)}
        <Button type="button" variant="outline" className="w-auto" onClick={copy}>Copy link</Button>
        <label className="flex items-center gap-2 max-md:min-h-11">
          <input type="checkbox" checked={all} onChange={(e) => setAll(e.target.checked)} className="size-4 accent-[var(--color-accent)]" data-testid="replay-all" />
          Show all calls of this agent in this time
        </label>
      </div>
      <p role="status" className="mt-1 text-small text-muted" data-testid="replay-note">{note}</p>
      {link && <input readOnly value={link} aria-label="Link to this session" onFocus={(e) => e.currentTarget.select()} className="mt-1 w-full rounded-md border border-line bg-surface px-2.5 py-1.5 font-mono text-small max-md:min-h-11" data-testid="replay-link" />}
      <p className="mt-1 text-small text-muted">The link holds the group, the name and the start time of the session, never a key. It opens only for admins.
        {all && (others > 0
          ? <> <span data-testid="replay-others">Showing {num(a.steps.length)} calls: {num(own.length)} of this session and {num(others)} of the same agent&apos;s other sessions in these minutes.</span></>
          : <> <span data-testid="replay-others">The agent made no calls outside this session in these minutes.</span></>)}
        {!all && <> Only the calls of this session are shown. Many agent programs send their session ID on model calls only, so their tool calls can be in another session: switch on “Show all calls of this agent in this time”.</>}
      </p>
      {a.truncated && <p role="status" className="mt-2 rounded-md border border-warn bg-warn-soft p-2.5" data-testid="replay-truncated">This session has more than 5,000 calls. The first 5,000 are shown.</p>}

      <section className="mt-4 grid gap-2 rounded-md border border-line bg-surface p-3" aria-labelledby="strip-h">
        <div className="flex flex-wrap items-baseline justify-between gap-2"><h2 id="strip-h" className="text-h2 font-semibold">Steps by time taken</h2><span className="font-mono text-label uppercase text-muted">{num(a.steps.length)} steps, in order</span></div>
        <Strip segs={segs} label={`${num(a.steps.length)} steps in order. A step is wider when it took longer. ${num(c.refused)} refused, ${num(a.steps.filter(isFailed).length)} failed.`} />
        <div className="flex flex-wrap gap-x-4 gap-y-1 text-small text-muted" aria-label="Colour key">
          <span><Swatch tone="model" />model call</span><span><Swatch tone="tool" />tool call</span><span><Swatch tone="bad" />refused ✕</span><span><Swatch tone="warn" />failed !</span>
        </div>
        <p className="text-small text-muted">Each step is one segment, in the order it ran. Width follows the time taken on a log scale, so a 3 ms step and a 3 s step both stay visible.{segs.length < a.steps.length ? ` With more than 120 steps a segment is a run of steps.` : ""} Hover a segment for its details.</p>
      </section>

      <div role="group" aria-label="Show steps" className="mt-4 flex gap-1.5 overflow-x-auto pb-0.5">
        {FILTERS.map(([id, label]) => (
          <button key={id} type="button" aria-pressed={filter === id} onClick={() => setFilter(id)} data-testid={`filter-${id}`}
            className="whitespace-nowrap rounded-full border border-line bg-surface px-3 py-1 text-small hover:bg-hover focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent aria-pressed:border-accent-text aria-pressed:bg-selected aria-pressed:font-medium aria-pressed:text-accent-text max-md:min-h-11">
            {label} {num(c[id])}
          </button>
        ))}
      </div>

      {list.length === 0 ? <p className="mt-3 text-muted" data-testid="replay-no-steps">No steps match this filter.</p> : (
        <ol aria-label="Steps in order" data-testid="timeline"
          className="relative mt-3 pl-[18px] before:absolute before:bottom-2 before:left-[5px] before:top-2 before:w-0.5 before:bg-line before:content-['']">
          {list.slice(0, shown).map((x) => <StepItem key={x.key} s={x.s} start={a.start} maxMs={maxMs} maxTok={maxTok} />)}
        </ol>
      )}
      <p className="mt-1 text-small text-muted">Mini bars in a step: time taken on the same log scale as above (longest {took(maxMs)}); tokens up to {num(maxTok)}, input in blue and output in teal.</p>
      <div className="mt-2 flex flex-wrap items-center justify-between gap-2">
        <span className="text-small text-muted" data-testid="replay-shown">{num(Math.min(shown, list.length))} of {num(list.length)} steps</span>
        {list.length > shown && <Button type="button" variant="outline" className="w-auto" onClick={() => { grew.current = shown; setShown(shown + STEP_PAGE); }}>Show {num(Math.min(STEP_PAGE, list.length - shown))} more</Button>}
      </div>
    </div>
  );
}

const dot: Record<string, string> = {
  model: "before:border-viz-1-edge", tool: "before:rounded-sm before:border-viz-2-edge", bad: "before:border-viz-bad-edge before:bg-viz-bad", warn: "before:border-viz-warn-edge before:bg-viz-warn",
};
function StepItem({ s, start, maxMs, maxTok }: { s: Step; start: string; maxMs: number; maxTok: number }) {
  const tone = isRefused(s) ? "bad" : isFailed(s) ? "warn" : s.kind === "mcp" ? "tool" : "model";
  const why = refusalWords(s);
  const withheld = s.guard?.withheld ? withheldWords(s.guard.withheld.reason) : undefined;
  const tok = s.inputTokens + s.outputTokens;
  return (
    <li className={`relative pb-3 outline-none focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent before:absolute before:-left-[18px] before:top-3.5 before:size-3 before:rounded-full before:border-2 before:bg-surface before:content-[''] ${dot[tone]}`} data-testid="step" data-kind={s.kind} data-outcome={s.outcome} tabIndex={-1}>
      <div className="grid gap-1 rounded-md border border-line bg-surface px-2.5 py-2">
        <div className="flex items-baseline justify-between gap-2">
          <span className="font-medium [overflow-wrap:anywhere]" data-testid="step-what"><span className="mr-1.5 font-mono text-label font-normal uppercase text-muted">{stepKind(s)}</span>{stepWhat(s)}</span>
          <span className="whitespace-nowrap font-mono text-small text-muted" title={`${s.time} UTC`} data-testid="step-time">{sinceStart(s.time, start)}</span>
        </div>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-small text-muted">
          <span className={isRefused(s) ? "font-medium text-bad" : isFailed(s) ? "text-warn" : ""} data-testid="step-outcome">{outcomeWords(s)}</span>
          {s.durationMs > 0 && <span>{took(s.durationMs)} <MiniBar small parts={[{ value: logPercent(s.durationMs, maxMs), tone: isRefused(s) ? "bad" : isFailed(s) ? "warn" : s.kind === "mcp" ? "tool" : "model" }]} max={100} label={`Time taken ${took(s.durationMs)}, scale ${took(maxMs)}`} /></span>}
          {tok > 0 && <span data-testid="step-tokens">{num(s.inputTokens)} in · {num(s.outputTokens)} out tokens <MiniBar small parts={[{ value: s.inputTokens, tone: "model" }, { value: s.outputTokens, tone: "tool" }]} max={maxTok} label={`${num(s.inputTokens)} input, ${num(s.outputTokens)} output tokens, scale ${num(maxTok)}`} /></span>}
          {s.requestBytes > 0 && <span>request {bytes(s.requestBytes)}</span>}
          {s.inSession === false && <Badge title="This call belongs to another session of the same agent">other session</Badge>}
          {guardBadges(s).map((b) => <Badge key={b}>{b}</Badge>)}
          {s.captured && <LockBadge />}
        </div>
        {why && <p className="text-small text-bad" data-testid="step-why">{why}{s.refusal && <> <Badge tone="bad">{s.refusal}</Badge></>}</p>}
        {!why && withheld && <p className="text-small text-warn">{withheld}</p>}
        {s.captured && s.captureWindow && s.spanId && <ContentPanel window={s.captureWindow} step={s.spanId} />}
      </div>
    </li>
  );
}
