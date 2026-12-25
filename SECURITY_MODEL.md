# Ambit threat model

Repository: `craftsman-apps/ambit` (all infrastructure is in this repo: `charts/ambit`, `charts/ambit-crds`). There is no SECURITY_MODEL.md; `SECURITY.md` only covers vulnerability reporting. Facts marked **(user)** come from the repository owner's answers; everything else is drawn from the code and docs.

## System overview and trust boundaries

Ambit is a self-hosted Kubernetes gateway that controls which people and agents may use which LLMs and MCP servers. agentgateway carries the traffic. The controller compiles Ambit CRDs (`AccessRule`, `Server`, `Model`, `Budget`, `ModelRouter`, `Connection`), API keys, agent scopes and stop lists into agentgateway CEL policies. The console is the admin UI and API, and also hosts SCIM, the token broker and the tool reader. ambit-guard masks tool results and pins tool definitions. ambit-router classifies prompts. ambit-auth (experimental) runs OAuth sign-in next to Ory Hydra. Dex federates to the company IdP. Audit records go through the OTel Collector into ClickHouse.

Trust boundaries:
1. Internet → public front door (`ambit-public` gateway, `/mcp` only, API keys only).
2. Employee network → main gateway (LLM and MCP hosts) and console (`/`, `/api/*`, `/dex`, `/scim`).
3. Gateway → internal services: token broker (`X-Ambit-User` / `X-Ambit-Agent` headers, which it trusts because only the gateway can reach it through NetworkPolicy `ambit-console-broker`), guard (ExtMcp gRPC, FailClosed), router (ExtProc), ratelimit/Valkey.
4. Ambit → untrusted upstreams: MCP servers (remote, or run by ToolHive) and model providers.
5. Console/controller → Kubernetes API (Secrets, CRDs, ConfigMaps fenced by ValidatingAdmissionPolicies).

## Components

| Component | Code |
|---|---|
| Gateway policy | `internal/identity`, `internal/controller` (compile*, revocation, offboarded, activation, routers), `charts/ambit/templates/{gateway,routes,llm,mcp,limits,keys}*` |
| Console | `internal/console` (API, sessions, SCIM, keys, agents, connections, broker, tool reader, evidence, gitops), `internal/auditsql`, `cmd/ambit-console`, `web/` |
| Guard | `internal/guard`, `cmd/ambit-guard`, `charts/ambit/templates/protection.yaml` |
| Router | `internal/router`, `internal/routerconfig`, `cmd/ambit-router` |
| OAuth sign-in | `internal/oauth`, `cmd/ambit-auth`, `charts/ambit/templates/oauth*.yaml` |
| Front door | `charts/ambit/templates/frontdoor.yaml`, `_frontdoor.tpl`, front-door branches of Gateway policy |
| CLI | `cmd/ambit`, `internal/cli`, `internal/installscript`, `internal/validate`, `deploy/`, `kind/`, `scripts/` |
| Helm chart | the rest of `charts/` (NetworkPolicies, admission policies, Dex, ClickHouse, RBAC) |

## Entry points and who can reach them

- **Front door `/mcp`**: anyone on the internet **(user)**. Accepts personal, agent or service-account API keys with MCP scope, optionally limited to source ranges. Company JWTs are refused.
- **Main gateway (LLM and MCP hosts)**: employees with an SSO JWT, a personal API key or an agent key.
- **Console**: employees signed in through Dex SSO. The session is an HMAC-signed `ambit_session` cookie (SameSite=Lax). The role comes from IdP groups (`ambit-admins` → admin, `ambit-approvers` → approver, otherwise viewer). The bootstrap admin `admin@ambit.local` uses a Dex local password.
- **SCIM `/scim/v2/*`**: the IdP, with a static bearer token compared in constant time.
- **Internal ports**: the broker, the tool reader (`/v1/tools/{server}`), the OAuth internal API (`/internal/oauth/v1/*`, which checks a projected service-account token) and Dex gRPC. These are restricted by NetworkPolicies.
- **OAuth sign-in host** (experimental): dynamic client registration, consent, and Hydra's token hook.
- **CLI and install scripts**: run on developer laptops; they write shell rc files and keystores, and `curl | sh` installs the CLI.

## Assets and sensitivity (user: all are critical)

- Enforcement of access rules, agent scopes, source ranges, offboarding and agent stops: no bypass **(user)**.
- Provider API keys (`ambit-llm-*` Secrets) and people's stored app OAuth tokens (Connections) **(user)**.
- Integrity and completeness of the audit log and the evidence exports **(user)**.
- PII masking of tool results **(user)**.
- Budgets and spending limits **(user)**.
- Also: the SCIM token, the session codec key, OAuth signing keys and the Dex admin API.

## Attackers that matter (user: agreed with the draft)

- **Employees signed in through SSO** (viewer or approver role), including people with their own personal keys and person-mode agents. They must never gain admin powers or act on another person's keys, agents, connections or server requests.
- **Internet callers at the front door**, including hosted agents whose keys were stolen or leaked.
- **Malicious or compromised MCP servers and model providers**: they control tool results, tool definitions, errors and streamed responses.
- **Trusted, not attackers (user)**: console admins (`ambit-admins`) and Kubernetes cluster operators.

## Existing controls

- Deny by default: AccessRules only grant. In audit mode, sign-in, offboarding, budgets, argument limits and agent scopes are still enforced.
- Gateway CEL policies are generated with `strconv.Quote` for interpolated values (`internal/identity`). Console input regexes (`nameRE`, `groupRE`, `toolRE`, `userRE` in `catalog.go`) match the CRD patterns.
- Console writes require `Content-Type: application/json` (the CSRF defence). The CSP is strict, with `frame-ancestors 'none'`.
- OIDC sign-in checks state, PKCE and nonce. The `svc.ambit.internal` service-account domain is refused for people.
- The broker only gives a token when the destination hash matches the server bound to the Connection. Agent use of a connection needs the owner's consent.
- The guard fails closed (FailClosed, 32 MiB limit, withholds non-object results).
- The agent stop list is enforced on every route. Its ConfigMaps are fenced by admission policies, and the controller acknowledges each generation.
- ClickHouse queries use named parameters.
- Front door: one exact route, fenced by the `ambit-public-routes` admission policy. The chart requires apiKeys, limits, evidence and protection.

## Security Invariants

- **Authentication (CWE-287/290)**: every gateway route requires a valid JWT from the configured issuer, or an `ambit_` key validated by agentgateway (`identity.Gate`/`JWTGate`). The console trusts only the signed `ambit_session` cookie, decoded with `Codec.Decode` (HMAC compared with `hmac.Equal`). Internal headers (`X-Ambit-User`, `X-Ambit-Agent`) are set by the gateway from verified claims and never copied from clients. Any internal port that trusts them must be reachable only from the gateway (NetworkPolicy). Escape hatches: a NetworkPolicy missing or too broad for a port, or a route that forwards client headers unchanged.
- **Authorization and access control (CWE-285/639/269)**: console handlers are registered through the `read`/`allow`/`write`/`admin`/`adminRead`/`decide` wrappers in `catalog.go`. Every admin action names `RoleAdmin`. Handlers wrapped with `allow("", ...)` (keys, agents, connections, server requests) must check that the target belongs to the session's email. Gateway policy must combine AccessRules **and** the agent scope **and** source ranges **and** the offboarding and stop lists for every LLM and MCP route on both gateways. Gap to check: per-object ownership checks are spread across handlers rather than enforced centrally.
- **Policy/CEL injection and normalisation (CWE-94/178)**: values interpolated into CEL must go through `strconv.Quote` or a validated pattern. Email and tool matching must agree with the console's canonicalisation (`identity.CanonicalEmail`, lowercase users, case-folded argument names).
- **Injection, SQL (CWE-89)**: ClickHouse SQL in `internal/console` and `internal/auditsql` uses `clickhouse.WithParameters`. The escape hatches are `fmt.Sprintf` with non-constant input and `arrayLiteral`.
- **SSRF and egress (CWE-918)**: admin-supplied URLs (Server `url`, Connection token/revocation URLs, the Presidio analyzer, model base URLs, the SSO check) are admin-trusted. Non-admin input must not choose a URL the console or controller fetches.
- **XSS and CSRF (CWE-79/352)**: React escapes by default, and the CSP forbids inline script. Escape hatches: `dangerouslySetInnerHTML`, and untrusted MCP tool names or descriptions rendered as HTML or links. The CSRF defence is the JSON content type on non-DELETE writes plus SameSite=Lax. DELETE has no content-type check, so it depends on CORS preflight.
- **Masking fail-open (CWE-359/636)**: every result path in `internal/guard` either masks or withholds. An error must never return the original text.
- **Secrets and cryptography (CWE-200/312/327)**: provider keys and app tokens stay in Kubernetes Secrets and must never be returned by any console API, logged or written to audit records. Key values are kept only as SHA-256 hashes, compared in constant time. OAuth sealing is in `internal/oauth/seal.go`.
- **Audit integrity (CWE-117/778)**: audit fields that decide accountability (`ambit.ingress`, the person, the agent) come from gateway constants or verified claims, never from request headers or bodies.
- **Supply chain (CWE-494)**: install scripts and the CLI verify what they download. Chart images are pinned.

## Out of scope and accepted risk (user)

- The documented guard gaps: JSON-RPC errors, notifications, and sampling/elicitation requests are not masked (issue #333).
- The short delay before a rule change reaches the gateway pods.
- Issues that need admin or cluster-operator access (both are trusted).
- In scope **(user)**: everything shipped, including the experimental front door, OAuth sign-in and agents, plus the CLI and install scripts.

## Finding tags

Component, CWE, CVE (dependency findings), Feature status (stable / experimental).

## Open questions

- Whether test-only paths (`console.testHooks`, dev build tags, kind/local mode) should count as production exposure. Not ruled out by the user, so findings there keep their severity.
