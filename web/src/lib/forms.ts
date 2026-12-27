// Display names, the object names made from them, and the checks of the create forms (issue 474).
//
// A person types a name with any characters. The console keeps it as the display name and makes a Kubernetes name
// from it. slugName must give the same answer as slugName in internal/console/names.go: both read
// internal/console/testdata/names.json in their tests. The messages here repeat the server's, so a mistake reads
// the same before and after the request.

import { keyShaped } from "./usage.ts";

export const MAX_DISPLAY_NAME = 100;

// One mistake in one field. missing: the field is empty, so it is only shown once the person has left the field or
// pressed the button.
export type Problem = { field: string; label: string; message: string; missing?: boolean };

// A Kubernetes name part from a display name: accents dropped (é becomes e), lower case, every run of other
// characters one dash, at most max characters, no dash at either end. "" when nothing usable is left.
export function slugName(display: string, max: number): string {
  const s = display.normalize("NFKD").replace(/\p{Mn}/gu, "").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+/, "");
  return s.slice(0, max).replace(/-+$/, "");
}

const SUFFIX = 4;

// The name the console will save an object under, as far as the form can know: the plain name, or when it is
// already used, the name with a suffix. opSuffix (the first letters of the form's operation ID, for models) makes
// the suffix exact; without it the text says that four letters or digits are added.
export function savedAs(display: string, max: number, fallback: string, taken: ReadonlySet<string>, opSuffix?: string): string {
  const base = slugName(display, max);
  if (base === "") return `${fallback}-` + (opSuffix?.slice(0, SUFFIX) ?? "…");
  if (!taken.has(base)) return base;
  const cut = base.slice(0, max - SUFFIX - 1).replace(/-+$/, "");
  return `${cut}-` + (opSuffix?.slice(0, SUFFIX) ?? "…");
}

// The same, as a sentence for the form. Nothing is shown until a name is typed.
export function savedAsNote(display: string, max: number, fallback: string, taken: ReadonlySet<string>, opSuffix?: string): { name: string; why: string } | null {
  if (display.trim() === "") return null;
  const base = slugName(display, max);
  const name = savedAs(display, max, fallback, taken, opSuffix);
  const exact = opSuffix !== undefined;
  if (base === "") return { name, why: exact ? "The name has no letters or digits that a Kubernetes name can use, so the console uses a general name with a short code." : "The name has no letters or digits that a Kubernetes name can use, so the console uses a general name followed by four letters or digits." };
  if (taken.has(base)) return { name, why: exact ? `The name ${base} is already used, so the console adds a short code.` : `The name ${base} is already used, so the console adds four letters or digits.` };
  return { name, why: "" };
}

const control = /[\u0000-\u001f\u007f-\u009f]/;

// The mistake in a display name, or null. noun: what the server calls it in its message ("name", "key name").
export function displayNameProblem(raw: string, field = "displayName", label = "Name", noun = "name"): Problem | null {
  const name = raw.trim();
  if (name === "") return { field, label, message: `Give a ${noun}.`, missing: true };
  const n = [...name].length;
  if (n > MAX_DISPLAY_NAME) return { field, label, message: `The ${noun} is too long: at most ${MAX_DISPLAY_NAME} characters (you typed ${n}).` };
  if (control.test(name)) return { field, label, message: `The ${noun} has a line break or another control character. Remove it.` };
  return null;
}

// The server name that a page address gives (the Most refused card sends the name of the row): the form starts with it when it is a name the
// form accepts. When it is not, the form starts empty and says why (a value that looks like a key is never used).
export function addressName(raw: string | undefined): { name: string; why: string } {
  if (raw === undefined) return { name: "", why: "" };
  if (keyShaped(raw)) return { name: "", why: "The server name in the page address looks like a key, so it was not used. Type the name of the server." };
  const p = displayNameProblem(raw);
  if (p) return { name: "", why: `The server name in the page address cannot be used. ${p.message}` };
  return { name: raw.trim(), why: "" };
}

export const required = (field: string, label: string, message: string): Problem => ({ field, label, message, missing: true });
export const invalid = (field: string, label: string, message: string): Problem => ({ field, label, message });

// "Name, Model ID and API key": the fields the button says are still to do.
export function listLabels(ps: Problem[]): string {
  const l = ps.map((p) => p.label);
  return l.length <= 1 ? l.join("") : `${l.slice(0, -1).join(", ")} and ${l[l.length - 1]}`;
}

// Gives a server message a capital letter and a full stop, as the console's own messages have them.
export function sentence(msg: string): string {
  const m = msg.trim();
  if (m === "") return m;
  const s = m.charAt(0).toUpperCase() + m.slice(1);
  return /[.?!]$/.test(s) ? s : `${s}.`;
}

const baseURLRE = /^https?:\/\/[^/?#\s]+(\/[^?#\s]*)?$/;
const userInfoRE = /^https?:\/\/[^/?#\s]*@/;
const awsAccessKeyRE = /^[A-Z0-9]{16,128}$/;
const azureResourceNameRE = /^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])$/; // the CRD's rule for an Azure resource name
const noSpaceRE = /^\S+$/;

export type ModelForm = {
  displayName: string; provider: string; modelID: string; baseURL: string;
  azure: { resourceName: string; resourceType: string; projectName: string };
  projectId: string; credentials: "entered" | "existing" | "cloud"; secretName: string;
  keys: { apiKey: string; accessKey: string; secretKey: string; sessionToken: string; googleKeyFile: string };
};

export function modelProblems(v: ModelForm): Problem[] {
  const ps: Problem[] = [];
  const add = (p: Problem | null) => { if (p) ps.push(p); };
  add(displayNameProblem(v.displayName));
  if (v.modelID.trim() === "") ps.push(required("model", "Model ID", "Give the model ID: the name the provider uses for the model, for example gpt-5.2."));
  const url = v.baseURL.trim();
  if (v.provider === "OpenAI" && url !== "" && !baseURLRE.test(url)) ps.push(invalid("baseURL", "Base URL", "The base URL must look like http://vllm.models.svc:8000/v1: http or https, a host, and the API path."));
  else if (v.provider === "OpenAI" && url !== "" && userInfoRE.test(url)) ps.push(invalid("baseURL", "Base URL", "The base URL must not contain a user name or password (the part before @): an address is not a safe place for a secret."));
  if (v.provider === "Azure") {
    const resource = v.azure.resourceName.trim();
    if (resource === "") ps.push(required("azureResourceName", "Azure resource name", "Give the name of the Azure resource."));
    else if (!azureResourceNameRE.test(resource)) ps.push(invalid("azureResourceName", "Azure resource name", "The Azure resource name must be lowercase letters, digits and dashes, 2 to 64 characters, starting and ending with a letter or digit."));
    if (v.azure.resourceType === "Foundry" && v.azure.projectName.trim() === "") ps.push(required("azureProjectName", "Foundry project name", "Give the Foundry project name."));
  }
  if (v.provider === "VertexAI" && v.projectId.trim() === "") ps.push(required("projectId", "Google Cloud project ID", "Give the Google Cloud project ID."));
  if (v.credentials === "existing" && v.secretName === "") ps.push(required("secretName", "Secret", "Choose a Secret, or choose another way to give the key."));
  if (v.credentials === "entered") {
    const k = v.keys;
    if (v.provider === "Bedrock") {
      if (k.accessKey.trim() === "") ps.push(required("accessKey", "AWS access key ID", "Enter the AWS access key ID."));
      else if (!awsAccessKeyRE.test(k.accessKey.trim())) ps.push(invalid("accessKey", "AWS access key ID", "The AWS access key ID must be 16 to 128 capital letters and digits, like AKIA..."));
      const secret = k.secretKey.trim();
      if (secret === "") ps.push(required("secretKey", "AWS secret access key", "Enter the AWS secret access key."));
      else if (secret.length > 256 || !noSpaceRE.test(secret)) ps.push(invalid("secretKey", "AWS secret access key", "The AWS secret access key must be at most 256 characters, without spaces."));
      const token = k.sessionToken.trim();
      if (token !== "" && (token.length > 4096 || !noSpaceRE.test(token))) ps.push(invalid("sessionToken", "AWS session token", "The AWS session token must be at most 4096 characters, without spaces."));
    } else if (v.provider === "VertexAI") {
      if (k.googleKeyFile.trim() === "") ps.push(required("googleKeyFile", "Google key file", "Upload the Google service-account key file."));
    } else if (k.apiKey.trim() === "") ps.push(required("apiKey", "API key", "Enter the provider's API key."));
  }
  return ps;
}

export type ServerForm = { displayName: string; image: string; url: string; remote: boolean; transport: string; reason: string; folder?: { sizeMiB: string; mountPath: string } };
// The API's rules for Server.spec.temporaryFolder.mountPath, repeated so the mistake shows next to the field.
const systemFolderRE = /^\/(bin|boot|dev|etc|lib|lib32|lib64|libx32|proc|run|sbin|sys|usr)(\/|$)|^\/var$|^\/var\/run(\/|$)/;
const folderPathOK = (p: string) => p.length <= 256 && /^(\/[A-Za-z0-9._-]+)+$/.test(p) && !p.split("/").some((s) => s === "." || s === "..") && !systemFolderRE.test(p);
const digestRE = /^[^@\s]+@sha256:[a-f0-9]{64}$/;

export function serverProblems(v: ServerForm): Problem[] {
  const ps: Problem[] = [];
  const name = displayNameProblem(v.displayName);
  if (name) ps.push(name);
  if (!v.remote) {
    const image = v.image.trim();
    if (image === "") ps.push(required("image", "Image", "Give the container image, pinned by digest, like ghcr.io/org/server@sha256:<64 hex characters>."));
    else if (!digestRE.test(image)) ps.push(invalid("image", "Image", "Pin the image by digest, like ghcr.io/org/server@sha256:<64 hex characters>. A tag can later point to different code."));
  } else {
    const url = v.url.trim();
    if (url === "") ps.push(required("url", "Server URL", "Give the server's URL, like https://mcp.example.com/mcp."));
    else if (!baseURLRE.test(url)) ps.push(invalid("url", "Server URL", "The URL must look like https://host/path, without a query string or a fragment (#)."));
    else if (url.startsWith("http://") && !/^http:\/\/([^/:]+\.svc(\.cluster\.local)?|localhost|[^/:]+\.localhost)(:\d+)?(\/|$)/.test(url)) ps.push(invalid("url", "Server URL", "Use https for a server outside the cluster. Plain http is only for services inside the cluster (*.svc)."));
  }
  if (v.folder) {
    const size = Number(v.folder.sizeMiB);
    if (!/^\d+$/.test(v.folder.sizeMiB.trim()) || size < 1 || size > 1024) ps.push(invalid("sizeMiB", "Size limit", "Give the size limit in MiB, a whole number from 1 to 1024."));
    if (!folderPathOK(v.folder.mountPath)) ps.push(invalid("mountPath", "Path", "Give a path like /tmp or /data, of letters, digits, dots, dashes and underscores. It cannot be /, /var, a system folder such as /etc or /usr, or a folder inside one."));
  }
  if (v.reason.length > 2000) ps.push(invalid("reason", "Reason", `The reason is too long: at most 2000 characters (you typed ${v.reason.length}).`));
  return ps;
}

export type RuleFormValues = { displayName: string; allSignedIn: boolean; groups: string[]; users: string[]; models: string[]; servers: number };

// An access rule with nobody in it lets nobody in, and one with nothing to use gives nothing: both are mistakes.
export function ruleProblems(v: RuleFormValues, naming: boolean): Problem[] {
  const ps: Problem[] = [];
  if (naming) { const p = displayNameProblem(v.displayName); if (p) ps.push(p); }
  if (!v.allSignedIn && v.groups.length === 0 && v.users.length === 0) ps.push(required("who", "Who", "Choose who the rule lets in: a group, a person, or everyone signed in."));
  if (v.models.length === 0 && v.servers === 0) ps.push(required("canUse", "Can use", "Choose at least one model or MCP server the rule gives access to."));
  return ps;
}

// The browser chooses the operation ID, so a retry of the same form repeats the same addition. getRandomValues works on
// plain HTTP; randomUUID needs a secure context.
export const newOperation = () => Array.from(crypto.getRandomValues(new Uint8Array(8)), (b) => b.toString(16).padStart(2, "0")).join("");

export type AppForm = { displayName: string; authorizationURL: string; tokenURL: string; clientID: string; clientSecret: string };

// An app (an OAuth app that people connect with their own account): a name, the two provider URLs and the client.
// The server checks the URLs in detail (https, no query string); the form only says what is missing.
export function appProblems(v: AppForm): Problem[] {
  const ps: Problem[] = [];
  const name = displayNameProblem(v.displayName);
  if (name) ps.push(name);
  if (v.authorizationURL.trim() === "") ps.push(required("authorizationURL", "Authorization URL", "Give the authorization URL from the provider's OAuth settings."));
  if (v.tokenURL.trim() === "") ps.push(required("tokenURL", "Token URL", "Give the token URL from the provider's OAuth settings."));
  ps.push(...clientProblems(v));
  return ps;
}

// The client ID and the client secret, for an app and for an app from a preset.
export function clientProblems(v: { clientID: string; clientSecret: string }): Problem[] {
  const ps: Problem[] = [];
  if (v.clientID.trim() === "") ps.push(required("clientID", "Client ID", "Give the client ID from the app's OAuth settings."));
  if (v.clientSecret === "") ps.push(required("clientSecret", "Client secret", "Give the client secret from the app's OAuth settings."));
  return ps;
}

// An app from a preset: its own values (placeholders, for example a tenant name) come first, then the name and the client.
export function presetProblems(v: { displayName: string; clientID: string; clientSecret: string; placeholders: { name: string; label: string }[]; values: Record<string, string> }): Problem[] {
  const ps: Problem[] = v.placeholders.filter((ph) => (v.values[ph.name] ?? "").trim() === "").map((ph) => required(ph.name, ph.label, `Give ${ph.label}.`));
  const name = displayNameProblem(v.displayName);
  if (name) ps.push(name);
  return [...ps, ...clientProblems(v)];
}

const groupRE = /^[A-Za-z0-9][A-Za-z0-9._@/-]*$/;
const roleGroups = ["ambit-admins", "ambit-approvers"];

export function groupProblem(raw: string): Problem | null {
  const g = raw.trim();
  if (g === "") return required("group", "Group", "Give a group. The account gets what AccessRules and Budgets give this group.");
  if (!groupRE.test(g) || g.length > 128) return invalid("group", "Group", "A group may have letters, digits and . _ @ / - only, must start with a letter or digit, and has at most 128 characters.");
  if (roleGroups.includes(g)) return invalid("group", "Group", `${g} is a console role; a service account cannot be in it. Choose another group.`);
  return null;
}

export function descriptionProblem(raw: string): Problem | null {
  const n = [...raw.trim()].length;
  return n > 200 ? invalid("description", "Description", `The description is too long: at most 200 characters (you typed ${n}).`) : null;
}

export function accountProblems(v: { displayName: string; group: string; description: string }): Problem[] {
  return [displayNameProblem(v.displayName), groupProblem(v.group), descriptionProblem(v.description)].filter((p): p is Problem => p !== null);
}

export function agentProblems(v: { displayName: string; platform: string; itself: boolean; group: string }): Problem[] {
  const ps: Problem[] = [];
  const name = displayNameProblem(v.displayName);
  if (name) ps.push(name);
  if (v.platform.trim() === "") ps.push(required("platform", "Platform name", "Give the platform's name, for example my-platform."));
  else if (!/^[a-z0-9][a-z0-9._-]{0,39}$/.test(v.platform.trim())) ps.push(invalid("platform", "Platform name", "The platform name may have lower-case letters, digits and . _ - only, must start with a letter or digit, and has at most 40 characters."));
  if (v.itself) { const g = groupProblem(v.group); if (g) ps.push(g); }
  return ps;
}

// A key form: a name (a label, any characters), and for a service account's key what it is for.
export function keyProblems(v: { name: string }): Problem[] {
  const p = displayNameProblem(v.name, "name", "Key name", "key name");
  if (p) return [p];
  if (v.name.toLowerCase().includes("ambit_"))
    return [{ field: "name", label: "Key name", message: 'The key name looks like a key (it has "ambit_" in it). Never type a key into the console. Give the key a name that tells what it is for.' }];
  return [];
}
