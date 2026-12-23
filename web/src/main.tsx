import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createRootRoute, createRoute, createRouter, Outlet, redirect, RouterProvider } from "@tanstack/react-router";
import { ApiError } from "@/api";
import { SessionsNavProvider } from "@/components/sessions-nav";
import { LoginPage } from "@/routes/login";
import { HomePage } from "@/routes/home";
import { AccessRulesPage } from "@/routes/access-rules";
import { EditRulePage, NewRulePage, ruleFormSearch } from "@/routes/access-rule-form";
import { ModelsPage } from "@/routes/models";
import { ModelPage } from "@/routes/model-detail";
import { ServersPage } from "@/routes/servers";
import { ServerNewPage } from "@/routes/server-new";
import { ServerPage } from "@/routes/server-detail";
import { SSOPage } from "@/routes/sso";
import { ConnectionsPage } from "@/routes/connections";
import { OffboardingPage } from "@/routes/offboarding";
import { EvidencePage } from "@/routes/evidence";
import { AppsPage } from "@/routes/apps";
import { AppPresetPage } from "@/routes/app-preset";
import { AppPage } from "@/routes/app-page";
import { PersonPage } from "@/routes/person-page";
import { AuditPage, auditSearch } from "@/routes/audit";
import { UsagePage } from "@/routes/usage";
import { SessionsPage } from "@/routes/sessions";
import { SessionReplayPage } from "@/routes/session-replay";
import { usageSearch } from "@/lib/usage";
import { watchSession } from "@/lib/session";
import { SavingsPage } from "@/routes/savings";
import { BudgetsPage } from "@/routes/budgets";
import { DependenciesPage } from "@/routes/dependencies";
import { KeysPage } from "@/routes/keys";
import { KeyPage } from "@/routes/key-detail";
import { addressDropped, keyIdOf } from "@/lib/key-detail";
import { CLIPage } from "@/routes/cli";
import { AgentsPage } from "@/routes/agents";
import { AgentPage } from "@/routes/agent-detail";
import { AgentEditPage } from "@/routes/agent-edit";
import { SettingsKeysPage } from "@/routes/settings-keys";
import { CapturePage, CaptureWindowPage } from "@/routes/capture";
import { ServiceAccountsPage } from "@/routes/service-accounts";
import { ServiceAccountPage } from "@/routes/service-account-detail";
import "@fontsource/ibm-plex-sans/400.css";
import "@fontsource/ibm-plex-sans/500.css";
import "@fontsource/ibm-plex-sans/600.css";
import "@fontsource/ibm-plex-mono/400.css";
import "@fontsource/ibm-plex-mono/500.css";
import "./index.css";

// A read the server refused or did not find (4xx) gives the same answer again: show it at once instead of after three tries.
const queryClient = new QueryClient({ defaultOptions: { queries: { retry: (n, e) => n < 3 && !(e instanceof ApiError && e.status < 500) } } });
watchSession(queryClient); // another person signing in, in another tab, must not leave the first person's answers on this one

// To /keys with a flag in the history state (never the value): My keys says why the address was changed.
const dropFromAddress = () => redirect({ to: "/keys", search: {}, replace: true, state: { [addressDropped]: true } as never });

// Every address under /keys/ that is not exactly /keys/<key ID> (a key, a key and more path, a broken escape) goes first; the root route
// runs even when no route matches the rest of the path.
const rootRoute = createRootRoute({
  component: Outlet,
  beforeLoad: ({ location }) => { if (location.pathname.startsWith("/keys/") && !/^\/keys\/[a-z2-7]{12}\/?$/.test(location.pathname)) throw dropFromAddress(); },
});
const routeTree = rootRoute.addChildren([
  createRoute({ getParentRoute: () => rootRoute, path: "/", component: HomePage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/login", component: LoginPage }),
  createRoute({
    getParentRoute: () => rootRoute, path: "/access-rules", component: AccessRulesPage,
    validateSearch: (s: Record<string, unknown>): { rule?: string; edit?: string; filter?: string } => ({
      rule: typeof s.rule === "string" ? s.rule : undefined,
      edit: typeof s.edit === "string" ? s.edit : undefined, // an old link: the list sends it to the form page
      filter: typeof s.filter === "string" ? s.filter : undefined,
    }),
  }),
  createRoute({ getParentRoute: () => rootRoute, path: "/access-rules/new", component: NewRulePage, validateSearch: ruleFormSearch }),
  createRoute({ getParentRoute: () => rootRoute, path: "/access-rules/$name/edit", component: EditRulePage, validateSearch: ruleFormSearch }),
  createRoute({
    getParentRoute: () => rootRoute, path: "/models", component: ModelsPage,
    validateSearch: (s: Record<string, unknown>): { model?: string } => ({ model: typeof s.model === "string" ? s.model : undefined }),
  }),
  createRoute({ getParentRoute: () => rootRoute, path: "/models/$name", component: ModelPage }),
  createRoute({
    getParentRoute: () => rootRoute, path: "/servers", component: ServersPage,
    validateSearch: (s: Record<string, unknown>): { server?: string } => ({ server: typeof s.server === "string" ? s.server : undefined }),
  }),
  createRoute({
    getParentRoute: () => rootRoute, path: "/servers/new", component: ServerNewPage,
    validateSearch: (s: Record<string, unknown>): { how?: "request"; name?: string } => ({ how: s.how === "request" ? "request" : undefined, name: typeof s.name === "string" ? s.name : undefined }),
  }),
  createRoute({ getParentRoute: () => rootRoute, path: "/servers/$name", component: ServerPage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/settings/sign-in", component: SSOPage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/connections", component: ConnectionsPage }),
  createRoute({
    getParentRoute: () => rootRoute, path: "/settings/offboarding", component: OffboardingPage,
    validateSearch: (s: Record<string, unknown>): { held?: string } => ({ held: typeof s.held === "string" ? s.held : undefined }),
  }),
  createRoute({ getParentRoute: () => rootRoute, path: "/settings/evidence", component: EvidencePage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/settings/capture", component: CapturePage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/settings/capture/$name", component: CaptureWindowPage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/settings/apps", component: AppsPage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/settings/apps/add/$id", component: AppPresetPage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/settings/apps/$name", component: AppPage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/people/$email", component: PersonPage }),
  // A key's page is /keys/<key ID>. An old link /keys?key=<key ID> goes there. The console never takes a key in an address: a value that is
  // not a key ID is replaced at once (history.replaceState, by the router's replace) with /keys and a short message, so it stays neither
  // in the address bar nor in the Back history.
  createRoute({
    getParentRoute: () => rootRoute, path: "/keys", component: KeysPage,
    validateSearch: (s: Record<string, unknown>): { key?: string } => ({ key: typeof s.key === "string" ? s.key : undefined }),
    beforeLoad: ({ search }) => {
      if (search.key === undefined) return;
      const id = keyIdOf(search.key);
      throw id ? redirect({ to: "/keys/$id", params: { id }, replace: true }) : dropFromAddress();
    },
  }),
  createRoute({
    getParentRoute: () => rootRoute, path: "/keys/$id", component: KeyPage,
    beforeLoad: ({ params, location }) => {
      if ("key" in (location.search as Record<string, unknown>)) throw redirect({ to: "/keys/$id", params: { id: params.id }, replace: true });
    },
  }),
  createRoute({
    getParentRoute: () => rootRoute, path: "/agents", component: AgentsPage,
    validateSearch: (s: Record<string, unknown>): { agent?: string } => ({ agent: typeof s.agent === "string" ? s.agent : undefined }),
  }),
  createRoute({ getParentRoute: () => rootRoute, path: "/agents/$name", component: AgentPage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/agents/$name/edit", component: AgentEditPage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/cli", component: CLIPage }),
  createRoute({
    getParentRoute: () => rootRoute, path: "/settings/keys", component: SettingsKeysPage,
    validateSearch: (s: Record<string, unknown>): { key?: string } => ({ key: keyIdOf(s.key) }),
  }),
  createRoute({ getParentRoute: () => rootRoute, path: "/settings/service-accounts", component: ServiceAccountsPage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/settings/service-accounts/$name", component: ServiceAccountPage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/audit", component: AuditPage,
    validateSearch: auditSearch,
  }),
  // The Sessions list keeps its choices in the address (period, by, outcome, q, page; and server, tool, model, reason, from, to when a card row opens it). A session's address is /sessions/<group>/<value>/<start>:
  // the value is base64url text (never a key), and ?all=0 switches off "Show all calls of this agent in this time". Pasted into tickets, so it stays valid.
  createRoute({
    getParentRoute: () => rootRoute, path: "/sessions", component: SessionsPage,
    validateSearch: (s: Record<string, unknown>): { period?: string; by?: string; outcome?: string; q?: string; page?: string; server?: string; tool?: string; model?: string; reason?: string; from?: string; to?: string } =>
      Object.fromEntries(["period", "by", "outcome", "q", "page", "server", "tool", "model", "reason", "from", "to"].map((k) => [k, typeof s[k] === "string" ? s[k] : undefined])),
  }),
  createRoute({
    getParentRoute: () => rootRoute, path: "/sessions/$group/$value/$start", component: SessionReplayPage,
    validateSearch: (s: Record<string, unknown>): { all?: string } => ({ all: typeof s.all === "string" ? s.all : undefined }),
  }),
  createRoute({ getParentRoute: () => rootRoute, path: "/usage", component: UsagePage, validateSearch: usageSearch }),
  createRoute({ getParentRoute: () => rootRoute, path: "/savings", component: SavingsPage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/budgets", component: BudgetsPage }),
  createRoute({ getParentRoute: () => rootRoute, path: "/settings/dependencies", component: DependenciesPage }),
]);
// Every value in the address is text. The router's default reads page=2 as a number and a model called 1e3 as 1000.
const router = createRouter({ routeTree,
  // A value in quotes is read as the text inside them: the router's old links wrote a name like 123 or true as "123".
  parseSearch: (s) => Object.fromEntries([...new URLSearchParams(s.startsWith("?") ? s.slice(1) : s)].map(([k, v]) => [k, v.startsWith('"') ? ((): string => { try { const j = JSON.parse(v); return typeof j === "string" ? j : v; } catch { return v; } })() : v])),
  stringifySearch: (o) => { const p = new URLSearchParams(); for (const [k, v] of Object.entries(o)) if (v !== undefined) p.set(k, typeof v === "string" ? v : JSON.stringify(v)); const r = p.toString(); return r ? `?${r}` : ""; } });

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <SessionsNavProvider>
        <RouterProvider router={router} />
      </SessionsNavProvider>
    </QueryClientProvider>
  </StrictMode>,
);
