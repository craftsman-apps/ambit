import type { QueryClient } from "@tanstack/react-query";
import { ApiError, type Me } from "@/api";

// Who this browser is signed in as, from the /api/me answer. A different person (or role) is a different value.
export const sessionOf = (m: Me | null | undefined) => (m ? `${m.email}\n${m.role}` : "");

// Another person can sign in, in another tab of the same browser (the cookie is shared). The cache of this tab then holds the
// first person's answers (all keys, key events, service accounts), and a refused read keeps showing them. So:
//  - a read that answers 401 or 403 asks /api/me again;
//  - when /api/me names another person (or role), every other answer is dropped and the open pages read again.
export function watchSession(qc: QueryClient) {
  let last: string | undefined;
  return qc.getQueryCache().subscribe((ev) => {
    if (ev.type !== "updated") return;
    const { action, query } = ev;
    if (query.queryKey[0] === "me") {
      if (action.type !== "success") return;
      const now = sessionOf(query.state.data as Me | null | undefined);
      if (last !== undefined && last !== now) void qc.resetQueries({ predicate: (q) => q.queryKey[0] !== "me" });
      last = now;
    } else if (action.type === "error" && action.error instanceof ApiError && (action.error.status === 401 || action.error.status === 403)) {
      void qc.invalidateQueries({ queryKey: ["me"] });
    }
  });
}
