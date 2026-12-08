import { useQuery } from "@tanstack/react-query";
import { ApiError, getJSON } from "@/api";
import { listQuery, replayApi, type ListState, type Replay, type SessionAnswer, type SessionsAnswer } from "@/lib/sessions";

// The reads of the Sessions pages (admins only: pass enabled). The answers hold metadata only, never content.

// Two answers of the API need words: the table is not there yet (503), and the audit store does not answer (502).
function plain(e: unknown): unknown {
  if (e instanceof ApiError && e.status === 503) return new Error("Sessions are not ready yet. The console creates the sessions table after the audit store has started. Try again in a few minutes.");
  if (e instanceof ApiError && e.status === 502) return new Error("The audit store did not answer. Sessions need audit to be on (evidence.enabled) and a running ClickHouse.");
  return e;
}
const read = async <T,>(url: string): Promise<T> => { try { return await getJSON<T>(url); } catch (e) { throw plain(e); } };

export const useSessions = (s: ListState, enabled: boolean) => useQuery({ queryKey: ["sessions", s], enabled, retry: false, staleTime: 30_000,
  queryFn: () => read<SessionsAnswer>(`/api/sessions?${listQuery(s)}`) });
export const useSession = (r: Replay | undefined, all: boolean, enabled: boolean) => useQuery({ queryKey: ["session", r, all], enabled: enabled && !!r, retry: false, staleTime: 30_000,
  // switching "all calls" keeps the steps on the page until the new answer is in; another session never shows the first one's steps
  placeholderData: (prev: SessionAnswer | undefined, q: { queryKey: readonly unknown[] } | undefined) => (JSON.stringify(q?.queryKey[1]) === JSON.stringify(r) ? prev : undefined),
  queryFn: () => read<SessionAnswer>(replayApi(r!, all)) });
