# Agent guard: keep coding agents away from your own cluster

This page is for maintainers who run an Ambit on their own machine (the kind cluster `ambit`, the console on port 8080
or 8443) and also let coding agents work in the same repository.

Think of a lock on the door of your own house: the agents work in the garden (their own kind clusters), and the lock
stops a wrong step into the house. The written rules say "never touch cluster `ambit`", but an agent can still make a
mistake: the default kubeconfig can point to `kind-ambit`, and `localhost:8080` is the console of your own Ambit. The
guard is a Claude Code hook that refuses such a command before it runs.

## Turn it on

The guard is **off** unless a marker file exists, so it has no effect for anyone else who clones this public
repository (even if they run their own cluster named `ambit`). Create the marker once on your machine:

```
touch "$HOME/.ambit-agent-guard"
```

Remove the file to turn the guard off. The marker is in your home directory on purpose, outside the repository and
outside `~/.claude` and `~/.config/ambit`, so no agent edits it by accident.

The hook is configured in `.claude/settings.json` and runs `hack/agent-guard.sh` before every Bash command, every
`WebFetch` and every browser tool (Playwright, Chrome, DevTools). Claude Code reads `.claude/settings.json` in every
worktree of this repository.

## The step tests refuse the default ports

The scripts in `test/` source `test/lib.sh`, which stops a script that starts with port 8080 or 8443 (`BASE`, `KEYCLOAK`, `MCP`
or `AMBIT_LLM_URL`), unless `CI` is set (GitHub Actions has its own cluster on 8080) or `AMBIT_ALLOW_DEFAULT_PORT=1` is set. On a
cluster of your own, set `BASE=http://console.localtest.me:<its host port>`: the other addresses follow that port, and
`helm upgrade ambit charts/ambit` in the scripts sets `console.url` to it. This matters because `ambit check --deep` takes the
address of its test call from `console.url`.

## What it refuses

The guard decides on the command text. It never runs the command. It refuses (exit code 2, with a reason):

| Command | Refused when |
|---|---|
| `kubectl`, `helm`, `k9s`, `stern`, `ambit` | the command names the context `kind-ambit`, or no own kubeconfig is set (see below) |
| `make image`, `make install`, `make test`, `make test-ui`, `make kind-up`, `make kind-down` (and similar), any script in `test/` | no own kubeconfig is set, or `KIND_CLUSTER` is not set to another name than `ambit` (the Makefile default) |
| `kind` (any subcommand: `delete cluster`, `export`, `get kubeconfig`, `load`) | the cluster name is `ambit` (`--name ambit`, `-n ambit`) |
| `curl`, `wget`, `http`, `node`, `npx`, Playwright, any other program that is not a plain text tool | its text names `localhost`, `127.x.x.x`, `0.0.0.0`, `*.localtest.me` or an IPv6 address (`[::1]`, `[::ffff:127.0.0.1]`) on port 8080 or 8443, with an optional trailing dot |
| `docker`, `podman` `exec`, `stop`, `rm`, `kill`, `restart`, `pause`, `cp`, `unpause` | the container is `ambit-control-plane` (or `ambit-worker*`) |
| `WebFetch` and browser tools | the URL or any argument (except a `prompt`) names one of the addresses above, or `kind-ambit` |

It allows reading and searching text that only mentions these names: `grep`, `rg`, `cat`, `sed`, `git commit -m`,
`gh pr create --body`, `echo` and similar. Documents mention them often. Commands that never contact a cluster stay
allowed: `kubectl config current-context`, `kubectl version --client`, `helm template`, `helm lint`.

## How a worker uses its own cluster

An "own kubeconfig" is `KUBECONFIG=<a file that is not ~/.kube/config>` in the command (or earlier in the same
command line, or in the environment of the session), or `--kubeconfig <file>`. Create the cluster with its own name and
file, and use a different host port:

```
kind create cluster --name ambit-w1 --kubeconfig /tmp/w1/kubeconfig
export KUBECONFIG=/tmp/w1/kubeconfig && kubectl config current-context && kubectl get pods -A
```

A prefix works before the script, before `bash <script>`, after `env`, and before `sh -c '...'`:
`KUBECONFIG=/tmp/w1/kubeconfig bash test/chart.sh`.

The same prefix counts before a shell that reads a heredoc: in `KUBECONFIG=/tmp/w1/kubeconfig bash <<EOF`, every command in the
heredoc has that `KUBECONFIG` (and `FOO=1 bash <<EOF` has none, `env -i bash <<EOF` does not inherit the session's). A heredoc
that is only text (`cat <<EOF`, or `bash <<EOF` with `echo` lines) is allowed.

`export` in one Bash call does not carry to the next call, so set `KUBECONFIG=...` in each command (or start the agent
session with it set). The host ports 8080 and 8443 stay yours; a worker's own cluster uses other ports (for example
`curl http://localhost:18080/`).

## Limits

The guard reads text. It follows quotes (a `;` inside quotes is text), heredocs (the body is text, unless a shell reads it:
`bash <<EOF`, `cat <<EOF | bash`), `env -i`, `env -u` and `unset KUBECONFIG` (the session's own `KUBECONFIG` is then not
inherited), numeric addresses (`2130706433`, `0x7f000001`, `017700000001`, `0x7f.0.0.1`), and variables that an earlier
part of the same command sets (`host=localhost; port=8080; curl $host:$port`). It does not see an address built in a
command substitution, in a program's own code (`python -c`, `node -e` with a string made at run time), or in a script file
that a command runs. It is a guard against mistakes, not a sandbox. The tests are in `test/agent-guard_test.sh` (run in CI, with the marker on and off).
