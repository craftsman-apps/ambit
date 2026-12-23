// The MCP server page (/servers/<name>) and its quick look (?server=<name> on the list). Sections 1 to 4 are the quick
// look; the page adds the tools, the test and the history. Built on the detail kit (components/detail.tsx).
// There is no Danger zone: the console has no way to remove a server yet.
import { PersonLink } from "@/components/person-link";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { useRef, useState } from "react";
import { sendJSON, useConfig, useConnections, useGatewayUrls, useMe, useRequests, useRules, useServers, type RequestView, type ServerView, type TestResult, type ToolChange } from "@/api";
import { Button } from "@/components/ui/button";
import { LinkButton, linkClass, Crumbs, DetailGate, DetailHeader, DetailPage, Empty, errorText, Facts, Problems, QuickLook, Section, useDeleted, useDetail } from "@/components/detail";
import { Shell, Status } from "@/components/shell";
import { noRuleText } from "@/lib/detail";
import { collapseDiff, diffCounts, fieldLabel, lineDiff, prettyJSON, showHidden } from "@/lib/tool-diff";
import { pickTool, readOnlyTools, rulesNamingServer, serverProblems, serverResults, serverSnippet, testNote, toolState, toolStateText, waitingReadOnly } from "@/lib/server-detail";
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
        ? <Empty>{noRuleText("server", audit, admin)} {admin && <Link to="/access-rules/new" search={{ server: s.name }} className={linkClass}>New rule with this server</Link>}</Empty>
        : <ul className="space-y-1">{named.map((r) => <li key={r.rule}><Link to="/access-rules" search={{ rule: r.rule }} className={`font-mono ${linkClass}`}>{r.rule}</Link>{" "}
            <span className="text-muted">{r.none ? `names ${r.who}, but no grant of this server is applied. ${r.what}` : `lets in ${r.who}: ${r.what}`}</span></li>)}</ul>}
      {!admin && named.length > 0 && <p className="mt-2 text-small text-muted">Only the rules that include you are shown.</p>}
    </Section>
  );
}

// The tools of a server for a person who is not an admin: they get the approved ones, and only learn that others wait.
const waitingCount = (s: ServerView) => s.changedTools.length + (s.newTools ?? 0);
const openTools = (s: ServerView) => {
  const n = waitingCount(s), wait = `${n} ${n === 1 ? "waits" : "wait"} for an admin's approval`;
  if (n === 0) return s.tools.length || "None listed yet";
  return s.tools.length ? `${s.tools.length} open, ${wait}` : `None open yet: ${wait}`;
};
function WaitingTools({ s }: { s: ServerView }) {
  if (waitingCount(s) === 0) return null;
  const added = s.newTools ?? 0;
  return (
    <div className="mb-4 rounded-md border border-warn p-3" data-testid="changed-tools">
      {s.changedTools.length > 0 && <h3 className="font-medium">Changed, waiting for approval: {s.changedTools.map(showHidden).join(", ")}</h3>}
      {added > 0 && <p className="font-medium">{added} new {added === 1 ? "tool waits" : "tools wait"} for approval.</p>}
      <p className="text-small text-muted">The gateway hides these tools and refuses calls to them. An admin approves these tools.</p>
    </div>
  );
}

// Sections 1 to 4: what the quick look shows, and the top of the page.
function ServerTop({ s, test }: { s: ServerView; test: React.ReactNode }) {
  const admin = useMe().data?.role === "admin";
  const connections = useConnections();
  const app = connections.data?.find((c) => c.name === s.connection)?.displayName ?? s.connection;
  return (
    <>
      <DetailHeader title={s.displayName} name={s.name} status={<Status ready={s.ready} text={s.ready === "True" ? "Running" : undefined} />}
        actions={test} />
      <Problems items={serverProblems(s)} tone={s.ready === "False" ? "bad" : "warn"} />
      <Facts items={[
        ...(admin ? [[s.url ? "URL" : "Image", <span className="font-mono">{s.url || s.image}</span>] as [string, React.ReactNode]] : []),
        ["Transport", s.transport],
        ["Sign-in", !s.connection ? "Shared: one identity for everyone" : <>Each person signs in to {admin ? <Link to="/settings/apps/$name" params={{ name: s.connection }} className={linkClass}>{app}</Link> : app} with their own account</>],
        ...(s.image ? [["Temporary folder", s.temporaryFolder ? `${s.temporaryFolder.sizeMiB} MiB at ${s.temporaryFolder.mountPath || "/tmp"}. Files are lost when the server restarts.` : "None"] as [string, React.ReactNode]] : []),
        ["Front door", s.frontDoor ? "On for this server. The public front door must also be on in the install." : "Off"],
        ["Tools", admin
          ? <>{s.tools.length}{s.changedTools.length > 0 && <>, {s.changedTools.length} changed or new. <Link to={pageHref(s.name)} hash="tools" className={linkClass}>Review changed tools</Link></>}</>
          : openTools(s)],
        ...(admin ? [["Approved by", s.approvedBy || (s.gitManaged ? "A pull request" : "Added directly")] as [string, React.ReactNode]] : []),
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

// One field of a changed tool: how many lines differ from the approved text, and those lines with 3 lines around them. "Show all" shows the
// whole text (also of a field that did not change).
function FieldView({ f, c }: { f: ToolChange["fields"][number]; c: ToolChange }) {
  const [all, setAll] = useState(false);
  const now = prettyJSON(f.now);
  const compared = f.changed && f.was !== undefined && f.was !== "";
  const lines = compared ? lineDiff(prettyJSON(f.was!), now) : now.map((text) => ({ kind: f.changed ? "add" as const : "same" as const, text }));
  const { added, removed } = diffCounts(lines);
  // A text with no earlier one (a new tool) is shown whole: all of it is what the approval covers. Only a compared or an unchanged text is cut.
  const rows = all || (!compared && f.changed) ? lines : collapseDiff(lines, 3);
  const mark = { same: "  ", add: "+ ", del: "- ", skip: "" };
  const tone = { same: "text-muted", add: "bg-ok/15 text-text", del: "bg-bad/15 text-text", skip: "text-muted italic" };
  const count = compared ? `${added} ${added === 1 ? "line" : "lines"} added, ${removed} removed` : f.changed ? `${lines.length} ${lines.length === 1 ? "line" : "lines"}` : "";
  const cut = rows.length !== lines.length;
  return (
    <div className="mt-2" data-testid={`field-${c.name}-${f.name}`}>
      <p className="text-small font-medium">{fieldLabel(f.name)} <span className={f.changed ? "text-warn" : "text-muted"}>{f.changed ? (c.kind === "new" || c.noEarlier ? "to approve" : "changed") : "unchanged"}</span>
        {count && <span className="font-normal text-muted"> ({count})</span>}
        {(cut || all) && <button type="button" className="ml-2 font-normal text-accent-text underline" onClick={() => setAll(!all)}>{all ? "Show only the changes" : `Show all ${lines.length} lines`}</button>}</p>
      <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-all rounded-md border border-line-soft p-2 font-mono text-small">
        {rows.map((l, i) => <span key={i} className={`block ${tone[l.kind]}`}>{l.kind === "skip" ? `… ${l.count} unchanged ${l.count === 1 ? "line" : "lines"}` : mark[l.kind] + l.text}</span>)}
      </pre>
    </div>
  );
}

// A tool above 32 KiB cannot be approved here; one that is smaller is left out because the server's total is full, and it is shown after
// a later read of the tools, when there is room (the approved tools make room; it can stay waiting while many large tools wait).
function tooLargeHint(changes: ToolChange[]) {
  const big = changes.filter((c) => (c.tooLarge ?? 0) > 32 << 10).map((c) => c.name);
  const room = changes.filter((c) => (c.tooLarge ?? 0) > 0 && (c.tooLarge ?? 0) <= 32 << 10).map((c) => c.name);
  return [
    big.length > 0 && `The MCP server must make ${big.map(showHidden).join(", ")} shorter (more than 32 KiB).`,
    room.length > 0 && `${room.map(showHidden).join(", ")} fit${room.length === 1 ? "s" : ""} in 32 KiB but the total for this server is full: ${room.length === 1 ? "it is" : "they are"} shown after a later read of the tools (within 10 minutes each), when there is room. ${room.length === 1 ? "It" : "They"} may stay waiting while many large tools wait. Approve the shown tools first.`,
  ].filter(Boolean).join(" ");
}

// The tools that wait for approval, each with every field that the approval covers and what changed since the last approval. The admin
// approves from here and from nowhere else, so what the approval covers is on the screen when it is pressed. The page keeps the definitions
// it first showed; if the server changes them again, it says so and offers the new ones instead of approving what was not read (issue 665).
function ChangedTools({ s }: { s: ServerView }) {
  const deleted = useDeleted();
  const { approve } = useServerActions(s.name);
  const shown = useRef<ServerView>(undefined);
  const [, again] = useState(0);
  const [result, setResult] = useState<{ approved: string[]; waiting: string[]; dropped: number }>();
  if (s.changedTools.length === 0) shown.current = undefined;
  else if (shown.current?.name !== s.name) shown.current = s;
  const read = shown.current;
  // What the approval did: shown also when no tool waits any more (then there is nothing else to show), so the admin always reads it.
  const notice = result && (<>
      {result.approved.length > 0 && <p className="mb-2 text-small" role="status" data-testid="approve-result">Approved: {result.approved.map(showHidden).join(", ")}.{result.waiting.length > 0 && <> Still waiting: {result.waiting.map(showHidden).join(", ")}.</>}</p>}
      {result.dropped > 0 && <p className="mb-2 text-small text-warn" role="status" data-testid="approve-dropped">{result.dropped} older {result.dropped === 1 ? "approval" : "approvals"} of tools that the server no longer lists {result.dropped === 1 ? "was" : "were"} let go because of the limit. If {result.dropped === 1 ? "that tool" : "one of those tools"} comes back, it shows as new, with no earlier definition to compare with.</p>}
  </>);
  if (!read) return notice ? <div className="mb-4 rounded-md border border-line p-3" data-testid="approve-notice">{notice}</div> : null;
  const stale = read.toolsVersion !== s.toolsVersion;
  const changes = read.toolChanges ?? [];
  // The console refuses to approve a tool whose definition the controller did not record: the page could not show what the approval covers.
  const missing = read.changedTools.filter((n) => !changes.some((c) => c.name === n && !c.notRecorded));
  const tooLarge = changes.filter((c) => c.tooLarge).map((c) => c.name);
  // Only the tools that are shown are approved. The others keep their old approval (or have none): the gateway keeps hiding them.
  const left = new Set([...missing, ...tooLarge]);
  const showable = read.changedTools.filter((n) => !left.has(n));
  return (
    <div className="mb-4 rounded-md border border-warn p-3" data-testid="changed-tools">
      {notice}
      <h3 className="font-medium">Waiting for approval: {read.changedTools.map(showHidden).join(", ")}</h3>
      <p className="text-small text-muted">The gateway hides these tools and refuses calls to them. An approval covers the name, description, title, input and output schema and annotations shown here.</p>
      {changes.map((c) => (
        <section key={c.name} className="mt-3 border-t border-line-soft pt-2" data-testid={`change-${c.name}`}>
          <h4 className="font-mono text-small">{showHidden(c.name)} <span className="font-sans text-warn">{c.kind === "new" ? "New tool" : "Changed since the last approval"}</span></h4>
          {c.noEarlier && <p className="text-small text-muted">The approved definition was not recorded, so everything is shown as changed.</p>}
          {c.tooLarge ? <p className="text-small text-warn" role="alert">This definition is {c.tooLarge} bytes and is not shown, so it cannot be approved here and stays hidden. {(c.tooLarge ?? 0) > 32 << 10 ? "The MCP server must make the tool shorter (the most that is shown for one tool is 32 KiB). A cluster admin can approve it with a status patch that nobody can read first (see the upgrade page)." : "It fits in 32 KiB, but the total for this server is full: it is shown after a later read of the tools (each read is within 10 minutes), when there is room. It may stay waiting while many large tools wait."}</p> : null}
          {c.notRecorded && <p className="text-small text-warn">The controller did not record this definition yet.</p>}
          {c.fields.map((f) => <FieldView key={f.name} f={f} c={c} />)}
        </section>
      ))}
      {missing.length > 0 && <p className="mt-2 text-small text-warn" role="alert">The console has no definition to show for: {missing.map(showHidden).join(", ")}. {missing.length === 1 ? "This tool is" : "These tools are"} not approved by this button and stay{missing.length === 1 ? "s" : ""} hidden. The controller records them when it reads the tools again (within 10 minutes): reload the page then. If this stays so, the CRD chart (ambit-crds) is older than the controller: upgrade it.</p>}
      {tooLarge.length > 0 && <p className="mt-2 text-small text-warn" role="alert">Too large to show, so not approved by this button (they stay hidden): {tooLarge.map(showHidden).join(", ")}. {tooLargeHint(changes)}</p>}
      <div className="mt-3 flex flex-wrap items-center gap-3">
          <Button className="w-auto" disabled={deleted || approve.isPending || stale || showable.length === 0} onClick={() => approve.mutate(read.toolsVersion ?? "", {
            // After the answer (and the new list of servers, which the hook waits for) the page shows the tools that still wait, as they are now:
            // the approval itself changed the version, which is not a change by the server.
            onSuccess: (r) => { shown.current = undefined; setResult({ approved: r?.approved ?? [], waiting: r?.waiting ?? [], dropped: r?.dropped ?? 0 }); again((n) => n + 1); },
          })}>{left.size > 0 ? "Approve the shown tools" : "Approve changed tools"}</Button>
          {stale && <>
            <span className="text-small text-warn" role="alert">The tools changed after this page showed them.</span>
            <Button variant="outline" className="w-auto" onClick={() => { shown.current = s; again((n) => n + 1); }}>Show the new definitions</Button>
          </>}
      </div>
      {approve.isError && <p className="mt-2 text-bad" role="alert">{approve.error.message}</p>}
    </div>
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
      {duplicate && <p className="mb-3 text-small text-warn" role="status" data-testid="tools-duplicate">{s.toolsReadMessage ?? "The server lists a tool name twice, so that tool is hidden."}</p>}
      {!s.connection && s.toolsReadReason === "ReadFailed" && <p className="mb-3 text-small text-warn" role="status" data-testid="tools-read-failed">{s.toolsReadMessage ?? "The last attempt to read this server's tools failed."}</p>}
      {admin ? <ChangedTools key={s.name} s={s} /> : <WaitingTools s={s} />}
      {admin && s.connection && (
        <p className="mb-3 flex flex-wrap items-center gap-2 text-small" data-testid={`reader-${s.name}`}>
          {s.reader && (s.toolsRead === "True" || duplicate) ? <span>Tools read with {s.reader}'s account{s.toolsReadAt && `, ${new Date(s.toolsReadAt).toLocaleString()}`}</span>
            : s.toolsRead === "False" && s.toolsReadReason === "ReaderCannotRead" ? <span className="text-warn" data-testid="reader-cannot-read">{s.toolsReadMessage}</span>
            : s.reader && s.toolsRead === "False" ? <span className="text-warn">{s.reader}'s account could not read the tools: {s.toolsReadMessage}</span>
            : s.reader ? <span className="text-muted">Waiting to read tools with {s.reader}'s account</span>
            : <span className="text-muted">No account reads this server's tools yet</span>}
          <>
            <Button className="w-auto" disabled={deleted || readTools.isPending} onClick={() => readTools.mutate()}>Use my account to read tools</Button>
            {s.reader && <Button variant="outline" className="w-auto" disabled={deleted || clearReader.isPending} onClick={() => clearReader.mutate()}>Clear</Button>}
          </>
          {(readTools.isError || clearReader.isError) && <span className="text-bad" role="alert">{(readTools.error ?? clearReader.error)?.message}</span>}
        </p>
      )}
      {s.tools.length === 0
        ? <Empty>{!admin && waitingCount(s) > 0 ? "No tool is open yet." : s.ready === "True" ? "Reading tools…" : s.message || "Tools appear once the server is running."}</Empty>
        : <ul className="divide-y divide-line-soft">
            {s.tools.map((t) => {
              const st = toolState(s, t.name);
              return (
                <li key={t.name} className="flex flex-wrap items-baseline justify-between gap-x-4 py-1.5" data-testid={`tool-${t.name}`}>
                  <span className="min-w-0"><span className="font-mono text-small">{showHidden(t.name)}</span>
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
  const admin = useMe().data?.role === "admin";
  // A person who is not an admin does not get the tools that wait, so the page cannot say whether one of them is read-only.
  const note = !admin && on && tools.length === 0 && waitingCount(s) > 0
    ? "No read-only tool is open to test yet: some tools wait for an admin's approval. Use the test snippet below."
    : testNote(on, tools, waitingReadOnly(s));
  const [tool, setTool] = useState("");
  const chosen = tools.includes(tool) ? tool : tools[0] ?? "";
  const base = `/api/test/server/${encodeURIComponent(s.name)}`;
  const press = useMutation<TestResult, Error, "tools" | "call">({
    mutationFn: (kind) => sendJSON("POST", `${base}/${kind}`, kind === "call" ? { tool: chosen } : {}),
  });
  const can = !!on && tools.length > 0 && !deleted && !press.isPending;
  return (
    <div className="mb-4" data-testid="test-buttons">
      <p className="mb-2 text-muted">{note}</p>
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
  const role = useMe().data?.role;
  // A person who cannot decide gets only their own requests, so an empty list says nothing about how the server was added.
  const all = role === "admin" || role === "approver";
  const mine = (requests.data ?? []).filter((q) => q.serverName === s.name).sort((a, b) => b.requestedAt.localeCompare(a.requestedAt));
  return (
    <Section id="history" title="History" query={requests}>
      {mine.length === 0
        ? <Empty>{all ? <>No request for this server is in the console. It was added directly or through Git{s.approvedBy ? `, approved by ${s.approvedBy}` : ""}.</> : "You did not ask for this server. Only your own requests are shown here."}</Empty>
        : <ol className="space-y-2">{mine.map((q) => <HistoryRow key={q.name} q={q} />)}</ol>}
    </Section>
  );
}
function HistoryRow({ q }: { q: RequestView }) {
  return (
    <li>
      <span className="font-mono text-small text-muted">{when(q.requestedAt)}</span> <PersonLink email={q.requestedBy} /> asked for it
      {q.reason && <>: “{q.reason}”</>}
      <span className="block text-small text-muted">{q.url ? `URL ${q.url}` : `Image ${q.image}`}</span>
      {q.decision && <span className="block"><span className="font-mono text-small text-muted">{when(q.decidedAt)}</span> <PersonLink email={q.decidedBy} /> {q.decision.toLowerCase()} it{q.comment && <>: “{q.comment}”</>}</span>}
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
