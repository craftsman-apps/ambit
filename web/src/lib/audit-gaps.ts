// The times in which audit records can be missing (issue 1136): the lines above the Audit page's results.
export type AuditGap = { from: string; to: string; part: string; reason: string };

const parts: Record<string, string> = { gateway: "A gateway", guard: "The guard", controller: "The controller", auth: "ambit-auth", collector: "The audit collector" };

function why(g: AuditGap) {
  const part = parts[g.part] ?? "A part of Ambit";
  if (g.reason === "no-collector") return "No audit collector was ready.";
  if (g.reason === "store-away") return "The audit collector stopped while ClickHouse was not ready, or shortly before or after that.";
  if (g.reason === "pod-lost") return `${part} disappeared without a clean end.`;
  return `${part} stopped without a clean end.`;
}

const at = (t: string) => new Date(t).toISOString().replace("T", " ").slice(0, 19);
const span = (g: AuditGap) => `${at(g.from)} to ${at(g.to).startsWith(at(g.from).slice(0, 10)) ? at(g.to).slice(11) : at(g.to)} UTC`;

// The newest first, as the API sends them: at most five, then the number of the others.
export function gapLines(gaps: AuditGap[]): string[] {
  const lines = gaps.slice(0, 5).map((g) => `Records can be missing: ${span(g)}. ${why(g)}`);
  const more = gaps.length - 5;
  if (more > 0) lines.push(`Records can also be missing at ${more} other ${more === 1 ? "time" : "times"} in this period.`);
  return lines;
}
