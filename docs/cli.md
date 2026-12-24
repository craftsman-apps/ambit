---
title: "ambit CLI reference: commands, flags and exit codes"
sidebar_label: CLI reference
description: Every command, flag and exit code of the ambit CLI, the checks of ambit check, and the permissions they need.
---

# CLI reference

`ambit` starts a local Ambit on kind, installs, upgrades (also under the name `ambit update`) and uninstalls Ambit on any cluster, checks an install, validates Ambit objects in files, and connects coding tools to Ambit. To install it, see [Quick start](quick-start.md). This page describes release 0.6.0.

## Global flags

| Flag | Default | Meaning |
|---|---|---|
| `--kubeconfig <file>` | `$KUBECONFIG`, else `~/.kube/config` | kubeconfig file |
| `--context <name>` | the current context | kubeconfig context |
| `-n`, `--namespace <name>` | `ambit-system` | namespace of the Ambit releases. In another namespace, `ambit init`, `ambit install` and `ambit upgrade` also set `agentgateway.rbac.gatewayNamespaces` and `toolhive-operator.operator.rbac.allowedNamespaces` to `[<namespace>]` when your values (for `ambit upgrade`: the stored values and the files) do not set them, and say so. A list that your values set, also an empty one, stays as it is. In `ambit-system` the chart's defaults hold and nothing is added. |
| `--yes` | off | do not ask for confirmation. Required without a terminal. |
| `--output text\|json` | `text` | `json` only for `ambit check`, `ambit status` (also `ambit local status`), `ambit version` and `ambit key create`. Then stdout holds only the JSON; other lines go to stderr. A failure prints `{"error": {"what", "why", "next", "code"}}` on stdout, with `code` the exit code. |
| `--no-color` | off | no colour. Colour is used only on a terminal, and never when `NO_COLOR` is set. |
| `--verbose` | off | also print the logs of the Helm and kind libraries |

## Exit codes

| Code | Meaning |
|---|---|
| 0 | The command did what it says. For `ambit check`: no check failed (warnings and unknown results are allowed). For `ambit status`: the cluster could be read. |
| 1 | A step failed, or (for `ambit check`) at least one check failed, or (for `ambit status`) the cluster cannot be read. |
| 2 | Usage error: a bad flag, a missing file, a `--context` or `--kubeconfig` that you named and that does not exist (also for `ambit check`), or no `--yes` where the command must ask but there is no terminal. |
| 3 | `ambit install` and `ambit upgrade` (`ambit update`) only: Ambit is installed and its workloads are ready, but a production check failed. |

Every failure of `ambit local up` and the other commands prints a line `✗ <what> — <why>` and, on the next line, `next:` with the command to run or a page to read. If Docker is not running, `ambit local up` stops before it changes anything: the line reads `✗ Docker is not running — <why>`, and `next:` says `start Docker Desktop` (macOS and Windows) or `start Docker: sudo systemctl start docker` (Linux). If Docker does not answer `docker info` in 15 seconds (the CLI asks twice), the line reads `✗ Docker is not responding — Docker did not answer in 15s (it may be busy)`, and `next:` says to run `docker info` and then run the command again.

## Secrets in the output

The CLI never prints the OpenRouter key, the admin password or tokens: one output layer replaces them with `[redacted]` in text, JSON and `--verbose` output, also inside error messages from the libraries it uses. Keys are read from a hidden prompt (the question is written to stderr, so it stays on the terminal when you redirect stdout, for example `ambit local up > log`), an environment variable or a file, never from a flag value, so they do not end up in your shell history. A new admin password is printed once: by `ambit install` and `ambit local up` only on a terminal (`--no-password` hides it for `local up`), and by `ambit local password` and `ambit admin reset-password`, whose purpose is to print it. The cluster keeps only a hash of it.

## ambit local up

Creates a local Ambit on a kind cluster, or repairs one that `ambit local up` created. It applies the quick-start values on every run, so a Helm value that you changed later (for example `protection.enabled`) is reset. To upgrade a local install and keep your settings, use [`ambit upgrade --local`](#ambit-upgrade). When the cluster already has an install whose chart is older than this CLI, `ambit local up` stops before it applies the values, prints the installed and CLI versions and `next: ambit upgrade --local` (add `--name` for another cluster), and exits with 1; with the same version, with no install, or with `--chart-dir`, it runs as described. Press Ctrl+C once to stop (the command says how to remove a cluster it created); press it a second time to end the process at once. Steps: preflight (the `L` checks below), cluster, the third-party CRDs, the charts `ambit-crds` and `ambit` (with progress every 10 seconds), a model, the access rule `everyone-local`, a test call, and a summary. See [Install locally by hand](install-by-hand.md) for each object.

| Flag | Default | Meaning |
|---|---|---|
| `--name <name>` | `ambit` | name of the kind cluster; the kubectl context is `kind-<name>`. `ambit local down` and `ambit local password` take it too. |
| `--port <port>` | `8080` | port on `127.0.0.1` for the console and the gateway |
| `--https-port <port>` | `8443` | port on `127.0.0.1` for HTTPS |
| `--openrouter-key-file <file>` | | file with an OpenRouter API key (one line). `OPENROUTER_API_KEY` works too. For the order, see [Which key does it use?](quick-start.md#which-key-does-it-use). |
| `--no-key` | off | use the test model that repeats your message; do not ask for a key |
| `--model <id>` | automatic | OpenRouter model id, instead of the first free model that answers |
| `--no-password` | off | do not print the admin password in the summary |
| `--timeout <duration>` | `15m` | how long to wait for the pods |
| `--skip-checks` | off | turn the memory failure of preflight into a warning |
| `--chart-dir <dir>` | | install the charts from `charts/` of a checkout. Required for a build from source (`ambit version` says `dev`). |
| `--chart-repo <repository>` | `oci://ghcr.io/craftsman-apps/charts` | a mirror of the chart registry |
| `--registry-config <file>` | Helm's | Helm registry login file, for a private registry |

**Running from a checkout (contributors).** A build from source (`go build -tags dev -o ambit ./cmd/ambit`) has no chart version, so it needs `--chart-dir`, and two things must exist first:

1. The chart's dependencies: run `helm dependency build charts/ambit`. Without the packed files in `charts/ambit/charts/*.tgz`, `ambit local up` stops and names this command.
2. A console image that matches the chart. The chart uses its `appVersion` (`0.0.1`) as the image tag, so build `ghcr.io/craftsman-apps/ambit-console:0.0.1` (`docker build -t ghcr.io/craftsman-apps/ambit-console:0.0.1 .`), save it (`docker save -o console.tar ghcr.io/craftsman-apps/ambit-console:0.0.1`) and give the file to `--dev-load-archive console.tar`, which loads it into the kind node. If the image is missing, the pod stays in `ImagePullBackOff`, and the progress line names the image.

Then run `./ambit local up --chart-dir charts --dev-load-archive console.tar`.

When a pod waits for its container to start, the progress line (every 10 seconds) names the image and how long ago the pod was created, for example `waiting for ambit-clickhouse-0 (starting image clickhouse/clickhouse-server:26.3.83.10, pod created 4m10s ago)`. A large image can take minutes to download on a slow connection.

The CLI uses only the kubectl context `kind-<name>` and gives back your previous current context after kind creates the cluster. It keeps an existing OpenRouter Secret on a repair unless you give a new key. Proxies: the CLI and the kind node use `HTTPS_PROXY` and `NO_PROXY` from the environment.

Two runs at once: `ambit local up` and `ambit local down` take the lock file `<name>.lock` next to the state file for the whole run. A second run for the same name stops at once with exit 1 (`another ambit local up or down for "<name>" is running`). The lock is the operating system's file lock, so it ends with the process, also after Ctrl-C, a crash or `kill -9`. A release that an earlier, stopped run left in `pending-install` or `pending-upgrade` is marked failed and upgraded: `ambit local up` does this only on a cluster it created. The names `con`, `prn`, `aux`, `nul`, `com1` to `com9` and `lpt1` to `lpt9` cannot be used, on every system, because Windows does not allow them as file names.

## ambit local down

Deletes the kind cluster that `ambit local up` created, after it asks (`--yes` skips the question). Flag: `--name`. It changes nothing else.

## ambit local password

Sets a new password for `admin@ambit.local` of the local cluster and prints it (one line, so `PW=$(ambit local password)` works). Ambit keeps only a hash of the password, so it cannot print the old one; the old password stops working. It waits until the console has applied the new password. Flag: `--name`.

## ambit local status

The status of the local Ambit: the same as `ambit check --summary --local` (and `ambit status --local`), see [ambit status](#ambit-status). Flags: `--name`, `--port`, `--https-port`, `--output json`. It adds the local lines (Docker, the kind cluster, the host ports) to the summary of the cluster `kind-<name>`, whatever the current context is.

`local up` repair, `local down`, `local password` and `ambit upgrade --local` act only on a cluster with both marks of `ambit local up`, a state file and a node label; see [A cluster that ambit did not create](install-by-hand.md#a-cluster-that-ambit-did-not-create).

## ambit connect

```sh
ambit connect <claude-code|codex|opencode|cursor> --url <llm address> [--model <model id>]... [flags]
ambit connect <hermes|kilocode|pi> --url <llm address> [--model <model id>]... [--mcp-url <mcp address>] [flags]
ambit connect claude-desktop-mcp --url <mcp address> [flags]
```

Adds Ambit's entries to the user-level config file of a coding tool, stores the key in the keychain of your computer, and ends with one test call in the tool's own request format. It never writes the key to a config file, and it never changes a project file. For what it writes for each tool, see [Connect your coding agents](guides/coding-tools.md#before-you-start). For `cursor` it prints the steps and writes nothing.

**Models.** Repeat `--model` for several models; the first is the default. Without `--model`, connect reads the models that the key may use from the gateway (`GET /v1/models`, see [Which models a tool shows](guides/coding-tools.md#which-models-a-tool-shows)), prints them, and uses all of them; it stops with an error when the gateway refuses the key or lists no model. What each tool gets:

| Tool | Models written |
|---|---|
| `opencode`, `kilocode`, `pi` | Every model, in the provider's model list in the config file. These tools do not read the list from the gateway. |
| `claude-code` | The default model. Claude Code reads the list from the gateway when `CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY=1`, which connect now sets in `env`; it shows only IDs that contain `claude` or `anthropic`. |
| `hermes` | The default model. Hermes Agent (releases with `providers:`) reads the list from the gateway. |
| `codex` | The default model in `config.toml`. With two or more models, also one profile file for each model, `$CODEX_HOME/<name>.config.toml` (default `~/.codex/<name>.config.toml`), which Codex 0.134.0 and later reads for `codex --profile <name>`. The name is made from the model ID: lowercase letters and digits joined by dashes, for example `nvidia/nemotron-3-super-120b-a12b:free` gives `nvidia-nemotron-3-super-120b-a12b-free` (a repeated name gets `-2`, `-3`). Codex shows no model list for a custom provider. With one model there is no profile file. |
| `cursor` | One "Model name" step for each `--model` (nothing is written, and the gateway is not read: without `--model` the step shows `<model-id>`). |

Run `ambit connect` again to add models or take them out, or to refresh the list after an administrator changed your access: the list in the file is replaced by the new one, and the person's own entries stay (for Codex: Ambit's profile files are rewritten, the profile file of a model that you may not use any more is deleted, and your own files stay). Give the same other flags as before (for example `--mcp-url`: a connect without it takes the MCP entry out). It is no conflict. For opencode, Kilo Code and pi: if you picked another model of the list in the tool and it is still in the list, it stays the default; if it is not in the list any more, the first model is the default. For the other tools the first model is always the default. Disconnect removes what the last connect wrote. `--dry-run` cannot read the gateway, so it needs `--model`.

For `opencode` it runs `opencode --version` first. opencode 2 sends model calls from a background service that does not see your terminal, so for opencode 2 connect writes the key to the key file `~/.config/ambit/opencode-key` (`$XDG_CONFIG_HOME/ambit/opencode-key` when that variable is set; mode `0600`, readable only by you on Windows too) and the provider reads it with `{file:<path>}`. It writes the opencode 2 format (`providers`), or the older `provider` format when the file uses it; other providers stay. It adds no shell function, removes the function that an earlier connect added for opencode 1, and ends with the line to restart the service: `opencode service restart`. Like the header file of `claude-desktop-mcp`, the key file's content is never printed and the state file records only its SHA-256 hash. When `opencode --version` does not answer, connect sets up opencode 2 and says so. For opencode 1 it writes the `provider` format with `{env:AMBIT_API_KEY}` and adds a shell function that sets the variable, as before; it replaces the entry of an earlier connect for opencode 2 and deletes that connect's key file (a key file changed after connect stays, with a warning).

`hermes`, `kilocode` and `pi` add Ambit as an OpenAI-compatible provider (Chat Completions) and make it the default model, as in [Connect your coding agents](guides/coding-tools.md#hermes-agent):

- `hermes` changes `$HERMES_HOME/config.yaml` (default `~/.hermes/config.yaml`; on Windows `%LOCALAPPDATA%\hermes\config.yaml`). The provider `ambit` under `providers:` reads the key with `key_cmd: "<path of ambit> key print --url <llm>"`. Ambit's lines are marked blocks, as in Codex; a `model:` block that `--force` replaces stays in the file as `# ambit-replaced:` comments and comes back at disconnect. A YAML file that does not parse, or a `providers:` or `mcp_servers:` section that is not a block mapping, stops the command.
- `kilocode` writes the key to `~/.config/ambit/kilo-key` (`$XDG_CONFIG_HOME/ambit/kilo-key` when that variable is set; mode `0600`, readable only by you on Windows too) and changes the global Kilo file in `$XDG_CONFIG_HOME/kilo/` or `~/.config/kilo/` (the first that exists of `kilo.jsonc`, `kilo.json`, `opencode.jsonc`, `opencode.json`, `config.json`, else a new `kilo.jsonc`). The provider `ambit` reads the key with `{file:<path>}`: the Kilo Code extension for VS Code starts Kilo in the background, where the environment of your terminal is not seen, and Kilo cannot run a command for the key.
- `pi` changes `$PI_CODING_AGENT_DIR` (default `~/.pi/agent/`): the provider `ambit` in `models.json` with `"apiKey": "!<path of ambit> key print --url <llm>"`, and `defaultProvider` and `defaultModel` in `settings.json`.
- `--mcp-url <mcp address>` adds the MCP server `ambit` with the same key, which must have the scope LLM and MCP. Hermes reads MCP headers only from its config or from environment variables, so its entry is the `mcp-remote@0.14.3` bridge with the header file `~/.ambit/hermes-mcp-headers.txt` (mode `0600`; Node.js is needed). Kilo Code gets `mcp.ambit` with the header `Bearer {file:<key file>}`. pi gets `mcpServers.ambit` in `mcp.json` with `"auth": { "provider": "ambit" }`, which sends the key of the provider `ambit`; pi allows that only over `https` or to `localhost`, so connect stops for another `http` address.

`claude-desktop-mcp` connects Claude Desktop to Ambit's MCP tools, as in [Claude Desktop with Ambit's MCP tools](guides/claude-desktop-mcp.md). `--url` is the MCP address (for example `http://mcp.localtest.me:8080/mcp`) and `--model` is not used. It adds the entry `mcpServers.ambit` (the `mcp-remote@0.14.3` bridge started with `npx`, with `--allow-http` for an `http` address whose host is not `localhost`, `127.0.0.1` or `::1`) to `claude_desktop_config.json` (macOS `~/Library/Application Support/Claude/`, Windows `%APPDATA%\Claude\`, Linux `$XDG_CONFIG_HOME/Claude/` or `~/.config/Claude/`). It writes the key to the header file `~/.ambit/mcp-headers.txt` (mode `0600`, readable only by you on Windows too), because `mcp-remote` reads the key only from a file or from the config. It is one of the files `ambit connect` writes that hold the key (the others are the opencode 2 and Kilo Code key files and the Hermes header file): its content is never printed, and the state file records only its SHA-256 hash. A header file that Ambit did not write is a conflict. It makes no test call: restart Claude Desktop and check Connectors. `ambit disconnect claude-desktop-mcp` removes the entry and deletes the header file while it still holds what connect wrote.

Steps: read and parse the files (a file that does not parse stops the command, nothing is changed), find conflicts, get the key, print the diff of every file, ask `Write these changes? [y/N]`, store the key, write the files (each existing file is first copied to `<file>.ambit.bak`, mode `0600`, only the latest copy is kept), write the state file, make the test call. If a write fails after another file was written, the written files are put back.

| Flag | Meaning |
|---|---|
| `--url <address>` | Required. The LLM gateway address, for example `https://llm.example.com`. It is normalised: scheme and host in lower case, no trailing `/` and no trailing `/v1`. Must be `http` or `https`. |
| `--model <id>` | The model ID that clients send (the provider's ID). Repeat the flag for several models; the first is the default. Without it, connect reads the models that the key may use from the gateway. Not used by `claude-desktop-mcp`; required with `--dry-run`. In a command that connect prints (the one with `--force`), an ID that your shell would change is quoted for your shell: zsh reads a word that starts with `=` as a path, PowerShell and fish have their own quote rules (the shell is `$SHELL`, and PowerShell on Windows). |
| `--console-url <address>` | The console address. It is saved so that `ambit disconnect` can print the page where you revoke the key. |
| `--key-file <path>` | Read the key from this file. Without it: `AMBIT_API_KEY`, then a hidden prompt. A key is never a flag value. |
| `--replace-key` | A key is stored for this address: ask for a new one and replace it. Without the flag the stored key is reused and nothing is asked. |
| `--key-store keychain\|file` | Force a store. Default: the keychain, and a `0600` file only on Linux or BSD without a Secret Service (with a warning). |
| `--mcp-url <address>` | `hermes`, `kilocode` and `pi` only (exit 2 for another tool): also add the MCP gateway at this address as the MCP server `ambit`. |
| `--shell bash\|zsh\|fish\|powershell\|none` | opencode 1 only: the shell that gets the function. Default: detected. `none` prints the function and writes nothing. opencode 2 gets no function, so the flag is not used. |
| `--dry-run` | Print the diff of every file and the key action. Write nothing, store nothing, delete nothing, ask for no key and make no test call. Exit 1 when the real run would stop (a conflict, a file that does not parse, an opencode v2 file with opencode 1), else 0. |
| `--force` | Replace a conflicting entry that Ambit did not write. The old value is saved for `ambit disconnect`, except these, which stay only in the backup file and are not put back: `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_API_KEY`, `CLAUDE_CODE_USE_BEDROCK`, `CLAUDE_CODE_USE_VERTEX`, `CLAUDE_CODE_USE_FOUNDRY` and an old `provider.ambit` or `providers.ambit` of opencode, an old `provider.ambit` or `mcp.ambit` of Kilo Code, and an old `providers.ambit` or `mcpServers.ambit` of pi. In Hermes' `config.yaml`, replaced lines stay as `# ambit-replaced:` comments, as in Codex. A Codex profile file that you wrote with the same name (`~/.codex/<name>.config.toml`) is a conflict too; `--force` replaces it and keeps the old file in `<file>.ambit.bak` (the backup is not put back at disconnect). A `model_providers.ambit` of Codex that you wrote with dotted keys (`model_providers.ambit.base_url = "..."`, also as `ambit.base_url` under `[model_providers]`) or as an inline table (`ambit = { ... }`) is replaced too, one line each; a value over several lines stops the command with nothing changed. |
| `--no-test` | Skip the test call. |

On Windows, `ambit connect opencode` for opencode 1 asks PowerShell for its execution policy. Windows PowerShell 5.1 starts with the policy `Restricted`, and under `Restricted` or `AllSigned` it does not load the profile that holds the function. Then connect still writes the function, prints a `warn` line, and prints `next: Set-ExecutionPolicy -Scope CurrentUser RemoteSigned`. Ambit never changes the policy: run that command yourself, or use `--shell none`.

The key is checked for the format `ambit_` and 43 letters and digits. If the same command ran before and nothing changed, it prints `✓ <tool> is already connected to <url>` and makes only the test call. If the test call fails, the config stays; the output says what failed and ends with `to undo: ambit disconnect <tool>`. When a connect moves a tool to a new `--url` and no other tool uses the key of the old address, that key is deleted from the keychain, with the line that reminds you to revoke it.

`connect`, `disconnect` and `key set` take the lock file `connect.json.lock` next to the state file, so two runs at the same time do not lose a record. A second run waits up to 10 seconds, then stops with exit 1. The lock is the operating system's file lock, so it ends with the process, also after Ctrl-C or a crash; the file itself stays.

## ambit disconnect

```sh
ambit disconnect <claude-code|codex|opencode|cursor|claude-desktop-mcp|hermes|kilocode|pi> [flags]
ambit disconnect --all [flags]
```

Removes exactly what `ambit connect` added, and keeps every other byte of the file when nothing changed in between. For Codex, opencode and Hermes this needs the state file `connect.json`: without it, the blank line that connect added before a block stays. An entry that you changed after connect stays, with a `!` line. A tool that is not recorded in the state file prints `✓ <tool> is not connected (nothing recorded)`; for Codex, opencode and Hermes, a marked block that is found is still removed. For opencode 2 and Kilo Code it also deletes the key file, and for Hermes the header file, while it still holds what connect wrote. When no other tool uses the key, the stored key is deleted. That does not revoke it: the last line says to revoke it in the console. With `--revoke`, each key that is deleted is first revoked at the console (`DELETE /api/keys/self`, see [Personal API keys](api-keys.md#revoke-a-key)). A key the console does not know (revoked or stopped already) gives a warning and is deleted. Any other failure (network, `429`, `5xx`) keeps the stored key and exits 1; the tools are already disconnected, and `ambit disconnect --all --revoke` finishes the work. A key stored with `ambit key set` is deleted only by `--all`. Disconnect never deletes what a link points to: when a file that it would delete is a symbolic link (for example a Codex profile file that you linked into a folder of your own), it leaves the link and the file, and prints a `!` line that names the link and where it points; remove the link yourself if you want it gone. This holds for every tool. A connect that stopped before it wrote its files (the state file already holds its plan, for example after Ctrl-C or a crash) is undone by `ambit disconnect` too, and a later `ambit connect` finishes it. A `CODEX_HOME` that is a link to the folder of an earlier connect is the same folder: the profile files stay and are found again.

| Flag | Meaning |
|---|---|
| `--all` | Every tool recorded in the state file. It cannot be used with a tool name (exit 2). |
| `--console-url <address>` | Overrides the console address saved at connect, for the last line. |
| `--keep-key` | Do not delete the stored key, even when no tool uses it. |
| `--revoke` | Revoke each key that is deleted, at the console. Needs the console address (`--console-url`, or the one saved at connect; else exit 2 and nothing changes). Cannot be used with `--keep-key` (exit 2). `--dry-run` prints `would revoke the key for <address> at <console>` and calls nothing. |
| `--dry-run` | Print the diffs and change nothing. |

## ambit key print

```sh
ambit key print --url <llm address> [--reveal]
```

Prints the key that `ambit connect` stored for the address to standard output, with a line end and nothing else. The tools that `ambit connect` configures run this command each time they start. It reads the keychain or the key file only: no network and no cluster. On a terminal it refuses (exit 2) unless you add `--reveal`. If no key is stored, it exits with 1 and writes the reason to standard error. It prints the key whenever its output is not a terminal (that is how the tools read it), so do not run it where its output is logged. It is the only command that prints a key as it is. See [Where the Ambit CLI keeps the key](api-keys.md#where-the-ambit-cli-keeps-the-key) for what the keychain protects and what it does not.

## ambit key set

```sh
ambit key set --url <address> [--key-file <path>] [--key-store keychain|file] [--console-url <address>]
```

Stores a key for the address without connecting a tool, so that `ambit key print --url <address>` prints it. Use it for a helper that runs `ambit key print`, for example the `headersHelper` of a managed Claude Desktop ([Claude Desktop with Ambit's MCP tools](guides/claude-desktop-mcp.md)). The key comes from `--key-file`, else `AMBIT_API_KEY`, else a hidden prompt, and must be in the Ambit format. A key already stored for the address is replaced; when the old key was in the other store, it is deleted there. It prints `✓ key for <address> stored in <store>`, and never the key. A file that holds the key and that `ambit connect` wrote for the address (the opencode 2 and Kilo Code key files, the `claude-desktop-mcp` and Hermes header files) gets the new key too, with the line `✓ wrote the new key to <file>`; a file that was changed after connect keeps its content, with a warning. A running opencode service keeps the old key until you run `opencode service restart`; restart Kilo Code, and run `/reload-mcp` in Hermes. Hermes and pi read the key with `ambit key print`, so their model calls use the new key without a change. A later `ambit connect` to the same address reuses the key. `ambit disconnect --all` deletes a stored key that no tool uses.

## ambit key create

```sh
ambit key create --console-url <console address> [--name <name>] [--scope llm|mcp|both] [--expires 30d|90d|365d] [--show] [--url <address>] [--key-store keychain|file] [--no-browser]
```

Creates a personal key for you and stores it, so that you do not open the browser, copy the key and run `ambit key set`. It makes the same key as **Keys > Create key** in the console, with the same choices and the same rules (the inactivity limit and the longest end date that your administrator set). The key is stored like `ambit key set` stores it: in the keychain, or in the key file where there is no Secret Service. You can use it at once: `ambit key print --url <address>` prints it, and `ambit connect` reuses it. A key already stored for the address is replaced; the old key is not revoked and works until it ends or you revoke it. It works with any console, also the one of `ambit local up` (`--console-url http://console.localtest.me:8080`).

The command cannot sign in to the console by itself, so you confirm it in the browser (device sign-in):

1. The command prints `Open <console>/cli and enter the code ABCD-2345`, and opens the page in your browser when it runs on a terminal (not with `--no-browser`). The page address holds no code.
2. On the page, type the code. The page shows what the command asks for (key name, scope, end date), the name of the computer (`cli <host>`, which the command sends itself and which the console cannot check) the address that the command connected from (as the Gateway saw it: the address of a network, not of the computer; the page shows none when the Gateway wrote none) and the time of the request. When that address is private, loopback, link-local or shared (10/8, 172.16/12, 192.168/16, 100.64/10, fc00::/7 and the like), the page says that a node or a load balancer often puts its own address in place of the caller's: the address is then the same for every request and does not show who started the command. Rely on the other rows and on your own memory of starting the command. Choose **Confirm** only if you started the command yourself, just now. **Deny** ends it.
3. The command waits up to 10 minutes. After your confirmation it makes the key at once, and the sign-in ends. Nothing about the sign-in is stored on your computer.

The sign-in lets the command make this one key only: it works once, for 5 minutes, only for the name, scope and end date that you saw. If the code is not confirmed in 10 minutes, or the request is gone, the command prints `sign-in expired` and exits with 1: run it again. A wrong code typed in the console is refused; after 5 wrong codes in 10 minutes you must wait. The console records who opened, confirmed or denied a request in **Settings → All keys** (the history, which administrators see), with the computer name and the key name, and never the code.

| Flag | Default | Meaning |
|---|---|---|
| `--console-url <address>` | none, required | The console address, for example `https://console.example.com`. `http://` is accepted only for `localhost`, `127.0.0.1`, `[::1]`, `localtest.me` and `*.localhost` names (and `*.localtest.me`) (a local install), because the key would cross the network unencrypted. With `http://` the command also checks the connection itself: it refuses to connect to an address that is not a loopback address, and it never uses a proxy for it. |
| `--name <name>` | `ambit CLI on <this computer>` | The name of the key, 1 to 100 characters. The name is shown on the console page and kept in the history, so a value that looks like a key or a token is refused (exit 2). The command prints who confirmed the request (`key "..." created for <address>`); `--output json` has it as `owner`. |
| `--scope llm\|mcp\|both` | `both` | What the key opens. Repeat the flag or separate with commas: `--scope llm,mcp` is `both`. |
| `--expires 30d\|90d\|365d` | `90d` | The end date, counted from now: 30, 90 or 365 days, as in the console. The console refuses a date later than its longest end date; the command then says so, and `--expires 30d` is the safest. |
| `--show` | off | Print the key once, on standard output, and nothing else there. Without it, the key is printed nowhere. |
| `--url <address>` | the LLM address that the console reports (the MCP address for `--scope mcp`) | The address to store the key for. |
| `--key-store keychain\|file` | keychain | Where to store the key, as in `ambit key set`. |
| `--no-browser` | off | Do not open the browser. |
| `--keyring-service <name>` | `ambit` | The keychain service name. |

All other lines (the code, progress, the result) go to standard error, so `KEY=$(ambit key create --console-url <address> --show)` holds only the key. The key is never in a web address, a log, an error message, `--verbose` output or `--output json`, unless you add `--show`: then `--output json` prints `{"id", "name", "scope", "url", "store", "expires", "until"}` and the field `key` on standard output. `ambit key create` never prints the sign-in secret either. Text that the console sends (the code, an error message, the key ID, the name, the address of the person who confirmed) is printed without control characters, so it cannot change your terminal. If the administrator switched the sign-in of commands off (`apiKeys.deviceSignIn: false`), the command says so and tells you to create the key in the console. If API keys are switched off altogether (`apiKeys.enabled: false`), the command says that, and that an administrator must switch them on: the console page cannot help then. The console limits how often one caller address may start a sign-in (a burst of 5, then one every 3 seconds, and at most 20 waiting requests), using the address that the Gateway wrote when it is a public one (a private or shared address is the same for every caller behind a load balancer, so those starts have only the limit for all callers); a start that is too fast answers `429`. To make the Gateway see each caller's real address, an administrator sets `gateway.service.externalTrafficPolicy: Local` ([Keep the callers' addresses](install.md#keep-the-callers-addresses)).

If the key is made but cannot be stored (for example you denied the keychain), the command exits with 1 and does not lose the key silently: it prints the key ID and says to revoke the key in the console (`<console>/keys`) and run the command again, or to use `--key-store file`. With `--show`, the key is printed before the error, so that you can still save it (with `--output json` it is printed on standard error, because standard output holds the one JSON document).

| Case | Exit |
|---|---|
| The key is made and stored | 0 |
| Missing or bad `--console-url`, `--url`, `--name`, `--scope`, `--expires` or `--key-store`; a positional argument | 2 |
| The sign-in was denied, expired or failed; the console refused the key (keys switched off, name or end date not allowed, too many keys, not allowed for you); the console cannot be reached; the key is made but cannot be stored | 1 |

`connect`, `disconnect`, `key set` and `key print` print text only: `--output json` is a usage error (exit 2). They use the exit codes 0, 1 and 2, and never 3. A failure, including an error text from the operating system, goes through the same redaction as the other commands.

| Case | Exit |
|---|---|
| Done, including "already connected", warnings, and a `--dry-run` that finds no problem | 0 |
| Unknown tool, missing `--url`, `--dry-run` without `--model`, an empty `--model`, `--all` with a tool name, a bad `--url`, a key that is not in the Ambit format, `--output json`, an unknown flag, `--mcp-url` with a tool other than `hermes`, `kilocode` and `pi`, an `http` `--mcp-url` for `pi` whose host is not `localhost`, `--revoke` without a console address or with `--keep-key`; no terminal and no `--yes` | 2 |
| A config file that does not parse, both `opencode.json` and `opencode.jsonc`, an opencode v2 config with opencode 1 | 1 |
| A conflict without `--force`, also under `--dry-run` | 1 |
| A keychain error on macOS or Windows, a locked Secret Service | 1 |
| A write that failed (permission, file held open, file changed while ambit worked) | 1 |
| `ambit` runs from a temporary npx copy | 1 |
| The test call failed | 1 |
| `ambit key print`: no key stored | 1 |
| `--revoke`: the console did not revoke the key (network, `429`, `5xx`) | 1 |

## ambit check

Reads the cluster and prints one line per check: `✓` pass, `!` warning, `✗` failed, `?` unknown (the CLI could not look: a missing permission or an endpoint that does not answer; the line names the permission), `-` n/a (the check does not apply). It changes no object. Two checks are active and say so: the health probes open a port-forward to a pod, and `--deep` sends one test call per model.

Without flags it first prints the summary (see [ambit status](#ambit-status)), then runs the checks that apply: the pre-install group when Ambit is not installed; else the health group, and the production group unless `console.url` is under `localtest.me`. `--pre` prints no summary, and `--output json` prints only the list of results, so a script that reads it does not change.

| Flag | Meaning |
|---|---|
| `--pre` | the pre-install group |
| `--summary` | print only the summary, run no check: the same as [`ambit status`](#ambit-status). It cannot be used with `--pre`, `--production`, `--no-production`, `--deep`, `--fail-on-unknown` or `-f` (exit 2). |
| `--local` | with `--pre` (or alone): also the local group (Docker and ports, as `ambit local up` checks them). With `--summary`: read the kind cluster that `ambit local up` made, whatever the current context is. Works without `--pre`. With `--name`, `--port`, `--https-port` |
| `-f`, `--values <file>` | values file for the pre-install checks R4 and R5 |
| `--production` / `--no-production` | run or skip the production group |
| `--deep` | one test call per Ready model (a few tokens each) and an audit-record check (the OpenTelemetry Collector's count of records sent to ClickHouse must grow within 60 s of a test call). Reads a gateway token from `AMBIT_TOKEN`. |
| `--fail-on-unknown` | exit 1 when a check could not look, for CI that must prove every check ran |

`--output json` prints a list of `{"id", "group", "status", "message", "next", "source"}`.

**In CI and scripts, run `ambit check --fail-on-unknown`.** Without it, a check that could not look is `?` and the exit code stays 0. If `KUBECONFIG` points to a file that does not exist, every check is `?` and the command exits 0. With `--fail-on-unknown` the same run exits 1. A `--kubeconfig` or `--context` that you pass on the command line and that cannot be used exits 2 in both cases.

| ID | Group | Check | Source |
|---|---|---|---|
| R1 | pre | Kubernetes 1.30 or later | live objects |
| R2 | pre | you can create what an install creates: CRDs, namespaces (and the right to label the release namespace, asked only when it has no Pod Security label), ClusterRoles, ClusterRoleBindings, ValidatingAdmissionPolicies and their bindings, and Deployments, StatefulSets, PersistentVolumeClaims, Secrets, Services, ServiceAccounts, Roles and RoleBindings in the namespace | live objects |
| R3 | pre | which of the releases `ambit-crds` and `ambit` are installed, and their versions | live objects |
| R4 | pre | a default StorageClass when the chart's own ClickHouse is on (it is on unless your values say `evidence.enabled: false` or set `evidence.clickhouse.external.host`), and when the chart's own Valkey is on with its volume (`limits.enabled`, no `limits.valkey.external.address`, `limits.valkey.persistence.enabled` not false) | values (`-f`), live objects |
| R5 | pre | the TLS Secret named in `gateway.tls.certificateSecret` exists | values (`-f`), live objects |
| R6 | pre | third-party CRDs installed by another tool are not older than this version needs | live objects |
| L1 | local | Docker is running | docker |
| L2 | local | the container runtime is supported (not rootless Docker, not Podman) | docker |
| L3 | local | memory for Docker: warning below 6 GB, failure below 4 GB | docker |
| L4 | local | the two ports are free | host |
| L5 | local | no kind cluster with the name, or one that `ambit local up` created | docker |
| H1 | health | both releases are deployed, at the same version | live objects |
| H2 | health | the third-party and Ambit CRDs are Established | live objects |
| H3 | health | every pod is Ready, else the reason | live objects |
| H4 | health | the gateway answers its readiness endpoint (active: port-forward) | live objects |
| H5 | health | Dex answers its discovery document (active: port-forward) | live objects |
| H6 | health | the chart's ClickHouse answers a ping when evidence is on (active: port-forward); a warning when `evidence.enabled` is false, because then no request is recorded durably, refused ones too | values, live objects |
| H7 | health | every Model, Server and AccessRule is Ready | live objects |
| H8 | health | with `--deep`: each Ready model answers a test call | live objects |
| H9 | health | the chart's ClickHouse volume will not fill before `evidence.retention` ends. A warning names the days until it is full ("the disk fills in 41 days; retention is 365 days") and the two settings to change. It uses the current fill of the volume and the net growth: the mean size of the last 7 full days of audit data (fewer when there is less history), less the days that expire. The retention is the one the table `otel_logs` really has (the collector sets it when it creates the table). It is `n/a` (`-`) without `pods/exec`, with less than 2 full days of data, with `evidence.enabled` false or with an external ClickHouse (the CLI cannot read that disk: watch the storage of the service). A warning does not change the exit code | values, one `SELECT` in the ClickHouse pod |
| H10 | health | no `Server` that runs from an image and speaks `streamable-http` or `sse` has a name that ends in `-proxy` or `-headless` (the policy `ambit-mcpserver-proxy-accounts` refuses its Services, so it does not start). A failure names the servers; see [Upgrading](upgrading.md#servers-with-a-name-that-ends-in--proxy-or--headless) | live objects |
| H11 | health | lists each Deployment or StatefulSet made from a ToolHive object that uses Ambit's own Secrets: its namespace, the ToolHive object it was made from, and the Secret name. The check matches Secrets by name in every namespace; the admission policy `ambit-toolhive-workload-secrets` uses the same rule in the namespaces of its `namespaceSelector` only. A warning; it reads only metadata and pod templates, never Secret data. Passes when there is no such workload or no ToolHive | live objects |
| P1 | production | `gateway.replicas` is 2 or more, with a PodDisruptionBudget and 2 Ready replicas | values, PDB, Deployment |
| P2 | production | `bootstrapAdmin.enabled` is false | values |
| P3 | production | HTTPS: `console.url` uses HTTPS, `gateway.tls` is set, the certificate covers the hosts and is valid for 14 more days | values, Secret (certificate only) |
| P4 | production | evidence is on and its pods are Ready; with `--deep`, the collector sends a test call's audit record to ClickHouse | values, pods; with `--deep`, collector metrics |
| P5 | production | limits are on and `limits.failureMode` is set by you | values you supplied |
| P6 | production | the budget counts survive a restart: the chart's Valkey keeps them on a volume, or an external Valkey is set (warning only) | values; the chart version when the values do not say |
| P7 | production | protection is on when any MCP Server exists | values, objects |
| P8 | production | alerts are on when the Prometheus Operator is installed | values, CRDs |
| P9 | production | one console replica, Ready | values, Deployment |
| P10 | production | every Model's credentials are in an existing Secret, or in the gateway's cloud identity | objects, Secret existence, values |
| P11 | production | `access.mode` is `enforce` (audit-only mode is a warning, with the days since `modeSince`); with `--deep` in audit mode, it fails when a test call's audit record does not reach the store. A line under it counts the audit-mode call records of the last 24 hours with a missing or failed mark (a warning above 0). While a mode switch or rules change is not active, another line (a warning) names the object agentgateway rejected, the gateway's reason and the next step | values, `ambit-access-mode`, collector metrics; the line reads ClickHouse |
| P12 | production | an AccessRule's `users` match verified emails only: a warning when `accessRules.usersRequireVerifiedEmail` is false | values |
| P13 | production | the release namespace and the grants namespace (`<namespace>-grants`, or `connections.grantsNamespace`; it exists with `mcp.enabled`, and a missing one is no problem) have a Pod Security level (`pod-security.kubernetes.io/enforce`); a warning when one has none or `privileged` | Namespace |
| P14 | production | the agentgateway controller and the ToolHive operator write only in the namespaces that the values list: a warning when `agentgateway.rbac.gatewayNamespaces` is empty or not set while the agentgateway RBAC and its service account are on (it happens after `helm upgrade --reuse-values` from a release before 0.8.0, or when `agentgateway.rbac.allowAllGatewayNamespaces` is true on purpose; the chart of 0.9.0 refuses the other cases; the next step of the warning is the `helm upgrade --set` that fixes it), or, with `mcp.enabled`, when `toolhive-operator.operator.rbac.scope` is not `namespace`. Ambit's admission policies name the listed namespaces only | values |

### Permissions

`ambit check` needs read access (`get`, `list`) to the Ambit objects (Models, Servers, AccessRules), Deployments, Pods, PodDisruptionBudgets and StorageClasses in the namespace, `list` on Deployments and StatefulSets in all namespaces (H11 reads their metadata and pod templates only, never Secret data), to CustomResourceDefinitions, and `get` on Secrets in the namespace: Helm keeps the release values in Secrets, P3 reads the TLS certificate, and P10 checks that each credentials Secret exists (without reading its values). The active checks need `create` on `pods/portforward`: the health probes, and P4 and P11 with `--deep`, which read the collector's metrics on port 8888 (one test call serves both). H9 and the mark-missing line under P11 need `create` on `pods/exec` in the ClickHouse pod: each runs one read-only `SELECT` there (H9 reads `system.disks` and `system.parts`) with the pod's own credentials, so the CLI never reads the ClickHouse password. Without that right the line is `?` and H9 is `-` (not checked, "needs pods/exec"): H9 is never `?` for this, so `--fail-on-unknown` stays at 0 because of it. With an external ClickHouse the CLI does not reach it: the line is `?` and the Audit page shows the same count, and H9 is `-`. R2 uses SelfSubjectAccessReviews, which every signed-in user may create. Without a permission, the check is `?` and names what is missing, for example `cannot get secrets in ambit-system`.

## ambit status

Prints what this Ambit is and how it is set, on one screen. It is `ambit check --summary`: fast, read-only, it opens no port-forward, runs no check and changes nothing. `ambit check` prints the same summary before its checklist.

```text
Cluster
  context prod-eu (https://1.2.3.4:6443), namespace ambit-system: reachable
Versions
  ambit CLI 0.10.0
  installed: ambit 0.6.0, ambit-crds 0.6.0 (deployed)
  the cluster runs an older version than this CLI: run ambit upgrade
Components: 7 of 8 ready
  ✓ ambit-console 1/1
  ✗ ambit-guard 0/1
Settings
  guard: on, injection guard audit
  audit: on
  limits: off
  front door: off
  OAuth: off
  access mode: enforce
  console: https://console.example.com
Objects: 3 models, 2 servers, 5 access rules
Agents: 4 (1 stopped: grok-bot-x7k2pq)
1 problem(s) found:
  ✗ ambit-guard is not ready (0 of 1)
Run `ambit check` for the details.
```

| Part | What it shows | Read from |
|---|---|---|
| Cluster | the context, the API server, the namespace, and whether the cluster answers. When it does not, the reason. | kubeconfig, one API call |
| Versions | the CLI, the installed charts `ambit` and `ambit-crds` with Helm's status, and a line when the cluster is older or newer than the CLI | Helm releases |
| Components | every Deployment and StatefulSet in the namespace: ready replicas and wanted replicas | live objects |
| Settings | guard (and the injection guard), audit, limits, front door, OAuth, access mode, the console URL, and the public URL when the front door is on | the computed Helm values |
| Objects | the number of Models, Servers and AccessRules | live objects |
| Agents | the number of agents and the names of the stopped ones | the agent records (ConfigMaps) |

The last lines list what is wrong (a release that is not `deployed`, two charts at different versions, a workload that is not ready, an object that is not Ready) and point to `ambit check` for the details. A part that the CLI is not allowed to read is left out or shown as `?`; it is not a problem of the install. The summary never prints a Secret, a key or a password: it reads only names, numbers and switches, and it hides a password in a URL. When the Helm releases cannot be read (no permission, or an error), the versions are `unknown` and the line says why; the workloads are still shown. A read that does not answer within 20 seconds is given up. The agent count comes from the records that the console writes; the CLI cannot check their signature, so it is what the cluster holds.

**Exit code.** 0 when the cluster could be read, also when something is wrong or Ambit is not installed. 1 when the cluster cannot be read (the line says why). 2 for a `--context` or `--kubeconfig` that you named and that cannot be used, and for flags that do not fit a summary.

**A local install.** Without Ambit in the current context (and without `--context`), `ambit status` shows the cluster that `ambit local up` made (the state file for `--name` exists), and says so, instead of only "not reachable". The exit code is then about the current context: a local cluster that is down does not turn a successful read into exit 1. A `--context` that you name is never replaced. `--local` reads that cluster whatever the current context is: it uses the context `kind-<name>`. It cannot be used with `--context`. The summary then has local lines:

```text
Cluster
  context kind-ambit (https://127.0.0.1:50123), namespace ambit-system: reachable
  Docker: running
  kind cluster ambit: running (created by ambit local up)
  ports 8080 and 8443: in use by Ambit
  console URL: http://console.localtest.me:8080
```

The line for the ports says `in use by Ambit` only when both are in use and the cluster is yours; one busy port is `in use`, because the cluster may have been made with other ports. To prove that `ambit local up` made the cluster, the status uses the same ownership check as `ambit check --local`, which can complete the state file of an `ambit local up` that was stopped early; it changes nothing else.

When Docker is stopped, or the kind node container is stopped, the line `next:` names the one command that fixes it: `start Docker Desktop, then run ambit local up`, or `docker start ambit-control-plane`. When there is no such cluster, it says `ambit local up`.

| Flag | Meaning |
|---|---|
| `--local` | read the kind cluster of `ambit local up` |
| `--name <name>` | with `--local`: name of the kind cluster (default `ambit`) |
| `--port`, `--https-port` | with `--local`: the host ports to look at (defaults `8080` and `8443`) |

`--output json` prints one object: `cluster` (`context`, `server`, `namespace`, `reachable`, `error`), `versions`, `components`, `settings`, `objects` (a count that cannot be read is `null`), `agents`, `local` and `problems`. When the cluster cannot be read, the object is still printed (`cluster.reachable` is `false`, `cluster.error` says why) and the exit code is 1; it is not the `{"error": ...}` document of a failed command.

## ambit init

Writes a values file for `ambit install` by asking questions. It never asks for a secret value: it asks for the name of each Secret and prints the `kubectl create secret` command to run. It needs a terminal (without one it stops with exit 2); a team that scripts installs writes the values file itself.

```sh
ambit init [--out values.yaml] [--gitops argocd] [--force]
```

| Flag | Default | Meaning |
|---|---|---|
| `--out <file>` | `values.yaml` | file to write. An existing file is refused (exit 1) without `--force`. |
| `--gitops argocd` | off | also write the Argo CD files of a configuration repository (below). Only `argocd` is accepted. |
| `--force` | off | overwrite `--out` and the Argo CD files |

The questions, in order (Enter takes the default in brackets): the console address; the LLM gateway host, whether the MCP gateway is on, and its host; the company sign-in (`oidc`, `github`, `saml`, `ldap` or `later`), with the name of the Secret for its secret (default `ambit-sso`); where the gateway tokens come from (your identity provider: issuer, audience and JWKS URL; or Ambit's Dex, for tests); the TLS Secret (default `ambit-tls`, or `none`, which `ambit check --production` fails); the audit log, its retention and an external ClickHouse; budgets, what happens when the budget store does not answer, and an external Valkey; tool protection; GitOps mode (repository, branch, directory, GitHub App ID and the Secret of its key); the number of gateway replicas.

```
Wrote values.yaml (24 settings).
Create these Secrets before ambit install (values are never written to files by ambit init):
  kubectl -n ambit-system create secret generic ambit-sso --from-literal=clientSecret=<client secret>
  kubectl -n ambit-system create secret tls ambit-tls --cert=<file> --key=<file>
Or let ambit install create them from files: ambit install -f values.yaml --secret-file ambit-sso/clientSecret=<file> --secret-file ambit-tls/tls.crt=<file> --secret-file ambit-tls/tls.key=<file>
Next: ambit install -f values.yaml
```

The file starts with a comment: the CLI version, the date, and that `ambit init` does not read it back, so edit it freely. Every setting it writes exists in the chart's `values.yaml` of the same version. The sign-in connector uses `$ENV_NAME` placeholders, and `dex.envVars` takes their values from the Secret you named.

### --gitops argocd

Argo CD renders the charts itself and keeps no Helm release, so `ambit install` is not used. `ambit init --gitops argocd` writes everything Argo CD needs, with the current directory as the root of your configuration repository:

```
<GitOps directory>/values.yaml                 the values file (the directory you answered, default ambit)
<GitOps directory>/crds/dependency-crds.yaml   the dependency CRDs (Gateway API, agentgateway, ToolHive) of this CLI
argocd/ambit-dependency-crds.yaml              Application: <GitOps directory>/crds, sync wave -2, ServerSideApply=true
argocd/ambit-crds.yaml                         Application: chart ambit-crds from ghcr.io/craftsman-apps/charts, sync wave -1
argocd/ambit.yaml                              Application: chart ambit, sync wave 0, with the values file of the repository ($values)
argocd/ambit-objects.yaml                      Application: the accessrules/, servers/ and models/ directories, sync wave 1
argocd-parent.yaml                             only if you asked for one parent Application (app of apps)
```

With a parent, `kubectl apply -n argocd -f argocd-parent.yaml` starts all four, in the order of their sync waves. Without one, apply the four in the order above and wait until each is Healthy. The output prints the Argo CD health check of Ambit's objects (`deploy/argocd/health.lua`) as the `argocd-cm` keys to add. `--out` cannot be used with `--gitops argocd`. To upgrade, run `ambit init --gitops argocd --force` with the newer CLI: it rewrites the chart versions and the CRD bundle, and you review the diff in a pull request.

## ambit install

Installs Ambit on any cluster: the dependency CRDs (Gateway API, agentgateway, ToolHive), then the Helm releases `ambit-crds` and `ambit`. The result is two ordinary Helm releases, so `helm list`, `helm history`, `helm upgrade` and `helm rollback` keep working. The chart version is always the CLI's own version: to install another version of Ambit, use that version of the CLI.

```sh
ambit install -f values.yaml [--secret-file <secret>/<key>=<path>]... [--dry-run] [--timeout 10m] [--chart-repo oci://...] [--registry-config <file>] [--yes]
```

| Flag | Default | Meaning |
|---|---|---|
| `-f`, `--values <file>` | required | values file; may repeat (later files win, as in Helm) |
| `--secret-file <secret>/<key>=<path>` | | create or update the Secret `<secret>` with the key `<key>` from the file's bytes before the install. May repeat. Only Secrets that the values name are accepted (see below). |
| `--dry-run` | off | check, render and let the API server validate everything; change nothing (see below) |
| `--timeout <duration>` | `10m` | how long to wait for the workloads |
| `--chart-repo <repository>` | `oci://ghcr.io/craftsman-apps/charts` | a mirror of the chart registry |
| `--registry-config <file>` | Helm's | Helm registry login file, for a private mirror |

Steps, each printed as one line with its duration:

1. **Target.** It prints `Installing Ambit <version> into context <context> (<API server>), namespace <namespace>` and asks `Install? [y/N]`. Without a terminal, `--yes` is required (exit 2). If the context or its API server cannot be found in the kubeconfig, it stops with exit 1 before it asks.
2. **Preflight.** The checks R1, R2, R4 and R5 of `ambit check --pre` (R5 is skipped when `--secret-file` writes the TLS Secret), and both charts render with your values. It stops (exit 1) when a Helm release of chart `ambit` or `ambit-crds` exists in any namespace (`use ambit upgrade`), also one left in `pending-install` or `pending-upgrade`. Without `list` on Secrets in all namespaces it checks the target namespace only, and says so. It also stops when the Deployment `ambit-console` exists without a Helm release: Ambit was installed by Argo CD or another tool, so change it there.
3. **Secrets** from `--secret-file`.
4. **Dependency CRDs**, by server-side apply with the field manager `ambit-cli`. A CRD that does not exist is created. A Gateway API CRD with a newer `gateway.networking.k8s.io/bundle-version` on the cluster is left alone, with a warning (another product, such as a service mesh, may own it). A Gateway API CRD with an older version, and an agentgateway or ToolHive CRD that differs from the one this CLI needs (found by a server-side dry run), is listed, and the CLI asks `Update these <n> CRDs? [y/N]`; `--yes` updates them. The answer `n` stops the install before anything is written.
5. **Charts** `ambit-crds`, then `ambit`, exactly as `helm install` would install them (client-side apply, Helm's Secret storage), so Helm 3 and Helm 4 can read, upgrade and roll them back. A release left pending is never changed on its own. Between the two, the release namespace gets the label `pod-security.kubernetes.io/enforce=baseline` (printed as `Namespace <namespace>: Pod Security level baseline`), unless it already has that label with any value. The step also lists the running pods that the level would refuse. `ambit upgrade` and `ambit local up` do the same. See [Pod Security and service accounts](install.md#pod-security-and-service-accounts).
6. **Wait** for the workloads, with progress every 10 seconds.
7. **Production checks**, the production group of `ambit check`. All pass: exit 0. Any fails: the failures are printed and the exit code is 3 (Ambit is installed and working; the setup is not production-ready yet).
8. **The bootstrap admin's password**, when `bootstrapAdmin.enabled` is not `false`. On a terminal, the CLI makes a password, writes only its hash into the Secret `ambit-initial-admin`, waits until the console has applied it, and prints the password once, after the lines above. Without a terminal it makes none and prints how to get one (`ambit admin reset-password`). A Secret that already has a `hash` is kept.

`--dry-run` writes nothing: no Secret, no CRD, no release, and it asks nothing. It prints the target, runs the preflight, then: the dependency CRDs go through a server-side apply with `dryRun=All` (the API server validates them and stores nothing); both charts are rendered; each rendered object whose kind exists on the cluster is validated by the API server (a server-side apply with `dryRun=All`), and an object whose CRD comes with the same install (on a fresh cluster: every Ambit and agentgateway object) is listed as "not validated: CRD not installed yet". Objects of a namespace that does not exist yet (on a fresh cluster: the release namespace and the grants namespace the chart creates) are validated in the namespace `default`. `--secret-file` files are read and checked (they exist and are not empty), not written. Exit 1 when the API server refuses an object.

```
Would apply 31 dependency CRDs (3 skipped: newer on the cluster: gateways.gateway.networking.k8s.io (...))
Would install ambit-crds 0.5.0 (12 objects) and ambit 0.5.0 (84 objects) in ambit-system
  validated by the API server: 41; not validated (CRD not installed yet): 43
    Deployment ambit-console: validated
    ...
Would create or update Secret ambit-sso key clientSecret, from ./sso-secret.txt
✓ dry run: nothing was changed
```

`--secret-file` reads the file, and the CLI redacts its content from every output line before it does anything else with it, also every line of a multi-line value such as a PEM key. It accepts only the Secret names that the values use: the `secretKeyRef` names in `dex.envVars`, `gateway.tls.certificateSecret`, `evidence.clickhouse.external.passwordSecret`, `limits.valkey.external.passwordSecret`, and `gitops.github.privateKeySecret` when `gitops.enabled` is true. A typo is a usage error (exit 2), so it never creates a stray Secret. The Secret is written with the Kubernetes API, not through Helm: the bytes are in no Helm release, `helm get values` cannot show them, and `helm uninstall` and `ambit uninstall` leave the Secret. An existing Secret gets only the given keys (a merge patch; the CLI never reads the Secret back, and its other keys and labels stay); a new one gets the label `ambitproject.dev/created-by=ambit-cli` (type `kubernetes.io/tls` for the TLS Secret, which needs `tls.crt` and `tls.key` in the same command). The namespace is created when it does not exist.

`ambit install` needs what `helm install` needs: the permissions that R2 lists.

## ambit upgrade

One command for the whole update: this CLI, then the cluster. `ambit update` is the same command under a second name. It keeps your settings: the Helm values that you or an earlier run set (for example `protection.enabled`, `limits.enabled`, `frontDoor.*`) stay.

```sh
ambit upgrade [-f values.yaml...] [--reuse-values] [--local [--name <name>]] [--skip-cli] [--secret-file ...] [--dry-run] [--timeout 10m] [--recover-pending] [--yes]
```

**Step 1, the CLI.** It looks up the latest release (one request to `https://github.com/craftsman-apps/ambit/releases/latest`; `AMBIT_DOWNLOAD_BASE` replaces the address, as for the install script). When it is newer than this CLI, `ambit upgrade` says how this CLI was installed (it reads the path of the running file) and shows the command:

| Installed with | Command |
|---|---|
| Homebrew | `brew upgrade craftsman-apps/tap/ambit` |
| npm (global) | `npm install -g @craftsman-apps/ambit@<version>` |
| Scoop | `scoop update ambit` |
| winget | `winget upgrade CraftsmanApps.Ambit` |
| install script, a downloaded file, `go install`, `npx` | none: it prints the exact command (`curl -fsSL https://ambitproject.dev/install.sh | sh`, `irm https://ambitproject.dev/install.ps1 | iex`, `go install ...@v<version>`, `npx @craftsman-apps/ambit@latest upgrade`) and stops with exit 1 |

For a package manager it asks `Update the CLI? [y/N]` (`--yes` skips it; without a terminal `--yes` is required), runs the command, checks that the new `ambit` in your `PATH` reports the new version, and runs it with the same arguments plus `--skip-cli`. The new CLI does step 2, so the cluster is upgraded with the charts of the new version. If the package manager does not have the release yet (a Homebrew formula is updated after the release), it stops with exit 1 and says so; the cluster is not touched. Without an answer from GitHub, it says so and goes on with step 2 at the version of this CLI. `--skip-cli` (or a development build) skips step 1: the cluster is upgraded to the version of this CLI.

**Step 2, the cluster.** It upgrades the dependency CRDs and the Helm releases of the charts `ambit-crds` and `ambit` (found by chart name) to this CLI's version. The releases are found by chart name, so an install made with `helm install` and other release names is upgraded under its own names. `ambit upgrade` and `helm upgrade` are interchangeable: a team can use both on the same install.

| Flag | Meaning |
|---|---|
| (no `-f`) | keep the values stored in the release, on top of the new chart's defaults (Helm's `--reset-then-reuse-values`). The question names the settings that stay (their names, never their values). |
| `--reuse-values` | the same as no `-f`; kept so that older commands work |
| `-f`, `--values <file>` | values file; may repeat. **Alone, the files replace all values**, as before 0.7.0: a value that is not in the files goes back to the chart's default. |
| `-f` with `--reuse-values` | the files go on top of the stored values: one value changes and the rest stays. New in 0.7.0 (it was a usage error before). |
| `--local` | the kind cluster that `ambit local up` made (the context `kind-<name>`), whatever the current context is; `--name` chooses it (default `ambit`). It needs Docker running and both marks of `ambit local up` (see below); it cannot be used with `--context`. |
| `--skip-cli` | do not look for a newer CLI |
| `--recover-pending` | mark a release left in `pending-install` or `pending-upgrade` as failed, then upgrade (see below). It asks first. |
| `--dry-run` | show what would change and change nothing. With a newer CLI it shows the command of step 1 and stops: the new CLI shows the cluster changes (`ambit upgrade --dry-run` again). Otherwise it renders both charts and lets the API server validate them. |
| `--secret-file`, `--timeout`, `--chart-repo`, `--registry-config` | as for `ambit install` |

Steps: the target and the question (`Upgrade Ambit 0.4.0 → 0.5.0 in context prod-eu (https://1.2.3.4:6443), namespace ambit-system`, the line `Your 3 settings are kept: limits.enabled, ...`, then `Upgrade? [y/N]`; the target is printed also with `--yes`), the preflight, the Secrets, the dependency CRDs (as for install: a newer Gateway API CRD is left alone, an existing CRD that differs is changed only after a question), `ambit-crds`, `ambit`, the wait and the production checks, with the exit codes of install. Before the question it lists the sections of [Upgrading](upgrading.md) for every release between the installed version and the new one. Upgrading to the installed version applies it again (a repair), and says so. It stops with exit 1 when Ambit is not installed in the namespace (`use ambit install`; when a cluster of `ambit local up` exists, the line says `ambit upgrade --local`), when Argo CD or another tool manages it, and when the installed chart is newer than the CLI (`use an ambit CLI of version X, or helm rollback`). The production checklist is skipped when `console.url` is under `localtest.me` (a local try), as in `ambit check`.

**Servers that would not start (check H10).** Before the question, `ambit upgrade` runs check H10 (the same rule as `ambit check`) and names each `Server` that runs from an image, speaks `streamable-http` or `sse` and has a name that ends in `-proxy` or `-headless`, with the link to [the upgrade note](upgrading.md#servers-with-a-name-that-ends-in--proxy-or--headless). It prints nothing when every name is fine or there is no `Server`; when you may not list `Server`s, it prints a line that starts with `?` and says so. It only reads, also with `--dry-run`.

**Workloads made from ToolHive objects that use Ambit's own Secrets (check H11).** Before the question, `ambit upgrade` runs check H11 (the same check as `ambit check`) and lists each Deployment or StatefulSet made from a ToolHive object that uses one of Ambit's own Secrets, with its namespace, the ToolHive object it was made from and the Secret name, as a warning. It reads only metadata and pod templates, never Secret data. It prints nothing when there is none; when you may not list Deployments and StatefulSets, it prints a line that starts with `?` and says so. It only reads, also with `--dry-run`. See [the upgrade note](upgrading.md#to-the-release-where-ambit-check-lists-workloads-made-from-toolhive-objects-that-use-ambits-own-secrets-090).

**The audit trail turns on (0.9.0).** Before the question, `ambit upgrade` says when this upgrade turns the audit trail on: the values that the upgrade installs (the stored values with your files on top, or your files alone with `-f`) do not set `evidence.enabled`, the chart's default is `true` since 0.9.0, and the installed release runs without the audit trail. The warning says that ClickHouse and the collector start, that they need about 2 GiB more memory (the ClickHouse limit is 2048Mi) and a volume of 10 GiB of the default StorageClass, and how to keep it off: put `evidence: {enabled: false}` in your values file, or write only that line into a new file and run `ambit upgrade --reuse-values -f <that file>` (`ambit upgrade` has no `--set`; with Helm the flag is `--reuse-values --set evidence.enabled=false`). It also says when the cluster has no default StorageClass, because the volume of ClickHouse would stay pending (check R4; the preflight then refuses the upgrade). With `evidence.clickhouse.external.host` set it says only that the records go to your ClickHouse. It prints nothing when your values set `evidence.enabled` (`true` or `false`) or when the audit trail runs already. It only reads, also with `--dry-run`, and `--yes` prints it and goes on. See [the upgrade note](upgrading.md#to-the-release-with-the-audit-trail-on-by-default-090).

**The chart refuses an empty gatewayNamespaces (0.9.0).** Before the question, `ambit upgrade` says when the values that it installs (the stored values with your files on top, or your files alone with `-f`) set `agentgateway.rbac.gatewayNamespaces` to an empty list or to `null`, while the agentgateway RBAC and its service account are on and `agentgateway.rbac.allowAllGatewayNamespaces` is not `true`: the chart of 0.9.0 refuses that, so the upgrade would stop at the Helm step. The warning says to list the namespaces of your gateways (it must include the release namespace) in your values file, or to set `agentgateway.rbac.allowAllGatewayNamespaces: true` on purpose, and names the section of [Upgrading](upgrading.md#to-the-release-where-the-chart-refuses-an-empty-gatewaynamespaces-090). The warning also appears when `agentgateway.rbac.create` or `agentgateway.serviceAccount.create` is `null`, because with stored values the subchart's default (on) can apply again. A key that your values do not set is not a problem: the chart's own list `[ambit-system]` applies (and `-n` fills it for another namespace). It only reads, also with `--dry-run`, and `--yes` prints it and goes on.

**A pinned console image.** Before the question, `ambit upgrade` compares `console.image.tag` in the values that it applies (the stored values with your files on top, or your files alone with `-f`) with the version of the new chart. When the tag differs, it names the tag and the version, and says to set `console.image.tag` to the new version in the values file passed with `-f` (with `--reuse-values` to keep the other stored values) or with Helm (`--reset-then-reuse-values --set console.image.tag=<version>`). The Ambit pods keep the old image otherwise. After the upgrade, it reads the containers of the Ambit Deployments and ends with a warning instead of a success when they do not run the new image, or when the images were not checked (the stored values could not be read, the Deployments could not be listed, or no container runs the console image repository). A mirror with the right tag, an image named by digest and a tag followed by a digest give no warning. It reads only, also with `--dry-run` (the warning before the question), and `--yes` prints the warnings and goes on. See [A pinned console image](upgrading.md#a-pinned-console-image).

**A local install.** `ambit upgrade --local` is the update command for a cluster that `ambit local up` made: it upgrades both charts, keeps your settings and leaves the model, the rule and your objects as they are. `ambit local up` creates and repairs such a cluster, and applies its quick-start values every time, so it resets a value that you changed; use `ambit upgrade --local` to upgrade. `--local` acts only on a cluster with both marks of `ambit local up`, a state file and a node label (the check of `ambit local down`); on another cluster it stops. On such a cluster a release left in `pending-install` or `pending-upgrade` by an earlier, stopped run is marked failed and upgraded without `--recover-pending` and without the 15-minute wait, as `ambit local up` does it: nobody else works on that cluster. `--local` takes the lock `<name>.lock` of `ambit local up` for the whole run, so a second `upgrade --local`, `local up` or `local down` for the same name stops at once (exit 1) instead of marking the first run's revision as failed. This recovery is available only there. Helm acts on the cluster of your kubeconfig and context: the Helm variables `HELM_KUBEAPISERVER`, `HELM_KUBETOKEN`, `HELM_KUBEASUSER`, `HELM_KUBEASGROUPS`, `HELM_KUBECAFILE`, `HELM_KUBETLS_SERVER_NAME` and `HELM_KUBEINSECURE_SKIP_TLS_VERIFY` are ignored.

A release that a stopped run left in `pending-install` or `pending-upgrade` is refused, because another person or a CI job may be in the middle of an upgrade:

```
✗ the release ambit is pending-upgrade since 2026-12-01T10:02:11Z (revision 8) — another install or upgrade may be running
  next: check that no helm or ambit command is working on it (helm history ambit -n ambit-system), then: ambit upgrade --recover-pending
```

On any other cluster, `--recover-pending` refuses while the pending revision is younger than 15 minutes (longer than the default `--timeout`), and says when to try again; there is no flag to skip this. Then it shows the revision, Helm's note on it and its age, and asks `Mark revision 8 of ambit as failed and upgrade? [y/N]` (`--yes` without a terminal goes on). It writes `marked failed by ambit upgrade --recover-pending` on that revision. Helm keeps no lock of its own, so check first that no one else is upgrading.

There is no `ambit rollback`: `helm rollback ambit <revision> -n ambit-system` works on releases the CLI wrote, with Helm 3 and Helm 4. Where a release needs extra steps for a rollback, [Upgrading](upgrading.md) lists them.

## ambit uninstall

Uninstalls the release `ambit`, then `ambit-crds`, from the namespace. The releases are found by chart name, so an install made with `helm install` and other release names is found too; two releases of one chart stop the command (exit 1). It never deletes CRDs or the objects people wrote (the CRDs carry `helm.sh/resource-policy: keep`).

On a terminal you confirm by typing the context name: a `y` is too easy for a command that stops every gateway. Without a terminal, `--yes` is required (exit 2). Afterwards it prints what stays and how to remove it:

```
✓ Uninstalled ambit (revision 7) and ambit-crds (revision 3) from context prod-eu, namespace ambit-system
Left in the cluster (by design):
  CRDs and your objects: kubectl get crd -o name | grep ambitproject.dev
  ConfigMap ambit-access-mode: kubectl delete configmap -n ambit-system ambit-access-mode
  ClickHouse volumes (audit records): kubectl get pvc -n ambit-system
  Secrets that ambit install --secret-file wrote: kubectl get secret -n ambit-system -l ambitproject.dev/created-by=ambit-cli
  Dependency CRDs (Gateway API, agentgateway, ToolHive): other products may use them; delete only if none does
```

## ambit admin reset-password

```sh
ambit admin reset-password [--yes]
```

Sets a new password for the bootstrap admin (`admin@ambit.local`) of the cluster of the current context, and prints it once, as the last line of the output (`PW=$(ambit admin reset-password --yes | tail -n 1)`). Use it when the person who installed lost the password, and after an install with `helm` alone, where nobody has a password yet. It shows the target and asks first (`--yes` skips the question; without a terminal it is required).

Ambit keeps only a salted bcrypt hash of this password (cost 12). The command makes a random password of 24 characters, writes only its hash into the Secret `ambit-initial-admin` (keys `email` and `hash`; a plain `password` key of an earlier release is removed), and waits up to 2 minutes until the console has put the hash into Dex. The old password stops working. It refuses (exit 1) when `bootstrapAdmin.enabled` is `false`, and when the console of the install is from an earlier release (its Deployment has no `ambitproject.dev/admin-password: hash` annotation): such a console never applies the hash, so run `ambit upgrade` first. It needs the right to read and write Secrets in the namespace (`-n`, default `ambit-system`).

## ambit oauth block

```sh
ambit oauth block on        # refuse every OAuth token on the public MCP route, at once
ambit oauth block status    # say whether tokens are blocked, and by what
ambit oauth block off       # lift the block made by "on"
```

Experimental, only with OAuth sign-in turned on ([OAuth sign-in](oauth.md)). `on` creates the policy `ambit-oauth-emergency-block` on the public route
`ambit-mcp-public`: every request with an OAuth token then gets 403 on every public gateway pod within a second; API keys are not touched. It
needs no Hydra, no key and none of Ambit's own components. Helm and Argo CD do not own the policy, so a `helm upgrade`, Argo CD self-heal and Flux drift
correction leave it. On a terminal `on` and `off` ask for `y`; without a terminal `--yes` is required (exit 2). `on` when the block exists says so and
changes nothing. `off` when there is no such policy says so, and names the other ways in which tokens can be blocked (`oauth.emergencyBlock`, or an
edit of the chart's policy). `status` reports both the policy and a `false` clause in the chart's token policy. The command needs the rights to get,
create and delete `agentgatewaypolicies` in the namespace; it uses your kubeconfig, not the console. The runbook is in
[If a signing key may be stolen](oauth.md#if-a-signing-key-may-be-stolen).

## ambit validate

```sh
ambit validate <file or directory>...
```

Checks every Ambit object (`apiVersion: ambitproject.dev/...`) in the YAML files the way the cluster would on apply: defaults, unknown fields, the schema and its CEL rules. Other objects are skipped. Exit 1 if any object would be refused. In GitHub Actions it also prints `::error` annotations. For CI, the binary is also at `/ambit` in the image `ghcr.io/craftsman-apps/ambit-console`.

## ambit lint

```sh
ambit lint [--strict] <file or directory>...
```

Reads the YAML files (also a `kind: List`, as `kubectl get accessrules -o yaml` prints it) and prints one warning for each AccessRule setting that the cluster accepts but that gives wide access. It reads files only, no cluster. Other objects are skipped.

| ID | Warning |
|---|---|
| `all-signed-in` | `allSignedIn: true` matches every signed-in user. Name groups or users instead. |
| `all-tools` | A `servers` entry without `tools` allows every tool of the server, including tools the server adds later. List the tools. |

Each line is `! <file>: AccessRule <name>: <warning> [<id>]`, and the last line is `<n> files, <m> AccessRules, <k> warnings`. Exit 0 with or without warnings; with `--strict`, exit 1 when there is a warning. A file that is not valid YAML: exit 2. In GitHub Actions it also prints `::warning` annotations. A warning can be right for a test or a pilot: `ambit lint` does not change or refuse anything.

## ambit version

Prints the CLI version, the chart version it installs, and, when the cluster answers within 3 seconds, the installed versions of `ambit-crds` and `ambit`. `--output json` prints `{"cli", "charts", "chartRepo", "installed", "cluster"}`. For the cluster, its settings and its workloads, use [`ambit status`](#ambit-status).

## Files the CLI writes

- A state file per local cluster: `~/Library/Application Support/ambit/local/<name>.json` (macOS), `~/.config/ambit/local/<name>.json` (Linux), `%AppData%\ambit\local\<name>.json` (Windows). `ambit local down` deletes it.
- `ambit connect` records what it wrote in `connect.json` in the `ambit` folder of your user config folder (`~/Library/Application Support/ambit` on macOS, `~/.config/ambit` on Linux, `%AppData%\ambit` on Windows), mode `0600`. The file never holds a key. `ambit connect claude-desktop-mcp` writes the header file `~/.ambit/mcp-headers.txt`, `ambit connect hermes --mcp-url` writes `~/.ambit/hermes-mcp-headers.txt`, and `ambit connect opencode` (opencode 2) and `ambit connect kilocode` write `~/.config/ambit/opencode-key` and `~/.config/ambit/kilo-key`. These files hold the key (mode `0600`). The fallback key file is in `keys/` in the same folder. Each tool's config file that `ambit connect` changed has a copy `<file>.ambit.bak`; `ambit disconnect` does not delete it.
- kind adds the context `kind-<name>` to your kubeconfig; `ambit local down` removes it.
