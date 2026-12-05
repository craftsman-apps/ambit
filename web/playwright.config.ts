import { defineConfig, devices } from "@playwright/test";
import { LOCAL_URL, resolveBaseURL, usesLocalServer } from "./e2e/base-url.ts";

// UI tests against a running Ambit (kind): `make test-ui` sets AMBIT_E2E_CONTEXT and AMBIT_ADMIN_PASSWORD.
// Without AMBIT_E2E_CONTEXT only mocked specs run, against a local Vite server (e2e/base-url.ts); the owner's
// console address (port 8080 or 8443) is refused.
export default defineConfig({
  testDir: "e2e",
  timeout: 60_000,
  retries: process.env.CI ? 1 : 0,
  // One worker: every test signs in as the same bootstrap admin, and each sign-in refreshes that person's keys
  // (until is computed again). A sign-in in a second worker undid keys.spec.ts's expire hook (CI run 38355910311).
  workers: 1,
  reporter: process.env.CI ? [["github"], ["list"]] : "list",
  use: {
    baseURL: resolveBaseURL(),
    trace: "retain-on-failure",
  },
  // A Vite server with no /api proxy, so an unmocked call can never reach localhost:8080. Never reuse a running one.
  webServer: usesLocalServer() ? { command: "npx vite --port 5173 --strictPort", url: LOCAL_URL, reuseExistingServer: false, env: { AMBIT_NO_API_PROXY: "1" } } : undefined,
  // Locally use the installed Google Chrome; CI installs Playwright's Chromium.
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"], ...(process.env.CI ? {} : { channel: "chrome" }) } }],
});
