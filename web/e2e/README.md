# Playwright specs

Mocked specs run with `npx playwright test e2e/<file>.spec.ts` against a local Vite server that Playwright starts.
Live specs need `AMBIT_E2E_CONTEXT=kind-<your cluster>` and `AMBIT_ADMIN_PASSWORD` (`make test-ui` sets both).
The owner's console address (`localhost`, `127.0.0.1` or `*.localtest.me` on port 8080 or 8443) is refused without
`AMBIT_E2E_CONTEXT`. Details: [docs/maintainers/ui-testing.md](../../docs/maintainers/ui-testing.md).
