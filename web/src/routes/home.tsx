import { Link } from "@tanstack/react-router";
import { ApiError, useConfig, useConnections, useMe, useModels, useMyAccess, useRequests, useRules, useServers } from "@/api";
import { Card } from "@/components/ui/card";
import { ChartCard, callRow, NeedsYou, OverviewCard, SetupList, type Step } from "@/components/overview";
import { Shell } from "@/components/shell";
import { YourBudget } from "@/components/your-budget";
import { closedWording } from "@/lib/audit-mode";
import { useAttentionState, usePersonalKeysStopping } from "@/lib/attention";
import { cardStatus, lastDay, nameList, risen, setupDone, setupSteps, totalItems, type Area, type AttentionItem } from "@/lib/overview";
import { useAgentList, useAdminBudgets, useDependencies, useGuardCount, useRefusals, useUsageSummary } from "@/lib/overview-data";

// Overview (issue #507, design "Tidy board"): does something need me, does Ambit work, is anything unusual. No filters and
// no period control; every number links to the page that has it and comes from the same endpoint, so the numbers are equal.
// Admin: the "Needs you" strip (or the setup list of a new install), the 7-day chart, six cards. A person who is not an
// admin gets their own areas (no Health card, no chart; "My usage" brings it later).

// One row of a card per item of its area: the words, then what they are about.
const rowsOf = (items: AttentionItem[], area: Area) => items.filter((i) => i.area === area).map((i) => <><span className="font-medium">{i.words}</span> · <span className="text-muted">{nameList(i.names)}</span></>);

export function HomePage() {
  const me = useMe().data;
  const admin = me?.role === "admin";
  const approver = me?.role === "approver";
  const { items, pending, failed, retry: retryAttention } = useAttentionState();
  const personalKeys = usePersonalKeysStopping();
  const models = useModels();
  const rules = useRules();
  const servers = useServers();
  const requests = useRequests();
  const access = useMyAccess();
  const conns = useConnections();
  const config = useConfig();
  const deps = useDependencies();
  const budgets = useAdminBudgets();
  const agents = useAgentList();
  const usage = useUsageSummary();
  const refused = useRefusals();
  const guard = useGuardCount();
  const now = new Date();
  const audit = config.data?.accessMode === "audit";
  const a = access.data;
  const waiting = items.find((i) => i.kind === "request")?.count ?? 0; // the strip's count: an approver's own request is not theirs to decide
  const closed = (models.data ?? []).filter((m) => !m.allSignedIn && m.allowedGroups.length === 0 && m.allowedUsers.length === 0).length;
  const status = (area: Area, empty = false, extra = false) => cardStatus(items, area, empty, extra);
  const noAudit = (e: unknown) => e instanceof ApiError && e.status === 404;

  // Setup list: a new install has no model, no rule, no first call, or still the bootstrap sign-in.
  const summary = usage.data;
  const callsKnown = !!summary?.totals;
  const steps = setupSteps({ models: models.data?.length ?? 0, rules: rules.data?.length ?? 0, servers: servers.data?.length ?? 0,
    calls: callsKnown ? summary!.totals.requests : null, signIn: !me?.bootstrap });
  const stepList: Step[] = steps.map((s) => s.id === "call" && !callsKnown ? { ...s, note: "Ambit cannot see calls: there is no audit trail." } : s);
  const ready = models.isSuccess && rules.isSuccess && servers.isSuccess && (usage.isSuccess || usage.isError);
  // Seven quiet days must not send an established install back to setup: when only the first call is missing and something
  // needs you, the strip is shown.
  const onlyCallMissing = steps.filter((x) => !x.done && !x.optional).every((x) => x.id === "call");
  const newInstall = admin && ready && !setupDone(steps, callsKnown) && !(onlyCallMissing && items.length > 0);

  const retry = (...q: { refetch: () => unknown }[]) => () => q.forEach((x) => x.refetch());
  const st = (...q: { isPending: boolean; isError: boolean; error: unknown; refetch: () => unknown }[]) => ({
    loading: q.some((x) => x.isPending), error: q.find((x) => x.isError)?.error, retry: retry(...q.filter((x) => x.isError)) });

  // The 7 UTC days of the chart end the day before the answer's `to`; the browser's clock only serves until the answer is in.
  const today = usage.data?.to ? lastDay(usage.data.to) : now.toISOString().slice(0, 10);
  // The prompt guard row: the count, or "1+" when the count could not be made but a call was found.
  const guardLine = guard.data?.total != null
    ? guard.data.total > 0 ? `${guard.data.total} call${guard.data.total === 1 ? "" : "s"} changed by the prompt guard (24 h)` : null
    : (guard.data?.calls?.length ?? 0) > 0 ? "1+ calls changed by the prompt guard (24 h)" : null;

  const downParts = (deps.data ?? []).filter((d) => !d.healthy);
  const nearBudgets = items.find((i) => i.kind === "budget");
  // The card's number is the last 24 hours; its status word is the 7-day trend of /api/usage/summary, and the caption says so.
  // Without that answer (failed, loading, or the summary not ready) there is no word: "OK" would be a guess.
  const trendOf = usage.isSuccess && usage.data.summary && usage.data.previous ? { now: usage.data.totals.refused, before: usage.data.previous.totals.refused } : undefined;
  const refusalsRisen = !!trendOf && risen(trendOf.now, trendOf.before);

  return (
    <Shell crumb="Govern / Overview">
      <section className="max-w-6xl space-y-4 p-5" data-testid="overview">
        <div>
          <h1 className="text-h1 font-semibold tracking-tight">Overview</h1>
          <p className="text-muted" data-testid="signed-in-as">Signed in as {me?.bootstrap ? "admin (bootstrap)" : me?.name || me?.email}</p>
        </div>

        {me?.bootstrap && (
          <Card className="border-warn bg-warn-soft">You are using the bootstrap admin. Connect your company identity provider, then turn this account off.</Card>
        )}

        {newInstall ? <SetupList steps={stepList} /> : (me && <NeedsYou items={items} total={totalItems(items)} personalKeys={personalKeys} loading={pending} failed={failed} onRetry={retryAttention} />)}

        {admin && <ChartCard data={usage.data} today={today} state={noAudit(usage.error) ? { error: usage.error } : st(usage)} />}

        <div className="grid auto-rows-fr grid-cols-1 gap-3 min-[640px]:grid-cols-2 min-[1100px]:grid-cols-3" data-testid="overview-cards">
          {admin && (
            <OverviewCard id="health" title="Health" status={status("health")} state={st(deps)} footer={{ to: "/settings/dependencies", label: "Dependencies" }}
              main={<>{(deps.data ?? []).length - downParts.length}<span className="text-body font-normal text-muted"> of {(deps.data ?? []).length}</span></>}
              caption="parts of Ambit answer" rows={downParts.map((d) => <><span className="font-medium">{d.name}</span> · <span className="text-muted">{d.detail}</span></>)}
              quiet="Everything answers." />
          )}
          <OverviewCard id="models" title="Models" state={st(models)} footer={{ to: "/models", label: "Models" }}
            status={status("models", admin ? (models.data?.length ?? 0) === 0 : (a?.models?.length ?? 0) === 0)}
            main={admin ? models.data?.length : a && (a.models.length || "None")}
            caption={admin ? closedWording(audit).count(closed) : "you can use"}
            rows={rowsOf(items, "models")}
            quiet={(admin ? (models.data?.length ?? 0) === 0 : (a?.models?.length ?? 0) === 0) ? (admin ? "No models yet." : "No model is open to you yet. Ask an admin for an access rule.") : "All models are ready."} />
          <OverviewCard id="servers" title="MCP servers" state={st(servers, requests)} footer={{ to: "/servers", label: "MCP servers" }}
            status={status("servers", admin ? (servers.data?.length ?? 0) === 0 : (a?.servers?.length ?? 0) === 0)}
            main={admin ? servers.data?.length : a && (a.servers.length || "None")}
            caption={admin || approver ? `${waiting} waiting for an approver` : "you can use"}
            rows={rowsOf(items, "servers")}
            quiet={(admin ? (servers.data?.length ?? 0) === 0 : (a?.servers?.length ?? 0) === 0) ? "No MCP servers yet." : "All servers are ready."} />
          {admin && (
            <OverviewCard id="refusals" title="Refusals and guard" footer={{ to: "/audit", label: "Audit", search: { outcome: "refused" } }}
              state={noAudit(refused.error) ? { error: refused.error } : st(refused, guard)}
              status={noAudit(refused.error) ? "Empty" : trendOf ? cardStatus([], "rules", false, refusalsRisen) : undefined}
              main={refused.data?.total ?? ((refused.data?.calls?.length ?? 0) >= 5 ? "5+" : refused.data?.calls?.length)}
              caption={<>refused calls, last 24 hours{refusalsRisen && trendOf && <span className="block" data-testid="refusals-trend">Check: {trendOf.now.toLocaleString("en-US")} in the last 7 days, {trendOf.before.toLocaleString("en-US")} in the 7 days before</span>}</>}
              rows={[...(refused.data?.calls ?? []).slice(0, guardLine ? 3 : 4).map((c) => callRow(c, now)), ...(guardLine ? [guardLine] : [])]}
              quiet="No call was refused." />
          )}
          <OverviewCard id="agents" title="Agents and keys" state={st(agents)} footer={{ to: "/agents", label: "Agents" }}
            status={status("agents", (agents.data?.agents?.length ?? 0) === 0)} main={agents.data?.agents?.length}
            caption={admin ? "agents" : "your agents"} rows={rowsOf(items, "agents")}
            quiet={(agents.data?.agents?.length ?? 0) === 0 ? "No agents yet." : "No agent or key needs you."} />
          {admin && (
            <OverviewCard id="budgets" title="Budgets" state={noAudit(budgets.error) ? {} : st(budgets)} footer={{ to: "/budgets", label: "Budgets" }}
              status={status("budgets", (budgets.data?.length ?? 0) === 0)} main={budgets.data?.length}
              caption={`${nearBudgets?.count ?? 0} at 80% or more of a day, week or month limit`} rows={rowsOf(items, "budgets")}
              quiet={(budgets.data?.length ?? 0) === 0 ? "No budgets yet." : "No budget is near its limit."} />
          )}
        </div>

        {!admin && a && (
          <Card data-testid="my-access">
            <h2 className="mb-1 font-semibold">What you can use</h2>
            <p className="mb-3 text-small text-muted">
              From the access rules that name your groups{a.groups.length ? <> ({a.groups.join(", ")})</> : " (you have none)"}, your email address, or everyone signed in.
              If a tool you need is missing, ask an admin for a rule; the gateway reports tools you may not use as unknown.
            </p>
            <dl className="grid grid-cols-[96px_1fr] gap-x-3 gap-y-1.5">
              <dt className="text-muted">Models</dt>
              <dd>{a.models.length ? a.models.join(", ") : <span className="text-muted">None</span>}</dd>
              <dt className="text-muted">MCP tools</dt>
              <dd>
                {a.servers.length === 0 && <span className="text-muted">None</span>}
                {a.servers.map((s) => (
                  <span key={s.server} className="block">
                    <span className="font-mono">{s.server}</span>: {s.allTools ? "all tools" : s.tools.map((t) => `${s.server}_${t}`).join(", ")}
                    <span className="text-small text-muted"> · rule {s.rules.join(", ")}</span>
                  </span>
                ))}
              </dd>
            </dl>
            <p className="mt-2 text-small"><Link to="/connections" className="text-accent-text underline">My connections</Link> · <Link to="/keys" className="text-accent-text underline">My keys</Link></p>
          </Card>
        )}
        {!admin && <YourBudget />}
      </section>
    </Shell>
  );
}
