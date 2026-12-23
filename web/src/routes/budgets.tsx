import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { isProposed, sendJSON, useBudgets, useConfig, useMe, type BudgetView, type PullRequest } from "@/api";
import { Button } from "@/components/ui/button";
import { PullRequestNotice } from "@/components/pull-request";
import { Shell, Status } from "@/components/shell";

type BudgetInput = { name?: string; group: string; groupRequestsPerDay: number | null; userRequestsPerDay: number | null;
  groupDollarsPerDay: string; userDollarsPerDay: string; groupRequestsPerMinute: number | null; userRequestsPerMinute: number | null; version?: string; alertAtPercent?: number[] };

const field = "w-full rounded-md border border-line bg-surface px-2.5 py-1.5 text-body outline-none focus:border-accent";
// A Kubernetes name from a group name: "ML Research/EU" -> "ml-research-eu".
const nameFor = (g: string) => g.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 63) || "budget";

function Bar({ used, limit }: { used: number; limit: number }) {
  const pct = Math.min(100, Math.round((used / limit) * 100));
  const tone = pct >= 100 ? "bg-bad" : pct >= 80 ? "bg-warn" : "bg-accent";
  return (
    <span className="inline-flex items-center gap-2">
      <span className="block h-1.5 w-32 overflow-hidden rounded-full bg-line-soft" role="meter" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label={`${pct}% used`}>
        <span className={`block h-full ${tone}`} style={{ width: `${pct}%` }} />
      </span>
      <span className="font-mono text-small tabular-nums">{used} / {limit}</span>
    </span>
  );
}

// Under a cent, the exact amount (one unit is $0.00001), so a small spend does not read as $0.00.
const dollars = (n: number) => (n > 0 && n < 0.01 ? n.toFixed(5).replace(/0+$/, "") : n.toFixed(2));

// Spend in dollars against a dollar cap, estimated from model prices.
function Spend({ spent, limit }: { spent: number; limit: string }) {
  const cap = Number(limit);
  const pct = Math.min(100, Math.round((spent / cap) * 100));
  const tone = pct >= 100 ? "bg-bad" : pct >= 80 ? "bg-warn" : "bg-accent";
  return (
    <span className="inline-flex items-center gap-2">
      <span className="block h-1.5 w-32 overflow-hidden rounded-full bg-line-soft" role="meter" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label={`${pct}% of the dollar limit spent`}>
        <span className={`block h-full ${tone}`} style={{ width: `${pct}%` }} />
      </span>
      <span className="font-mono text-small tabular-nums">${dollars(spent)} of ${limit} (estimated)</span>
    </span>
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
  const [groupMinute, setGroupMinute] = useState(editing?.groupMinuteLimit?.toString() ?? "");
  const [userMinute, setUserMinute] = useState(editing?.userMinuteLimit?.toString() ?? "");
  const [alertAt, setAlertAt] = useState(editing?.alertAtPercent?.join(", ") ?? "");
  const [pr, setPR] = useState<PullRequest | null>(null);
  const [openedOn] = useState(editing?.version); // the budget's version when this form was opened; the server refuses a save after a change (409)
  const num = (v: string) => (v.trim() === "" ? null : Number(v));
  const save = useMutation({
    mutationFn: () => {
      const alerts = alertAt.split(",").map((x) => x.trim()).filter(Boolean).map(Number);
      const body: BudgetInput = { group: group.trim(), groupRequestsPerDay: num(groupLimit), userRequestsPerDay: num(userLimit),
        groupDollarsPerDay: groupDollars.trim(), userDollarsPerDay: userDollars.trim(),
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
      <div className="grid grid-cols-2 gap-3">
        <label className="block"><span className="mb-1 block text-muted">Whole group, requests per day</span>
          <input id="budget-group-limit" type="number" min={1} className={field} value={groupLimit} onChange={(e) => setGroupLimit(e.target.value)} placeholder="no limit" /></label>
        <label className="block"><span className="mb-1 block text-muted">Each person, requests per day</span>
          <input id="budget-user-limit" type="number" min={1} className={field} value={userLimit} onChange={(e) => setUserLimit(e.target.value)} placeholder="no limit" /></label>
      </div>
      <div className="grid grid-cols-2 gap-3">
        <label className="block"><span className="mb-1 block text-muted">Group dollars per day</span>
          <input id="budget-group-dollars" inputMode="decimal" className={field} value={groupDollars} onChange={(e) => setGroupDollars(e.target.value)} placeholder="no limit" /></label>
        <label className="block"><span className="mb-1 block text-muted">Per person dollars per day</span>
          <input id="budget-user-dollars" inputMode="decimal" className={field} value={userDollars} onChange={(e) => setUserDollars(e.target.value)} placeholder="no limit" /></label>
      </div>
      <div className="grid grid-cols-2 gap-3">
        <label className="block"><span className="mb-1 block text-muted">Whole group, requests per minute</span>
          <input id="budget-group-minute" type="number" min={1} max={1000000} className={field} value={groupMinute} onChange={(e) => setGroupMinute(e.target.value)} placeholder="no limit" /></label>
        <label className="block"><span className="mb-1 block text-muted">Each person, requests per minute</span>
          <input id="budget-user-minute" type="number" min={1} max={1000000} className={field} value={userMinute} onChange={(e) => setUserMinute(e.target.value)} placeholder="no limit" /></label>
      </div>
      <label className="block"><span className="mb-1 block text-muted">Alert at percent of a group day, week or month limit (1 to 3 whole numbers, comma separated; empty means 80, 100)</span>
        <input id="budget-alert-percent" className={field} value={alertAt} onChange={(e) => setAlertAt(e.target.value)} placeholder="80, 100" /></label>
      <p className="text-small text-muted">Set at least one. Days and minutes are UTC. Over a limit the gateway answers 429; every replica shares the same count.
        A daily request counts after its answer; a request per minute counts when it arrives, also when it is then refused.
        Dollars are estimated from model prices. Once spending is above a limit, new requests are refused; answers already started still finish and are charged. Embeddings count as requests but are not charged, and models without a price are refused to the group.</p>
      {save.isError && <p className="text-bad" role="alert">{save.error.message}</p>}
      <div className="flex gap-2">
        <Button type="submit" className="w-auto" disabled={save.isPending}>{editing ? "Save" : "Add budget"}</Button>
        <Button type="button" variant="outline" className="w-auto" onClick={onDone}>Cancel</Button>
      </div>
    </form>
  );
}

// Budgets (journey A3): each group's daily LLM request budget, and how much of it is used today.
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
  return (
    <Shell crumb="Govern / Budgets">
      <section className="max-w-4xl space-y-4 p-5">
        <div className="flex items-start justify-between gap-4">
          <div>
            <h1 className="text-h1 font-semibold tracking-tight">Budgets</h1>
            <p className="text-muted">LLM requests per day and per minute, and dollars per day, for each group and for each person in it. Over a limit the gateway answers 429 until that limit resets (UTC).</p>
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
            <div className="mb-2 flex items-center justify-between gap-3">
              <h2 className="font-semibold">{b.group}{b.name !== b.group && <span className="ml-1.5 font-mono text-small font-normal text-muted">{b.name}</span>}</h2>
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
                <span>Remove the budget for {b.group}? The group will have no limit.</span>
                <Button className="w-auto" disabled={remove.isPending} onClick={() => remove.mutate(b.name)}>Remove budget</Button>
                <Button variant="outline" className="w-auto" onClick={() => setConfirm(null)}>Keep it</Button>
              </div>
            )}
            {b.ready === "False" && <p className="mb-2 text-small text-bad">{b.message}</p>}
            {b.countsMissing && <p className="mb-2 text-small text-warn">Today's counts are unavailable (the counter store is not reachable).</p>}
            <dl className="grid grid-cols-[150px_1fr] gap-x-3 gap-y-1.5">
              <dt className="text-muted">Whole group</dt><dd>{b.groupLimit ? <Bar used={b.groupUsed} limit={b.groupLimit} /> : <span className="text-muted">no group limit</span>}</dd>
              <dt className="text-muted">Each person</dt><dd>{b.userLimit ? `${b.userLimit} per day` : <span className="text-muted">no per-person limit</span>}</dd>
              {b.groupDollarLimit && <><dt className="text-muted">Group spend</dt><dd><Spend spent={b.groupSpent} limit={b.groupDollarLimit} /></dd></>}
              {b.userDollarLimit && <><dt className="text-muted">Each person spends</dt><dd>up to ${b.userDollarLimit} per day</dd></>}
              {b.groupMinuteLimit != null && <><dt className="text-muted">Group per minute</dt><dd>{b.groupMinuteLimit} requests</dd></>}
              {b.userMinuteLimit != null && <><dt className="text-muted">Each person per minute</dt><dd>{b.userMinuteLimit} requests</dd></>}
            </dl>
            {(b.userLimit != null || b.userDollarLimit) && b.users.length > 0 && (
              <ul className="mt-2 space-y-1">
                {b.users.map((u) => (
                  <li key={u.email} className="flex flex-wrap items-center justify-between gap-2"><span>{u.email}</span>
                    <span className="flex flex-wrap items-center gap-3">
                      {b.userLimit != null && <Bar used={u.used} limit={b.userLimit} />}
                      {b.userDollarLimit && <Spend spent={u.spent} limit={b.userDollarLimit} />}
                    </span>
                  </li>))}
              </ul>
            )}
            <p className="mt-2 text-small text-muted">Resets {new Date(b.resetsAt).toISOString().replace("T", " ").slice(0, 16)} UTC.</p>
          </div>
        ))}
      </section>
    </Shell>
  );
}
