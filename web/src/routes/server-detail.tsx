// The MCP server page (/servers/<name>) and its quick look (?server=<name> on the list). Sections 1 to 4 are the quick
// look; the page adds the tools, the test and the history. Built on the detail kit (components/detail.tsx).
// There is no Danger zone: the console has no way to remove a server yet.
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { useRef, useState } from "react";
import { sendJSON, useConfig, useConnections, useGatewayUrls, useMe, useRequests, useRules, useServers, type RequestView, type ServerView, type TestResult } from "@/api";
import { Button } from "@/components/ui/button";
import { LinkButton, linkClass, Crumbs, DetailGate, DetailHeader, DetailPage, Empty, errorText, Facts, Problems, QuickLook, Section, useDeleted, useDetail } from "@/components/detail";
import { Shell, Status } from "@/components/shell";
import { noRuleText } from "@/lib/detail";
import { pickTool, readOnlyTools, rulesNamingServer, serverProblems, serverResults, serverSnippet, testNote, toolState, toolStateText } from "@/lib/server-detail";
import { CopyBlock } from "@/routes/keys";
import { RecentUse } from "@/routes/recent-use";

const pageHref = (name: string) => `/servers/${encodeURIComponent(name)}`;
const when = (iso: string | null | undefined) => (iso ? new Date(iso).toISOString().slice(0, 10) : "");

function useServerActions(name: string) {
  const qc = useQueryClient();
  const done = { onSuccess: () => qc.invalidateQueries({ queryKey: ["servers"] }) };
  return {
    // The version of the tool definitions that the page shows: the console approves only those (409 when they changed since).
    approve: useMutation({ mutationFn: (toolsVersion: string) => sendJSON("POST", `/api/servers/${encodeURIComponent(name)}/approve-tools`, { toolsVersion }), ...done }),
    readTools: useMutation({ mutationFn: () => sendJSON("PUT", `/api/servers/${encodeURIComponent(name)}/tool-reader`, {}), ...done }),
    clearReader: useMutation({ mutationFn: () => sendJSON("DELETE", `/api/servers/${encodeURIComponent(name)}/tool-reader`), ...done }),
  };
}

// Section 4. Every rule that names the server, with the tools it allows; the empty state says what that means.
function WhoCanUse({ s }: { s: ServerView }) {
  const rules = useRules();
  const admin = useMe().data?.role === "admin";
  const audit = useConfig().data?.accessMode === "audit";
  const named = rulesNamingServer(rules.data ?? [], s.name);
  return (
    <Section id="who" title="Who can use it" query={rules}>
      {named.length === 0
        ? <Empty>{noRuleText("server", audit)} {admin && <Link to="/access-rules/new" search={{ server: s.name }} className={linkClass}>New rule with this server</Link>}</Empty>
        : <ul className="space-y-1">{named.map((r) => <li key={r.rule}><Link to="/access-rules" search={{ rule: r.rule }} className={`font-mono ${linkClass}`}>{r.rule}</Link>{" "}
            <span className="text-muted">{r.none ? `names ${r.who}, but no grant of this server is applied. ${r.what}` : `lets in ${r.who}: ${r.what}`}</span></li>)}</ul>}
    </Section>
  );
}

// Sections 1 to 4: what the quick look shows, and the top of the page.
function ServerTop({ s, test }: { s: ServerView; test: React.ReactNode }) {
  const admin = useMe().data?.role === "admin";
  const deleted = useDeleted();
  const connections = useConnections();
  const { approve } = useServerActions(s.name);
  // The version of the tool definitions as they were when this page (or quick look) first showed this server. If a list that is read
  // again brings other definitions, the approval is refused (409) and the admin reloads, reads them and approves again.
  const read = useRef<{ name: string; version: string }>(undefined);
  if (read.current?.name !== s.name) read.current = { name: s.name, version: s.toolsVersion };
  const app = connections.data?.find((c) => c.name === s.connection)?.displayName ?? s.connection;
  return (
    <>
      <DetailHeader title={s.displayName} name={s.name} status={<Status ready={s.ready} text={s.ready === "True" ? "Running" : undefined} />}
        actions={<>{test}
          {admin && s.changedTools.length > 0 && <Button className="w-auto" disabled={deleted || approve.isPending} onClick={() => approve.mutate(read.current!.version)}>Approve changed tools</Button>}</>} />
      {approve.isError && <p className="mb-3 text-bad" role="alert">{approve.error.message}</p>}
      <Problems items={serverProblems(s)} tone={s.ready === "False" ? "bad" : "warn"} />
      <Facts items={[
        [s.url ? "URL" : "Image", <span className="font-mono">{s.url || s.image}</span>],
        ["Transport", s.transport],
        ["Sign-in", s.connection ? `Each person signs in to ${app} with their own account` : "Shared: one identity for everyone"],
        ["Front door", s.frontDoor ? "On for this server. The public front door must also be on in the install." : "Off"],
        ["Tools", `${s.tools.length}${s.changedTools.length ? `, ${s.changedTools.length} changed or new` : ""}`],
        ["Approved by", s.approvedBy || (s.gitManaged ? "A pull request" : "Added directly")],
      ]} />
      <WhoCanUse s={s} />
    </>
  );
}

// waiting: requests that wait for an approver; the queue is the column when no server is selected, so say so here.
export function ServerQuickLook({ name, onClose, onShowQueue, waiting }: { name: string; onClose: () => void; onShowQueue: () => void; waiting: number }) {
  const d = useDetail(useServers(), (s) => s.name === name, name);
  const bar = waiting > 0 && (
    <p className="mb-3 flex items-center justify-between gap-2 rounded-md border border-warn bg-warn-soft px-2.5 py-1.5 text-small" data-testid="waiting-bar">
      <span>{waiting} {waiting === 1 ? "request" : "requests"} waiting for an approver</span>
      <button type="button" onClick={onShowQueue} className="text-accent-text underline">Show</button>
    </p>
  );
  return (
    <QuickLook key={name} fullPage={pageHref(name)} onClose={onClose} top={bar}>
      <DetailGate state={d.state} kind="server" name={name} error={d.error} onRetry={d.retry} listHref="/servers">
        {d.item && <ServerTop s={d.item} test={<LinkButton to={pageHref(name)} hash="test">Test</LinkButton>} />}
      </DetailGate>
    </QuickLook>
  );
}

// Section 5: each tool with its state; an admin reads the tools of a per-person server with their own account.
function Tools({ s }: { s: ServerView }) {
  const admin = useMe().data?.role === "admin";
  const deleted = useDeleted();
  const { readTools, clearReader } = useServerActions(s.name);
  // The server lists a tool name twice with different definitions: that name is hidden, and the read itself worked (also for a per-person server).
  const duplicate = s.toolsRead === "False" && s.toolsReadReason === "DuplicateToolName";
  return (
    <Section id="tools" title="Tools">
      <p className="mb-2 text-small text-muted">Clients see these tools as <span className="font-mono">{s.name}_&lt;tool&gt;</span>.</p>
      {duplicate && <p className="mb-3 text-small text-warn" role="status" data-testid="tools-duplicate">{s.toolsReadMessage}</p>}
      {s.connection && (
        <p className="mb-3 flex flex-wrap items-center gap-2 text-small" data-testid={`reader-${s.name}`}>
          {s.reader && (s.toolsRead === "True" || duplicate) ? <span>Tools read with {s.reader}'s account{s.toolsReadAt && `, ${new Date(s.toolsReadAt).toLocaleString()}`}</span>
            : s.toolsRead === "False" && s.toolsReadReason === "ReaderCannotRead" ? <span className="text-warn" data-testid="reader-cannot-read">{s.toolsReadMessage}</span>
            : s.reader && s.toolsRead === "False" ? <span className="text-warn">{s.reader}'s account could not read the tools: {s.toolsReadMessage}</span>
            : s.reader ? <span className="text-muted">Waiting to read tools with {s.reader}'s account</span>
            : <span className="text-muted">No account reads this server's tools yet</span>}
          {admin && <>
            <Button className="w-auto" disabled={deleted || readTools.isPending} onClick={() => readTools.mutate()}>Use my account to read tools</Button>
            {s.reader && <Button variant="outline" className="w-auto" disabled={deleted || clearReader.isPending} onClick={() => clearReader.mutate()}>Clear</Button>}
          </>}
          {(readTools.isError || clearReader.isError) && <span className="text-bad" role="alert">{(readTools.error ?? clearReader.error)?.message}</span>}
        </p>
      )}
      {s.tools.length === 0
        ? <Empty>{s.ready === "True" ? "Reading tools…" : s.message || "Tools appear once the server is running."}</Empty>
        : <ul className="divide-y divide-line-soft">
            {s.tools.map((t) => {
              const st = toolState(s, t.name);
              return (
                <li key={t.name} className="flex flex-wrap items-baseline justify-between gap-x-4 py-1.5" data-testid={`tool-${t.name}`}>
                  <span className="min-w-0"><span className="font-mono text-small">{t.name}</span>
                    {t.description && <span className="block text-small text-muted">{t.description}</span>}</span>
                  <span className={st === "approved" ? "text-small text-muted" : "text-small text-warn"}>{toolStateText[st]}</span>
                </li>
              );
            })}
          </ul>}
    </Section>
  );
}

// The buttons List tools and Call a tool. The console makes the key, uses it once and deletes it; the browser never gets it.
// The answer is plain words from the console (data-testid test-result), read out when it arrives.
function TestButtons({ s }: { s: ServerView }) {
  const on = useConfig().data?.testCalls;
  const deleted = useDeleted();
  const tools = readOnlyTools(s);
  const [tool, setTool] = useState("");
  const chosen = tools.includes(tool) ? tool : tools[0] ?? "";
  const base = `/api/test/server/${encodeURIComponent(s.name)}`;
  const press = useMutation<TestResult, Error, "tools" | "call">({
    mutationFn: (kind) => sendJSON("POST", `${base}/${kind}`, kind === "call" ? { tool: chosen } : {}),
  });
  const can = !!on && tools.length > 0 && !deleted && !press.isPending;
  return (
    <div className="mb-4" data-testid="test-buttons">
      <p className="mb-2 text-muted">{testNote(on, tools)}</p>
      {!!on && tools.length > 0 && (
        <div className="flex flex-wrap items-end gap-3">
          <Button variant="outline" className="w-auto" disabled={!can} onClick={() => press.mutate("tools")}>List tools</Button>
          <div className="flex flex-wrap items-end gap-2">
            <label className="grid text-small text-muted">Tool
              <select className="h-9 rounded-md border border-line bg-surface px-2 font-mono text-small text-text" value={chosen} onChange={(e) => setTool(e.target.value)} disabled={press.isPending}>
                {tools.map((t) => <option key={t} value={t}>{t}</option>)}
              </select>
            </label>
            <Button variant="outline" className="w-auto" disabled={!can} onClick={() => press.mutate("call")}>Call a tool</Button>
          </div>
        </div>
      )}
      <div role="status" aria-live="polite" className="mt-3 min-h-6" data-testid="test-result">
        {press.isPending && <span className="text-muted">Checking...</span>}
        {press.isError && <span className="text-bad">{errorText(press.error, "this test")}</span>}
        {press.data && !press.isPending && (
          <span className={press.data.outcome === "answered" || press.data.outcome === "reached" ? "" : press.data.outcome === "refused" ? "text-warn" : "text-bad"}>
            {/* "reached": the call got to the tool and the rules allowed it; the text says what the tool lacked, so no label */}
            {press.data.outcome !== "reached" && <span className="font-medium">{press.data.outcome === "answered" ? "Answered. " : press.data.outcome === "refused" ? "Refused. " : "Failed. "}</span>}{press.data.text}
          </span>
        )}
      </div>
    </div>
  );
}

// Section 6: the buttons, and the call to copy. The MCP address is the gateway's; the key is typed hidden.
function TestServer({ s }: { s: ServerView }) {
  const urls = useGatewayUrls();
  const mcp = urls.data?.mcp ?? "http://<gateway address>/mcp";
  const tool = pickTool(s.tools);
  return (
    <Section id="test" title="Test this server" query={urls}>
      <TestButtons s={s} />
      <p className="mb-2">Run this in a terminal. It opens an MCP session, lists the tools the key's owner may use, and {tool ? <>calls the tool <span className="font-mono">{s.name}_{tool}</span> with no arguments (delete the last line if you do not want that call)</> : "does not call a tool (this server marks no tool as read-only); add a call for a tool you know is safe"}. Paste an <span className="font-mono">ambit_</span> key when it asks (it is not shown). You make a key on <Link to="/keys" className={linkClass}>Keys</Link>.</p>
      <CopyBlock text={serverSnippet(mcp, s.name, tool)} testId="server-snippet" label="Test calls (curl)" />
      <table className="mt-3 w-full border-collapse text-small">
        <caption className="sr-only">What each answer means</caption>
        <thead><tr className="border-b border-line text-left font-mono text-label uppercase tracking-[.1em] text-muted"><th scope="col" className="py-1.5 pr-3 font-medium">Answer</th><th scope="col" className="py-1.5 font-medium">Meaning</th></tr></thead>
        <tbody>{serverResults.map((r) => <tr key={r.code} className="border-b border-line-soft align-top"><th scope="row" className="py-1.5 pr-3 text-left font-normal">{r.code}</th><td className="py-1.5">{r.means}</td></tr>)}</tbody>
      </table>
    </Section>
  );
}

// Section 8: who asked, who decided, and when, from the requests the console kept. A server added directly or through
// Git has no request.
function History({ s }: { s: ServerView }) {
  const requests = useRequests();
  const mine = (requests.data ?? []).filter((q) => q.serverName === s.name).sort((a, b) => b.requestedAt.localeCompare(a.requestedAt));
  return (
    <Section id="history" title="History" query={requests}>
      {mine.length === 0
        ? <Empty>No request for this server is in the console. It was added directly or through Git{s.approvedBy ? `, approved by ${s.approvedBy}` : ""}.</Empty>
        : <ol className="space-y-2">{mine.map((q) => <HistoryRow key={q.name} q={q} />)}</ol>}
    </Section>
  );
}
function HistoryRow({ q }: { q: RequestView }) {
  return (
    <li>
      <span className="font-mono text-small text-muted">{when(q.requestedAt)}</span> {q.requestedBy} asked for it
      {q.reason && <>: “{q.reason}”</>}
      <span className="block text-small text-muted">{q.url ? `URL ${q.url}` : `Image ${q.image}`}</span>
      {q.decision && <span className="block"><span className="font-mono text-small text-muted">{when(q.decidedAt)}</span> {q.decidedBy} {q.decision.toLowerCase()} it{q.comment && <>: “{q.comment}”</>}</span>}
      {!q.decision && q.state && <span className="block text-small text-muted">{q.state === "PullRequestOpen" ? "Waiting for its pull request" : "The state of its pull request is unknown"}</span>}
      {q.pullRequest && <a className={`block text-small ${linkClass}`} href={q.pullRequest} target="_blank" rel="noopener noreferrer">pull request</a>}
    </li>
  );
}

export function ServerPage() {
  const { name } = useParams({ from: "/servers/$name" });
  const d = useDetail(useServers(), (s) => s.name === name, name);
  return (
    <Shell crumb={<Crumbs items={[{ label: "Govern" }, { label: "MCP servers", to: "/servers", search: { server: name } }, { label: name }]} />}>
      <DetailPage ready={d.state === "ok" || d.state === "deleted"} nav={[["who", "Who can use it"], ["tools", "Tools"], ["test", "Test"], ["recent", "Recent use"], ["history", "History"]]}>
        <DetailGate state={d.state} kind="server" name={name} error={d.error} onRetry={d.retry} listHref="/servers">
          {d.item && <>
            <ServerTop s={d.item} test={<LinkButton to="." hash="test">Test</LinkButton>} />
            <Tools s={d.item} />
            <TestServer s={d.item} />
            <RecentUse kind="server" value={d.item.name} />
            <History s={d.item} />
          </>}
        </DetailGate>
      </DetailPage>
    </Shell>
  );
}
