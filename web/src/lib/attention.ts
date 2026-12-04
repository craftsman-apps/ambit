import { useMe, useModels, useRequests, useRules, useServers } from "@/api";

// What waits for the signed-in person or needs attention, in one list. The menu turns it into badges; the Overview
// can use the same list (issue #507), so both say the same.
//   waiting    something waits for this person (a server request, for people who can decide it)
//   attention  something is not working: ready is not "True" (a rule that is not applied, a model that is not ready,
//              a server that is not ready), or a server's tools changed since approval. One rule for all three
//              kinds, the same as the Needs attention filter of the Access rules page and the Overview card.
export type SectionId = "govern" | "evidence" | "you" | "settings";
export type Severity = "waiting" | "attention";
export type AttentionItem = { path: string; section: SectionId; severity: Severity; count: number; words: string };

export function useAttention(): AttentionItem[] {
  const role = useMe().data?.role;
  const rules = useRules().data ?? [];
  const models = useModels().data ?? [];
  const servers = useServers().data ?? [];
  const requests = useRequests().data ?? [];
  const waiting = role === "admin" || role === "approver" ? requests.filter((q) => !q.decision && !q.state).length : 0;
  const items: AttentionItem[] = [];
  const add = (path: string, severity: Severity, count: number, words: string) => {
    if (count > 0) items.push({ path, section: "govern", severity, count, words: `${count} ${words}` });
  };
  add("/models", "attention", models.filter((m) => m.ready !== "True").length, "need attention");
  add("/access-rules", "attention", rules.filter((r) => r.ready !== "True").length, "need attention");
  add("/servers", "waiting", waiting, waiting === 1 ? "request waiting for an approver" : "requests waiting for an approver");
  add("/servers", "attention", servers.filter((s) => s.ready !== "True" || s.changedTools.length > 0).length, "need attention");
  return items;
}
