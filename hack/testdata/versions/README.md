# Recorded API answers for hack/versions_test.py

These files are recorded answers from the upstream sources on 2026-12-16. The
unit tests read them; no test uses the network.

- GitHub releases and security advisories: `gh api` answers with the fields the
  script reads kept (`tag_name`, `published_at`, `prerelease`, `draft`,
  `html_url` for releases; `ghsa_id`, `cve_id`, `identifiers`, `html_url`,
  `summary`, `severity`, `published_at`, `state`, `vulnerabilities` for
  advisories). Long descriptions are left out to keep the files small.
  - `clickhouse_releases.json`: `repos/ClickHouse/ClickHouse/releases?per_page=100&page=1`
  - `clickhouse_release_pin.json`: `repos/ClickHouse/ClickHouse/releases/tags/v26.3.36.6-lts`
  - `toolhive_releases.json`, `toolhive_advisories.json`: `repos/stacklok/toolhive`
  - `valkey_releases.json`, `valkey_advisories.json`: `repos/valkey-io/valkey`
  - `hydra_releases.json`, `hydra_advisories.json`: `repos/ory/hydra`
- `osv_go_1.26.0.json`: answer of `POST https://api.osv.dev/v1/query` for
  package `stdlib`, ecosystem `Go`, version `1.26.0`.
- `go_releases.html`: `https://go.dev/doc/devel/release`.
- `ratelimit_tag.json`: `https://hub.docker.com/v2/repositories/envoyproxy/ratelimit/tags/63c7e9cc`.
- `subchart_agentgateway_*.yaml` and `subchart_toolhive_*.yaml`: `Chart.yaml`
  and `values.yaml` inside the `agentgateway-v1.8.1.tgz` and
  `toolhive-operator-0.79.1.tgz` chart archives from `helm dependency build`.

The tests also read the repository's real `charts/ambit/values.yaml`,
`Chart.yaml`, `Makefile`, `go.mod` and `Dockerfile`, so a new pinned image line
that the script does not parse fails the test suite.
