// The e2e kubectl guard (e2e/kube.ts): without an explicit test context no kubectl process starts and no request
// leaves. A fake kubectl on PATH records every call; any call without --context fails the test.
import { test } from "node:test";
import assert from "node:assert/strict";
import { chmodSync, mkdtempSync, readFileSync, existsSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawnSync } from "node:child_process";
import { kubeContext, kubeTarget, kubectl } from "../e2e/kube.ts";

function fakeKubectl() {
  const dir = mkdtempSync(join(tmpdir(), "fake-kubectl-"));
  const log = join(dir, "calls.log");
  writeFileSync(join(dir, "kubectl"), `#!/bin/sh\necho "$@" >> "${log}"\n`);
  chmodSync(join(dir, "kubectl"), 0o755);
  return { dir, calls: () => (existsSync(log) ? readFileSync(log, "utf8").trim().split("\n") : []) };
}

test("kubeTarget: no context, an empty context or spaces only is refused", () => {
  for (const env of [{}, { AMBIT_E2E_CONTEXT: "" }, { AMBIT_E2E_CONTEXT: "  " }, { KUBECONFIG: "/tmp/x" }]) {
    assert.equal(kubeContext(env), "");
    assert.throws(() => kubeTarget(env), /AMBIT_E2E_CONTEXT is not set/);
  }
});

test("kubeTarget: the context, and the kubeconfig when given, are passed explicitly", () => {
  assert.deepEqual(kubeTarget({ AMBIT_E2E_CONTEXT: "kind-ambit" }), ["--context", "kind-ambit"]);
  assert.deepEqual(kubeTarget({ AMBIT_E2E_CONTEXT: "kind-ambit", AMBIT_E2E_KUBECONFIG: "/tmp/kc" }), ["--kubeconfig", "/tmp/kc", "--context", "kind-ambit"]);
});

test("kubectl helper without a context throws and does not start kubectl", () => {
  const fake = fakeKubectl();
  const script = `import { kubectl } from ${JSON.stringify(new URL("../e2e/kube.ts", import.meta.url).href)};
    try { kubectl(["get", "pods"]); console.log("RAN"); } catch (e) { console.log("REFUSED " + e.message); }`;
  const env = { PATH: `${fake.dir}:${process.env.PATH}`, HOME: fake.dir };
  const r = spawnSync(process.execPath, ["--input-type=module", "-e", script], { env, encoding: "utf8" });
  assert.match(r.stdout, /^REFUSED AMBIT_E2E_CONTEXT is not set/);
  assert.deepEqual(fake.calls(), []);
});

test("kubectl helper with a context puts --context before every other argument", () => {
  const fake = fakeKubectl();
  const saved = { path: process.env.PATH, ctx: process.env.AMBIT_E2E_CONTEXT, kc: process.env.AMBIT_E2E_KUBECONFIG };
  process.env.PATH = `${fake.dir}:${saved.path}`;
  process.env.AMBIT_E2E_CONTEXT = "kind-e2e";
  delete process.env.AMBIT_E2E_KUBECONFIG;
  try {
    kubectl(["-n", "ambit-system", "get", "pods"]);
    assert.equal(kubectl(["version"], { encoding: "utf8" }), "");
  } finally {
    process.env.PATH = saved.path;
    if (saved.ctx === undefined) delete process.env.AMBIT_E2E_CONTEXT; else process.env.AMBIT_E2E_CONTEXT = saved.ctx;
    if (saved.kc !== undefined) process.env.AMBIT_E2E_KUBECONFIG = saved.kc;
  }
  assert.deepEqual(fake.calls(), ["--context kind-e2e -n ambit-system get pods", "--context kind-e2e version"]);
});

test("console.spec.ts is skipped without AMBIT_E2E_CONTEXT: no kubectl call, no request to the console", () => {
  const fake = fakeKubectl();
  // AMBIT_URL points at the discard port, so even a guard failure would reach nothing real.
  const env = { PATH: `${fake.dir}:${process.env.PATH}`, HOME: fake.dir, AMBIT_ADMIN_PASSWORD: "test", AMBIT_PRESETS_E2E: "1", AMBIT_URL: "http://127.0.0.1:9", KUBECONFIG: join(fake.dir, "none") };
  const r = spawnSync("npx", ["playwright", "test", "e2e/console.spec.ts"], { env, encoding: "utf8", cwd: new URL("..", import.meta.url) });
  // The config refuses a password without a context (#584) before the spec's own skip is reached; either way nothing runs.
  assert.match(r.stdout + r.stderr, /skipped|AMBIT_ADMIN_PASSWORD is set without AMBIT_E2E_CONTEXT/, r.stdout + r.stderr);
  assert.doesNotMatch(r.stdout, /\bpassed\b/);
  assert.deepEqual(fake.calls(), []);
});
