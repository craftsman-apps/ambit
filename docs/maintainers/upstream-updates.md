# Upstream updates and the upstream fix rule

Ambit ships parts from other projects: the images in `charts/ambit/values.yaml`, the chart
dependencies in `charts/ambit/Chart.yaml` (agentgateway and the ToolHive operator) and the images
those subcharts install, the versions in the `Makefile` (Gateway API, agentgateway and ToolHive
CRDs), the Go version in `go.mod` and the base images in the `Dockerfile`.

## The upstream fix rule

The rule is the owner's decision of 2026-12-15. The public statement is in
[`docs/compliance.md`](../compliance.md#how-fast-we-follow-upstream-security-fixes).

- A High or Critical upstream fix that applies to Ambit: a patch release within 7 days.
- A Medium fix that applies: within 30 days.
- A Low fix, or one that does not apply: in the next release. A fix that does not apply gets a
  reviewed line in the VEX file (package AP3 makes the VEX file).
- Every release moves each part to the newest patch on its line.
- Day 0 is the day upstream publishes a release that contains the fix. With no fixed upstream
  release, the report shows "waiting on upstream since <date>" (the date the advisory was
  published).
- A security-only patch release (it only moves upstream parts for a security fix) that passes
  every release check is tagged without asking the owner. The owner still approves the
  release-channels environment and every advisory.
- "Applies to Ambit" is decided by the maintainers' review of the fix, as in earlier releases.

## The versions table

`hack/versions.py` (Python standard library only) reads every pin and writes one JSON file and one
Markdown table:

```sh
python3 hack/versions.py --json versions.json --markdown versions.md
```

For each part it records the pinned version, the newest upstream release on the same line (same
major and minor, or the project's LTS line for ClickHouse), the newest release overall, and the
security advisories since the pin. Each advisory has its fixed version, severity, publish date and
day 0 (the date of the first upstream release that contains the fix), or "waiting on upstream
since <date>". A tag that is not a version (for example the `envoyproxy/ratelimit` commit tag)
shows "not a version tag" and the image date instead. The JSON fields are documented in the
comment at the top of the script; keep them stable for package AP3 (scanners and the VEX file) and
package AP10 (the release report).

The table states facts only. It never says whether a fix applies to Ambit: that is the
maintainers' review (below).

The daily workflow `.github/workflows/versions.yml` runs the script, updates one tracking issue
("Ambit upstream versions and security fixes") with the table and its day counts, and never opens
a new issue each day. The script's tests use recorded API answers and need no network:

```sh
python3 hack/versions_test.py
```

`test/upgrade.sh <component> <version>` checks a candidate on your own kind cluster.

## Reviewing an update pull request

Dependabot opens pull requests for:

- the chart dependencies in `charts/ambit/Chart.yaml` (`helm` entry for `/charts/ambit`; both are
  OCI charts from public registries), and
- the images in `charts/ambit/values.yaml` (`docker` entry for `/charts/ambit`; the
  `name:tag@sha256:digest` string form and the `repository` + `tag` form).

Dependabot skips image tags that are not versions (for example a commit tag), an empty console tag
(its version is the chart's `appVersion`), and the images inside the subcharts, which are not in
this repository. It also does not change the `Makefile` versions, the Go version in `go.mod`, or
the CRD files in `deploy/crds/`. Update those by hand; `make vendor-crds` writes the CRD files,
and CI fails a pull request whose `Chart.yaml` or `Makefile` version has no matching CRD file
(`.github/scripts/crd-versions.sh`).

Review an update pull request as follows:

1. Read the release notes and the advisories since the current pin (the tracking issue and
   `versions.md` list them). Check that the new version is on the same line (major and minor, or
   the project's LTS line for ClickHouse). A move to a new line is a reviewed change of its own.
2. If a chart dependency or a `Makefile` CRD version changed, run `make vendor-crds` and commit
   the matching files in `deploy/crds/`. If a chart dependency changed, update
   `charts/ambit/Chart.lock` with `helm dependency update charts/ambit` if it is not already
   updated. The chart dependency also carries the images those subcharts install; the versions
   table shows them.
3. Run `test/upgrade.sh <component> <version>` on your own kind cluster (see
   [Step tests on your own cluster](step-tests.md)). Components:

   | Component | Version | What moves |
   |---|---|---|
   | `agentgateway` | chart version, for example `v1.8.2` | the agentgateway chart and its CRDs |
   | `toolhive` | chart version, for example `0.80.0` | the ToolHive operator chart and its CRDs |
   | `clickhouse` | image, for example `26.3.77.6@sha256:...` | the ClickHouse image |
   | `collector` | image | the OpenTelemetry Collector image |
   | `ratelimit` | image | the rate-limit image |
   | `valkey` | image | the Valkey image |
   | `dex` | image tag, for example `v2.46.1` | the Dex image |

   For the other parts (the console image, base images, the Go version, Gateway API CRDs), run the
   full CI checks and the release checks of
   [`docs/maintainers/release-checklist.md`](release-checklist.md).
4. Read the release notes and advisories and decide with the other maintainers whether a
   security fix **applies to Ambit**. This review decides it, as in earlier releases; neither
   the versions table nor the tracking issue makes that decision. If a fix does not apply, add a
   reviewed line to the VEX file (package AP3).

## Security patch release runbook

Use this runbook for an upstream security fix that applies to Ambit. The steps go from the
flagged fix in the versions tracking issue to a tagged patch release.

1. **Rate the fix.** Read the advisory and the upstream release notes. Record the severity
   (Critical, High, Medium or Low) and the maintainers' review of whether the fix applies to
   Ambit. The deadline is 7 days for High or Critical, 30 days for Medium, and the next release
   for Low or one that does not apply. If it does not apply, add the reviewed line to the VEX
   file (package AP3) and stop here; the line ships in the next release.
2. **Branch.** Create a branch from `main` (no direct pushes to `main`).
3. **Update the pin and the CRDs.** Move the part to the newest patch on its line (the fix
   release, not a new line) in `charts/ambit/values.yaml`, `charts/ambit/Chart.yaml` (and
   `Chart.lock` with `helm dependency update charts/ambit`), the `Makefile`, `go.mod` or the
   `Dockerfile`, as the part requires. If a chart dependency or Makefile CRD version moved, run
   `make vendor-crds` and commit the files in `deploy/crds/`. If the fix does not apply, commit
   the VEX line instead. Check the versions table: the advisory must show day 0 for the new pin
   or be gone because the pin contains the fix.
4. **Check the candidate.** Run `test/upgrade.sh <component> <version>` for a moved chart or
   image (see the component table above), and the unit, chart and CLI checks CI runs. Run it on
   your own kind cluster with the kind cluster lock, never on the shared local install.
5. **Run the release checks.** Complete the steps of
   [`docs/maintainers/release-checklist.md`](release-checklist.md) and wait for every CI check
   to pass. A security-only patch release that only moves upstream parts for the security fix
   and passes every release check is tagged without asking the owner. Any other change follows
   the normal release decision.
6. **Tag and publish.** Push the patch tag on the merged commit as the release checklist says.
   The owner still approves the `release-channels` environment and every advisory text before it
   is published.
7. **Write the release post line.** Add "fixed in N days" to the release notes or post, where N
   is the number of days from day 0 (the upstream release with the fix) to the Ambit patch
   release. While no fixed upstream release exists, the versions table shows "waiting on upstream
   since <date>" and there is no day count yet.

Every release, security patch or not, moves each part to the newest patch on its line and attaches
the versions table; see the release checklist.
