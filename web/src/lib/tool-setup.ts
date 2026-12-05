// Setup text for each coding tool, shown once under a new key. Pure functions: the key is only ever placed in text
// the person copies, never in a URL or a log line.
export type Scope = "llm" | "mcp" | "both";
export type Shell = "bash" | "fish" | "powershell";
// models: every model the tool gets, the default first (as in `ambit connect --model a --model b`); without it, [model].
export type Setup = { llm: string; mcp: string; key: string; model: string; models?: string[] };
// A block is plain text, or the same environment variables written for each shell.
export type Block = { label: string; text: string; shells?: undefined } | { label: string; shells: Record<Shell, string>; text?: undefined };
// A variant is another version of the same tool (opencode 2 and opencode 1). steps and blocks of the tab are the first one's.
export type Variant = { id: string; title: string; steps: string[]; blocks: Block[] };
// cli: the ambit connect command for the tools it supports, written for each shell, shown before the manual steps.
export type ToolTab = { id: string; title: string; steps: string[]; blocks: Block[]; warning?: string; cli?: { command: Record<Shell, string>; note: string }; variants?: Variant[] };

export const shellNames: Record<Shell, string> = { bash: "bash / zsh", fish: "fish", powershell: "PowerShell" };

// Cursor calls the model from its own servers, so the address must be reachable from the internet over HTTPS.
export function isPublicHttps(url: string): boolean {
  let u: URL;
  try { u = new URL(url); } catch { return false; }
  const h = u.hostname;
  if (u.protocol !== "https:" || !h.includes(".") || h.startsWith("[")) return false;
  if (/(^|\.)(localhost|localtest\.me|local|internal|lan|home\.arpa)$/.test(h)) return false;
  const ip = h.match(/^(\d+)\.(\d+)\.\d+\.\d+$/);
  if (ip) {
    const [a, b] = [Number(ip[1]), Number(ip[2])];
    return !(a === 10 || a === 127 || a === 0 || (a === 169 && b === 254) || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168));
  }
  return true;
}

// opencode and Kilo Code: {"<id>": {"name": "<id>"}} for every model, the default first.
const modelsMap = (ms: string[]) => Object.fromEntries(ms.map((x) => [x, { name: x }]));
const vars = (pairs: [string, string][]): Record<Shell, string> => ({
  bash: pairs.map(([k, v]) => `export ${k}="${v}"`).join("\n"),
  fish: pairs.map(([k, v]) => `set -gx ${k} "${v}"`).join("\n"),
  powershell: pairs.map(([k, v]) => `$env:${k} = "${v}"`).join("\n"),
});
const keepShell = "The variables last until you close the terminal. To keep them, add the same lines to your shell profile.";
const askKey = "It asks for the key (the input is hidden), shows what it will change, and asks before it writes. The key goes to your keychain, not to a config file.";
// One argument of a command line for a shell, as in QuoteArg in internal/cli/connect/shell.go: as it is when no shell
// changes it, else in single quotes. A word that starts with = (zsh expands =name to a path) or @ (PowerShell splats
// @name), or has == in it, is quoted. PowerShell
// doubles a quote character (' and the four curly ones); fish puts a backslash before ' and before a backslash.
export function quoteArg(sh: Shell, s: string): string {
  if (s === "<model-id>" || (/^[A-Za-z0-9._/:+-][A-Za-z0-9._/:@+=-]*$/.test(s) && !s.includes("=="))) return s;
  if (sh === "powershell") return `'${s.replace(/['\u2018\u2019\u201a\u201b]/g, "$&$&")}'`;
  if (sh === "fish") return `'${s.replace(/[\\']/g, "\\$&")}'`;
  return `'${s.replace(/'/g, `'\\''`)}'`;
}
// A command line written for each shell: build gets the function that quotes one argument.
const perShell = (build: (arg: (s: string) => string) => string): Record<Shell, string> =>
  ({ bash: build((s) => quoteArg("bash", s)), fish: build((s) => quoteArg("fish", s)), powershell: build((s) => quoteArg("powershell", s)) });
// The --model flags of an ambit connect command, the default first.
const modelFlags = (ms: string[], arg: (s: string) => string) => ms.map((x) => ` --model ${arg(x)}`).join("");
const connectCmd = (tool: string, llm: string, ms: string[]) => ({ command: perShell((q) => `ambit connect ${tool} --url ${llm}${modelFlags(ms, q)}`), note: askKey });

// The key the person saved goes into the keychain with this command (the address of the key's scope).
export const keySetCommand = ({ llm, mcp }: { llm: string; mcp: string }, scope: Scope) => `ambit key set --url ${scope === "mcp" ? mcp : llm}`;

// opencode 2 sends model calls from a background service that does not see the terminal, so it reads the key from a
// file that only the person can read. opencode 1 reads {file:...} too.
const ocKeyFile = "~/.config/ambit/opencode-key";
const ocKeyRef = `{file:${ocKeyFile}}`;
const ocRestart = "opencode service restart";
// writeSecret writes text (printf format fmt with the key; psText for PowerShell) to dir/name, a file only the person
// can read. dir starts with "~/".
const writeSecret = (dir: string, name: string, fmt: string, key: string, psText: string): Record<Shell, string> => {
  const f = `${dir}/${name}`;
  const w = `$HOME\\${dir.slice(2).replace(/\//g, "\\")}`;
  return {
    bash: `mkdir -p ${dir} && touch ${f} && chmod 600 ${f} && printf '${fmt}' '${key}' > ${f}`,
    fish: `mkdir -p ${dir}; and touch ${f}; and chmod 600 ${f}; and printf '${fmt}' '${key}' > ${f}`,
    // the file is limited to the person before the key goes in; no key is written when icacls fails
    powershell: `New-Item -ItemType Directory -Force "${w}" | Out-Null; New-Item -ItemType File -Force "${w}\\${name}" | Out-Null; icacls "${w}\\${name}" /inheritance:r /grant:r "\${env:USERNAME}:F"; if ($LASTEXITCODE -eq 0) { Set-Content -NoNewline -Path "${w}\\${name}" -Value '${psText}' }`,
  };
};
const writeKeyFile = (key: string) => writeSecret("~/.config/ambit", "opencode-key", "%s", key, key);
// Kilo Code reads {file:...} like opencode; its VS Code extension starts Kilo in the background (kilo serve).
const kiloKeyFile = "~/.config/ambit/kilo-key";
const kiloKeyRef = `{file:${kiloKeyFile}}`;
const writeKiloKey = (key: string) => writeSecret("~/.config/ambit", "kilo-key", "%s", key, key);
// Hermes reads MCP headers only from its config or its environment: its MCP entry is mcp-remote with a header file.
const hermesHeaderFile = "~/.ambit/hermes-mcp-headers.txt";
const writeHermesHeader = (key: string) => writeSecret("~/.ambit", "hermes-mcp-headers.txt", "Authorization: Bearer %s\\n", key, `Authorization: Bearer ${key}`);
// mcp-remote refuses http:// unless the host is localhost; pi sends a provider's key to an MCP server only over https
// or to localhost. The same rule as needsAllowHTTP in internal/cli/connect.
export function plainHttpRemote(url: string): boolean {
  let u: URL;
  try { u = new URL(url); } catch { return false; }
  return u.protocol === "http:" && !["localhost", "127.0.0.1", "[::1]"].includes(u.hostname);
}
// The ambit connect command; --mcp-url when the key's scope has MCP and the tool can use the address.
const connectWithMcp = (tool: string, llm: string, ms: string[], mcp: string, scope: Scope, note: string) =>
  ({ command: perShell((q) => `ambit connect ${tool} --url ${llm}${modelFlags(ms, q)}${scope === "both" ? ` --mcp-url ${mcp}` : ""}`), note });

// What each tool gets from several models, the same as ambit connect (internal/cli/connectflow.go, modelNote):
// opencode, Kilo Code, pi and Cursor get every model. Claude Code and Hermes get the default only: they read the list
// from the gateway. Codex has no model list for a custom provider: config.toml has the default model, and each model
// has a profile file (Codex 0.134.0 and later reads $CODEX_HOME/<name>.config.toml for codex --profile <name>).
const several = (ms: string[], text: string) => (ms.length > 1 ? [text] : []);
// A TOML basic string and a YAML double-quoted string (a JSON string, but DEL and the C1 controls are escaped, and so are
// U+2028 and U+2029, as Go does). A lone surrogate cannot be written in TOML: it becomes U+FFFD, as the CLI does.
// The same as quotedString in internal/cli/connect/tools_codex.go.
const quotedStr = (s: string) =>
  JSON.stringify(s.replace(/[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/g, "\ufffd"))
    .replace(/[\u007f-\u009f\u2028\u2029]/g, (c) => "\\u" + c.charCodeAt(0).toString(16).padStart(4, "0"));
// A plain name from a model ID: lowercase letters and digits joined by single dashes, at most 48 characters. The same as
// codexProfileName and CodexProfiles in internal/cli/connect/codex_profiles.go (the Go test compares the texts, and both
// test files have the same name cases). Models with one name get -2, -3, ... in the byte order of their IDs.
// A name that Windows keeps for devices (the file is <name>.config.toml) gets -profile.
const baseName = (id: string) => {
  const n = id.replace(/[^A-Za-z0-9]+/g, "-").replace(/^-+|-+$/g, "").toLowerCase().slice(0, 48).replace(/-+$/, "") || "model";
  return /^(con|prn|aux|nul|com[1-9]|lpt[1-9])$/.test(n) ? `${n}-profile` : n;
};
const utf8 = new TextEncoder();
const byBytes = (a: string, b: string) => { const x = utf8.encode(a), y = utf8.encode(b); for (let i = 0; i < Math.min(x.length, y.length); i++) if (x[i] !== y[i]) return x[i] - y[i]; return x.length - y.length; };
const codexProfiles = (ms: string[]): { name: string; id: string }[] => {
  const ids = [...new Set(ms)];
  if (ids.length < 2) return [];
  const names = new Map<string, string>();
  const taken = new Set<string>();
  for (const id of [...ids].sort(byBytes)) {
    let name = baseName(id);
    for (let n = 2; taken.has(name); n++) name = `${baseName(id)}-${n}`;
    taken.add(name);
    names.set(id, name);
  }
  return ids.map((id) => ({ name: names.get(id)!, id }));
};
// The sentence of CodexProfilesNote in internal/cli/connect/codex_profiles.go (the Go test TestCodexTextsMatchTheConsole compares them).
const codexProfilesNote = (m: string) => `Codex shows no model list for a custom provider, so there is one profile file for each model. To use another model, start Codex with its profile: codex --profile <profile name>. Plain codex uses the default model ${m}.`;
const codexTab = ({ llm, key }: Setup, ms: string[]): ToolTab => {
  const m = ms[0];
  const profiles = codexProfiles(ms);
  return { id: "codex", title: "Codex", cli: connectCmd("codex", llm, ms), blocks: [
    { label: "~/.codex/config.toml", text: `model = ${quotedStr(m)}\nmodel_provider = "ambit"\n\n[model_providers.ambit]\nname = "Ambit"\nbase_url = ${quotedStr(`${llm}/v1`)}\nenv_key = "AMBIT_API_KEY"\nwire_api = "responses"` },
    { label: "Key, in your terminal", shells: vars([["AMBIT_API_KEY", key]]) },
    ...profiles.map(({ name, id }) => ({ label: `~/.codex/${name}.config.toml`,
      text: "# Written by `ambit connect codex`; `ambit disconnect codex` removes it. Start Codex with it: codex --profile " + name + `\nmodel = ${quotedStr(id)}\nmodel_provider = "ambit"` })),
    ...(profiles.length ? [{ label: "Start Codex with the profile of a model, in your terminal", text: profiles.map(({ name }) => `codex --profile ${name}`).join("\n") }] : []),
  ], steps: [
    "Add the settings to ~/.codex/config.toml. Put model and model_provider above the first [table] line.",
    "Set AMBIT_API_KEY in your terminal: Codex reads the key from it. " + keepShell + " Start Codex from that terminal.",
    ...(profiles.length ? ["Save each profile file next to config.toml, as ~/.codex/<profile name>.config.toml (or in $CODEX_HOME). Codex 0.134.0 or later reads them.", codexProfilesNote(m)] : []),
  ] };
};

export function toolTabs({ llm, mcp, key, model, models }: Setup, scope: Scope): ToolTab[] {
  const ms = models?.length ? models : [model || "<model-id>"];
  const m = ms[0];
  const tabs: ToolTab[] = [];
  if (scope !== "mcp") {
    const claudeEnv = { env: { ANTHROPIC_BASE_URL: llm, ANTHROPIC_AUTH_TOKEN: key, ANTHROPIC_MODEL: m,
      ANTHROPIC_DEFAULT_OPUS_MODEL: m, ANTHROPIC_DEFAULT_SONNET_MODEL: m, ANTHROPIC_DEFAULT_HAIKU_MODEL: m,
      CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY: "1" } };
    tabs.push({ id: "claudeCode", title: "Claude Code", cli: connectCmd("claude-code", llm, ms), blocks: [{ label: "Claude Code settings", text: JSON.stringify(claudeEnv, null, 2) }], steps: [
      "Merge these values into the \"env\" object of ~/.claude/settings.json (Windows: %USERPROFILE%\\.claude\\settings.json). Do not replace the file. Never put the key in a project's .claude/settings.json: it is shared.",
      "The model variables are required: Claude Code's default model names do not exist at your provider.",
      "Restart Claude Code and run /status. \"Anthropic base URL\" must show your gateway address.",
      ...several(ms, `Claude Code reads the model list from the gateway itself (the last variable turns that on), and shows the models whose ID contains claude or anthropic. The file sets the default model ${m}. Another model: /model <model ID>.`),
    ] });
    tabs.push(codexTab({ llm, mcp, key, model: m }, ms));
    const opencode2: Variant = { id: "opencode2", title: "opencode 2", blocks: [
      { label: "Key file, in your terminal", shells: writeKeyFile(key) },
      { label: "~/.config/opencode/opencode.json", text: JSON.stringify({ $schema: "https://opencode.ai/config.json", model: `ambit/${m}`,
        providers: { ambit: { name: "Ambit", package: "@opencode/ai/providers/openai-compatible", settings: { baseURL: `${llm}/v1`, apiKey: ocKeyRef },
          models: modelsMap(ms) } } }, null, 2) },
      { label: "Restart the opencode service", text: ocRestart },
    ], steps: [
      `Write the key to ${ocKeyFile} with the command below (Windows: %USERPROFILE%\\.config\\ambit\\opencode-key). Only you can read the file. Run it again when the key changes.`,
      "Merge the provider into ~/.config/opencode/opencode.json. Keep your other settings.",
      `opencode 2 sends model calls from a background service that does not see your terminal. Restart it after each change, so that it reads the settings and the key: ${ocRestart}. If opencode shows "authorization failed", the service has no key: check the file, then restart the service.`,
    ] };
    const opencode1: Variant = { id: "opencode1", title: "opencode 1", blocks: [
      { label: "~/.config/opencode/opencode.json", text: JSON.stringify({ $schema: "https://opencode.ai/config.json", model: `ambit/${m}`,
        provider: { ambit: { npm: "@ai-sdk/openai-compatible", name: "Ambit", options: { baseURL: `${llm}/v1`, apiKey: "{env:AMBIT_API_KEY}" },
          models: modelsMap(ms) } } }, null, 2) },
      { label: "Key, in your terminal", shells: vars([["AMBIT_API_KEY", key]]) },
    ], steps: [
      "Merge the provider into ~/.config/opencode/opencode.json. Keep your other settings.",
      "Set AMBIT_API_KEY in your terminal: opencode reads the key from it. " + keepShell + " Start opencode from that terminal.",
    ] };
    tabs.push({ id: "opencode", title: "opencode", cli: { command: perShell((q) => `ambit connect opencode --url ${llm}${modelFlags(ms, q)}`),
      note: askKey.replace("The key goes to your keychain, not to a config file.", `It finds your opencode version. For opencode 2 it also writes the key to ${ocKeyFile}, readable only by you: opencode cannot run a command to read the key, and its background service does not see your terminal.`) },
      steps: opencode2.steps, blocks: opencode2.blocks, variants: [opencode2, opencode1] });
    const keySet = { label: "Store the key, in your terminal (ambit CLI)", text: `ambit key set --url ${llm}` };
    tabs.push({ id: "hermes", title: "Hermes Agent", cli: connectWithMcp("hermes", llm, ms, mcp, scope,
      askKey + " Hermes runs ambit key print to read the key." + (scope === "both" ? ` The MCP server gets the key from ${hermesHeaderFile}, readable only by you; Node.js is needed.` : "")), blocks: [
      keySet,
      { label: "~/.hermes/config.yaml", text: `model:\n  provider: custom:ambit\n  default: ${quotedStr(m)}\n\nproviders:\n  ambit:\n    base_url: ${llm}/v1\n    api_mode: chat_completions\n    key_cmd: ambit key print --url ${llm}` },
    ], steps: [
      "Store the key in your keychain with the ambit CLI: the command asks for the key (the input is hidden). Hermes runs ambit key print to read it, so no file holds the key.",
      "Merge the settings into ~/.hermes/config.yaml (Windows: %LOCALAPPDATA%\\hermes\\config.yaml). Replace your model block. Keep your other providers.",
      "Start hermes and send one prompt. If the Hermes gateway service runs, restart it: hermes gateway restart. The service must find ambit on its PATH; if it does not, write the full path of ambit in key_cmd.",
      ...several(ms, `Hermes Agent reads the model list from the gateway itself, so the file sets only the default model ${m}.`),
    ] });
    tabs.push({ id: "kilocode", title: "Kilo Code", cli: connectWithMcp("kilocode", llm, ms, mcp, scope,
      askKey.replace("The key goes to your keychain, not to a config file.", `It also writes the key to ${kiloKeyFile}, readable only by you: Kilo Code cannot run a command to read the key, and the VS Code extension starts Kilo in the background, where it does not see your terminal.`)), blocks: [
      { label: "Key file, in your terminal", shells: writeKiloKey(key) },
      { label: "~/.config/kilo/kilo.jsonc", text: JSON.stringify({ $schema: "https://app.kilo.ai/config.json", model: `ambit/${m}`,
        provider: { ambit: { npm: "@ai-sdk/openai-compatible", name: "Ambit", options: { baseURL: `${llm}/v1`, apiKey: kiloKeyRef },
          models: modelsMap(ms) } } }, null, 2) },
    ], steps: [
      `Write the key to ${kiloKeyFile} with the command below (Windows: %USERPROFILE%\\.config\\ambit\\kilo-key). Only you can read the file. Run it again when the key changes.`,
      "Merge the provider into ~/.config/kilo/kilo.jsonc (the file that the Kilo CLI and the VS Code extension both read; Windows: %USERPROFILE%\\.config\\kilo\\kilo.jsonc). Keep your other settings. Never put the key in a project's kilo.json.",
      "Restart Kilo Code so that it reads the settings and the key: in VS Code run Developer: Reload Window; start the CLI (kilo) again.",
    ] });
    tabs.push({ id: "pi", title: "pi", cli: connectWithMcp("pi", llm, ms, mcp, plainHttpRemote(mcp) ? "llm" : scope, askKey + " pi runs ambit key print to read the key."), blocks: [
      keySet,
      { label: "~/.pi/agent/models.json", text: JSON.stringify({ providers: { ambit: { baseUrl: `${llm}/v1`, api: "openai-completions",
        apiKey: `!ambit key print --url ${llm}`, models: ms.map((id) => ({ id })) } } }, null, 2) },
      { label: "~/.pi/agent/settings.json", text: JSON.stringify({ defaultProvider: "ambit", defaultModel: m }, null, 2) },
    ], steps: [
      "Store the key in your keychain with the ambit CLI: the command asks for the key (the input is hidden). pi runs ambit key print (the apiKey value that starts with !) to read it, so no file holds the key.",
      "Merge the provider into ~/.pi/agent/models.json and the default model into ~/.pi/agent/settings.json (Windows: %USERPROFILE%\\.pi\\agent\\). Keep your other settings.",
      "Start pi and send one prompt. pi reads models.json again when you open /model.",
    ] });
    const cursor: ToolTab = { id: "cursor", title: "Cursor", cli: { command: perShell((q) => `ambit connect cursor --url ${llm}${modelFlags(ms, q)}`), note: "Cursor has no config file for this: the command prints these steps with your address and writes nothing." }, blocks: [
      { label: "OpenAI API Key", text: key },
      { label: "Override OpenAI Base URL", text: `${llm}/v1` },
      ...ms.map((x) => ({ label: ms.length > 1 ? `Model name: ${x}` : "Model name", text: x })),
    ], steps: [
      "In Cursor, open Settings, then Models.",
      "Under API Keys, turn on \"OpenAI API Key\" and paste the key. Turn on \"Override OpenAI Base URL\" and paste the address.",
      "Add the model name with \"Add model\". Cursor has no settings file for this.", // the same text as connect.CursorGuide (cursor_test.go checks it); with several models, add each Model name
    ] };
    if (!isPublicHttps(llm)) {
      cursor.warning = `Cursor sends its requests from Cursor's servers, not from your computer. The LLM address ${llm} is not a public HTTPS address, so Cursor cannot reach it. The address must be public HTTPS.`;
    }
    tabs.push(cursor);
    tabs.push({ id: "sdk", title: "SDK", blocks: [
      { label: "OpenAI SDK and other OpenAI-compatible tools", shells: vars([["OPENAI_BASE_URL", `${llm}/v1`], ["OPENAI_API_KEY", key]]) },
      { label: "Anthropic SDK", shells: vars([["ANTHROPIC_BASE_URL", llm], ["ANTHROPIC_API_KEY", key]]) },
    ], steps: [
      keepShell,
      `In your code, send ${ms.length > 1 ? `one of the model names ${ms.join(", ")}` : `the model name ${m}`}. Clients send the provider's model name, not the name of the Model object.`,
    ] });
  }
  if (scope !== "llm") {
    tabs.push({ id: "mcp", title: "MCP", blocks: [
      { label: "Claude Code", text: `claude mcp add --transport http ambit ${mcp} --header "Authorization: Bearer ${key}"` },
      { label: "Codex: ~/.codex/config.toml", text: `[mcp_servers.ambit]\nurl = "${mcp}"\nbearer_token_env_var = "AMBIT_API_KEY"` },
      { label: "Key for Codex, in your terminal", shells: vars([["AMBIT_API_KEY", key]]) },
      { label: "opencode: opencode.json", text: JSON.stringify({ mcp: { ambit: { type: "remote", url: mcp, oauth: false,
        headers: { Authorization: `Bearer ${ocKeyRef}` } } } }, null, 2) },
      { label: "Key file for opencode, in your terminal", shells: writeKeyFile(key) },
      { label: "Hermes Agent: ~/.hermes/config.yaml", text: `mcp_servers:\n  ambit:\n    command: npx\n    args: ["-y", "mcp-remote@0.14.3", "${mcp}"${plainHttpRemote(mcp) ? ', "--allow-http"' : ""}, "--header-file", "\${userHome}\${/}.ambit\${/}hermes-mcp-headers.txt"]` },
      { label: "Header file for Hermes, in your terminal", shells: writeHermesHeader(key) },
      { label: "Kilo Code: ~/.config/kilo/kilo.jsonc", text: JSON.stringify({ mcp: { ambit: { type: "remote", url: mcp, oauth: false,
        headers: { Authorization: `Bearer ${kiloKeyRef}` } } } }, null, 2) },
      { label: "Key file for Kilo Code, in your terminal", shells: writeKiloKey(key) },
      { label: "pi: ~/.pi/agent/mcp.json", text: JSON.stringify({ mcpServers: { ambit: { url: mcp, auth: { provider: "ambit" } } } }, null, 2) },
      { label: "Cursor (beta: being tested): ~/.cursor/mcp.json", text: JSON.stringify({ mcpServers: { ambit: { url: mcp, headers: { Authorization: `Bearer ${key}` } } } }, null, 2) },
    ], steps: [
      "Claude Code: run the command in a terminal.",
      "Codex: merge the block into ~/.codex/config.toml, set the variable in your terminal, and start Codex from that terminal. " + keepShell,
      `opencode: merge the block into ~/.config/opencode/opencode.json and write the key file. opencode 2 reads the key from the file because its background service does not see your terminal; restart it with ${ocRestart}. Keep "oauth": false: the gateway has no OAuth sign-in, so opencode does not need to try one.`,
      `Hermes Agent: merge the block into ~/.hermes/config.yaml and write the header file (${hermesHeaderFile}; only you can read it). Hermes starts mcp-remote with npx, so Node.js is needed. Hermes reads MCP headers only from its config or its environment, so the header file keeps the key out of both. Run /reload-mcp in Hermes after a change.`,
      `Kilo Code: merge the block into ~/.config/kilo/kilo.jsonc and write the key file (${kiloKeyFile}). Restart Kilo Code after a change.`,
      "pi: merge the block into ~/.pi/agent/mcp.json. It needs the provider \"ambit\" from the pi tab: pi sends that provider's key (the output of ambit key print) to the server, and only over https or to localhost. Use the user file, not a project's .pi/mcp.json: pi does not allow auth there.",
      "Cursor: merge the block into ~/.cursor/mcp.json. This file holds the key, so keep it private. Cursor does not see variables set in a terminal when you start it from the dock or the Start menu.",
    ] });
  }
  return tabs;
}

// WAI-ARIA tabs: arrows move (and wrap), Home and End jump. Returns the id to select, or null for any other key.
export function nextTabId(ids: string[], current: string, key: string): string | null {
  const i = ids.indexOf(current);
  if (key === "ArrowRight") return ids[(i + 1) % ids.length];
  if (key === "ArrowLeft") return ids[(i - 1 + ids.length) % ids.length];
  if (key === "Home") return ids[0];
  if (key === "End") return ids[ids.length - 1];
  return null;
}

// The models the person's access rules allow, as the provider model IDs that clients send. /api/me/access lists Model names.
export function usableModelIds(models?: { name: string; model: string }[], access?: { models: string[] }): string[] {
  if (!models || !access) return [];
  return [...new Set(models.filter((m) => m.model && access.models.includes(m.name)).map((m) => m.model))];
}

export const FIRST_USE_TIMEOUT_MS = 5 * 60 * 1000;
// The status line under the snippets. null hides it: the console cannot tell a key's last use (available === false).
export function firstUseLine({ available, lastUsed, waitedMs }: { available?: boolean; lastUsed: string | null; waitedMs: number }):
  { kind: "waiting" | "seen" | "timeout"; text: string } | null {
  if (available === false) return null;
  if (lastUsed) {
    const at = new Date(lastUsed).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
    return { kind: "seen", text: `First request seen at ${at}` };
  }
  if (waitedMs >= FIRST_USE_TIMEOUT_MS) return { kind: "timeout", text: "No request seen yet. Check the steps above, or see Audit." };
  return { kind: "waiting", text: "Waiting for the first request with this key…" };
}

// The setup steps for a service account key (a CI job or an agent): plain environment variables, and a GitHub
// Actions workflow that reads the key from a repository secret. Other CI systems are in docs/service-accounts.md.
export function ciTabs({ llm, mcp, key, model }: Setup, scope: Scope): ToolTab[] {
  const m = model || "<model-id>";
  const pairs: [string, string][] = [];
  if (scope !== "mcp") pairs.push(["OPENAI_BASE_URL", `${llm}/v1`], ["OPENAI_API_KEY", key], ["ANTHROPIC_BASE_URL", llm], ["ANTHROPIC_API_KEY", key]);
  if (scope !== "llm") pairs.push(["AMBIT_MCP_URL", mcp], ["AMBIT_API_KEY", key]);
  const secret = "${{ secrets.AMBIT_API_KEY }}";
  const yaml = ["env:", ...pairs.map(([k, v]) => `  ${k}: ${v === key ? secret : JSON.stringify(v)}`)].join("\n");
  const mcpStep = scope !== "llm" ? ["MCP clients send the key as the header Authorization: Bearer <key> to AMBIT_MCP_URL."] : [];
  const modelStep = scope !== "mcp" ? [`Send the model name ${m}: the provider's model name, not the name of the Model object.`] : [];
  return [
    { id: "env", title: "Environment variables", blocks: [{ label: "Environment variables", shells: vars(pairs) }],
      steps: ["Set these where the job runs. Keep the key in the CI system's secret store, never in the repository.", ...modelStep, ...mcpStep] },
    { id: "github", title: "GitHub Actions", blocks: [{ label: "Workflow (job or step level)", text: yaml }],
      steps: ["In the repository: Settings → Secrets and variables → Actions → New repository secret. Name: AMBIT_API_KEY. Value: the key.",
        "Add the env block to the job that calls the model. Use a GitHub environment with required reviewers when the key gives wide access: anyone who can change a workflow can read the secret.",
        ...modelStep, ...mcpStep] },
  ];
}
