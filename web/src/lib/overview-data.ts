import { useQuery } from "@tanstack/react-query";
import { useRouterState } from "@tanstack/react-router";
import { ATTENTION_STALE, getJSON, useMe } from "@/api";
import type { AgentSettings, AgentView } from "@/lib/agents";
import type { UsageDay } from "@/lib/overview";
import type { KeyList } from "@/routes/keys";

// The data the Overview and useAttention() read beyond the shared lists in api.ts. Every admin-only endpoint is asked
// only for an admin (a viewer never calls one). Query keys match the pages that read the same endpoint, so a change made on
// a page refreshes the Overview too.

export const useIsAdmin = () => useMe().data?.role === "admin";

export type Dependency = { name: string; purpose: string; mode: string; whenDown: string; healthy: boolean; detail: string };
// Asked every 30 seconds on the Overview only; on any other page it is read when the menu mounts and then left alone.
export function useDependencies() {
  const admin = useIsAdmin();
  const onOverview = useRouterState({ select: (s) => s.location.pathname === "/" });
  return useQuery({ queryKey: ["dependencies"], enabled: admin, retry: 1, staleTime: ATTENTION_STALE, refetchInterval: onOverview ? 30_000 : false,
    queryFn: () => getJSON<Dependency[]>("/api/dependencies") });
}

export type BudgetLite = { name: string; group: string; groupLimit: number | null; userLimit: number | null; groupUsed: number; users: { used: number; spent: number }[];
  groupDollarLimit: string; userDollarLimit: string; groupSpent: number; ready: string };
export const useBudgets = () => useQuery({ queryKey: ["budgets"], enabled: useIsAdmin(), retry: 1, staleTime: ATTENTION_STALE, queryFn: () => getJSON<BudgetLite[]>("/api/budgets") });

export type AgentList = { agents: AgentView[]; settings: AgentSettings };
// An admin sees every agent, everyone else their own.
export function useAgentList() {
  const admin = useIsAdmin();
  const role = useMe().data?.role;
  return useQuery({ queryKey: ["agents", "list", admin], enabled: !!role, retry: 1, staleTime: ATTENTION_STALE, refetchInterval: 60_000,
    queryFn: () => getJSON<AgentList>(admin ? "/api/agents?all=true" : "/api/agents") });
}

// Every key, for the admin: only the status is read here, so ?lastUsed=false keeps the audit store out of it (the menu
// asks on every page). A key that stops within 7 days is not urgent to the minute.
export const useAllKeys = () => useQuery({ queryKey: ["admin-keys", "status"], enabled: useIsAdmin(), retry: 1, staleTime: 300_000, queryFn: () => getJSON<KeyList>("/api/admin/keys?lastUsed=false") });
// The person's own keys: the same request as the banner on every page, so it is one request.
export const useOwnKeys = () => useQuery({ queryKey: ["keys", false], staleTime: ATTENTION_STALE, refetchInterval: 60_000, queryFn: () => getJSON<KeyList>("/api/keys?lastUsed=false") });

export type UnfinishedLite = { model?: string; app?: string; operation: string };
export const useUnfinishedModels = () => useQuery({ queryKey: ["unfinished-models"], enabled: useIsAdmin(), retry: false, staleTime: ATTENTION_STALE, queryFn: () => getJSON<UnfinishedLite[]>("/api/models/unfinished") });
export const useUnfinishedApps = () => useQuery({ queryKey: ["unfinished"], enabled: useIsAdmin(), retry: false, staleTime: ATTENTION_STALE, queryFn: () => getJSON<UnfinishedLite[]>("/api/apps/unfinished") });

// ---- Overview only ----

export type Figures = { requests: number; refused: number; failed: number; wouldRefuse: number; inputTokens: number; outputTokens: number; unpricedTokens: number; cost?: number };
export type UsageSummary = {
  summary: boolean; from: string; to: string; days: number; countedSince?: string; costNote?: string; unpricedModels: string[];
  totals: Figures; daily: UsageDay[]; previous?: { totals: Figures; daily: UsageDay[] };
};
// Same endpoint, period and query key as the Usage page on 7 days (apiQuery in lib/usage.ts), so both pages share one cached
// answer and each day is the same number there (compare=true adds the 7 days before).
export const useUsageSummary = () => useQuery({ queryKey: ["usage", "summary", "period=7d&compare=true"], enabled: useIsAdmin(), retry: false, refetchInterval: 60_000,
  queryFn: () => getJSON<UsageSummary>("/api/usage/summary?period=7d&compare=true") });

export type CallLite = { time: string; email: string; method: string; server: string; tool: string; model: string; status: string; error: string; agent?: string };
export type CallList = { calls: CallLite[]; total: number | null };
const last24h = () => encodeURIComponent(new Date(Date.now() - 864e5).toISOString());
// The newest refused calls of the last 24 hours (Audit's own filter outcome=refused).
export const useRefusals = () => useQuery({ queryKey: ["overview-refused"], enabled: useIsAdmin(), retry: false, refetchInterval: 60_000,
  queryFn: () => getJSON<CallList>(`/api/audit?outcome=refused&limit=5&protocol=false&from=${last24h()}`) });
// How many calls of the last 24 hours the prompt guard acted on (guard=any); limit 1, the count is the total.
export const useGuardCount = () => useQuery({ queryKey: ["overview-guard"], enabled: useIsAdmin(), retry: false, refetchInterval: 60_000,
  queryFn: () => getJSON<CallList>(`/api/audit?guard=any&limit=1&protocol=false&from=${last24h()}`) });
