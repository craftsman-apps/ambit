// Display names, object names and form checks (issue 474). Pure functions, so they run without a browser.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  accountProblems, addressName, agentProblems, appProblems, presetProblems, descriptionProblem, displayNameProblem, groupProblem, keyProblems, listLabels, modelProblems,
  ruleProblems, savedAs, savedAsNote, sentence, serverProblems, slugName,
} from "../src/lib/forms.ts";

// The same cases the Go side checks (internal/console/names_test.go): the form shows the name the console makes.
const cases = JSON.parse(readFileSync(new URL("../../internal/console/testdata/names.json", import.meta.url), "utf8"));
test("slugName gives the console's names for every shared case", () => {
  for (const c of cases) assert.equal(slugName(c.display, c.max), c.slug, `${c.display} (max ${c.max})`);
});

test("savedAs: the plain name, a suffixed name when it is used, a fallback when nothing is usable", () => {
  const none = new Set();
  assert.equal(savedAs("z-ai/glm-5.3", 63, "model", none), "z-ai-glm-5-3");
  assert.equal(savedAs("z-ai/glm-5.3", 63, "model", new Set(["z-ai-glm-5-3"]), "op1abcde"), "z-ai-glm-5-3-op1a");
  assert.equal(savedAs("日本語", 63, "model", none, "op1abcde"), "model-op1a");
  // the suffix must fit in the limit
  const long = savedAs("a".repeat(39) + " b", 40, "server", new Set(["a".repeat(39)]), "ab12");
  assert.ok(long.length <= 40 && long.endsWith("-ab12"), long);
  // without an operation ID the suffix is not known yet
  assert.equal(savedAs("Wiki", 40, "server", new Set(["wiki"])), "wiki-…");
});

test("savedAsNote says why a name changed, and nothing before a name is typed", () => {
  assert.equal(savedAsNote("  ", 63, "model", new Set()), null);
  assert.deepEqual(savedAsNote("GPT 5.2", 63, "model", new Set()), { name: "gpt-5-2", why: "" });
  assert.match(savedAsNote("GPT 5.2", 63, "model", new Set(["gpt-5-2"]), "op1abcde").why, /already used/);
  assert.match(savedAsNote("日本語", 63, "model", new Set()).why, /no letters or digits/);
});

test("displayNameProblem: any characters are fine; empty, too long and control characters say why", () => {
  for (const ok of ["z-ai/glm-5.3", "Zürich team", "日本語 モデル", "  trimmed  ", "Weird ☃ symbols: <>&\"'", "é".repeat(100)])
    assert.equal(displayNameProblem(ok), null, ok);
  assert.deepEqual(displayNameProblem("  "), { field: "displayName", label: "Name", message: "Give a name.", missing: true });
  assert.equal(displayNameProblem("x".repeat(101)).message, "The name is too long: at most 100 characters (you typed 101).");
  assert.match(displayNameProblem("a\nb").message, /line break or another control character/);
  // 100 characters of an emoji are 100 characters, not 200 UTF-16 units
  assert.equal(displayNameProblem("😀".repeat(100)), null);
});

const model = (over = {}) => ({
  displayName: "GPT 5.2", provider: "OpenAI", modelID: "gpt-5.2", baseURL: "", azure: { resourceName: "", resourceType: "OpenAI", projectName: "" },
  projectId: "", credentials: "entered", secretName: "", keys: { apiKey: "sk-x", accessKey: "", secretKey: "", sessionToken: "", googleKeyFile: "" }, ...over,
});
const fields = (ps) => ps.map((p) => p.field);

test("modelProblems: a complete form has none; each mistake names its field and the reason", () => {
  assert.deepEqual(modelProblems(model()), []);
  assert.deepEqual(fields(modelProblems(model({ displayName: "", modelID: " ", keys: { apiKey: "" } }))), ["displayName", "model", "apiKey"]);
  assert.match(modelProblems(model({ baseURL: "vllm:8000" }))[0].message, /must look like http:\/\/vllm/);
  assert.deepEqual(modelProblems(model({ baseURL: "http://vllm.models.svc:8000/v1" })), []);
  assert.deepEqual(modelProblems(model({ provider: "Anthropic", baseURL: "not a url" })), []); // the base URL is only for OpenAI
  assert.deepEqual(fields(modelProblems(model({ provider: "Azure" }))), ["azureResourceName"]);
  assert.deepEqual(fields(modelProblems(model({ provider: "Azure", azure: { resourceName: "acme", resourceType: "Foundry", projectName: "" } }))), ["azureProjectName"]);
  // the CRD's rule for the resource name, so "A_" is refused in the browser and not by Kubernetes (#503)
  for (const bad of ["A_", "a", "-acme", "acme-", "Acme", "a".repeat(65)])
    assert.deepEqual(fields(modelProblems(model({ provider: "Azure", azure: { resourceName: bad, resourceType: "OpenAI", projectName: "" } }))), ["azureResourceName"], bad);
  for (const ok of ["ab", "acme-openai", "a".repeat(64)])
    assert.deepEqual(modelProblems(model({ provider: "Azure", azure: { resourceName: ok, resourceType: "OpenAI", projectName: "" } })), [], ok);
  assert.deepEqual(fields(modelProblems(model({ provider: "VertexAI" }))), ["projectId", "googleKeyFile"]);
  assert.deepEqual(fields(modelProblems(model({ provider: "Bedrock" }))), ["accessKey", "secretKey"]);
  assert.match(modelProblems(model({ provider: "Bedrock", keys: { accessKey: "akia", secretKey: "s", sessionToken: "" } }))[0].message, /16 to 128 capital letters/);
  // a secret access key with a space is a mistake of that field, and so is a session token with one (#503)
  const aws = (keys) => model({ provider: "Bedrock", keys: { accessKey: "AKIAFAKE0123456789AB", secretKey: "fake/Secret+0123", sessionToken: "", ...keys } });
  assert.deepEqual(modelProblems(aws({})), []);
  assert.deepEqual(fields(modelProblems(aws({ secretKey: "a b" }))), ["secretKey"]);
  assert.deepEqual(fields(modelProblems(aws({ secretKey: "x".repeat(257) }))), ["secretKey"]);
  assert.deepEqual(fields(modelProblems(aws({ sessionToken: "t k" }))), ["sessionToken"]);
  assert.deepEqual(fields(modelProblems(model({ credentials: "existing" }))), ["secretName"]);
  assert.deepEqual(modelProblems(model({ credentials: "cloud", provider: "Bedrock" })), []);
  // required fields are "missing" (shown after the person leaves the field); a wrong value is shown at once
  assert.equal(modelProblems(model({ modelID: "" }))[0].missing, true);
  assert.equal(modelProblems(model({ baseURL: "x" }))[0].missing, undefined);
});

test("serverProblems: image pinned by digest, a URL that is safe, each with the reason", () => {
  const digest = "ghcr.io/org/server@sha256:" + "a".repeat(64);
  const base = { displayName: "Postgres (read-only)", image: digest, url: "", remote: false, transport: "stdio", reason: "" };
  assert.deepEqual(serverProblems(base), []);
  assert.deepEqual(fields(serverProblems({ ...base, displayName: "", image: "" })), ["displayName", "image"]);
  assert.match(serverProblems({ ...base, image: "ghcr.io/org/server:1.2" })[0].message, /^Pin the image by digest/);
  const remote = { ...base, remote: true, image: "", url: "https://mcp.example.com/mcp", transport: "streamable-http" };
  assert.deepEqual(serverProblems(remote), []);
  assert.match(serverProblems({ ...remote, url: "http://mcp.example.com/mcp" })[0].message, /^Use https for a server outside the cluster/);
  assert.deepEqual(serverProblems({ ...remote, url: "http://time.tools.svc:8080/mcp" }), []);
  assert.match(serverProblems({ ...remote, url: "https://mcp.example.com/mcp?token=x" })[0].message, /without a query string/);
  assert.match(serverProblems({ ...remote, url: "" })[0].message, /Give the server's URL/);
  assert.match(serverProblems({ ...base, reason: "r".repeat(2001) })[0].message, /at most 2000 characters \(you typed 2001\)/);
});

test("ruleProblems: a rule needs a name, someone it lets in, and something to use", () => {
  const ok = { displayName: "Finance payments", allSignedIn: false, groups: ["finance"], users: [], models: ["gpt"], servers: 0 };
  assert.deepEqual(ruleProblems(ok, true), []);
  assert.deepEqual(fields(ruleProblems({ ...ok, displayName: "", groups: [], models: [] }, true)), ["displayName", "who", "canUse"]);
  assert.deepEqual(ruleProblems({ ...ok, displayName: "", allSignedIn: true, groups: [] }, false), []); // editing: no name field
  assert.deepEqual(ruleProblems({ ...ok, models: [], servers: 2 }, true), []);
});

test("accountProblems and groupProblem: a group the console can use, a short description", () => {
  assert.deepEqual(accountProblems({ displayName: "CI deploy", group: "eng-ci", description: "" }), []);
  assert.deepEqual(fields(accountProblems({ displayName: "", group: "", description: "" })), ["displayName", "group"]);
  assert.match(groupProblem("my group").message, /letters, digits and \. _ @ \/ -/);
  assert.match(groupProblem("ambit-admins").message, /ambit-admins is a console role/);
  assert.equal(groupProblem("ops/eng@acme.com"), null);
  assert.match(descriptionProblem("d".repeat(201)).message, /at most 200 characters \(you typed 201\)/);
});

test("agentProblems: a name, a platform, and for an itself-mode agent a group", () => {
  assert.deepEqual(agentProblems({ displayName: "Grok Bot for sales", platform: "grok", itself: false, group: "" }), []);
  assert.deepEqual(fields(agentProblems({ displayName: "", platform: "", itself: true, group: "" })), ["displayName", "platform", "group"]);
  assert.match(agentProblems({ displayName: "x", platform: "My Platform", itself: false, group: "" })[0].message, /lower-case letters, digits/);
});

test("keyProblems: a key name is a label with any characters", () => {
  assert.deepEqual(keyProblems({ name: "Büro-Laptop ☃ / 2026" }), []);
  assert.equal(keyProblems({ name: "" })[0].message, "Give a key name.");
  assert.equal(keyProblems({ name: "k".repeat(101) })[0].message, "The key name is too long: at most 100 characters (you typed 101).");
});

test("keyProblems: a pasted key is refused as a name", () => {
  assert.match(keyProblems({ name: "ambit_" + "A".repeat(43) })[0].message, /looks like a key/);
});

test("listLabels and sentence", () => {
  const p = (label) => ({ field: label, label, message: "" });
  assert.equal(listLabels([]), "");
  assert.equal(listLabels([p("Name")]), "Name");
  assert.equal(listLabels([p("Name"), p("Model ID")]), "Name and Model ID");
  assert.equal(listLabels([p("Name"), p("Model ID"), p("API key")]), "Name, Model ID and API key");
  assert.equal(sentence("give the model ID"), "Give the model ID.");
  assert.equal(sentence("Already a sentence."), "Already a sentence.");
  assert.equal(sentence(""), "");
});

const fieldList = (ps) => ps.map((p) => p.field);

test("appProblems: any display name is accepted; the URLs and the client are the things to give, each with its reason", () => {
  const ok = { displayName: "GitHub Enterprise (EU) ✓", authorizationURL: "https://github.com/login/oauth/authorize", tokenURL: "https://github.com/login/oauth/access_token", clientID: "id", clientSecret: "secret" };
  assert.deepEqual(appProblems(ok), []);
  const none = appProblems({ displayName: " ", authorizationURL: "", tokenURL: "", clientID: "", clientSecret: "" });
  assert.deepEqual(fieldList(none), ["displayName", "authorizationURL", "tokenURL", "clientID", "clientSecret"]);
  assert.ok(none.every((p) => p.missing && p.message.length > 10));
  assert.match(appProblems({ ...ok, displayName: "x".repeat(101) })[0].message, /too long: at most 100 characters \(you typed 101\)/);
});

test("presetProblems: the preset's own values come first, then the name and the client", () => {
  const placeholders = [{ name: "tenant", label: "Tenant name" }];
  const ok = { displayName: "Jira", clientID: "id", clientSecret: "s", placeholders, values: { tenant: "acme" } };
  assert.deepEqual(presetProblems(ok), []);
  const none = presetProblems({ ...ok, displayName: "", clientID: "", clientSecret: "", values: {} });
  assert.deepEqual(fieldList(none), ["tenant", "displayName", "clientID", "clientSecret"]);
  assert.equal(none[0].message, "Give Tenant name.");
  assert.deepEqual(presetProblems({ ...ok, placeholders: [] , values: {} }), []);
});

test("addressName: the form starts with the server name of the page address when the form accepts it, and says why when it does not", () => {
  assert.deepEqual(addressName(undefined), { name: "", why: "" }); // no name in the address: the old empty form
  assert.deepEqual(addressName("jira"), { name: "jira", why: "" });
  assert.deepEqual(addressName("  Postgres (read-only) é  "), { name: "Postgres (read-only) é", why: "" }); // any characters are fine
  assert.match(addressName("").why, /Give a name/); // an empty name is a mistake, with its reason
  assert.match(addressName("   ").why, /Give a name/);
  assert.match(addressName("x".repeat(101)).why, /too long: at most 100 characters \(you typed 101\)/);
  assert.match(addressName("a\nb").why, /line break or another control character/);
  assert.equal(addressName("a\nb").name, "");
  assert.match(addressName("ambit_abcdefghijklmnop").why, /looks like a key/);
  assert.equal(addressName("ambit_abcdefghijklmnop").name, "");
});
