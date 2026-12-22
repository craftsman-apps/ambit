// The Ambit Proven report of one release (hack/proven-report.py, schema ambit.proven-report/v1). Fields are documented in the
// header of hack/proven-report.py. The fields below are the ones the page reads; `detail` differs by check.
export type Status = 'pass' | 'warn' | 'fail' | 'not_run' | 'info';
export type Group = 'secure' | 'measured' | 'reliable' | 'current';

export type Raw = {file: string; url: string};
export type Check = {
  id: string;
  group: Group;
  title: string;
  status: Status;
  gate: boolean;
  value: string | null;
  summary: string;
  reason: string;
  allowedReason?: string;
  detail: Record<string, any>;
  raw: Raw | null;
};
export type Mark = {id: string; label: string; value: string; detail: string; href: string};
export type Measured = {
  label: string; runner: string; os: string; image: string | null; imageVersion: string | null; cpu: string; memoryGiB: number | null;
  kind: string | null; kubernetes: string | null; started: string | null; finished: string | null; run: string | null; raw: Raw | null;
};
export type Timing = {p50_ms: number; p95_ms: number; p99_ms: number | null};
export type NotComparable = {baseline: string; rate: number; cases: string[]; reason: string; previous: {p50_ms: number; p99_ms: number}; candidate: {p50_ms: number; p99_ms: number}};
export type Report = {
  schema: string; version: string; tag: string; commit: string; date: string; generatedAt: string;
  result: 'passed' | 'passed with warnings' | 'failed';
  summary: {passed: number; warned: number; failed: number; notRun: number; info: number};
  blocking: {id: string; title: string; kind: 'failed' | 'not_run'; reason: string}[];
  measuredOn: Measured | null;
  checks: Check[];
  comparison: {previous: string | null; rows: {case: string; rate: number; previous: Timing; candidate: Timing; p99Reason?: string}[]; notComparable?: NotComparable[]; rule?: string} | null;
  versions: {
    name: string; kind: string; pinned: string; line: string | null; sameLine: string | null; newest: string | null; status: 'current' | 'behind' | 'waiting_on_upstream' | 'not_checked';
    advisories: {id: string; severity: string; fixedVersion: string | null; days: number | null; waiting: string | null; url: string | null}[];
  }[] | null;
  attack: {lists: {id: string; name: string; version: string | null; source: string | null; tested: number; out_of_scope: number; failed: number; not_run: number; total: number}[]; docs: string} | null;
  notCovered: {title: string; text: string; when: string}[];
  marks: Mark[];
};
// What the plugin hands to the page: the report and one line for each report on the site (newest first).
export type HistoryItem = {version: string; date: string; result: Report['result']; summary: Report['summary']};
export type PageData = {report: Report; history: HistoryItem[]; newest: boolean; alias: boolean};
