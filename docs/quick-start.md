---
title: "Quick start: run Ambit on your laptop with one command"
sidebar_label: Quick start
description: Install the ambit CLI and start a local Ambit with one command, ambit local up, with a model, an access rule and a first call.
---

# Quick start

`ambit local up` starts Ambit on your computer with one command. It takes from 3 to 20 minutes, because Ambit pulls about 1 GB of images.

- **You need:** Docker, running. Nothing else to install.
- **It uses:** Docker on your computer.
- **It creates:** a kind cluster named `ambit` (kubectl context `kind-ambit`). It installs the CRDs and the Ambit Helm charts into it, sets up a model and an access rule, and makes a test call.
- **To remove it:** `ambit local down`.

This install is for testing only: plain HTTP, one gateway replica, and sign-in tokens from Ambit's own Dex. To install on a real cluster, see [Install on your cluster](install.md). To see each object that `ambit local up` creates, or to do the steps by hand, see [Install locally by hand](install-by-hand.md).

## What you need

- Docker: Docker Desktop (macOS, or Windows with WSL 2), OrbStack or Colima (macOS), or Docker Engine (Linux). Rootless Docker and Podman are not supported.
- About 6 GB of memory for Docker. With less than 4 GB, `ambit local up` stops.
- Free ports 8080 and 8443 on your laptop. `--port` and `--https-port` choose other ports.
- Optional: a free [OpenRouter](https://openrouter.ai) API key, for a real model. Without a key, Ambit uses a test model that repeats your message.

You do not need kind, kubectl or Helm. The addresses use `localtest.me`: every name under it resolves to `127.0.0.1`, so you do not change DNS.

## 1. Install the CLI

Use one of these commands.

Homebrew (macOS and Linux):

```sh
brew install craftsman-apps/tap/ambit
```

Install script (macOS and Linux). It downloads the archive for your system, checks its SHA-256 checksum, and installs `ambit` in `~/.local/bin`:

```sh
curl -fsSL https://ambitproject.dev/install.sh | sh
```

PowerShell (Windows):

```powershell
irm https://ambitproject.dev/install.ps1 | iex
```

winget and Scoop (Windows) are not available yet. When they are, `winget install CraftsmanApps.Ambit` and
`scoop install ambit/ambit` will install the same `ambit.exe` as the GitHub release. Until then, use PowerShell or npm.

npm (any system with Node.js). This runs the CLI without installing it; `npm install -g @craftsman-apps/ambit` installs it:

```sh
npx @craftsman-apps/ambit local up
```

Go:

```sh
go install github.com/craftsman-apps/ambit/cmd/ambit@v0.10.0
```

Check the CLI: `ambit version` prints `ambit 0.10.0` (a `go install` build of v0.7.1 or later reads its version from the tag; earlier ones print `ambit dev`). To update it later, run `ambit upgrade` (see [Update later](#update-later)). If no CLI release is published yet, the install scripts say so (`No Ambit CLI release is published yet`) and install nothing. Releases with a `-` in the tag, such as `v0.2.0-rc.1`, are published on GitHub only, not to Homebrew or npm.

The [release page](https://github.com/craftsman-apps/ambit/releases) also has an archive for each system. The binaries are not signed by Apple or Microsoft. A binary installed with the commands above runs without a warning. An archive that you download with a web browser can show a warning: on macOS, open System Settings, then Privacy & Security, and choose "Open Anyway" for `ambit`; on Windows, choose "More info" and then "Run anyway". To check that an archive was built by this project's release workflow: `gh attestation verify ambit_linux_amd64.tar.gz --repo craftsman-apps/ambit`.

## 2. Start Ambit

```sh
ambit local up
```

Each step prints one line with its duration:


```text
✓ Preflight (0.4s)
✓ Cluster ambit (created) (41.2s)
✓ CRDs (Gateway API, agentgateway, ToolHive) (6.8s)
  waiting for ambit-console-6f7d9c8b7-x2k4q, ambit-dex-5d8b6c4f9-9mzlp
✓ Charts ambit-crds and ambit (3m12s)
✓ Model local-test (test model) (4.1s)
  Using a test model that repeats your message. Add a real model later: ambit local up --openrouter-key-file <file>
✓ Rule everyone-local (100ms)
✓ Test call (6.3s)
  local/echo answered: You said: Say hello in five words.

Ambit is running.
  Console:  http://console.localtest.me:8080
  Sign in:  admin@ambit.local
  Password: (the password is printed here on a terminal)
            This password is shown once; the cluster keeps only its hash. Lost it? `ambit local password` sets a new one.
  kubectl:  kubectl --context kind-ambit -n ambit-system get pods
  Remove:   ambit local down

Call the model from your shell (PW is the password above):
  TOKEN=$(printf '%s' "$PW" | curl -s http://console.localtest.me:8080/dex/token -d grant_type=password -d client_id=ambit-cli -d scope="openid email profile" \
    --data-urlencode username=admin@ambit.local --data-urlencode password@- | sed -E 's/.*"access_token":"([^"]+)".*/\1/')
  curl -s http://llm.localtest.me:8080/v1/chat/completions -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
    -d '{"model":"local/echo","messages":[{"role":"user","content":"Hello"}]}'
```

### Which key does it use?

Ambit uses the first of these that it finds:

1. `--no-key`: no key. It uses the test model.
2. `--openrouter-key-file <file>`: the key in the file.
3. The `OPENROUTER_API_KEY` environment variable.
4. A key already in the cluster (the Secret `ambit-llm-openrouter`).
5. Otherwise it asks for a key. The input is hidden. Press Enter to use the test model. Without a terminal it does not ask and uses the test model.

A key from 2 or 3 replaces the key in the cluster. `--no-key` with `--openrouter-key-file` is an error.

### Other options

| Flag | What it does |
|---|---|
| `--model <id>` | Use this OpenRouter model. |
| `--no-password` | Do not print the password in the summary. |
| `--name <name>` | Use another cluster name (kubectl context `kind-<name>`). Pass it to `ambit local down` and `ambit local password` too. |

### The summary

- The password line shows the password on a terminal, once. The cluster keeps only a hash of it, so nobody can read it from the cluster later. Without a terminal, or with `--no-password`, the line reads ``Password: not shown. Set a new one with `ambit local password` ``.
- Each `ambit local up` run on an existing cluster (a repair) sets a new password and shows it.
- On Windows, the call command is for PowerShell.
- With an OpenRouter key, the model in the summary is the one that answered.

### OpenRouter free models

- Ambit uses the first free model on OpenRouter's list that answers. It tries at most three.
- `--model <id>` chooses the model.

### If something fails

- The failed step prints the reason. The next line starts with `next:` and gives the command to run.
- If Docker is not running, the command stops at once: `✗ Docker is not running`, then `next: start Docker Desktop` (on Linux, `next: start Docker: sudo systemctl start docker`).
- Run `ambit local up` again at any time. It repairs the cluster it created. It never changes a kind cluster that it did not create.
- Press Ctrl+C once to stop. If the cluster was created, the command says how to remove it. Press Ctrl+C a second time to end at once.

## 3. Sign in and see the call

Open <http://console.localtest.me:8080> and sign in as `admin@ambit.local` with the password from the summary. If you lost it, `ambit local password` sets a new one and prints it; the old one stops working. Open **Audit** and search for `admin@ambit.local`: the test call is there, with the model name and the numbers of input and output tokens.

To test a model later, open **Models** and click the model's name. The **Test this model** section has a **Send test call** button: the console makes a key for you that works only for this model, sends one small call, deletes the key, and shows the first line of the answer. Under the button is a call to copy, with the name that clients send already in it. If an access rule does not name you, the answer is **Refused**; add yourself to a rule on **Access rules** and press the button again. ![The Test this model section after pressing Send test call: "Answered. mock-echo answered in 0.0 s: pong."](assets/console/console-model-test-call.png)

See [Look at one model or MCP server in the console](guides/console.md).

The summary ends with a command for your shell (PowerShell on Windows) that gets a token from Ambit's Dex and calls the model, so you can make more calls. To see what is running and how it is set (cluster, versions, workloads, settings, agents), at any time:

```sh
ambit local status
```

It reads only; it does not change anything. It also tells you when Docker or the cluster is stopped, and the command that fixes it. To run the full health checklist as well:

```sh
ambit check --context kind-ambit
```

## 4. Optional: an MCP server that needs no account

A `Server` makes an MCP server available. This one is a small server that tells the time. ToolHive runs it inside your cluster, and it needs no account. You do two things: add the server, and write an access rule that lets people use one of its tools. Until a rule names the server, nobody can use it.

### In the console

You are signed in as `admin@ambit.local`, so you are an admin. An admin can add a server directly. (A person who is not an admin asks for a server, and another approver decides. Nobody decides on their own request.)

1. Open **MCP servers** and choose **Add server**. Fill in the form:

   ![The Add server page, signed in as an admin. The name is Time, saved as time. The server runs in the cluster from the container image of the time server, pinned by digest, with the transport stdio.](assets/console/server-add-form.png)

   | Field | What to enter |
   |---|---|
   | **Name** | `Time`. The form shows the server name it makes from it ("Saved as `time`"). |
   | **Where it runs** | **In the cluster, from a container image**. |
   | **Image, pinned by digest** | `ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:ab8255cf7bf2bdad14086b356790d2d61d06cab221b85950805427be9d06d949` |
   | **Transport** | `stdio`. |

   Choose **Add server**. The server is added at once, and Audit records that you added it, with no approval. Its row shows **Running** when the image is pulled and started (about a minute). The console reads its tools by itself.

   If you choose **Ask for it (another approver decides)** instead, the request waits. A local install has no other approver, so the form warns about it before you send: "No one else can decide on this request." Ambit knows only people who signed in to the console in the last 90 days. Choose **add the server now** in the warning to go back to the direct way. A waiting request can be withdrawn: its card under **Waiting for an approver** has a **Withdraw** button.

2. Open **Access rules** and choose **New rule**. Name it `Everyone time`. Under **Who**, choose **Everyone signed in**. Under **MCP tools**, tick `time`, choose **Only these tools**, and tick `get_current_time`. Choose **Create rule**.

   ![The New access rule form: the name Everyone time, who is everyone signed in, and the server time with only the tool get_current_time ticked.](assets/console/quick-start-rule.png)

   The rule allows one tool, `get_current_time`. The gateway shows each tool with the name of its server in front, so clients see it as `time_get_current_time`.

3. Test it. Open **MCP servers**, choose **Time**, and find **Test this server**. Choose **List tools**: the answer says "Answered" and names `get_current_time`. Choose **Call a tool** to call it: the Time server needs a time zone and the test sends no arguments, so the answer is "Reached get_current_time. It needs arguments that the test does not send." That is the expected answer: the call got to the server, and your rule allowed it.

   ![List tools on the Time server: "Answered. 1 read-only tool: get_current_time."](assets/console/console-server-list-tools.png) The console makes a key for each press and deletes it at once, so you need no key of your own for this. (To test from a terminal, open **My keys**, choose **Create key**, set the scope to **MCP**, and copy the key. Copy the commands of **Test this server** into a terminal and paste the key when it asks.) The terminal commands list `time_get_current_time`, and the last command calls it. Real MCP clients, such as Claude Code or Cursor, do these steps for you; see [Personal API keys](api-keys.md).

### Or with kubectl

These commands use `kubectl` (not installed by `ambit`; see [kubectl](https://kubernetes.io/docs/tasks/tools/)). They make the same server and the same rule.

```sh
IMAGE=ghcr.io/stacklok/dockyard/uvx/mcp-server-time@sha256:\
ab8255cf7bf2bdad14086b356790d2d61d06cab221b85950805427be9d06d949
kubectl --context kind-ambit -n ambit-system apply -f - <<EOF
apiVersion: ambitproject.dev/v1alpha1
kind: Server
metadata: { name: time }
spec:
  displayName: Time
  image: $IMAGE
  transport: stdio
---
apiVersion: ambitproject.dev/v1alpha1
kind: AccessRule
metadata: { name: everyone-time }
spec:
  allSignedIn: true
  servers:
    - name: time
      tools: [get_current_time]
EOF
kubectl --context kind-ambit -n ambit-system wait servers.ambitproject.dev/time --for=condition=Ready --timeout=300s
```

### Or test with curl

This opens an MCP session with the `TOKEN` from the summary's call command and lists the tools. The tool appears as `time_get_current_time`.

```sh
MCP=http://mcp.localtest.me:8080/mcp
H1="Authorization: Bearer $TOKEN"
H2='Content-Type: application/json'
H3='Accept: application/json, text/event-stream'
SID=$(curl -s -D - -o /dev/null $MCP -H "$H1" -H "$H2" -H "$H3" \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize",
       "params":{"protocolVersion":"2025-11-25","capabilities":{},
                 "clientInfo":{"name":"quick-start","version":"1"}}}' \
  | awk 'tolower($1)=="mcp-session-id:"{print $2}' | tr -d '\r')
curl -s -o /dev/null $MCP -H "$H1" -H "$H2" -H "$H3" -H "Mcp-Session-Id: $SID" \
  -d '{"jsonrpc":"2.0","method":"notifications/initialized"}'
curl -s $MCP -H "$H1" -H "$H2" -H "$H3" -H "Mcp-Session-Id: $SID" \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
```

The answer lists the allowed tool.

## 5. Clean up

```sh
ambit local down
```

It asks before it deletes the kind cluster, and it deletes only a cluster that `ambit local up` created.

## Update later

Ambit has two parts: the CLI (the `ambit` command on your computer) and the install (the charts in the cluster). The console changes only when the install is upgraded; `brew upgrade` alone updates only the CLI.

```sh
ambit upgrade --local                # everything: the CLI, then the local cluster
brew upgrade craftsman-apps/tap/ambit   # the CLI only (or npm, Scoop, winget)
ambit upgrade --local --skip-cli     # the cluster only
```

From 0.6.x, update the CLI first with your package manager: a 0.6.x CLI has no `ambit upgrade --local`. See [Upgrading](upgrading.md).

If you run `ambit local up` on a local install whose charts are older than the CLI, it stops before it changes anything, prints the installed and CLI versions and `next: ambit upgrade --local`, and exits with 1. With the same version, or with no install, it works as before.

`ambit update` is the same command. It looks for a newer release, updates the CLI with the package manager that installed it
(or prints the command), asks first, then upgrades the local cluster and **keeps the settings you changed**. Use it, not
`ambit local up`, to upgrade: `ambit local up` applies its own quick-start values again and resets them. To change one
setting, for example to turn the guard on, see [A local install: upgrade, and change one setting](upgrading.md#a-local-install-upgrade-and-change-one-setting).

## Windows, and systems that are not tested

On Windows, `ambit local up` needs Docker Desktop with WSL 2. It is tested by hand before each release, not on every change; see [kind's notes on WSL 2](https://kind.sigs.k8s.io/docs/user/using-wsl2/). The arm64 builds for Windows and Linux are built but not tested.

## Next

- Connect your coding tool: `ambit connect claude-code --url http://llm.localtest.me:8080 --model local/echo` (or `codex`, `opencode`, `cursor`). Create the key first, in the terminal: `ambit key create --console-url http://console.localtest.me:8080`. It asks you to type a code on the console page `/cli`, then stores the key in your keychain, and `ambit connect` uses it. You can also create the key in the console (**My keys**). See [Connect your coding agents](guides/coding-tools.md).
- [Concepts](concepts.md): what each object does, and how Ambit checks a request.
- [Install on your cluster](install.md): company sign-in, HTTPS, your own ClickHouse and Valkey.
- [Models and providers](providers.md) and [Personal API keys](api-keys.md): other providers, and keys for Claude Code and Cursor.

The quick start installs Ambit without budgets. To use a `Budget` (daily request and spending limits), install with
`limits.enabled: true`. [Different models for different teams](guides/models-per-team.md) shows the upgrade command.
