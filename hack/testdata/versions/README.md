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

`repo/` is a fixed copy of the repository files that the script reads (`charts/ambit/values.yaml`,
`charts/ambit/Chart.yaml`, `Makefile`, `go.mod`, `Dockerfile`), so a new pin or a moved line in the real files
does not break the tests. One test (`test_live_discovery_shape`) reads the real files and checks only the shape:
every part is found, and every source points to an existing file and line that holds the pinned value. A new pinned
image form that the script does not parse fails that test; add the form to `repo/` too.
