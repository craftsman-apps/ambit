// The decisions of the Ambit Proven overview that depend on the data of a report. Plain TypeScript, so that
// site/scripts/proven-overview.test.mjs can test them with reports that passed, failed and did not run.
import type {Check, Report} from './types';

type Part = NonNullable<Report['versions']>[number];

export const sentence = (s: string): string => (/[.!?]$/.test(s) ? s : `${s}.`);

// The name of a pinned version without the tag suffix and the "v": a tag "vX.Y" and "X.Y.Z-alpine" become "X.Y" and "X.Y.Z".
const bare = (v: string | null): string | null => (v ? v.replace(/^v/, '').replace(/-(alpine|distroless|slim)$/, '') : null);

// A part is on the newest patch of its line when its pinned version is the newest version of the line. This is read from the versions, not from
// the status of the report: the report marks a part "behind" also when it is on the newest version and has an open advisory.
export function onNewestPatch(r: Part): boolean {
  if (r.status === 'not_checked') return false;
  if (r.status === 'current') return true;
  return r.sameLine != null && bare(r.pinned) === r.sameLine;
}

// An open advisory that no release fixes yet. No clock runs until upstream publishes a fix.
export function waitingOnUpstream(r: Part): boolean {
  return r.advisories.length > 0 && r.advisories.every((a) => !a.fixedVersion);
}

// The state shown for a part: current; waiting on upstream (on the newest version, open advisory without a fix); behind; or not a version tag.
export function partState(r: Part): 'current' | 'waiting' | 'behind' | 'not_checked' {
  if (r.status === 'not_checked') return 'not_checked';
  if (r.status === 'current') return 'current';
  return onNewestPatch(r) && waitingOnUpstream(r) ? 'waiting' : 'behind';
}

// The phases that the rollback check records. Every one must be there and true; a false one fails; a missing one is not a pass.
export const ROLLBACK_PHASES = ['before_upgrade', 'after_upgrade', 'after_rollback'];
export function rollbackState(phases: Record<string, boolean> | undefined | null): 'passed' | 'failed' | 'unknown' {
  const p = phases ?? {};
  if (Object.values(p).some((v) => v === false)) return 'failed';
  return ROLLBACK_PHASES.every((k) => p[k] === true) ? 'passed' : 'unknown';
}

// Counts that a report may not have are null, never 0.
export const count = (n: unknown): number | null => (typeof n === 'number' && Number.isFinite(n) ? n : null);

export function ownImage(detail: Check['detail']): {critical: number | null; high: number | null} {
  return {critical: count(detail?.ownImage?.critical), high: count(detail?.ownImage?.high)};
}

// A check that did not run shows why, once, for every check: never a count or a value that it does not have.
export function notRunText(check: Check): string | null {
  if (check.status !== 'not_run') return null;
  return `Not run: ${sentence(check.reason)}${check.allowedReason ? ` ${check.allowedReason}` : ''}`;
}

// Version currency, apart from the advisories: how many checked parts are on the newest patch of their line, which are outdated, and which parts
// have an open advisory that no release fixes (on the newest version or not).
export function currency(rows: Report['versions']): {checked: number; onNewest: number; outdated: string[]; unfixedAdvisory: string[]} {
  const checked = (rows ?? []).filter((r) => r.status !== 'not_checked');
  return {
    checked: checked.length,
    onNewest: checked.filter(onNewestPatch).length,
    outdated: checked.filter((r) => !onNewestPatch(r)).map((r) => r.name),
    unfixedAdvisory: checked.filter(waitingOnUpstream).map((r) => r.name),
  };
}

// The value shown on a card: the report's own, except for the versions check, whose count the overview computes from the versions.
export function shownValue(check: Check, rows: Report['versions']): string {
  if (check.status === 'not_run') return 'No value';
  if (check.id === 'versions' && rows) {
    const c = currency(rows);
    return `${c.onNewest} of ${c.checked} checked parts on the newest patch of their line`;
  }
  return check.value ?? 'No value';
}
