// The words of one budget limit, the same on the Budgets page and on the page of a person.
import type { BudgetLimit } from "../api.ts";

const WINDOW = { month: "this month", week: "this week", day: "today", minute: "this minute" };
// Under a cent, the exact amount (one unit is $0.00001), so a small spend does not read as $0.00.
const dollars = (n: number) => (n > 0 && n < 0.01 ? n.toFixed(5).replace(/0+$/, "") : n.toFixed(2));
// A cap is written as it was set: $50, not $50.00.
const cap = (n: number) => (Number.isInteger(n) ? String(n) : n.toFixed(5).replace(/0{1,3}$/, ""));

export const limitTitle = (l: BudgetLimit) => `${l.per === "group" ? "Whole group" : "Each person"}, ${l.kind} ${WINDOW[l.window]}`
  + (l.per === "person" ? `: ${l.kind === "dollars" ? `$${cap(l.limit)}` : l.limit}` : "");
export const limitText = (l: BudgetLimit) => `Limit ${l.kind === "dollars" ? `$${cap(l.limit)}` : `${l.limit} requests`}`;
export const useText = (l: BudgetLimit, used: number) =>
  l.kind === "dollars" ? `$${dollars(used)} of $${cap(l.limit)} (estimated)` : `${used} of ${l.limit} requests`;
// What the page of a person says above their budgets. Without the counts, a Budget of a group that the person is not in
// cannot be found, so the page does not say that no budget counts them.
export const personBudgetsNote = (countsMissing: boolean | undefined, listed: number) =>
  countsMissing ? "The counts are not known now (the counter store did not answer), so a budget of another group can be missing here."
    : listed === 0 ? "No budget counts this person." : "";
