// The decisions of the Ambit Proven overview that depend on the data of a report. Plain TypeScript, so that
// site/scripts/proven-overview.test.mjs can test them with reports that passed, failed and did not run.
import type {Check, Report} from './types';

type Part = NonNullable<Report['versions']>[number];

export const sentence = (s: string): string => (/[.!?]$/.test(s) ? s : `${s}.`);

// A part is "waiting on upstream" when it has an open advisory and none of its advisories has a fixed release. No clock runs until
// upstream publishes a fix. The report itself says "behind"; the overview says why.
export function waitingOnUpstream(r: Part): boolean {
  return r.status === 'behind' && r.advisories.length > 0 && r.advisories.every((a) => !a.fixedVersion);
}

// The result of the rollback check: every phase must be present and true.
export function rollbackState(phases: Record<string, boolean> | undefined | null): 'passed' | 'failed' | 'unknown' {
  const values = Object.values(phases ?? {});
  if (values.length === 0) return 'unknown';
  return values.every((v) => v === true) ? 'passed' : 'failed';
}

// Counts that a report may not have are null, never 0.
export const count = (n: unknown): number | null => (typeof n === 'number' && Number.isFinite(n) ? n : null);

export function ownImage(detail: Check['detail']): {critical: number | null; high: number | null} {
  return {critical: count(detail?.ownImage?.critical), high: count(detail?.ownImage?.high)};
}

// The sentence of the Best Practices check, by its real status: a check that did not run says why; one that ran shows its value.
export function bestPracticesText(check: Check): string {
  if (check.status === 'not_run') return `Not run: ${sentence(check.reason)}${check.allowedReason ? ` ${check.allowedReason}` : ''}`;
  return check.value ?? check.summary;
}

// Version currency apart from unresolved advisories: how many checked parts are current, and which ones wait on an upstream fix.
export function currency(rows: Report['versions']): {checked: number; current: number; waiting: string[]; behind: string[]} {
  const list = rows ?? [];
  const checked = list.filter((r) => r.status !== 'not_checked');
  return {
    checked: checked.length,
    current: checked.filter((r) => r.status === 'current').length,
    waiting: checked.filter(waitingOnUpstream).map((r) => r.name),
    behind: checked.filter((r) => r.status === 'behind' && !waitingOnUpstream(r)).map((r) => r.name),
  };
}
