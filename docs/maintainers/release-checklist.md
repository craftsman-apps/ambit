# Release checklist: the ambit CLI by hand

GitHub's macOS and Windows runners cannot run the Linux containers kind needs, so `ambit local up` is tested in CI
on Linux only. Before each release, a person runs it on macOS and Windows from the release candidate and records the
result here (spec of the CLI, section 9.3).

1. Build the candidate: `goreleaser release --snapshot --clean`, or download the archives of the release candidate.
2. macOS (Docker Desktop or OrbStack), with no cluster named `ambit-rc`:
   - `ambit local up --name ambit-rc --port 18080 --https-port 18443 --no-key --chart-dir charts` (a snapshot) or without `--chart-dir` (a tagged candidate): nine `✓` lines and the summary.
   - The summary prints the password only to a terminal. When the output is piped or captured, it says `Password: not shown`: run `ambit local password --name ambit-rc`, or in a script `test/adminpw.sh ambit-system kind-ambit-rc`.
   - Open the console address from the summary, sign in, find the test call in Audit.
   - `ambit local down --name ambit-rc --yes`: `✓ Deleted kind cluster ambit-rc`.
   - For a tagged candidate, also `brew install craftsman-apps/tap/ambit` and `ambit version` (the formula installs and the binary runs without a warning), then `brew uninstall ambit`.
3. Windows (Docker Desktop with WSL 2), in PowerShell: the same three steps; the summary's call command is PowerShell.
4. Record: date, version, system, Docker version, result.

| Date | Version | System | Docker | Result |
|---|---|---|---|---|
| 2026-11-24 | 0.5.0 candidate (dev build of 9087b0a, `--chart-dir`) | macOS 27.0, arm64 | Docker 29.6.1 | Pass: `local up` seven `✓` steps and the summary in 114 s, sign-in and the test call in Audit, `local down` deleted the cluster. Homebrew not checked (no `brew install` in this run). Windows: not run, no Windows machine. |
| 2026-12-25 | 0.11.0 candidate (dev build of c7529c15, `--chart-dir`, with the branch image through `--dev-load-archive` and `--dev-values`) | macOS 27.0, arm64 | Docker 29.6.1 | Pass: `local up` nine `✓` lines and the summary in 115 s, sign-in and the test call in Audit (API), `local down` deleted the cluster. Homebrew not checked (no `brew install` in this run). Windows: not run, no Windows machine. |

## Release order

The website, the Helm charts, the image and the CLI are all released from one tagged commit. Merging to `main`
deploys nothing.

**Ambit Proven runs only for a minor or major release** (owner rule 2026-12-21): `v0.10.0`, `v1.0.0` and their `-rc.N` tags, that is
a tag whose patch number is 0. A patch release (`v0.9.1`, `v0.9.1-rc.1`, a tag whose patch number is not 0) skips the release run on a kind
cluster (step 3), the steps of the job `proof`, the steps of the job `proven-report` (step 6) and the site page (step 7), **only when both
of these hold**; otherwise it runs the full release run like a minor release:

- its commit is on `main`. `main` has the merge queue and its required checks; the `release-X.Y` branches have no required check, so for a
  commit that is only on a release branch the release run is the only proof that its tests ran;
- the release `vX.Y.0` of its own line is published (not a draft), is immutable, was created by `github-actions[bot]` (the release
  workflow, not a person) and has the asset `ambit-proven-X.Y.0.json`, so the report that the release notes point to exists. A line whose `vX.Y.0` was never released (a skipped number, a failed first release) gets a release run.

The script `.github/scripts/release-kind.sh` decides this once, from the tag name, the commit and the release (`release.yml`, job `kind`);
the answer goes to `release-build.yml` and from there to `scan.yml`, which does not decide it again. A tag that is not `vX.Y.Z` or
`vX.Y.Z-...` stops the release before anything is built; when git or gh cannot answer, the answer is "run the full release run".
No job is skipped: `proof` and `proven-report` always run, and for a patch release all their steps are skipped (a job with no condition
is skipped when any job above it is skipped, so a skipped job would stop the release below it). `publish-release` then gets an empty hash of
Proven files and refuses a draft that has any `ambit-proven-*` file.

What a patch release still has: the build, every signature, attestation and SBOM, the scan (with Pod Security recorded as "not run",
because that result comes from the release run), `supply-chain-check`, the CodeQL gate (job `codeql-gate`, after `supply-chain-check`: an
open CodeQL alert of Critical, High or Medium severity, or no CodeQL analysis of the commit or of `main` in the last 7 days, stops every
release, because the report job that used to be the only place for this check does nothing for a patch release), `publish-release` and the
channels. The first lines of its release notes say which report applies:
`Ambit Proven report: vX.Y.0 (this patch release adds no new Proven run): https://ambitproject.dev/proven/vX.Y.0`. The workflow writes them
itself (`release-build.yml`, job `draft`: `kind` passes the text as the input `notes`, and `gh release create --notes` puts it in front of
the generated notes), so the person who edits the notes by hand keeps that line.

**A patch release contains only fixes and upstream security updates. Any feature goes into a minor release.** No check enforces this: the
kind is decided by the tag number, so the number is a release decision.

1. Run `python3 hack/versions.py --json versions.json --markdown versions-table.md` and move every part to the newest
   patch on its line (the upstream fix rule in [Upstream updates](upstream-updates.md)). Attach
   `versions-table.md` to the release pull request. A part left off the newest patch on its line needs the reason
   in the pull request. Check the versions tracking issue for upstream security fixes and follow the security
   patch release runbook when a fix applies.
2. Merge every pull request for the release into `main`, including its docs.
   Run `node site/scripts/changelog-assemble.mjs 0.2.0 2026-10-20` (your version and date). It moves the files in `changelog/unreleased/` into a new section of `CHANGELOG.md` and deletes them.
   In the same PR, update the version in `docs/install-by-hand.md` and `docs/install.md`; the site build fails otherwise.
   In `docs/install.md`, the section "Verify a download" has the version in its commands too (`0.8.2`, `v0.8.2`): replace every one.
   The homepage shows the date of that heading as the release date: use the day you push the tag, and correct the
   heading if the tag is pushed later. Also check the experimental features that the homepage names
   (`site/src/components/home/HomeSections.tsx`, Security and the FAQ: "Experimental in 0.11.x").
   The site Releases section (one page per version) is generated from `CHANGELOG.md` (without "Unreleased") and appears at the next `v*` or `site-*` tag.
   The release post is a Blog post in `site/blog/` with the date, the tag `release`, `release_version` and `description` in its front matter, and an image under `site/static/img/blog/`; the release page `/releases/v<version>` keeps the changelog and links to that post instead of repeating it.
   Add the release summary to `site/release-summaries.json`: the Objective (1 or 2 sentences), 3 to 6 rows of "Better than <previous release>" (before and now, compared with the previous published release; leave the table out for the first release; facts and numbers only from CHANGELOG.md, the release notes, the Proven report or the upstream version lists), 3 to 5 selected fixes where the release has them (fewer for a small security patch or the first release; link the published advisory for each security fix), and at most 3 "Before you upgrade" bullets when the release has breaking changes or upgrade steps. Use plain words without internal details a reader cannot use. The release page shows the summary at the top (at most 300 visible words) and folds the changelog below; the Releases list shows the Objective line only.
3. For a minor or major release (patch number 0), or a patch release that does not meet the two conditions above, run the release run, then push the tag on that commit. For a patch release that meets them go
   straight to "Push the tag on that commit" below: no release run is started, and the `release` workflow does not look for one.
   The release run measures the commit on a kind cluster on a
   GitHub-hosted runner, together with the previous release on the same runner (package AP8, `.github/workflows/release-proof.yml`).
   Start it before you ask for the tag, with the full 40-character commit ID (a short ID or a branch name is refused):

   ```sh
   gh workflow run release-proof.yml -f ref=<the full commit ID of the release commit>
   gh run watch   # choose the run; it takes about 75 minutes
   ```

   `previous` is the highest stable `v*` tag that is not on the release commit (`-f previous=v0.8.3` names another one; on a
   `release-X.Y` branch it is the highest published tag of that line, and a tag on the candidate commit itself is refused).
   Start the run on `main` or on the release branch of the tag's line (`v0.9.0` and `v0.9.0-rc.1` use `release-0.9`), while the
   release commit is the newest commit there: the release workflow counts only a run started on that branch whose workflow file
   is the one the release commit contains.
   The run installs the previous release from its published charts and image and measures it with `test/bench.sh`, then runs
   `ambit upgrade` to the commit on the same cluster (the upgrade a customer makes) and measures it with `test/bench.sh` and the
   same settings, both after the same settle step; then it runs the Pod Security check, `test/contracts.sh` and the
   breaking-point suite (job `measure`). At the same time the job `restarts` upgrades its own cluster the same way and runs the
   restart suite, and the job `rollback` runs the rollback to the previous release. After it has uploaded the rollback result,
   the job `rollback` also runs the breaking-point suite for the candidate and for the previous release on the same machine,
   for information only: a load limit that cannot be measured never fails the run (a runner that is lost during this part
   does, and then "Re-run failed jobs" is needed). It is not comparable with `stress.json`, because it starts from fresh
   clusters. Each of the three jobs uploads its results and then fails when a suite of it failed. Find the cause of a
   failed suite before you use "Re-run failed jobs"; without a finding, re-run only for a problem of the GitHub machine.
   When GitHub gave no macOS machine for the first try of the attack tests, "Re-run failed jobs" is needed, also when the
   second try passed.
   `-f measure_only=true` runs only these three jobs, under the name "release-proof measure-only <commit>", which the release workflow never accepts. In parallel it calls `ci.yml` on the commit for the attack tests
   (skipped, with a notice, while their files are not in the commit); its `attack-join` job writes and uploads the attack
   report even after failed or incomplete jobs and fails on any failed check or on any `not_run` check without the owner's
   written reason in the `attack_not_run_approved` input (empty by default: no approval). The run fails when any suite fails. Read the
   job summary and download the artifact `ambit-proven-<commit>`: `summary.json` (pass or fail per suite; the medians of both
   versions; the label "measured on a GitHub-hosted runner"), `runner.json` (runner label, image, CPU, memory, kind and
   Kubernetes versions, start and end time of the machine of the benches; `runner-restarts.json` and `runner-rollback.json` for
   the two other jobs), `bench/previous` and `bench/candidate` (`runs.tsv` with the sender lag and node CPU of each run, `node-cpu.log`, `summary.md`) and `suites/`
   (`stress.json`, `restarts.json`, `rollback.json`, `pod-security.json`; `stress-compare.json` and `stress-previous.json`,
   the two load limits for information; with the attack tests also `attack-results.json`).
   The artifact is kept 90 days. Do not push the tag when the run failed: fix the cause, and run it again on the new commit.
   The first job of a full run, `plan`, runs the preset gate (`go run ./cmd/presetcheck gate`, the same check as `release-build.yml`) on the
   commit, before any cluster starts; a measure-only run skips it. Before any tag, release candidate tags (`v0.9.0-rc.1`) included, confirm that the
   run for the exact tag commit passed the step "Preset live results (make preset-live) are fresh and complete for this commit" of the `plan` job.
   The gate refuses `test/presets/results.json` when it is older than 7 days, and the proof run does not renew it: run the gate by hand again just before every tag, whatever the age of the proof run.
   A passing gate step is part of the proof: `release-build.yml` runs the same gate after the tag, where a failure cannot be undone quietly.
   To run the gate by hand, in a fresh worktree of that commit (the gate needs the full history, not a shallow clone):
   `git worktree add ../gate-check <commit> && (cd ../gate-check && go run ./cmd/presetcheck gate)`, then `git worktree remove ../gate-check`.
   If it refuses (results older than 7 days, or code that the gate watches changed since the last full run), run `make preset-live`,
   merge the new `test/presets/results.json`, and start the release run again on the new commit (see `docs/maintainers/preset-testing.md`).
   The `release` workflow stops before it builds anything when no successful run exists for the tagged commit of a minor or major
   release (job `proof` of `release.yml`; a patch release that meets the two conditions above skips its steps), and takes the artifact into the release run for the release
   report (package AP10).

   Push the tag on that commit: `git tag v0.2.0 <commit>` then `git push origin v0.2.0`. The `release` workflow
   publishes the image, the charts and the CLI; the `site` workflow deploys ambitproject.dev from the same commit.
   A prerelease tag (`v0.2.0-rc.1`) publishes to GitHub only and does not deploy the site.
   The `release` workflow calls the reusable workflow `.github/workflows/release-build.yml`, which makes
   everything that is built, signed or attested (SLSA Build level 3; see step 5). It stages the image by digest and
   packages the chart once (job `stage`), and its job `scan`
   calls `.github/workflows/scan.yml` on that staged console image digest and chart archive before any
   release tag, chart push, signature or GitHub release: govulncheck, Trivy with `security/ambit.openvex.json`
   (Grype as a second opinion) on both platforms, Kubescape with `security/kubescape-exceptions.json`,
   and the released chart's images. A failed scan fails the release and stops every job after it: the CLI build, the attestations,
   `publish-oci`, the draft release, `supply-chain-check`, `publish-release`, `cli-channels` and `cli-windows`. The staged
   image is pushed under a `scan-<run>-<attempt>` tag that is not a release; only `publish-oci`, after the scan passes, creates the
   version tag. Before pushing the tag, check that every Critical or High finding of the images or a
   failed Kubescape control has a reviewed statement or exception in `security/` (no
   `under_investigation` statement: it fails a release). An `affected` finding with no upstream fix yet
   needs an owner-approved entry in `security/release-exceptions.json` with the exact repository,
   digest, architecture, tracking issue, reason, approval date and review-by date; the release PR adds
   those entries after approval, and the file stays empty on `main` otherwise. The JSON results,
   `releaseExceptions` and `scan-summary.json` are in the run's `scan-results` artifact for the release
   report. The release
   run on a kind cluster (step 3 above) also runs the Pod Security restricted check
   (`.github/scripts/pod-security.sh`) on the upgraded candidate. Its `pod-security.json` goes into `scan-results` before the
   summary is written, and `scan-summary.py --release` fails the release when the file is missing or a pod and rule
   in it have no reviewed exception. A patch release without a release run has no `pod-security.json`: `scan.yml` (told by `kind`) runs
   `scan-summary.py --release --no-release-proof`, which records Pod Security as "not run" and keeps every other release rule.
4. Approve the `cli-channels` job (Homebrew, npm, Scoop and winget) after the checksum check passes. Before it
   writes any channel, the job proves with `gh attestation verify` that `checksums.txt` was made by this repository's
   release workflow. Only the highest stable tag reaches the channels: a re-run of an older tag's workflow is not
   marked latest and skips `cli-channels` (#108 W2).
   Then the `cli-windows` job checks the Windows channels on a Windows runner: the release zip, `install.ps1`,
   `scoop install ambit/ambit` and `winget validate` of the manifests.
   Record here: "winget PR merged (link)". The release does not wait for Microsoft's review.

5. The `supply-chain-check` job runs after `release-build.yml` has made a **draft** release, and must be green before
   `publish-release` publishes it, and so before `cli-channels` can start. The jobs of `release-build.yml` run in this order:
   `stage`, `scan`, `files` (GoReleaser with `--skip=publish`, the image SBOMs, the quick-start files), `attest` (build
   provenance of all 18 files, and a `<file>.sigstore.json` for each), `publish-oci` (the image tag, both charts, a cosign signature and an
   attestation for the image and for each chart, by digest), and `draft` (the GitHub release as a draft, with all 36 files).
   `supply-chain-check` reads the draft and the registry and fails when:
   - the draft does not hold exactly the 18 files and one `.sigstore.json` for each, or an SBOM is missing or is not SPDX
     (one per CLI archive, listed in `checksums.txt`, and one per image platform), or a file does not match `checksums.txt`;
   - a file has no build provenance from `release-build.yml` on this tag, online (`gh attestation verify --repo ... --signer-workflow
     .../release-build.yml --source-ref refs/tags/<tag>`) or from its `.sigstore.json` (`--bundle`)
     (`.github/scripts/check-release-files.sh`);
   - the image has no SBOM, no provenance, no attestation or no valid cosign signature in the registry
     (`.github/scripts/check-image.sh`), or a chart has no valid cosign signature or attestation
     (`.github/scripts/check-chart.sh`). The image and the charts are checked by the digests that `release-build.yml` pushed, not by
     tag, so a re-run checks the same objects even if a tag has moved; with no digest the job fails.
   By hand, for one file, the image and a chart: the commands in `docs/compliance.md` (Supply chain).
   **Immutable releases.** `publish-release` is the only step that publishes the release, and it is the last change to it
   (`.github/scripts/draft-release.sh publish`); it also marks the release as the latest, for the highest stable tag only.
   A published release cannot get another file, so nothing is uploaded after it. `publish-release` publishes a draft only if its
   files still have the hash of the files that `supply-chain-check` verified. If a job up to `supply-chain-check` fails, the release is
   still a draft. Use "Re-run failed jobs" first: it rebuilds nothing and moves no tag. It is enough when a job failed for a
   reason outside the build (a network error, a runner failure); the one-day artifacts must not have expired. When the draft or a
   build output is wrong, only "Re-run all jobs" helps: it builds everything again, the `draft` job replaces the old draft, and
   **the public version tags of the image and both charts move** to the new digests (both builds are scanned and signed, but someone
   may have pulled the old tag). For a stable tag, prefer a new patch tag over "Re-run all jobs".
   After `publish-release`, re-run only the failed channel jobs; a re-run of the whole workflow fails at its
   first job, because the release is already published.
   Artifact Hub reads the charts from the registry: `publish-oci` pushes `charts/<chart>/artifacthub-repo.yml` to the tag
   `artifacthub.io` of each chart (the file holds only the `repositoryID` line of the verified publisher: no owners, names, e-mail addresses or comments).

6. The `proven-report` job (its steps are skipped for a patch release without a release run, and `publish-release` then publishes a draft that
   has no `ambit-proven-*` file) runs after `supply-chain-check` and before `publish-release` (package AP10). It joins the results of
   every check of the release into one file, `ambit-proven-<version>.json`, with `hack/proven-report.py`, and uploads it
   to the **draft** release together with the raw results (`ambit-proven-<version>-scan-summary.json`, `-proof-summary.json`,
   `-runner.json`, `-runner-restarts.json`, `-runner-rollback.json`, `-stress.json`, `-restarts.json`, `-rollback.json`, `-pod-security.json`, `-attack-results.json`,
   `-versions.json`, `-scorecard.json`, `-best-practices.json`, `-codeql-alerts.json`). Its inputs: the `release-proof` and
   `scan-results` artifacts of this run, `hack/versions.py`, the Scorecard score (api.scorecard.dev), the Best Practices answer
   (bestpractices.dev, looked up by the repository address), the open CodeQL alerts and the files of the draft. Immutable releases
   take no file after publication, so this is the only moment to add it. The `ambit-proven-*` files are not release files: they have no
   `.sigstore.json` and no attestation. `publish-release` publishes the draft only when its 36 release files and its
   `ambit-proven-*` files have the hashes that `supply-chain-check` and `proven-report` computed.
   A check whose input cannot be read is written as "not run" with the reason. **What stops the release:** the job fails, and
   `publish-release` does not run (the draft stays unpublished), when
   - a check failed (Trivy and SLSA follow the launch fallbacks in step 7: a warning, not a failure, in the cases named there);
   - a check did not run and is not on the allow list `hack/proven-allowed-not-run.json`. The list has one entry per check id, each
     with a written reason that the report page shows next to the check (today: `bestpractices`, until the OpenSSF Best Practices
     form is submitted). Remove the entry when the badge exists. An entry for a check that does not exist, or without a reason, is an error;
   - CodeQL has an open alert of Critical, High or Medium severity. Fix it, or dismiss a false positive in GitHub with a reason, before
     you push the tag. Open Low alerts are a warning. The job `codeql-gate` makes the same check for every release, patch releases
     included (`.github/scripts/codeql-gate.py`, which calls the function of the report, and also needs a CodeQL analysis of the commit or of
     `main` from the last 7 days), and `publish-release` waits for it.

   Warnings with a written reason, and the "not covered yet" items, do not stop the release. The report is uploaded to the draft
   before the job fails, and the job summary lists each blocking check with its reason. Read the job summary before you approve
   `cli-channels`. To see the file again before the release is public: the artifact `ambit-proven-report`
   of the run (kept 30 days). Re-run only this job with "Re-run failed jobs"; it replaces the files of the earlier attempt.
7. The site page (not for a patch release without a release run: it has no report to add, and the site goes live from a site tag as
   usual). After the tag and before the site tag (the site goes live one day after the release tag), open a small pull
   request that adds the released report to the site. It needs no network during the site build:

   ```sh
   cd site
   node scripts/proven-fetch.mjs 0.9.0      # your version, without "v"
   git status                               # site/src/data/proven/0.9.0.json and site/src/data/ambit-proven.json
   npm run build && npm run check-proven    # /proven/v0.9.0 and /proven exist, with the title and the h1
   ```

   The script downloads `ambit-proven-<version>.json` from the GitHub release (`gh release download`), checks it, copies it to
   `site/src/data/proven/<version>.json` and, when it is the newest report, writes `site/src/data/ambit-proven.json`: the
   marks of the homepage strip. A mark shows only a result that a check of that release produced. Older reports stay in
   `site/src/data/proven/`, and each keeps its page `/proven/v<version>`. Do not edit a report by hand. If a mark is missing,
   read the check in the report: its reason says why. The owner's launch fallbacks, which keep two checks from stopping the release:
   - Trivy. The numbers are the ones of the release gate: the report reads the scan summary of the release run (`scan-summary.py
     --release`, the same rule as `vex-gate.py`). A hit passes with a statement that is fixed, not affected, or affected with an
     approved, dated entry in `security/release-exceptions.json`. A summary that was not made in release mode makes the check "not
     run". Because `scan.yml` fails the release on any hit without such a statement, a release does not reach this job with one.
     The check passes ("0 that affect Ambit") only when every hit is fixed or not affected. Hits that are accepted through an
     "affected" statement do affect the image: the check is a warning ("46 Critical and High hits in upstream images are accepted
     until <date>, each with a dated exception"), and the page lists them by image and vulnerability with the end date and the
     tracking issue. The strip then shows "Ambit's own image: 0 Critical, 0 High", but only when the images that Ambit builds have no
     hit except fixed or not affected ones; otherwise there is no Trivy mark. The check fails only for a hit without a statement in an
     image that Ambit builds, or when the scan had errors.
   - SLSA. The check warns, and its mark names the kinds that have Build L3 (for example "Build L3: CLI files and image"), when Build L3
     is verified for some file kinds but not all; it fails only when no file kind has verified provenance or the verification itself
     failed.
   The site build checks the homepage strip (`site/scripts/check-proven-pages.mjs`, in `site.yml`). On a site tag (`site-...`)
   `site/src/data/ambit-proven.json` must be exactly the strip of the newest report in `site/src/data/proven/`, or the build fails and
   the placeholder cannot go live. The report is made by the release run and added by this step after the tag, so the build of the
   release tag (`v1.2.3`) has no report of its version yet: the site job then prints a notice, does not deploy, and succeeds. The site
   goes live from the site tag that follows this step's pull request. If the report of that version is in the repository and the strip
   is not its strip, the build of the release tag fails too.
   Set the Best Practices answer once the badge exists: the job finds the project by the repository address.

## npm trusted publishing (#148)

The npm step publishes through trusted publishing (GitHub OIDC). No npm token is stored: the workflow has no fallback,
and the secret `NPM_TOKEN` must not exist in `release-channels`. Trusted publishing is in place since 0.4.0, and `npm view
@craftsman-apps/<package>@<version> _npmUser` showed `GitHub Actions <npm-oidc-no-reply@github.com>` for all seven
packages of 0.5.0, 0.6.0, 0.7.0 and 0.7.1.

1. On npmjs.com, for each of the seven packages (`@craftsman-apps/ambit`, `@craftsman-apps/ambit-darwin-arm64`,
   `@craftsman-apps/ambit-darwin-x64`, `@craftsman-apps/ambit-linux-arm64`, `@craftsman-apps/ambit-linux-x64`,
   `@craftsman-apps/ambit-win32-arm64`, `@craftsman-apps/ambit-win32-x64`): open the package, Settings, Trusted
   Publisher, GitHub Actions. Enter organization `craftsman-apps`, repository `ambit`, workflow filename `release.yml`,
   environment `release-channels`. Save.
2. Release as usual. Then check one package: `npm view @craftsman-apps/ambit@<version> _npmUser` names GitHub Actions.
3. Optionally set each package to "Require two-factor authentication and disallow tokens" (package Settings,
   Publishing access).

A new package (a new platform) cannot use trusted publishing for its first publish; a maintainer publishes it once by hand (`npm publish --access public` with two-factor sign-in), then adds the trusted publisher.

If a job before `publish-release` fails, the release stays a draft and is not the latest (the draft is published, and marked as the
latest, only after every check), so `install.sh` and `install.ps1` keep installing the previous release. Re-run the failed jobs first (step 5 says when that is not enough).
If you published a draft by hand, mark it with `gh release edit <tag> --latest`.

To publish a homepage or docs fix between releases, push a site tag: `git tag site-2026-10-20 <commit>` then
`git push origin site-2026-10-20`. The site tag publishes every page on that commit, so pick a commit whose docs do
not describe unreleased features (for example a branch made from the last `v*` tag with only the fix on it).

## Before the first release with the CLI (v0.2.0)

Do these once, before the tag `v0.2.0` is pushed. `v0.1.0` had no CLI, so none of this has been done for it.

1. Check P1 on a real install with 2 replicas (`gateway.replicas: 2`). The PodDisruptionBudget label comes from agentgateway's controller, so only a real install shows that P1 finds the budget: `ambit check --production` must print `✓ P1`.
2. Open USER ACTIONs (a maintainer does them in GitHub and npm; the release workflow cannot run without them):
   - Create the repository `homebrew-tap` and the secret `HOMEBREW_TAP_TOKEN` that can push to it.
   - Create the Environment `release-channels` with the maintainer as required reviewer.
   - Create the npm organization `craftsman-apps` and owner rights for a maintainer, who publishes any new package by hand once. The release workflow uses trusted publishing only, with no token.
   - Make `cli-unit`, `cli-local` and `cli-partial` required checks of `main`.
3. At the first tag, confirm in the `attest` job log of `release-build.yml` that `attest-build-provenance` attested every file: `gh attestation verify <archive> --repo craftsman-apps/ambit --signer-workflow craftsman-apps/ambit/.github/workflows/release-build.yml` passes for one archive of each system.

## Scoop and winget (spec D2 8.4)

The owner has no Windows machine, so the Windows checks run on GitHub's `windows-latest` runners. Owner actions,
once:

| # | Action | Exact steps |
|---|---|---|
| O1 | Scoop bucket repository | GitHub, new repository `craftsman-apps/scoop-ambit`, public, with a README and an empty `bucket/` folder. |
| O2 | Scoop token | GitHub, Settings, Developer settings, Fine-grained tokens, new token: resource owner `craftsman-apps`, only the repository `scoop-ambit`, permission Contents read and write, expiry 1 year. Save it as the secret `SCOOP_BUCKET_TOKEN` in Settings, Environments, `release-channels`. |
| O4 | winget token | Create a bot GitHub account that the owner controls (two-factor sign-in) and that owns nothing else; fork `microsoft/winget-pkgs` with it. Create a classic token on it with only `public_repo`, expiry 1 year (fine-grained tokens cannot open pull requests in another owner's repository). Save it as `WINGET_TOKEN` in `release-channels`. Never the owner's own account: `public_repo` can write to every public repository the account can write to. |
| O3 | First winget submission | After a stable release is published and O4 is done: Actions, `winget-first`, Run workflow, version `0.5.0`. It runs on `windows-latest`, checks the attestation of `checksums.txt`, writes the manifests (`scripts/winget/manifest.mjs`), runs `winget validate`, and opens the pull request with `wingetcreate submit`. Microsoft reviews it; expect days. |
| O5 | Windows check | Each release: the `cli-windows` job of the release workflow (it replaces the hand test). Read its log. |

Until these actions are done, the release skips the channel with a notice and does not fail (the test
`.github/scripts/release-skip_test.sh` runs these paths in CI). The notices in the release log:

| Missing | Job, step | Notice |
|---|---|---|
| O1 or O2 | `cli-channels`, Scoop bucket | `SCOOP_BUCKET_TOKEN is not set: Scoop skipped (owner actions O1, O2)` |
| O1 or O2 | `cli-windows`, scoop install | `craftsman-apps/scoop-ambit has no bucket/ambit.json of version <version> (found: none): scoop install skipped (owner actions O1, O2)` |
| O4 | `cli-channels`, winget pull request | `WINGET_TOKEN is not set: winget skipped (owner action O4)` |
| O3 | `cli-channels`, winget pull request | `CraftsmanApps.Ambit is not in microsoft/winget-pkgs yet: run the winget-first workflow (owner action O3)` |

After Microsoft merges the first pull request (O3), later releases open their winget pull request with Komac from
the `cli-channels` job, without a code change.
