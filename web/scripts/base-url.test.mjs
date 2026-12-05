// The Playwright base URL guard (e2e/base-url.ts, #584): the owner's console address is never loaded without
// AMBIT_E2E_CONTEXT, and a bare run uses the local Vite server.
import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { isOwnerAddress, resolveBaseURL, usesLocalServer, LOCAL_URL } from "../e2e/base-url.ts";

const owner = ["http://localhost:8080", "http://127.0.0.1:8080", "http://[::1]:8080", "http://localhost:8443", "https://console.localtest.me:8443",
  "http://console.localtest.me:8080", "http://llm.localtest.me:8080/x", "http://localtest.me:8080",
  "http://localhost.:8080", "https://console.localtest.me.:8443", "http://[::ffff:127.0.0.1]:8080", "http://LOCALHOST:8080"];
const other = ["http://localhost:5173", "http://localhost:5198", "http://127.0.0.1:9", "https://example.com", "http://console.localtest.me:18080", "http://localhost"];

test("isOwnerAddress: owner addresses on 8080 and 8443 only", () => {
  for (const u of owner) assert.equal(isOwnerAddress(u), true, u);
  for (const u of other) assert.equal(isOwnerAddress(u), false, u);
  assert.throws(() => isOwnerAddress("not a url"), /not a valid URL/);
});

test("no context: default is the local Vite server; every owner address is refused", () => {
  assert.equal(resolveBaseURL({}), LOCAL_URL);
  assert.equal(usesLocalServer({}), true);
  assert.equal(resolveBaseURL({ AMBIT_E2E_CONTEXT: "  ", AMBIT_URL: "http://localhost:5198" }), "http://localhost:5198");
  assert.equal(usesLocalServer({ AMBIT_URL: "http://localhost:5198" }), false);
  for (const u of owner) assert.throws(() => resolveBaseURL({ AMBIT_URL: u }), /Refusing to open .*AMBIT_E2E_CONTEXT/, u);
});

test("a password without a context is refused (a sign-in would send /api calls)", () => {
  assert.throws(() => resolveBaseURL({ AMBIT_ADMIN_PASSWORD: "x" }), /AMBIT_ADMIN_PASSWORD is set without AMBIT_E2E_CONTEXT/);
  assert.equal(resolveBaseURL({ AMBIT_ADMIN_PASSWORD: "x", AMBIT_E2E_CONTEXT: "kind-t" }), "http://console.localtest.me:8080");
});

test("with a context (make test-ui, CI): the console address is the default and AMBIT_URL is allowed", () => {
  const env = { AMBIT_E2E_CONTEXT: "kind-ambit" };
  assert.equal(resolveBaseURL(env), "http://console.localtest.me:8080");
  assert.equal(usesLocalServer(env), false);
  assert.equal(resolveBaseURL({ ...env, AMBIT_URL: "http://localhost:8080" }), "http://localhost:8080");
});

test("the real config refuses AMBIT_URL=owner address without a context, and starts no browser", () => {
  const env = { PATH: process.env.PATH, HOME: process.env.HOME, AMBIT_URL: "http://console.localtest.me:8080" };
  const r = spawnSync("npx", ["playwright", "test", "e2e/shell.spec.ts"], { env, encoding: "utf8", cwd: new URL("..", import.meta.url) });
  assert.notEqual(r.status, 0);
  assert.match(r.stdout + r.stderr, /Refusing to open http:\/\/console\.localtest\.me:8080/);
  assert.doesNotMatch(r.stdout, /\bpassed\b/);
});
