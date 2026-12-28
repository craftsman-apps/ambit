---
title: "Install Ambit on Kubernetes with Helm: sign-in, TLS and checks"
sidebar_label: Install on your cluster
description: Install Ambit on a Kubernetes cluster with Helm, connect your identity provider, set up TLS, and check the production settings.
---

# Install on your cluster

This page installs Ambit on a real cluster. To try Ambit on a laptop first, use the [Quick start](quick-start.md).

Ambit is installed with two Helm charts. The charts and the console image are published at `ghcr.io/craftsman-apps`. Ambit is Alpha software: the API is `ambitproject.dev/v1alpha1` and can change between releases.

## Requirements

- Kubernetes 1.30 or later. The chart refuses to install on an older cluster.
- Helm 3 (3.14 or later to upgrade with `--reset-then-reuse-values`).
- An HTTPS address for the console, and one for the LLM gateway (and one for MCP, if you use it). Cursor, for example, sends its requests from its own servers, so the address of the LLM gateway must be reachable from the internet for it.
- An identity provider that Dex can connect to (OIDC, SAML, LDAP, GitHub and others), or one that issues OIDC tokens.
- A default StorageClass, and about 2 GiB of free memory for the audit trail ([The audit trail is on by default](#the-audit-trail-is-on-by-default)). Without them, set `evidence.enabled: false` or use your own ClickHouse.

## Install with the ambit CLI

Install the [ambit CLI](cli.md) of the Ambit version you want, then:

```sh
ambit init                      # asks questions and writes values.yaml; never asks for a secret value
# create the Secrets it names, with the kubectl commands it prints
ambit install -f values.yaml
```

It shows the target cluster and asks first, then installs the dependency CRDs, the chart `ambit-crds` and the chart `ambit`, waits for the pods, and runs the production checklist. Exit code 3 means that Ambit works but a production check failed. The result is the same two Helm releases as the commands below, so you can use `helm` and the CLI on the same install. See [ambit install](cli.md#ambit-install) for every flag, and for `--secret-file`, which creates the Secrets your values name from files.

## Install with Helm only

Install the dependency CRDs, the Ambit CRDs, and then Ambit. This page installs 0.11.0. To install another release, replace `0.11.0` with it.

```sh
R=https://github.com/craftsman-apps/ambit/releases/download/v0.11.0
curl -fsSLO $R/crds.yaml
kubectl apply --server-side -f crds.yaml
helm install ambit-crds oci://ghcr.io/craftsman-apps/charts/ambit-crds --version 0.11.0 -n ambit-system --create-namespace --wait
kubectl label namespace ambit-system pod-security.kubernetes.io/enforce=baseline
```

The last command sets the Pod Security level of the namespace ([Pod Security and service accounts](#pod-security-and-service-accounts)). The CLI does it for you. The admission policies of that section are part of the chart from release 0.8.0; before that release a chart you install has none, and only the label applies.

Write a values file, `values.yaml`. This one is the smallest useful production file: HTTPS addresses, the LLM and MCP gateways, and the audit log.

```yaml
console:
  url: https://console.example.com
  host: console.example.com
gateway:
  replicas: 2
llm:
  enabled: true
  host: llm.example.com
mcp:
  enabled: true
  host: mcp.example.com
evidence:
  enabled: true
limits:
  enabled: true
protection:
  enabled: true
```

The chart refuses to render with `llm.enabled` or `mcp.enabled` and no token issuer. Add the settings from [Tokens for the gateways](#tokens-for-the-gateways) to this file before you install.

```sh
helm install ambit oci://ghcr.io/craftsman-apps/charts/ambit --version 0.11.0 -n ambit-system -f values.yaml --wait --timeout 10m
```

`console.host` must be the host of `console.url`. Point DNS for the three hosts at the gateway's Service (`kubectl -n ambit-system get service`; with `gateway.service.type: LoadBalancer` it has an external address).

Keep the console host on a private network or behind your VPN; the sign-in and admin pages are there. An identity provider that sends SCIM requests must still reach `/scim/v2/` on it.

The bundled Dex image still holds code with one known weakness. From 0.11.0 on, `security/ambit.openvex.json` lists it as
`not_affected` and gives the reason.

The chart `values.yaml` lists every setting with a comment. The sections below cover the ones most installs change.

## Sign-in for your company

The console signs people in through Dex, which Ambit installs. Add the connector of your identity provider under `sso.connectors`. The format is Dex's: see the [Dex connector documentation](https://dexidp.io/docs/connectors/). Never put a secret in the values. Write `$ENV_NAME` and supply the variable from a Secret with `dex.envVars`.

```yaml
sso:
  connectors:
    - type: oidc
      id: company
      name: Company sign-in
      config:
        issuer: https://login.example.com
        clientID: ambit
        clientSecret: $COMPANY_CLIENT_SECRET
        redirectURI: https://console.example.com/dex/callback
        insecureEnableGroups: true
dex:
  envVars:
    - name: COMPANY_CLIENT_SECRET
      valueFrom:
        secretKeyRef: { name: company-sso, key: clientSecret }
```

The login page shows "Continue with Company sign-in". When it works, set `bootstrapAdmin.enabled: false`. The console then deletes the bootstrap account and its password.

### The password of the bootstrap admin

Ambit stores the password of the bootstrap admin (`admin@ambit.local`) only as a salted bcrypt hash (cost 12): in the Secret `ambit-initial-admin` (keys `email` and `hash`) for the console's own password check, and in Dex. No Secret, ConfigMap, log or event holds the plain password. The CLI makes the password and shows it once: on a terminal, `ambit install` prints it at the end, and `ambit local up` prints it in its summary. Without a terminal, `ambit install` makes none and says so.

If you installed with `helm` alone, or lost the password, make a new one: `ambit admin reset-password` (the password is the last line of its output). The old password stops working when the console has put the new hash into Dex, within about 10 seconds and without a restart; the command waits for it. See [`ambit admin reset-password`](cli.md#ambit-admin-reset-password), and [Install locally by hand](install-by-hand.md#3-sign-in-to-the-console) for the same step with `kubectl` and `htpasswd`.

### What of Dex is reachable

On the console host, the Gateway passes to Dex only the methods and parameters that Ambit's sign-in uses. The routed Dex paths and their methods are:

- `/dex/auth` and `/dex/auth/<connector>`: GET and HEAD.
- `/dex/auth/<connector>/login` (the password form): GET, HEAD and POST.
- `/dex/callback` and `/dex/callback/<connector>` (the answer of your identity provider, including a SAML POST): GET and POST.
- `/dex/approval`: GET and POST.
- `/dex/token`: POST.
- `/dex/static`, `/dex/theme`, `/dex/keys` and `/dex/.well-known/openid-configuration`: GET and HEAD.

On `/dex/auth` and below, only these parameter names are passed, in the address and in a form body: `back`, `client_id`, `code_challenge`, `code_challenge_method`, `connector_id`, `hmac`, `login`, `max_age`, `nonce`, `password`, `prompt`, `redirect_uri`, `remember_me`, `req`, `response_type`, `scope`, `state`. A name is compared after form decoding (a percent-encoded name counts as its decoded name); a name that cannot be decoded is refused. A POST under `/dex/auth` passes only on `/dex/auth/<connector>/login` with one connector segment; any other POST under `/dex/auth` answers 403 from the Gateway. The path and query of a request to a Dex path may be at most 2048 bytes, and for `/dex/callback` at most 8192 bytes; a form body of the password form may be at most 8192 bytes. A request the Gateway refuses gets `403` (a parameter name or the address length) or `404` (a method or path that is not passed to Dex) and does not reach Dex. Every other path under `/dex/`, for example `/dex/userinfo`, `/dex/token/introspect` and the device flow, answers 404. The `Range` header is removed from the requests to Dex.

Dex accepts only the grants Ambit uses: the authorization code and refresh grants and, with local accounts and `llm.jwt.dex` or `mcp.jwt.dex`, the password grant. Token exchange and the device code grant are off.

Dex's web port (5556) accepts connections from the private Gateway's pods, the agentgateway controller (also with `agentgateway.nameOverride`: the policy selects the controller by the name label that the subchart gives its pods), the console and Dex's own pods only (network policy `ambit-dex`). A pod of your own that must read Dex's signing keys needs a network policy of your own for that. The health check of `ambit status` and the kubelet's probes do not come through the pod network and are not affected.

Dex's management API (port 5557) accepts calls only from the console. The console proves itself with its service account token, which the Kubernetes API server checks, and the network policy also admits only the console to this port. Dex itself listens only on the pod's loopback address (127.0.0.1); the container `dex-api` in the same pod passes the console's calls on and refuses every other call. A person who may use `kubectl port-forward` to the Dex pod (the right `pods/portforward`) reaches that address directly, so give this right to administrators only. `ambit check` uses this right for its health probes, so let only administrators run it. Two settings keep this API small:

- Set `bootstrapAdmin.enabled` to `false` once company sign-in works ([Sign-in for your company](#sign-in-for-your-company)); `ambit check --production` reports it (P2, see [`ambit check`](cli.md#ambit-check)).
- Use a network plugin that enforces NetworkPolicy, as the other network policies of Ambit also need ([Network of MCP servers](#network-of-mcp-servers)).

The xDS port of the agentgateway controller (9978, where the gateways fetch their configuration) accepts connections from pods with the label `gateway.networking.k8s.io/gateway-name` in the release namespace, from `ambit-controller` and from the console only (network policy `ambit-agentgateway-controller`). For each other namespace in `agentgateway.rbac.gatewayNamespaces` the policy admits gateway pods of that namespace too (an empty list, allowed on purpose with `agentgateway.rbac.allowAllGatewayNamespaces: true`, admits them from every namespace). The metrics and health ports (9092 and 9093) stay open. A pod of your own that must read the gateways' configuration needs a network policy of your own for port 9978.

### Groups and console roles

Ambit reads the `groups` claim of the token. The claim decides two things:

- **Access rules.** An `AccessRule` lists group names in `spec.groups`.
- **Console roles.** A person in the group `ambit-admins` is an admin. A person in `ambit-approvers` is an approver. Everyone else sees only what is open to them and their own things, and can ask for an MCP server ([What each person sees](console.md#what-each-person-sees)). Create these two groups in your identity provider and make sure the connector sends groups.

Group changes reach the console at the next sign-in; Ambit's SCIM endpoint provisions users only and does not receive group changes. `console.sessionHours` (default 1) is the longest a session lasts, so keep it short. Adding a person to the offboarding list, or SCIM deactivation or deletion, ends their open console sessions and CLI device sign-ins within a few seconds (see [Offboarding](offboarding.md)).

### Offboarding

When your identity provider deactivates a person, it tells the console by SCIM. Ambit then revokes the person's keys, sessions and app grants. See [Offboarding](offboarding.md) and [Personal API keys](api-keys.md).

## Tokens for the gateways

The gateways (`/v1` and `/mcp`) accept tokens from one issuer. Choose one.

**Your identity provider's tokens.** Set the issuer for each gateway:

```yaml
llm:
  jwt:
    issuer: https://login.example.com
    audiences: [ambit]
    jwksURL: https://login.example.com/keys
    requireEmail: true
mcp:
  jwt:
    issuer: https://login.example.com
    audiences: [ambit]
    jwksURL: https://login.example.com/keys
    requireEmail: true
```

`requireEmail: true` (the default) refuses tokens that have no usable `email` claim. Offboarding, per-person budgets and audit use the email.

**Ambit's own Dex.** Set `jwt: { dex: true }` under `llm` and `mcp`. The quick start does this. Local accounts then get tokens with the password grant of the public client `ambit-cli`. Use it for tests, not for a company.

Personal API keys work with both choices. They are on by default (`apiKeys.enabled`). `apiKeys.inactivityDays` (default 30) stops a key when its owner has not signed in to the console for that many days, and `apiKeys.maxDays` (30, 90 or 365) is the longest end date a person may choose.

## Models and cloud identity

Create a `Model` for each model, with its credentials in a Secret. For Amazon Bedrock and Google Vertex AI you can leave the credentials out and use the gateway's own cloud identity (IRSA or EKS Pod Identity for AWS, workload identity for Google). Set the role on the gateway's ServiceAccount with `gateway.serviceAccount.annotations`. See [Models and providers](providers.md).

## The audit trail is on by default

From 0.9.0 the chart's default is `evidence.enabled: true`. A new install records every call that reaches a gateway, refused calls included, and the console's Audit, Usage and Savings pages and the evidence exports work at once. This is what it needs:

| What | Default | Notes |
|---|---|---|
| ClickHouse memory | limit **2048Mi**, request 512Mi (`evidence.clickhouse.resources`) | The limit of 1536Mi that the chart had before 0.9.0 made ClickHouse stop some queries of the Sessions page and the Audit page (measured: [Performance](performance.md)). Count about 2 GiB more memory on your nodes, with the two collector pods (memory limit 512Mi each). |
| ClickHouse volume | **10Gi** (`evidence.clickhouse.storage`) of the **default StorageClass** | Without a default StorageClass the volume stays pending and ClickHouse does not start. `ambit install` and `ambit upgrade` check it (R4) and say so before they change anything. 10Gi is the start: [ClickHouse disk size](#clickhouse-disk-size) shows what your calls a day and your retention need. |
| Retention | `evidence.retention: 8760h` (one year) | Set a shorter time if your rules ask for it. |

**Collector memory.** The chart runs two collector pods by default (`evidence.collector.replicas`). Measured on a one-node kind cluster with the default values: two collector pods idle used 101.7 MiB of working set together (48.9 and 52.8 MiB); under 50 OTLP records/s for 30 seconds they used up to 119.8 MiB together. One collector pod (measured after that load) used 66.9 MiB. The second pod adds about 35 to 50 MiB at idle. Each pod has its own 512 MiB limit, with or without the export, so the default sets 1024 MiB of limits on the nodes. On a cluster with one node both pods run on that node: the node rules are preferred, not required. A node drain (`kubectl drain`) waits at the second collector pod on a one-node cluster (its replacement cannot start while the node is cordoned), and on a larger cluster when the replacement cannot start (no capacity, or ClickHouse is away); the PodDisruptionBudget allows one pod to be evicted at a time (`maxUnavailable: 1`, also for a pod that is not Ready). Before a maintenance on a one-node cluster, set `evidence.collector.replicas: 1` or drain with `kubectl drain --disable-eviction`.

**To keep the audit trail off**, set `evidence.enabled: false` in your values. Nothing of the above is installed then: no ClickHouse, no collector, no volume. No request is recorded durably, refused requests included; the Audit page and the Usage page have nothing to show, the evidence exports lack their audit data, and `ambit check` warns (H6) and `ambit check --production` fails (P4). Use your own ClickHouse instead of the chart's with `evidence.clickhouse.external.host` ([Your own ClickHouse and Valkey](#your-own-clickhouse-and-valkey)): then the chart installs no ClickHouse and no volume, only the collector pods (memory limit 512Mi each).

`ambit init` writes `evidence.enabled` into your values file, `true` or `false`, from your answer. If you upgrade from a release before 0.9.0 and never set it, the upgrade turns the audit trail on: see [the upgrade note](upgrading.md#to-the-release-with-the-audit-trail-on-by-default-090).

## Send audit records to your monitoring

With `evidence.enabled: true`, the collector can also send a copy of the audit records, metadata only, to a SIEM or any OTLP receiver. It is off by default. With the export on, the collector pod's memory limit stays at the 512 MiB default (a 256 MiB limit from values copied from an older release becomes 512 MiB; a limit you set yourself is kept; see [Send records to your monitoring](audit.md#send-records-to-your-monitoring)). Create a Secret for the header (for example a token) and, for a receiver behind a private CA, a Secret with `ca.crt`, then set `evidence.export.otlp` (`endpoint`, `protocol`, `headers`, `tls`). See [Send records to your monitoring](audit.md#send-records-to-your-monitoring) for the values, the fields that are sent and what is never sent.

## Your own ClickHouse and Valkey

The chart installs ClickHouse (the audit log) and Valkey (budget counters) in your cluster. Use your own instead for a larger or managed setup.

```yaml
evidence:
  enabled: true
  retention: 8760h            # one year
  clickhouse:
    external:
      host: clickhouse.example.com
      tls: true
      database: otel
      user: ambit
      passwordSecret: ambit-clickhouse-password   # a Secret with the key "password"
limits:
  enabled: true
  valkey:
    external:
      address: valkey.example.com:6379
      tls: true
      passwordSecret: ambit-valkey-password       # a Secret with the key "password"
```

The ClickHouse user needs `CREATE TABLE`, `CREATE VIEW`, `ALTER` (`ALTER MODIFY TTL`, `ALTER MODIFY SETTING`, `ALTER DELETE`, `ALTER UPDATE`, `ALTER ADD COLUMN`), `INSERT` and `SELECT` in the database. ALTER MODIFY SETTING is needed only on otel_logs, ambit_calls_daily_v3, ambit_steps_v1, ambit_llm_daily_v1, ambit_compress_daily_v1 and ambit_classifier_daily_v1. `DROP TABLE` is not needed for the subject fill or the Sessions erasure (there are no temporary tables any more), only for removing the console's own old tables. The collector writes over the native protocol (`nativePort`, default 9440) and the console reads over HTTPS (`httpPort`, default 8443). Without TLS the ports are 9000 and 8123.

**Duplicates and synchronous inserts.** The collector sends `async_insert=0` on its ClickHouse connection (`connection_params`), so every batch arrives as a synchronous block. At its start the console sets `non_replicated_deduplication_window = 1000` on `otel_logs` and on the five summary tables that the views fill (`ambit_calls_daily_v3`, `ambit_steps_v1`, `ambit_llm_daily_v1`, `ambit_compress_daily_v1`, `ambit_classifier_daily_v1`) after it has read the current value, once the collector rollout with the synchronous configuration is done and the collector pods' termination grace period has passed. A table with a `Replicated...` or `Shared...` engine is left alone: it has its own deduplication window. When the console user may not change a table (`ALTER MODIFY SETTING` is missing), the console starts and logs one warning; duplicate records then stay as they are. An external ClickHouse profile or server setting that forces `async_insert=1` for the collector's user can bring double records, and on ClickHouse 26.3 with a partitioned table it can lose a new block when a repeat and a new block share one asynchronous flush (`Invalid partition key size: 0`). Keep `async_insert=0` for the collector's user. An external ClickHouse profile that constrains `async_insert` and does not allow `0` makes the collector's inserts fail, and the audit trail stops; leave that setting free for the collector's user. Use a database that only Ambit writes to. The console sets the retention and the removal of repeated blocks on otel_logs; another program that writes to the same table can lose records.

**Retention follows `evidence.retention` after a change.** At each start the console sets the retention (TTL) of `otel_logs`, `ambit_calls_daily_v3` and `ambit_steps_v1` to `evidence.retention` (and of the three Savings tables to `evidence.summaryRetention`), and, in the background and after the summary tables are ready, removes the rows that are older than it by more than one day (the last day is left to the TTL). A shorter retention therefore frees the old rows soon after the console starts; nobody runs SQL by hand. It logs `retention: ...` lines and counts `ambit_retention_purge_total{table,action}` on the console's metrics port; a started delete shows in `system.mutations`. It removes only rows older than the retention, and a second run finds nothing to do. Notes:

- **Whole days.** The console rounds the retention up to whole days (`36h` is 2 days), so the TTL of `otel_logs` can differ from the Helm value (the collector writes `toIntervalHour(36)`). A daily row of the Usage and Savings tables is removed only when its whole UTC day is older than the retention. A retention over 20000 days (about 54 years) is cut to 20000 days.
- **`0s` or less keeps everything** in `otel_logs`, Usage (`ambit_calls_daily_v3`) and Sessions (`ambit_steps_v1`): the collector sets no TTL on `otel_logs` and the console removes no row from these three tables. The three Savings tables still follow `evidence.summaryRetention`. In the Helm values, `0`, an empty value and `null` all mean the same for the collector and the console.
- **Rights.** The ClickHouse user needs, on the database: `ALTER VIEW MODIFY SQL SECURITY` (the console makes its summary views run with the rights of their owner, `SQL SECURITY DEFINER`; it is part of `ALTER` and of `ALTER VIEW`), `ALTER MODIFY TTL` (set the retention), `ALTER DELETE` (remove old rows, and drop a whole old day partition of `otel_logs` and `ambit_steps_v1`; ClickHouse checks `DROP PARTITION` against this grant), `ALTER UPDATE` (the person-row fill), `ALTER ADD COLUMN` (the new columns on an older table), `CREATE TABLE` and `CREATE VIEW` (the console's tables and views), `INSERT` (rows and salted tombstones) and `SELECT`. `KILL MUTATION` is needed for the retention cleanup (it follows `ALTER DELETE`). There are no temporary map tables any more, so `DROP TABLE` is not needed for the fill or the erasure (only for removing the console's own old tables). `SELECT` is needed on the tables and on `system.tables`, `system.columns`, `system.parts`, `system.mutations` and `system.processes`. Without a grant the console logs a warning (`retention: cannot set the TTL of otel_logs` or `retention: cannot remove old rows`) and goes on: nothing crashes, but old rows stay until ClickHouse removes them with its own merges, or until you remove them.
- **Large partitions.** ClickHouse refuses `DROP PARTITION` for a partition larger than 50 GB (`max_partition_size_to_drop`). The console then logs the warning for that table and does not remove that day; raise the server setting once, or delete the day by hand.
- **A delete that failed.** A table with an unfinished mutation (a running one, or one that fails and is retried) gets no new delete. A failed mutation is logged as a warning with ClickHouse's reason; end it with `KILL MUTATION`. **A longer retention cancels a delete that is not done:** when you make `evidence.retention` longer while a delete of an earlier, shorter retention is still running (or failing and being retried), the next start of the console cancels that delete with `KILL MUTATION` before it looks at the table (`retention: cancelled an unfinished delete ...`, `ambit_retention_purge_total{action="killed_mutation"}`). It cancels only deletes that this code started and whose cut-off is later than the new one; rows that such a delete already removed stay removed. The ClickHouse user needs `KILL MUTATION` (it follows `ALTER DELETE`). Without it the console logs `retention: cannot look at the unfinished deletes` and goes on.

Valkey holds the budget counters (see [Budgets](budgets.md)). The Valkey that the chart installs writes them to an append-only file on a volume (`limits.valkey.persistence.enabled`, on by default; `size` 1Gi) of the default StorageClass, so a restart keeps them. An external Valkey keeps them when it has persistence of its own.

- **Flush to disk.** With `oauth.enabled`, every write is flushed to disk before Valkey answers (`appendfsync always`), because the one-use sign-in tickets are in the same store: a used one must never come back. Else once a second (`everysec`): a node crash can lose the last 1 to 2 seconds of counts.
- **A full or broken disk.** With `always`, Valkey stops and Kubernetes starts it again; with `everysec` it stays up and refuses writes. In both cases budgets follow `limits.failureMode`.
- **A restart of the pod** (an upgrade of Valkey, a change of these values): the old pod stops before the new one starts, so the store is away for some seconds. The volume is usually tied to one zone: after the loss of a node the new pod can wait until the volume can be attached.
- **After the loss of a node** the store does not come back by itself, also with the volume off: a StatefulSet makes no new pod while the old one is on a node that cannot be reached, until the Node object is deleted or the pod is removed by force. Until then budgets follow `limits.failureMode`, the front door refuses every request with 400 and a sign-in step is refused. Only when you know that the node is really off (a pod that still runs could write the same volume): `kubectl -n <namespace> delete pod ambit-valkey-0 --force --grace-period=0`.
- **What is on the volume:** the counter keys, which hold email addresses and, with the front door, source addresses of requests; the sign-in tickets; the list of registered OAuth client IDs; key IDs, agent IDs and group names. Who can read it: anyone who may create pods in the namespace, anyone who can read snapshots or backups of the volume, and root on the node. Use a StorageClass that encrypts its volumes. The volume needs no backup: a restored copy only sets the counters back. No password: the ACL file with the password's hash is mounted apart from the data. Keys end on their own, and the file keeps their text until it is rewritten. Once a day the console has the chart's own Valkey rewrite its file (`BGREWRITEAOF`), so an address leaves the disk about a day (in a rare case two days) after its last counter ends. To remove it at once, run `BGREWRITEAOF` by hand ([Offboarding](offboarding.md#stored-usage-data-of-the-person)).
- **To turn it off:** `limits.valkey.persistence.enabled: false`. Helm removes the claim and its data; `helm uninstall` and `ambit uninstall` delete the claim too. Argo CD without pruning keeps the claim until you delete it (`kubectl -n <namespace> delete pvc ambit-valkey-data`). A volume whose reclaim policy is `Retain` keeps the data after the claim is deleted. A larger `size` needs a StorageClass that can grow a volume.
- **A damaged file or a full disk:** with a damaged file Valkey does not stay up; with a full disk it stops or refuses writes (see "A full or broken disk" above). To start again with empty counters, delete the claim and the pod, then run the same upgrade again, which makes a new claim: `kubectl -n <namespace> delete pvc ambit-valkey-data --wait=false`, `kubectl -n <namespace> delete pod ambit-valkey-0`, then your `helm upgrade` (or `ambit upgrade`).

The bundled Valkey requires a password. The console makes it once at its first start in the Secret `ambit-valkey` (keys `password` and `users.acl`). The Valkey pod mounts only `users.acl`, which holds the SHA-256 hash of the password; the ratelimit service, `ambit-auth` and the console read `password`. To run `valkey-cli` inside the Valkey pod, set `REDISCLI_AUTH` to the value of `password` for that command. With your own Valkey (`limits.valkey.external`), the chart makes no `ambit-valkey` Secret; `limits.valkey.external.passwordSecret` works as before.

### A separate user for the collector

With the ClickHouse that the chart installs, the collector writes with its own user, `ambit_collector`, which can only insert: nothing to do. With your own ClickHouse, the collector uses the same user as the console (`evidence.clickhouse.external.user`), as before 0.9.0. To give it a user that can only insert, do these steps **in this order** (the order matters: the collector's inserts also fill the summary views, and a view that still runs with the rights of the inserting user would refuse them):

1. Upgrade to 0.9.0 with the values you have now. At its start, the console makes every materialized view of the database run with the rights of its owner (`SQL SECURITY DEFINER`). The console's user needs the right `ALTER VIEW MODIFY SQL SECURITY` for that (see the rights above); a view that it cannot change is named in an error line of the console's log at every start (`kubectl -n <namespace> logs deploy/ambit-console`).
2. Check that no view is left without it. The query returns no row when all is well:

   ```sql
   SELECT name FROM system.tables
   WHERE database = 'otel' AND engine = 'MaterializedView' AND position(create_table_query, 'SQL SECURITY DEFINER') = 0
   ```

3. Create the user (use the database name of your values for `otel`), and a Secret in the release namespace with the key `password`:

   ```sql
   CREATE USER ambit_collector IDENTIFIED WITH sha256_password BY '<password>';
   GRANT CREATE DATABASE ON otel.* TO ambit_collector;
   GRANT CREATE TABLE, INSERT ON otel.otel_logs TO ambit_collector;
   ```

   `CREATE DATABASE` on `otel.*` is needed because the collector runs `CREATE DATABASE IF NOT EXISTS otel` at every start (it does not create another database). The user needs no `SELECT` and no other right.

4. Set the values and run `helm upgrade`:

   ```yaml
   evidence:
     clickhouse:
       external:
         collector:
           user: ambit_collector
           passwordSecret: ambit-collector-clickhouse-password   # a Secret with the key "password"
   ```

   Both values go together; with only one of them the chart does not render. The console keeps `external.user` and `external.passwordSecret`. Without `collector.user` nothing changes.

**If you change `evidence.clickhouse.external.user` later** (for example to rotate the console's credentials), the summary views run with the rights of the console's ClickHouse user, so they must follow it: at its next start the console moves its own five views to the new user (the new user needs the same rights, including `ALTER VIEW MODIFY SQL SECURITY`). Do not drop the old user before that start has finished. A view that you made yourself, with another definer, is not changed: the console writes an error that names it at every start.

`SQL SECURITY DEFINER` on a materialized view needs ClickHouse 24.2 or later; Ambit is tested with the version of the chart (26.3). Use a server of the same major version as the chart's.

## ClickHouse disk size

The chart's ClickHouse keeps every call record for `evidence.retention` (default one year) on one volume, `evidence.clickhouse.storage` (default **10 Gi**). One call takes about **256 bytes** on disk: the audit record (199 B), the Sessions row (54 B) and the Usage summary (3 B), measured on 2026-12-10 ([how](performance.md#storage-per-call)). Multiply by the calls a day and the retention, then add headroom: **plan for 1.5 times the data**. ClickHouse needs free space to merge its parts, and a day's traffic can be above the average.

Volume to set, in GiB, with the 1.5 times headroom already in the number (the data without headroom is in brackets):

| Calls a day | 30 days | 90 days | 1 year (default) |
|---|---|---|---|
| 10,000 | 0.1 (0.07) | 0.3 (0.2) | 1.3 (0.9) |
| 100,000 | 1.1 (0.7) | 3.2 (2.1) | **13.1** (8.7) |
| 1,000,000 | **10.7** (7.2) | **32.2** (21.5) | **130.6** (87.0) |

**The default 10 Gi fits only the low rows**: up to 100,000 calls a day with 90 days, and 10,000 calls a day with one year. Bold rows are above 10 Gi. At 1,000,000 calls a day with the default one year, the volume fills in about 42 days. Your numbers will differ with your own records (about 1.5 to 2 KB of attributes in each); measure them as [Performance](performance.md#storage-per-call) shows.

To change it on a new install, set `evidence.clickhouse.storage` (for example `140Gi`) or a shorter `evidence.retention`. On an existing install the volume size in the StatefulSet cannot be changed by Helm. Expand the claim (the StorageClass needs `allowVolumeExpansion: true`), then recreate the StatefulSet without stopping its pod, and run `helm upgrade` with the new value:

```sh
kubectl -n ambit-system patch pvc data-ambit-clickhouse-0 -p '{"spec":{"resources":{"requests":{"storage":"140Gi"}}}}'
kubectl -n ambit-system delete statefulset ambit-clickhouse --cascade=orphan
```

**A shorter `evidence.retention` does not change a table that exists.** The collector sets the retention (TTL) of `otel_logs` when it creates the table. On an existing install, also run `ALTER TABLE otel.otel_logs MODIFY TTL toDateTime(Timestamp) + toIntervalDay(90)` (90 days here) in ClickHouse. `ambit check` H9 uses the TTL that the table has, and says so when it differs from `evidence.retention`. With your own ClickHouse, size the disk of that service in the same way and watch its storage metric. Content capture, when you use it, adds about 3.2 MB for each 1,000 captured calls (measured; it depends on the size of the texts, see [Storage per call](performance.md#storage-per-call)).

`ambit check` warns before the disk fills (check H9): it reads the use of the volume and the daily growth in the ClickHouse pod, and warns when the volume will be full before the retention ends, for example `the disk fills in 41 days; retention is 365 days`. It needs at least 2 full days of audit data and does not look at an external ClickHouse.

## Argo CD and GitOps

`ambit init --gitops argocd` writes the values file, the dependency CRDs and four Argo CD Applications into your configuration repository, so Argo CD installs Ambit itself (see [ambit init](cli.md#--gitops-argocd)).

In GitOps mode the console opens pull requests in your configuration repository instead of changing the cluster. Argo CD applies what is merged.

```yaml
gitops:
  enabled: true
  repository: acme/platform-config
  branch: main
  path: ambit
  github:
    appID: "123456"
    privateKeySecret: ambit-github-app   # a Secret with the key private-key.pem
  argocd:
    application: argocd/ambit-config
```

A change to an object that is already in the repository is made on the file in the repository, not on the object in the cluster. The cluster can be behind: a change that was merged and that Argo CD has not synced yet is not in the cluster. The pull request changes only the fields you changed and keeps the rest of the file, so it does not undo that merged change. For a model or an app, if the file and your change set the same field to different values, the console opens no pull request and says which fields. An access rule and a budget are changed as a whole, because their fields belong together (who, which models and servers; which group and which caps): if the file changed at all since the cluster last synced, and you changed it too, the console opens no pull request. It also opens none when the repository has no file for the object (made outside Git, or its deletion is merged and not synced yet). In each case, wait for the sync and try again.

The directory layout, the Argo CD health check and an example Application are in [`deploy/argocd`](https://github.com/craftsman-apps/ambit/tree/main/deploy/argocd) in the repository.

### Protect the configuration repository

In GitOps mode, what is merged into the base branch is what Argo CD applies. The console makes a pull request on the file as it is at the head of the base branch when the pull request is opened. The base branch can move before the pull request is merged. Git then merges the two text changes, and nothing checks that the result is what each person meant.

Example: a pull request from the console removes the last person listed in an access rule (the rule still has a group). A later commit on the base branch removes the last group. Both changes are valid on their own, and Git merges them without a conflict because they are on different lines. The merged rule has no group, no person and no `allSignedIn`: the cluster refuses it, and Argo CD cannot apply the file. Until the file is fixed, the old rule, which is wider, stays in force in the cluster.

Set these on the base branch of the configuration repository (a branch protection rule with the exact branch name, or a ruleset whose enforcement is Active). They also give you the second pair of eyes that GitOps mode is for:

1. **Require a pull request with at least one approval.** Do not allow bypass: turn on "Do not allow bypassing the above settings" (branch protection) or leave the bypass list empty (ruleset), so administrators need the approval too. The console's GitHub App only opens pull requests; give it no more rights than Contents and Pull requests: write, and do not add it, or any token that it can mint, to a bypass list. Dismiss stale approvals when new commits are pushed, so that a changed pull request needs a new review.
2. **Require the status check `ambit validate`** from the workflow below. It runs [`ambit validate`](cli.md#ambit-validate) on the objects in the repository. Run the workflow once on a pull request first: GitHub offers a check as "required" only after it has run in the repository. Choose GitHub Actions as the source of the check.
3. **Make the check run on the merge result**, with one of these. Without one of them, the check ran on an older base and the merge can still combine two changes:
   - **Merge queue** (recommended; GitHub offers it for repositories of an organization, public, or private with GitHub Enterprise Cloud): the workflow runs on the event `merge_group` for the exact result of the merge. A merge group that fails is not merged.
   - **Require branches to be up to date before merging**: GitHub then makes you update the pull request when the base moved, and the check runs again. It works in every plan.

The workflow is [`deploy/argocd/ambit-validate-workflow.yaml`](https://github.com/craftsman-apps/ambit/blob/main/deploy/argocd/ambit-validate-workflow.yaml). Copy it to `.github/workflows/ambit-validate.yaml`, set the image tag to the Ambit version you run, and set the directory to your `gitops.path`:

```yaml
name: ambit-validate
on:
  pull_request:
  merge_group:
permissions:
  contents: read
jobs:
  validate:
    name: ambit validate
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          persist-credentials: false
      - name: ambit validate
        run: |
          docker run --rm -v "$PWD:/repo:ro" --entrypoint /ambit \
            ghcr.io/craftsman-apps/ambit-console:0.11.0 validate /repo/ambit
```

With the example above, the check fails on the merged rule (`set groups, users or allSignedIn: true`) and the merge queue does not merge it. The test `TestMergeResultOfTwoValidChangesIsRefused` in `internal/validate` runs this case with `git merge-file`.

`ambit validate` reads the YAML files with the schema and the rules that are built into it (the same CRD rules that the cluster applies on apply). It does not talk to the cluster or to Argo CD. It finds objects that the cluster would refuse. It does not decide whether two valid changes together are what you want: a reviewer still reads the diff of the pull request, and a merge that combines two grants is valid. Keep pull requests that change one object short-lived, and merge them one after the other.

## Keep the callers' addresses

By default the Gateway Service has `externalTrafficPolicy: Cluster`. A node can then send a request on to a Gateway pod on another node and replaces the caller's address with its own. The console then sees a node's address, not the person's. To keep the real address, set:

```yaml
gateway:
  service:
    externalTrafficPolicy: Local
```

What changes with `Local`:

- The console sees the real address of callers that reach the Gateway from outside the cluster by a public address. The device sign-in page (`/cli`) shows it, the history of keys records it, and the per-address limit for `ambit key create` counts each such address on its own ([API keys](api-keys.md#how-ambit-key-create-signs-in)). Callers on private addresses (an office network, a VPN to an internal load balancer) still share one address view: they get the shared-address page text and no per-address limit.
- The private MCP route checks the source ranges of agent keys against this address. With `Local` it is the caller's real address, not a node's, so review those ranges before you switch.
- Traffic reaches only nodes that run a Gateway pod. The load balancer must health-check the nodes, so that it sends no traffic to a node without a pod (cloud load balancers do this with the Service's health check port).
- On some setups (for example a `NodePort` or a kind cluster with a fixed node port) a connection to a node without a Gateway pod fails.

Use `Local` when your load balancer keeps the caller's address and people reach the console from outside the cluster, and you want the real address on the sign-in page and in the records. Keep `Cluster` when you cannot check the load balancer's health checks. The setting has no effect with `gateway.service.type: ClusterIP`. The public front door has the same setting, `frontDoor.service.externalTrafficPolicy` ([Front door](front-door.md)).

## What an install sends outside

Ambit sends what you set up, such as requests to your model providers, MCP servers and identity provider, your notifications and your audit export. About reports from the bundled parts to their makers, with the chart's default values:

- **Ory Hydra** (only with `oauth.enabled`) sends one start-up message to its maker for each start of a Hydra Pod, about six hours after the start.
- **Switched off by the chart:** Hydra's usage reports, ClickHouse's crash reports, and ToolHive's update check and usage metrics. See [Upgrading](upgrading.md#to-the-release-where-usage-and-crash-reports-to-makers-are-off-0100).
- **agentgateway, Dex, Valkey, the rate limit service, the OpenTelemetry Collector and the MCP registry API:** a search of their source found no report to their makers that is on by default. This was a search, not a full review of their code.

## HTTPS

Create a TLS Secret of type `kubernetes.io/tls` that covers `console.host`, `llm.host` and, if MCP is on, `mcp.host` (for example with cert-manager), and name it in the values:

```yaml
gateway:
  tls:
    enabled: true
    certificateSecret: ambit-tls
```

The gateway then serves HTTPS on `gateway.tls.port` (default 8443), and plain HTTP on the console, LLM and (if enabled) MCP hosts redirects to it. Clients use that port in the address unless it is 443. Set `console.url` to the address people open, with `https://`: it is also the issuer address of Dex.

## Let hosted agents in: the public front door (experimental)

Agents that run on the internet (Grok Bot, Copilot Studio, AWS AgentCore, Cloudflare Agents) cannot reach a gateway on your company network. `frontDoor.enabled: true` adds a second, public gateway that serves HTTPS only, one host name and one route (`/mcp`), with personal and service account API keys only. The console, Dex and the LLM host are never reachable on it. It is off by default. See [The public front door](front-door.md). For platforms that sign people in instead of sending a key, `oauth.enabled: true` adds Ory Hydra on a PostgreSQL database that you run (experimental, off by default): see [OAuth sign-in](oauth.md).

## Verify a download

From 0.7.1 every release carries its software bills of materials (SBOMs, SPDX JSON) and signed records of how it was built. From 0.9.0 every file of a release, the console image and both charts have SLSA Build level 3 provenance and a Sigstore signature, and every file on the release page has a `<file>.sigstore.json` next to it. You need the [GitHub CLI](https://cli.github.com/) and [cosign](https://docs.sigstore.dev/cosign/) 3 or newer. [Compliance](compliance.md#supply-chain) explains what each check proves and how to check releases before 0.9.0.

**A CLI archive.** Download the archive and `checksums.txt` from the [release page](https://github.com/craftsman-apps/ambit/releases). Check that this repository's release workflow built the archive, and that the SHA-256 matches:

```sh
gh attestation verify ambit_linux_amd64.tar.gz --repo craftsman-apps/ambit \
  --signer-workflow craftsman-apps/ambit/.github/workflows/release-build.yml \
  --source-ref refs/tags/v0.11.0
sha256sum --check --ignore-missing checksums.txt   # on macOS: shasum -a 256 --check --ignore-missing checksums.txt
```

To check the `.sigstore.json` file of the release page instead of GitHub's attestation store, add `--bundle ambit_linux_amd64.tar.gz.sigstore.json` to the first command.

**The console image.** The signature is bound to the release workflow. The command fails for an image that the workflow did not build on a `v*` tag:

```sh
cosign verify ghcr.io/craftsman-apps/ambit-console:0.11.0 \
  --certificate-identity https://github.com/craftsman-apps/ambit/.github/workflows/release-build.yml@refs/tags/v0.11.0 \
  --certificate-github-workflow-repository craftsman-apps/ambit \
  --certificate-github-workflow-trigger push \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

**A Helm chart.** The charts are signed the same way:

```sh
cosign verify ghcr.io/craftsman-apps/charts/ambit:0.11.0 \
  --certificate-identity https://github.com/craftsman-apps/ambit/.github/workflows/release-build.yml@refs/tags/v0.11.0 \
  --certificate-github-workflow-repository craftsman-apps/ambit \
  --certificate-github-workflow-trigger push \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

**The SBOMs.** Each release page has:

- `ambit_<system>_<processor>.tar.gz.sbom.json` (`.zip.sbom.json` on Windows): the SBOM of each CLI archive. `checksums.txt` lists these files, and `gh attestation verify` works on them like on an archive.
- `ambit-console_<version>_linux_amd64.sbom.json` and `..._linux_arm64.sbom.json`: the SBOM of the console image for each platform.

The image also carries its SBOM and its build provenance in the registry. The cosign signature covers both, because they are part of the image that it signs:

```sh
docker buildx imagetools inspect ghcr.io/craftsman-apps/ambit-console:0.11.0 --format '{{ json .SBOM }}'
docker buildx imagetools inspect ghcr.io/craftsman-apps/ambit-console:0.11.0 --format '{{ json .Provenance }}'
```

The SBOM is not a separate cosign attestation. It is one of the records inside the signed image index, and the index lists it by digest, so any change to it changes the digest that the signature covers. A separate attestation would add no protection. It would also be large: the SPDX document of one platform is 1.8 MB (136 KB compressed), and the Sigstore transparency log (Rekor) stores an attestation body only up to 100 KiB, so the log would record only a hash of the SBOM, and the SBOM itself would be in the registry only. The release check of every release reads the SBOM, the provenance and the signature by the image digest, not by the tag.

Releases before 0.7.1 have no SBOM files on the release page; their images and CLI archives have the registry records and attestations described in [Compliance](compliance.md#supply-chain).

## Content capture (off by default)

Capture keeps the content of some calls for a short time, for a case an admin names (see [Sessions and Capture](concepts.md#sessions-and-capture)). It needs `evidence.enabled: true`; Helm refuses `capture.enabled` without it. The `CaptureWindow` resource is installed by the `ambit-crds` chart in every case and does nothing while `capture.enabled` is `false`.

```yaml
capture:
  enabled: false
  retention: 168h          # default retention of a window; at least 1h
  maxRetention: 720h       # the highest retention a window may ask for
  maxWindow: 168h          # the longest window (end minus start)
  maxActiveWindows: 10     # windows active together (1 to 10); the gateway's filter has room for fewer wide ones
  maxBytesPerWindow: 2Gi   # the window stops itself at this size
  maxItemBytes: 256Ki      # one text is cut here in the gateway
  memoryLimitMiB: 1024     # memory limit of ambit-capture
  clickhouse:              # only with an external ClickHouse (see below)
    user: ambit_capture
    passwordSecret: ""
```

**The new pod.** With `capture.enabled: true` the chart adds `ambit-capture`, one pod that receives the content from the gateway over TLS, masks it, seals it and writes it to ClickHouse. Its port 4317 admits the Gateway pods only (a NetworkPolicy; your cluster needs a network plugin that enforces NetworkPolicy, as for the collector). It has a read-only root file system and nothing it can write to: unmasked text is only in its memory. It may read windows, Models and the ConfigMap of public keys, and it has no right on Secrets. The console makes its certificate (the Secrets `ambit-capture-tls` and `ambit-capture-ca-key`, the ConfigMap `ambit-capture-ca`; the certificate is made again 30 days before it ends) and, with the bundled ClickHouse, its ClickHouse password (the Secret `ambit-capture-clickhouse`) when it first starts, so the pod starts a few seconds after the console. The gateway checks the certificate against that CA and the name `ambit-capture.<namespace>.svc.cluster.local` (an `AgentgatewayPolicy` on the Service sets both).

**ClickHouse.** The console creates two tables in the audit database, `ambit_capture_v1` (the sealed content) and `ambit_capture_audit_v1` (the capture audit trail, kept as long as `evidence.retention`). The user of the console needs `CREATE TABLE`, `INSERT`, `SELECT` and `ALTER` on them, as for the other Ambit tables ([Usage](usage.md), "ClickHouse rights"). `ambit-capture` has its own user, `ambit_capture`, with `INSERT` on `ambit_capture_v1` **and nothing else**: it cannot read what it wrote. The bundled ClickHouse gets this user from the chart. With an external ClickHouse you create it yourself (`CREATE USER ambit_capture IDENTIFIED BY '...'; GRANT INSERT ON <database>.ambit_capture_v1 TO ambit_capture;`), put its password in a Secret with the key `password`, and name the Secret in `capture.clickhouse.passwordSecret`; Helm refuses `capture.enabled` without it.

**Sizes.** A window stops itself when `ambit_capture_v1` holds `capture.maxBytesPerWindow` for it; the console counts this every 30 seconds, so a window can go a little over. The alert `AmbitCaptureWindowNearLimit` fires at 80 %. If ClickHouse is down, calls are not slowed and the audit trail is not affected: `ambit-capture` counts the failed writes (`AmbitCaptureWriteFailing`) and the content of those calls is lost. The console also counts the calls that were in scope and whose content never arrived (`AmbitCaptureCallsLost`).

The chart always installs the admission policy that lets only the console write windows and capture keys, also while capture is off, so nobody can place a window or a key before you turn capture on. With `capture.enabled: true` the console accepts windows. `retention`, `maxRetention` and `maxWindow` are whole hours (`168h`, not `7d` or `90m`). A new window reaches the gateway within a few seconds; the controller starts it 10 seconds early to cover that delay. Turning it off again stops the active windows and removes the gateway's tracing block at once; stored content expires by its retention. While a window is active, the gateway sends a `traceparent` header to every model provider and MCP server on that Gateway (see [Sessions and Capture](concepts.md#sessions-and-capture)).

## Pod Security and service accounts

Ambit limits what can run in its namespaces: the release namespace (`ambit-system`), the grants namespace (`<release namespace>-grants`), the namespaces in `agentgateway.rbac.gatewayNamespaces` and the namespaces in the ToolHive operator's `allowedNamespaces`.

**`agentgateway.rbac.gatewayNamespaces` is required.** It lists the namespaces where the agentgateway controller may write (its Gateways and certificates); the chart's default is `[ambit-system]`. Since 0.9.0 the chart **refuses** an empty or unset list while the agentgateway RBAC is on (`agentgateway.rbac.create` is true or not set) and the subchart makes its service account (`agentgateway.serviceAccount.create` is true or not set): with no list the controller could write in every namespace, outside the namespaces that these policies cover. The message names the value and the way out:

```
agentgateway.rbac.gatewayNamespaces is empty or not set: the agentgateway controller could then write in every namespace, ...
```

Set the list to the namespaces of your gateways (it must include the release namespace): `--set 'agentgateway.rbac.gatewayNamespaces={ambit-system}'`. If every namespace is what you want, say so on purpose with `agentgateway.rbac.allowAllGatewayNamespaces: true` (default `false`, read only when the list is empty); the notes of `helm install` and `helm upgrade` then warn each time, and `ambit check` (P14) warns. With `agentgateway.rbac.create: false` the chart renders no binding and does not ask for the list. `ambit upgrade` from an older release: [Upgrading](upgrading.md#to-the-release-where-the-chart-refuses-an-empty-gatewaynamespaces-090). The agentgateway controller's ClusterRole also grants cluster-wide read access (get, list, watch) to namespaces, pods, services, ConfigMaps and Secrets in every namespace, plus nodes, endpoint slices, CRDs and the Gateway API configuration resources, to resolve backend Services, TLS certificates and policy references; the upstream chart has no setting that limits these reads to named namespaces (`gatewayNamespaces` limits only the namespaced writes, and `rbac.create: false` removes all controller permissions and the controller stops working). A cluster that must not allow this cluster-wide read access should give Ambit its own cluster.

**Pod Security level.** `ambit install`, `ambit upgrade` and `ambit local up` set the label `pod-security.kubernetes.io/enforce=baseline` on the release namespace, and the chart sets it on the grants namespace (the level of the value `connections.podSecurityLevel`, `baseline` by default; see below for Argo CD). The level `baseline` refuses privileged containers, host namespaces, host ports and `hostPath` volumes, and it allows only a short list of added capabilities. Every pod of Ambit, ToolHive, agentgateway, Dex, ClickHouse, the collector and the guard passes it, and so does the MCP server pod that ToolHive starts for a `Server`. The chart sets `seccompProfile: RuntimeDefault` on the agentgateway controller and on the gateway pods it starts, and numeric `runAsUser`/`runAsGroup` on Ambit's workloads, so the chart's own pods pass `restricted` (CI checks the pods of the default install against `restricted`); the CLI still sets `baseline` by default. If the namespace already has this label, the CLI leaves it as it is, so a stricter or looser level that you chose stays; it prints the level it found and warns when that level is `privileged`. `ambit check` (P13) reports the level too. With Helm only, set it yourself, as in [Install with Helm only](#install-with-helm-only). Pods that already run are not stopped by a label; a pod that a controller creates later is checked.

**Nine admission policies** (always installed, except the router policy, which needs `llm.enabled` and `routing.router.enabled`, and the MCP Secrets policy, which needs `mcp.enabled`). "A service account of Ambit's namespaces" is a service account that lives in one of the namespaces above (or in another namespace of the ToolHive operator's `allowedNamespaces`), for example `ambit-controller`, `toolhive-operator` or the agentgateway controller. People with their own Kubernetes access, tools that run in other namespaces (Argo CD, Flux, a CI job) and the Kubernetes controllers in `kube-system` are not limited by them.

| Policy | Rule |
|---|---|
| `ambit-mcpserver-pod-settings` | A service account of Ambit's namespaces may not create an `MCPServer` (ToolHive) that sets `spec.serviceAccount`, `spec.podTemplateSpec` or `spec.volumes`, or add one of them to an `MCPServer`. Ambit's controller sets none of these, except one `spec.podTemplateSpec` shape for a Server's [temporary folder](presets.md#temporary-folder-for-a-server-that-saves-files): one `emptyDir` volume named `ambit-tmp` with a size limit of at most 1024Mi, mounted into the container `mcp`, and nothing else; only the account `ambit-controller` may set it. A change that leaves them as they are is allowed. |
| `ambit-router-scale-only` | The Ambit controller may change only `spec.replicas` of the Deployment `ambit-router` (it scales the router): not its pod template, selector, strategy, finalizers, owner references, labels or annotations, and at most `routing.router.replicas` replicas. |
| `ambit-component-accounts` | A service account of Ambit's namespaces may not create or change a workload (Deployment, StatefulSet, DaemonSet, ReplicaSet, ReplicationController, Job, CronJob or Pod, also its ephemeral containers) so that it runs as the service account of an Ambit component: `ambit-console`, `ambit-controller`, `ambit-dex`, `ambit-router`, `ambit-guard`, `ambit-hydra`, `ambit-auth`, `ambit-capture`, the accounts of the agentgateway controller and of the ToolHive operator (also when you rename them in the values) and the account of each gateway that Ambit declares (`ambit`, and `ambit-public` with the front door). Only the agentgateway controller creates the gateway workloads. A workload that already runs as one of these accounts may be changed only when its pod template (pod spec, labels and annotations) and its account stay the same. |
| `ambit-workload-host-settings` | A service account of Ambit's namespaces may not create or change a workload (the same kinds as above) so that its pods have a privileged container, host networking, host PID or IPC, a `hostPath` volume, a host port or an added capability outside the list of the level `baseline`. This holds also where the namespace has no Pod Security level (Helm only, Argo CD files from an older release, the other gateway namespaces). Your own pods follow the namespace label only. Gateways (`AgentgatewayParameters`) and `MCPServer`s of your own are turned into pods by agentgateway and ToolHive, so the policy applies to them: one that needs a host setting (a `hostPath` volume such as the SPIRE socket, host networking, a host port, a privileged container) is refused when its controller creates or updates it. Use the SPIFFE CSI driver instead of `hostPath`, or run that gateway or MCP server in a namespace that is not one of Ambit's. |
| `ambit-mcpserver-proxy-accounts` | The service account that ToolHive makes for the proxy of an MCP server (`<server>-proxy-runner`), when it lives in Ambit's namespaces, may create, change or delete only the StatefulSet named `<server>` and only the Services `mcp-<server>` and `mcp-<server>-headless` (ToolHive v0.79 makes the two Services for the SSE and streamable HTTP transports; its operator makes the StatefulSet first, with 0 replicas and the pod template that the proxy will apply (it can name Secrets and volumes), and the Services; no pod runs until the proxy patches the StatefulSet, and that patch is what this policy and the policy for Secrets check, so the Role of the proxy has no `create`; the policy holds for `create` as well, whatever Role a ToolHive release gives the proxy), and may attach only to the pods `<server>-<number>`. That StatefulSet has to run as `<server>-sa`, may have no PersistentVolumeClaim (no `persistentVolumeClaim` or generic `ephemeral` volume, no volume claim template), may have only volumes of the types `emptyDir`, `configMap`, `downwardAPI`, `projected` and `secret` (a list of allowed types, so a type that Kubernetes adds later is refused without a change of the chart; the types that hand a Secret to a node plugin or a storage driver, `csi`, `flexVolume`, `cephfs`, `rbd`, `iscsi`, `azureFile`, `cinder`, `scaleIO` and `storageos`, are not on it; Ambit's MCP servers use no volume except the `emptyDir` of a temporary folder; the policy for Secrets limits the types more, but only when the `MCPServer` exists), and its pod template has to carry the label `toolhive: "true"` (the network policies of the MCP servers select it, so every pod of a server is covered), and its pods may carry only the label `app: <server>`, labels that start with `toolhive`, and the two annotations that ToolHive sets (`kubectl.kubernetes.io/restartedAt`, `toolhive.stacklok.dev/mcpserver-generation`); the policy checks the pod labels of the old object of a change or deletion as well. Each of the two Services has to select `app: <server>`, be of type `ClusterIP` or `NodePort`, and have no `externalIPs`; the proxy may not change a Service that another object owns, such as the proxy Service that the operator makes. The proxy of a server whose name ends in `-proxy` or `-headless` may not make Services (their names would be those of another server), so a server of the SSE or streamable HTTP transport with such a name does not start; a `stdio` server with such a name does, because ToolHive makes the two Services only for the SSE and streamable HTTP transports (a `stdio` server has only the proxy Service `mcp-<server>-proxy`, and `test/workload-accounts.sh` checks this on a real ToolHive). This is what ToolHive creates for every MCP server that Ambit starts. An `MCPServer` of your own that sets a `spec.serviceAccount` other than `<server>-sa`, or a pod template with other labels, annotations or a volume claim, does not start in Ambit's namespaces: run it in another namespace. |
| `ambit-mcpserver-secrets` (with `mcp.enabled`) | The StatefulSet of an MCP server may take a Secret key only when the `MCPServer` of the same name lists it in `spec.secrets` (an environment variable with `secretKeyRef`; `envFrom` with a Secret and `imagePullSecrets` are refused), and has only `emptyDir`, `configMap`, `downwardAPI` and `projected` volumes (a projected volume without a Secret source, and a projected service account token only without an `audience`: ToolHive sets none). The policy reads the `MCPServer` as its parameter, so it needs the `MCPServer` CRD that comes with ToolHive's CRDs (the dependency CRDs that `ambit install` and `ambit upgrade` apply; not the `ambit-crds` chart). While the CRD is missing, the API server refuses StatefulSet writes in Ambit's namespaces (other namespaces are not affected); after you apply the CRD again, the policy limits them again within about half a minute. A removed CRD can go unnoticed until the next restart of the API server. A proxy account whose `MCPServer` does not exist is limited only by the policy above. |
| `ambit-toolhive-workload-secrets` | A Deployment, StatefulSet, DaemonSet, ReplicaSet, Job, CronJob or Pod (and its ephemeral containers) that the ToolHive operator's account or the proxy account of an MCP server (`<server>-proxy-runner`) writes in Ambit's namespaces may not use a Secret that Ambit uses itself (the same list as `ambit-mcpserver-proxy-accounts`): not as an environment variable with `secretKeyRef`, with `envFrom`, as a Secret volume, as a projected Secret source, as the Secret of a volume for a node plugin (`csi`, `flexVolume`, `cephfs`, `rbd`, `iscsi`, `azureFile`, `cinder`, `scaleIO`, `storageos`) or as an image pull Secret; a ServiceAccount that they write may not list one in `imagePullSecrets` or `secrets`. The policy looks at what the operator writes, so it holds whichever ToolHive object asks for it (`MCPServer`, `MCPRemoteProxy`, `VirtualMCPServer`, `MCPRegistry`, `EmbeddingServer`) and whoever may write that object. Other Secrets stay possible, as does `spec.secrets` of an `MCPServer`. Ambit does not use its own Secrets this way. |
| `ambit-toolhive-secret-refs` | In Ambit's namespaces, for every requester, an `MCPServer` may not set a field that names a Secret or refers to another ToolHive object that can: `spec.sessionStorage.passwordRef`, `spec.sessionStorage.tls.caCertSecretRef`, `spec.resourceOverrides.proxyDeployment.imagePullSecrets`, `spec.oidcConfigRef`, `spec.externalAuthConfigRef`, `spec.authServerRef`, `spec.webhookConfigRef` and `spec.telemetryConfigRef`. An `MCPServer` takes Secret keys only through `spec.secrets` (limited by the two policies above). These ToolHive kinds may not be created, and an existing object of them may change its metadata but not its spec: `EmbeddingServer`, `MCPExternalAuthConfig`, `MCPOIDCConfig`, `MCPRegistry`, `MCPRemoteProxy`, `MCPServerEntry`, `MCPTelemetryConfig`, `MCPWebhookConfig` and `VirtualMCPServer`. An `MCPServer` that already has one of the fields may change its metadata, not its spec, until you remove the field. Ambit does not set these fields and does not use these kinds. The message names the field or the kind and says that Ambit does not use it. |
| `ambit-workload-creators` | Three kinds of account in Ambit's namespaces start workloads: the ToolHive operator, the proxy account of each MCP server (`<server>-proxy-runner`) and the agentgateway controller. Each may start only what its own job needs, on top of `ambit-component-accounts`. The ToolHive operator may start the proxy Deployment `<server>` as `<server>-proxy-runner` and the StatefulSet `<server>` as `<server>-sa` with 0 replicas. The proxy account may start only the StatefulSet `<server>` of its own namespace, as `<server>-sa`. The agentgateway controller may start only a Deployment or DaemonSet that runs as the account of its own name, which is the gateway's name; that name does not end in `-proxy-runner` or `-sa`. None of them may move an existing workload to another account, except that the proxy account may move its own StatefulSet to `<server>-sa`. The operator and the controller may change another workload only when its pod template and its replicas stay the same (a label or an owner reference). No other service account of Ambit's namespaces may start a workload as `<server>-proxy-runner`. The message names the account and what it may start. |

**If you run your own workloads in these namespaces:**

- A pod that needs more than `baseline` allows (a privileged container, `hostPath`) is refused when it is created. Run such workloads in another namespace. If you must keep them here, set the label yourself before you install (`kubectl label namespace ambit-system pod-security.kubernetes.io/enforce=privileged --overwrite`); then Ambit's namespace has no Pod Security limit. `ambit install` and `ambit upgrade` print the running pods that the level would refuse when they set it.
- An `MCPServer` that sets one of the fields of `ambit-toolhive-secret-refs`, and an object of the ToolHive kinds listed there, is refused in these namespaces, whoever creates it. Give an MCP server a Secret key through `spec.secrets`. A workload that ToolHive writes for an `MCPServer` of yours may not use one of Ambit's own Secrets (`ambit-toolhive-workload-secrets`): the operator's write is refused and the object shows the error. Use a Secret of your own.
- A tool that runs as a service account in the release namespace and creates an `MCPServer` with `podTemplateSpec`, or a workload that runs as one of the accounts above, is refused. Run the tool in another namespace, or create the object with your own Kubernetes account.
- An `MCPServer` of your own in these namespaces runs as the account `<server>-sa` that ToolHive makes for it, uses no PersistentVolumeClaim volume, adds no pod labels or annotations of its own (ToolHive's `toolhive: "true"` label is required), takes Secrets only through `spec.secrets` and mounts no Secret, CSI or NFS volume (`ambit-mcpserver-proxy-accounts`, `ambit-mcpserver-secrets`), and, for the SSE and streamable HTTP transports, its name does not end in `-proxy` or `-headless`. One that needs more runs in another namespace.
- The policies limit what the proxy account of an MCP server may write. They do not limit what it may read: ToolHive gives each proxy account read access to the pods of its namespace (get, list and watch; since 0.79 no pod logs and no ConfigMaps), so the proxies of MCP servers that share a namespace can read each other's pod specs, including the arguments and environment variables of the servers. Run MCP servers that must not see each other in separate namespaces (add each to the ToolHive operator's `allowedNamespaces`).
- Do not start your own workloads with the service account of an Ambit component. Give them an account of their own.
- A gateway of your own (a `Gateway`, with or without an `AgentgatewayParameters`) runs as the service account of the gateway's name: do not set another `serviceAccountName` in a patch of its Deployment, and do not give a gateway a name that ends in `-proxy-runner` or `-sa` (`ambit-workload-creators`). Only the ToolHive operator starts workloads as `<server>-proxy-runner`: your own tools in these namespaces use another account. An `MCPServer` runs as `<server>-sa`, so do not set `spec.serviceAccount` on it.
- Argo CD and Flux that run in another namespace and apply Ambit's chart or your own objects are not affected. The Argo CD files that `ambit init --gitops argocd` writes set the Pod Security level on the release namespace (`managedNamespaceMetadata` of the `ambit-crds` Application); change it there if you want another level. Argo CD renders the chart without access to the cluster, so it also sets the level of `connections.podSecurityLevel` (`baseline` by default) on the grants namespace again at each sync: set that value to the level you chose.
- The chart sets the Pod Security level only on the grants namespace, and only when it has none. When Helm can read the namespace, the label it has stays. When the chart is rendered without access to the cluster (Argo CD), it cannot read the label, so it writes `connections.podSecurityLevel` (`privileged`, `baseline` or `restricted`; default `baseline`) at each sync: set this value in the values of the Application to the level you chose, or each sync replaces it. The other namespaces in `agentgateway.rbac.gatewayNamespaces` are yours: set `pod-security.kubernetes.io/enforce` on them in the same way (the policy `ambit-workload-host-settings` already covers workloads of Ambit's accounts there).

**The controller reads the pods of the release namespace.** `ambit-controller` may `get`, `list` and `watch` pods there, to see that the pod or container of a `stdio` MCP server was replaced and to repair its proxy ([Server versions and restarts](mcp-protocol.md#server-versions-and-restarts)). It may not read their logs, run commands in them or delete them. It takes only ToolHive's pods into its memory and drops their specs. The right itself cannot be narrower than that: the account can read the spec of every pod of the namespace from the API server, including environment variables whose values are written into the spec (not the values of Secrets that a variable only names).

### Network of MCP servers

With `mcp.enabled`, ToolHive runs two kinds of pods for an image `Server`: a **proxy pod** (`app.kubernetes.io/name: mcpserver`; the Gateway calls it on port 8080) and the **server pod** that runs the image (`app: <name>`). Network policies limit both. Your cluster needs a network plugin that enforces NetworkPolicy.

| Pod | Admits | Policy |
|---|---|---|
| proxy pod of a server | the Gateway, `ambit-controller` and `ambit-console` on port 8080; the public Gateway on port 8080, for a server on the [front door](front-door.md) only | `ambit-mcp-servers` and `ambit-mcp-servers-front-door` (chart) |
| server pod of an image | the proxy pods of the same server, on its `mcpPort`, or 8080 without one (`streamable-http` and `sse` only) | `ambit-mcp-server-<name>` (`ambit-controller` makes one for each image `Server`; it removes it with the `Server`, and when the `Server` becomes a remote `Server` (it gets a `url`) or is refused) |
| any server pod, before its policy exists | no pod | `ambit-mcp-servers-backends` (chart) |

A proxy pod therefore reaches the server pod of its own server and no other proxy pod or server pod. A `stdio` server has no network path: ToolHive attaches to its process through the Kubernetes API. Network policies add up, so do not add a policy that admits all proxy pods to the server pods. An `MCPServer` of your own in the release namespace needs a policy of your own for its server pods (the one of `Server` objects covers only the servers that Ambit starts). `ambit-controller` creates and removes the policies `ambit-mcp-server-<name>` in the release namespace, so it needs the right to manage NetworkPolicies there (the chart's Role has it). It writes them first in each pass, before the steps that wait for the gateway, so [audit-only mode](guides/audit-only.md) and a change of access rules that is not yet active do not hold them back. When it removes an image `Server`'s `MCPServer` (the `Server` became a remote `Server`, or is refused), it removes the policy too. If an admission or policy engine of yours refuses the write of one policy, only that `Server` shows `ApplyFailed` (its condition names the policy and the reason) and its pods stay closed; the other `Server`s and the activation of access rules are not affected. The policies limit incoming connections only; connections from a server to the internet are not limited.

## Upgrade and uninstall

Read [Upgrading](upgrading.md) before each upgrade. One command updates the CLI and the cluster and keeps your settings
(`ambit update` is the same command):

```sh
ambit upgrade
```

It updates the CLI when a newer release exists (it asks first), then finds the releases (also ones you installed with Helm),
applies the dependency CRDs, upgrades `ambit-crds`, then `ambit`, waits and runs the production checklist. With
`ambit upgrade -f values.yaml` the files replace all values, which is right when `values.yaml` in your repository is the one
source of your settings. With Helm only, apply the new release's dependency CRDs and upgrade
the CRD chart first, then Ambit:

```sh
R=https://github.com/craftsman-apps/ambit/releases/download/v<new version>
curl -fsSLO $R/crds.yaml
kubectl apply --server-side --force-conflicts -f crds.yaml
helm upgrade ambit-crds oci://ghcr.io/craftsman-apps/charts/ambit-crds --version <new version> -n ambit-system
helm upgrade ambit oci://ghcr.io/craftsman-apps/charts/ambit --version <new version> -n ambit-system -f values.yaml --wait
```

With `-f values.yaml`, Helm applies your file on top of the new chart's defaults and drops the values you set before. To keep those too and put the file on top, add `--reset-then-reuse-values` (it keeps only what you set; `--reuse-values` also keeps the old chart's defaults, so some new image tags, such as ToolHive's, do not apply). See [Upgrading](upgrading.md#helm-which-flag-keeps-which-values).

If you use the check from [Protect the configuration repository](#protect-the-configuration-repository), raise the image tag in `.github/workflows/ambit-validate.yaml` to the new version too: an older `ambit validate` can refuse fields that the new version accepts.

To remove Ambit, run `ambit uninstall` (it asks you to type the context name), or `helm uninstall ambit -n ambit-system`, then `helm uninstall ambit-crds -n ambit-system`. The CRDs carry `helm.sh/resource-policy: keep`, so Helm leaves them, and your objects, in the cluster.

## Rotate Ambit's own Secrets

Rotate a key when you think someone else may have read it, and on a schedule of your own. The Secret `ambit-console-keys` has four keys. The console reads them when it starts, so a change takes effect with a restart of the console. Ambit has no command for this yet: you change the Secret yourself, in the order below. The steps for `ambit-console-keys` are tested in CI (`test/steprotate.sh` runs the commands of the block below).

| Key | What it protects | What people see after you rotate it |
|---|---|---|
| `session-key` | The sign-in cookie, the state of an app sign-in in progress, and the signature of the agent records. | Everyone is signed out and signs in again. App sign-ins in progress fail; people start them again. Agent records that carry a signature of the old key are no longer trusted: the console ignores them, and its hourly repair deletes them and the keys of those agents. People create their agents again. With OAuth sign-in, every platform connection ends at its next refresh; people connect the platform again. **Do not copy old records back**: a record is trusted only when the console wrote it with the current key. |
| `client-secret` | The secret of the console's client in the sign-in server (Dex). | Nothing, once the console has started again. Sign-in fails from the moment the Secret changes until the console has started again, because Dex still holds the old secret. |
| `grant-key` | The encryption of the app tokens that people stored when they connected an app (Connections). | Every stored app token can no longer be read. People connect their apps again (the page shows the app as not connected). If the key may have been read, also revoke the old app tokens at each provider: the provider's own page of authorised apps, or change the app's client secret at the provider and in the Connection's Secret, which stops the old refresh tokens from being used. |
| `scim-token` | The bearer token that your identity provider sends for SCIM offboarding. | Calls with the old token are refused with 401 until you put the new token into the identity provider. |

A rotation does not undo what was done with the old key. The keys of the old agents work until the hourly repair deletes them (at most one hour after the restart). If you think someone read the key, also check the Audit page and the API keys list (**Admin → Keys**) for keys, agents and changes that nobody made, and revoke them.

**To rotate all four with one stop of the console**, run these steps in this order. The console is not running between the second and the last step, so nobody can sign in during that time (about one minute). Save the block as a file and run it with `bash -euo pipefail rotate.sh`, so that it stops at the first error.

```sh title="Rotate the four keys of ambit-console-keys"
# The release namespace.
NS=ambit-system
# connections.grantsNamespace; the default is <release namespace>-grants.
GRANTS=$NS-grants

# 1. List the agents, so that you can check them and create them again afterwards.
kubectl -n $NS get configmaps -l ambitproject.dev/agent=true -o jsonpath='{range .items[*]}{.data.agent\.json}{"\n"}{end}'

# 2. Stop the console. (If Argo CD or Flux sets the replicas back, pause its sync of this Deployment first.)
kubectl -n $NS scale deploy/ambit-console --replicas=0
kubectl -n $NS wait pod -l app.kubernetes.io/name=ambit-console --for=delete --timeout=120s

# 3. Write the new values. session-key and grant-key are 32 random bytes; the other two are random text.
b64() { base64 | tr -d '\n'; }
kubectl -n $NS patch secret ambit-console-keys --type merge -p "{\"data\":{\"session-key\":\"$(openssl rand 32 | b64)\",\"grant-key\":\"$(openssl rand 32 | b64)\",\"client-secret\":\"$(openssl rand -hex 24 | tr -d '\n' | b64)\",\"scim-token\":\"$(openssl rand -hex 24 | tr -d '\n' | b64)\"}}"

# 4. Delete the console's client in Dex. Dex cannot change the secret of a client; the console makes the client again when it starts.
CLIENT=$(kubectl -n $NS get oauth2clients.dex.coreos.com -o jsonpath='{range .items[?(@.id=="ambit-console")]}{.metadata.name}{end}')
test -n "$CLIENT" && kubectl -n $NS delete oauth2clients.dex.coreos.com "$CLIENT"

# 5. Delete the stored app tokens. They are encrypted with the old grant-key and cannot be read any more.
kubectl -n $GRANTS delete secrets -l ambitproject.dev/connection

# 6. Start the console.
kubectl -n $NS scale deploy/ambit-console --replicas=1
kubectl -n $NS rollout status deploy/ambit-console --timeout=300s
```

If you are not sure that step 2 stopped the console, run `kubectl -n $NS rollout restart deploy/ambit-console` now: a console that kept running holds the old keys in memory.

Then:

1. Sign in to the console. Open **You → Agents**: the list is empty, or has only the agents that people made after the restart. Create again the agents from the list of step 1. The hourly repair may still be about to delete the old records; wait for it or create the new agents under other names.
2. Read the new SCIM token, and put it into the identity provider's SCIM settings:

   ```sh
   kubectl -n $NS get secret ambit-console-keys -o jsonpath='{.data.scim-token}' | base64 -d
   ```

3. Tell people to connect their apps again (**You → Connections**).

**To rotate one key**, do step 2, then step 3 with only that key in the patch, then the extra step of the key, then step 6. The extra step of `session-key` is step 1 (before step 2); of `client-secret` it is step 4; of `grant-key` it is step 5; `scim-token` has none. Do not leave out step 4 for `client-secret` or step 5 for `grant-key`: sign-in fails without the first, and the page of connections answers with an error without the second.

### The other Secrets that Ambit uses

These are the Secrets that a `Server` may not take values from ([Presets](presets.md#run-a-server-from-an-image)). Ambit has no tested steps for them: the lines say what makes each one and where its value comes from, so that you change it at its source.

| Secret | What to do |
|---|---|
| `ambit-initial-admin` | The hash of the password of the bootstrap admin (keys `email` and `hash`; never the plain password). To change the password, run `ambit admin reset-password`: it writes a new hash, and the console puts it into Dex within about 10 seconds and ends the open console sessions of the bootstrap admin. The change is recorded in the History of **Admin → Keys** as "Bootstrap admin password changed". Do not put a plain password into the key `hash`: the console does not apply a value that is not a bcrypt hash, or a hash of a bcrypt cost outside 10 to 16 (the range that Dex accepts; `htpasswd -nbB` makes cost 5, so add `-C 12`). The console logs the reason once and starts anyway, but it removes the password from Dex: nobody signs in with the bootstrap admin until the value is fixed or `ambit admin reset-password` makes a new one. The same holds if the Secret has no key `hash`, or if you delete the Secret: within about 10 seconds the old password stops working. The Secret carries the annotation `ambitproject.dev/dex-synced`, the bcrypt salt of the hash that the console applied (the CLI reads it to know that the password works); do not edit it. |
| `ambit-clickhouse` | The password of the audit store's user `ambit`, made once by the console and read by ClickHouse and the console. (The collector has its own user and Secret, below.) A new value needs the same change in the ClickHouse user. With your own ClickHouse (`evidence.clickhouse.external`), change it at its source and in the Secret that your values name. |
| `ambit-valkey` | The password of the bundled Valkey, made once by the console (`password`, and `users.acl`, the ACL file that holds its SHA-256 hash) and read by the Valkey pod, the ratelimit service, `ambit-auth` and the console. To change it, delete the Secret and restart the console (it makes a new one), then restart `ambit-valkey` (a StatefulSet), `ambit-ratelimit` and `ambit-auth`. Do not edit `users.acl` by hand. With your own Valkey (`limits.valkey.external`), change it at its source and in the Secret that your values name. |
| `ambit-otel-collector-token` | The token that the collector's receiver asks for from every sender, made once by the console (key `token`). To change it, delete the Secret and restart the console; records sent while the senders and the collector have different tokens (up to about a minute) are refused. See [Audit](audit.md#who-can-write-records-and-with-which-clickhouse-user). |
| `ambit-otel-collector-clickhouse` | The password of the ClickHouse user `ambit_collector` (key `password`, made once by the console) and the key `ready`, which the console writes after the user exists: the collector starts only then. To change the password, delete the Secret, restart the console (it makes a new password, sets it in ClickHouse and writes `ready`), then restart the collector. Records wait in the collector's queue meanwhile or are refused by ClickHouse, so do it when traffic is low. |
| `ambit-router-credentials` | The controller copies the key of each classifier `Model` into it. Change the key at the provider and in the Secret of the `Model`; the copy follows. |
| `ambit-dex-config` | Made from your values by the chart. Change the values (the connector secrets) at the identity provider and in your values, then run `helm upgrade`. |
| `kgateway-xds-cert` | The certificate of the agentgateway control plane. It renews itself (24 hours of life), and the controller asks for a renewal when it did not happen. Nothing to do. |
| `ambit-session-key`, `ambit-public-session-key` | The MCP session keys of the gateways, made by the gateway controller. They are not login keys. |
| `ambit-capture-*` | Content capture: the certificates, the keys of the windows and the receiver's database password. The console made them at its first start. |
| `ambit-conn-*` | The client secret of an app (`Connection`). Change it at the app's provider and in the Secret; stored app tokens may then need people to connect the app again. |
| `ambit-llm-*` | The key of a model provider. Change it at the provider, then put the new key into the Secret. |
| `ambit-key-*`, `ambit-sso-*` | Personal and agent keys, and the client secrets of sign-in connectors. Revoke a key in the console and make a new one. Change a connector secret at the identity provider and in the Secret. |
| `sh.helm.release.v1.*` | Helm's own records of a release. They hold your values: rotate the secrets that your values contain, not these records. |
| The names that your values give (certificates, database passwords, the OAuth Secrets, the GitOps key, the notification address) | Change the value at its source (the certificate authority, the database, GitHub, and so on), update the Secret, and restart the Deployment that reads it. |

## Audit-only mode: start before the rules are complete

Ambit refuses everything that no access rule grants. To install first and write the rules afterwards, set `access.mode: audit`. Every signed-in request to a model or an MCP tool then goes through, and each record in the audit store says whether the access rules in force at that moment would have refused it. Every tool is listed to every signed-in person. Sign-in, offboarding, budgets, argument limits and tool approval stay enforced.

```yaml
access:
  mode: audit   # enforce (the default) or audit. audit needs evidence.enabled: true
  # activationTimeout: 120s   # how long the controller waits for agentgateway to apply each step of a change
  # activationSettle: 3s      # the wait after agentgateway reports a step as applied, for the push to every proxy
```

Helm refuses `audit` when `evidence.enabled` is `false`. Only a change of this value (by `helm upgrade` or in Git) switches the mode. See [Turn Ambit on without blocking anyone](guides/audit-only.md).

## Production checklist

[`ambit check --production`](cli.md#ambit-check) tests most of these points against your cluster.

- `gateway.replicas` is 2 or more. With two replicas the chart also adds a PodDisruptionBudget. A rolling update starts one extra pod first, so the nodes need room for one more.
- `bootstrapAdmin.enabled` is `false` after company sign-in works.
- `console.url` and all hosts use HTTPS, and `gateway.tls` is set.
- `evidence.enabled` is `true` (the default since 0.9.0), with a `retention` that fits your rules and a ClickHouse volume that fits the retention ([sizing table](#clickhouse-disk-size); `ambit check` H9 warns). Check that audit records reach ClickHouse. **With `false`, no request is recorded durably, refused requests included**: there is no Audit page, no usage history and no evidence export, and only pod logs remain (lost when a pod restarts). `ambit check` warns about it (H6), and `ambit check --production` fails (P4).
- `limits.enabled` is `true`, and you decided `limits.failureMode`: `FailOpen` (the default) lets requests pass uncounted when the budget store is down; `FailClosed` refuses them.
- Budget counters survive a restart: the chart's Valkey keeps them on a volume (`limits.valkey.persistence.enabled`, on by default), and an external Valkey keeps them when it has persistence.
- `protection.enabled` is `true` if you use MCP servers, for tool pinning and masking of personal data.
- ToolHive's update check and anonymous usage metrics are off by default in 0.10.0: the chart sets `TOOLHIVE_SKIP_UPDATE_CHECK: "true"` and `TOOLHIVE_USAGE_METRICS_ENABLED: "false"` in `toolhive-operator.operator.env`. In 0.9.0 a normal cluster sent update checks to ToolHive's update service and anonymous usage metrics every 15 minutes: tool-call counts split by client name, a timestamp, two random IDs (one per process, one per installation), the ToolHive version and platform, and a fixed server profile (transport, server kind, registry source, the name of the entry in ToolHive's own catalog or `custom`, runtime, auth mode, authorization on or off, and vMCP backend and tool counts and features). The update check, every 30 minutes, sends the installation ID, the version and the platform. The same two entries switched both off there. To switch them on again, set both entries to `"false"` and `"true"` in your own `toolhive-operator.operator.env`. Helm replaces a list as a whole: if you set `toolhive-operator.operator.env` for any reason, include both entries, or both are on again. `helm upgrade --reuse-values` does not add them. A rollback to 0.9.0 switches both on again, unless your own values set the two entries.
- Turn on `alerts.enabled` if you run the Prometheus Operator. See [Alerts](alerts.md).
- Turn on `notifications.enabled` to get a message in a team channel when something waits for an admin. Keep the channel outside the control of the console admins. See [Notifications](notifications.md).
- Ambit refuses service-account token Secrets (`kubernetes.io/service-account-token`) that a service account creates or changes in its namespaces (two Kubernetes cleanup controllers in kube-system may still change one; the release namespace, the grants namespace, the namespaces in `agentgateway.rbac.gatewayNamespaces` and the ToolHive operator's `allowedNamespaces`), with the admission policy `ambit-sa-token-secrets`. A person with their own Kubernetes access can still create one. The agentgateway controller writes only in the namespaces of `agentgateway.rbac.gatewayNamespaces` (the release namespace by default), and the ToolHive operator only in its `allowedNamespaces`: the chart refuses `toolhive-operator.operator.rbac.scope: cluster` and an empty `gatewayNamespaces` (unless `agentgateway.rbac.allowAllGatewayNamespaces` is true), and `ambit check` (P14) warns about both. The agentgateway controller's ClusterRole reads namespaces, pods, services, ConfigMaps and Secrets (get, list, watch) in every namespace, plus nodes, endpoint slices, CRDs and the Gateway API resources, to resolve backend Services, TLS certificates and policy references; the upstream chart has no setting that limits these reads to named namespaces (`rbac.gatewayNamespaces` limits only the namespaced writes; `rbac.create: false` removes the controller's permissions and the controller stops working). A cluster that must not allow this cluster-wide read access should give Ambit its own cluster. With `-n <namespace>`, `ambit init`, `ambit install` and `ambit upgrade` set both lists to that namespace when your values do not set them.
- The release namespace has a Pod Security level (`kubectl get namespace ambit-system --show-labels` shows `pod-security.kubernetes.io/enforce`), and no workload of yours runs there as the service account of an Ambit component ([Pod Security and service accounts](#pod-security-and-service-accounts)).
- The console runs as one replica (`console.replicas` must be 1). It is briefly unavailable during an upgrade. LLM and MCP requests keep working.
- Provider credentials are in Secrets. `Model` objects hold only the Secret name, so they are safe in Git.
- `access.mode` is `enforce`. `ambit check --production` (P11) warns while audit-only mode is on, with the number of days, and with `--deep` it fails when the audit records do not reach the store.
