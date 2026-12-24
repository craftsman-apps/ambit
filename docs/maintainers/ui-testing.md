# Browser tests (Playwright)

The specs in `web/e2e/` come in two kinds. Pick the kind first: it decides where the browser goes.

| Kind | How to tell | Runs against | Needs |
|---|---|---|---|
| Mocked | The spec answers every `/api` call with `page.route` (for example `shell.spec.ts`, `detail-kit.spec.ts`) | A local Vite server on `http://localhost:5173` with no `/api` proxy | Nothing else |
| Live | The spec signs in or runs `kubectl` (for example `console.spec.ts`, `forms.spec.ts`) | The console of your own kind cluster | `AMBIT_E2E_CONTEXT`, `AMBIT_ADMIN_PASSWORD` |

## Rule

No test may load a page from the default address of a developer's own Ambit: `localhost`, `127.0.0.1` or
`*.localtest.me` on port 8080 or 8443. A page load there is a request to a real cluster, even when every API call is
mocked. `web/playwright.config.ts`, `web/docs-screenshots.mjs` and `web/home-screenshots.mjs` (the homepage pictures, in `docs/assets/home`) refuse to start with such an address unless
`AMBIT_E2E_CONTEXT` names the test cluster (`web/e2e/base-url.ts`). The error says what to set.

## Run mocked specs

```
cd web
npx playwright test e2e/shell.spec.ts
```

With no environment variable, Playwright starts its own Vite server on port 5173 (the port must be free; a running
server is not reused, because `npm run dev` proxies `/api` to `localhost:8080`) and stops it at the end.
To use your own server instead, start it without a proxy (`AMBIT_NO_API_PROXY=1 npx vite --port 5198`) and run
`AMBIT_URL=http://localhost:5198 npx playwright test e2e/shell.spec.ts`.

## Run live specs

Use your own kind cluster, never the cluster `ambit` of a developer's daily install:

```
cd web
export KUBECONFIG=<your kubeconfig>
PW=$(../test/adminpw.sh ambit-system kind-<your cluster>) || exit 1   # a failed helper must stop here
AMBIT_E2E_CONTEXT=kind-<your cluster> AMBIT_E2E_KUBECONFIG=$KUBECONFIG AMBIT_ADMIN_PASSWORD=$PW \
  npx playwright test e2e/<file>.spec.ts
```

`test/adminpw.sh` sets a new password for the bootstrap admin of the cluster the first time and prints it (the cluster keeps only a hash; see [Step tests](step-tests.md)). `make test-ui` sets the context and the password (a password without a context is refused) and runs every spec; CI does the same
in two shards (the e2e parts `ui` and `a`: `make test-ui UI_ARGS=--shard=1/2`, then `--shard=2/2`). Always give the file path:
a bare word filter also matches live specs. The kind cluster is shared, so run it under
`lockf -k /tmp/ambit-kind.lock` (see `CLAUDE.md`).

## Tests of the guards

`cd web && npm test` checks the base URL guard (`scripts/base-url.test.mjs`) and the `kubectl` guard
(`scripts/kube-guard.test.mjs`). Neither needs a cluster.
