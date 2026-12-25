import { useQuery } from "@tanstack/react-query";

export type Me = {
  email: string;
  name: string;
  role: "admin" | "approver" | "viewer";
  groups?: string[];
  bootstrap: boolean;
};

export type LoginOptions = { bootstrap: boolean; namespace: string; sso: { id: string; name: string }[] };

// null means "not signed in"; any other failure is an error.
export function useMe() {
  return useQuery({
    queryKey: ["me"],
    retry: false,
    queryFn: async (): Promise<Me | null> => {
      const r = await fetch("/api/me", { credentials: "same-origin" });
      if (r.status === 401) return null;
      if (!r.ok) throw new Error(`/api/me returned ${r.status}`);
      return r.json();
    },
  });
}

export function useLoginOptions() {
  return useQuery({
    queryKey: ["login-options"],
    queryFn: async (): Promise<LoginOptions> => {
      const r = await fetch("/api/login-options");
      if (!r.ok) throw new Error(`/api/login-options returned ${r.status}`);
      return r.json();
    },
  });
}

export type ModelPrice = { inputPerMillionTokens: string; outputPerMillionTokens: string; cachedInputPerMillionTokens?: string; cacheWriteInputPerMillionTokens?: string };
export type ModelView = {
  name: string; displayName: string; model: string; provider: string;
  // For everyone but an admin, allowedGroups and allowedUsers hold the reader's own group and address only: both empty
  // means "not open to you", not "nobody".
  allowedGroups: string[]; allowedUsers: string[]; allSignedIn: boolean; ready: string; message?: string;
  price: ModelPrice | null;
  // Admins only. keySecret: the Secret of credentialsRef ("" with the gateway's cloud identity). consoleKey: the console
  // created it for this model, so an admin can change the key. baseURL and additionalBaseURLs hide a user name or password.
  keySecret?: string; consoleKey?: boolean; baseURL?: string; additionalBaseURLs?: string[];
};
// A model's price and the suggestion from LiteLLM's list (admins only).
export type PriceInfo = {
  price: ModelPrice | null;
  suggestion: (ModelPrice & { key: string; source: string; commit: string; date: string }) | null;
  listError: string; licenceURL: string;
};
// One condition on one argument of a tool call (requirement 8); ambit-guard enforces it.
export type ArgumentRule = { name: string; oneOf?: string[]; notContains?: string[]; min?: string; max?: string };
export type ServerAccess = { name: string; tools?: string[]; arguments?: ArgumentRule[] };
export type RuleView = {
  name: string; displayName: string; groups: string[]; users: string[]; allSignedIn: boolean; models: string[]; servers: ServerAccess[];
  ready: string; reason?: string; message?: string; gitManaged: boolean; createdBy?: string;
  version?: string; // admins: the edit form sends it back, so a form that is out of date is refused (409)
};
export type RuleDetail = RuleView & { // the merged gateway expression is for admins: it names the groups of every rule
  effective?: { model: string; modelName: string; cel: string }[];
  effectiveServers?: { server: string; cel: string }[];
};
export type RuleInput = { displayName?: string; name?: string; groups: string[]; users: string[]; allSignedIn: boolean; models: string[]; servers: ServerAccess[]; version?: string };

export type Tool = { name: string; description?: string; readOnlyHint?: boolean; destructiveHint?: boolean };
// One changed or new tool for the approval screen (issue 668): each field that the approval covers, as JSON text (never parsed, so a number keeps its digits).
export type ToolField = { name: string; now: string; was?: string; changed: boolean };
export type ToolChange = { name: string; kind: "new" | "changed"; fields: ToolField[]; noEarlier?: boolean; tooLarge?: number; notRecorded?: boolean };
export type ServerView = {
  name: string; displayName: string; connection: string; transport: string; ready: string;
  // Admins only: where it runs, the status text, who asked for it and who approved it.
  image?: string; url?: string; message?: string; requestedBy?: string; approvedBy?: string; addedBy?: string; reader?: string;
  temporaryFolder?: TemporaryFolder;
  toolsReadMessage?: string; toolChanges?: ToolChange[]; toolsVersion?: string;
  // Everyone but an admin: the approved tools only, the changed ones by name, and newTools, the count of never approved ones.
  tools: Tool[]; changedTools: string[]; newTools?: number;
  toolsReadAt?: string; toolsRead?: string; toolsReadReason?: string; gitManaged: boolean; rules: string[]; toolPinningOff: boolean; frontDoor?: boolean;
};
export type RequestView = {
  uid: string;
  name: string; serverName: string; displayName: string; image: string; url: string; connection: string; transport: string; reason: string;
  requestedBy: string; requestedAt: string; decision: "" | "Approved" | "Denied" | "Withdrawn"; decidedBy: string; decidedAt: string | null; comment: string;
  pullRequest: string;
  // Settings that an approval copies and the request form does not send; only approvers and admins get them.
  settings?: { env?: { name: string; value?: string; secretKeyRef?: { name: string; key: string } }[]; args?: string[]; mcpPort?: number; resultCompression?: object };
  // GitOps: set while an approval waits for its pull request; note says why a request went back to waiting.
  state: "" | "PullRequestOpen" | "PullRequestUnknown"; note: string;
  // Who is approving the request right now (its claim); "" when nobody is. Decisions are not offered meanwhile.
  approvingBy?: string;
};
export type PullRequest = { number: number; url: string; title: string; branch: string; author?: string };
// A change in GitOps mode answers 202 with the pull request it opened; nothing changed yet.
export type Proposed = { pullRequest: PullRequest };
export type ChangeStep = { name: string; state: "done" | "waiting" | "failed" | "skipped"; detail?: string };
export type Change = PullRequest & { merged: boolean; closed: boolean; verb: string; kind: string; name: string; steps: ChangeStep[] };
export const isProposed = (v: unknown): v is Proposed => !!v && typeof v === "object" && "pullRequest" in v;
export type Config = {
  mode: "direct" | "gitops"; namespace?: string; repository?: string; branch?: string;
  // The access mode as the controller published it; pending is a change agentgateway has not applied (admins only).
  accessMode: "enforce" | "audit"; modeSince?: string; rulesVersion?: string; rulesSince?: string;
  pending?: { mode: string; rulesVersion: string; step: string; error?: string; objects?: string[] };
  version?: string; // the installed Ambit version
  testModels?: boolean; // "Send test call" on the model page works too
  testCalls?: boolean; // the test buttons of the server page work (console.testCalls.enabled, keys on)
};
// The answer to a press of a test button (docs/maintainers/console-test-key.md): plain words, never a key.
export type TestResult = { kind: "tools" | "call"; outcome: "answered" | "refused" | "failed" | "reached"; text: string; ms: number; keyId?: string };
export type TemporaryFolder = { sizeMiB: number; mountPath?: string };
export type RequestInput = { serverName: string; displayName: string; image: string; url: string; connection: string; transport: string; reason: string; temporaryFolder?: TemporaryFolder };
export type MyAccess = {
  groups: string[]; models: string[];
  servers: { server: string; allTools: boolean; tools: string[]; rules: string[] }[];
};
// A person's own budget (GET /api/me/budget). A person limit has limit, own used and percent (used and percent are absent
// when unknown, never 0). A group limit has state only: never the group's limit, use or percent.
export type MyBudgetLimit = {
  per: "person" | "group"; window: "month" | "week" | "day" | "minute"; kind: "dollars" | "requests";
  limit?: number; used?: number | null; percent?: number | null; state?: "available" | "almost used" | "reached";
  resetsAt: string; countedSince?: string;
};
export type MyBudgetView = { group: string; enforced: boolean; limits: MyBudgetLimit[] };
export type MyBudget = { budgets: MyBudgetView[]; countsMissing: boolean };

// An error from the console API: Message is plain words for the person; Field names the form field it belongs to
// (the server sets it for an input mistake), so a form can show it next to that field.
export class ApiError extends Error {
  status: number;
  field?: string;
  constructor(message: string, status: number, field?: string) {
    super(message);
    this.status = status;
    this.field = field;
  }
}

// What a person reads when the answer has no message of its own.
export function plainStatus(status: number): string {
  if (status === 401) return "You are signed out. Sign in again.";
  if (status === 403) return "You are not allowed to do this. Ask an admin.";
  if (status === 404) return "The console could not find this. Reload the page and try again.";
  if (status === 408 || status === 504) return "The console took too long to answer. Try again.";
  if (status === 409) return "This conflicts with something that already exists. Reload the page and try again.";
  if (status === 413) return "What you sent is too large.";
  if (status === 429) return "There were too many requests. Wait a moment and try again.";
  if (status >= 500) return "The console had a problem. Try again. If it happens again, ask an admin to look at the console log.";
  return `The console answered with an error (status ${status}).`;
}

async function failure(r: Response): Promise<ApiError> {
  const body = await r.json().catch(() => null);
  const message = typeof body?.error === "string" && body.error !== "" ? body.error : plainStatus(r.status);
  return new ApiError(message, r.status, typeof body?.field === "string" ? body.field : undefined);
}

// fetch fails with a TypeError when the console cannot be reached at all.
async function send(url: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(url, init);
  } catch {
    throw new ApiError("Could not reach the console. Check your network connection and try again.", 0);
  }
}

export async function getJSON<T>(url: string): Promise<T> {
  const r = await send(url, { credentials: "same-origin" });
  if (r.status === 401) { window.location.assign("/login"); throw new ApiError("signed out", 401); }
  if (!r.ok) throw await failure(r);
  return r.json();
}

export async function sendJSON(method: string, url: string, body?: unknown) {
  const r = await send(url, {
    method, credentials: "same-origin",
    headers: body === undefined ? {} : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!r.ok) throw await failure(r);
  return r.status === 204 ? null : r.json();
}

// The menu reads these lists on every page (useAttention), so its observers pass { staleTime: ATTENTION_STALE }: the list is
// not asked again at each click. A page that shows the list keeps staleTime 0 and reads it again when it opens or gets focus;
// a change made in the console refreshes its list at once (mutations invalidate their keys).
export const ATTENTION_STALE = 30_000;
type Fresh = { staleTime?: number; enabled?: boolean; retry?: number; refetchInterval?: number };
export const useModels = (o?: Fresh) => useQuery({ queryKey: ["models"], ...o, queryFn: () => getJSON<ModelView[]>("/api/models") });
export const useRules = (o?: Fresh) => useQuery({ queryKey: ["rules"], ...o, queryFn: () => getJSON<RuleView[]>("/api/access-rules") });
// The budgets (admins only: pass { enabled } for a page that others open too). One query key for every page that reads them.
export type UserUse = { email: string; used: number; spent: number };
// One limit of a Budget with what is used of it in the current window: used for the whole group, users for a person limit.
export type BudgetLimit = { window: "month" | "week" | "day" | "minute"; kind: "dollars" | "requests"; per: "group" | "person"; limit: number;
  used: number | null; percent: number | null; users?: { email: string; used: number; percent: number }[]; resetsAt: string; countedSince?: string; unknown?: boolean };
export type BudgetView = { name: string; group: string; groupLimit: number | null; userLimit: number | null; groupUsed: number; users: UserUse[];
  groupDollarLimit: string; userDollarLimit: string; groupSpent: number; groupMinuteLimit?: number | null; userMinuteLimit?: number | null;
  groupWeekDollarLimit?: string; userWeekDollarLimit?: string; groupMonthDollarLimit?: string; userMonthDollarLimit?: string; limits?: BudgetLimit[]; places?: number;
  ready: string; reason?: string; message: string; resetsAt: string; countsMissing?: boolean; gitManaged: boolean; version: string; alertAtPercent?: number[] };
export const useBudgets = (o?: Fresh) => useQuery({ queryKey: ["budgets"], ...o, queryFn: () => getJSON<BudgetView[]>("/api/budgets") });
// The gateway addresses for the setup steps and test calls (null when the console does not know them). It is the same request as
// the person's key list without last use (the menu's banner asks it too, so it is one request): same query key, only the addresses are read.
export type GatewayUrls = { llm: string; mcp: string };
// The person's own keys, one definition for every reader (the keys page, the banner, the menu, the setup steps): the same query key
// and request. Without last use it costs no audit query, and it is the one the menu asks on every page.
export const ownKeysQuery = <T,>(lastUsed: boolean) => ({ queryKey: ["keys", lastUsed] as const, staleTime: lastUsed ? 0 : ATTENTION_STALE, refetchInterval: 60_000,
  queryFn: () => getJSON<T>(lastUsed ? "/api/keys" : "/api/keys?lastUsed=false") });
export const useGatewayUrls = () => useQuery({ ...ownKeysQuery<{ urls?: GatewayUrls }>(false), select: (d): GatewayUrls | null => d.urls ?? null });
export type GroupView = { name: string; source: "rules" | "sign-in" | "both" };
export const useGroups = (enabled = true) => useQuery({ queryKey: ["groups"], enabled, queryFn: () => getJSON<GroupView[]>("/api/groups") });
export const useRule = (name?: string) =>
  useQuery({ queryKey: ["rule", name], enabled: !!name, queryFn: () => getJSON<RuleDetail>(`/api/access-rules/${encodeURIComponent(name!)}`) });
export const useServers = (o?: Fresh) => useQuery({ queryKey: ["servers"], ...o, queryFn: () => getJSON<ServerView[]>("/api/servers") });
// While someone approves a request the list is read again every 3 seconds, so the page shows when the approval is over.
export const useRequests = (o?: Fresh) => useQuery({ queryKey: ["server-requests"], ...o, refetchInterval: (q) => q.state.data?.some((r) => r.approvingBy) ? 3000 : false, queryFn: () => getJSON<RequestView[]>("/api/server-requests") });
// The other approvers and admins who signed in to the console in the last 90 days (never the caller). Empty: nobody else
// is known who could decide, so a request would wait. Ambit has no user directory; it knows only people who signed in.
export type Approvers = { approvers: { email: string; role: "admin" | "approver" }[] };
export const useApprovers = () => useQuery({ queryKey: ["approvers"], queryFn: () => getJSON<Approvers>("/api/server-requests/approvers") });
export const useMyAccess = (o?: Fresh) => useQuery({ queryKey: ["my-access"], ...o, queryFn: () => getJSON<MyAccess>("/api/me/access") });
export const useMyBudget = (o?: Fresh) => useQuery({ queryKey: ["my-budget"], ...o, queryFn: () => getJSON<MyBudget>("/api/me/budget") });
export const useConfig = () => useQuery({ queryKey: ["config"], staleTime: 60_000, refetchInterval: 60_000, queryFn: () => getJSON<Config>("/api/config") });
export const useChanges = (enabled: boolean) =>
  useQuery({ queryKey: ["changes"], enabled, queryFn: () => getJSON<PullRequest[]>("/api/changes") });
export type ConnectionView = {
  name: string; displayName: string; state: "not-connected" | "connected" | "broken"; error?: string;
  connectedAt?: string; checkedAt?: string; revocable: boolean; connectURL: string; servers: string[];
};
export const useConnections = (o?: Fresh) => useQuery({ queryKey: ["connections"], ...o, queryFn: () => getJSON<ConnectionView[]>("/api/connections") });

export type Placeholder = { name: string; label: string; pattern: string; example: string };
export type PresetView = { id: string; version: number; displayName: string; category: string; serverHost: string; serverURL: string;
  scopes: string[]; setup: string; placeholders: Placeholder[]; clientIDLabel: string; clientSecretLabel: string;
  requires?: string; preview: boolean; revokes: boolean; testedOn?: string; docs: string };
export type PresetOverrides = { serverURL?: string; scopes?: string[] };
export type PresetAddInput = { operation: string; preset: string; version: number; name: string; displayName: string;
  clientID: string; clientSecret: string; values: Record<string, string>; overrides?: PresetOverrides };
export type Unfinished = { operation: string; app: string; missing: string[]; pullRequest?: PullRequest };
export type EffectiveAccess = { allSignedIn: boolean; groups: string[]; users: string[]; allTools: boolean; tools: Record<string, string[]>; toolUsers: Record<string, string[]> };

// The person page (GET /api/people/{id}) and the App page (GET /api/apps/{name}/page), both for admins only.
export type PersonGrant = { rule: string; via: "everyone" | "group" | "address"; group?: string; limited?: boolean };
export type PersonPageData = {
  email: string; person: string; state: "active" | "held" | "offboarded"; groups: string[]; groupsAsOf: string | null;
  oauthGroups: string[]; oauthGroupsAsOf: string | null; rulesNotActive: boolean;
  accessMode: "enforce" | "audit" | ""; earlierAgentGroups: boolean; grantDays: number;
  models: { name: string; displayName: string; router: boolean; grants: PersonGrant[] }[];
  servers: { name: string; displayName: string; all: PersonGrant[]; tools: { name: string; grants: PersonGrant[] }[] }[];
  keys: import("@/routes/keys").KeyView[];
  agents: { name: string; displayName: string; mode: string; state: string; useKnown: boolean; lastUsed: string | null }[];
  connections: { app: string; displayName: string; connectedAt: string; state: string }[];
  // A limit for each person holds this person's use; no other person is in the answer.
  budgets: (Pick<BudgetView, "name" | "group" | "ready" | "message" | "countsMissing"> & { limits: BudgetLimit[] })[];
  budgetCountsMissing?: boolean; // a budget of another group can be missing
  offboarding: { at: string; trigger: string; keysDeleted: number; sessionsEnded: number; gatewayBlocked: boolean; agentsStopRequested: number;
    grants: { connection: string; revokedAtProvider: boolean; error?: string }[] }[];
};
export type AppPageData = {
  name: string; displayName: string; authorizationURL: string; tokenURL: string; revocationURL: string; clientID: string; scopes: string[];
  ready: string; message: string; gitManaged: boolean; createdBy: string; preset?: string; newerPreset?: { version: number; changes: string[] };
  bound: boolean; bindTo?: string; callbackURL: string; clientSecretSet: boolean;
  servers: { name: string; displayName: string }[];
  people: { email: string; person: string; connectedAt: string; checkedAt: string; state: string }[];
};
