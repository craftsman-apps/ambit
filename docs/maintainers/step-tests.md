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
lockf /tmp/ambit-kind.lock sh -c 'make image install && test/step7.sh'
```

| Variable | Used by | Meaning |
|---|---|---|
| `BASE` | all scripts | Console address with the host port of your cluster. Default: port 8080, which is refused. |
| `KEYCLOAK`, `MCP`, `AMBIT_LLM_URL` | scripts that call them | Only to override an address. Default: the same host with the port of `BASE`. |
| `AMBIT_HTTPS_PORT` | `test/step3c.sh` | The https host port of your cluster. Needed unless `BASE` is on port 8080. |
| `AMBIT_HOST_PORT` | `test/step0.sh` | The host port of your cluster (step 0 does not source `test/lib.sh`). |

`helm upgrade ambit charts/ambit` in the scripts sets `console.url` to `BASE` on your cluster, because `ambit check --deep`
takes the address of its test call from it.

The test files that name the host (`test/keycloak/keycloak.yaml`, `test/keycloak/values-sso.yaml`,
`test/connections/objects.yaml`, `test/tls/values-tls.yaml`) keep port 8080 (and 8443 for https) in the repository.
The scripts apply a copy with your ports: `rendered FILE` in `test/lib.sh` writes it, and the `helm` function there
passes the copy to Helm. In your own commands, apply `"$(rendered test/keycloak/keycloak.yaml)"`, not the file.

## What `AMBIT_ALLOW_DEFAULT_PORT=1` does

`test/lib.sh` stops a script when `BASE`, `KEYCLOAK`, `MCP` or `AMBIT_LLM_URL` use port 8080 or 8443, or when the script
has such an address written in its own code. Setting `AMBIT_ALLOW_DEFAULT_PORT=1` turns that check off. Set it only on a
machine that has no other Ambit, for example a CI runner or a clean virtual machine. Never set it on a machine where the
shared local Ambit runs: the requests would go to that Ambit.

GitHub Actions sets `CI`, which also turns the check off, because the CI cluster has the host port 8080 to itself.
`MOCK_PORT` (8080) in `test/lib.sh` is not a host port: it is the port the mock servers listen on inside their pods.
