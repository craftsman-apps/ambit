---
title: "Upgrading: update the ambit CLI and the Ambit install"
sidebar_label: Upgrading
description: How to upgrade the ambit CLI and the Ambit charts in your cluster with ambit upgrade, what each part changes, and where the notes of each release are.
---

# Upgrading

For what each release changes, read the [release notes](https://ambitproject.dev/releases). Before an upgrade, `ambit status` shows the installed versions, the settings and the workloads (add `--local` for a cluster that `ambit local up` made); after it, run it again.

## The CLI and the install are two parts

Ambit has two parts. The **CLI** is the `ambit` command on your computer. The **install** is the charts in the cluster (console, controller, gateway). The console changes only when the install is upgraded: updating the CLI alone (for example with `brew upgrade`) does not change the console.

| You want to update | Run |
|---|---|
| everything (CLI, then the cluster) | `ambit upgrade`, or `ambit upgrade --local` for a cluster that `ambit local up` made |
| the CLI only | the package manager: `brew upgrade craftsman-apps/tap/ambit`, `npm install -g @craftsman-apps/ambit@latest`, `scoop update ambit`, or `winget upgrade CraftsmanApps.Ambit` |
| the cluster only | `ambit upgrade --skip-cli` (add `--local` for a local install) |

**From 0.6.x:** the one-step upgrade exists only in the 0.7.0 CLI and later. A 0.6.x CLI answers `unknown command "update"`, or `ambit upgrade needs -f values.yaml, or --reuse-values`. Update the CLI first with your package manager (the list above; if you installed it with the install script or `go install`, install the newer version the same way), then run `ambit upgrade --local` or `ambit upgrade`.

## Update in one step

```sh
ambit upgrade
```

`ambit update` is the same command. It looks for a newer release, updates this CLI with the package manager that installed
it (Homebrew, npm, Scoop or winget; for a downloaded file or `npx` it prints the exact command and stops), asks first, and
lets the new CLI upgrade the cluster. The cluster step does the upgrade in the right order (the dependency CRDs,
`ambit-crds`, `ambit`), **keeps the Helm values that you set** (the question lists their names), and lists the sections
below that apply to your upgrade. It writes ordinary Helm releases, so `ambit upgrade` and `helm upgrade` are
interchangeable, and `helm rollback` works on both. `ambit upgrade --dry-run` shows what would change and changes nothing.
A release left in `pending-install` or `pending-upgrade` (a laptop that stopped in the middle of an upgrade) is refused,
because someone else may still be working on it; see [ambit upgrade](cli.md#ambit-upgrade) for `--recover-pending`. Only on a
cluster that `ambit local up` made (`--local`) is such a release recovered without a flag.

After `ambit upgrade` (or `ambit update`), run `ambit connect <tool> --url <llm address>` again, without `--model` and with the other flags you used before (for example `--mcp-url`: a connect without it takes the MCP entry out), to refresh the model list of a coding tool that does not read it from the gateway (opencode, Kilo Code, pi): it writes the models that your key may use now. See [Which models a tool shows](guides/coding-tools.md#which-models-a-tool-shows).

### Rolling back an install made with Helm 4

A release installed with Helm 4 uses server-side apply (field manager `helm`). `ambit upgrade` applies the charts client-side (like Helm 3, field manager `ambit`), so the fields that the upgrade changes are owned by `ambit`. A plain `helm rollback ambit <revision> -n <namespace>` on Helm 4 then stops with field conflicts on those fields (for example the images of the Deployments and the ClickHouse memory limit) and leaves a mix of the two versions: some objects are back on the previous release and some still run the new one. `--force-conflicts` takes over the fields that changed, but it does not remove the fields that the new chart added and only the upgrade wrote (in 0.9.0, for example, the `dex-api` container of the Dex pod and the console's token volume and environment variable): the previous console and Dex then do not start. To roll back such an install, roll back client-side, so that Helm computes the three-way merge from the installed release's manifest to the previous release's manifest and removes those fields too:

```sh
helm rollback ambit <revision> -n <namespace> --wait --server-side=false
helm rollback ambit-crds <revision> -n <namespace> --wait --server-side=false
```

An install whose release was written client-side (Helm 3, or `ambit install`) rolls back without the flag. The rollback can stop with `invalid ownership metadata` on the handled resource `ambit-access-log` (the controller-written policy); then follow the controller steps and retry the plain rollback (see below). This is different from [Rolling back to an earlier chart](#rolling-back-to-an-earlier-chart): there the object is the access-log policy that `ambit-controller` writes and does not belong to the release, so its steps come before `helm rollback` and the rollback itself must not be forced over the controller's fields; after the steps, retry the plain `helm rollback` (on Helm 3 and on Helm 4).

Which values stay:

| You run | The values |
|---|---|
| `ambit upgrade` (or `--reuse-values`) | the values stored in the release stay |
| `ambit upgrade -f values.yaml` | the files **replace** all values (a value that is not in them goes back to the default). Use this when a file in your repository is the one source of your values (GitOps). |
| `ambit upgrade --reuse-values -f change.yaml` | the stored values stay, and the file changes what it names |

### Helm: which flag keeps which values

`helm upgrade` with neither flag keeps the values you set before only when the command has no `-f` and no `--set`. With `-f` or `--set` it drops them and uses the new chart's defaults plus that `-f` and `--set`. To keep your own settings, use `--reset-then-reuse-values` (Helm 3.14 or later), not `--reuse-values`. What each flag keeps:

| Flag | What it keeps | What it does not apply |
|---|---|---|
| `--reset-then-reuse-values` (what `ambit upgrade` without `-f` does) | only the values you set (`helm get values ambit`), on top of the new chart's defaults; `-f` and `--set` of this run go on top of both | nothing: every default of the new chart that you did not set applies |
| `--reuse-values` | all values of the old release, **the old chart's defaults included** (`helm get values ambit --all`) | a new default for a value that the old chart also had. A key that neither the old chart nor its subcharts had gets the new chart's default |

Checked on 2026-12-16 with `helm template` (Helm 4.3.0): the chart of v0.8.2 with a values file, then the 0.9.0 chart with the old release's computed values (what `--reuse-values` passes) and with the values file alone (what `--reset-then-reuse-values` passes). No cluster was used, so the cluster-side merge was not run; it uses the same rule.

| Image | `--reuse-values` | `--reset-then-reuse-values` |
|---|---|---|
| ToolHive operator, proxy runner and vmcp (the `toolhive-operator` subchart) | stay at 0.79.1 | 0.80.0 |
| Dex (`dex.image.tag` in Ambit's `values.yaml`) | the tag of the old release (`v2.45.1` in v0.8.2; 0.9.0 has `v2.46.1-distroless`) | the new chart's tag |
| Ambit console (`console.image.tag` is empty, the chart's version is used) | the new chart's version | the new chart's version |
| agentgateway controller (subchart) | the same, v1.8.1 in both charts: no difference in this upgrade | the same |

The same holds for every other value that the old chart set and the new chart changed: for example `evidence.enabled` (a value that the old chart set to `false`), ClickHouse and collector images and limits, and the agentgateway namespaces. If you must use `--reuse-values`, add `--set` for each value that you want to move.

### A pinned console image

If your values set `console.image.tag` to a version other than the one you upgrade to, `ambit upgrade` names the tag and the new version before it asks `Upgrade? [y/N]`. Set `console.image.tag` to the new version in your values file and pass it with `-f` (with `--reuse-values` to keep the other stored values), or with Helm: `--reset-then-reuse-values --set console.image.tag=<version>`. With `--yes` or no terminal it prints the warning and goes on. With `<new tag>@<old digest>` the digest decides which image runs.

After the upgrade, `ambit upgrade` reads the containers of the Ambit Deployments and ends with a warning instead of a success when they do not run the new image, or when the images were not checked (the stored values could not be read, the Deployments could not be listed, or no container runs the console image repository). A mirror with the right tag, an image named by digest and a tag followed by a digest give no warning.

## What you see while an upgrade runs

Measured on a kind cluster for the move of ToolHive from 0.79.1 to 0.80.0 with `helm upgrade --wait`, in three upgrades. In each, one model call, one MCP `initialize` and one MCP `tools/call` ran every second through the upgrade, the test steps and the rollback (1,926 calls in all). In one of them, 8 more `initialize` requests ran every second (2,146). Other moves are described in their own sections below.

- **Model calls.** In the three measured upgrades, all 642 model calls answered HTTP 200.
- **The restart of the MCP proxies starts about 20 s after Helm has returned.** Helm returned 13 to 14 s after the start, when ToolHive's operator was running. The operator then restarted the proxy of every image MCP server, 18 to 20 s after that. The proxies restart together, and each took 6 to 12 s. A rollback does the same. A script that checks the MCP servers right after the upgrade must wait for it: it is over when `kubectl -n ambit-system get pods` shows each server's pod `Running` with no `Terminating` pod of any server, and each `deploy/<server>` runs the new runner image (`kubectl -n ambit-system get deploy <server> -o jsonpath='{.spec.template.spec.containers[0].image}'`).
- **Which MCP calls fail during that restart.** An MCP session that was open before it ends: a `tools/call` in it answers HTTP 404 `Session not found` (once in the three upgrades, for a session that began a second before the restart); the client starts a new session. A request that reaches the gateway at the moment an old proxy has closed its port and the gateway still has its address answers HTTP 500 with the JSON-RPC error `-32603` `failed to send message` (the gateway's record says `Connect: Connection refused`; the request did not reach the server). In the 8-per-second run, 1 request failed in the restart of the upgrade and 3 within 2 s in the restart of the rollback; at 1 per second none failed. Ambit does not repeat a call for you: the client opens a new session and repeats the call when repeating it is safe. The 500 never ran a tool.
- **Other 404s.** Removing an MCP server (step 4b of the test steps does it) ends the sessions that began before: the gateway answers 404 `session not found` to them (5 calls in the three runs; its log says `persisted target count 3 did not match initialized upstreams 2`).
- **Audit records can arrive late, and none was lost.** The gateway sends a record to the collector, which writes it to ClickHouse in batches. Each of the 1,926 calls has its record, the 404 answers included, and so have the four 500 answers. The latest record was visible 5.9 s after its call (ClickHouse was read every 3 s, until 5 minutes after the last call). The Audit page and a query of `otel.otel_logs` can miss the newest seconds. A script that waits for a record should wait up to 2 minutes, as the test scripts do.

## A local install: upgrade, and change one setting

A cluster that `ambit local up` made is upgraded with `--local` (whatever your current kubectl context is):

```sh
ambit status --local        # what runs now, and which version
ambit upgrade --local       # the CLI first, then the cluster; your settings stay
```

It upgrades both charts, usually in under a minute, and keeps your servers, access rules, agents and audit records.
**Do not use `ambit local up` for this.** It creates and repairs the cluster, and it applies its quick-start values every
time, so a value that you changed later (for example `protection.enabled`) is reset.

To change one setting on a local install, put it in a small file and layer it over the stored values. This example turns
on the guard, which masks card numbers, emails and national IDs in tool results (the quick-start install has it off, so
the masking that [Concepts](concepts.md#masking) describes does not happen until you do):

```sh
cat > guard.yaml <<'EOF'
protection:
  enabled: true
EOF
ambit upgrade --local --reuse-values -f guard.yaml
```

Without `--reuse-values`, `-f` replaces all values: your other settings would go back to the defaults of the chart. After
the upgrade, `ambit status --local` shows `guard: on`, and the pod `ambit-guard` runs. To turn it off again, put
`enabled: false` in the file. The same recipe works for any value in the chart's `values.yaml`. For the public front door
on a local cluster, see [On a local cluster](front-door.md#on-a-local-cluster).

## To 0.11.0: what to do, in order (0.11.0)

This is the short list for an upgrade from 0.10.0 to 0.11.0. Each point names the section below that has the details. `ambit upgrade` prints the sections that apply to your install.

**Before the upgrade**

1. **Change scripts that approve or deny server requests** through the console API: they must send the request's `uid` ([request UID](#to-the-release-where-approve-and-deny-need-the-request-uid-0110)).
2. **Choose a time with little traffic.** Open MCP sessions end, because the proxy of every image MCP server restarts. The bundled ClickHouse restarts once too ([ToolHive 0.82.0](#to-the-release-with-toolhive-0820-and-the-toolhive-registry-api-v1100-0110), [ClickHouse](#to-the-release-with-clickhouse-263843-0110)).
3. **If your own client signs in through Ambit's Dex,** check the methods and parameters that it sends ([sign-in requests](#to-the-release-where-the-gateway-passes-to-dex-only-what-the-sign-in-uses-0110)).
4. **If you forward ToolHive's own audit records** to your monitoring, update your rules. **If an image MCP server uses `transport: streamable-http` or `sse`,** read what ToolHive's proxy now answers 502 to ([ToolHive 0.82.0](#to-the-release-with-toolhive-0820-and-the-toolhive-registry-api-v1100-0110)).
5. **If you set `console.image.tag` yourself,** set it to 0.11.0 in the same upgrade ([a pinned console image](#a-pinned-console-image)).

**The upgrade**

6. Run `ambit upgrade` (or `ambit upgrade --local`). It applies the dependency CRDs first (ToolHive CRDs 0.82.0), then `ambit-crds`, then `ambit`. With Helm only, do the same steps in the same order, and use `helm upgrade --reset-then-reuse-values`, not `--reuse-values` ([which flag keeps which values](#helm-which-flag-keeps-which-values)).
7. If you use the `ambit validate` workflow, raise its image tag to `0.11.0`.

**After the upgrade**

8. Load open console tabs again, or their Approve and Deny are refused.
9. Check that no `MCPServer` is `Failed` (`kubectl get mcpservers -A`), that the pods are ready, and that `ambit status` and `ambit check` show no new failure.
10. Ambit now restarts the proxy of a `stdio` MCP server by itself when the server's pod was replaced and it no longer answers. Some cases still need the restart command ([Server versions and restarts](mcp-gateway.md#server-versions-and-restarts)). The controller gets one new right for this: it reads pods in Ambit's namespace ([Pod Security and service accounts](install.md#pod-security-and-service-accounts)).

**Rolling back.** `helm rollback` to 0.10.0 works and restarts ClickHouse and the pods of ToolHive. The ToolHive CRDs stay at 0.82.0, which ToolHive 0.81.0 runs with. Roll back an install made with Helm 4 with `--server-side=false` ([Rolling back an install made with Helm 4](#rolling-back-an-install-made-with-helm-4)).

## To the release where approve and deny need the request UID (0.11.0)

- **`POST /api/server-requests/{name}/approve` and `POST /api/server-requests/{name}/deny` need `uid` in the body.** Read the request first and send the `uid` that `GET /api/server-requests` gives for it, after you read it. A request without `uid` gets 400. A request whose `uid` is not the one of the request that now has this name gets 409. In both cases nothing is decided. A script that approves or denies must send `uid`.
- **Load open console tabs again** after the upgrade. A page from before the upgrade does not send `uid`, so its Approve and Deny are refused.
- **A model base URL with a user name or password** (`https://name:secret@host/v1`) is now refused when a model is added in the console. A Model from kubectl or Git is not refused. The page of a Model with such an address, also in `additionalEndpoints`, says what to change, and the Model keeps working. The command below prints the namespace and the name of each such Model, not the address:

```sh
kubectl get models.ambitproject.dev -A -o jsonpath='{range .items[*]}{.metadata.namespace}{"/"}{.metadata.name}{" "}{.spec.baseURL}{" "}{.spec.additionalEndpoints[*].baseURL}{"\n"}{end}' | grep -E '://[^/?# ]*@' | cut -d' ' -f1
```

  Change the address of each one to an address without them, and replace the password at the provider, because it was stored in the cluster (and in Git with GitOps).

## To the release where the Gateway passes to Dex only what the sign-in uses (0.11.0)

- **The Gateway passes to Dex only the methods and parameters that Ambit's sign-in uses.** Nothing to do for the console, the CLI and the sign-in through your identity provider: the local account and every configured connector sign in as before. If your own client signs in through Ambit's Dex and sends a method or a parameter that Ambit's sign-in does not use, an address longer than the limit (2048 bytes on `/dex/auth` and the other Dex paths, 8192 bytes on `/dex/callback`), or a password-form body longer than 8192 bytes, the Gateway refuses the request before it reaches Dex: `403` for a parameter name that is not in the list, a name that cannot be decoded, the address length, a password-form body over 8192 bytes, or a POST under `/dex/auth` that is not the password form path; `404` for a method or path that is not passed to Dex. To see a refusal, look at the answer: it is the Gateway's own `403` or `404`, and the Gateway pod log (`kubectl -n <namespace> logs -l gateway.networking.k8s.io/gateway-name=ambit`) has the line for the request with that status; Dex's log (`kubectl -n <namespace> logs deploy/ambit-dex`) has no entry for it. The methods, paths and parameter names are in [What of Dex is reachable](install.md#what-of-dex-is-reachable).

## To the release with ClickHouse 26.3.84.3 (0.11.0)

**What you do:** nothing, and no value you set changes. The bundled ClickHouse moves from 26.3.83.10 to 26.3.84.3, a newer patch on the same 26.3 LTS line, pinned by its digest.

- Only an install that runs the bundled ClickHouse (`evidence.enabled: true`, the default from 0.9.0, and no `evidence.clickhouse.external`) is affected. With your own ClickHouse (`evidence.clickhouse.external.host`), nothing changes.
- The bundled ClickHouse pod restarts once. Audit records that are sent while ClickHouse is away wait in the collector and are written after it is back. They are lost only when a collector stops in that time, or up to about 45 seconds after; Audit then shows the time in which records can be missing ([Audit](audit.md)). The ClickHouse volume and its tables stay as they are: no schema change and no data migration.
- With Helm, use `helm upgrade --reset-then-reuse-values` (`ambit upgrade` does): `--reuse-values` keeps the image tag of the old release, so ClickHouse would stay on 26.3.83.10. If you copy images to your own registry, copy the new digest from `charts/ambit/values.yaml`.
- **Rollback.** `helm rollback` to 0.10.0 works and restarts ClickHouse with the 26.3.83.10 image; the data volume and schema are compatible in both directions.

## To the release with ToolHive 0.82.0 and the ToolHive registry API v1.10.0 (0.11.0)

**What you do:** nothing; no value you set changes. The image pins, the ToolHive chart dependency and the dependency CRDs move. If you apply the dependency CRDs yourself, apply the ToolHive CRDs 0.82.0 first; `ambit upgrade` applies them in order. The CRDs add only the optional `displayName` field to `VirtualMCPServer` and `MCPExternalAuthConfig`, so stored objects stay valid.

**What you notice.** The proxy of every image MCP server restarts once, about 20 s after `helm upgrade` returns, and an open MCP session ends: one call can fail with HTTP 500 while the restart runs (see [What you see while an upgrade runs](#what-you-see-while-an-upgrade-runs)). ToolHive's proxy now answers 502 when an image server with `transport: streamable-http` or `sse` answers a notification with an event stream (with `sse`: any POST); the tools of such a server can be missing until the server is corrected.

| Part | Version |
|---|---|
| ToolHive (operator, proxy runner and vMCP images, chart dependency, CRDs) | 0.82.0, from 0.81.0 |
| ToolHive registry API image | v1.10.0, from v1.9.0 |
| Unchanged | Kubernetes libraries v0.37.4, agentgateway v1.8.1 |

- **ToolHive's own audit log changed.** If you forward ToolHive's auth server or proxy audit records to your own SIEM, update your rules. Denial of an unknown MCP method now records `denial_reason: unsupported_method` (was `policy_denied`). A rate-limited `/oauth/authorize` request records outcome `denied` and reason `rate_limited` (was `error` and `temporarily_unavailable`). The auth server adds anonymous success events for open endpoints with `metadata.extra.open_endpoint: true`. Repeated `auth_server.upstream_token.refresh` failures are limited to one per minute for each token and reason; skipped repeats are in `metadata.extra.suppressed_repeats`. Ambit's Audit page and `calls.csv` are not affected: they record the gateway access log, not ToolHive's audit stream.
- **Large numbers in tool arguments.** ToolHive's stdio proxy rounds whole numbers above 2^53 in tool arguments (fixed on ToolHive's main branch after 0.82.0). Send such IDs as text until the next ToolHive release.
- **Stdio servers (issue 1265).** ToolHive 0.82.0 still answers later `initialize` requests from the proxy's cache after the stdio server's pod or container was replaced, so the repair is still needed. Ambit does it by itself now: when the read of the server's tools fails after its pod or container was replaced, the controller restarts the server's proxy ([Server versions and restarts](mcp-gateway.md#server-versions-and-restarts)). The command `kubectl -n <namespace> rollout restart deployment/<server name>` is needed only in the cases that section lists.
- **Rollback.** `helm rollback` to 0.10.0 works and restarts the pods that run again. Helm rollback does not change CRDs; the ToolHive 0.81.0 operator runs with the 0.82.0 CRDs. With Helm, use `helm upgrade --reset-then-reuse-values` (`ambit upgrade` does): `--reuse-values` keeps the image tags of the old release, so the ToolHive and registry API images stay on the old versions. If you copy images to your own registry, copy the new digests from `charts/ambit/values.yaml`.

## To 0.10.0: what to do, in order (0.10.0)

This is the short list for an upgrade from 0.9.0 to 0.10.0. Each point names the section below that has the details. `ambit upgrade` prints the sections that apply to your install.

**Before the upgrade**

1. **With Budgets and the bundled Valkey** (`limits.enabled: true`), have a default StorageClass for a volume of 1Gi, or set `limits.valkey.persistence.enabled: false`; `ambit check --pre -f values.yaml` looks for it ([the counter volume](#to-the-release-where-the-bundled-valkey-keeps-its-counters-on-a-volume-0100)). The budget counts of the current minute and day start again, once. Model calls of people with a Budget can wait 10 to 20 seconds while the store moves; two commands in the same section, run before the upgrade, avoid this.
2. **Choose a time with little traffic.** Open MCP sessions end, because the proxy of every image MCP server restarts. The bundled Valkey, ClickHouse and the audit collector restart too, and sign-ins in progress start again ([ToolHive 0.81.0](#to-the-release-with-toolhive-0810-valkey-922-alpine-and-the-updated-go-and-web-libraries-0100)).
3. **Look at your clients and scripts.** A client that is set to only a newer MCP version stops working ([one MCP version](#to-the-release-where-the-gateway-speaks-one-mcp-version-0100)). A script changes if it looks for the text "unknown resource" after a tool call ([refused tool](#to-the-release-where-a-refused-tool-has-a-clear-text-0100)) or for the old text of a Budget refusal ([spending limits](#to-the-release-with-cache-prices-in-spending-limits-0100)), reads the console API as a person who is not an admin ([catalogue](#to-the-release-where-normal-users-see-a-catalogue-without-private-fields-0100)), or reads the admin password from its Secret ([admin password](#to-the-release-that-keeps-only-a-hash-of-the-first-admin-password-0100)).
4. **Look for server addresses that contain a user name or password,** with the command in [catalogue](#to-the-release-where-normal-users-see-a-catalogue-without-private-fields-0100).
5. **If you use your own ClickHouse,** give the console's user the right that [deduplicated audit records](#to-the-release-with-deduplicated-audit-records-0100) names. **If you use your own Valkey,** allow `PING` ([spending limits](#to-the-release-with-cache-prices-in-spending-limits-0100)).
6. **If you set `console.image.tag` yourself,** set it to 0.10.0 in the same upgrade.

**The upgrade**

7. Run `ambit upgrade` (or `ambit upgrade --local`). It applies the dependency CRDs first (ToolHive CRDs 0.81.0), then `ambit-crds` (new optional fields of `Budget`, `Model` and `Server`), then `ambit`. With Helm only, do the same steps in the same order, and use `helm upgrade --reset-then-reuse-values`, not `--reuse-values` ([which flag keeps which values](#helm-which-flag-keeps-which-values)).
8. If you use the `ambit validate` workflow, raise its image tag to `0.10.0`.

**After the upgrade**

9. **Restart the gateway pods once,** so that no open event stream stays: `kubectl -n ambit-system rollout restart deploy -l 'gateway.networking.k8s.io/gateway-name in (ambit,ambit-public)'`.
10. Check that no `MCPServer` is `Failed` (`kubectl get mcpservers -A`), that the pods are ready, and that `ambit status` and `ambit check` show no new failure. A server can restart once more, and a tool can show as changed and need an approval ([MCP 2025-11-25](#to-the-release-that-asks-servers-in-mcp-2025-11-25-0100), [newest tool list](#to-the-release-where-the-guard-uses-the-newest-tool-list-0100)).
11. If other people could read the Secret `ambit-initial-admin` before, run `ambit admin reset-password` ([admin password](#to-the-release-that-keeps-only-a-hash-of-the-first-admin-password-0100)).
12. Check your dollar limits and notification events ([spending limits](#to-the-release-with-cache-prices-in-spending-limits-0100)).
13. Read the sections for the features you use: [two audit collectors](#to-the-release-with-two-audit-collectors-0100) (memory of the nodes: a default limit of 512Mi for each pod), [the temporary folder](#to-the-release-with-a-temporary-folder-for-mcp-servers-0100), [the page for each person](#to-the-release-with-a-page-for-each-person-0100), [an erasure that also removes kept groups and searched addresses](#to-the-release-where-an-erasure-also-removes-kept-groups-and-searched-addresses-0100) and [reports to makers](#to-the-release-where-usage-and-crash-reports-to-makers-are-off-0100).

**Rolling back.** `helm rollback` to 0.9.0 works, with work before it: save the Budgets that have a week or month limit ([spending limits](#to-the-release-with-cache-prices-in-spending-limits-0100)), and reset the ClickHouse setting of [deduplicated audit records](#to-the-release-with-deduplicated-audit-records-0100). Roll back an install made with Helm 4 with `--server-side=false` ([Rolling back an install made with Helm 4](#rolling-back-an-install-made-with-helm-4)). The budget counts start again ([the counter volume](#to-the-release-where-the-bundled-valkey-keeps-its-counters-on-a-volume-0100)), and the bootstrap admin needs one more step for a new password check ([admin password](#to-the-release-that-keeps-only-a-hash-of-the-first-admin-password-0100)).

## To the release with cache prices in spending limits (0.10.0)

- **A spending limit counts cache reads at the cached price.** A Model that already has
  `spec.price.cachedInputPerMillionTokens` (Usage used it before) now uses it for Budgets too, so the same work uses
  less of a dollar limit and the limit lasts longer. Lower the limit if you sized it with the old figures.
- **A new optional price, `spec.price.cacheWriteInputPerMillionTokens`**, for input tokens that the provider writes to
  its cache. Set it where the provider charges more for them than for other input (Anthropic models). The new `ambit-crds`
  chart brings the field; `ambit upgrade` installs it first.
- A Model with neither price costs what it did before.
- **A streamed answer without token counts is charged [an estimate](budgets.md#streamed-answers-without-token-counts)**
  (before: nothing), so a dollar limit can be used up faster. Usage and Audit show its counts as not known.
- **A client's own `stream_options` are no longer forwarded** on a streamed `/v1/chat/completions` request: the model
  receives `{"include_usage": true}`.
- **`background` on `/v1/responses` is not supported**: the gateway sends the model `background: false`, so the
  answer comes in the response to the request.
- After a downgrade, check the cache-write prices of your Models: an older console removes a cache-write price when it
  saves a price, and counts cache writes at the input price in Usage.
- The console adds two columns to its Usage table when it starts (`cache_write_input_tokens`, `unknown_calls`). No
  action is needed.
- The Usage CSV has a new last column, `calls_without_counts`. In `calls.csv` the two token cells are empty, not 0,
  when the counts are not known.
- **Budgets can limit dollars per [week and per month](budgets.md#week-and-month-limits).** The new `ambit-crds` chart
  brings the fields. They need a counter store that keeps its data.
- **The message of a Budget refusal changed**: one text for every limit, which says how long to wait. Change
  anything that looks for "A daily Budget limit was reached".
- **Budgets send threshold messages** (`alertAtPercent`, default 80 and 100; events `budget_warning` and `budget_reached`),
  with a new right on `budgets/status` for the console, granted only with `limits.enabled` and `notifications.enabled`: the
  new `ambit-crds` chart brings the field and must be upgraded first (with an older CRD the API server drops
  `status.alerts`; the console then sends no budget message and logs it once). An install that sets its own
  `notifications.events` list gets the new messages only after it adds the two names.
- The console's metrics port (8084) is open to the whole cluster, now also when only `limits.enabled` is on.
  `ambit_budget_used_ratio` shows the names of the Budgets and how much of each group limit is used, without amounts and
  without persons.
- **An external Valkey user of the console now needs `PING`** for `ambit_budget_store_ping_ok`; without it (NOPERM) the
  metric has no value and the console logs it once, while counting still works. `INFO` stays optional (no
  `ambit_budget_store_write_ok` value when it is refused).
- Before a rollback to 0.9.0 or older, check every Budget that has a week or month limit: the older version ignores
  them, and a save in its console removes them. Set daily limits that keep the spend you want. The older version
  still shows these Budgets as Ready. A rollback of `ambit-crds` also removes the fields from a stored Budget at its next
  write, so they can be missing after you upgrade again. Save the Budgets before the rollback
  (`kubectl -n <namespace> get budgets -o yaml`), and set the week and month limits again after the next upgrade.

## To the release with deduplicated audit records (0.10.0)

The collector sends synchronous inserts (`async_insert=0`), and the console sets `non_replicated_deduplication_window = 1000` on `otel_logs` and the five summary tables once the collector rollout with that configuration is done and the collector pods' termination grace period has passed. ClickHouse then removes a block of audit records that arrives twice.

- **Your own ClickHouse.** The console's user needs `ALTER MODIFY SETTING` on those six tables (see [the audit trail](install.md#the-audit-trail-is-on-by-default)). A `Replicated...` or `Shared...` table is left alone. An external profile that constrains `async_insert` must allow `async_insert=0` for the collector's user.
- **Before a rollback to a release with the old collector,** first scale `deployment/ambit-console` to 0: a running console could set the window again. Then reset the setting on each of the six tables. An older collector sends asynchronous inserts again, and on ClickHouse 26.3 a repeat and a new block in one asynchronous flush of a partitioned table can lose the new block. An older console does not undo the setting. With the bundled ClickHouse:

```sh
kubectl -n <namespace> scale deployment/ambit-console --replicas=0
kubectl -n <namespace> exec statefulset/ambit-clickhouse -- sh -c 'for t in otel_logs ambit_calls_daily_v3 ambit_steps_v1 ambit_llm_daily_v1 ambit_compress_daily_v1 ambit_classifier_daily_v1; do clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" -q "ALTER TABLE otel.$t RESET SETTING non_replicated_deduplication_window" || exit 1; done'
```

With your own ClickHouse, scale `deployment/ambit-console` to 0 the same way, then reset the setting on each of the same six tables with your connection settings and `<database>.<table>`:

```sh
for t in otel_logs ambit_calls_daily_v3 ambit_steps_v1 ambit_llm_daily_v1 ambit_compress_daily_v1 ambit_classifier_daily_v1; do clickhouse-client --host <host> --user <user> --password "$CLICKHOUSE_PASSWORD" -q "ALTER TABLE <database>.$t RESET SETTING non_replicated_deduplication_window" || exit 1; done
```

If ClickHouse could not write to its disk (disk full or a storage error) and inserts still fail with 'Cannot write to canceled buffer' after the disk has space again, restart ClickHouse. In that case a batch that was being written at the moment of the error can be missing.

## To the release where the bundled Valkey keeps its counters on a volume (0.10.0)

Only installs with `limits.enabled: true` and without `limits.valkey.external.address` are affected. The volume is on by
default, also for an upgrade: `limits.valkey.persistence.enabled: false` keeps Valkey without one.

- **A default StorageClass is needed** for a 1Gi volume (`ambit check` R4 looks for it). `ambit upgrade` stops before it
  changes anything when there is none. `helm upgrade` and Argo CD do not check it: the old Valkey is removed and the new
  one never starts. Then budgets are not enforced (`FailOpen`) or every model call is refused (`FailClosed`), the front
  door refuses every request with 400, and hosted sign-ins are refused. Run `ambit check --pre -f values.yaml` first.
  If it already happened, set `limits.valkey.persistence.enabled: false` or mark a default StorageClass, or roll back.
- **The counts of the current day are lost once,** at this upgrade: the old Valkey has nothing on disk.
- **`ambit-valkey` changes from a Deployment to a StatefulSet,** and `ambit-ratelimit` restarts once. For some seconds
  there is no store: requests are not counted (`FailOpen`) or are refused (`FailClosed`), the front door refuses every
  request with 400, and a sign-in step can be refused. The Service selects only the new pod, so the two never count side
  by side.
- **Model calls of people with a Budget can wait 10 to 20 seconds** while the store moves to its volume, and then pass
  uncounted (`FailOpen`) or are refused (`FailClosed`). A client with a shorter time limit sees a failed call. The
  rate limit service of the earlier release, which answers until the new store is ready, waits for a store that is away.
  To avoid this, run these two commands before the upgrade; they restart `ambit-ratelimit` while the store is there:

  ```sh
  kubectl -n <namespace> set env deploy/ambit-ratelimit REDIS_POOL_ON_EMPTY_BEHAVIOR=ERROR REDIS_TIMEOUT=3s
  kubectl -n <namespace> rollout status deploy/ambit-ratelimit
  ```

  With this step the calls are answered at once. While the store is away they are still not counted (`FailOpen`) or are
  refused (`FailClosed`).

  The new chart sets the same two values, so the upgrade has no conflict with this step. With Argo CD and self-heal, the
  step is undone before the upgrade and does not help.
- **With Argo CD** and no pruning, the old Deployment `ambit-valkey` stays and the Application shows `OutOfSync`
  (requires pruning). Its pod gets no traffic. Delete it: `kubectl -n <namespace> delete deployment ambit-valkey`.
- **Rollback** to an earlier chart with Helm removes the volume claim with its data, and counts start again.
- **Rollback with Argo CD without pruning:** the StatefulSet and the claim stay, and the Service of the earlier chart also
  selects the StatefulSet's pod, so two stores would count side by side (limits grow, sign-ins fail at random). Before the
  rollback, or together with it, run `kubectl -n <namespace> delete statefulset ambit-valkey` and
  `kubectl -n <namespace> delete pvc ambit-valkey-data`.

[Install](install.md#your-own-clickhouse-and-valkey) says what is on the volume.

## To the release with a temporary folder for MCP servers (0.10.0)

After a rollback to 0.9.0, a server with `temporaryFolder` loses its folder and can no longer save files.

## To the release with ToolHive 0.81.0, Valkey 9.2.2-alpine and the updated Go and web libraries (0.10.0)

**What you do:** nothing, and no value you set changes; the image pins and the ToolHive chart dependency move. If you apply the dependency CRDs yourself (`kubectl apply --server-side --force-conflicts -f deploy/crds/`), apply the ToolHive CRDs 0.81.0 first; `ambit upgrade` applies them in order.

**What you notice.** The proxy of every image MCP server restarts once, about 20 s after `helm upgrade` returns, and an open MCP session ends: one call can fail with HTTP 500 while the restart runs (see [What you see while an upgrade runs](#what-you-see-while-an-upgrade-runs)). The bundled Valkey restarts once: the budget counts of the current minute and the current day start again from zero, and a sign-in in progress must start again (with your own Valkey, `limits.valkey.external`, nothing changes). Update checks and anonymous usage metrics to ToolHive are off unless you switch them on (see below).

| Part | Version |
|---|---|
| ToolHive (operator, proxy runner and vMCP images, chart dependency, CRDs) | 0.81.0, from 0.80.0 |
| ToolHive registry API image | v1.9.0, from v1.5.4 |
| Bundled Valkey | 9.2.2-alpine, pinned by its digest, from 9.1.5-alpine |
| Kubernetes libraries | v0.37.4, from v0.37.3 (stays on the 0.37 line; see [Upstream updates and the upstream fix rule](https://github.com/craftsman-apps/ambit/blob/main/docs/maintainers/upstream-updates.md)) |
| golang.org/x/crypto, x/net, x/sys, x/term, x/text | v0.62.0, v0.65.0, v0.51.0, v0.49.0, v0.45.0 |
| MCP Go SDK | v1.9.1 |
| Helm Go library (in the CLI) | v4.3.3, from v4.3.2 |
| Web packages | updated |
| Bundled ClickHouse | 26.3.83.10, pinned by its digest, from 26.3.80.13 |
| Unchanged | agentgateway v1.8.1, Gateway API CRDs v1.7.1, OpenTelemetry Collector 0.167.0 |

- **ClickHouse 26.3.83.10.** A newer patch on the 26.3 LTS line with upstream fixes. The bundled ClickHouse restarts once. With your own ClickHouse (`evidence.clickhouse.external.host`), nothing changes.
- **ToolHive 0.81.0.** The VirtualMCPServer CRD gains one optional field, `spec.incomingAuth.scopeAuthorization`, with CEL rules that require OIDC and an explicit `incomingAuth.oidcConfigRef.resourceUrl` when it is set. After a rollback to ToolHive 0.80.0, its operator ignores that field on a `VirtualMCPServer` without an error, and the object still shows it, because `helm rollback` does not change the CRDs. Ambit is not affected: its admission policy `ambit-toolhive-secret-refs` refuses a `VirtualMCPServer` in Ambit's namespaces for every requester. It concerns you only if you run a separate ToolHive installation in the same cluster. The operator Deployment gets the environment variable `TOOLHIVE_NODE_NAME` from `spec.nodeName`, and Ambit sets `TOOLHIVE_SKIP_UPDATE_CHECK: "true"` and `TOOLHIVE_USAGE_METRICS_ENABLED: "false"` in `toolhive-operator.operator.env`.
- **Updates and usage metrics sent to ToolHive are off.** In 0.9.0 (ToolHive 0.80.0) a normal cluster sent update checks to ToolHive's update service and anonymous usage metrics every 15 minutes: tool-call counts split by client name, a timestamp, two random IDs (one per process, one per installation), the ToolHive version and platform, and a fixed server profile (transport, server kind, registry source, the name of the entry in ToolHive's own catalog or `custom`, runtime, auth mode, authorization on or off, and vMCP backend and tool counts and features). The update check, every 30 minutes, sends the installation ID, the version and the platform. 0.10.0 switches both off by default. To switch them on again, set `toolhive-operator.operator.env` with both entries, `TOOLHIVE_SKIP_UPDATE_CHECK: "false"` and `TOOLHIVE_USAGE_METRICS_ENABLED: "true"`; Helm replaces a list as a whole: if you set `toolhive-operator.operator.env` for any reason, include both entries, or both are on again. `helm upgrade --reuse-values` does not add them. A rollback to 0.9.0 switches both on again, unless your own values set the two entries. In 0.9.0 the same two entries switched them off.
- **The embedded ToolHive auth server.** The OAuth2 provider moved from Ory Fosite to Authelia with the same Redis format; admission of sessionless and delegated tokens is stricter; Workload Authorization Grant access tokens now last at most five minutes; and vMCP SSE passes messages only to the origin of the backend URL.
- **ToolHive registry API v1.9.0.** Its server keeps claims mode by default and adds an optional Cedar authorization mode and an optional database schema.
- **Valkey 9.2.2-alpine.** Valkey 9.2 changes some commands (strict score bounds, Path Hash deletion, large sorted sets report `btree`; the config `bgsave-default-method` is now `forkless-policy`, default `require-fork`); Ambit's own use of Valkey is not affected.
- **Rollback.** `helm rollback` to 0.9.0 works and restarts the pods that run again. With Helm, use `helm upgrade --reset-then-reuse-values` (`ambit upgrade` does): `--reuse-values` keeps the image tags of the old release, so the ToolHive and Valkey images would stay on the old versions. If you copy images to your own registry, copy the new digests from `charts/ambit/values.yaml`.

## To the release with two audit collectors (0.10.0)

No manual step. The audit tables and the values keep their meaning; the collector Deployment restarts with two pods by default.

- **Two collector pods by default.** `evidence.collector.replicas` is `2` (set `1` to keep one). Each pod has its own memory limit (`evidence.collector.resources`): 512Mi, without or with the export; requests are 50m CPU and 64Mi memory. Measured on kind: two collector pods idle used 101.7 MiB of working set together (48.9 and 52.8 MiB), and up to 119.8 MiB together under 50 OTLP records a second; one pod after that load used 66.9 MiB. The default sets 1024Mi of memory limits on the nodes and about 128Mi of requests. If your nodes are tight on memory, set `evidence.collector.replicas: 1`: a restart of the collector then leaves no second pod to take its records.
- **Collector memory limit 512Mi.** The default memory limit of each of the two collector pods is 512Mi (before: 256Mi without the export, 512Mi with it). A limit you set in `evidence.collector.resources.limits.memory` is kept; with less than 512Mi, a long outage of ClickHouse can lose audit records because the memory limiter refuses them before the 64 MiB queue is full.
- **Clean restarts and short crashes.** Audit records are kept when one part of Ambit restarts, and when Ambit is upgraded; a crash can lose the last seconds. Each collector pod waits 5 seconds before it stops (preStop) and has 60 seconds to stop (`terminationGracePeriodSeconds`), and the ClickHouse exporter retries a failed batch until it is written or the queue is full (64 MiB per pod), instead of giving up after 5 minutes (`retry_on_failure.max_elapsed_time: 0`). Measured on kind: 10 upgrades at 50 records a second lost nothing and stored 76 rows twice (a record can be stored twice); 10 killed collector pods lost 712 of 24,200 records (about 1.4 seconds for each kill); with ClickHouse away for 12 minutes, the old 5-minute limit lost 1,950 of 37,000 records. If the audit database is away at the moment a collector stops, the records that wait in that collector are lost: that includes an upgrade that restarts ClickHouse and the collectors at the same time. The same is true up to about 45 seconds after it came back, because a failed batch waits for its next try. The ClickHouse templates are the same as in 0.9.0. A full 64 MiB queue needs about 260 to 285 MiB of heap (calculated from two runs), which is about the main limiter's line at the default 512 MiB memory limit (about 282 MiB of heap). A completely full queue was not measured, so near the end the limiter can refuse records before the queue is full; those refusals are counted and fire the alert `AmbitAuditLogsDropped`. Whoever needs a longer outage covered sets a higher limit. At 256 MiB the memory limiter could refuse records before the queue was full.
- **The old collector waits 60 seconds.** In an upgrade, the old collector pod keeps running for 60 seconds after a new one is Ready, so that the records that wait are written first: the upgrade takes about one to two minutes longer with `helm upgrade --wait`, and `ambit upgrade` can end while the old pod still runs. Argo CD renders the chart as an install and does not set this.
- **Draining a node.** The new PodDisruptionBudget `ambit-otel-collector` allows one collector pod to be evicted at a time (`maxUnavailable: 1`) and also allows evicting a pod that is not Ready (`unhealthyPodEvictionPolicy: AlwaysAllow`). A drain waits at the second collector pod on a one-node cluster (the replacement cannot start while the node is cordoned), and on a larger cluster when the replacement cannot start (no capacity, or ClickHouse is away so a restarted collector is not Ready): set `evidence.collector.replicas: 1` before the maintenance, or use `kubectl drain --disable-eviction`.
- **Rolling back to 0.9.0** works: one collector pod, the 5-minute retry limit and the old 256Mi limit (512Mi with the export) come back, and the PodDisruptionBudget is removed. An Argo CD Application of your own (not the one `ambit init` makes) needs `prune: true` to remove the budget; without it the budget `maxUnavailable: 1` still allows the single pod of 0.9.0 to be evicted. A batch that waits for ClickHouse is lost after 5 minutes again.
- **Alerts.** A new warning alert `AmbitAuditQueueWaiting` fires when a collector pod's queue for ClickHouse has not been empty for 15 minutes. `AmbitAuditSenderRefused` sums the refusals of all collector pods by namespace, so a sender whose refusals alternate between the pods still fires.

## To the release that keeps only a hash of the first admin password (0.10.0)

**No manual step.** Sign-in of the bootstrap admin (`admin@ambit.local`) keeps working with the same password. Earlier releases wrote the password of the bootstrap admin, in plain text, into the Secret `ambit-initial-admin` (key `password`). This release keeps only a salted bcrypt hash of it (key `hash`), so a person who can read Secrets in the namespace no longer reads the password.

- **At the upgrade,** the new console starts, makes the hash of the old password, puts it into Dex, and writes the Secret again with the keys `email` and `hash` and without the key `password`, in one write. Nobody is locked out: the hash is of the password that worked before. If `bootstrapAdmin.enabled` is `false`, the console deletes the Secret, as before.
- **Set a new password after the upgrade, if others could read the old one.** The password stays the same, so a person who read the Secret before, and every backup of it (a Velero backup, an etcd snapshot, the history of etcd until it is compacted), still holds a password that works. If that applies, run `ambit admin reset-password` after the upgrade: it ends the open console sessions of the bootstrap admin and the old password stops working. Tokens that Dex already issued with the old password stay valid until they expire (Dex's default is 24 hours for ID tokens). Deleting the Secret has the same effect on the password (the console removes it from Dex), but it leaves nobody able to sign in as the bootstrap admin until you make a new one.
- **Deleting the Secret.** In 0.9.0, deleting `ambit-initial-admin` and restarting the console made a new password. Now the console makes none: deleting the Secret removes the password, and `ambit admin reset-password` makes a new one.
- **Check it.** This command prints the key names only, never a value: `kubectl -n ambit-system get secret ambit-initial-admin -o go-template='{{range $k, $v := .data}}{{$k}} {{end}}'`. After the upgrade it prints `email hash`.
- **New commands.** `ambit install` and `ambit local up` make the password, show it once, and send only its hash to the cluster. `ambit admin reset-password` sets a new password, for a lost password and for an install with `helm` alone. `ambit local password` no longer prints the old password (nobody has it): it sets a new one and prints that ([`ambit admin reset-password`](cli.md#ambit-admin-reset-password)).
- **A script that reads the password from the Secret** (`kubectl get secret ambit-initial-admin -o jsonpath='{.data.password}'`) stops working. Make the password in the script: `PW=$(ambit admin reset-password --yes | tail -n 1)`.
- **While the pods are replaced,** an old console pod that still runs cannot check the password of the bootstrap admin again (the fresh-password step of content capture and of the people decisions) because the plain key is gone. The sign-in itself is not affected. The step works again when the old pod has stopped.
- **Rolling back.** `helm rollback` to 0.9.0 works, but the 0.9.0 console needs the plain key for the fresh-password step and does not make it again, because the Secret exists. Dex keeps the hash, so the bootstrap admin can still sign in. To get the step back after a rollback, delete the Secret and restart the console: the 0.9.0 console makes a new password and writes it into Dex and the Secret again.

## To the release where the gateway speaks one MCP version (0.10.0)

**One step after the upgrade: restart the gateway pods once (see below).** The usual clients and servers need no change. The MCP gateway now speaks MCP 2025-11-25 and older with clients, and offers no open event stream. Details: [MCP versions](mcp-gateway.md#mcp-versions).

- **A client that is set to only a newer MCP version** (2026-07-28) stops working: it gets HTTP 400 with the JSON-RPC error `-32022`. Before the upgrade it could work. Set the client so that it may use 2025-11-25. A client that tries the newer version first goes back to 2025-11-25 by itself.
- **A script that opens the event stream** (`GET` on `/mcp`) gets HTTP 405. MCP allows this answer.
- **A stream that is open during the upgrade** was admitted before the new rule, so it stays open until the client or the gateway pod closes it; a new one is refused. The upgrade from 0.9.0 does not restart the gateway pods. Restart them once after the upgrade, so that no old stream stays open: `kubectl -n ambit-system rollout restart deploy -l 'gateway.networking.k8s.io/gateway-name in (ambit,ambit-public)'`. Running requests get up to about a minute to finish.
- **Audit** shows two new reasons, `mcp-version` and `event-stream` ([Why a call was refused](audit.md#why-a-call-was-refused)). Usage, the Overview and Sessions do not count these records.
- **Rolling back** to 0.9.0 removes the new rule; no other step.

## To the release where a refused tool has a clear text (0.10.0)

**No manual step.** A `tools/call` to a tool that the person may not use, or that does not exist, is still answered HTTP 400 with the JSON-RPC error `-32602`. The message changes from "unknown resource" to "This tool is not available to you, or it does not exist. Ask your Ambit admin for access." It is the same in both cases. One exception is described in [MCP gateway](mcp-gateway.md).

A script or an agent that looks for the text "unknown resource" after a tool call must look for the code `-32602` instead. The other methods (`prompts/get`, `resources/read` and so on) keep "unknown resource". Rolling back to 0.9.0 brings the old text back.

## To the release with a page for each person (0.10.0)

**No manual step.** Agents that were connected before the upgrade have no recorded groups from their sign-in: until their grants end (`oauth.maxGrantDays`), the person page says that the person may be able to use more than it lists.

## To the release where normal users see a catalogue without private fields (0.10.0)

A person who is not an admin now gets from the console only what they need: a catalogue of models, servers and approved tools, their own requests, keys, agents and usage, and the access rules that apply to them ([What each person sees](console.md#what-each-person-sees)). Admins see what they saw before. Approvers still see every server request with its address.

**What an admin must do:**

- **Scripts.** A script that reads `/api/models`, `/api/servers`, `/api/access-rules`, `/api/changes`, `/api/config` or `/api/server-requests` with the session of a person who is not an admin now gets fewer fields and fewer items. `GET /api/changes` answers `403` to everyone but admins. Run such a script as an admin.
- **Server addresses with a user name or password** (`https://name:secret@host`) are now refused when a server is added or asked for, in the server URL of an app preset, and in the addresses of an app. A `Server` that already has such an address keeps working, and nothing changes it. A waiting request with such an address cannot be approved: the person asks again without it. Find them in servers, server requests and app connections with the command below, then change each object to addresses without them, and replace the password at the vendor, because it was stored in the cluster (and in Git with GitOps).

```sh
kubectl get servers,serverrequests,connections.ambitproject.dev -A -o jsonpath='{range .items[*]}{.kind}{" "}{.metadata.name}{" "}{.spec.url}{" "}{.spec.server.url}{" "}{.spec.serverURL}{" "}{.spec.resource}{" "}{.spec.authorizationURL}{" "}{.spec.tokenURL}{" "}{.spec.revocationURL}{"\n"}{end}' | grep -E '://[^/ ]*@'
```

The command does not find a password that contains a slash.

Audit records of app actions that were written before the upgrade keep a password that was in an address. Replace that password at
the vendor. The records go away at the end of `evidence.retention`, if it is set.

## To the release where an erasure also removes kept groups and searched addresses (0.10.0)

**One step for each person that you erased before the upgrade.** An erasure of an earlier release left the email address in access
records of requests that had it in the URL, and it kept the groups from the person's sign-ins.

1. Run the last two statements of [Stored usage data of the person](offboarding.md#stored-usage-data-of-the-person) with the
   person's address.
2. Ask for the erasure once more with the same address ([Erasing a person from capture](offboarding.md#erasing-a-person-from-capture)).
   Leave this step out if the address belongs to another person now: an erasure would also delete the captured content of that
   person. If capture was never turned on, set `capture.enabled: true` for this step (it needs `evidence.enabled: true`).

## To the release where usage and crash reports to makers are off (0.10.0)

**No manual step.** This release switches off two sets of reports that bundled parts sent to their makers.

### Hydra's usage reports

Only an install with `oauth.enabled: true` runs Ory Hydra. From 0.10.0, Ambit sets `SQA_OPT_OUT: "true"` on Hydra: its anonymous usage reports to its maker, Ory (`https://sqa.ory.sh`), are off.

From 0.6.0 to 0.9.0 they were on. Hydra sent them over HTTPS, in a batch every 6 hours:

- at each start of the Hydra process and then every 6 hours: Hydra's version and build, the kind of database, how long the process has run, a random ID of the process, a hash of the ID that Hydra has for the installation in its database, and a "development" mark;
- at each start and then every 12 hours: the number of CPUs, the operating system and processor type, and Go memory statistics;
- for each request that Hydra answered: a host name of the install (a name only when it resolves to a public address, and also a public IP address used as the host, else empty), the path, cut to one of Hydra's own endpoint paths (every other path is sent as `/`), the status code and the response time.

No request body, query, token, client ID or user name was part of them. As with every connection, the receiver saw the address that it came from.

Hydra still sends one start-up message, about six hours after each start of a Hydra Pod: the first list above, with the mark that reports are off. A firewall that blocks `sqa.ory.sh` stops it, and Hydra works without it. No chart value switches the reports on again; a rollback to 0.9.0 does.

### ClickHouse's crash reports

Only an install that runs the bundled ClickHouse (`evidence.enabled: true`, the default from 0.9.0, and no `evidence.clickhouse.external`) is affected. From 0.10.0, Ambit sets `send_crash_reports` off (`enabled` and `send_logical_errors` `false`, no `endpoint`): ClickHouse sends nothing to its maker.

From 0.1.0 to 0.9.0 both were on, as in ClickHouse's own default config. ClickHouse sent a report over HTTPS to `https://crash.clickhouse.com/` when the server crashed, and at each internal error of the kind "logical error". A report held:

- the signal or the error code and name, and a message: for a crash a description of the signal with the fault address and the type of access, for an error its message template;
- a stack trace: addresses, function names, source files and lines;
- the ClickHouse version and build, a random ID of the installation, the operating system name and version, the processor type, the total memory, the number of CPU cores and the free disk space of the data directory.

No query text and no table data is a field of the report. As with every connection, the receiver saw the address that it came from.

The upgrade starts the ClickHouse Pod again, one time. With your own ClickHouse, Ambit does not set this: check `send_crash_reports` in its config. No chart value switches the bundled ClickHouse's reports on again; a rollback to 0.9.0 does.

## To the release that asks servers in MCP 2025-11-25 (0.10.0)

No Helm value changes. `ambit-controller` now reads the tools of a server in MCP 2025-11-25. A server from an image that
0.9.0 locked to a newer version restarts once after the upgrade, and calls that are in progress on it end. See
[Server versions and restarts](mcp-gateway.md#server-versions-and-restarts).

If a server describes a tool differently in 2025-11-25 than in the newer version, the tool shows as changed after the
upgrade. With `protection.enabled` it is refused until an admin approves it. If a policy of your cluster checks the
variables of `MCPServer` objects or pods, allow `AMBIT_SERVER_RESTART`. After a rollback to 0.9.0 these servers restart
once more, and 0.9.0 locks them again.

## To the release where the guard uses the newest tool list (0.10.0)

No Helm value changes. Upgrade `ambit-crds` first, then `ambit`, as always (`ambit upgrade` does both in this order):
`Server` has a new status field, `toolsReadAt`, which `ambit-controller` writes with each read of the server's tools.
With the older CRD the field is dropped, and a tool of a shared server that a list showed changed stays refused until an
admin approves it or `ambit-guard` restarts. With `protection.enabled`:

- After a server goes back to a tool's approved definition, the tool works again after a later read of the server's
  tools (at most about two times `protection.toolsRefresh`) and a new tool list: [Changed tools between two reads](concepts.md#changed-tools-between-two-reads).
- On a server with `connection`, a call is refused when the gateway cannot tell which person calls: an API key made
  before keys named their person (make a new key), and service accounts and agents that act as themselves.

With `protection.enabled`, tools that ask for more input during a call (`resultType: input_required`) are not supported
yet: the answer is withheld, and Audit shows `unchecked-kind`.

## To 0.9.0: what to do, in order (0.9.0)

This is the short list for an upgrade from 0.8.2 or 0.8.3 to 0.9.0. Each point names the section below that has the details. `ambit upgrade` prints the sections that apply to your install.

**Before the upgrade**

1. **Plan for the audit trail.** It is on by default from 0.9.0 ([the audit trail on by default](#to-the-release-with-the-audit-trail-on-by-default-090)). An install that never set `evidence.enabled` gets ClickHouse with a memory limit of 2048Mi (about 2 GiB more memory on the nodes) and a volume of 10Gi from the default StorageClass. To keep it off, set `evidence.enabled: false` in the values that reach the upgrade. `ambit upgrade` warns before it asks.
2. **Choose a time with little traffic.** Open MCP sessions end during the upgrade (the gateway pod and the proxy of every image MCP server restart: see [ToolHive 0.80.0](#to-the-release-with-toolhive-0800-090) and [What you see while an upgrade runs](#what-you-see-while-an-upgrade-runs)). The bundled Valkey, ClickHouse, Dex, the rate limit service and the audit collector restart once; budget counts of the current minute and day start again, and sign-ins in progress start again.
3. **Look for the cases that the new admission rule refuses** with the commands in [the allow list per creator of workloads](#to-the-release-with-an-allow-list-per-creator-of-workloads-090). Check `agentgateway.rbac.gatewayNamespaces` ([the chart refuses an empty list](#to-the-release-where-the-chart-refuses-an-empty-gatewaynamespaces-090)). Run `ambit check` of the current install: check H11 lists workloads that use Ambit's own Secrets ([`ambit check` lists them](#to-the-release-where-ambit-check-lists-workloads-made-from-toolhive-objects-that-use-ambits-own-secrets-090)).
4. **If you set `console.image.tag` yourself,** set it to 0.9.0 in the same upgrade. An older console does not make the Secrets that Valkey and the audit collector need, and it does not send the token that Dex's management API needs.
5. **If you use your own ClickHouse,** read [the Sessions columns](#to-the-release-where-sessions-keeps-the-token-subject-and-issuer-090) (one more right for the console's user) and [the collector's credentials](#to-the-release-where-the-collector-accepts-audit-records-only-from-ambits-own-senders-090).

**The upgrade**

6. Run `ambit upgrade` (or `ambit upgrade --local`). It applies the dependency CRDs first (the Gateway API CRDs v1.7.1, the agentgateway CRDs v1.8.1 and the ToolHive CRDs 0.80.0: [Gateway API CRDs v1.7.1](#to-the-release-with-the-gateway-api-crds-v171-090)), then `ambit-crds` (one new optional status field of `Server`, `clashingTools`; no step by hand), then `ambit`. With Helm only, do the same steps in the same order, and use `helm upgrade --reset-then-reuse-values`, not `--reuse-values` ([which flag keeps which values](#helm-which-flag-keeps-which-values)).
7. If you use the `ambit validate` workflow, raise its image tag to `0.9.0`.

**After the upgrade**

8. **Every person who uses a key or an agent signs in once within 30 days** ([one address, one account](#to-the-release-that-binds-each-email-address-to-one-account-090)). After the window, legacy keys with no person are deleted and legacy agents are stopped. An admin decides held addresses (Overview, **Needs you**, or **Settings → Offboarding**).
9. Check that no `MCPServer` is `Failed` (`kubectl get mcpservers -A`), that the pods of the guard, the controller, the audit collector and the console are ready, and that `ambit status` and `ambit check` show no new failure. A collector pod that waits in `CreateContainerConfigError` for a minute or two at the upgrade is normal.
10. Read the sections that apply to features you use: [MCP tasks](#to-the-release-where-mcp-tasks-are-not-supported-yet-090) and [one answer for unknown MCP names](#to-the-release-with-one-answer-for-mcp-names-that-cannot-be-used-090) (a script that checked for other answers), [the person in audit and exports](#to-the-release-where-offboarding-erasure-and-audit-records-name-the-person-090) (new last CSV columns), [content capture](#to-the-release-where-a-window-stores-only-while-the-controller-lists-it-as-capturing-090) (upgrade the chart and the image together), [the access-log base](#to-the-release-where-the-controller-writes-the-collector-target-of-the-access-log-090) (only if you edited it) and [export CA](#to-the-release-where-a-wrong-export-ca-does-not-stop-the-collector-090) (only with the OTLP export on).

**Rolling back.** `helm rollback` to 0.8.2 or 0.8.3 works. Decide held addresses first, follow the controller steps of [Rolling back to an earlier chart](#rolling-back-to-an-earlier-chart), and roll back an install made with Helm 4 with `--server-side=false` ([Rolling back an install made with Helm 4](#rolling-back-an-install-made-with-helm-4)). The Secret `ambit-valkey` stays after a rollback: delete it ([the bundled Valkey](#to-the-release-with-a-password-for-the-bundled-valkey-090)).

## To the release with the Gateway API CRDs v1.7.1 (0.9.0)

The dependency CRDs move from the Gateway API standard install v1.7.0 to v1.7.1. The CRD files change only in the annotation `gateway.networking.k8s.io/bundle-version` and in one message text of the admission policy `safe-upgrades.gateway.networking.k8s.io`; no field or version of any CRD changes. No Helm value changes.

- **Apply the dependency CRDs first,** as at every release: `ambit upgrade` does it. With Helm only: download `crds.yaml` of the release and run `kubectl apply --server-side --force-conflicts -f crds.yaml`, then `helm upgrade ambit-crds`, then `helm upgrade ambit`.
- **Do not apply an older release's Gateway API CRDs after this one** unless you remove the policy `safe-upgrades.gateway.networking.k8s.io` (it refuses CRDs before v1.7.0). The CRDs of v1.7.0 are still accepted, so a `helm rollback` to 0.8.x needs no extra step for the Gateway API CRDs.
- Ambit installs the standard channel only.

## To the release with an allow list per creator of workloads (0.9.0)

A new admission policy, `ambit-workload-creators`, covers Ambit's namespaces (the release namespace, the grants namespace, `agentgateway.rbac.gatewayNamespaces` and the ToolHive operator's `allowedNamespaces`). Each controller that starts pods there may start them only under the accounts that it is meant to use: the ToolHive operator, the proxy of an MCP server (`<server>-proxy-runner`) and the agentgateway controller. See [Install](install.md#pod-security-and-service-accounts) for the rules. Nothing that Ambit makes is refused. No new value. Four more changes come with it:

- **The StatefulSet that the proxy of an MCP server writes may have only `emptyDir`, `configMap`, `downwardAPI`, `projected` and `secret` volumes** (`ambit-mcpserver-proxy-accounts`). It was a list of refused types; now it is a list of allowed types. Ambit's MCP servers use no volume.
- **`ambit-toolhive-workload-secrets` also checks the Secret name of a volume for a node plugin** (`csi`, `flexVolume`, `cephfs`, `rbd`, `iscsi`, `azureFile`, `cinder`, `scaleIO`, `storageos`) against the Secrets that Ambit uses itself.
- **The chart refuses a ToolHive operator that would run as the account `default`** (with `mcp.enabled`: `toolhive-operator.operator.serviceAccount.create` false or null with an empty `serviceAccount.name`, the name `default`, or `toolhive-operator.fullnameOverride` set to `default` where the subchart makes the account), because other pods of the release share that account. The render stops with a message that names the fix: set `toolhive-operator.operator.serviceAccount.create=true`, or a `serviceAccount.name` that only the operator uses. Nothing changes in the cluster.
- **The chart refuses an agentgateway controller that would run as the account `default`** (`agentgateway.serviceAccount.create` true, with `serviceAccount.name` `default`, or with an empty name and `agentgateway.fullnameOverride` set to `default`): the subchart would bind the roles of the controller to that account, which other pods of the release share. The render stops with a message that names the fix: set `agentgateway.serviceAccount.name` to an account that only the controller uses. `create=false` stays allowed (no account is made and no role is bound). Nothing changes in the cluster.

**Four cases are refused from the next write of the controller.** The refusal does not come at `helm upgrade` or `ambit upgrade`, but when the controller writes the object again, and the object that was working before stays as it is:

1. **An `MCPServer` that sets `spec.serviceAccount`** (made with your own Kubernetes account) to an account other than `<server>-sa`. The operator may not make its StatefulSet under that account. Such a server did not run before either. Remove `spec.serviceAccount`: ToolHive then makes and uses `<server>-sa`.
2. **A Deployment of a ToolHive kind that Ambit refuses** since 0.8.1 (`VirtualMCPServer`, `MCPRemoteProxy`, `MCPRegistry` or `EmbeddingServer`, left from before). The operator may not make it again or change its pod template; a change of metadata passes. Delete these objects.
3. **A gateway that runs as another account than its own name**, or whose name ends in `-proxy-runner` or `-sa`. The controller may not start its Deployment. Rename the gateway, or remove `serviceAccountName` from the overlay in its `AgentgatewayParameters`.
4. **A tool of your own in Ambit's namespaces that starts pods as `<server>-proxy-runner`.** Only the ToolHive operator may. Run the tool's pods under another account.

**Where the refusal shows.** For the ToolHive operator and the agentgateway controller, in their own logs (ToolHive records no event and does not change the status of the object; the symptom is an object whose workload is missing); a tool of your own that calls the API gets the message as the error of its request. In the release namespace:

```sh
kubectl -n ambit-system logs deploy/toolhive-operator | grep ambit-workload-creators
kubectl -n ambit-system logs deploy/ambit-agentgateway | grep ambit-workload-creators
```

(The Deployment names are those of your release: with another release name, use the names of the operator's and the controller's Deployments.) Each line holds the message of the policy, for example `the ToolHive operator may start only the proxy Deployment <server> as <server>-proxy-runner and the StatefulSet <server> as <server>-sa with 0 replicas`.

**To find the four cases before you upgrade:**

```sh
# 1. MCPServer objects that name their own service account
kubectl get mcpservers -A -o custom-columns=NAMESPACE:.metadata.namespace,NAME:.metadata.name,ACCOUNT:.spec.serviceAccount | awk 'NR == 1 || $3 != "<none>"'
# 2. objects of the ToolHive kinds that Ambit refuses
kubectl get virtualmcpservers,mcpremoteproxies,mcpregistries,embeddingservers -A
# 3. gateways: the name of each gateway and the account of its pods
kubectl get pods -A -l gateway.networking.k8s.io/gateway-name -o custom-columns='NAMESPACE:.metadata.namespace,GATEWAY:.metadata.labels.gateway\.networking\.k8s\.io/gateway-name,ACCOUNT:.spec.serviceAccountName'
# 4. pods that run as a proxy account but are not made by ToolHive
kubectl get pods -A -o custom-columns=NAMESPACE:.metadata.namespace,NAME:.metadata.name,ACCOUNT:.spec.serviceAccountName | grep -- '-proxy-runner$'
# 4b. the same for the pod templates of Deployments, StatefulSets and DaemonSets (also those with 0 replicas)
kubectl get deploy,statefulset,daemonset -A -o custom-columns=NAMESPACE:.metadata.namespace,NAME:.metadata.name,ACCOUNT:.spec.template.spec.serviceAccountName | grep -- '-proxy-runner$'
```

In list 3, change a gateway whose account differs from its name (or whose name ends in `-proxy-runner` or `-sa`). Lists 4 and 4b also show the proxy pods of the MCP servers that Ambit starts: they are meant to be there. Change a pod of your own that runs as `<server>-proxy-runner`.

`helm rollback` to the previous release removes the policy; the controller then writes a refused object again.

## To the release that binds each email address to one account (0.9.0)

No Helm value to set. The console learns the issuer of each OIDC connector (and of the Dex `google` and `microsoft` connectors) from `sso.connectors` (the environment variable `AMBIT_DEX_CONNECTOR_ISSUERS` is rendered by the chart) and starts as before.

- **The first sign-in after the upgrade binds the address.** Each address gets a person ID at its first sign-in (console, `ambit key create` or a platform at the sign-in host), with the account that signs in. Keys, agents and app connections belong to that person, not only to the email address: a new holder of an address does not see or manage the former holder's agents, does not use their keys and is not given their app tokens by the token broker.
- **The 30-day migration window.** The first start of the 0.9.0 console as Lease holder creates ConfigMap `ambit-person-migration` (`start`, `windowEnd` = start + 30 days, `retiredAt` empty). It holds no personal data and no Helm value changes it; a later start never changes it. A fresh install creates it too. Inside the window, the **first** bind of an address (not after SCIM released the address or after "a new person") marks the address's existing keys (`person`), agents (`ownerPerson`) and app connections (`person`) with the new person ID. The History event `person-bound` gives the completed counts (`keys=`, `agents=`, `grants=`); if a stamp fails partway, the hourly repair finishes it with the persisted totals. **Read these events in the first 30 days:** Ambit cannot know about an address that your identity provider gave to another person before the upgrade, and such an address goes to the first person who signs in with it. **The deadline is the first bind:** a sign-in at or after `windowEnd`, and a replacement person after "a new person" or SCIM release, adopts nothing; the repair does not extend the legacy keys of such an address during a sign-in, and M4 retires the remaining objects.
- **What is retired after the window.** The first repair after `windowEnd` retires the legacy objects (those without a person ID) of addresses with no eligible first bind by the deadline (never bound, late, or a replacement person): keys with no `person` are deleted; person-mode agents with no `ownerPerson` are stopped with the [stop state machine](agents.md#stopping-an-agent) (so their OAuth refresh ends); itself-mode agents with no `ownerPerson` start the orphan clock (`agents.orphanDays`, default 7 days); app connections with no `person` are revoked at the provider and deleted. One History event `legacy-retired` is written per address with the counts (`keys=`, `agents=`, `grants=`), then `retiredAt` is written to the ConfigMap. Service accounts and their keys, `group:` agents and owner records (with their `offboarded` flag) are not touched. An empty or unreadable migration ConfigMap or a failed retirement stops that repair and is retried.
- **Also in this release: the sign-in and the objects of a person.**
  - The console and `ambit-auth` bind every sign-in through one rule (`BindPerson`). A different account of a known identity provider is refused and the address is held; the console's login page shows the sentence in its plain layout. An admin decides on the **Settings → Offboarding** page or through `GET /api/people/held` and `POST /api/people/{email}/resolve` (`same-person`, `new-person`, `not-this-account`, `same-person-all-of-source`), after a sign-in of the last 5 minutes. A hold that arrived with an earlier account of the address is shown with `formerPerson: true`; `same-person` is refused for it and `not-this-account` refuses that account and keeps the current person. See [One address, one account](oauth.md#one-address-one-account) and [Offboarding](offboarding.md#an-address-that-arrives-with-another-account).
  - **Held addresses are refused.** An address that is held is refused by the Gateways (reason `address-held`), the sign-in and the token hook until an admin decides. The key `held` of ConfigMap `ambit-offboarded` lists the addresses; the console owns and writes it (do not edit it by hand; a hand block belongs in key `emails`).
  - **The token broker checks the person.** The gateway sends `X-Ambit-Person` to the broker (a key's `person`, an Ambit token's `ambit_person`, or `external` for a token of your own identity provider) and the broker gives an app connection token only for the grant's person. A legacy grant (no `person`) counts only for the address's bound current person whose first bind inside the migration window is the eligible adopter and while the window is open; an empty or other person gets no token, and a held address gets no token (the broker reads the owner record and held list on every request). **The limit for tokens of your own identity provider** (`external`: `llm.jwt` or `mcp.jwt` tokens accepted directly, off by default): the broker looks the app connection up by email for the address's current person, or a legacy grant only where the person-checked path accepts it (an eligible first bind, or an unbound address inside the window), unless the address is held (no token); a former person's grant is not given to the new holder. This is documented until a later release. A missing header gives no token (the gateway policy is being updated). See [Concepts](concepts.md#connection).
  - **Change of a registration or a connector ID.** The account of a console sign-in is the OIDC `issuer` and the account ID that Dex's connector gives; a trailing slash in an issuer is ignored on both sides. Dex `google` connectors are compared by Google's `sub` at `https://accounts.google.com`; Dex `microsoft` connectors by the Microsoft object ID at the tenant's Entra issuer when `config.tenant` is a literal tenant GUID (a `common`, `organizations` or domain tenant stays `dex:<id>`); a Dex `oidc` connector for Entra needs `config.userIDKey: oid`. Microsoft Entra ID tokens are compared by the **object ID** (`oid`, with `tid` equal to the tenant of the verified v2 issuer) instead of the per-application `sub`, so two registrations of one tenant are one account; a non-Entra issuer that sends `oid`/`tid` still uses `sub`. If you change an app registration in a way that changes account IDs while the issuer (source) stays the same, **every address that signs in afterwards is held**; plan to decide all held addresses at once with `POST /api/people/{email}/resolve` and `"decision": "same-person-all-of-source"`, `"confirm"` set to the source. Changing the `id` of a connector **outside** the map creates a new source `dex:<id>`; the next sign-in links it to the person **without a check** (a new source is linked, not held), so do that only when no address changed hands. A connector whose account ID is the email address (see the list in [One address, one account](oauth.md#one-address-one-account)) never holds an address. **Remaining limit:** when the console and Ambit's sign-in host reach the same identity provider under two different names (for example a Dex connector outside the map and `ambit-auth` signing in at the provider directly), a reuse is found only on the sign-in path that the former holder used; the other path is linked as a new source. Use one connector in the map, or do not reuse addresses across those paths.
  - **Rollback and downgrade.** `helm rollback` to 0.8.2 works. The 0.8.2 gateway policy does not refuse a held address, so **decide the held addresses first**. 0.8.2 ignores the new fields (`person`, `ownerPerson`, the grant's `person`, the `held` key, ConfigMap `ambit-person-migration`): a held address works again on 0.8.2, and objects stamped with a person ID keep working. A write by the older console can drop the new fields; after a new upgrade the first sign-in binds the address again during the remaining window (or adopts nothing after it). OAuth tokens made with the first binding carry its person ID; they stop working at their next refresh and the person connects the platform again.
  - **Deciding without app connections.** With the app connections feature off (no `AMBIT_GRANTS_NAMESPACE`), the decision "a new person" cannot revoke app grants that an earlier run of the feature left in its namespace. Turn the feature on before you decide such an address. The same applies to the window-end retirement (M4): without the grant store it retires keys and agents, writes the `legacy-retired` event with `grants=0` and writes `retiredAt`; when app connections are turned on later, the hourly repair revokes any leftover legacy grants with the reason `legacy-window-ended`.

## To the release where offboarding, erasure and audit records name the person (0.9.0)

No Helm value changes. This section completes [the release that binds each email address to one account](#to-the-release-that-binds-each-email-address-to-one-account-090).

- **New last columns in two CSV files.** `calls.csv` of the Audit export and `offboarding.csv` of the Offboarding export get a new last column `person` (the random person ID of the call's holder, or of the offboarded address; empty for a call without a person and for rows written before 0.9.0). The columns before them keep their place, so existing spreadsheets keep their columns. `calls-after.csv` gets the same `person` column at its end because it has the columns of `calls.csv` after its first two.
- **Audit records.** The gateway's access log gets the attribute `ambit.person` (the random person ID: the key's person for a valid key, `jwt.ambit_person` for a token of Ambit's sign-in issuer, empty for any other token and for an invalid key). It is not the identity provider's account ID, and the Audit page never shows the raw account ID. `GET /api/audit` returns `person` in each call, takes the filter `person`, and returns `people` (the current and former persons, with their dates) when the email filter matches an address that belonged to more than one person. `subject` is empty for calls that carry a person; use `person`. A call without a person keeps its token subject. `calls.csv` follows the same rule for its `subject` column, which keeps its place. The Audit export's `manifest.json` no longer lists the subject values used for an email filter; it records their count as `subject_count`. The Audit page shows the person per call, offers the current/former choice, and shows **Person** in the call detail. Most refused, Tool health and Sessions still count people by the email or token subject, so two holders of one address count as one person there.
- **Offboarding.** Offboarding records get `person` (the random person ID of the address at the offboarding; no provider account ID), and the console's Offboarding page shows it. When the identity provider creates a new SCIM user with an address that was offboarded, the address is unblocked and the owner record is marked `released`: the next sign-in binds a **new** person ID (generation + 1) and adopts nothing of the former person, also when the same provider account comes back. Reactivating the same SCIM user with PATCH `active=true` is unchanged and keeps the person.
- **Erasure.** `POST /api/capture/erase` takes an optional `person` (the current person ID or one from `previous`). When the address had more than one person the API requires it and answers `400` without it; the console dialog asks "the current person (since …)" or "the former person (until …)". The Sessions rows and the two printed statements are then limited to that person's period and records; the captured content is keyed by the email address, so erasing either person erases the captured content of the address and marks it as never captured again. After erasing the current person, the owner record keeps only `subjectHash` for each identity (`subject` is cleared), so reuse detection still works and the held-address dialog shows "an earlier account": "Ambit keeps a one-way hash of this person's identity provider account IDs, so that it can tell when this email address later arrives with another account. Ambit cannot read the account ID from the hash." Rows before the upgrade keep their meaning; no table is changed.
- **Rollback.** The 0.8.x gateway policy simply ignores `ambit.person`; the old console and exports ignore the new `person` fields and columns. The erasure API's `person` field is ignored by an older console, which erases by address only.

## To the release where MCP tasks are not supported yet (0.9.0)

No Helm value changes. MCP tasks are not supported yet. The gateway removes the `task` parameter from a `tools/call` and
runs the call normally (it is masked and answers synchronously; no task is created). The task methods `tasks/get`,
`tasks/result`, `tasks/cancel`, `tasks/list` and `tasks/update` are refused in every access mode.

## To the release with one answer for MCP names that cannot be used (0.9.0)

No Helm value changes. An MCP call to a server name that does not exist (`tools/call`, `prompts/get`,
`resources/read`, `resources/subscribe` and `resources/unsubscribe` where that protocol version has them, `tasks/get`,
`tasks/update`, `tasks/cancel`, `completion/complete`, `skills/get`, `resources/directory/read` and
`subscriptions/listen`), and a `tools/call` to a tool name that does not exist on a server whose tool definitions are
pinned (the guard is on and at least one tool definition was approved or listed), get the same answer as a call to a
tool the person may not use: HTTP 400 with the JSON-RPC error `-32602` "unknown resource" and the request id.

When a tool's pin check fails (its definition changed since it was approved, it is listed but not approved, it was
approved in the past and is no longer listed, or the server has no tool definitions read), a caller whom no AccessRule
grants the tool to gets the same answer instead of the guard's refusal text: the guard defers the pin failure to the
gateway's access check (issue #1088). A caller with a rule for the tool or the whole server keeps the guard's refusal
text ("changed since it was approved" or "no approved tool definitions"). A per-person server without pins, or a server
with no tool definitions read for a caller whose rule grants it, keeps the gateway's or server's own answer for an
unknown tool; with the guard off, the gateway's access check decides. A client or script that checked for other answers
to these calls should check for `-32602` instead. Audit shows unknown names as refused with the new reason `unknown-name`,
and a deferred pin failure as `no-rule`.

## To the release where Sessions keeps the token subject and issuer (0.9.0)

Only with `evidence.enabled` on (it is on by default since 0.9.0). Nothing to do, and no Helm value changes. **The Sessions table `ambit_steps_v1` gets two new columns, `subject` and `issuer` (`String`), and a small person-row fill runs at each start.**

- **The columns.** On its first start the console adds them to `ambit_steps_v1` with `ALTER TABLE ... ADD COLUMN IF NOT EXISTS subject String, ADD COLUMN IF NOT EXISTS issuer String` (a new table has them from the start). They hold `LogAttributes['jwt.sub']` and `LogAttributes['ambit.token_issuer']` of the call, and the table's view fills them for new calls. The columns are public: a query on `ambit_steps_v1` sees them.
- **Older calls.** Rows written before the columns have them empty. New rows get `subject` and `issuer` from the view. At each start of a 0.9.0 console on the holder of its Lease, a deterministic **person-row fill** runs over the whole table (the table TTL bounds it): `ALTER TABLE ambit_steps_v1 UPDATE subject = actor WHERE subject = '' AND email = '' AND actor_kind = 'person'`. It leaves `issuer` empty there; an empty issuer means "cannot tell". There is no lookup of older agent rows in `otel_logs`, no watermark, no retention argument and no temporary table, so the fill is idempotent and safe on a duplicate run and works the same on a `Replicated*MergeTree` table. It never deletes or inserts a row. Older agent rows with no email keep an empty `subject` and `issuer` and are not counted as a person; agent calls with a subject and no email count as a person from the upgrade on. Each pass also deletes the rows with no email that match the salted subject tombstones stored at erasures, in bounded batches of at most 100 hashes per statement. The SELECT lookups of the erasure and the fill run with query logging off (`log_queries = 0`); the deterministic DELETE statements keep ClickHouse's normal logging: the console's DELETE commands keep the email, subjects and issuers in `system.mutations` until 100 later finished mutations of `ambit_steps_v1` (`finished_mutations_to_keep`, default 100; on `ambit_steps_v1` that can mean months; and in Keeper for a `Replicated` table), and they are also in `system.query_log` and likely in the server log (`system.text_log`) until their own retention. A fingerprint of the capture salt (the first 8 bytes of its SHA-256) is stored in `ambit_steps_state_v1` with the first tombstone; if the capture salt changes (for example the ConfigMap was lost), the fill and the creation copy log an error, count it in `ambit_steps_subject_salt_changed_total` and stop with an error that says the salt changed. No SQL carries the capture salt: the fill and the copy read the candidate subjects/issuers or the day's distinct email values, hash them in Go, then DELETE by value. The 0.8.0 creation copy still waits 2 minutes after its cutover before it starts and takes 24 seconds for the 7,722,000-record seed of [Performance](performance.md#sessions-list-and-replay) (1 minute 34 seconds for 30 days of 1,000,000 calls a day). In that copy, after each copied day the console now deletes the rows of erased people (it reads the day's distinct email values, hashes them in Go with the capture salt, matches them against the erased marks and deletes them with a parameter array, without the salt in the SQL; and the no-email rows by the tombstones), so an erasure that runs while the copy runs stays complete.
- **Counts change on the two cards.** **People affected** (Tool health) and **People** (Most refused) now count a person by `if(email != '', email, subject)`, whatever agent made the call. An agent call that has a token subject and no email counts as a person from the upgrade on; an older agent row already in `ambit_steps_v1` keeps an empty subject and is not counted. So both numbers can be higher than in 0.8.x for new calls and stay lower for older calls. The subject can be the agent's own identity when the agent signs in with its own token without an email; such an agent counts as one person. A key call has no token subject (the collector clears `jwt.sub` on every request that presents a key). A call with neither an email nor a subject is not counted. A row whose `subject` is empty is counted by its email only.
- **Erasure.** Erasing a person from capture (`POST /api/capture/erase`) now also deletes the Sessions rows that belong to the person with deterministic `ALTER TABLE ... DELETE` statements, in bounded batches of at most 100 values per statement, with server-side parameter arrays and no temporary or Join tables, so it works the same on a `Replicated` external ClickHouse. It finds the `(issuer, subject)` pairs in `ambit_steps_v1` (when it exists) and in all retained `otel_logs`, even when the Sessions table does not exist yet, and stores their salted tombstones and the capture-salt fingerprint in `ambit_steps_state_v1` before deleting (a missing state table is an error). It compares the email and actor exactly for ASCII addresses (what the gateway logs, trim().lowerAscii(), so ClickHouse uses its indexes) and with `lowerUTF8` on both sides for a non-ASCII address; reads the person's subjects in one scan of the email records, and takes legacy keys only from the person's raw calls with no email (never from email calls), limited to the time range of the legacy Sessions rows (`email = ''`, `subject = ''`, `actor_kind = 'agent'`), skipped when there are none. A legacy key is used only when every raw call with that key in the whole `otel_logs` (of any person, with or without a subject) belongs to the person and the row's issuer matches (or is empty). It matches rows with no email by `(issuer, subject)` pair; rows with no email and an empty issuer ("cannot tell") by subject; an erased pair with an empty issuer as a wildcard over the no-email rows; and a refusal row with only a token subject (`actor_kind = 'person'`, `actor = subject`, no email) by actor under the same issuer rule (the same rule in the direct predicates, the tombstone delete and the printed statements). The answer prints `otel_logs` and `ambit_calls_daily_v3` statements that are issuer-aware (`LogAttributes['ambit.token_issuer']`; the Usage summary table has no issuer column) and lower-case the email with `lowerUTF8`. Every fill pass and each copied day of the creation copy deletes the rows matching the tombstones (and email rows matching erased marks). The SELECT lookups run with `log_queries = 0`; the deterministic DELETE commands keep the email, subjects and issuers in `system.mutations` until 100 later finished mutations of `ambit_steps_v1` (`finished_mutations_to_keep`, default 100; on `ambit_steps_v1` that can mean months; and in Keeper for a `Replicated` table), and they are also in `system.query_log` and likely in the server log until their own retention. No SQL carries the capture salt. If capture had no install salt yet (no window was ever opened), the erasure makes one, so every erasure writes its erased mark. The manual statements in [Offboarding](offboarding.md#stored-usage-data-of-the-person) now include `subject` and `issuer` and use `lowerUTF8` too.
- **Rights with your own ClickHouse.** There are no temporary tables any more, so the fill and the erasure need no `CREATE TABLE` or `DROP TABLE` for maps. The person-row fill uses `ALTER TABLE ... UPDATE` (`ALTER UPDATE`), the erasure uses `ALTER TABLE ... DELETE` (`ALTER DELETE`) and `INSERT` (tombstones), and the console user needs the rights it already has on the Usage and Sessions tables: `CREATE TABLE`, `CREATE VIEW`, `ALTER MODIFY TTL`, `ALTER DELETE`, `ALTER UPDATE`, `ALTER ADD COLUMN`, `INSERT` and `SELECT` in the database, plus `SELECT` on `system.tables`, `system.columns`, `system.processes` (the copy) and `system.mutations`. `KILL MUTATION` is needed for the retention cleanup, as before (it follows `ALTER DELETE`). `DROP TABLE` is only for removing the console's own old tables, not for the fill or the erasure; a user that was given only `CREATE TABLE`, `CREATE VIEW`, `ALTER`, `INSERT` and `SELECT` can run the fill and the erasure.

`helm rollback` to 0.8.x works. The older console does not fill the columns for new calls (they stay empty) until you upgrade again; the rows the fill updated stay as they are. After a rollback to 0.8.x and a later upgrade, the person-row fill runs again and fills the person rows the older console wrote without `subject`; older agent rows stay empty.

## To the release with newer Dex, rate limit, ClickHouse and Valkey images (0.9.0)

This release moves four bundled images to their newest builds, each pinned by its digest (`tag@sha256:...`): Dex v2.45.1 → v2.46.1 (the distroless build), the rate limit service (`envoyproxy/ratelimit`) to the build `1a27121a`, ClickHouse 26.3.36.6 → 26.3.80.13 and Valkey 9.1.5 → 9.1.5-alpine. The console image is built with Node.js 26.15.1 (before 26.13.1). These builds contain upstream security fixes. No value changes; the chart templates and the roles are the same. Each of the four that runs already restarts once at the upgrade (ClickHouse starts for the first time when the audit trail turns on with this release: see the section below).

- **Dex v2.46.1.** Sign-in keeps its settings (the local password, and the connectors in `sso.connectors`). At its first start, Dex v2.46 creates two more custom resource definitions, `authsessions.dex.coreos.com` and `useridentities.dex.coreos.com`, with the rights that the chart already gives it. They stay after a `helm rollback`. The distroless image has no shell: `kubectl exec deploy/ambit-dex -- sh` no longer works. Read the logs (`kubectl -n ambit-system logs deploy/ambit-dex`), or attach a debug container (`kubectl debug`). The user (1001) and the start-up are the same.
- **The rate limit service.** The pod restarts. A restart of this pod alone keeps the budget counts, which are in Valkey; in this upgrade the bundled Valkey restarts too (next point).
- **Valkey.** The Alpine build has the same user (999). The bundled Valkey keeps nothing on disk, so the restart loses the budget counts of the current minute and the current day, once, and an OAuth sign-in that is in progress must start again. With your own Valkey (`limits.valkey.external`), nothing changes.
- **ClickHouse.** The newest patch of the 26.3 line (26.3.80.13, after 26.3.36.6 in 0.8.x). An install that already runs the bundled ClickHouse restarts it once, so a record made during the restart can be lost ([Audit](audit.md)). An install that had the audit trail off gets ClickHouse for the first time (next section). With your own ClickHouse (`evidence.clickhouse.external.host`), nothing changes.
- **Console image build.** The console image of this release is built with Node.js 26.15.1 (before 26.13.1). Nothing you configure changes.

If you copy the images to your own registry, copy these digests. With Helm, use `helm upgrade --reset-then-reuse-values` (`ambit upgrade` does): `--reuse-values` keeps the image values of the old release, so the four images would stay on the old builds.

`helm rollback` to the previous release works. It restarts the pods that run again.

## To the release with a password for the bundled Valkey (0.9.0)

No Helm value changes. The bundled Valkey (`limits.enabled` with no `limits.valkey.external.address`) now requires a password. The console makes it once at its first start in the Secret `ambit-valkey` (keys `password` and `users.acl`): the Valkey pod reads only `users.acl`, and the ratelimit service, `ambit-auth` and the console read `password`. An existing install moves to it with the same `helm upgrade`, with no manual step.

- **If you pin `console.image.tag`,** change it to the 0.9.0 image in the same upgrade; an older console does not make `ambit-valkey` and the Valkey pod does not start.
- **The bundled Valkey restarts once.** It keeps nothing on disk, so the budget counts of the current minute and the current day start again from zero, and sign-ins in progress must start again from the platform. The other pods restart as at any chart upgrade; during the rollout the new clients use an authentication form that also works against the old Valkey. Other changes in this release that move the Valkey pod (the image update) land in the same `helm upgrade`, so the pod still restarts once.
- **`valkey-cli` in the Valkey pod needs the password.** The pod itself does not hold the plain password; pass it on standard input:

  ```sh
  kubectl -n <namespace> get secret ambit-valkey -o jsonpath='{.data.password}' | base64 -d |
    kubectl -n <namespace> exec -i statefulset/ambit-valkey -- valkey-cli --askpass INFO server
  ```

  For interactive use, run `kubectl -n <namespace> exec -it statefulset/ambit-valkey -- valkey-cli --askpass` and paste the value at the masked prompt. (A StatefulSet from 0.10.0 on; before, `deploy`.)
- **With your own Valkey** (`limits.valkey.external`), nothing changes: the console makes no `ambit-valkey` Secret, and `limits.valkey.external.passwordSecret` works as before.
- **Rollback.** `helm rollback` to 0.8.2 works: the bundled Valkey restarts again without a password, loses the budget counts of the current minute and day once more, and the 0.8.2 clients connect without authentication. Secret `ambit-valkey` stays in the namespace. Delete it after the rollback (`kubectl -n <namespace> delete secret ambit-valkey`); the next upgrade makes a new password.

## To the release with the audit trail on by default (0.9.0)

**The audit trail turns on with this upgrade unless you set it off.** From 0.9.0 the chart's default is `evidence.enabled: true`. An install that set `evidence.enabled: false` stays off, **as long as that value reaches the upgrade**: `ambit upgrade` without `-f` and `ambit upgrade --reuse-values -f <file>` keep the stored values, but `ambit upgrade -f <file>` alone replaces all values with the file, so the file has to set `evidence.enabled: false` too. An install that never set it (every install made with the chart's defaults before 0.9.0) gets the audit trail at the upgrade: the chart starts ClickHouse and the OpenTelemetry Collector, and the gateway's access log goes to them.

- **Memory.** ClickHouse has a memory limit of 2048Mi (before 0.9.0: 1536Mi, when you turned the audit trail on). Plan about 2 GiB more memory on the nodes (the collector adds a limit of 256Mi).
- **Storage.** ClickHouse keeps its data on a volume of 10Gi (`evidence.clickhouse.storage`) made from the **default StorageClass** of the cluster. Without a default StorageClass the volume stays pending and ClickHouse does not start. When the upgrade turns the audit trail on, `ambit upgrade` warns about it before it asks; the preflight check R4 refuses every upgrade that has the audit trail on (also with `evidence.enabled: true`) and finds no default StorageClass. 10Gi is a start: the sizing table in [Install](install.md#clickhouse-disk-size) shows what a year of records needs.
- **`ambit upgrade` says it first.** When your stored values do not set `evidence.enabled` (and with `-f`, when your files do not set it), it prints a warning before the question, with the memory, the volume and the line to keep the audit trail off. A run with `--yes` prints the warning and goes on.
- **To keep it off,** set `evidence.enabled` to `false`: add `evidence: {enabled: false}` to your values file, or write only that line into a new file and run `ambit upgrade --reuse-values -f <that file>` (with Helm: `helm upgrade ambit <chart> -n ambit-system --reset-then-reuse-values --set evidence.enabled=false`; not `--reuse-values`, see [Helm: which flag](#helm-which-flag-keeps-which-values)). The setting is then stored in the release and stays at every later upgrade.
- **An install that has the audit trail on already** and does not set `evidence.clickhouse.resources` gets the new memory limit (2048Mi, it was 1536Mi): the ClickHouse pod restarts once at the upgrade. Delivery of records is best effort, so a record made during the restart can be lost ([Audit](audit.md)). Set your own limit to keep it.
- **An existing ClickHouse.** If your values set `evidence.clickhouse.external.host`, the upgrade turns the audit trail on against your ClickHouse: the chart installs no ClickHouse and no volume, only the collector (memory limit 256Mi), and the database user needs the rights listed in `values.yaml`.
- **`helm upgrade` is different.** `helm upgrade --reuse-values` reuses the values that the old release ran with, the chart's old default `evidence.enabled: false` included, so the audit trail stays off, and so do the old image tags of the parts (see [Helm: which flag](#helm-which-flag-keeps-which-values)). `helm upgrade --reset-then-reuse-values` (and `ambit upgrade`) keep only the values that you set, so the audit trail turns on. Say what you want, `evidence.enabled: true` or `false`, in the values.
- **After the upgrade,** the console's Audit page and `ambit check` (H6, P4) show the audit trail. The first records appear within a minute of the first call. To turn it off later, set `evidence.enabled: false` the same way; the ClickHouse volume stays until you delete it (`kubectl -n ambit-system delete pvc data-ambit-clickhouse-0`).

`helm rollback` to the previous release works. The volume of ClickHouse is not deleted by a rollback.

## To the release where a window stores only while the controller lists it as capturing (0.9.0)

Only for installs with `capture.enabled: true`. Nothing to do, and no new Helm value. **What is stored changes, and it is stricter.** Before, `ambit-capture` stored a call in every active window whose scope and time the call fits, also in a window that the controller had left out of the gateway's filter (a model scope that is not safe, a filter that is too long, a TLS policy that is not attached) when another window exported the same call. Now `ambit-capture` reads the ConfigMap `ambit-capture-state` (the chart's Role of the receiver names it) every 2 seconds and stores a call in a window only while the controller lists that window as capturing. A window that says **Active · not capturing** stores nothing, whatever calls arrive.

- **After the window ends,** a call that started before the end is still stored for up to 5 minutes, if the window was in the filter until its end. A receiver that restarts in those 5 minutes does not know that, and stores nothing of those calls.
- **No state, no storing.** If the receiver cannot read the state for 20 seconds, it stores nothing until it can (the same rule as for the public keys). The controller publishes the state after it has written the gateway's filter, and the receiver reads it within 2 seconds, so the first calls of a window that starts at once can be lost (they are in the audit trail and the loss check shows them as lost).
- **Upgrade the chart and the image together.** The new image with the old chart cannot read the state ConfigMap (the old Role does not name it), and stores nothing.
- **The audit table has a new column `erase_id`.** The console adds it at its start (`ADD COLUMN IF NOT EXISTS`). Erasures have an ID now, and a record `erased` ends only the `erase-started` with the same ID. An erasure that an older console left unfinished is finished as before.
- **Two answers are new.** `POST /api/capture/windows` and `POST /api/capture/erase` answer `503` with `Retry-After: 5` and the code `capture-starting` (before: `500 start-failed` and `409`) while capture is turned on and the audit table is not made yet. A script that retries on `503` needs no change.
- **`capture-erasures.csv` has a new last column, `erase_id`** (the Audit log export): the ID of the erasure, so that an `erased` record can be matched to its `erase-started` record. The earlier columns keep their place.

## To the release where a wrong export CA does not stop the collector (0.9.0)

This matters mostly if you use the OTLP export (`evidence.export.otlp.enabled`). Without the export, only the new name of the collector's ConfigMap and the alerts below change.

- **A CA Secret that does not exist, or whose `ca.crt` is not valid PEM, no longer loses audit records.** Before 0.9.0 the collector did not start, and the records of the gateways were lost until you fixed the Secret. Now the collector starts and stays ready, ClickHouse keeps every record, and the export **fails closed**: it sends nothing (it never falls back to the CAs of the collector image and never skips the check of the receiver's certificate), counts the failed sends, and the new alert `AmbitAuditExportFailing` fires. The reason is in `kubectl -n ambit-system logs -l app.kubernetes.io/name=ambit-otel-collector -c export-ca --prefix --tail=200`. A Secret that you fix or change is read at the next start of the collector: `kubectl -n ambit-system rollout restart deployment/ambit-otel-collector`. Details: [Send records to your monitoring](audit.md#send-records-to-your-monitoring).
- **The collector pod has an init container `export-ca`** (only with `tls.caSecret`). It uses the Ambit image of the chart (`console.image`), asks for 10m CPU and 16Mi memory, and writes the CA file that the collector reads (`/etc/ambit/export-ca/ca.crt`, the same path as in 0.8.x). During the upgrade, the old collector pod keeps reading your Secret at that path, so a restart of its container in that time does not use the CAs of the collector image. If you run your own admission rules, allow this container. If you set `console.image.tag` yourself, it must be 0.9.0 or later: an older image has no `export-ca` command, and the new collector pod then does not start. Nothing else to set.
- **The export no longer sends the trace ID, the span ID and the trace flags.** The gateway takes them from the trace context that the caller of a request sends, and nothing in Ambit reads them from the exported copy (ClickHouse keeps them). If a rule at your receiver joins records by `trace_id`, change it before you upgrade.
- **The export cuts a string to 256 bytes, and removes a list over 8192 characters.** The values that Ambit sends are shorter, so you should see no change. A number that is not finite (NaN, infinity) is removed from the copy, and counted in `ambit_export_nonfinite_records_total` (port 8889 of the collector; the PodMonitor `ambit-otel-collector` scrapes it with `alerts.enabled`). Before, such a record made the export drop its whole batch without a count.
- **The ConfigMap of the collector has a new name.** It is `ambit-otel-collector-<10 characters>` now: the name includes a checksum of its configuration, so a configuration change always starts pods with the matching configuration. Helm removes the old ConfigMap `ambit-otel-collector` at the upgrade; the old pod keeps the configuration that it already mounted. If a script or a tool of yours reads that ConfigMap by its old name, read it by the name in the pod's `volumes` (`kubectl -n ambit-system get deploy ambit-otel-collector -o jsonpath='{.spec.template.spec.volumes}'`). With Argo CD, `ambit init` now sets `PruneLast=true` on the Application `ambit`; add it to an Application that you wrote yourself, so that the old ConfigMap is removed after the new objects are applied. `test/collector-ca-upgrade.sh` tests an upgrade that adds `tls.caSecret`.
- **A name that is listed twice, and numbers that are not finite.** The export now removes a number that is not finite also inside a list (the list goes) and next to a name that is listed twice (the record loses all its attributes in the export, as for any name listed twice), no batch is dropped for it, and a record that lost attributes for one of these two reasons is counted in `ambit_export_nonfinite_records_total`. In ClickHouse, a record that holds a session name twice loses every entry of the session names also when the record holds such a number; before, the second entry stayed. Senders of Ambit send neither.
- **`AmbitAuditCollectorDown` also fires when the Deployment is deleted,** as long as kube-state-metrics shows the Deployments of the cluster (the series `kube_deployment_status_replicas_available`). **`AmbitAuditLogsDropped` and `AmbitAuditExportFailing` no longer report an old failure counter again** after one failed scrape of the collector's metrics ([Alerts](alerts.md)).
- **New alerts** (with `alerts.enabled`): `AmbitAuditCollectorDown` (critical: the collector has no available pod for 2 minutes) and `AmbitAuditExportFailing` (warning: the export could not deliver records; ClickHouse has them). `AmbitAuditLogsDropped` now counts only what is lost for the audit trail (ClickHouse and the receiver of the collector), and it reads the metric names that the collector writes: before, it matched no real series and could never fire. If you had a rule of your own on these names, check it ([Alerts](alerts.md)).

## To the release where Dex's management API accepts only the console (0.9.0)

No manual step. The Dex pod starts again at the upgrade (its data is in Kubernetes objects, so the sign-in clients and the bootstrap account stay). Sign-ins that are in progress at that moment may need to start again, as at any restart of Dex.

- **Dex's gRPC API (port 5557) now needs the console's service account token.** Dex listens on the pod's loopback address (127.0.0.1) only, and a new container `dex-api` in the Dex pod (the Ambit image of the chart, `console.image`; 10m CPU and 16Mi memory requested, memory limit 64Mi) passes the console's calls on. The console sends a token for the audience `ambit-dex-api` from a projected volume. If you run your own admission rules, allow this container.
- **Dex's service account may create TokenReviews** (a ClusterRole and a ClusterRoleBinding named `<namespace>-ambit-dex-tokenreview`), and nothing more of the authentication API.
- **No new value.** A console that starts before the new Dex works: the old Dex does not read the token.
- **Console and Dex of the same release.** The chart upgrades both together. A console of an older release does not send the token, so it cannot start while the new Dex runs. If you set `console.image.tag` yourself, it must be 0.9.0 or later: an older image has no `dex-api-proxy` command, and the new Dex pod then does not become ready.

## To the release where the collector accepts audit records only from Ambit's own senders (0.9.0)

**No manual step** with the ClickHouse and the collector that the chart installs (`evidence.enabled`, on by default). One `helm upgrade` does all of it:

1. ClickHouse starts again once (a few seconds; the collector keeps its records in its queue meanwhile). The reason is a changed setting: the console's ClickHouse user may now make users.
2. The new console starts. It makes the Secret `ambit-otel-collector-token` (the collector's token) and the Secret `ambit-otel-collector-clickhouse` (the password of the new ClickHouse user `ambit_collector`). In the background, once ClickHouse answers, it makes every summary view run with the rights of its owner (`SQL SECURITY DEFINER`), makes the user with the right to insert into `otel_logs` and nothing else, and writes the key `ready` into the Secret.
3. The new collector pod waits for both Secrets and for that key. **A collector pod that stays in `CreateContainerConfigError` for a minute or two at the upgrade is normal**; the old pod keeps writing with the user `ambit` until the new one is ready, so the change of the ClickHouse user loses no record and writes none twice. Then the collector writes as `ambit_collector`.
4. The gateways get the token as soon as the Secret exists. The new pods of the guard, the controller, the console and the sign-in service read it from a file. A pod of the old release that still runs when the new collector takes over is refused, and the refusal is counted; the records of that pod in these seconds (up to about a minute) are lost, because the old release sends no token. The upgrade replaces these pods, and the alert `AmbitAuditSenderRefused` does not fire for a refusal that stops within about 4 minutes.

What else changes:

- **The collector's own metrics are at level `detailed`** (about 34 more series for each collector pod), because that is the level that counts a refused call.
- **A new alert, `AmbitAuditSenderRefused`** (warning), fires when the collector refused records from a sender in the last 10 minutes and this lasted 15 minutes. See [Alerts](alerts.md).
- **The console's ClickHouse user may make users** in the ClickHouse that the chart installs (`CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT` is `1`). It could already read, change and delete every table.
- **Your own admission rules:** the pods of the senders now mount the Secret `ambit-otel-collector-token` (an optional volume), and the collector mounts it as a required volume and reads two keys of `ambit-otel-collector-clickhouse` from environment variables. Both names are on the list of Ambit's own Secrets, which an MCP server may not use.
- **A `console.image.tag` of your own** must be 0.9.0 or later: an older console does not make the token, so the new collector pod never starts.

**Your own ClickHouse** (`evidence.clickhouse.external`): nothing changes at the upgrade, and the collector keeps the user that it has. The console makes its summary views run with the rights of their owner at its start (it needs one more right for that, see [Install](install.md#a-separate-user-for-the-collector)); it logs an error that names a view it cannot change. A separate user for the collector is a second, optional step, with its own order: first upgrade, then check the views, then create the user and set `evidence.clickhouse.external.collector.user` and `.passwordSecret`.

**Rolling back to 0.8.2:** `helm rollback` works; follow the controller steps of [Rolling back to an earlier chart](#rolling-back-to-an-earlier-chart) first (scale the controller to 0, delete the policy `ambit-access-log`, then roll back). The old collector does not ask for the token and writes as `ambit`, so records keep arriving. While the new collector pod still runs next to the old one (a minute at most), it refuses the records of a sender that no longer sends a token, and those records are lost. The user `ambit_collector` stays in ClickHouse and is not used. The summary views keep `SQL SECURITY DEFINER`, which the old console can use. The two Secrets stay; the next upgrade uses them again.

## To the release with ToolHive 0.80.0 (0.9.0)

This release updates ToolHive (the operator and the proxy runner images) from 0.79.1 to 0.80.0. The chart templates and the roles are the same; the CRDs change only in descriptions. If you apply the CRDs yourself (`kubectl apply --server-side --force-conflicts -f deploy/crds/`), do that step first. `ambit upgrade` does it.

- **The proxy of every image MCP server restarts once.** An open MCP session to a ToolHive-hosted server ends; the client has to start a new one. The restart starts about 20 s after `helm upgrade` has returned, and one call can fail with HTTP 500 while it runs: see [What you see while an upgrade runs](#what-you-see-while-an-upgrade-runs).
- **A request with ambiguous member names is refused.** The proxy answers HTTP 400 with the JSON-RPC error `-32600` when a JSON object holds a member name that ToolHive would read in two ways: a name that ToolHive reads as another name once letter case, `_` and `-` are ignored, a name with U+0000, or two names in one object that differ only in the letters `İ`, `ı` and `i`. Normal requests are not affected.

With Helm, use `helm upgrade --reset-then-reuse-values` (`ambit upgrade` does): `--reuse-values` keeps the ToolHive image tags of the old release, so the operator and the proxies would stay on 0.79.1.

`helm rollback` to the previous release works.

## To the release where `ambit check` lists workloads made from ToolHive objects that use Ambit's own Secrets (0.9.0)

No Helm value changes. `ambit check` has a new health check, H11. It lists each Deployment or StatefulSet made from a
ToolHive object that uses one of Ambit's own Secrets: its namespace, the ToolHive object it was made from, and the Secret
name. `ambit upgrade` prints the same list as a warning before the question. The check needs `list` on Deployments and
StatefulSets in all namespaces. It reads only metadata and pod templates, never Secret data, and prints no Secret value.
A workload is listed when its pod template uses an Ambit Secret as an environment variable, `envFrom`, an image pull
Secret, a Secret volume or a projected Secret source, or a volume type that hands a Secret to a node plugin. The check
matches Secrets by name in every namespace; the admission policy `ambit-toolhive-workload-secrets` uses the same rule in
the namespaces of its `namespaceSelector` only. H11 is a warning and does not change the exit code; without such a
workload, or without ToolHive, it passes with no error.

## To the release where the chart refuses an empty gatewayNamespaces (0.9.0)

Read this if you use `helm upgrade --reuse-values` (plain Helm, not `ambit upgrade`) from a release before 0.8.0, or if your values set `agentgateway.rbac.gatewayNamespaces` to an empty list.

- **The chart refuses an empty or unset `agentgateway.rbac.gatewayNamespaces`** while the agentgateway RBAC is on (`agentgateway.rbac.create` is true or not set) and the subchart makes its service account (`agentgateway.serviceAccount.create` is true or not set). With no list the subchart binds the controller's deployer role in every namespace, and Ambit's admission policies, which name Ambit's namespaces, do not cover the namespaces of its gateways. In 0.8.x the chart only warned (the notes and check P14). The render stops with a message that names the value, so nothing changes in the cluster.
- **Why plain `helm upgrade --reuse-values` hits it.** It reuses the values that the old release ran with, and a release before 0.8.0 has no list. `helm upgrade --reset-then-reuse-values` and `ambit upgrade` start from the new chart's defaults, so they get `[ambit-system]` unless your values set the list to empty or `null`.
- **To fix it,** set the namespaces of your gateways (the list must include the release namespace): `helm upgrade ambit <chart> -n ambit-system --reset-then-reuse-values --set 'agentgateway.rbac.gatewayNamespaces={ambit-system}'`, or put `agentgateway: {rbac: {gatewayNamespaces: [ambit-system]}}` in your values file and run `ambit upgrade --reuse-values -f <that file>` (`ambit upgrade -f <file>` alone replaces all values with the file). Add the namespaces that run your own gateways. **If every namespace is what you want,** set `agentgateway.rbac.allowAllGatewayNamespaces: true` (a new value, default `false`; `--set agentgateway.rbac.allowAllGatewayNamespaces=true`). The notes of `helm install` and `helm upgrade` and check P14 then warn each time. With `agentgateway.rbac.create: false` (or no service account made by the subchart) the chart renders no such binding and asks for nothing.
- **`ambit upgrade` says it first.** When your stored values or your files set the list to empty or `null` (and `allowAllGatewayNamespaces` is not true), it prints a warning before the question, with the lines to add. A run with `--yes` prints it and goes on, and the Helm step then stops with the chart's message.
- **`agentgateway.rbac.create` and `agentgateway.serviceAccount.create` are read as the subchart reads them:** only `false` (or an empty value) turns them off, and the text `"false"` does not (on a new install, a value set to `null` removes the subchart's default, which turns it off; on an upgrade that reuses stored values the default can apply again, so `ambit upgrade` warns for `null` too). `agentgateway.rbac.allowAllGatewayNamespaces` counts only as the boolean `true`. The check of the release namespace in `gatewayNamespaces` follows the same rule. Before, it treated the text `"false"` as off.
- **Dex's and Hydra's network policies follow `agentgateway.nameOverride`.** They selected the agentgateway controller by the label `app.kubernetes.io/name: agentgateway`; with the value set, the controller could not read Dex's keys or Hydra's key list, and gateway tokens failed after a key change. They now select it by the name label that the subchart gives its pods.
- **A Hydra process that hangs is restarted.** The container `hydra` has a startup probe and a liveness probe on `/health/alive` through port 4444 (the container `hydra-public` passes the path to Hydra): the kubelet restarts the container after 6 failed probes, 10 seconds apart. The startup probe waits up to 2 minutes for a slow start. See [OAuth sign-in](oauth.md#what-runs).
- **Check P13 also looks at the grants namespace** (`<namespace>-grants`, or `connections.grantsNamespace`) when it exists: a warning when it has no Pod Security level or `privileged`.

## To the release where the controller writes the collector target of the access log (0.9.0)

This only matters if you changed the ConfigMap `ambit-access-log-base` yourself. The chart writes it; `ambit-controller` writes the access-log policies from it. If you never edited it, nothing changes.

- **`otlp.backendRef` and `otlp.protocol` are the controller's own values.** The policies always send the access log to the collector Service of the chart (`ambit-otel-collector`, port 4317) over gRPC (the port accepts nothing else). A different `frontend.accessLog.otlp.backendRef` or `otlp.protocol` in the ConfigMap is replaced. If a key is missing, the controller writes it.
- **An attribute in `frontend.accessLog.attributes.add` that reads the content of a call is left out of the policy.** This covers the prompt and the answer of a model, the arguments and the result of a tool, and the bodies of a request or a response. The list is in [Audit](audit.md#attributes-that-are-never-added-to-the-access-log). The other attributes of the base stay.
- **`targetRefs` of `ambit-access-log` is the Gateway `ambit`.** If you edited the base to aim the policy at another Gateway, the controller replaces it and says so in the annotation; the policy of the front door (`ambit-public-access-log`) was always written by the controller.
- **An attribute that reads a credential is left out too.** This covers the headers `authorization`, `proxy-authorization`, `cookie`, `set-cookie` and `x-api-key` (except the tests and the 10-character cut the chart uses), `upstreamCalls`, `source.connectHeaders` and `unredacted()`. The list is in the same section of [Audit](audit.md#attributes-that-are-never-added-to-the-access-log).
- **After a restart, a missing policy is written with the mode in force.** If the access-log policy is missing when the controller starts, it is written with the mode and the rules version that `ambit-access-mode` publishes (an audit-only install keeps `audit`), without the audit and refusal fields. The steps of the controller write the rest.
- **The change is visible.** The policies `ambit-access-log` and `ambit-public-access-log` carry the annotation `ambitproject.dev/access-log-base-changes`, with one entry for each key that was replaced, refused or ignored (`kubectl -n ambit-system get agentgatewaypolicy ambit-access-log -o jsonpath='{.metadata.annotations}'`). The controller log says it once for each change. A base as the chart writes it has no annotation.

## To the release with newer versions of the OpenTelemetry Collector and Valkey (0.8.2)

No value changes. The collector pod and the Valkey pod restart once.

- **OpenTelemetry Collector 0.161.0 → 0.167.0.** While the collector restarts (a few seconds), the senders retry their audit records for a short time, so a few records can be lost, as in every collector restart. The chart now turns off the batching that the ClickHouse exporter of this version
  enables by itself, so the batching and the retry queue behave as before (the `batch` processor sends after 2 seconds or at 8,192 records; the retry queue
  holds up to 64 MiB). The table `otel_logs` keeps its columns, and a table that exists is not changed. A new install creates it with a higher compression level
  (ZSTD(3) instead of ZSTD(1)).
- **Valkey 9.1.2 → 9.1.5.** The bundled Valkey keeps nothing on disk, so the restart loses the budget counts of the current minute and the
  current day, once (the same as in the 0.7.1 upgrade), and an OAuth sign-in that is in progress must start again. With your own Valkey
  (`limits.valkey.external`), nothing changes.

`helm rollback` to 0.8.0 works. It restarts the bundled Valkey pod once more, with the same loss of counts and sign-ins in progress.

## To the release with agentgateway v1.8.1 and Gateway API v1.7.0 (0.8.2)

Upgrade the dependency CRDs first, then `ambit-crds`, then `ambit`, as always; `ambit upgrade` does all three in this order. If you apply the CRDs yourself
(`kubectl apply --server-side --force-conflicts -f deploy/crds/`), do that step first: this release needs the **Gateway API CRDs v1.7.0** (the standard install, was
v1.6.2) and the agentgateway CRDs v1.8.1 (was v1.7.0). The gateway pod restarts once. No Secret changes; one Ambit value is removed (`agentgateway.agentgatewayModels.enabled`) and one default is added (`agentgateway.controller.extraEnv.AGW_BACKEND_REF_GRANT_MODE`, below).

- **`agentgateway.agentgatewayModels.enabled` is removed.** The model API is always on in agentgateway v1.8; a value that is still set is ignored.
- **Bedrock.** agentgateway v1.8 calls the native Bedrock endpoints. The AWS role of a `bedrock` provider needs `bedrock:InvokeModel` and
  `bedrock:InvokeModelWithResponseStream` (see [Providers](providers.md)); a role that allows only the `Converse` actions is not enough. Some requests can still use Converse, and the native endpoints differ from it in some features: read the Bedrock part of the [agentgateway v1.8.0 release notes](https://github.com/agentgateway/agentgateway/releases/tag/v1.8.0) before you upgrade a gateway that serves Bedrock models.
- **Gateway metrics.** The `tool` and `model` labels of agentgateway's metrics keep at most 1,000 distinct values; MCP request metrics have a new `outcome` label.
- **A ReferenceGrant is required for cross-namespace backend references of policies.** The chart sets `AGW_BACKEND_REF_GRANT_MODE=route-and-policy` on the agentgateway controller, so a policy that refers to a Service in another namespace needs a `ReferenceGrant` there, as a route always did. Ambit's own policies stay in the release namespace. Ambit needs a grant only for a webhook in another namespace (`llm.promptGuard.webhook.namespace`): create the `ReferenceGrant` described in [Concepts](concepts.md), or the gateway refuses prompts with an error. A policy of your own that refers across namespaces needs one as well. With `helm upgrade --reset-then-reuse-values` (and `ambit upgrade`) the new default is applied. With `helm upgrade --reuse-values` it is not: add `--set agentgateway.controller.extraEnv.AGW_BACKEND_REF_GRANT_MODE=route-and-policy`.
- **An open MCP session stops working while the servers of the gateway differ from those at its start.** In agentgateway v1.8, after a `Server` is created or deleted, the next request of a session that started before gets HTTP 404 `session not found`; the client has to start a new session, as the MCP specification says (in v1.7 an open session went on). A client that does not do this must be restarted or reconnected.
- **A denied tool is answered `unknown resource`, on a server the person may use and on one the person may not use.** The aim of issue [#949](https://github.com/craftsman-apps/ambit/issues/949) is one answer for an unknown server name, an unknown tool and a denied tool.
- **Host names are matched without regard to letter case.** agentgateway v1.8 serves a request for `AUTH.example.com` on the route of `auth.example.com`. The chart's rate-limit buckets and refusal reasons
  now compare the host in lower case, so such a request counts in the same bucket as the lower-case name.
- **The raw session ID stays out of the log.** agentgateway v1.8 adds the standard log attribute `agentgateway.session`. The chart's access-log policy removes it
  (as it does `mcp.session.id`), and the collector deletes it if an older policy is still in force during an upgrade. The audit record keeps `ambit.session.client` and
  `ambit.session.mcp`, the 16-character hashes, as before.

The upgrade was tested from the 0.8.0 tree with two gateway replicas under steady MCP traffic (`test/upgrade.sh agentgateway v1.8.1`): 126 MCP `initialize` requests during the upgrade, none failed, and the rollback left a working install. Apply the
agentgateway CRDs of 0.8.0 again, and leave the Gateway API CRDs at v1.7.0: Gateway API's own admission policy refuses a downgrade of its CRDs, and v1.7.0 works with agentgateway v1.7.0.

## To the release with ToolHive 0.79.1 (0.8.2)

Upgrade the dependency CRDs first, then `ambit-crds`, then `ambit`, as always; `ambit upgrade` does all three in this order. If you apply the CRDs yourself
(`kubectl apply --server-side --force-conflicts -f deploy/crds/`), do that step first: this release needs the ToolHive CRDs 0.79.1 (was 0.51.4). The `MCPServer` CRD
(`toolhive.stacklok.dev/v1beta1`) only gains the optional field `spec.instructions`; the served versions are the same. No value changes and no Secret changes. The ToolHive
operator pod restarts once, and so does the proxy pod of every MCP server that runs from an image.

- **The operator makes the StatefulSet and the Services of an MCP server.** Before, the proxy of the server made them. Now the operator makes the StatefulSet (without replicas at first)
  and the Services `mcp-<server>` and `mcp-<server>-headless`, and the proxy then fills in the pod template. The objects of a server that runs before the upgrade keep their owners and are not made again.
- **The operator refuses to change a workload that it does not own.** If a StatefulSet or Service with the name of an `MCPServer`'s child exists and has another owner (or none), the `MCPServer`
  has the phase `Failed` with the reason `ResourceNotOwned`. Delete the object that is in the way; the operator then makes its own. Do not let a GitOps tool delete or take over the StatefulSets and Services
  that the operator makes (they carry an owner reference to the `MCPServer`).
- **The proxy has a narrower Role.** The account `<server>-proxy-runner` may now only get, watch and patch its own StatefulSet, get, patch and delete its two Services, read pods, and attach to the pod `<server>-0`.
  It can no longer create objects, read pod logs or read ConfigMaps. Ambit's admission policies `ambit-mcpserver-proxy-accounts` and `ambit-mcpserver-secrets` apply to the proxy's patches as before.
- **Open MCP sessions of an image server end** when its proxy pod restarts (a few seconds; HTTP 404 or the error "Session not found"); the client starts a new session. A request that arrives while the proxy is replaced can fail once (HTTP 500).
- **Rollback.** `helm rollback` to 0.8.0 brings back ToolHive 0.51.4; apply the 0.8.0 ToolHive CRDs again first. The servers that ran before the upgrade keep working after the rollback.

The upgrade was tested from the tree with ToolHive 0.51.4 with two stdio servers and one streamable-http server running (`test/upgrade.sh toolhive 0.79.1`): every `MCPServer` stayed `Ready` (none was `Failed`), their StatefulSets and Services kept their owners, 162 `initialize` requests during the upgrade gave one HTTP 500, and an MCP session that was open before the upgrade ended, as described above. The rollback left a working install.

## To the release where ToolHive workloads may not use Ambit's own Secrets (0.8.2)

Two new admission policies cover Ambit's namespaces (the release namespace, the grants namespace, `agentgateway.rbac.gatewayNamespaces` and the ToolHive operator's `allowedNamespaces`). No value changes, and nothing changes for the objects that Ambit makes: it sets none of the refused fields and uses none of the refused kinds.

- **`ambit-toolhive-workload-secrets`: the ToolHive operator and the proxy accounts** (`<server>-proxy-runner`) may no longer write a workload (Deployment, StatefulSet, DaemonSet, ReplicaSet, Job, CronJob or Pod) that uses a Secret that Ambit uses itself, as an environment variable, `envFrom`, a Secret volume, a projected Secret source or an image pull Secret, nor a service account that lists one in `imagePullSecrets` or `secrets`. It is the same list of Secrets as for the StatefulSet of an MCP server (`ambit-mcpserver-proxy-accounts`). If a ToolHive object of yours in Ambit's namespaces asks for one of Ambit's own Secrets, the operator's write is refused and the object shows the error; use a Secret of your own. Other Secrets and `spec.secrets` of an `MCPServer` are not affected.
- **`ambit-toolhive-secret-refs`: an `MCPServer` may not set** `spec.sessionStorage.passwordRef`, `spec.sessionStorage.tls.caCertSecretRef`, `spec.resourceOverrides.proxyDeployment.imagePullSecrets`, `spec.oidcConfigRef`, `spec.externalAuthConfigRef`, `spec.authServerRef`, `spec.webhookConfigRef` or `spec.telemetryConfigRef`. If you created `MCPServer` objects in Ambit's namespaces yourself with these fields, the policy now refuses changes to them: such an object keeps running, and its metadata may change, but its spec may not until you remove the field.
- **These ToolHive kinds are now refused in Ambit's namespaces:** `EmbeddingServer`, `MCPExternalAuthConfig`, `MCPOIDCConfig`, `MCPRegistry`, `MCPRemoteProxy`, `MCPServerEntry`, `MCPTelemetryConfig`, `MCPWebhookConfig` and `VirtualMCPServer`. Objects made before the upgrade keep running and may change metadata only. `MCPGroup`, `MCPToolConfig`, `MCPAuthzConfig` and `VirtualMCPCompositeToolDefinition` are not affected.
- **Workloads that already exist.** A Deployment or service account that the operator made before the upgrade for such an object stays as it is; the policy refuses the operator's changes to it, so it is not updated either. Delete the ToolHive object that asked for one of Ambit's own Secrets.
- **Argo CD or Flux** that applies such an object to one of these namespaces gets the refusal on the next sync of a change. Run those objects in a namespace that is not one of Ambit's, or remove the refused fields.
- **An `MCPServer` without a `spec`** (the CRD does not require one) no longer makes the policy `ambit-mcpserver-pod-settings` fail; the operator's updates of it, such as removing a finalizer, pass.
- **Rollback.** `helm rollback` removes both policies.

The upgrade was tested from 0.8.0 with a stdio, an SSE and a streamable HTTP server running (`WA_PREVIOUS=0.8.0 test/workload-accounts.sh`): all stayed `Ready`, and the refusals above hold after it.

## To the release with the admin proxy of OAuth sign-in (0.8.2)

This applies only when OAuth sign-in (`oauth.enabled`, experimental) is on. No value and no Secret changes, and the database is not
changed.

- **Hydra's admin API listens inside its pods only.** A new container, `hydra-admin`, in the `ambit-hydra` pods serves port 4445 (the
  Service `ambit-hydra-admin` and its network policy stay as they are) and passes a call on only with the service account token of
  `ambit-auth` or the console. `ambit-auth` and the console send it. A tool of your own that called `ambit-hydra-admin:4445` now gets
  `401`: use `kubectl -n ambit-system port-forward pod/ambit-hydra-0 4446` for a task by hand. Hydra's pods must reach the Kubernetes
  API (they check the tokens there): a network policy of your own that limits what leaves the namespace must allow that.
- **During the upgrade, for about a minute, a sign-in that is in progress can fail once.** While the old and the new pods run side by
  side, an old `ambit-auth` pod sends no token, and a new Hydra pod answers it with `401`. The person starts the sign-in again from the platform. Platforms that are connected keep working: they
  refresh their tokens on Hydra's public port, which does not change.
- **Two sign-ins of the same platform in one browser now both finish.** A sign-in that started before the upgrade still finishes.
- **After the upgrade, check that every `ambit-hydra` pod was replaced:** `kubectl -n ambit-system rollout status statefulset/ambit-hydra`
  must finish, and `kubectl -n ambit-system get pods -l app.kubernetes.io/name=ambit-hydra -o
  'custom-columns=POD:.metadata.name,CONTAINERS:.spec.containers[*].name'` must show `hydra-admin` for each pod. A pod that was not
  replaced still runs the 0.8.0 settings.

`helm rollback` to 0.8.0 works and loses nothing.

## To the release where the gateway presents a client certificate to the capture receiver (0.8.2)

Only for installs with `capture.enabled: true`. Nothing to do, and no new Helm value. `ambit-capture` now takes a connection only with a client certificate that the console's capture CA signed, and the gateway presents one. The console makes it as the new Secret `ambit-capture-client` (the same CA as the certificate of `ambit-capture`; the console renews it 30 days before it ends, and makes it again when it makes a new CA). The `AgentgatewayPolicy` `ambit-capture-tls` names it (`backend.tls.mtlsCertificateRef`), and the pod `ambit-capture` mounts the ConfigMap `ambit-capture-ca`. The admission policy `ambit-capture-keys-writer` lets only the console write the new Secret.

- **Order during the upgrade.** The new `ambit-capture` pod already asks for the certificate, and the console pod that makes the Secret starts at the same time. Until the Secret exists the gateway has no certificate to present: either agentgateway does not attach the policy (the controller then writes no tracing block and a window says "not capturing"), or the receiver refuses the connection. In both cases nothing is stored without the certificate. This usually lasts less than a minute. If the controller log says that agentgateway did not attach the policy in time, it lasts until the retry time that the log names.
- **Windows that are active during the upgrade lose the calls of those seconds.** The calls are in the audit trail and the loss check shows them as lost; their content cannot be read later. Start the upgrade outside a window you cannot afford to lose calls in.
- **If capture stays at "not capturing" after the upgrade,** read `kubectl -n <namespace> get secret ambit-capture-client` (it must exist) and the status of the policy: `kubectl -n <namespace> get agentgatewaypolicy ambit-capture-tls -o yaml` (`Accepted` and `Attached` must be true). A policy that cannot read the Secret is not accepted.

## To the release where a capture window counts 32 bytes for each row (0.8.2)

Nothing to do. `capture.maxBytesPerWindow` counts the sealed bytes of a window and a fixed cost for each row. Before 0.8.2 the cost was 128 bytes for each row; it is 32 bytes now, which is close to what a row takes on disk (about 29 bytes, see [Performance](performance.md#storage-per-call)). **Windows that exist at the upgrade stop later:** the console counts the rows that are stored again with the new cost, so a window that was close to its limit counts less now and runs on until it reaches the limit by the new count. With the same limit, a window takes about a third more calls and disk before it stops (it stopped at about 73 percent of the limit by disk use before; it stops at about 100 percent now). If your disk was sized to the old stop point, lower `capture.maxBytesPerWindow` by the same share.

## To the release with a stricter access-log base (0.8.2)

This only matters if you changed the ConfigMap `ambit-access-log-base` yourself. The chart writes it; `ambit-controller` reads it and writes the access-log policies from it.

- **The policies take over only the keys that the chart's base has:** `targetRefs`, and in `frontend.accessLog` the attributes to `add` and `remove`, and `otlp.protocol` and `otlp.backendRef`. Any other key in `spec.yaml` (for example a `frontend.tracing` block, or `otlp.url`) is not written into a policy. The controller log says once per change which keys it ignored (`the access-log base has keys the controller does not write into the policy`), at error level and without the values. There is no supported way to add a tracing block: capture windows are the only way that content leaves the gateway. A hand edit of the base is also replaced by the chart's text at every `helm upgrade`.
- **A service account of the Ambit namespace can no longer write the ConfigMap.** An admission policy (`ambit-access-log-fence`) refuses create, update and delete of `ambit-access-log-base` for every service account of the release namespace, whatever its name (the ones of Ambit, and the ones of other components that run there). Helm, a person and a CI or GitOps account of another namespace are not affected. Change the base through the chart (`helm upgrade`), not by hand. Write access to ConfigMaps in the Ambit namespace is admin access: a person who has it can change what the gateway records.

## To the release with checks for the OTLP export (0.8.2)

This only matters if you turned on `evidence.export.otlp` (the copy of the audit records for your monitoring). If it is off, nothing changes.

- **Helm refuses an export endpoint that the collector cannot use.** With `grpc`: a value that is not `host:port` with a port number (`siem.example.com` is refused; `siem.example.com:4317` and `[::1]:4317` are accepted; an IPv6 zone ID is refused). With `http`: a value that is not an `http://` or `https://` address, such as `siem.example.com:4318`. Before, such an install rendered, but the collector did not start, so the path to ClickHouse stopped too.
- **The export now empties more fields of each record.** The severity text, the event name, the name, version and schema URL of the scope, the schema URL of the resource and the counts of dropped attributes are empty in the copy. The time, the severity number, the trace and span IDs and the flags stay. If a rule or a dashboard at your receiver reads one of the emptied fields (for example the scope name), change it before you upgrade. The list is in [The other fields of a record](audit.md#the-other-fields-of-a-record).
- **A value under a listed field name must be a string, a number or a boolean** (`jwt.groups` and `ambit.promptGuard` may also be a list of strings). Any other value is removed from the copy. Ambit's own senders do not send such values, so you should see no change.
- **A header Secret that does not exist no longer stops the collector.** The export then sends an empty header, and a receiver that checks it refuses the records. A CA Secret (`tls.caSecret`) that does not exist or is not valid PEM stops the whole collector in this release, and audit records are lost until it is fixed; since 0.9.0 it no longer does (see [the 0.9.0 note on the export CA](#to-the-release-where-a-wrong-export-ca-does-not-stop-the-collector-090)). Check both Secrets before the upgrade: see [Send records to your monitoring](audit.md#send-records-to-your-monitoring).

## To the release that routes only the sign-in paths Ambit uses (0.8.2)

- **Dex: only the paths that people and the CLI use are routed on the console host.** The sign-in (`/dex/auth`, `/dex/callback`, `/dex/approval`), the pages (`/dex/static`, `/dex/theme`), the discovery document, the signing keys and `POST /dex/token` work as before. Every other path under `/dex/` (for example `/dex/userinfo`, `/dex/token/introspect` and the device flow) now answers 404, and the `Range` header is removed from requests to Dex. If a tool of yours calls one of those paths, tell us in an issue. The list is in [What of Dex is reachable](install.md#what-of-dex-is-reachable).
- **Dex accepts fewer grants.** Authorization code and refresh stay; the password grant stays with local accounts and `llm.jwt.dex` or `mcp.jwt.dex`. Token exchange and the device code grant are off.
- **Dex's web port is open to fewer pods.** The private Gateway's pods, the agentgateway controller, the console and Dex's own pods reach it; other pods of your cluster get no answer. If a pod of your own reads Dex's signing keys, add a network policy of your own for it.
- **With OAuth sign-in on (`oauth.enabled`):** a new container, `hydra-public`, in the `ambit-hydra` pods now serves port 4444 (the Service `ambit-hydra-public`, the route and the network policy stay as they are), and Hydra's own public API listens on the pod's loopback address. `hydra-public` checks `POST /oauth2/token` and `POST /oauth2/revoke` before Hydra, passes on only the health endpoints, the key list and the authorize front of `ambit-auth`, and answers `404` to everything else (a tool of your own that called another path of Hydra's public API on port 4444 gets `404`). `ambit-auth` also refuses `id_token_hint` on `/oauth2/auth` now, and the Gateway removes the `baggage` header on the sign-in host. A platform that uses the client authentication methods `none` or `client_secret_basic` (all that Ambit registers) sees no change. A request that carries `client_assertion`, `client_assertion_type` or `assertion`, a form of another type than `application/x-www-form-urlencoded`, a body of more than 32 KiB, or a revoked `token` that is a signed JWT with a key in its header gets `400` with `invalid_request` (`413` for the body).
- **Each refused token or revoke request is recorded** (area `oauth-token`) with the reason, the OAuth client ID when the request names one and the caller's address, never the token or the assertion. The records go to the collector when `evidence.enabled` is on (the collector's network policy now admits the `ambit-hydra` pods), and every refusal is also a line in the log of the container `hydra-public`. See [Compliance](compliance.md).
- **Hydra's pods are replaced one at a time.** The pod template changes, so Kubernetes replaces `ambit-hydra-1`, waits until it is Ready, and only then replaces `ambit-hydra-0`; a pod is Ready when Hydra answers `/health/ready` (the database included) through `hydra-public`. With the default of two replicas one pod serves all the time. With `oauth.hydra.replicas=1` the one pod is replaced, and token requests get `503` until the new pod is Ready. The kubelet's probes and Hydra's health endpoints work through `hydra-public`: a tool of your own that called Hydra's health endpoints on port 4444 sees no change; `kubectl port-forward pod/ambit-hydra-0 4443` shows Hydra's own port for a task by hand.
- **The `hydra` container has no probe of its own any more** (the kubelet can reach only the pod's own address, and Hydra no longer listens there). A Hydra process that stops is restarted; one that hangs makes the pod not Ready.

`helm rollback` to 0.8.0 works and loses nothing.

## To the release with a wider token Secret rule and a Pod Security value (0.8.2)

Read this if you install Ambit in another namespace than `ambit-system`, use `helm upgrade --reuse-values`, or let Argo CD render the chart.

- **The token Secret rule covers the ToolHive namespaces too.** The admission policy `ambit-sa-token-secrets` (0.8.0) refused service-account token Secrets in the release namespace, the grants namespace and `agentgateway.rbac.gatewayNamespaces`. It now also covers the namespaces in `toolhive-operator.operator.rbac.allowedNamespaces`, the same list as the other workload policies. A tool of yours that makes such a Secret in one of those namespaces is refused now.
- **The chart refuses `toolhive-operator.operator.rbac.scope: cluster`** when `mcp.enabled` is true (also when the value is missing, because the ToolHive chart's own default is `cluster`). With that scope the ToolHive operator can start workloads in every namespace, outside the namespaces that Ambit's admission policies cover. The render fails with a message that names the value, so nothing changes in the cluster. `ambit upgrade` shows the same message before Helm runs. **To fix it:** set `toolhive-operator.operator.rbac.scope: namespace` and list the namespaces for MCP servers in `toolhive-operator.operator.rbac.allowedNamespaces` (it must include the release namespace). `ambit check` (P14) warns about an install that has the cluster scope. Ambit's own install paths (`ambit install`, `ambit local up`, the presets and the files of `ambit init`) never set it.
- **An empty `agentgateway.rbac.gatewayNamespaces` is not refused, but warned about.** It happens after `helm upgrade --reuse-values` from a release before 0.8.0: the agentgateway controller can then write in every namespace, and the policies that name Ambit's namespaces do not cover the namespaces of its gateways. The notes of `helm install` and `helm upgrade` and `ambit check` (P14) say so. To limit it: `helm upgrade --reset-then-reuse-values --set 'agentgateway.rbac.gatewayNamespaces={<release namespace>}'`, or put the list in the values file of `ambit upgrade -f` (`--reuse-values` stores the empty list as a value of yours, so `ambit upgrade` alone keeps it).
- **`ambit init`, `ambit install` and `ambit upgrade` with `-n <namespace>` set both lists** (`agentgateway.rbac.gatewayNamespaces` and `toolhive-operator.operator.rbac.allowedNamespaces`) to `[<namespace>]` when your values do not set them, and print a line that says so. Before, the chart refused the default list `[ambit-system]` in another namespace. A list that your values set stays as it is. Add the namespaces of your own gateways and MCP servers to the lists in your values file.
- **A new value, `connections.podSecurityLevel`** (default `baseline`), is the Pod Security level of the grants namespace when the chart cannot read the level that the namespace already has: a new namespace, or a render without access to the cluster, which is how Argo CD renders. Before, each Argo CD sync set `baseline` again and replaced a level that you had chosen. Set `connections.podSecurityLevel` in the values of the Argo CD Application to your level (`privileged`, `baseline` or `restricted`). With Helm or `ambit upgrade`, the level that the namespace has stays, as before.
- **`ambit upgrade` shows the servers that check H10 names before it asks** ([Servers with a name that ends in -proxy or -headless](#servers-with-a-name-that-ends-in--proxy-or--headless)).

`helm rollback` to the previous release works and loses nothing.

## To the release with a network policy for the agentgateway controller (0.8.2)

No value changes. The chart adds the network policy `ambit-agentgateway-controller`, and the admission policy `ambit-mcpserver-secrets` changes.

- **Port 9978 (xDS) of the agentgateway controller no longer accepts every pod.** It accepts pods with the label `gateway.networking.k8s.io/gateway-name` (agentgateway sets it on the pods of every gateway it makes) in the release namespace and in each namespace of `agentgateway.rbac.gatewayNamespaces`, and `ambit-controller` and the console. A pod that connects to port 9978 without that label is blocked after the upgrade. If `agentgateway.rbac.gatewayNamespaces` is empty or unset (for example after `helm upgrade --reuse-values` from a release before 0.8.0), the policy admits gateway pods from every namespace: set the list to the namespaces that run your gateways. No other part of the chart connects to it. Your cluster needs a network plugin that enforces NetworkPolicy; with another plugin nothing changes. The ports 9092 and 9093 stay open.
- **A projected service account token with an `audience` is refused** in the `StatefulSet` of an MCP server's proxy account (`ambit-mcpserver-secrets`). ToolHive sets no audience, so servers that Ambit starts are not affected.

To check after the upgrade, ask for the port from a pod without the label: the connection has to time out (`kubectl -n ambit-system run probe --rm -it --restart=Never --image=curlimages/curl -- curl -m 5 -s -o /dev/null -w '%{time_connect}' http://<pod address of ambit-agentgateway>:9978/` prints `0.000000`).

## To the release with network policies in every mode (0.8.2)

No value changes. The upgrade changes the chart's admission policy `ambit-mcpserver-proxy-accounts` and what `ambit-controller` does with the network policies of image `Server`s.

- **`ambit-controller` writes the policy `ambit-mcp-server-<name>` of each image `Server` first, in every mode.** Before, audit-only mode and a change of access rules that waited for the access log or for the gateway also held back the policies, so after an upgrade a `streamable-http` or `sse` server could stay closed until the change was active.
- **A refused write of one policy marks only its `Server`.** The condition `Ready` of that `Server` says `ApplyFailed` and names the policy; access rules still become active, and other `Server`s are not affected.
- **A `Server` that gets a `url`, or is refused, loses its `MCPServer` and its policy.** Before, both stayed, and the pods of the old image kept running. If you change an image `Server` into a remote `Server`, its pods stop.
- **The pod template of an MCP server's StatefulSet must carry `toolhive: "true"`** when the proxy account of the server writes it (`ambit-mcpserver-proxy-accounts`). ToolHive sets the label on every server it starts, so servers that Ambit starts are not affected. A StatefulSet that you made yourself without the label, and that a proxy account changes, is refused until the new template has it.
- **Approving a request checks the server name rule again.** A request that was made before the upgrade, or with kubectl, for a server that runs from an image with `streamable-http` or `sse` and has a name that ends in `-proxy` or `-headless` is refused at approval (field `serverName`). The request cannot be changed: deny it, and ask the requester to make a new request under another name. See [Servers with a name that ends in -proxy or -headless](#servers-with-a-name-that-ends-in--proxy-or--headless).

- **A `Server` whose environment takes a value from a Secret that Ambit uses itself stops on upgrade.** `ambit-controller` removes its
  `MCPServer` (its pods stop) and its network policy, and its `Ready` condition says `SecretRefused` with the name of the Secret. The
  list is in [Presets](presets.md#run-a-server-from-an-image): the Secrets that Ambit makes (such as `ambit-console-keys` or the names
  that start with `ambit-capture-`) and every Secret that your values name (certificates, database passwords, the OAuth Secrets, the
  GitOps key, the notification address). The chart passes the names from your values to the console and the controller in
  `AMBIT_OWN_SECRETS`. **Before the upgrade, find such servers** with one command and compare the names it prints with that list:
  `kubectl -n ambit-system get servers.ambitproject.dev -o jsonpath='{range .items[*]}{.metadata.name}{"\t"}{.spec.env[*].secretKeyRef.name}{"\n"}{end}'`.
  **To fix one:** copy the value into a Secret with another name (a Secret of your own, such as `crm-token`), change `spec.env` of the
  `Server` to that Secret (or remove its file from Git and add it again), and the server starts again. A request that waits for an
  approver and names such a Secret is refused at approval (field `env`): deny it, and ask for the server again with another Secret.

`helm rollback` to the previous release works and loses nothing. After a rollback, a `Server` that 0.8.2 refused (`SecretRefused`)
runs again with that Secret: fix its `spec.env` before you roll back.

## To the release with a tighter namespace policy (0.8.0)

- **Each MCP server that runs from an image now accepts connections only from its own proxy pod.** The chart has two network policies for the pods of ToolHive: `ambit-mcp-servers` (the proxy pods: the Gateway, `ambit-controller` and `ambit-console` on port 8080, and no other pod) and `ambit-mcp-servers-backends` (the pods that run the images: no pod). `ambit-controller` adds one policy for each image `Server`, `ambit-mcp-server-<name>`, that admits the proxy pods of that server to its pods (the `mcpPort` of a `streamable-http` or `sse` server; a `stdio` server needs no network path). Before, every proxy pod could reach every other proxy pod and every server pod. During the upgrade, a proxy cannot open new connections to its `streamable-http` or `sse` server pod until the new `ambit-controller` has written the policies and your network plugin enforces them (whether a connection that is already open continues depends on the plugin); `stdio` servers are not affected. Network policies act only with a network plugin that enforces them. An `MCPServer` of your own in the release namespace (not made from a `Server`) that speaks `streamable-http` or `sse` needs a network policy of your own that admits its proxy pods to its server pods. Details: [Network of MCP servers](install.md#network-of-mcp-servers).
- **Service accounts can no longer create or change service-account token Secrets** in the release namespace, the grants namespace and the namespaces in `agentgateway.rbac.gatewayNamespaces` (admission policy `ambit-sa-token-secrets`). If one of your own tools makes or changes such a Secret there, it is refused now (two Kubernetes cleanup controllers in kube-system may still change one). People with their own Kubernetes access are not affected.
- **The agentgateway controller writes only in the release namespace.** The chart sets `agentgateway.rbac.gatewayNamespaces` to `[ambit-system]`. Change it if Ambit is installed in another namespace; the chart refuses a list that lacks the release namespace. With `helm upgrade --reset-then-reuse-values` the new default is applied. With `helm upgrade --reuse-values` it is not: add `--set 'agentgateway.rbac.gatewayNamespaces={<release namespace>}'`. With `ambit upgrade -n <namespace>` (0.8.2 and later), the CLI sets the list to `[<namespace>]` when your values do not set it; with an older CLI, put `agentgateway: { rbac: { gatewayNamespaces: [<release namespace>] } }` in the values file (`-f`). Gateways of your own in other namespaces then stop working; add their namespaces to the list.

- **The release namespace and the grants namespace get a Pod Security level.** `ambit upgrade` sets the label `pod-security.kubernetes.io/enforce=baseline` on the release namespace (after `ambit-crds`, before `ambit`) unless the namespace already has that label; the chart sets it on the grants namespace unless that namespace already has one. With Helm only, run `kubectl label namespace <release namespace> pod-security.kubernetes.io/enforce=baseline` once. `ambit upgrade --dry-run` says that it would set it. Pods that run now keep running; a pod that a controller creates later must pass `baseline` (no privileged container, host namespace, host port, `hostPath` volume or added capability). The CLI prints the running pods that the level would refuse. Your own workloads in the namespace that need more: see [Pod Security and service accounts](install.md#pod-security-and-service-accounts).
- **Six admission policies limit which service accounts workloads can run as** (`ambit-mcpserver-pod-settings`, `ambit-router-scale-only` with the LLM router on, `ambit-component-accounts`, `ambit-workload-host-settings`, `ambit-mcpserver-proxy-accounts`, `ambit-mcpserver-secrets` with `mcp.enabled`). They refuse a service account of the release namespace, the grants namespace, `agentgateway.rbac.gatewayNamespaces` or the ToolHive operator's `allowedNamespaces` that sets `serviceAccount`, `podTemplateSpec` or `volumes` on an `MCPServer`, that changes more than `spec.replicas` of `ambit-router` (the Ambit controller only), that starts a workload as the service account of an Ambit component, or that starts a workload with a privileged container, a host namespace, a host path, a host port or an added capability, and the account that ToolHive makes for an MCP server's proxy may create only that server's own StatefulSet (running as `<server>-sa`, with no PersistentVolumeClaim volume, its own pod labels and annotations, and the Secret keys that the `MCPServer` names in `spec.secrets`), its two Services (which select only that server's pods) and attach to its pods. This includes the pods that agentgateway and ToolHive make for gateways and MCP servers of your own: if one needs a host setting (for example a `hostPath` volume for the SPIRE socket), its controller can no longer create or update it. Use the SPIFFE CSI driver instead, or run it in a namespace that is not one of Ambit's (this holds for an `MCPServer` of your own that sets its own `serviceAccount`, a volume claim, other pod labels or annotations, or a Secret volume as well). People, Argo CD and Flux in other namespaces, and the `kube-system` controllers are not affected. Ambit's own components are not affected either. Details and the list of accounts: [Pod Security and service accounts](install.md#pod-security-and-service-accounts).

### Servers with a name that ends in -proxy or -headless

**What happens.** A `Server` that runs from an image and speaks `streamable-http` or `sse` makes ToolHive create two Services for it, `mcp-<name>` and `mcp-<name>-headless`, and the ToolHive operator makes a third, `mcp-<name>-proxy`, for every server. A server named `docs-proxy` would make a Service named like the proxy Service of the server `docs`. The admission policy `ambit-mcpserver-proxy-accounts` therefore refuses the Services of a server whose name ends in `-proxy` or `-headless`. After the upgrade, such a server does not start again: the proxy of the server fails when it restarts, and the `MCPServer` stays without its Services. `stdio` servers and servers that you add by URL are not affected: ToolHive makes the Services `mcp-<name>` and `mcp-<name>-headless` only for `streamable-http` and `sse`, and a `stdio` server makes only `mcp-<name>-proxy`, which no other server's name can make once the names above are refused. A server that runs now keeps running until its proxy restarts.

**How to see it.** `ambit check` (check H10, health group) names each affected `Server`. From 0.8.2, `ambit upgrade` runs the same check and shows the names, with the link to this section, before it asks `Upgrade?` (also with `--dry-run`). Before the upgrade, `kubectl get servers.ambitproject.dev -n ambit-system` shows the names, and the `image` and `transport` fields of the ones to look at.

**How to fix it.** Create the server again under another name, then delete the old one: in the console, request the server again with a name that does not end in `-proxy` or `-headless` (the console no longer proposes such a name; for example "Jira Proxy" becomes `jira-proxy-k3x9`) and, after approval, delete the old one with `kubectl -n ambit-system delete servers.ambitproject.dev <name>` (or remove its file from Git). Update the access rules that name the server. A request for such a name that is already waiting (made before the upgrade, or with kubectl) is refused when an approver approves it: the error names the field `serverName`. Deny it and ask for a new request under another name.

## To the release with session fields in the audit record (0.8.0)

Read this before you upgrade from 0.7.x or older. There is no CRD field change for this. After the upgrade, do the steps in [After the upgrade: older session IDs](#after-the-upgrade-older-session-ids).

- **Each call record gets two session labels and a request size** (`ambit.session.client`, `ambit.session.mcp`, `ambit.request_bytes`). Each session ID is stored only as a hash. See [Session fields in the record](audit.md#session-fields-in-the-record).
- **The gateway no longer writes the plain MCP session ID to its log.** Ambit 0.7.1 and older wrote it in every gateway log line (the pod log), with `evidence.enabled` on or off. Now the gateway writes only the first 16 hex characters of its SHA-256 hash, and the field `mcp.session.id` is gone. With `evidence.enabled: false` the chart adds a small policy, `ambit-session-log`, for this. Nothing to do for it.
- **During the upgrade, no plain value of the new fields is stored.** The gateway makes the hash, so even the old collector pod gets only hashes. Until the controller writes the new access-log policy (seconds, up to about a minute), the old policy still writes `mcp.session.id`. Audit records written before the upgrade (and in that time) still hold the plain MCP session ID in `mcp.session.id`; only records written after the upgrade hold the hashed value.
- **Audit-only mode has three attributes less for the rules.** The three new fields use three of the 64 attributes of the access-log policy. A cluster that used nearly all of them gets the condition `AuditTooLarge` on its AccessRules after the upgrade and enforces the rules, which is the safe side. See [Turn Ambit on without blocking anyone](guides/audit-only.md).

Upgrade `ambit-crds` first, then `ambit`, as always; `ambit upgrade` does both in this order.

### After the upgrade: older session IDs

**Older audit records and gateway logs can hold MCP session IDs as plain text.** Ambit 0.7.1 and earlier wrote the gateway's MCP session ID to the gateway's pod log, and, with `evidence.enabled: true`, stored it in `mcp.session.id` of the ClickHouse table `otel_logs`. 0.8.0 writes only a hash. The older records keep the plain value until the retention ends (`evidence.retention`, one year by default). Ambit changes none of your old data by itself; you run the steps below.

1. **Give each Gateway a new session key.** The old session IDs then stop working, and the gateway pods start again (a new pod has a new pod log). Every MCP client starts a new session once; Claude Code and other clients do this on their own. A tool call that is running at that moment can fail, so do it at a quiet time. Replace `<namespace>` with the namespace of Ambit (`ambit-system` in the quick start). Run every `kubectl` command of these steps against the cluster of your Ambit install (`kubectl config current-context` shows which cluster kubectl uses; add `--context <name>` if it is another one). The `kubectl wait --for=create` command needs kubectl 1.31 or newer.

   ```sh
   kubectl -n <namespace> delete secret ambit-session-key
   kubectl -n <namespace> wait --for=create secret/ambit-session-key --timeout=60s
   kubectl -n <namespace> rollout restart deployment ambit
   kubectl -n <namespace> rollout status deployment ambit
   ```

   The gateway controller makes a new key at once when you delete the Secret (the second command waits for it). The gateway pods read the key when they start, so the restart in the third command makes them use the new one; the fourth command waits for it. With the public front door (`frontDoor.enabled`), do the same for the Secret `ambit-public-session-key` and `deployment ambit-public`. Check: a client that sends an old session ID gets the answer `404 session not found`, and `kubectl -n <namespace> get pods` shows new gateway pods.
2. **Remove the plain values from ClickHouse** (only with `evidence.enabled: true`). Run this after the upgrade is finished. The statement runs in the background and rewrites the affected data, so run it at a quiet time and keep free disk space for it. It deletes `mcp.session.id` from the records, and it replaces any other plain value of `ambit.session.client` or `ambit.session.mcp` by its 16-character hash. Records that hold hashes already, and every other field, stay as they are (a plain value that has exactly 16 lowercase hex characters looks like a hash, so it stays too). Save the statement as `cleanup.sql`. The database `otel` is the default; an external ClickHouse can use another name.

   ```sql
   ALTER TABLE otel.otel_logs
     UPDATE LogAttributes = mapApply(
         (k, v) -> (k, if(k IN ('ambit.session.client', 'ambit.session.mcp') AND v != '' AND NOT match(v, '^[0-9a-f]{16}$'),
                          substring(lower(hex(SHA256(v))), 1, 16), v)),
         mapFilter((k, v) -> k != 'mcp.session.id', LogAttributes))
     WHERE mapContains(LogAttributes, 'mcp.session.id')
        OR NOT match(LogAttributes['ambit.session.client'], '^([0-9a-f]{16})?$')
        OR NOT match(LogAttributes['ambit.session.mcp'], '^([0-9a-f]{16})?$');
   ```

   ```sh
   kubectl -n <namespace> exec -i ambit-clickhouse-0 -- sh -c 'clickhouse-client --user ambit --password "$CLICKHOUSE_PASSWORD" --multiquery' < cleanup.sql
   ```

   With an external ClickHouse (`evidence.clickhouse.external`) there is no `ambit-clickhouse-0` pod: run `cleanup.sql` with your own client, with an account that may run `ALTER TABLE ... UPDATE` on the table.

   See the progress with `SELECT mutation_id, is_done, latest_fail_reason FROM system.mutations WHERE table = 'otel_logs' AND NOT is_done;` (no row left means it is finished). It is safe to run the statement again. It changes stored records: if you keep audit records for legal reasons, decide before you run it. Your own copies of the table (backups, exports to other systems) are not changed by it.
3. **Remove old gateway log lines in your log platform.** If a platform collects the pod logs of the gateway, its copies of the older lines keep the plain session IDs until its own retention ends. Ambit cannot change them.

## To the release where `evidence.retention` reaches every table (0.8.0)

Nothing to do for most installs. **The first start of the new console can remove stored rows, and this cannot be undone.** Before, a changed `evidence.retention` applied only to new rows, and only to some tables: the TTL of `otel_logs` was never changed after the collector created it, and the old rows of `ambit_calls_daily_v3` stayed on disk. Now, in the background after the summary tables are ready, the console sets the retention of `otel_logs` too, and removes the rows that are older than the retention (by more than one day) from `otel_logs`, `ambit_calls_daily_v3`, `ambit_steps_v1`, the three Savings summary tables and, with `capture.enabled`, `ambit_capture_audit_v1`. A delete finishes in minutes, longer on a large table; follow it in the `retention:` log lines, the metric `ambit_retention_purge_total` and `system.mutations`.

- If you shortened `evidence.retention` earlier and nothing seemed to change, expect the old rows to go after this upgrade (they were already past your retention). To keep them, export them first (**Settings → Evidence export**) before you upgrade.
- **If you changed the TTL of `otel_logs` by hand** (for example a longer one for a legal hold, or move rules to another volume on an external ClickHouse), the console replaces it with `evidence.retention` at the first start (`MODIFY TTL` replaces all TTL rules), and removes the rows older than that. Set `evidence.retention` to the value you want to keep before you upgrade.
- `evidence.retention` of `0s` or less (or `0`, an empty value or `null` in the Helm values) keeps everything in `otel_logs`, Usage and Sessions. The Savings tables still follow `evidence.summaryRetention`.

With an external ClickHouse the user needs `ALTER MODIFY TTL` and `ALTER DELETE` (which also covers `DROP PARTITION`); without them the console logs a warning and the old rows stay. See [Install](install.md#your-own-clickhouse-and-valkey).

## To the release with the Sessions API (0.8.0)

With `evidence.enabled`, the console creates two more ClickHouse tables and a materialized view when it starts: `ambit_steps_v1` (one row for each call), `ambit_steps_v1_mv` and `ambit_steps_state_v1`. No action is needed. Things to know:

- **The table holds personal data** (each call's email and key ID), with the retention of the raw records, `evidence.retention`. See [Audit](audit.md#where-sessions-are-stored) and [Offboarding](offboarding.md#stored-usage-data-of-the-person).
- **A one-time copy runs after the first start**: the last 30 days (or the retention, if it is shorter) are copied from `otel_logs` into the new table, one day at a time, in the background. The console logs each day and reports `ambit_steps_backfill_*` metrics. The Sessions API answers `filling: true` until it is done. The measured time is in [Performance](performance.md#sessions-list-and-replay).
- With an external ClickHouse the console user needs the rights of Usage (`CREATE TABLE`, `CREATE VIEW`, `ALTER`, `INSERT`, `SELECT`) and `SELECT` on `system.processes`. If the creation fails, the console retries.
- `GET /api/sessions` and `GET /api/sessions/{group}/{value}/{start}` are new and experimental.

## To the release with content capture and its evidence (0.8.0)

Nothing to do for most installs. Content capture is **off by default** (`capture.enabled: false`): after the upgrade nothing stores content, and the gateway sends nothing extra. Things to know:

- **A new resource, `CaptureWindow`** (`capturewindows.ambitproject.dev`). It comes with `ambit-crds`, so upgrade `ambit-crds` first, then `ambit`; `ambit upgrade` does both in this order. It does nothing while `capture.enabled` is `false`.
- **Two admission policies are installed also while capture is off** (`ambit-capture-writer` and `ambit-capture-keys-writer`). They let only the console write a capture window and the Secrets that hold a window's key. A tool of your own that writes one of those is refused. Nothing else changes.
- **New Helm values** under `capture:` (`enabled`, `retention`, `maxRetention`, `maxWindow`, `maxActiveWindows`, `maxBytesPerWindow`, `maxItemBytes`, `memoryLimitMiB`, `clickhouse.user`, `clickhouse.passwordSecret`). All have defaults; see [Install](install.md#content-capture-off-by-default). With `capture.enabled: true` (which needs `evidence.enabled: true`) the chart adds the pod `ambit-capture`, its NetworkPolicy, its ClickHouse user and its alerts. With an external ClickHouse you create that user yourself.
- **Two new ClickHouse tables, only with capture on:** `ambit_capture_v1` (the sealed content) and `ambit_capture_audit_v1` (the capture audit trail). The console creates them. They hold personal data: see [Offboarding](offboarding.md#stored-usage-data-of-the-person). The one-time copy into the Sessions table is in [the Sessions API note](#to-the-release-with-the-sessions-api-080).
- **The audit collector restarts during the upgrade**, because its configuration changes (the session fields of the note above). Audit records are best effort (see [Audit](audit.md)): a record that the gateway sends while the collector restarts can be lost, and the alert `AmbitAuditLogsDropped` can fire for a short time.
- **The audit record has one more field for capture.** A call that a capture window covered carries `ambit.capture` (the window's name). It is not sent in the OTLP export (see [Send records to your monitoring](audit.md#send-records-to-your-monitoring)).
- **The Audit log export (ZIP) changes.** `calls.csv` has two new columns at the end, `session` and `capture_window` (the name of the window that covered the call; `calls-after.csv` of the offboarding ZIP too). `capture_window` is not the `captured` of the Sessions pages, which means that a session has stored content now. The earlier columns keep their place: a script that reads the file by position keeps working, and a script that checks the number of columns does not. If capture was ever used, the Audit log ZIP also has `capture-windows.csv`, `capture-views.csv`, `capture-downloads.csv` and `capture-erasures.csv`, and the Access review ZIP has `admin-capture-activity.csv` (see [Evidence exports](compliance.md#evidence-exports)).

## To the release with the stricter local up, the Valkey memory limit and OAuth sign-in steps (0.7.1)

Read this before you upgrade from 0.7.0. There is no CRD field change in 0.7.1. Three behaviours change.

- **`ambit local up` no longer touches an older local install.** When the cluster has an install whose charts are older than the CLI, `ambit local up` stops before it applies anything, prints the installed and the CLI version and `next: ambit upgrade --local`, and exits with 1. Before, it applied its quick-start values again, which reset the settings that you had changed. **What to do:** run `ambit upgrade --local` to bring a local install to a newer version. A script that ran `ambit local up` for this must change. With the same version, with no install, or with `--chart-dir`, `ambit local up` works as before.
- **The bundled Valkey has a memory limit, so it restarts once during the upgrade.** The Valkey that the chart installs for budgets (`limits.enabled`) and for OAuth sign-in now has `limits.valkey.maxMemory` (default `96mb`) and, by default, removes the keys that expire soonest when it is full (`limits.valkey.maxMemoryPolicy: volatile-ttl`; `noeviction` is also accepted). Valkey keeps nothing on disk, so the restart loses the budget counts of the current minute and the current day, once. **What to do:** nothing, or upgrade at a time when a reset of today's budget counts does not matter. This applies to installs with `limits.enabled` on and no `limits.valkey.external`. With an external Valkey the chart changes nothing: set its `maxmemory-policy` to `volatile-ttl` or `noeviction`.
- **OAuth sign-in (experimental) has stricter steps.** This applies only when `oauth.enabled` is on. Each sign-in step is decided once, also across a restart of Valkey, and a step must be finished within 11 minutes. The request that returns to `/oauth2/auth` after the sign-in must carry the parameters of the first request unchanged (a changed parameter gets 400). The first request of a sign-in has its own limit, `oauth.rateLimit.signInStartsPerMinute` (40 a minute for each public address). **What to do:** people who are in the middle of a sign-in during the upgrade, or during a restart of the bundled Valkey, must start again from the platform. With an external Valkey (`limits.valkey.external`), keep no snapshots, or use the append-only file with `appendfsync always` (see [OAuth sign-in](oauth.md)). Raise the sign-in limit if many sign-ins come from one address.

Upgrade `ambit-crds` first, then `ambit`, as always; `ambit upgrade` does both in this order. If you use the `ambit validate` workflow, raise its image tag to `0.7.1`.

## To the release with the exact tool fingerprint (0.7.0)

Nothing to do when you upgrade for almost every server. **A few tools need approval again**, on the Servers page, once. The tool pin (its fingerprint) is now made from the numbers and the annotations as a client reads them:

- **An integer that a 64-bit float cannot hold is kept as it is.** Before, such an integer was rounded, so a change from `1234567890123456789` to `1234567890123456800` in a tool's schema (a default, a limit, an ID) was not seen as a change. A tool whose input or output schema has an integer between 9007199254740993 and 18446744073709551615 (or down to -9223372036854775808) that a 64-bit float does not hold exactly (`9223372036854775807`, the largest 64-bit integer, is one) is shown as changed after the upgrade, and stays hidden and refused until an admin approves it. Every other number counts as before, however it is written (`1.0`, `1e3`, `0.50`, `1152921504606846976`), so a tool whose schema has only such numbers keeps its approval. A decimal with more digits than a 64-bit float holds is still not told apart from its neighbours, because the gateway passes numbers on as 64-bit integers or 64-bit floats.
- **The annotations are read by their exact keys, with nothing to do.** The guard now reads the annotation keys (`title`, `readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`) as the controller and the clients do: a key that differs only in case (`READONLYHINT`) counts for no one. No pin changes for this, because the controller read the keys this way before.
- **A decimal with 16 or more digits may stay hidden.** The gateway and the controller can read such a number (for example `0.12345678901234567`) as two neighbouring floats. A tool whose schema has one is hidden after its approval, as before this release.

- **A tool name that a server lists twice is no longer taken from one of the two entries.** A name that appears twice with the same definition counts once. A name that appears with different definitions is hidden: the controller leaves it out of the server's tools (so it is not approved and not shown for approval), on a server with tool pinning on the gateway hides every entry of it (on a per-person server with pinning off nothing is compared, and entries on different pages are not), and the Server has the condition `ToolsRead=False`, reason `DuplicateToolName`, with the names. The Servers page shows the reason and the names for a shared and for a per-person server. The condition goes when the server lists the name once. When the controller cannot read the raw answer of the server (it falls back to numbers as floating-point values), a name that is listed twice is always hidden, also when both entries look the same. Nothing to do unless a server lists a name twice: then the server must be fixed.

- **A per-person server that a reader has read stays pinned.** A `Server` with `connection` was pinned only while it had approved tools, so a later read that listed nothing, failed, or gave another reason could leave its tools unchecked. `Server` status gains `toolPinningRequired`: the controller sets it at the first successful read (an empty list counts) and never clears it, and a server that has approved tools gets it at the first pass after the upgrade. From then on the guard hides and refuses every tool without an approval, and the Servers page does not say "Tool pinning off". Approval also starts when an admin chooses a reader, before any read succeeded: the console tells the controller that a reader was chosen, also when the read fails or the reader's connection cannot be used, and the server is pinned with nothing approved. **A server whose chosen reader is broken (the provider refused to renew the connection, the account is offboarded, the server URL changed) or whose vendor fails the reader shows no tools to anyone, until the account is connected again and chosen as the reader again (a connection that is made again carries no consent), or another reader is chosen**; the Servers page and `ToolsRead` (reason `ReaderCannotRead` or `ReadFailed`) say so. A server with no chosen reader still passes its tools without pinning, as before (`ToolsPinned=False`, reason `NotPinned`). **What to do before the upgrade:** look at the per-person servers that show "Tool pinning off" and have a reader. If that reader's account lists no tool of the server (for example an admin account without the vendor's product), users lose these tools at the upgrade, because the first read after it is an empty read and the server is then pinned with nothing approved. The `ToolsPinned` condition then says that the reader's account listed no tools, and nothing can be approved. Choose a reader whose account sees the tools (the next read pins them) before you upgrade, or after it. Upgrade the CRDs first (`ambit-crds`), so that the controller can write the new field.

While the controller and the guard are upgraded one after the other, a tool of the first kind may be hidden for a moment. Nothing else changes: no pin of another tool, and no setting.

## To the release with refusal reasons (0.7.0)

No action is needed. The gateway's access log gets new attributes, so the Audit page can say why a call was refused:

- `ambit.refusal` (a reason code), `ambit.limit` and `ambit.limit_group` (which Budget limit refused a 429) and `ambit.key_prefix` (the first 10 characters of an invalid key). Records from before the upgrade do not have them.
- The access log holds more attributes than before (the limit is 64 per Gateway). The controller shortens the expression of `ambit.refusal` when the lists of offboarded people and stopped agents grow large; it then writes `denied` for the refusals it can no longer tell apart. The Audit page shows `denied` as "none of the reasons Ambit can name applies".
- The console writes the prefix of each key an agent stop deletes into the key history (`agent-stop-key`, 400 days), so Audit can say which agent a later call with that key probably belongs to (a hint, for 30 days after the stop). Stops from before the upgrade have no prefix: those calls stay without an agent.
- The Audit CSV and `calls.csv` get columns at the end: `refusal`, `limit`, `limit_group`, `key_prefix`, `key_agent`. The earlier columns keep their place.
- The controller now also watches the stop list ConfigMap, so a new stop changes the access log within seconds. A failed write of the access log never holds back an offboarding or a rules change: the controller logs it and counts it in `ambit_access_log_refusal_sync_failures_total`.
- In [audit-only mode](guides/audit-only.md) each Gateway has three attributes more than before for fixed fields (`ambit.key_prefix`, `ambit.refusal` and the limit fields), so room for the `ambit.wouldRefuse` fields is smaller. A cluster that used nearly all of it gets the condition `AuditTooLarge` on its AccessRules after the upgrade and enforces the rules, which is the safe side.

See [Why a call was refused](audit.md#why-a-call-was-refused).

## To the release with the Usage summary (0.7.0)

With `evidence.enabled`, the console creates one more ClickHouse table, `ambit_calls_daily_v3`, and a materialized view, when it starts. No action is needed. Two things to know:

- **The table holds personal data**: each person's email and the ID of the key they used. It is kept for `evidence.retention` (default one year), the same as the raw records. It counts from the day the console creates it, with no backfill. See [Usage](usage.md) and [Offboarding](offboarding.md#stored-usage-data-of-the-person).
- With an external ClickHouse the console user needs the same rights as for Savings (`CREATE TABLE`, `CREATE VIEW`, `ALTER`, `INSERT`, `SELECT`). If the creation fails, the Savings page shows the error and the console retries.
- `GET /api/usage` is deprecated and is removed in the next release. Use `GET /api/usage/summary` and `GET /api/usage/breakdown`.

## To the release with the console test buttons (0.7.0)

Nothing to do when you upgrade. The MCP server page has two new buttons, **List tools** and **Call a tool**. Each press makes a key that lives at most 5 minutes, uses it once and deletes it. See [Console test keys](api-keys.md#console-test-keys). Things to know:

- **The buttons work after the controller has applied the rules once.** Right after an upgrade they can answer "the gateway is not ready" for a short time. The controller adds one rule to the MCP access policies, and publishes that it is in force.
- **One new admission policy**, `ambit-access-mode-writer`: only the controller may create or change the ConfigMap `ambit-access-mode`. If your own tool writes that ConfigMap, it is refused now.
- **A policy of your own that accepts Ambit keys by their label** must refuse test keys (`!has(apiKey.consoleTest)`). See [Console test keys](api-keys.md#console-test-keys).
- **The rules version changes once.** The controller adds a fixed tag for the test-key rule to the rules version, so after the upgrade Audit and the evidence export show one rules change with no change in your access rules.
- **The model page has a button too, "Send test call".** It needs the LLM route to be on (`llm.enabled`, with `llm.host` set; the chart then gives the console `AMBIT_TEST_LLM_URL`; with the route off the button is not shown) and a second readiness mark, `consoleTestLLM`, that the controller publishes when every model object, router line and the LLM route carry the test-key rule. Until then the button answers "the gateway is not ready". The LLM route accepts a test key on `/v1/chat/completions` only (other paths refuse it), and the Codex model-list route accepts it.
- **New values and fields.** The chart value `console.testCalls.enabled` (default `true`) turns the buttons off. The access log has the attribute `ambit.console_test`. `GET /api/audit` rows have `consoleTest`, and `calls.csv` of the evidence export has the new last column `console_test`.
- **Rolling back** to the earlier chart removes the buttons. A test key that is still alive ends by itself within 5 minutes.

## To the release with the console's port policy (0.7.0)

- **The console's main port (8080, the pages and the API) now admits only the private Gateway's pods.** The new network policy `ambit-console` does this. An ingress, an uptime check or a pod of your own that calls `ambit-console:8080` directly must go through the Gateway (the console's route), or you add a network policy of your own for it. Nothing of Ambit calls this port inside the cluster. The kubelet's health checks and `kubectl port-forward` are not limited by network policies, so they keep working. Network policies only act with a network plugin that enforces them.
- **Port 8084 (the console's metrics, with `evidence.enabled`) is now open to the cluster in every setup.** Before, it was closed when the token broker's policy selected the console and OAuth was off, so a scrape from your Prometheus failed.

## To the release with the version check of edit forms (0.7.0)

Nothing to do when you upgrade, unless a script of yours changes access rules, budgets or agents through the console API. **This is a breaking change of the API:**

- **`PUT /api/access-rules/{name}` and `PUT /api/budgets/{name}` need `version` in the body.** Read the object first and send the `version` that you read: from `GET /api/access-rules/{name}` (or the list `GET /api/access-rules`) for a rule, and from the list `GET /api/budgets` for a budget. A request without `version` gets 400 ("Reload the page ..."). A request with a `version` that is no longer the object's gets 409: someone changed the object since you read it. Both are recorded as refusals (`version-missing`, `stale-form`). `POST` (create) does not take a version.
- **A console tab that was open before the upgrade gets "Reload the page" once** when you save a rule or a budget in it. Reload the tab and make the change again.
- A save that Kubernetes refuses because the object changed while it was being saved now answers 409 (`write-conflict`) instead of 500.
- **`PATCH /api/agents/{name}` needs `version` in the body** (the same rule; for the name, platform, scope and app connections of an agent). Read the agent first with `GET /api/agents/{name}` and send its `version`. A console tab that was open before the upgrade gets "Reload the page" once when you save an agent in it.
- **`POST /api/servers/{name}/approve-tools` needs `toolsVersion` in the body.** Read the server first and send the `toolsVersion` of `GET /api/servers` (or of `GET /api/servers/{name}`) that you read, after you looked at the changed tools. A request without it (or with no valid JSON body) gets 400; a request whose `toolsVersion` is no longer the server's (the tool definitions changed after you read them) gets 409, and nothing is approved. Both are recorded as `tools-approve-refused`, with the person and the reason (see [Refusal records](compliance.md)). A script that approved with an empty body must read `toolsVersion` first.
- **A console tab that was open before the upgrade gets "Reload the page" once** when you click **Approve changed tools** in it.

See [Refusal records](compliance.md) for the reasons.

## To the release with the approval screen (0.7.0)

Nothing to do when you upgrade. What changes:

- **The approval is on the server's page, in the Tools section.** **Approve changed tools** is no longer in the page header or in the quick look (the quick look links to the Tools section). The Tools section shows each new or changed tool with every field that the approval covers (description, title, input and output schema, annotations) and what changed since the last approval.
- **The tool lists of `Server` objects have a new field `definition`** (`status.tools[].definition` and `status.approvedTools[].definition`, at most 40 KiB each; a larger definition is recorded as `{"bytes":N,"omitted":"too large"}`). **Upgrade the CRD chart (`ambit-crds`) before or with the controller.** With an older CRD the field is dropped, no changed or new tool has a recorded definition, and every approval is refused (409) until the CRD chart is upgraded. **A tool that was approved before this release has no recorded definition**: the page shows its fields as new. The controller records the definition of an approved tool on its next read of the tools, when its fingerprint is the same; the next approval records the rest.
- **One more field in the API.** `GET /api/servers` gives `toolChanges`: for each changed or new tool, its fields as JSON text, with the approved text when there is one. Scripts that approve still send `toolsVersion`, but its value now also depends on the approved tools and on which definitions are shown, so read it again after any approval. **`POST /api/servers/{name}/approve-tools` leaves a changed tool that has no recorded definition waiting** (the controller records it on its next read of the tools, usually within a minute), and answers 409 when no changed tool can be approved (recorded as `tools-approve-refused`).
- **A changed or new tool whose definition is not shown is not approved by the page; the other tools are.** The page shows at most 32 KiB of definition for one tool, and a total for a server (room goes first to the tools that wait for approval, the smallest first; a read keeps at most 1.5 MiB of definitions). `POST /api/servers/{name}/approve-tools` approves the changed or new tools that are shown and leaves the others waiting: a changed tool keeps its earlier approval and a new tool has none, so the gateway keeps hiding it. The answer is `{"approved": [...], "waiting": [...]}`, and the page names each tool that waits and why. When no changed tool can be approved, the answer is 409 ("too large to show" or "not recorded yet"; recorded as `tools-approve-refused`) and nothing changes. The record `tools-approved` lists only the tools that were approved. A tool that waits because the total for the server is full is shown after a later read of the tools (reads are at most 10 minutes apart), when there is room: after the shown tools are approved there is usually room, so a large release is approved in rounds, but a tool can stay waiting while many large tools wait. A tool above 32 KiB waits until the MCP server makes it shorter.

  Only for a single tool above 32 KiB that cannot be made shorter, a cluster admin can approve it with a status patch. **This is a blind approval.** The patch pins the fingerprint of the definition that the controller read, and nobody can see that definition on the page (a server can also answer the controller differently from your own client). Use it only for a server you trust, after its owner told you why the tool is so large. It approves **every** tool that is listed now, and the console writes no `tools-approved` record for it (only the Kubernetes audit log has it). `resourceVersion` makes the API server refuse the patch (409) when the controller wrote the status after you read it:

  ```
  kubectl -n ambit-system get server NAME -o json \
    | jq '{metadata: {resourceVersion: .metadata.resourceVersion}, status: {approvedTools: [.status.tools[] | {name, fingerprint, definition}]}}' \
    | kubectl -n ambit-system patch server NAME --subresource=status --type=merge --patch-file /dev/stdin
  ```

- **An approval made before 0.5.0 is no longer moved over a title, annotations or an output schema that were never approved.** Before, the first read after the upgrade took the current title, annotations and output schema as approved. Now such a tool (one that has a title, an output schema, or annotations other than the defaults) **needs approval once**, on the server's page, where its title, annotations and output schema are marked as changed. A tool that has none of them keeps its approval as before. This is the same for any old approval that is still in the legacy form. The gateway (`ambit-guard`) follows the same rule until the controller has moved the approval: it accepts a legacy approval only for a tool with the default title, output schema and annotations, and hides any other tool until it is approved again. A tool that has only the defaults moves also when its definition is too large to show. **Limit:** an approval in the legacy form compares numbers as the old version did (as floating-point numbers). A change of an integer above 2^53 in an input schema (for example 9007199254740992 to 9007199254740993) made after the old approval is not seen: it is taken over when the approval moves to the new form, and an approval screen for another field (a title, say) shows the input schema as unchanged. The controller moves the approval at the first read in which the tool still matches it, which can be later than the first read after the upgrade.
- **An approval keeps the earlier approval of a tool that the server does not list at that moment.** Before, such a tool lost its approval, and when it came back it showed as new. Now it comes back as changed, with what changed since its approval (at most the newest 2000 such approvals are kept, and at most 256 KiB of their names and fingerprints as they are stored, which is about 2000 for ordinary names and fewer for long names or names with characters that are escaped; the oldest go first; their definitions are kept only while the size budget of the status has room, so an old approval may keep its fingerprint and lose its definition, and the page then shows the tool as changed without the earlier text). A tool that is listed but waits because its definition is not shown always keeps its approval, outside that limit. The limit that remains: a server that lists and removes more tools than that can push the oldest approvals of unlisted tools out, and such a tool then comes back as new; a tool that the server renames is always new, because its name is new. When an approval lets old approvals go because of the limit, the answer says how many and the page shows it ("N older approvals ... were let go"). An approval does not drop the approval of a tool that was removed, and the console has no way to withdraw it: if the server lists the same definition again, it passes without a new approval.

- **The test button List tools now says when read-only tools wait for approval.** The gateway hides them, so a list without them is not read as a list of all the tools.

## To the release with the model and MCP server pages (0.7.0)

Nothing to do when you upgrade. The console changes:

- **A row opens a quick look, the name opens a page.** Models and MCP servers have a page each (`/models/<name>`, `/servers/<name>`). A row click opens a quick look on the right; the name opens the page. See [Look at one model or MCP server in the console](guides/console.md).
- **Edit price, Change key and Delete moved from the Models list to the model's page.** The list keeps the read-only columns and a **Test** link. The list also shows the reason when a model is Degraded.
- **The expanding row of the MCP servers list is gone.** The tools, **Use my account to read tools** and **Approve new definitions** (now **Approve changed tools**) are on the server's page.
- **One more field in the API.** `GET /api/servers` gives `frontDoor` (true when the server is on the public front door).

## To the release with sign-in, network and API changes (0.7.0)

Read this before you upgrade. These changes are small, and each one can break an install that depends on the old behaviour.

- **The console sign-in refuses an ID token without `email_verified: true`**, and records the refusal. A provider that sends no `email_verified` (Microsoft Entra ID) is refused until you set `config.insecureSkipEmailVerified: true` on its Dex connector in `sso.connectors`. That makes Dex say "verified" for every address: set it only if the provider guarantees that an address belongs to the person who signs in. The console also refuses a person on the offboarding list, and refuses everybody except the bootstrap admin when it cannot read that list.
- **The console's metrics and the audit collector.** With `evidence.enabled`, the new NetworkPolicy `ambit-otel-collector` admits the audit port (4317) only from the Gateways' pods, `ambit-guard`, `ambit-controller`, `ambit-console` and `ambit-auth`. A pod of yours that sends records there needs one of these labels or a NetworkPolicy of your own. The Gateway also writes the caller's address on the console route with the new policy `ambit-console-client-address`.
- **New Helm values, all optional.** `gateway.service.externalTrafficPolicy` (`Cluster` is the default and changes nothing; `Local` is for a LoadBalancer or NodePort Service, shows the real caller address on the private Gateway, reaches only nodes that run a Gateway pod, so the load balancer must health-check the nodes, and changes the address that the private MCP route checks against the source ranges of agent keys). Any other value fails the render, and so does a wrong `frontDoor.service.externalTrafficPolicy`. `apiKeys.deviceSignIn` (default `true`): with `false` the console refuses the sign-in of `ambit key create`. `console.testCalls.enabled` (default `true`).
- **Device sign-in (`ambit key create`) has a limit for each caller address** when the Gateway reports a public address. A caller behind a private or shared address (a load balancer that replaces the address) shares the global limit. `POST /auth/cli/start` no longer returns `verificationUrl`.
- **API changes.** The Audit searches for requests with an invalid key, MCP app requests, refusals and test presses answer 400 when a request gives `limit` or `offset` (before, they were ignored). An app's display name is limited to 100 characters (before, 200 bytes), and the same limit applies to a model or an MCP server request that sends an explicit object name with a display name.
- **GitOps mode.** A change to an existing object (a model price, a budget, an access rule, an app binding) is made on the file in your configuration repository. When the file is missing or conflicts with the change, the console opens no pull request and says why: commit the missing manifests first. Adding a server, an app or a model is refused (409) when the repository already has its file on the base branch.
- **Command line.** `ambit connect --dry-run` needs `--model`. `ambit install` and `ambit upgrade` ignore the `HELM_KUBE*` cluster variables and use the cluster of your kubeconfig.

## To the release with agents (0.6.0)

This release adds [agents](agents.md): records, keys with a scope and source ranges, and audit fields. **The agent API, the
agent fields of a key and the audit columns of an agent were experimental in 0.6.x and are still experimental in 0.7.x**: they may change in a later release, with a note on
this page, and never silently inside 0.7.x. What may be relied on in 0.6.0 is the `ambit_` key format, the seven audit
attributes (`ambit.agent`, `ambit.agent_mode`, `ambit.agent_owner_at_issue`, `ambit.platform_declared`, `ambit.grant_id`,
`ambit.token_issuer`, `ambit.ingress`) and the eight columns appended to `calls.csv`; exports only ever append columns.

- New Helm values `agents.enabled` (default `true`), `agents.maxTotal`, `agents.maxPerPerson`, `agents.keyMaxDays` and `agents.tokenIssuer` (reserved for OAuth; leave it empty). `agents.enabled: false` refuses new agents and agent keys; existing keys keep working until they end.
- The MCP access policy `ambit-mcp-access` gets one more constant clause, so **the rules version shown in Audit changes once** after the upgrade. The access of people does not change.
- The access log gets seven more attributes. A custom access-log policy of your own is not changed.
- With `--reuse-values` from an earlier release the new values are missing and the defaults apply.
- **App connections can fail for a short time during the upgrade.** The token broker now gives a person's app
  connection token only when the gateway names the calling agent (header `x-ambit-agent`, from a policy that the
  upgraded controller writes; see [Agents](agents.md#apps-with-a-persons-own-sign-in)). Until the controller has
  written it, MCP calls that need a person's connection fail. After the rollout, try one existing connection.

## To the release with the public front door (0.6.0)

- **New and off by default (experimental).** `frontDoor.enabled: false` renders nothing new and changes nothing. With it
  on, the chart adds a second Gateway `ambit-public` (its own pods, Service and load balancer), a route, three policies,
  a ConfigMap `ambit-ratelimit-front-door` and an admission policy. Read [The public front door](front-door.md) first:
  it needs `frontDoor.host`, a certificate Secret, `mcp.enabled`, `apiKeys.enabled`, `limits.enabled`, `protection.enabled` and `evidence.enabled`.
- **With the front door on**, the ratelimit service reads two ConfigMaps (the budgets' and the front door's), its network
  policy admits the public gateway pods, the controller starts with `--public-gateway=ambit-public`, and the audit
  records of both gateways carry `ambit.ingress` (`private` or `public`). Records written before the upgrade have none.
- The front door was experimental in 0.6.x and is still experimental in 0.7.x: its values and objects may change in a later release with an upgrade note, never silently inside 0.7.x.
- **New field `Server.spec.frontDoor`** (experimental, additive). Apply the new `ambit-crds` chart first, as always. A server
  without the field is unchanged. With `enabled: true` and without `acceptUnmaskedServerMessages: true`, the server is not
  served at all (`Ready` `False`, reason `FrontDoorNotAcknowledged`).
- **The guard withholds a tool list that is not an object with a list of tools** (it passed such a list before). A
  correct MCP server never sends one.

## To the release with OAuth sign-in and the injection guard (0.6.0)

- **OAuth sign-in is new, experimental and off by default** (`oauth.enabled: false`). With it off, the chart renders no
  Hydra, no `ambit-auth` and no sign-in host. Turning it on needs the public front door and a PostgreSQL 15, 16 or 17
  database that you run, with verified TLS and backups; read [OAuth sign-in](oauth.md) first. Its values (`oauth.*`,
  `frontDoor.authHost`, `alerts.oauth.*`), endpoints and token claims may change in a later release, with a note on this page.
  To roll back Hydra, restore the database backup; never run `hydra migrate sql down` (it deletes every sign-in record
  and token, issue #437).
- **The injection guard is new and off by default** (`protection.injectionGuard.enabled: false`). Nothing changes
  until you turn it on. Its values and the rule names are experimental in 0.7.x. See [Injection guard](concepts.md#injection-guard).
- **The MCP guard masks more.** It now also masks the values of `_meta` in tool, `resources/read` and `prompts/get`
  results, and reads large numbers from the digits the server wrote. A result with a number of more than 15 digits, a
  decimal point or an exponent keeps all its numbers as written (`12.50` stays `12.50`) and needs about 5.4 times its
  size in memory while it is checked (3 times for other results). Test a tool whose results contain long numbers
  before you upgrade production.
- **Removing access no longer waits.** When you delete an `AccessRule`, or take a group, a person, a model, a server or
  a tool out of one, the controller writes the removal at once, also while a rules change is still in progress; the
  gateway pods refuse the access as soon as they receive it (median about 0.13 s, see [Concepts](concepts.md)).
- **The ratelimit service's port 8080** is now on the Service `ambit-ratelimit`, and its network policy admits only
  the public gateway pods to it (only with `frontDoor.enabled`).
- **The metric `ambit_console_audit_send_failures_total` has a `reason` label.** A query of your own now sees one series
  per reason; sum over `reason` to get the old number.
- **No Helm dependency changes:** agentgateway stays at v1.7.0, and `crds.yaml` is the same as in 0.5.0 (OAuth adds Ory
  Hydra, only when you turn it on). The Ambit CRDs change (`Server` gains `spec.frontDoor`, `ServerRequest` gains
  `spec.server.frontDoor`): upgrade `ambit-crds`, then `ambit` (`ambit upgrade` does both).
- **A downgrade below 0.6.0 has not been tested.** Before one, turn off `oauth.enabled` and `frontDoor.enabled`, and
  delete agents and their keys: an older release does not know the scope of an agent key.

## To the release with service accounts (0.5.0)

- **Compression records name the caller.** With `evidence.enabled` and a Server with `resultCompression`, the guard's
  record of each compressed text now also holds the caller's email and key ID, the tool and a call ID
  (`ambit.call_id`, also on the gateway's record of the call). New Helm value `protection.compressionAudit.caller`
  (default `true`); `false` keeps the person out of these records. Records written before the upgrade have none of
  these fields.
- **Tool pinning covers more of each tool.** A tool's fingerprint now also covers its title, its output schema and the
  standard annotations (`title`, `readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`); before, it
  covered the name, description and input schema only. Approvals made before the upgrade carry over: the next time
  Ambit reads a server's tools (when the controller starts, then every 10 minutes), it moves each approval to the new
  fingerprint if the tool's name, description and input schema are still the approved ones. It takes over the title,
  annotations and output schema that the server shows at that moment without review, because the older release did
  not record them. A tool that changed, and a new tool, stays hidden and refused until an admin approves it on the
  Servers page, as before. Until a server's approvals have moved, the guard also accepts the older fingerprint for
  them. While the `ambit-guard` pods restart during the upgrade, an older guard pod may hide the moved tools from `tools/list` for a moment. The controller logs `approvals made before 0.5.0 moved to the new tool fingerprint` with the server and the
  number of tools. `Server` status gains `tools[].legacyFingerprint`, used only for this step.
- **A shared server whose tools were never read is now closed.** A `Server` without `connection` and with no approved
  tools (its tools could not be read yet) used to pass all its tools without pinning. Now the guard hides and refuses
  them until the controller reads them; such a server has the condition `ToolsPinned=False`, reason `NotRead`. A
  `Server` with `connection` whose tools no admin's account has read stays usable, and now shows `ToolsPinned=False`,
  reason `NotPinned`, and "Tool pinning off" on the Servers page.
- **Argument limits can set `min`.** The `AccessRule` CRD gains `arguments[].min`. Nothing changes for existing rules:
  a limit with only `max` still allows 0 and negative numbers.
- **After a downgrade below 0.5.0, approve the tools again, and remove `min`.** The older guard does not know the new
  fingerprints, so it hides and refuses every tool approved under 0.5.0 until an admin approves the server's tools
  again on the Servers page. The older guard does not enforce `min`.
- **After a downgrade below 0.5.0, remove the email from the compression records.** The older Audit page lists every
  record that has the person's email, so it shows each compression record written by 0.5.0 as an empty extra row until
  the record ages out (`evidence.retention`). The older guard writes no email, so only the records written before the
  downgrade need this statement, once (the Savings summaries do not change):

  ```sql
  ALTER TABLE otel.otel_logs UPDATE LogAttributes = mapFilter((k, v) -> k NOT IN ('jwt.email', 'ambit.key_id'), LogAttributes)
  WHERE LogAttributes['ambit.kind'] = 'compression'
  ```

- **`allSignedIn: true` no longer grants service accounts.** It means every person with a valid token or personal key.
  No service account exists before this release, so nothing changes at the upgrade. When you add a service account,
  name its group or its identity in a rule: a rule that relies on `allSignedIn` will not give it access.
- **Tokens with an `@svc.ambit.internal` email are refused** by the gateways and the console sign-in, and SCIM
  refuses a user with such an email. Such an address
  cannot be a real mailbox (`.internal` is reserved for private use), so no person should have one.
- **New Helm values** `serviceAccounts.enabled` (default `true`), `serviceAccounts.maxDays` (default `90`) and
  `serviceAccounts.exposureDays` (default `7`). No admission policy changes (the CRD changes are above). The console records the new
  settings once in the key History at its first start.
- **More new Helm values, all optional:** `llm.promptGuard` (the prompt guard on the model path, `enabled: false` by
  default, so nothing changes until you turn it on), `evidence.exports.enabled` (default `true`),
  `evidence.exports.maxRows` (default `5000000`) and `evidence.exports.maxDays` (default `366`). Access reviews
  (Settings → Evidence export) cover dates from the upgrade on, and only with `evidence.enabled`.
- **Some answers change.** A model request with no key or an empty token gets 403 with the message "authorization
  failed: no Ambit key or token was sent", in Anthropic's error format for `/v1/messages` and OpenAI's for the other paths. A prompt guard refusal is a JSON error (code
  `prompt_guard`), no longer plain text. In audit-only mode, the summary's "refused" count no longer includes prompt
  guard refusals.
- **The MCP guard masks more and withholds more.** The default masks find more written forms of card numbers,
  resident registration numbers (also foreign residents'), US Social Security numbers and emails, and a tool result that is not a JSON object is withheld instead of passed unchecked.
  Test a tool whose results contain long numbers before you upgrade production. The audit log no longer stores
  `mcp.error.message`; `mcp.error.code` stays.
- **Delete service accounts before a downgrade** below 0.5.0. An older console reads a service account as a person who
  never signed in, so its hourly repair deletes the account's keys within an hour (fail closed). Until that repair
  runs, the older gateways accept those keys as ordinary keys, also when `serviceAccounts.enabled` was `false`, and
  no longer refuse tokens with the reserved email.

## To the release with agentgateway v1.7.0

- **Apply the new dependency CRDs first** (`crds.yaml` of the release, see [Install](install.md#upgrade-and-uninstall)).
  The agentgateway CRDs only gain fields, so objects you have stay valid.
- **The gateway pods are replaced one at a time.** On a local kind cluster with two gateway replicas, 177 MCP
  requests sent during the upgrade all succeeded, and open MCP sessions, Budget counters and tool pins stayed.
- **Some answers change.** A tool the person may not use is answered `unknown resource` (before: `Unknown tool:
  <name>`). Gateway errors no longer include internal details. Every streamed chat request ends with a usage chunk,
  also when the client turned it off. `/v1/messages` to OpenAI's own API is sent as a Responses request. See the
  [release notes](https://ambitproject.dev/releases).
- **Embeddings count against daily request limits after the answer**, like other requests: a refused embeddings
  request (403 or 429) no longer counts. The controller deletes the policy `ambit-llm-usage`, which the gateway made
  unnecessary.
- **Audit rows written before the upgrade keep their caller-less model refusals.** Only refusals after the upgrade
  show the caller.

## To the release with access rules that name people

- **Upgrade the controller and the ambit-guard together** (the chart does this). An older guard does not know `users`
  and does not apply argument limits for people listed there.
- **`users` match verified emails only.** A JWT's email counts only when the token says `email_verified: true`
  (`accessRules.usersRequireVerifiedEmail`, default true). If your identity provider does not send `email_verified`,
  set it to false only if users cannot change their own email. `ambit check --production` has a new check, P12, that
  warns when it is false.

## To the release with audit-only mode

- **The controller now writes the access-log policy.** The AgentgatewayPolicy `ambit-access-log` has the same name as
  before, but the chart no longer renders it. The chart renders the ConfigMap `ambit-access-log-base` instead, and
  `ambit-controller` writes the policy from it (it adds `ambit.accessMode` and `ambit.rulesVersion`, and in audit-only
  mode the "would be refused" fields). agentgateway uses only the first access-log policy of a Gateway, so there must
  be exactly one. The controller creates the policy before it reports Ready, and creates it again whenever it is
  deleted. It has the label `app.kubernetes.io/managed-by: ambit-controller`.
- **There is a short gap with no access-log policy during the upgrade.** Helm deletes the policy that the old chart
  made, and the controller creates its own. Requests served in the gap have no audit record. The mode in that time is
  enforce, so no request is allowed without a record that it should have. On a local kind cluster with one gateway pod
  the gap was 0.4 to 0.6 seconds in five runs; on your cluster it can be longer. `ambit check --production --deep`
  (P4 and P11) fails when it runs inside the gap. The Audit page warns when no record arrived for an hour.
- **`ambit check --production` has a new check, P11,** for audit-only mode. Its line for records with a missing or
  failed mark runs one query in the ClickHouse pod, which needs `create` on `pods/exec` (see the
  [CLI reference](cli.md#permissions)).
- **`ambit-access-mode` stays after `helm uninstall`.** The controller writes this ConfigMap (the published mode and
  rules version). It does no harm. Delete it with `kubectl delete configmap -n ambit-system ambit-access-mode` when you
  remove Ambit.
- **A rules version is new.** The first pass after the upgrade computes the version of your current rules once and
  publishes it after agentgateway has applied it.

### Rolling back to an earlier chart

The earlier chart contains an `ambit-access-log` object. Helm cannot take over the object that the controller wrote
(Helm 3 refuses with "invalid ownership metadata"; Helm 4's server-side rollback stops with a field conflict with the
manager `ambit-controller`), and the running controller writes the policy again within a second of a delete. Run these
steps in this order:

```sh
kubectl scale deployment -n ambit-system ambit-controller --replicas=0
kubectl wait --for=delete pod -n ambit-system -l app.kubernetes.io/name=ambit-controller --timeout=120s
kubectl delete agentgatewaypolicy -n ambit-system ambit-access-log
helm rollback ambit <revision> -n ambit-system   # on Helm 4 add --wait --server-side=false (see above)
```

The rollback brings the old chart's controller back. The wait in the second command matters: a controller pod that is
still stopping writes the policy again, and the rollback fails the same way.

- **If the cluster is in audit-only mode, switch to `enforce` first, and wait until the switch is complete** (the
  banner has gone, and `kubectl get configmap -n ambit-system ambit-access-mode -o jsonpath='{.data.mode}'` prints
  `enforce`). The old chart does not know `access.mode`, and its controller sets every authorization to enforcing
  without a warning to your team.
- **Do not force a rollback that Helm 4 stopped with the field conflict.** Helm has already rolled back some objects at
  that point, and the failed revision is the latest. Run the three steps above again, and then `helm rollback` again.
- During a rollback there is again a gap without an access-log policy, from the delete until Helm creates the old
  policy. It lasts seconds.


## To the release with personal API keys

- **Tokens need an email.** Gateway JWTs without a usable `email` claim are refused from this release. To
  accept them again, set `llm.jwt.requireEmail=false` and `mcp.jwt.requireEmail=false`. Offboarding then
  cannot block such tokens before they expire.
- **A call without a token gets 403, not 401**, while personal keys are on (the default). With
  `apiKeys.enabled=false` the gateways check tokens strictly again. Update scripts that test for 401.
- **Kubernetes 1.30 or later is required.** The chart refuses to render on older clusters.
- **The console restarts one pod at a time.** The console Deployment now uses `RollingUpdate` with
  `maxSurge: 0`. The old console stops before the new one starts, so the console is briefly unavailable
  during an upgrade. LLM requests, MCP requests and key checks keep working during a console upgrade, because the gateways read keys from Secrets. Requests that need a Connection token (SaaS access through the console's token broker) fail until the new console is ready.
- **Emails are lower-case in budgets and audit records.** The gateways now identify a person by their email
  with `A`-`Z` lower-cased. Per-person budget counters for an email with capitals start again from zero. Audit
  records from this release show the lower-case email: search for it in lower case. Older records keep the
  email as it was sent.
- **Sessions from before the upgrade cannot create keys.** People see "Sign in again to create keys" until
  they sign out and sign in again.

See [api-keys.md](api-keys.md) for the new feature.
