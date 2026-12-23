# Step tests on your own cluster

The scripts `test/step*.sh`, `test/contracts.sh`, `test/bench.sh` and `test/upgrade.sh` run against a kind cluster.
The shared local Ambit (cluster `ambit`) uses the host ports 8080 and 8443. A script must never send requests there, so
run it on a cluster of your own, with its own host ports.

## Run a step script

1. Create a kind cluster with host ports of your own (for example 18080 and 18443) and its own kubeconfig. Do not use the
   name `ambit`.
2. Set the console address to the host port of that cluster. Every other address follows it: `test/lib.sh` sets
   `HOST_PORT` from `BASE`, and the scripts build the gateway, Keycloak and MCP addresses from `HOST_PORT`.

```
export KUBECONFIG=<your cluster's kubeconfig>
export BASE=http://console.localtest.me:18080
lockf -k /tmp/ambit-kind.lock sh -c 'KIND_CLUSTER=<your cluster name> make image install && test/step7.sh'
```

`make` loads the image into the kind cluster named by `KIND_CLUSTER` (default `ambit`, the shared local cluster), so set it for `make`.
The step scripts need no such variable.

| Variable | Used by | Meaning |
|---|---|---|
| `BASE` | all scripts | Console address with the host port of your cluster. Default: port 8080, which is refused. |
| `KEYCLOAK`, `MCP`, `AMBIT_LLM_URL` | scripts that call them | Only to override an address. Default: the same host with the port of `BASE`. |
| `AMBIT_HTTPS_PORT` | `test/step3c.sh` | The https host port of your cluster. Needed unless `BASE` is on port 8080. The script installs with `gateway.tls.port` set to it, so the redirect from http names the same port. |
| `AMBIT_HOST_PORT` | `test/step0.sh` | The host port of your cluster (step 0 does not source `test/lib.sh`). |
| `KIND_NODE`, `KIND_CLUSTER` | scripts that run a command in the kind node (`test/step5.sh`, `test/step12.sh`, `test/stepcompress.sh`, `test/stepstderr.sh`, `test/prepull.sh`) | Normally not set: see below. |

The kind node (the container `<name>-control-plane`) comes from the current kubectl context of your kubeconfig, which
`kind create cluster` names `kind-<name>`. No script has a default cluster name, so a script never touches a cluster that
its own kubeconfig does not name. `kind_node` in `test/kindnode.sh` takes `KIND_NODE` first, then `KIND_CLUSTER`, then the
current context; when the context is not `kind-<name>` and neither variable is set, the script stops with a message
(GitHub Actions uses its cluster `ambit`). `test/upgrade.sh` takes the context for the UI tests the same way.

`helm upgrade ambit charts/ambit` in the scripts sets `console.url` to `BASE` on your cluster, because `ambit check --deep`
takes the address of its test call from it.

The test files that name the host (`test/keycloak/keycloak.yaml`, `test/keycloak/values-sso.yaml`,
`test/connections/objects.yaml`, `test/tls/values-tls.yaml`) keep port 8080 (and 8443 for https) in the repository.
The scripts apply a copy with your ports: `rendered FILE` in `test/lib.sh` writes it, and the `helm` function there
passes the copy to Helm. In your own commands, apply `"$(rendered test/keycloak/keycloak.yaml)"`, not the file.

## Step scripts that reinstall Ambit

`test/stepperson.sh` (0.9.0 package FX8b) installs the published 0.8.2 chart from `oci://ghcr.io/craftsman-apps/charts/ambit`, creates people, keys, agents and an offboarded user with it, upgrades to this chart and checks the 30-day migration window, a held address, the window end and a rollback to 0.8.2. It reinstalls Ambit, so it runs on a cluster of its own under the shared kind lock (see above) and is not added to a CI e2e part; run it for a release:

```
lockf -k /tmp/ambit-kind.lock sh -c 'KIND_CLUSTER=<your cluster name> make image install && test/stepperson.sh'
```

`test/stepaudit.sh` is another step that reinstalls Ambit (an older release first) and runs the same way.

`test/stepcollectorcreds.sh` (0.9.0 package FX14) installs the published 0.8.2 chart with evidence on, upgrades to this chart with traffic running, rolls back once, upgrades again, and then checks that a sender without the collector's token is refused and counted (with the expression of the alert `AmbitAuditSenderRefused` run on a Prometheus container on your computer), that the collector's ClickHouse user can only insert, and that the summary views work. It is a step of the CI part `d` (`make test STEPS=collectorcreds`). It runs the same way; it needs Docker for the Prometheus container and reads the token and the collector user's password of your own test cluster from its Secrets.

## The password of the bootstrap admin in the tests

The cluster keeps only a hash of the bootstrap admin's password, so a script cannot read it from the Secret. `admin_pw` in `test/lib.sh` (it calls `test/adminpw.sh`) prints it: the first call on a cluster sets a new password with `ambit admin reset-password` (built from this checkout) and keeps it in a private file in `$TMPDIR`; later calls print the same password until the cluster gets another hash (a new install). `test/adminpw.sh` refuses the context `kind-ambit` outside CI, because it replaces the password of that cluster. `test/stepvalkey.sh` is the exception: it installs an older release, which still writes the plain password, reads it, upgrades, and checks that the old password still works and that the Secret then holds only `email` and `hash`.

## Policy scripts that need a cluster without Ambit

`test/sa-token-secrets.sh` (the admission policy `ambit-sa-token-secrets`) and `test/notify-secret.sh` (`ambit-notify-secret-writer`)
apply the policies from the chart's templates and a few test objects, not the whole chart. They are not step scripts: they refuse a cluster
that has Ambit (a policy of the same name, or the console Role), and they need `KUBECONFIG` of a cluster of Kubernetes 1.30 or later.

CI runs both in the job `cli-partial`, on a new kind cluster `ambit-policy` with its own kubeconfig, after `test/cli-partial.sh`. The job runs
when a file of the chart, the scripts or the image changes (`cli_kind` in `.github/scripts/changes.sh`), also on a draft pull request. On your
own machine, run them on a cluster of your own, with the lock:

```
kind create cluster --name ambit-policy --kubeconfig <your own file>
export KUBECONFIG=<your own file>
lockf -k /tmp/ambit-kind.lock sh -c 'test/sa-token-secrets.sh && test/notify-secret.sh'
kind delete cluster --name ambit-policy
```

## What `AMBIT_ALLOW_DEFAULT_PORT=1` does

`test/lib.sh` stops a script when `BASE`, `KEYCLOAK`, `MCP` or `AMBIT_LLM_URL` use port 8080 or 8443, or when the script
has such an address written in its own code. Setting `AMBIT_ALLOW_DEFAULT_PORT=1` turns that check off. Set it only on a
machine that has no other Ambit, for example a CI runner or a clean virtual machine. Never set it on a machine where the
shared local Ambit runs: the requests would go to that Ambit.

GitHub Actions sets `CI`, which also turns the check off, because the CI cluster has the host port 8080 to itself.
`MOCK_PORT` (8080) in `test/lib.sh` is not a host port: it is the port the mock servers listen on inside their pods.
