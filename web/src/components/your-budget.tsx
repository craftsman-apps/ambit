// The person's own budget (GET /api/me/budget) on the Overview, under "What you can use". A person limit shows the person's
// own use; a group limit shows its state only, never an amount. Existing parts: the card, the meter of the Budgets page,
// the status word and the empty and error lines.
import { useMe, useMyBudget, type MyBudgetLimit } from "@/api";
import { Empty, ErrorWithRetry, Lines } from "@/components/detail";
import { Status } from "@/components/shell";
import { Card } from "@/components/ui/card";
import { limitTitle, unknownUseText } from "@/lib/budgets";
import { when } from "@/lib/capture";
import { Used, yours } from "@/routes/budgets";

// How the calls of a person's agents count (internal/controller/budgets.go: principal() is a key's owner email; a
// person-mode agent's key is made for its owner, an itself-mode agent's key for its service account).
export const AGENTS_COUNT_SENTENCE = "Calls of your agents that act for you count as your own use; an agent that acts as itself counts as its service account, not as you.";

const WINDOW = { month: "this month", week: "this week", day: "today", minute: "this minute" };
const stateReady = { available: "True", "almost used": "Unknown", reached: "False" } as const;
const stateText = { available: "Available", "almost used": "Almost used", reached: "Reached" } as const;

const titleOf = (l: MyBudgetLimit) => l.per === "group"
  ? limitTitle({ per: l.per, kind: l.kind, window: l.window, limit: l.limit ?? 0 })
  : `${l.kind === "dollars" ? "Your dollars" : "Your requests"} ${WINDOW[l.window]}`;

function OwnLimit({ l, missing }: { l: MyBudgetLimit; missing: boolean }) {
  const cap = l.limit ?? 0;
  const person = l.per === "person";
  return (
    <li className="space-y-1 py-2" data-testid="my-limit" data-per={l.per} data-state={l.state}>
      <h4 className="font-medium">{titleOf(l)}</h4>
      {person
        ? l.used != null && l.percent != null && !missing
          ? <Used l={{ kind: l.kind, limit: cap }} used={l.used} percent={l.percent} />
          : <span className="text-small text-muted" data-testid="my-limit-unknown">{unknownUseText({ kind: l.kind, limit: cap })}</span>
        : l.state && !missing
          ? <Status ready={stateReady[l.state]} text={stateText[l.state]} />
          : <span className="text-small text-muted" data-testid="my-limit-unknown">Use not known</span>}
      <p className="text-small text-muted">Resets {when(l.resetsAt)} ({yours(l.resetsAt)} your time).{l.countedSince && ` Counted since ${when(l.countedSince)}.`}</p>
    </li>
  );
}

export function YourBudget() {
  const role = useMe().data?.role;
  // Refresh as the Budgets page does; only a person who sees this card asks for it.
  const q = useMyBudget({ enabled: !!role && role !== "admin", refetchInterval: 30_000 });
  const data = q.data;
  const budgets = data?.budgets ?? [];
  return (
    <Card data-testid="my-budget" aria-busy={q.isPending || undefined}>
      <h2 className="mb-1 font-semibold">Your budget</h2>
      <p className="mb-3 text-small text-muted">{AGENTS_COUNT_SENTENCE}</p>
      {q.isPending
        ? <div role="status" aria-label="Loading"><Lines /></div>
        : q.isError
        ? <ErrorWithRetry error={q.error} onRetry={() => q.refetch()} />
        : budgets.length === 0
        ? <Empty>No budget applies to you.</Empty>
        : (
          <>
            {data?.countsMissing && <p className="mb-2 text-small text-warn" data-testid="my-budget-missing">Use is not known now: the counter store did not answer.</p>}
            {budgets.map((b) => (
              <div key={b.group} data-testid={`my-budget-${b.group}`} className="border-t border-line-soft pt-3 first:border-t-0 first:pt-0">
                <div className="mb-1 flex flex-wrap items-center justify-between gap-2">
                  <h3 className="min-w-0 break-all font-semibold">{b.group}</h3>
                  {!b.enforced && <span className="text-small text-warn" data-testid="my-budget-not-enforced">Not enforced</span>}
                </div>
                {b.enforced && (
                  <ul className="divide-y divide-line-soft">
                    {b.limits.map((l) => <OwnLimit key={`${l.window}-${l.kind}-${l.per}`} l={l} missing={!!data?.countsMissing} />)}
                  </ul>
                )}
              </div>
            ))}
          </>
        )}
    </Card>
  );
}
