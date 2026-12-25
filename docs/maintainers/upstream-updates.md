# Upstream updates and the upstream fix rule

Ambit ships third-party parts: the images in `charts/ambit/values.yaml`, the
chart dependencies in `charts/ambit/Chart.yaml` and the images those subcharts
install, the CRD versions in the `Makefile`, the Go version in `go.mod`, and
the base images in the `Dockerfile`. This page states how fast Ambit follows
security fixes from those projects, how maintainers review an update pull
request, and how to run a security patch release.

## The upstream fix rule

Owner decision, 2026-12-15:

- A High or Critical upstream fix that applies to Ambit: a patch release within 7 days.
- A Medium fix that applies: within 30 days.
- A Low fix, or one that does not apply: in the next release. A fix that does not apply gets a reviewed line in the VEX file (package AP3 makes the VEX file).
- Every release moves each part to the newest patch on its line.
- Day 0 is the day upstream publishes a release that contains the fix. With no fixed upstream release, the report shows "waiting on upstream since <date>" (the date the advisory was published).
- A security-only patch release (it only moves upstream parts for a security fix) that passes every release check is tagged without asking the owner. The owner still approves the release-channels environment and every advisory.
- "Applies to Ambit" is decided by the maintainers' review of the fix, as in earlier releases.

The public wording of the rule is in
[Compliance and audits](../compliance.md#how-fast-we-follow-upstream-security-fixes).

## The versions table and the daily report

`hack/versions.py` (Python standard library only) reads every pin and writes
one JSON file and one Markdown table. The JSON fields are documented in the
comment at the top of the script; package AP3 reads `parts[].advisories` for
the VEX file and package AP10 reads the JSON for the release report. Keep the
field names stable when the script changes.

```sh
python3 hack/versions.py --json versions.json --markdown versions-table.md
```

For each part the table shows the pinned version, the newest upstream release
on the same line (same major and minor; for ClickHouse the LTS line), the
newest upstream release overall, and the security advisories that affect the
pinned version since its release. A part whose tag is not a version (for
example the `envoyproxy/ratelimit` commit tag) shows "not a version tag" and
the image date. Each advisory shows its severity, publish date, fixed version
and the date of the first upstream release that contains the fix (day 0).
While no fixed upstream release is published, it says "waiting on upstream
since <date>", the day the advisory was published.

Some projects publish an advisory only on their own GitHub page, and the global
databases get it later or never. So the script also reads the advisories of the
project of every direct Go module in `go.mod`: one `gh api` call per project,
and its releases only when an advisory is for the pinned version. A module with
such an advisory gets a row. The others are listed under the table: "no advisory
for the pinned version", or "not read" with the reason. "Not read" is never "no
advisory": `golang.org/x/*` publishes in the Go vulnerability database
(`govulncheck` in CI reads it), the `k8s.io` client modules are copies of
`kubernetes/kubernetes`, and a module behind a new vanity path needs an entry in
`GO_VANITY_REPOS` (a test fails until it has one).

"Please look" means that the script cannot decide: the fixed version in the
advisory is unclear, our pin is not a version number, or no GitHub release has
the fixed version. A maintainer reads the advisory. It never counts as fixed.

The workflow `.github/workflows/versions.yml` runs the script every day and
keeps one GitHub issue, "Versions table and upstream security fixes", up to
date with the table. The issue shows for each fix the number of days since day
0, or "waiting on upstream since <date>". It never says whether a fix applies
to Ambit: that assessment is the maintainers' review and stays out of the
issue.

## Reviewing an update pull request

Update pull requests cover the chart dependencies in `Chart.yaml` and the
images in `values.yaml` (Dependabot). They still need a maintainer's review.

1. Read the upstream release notes and every security advisory in the pull
   request, and the release notes between the pinned version and the new one.
2. Run `test/upgrade.sh <component> <version>` on a kind cluster: it upgrades
   under traffic, checks contracts and acceptance steps, and rolls back to the
   pins. Components: `agentgateway`, `toolhive`, `clickhouse`, `collector`,
   `ratelimit`, `valkey`, `dex`. The `Makefile` target
   `make verify-upgrade COMPONENT=... VERSION=...` runs the same script. A new
   agentgateway minor version may need `GATEWAY_API_CRDS=<file>`.
3. If the version in `Chart.yaml` or the `Makefile` moves, update the CRD files
   with `make vendor-crds` and include them in the pull request. CI runs
   `.github/scripts/crd-versions.sh` in the `build` job and fails when
   `Chart.yaml`, the `Makefile` and `deploy/crds/` do not match, naming
   `make vendor-crds`. Keep `AGENTGATEWAY_VERSION` and `TOOLHIVE_VERSION` in
   the `Makefile` equal to the `Chart.yaml` dependency versions.
4. For an update that contains a security fix, record whether the fix applies
   to Ambit (see below) and put the decision in the release notes or the VEX
   file as the rule requires.
5. Keep the release's versions table attached when the release is prepared
   (see [Release checklist](release-checklist.md)).

### Why the Kubernetes libraries stay on the 0.37 line

At 0.10.0 the Kubernetes libraries are on the 0.37 line at v0.37.4 (from v0.37.3). v0.38.0 does not build with Helm v4.3.2 or controller-runtime v0.25.3 yet (client-go v0.38.0 adds `DeleteWithResult` to the Secret and ConfigMap interfaces, and apimachinery v0.38.0 uses `structured-merge-diff/v7` in managedfields while controller-runtime v0.25.3 uses v6). Ambit is now on Helm v4.3.3, which still requires the 0.37 line, and controller-runtime has no newer release.

### Who decides "applies to Ambit"

A maintainer reviews the failed component, its configuration in Ambit, and the
advisory, then writes down the decision with the reason: applies, or does not
apply. A fix that does not apply gets a reviewed line in the VEX file (package
AP3). The review is the decision; the daily issue and the versions table never
record an assessment. When two maintainers disagree, do not ship the decision
until it is settled.

### What Dependabot covers

The `helm` entry for `/charts/ambit` proposes updates for the `agentgateway`
and `toolhive-operator` dependencies in `Chart.yaml` (both OCI registries) and
for images in `values.yaml`. The `docker` entry for `/charts/ambit` proposes
updates for image tags in the Helm chart's values. Both entries work with the
`repository` + `tag` form and with the `name:tag@sha256:digest` form in one
string. Dependabot skips tags that are not versions, such as the
`envoyproxy/ratelimit` commit tag. It does not update the versions in the
`Makefile`, the images inside the downloaded subchart archives (they move with
the chart dependency), or the console image whose `tag` is empty (the chart's
`appVersion`). Check the Dependabot log or the pull requests after a weekly
run when reviewing coverage; propose Renovate in an issue if a missing form
starts to matter. A Dependabot pull request that moves `Chart.yaml` without
the `Makefile` and `deploy/crds/` fails the CRD version check, and the reviewer
runs `make vendor-crds`.

## Security patch release runbook

From a flagged fix in the versions tracking issue to a tagged patch release:

1. **Rate the fix.** Read the advisory and its CVSS severity and decide, as a
   maintainer, whether the fix applies to Ambit. Record the decision and its
   reason.
   - High or Critical that applies: patch release within 7 days of day 0.
   - Medium that applies: within 30 days of day 0.
   - Low, or does not apply: next release; add the reviewed line to the VEX
     file (package AP3).
   - No fixed upstream release yet: the report says "waiting on upstream since
     <date>". The clock starts on the day upstream publishes the release that
     contains the fix.
2. **Branch from the right start.** Use a branch for the patch. A patch release that
   holds only the security update branches from the last release tag (for example
   `v0.8.2`), because `main` holds unreleased work. Any other update branches from
   `main`.
   Push a security-only patch as the branch `release-<major>.<minor>` of its line
   (for example `release-0.8` for `v0.8.3`). The release workflow accepts a tag only
   on a commit of `main` or of the release branch of the tag's own line.
3. **Update the pin and the CRDs.** Move the part to the upstream release that
   contains the fix in `charts/ambit/values.yaml` or `charts/ambit/Chart.yaml`,
   and update the `Makefile` versions when a chart dependency or CRD moves.
   Run `make deps` if a chart dependency changed and `make vendor-crds` to
   write the matching files in `deploy/crds/`. Run
   `.github/scripts/crd-versions.sh` and the versions script before pushing.
   If the release is security-only, it moves only upstream parts for security
   fixes; keep other changes out.
4. **Check the upgrade.** Run
   `test/upgrade.sh <component> <version>` (and any additional test the
   component needs, such as `make verify-upgrade`). Read its report.
5. **Run the release checks.** Follow
   [Release checklist](release-checklist.md): every release moves each part to
   the newest patch on its line, and the versions table is attached. Run the
   repository checks (unit tests, lint, chart checks, the CI jobs the change
   touches) and make sure every change passes.
6. **Merge and tag.** A security-only patch release that passes every release
   check is tagged without asking the owner. The patch release has its own
   version tag on the release commit, on the branch `release-<major>.<minor>`. For a release with other changes, follow
   the normal release order in the release checklist.
7. **Owner approvals and release post.** The owner still approves the
   `release-channels` environment and every advisory. The release post includes
   the line "fixed in N days", where N is the number of days from day 0 to the
   release day; keep the versions table and the advisory links in the release
   notes. If the fix was already included before the release, count from day 0
   to the release that ships it.

If a fix does not apply, there is no patch release for it: the reviewed VEX line
and the next release carry the decision. If no fixed upstream release exists,
do not start a day count; the next run of the daily job shows the release and
day 0 when upstream publishes it.
