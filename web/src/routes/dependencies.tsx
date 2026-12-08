import { useQuery } from "@tanstack/react-query";
import { Shell, Status } from "@/components/shell";

type Attempt = { time: string; event: string; result: "sent" | "failed" | "dropped"; status: number; reason?: string };
type NotifySummary = { enabled: boolean; lastSend: Attempt | null; lastFailure: Attempt | null; dropped: number; log: Attempt[] };
type Dependency = { name: string; purpose: string; mode: string; whenDown: string; healthy: boolean; detail: string };

const modeText: Record<string, string> = {
  required: "Required", "fail-open": "Fails open", "fail-closed": "Fails closed", partial: "Partly",
};

const when = (t: string) => new Date(t).toLocaleString("en-US", { dateStyle: "medium", timeStyle: "medium" });
const attemptText = (a: Attempt | null) => a
  ? `${when(a.time)}, ${a.event}${a.status ? `, HTTP ${a.status}` : ""}${a.result === "sent" ? "" : `, ${a.reason ?? a.result}`}`
  : "none since the console started";

// Notifications: the delivery log of the webhook sender (docs/notifications.md). Memory only, for the one console replica; the
// address and the message text are never in it. It shows only when notifications.enabled is set.
function Notifications() {
  const q = useQuery({
    queryKey: ["notifications"], refetchInterval: 15_000,
    queryFn: async (): Promise<NotifySummary> => {
      const r = await fetch("/api/notifications", { credentials: "same-origin" });
      if (!r.ok) throw new Error((await r.json().catch(() => null))?.error ?? `/api/notifications returned ${r.status}`);
      return r.json();
    },
  });
  if (q.isError) return <p className="text-bad" role="alert">{q.error.message}</p>;
  const n = q.data;
  if (!n?.enabled) return null;
  const th = "px-3 py-1.5 text-left font-mono text-label font-medium uppercase tracking-[.12em] text-muted";
  return (
    <section className="space-y-2" aria-labelledby="notifications-h" data-testid="notifications">
      <h2 id="notifications-h" className="text-h2 font-semibold tracking-tight">Notifications</h2>
      <p className="text-muted">Messages to the channel set in the chart values. The log is in memory and lasts until the console restarts.</p>
      <dl className="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1">
        <dt className="text-muted">Last send</dt><dd data-testid="notify-last-send">{attemptText(n.lastSend)}</dd>
        <dt className="text-muted">Last failure</dt><dd data-testid="notify-last-failure">{attemptText(n.lastFailure)}</dd>
        <dt className="text-muted">Lost, queue full</dt><dd>{n.dropped.toLocaleString("en-US")}</dd>
      </dl>
      {n.log.length > 0 && (
        <details>
          <summary className="cursor-pointer text-muted">The last {n.log.length} attempts</summary>
          <table className="mt-2 w-full border-collapse text-body">
            <thead><tr className="border-b border-line"><th className={th}>Time</th><th className={th}>Event</th><th className={th}>Result</th><th className={th}>HTTP status</th></tr></thead>
            <tbody>
              {n.log.map((a, i) => (
                <tr key={i} className="border-b border-line-soft">
                  <td className="px-3 py-1.5">{when(a.time)}</td><td className="px-3 py-1.5">{a.event}</td>
                  <td className="px-3 py-1.5">{a.result}{a.reason ? `: ${a.reason}` : ""}</td><td className="px-3 py-1.5">{a.status || "none"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </details>
      )}
    </section>
  );
}

// Dependencies (S4): each component Ambit relies on, what happens when it is down, and whether it answers now.
export function DependenciesPage() {
  const q = useQuery({
    queryKey: ["dependencies"], refetchInterval: 15_000,
    queryFn: async (): Promise<Dependency[]> => {
      const r = await fetch("/api/dependencies", { credentials: "same-origin" });
      if (!r.ok) throw new Error((await r.json().catch(() => null))?.error ?? `/api/dependencies returned ${r.status}`);
      return r.json();
    },
  });
  const th = "px-3 py-2 text-left font-mono text-label font-medium uppercase tracking-[.12em] text-muted";
  const down = q.data?.filter((d) => !d.healthy) ?? [];
  return (
    <Shell crumb="Settings / Dependencies">
      <section className="max-w-5xl space-y-5 p-5">
        <div>
          <h1 className="text-h1 font-semibold tracking-tight">Dependencies</h1>
          <p className="text-muted">What Ambit relies on, what happens when each part is down, and whether it answers now. Checked every 15 seconds.</p>
        </div>
        {q.isLoading && <p className="text-muted">Checking…</p>}
        {q.isError && <p className="text-bad" role="alert">{q.error.message}</p>}
        {q.data && (down.length === 0
          ? <p><Status ready="True" text="Everything answers" /></p>
          : <p role="alert"><Status ready="False" text={`Not answering: ${down.map((d) => d.name).join(", ")}`} /></p>)}
        {q.data && (
          <table className="w-full border-collapse text-body">
            <thead><tr className="border-b border-line"><th className={th}>Component</th><th className={th}>Health</th><th className={th}>When it is down</th></tr></thead>
            <tbody>
              {q.data.map((d) => (
                <tr key={d.name} className="border-b border-line-soft align-top" data-testid={`dep-${d.name}`}>
                  <td className="px-3 py-2.5"><span className="font-medium">{d.name}</span><span className="block text-small text-muted">{d.purpose}</span></td>
                  <td className="px-3 py-2.5"><Status ready={d.healthy ? "True" : "False"} text={d.healthy ? "Answers" : "Down"} /><span className="block text-small text-muted">{d.detail}</span></td>
                  <td className="px-3 py-2.5"><span className="font-medium">{modeText[d.mode] ?? d.mode}.</span> {d.whenDown}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        <Notifications />
      </section>
    </Shell>
  );
}
