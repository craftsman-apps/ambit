// The words of one budget limit, the same on the Budgets page, the page of a person and the person's own card.
import type { BudgetLimit } from "../api.ts";

type TitleLimit = Pick<BudgetLimit, "per" | "kind" | "window" | "limit">;
type ValueLimit = Pick<BudgetLimit, "kind" | "limit">;
const WINDOW = { month: "this month", week: "this week", day: "today", minute: "this minute" };
// Under a cent, the exact amount (one unit is $0.00001), so a small spend does not read as $0.00.
const dollars = (n: number) => (n > 0 && n < 0.01 ? n.toFixed(5).replace(/0+$/, "") : n.toFixed(2));
// A cap is written as it was set: $50, not $50.00.
const cap = (n: number) => (Number.isInteger(n) ? String(n) : n.toFixed(5).replace(/0{1,3}$/, ""));

export const limitTitle = (l: TitleLimit) => `${l.per === "group" ? "Whole group" : "Each person"}, ${l.kind} ${WINDOW[l.window]}`
  + (l.per === "person" ? `: ${l.kind === "dollars" ? `$${cap(l.limit)}` : l.limit}` : "");
export const limitText = (l: ValueLimit) => `Limit ${l.kind === "dollars" ? `$${cap(l.limit)}` : `${l.limit} requests`}`;
export const useText = (l: ValueLimit, used: number) =>
  l.kind === "dollars" ? `$${dollars(used)} of $${cap(l.limit)} (estimated)` : `${used} of ${l.limit} requests`;
// Unknown use of a person limit: the limit is still shown, and dollars always carry "estimated".
export const unknownUseText = (l: ValueLimit) =>
  l.kind === "dollars" ? `Use not known (limit $${cap(l.limit)}, estimated)` : `Use not known (limit ${l.limit} requests)`;
// What the page of a person says above their budgets. Without the counts, a Budget of a group that the person is not in
// cannot be found, so the page does not say that no budget counts them.
export const personBudgetsNote = (countsMissing: boolean | undefined, listed: number) =>
  countsMissing ? "The counts are not known now (the counter store did not answer), so a budget of another group can be missing here."
    : listed === 0 ? "No budget counts this person." : "";
