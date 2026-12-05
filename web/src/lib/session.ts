import type { QueryClient } from "@tanstack/react-query";
import { ApiError, type Me } from "@/api";

// Who this browser is signed in as, from the /api/me answer. A different person (or role) is a different value.
export const sessionOf = (m: Me | null | undefined) => (m ? `${m.email}\n${m.role}` : "");

// Another person can sign in, in another tab of the same browser (the cookie is shared). The page of this tab then holds the
// first person's answers (all keys, key events, audit rows, service accounts), and no cache reset is sure to drop all of them
// (a refused read keeps the old data, a paged list keeps the previous page). So:
//  - a read that answers 401 or 403, and a return to this tab, ask /api/me again;
//  - when /api/me names another person (or role), the page is loaded again from the start.
export function watchSession(qc: QueryClient) {
  let last: string | undefined;
  window.addEventListener("focus", () => void qc.invalidateQueries({ queryKey: ["me"] }));
  return qc.getQueryCache().subscribe((ev) => {
    if (ev.type !== "updated") return;
    const { action, query } = ev;
    if (query.queryKey[0] === "me") {
      if (action.type !== "success") return;
      const now = sessionOf(query.state.data as Me | null | undefined);
      if (last !== undefined && last !== now) window.location.reload();
      last = now;
    } else if (action.type === "error" && action.error instanceof ApiError && (action.error.status === 401 || action.error.status === 403)) {
      void qc.invalidateQueries({ queryKey: ["me"] });
    }
  });
}
