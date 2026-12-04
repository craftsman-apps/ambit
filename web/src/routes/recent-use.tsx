// Section 7 of a model page and an MCP server page: "Recent use" (issue 480, item 4). The last 7 days from the usage summary
// (GET /api/usage/summary and /api/usage/breakdown), and an "Open in Audit" link with the same filter and the same days, so
// the figures and Audit agree. The section is asked for on the page only (the quick look has sections 1 to 4), once, and is
// not read again when the page's list refreshes.
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { getJSON, useMe } from "@/api";
import { Empty, Facts, Section } from "@/components/detail";
import { answerDays, auditSearch, modelFacts, noAuditTrail, toolRows, type AuditFilter, type Figures, type ToolRow } from "@/lib/recent-use";
import { useAllKeys } from "@/lib/overview-data";

const linkClass = "text-accent-text underline";
type Summary = { summary: boolean; from: string; to: string; countedSince?: string; totals: Figures };
type Breakdown = { rows: ToolRow[] };
type Answer = { summary: Summary; tools?: Breakdown };

// kind model: the facts of the model. kind server: the calls, and the calls per tool. value: the name Audit filters by (for a
// model the name clients send, as the call rows show it; for a server its name).
export function RecentUse({ kind, value }: { kind: "model" | "server"; value: string }) {
  const admin = useMe().data?.role === "admin";
  const keys = useAllKeys(); // the same cached answer the menu reads: it says whether the console has an audit trail
  const trail = keys.data?.settings?.lastUsedAvailable;
  const enc = encodeURIComponent(value);
  const q = useQuery({
    queryKey: ["recent-use", kind, value], enabled: admin && trail !== false && !keys.isLoading, retry: false, staleTime: 5 * 60_000, refetchOnWindowFocus: false,
    queryFn: async (): Promise<Answer> => {
      const [summary, tools] = await Promise.all([
        getJSON<Summary>(`/api/usage/summary?period=7d&${kind}=${enc}`),
        kind === "server" ? getJSON<Breakdown>(`/api/usage/breakdown?by=tool&top=20&period=7d&server=${enc}`) : undefined,
      ]);
      return { summary, tools };
    },
  });
  const s = q.data?.summary;
  const filter: AuditFilter = { [kind]: value };
  const link = (f: AuditFilter) => s ? <Link to="/audit" search={auditSearch(f, answerDays(s.from, s.to)) as never} className={linkClass}>Open in Audit</Link> : null;
  return (
    <Section id="recent" title="Recent use" query={admin && trail !== false ? q : undefined}>
      {!admin ? <Empty>Only admins can see recent use.</Empty>
        : trail === false ? <Empty>{noAuditTrail}</Empty>
        : !s ? null
        : !s.summary ? <Empty>Not known: the usage summary is not ready yet. The console creates it after the audit collector has started.</Empty>
        : (
          <>
            <p className="mb-2 text-small text-muted">The last 7 days (UTC days, today included).</p>
            <Facts items={kind === "model" ? modelFacts(s.totals) : [["Calls", modelFacts(s.totals)[0][1]]]} />
            {kind === "server" && s.totals.requests > 0 && (
              <table className="mb-3 w-full border-collapse text-small" data-testid="tool-use">
                <caption className="sr-only">Calls per tool</caption>
                <thead><tr className="border-b border-line text-left font-mono text-label uppercase tracking-[.1em] text-muted"><th scope="col" className="py-1.5 pr-3 font-medium">Tool</th><th scope="col" className="py-1.5 pr-3 font-medium">Calls</th><th scope="col" className="py-1.5 pr-3 font-medium">Refused</th><th scope="col" className="py-1.5 font-medium">Failed</th></tr></thead>
                <tbody>{toolRows(s.totals, q.data?.tools?.rows ?? []).map((r) => (
                  <tr key={r.name + (r.other ? "-other" : "")} className="border-b border-line-soft">
                    <th scope="row" className="py-1.5 pr-3 text-left font-mono font-normal">{r.other ? <span className="text-muted">{r.name === "Other" ? "Other tools" : r.name}</span>
                      : <Link to="/audit" search={auditSearch({ server: value, tool: r.name }, answerDays(s.from, s.to)) as never} className={linkClass}>{r.name}</Link>}</th>
                    <td className="py-1.5 pr-3 tabular-nums">{r.requests.toLocaleString("en-US")}</td>
                    <td className="py-1.5 pr-3 tabular-nums">{r.refused.toLocaleString("en-US")}</td>
                    <td className="py-1.5 tabular-nums">{r.failed.toLocaleString("en-US")}</td>
                  </tr>))}
                </tbody>
              </table>
            )}
            {s.countedSince && s.countedSince >= answerDays(s.from, s.to).from && <p className="mb-2 text-small text-warn">Counted since {s.countedSince} (that day only partly): earlier calls are in Audit but not in these figures.</p>}
            <p>{link(filter)} <span className="text-muted">The same days and filter: Audit shows the same calls.</span></p>
          </>
        )}
    </Section>
  );
}
