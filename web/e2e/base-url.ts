// Which address Playwright loads pages from. On a developer machine localhost:8080, 127.0.0.1:8080 and
// console.localtest.me:8080 are the owner's own Ambit: a page load there is a request to a real cluster, even when
// every /api call is mocked (#584). Those addresses (ports 8080 and 8443) are used only when AMBIT_E2E_CONTEXT names
// the test cluster (`make test-ui` and CI set it). Otherwise the default is a local Vite server without an /api proxy.
export const LOCAL_URL = "http://localhost:5173";
const LIVE_URL = "http://console.localtest.me:8080";

export function isOwnerAddress(url: string): boolean {
  let u: URL;
  try {
    u = new URL(url);
  } catch {
    throw new Error(`The base URL "${url}" is not a valid URL.`);
  }
  // Trailing dots (localhost.) and IPv4-mapped IPv6 ([::ffff:127.0.0.1], which URL prints as ::ffff:7f00:1) are the same host.
  const host = u.hostname.replace(/^\[|\]$/g, "").replace(/\.+$/, "").replace(/^::ffff:(7f00:1|127\.0\.0\.1)$/, "127.0.0.1");
  const local = host === "localhost" || host === "127.0.0.1" || host === "::1" || host === "localtest.me" || host.endsWith(".localtest.me");
  return local && (u.port === "8080" || u.port === "8443");
}

// The base URL for this run; throws when it is an owner address and no test cluster is named.
export function resolveBaseURL(env: NodeJS.ProcessEnv = process.env): string {
  const context = (env.AMBIT_E2E_CONTEXT ?? "").trim();
  const url = (env.AMBIT_URL ?? "").trim() || (context ? LIVE_URL : LOCAL_URL);
  if (isOwnerAddress(url) && !context) {
    throw new Error(`Refusing to open ${url}: this address can be your own Ambit install, and no request may reach it. Set AMBIT_E2E_CONTEXT=kind-<your test cluster> (make test-ui does), or leave AMBIT_URL unset to use the local Vite server on ${LOCAL_URL}.`);
  }
  // A sign-in (forms.spec.ts) happens before any answer is mocked, so its /api calls go to whatever serves the page.
  if ((env.AMBIT_ADMIN_PASSWORD ?? "") && !context) {
    throw new Error("AMBIT_ADMIN_PASSWORD is set without AMBIT_E2E_CONTEXT: specs that sign in would send requests to a server that may proxy to your own Ambit. Set the context (make test-ui does) or unset the password.");
  }
  return url;
}

// True when the run uses the local Vite server that Playwright starts (no test cluster, no explicit AMBIT_URL).
export function usesLocalServer(env: NodeJS.ProcessEnv = process.env): boolean {
  return resolveBaseURL(env) === LOCAL_URL && !(env.AMBIT_URL ?? "").trim();
}
