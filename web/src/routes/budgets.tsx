import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { isProposed, sendJSON, useBudgets, useConfig, useMe, type BudgetLimit, type BudgetView, type PullRequest } from "@/api";
import { Button } from "@/components/ui/button";
import { PullRequestNotice } from "@/components/pull-request";
import { Shell, Status } from "@/components/shell";
import { limitText, limitTitle, useText } from "@/lib/budgets";
import { when } from "@/lib/capture";

type BudgetInput = { name?: string; group: string; groupRequestsPerDay: number | null; userRequestsPerDay: number | null;
  groupDollarsPerDay: string; userDollarsPerDay: string; groupDollarsPerWeek: string; userDollarsPerWeek: string; groupDollarsPerMonth: string; userDollarsPerMonth: string;
  groupRequestsPerMinute: number | null; userRequestsPerMinute: number | null; version?: string; alertAtPercent?: number[] };

// The most limits the gateway takes in all; each set field of each Budget is one (docs/budgets.md, "How many limits fit").
const PLACES = 16;
const count = (n: number) => `${n} ${n === 1 ? "limit" : "limits"}`;

const field = "w-full rounded-md border border-line bg-surface px-2.5 py-1.5 text-body outline-none focus:border-accent";
// A Kubernetes name from a group name: "ML Research/EU" -> "ml-research-eu".
const nameFor = (g: string) => g.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 63) || "budget";

// The used part of one limit: the meter, the percent and the amounts. Shared with the person's own budget card.
export function Used({ l, used, percent }: { l: Pick<BudgetLimit, "kind" | "limit">; used: number; percent: number }) {
  const tone = percent >= 100 ? "bg-bad" : percent >= 80 ? "bg-warn" : "bg-accent";
  const width = Math.min(100, percent);
  return (
    <span className="inline-flex flex-wrap items-center gap-2">
      <span className="block h-1.5 w-32 overflow-hidden rounded-full bg-line-soft" role="meter" aria-valuenow={width} aria-valuemin={0} aria-valuemax={100} aria-label={`${percent}% used`}>
        <span className={`block h-full ${tone}`} style={{ width: `${width}%` }} />
      </span>
      <span className="font-mono text-small tabular-nums">{percent}%</span>
      <span className="font-mono text-small tabular-nums">{useText(l, used)}</span>
    </span>
  );
}

// A reset time also in the reader's own time.
export const yours = (t: string) => new Date(t).toLocaleString("en-US", { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
const SHOWN = 5; // the people who used most; the others open on request

// What a Budget's limits need to be read with: why it is not enforced, and that the counts are not there.
export function BudgetNotes({ b }: { b: Pick<BudgetView, "ready" | "message" | "countsMissing"> }) {
  return (
    <>
      {b.ready === "False" && <p className="mb-2 text-small text-bad">{b.message}</p>}
      {b.countsMissing && <p className="mb-2 text-small text-warn">Use is unavailable (the counter store is not reachable).</p>}
    </>
  );
}

// One limit of a Budget: who it is for, what is used of it and when it starts again. With onePerson, the limit holds the
// use of the person whose page it is on, and no list of people.
export function Limit({ l, missing, onePerson }: { l: BudgetLimit; missing: boolean; onePerson?: boolean }) {
  const users = l.users ?? [];
  const unknown = !!l.unknown;
  const person = (u: (typeof users)[number]) => (
    <li key={u.email} className="flex flex-wrap items-center justify-between gap-2"><span className="break-all">{u.email}</span><Used l={l} used={u.used} percent={u.percent} /></li>
  );
  const people = <>
    <ul className="space-y-1">{users.slice(0, SHOWN).map(person)}</ul>
    {users.length > SHOWN && (
      <details>
        <summary className="cursor-pointer text-small text-accent-text">{users.length - SHOWN} more {users.length - SHOWN === 1 ? "person" : "people"}</summary>
        <ul className="mt-1 space-y-1">{users.slice(SHOWN).map(person)}</ul>
      </details>
    )}
  </>;
  return (
    <li className="space-y-1 py-2" data-testid="limit">
      <h3 className="font-medium">{limitTitle(l)}</h3>
      {l.per === "group" || onePerson
        ? <div>{l.used != null && !missing ? <Used l={l} used={l.used} percent={l.percent ?? 0} /> : <span className="text-small text-muted">{limitText(l)}{(missing || unknown || onePerson) && ", use not known"}</span>}</div>
        : <>
            {!missing && users.length > 0 && people}
            {missing ? <p className="text-small text-muted" data-testid="limit-unknown">Use not known.</p>
              : unknown ? <p className="text-small text-muted" data-testid="limit-unknown">The use of somebody is not known.</p>
              : users.length === 0 ? <p className="text-small text-muted">Nobody has used it in this window.</p> : null}
          </>}
      <p className="text-small text-muted">Resets {when(l.resetsAt)} ({yours(l.resetsAt)} your time).{l.countedSince && ` Counted since ${when(l.countedSince)}.`}</p>
    </li>
  );
}

// The Budgets form: a new budget (no `editing`) or a change to one.
function BudgetForm({ editing, onDone }: { editing?: BudgetView; onDone: () => void }) {
  const qc = useQueryClient();
  const repository = useConfig().data?.repository;
  const [group, setGroup] = useState(editing?.group ?? "");
  const [groupLimit, setGroupLimit] = useState(editing?.groupLimit?.toString() ?? "");
  const [userLimit, setUserLimit] = useState(editing?.userLimit?.toString() ?? "");
  const [groupDollars, setGroupDollars] = useState(editing?.groupDollarLimit ?? "");
  const [userDollars, setUserDollars] = useState(editing?.userDollarLimit ?? "");
  const [groupWeek, setGroupWeek] = useState(editing?.groupWeekDollarLimit ?? "");
  const [userWeek, setUserWeek] = useState(editing?.userWeekDollarLimit ?? "");
  const [groupMonth, setGroupMonth] = useState(editing?.groupMonthDollarLimit ?? "");
  const [userMonth, setUserMonth] = useState(editing?.userMonthDollarLimit ?? "");
  const [groupMinute, setGroupMinute] = useState(editing?.groupMinuteLimit?.toString() ?? "");
  const [userMinute, setUserMinute] = useState(editing?.userMinuteLimit?.toString() ?? "");
  const [alertAt, setAlertAt] = useState(editing?.alertAtPercent?.join(", ") ?? "");
  const [pr, setPR] = useState<PullRequest | null>(null);
  const [openedOn] = useState(editing?.version); // the budget's version when this form was opened; the server refuses a save after a change (409)
  const num = (v: string) => (v.trim() === "" ? null : Number(v));
  // The gateway's places: what this form takes, and what the other Budgets take. A save that does not raise the number goes through.
  const own = [groupLimit, userLimit, groupDollars, userDollars, groupWeek, userWeek, groupMonth, userMonth, groupMinute, userMinute].filter((v) => v.trim() !== "").length;
  const others = (useBudgets().data ?? []).filter((b) => b.name !== editing?.name).reduce((n, b) => n + (b.places ?? 0), 0);
  const needs = others + own;
  const over = needs > PLACES && needs > others + (editing?.places ?? 0);
  const left = PLACES - needs;
  const save = useMutation({
    mutationFn: () => {
      const alerts = alertAt.split(",").map((x) => x.trim()).filter(Boolean).map(Number);
      const body: BudgetInput = { group: group.trim(), groupRequestsPerDay: num(groupLimit), userRequestsPerDay: num(userLimit),
        groupDollarsPerDay: groupDollars.trim(), userDollarsPerDay: userDollars.trim(),
        groupDollarsPerWeek: groupWeek.trim(), userDollarsPerWeek: userWeek.trim(), groupDollarsPerMonth: groupMonth.trim(), userDollarsPerMonth: userMonth.trim(),
        groupRequestsPerMinute: num(groupMinute), userRequestsPerMinute: num(userMinute), ...(editing ? { version: openedOn } : {}),
        ...(alerts.length ? { alertAtPercent: alerts } : {}) };
      return editing ? sendJSON("PUT", `/api/budgets/${encodeURIComponent(editing.name)}`, body)
        : sendJSON("POST", "/api/budgets", { ...body, name: nameFor(group) });
    },
    onSuccess: (res) => { qc.invalidateQueries({ queryKey: ["budgets"] }); if (isProposed(res)) setPR(res.pullRequest); else onDone(); },
  });
  if (pr) return <PullRequestNotice pr={pr} repository={repository} onDone={onDone} />;
  return (
    <form className="space-y-3 rounded-md border border-line p-4" onSubmit={(e) => { e.preventDefault(); save.mutate(); }} aria-label={editing ? `Change budget for ${editing.group}` : "New budget"}>
      <h2 className="font-semibold">{editing ? `Change the budget for ${editing.group}` : "New budget"}</h2>
      <label className="block"><span className="mb-1 block text-muted">Group (as your identity provider names it)</span>
        <input id="budget-group" className={field} value={group} onChange={(e) => setGroup(e.target.value)} placeholder="eng" required disabled={!!editing} /></label>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="block"><span className="mb-1 block text-muted">Whole group, requests per day</span>
          <input id="budget-group-limit" type="number" min={1} className={field} value={groupLimit} onChange={(e) => setGroupLimit(e.target.value)} placeholder="no limit" /></label>
        <label className="block"><span className="mb-1 block text-muted">Each person, requests per day</span>
          <input id="budget-user-limit" type="number" min={1} className={field} value={userLimit} onChange={(e) => setUserLimit(e.target.value)} placeholder="no limit" /></label>
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="block"><span className="mb-1 block text-muted">Group dollars per day</span>
          <input id="budget-group-dollars" inputMode="decimal" className={field} value={groupDollars} onChange={(e) => setGroupDollars(e.target.value)} placeholder="no limit" /></label>
        <label className="block"><span className="mb-1 block text-muted">Per person dollars per day</span>
          <input id="budget-user-dollars" inputMode="decimal" className={field} value={userDollars} onChange={(e) => setUserDollars(e.target.value)} placeholder="no limit" /></label>
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="block"><span className="mb-1 block text-muted">Group dollars per week</span>
          <input id="budget-group-week" inputMode="decimal" className={field} value={groupWeek} onChange={(e) => setGroupWeek(e.target.value)} placeholder="no limit" /></label>
        <label className="block"><span className="mb-1 block text-muted">Per person dollars per week</span>
          <input id="budget-user-week" inputMode="decimal" className={field} value={userWeek} onChange={(e) => setUserWeek(e.target.value)} placeholder="no limit" /></label>
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="block"><span className="mb-1 block text-muted">Group dollars per month</span>
          <input id="budget-group-month" inputMode="decimal" className={field} value={groupMonth} onChange={(e) => setGroupMonth(e.target.value)} placeholder="no limit" /></label>
        <label className="block"><span className="mb-1 block text-muted">Per person dollars per month</span>
          <input id="budget-user-month" inputMode="decimal" className={field} value={userMonth} onChange={(e) => setUserMonth(e.target.value)} placeholder="no limit" /></label>
      </div>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="block"><span className="mb-1 block text-muted">Whole group, requests per minute</span>
          <input id="budget-group-minute" type="number" min={1} max={1000000} className={field} value={groupMinute} onChange={(e) => setGroupMinute(e.target.value)} placeholder="no limit" /></label>
        <label className="block"><span className="mb-1 block text-muted">Each person, requests per minute</span>
          <input id="budget-user-minute" type="number" min={1} max={1000000} className={field} value={userMinute} onChange={(e) => setUserMinute(e.target.value)} placeholder="no limit" /></label>
      </div>
      <label className="block"><span className="mb-1 block text-muted">Alert at percent of a group day, week or month limit (1 to 3 whole numbers, comma separated; empty means 80, 100)</span>
        <input id="budget-alert-percent" className={field} value={alertAt} onChange={(e) => setAlertAt(e.target.value)} placeholder="80, 100" /></label>
      <p className={`text-small ${over ? "text-bad" : "text-muted"}`} role="status" data-testid="places">
        {over ? `The gateway takes ${PLACES} limits in all. This change needs ${needs}. Remove ${count(needs - PLACES)} first.`
          : `This Budget uses ${count(own)}. Other Budgets use ${others} of ${PLACES}. ${left <= 0 ? "None are" : left === 1 ? "1 is" : `${left} are`} left.`}
      </p>
      <p className="text-small text-muted">Set at least one. Each field uses one of the gateway's {PLACES} limits. Days, weeks and months are UTC, and a week starts on Monday. Over a limit the gateway answers 429; every replica shares the same count.
        A daily request counts after its answer; a request per minute counts when it arrives, also when it is then refused.
        Dollars are estimated from model prices. A month counts in steps of $0.0001, so it can differ a little from the day and the week for cheap answers. Once spending is above a limit, new requests are refused; answers already started still finish and are charged. Embeddings count as requests but are not charged, and models without a price are refused to the group.</p>
      {save.isError && <p className="text-bad" role="alert">{save.error.message}</p>}
      <div className="flex gap-2">
        <Button type="submit" className="w-auto" disabled={save.isPending}>{editing ? "Save" : "Add budget"}</Button>
        <Button type="button" variant="outline" className="w-auto" onClick={onDone}>Cancel</Button>
      </div>
    </form>
  );
}

// Budgets (journey A3): each group's limits and how much of them is used.
export function BudgetsPage() {
  const q = useBudgets({ refetchInterval: 30_000 });
  const qc = useQueryClient();
  const me = useMe().data;
  const gitops = useConfig().data?.mode === "gitops";
  const repository = useConfig().data?.repository;
  const [form, setForm] = useState<"new" | BudgetView | null>(null);
  const [pr, setPR] = useState<PullRequest | null>(null);
  const [confirm, setConfirm] = useState<string | null>(null);
  const remove = useMutation({
    mutationFn: (name: string) => sendJSON("DELETE", `/api/budgets/${encodeURIComponent(name)}`),
    onSuccess: (res) => { setConfirm(null); qc.invalidateQueries({ queryKey: ["budgets"] }); if (isProposed(res)) setPR(res.pullRequest); },
  });
  const admin = me?.role === "admin";
  // A second Budget of a group governs it when the first one by name is removed.
  const otherOf = (b: BudgetView) => q.data?.filter((o) => o.group === b.group && o.name !== b.name).map((o) => o.name).sort()[0];
  return (
    <Shell crumb="Govern / Budgets">
      <section className="max-w-4xl space-y-4 p-5">
        <div className="flex items-start justify-between gap-4">
          <div>
            <h1 className="text-h1 font-semibold tracking-tight">Budgets</h1>
            <p className="text-muted">Limits on LLM requests and estimated dollars, for each group and for each person in it. Over a limit the gateway answers 429 until that limit resets. Days, weeks and months are UTC, and a week starts on Monday.</p>
          </div>
          {admin && !form && <Button className="w-auto shrink-0" onClick={() => setForm("new")}>New budget</Button>}
        </div>
        {form && <BudgetForm key={form === "new" ? "new" : form.name} editing={form === "new" ? undefined : form} onDone={() => setForm(null)} />}
        {pr && <PullRequestNotice pr={pr} repository={repository} onDone={() => setPR(null)} />}
        {remove.isError && <p className="text-bad" role="alert">{remove.error.message}</p>}
        {q.isError && <p className="text-bad" role="alert">{q.error.message}</p>}
        {q.data?.length === 0 && !form && <p className="text-muted">No budgets yet. Groups without a budget have no limit.{admin && " Add one with New budget."}</p>}
        {q.data?.map((b) => (
          <div key={b.name} className="rounded-md border border-line p-4" data-testid={`budget-${b.group}`}>
            <div className="mb-2 flex flex-wrap items-center justify-between gap-3">
              <h2 className="min-w-0 break-all font-semibold">{b.group}{b.name !== b.group && <span className="ml-1.5 font-mono text-small font-normal text-muted">{b.name}</span>}</h2>
              <span className="flex items-center gap-3">
                <Status ready={b.ready} text={b.ready === "True" ? "Enforced" : undefined} />
                {admin && (b.gitManaged && !gitops
                  ? <span className="text-small text-muted">Managed in Git</span>
                  : <>
                      <Button variant="outline" className="w-auto" onClick={() => setForm(b)}>Edit</Button>
                      <Button variant="outline" className="w-auto" onClick={() => setConfirm(b.name)}>Delete</Button>
                    </>)}
              </span>
            </div>
            {confirm === b.name && (
              <div className="mb-3 flex flex-wrap items-center gap-2 rounded-md border border-bad p-2" role="alert">
                <span className="min-w-0 break-all">Remove the budget for {b.group}? {otherOf(b) ? `The budget ${otherOf(b)} then takes over.` : "The group will have no limit."}</span>
                <Button className="w-auto" disabled={remove.isPending} onClick={() => remove.mutate(b.name)}>Remove budget</Button>
                <Button variant="outline" className="w-auto" onClick={() => setConfirm(null)}>Keep it</Button>
              </div>
            )}
            <BudgetNotes b={b} />
            <ul className="divide-y divide-line-soft">
              {(b.limits ?? []).map((l) => <Limit key={`${l.window}-${l.kind}-${l.per}`} l={l} missing={!!b.countsMissing} />)}
            </ul>
          </div>
        ))}
      </section>
    </Shell>
  );
}
