---
title: OAuth sign-in for hosted MCP clients (experimental)
sidebar_label: OAuth sign-in for hosted MCP clients
description: How a hosted AI platform that cannot send a fixed key signs a person in with OAuth, using Ory Hydra and your PostgreSQL. Experimental; no live account tested.
---

# OAuth sign-in for hosted MCP clients

> **Experimental in 0.11.x.** The values (`oauth.*`, `frontDoor.authHost`), the public endpoints on the sign-in host, the
> objects named here and the token claims may change in a later release, with an upgrade note. They never change silently inside
> 0.11.x. Ambit claims **standards-based OAuth for MCP clients**. It does not claim support for a named platform: no
> platform has been tested with a live account.

Some hosted AI platforms cannot send a fixed API key. They ask the person to sign in, then call Ambit with a short-lived
token. This page is about the part of Ambit that makes that possible: **Ory Hydra**, which issues the tokens, and the
PostgreSQL database it needs. You run the database.

> **What 0.6.0 contains:** Hydra and its database; **`ambit-auth`**, the sign-in host; the **check of tokens at the public MCP
> route**, so that a token opens exactly the tools its person ticked; stopping a connection; the emergency rotation of the
> signing keys (no scheduled rotation); the database operations (backup, clean-up, alerts); and the guide
> [Connect an OAuth MCP client](guides/oauth-mcp-client.md).

It is **off by default** (`oauth.enabled: false`).

## Before you turn it on

The chart refuses `oauth.enabled: true` unless each of these is set, and the message names the value.

| Needed | Why |
|---|---|
| `frontDoor.enabled: true` and its requirements ([The public front door](front-door.md)) | OAuth is served on the public Gateway. |
| `frontDoor.authHost`, for example `auth.example.com` | The **sign-in host**: a second name on the same public Gateway. It must differ from `frontDoor.host`, `console.host`, `llm.host` and `mcp.host`. Its DNS name points at the same load balancer. |
| A certificate for **both** names in `frontDoor.tls.certificateSecret` | One Secret serves both listeners. |
| A PostgreSQL database that you run (below) | Hydra keeps clients, consents and refresh tokens in it. |
| An OIDC client at your identity provider (below), and `oauth.signIn.*` | People sign in with the company account. |
| `limits.enabled: true` | Sign-in and registration limits are counted in Valkey, shared by all replicas. |
| `oauth.database.dsnSecret`, `oauth.database.caSecret` | The address of the database and the CA that signed its certificate. |
| `oauth.hydra.systemSecret` | A random string that encrypts Hydra's keys and tokens in the database. |
| `oauth.cookieSecret` | A random string of 32 or more characters that protects pending sign-ins in the person's browser. |

Look at the routes first, as for the [front door](front-door.md#before-you-turn-it-on): the admission policy checks routes when
they are created or changed, so a route that names `ambit-public` **before** OAuth is turned on is not checked. No route
except the ones this chart writes may name it:

```
kubectl -n ambit-system get httproutes -o custom-columns=NAME:.metadata.name,GATEWAYS:.spec.parentRefs[*].name
```

Create the Secrets first. Nothing secret is ever written into the chart's values or objects.

```
kubectl -n ambit-system create secret generic ambit-oauth-db \
  --from-literal=dsn='postgres://hydra:PASSWORD@db.example.com:5432/hydra?sslmode=verify-full&sslrootcert=/ca/ca.crt&max_conns=8&max_idle_conns=4'
kubectl -n ambit-system create secret generic ambit-oauth-db-ca --from-file=ca.crt=./database-ca.pem
kubectl -n ambit-system create secret generic ambit-oauth-hydra --from-literal=system="$(openssl rand -hex 32)"
kubectl -n ambit-system create secret generic ambit-oauth-cookie --from-literal=cookie="$(openssl rand -hex 32)"
kubectl -n ambit-system create secret generic ambit-oauth-idp --from-literal=client-secret='THE-CLIENT-SECRET-OF-YOUR-IDENTITY-PROVIDER'
```

Use a PASSWORD of letters and digits (it is part of a URL). **Keep the `system` secret with your database backups:**
without it the database cannot be read, and every connected platform has to connect again.

```yaml
frontDoor:
  enabled: true
  host: mcp.example.com
  authHost: auth.example.com
  tls: { certificateSecret: ambit-public-tls }   # covers both names
oauth:
  enabled: true
  database:
    dsnSecret: { name: ambit-oauth-db, key: dsn }
    caSecret: { name: ambit-oauth-db-ca, key: ca.crt }
  hydra:
    systemSecret: { name: ambit-oauth-hydra, key: system }
  cookieSecret: { name: ambit-oauth-cookie, key: cookie }
  signIn:
    issuer: https://idp.example.com          # as your provider writes it, no final slash
    clientID: ambit-auth
    clientSecret: { name: ambit-oauth-idp, key: client-secret }
    groupsClaim: groups
  registration:
    dynamic: { enabled: true, redirectHosts: [chatgpt.com/connector_platform_oauth_redirect, chatgpt.com/connector/oauth, claude.ai/api/mcp/auth_callback] }
```

### Register Ambit at your identity provider

Once, at Okta, Entra ID, Google, Keycloak or another OIDC provider: one **confidential web client**.

| Setting | Value |
|---|---|
| Flow | Authorization code only. PKCE with S256 required. |
| Redirect URI | Exactly `https://auth.example.com/callback` (your `frontDoor.authHost`). No wildcard, no other address. |
| Scopes | `openid email profile` |
| Token claims | A `groups` claim in the ID token (the name is `oauth.signIn.groupsClaim`), and `email` with `email_verified: true`. |
| Client authentication | `client_secret_basic` |

Ambit accepts ID tokens only from `oauth.signIn.issuer` (an exact match), for this client. One provider per install. A
provider whose certificate your cluster does not trust gets its CA in `oauth.signIn.caSecret` (key `ca.crt`).

## How a person connects a platform

1. The platform calls the MCP URL without a token and gets `401` with a pointer to `/.well-known/oauth-protected-resource`.
   The answer carries `WWW-Authenticate: Bearer resource_metadata="https://<host>/.well-known/oauth-protected-resource/mcp"`,
   and the gateway serves that document itself: this MCP URL, and `authorization_servers: [https://<authHost>]`.
2. It reads Ambit's authorization server document at `https://<authHost>/.well-known/oauth-authorization-server`, and, if it
   has no registered client, registers itself at `POST /register` (below).
3. It sends the person's browser to `/oauth2/auth`. `ambit-auth` checks the request, Hydra checks the client and the exact
   redirect address, and the browser goes on to `/login`.
4. `/login` sends the browser to **your identity provider** (code flow, PKCE, `state`, `nonce`). The person signs in there,
   with your MFA and your rules. Ambit never sees a password.
5. `/callback`: Ambit checks `state`, the provider's `iss` (required when the provider says it sends it), the ID token's
   signature, issuer, audience (several audiences need `azp` equal to the client), expiry and nonce; that every address in
   the provider's discovery document is https; that the email is verified, is not a service account
   (`@svc.ambit.internal`) and is not offboarded. The person is identified by the **email address** (as everywhere in
   Ambit); an identity provider that gives an old address to a new person gives that person the old person's
   permissions, as it does for keys: change the person's address in the provider before you reuse it, and offboard the old one.
6. `/consent`: a page that names the platform **as it declared itself** (Ambit has not checked the name), the address it
   returns to, and the person. It lists the MCP servers that the person's AccessRules allow **and** that the front door
   serves. **None is ticked.** The person ticks what the platform may use, and, for servers that need the person's own
   sign-in to an app, whether the platform may use it. The platform gets nothing the person did not tick.
7. The browser returns to the platform's address with `code`, `state` and `iss` (RFC 9207: the platform can check which
   authorization server answered). The platform exchanges the code at `POST /oauth2/token` and gets a JWT access token
   (15 minutes) and a refresh token.

Consent creates a **person-mode agent** for the person (see [Agents](agents.md)) named after the platform, and a grant
(`g-...`). The token carries `ambit_agent`, `ambit_grant`, `ambit_scope` (the ticked servers), `ambit_agent_mode`,
`ambit_agent_owner_at_issue`, `ambit_person` and `ambit_platform_declared`. The platform is declared by the platform's redirect host
(`chatgpt.com` is `chatgpt`); an unknown host is `other`. It is a label, never a proof.

**What a request must look like.** Only the code flow, PKCE with `S256`, the query response mode, and **exactly one**
`resource` parameter equal to the MCP URL (`https://<host>/mcp`); anything else is `400` before Hydra sees it. No
parameter may appear twice. Scopes are `mcp` and `offline_access` (a refresh token needs the second; if a client sends no
scope it gets both). The `resource` is checked again at login and at consent, from the request Hydra stored. After the
sign-in and after consent the browser returns to `/oauth2/auth` with the first request and Hydra's verifier; ambit-auth
signs that address, and a request with a changed parameter (another redirect address, PKCE challenge or scope) is `400`.

**Two sign-ins in one browser** (two platform tabs) work: each has its own short-lived cookie (`__Host-ambit_tx_<handle>`,
encrypted and authenticated, bound to its own name, deleted when used), and each consent form its own cookie. At most six
sign-ins are kept per browser. Two sign-ins of the **same platform** in one browser work as well: Hydra names its CSRF cookie
after the client, so `ambit-auth` gives each sign-in a cookie of its own (`ory_hydra_login_csrf_<n>__<tag>` and
`ory_hydra_consent_csrf_<n>__<tag>`; the tag comes from the client and the PKCE challenge of the sign-in). Hydra gets only the cookie of
the sign-in that the request belongs to, under its own name. These cookies live at most 10 minutes (the time a sign-in step may take);
a browser that has more than 10 open sign-ins loses them when it starts a new one.

**The consent page opens only in the browser that signed in.** The callback gives that browser a sealed cookie, and the consent
page and its form ask for it. A consent link that is copied out of the browser (a message, a log) shows nothing about the
person and creates no agent.

**Each sign-in step is decided once.** Hydra v26.2.0 keeps nothing of a login or consent request until it is used, and
lets a rejected consent request be read and accepted again. Ambit writes a one-use ticket in Valkey when a step begins
(when Hydra makes the login challenge, and when the login is accepted) and uses it up when it decides the step, so a
second decision (a replay, two clicks at once, or another spelling of the same challenge) is refused and creates no
agent. A step without a ticket is refused. The bundled Valkey keeps the tickets on its volume and flushes every write to
disk before it answers (`appendfsync always`), so a used ticket stays used after a restart and after a node crash; with
`limits.valkey.persistence.enabled: false` it keeps nothing, so a step that was not decided before a restart is refused
(the person starts again from the platform). With an external Valkey (`limits.valkey.external`), keep no snapshots (`save ""`), or use
the append-only file with `appendfsync always`: a Valkey that loads an older snapshot after a restart, or a replica that
takes over before it has seen the latest writes, can bring back a ticket that was used. Set its `maxmemory-policy` to
`volatile-ttl` or `noeviction` (the chart cannot set it for an external Valkey; Amazon ElastiCache's default is
`volatile-lru`, which can remove the day budget counters of people who are not sending at that moment).

A ticket lives 11 minutes: a step that waits longer is refused, and the person starts again from the platform. The first
request of a sign-in writes a ticket, so it has its own limit, `oauth.rateLimit.signInStartsPerMinute` (40 a minute per
public address; see [Limits](#limits)). When a ticket cannot be written, the step is refused with **503** and recorded
(`store-full`: Valkey is full and refuses writes; `store-unavailable`: Valkey does not answer). The bundled Valkey may use
`limits.valkey.maxMemory` (96mb, below its container limit: 256Mi with a volume, 128Mi without) and, when that is full, removes the keys that expire
soonest (`limits.valkey.maxMemoryPolicy: volatile-ttl`): the keys go in the order in which they end, so the minute
rate-limit counters and the tickets go first and the longer budget counters last, and the gateways keep working. **During a flood that fills Valkey, the minute rate limits can restart
early** (a caller's count for the current minute is removed, so the caller gets a full minute's limit again), and a sign-in
that is under way can lose its ticket and be refused (`challenge-used`; the person starts again). With `noeviction`, Valkey
keeps every key and refuses new writes instead: sign-ins are refused with `store-full`, and the front door refuses every
request that needs a counter ([Rate limits](front-door.md#rate-limits)). The chart accepts only these two policies, and a
`maxMemory` below 128mb.

## Registering clients

Platforms register themselves (`POST /register`, RFC 7591) when `oauth.registration.dynamic.enabled` is true. Only these
are accepted:

- redirect addresses of 1 to 5 entries: `https` on an entry of `redirectHosts` (exact host name, port 443, no user name, no
  fragment, and the path the entry names), or for a native client `http` on `localhost`, `127.0.0.1` or `[::1]` with any port;
- public clients only (`token_endpoint_auth_method: none`, PKCE), grants `authorization_code` and `refresh_token`,
  response type `code`, scopes `mcp` and `offline_access`;
- `client_name` of at most 100 characters (control characters and angle brackets are removed);
- no `iss`, `code`, `state`, `error` or `error_description` in the query of a redirect address (Ambit adds them).

**An entry of `redirectHosts` is a host and the path of the platform's callback** (`chatgpt.com/connector/oauth`: that path and the paths below it;
no dot segment, empty segment, query or trailing slash). The default list names the callbacks of ChatGPT and Claude only: a person who is
sent a sign-in link by an attacker gives the code to the redirect address that the attacker registered, so the address must be one that no
third party can use to read the code (an open redirect, a page with user content, a leaked address in a `Referer` header) on any path of
the host. **A client that registered earlier keeps the addresses it registered**: removing an entry stops new registrations only. After you narrow the list, delete the
clients that registered the removed paths (`GET /api/admin/oauth/clients` shows each client's `redirectUris` with the path, `DELETE /api/admin/oauth/clients/{id}`)
and stop their agents. Take out **every** entry that matches the address (the defaults have two for ChatGPT), and remember that a native client may always register a
loopback address. The list decides which callback addresses may register; to exclude a platform as such, turn dynamic registration off and register the clients you
accept yourself. Path entries accept no percent escape, no semicolon and no `$`. **A bare host (`chatgpt.com`) allows every path of the host: add one only when nobody but the platform can publish a page or a
redirect there.** If a platform's callback differs from the default (the platform's documentation names it), add its exact path; a registration with
another path is refused with `invalid_client_metadata`.

A native client that needs a changing port registers `http://127.0.0.1` or `http://[::1]` (Hydra matches the port of
loopback IP addresses only; for `http://localhost` the port must be exactly the registered one).

The cap of `maxClients` is counted in Valkey and is approximate for up to ten minutes (the clean-up compares it with Hydra every
ten minutes; it looks for clients to delete every minute). Each registration is limited per caller address (`perSourcePerHour`, 10 by default), and at most `maxClients` clients exist (500). A client
that nobody used for `unusedClientDays` (30) is deleted; every consent and every refresh counts as use, written at most
once a day. A client that **no consent and no refresh ever used** is deleted `neverUsedClientHours` (1, so within an hour and a minute) after it registered, so that a flood of
registrations (many networks, a few registrations each) cannot fill the cap of `maxClients` for a month; a real platform asks for its first consent within
minutes of registering. A platform whose client went that way (nobody gave a consent within the hour) gets
`invalid_client` and registers again. Clients that an admin creates in Hydra by hand are never touched.

**Which address is "the caller".** The public Gateway writes the caller's address from the connection (or the PROXY
protocol header, `frontDoor.clientAddress`) into the header `X-Ambit-Client-Address`, replacing anything the caller sent,
and removes `X-Forwarded-For`, `X-Real-IP` and `Forwarded`. `ambit-auth` reads only that header, and only the Gateway's
pods may reach its port 8080. An IPv6 caller counts by its /64. Behind a layer-7 proxy that hides the address, every
caller looks like one address: see [The public front door](front-door.md#load-balancers-and-the-client-address).

## Limits

Separate buckets per caller address, so that a flood of one kind never uses up another. The **address** is the one the public Gateway sees: the
connection, or the PROXY protocol header of your load balancer ([supported modes](front-door.md#load-balancers-and-the-client-address)). A header that the
caller writes (`X-Forwarded-For`, `X-Real-IP`, `Forwarded`, `X-Ambit-Client-Address`) is never read, and the Gateway removes it before a request
reaches `ambit-auth`. An IPv6 caller counts by its /64 in `ambit-auth` (by its **/48** for registration: a free tunnel gives a person 65,000 /64 networks), and by the single address at the Gateway.

Two places count, with the same numbers:

1. **The Gateway** (policy `ambit-public-source-limit`) counts first, in the ratelimit service and Valkey, **shared by every Gateway pod**. It counts
   every request, also one that no route serves or that is refused, and it covers Hydra's own endpoints (`/oauth2/token`), which do not pass `ambit-auth` (they pass `hydra-public`, which counts nothing).
   See [Rate limits](front-door.md#rate-limits) for how it works and what it does not cover.
2. **`ambit-auth`** counts the pages again (the second line, for when the ratelimit service is down): in Valkey, shared by its replicas. If Valkey does not
   answer either, each replica counts for itself: a limit never disappears.

| Bucket | Paths | Value | Default |
|---|---|---|---|
| discovery | `/.well-known/*`, and `POST /mcp` without a credential | `oauth.rateLimit.discoveryPerMinute` | 600 per minute |
| sign-in | `/oauth2/auth`, `/login`, `/callback`, `/consent`, `/error` | `oauth.rateLimit.signInPerMinute` | 300 per minute |
| sign-in starts | `/oauth2/auth` without a login or consent verifier (the first request of a sign-in, which writes a ticket into Valkey) | `oauth.rateLimit.signInStartsPerMinute` | 40 per minute per public address (per **/48** for an IPv6 caller), counted in `ambit-auth` only; private and shared addresses (10/8, 172.16/12, 192.168/16, 100.64/10, fc00::/7, loopback) are not counted, because many callers can share one |
| token | `/oauth2/token`, `/oauth2/revoke` | `oauth.rateLimit.tokenPerMinute` | 600 per minute |
| bearer | `POST`, `GET` and `DELETE` `/mcp` with a bearer token in the shape of a JWT and no `x-api-key` (the calls of a platform's people) | `oauth.rateLimit.bearerPerMinute` | 1,200 per minute per address (keys and every other call to the MCP URL keep 120, `frontDoor.rateLimit.perSourcePerMinute`; the count per token, 600, stays: [Rate limits](front-door.md#rate-limits)) |
| registration | `/register` | `oauth.registration.dynamic.perSourcePerHour` | 10 per hour per address (per **/48** for an IPv6 caller, in `ambit-auth`) |
| registrations, all callers | `/register`, only a request that passed the checks | `oauth.registration.dynamic.globalPerHour` | 200 per hour in all (at most 400 clients that were never used at any time: 2 fixed clock hours of 200, below the cap of 500), counted in `ambit-auth` |

Over a limit the Gateway answers **429**. The registration also stops at `maxClients` (500); a client that nobody used for `unusedClientDays` (30), and a client that no
consent and no refresh ever used an hour after it registered, is deleted ([Registering clients](#registering-clients)). So a flood of registrations from many networks (security review N2) is held by the
global limit (it cannot fill the cap: at most 400 clients that were never used exist at a time) and by the clean-up (a client that is never used goes after an hour).
**The rule** (the chart refuses values that break it, and `ambit-auth` does not start): `globalPerHour` x (`neverUsedClientHours` + 1) must be at most
`maxClients` (200 x 2 = 400 of 500). The "+ 1" is there because the counter uses fixed clock hours: a registration at the end of one hour and one at the start of the next can be alive together. The clean-up looks every minute, so for at most that minute a third hour can overlap (a client that registered at the end of the first hour is deleted a minute after
its hour is over); the cap of `maxClients` is checked again after every registration and is never passed: in that minute a registration can get 400 "limit reached", and the next minute it works.
**The price:** while a flood uses the global limit, a real platform that registers in the same hour can get 429 (`Retry-After: 3600`);
pre-registered clients and existing connections are not affected. To use it up, an attacker needs about 20 addresses (each may register 10 an hour) and must keep going all the time
(it was 2 addresses at 15 an hour); recovery is automatic within the hour after the attack stops. If that is not enough for you: turn dynamic registration off
(`oauth.registration.dynamic.enabled: false`) and register the clients of the platforms you accept yourself, or raise `globalPerHour` together with `maxClients`
(up to 5000) so that the rule holds.

### How many people can sign in from one company address

*Measured on kind, with the default limits, from one made-up address.* One address made **40 sign-ins in 9 seconds** (four at a time, each ended by the person with Deny so that the test cluster's console, which makes about one agent a second, is not the limit) before the sign-in bucket answered 429 (the limit of 300 is 42 sign-ins; the four that were under way did not finish). A sign-in that is completed costs the same: 7 requests in the sign-in bucket and 1 in the token bucket (measured alone). Another address signed in while the first was limited. (CI, one run.)

The numbers follow from how a sign-in is built: **7 requests** in the sign-in bucket (three of `/oauth2/auth`, `/login`, `/callback`, and two of `/consent`: the page
and the form), one in the token bucket, and, once per platform, one registration. So 300 a minute are 42 sign-ins a minute from one address, 600 token calls a minute are
enough for 9,000 connections that refresh every 15 minutes, and 10 registrations an hour are enough for a handful of platforms. **Choose the default for your
largest group:** if 200 people connect within five minutes after an announcement, 40 a minute is enough; if all 1,000 do it in one minute, raise
`oauth.rateLimit.signInPerMinute` to 8,000 (and read the load on `ambit-auth`). People behind one address who exceed the bucket see **429** and the platform
asks them to try again; nothing else is affected, and another address is not.

### What is tested

`test/stepoauth.sh`, check 19 (kind, in CI), with the Gateway in PROXY protocol mode so that the test can be any address, and `internal/oauth` (unit tests):

| Review item (MINOR 3) | Test |
|---|---|
| Each bucket stops at its own limit and leaves the others open | check 19, `limits.py buckets`: all four buckets, each with a different address |
| The source is the Gateway's address, never a client header | check 19: `X-Forwarded-For`, `X-Real-IP`, `Forwarded` and `X-Ambit-Client-Address` change nothing, in both directions (a limited address is not freed; an address that names another is not limited for it; a new address on every request gives no extra budget); unit: `TestRegistrationLimitUsesTheGatewayAddress`, `TestIPv6AddressesCountByTheirPrefix` |
| Limits are shared across replicas | check 19: two Gateway pods alternate and together pass exactly the limit; unit: `TestRegistrationLimitUsesTheGatewayAddress` (two `ambit-auth` replicas, one counter) |
| Many people behind one NAT | check 19, `limits.py nat`: real sign-ins from one address, counted until the limit; unit: `TestManyUsersBehindOneAddress` |
| The client cap | unit: `TestRegistrationClientCap`, `TestRegistrationCapHoldsUnderRace` |
| Client expiry | unit: `TestJanitorDeletesUnusedClients`; check 17 (a client unused for 31 days is deleted, one used 29 days ago and an admin's client stay) |
| Redirect edge cases | unit: `TestRegistrationRedirectEdgeCases`, `TestRegistrationMetadataRules`; check 12 (ten wrong redirect addresses, other client kinds, a body that is too large) |

## Tokens at the public MCP route

The public route `ambit-mcp-public` has two rules. A request that carries an Ambit **key** (`x-api-key`, or `Authorization: Bearer ambit_...`)
takes the key rule, exactly as without OAuth: a request with a wrong key gets **403**. Every other request to `/mcp` takes the **token
rule**: without a valid token it gets **401** with the `resource_metadata` challenge above, so that a platform can start a sign-in.

The token rule accepts a JWT only if: the issuer is Ambit's sign-in host (`https://<authHost>`), the signature fits a key that Hydra
publishes (the gateway reads them inside the cluster and keeps them for 5 minutes; after an install the first token was accepted on every
pod within 31 seconds in the test, and Ambit does not wait for the key set before it serves), the audience is exactly this MCP URL (the token rule requires it to be the only audience), `exp`, `aud`
and `sub` are there, the person has an email that is not a service account, and the token carries an agent, a grant and a scope list
(the consent page writes all three into every token). The same checks of every call as for a key then follow: the offboarding list, the
stop list, the person's AccessRules **and** the scope of the token (`ambit_scope`): a tool outside the scope is not listed and not callable,
on every call. Only servers that are on the front door are there at all. When you turn OAuth on, wait until `kubectl -n ambit-system rollout status deploy/ambit-controller` has finished before you tell anyone: while the old controller is still the only one, its
policies know no token issuer. A controller that runs without the token issuer fails closed once it is the new one: on the public backend the
scope clause is `false` for every token, so no token can use a tool until the controller knows the issuer.

Tokens do not work on the private route (it takes tokens of your company's provider), and keys do not work on the sign-in host.

## Stopping a connection, and offboarding

- **Offboarding** (SCIM deactivation): the person's email goes to the offboarding list; the gateway refuses their tokens on both Gateways
  (the same policy as for keys), a new sign-in is refused, and a refresh is refused by the token hook. Their agents are ended with the
  stop state machine of [Agents](agents.md#stopping-an-agent) (an agent that is not active makes the hook refuse its refresh for good, also after
  a reactivation).
- **Ending one connection**: the person (or an admin) deletes or stops the agent of the platform ([Agents](agents.md): a connection is a
  person-mode agent, listed with its platform). The hook refuses its refresh within a few seconds (it reads the stop list every 3 seconds, and
  it asks the console whether the agent is active). A token that was already issued is refused by the gateway through the stop list as
  soon as the Gateway has the policy of the stop. The person's other connections are not touched. A stopped agent can be started again only
  after the retention of the stop entry (`agents.stopRetentionMinutes`, 25 minutes by default, longer than a token lives), so that an old token
  cannot work again when the entry goes (the chart refuses a retention shorter than `oauth.accessTokenMinutes` plus 5). Hydra cannot revoke
  one grant, so a stop takes the grants off the agent's record instead: the old refresh token never works again, also after the agent is
  started, and the platform connects again (a new consent). The test
  `test/stepoauth.sh` (check 14) stops an agent through the console's API with the real controller and prints the measured times
  (the token refused on every pod, the refresh refused, the console saying "stopped").
- **Keeping a platform out**: **deleting the platform's OAuth client does not keep the platform out.** An admin can list the clients
  (`GET /api/admin/oauth/clients`) and delete one (`DELETE /api/admin/oauth/clients/{id}`): its codes and refresh tokens go with it, and
  the platform's connections end at their next refresh. But with dynamic registration on, the platform registers a new client at its next
  attempt, and an access token that was already issued works until it expires (15 minutes), unless the agent is stopped. To keep a platform
  out: (1) take its entry out of `oauth.registration.dynamic.redirectHosts` and upgrade (it can then register no new client), (2) stop the
  agents of its connections (the Agents page, or `POST /api/agents/{name}/stop`: the gateway refuses their tokens within seconds), and
  (3) delete its client. Pre-registered clients (if you made any) are deleted the same way.

The token hook of `ambit-auth` (Hydra calls it for every token request) refuses a **refresh** when the person is on the offboarding list
(`ambit-offboarded`), the agent or grant is on the stop list (`ambit-agent-stops`), the console says the agent is not active, does not own
the grant, or the scope of the token is no longer within the agent's scope (a scope that was narrowed ends the refresh: the platform connects
again, and a token already issued keeps its scope until it expires, at most 15 minutes), or the grant is older than `oauth.maxGrantDays` (30). Hydra then answers `access_denied` and does not use up the refresh token
(a person who is reactivated after offboarding refreshes again; an agent that was stopped does not: its grants are gone). If the lists cannot be read for 45 seconds, a list has an entry it cannot read, the
request is incomplete (no agent, grant, email or grant type), or the console does not answer, the hook refuses (a refresh waits; tokens
already issued are not affected). **The groups in a token are those of the sign-in** (the console does not know a person's groups between
sign-ins): a group that the person loses at your identity provider counts until the grant ends, at most `oauth.maxGrantDays`; lower it if that
is too long.

## One address, one account

Ambit binds each email address to **one account at your identity provider**. The first sign-in with an address (in the console, with
`ambit key create`, or here for a platform) records the account: the identity provider and the account's own ID at it (for OIDC, the `sub` of the ID token).
The address then gets a **person ID** (`p-` and 24 letters and digits), which is the same for every later sign-in with that account. Keys, agents and
grants belong to the person ID, and the email stays what it is today: the name that your AccessRules and groups use, and the subject of the tokens.

The console and Ambit's sign-in host (`ambit-auth`) share one rule, `BindPerson` in the console, for every sign-in:

| The sign-in | What happens |
|---|---|
| The address has no person ID yet | The account is recorded and the address gets a person ID. Only a first sign-in before `windowEnd` (30 days after the first 0.9.0 start) marks keys, agents and app connections of earlier releases as the person's (M2); a sign-in after the deadline marks nothing |
| The same account as the recorded one of that identity provider | The sign-in is let in. The time of the last sign-in is written at most once a day |
| An identity provider that the person has not used yet | It is added to the person; the person ID stays |
| Another account of an identity provider that the person has used | The sign-in is **refused and the address is held** |
| An address that is held | Every sign-in with it is refused until an admin decides |

The bootstrap admin of the install (`admin@ambit.local`, the local connector of Dex) is never held.

The first sign-in of an address writes its record, and only the console that holds the key Lease writes. A console that has just started takes the Lease about 15 seconds after the old one stops, and in that time the first sign-in of an address that is not bound yet is answered with "try again" (503, refusal reason `person-unavailable`). Addresses that are bound already sign in as before.

**The source of an account.** For a sign-in of a platform, it is the issuer of the ID token that your identity provider signed. For a console sign-in,
it is the issuer of the connector in `sso.connectors`: for an OIDC connector with a literal `config.issuer` whose Dex user ID is the provider's `sub`; for a Dex
`google` connector, `https://accounts.google.com` (Google's `sub`); for a Dex `microsoft` connector, the tenant's Entra issuer `https://login.microsoftonline.com/<tenant>/v2.0`
(the Microsoft Graph object ID). The `microsoft` connector maps its tenant only when `config.tenant` is a literal tenant GUID (upper or lower case; the source is lower-cased);
`common`, `organizations` and a domain name cannot name the token's issuer and are left as `dex:<id>`. A Dex `oidc` connector for Entra maps to the same source only when its
`config.userIDKey` is `oid` (Dex's default `sub` differs from the object ID); set `userIDKey: oid` for an Entra OIDC connector that should match the platform sign-in.
A trailing slash in an issuer is ignored on both sides, and the tenant GUID of an Entra v2 issuer is compared without regard to case. The chart passes the map to the console
in the environment variable `AMBIT_DEX_CONNECTOR_ISSUERS`; there is no value to set. Then one person who signs in at the console with Dex and at a platform through
`ambit-auth` at the same identity provider is one account. Any other connector is the source `dex:<connector id>` (a console sign-in only). Ambit keeps only a keyed hash
of the account ID (HMAC-SHA256 with a key derived from the console's session key) for the comparison; the raw ID is in the person record and in the held list that an admin
sees, and nowhere else (not in History, logs or metrics).

**Rotating the session key.** The hash of an account depends on the console's session key. After a rotation, the next sign-in of an account that is already bound is let in by the account ID that its record still has, and the record gets the new hash. A record whose account ID was erased (only the hash is left) cannot be compared after a rotation: that address is held at its next sign-in, and an admin decides. The accounts of a former person (`previous[].accounts`) and the accounts an admin refused with "not this account" (`refused[]`) are kept only as keyed hashes too: after a rotation of the session key they can no longer be compared. A sign-in with a former account is then linked to the person instead of holding the address, and a sign-in with a refused account can hold the address again for an admin to decide. Rotate the session key only when no address changed hands.

**Accounts that differ by application.** Some identity providers give each application registration its own account ID for one person (pairwise `sub`; Microsoft Entra ID does it when the registrations differ). For Microsoft Entra ID, Ambit compares the object ID (`oid`, with the tenant ID in the issuer) on both sides instead of the per-application `sub`; two registrations of one tenant are the same account. On the platform sign-in (`ambit-auth`) the ID token must come from `login.microsoftonline.com/<tenant>/v2.0` and its `tid` must be that tenant and its `oid` non-empty; otherwise the sign-in is refused as `idp-exchange`. A Dex `microsoft` connector needs the tenant as a literal GUID in `config.tenant`, and a Dex `oidc` connector for Entra needs `config.userIDKey: oid`. For other providers, register Dex and `ambit-auth` as **one** application, or use an account ID that is the same in both.

**One provider under two names (limit).** A reuse is found only within the sign-in path that the former holder used. When the console and the sign-in host reach your identity provider under different names (for example a Dex connector not in the map above, or one configured with another issuer spelling), the first sign-in on the other path is linked as a new source to the person instead of being held. Use one connector in the mapped paths for both the console and `ambit-auth`, or do not reuse addresses across those paths.

**Connectors that cannot tell two accounts apart.** Ambit compares the account ID that the connector gives. These settings make the account ID the email address, so two
accounts with one address look like one account, and Ambit cannot hold the address: OIDC `userIDKey: email`, GitHub and GitLab `useLoginAsID: true`, LDAP
`userSearch.idAttr: mail`, SAML with a NameID that is the email, and an authproxy whose header is the email. Use an account ID that does not change and is never reused
(`sub`, the numeric ID, `entryUUID`, a persistent NameID) where you can.

**A held address.**

- The console and `ambit-auth` show: *"Sign-in refused: this email address belonged to another account before. An admin of Ambit must confirm that it now belongs to you."*
  and record the refusal (`address-reused` for the sign-in that holds the address, `address-held` for the sign-ins after it, areas `console-sign-in` and `oauth-sign-in`; see [Compliance](compliance.md#refused-sign-ins-and-console-requests)).
- The address goes into the key `held` of the ConfigMap `ambit-offboarded`. Both Gateways refuse its keys and tokens with the reason `address-held`, the token hook refuses its refresh, the console ends its
  sessions, it makes no key or agent, the sign-in host offers it no server, and capture windows that an admin of that address started stop.
- The History has the event `address-held` (and `person-bound`, `person-linked` and `person-resolved`).
- An admin decides in the console API: see [Offboarding](offboarding.md#an-address-that-arrives-with-another-account).

The token carries `ambit_person`. A refresh of a token whose person is no longer the person of the address is refused, and so is a consent that arrives without it.
Tokens made before this release have no `ambit_person`; they keep working until their grants end (the console's token hook allows their refresh while the migration window is open, when the agent is legacy or stamped with the address's current person and that person is the address's eligible first-bound person; after the window they are refused). Keys and tokens of your own identity provider for the private route (`llm.jwt` and `mcp.jwt`) are
refused while the address is held (with `requireEmail: true`, the default), but they are not compared with the recorded account: the gateway does not know the account behind them. The token broker gets `X-Ambit-Person` from the gateway: a key's `person`, an Ambit token's `ambit_person`, or `external` for one of those tokens; for `external` it gives an app connection token by email for the address's current person, or a legacy grant only where the person-checked path accepts it (an eligible first bind, or an unbound address inside the window), unless the address is held (a documented limit until a later release; a former person's grant is not given to the new holder).

## If a signing key may be stolen

**First, block every token of the sign-in host at once.** One command makes a policy of its own on the public MCP route; it needs no Helm run, no
Hydra, no keys and none of Ambit's own components, and every public gateway pod applies it within a second. API keys and service account
keys are not touched (they take the other rule).

```
ambit oauth block on          # asks for y on a terminal; --yes without one
ambit oauth block status      # says whether tokens are blocked, and by what
ambit oauth block off         # lifts it (only when the check on every pod is done: see below)
```

The command creates `AgentgatewayPolicy ambit-oauth-emergency-block`. You can create the same object yourself, with the operator's own rights, if
you have no `ambit` binary at hand (`create`, not `apply`: an object of that name that already exists must not be changed):

```
kubectl -n ambit-system create -f - <<'YAML'
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayPolicy
metadata: { name: ambit-oauth-emergency-block }
spec:
  targetRefs: [{ group: gateway.networking.k8s.io, kind: HTTPRoute, name: ambit-mcp-public }]
  traffic:
    authorization:
      action: Require
      policy:
        matchExpressions: ['!has(jwt.iss)']
YAML
```

Every request with a token now gets 403 on every public Gateway pod, also with a token that the stolen key signed (the gateway checks this rule
after it has checked the signature; a request with a key has no token, and the key rule is not touched). **Helm and Argo CD do not own this
policy**: a `helm upgrade`, Argo CD self-heal (`ambit init --gitops argocd` writes an Application with `selfHeal`) and Flux drift correction
do not remove it, because it is in no chart and in no Git repository. It stays until you run `ambit oauth block off` (or delete the policy). An admission
policy (`ambit-oauth-block-fence`) refuses every write of this policy by Ambit's own controller, console and sign-in server: only an operator makes and removes it. (The fence protects this one object. A person or component that may write any authorization policy on the public route or its Gateway may still weaken the
protection by another policy: keep the right to write `agentgatewaypolicies` for operators.)
The command waits up to 20 seconds for a gateway to report the policy accepted; **if none does it exits with an error** (the policy is made, but do not rely on it until
you have tried a token on each public gateway pod); a gateway pod applies it within a second of that (measured in the
end-to-end test: refused on every pod 0.1 s after the command). The protected-resource metadata document (`/.well-known/oauth-protected-resource/mcp`) stays public:
it holds no secret and starts the sign-in of a platform.
Platforms get 403 on `/mcp`: they stay connected, and work again when you lift the block.
A request that a pod admitted before the block runs on until it ends (the gateway keeps no [event stream](mcp-protocol.md#mcp-versions) open). To cut running requests in an incident, restart the public gateway pods
(`kubectl -n ambit-system rollout restart deploy -l gateway.networking.k8s.io/gateway-name=ambit-public`); they end within about a minute, and a new request is refused either way.

What GitOps users do: the same. The block is an object that is not in Git, so no tool puts it back or removes it; do not add it to Git
during the incident (a tool that prunes by Git would then own it, and a revert of the commit would lift the block). `oauth.emergencyBlock: true`
(a `false` clause in the chart's own token policy) still works on a plain Helm install; in GitOps mode it is a change in Git that Argo CD
applies after the commit, and the next commit that removes it lifts the block. The older runbook edit (a `kubectl patch` of the policy
`ambit-mcp-public-oauth`) is **undone within seconds by Argo CD self-heal**: do not use it in GitOps mode. `ambit oauth block status` names every
way in which tokens are blocked.

The block does **not** replace the key: a token signed with the stolen key is valid again as soon as the block is lifted, until the
gateway's copy of the old key is gone. Replace the key as below, keep the block until the check on every gateway pod says that the old key is
gone, and then lift it. Measured in the end-to-end test, with Hydra down and the old key cached on the gateways, the block takes
a fraction of a second.

### Emergency rotation of the signing keys

**What it does.** One admin call replaces the key of **both** signing sets (`hydra.jwt.access-token` and `hydra.openid.id-token`) by a new key
and ends **every OAuth connection of every platform**: each platform has to connect again, and each person sees the consent page again. This
cannot be avoided in Hydra v26.2.0: a refreshed access token gets the key ID that its grant was first signed with, which no longer exists
after a rotation. There is no scheduled rotation in 0.11.x (a key lives until you replace it). Private keys are kept by Hydra in PostgreSQL,
encrypted with `oauth.hydra.systemSecret`; a hardware or cloud key service is not part of 0.11.x.

**Steps**, with `$CONSOLE` the console's address and `$COOKIES` the cookie jar of an admin who is signed in (as in [Agents](agents.md)):

```
# 1. Block every token (seconds; no Hydra needed). Keep it until step 4 says the old key is gone. The block is a policy that Helm and
#    Argo CD do not own: an upgrade or self-heal leaves it.
ambit oauth block on
#    Check that the block is in force on EVERY public gateway pod before you rotate: a token that worked (a real one, or a connection of a
#    test platform) must now get 403 from each pod (the check of step 4 works the same way).

# 2. Rotate. The answer has the old and new key ID of each set and two probe tokens. Run it again if it fails (a failure says so).
umask 077   # the file holds tokens signed with the real keys
curl -s -b "$COOKIES" -X POST "$CONSOLE/api/admin/oauth/signing-key/emergency-rotation" -H 'Content-Type: application/json' \
  -d '{"confirm":"every connection must connect again"}' > rotation.json

# 3. Hydra publishes the new keys only (one per signing set: the access token key and the ID token key), and its pods stay Ready.
curl -s https://auth.example.com/.well-known/jwks.json      # two keys, the new key IDs of the answer of step 2
kubectl -n ambit-system get pods -l app.kubernetes.io/name=ambit-hydra

# 4. The check on EVERY public gateway pod (a gateway fetches the keys again every 5 minutes, so this can take that long).
```

Step 4, for each pod `P` of `kubectl -n ambit-system get pods -l gateway.networking.k8s.io/gateway-name=ambit-public` (use `kubectl port-forward`
to the pod and send the request to it, with the real host name `mcp.example.com` in the `Host` header and certificate check):
`POST /mcp` with `Authorization: Bearer <probe.old from rotation.json>` must answer **401** (the pod no longer knows the old key), and with
`<probe.new>` must answer **403** (the pod knows the new key; the token is valid but names no agent, so the rules refuse it, and the block refuses
everything anyway). **Do the same with `idTokenProbe.old` and `idTokenProbe.new`**: a gateway trusts every key that Hydra publishes, the key of the ID
token set too, so a pod that still knows the old ID token key would accept a token signed with it. A probe expires one hour after the rotation (a 401 for
`probe.new` then means that it expired, not that the pod lacks the new key: rotate again, or check within the hour). Repeat until every pod answers like that. **Only then** lift the block (`ambit oauth block off`). If one pod
still answers 403 for the old probe, keep the block on and check that pod again; do not lift the block for the others. The probe tokens
carry no agent, grant or scope: no route accepts them, and they expire after an hour. They are signed with the real keys, so treat the answer of
step 2 as secret and delete `rotation.json` after the check.

`GET /api/admin/oauth/signing-key` shows the key IDs that Hydra publishes (it reads the public key list; the console reads a private key for the
rotation only) and the time of the last rotation. Every rotation is in the
key events of the console (`oauth-signing-key-rotation`).

A connection that a person makes in the same second as the end of the call is over too (the time is kept in whole seconds); the platform shows an error at its
first refresh, and the person connects again.

**What happens in the order of the call.** The console first writes the time into the ConfigMap `ambit-oauth-rotation` (only the console may write it): from then on
the token hook refuses the refresh of every grant that is older, whatever Hydra does. Then, for each set, it makes the new key in a temporary
set, replaces the signing set in **one** call (it never holds two keys), removes the temporary set and reads the result back. A set that does not hold
exactly one key is not touched (fix that first). If Hydra is down, the call fails with 502 and says to run it again; **the time is already
written**, so every older grant is already refused, but the key is the same: keep the block on until a rotation has finished.

**Measured** in the end-to-end test (`test/stepoauth.sh`, check 15; the numbers are in the pull request): the block (one edit) 0.05 s; the rotation request 1 to 2
seconds; the old key refused and the new key accepted on every gateway pod after a number of seconds that is the gateway's fetch cycle (up to
5 minutes). The block time and the rotation time are separate: the block protects you during the rotation time.

**If Hydra's key endpoint is down** (for example during an incident), the gateways keep the last keys they fetched, also after the cache time and
also after a restart of the gateway controller (tested for more than 5 minutes), so issued tokens keep working; but a rotation cannot run (it needs
Hydra), and the stolen key stays valid at the gateway. The block is then the only protection; it does not depend on Hydra.

## PostgreSQL

**Plain statement.** Turning on OAuth means you run a PostgreSQL database for Ambit, with backups. If the database is
down, people cannot connect a platform or refresh a connection. Once the gateway checks tokens (the next change of this release series), a call that already carries a valid access
token keeps working for up to 15 minutes. Ambit does not install, back up, upgrade or fail over this database. A front door with API
keys only needs no database.

Keep the PostgreSQL that Hydra uses on the newest minor version of its line (17.12, 16.16 or 15.20 as of 2026-12-14); these minor versions fix security problems.

| Requirement | How Ambit checks it |
|---|---|
| PostgreSQL **15, 16 or 17** | The start check reads `server_version_num`. CI runs 17 and 15. |
| TLS, and the server's name proven: `sslmode=verify-full` and a CA | The start check refuses every other `sslmode` (`disable`, `allow`, `prefer`, `require`, `verify-ca`, none) before it connects, and then checks that its own session uses TLS. |
| One database and one owner role, **not a superuser** | The start check refuses a superuser role, and a session that runs as another role than the one that logged in. The role needs no other right. |
| Connections: `max_conns` in the address, and `pods × max_conns + 1` within the role's `CONNECTION LIMIT` | The address must name `max_conns` (1 to 64; the chart's example uses 8); the start check compares the role's limit. |

The address may carry only these parameters: `sslmode`, `sslrootcert`, `max_conns`, `max_idle_conns`, `max_conn_lifetime`, `max_idle_conn_time` and `connect_timeout`. Any other (a `host`, `options`, a startup setting) is refused, and its name is not printed. When the connection fails, the message holds a fixed text and, for a refusal by the server, the SQLSTATE code; it never holds the server's own words or the address.

The check is the init container `check-database` of each Hydra pod (`ambit-auth check-database`). It changes nothing in
the database and never prints the address or the password. If it fails, the pod does not start and its log names the fix:

```
kubectl -n ambit-system logs ambit-hydra-1 -c check-database
```

### What was tested, exactly

**In CI, on kind** (`test/stepoauth.sh`, checks 4 to 10, 16 and 17), with PostgreSQL 17 and 15 that this test runs itself, TLS only, one instance, no replication:

| What | Result |
|---|---|
| PostgreSQL 17 and 15, TLS only (`hostnossl` rejects plain connections) | Hydra starts, migrates and serves on both. |
| **P1** TLS | A connection without TLS is refused by the server; a session with TLS uses TLSv1.3; every connection of Hydra uses TLS. |
| The start check, 16 cases | Every refused `sslmode`, a missing CA or `max_conns`, a wrong CA, a name that is not in the certificate, a superuser, too few connections and a wrong password; no log repeats a password. A login role that differs from the role in effect or from the user in the address is covered by unit tests only. |
| Two migrations of an empty PostgreSQL 15 database | Two that overlap can fail, one or both (Hydra v26.2.0 races on its first table); a run on its own succeeds. This is why Hydra's pods start one at a time. |
| Changing the address from one database to another and back | A new, empty database gets its own signing key; going back finds the first key again. |
| **P3** pool | 60 concurrent clients for 15 s on both Hydra pods: 12,633 requests (made-up refresh tokens: every answer a 4xx), p50 59 ms, p95 152 ms; the database saw at most 16 connections of the role (2 pods × `max_conns` 8), no 5xx. |
| **P4** logical dump | `pg_dump -Fc` of the live database: 150 KB (26 clients, 22 refresh tokens, 15 records) in 0.2 s. |
| **P5** restore and a moved name | The dump restored into a new PostgreSQL 17 (0.3 s); the Kubernetes Service `ambit-pg17` pointed at the new instance and the old one stopped, while a probe asked Hydra twice a second: no error in 147 probes over 80 s. Then, as a platform and a person see it: a connection that was not used since the dump refreshes (200); a connection that refreshed after the dump is refused with `invalid_grant` and must connect again; a new sign-in works. |
| **P6** the database pod is deleted (its volume stays) | The pod was back and Hydra answered again within seconds: 1 error probe of 46, 0.5 s after the delete. The data is there: a connection refreshes. |
| **30 second outage** (the database is stopped, then started) | the database was stopped for 31 s. The first error came 0.5 s after the stop; Hydra's two pods turned NotReady 10.9 s after the stop (from then the gateway answered 503 on the token and key endpoints); 29 of 147 probes failed; the last error was 1.8 s after the database was Ready again; an access token that was issued before kept working at both gateway pods during the outage; a refresh worked afterwards. (CI, one run.) |
| Rotation of the database password (a role change, a new Secret, the pods rolled one at a time) | 0 error probes of 184 in a run of 100 s; Hydra on the new password; a connection refreshed; no Hydra log held a password. (CI, one run.) |
| A CA file with two certificates | Passes the start check with `sslmode=verify-full` (the middle of a CA rotation). |
| **Upgrade rollback** with `hydra migrate sql down` | **Do not do this on a live database.** One step down (the last migration of v26.2.0), then up again: the 30 clients stayed, and all login and consent records and all 28 refresh tokens were gone (and the access token and authorization code rows with them, by the cascading rule of the database): every connection had to be made again. |
| The janitor (CronJob `ambit-hydra-janitor`, run once by hand) | 12 rows of tokens and records before, 10 after, in 3 s. The tokens that were 40 days old are gone; a live connection whose login and consent record is two days old, and a young one, still refresh; the log holds no password. (Rows were made old by SQL: a token lives 15 minutes.) |
| The clean-up of unused clients | A client that was registered dynamically and not used for 31 days is deleted when `ambit-auth` starts; one used 29 days ago and a client that an admin made are kept (also unit: `TestJanitorDeletesUnusedClients`). |

**What this shows, and what it does not.** It shows how Hydra behaves when its database is stopped, deleted, restored from a dump or moved to another
instance on one cluster, and what people see. **It is not a test of any managed PostgreSQL service.** Not tested: Amazon RDS or Aurora, Google Cloud SQL,
Azure Database for PostgreSQL, CloudNativePG or any other service; **their fail-over** (a real replica taking over, a DNS name that moves, the time it
takes), replication lag, point-in-time restore, the loss of the last seconds before a crash (RPO), the certificate (CA) rotation of a real service, the
rotation of a password by the service, and an upgrade of Hydra across schema versions. **Do not read this page as saying that they work.** Use the checklist below
on your own database. What kind showed is how Hydra behaves; your provider's numbers are yours to measure.

### Acceptance checklist for your database

Run this once on your own database before you rely on OAuth. It does not depend on a provider. Write down the numbers, with the date.

| # | Check | You have it when |
|---|---|---|
| 1 | **RPO and RTO.** Ask your provider what a fail-over and a restore lose and how long they take, then measure both once. | You know how many minutes of changes you can lose (RPO) and how long sign-in and refresh may be down (RTO), and both fit what your platforms need. On kind, with a stopped database, sign-in and refresh were down about as long as the database (1.8 s after it was back). |
| 2 | **A real refresh across a fail-over.** Connect a platform (or use a test client), keep its refresh token, trigger a fail-over of your database, then refresh with that token. | The refresh succeeds (200, a new refresh token), and sign-in works again within your RTO. Hydra reconnects by itself; if it does not within a few minutes, delete the Hydra pods. A refresh that fails with `invalid_grant` means that the fail-over lost the last refresh: the data of your replica was older than the primary (that is your RPO, measured). |
| 3 | **Restore point.** Restore the newest backup to a new instance and point the Secret `oauth.database.dsnSecret` at it (or move the name). | Connections that refreshed **after** the backup was taken fail with `invalid_grant`: those people connect their platform again. Connections not used since the backup keep working. Connections that were ended (stopped, deleted, offboarded) stay ended: the stop list and the offboarding list are in Kubernetes, and the token hook asks the console whether the connection is still active. |
| 4 | **Password and CA rotation.** Change the role's password, then the Secret, then roll the pods one at a time (see [Rotating the password and the CA](#rotating-the-password-and-the-ca)). Do the same with your CA: put both CAs in the file, roll, then remove the old one. | The pods start with the new password or CA and the start check passes; a refresh works afterwards; the errors during the change are within what you accept. |
| 5 | **Upgrade rollback from the previous Hydra schema.** Before you upgrade Ambit (a new Hydra version), take a backup. On a copy of your database, restore that backup, start the **previous** Hydra version on it, and refresh a connection. | The previous version starts on the restored database and serves. **Do not use `hydra migrate sql down` as the rollback:** on Hydra v26.2.0 one step down deleted every login and consent record and, through the database's cascade rule, every token. The backup is the way back. |
| 6 | **Monitoring.** | You are alerted when Hydra's pods are not Ready, when `POST /oauth2/token` answers 5xx, when the newest backup is old and when connections run out ([Alerts](alerts.md)); and you have seen each alert fire once on a test. |

## Operations

This is the runbook for whoever runs the database and the cluster. Every number from kind is from the tests above: your database is not kind.
"Measured" means measured there. Commands use the namespace `ambit-system`.

### What people see when the database is not there

| Part | Database down | After it is back |
|---|---|---|
| A call with an access token that was already issued | **works** for up to 15 minutes (`oauth.accessTokenMinutes`), also at the gateway: it needs no database | works |
| A new sign-in (connecting a platform), registration | fails (503): Hydra's pods are not Ready | works again by itself |
| A refresh | fails (503). The platform tries again later; a refresh that Hydra answered with an error does not use up the refresh token | works again by itself |
| Stops and offboarding | work: they live in Kubernetes | |
| The database check at start | a pod that starts while the database is down fails in its init container `check-database` and is tried again by Kubernetes: it starts a few minutes after the database is back, at most (the retry back-off); the pods that already run are not affected | |

### Outage

*Measured:* the database was stopped for 31 s. The first error came 0.5 s after the stop; Hydra's two pods turned NotReady 10.9 s after the stop (from then the gateway answered 503 on the token and key endpoints); 29 of 147 probes failed; the last error was 1.8 s after the database was Ready again; an access token that was issued before kept working at both gateway pods during the outage; a refresh worked afterwards. (CI, one run.)

1. **Find out** which part is down: `kubectl -n ambit-system get pods -l app.kubernetes.io/name=ambit-hydra`; `kubectl -n ambit-system logs ambit-hydra-0 -c hydra | tail`. Hydra's readiness includes the database, so Hydra not Ready means "the database does not answer", "the password or the CA is wrong" or "the signing key set is not one key" (the log says which).
2. **Fix the database.** Ambit does not restart Hydra for you, and does not need to: its connection pool reconnects. Do not delete the Hydra pods unless a pod stays NotReady for minutes after the database is back.
3. **Check** that sign-in and refresh work again: `curl -s -o /dev/null -w '%{http_code}\n' https://<authHost>/.well-known/jwks.json` is `200`, and a platform's refresh answers 200.

### Backup

Back up: (1) **the whole database**, with your database's backup (managed backups, or `pg_dump -Fc`), at least daily and before every Ambit upgrade;
(2) **the Secret `oauth.hydra.systemSecret`** (`system`): it encrypts Hydra's keys and tokens, and without it a restored database cannot be read. Keep it where
you keep the backups, not in the same place as the database. The other Secrets (address, CA, cookie secret, identity provider's client secret) are yours already.

```
kubectl -n <database namespace> exec <database pod> -- pg_dump -Fc -U <owner role> -d hydra > hydra.dump
```

The dump goes to a file **outside** the database pod, and then to your backup storage: a dump that lives only in the pod that holds the database is lost with it.
Keep the matching `system` Secret with it (the restore needs both).

*Measured:* 150 KB (26 clients, 22 refresh tokens, 15 records) in 0.2 s. Check a backup by restoring it somewhere once (below): a backup that was never restored is a guess.

### Restore

Restore into a **new** instance; never over the live one.

0. **Keep the matching Secret** `oauth.hydra.systemSecret` in the cluster (it is a Secret of the install; a restored database is read with it). A row count can be right and the keys
   unreadable if the `system` value is another one.
1. Create the new instance with the same TLS rules (a certificate for the name Hydra uses, the same CA), the role and the empty database `hydra`, then restore:
   `pg_restore -U <superuser> -d hydra --exit-on-error /tmp/hydra.dump` (a managed service: its "restore to a new instance").
2. Check it: the counts of `hydra_client` and `hydra_oauth2_refresh` are what you expect.
3. **Block the tokens, and stop the old database first.** Set `oauth.emergencyBlock: true` and upgrade (or use the `kubectl patch` of "If a signing key may be stolen"): no token of the sign-in host is accepted
   at the gateway until step 5 is done, so a restored credential that should be dead cannot be used meanwhile. Then **stop the old database** (not only `ALTER ROLE ... NOLOGIN`: that does not end the sessions that
   exist; if you cannot stop it, also end them with `pg_terminate_backend`), so that no Hydra pod can still write to it while another pod already uses the new one. A rolling
   change of the address leaves for a short time pods on both: a refresh that succeeds on the old side (and rotates the token there) can fail on the next call on the new side.
   Then point Hydra at the new instance: change the Secret `oauth.database.dsnSecret` (or move the DNS name or Service), then roll Hydra's pods one at a time:
   `kubectl -n ambit-system rollout restart statefulset/ambit-hydra`. Hydra does not notice a changed Secret by itself. If the name moved and the old instance
   is stopped, the pods reconnect by themselves.
4. **What people see** (measured, P5): connections that were **not used since the backup** keep working. Connections that **refreshed after the backup** are refused with
   `invalid_grant`: the new refresh token that the platform holds is not in the backup. Those people connect the platform again (a new sign-in and consent). Clients that
   registered after the backup are missing: that platform gets `invalid_client` and registers again. A person who ended a connection after the backup does not get it back:
   the stop and the offboarding live in Kubernetes. Tell the people: "connections you made or used in the last <time since the backup> may ask you to connect again".
5. **Re-apply what the backup does not know, then lift the block.** Changes in Hydra after the backup are undone: an OAuth client that an admin deleted is back, and a refresh token that a platform revoked
   (`/oauth2/revoke`) works again, and cannot be found again (Ambit does not keep a list of them): end those connections in Agents if it matters. Read the History of the console for deletions of OAuth clients since the backup, and delete
   them again; ended connections (agents) stay ended. Then set `oauth.emergencyBlock: false`.
6. Take a new backup.

### Fail-over

A managed service's fail-over usually keeps the DNS name and moves it to a replica. Hydra reconnects by itself: no action. *Measured on kind (a Service moved to another
instance and the old one stopped a moment later; the test writes nothing during the move):* no error in 147 probes over 80 s What kind cannot show: how long your provider's fail-over takes, and how much of the last seconds the replica has (your
RPO). Measure both with checklist items 1 and 2. If the name does not move (a new address), change the Secret and roll the pods as in Restore.

### Pool sizing

Each Hydra pod keeps at most `max_conns` connections (in the address; the chart's example is 8). The database role needs room for `pods × max_conns` **plus one more run of
a pod that uses the same address**: the janitor (a Job) and a migration use `max_conns` too. For 2 pods and `max_conns=8` that is `(2 + 1) × 8 = 24`; the start check
counts `pods × max_conns + 1`, so set the role's `CONNECTION LIMIT` to `(pods + 1) × max_conns` or more, and the server's `max_connections` above the sum of all clients.
*Measured (P3):* 12,633 requests (made-up refresh tokens: every answer a 4xx), p50 59 ms, p95 152 ms; the database saw at most 16 connections of the role (2 pods × `max_conns` 8), no 5xx. Raise `max_conns` only when Hydra's answers are slow while connections are all in use; more connections do not make a small database faster.

### Clean-up of the tokens (the janitor)

Hydra never deletes finished rows. The CronJob **`ambit-hydra-janitor`** (`oauth.janitor.*`, at minute 17 of every hour) runs `hydra janitor` with Hydra's own lifetimes
(the same ConfigMap), so **a token that is still valid is never deleted**. It deletes **expired access and refresh tokens**, and keeps everything younger than an
hour. One run at a time (`concurrencyPolicy: Forbid`), stopped after 30 minutes, at most 100,000 rows of each kind per run (`oauth.janitor.limit`; a run that finds more goes on at the next hour). It does not touch clients.

**How much it must delete** (security review N4). Measured on kind (CI): a sign-in writes 1 refresh token row, 1 login and consent row and 1 authorization code row, and **each refresh adds 1 refresh token row** (the spent one stays until the janitor deletes it); access tokens are JWTs and are **not stored** (0 rows). A connection in steady use refreshes about every 15 minutes, 96 times a day, so it leaves about 96 refresh token rows a day, and every one is deleted when it is older than the refresh token's life. At 100,000 rows of each kind an hour the janitor can take 2.4 million a day, which is about 25,000 connections in steady use. Above that, raise `oauth.janitor.limit` (and watch the run time: it is stopped after `oauth.janitor.timeoutMinutes`). A janitor that cannot keep up shows as a table size that only grows: look at the size of `hydra_oauth2_refresh` and `hydra_oauth2_access` once a month. *Tested:* a run with a limit of 3 deletes part of the old rows, and the next runs the rest.

**If you shorten `oauth.refreshTokenIdleDays`**, the janitor uses the new, shorter lifetime: a refresh token that is older than it is deleted at the next run, although the token itself still said
that it was valid for longer. Lower the value only when you mean to end those connections.

**What it does not delete** (measured on Hydra v26.2.0 with a database in which the rows were made old by hand): authorization codes, and the records of sign-ins that
were completed, **also when they are old**. A refresh token is tied to the record of its sign-in by a cascading rule of the database, so a record that is deleted ends the
connection: the janitor leaves the records of completed sign-ins alone (tested: a live connection whose record is two days old still refreshes after a run). A sign-in that is
abandoned or denied writes no row in this version. The rows that stay are small (about 1.3 KB for a code and 0.6 KB for a record, plus what Ambit's claims add) and they grow
with the number of sign-ins, not with the number of connections: at 1,000 sign-ins a day that is a few MB a day. Look at the size of `hydra_oauth2_code` and
`hydra_oauth2_flow` once a quarter. Ambit does not delete them: it does not edit Hydra's tables.

Run it by hand, and read the log:

```
kubectl -n ambit-system create job --from=cronjob/ambit-hydra-janitor janitor-now
kubectl -n ambit-system logs job/janitor-now
kubectl -n ambit-system delete job janitor-now
```

The log says `Successfully completed Janitor run on access tokens`, `... refresh tokens`, `... login-consent requests` and `... grants`. Alerts: `AmbitHydraJanitorFailed`
and `AmbitHydraJanitorStale` ([Alerts](alerts.md)). *Measured (kind):* 12 rows of tokens and records before, 10 after, in 3 s. The tokens that were 40 days old are gone; a live connection whose login and consent record is two days old, and a young one, still refresh; the log holds no password. (Rows were made old by SQL: a token lives 15 minutes.) To pause it: `oauth.janitor.enabled: false`.

### Unused clients (registered dynamically)

`ambit-auth` deletes a client that registered itself and was not used for `oauth.registration.dynamic.unusedClientDays` (30), and one that no consent and no refresh ever used `oauth.registration.dynamic.neverUsedClientHours` (1) hour after it registered (security review N2: otherwise a flood of registrations from many networks fills the cap of 500 for a month). It runs when `ambit-auth` starts and every minute; a consent and a refresh count as use. A client that an admin created in Hydra is never deleted. A platform whose client was deleted gets `invalid_client` and registers
again (`POST /register`). Tested in CI (check 17 and the unit tests).

### Rotating the password and the CA

**The database password:** (1) change the role's password in the database; (2) change the Secret `oauth.database.dsnSecret` (a URL-safe password); (3) roll the pods one at a time:
`kubectl -n ambit-system rollout restart statefulset/ambit-hydra` (the chart cannot see a change of that Secret, so Hydra reads it again only when its pods restart). A connection that exists keeps working (a password is checked when a connection starts), so only new
connections fail between step 1 and the end of step 3. The janitor Job reads the Secret each time it runs, and starts with the same database check as Hydra's pods (a wrong address is refused with a fixed message). *Measured:* 0 error probes of 184 in a run of 100 s; Hydra on the new password; a connection refreshed; no Hydra log held a password. (CI, one run.)
**The CA:** put the old and the new CA, one after the other, in the file of `oauth.database.caSecret` (a file with several certificates is accepted: tested), change the
server's certificate, roll the pods, then remove the old CA from the file and roll again. A rotation of the server's own certificate by a real service is not tested.

### Upgrading Hydra, and rolling back

1. Back up (above). 2. Read Hydra's release notes for schema changes. 3. Upgrade Ambit: the first pod that restarts runs `hydra migrate sql up` in its init container.
**Rolling back:** deploy the previous Ambit version **and restore the backup you took in step 1** (Restore, above). **Do not run `hydra migrate sql down` on a live database.**
Measured on v26.2.0: one step down, then up again, left the clients, and removed every login and consent record and, with them (a cascading rule of the database), all
28 refresh tokens and every access token: every connection had to connect again. A rollback that way is a reconnect of everybody.

### Alerts

See [Alerts](alerts.md): `AmbitHydraNotReady`, `AmbitOAuthTokenErrors`, `AmbitHydraJanitorFailed`, `AmbitHydraJanitorStale`, and, with your own expressions,
`AmbitOAuthDatabaseBackupOld` and `AmbitOAuthDatabaseConnectionsHigh`.

## What runs

| Object | What it is |
|---|---|
| `StatefulSet ambit-hydra` (2 pods) | Hydra v26.2.0 (image pinned by digest). Init containers: `check-database`, `migrate` (`hydra migrate sql up`). Containers: `hydra` (with a liveness probe, below), `hydra-public` (the way to the public API, below), `hydra-keys` (below), `hydra-admin` (the way to the admin API, below). |
| `Service ambit-hydra-public` (4444), `Service ambit-hydra-admin` (4445) | ClusterIP only. |
| `NetworkPolicy ambit-hydra` | Port 4444 (container `hydra-public`): the public Gateway's pods, agentgateway's controller (it fetches the keys), `ambit-auth` (its authorize front) and the console (the public key list, for the status of the signing keys). Port 4445: `ambit-auth` and the console only, and each call also needs their service account token (below). Every other pod is refused. |
| `Deployment ambit-auth` (2 pods), `Service ambit-auth`, `NetworkPolicy ambit-auth` | The sign-in pages, registration and the token hook. Stateless. Port 8080 (pages) is open to the public Gateway's pods only, 8081 (token hook) to Hydra's pods only, 8082 (health, metrics) to the cluster. It reads two ConfigMaps by name (`ambit-offboarded`, `ambit-agent-stops`) and writes nothing in Kubernetes. |
| `HTTPRoute ambit-auth-app` | The pages: `GET /.well-known/oauth-authorization-server`, `/oauth2/auth`, `/login`, `/callback`, `/consent`, `/error`, `POST /consent`, `POST /register`. |
| `HTTPRoute ambit-auth-hydra` | On the sign-in host, three exact paths: `POST /oauth2/token`, `POST /oauth2/revoke`, `GET /.well-known/jwks.json`, all to `hydra-public`. Everything else of Hydra (registration, discovery, user info, device flow, sessions, health, the admin API) has no route and answers 404. |
| `PodDisruptionBudget ambit-hydra` | One pod stays up during a drain. |

**Liveness of Hydra.** Hydra's APIs listen on the pod's loopback address, so the kubelet cannot probe the container `hydra` itself. It probes `GET /health/alive` on port 4444, which `hydra-public` passes to Hydra: a Hydra process that hangs fails the probe and the kubelet restarts the container (a process that exits was always restarted). The liveness probe runs every 10 seconds with a timeout of 3 seconds and restarts the container after 6 failed probes in a row (about a minute). A startup probe (every 2 seconds, 60 tries) gives a slow start up to 2 minutes before the liveness probe begins; the database migration runs in an init container, before Hydra starts. The pod's readiness is a different thing: `hydra-public` (Hydra's `/health/ready`, which includes the database) and `hydra-keys`. If the container `hydra-public` stops, the probe fails too and Hydra is restarted with it; both come back together.

Hydra's **public API** listens on the pod's loopback address too (`127.0.0.1:4443`). The container `hydra-public` listens on port 4444
(Service `ambit-hydra-public`) and checks the two requests that make Hydra parse a token: `POST /oauth2/token` and `POST /oauth2/revoke`.
Ambit's clients use the client authentication methods `none` and `client_secret_basic`, so `hydra-public` refuses a request that
carries `client_assertion`, `client_assertion_type` or `assertion`, a form of another type than `application/x-www-form-urlencoded`,
a body of more than 32 KiB, a `grant_type` at `POST /oauth2/token` that is not one of the grants of Ambit (below), and a revoked `token` that is a JWS with a key (`jwk`) in its header, with `400` and `invalid_request`
(`413` for the body), before Hydra reads it. **The grants that Ambit uses are `authorization_code` and `refresh_token`**, and nothing else: a request with another grant (for example `client_credentials`, `password`, the device or token exchange grants), with no `grant_type`, or with more than one, is refused. The list is one value in the code (`oauth.Grants`); the metadata document (`grant_types_supported`), the registration (`grant_types`) and the clients that Ambit makes use the same list.
`hydra-public` checks `GET /oauth2/auth` as `ambit-auth` does (code flow, PKCE with `S256`, `response_mode=query`, the one `resource` of this install, only the scopes `mcp` and `offline_access`, no request object, no `id_token_hint`, no parameter twice) and answers a request that `ambit-auth` would refuse with the same `400` and text, before Hydra: a pod or a person that reaches port 4444 directly has no way around the check. The container gets the MCP URL from the environment variable `AMBIT_AUTH_RESOURCE` (the chart sets it to the same value as for `ambit-auth`).
**Limits of the front.** The request line and the headers are limited to 16 KiB (the server answers `431` when they are more than about 20 KiB), and at most 128 requests are served at the same time (the health checks of the kubelet and the Gateway have 16 places of their own): a request over that limit gets `503` with `Retry-After: 1`, is not passed on, and is recorded (area `oauth-limit`, reason `in-progress`). The body of a token or revoke request (32 KiB at most) must arrive within 5 seconds, and it is read before the request takes one of the 128 places, so a caller that sends a body slowly does not use up the places of the others. A request to Hydra that gets no answer headers in 15 seconds ends with `502` and frees its place. A request that the front passes on never takes its body along (these are `GET` requests; Hydra would read the form fields of a body too). These are fixed values, not Helm values. Each refusal writes one log line (the record writes it) with the area, the reason, the client ID and the caller's address. Refusals of one kind that repeat are written as for `ambit-auth`: the first five, then one summary line every 10 seconds with the number left out (when the allowance comes back, a normal line can be followed at once by a summary line). A request with headers over the limit is answered `431` by the server before the front sees it, so it has no record. The front cannot check the signature that `ambit-auth` puts on the requests that come back from the sign-in (it does not have the key): that check stays in `ambit-auth`, and Hydra itself checks its own login and consent verifiers. Hydra reads `/oauth2/token/` like `/oauth2/token`, so the checks apply to both. It passes on as they are, with Hydra's answer, only `GET /health/ready`, `GET /health/alive`, `GET /.well-known/jwks.json` and `GET /oauth2/auth` (the authorize front of `ambit-auth`); every other request answers `404`. Every refusal is recorded like
`ambit-auth`'s (area `oauth-token`, `oauth-authorize` or `oauth-limit`, see [Compliance](compliance.md)): the reason, the OAuth client ID when the request names one (only a UUID, which is what Hydra makes; any other value is shown as `(not shown)`) and
the caller's address, never the token or the assertion. The pod is Ready when Hydra answers `/health/ready` through `hydra-public`.

The **admin API can read Hydra's private keys.** Hydra serves it on the pod's loopback address only (`127.0.0.1:4446`). From outside
the pod it is reached through the container `hydra-admin` on port 4445 (Service `ambit-hydra-admin`). `hydra-admin` passes a call on only
when it carries a service account token of `ambit-auth` or of the console of the same namespace, for the audience `ambit-hydra-admin`,
that the API server reports as bound to a pod (the two get such a token as a projected volume; a token that is bound to no pod is
refused). It asks the API server (TokenReview) and removes the token before Hydra sees the call. Everything else gets `401`; when the
API server cannot be asked, `503`. An accepted token is remembered for 30 seconds (never past its expiry), so a token stays accepted
for up to 30 seconds after its pod is gone. **Limits of the proxy.** Many calls with the same new token at the same moment make one TokenReview (the others wait for its answer). A caller address may start at most 5 reviews of new tokens a second (10 at once): a caller over that limit gets `429` with `Retry-After: 1` and the refused calls cost the API server nothing, so an address that sends many invalid tokens cannot use up the reviews of `ambit-auth` and the console (they come from other pod addresses). The console checks the tokens of its internal API with a client of its own that allows 50 reviews a second (the default of the Kubernetes client is 5). The proxy holds at most 256 connections at a time, reads a request in 30 seconds and must send its answer in 30 seconds (`WriteTimeout`). A refusal of the token check (`401`, `429`, `503`) closes the connection, so a caller that is refused does not keep one of the 256 places. The Dex API proxy in Dex's pod uses the same token check, with the same review limits. The admin API is never routed, and the network policy admits only the pods of the two
callers to port 4445. `hydra-admin` is the only container of Hydra's pods with a token for the API server, and its service account
may only check tokens. For a task by hand, `kubectl -n ambit-system port-forward pod/ambit-hydra-0 4446` reaches Hydra's admin API
directly (that needs the right to forward ports in this namespace).

A token or a label does not protect the admin API from someone who can create pods in the Ambit namespace: such a person can also
mount the Secrets of the namespace (the database DSN and the system secret, with which the keys can be read from the database) and run
a pod as `ambit-auth`. Treat the right to create pods in this namespace as the right to read the signing key.

The Kubernetes API refuses any route on the public Gateway that the chart did not write (`ValidatingAdmissionPolicy ambit-public-routes`):
the name, the exact paths, the backend, the listener, and the exact header filter of each route. The policy checks a route when it is created or changed: a route that already named `ambit-public` before the policy existed is not checked (see "Before you turn it on" in [front-door.md](front-door.md)). A route may not rewrite a path, mirror a
request or edit other headers. The policy does not pin the sign-in host of the Hydra route (the host comes from `frontDoor.authHost`, which
the policy cannot know when you enable OAuth in the same upgrade); it refuses a wildcard host, and the listener `https-auth` admits only the
host `frontDoor.authHost` whatever the route says.

Hydra's own dynamic client registration is turned off. Access tokens are signed JWTs that live `oauth.accessTokenMinutes`
(default 15); a refresh token not used for `oauth.refreshTokenIdleDays` (default 30) stops working; PKCE is required for
every client.

## Signing keys

Hydra signs access tokens with one RSA key. Two things matter:

- **Exactly one key** in the signing set `hydra.jwt.access-token` (and in `hydra.openid.id-token`). Hydra v26.2.0 stores
  the key ID of a grant when it is created, and signs a refreshed token with the current key. With two keys, half of the
  tokens name a key that did not sign them, and the gateway refuses them.
- **The key must exist before Hydra serves.** Hydra creates a missing key set by itself at the first request for it,
  including the first fetch of its public key list. Two pods that start together on an empty database each create a key.

So Hydra's pods start **one at a time** (`StatefulSet`, `OrderedReady`). The first pod finds an empty database and its
container `hydra-keys` creates the one key of each set; only then is the pod Ready, and the second pod starts. Nothing
needs a Helm hook or a Job, so Argo CD and `helm template` give the same result. `hydra-keys` keeps checking: **a pod
whose signing set is missing or holds two keys is not Ready**, so it gets no request (the check runs every few seconds: a
second key that appears is noticed within that time). If two pods run when a database is replaced by an empty one, both may
create a key; both then report two keys, stay out of service, and the log says so: remove one key by hand. It never deletes a key; which key
to keep is your decision (the pod's log says `key set ... holds 2 keys`).

There is no scheduled key rotation in 0.11.x. After a rotation, refreshed tokens of existing connections carry the old key
ID and are refused until the person connects again (a known defect of Hydra v26.2.0). A key
rotation is therefore a reconnect of every OAuth connection: the emergency rotation of
[If a signing key may be stolen](#if-a-signing-key-may-be-stolen) does it in one call, and the token hook refuses the refresh of every older grant.

## Operating

- **One Hydra pod.** With `oauth.hydra.replicas: 1` an update replaces the only pod: sign-in and refresh are unavailable
  until the new pod is Ready, and a bad change (a wrong Secret) leaves them unavailable until you fix it. Keep two pods for
  a roll-out that never takes the service down.
- **A bad change stops one pod, not the service (two pods).** If a change makes the start check fail (for example a Secret with
  `sslmode=require`), the StatefulSet stops at the first pod it updates; the other pod keeps serving. A StatefulSet does
  not replace a pod that failed its start when you fix the template: after you fix the Secret or the values, **delete the
  stuck pod** (`kubectl -n ambit-system delete pod ambit-hydra-1`) and the roll-out goes on.
- **Moving to another database** (a changed address): the pods roll one at a time, so for a short time they use different
  databases. Set `oauth.hydra.replicas: 1` for the move if that matters. A new, empty database gets a new signing key.
- **Upgrading Hydra.** A new Hydra version is a reviewed change of Ambit (the image digest changes). Back up the database
  first. The `migrate` init container applies the new schema when the first pod updates, while the other pod still runs the
  old version: read the Hydra release notes for schema changes before you upgrade.
- **Turning it off.** `oauth.enabled: false` removes Hydra, its Services, policy, route and the sign-in listener. The
  database and its content stay where they are.

## Internal API of the console (experimental)

`ambit-auth` never writes agent records: only the console may. It calls the console on port 8085 with the pod's own service account
token (a projected token whose audience is `ambit-console`, read again for every call). The console asks the Kubernetes API whether the token is
valid (TokenReview) and refuses every service account but `ambit-auth`'s; a network policy admits only `ambit-auth`'s pods to the port.

| Call | Answer |
|---|---|
| `POST /internal/oauth/v1/servers` `{email, groups}` | `{"servers":[{"name","display"}]}`: the servers that the person's AccessRules allow (at least one tool) **and** the front door serves. A service account, an offboarded person and a made-up address get none. |
| `POST /internal/oauth/v1/agents` `{owner, platform, displayName, scope, connections, grantID}` | `{"name": agent}`: a person-mode agent for the person, with the limits, offboarding check and names of an agent made by hand. `409` `{"error"}` when the console refuses (too many agents, offboarded). |
| `POST /internal/oauth/v1/active` `{agent, grant}` | `{"active": bool}`: the agent exists, is active, belongs to a person who is not offboarded, and owns this grant. |

## Platforms that are connected (console)

A connection is a person-mode agent with a grant: it is listed by `GET /api/agents` (`platform`, `scope`, `state`) and ended with `DELETE /api/agents/{name}`
([Agents](agents.md)). An admin lists the OAuth clients with `GET /api/admin/oauth/clients` (name as the platform declared it, redirect hosts, how it
registered, last use) and deletes one with `DELETE /api/admin/oauth/clients/{id}`.

## Public API (experimental)

- Helm values `oauth.*` and `frontDoor.authHost` (all off or empty by default).
- The objects `StatefulSet`, `Services`, `ConfigMap`, `ServiceAccount`, `PodDisruptionBudget` and `NetworkPolicy`
  `ambit-hydra*`, `HTTPRoute ambit-auth-hydra`, and the Gateway listener `https-auth`.
- The public endpoints on `frontDoor.authHost`: `POST /oauth2/token`, `POST /oauth2/revoke`, `GET /.well-known/jwks.json`,
  `GET /.well-known/oauth-authorization-server`, `GET /oauth2/auth`, `GET /login`, `GET /callback`, `GET` and `POST
  /consent`, `GET /error`, `POST /register`.
- The console endpoints `GET /api/admin/oauth/clients`, `DELETE /api/admin/oauth/clients/{id}`, `GET /api/admin/oauth/signing-key`,
  `POST /api/admin/oauth/signing-key/emergency-rotation` (body `{"confirm":"every connection must connect again"}`), and the internal API above.
- The ConfigMap `ambit-oauth-rotation` (key `since`: the time of the last emergency rotation; only the console writes it).
- Helm values `oauth.rateLimit.bearerPerMinute` (new: 1,200) and the changed defaults `oauth.registration.dynamic.globalPerHour` (200, was 15) and
  `oauth.registration.dynamic.neverUsedClientHours` (1, was 24); the rule that `globalPerHour` x (`neverUsedClientHours` + 1) is at most `maxClients`, which the chart enforces.
- The routes rule names `keys` and `oauth` of `HTTPRoute ambit-mcp-public`, the policy `ambit-mcp-public-oauth`, and `oauth.emergencyBlock`, `oauth.maxGrantDays`.
- The access token claims `email`, `groups`, `ambit_agent`, `ambit_agent_mode`, `ambit_agent_owner_at_issue`, `ambit_person`,
  `ambit_platform_declared`, `ambit_grant`, `ambit_scope`.
- Helm values `oauth.signIn.*`, `oauth.cookieSecret`, `oauth.registration.*`, `oauth.auth.*`.
- The internal console API above, and the command `ambit-auth` (`serve`, `check-database`, `hydra-keys`, `hydra-admin-proxy`) in the Ambit image.
