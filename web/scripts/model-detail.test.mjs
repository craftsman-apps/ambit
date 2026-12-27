// The model page's helpers (issue 479): rules, banner, key source, test call.
import { test } from "node:test";
import assert from "node:assert/strict";
import { degradedReason, keySource, modelProblems, modelSnippet, rulesNamingModel } from "../src/lib/model-detail.ts";

const rule = (o) => ({ name: "r", groups: [], users: [], allSignedIn: false, models: [], servers: [], ...o });

test("rulesNamingModel: lists the rules that name the model, and who they let in", () => {
  const rules = [rule({ name: "eng", groups: ["eng"], models: ["glm", "gpt"] }), rule({ name: "all", allSignedIn: true, models: ["gpt"] }), rule({ name: "none", models: [] })];
  assert.deepEqual(rulesNamingModel(rules, "glm"), [{ rule: "eng", what: "this model", who: "eng" }]);
  assert.deepEqual(rulesNamingModel(rules, "gpt").map((r) => r.who), ["eng", "Everyone signed in"]);
  assert.deepEqual(rulesNamingModel(rules, "missing"), []);
});
test("degradedReason: only a Degraded model shows a reason in the list", () => {
  assert.equal(degradedReason({ ready: "True", message: "ok" }), "");
  assert.equal(degradedReason({ ready: "False", message: "key rejected" }), "key rejected");
  assert.equal(degradedReason({ ready: "False", message: "" }), "not ready");
});

test("keySource never holds a key value", () => {
  assert.equal(keySource({ keySecret: "", consoleKey: false }), "The gateway's cloud identity");
  assert.equal(keySource({ keySecret: "llm-glm", consoleKey: true }), "Secret llm-glm, created by the console");
  assert.equal(keySource({ keySecret: "mine", consoleKey: false }), "Secret mine, managed outside the console");
});

test("modelSnippet: the client name goes in the call, the key is typed hidden", () => {
  const s = modelSnippet("http://llm.localtest.me:8080", "z-ai/glm-5.3");
  assert.match(s, /^read -s KEY; echo/);
  assert.match(s, /curl -s -w '\\nHTTP %\{http_code\}\\n' http:\/\/llm\.localtest\.me:8080\/v1\/chat\/completions/);
  assert.match(s, /"model":"z-ai\/glm-5\.3"/);
  assert.match(s, /"max_tokens":50/);
  assert.doesNotMatch(s, /ambit_[a-z0-9]{8}/);
});
test("modelSnippet: a client name with a quote cannot break out of the JSON", () => {
  const s = modelSnippet("http://llm", `x"y`);
  assert.match(s, /"model":"x\\"y"/);
});

test("modelSnippet: a single quote in the client name is escaped for the shell", () => {
  assert.match(modelSnippet("http://llm", "it's"), /"model":"it'\\''s"/);
});

test("modelProblems: a ready model has none; a degraded one says why", () => {
  assert.deepEqual(modelProblems({ ready: "True", message: "" }), []);
  assert.deepEqual(modelProblems({ ready: "False", message: "key rejected" }), ["Degraded: key rejected"]);
  assert.deepEqual(modelProblems({ ready: "False", message: "" }), ["Degraded: the model is not ready"]);
});
test("modelProblems: credentials in the base URL or an additional endpoint say what to change", () => {
  const notice = "A base URL contains a user name or password";
  const one = (m) => modelProblems(m).filter((p) => p.includes(notice));
  assert.equal(one({ ready: "True", baseURL: "https://***@vllm.example/v1" }).length, 1);
  assert.equal(one({ ready: "True", additionalBaseURLs: ["http://plain.example/v1", "https://***@vllm2.example/v1"] }).length, 1);
  assert.match(one({ ready: "True", additionalBaseURLs: ["https://***@vllm2.example/v1"] })[0], /spec\.additionalEndpoints\[\]\.baseURL/);
  assert.deepEqual(one({ ready: "True", baseURL: "https://vllm.example/v1", additionalBaseURLs: ["http://plain.example/v1"] }), []);
});
test("modelSnippet quotes an address with shell characters", () => {
  assert.match(modelSnippet("http://h/$(id)", "m"), /'http:\/\/h\/\$\(id\)\/v1\/chat\/completions'/);
});

test("modelTestNote: the button's own words, or why it is off", async () => {
  const { modelTestNote } = await import("../src/lib/model-detail.ts");
  assert.match(modelTestNote(false, "gpt-4o"), /off on this installation/);
  assert.match(modelTestNote(undefined, "gpt-4o"), /off on this installation/);
  assert.match(modelTestNote(true, "vendor/*"), /wildcard/);
  assert.match(modelTestNote(true, "gpt-4o"), /works only for this model.*5 minutes.*Console test/s);
});
