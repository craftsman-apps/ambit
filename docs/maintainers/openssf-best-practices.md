# OpenSSF Best Practices badge and OSPS Baseline: the answers

This page holds the answers for two self-assessments of the Ambit repository, each with its evidence:

- the **OpenSSF Best Practices badge, "passing" level** (67 criteria, <https://www.bestpractices.dev/en/criteria/0>), and
- the **OSPS Baseline, level 1** (25 controls, <https://baseline.openssf.org>, version v2026.08.28).

The owner signs in at <https://www.bestpractices.dev> with GitHub, adds the project, and checks the answers. bestpractices.dev reads the
file `.bestpractices.json` at the top of this repository and proposes the answers and justifications of the passing level from it
(click "Save (and continue)" with the robot symbol to read the file again). The two criteria that a person must attest, `know_secure_design` and
`know_common_errors`, are not in the file. Keep the file and the tables below the same; change both in one pull request.

Last checked: 2026-12-21, on `main` after the 0.9.0 release.

## Summary

| | Met | Unmet | N/A |
|---|---|---|---|
| Best Practices, passing (67) | 59 | 5 | 3 |
| OSPS Baseline, level 1 (25) | 22 | 1 | 2 |

The badge "passing" needs every MUST criterion (and most SHOULD criteria) Met or N/A. Four of the five Unmet criteria of
the passing level are SHOULD or SUGGESTED; `crypto_password_storage` is a MUST and stops the badge until it is fixed or the owner accepts the argument in its row. Baseline level 1 has one Unmet control, which only the owner can close.

### What is not Met, who closes it

| Item | Why | Who closes it |
|---|---|---|
| `crypto_password_storage` (MUST) | The console keeps the generated bootstrap admin password in plain text in the Secret `ambit-initial-admin` (Dex holds only a bcrypt hash) | Keep only a hash in the Secret and show the password once to the installer (a security change), or the owner accepts the argument in the row |
| `crypto_call` (SHOULD) | The console front end has its own SHA-256 code for plain HTTP pages (web/src/lib/sha256.ts) | Optional, a later maintainer change |
| `warnings_strict` (SUGGESTED) | Only `go vet` runs; no staticcheck or golangci-lint | Optional, a later maintainer change |
| `dynamic_analysis` (SUGGESTED) | The 7 fuzz tests run only with their seed inputs; no fuzzing run before a release | Optional: add `go test -fuzz` for a few minutes per target to the release checklist (maintainer) |
| `dynamic_analysis_enable_assertions` (SUGGESTED) | No `go test -race` in CI | Optional, a later maintainer change |
| `OSPS-AC-01.01` | The organisation does not require two-factor authentication | **Owner action**: organisation settings, require two-factor authentication |

### Owner actions (repository and organisation settings: nothing here is done by a pull request)

1. Sign in at bestpractices.dev, add the project, check the proposed answers, answer the two attested criteria, and send the project number to the maintainers (the number goes into the README badge).
2. Organisation settings: require two-factor authentication for all members (`OSPS-AC-01.01`).
3. Branch protection on `main` (Scorecard Branch-Protection check): the rules already apply to administrators and the ruleset `main: merge queue` has no bypass actors. Requiring a reviewer needs a second person.
4. Immutable releases and Dependabot security updates are on (Scorecard Signed-Releases reads the first).

### Scorecard checks that stay low with one maintainer

Code-Review (no second reviewer), Contributors (one organisation), and, until the last five releases are immutable, Signed-Releases. Maintained is 0 until
the repository is 90 days old (2026-12-22).

## Best Practices, passing level

Levels: MUST, SHOULD, SUGGESTED as on the criteria page, in the order of the form. Evidence links are files on `main`, workflows, pull requests or
GitHub pages of the repository <https://github.com/craftsman-apps/ambit>. The same answers are in the file `.bestpractices.json` at the top of the repository,
which bestpractices.dev reads to propose answers (except `know_secure_design` and `know_common_errors`, which a person answers).

### Basics

| Criterion | Level | Answer | Why | Evidence |
|---|---|---|---|---|
| `description_good` | MUST | **Met** | The README opens with one sentence on what Ambit does, and the site says the same. | [README.md](https://github.com/craftsman-apps/ambit/blob/main/README.md), [ambitproject.dev](https://ambitproject.dev/docs/) |
| `interact` | MUST | **Met** | The README and the site say how to install, how to ask and report, and how to contribute. | [README.md](https://github.com/craftsman-apps/ambit/blob/main/README.md), [CONTRIBUTING.md](https://github.com/craftsman-apps/ambit/blob/main/CONTRIBUTING.md) |
| `contribution` | MUST | **Met** | CONTRIBUTING.md explains the process: branch, tests, draft pull request, merge. | [CONTRIBUTING.md](https://github.com/craftsman-apps/ambit/blob/main/CONTRIBUTING.md) |
| `contribution_requirements` | SHOULD | **Met** | CONTRIBUTING.md lists what a change needs before it is accepted (vet, tests, generated files, changelog). | [CONTRIBUTING.md](https://github.com/craftsman-apps/ambit/blob/main/CONTRIBUTING.md) (Pull requests) |
| `floss_license` | MUST | **Met** | Ambit is released under the Apache License 2.0. | [LICENSE](https://github.com/craftsman-apps/ambit/blob/main/LICENSE) |
| `floss_license_osi` | SUGGESTED | **Met** | Apache-2.0 is approved by the OSI. | [LICENSE](https://github.com/craftsman-apps/ambit/blob/main/LICENSE) |
| `license_location` | MUST | **Met** | The licence is the file LICENSE at the top of the repository. | [LICENSE](https://github.com/craftsman-apps/ambit/blob/main/LICENSE) |
| `documentation_basics` | MUST | **Met** | The docs cover install, quick start, concepts, the console and the CLI. | [docs](https://github.com/craftsman-apps/ambit/tree/main/docs), [ambitproject.dev](https://ambitproject.dev/docs/) |
| `documentation_interface` | MUST | **Met** | The CLI reference and the concepts page describe the commands, flags, objects (CRDs) and settings. | [docs/cli.md](https://github.com/craftsman-apps/ambit/blob/main/docs/cli.md), [docs/concepts.md](https://github.com/craftsman-apps/ambit/blob/main/docs/concepts.md) |
| `sites_https` | MUST | **Met** | The website, the repository and the download addresses (GitHub releases, ghcr.io) use HTTPS. | https://ambitproject.dev, https://github.com/craftsman-apps/ambit |
| `discussion` | MUST | **Met** | Issues and pull requests on GitHub are public, searchable and have a URL; no software needs to be installed to take part. | [GitHub Issues](https://github.com/craftsman-apps/ambit/issues) |
| `english` | SHOULD | **Met** | All documentation and issues are in English. | [README.md](https://github.com/craftsman-apps/ambit/blob/main/README.md) |
| `maintained` | MUST | **Met** | The repository is not archived and not marked as deprecated. There were commits in 14 of the last 14 weeks, and the newest release (v0.9.0) is from 2026-12-20. | https://github.com/craftsman-apps/ambit/commits/main, https://github.com/craftsman-apps/ambit/releases |

### Change Control

| Criterion | Level | Answer | Why | Evidence |
|---|---|---|---|---|
| `repo_public` | MUST | **Met** | The repository is public on GitHub. | https://github.com/craftsman-apps/ambit |
| `repo_track` | MUST | **Met** | Git records each change, who made it and when. | https://github.com/craftsman-apps/ambit/commits/main |
| `repo_interim` | MUST | **Met** | Work happens on branches and pull requests in public before it reaches main, not only at release. | https://github.com/craftsman-apps/ambit/pulls?q=is%3Apr |
| `repo_distributed` | SUGGESTED | **Met** | The project uses Git. | https://github.com/craftsman-apps/ambit |
| `version_unique` | MUST | **Met** | Every release has its own version tag. | https://github.com/craftsman-apps/ambit/tags |
| `version_semver` | SUGGESTED | **Met** | Releases use Semantic Versioning (v0.9.0). | https://github.com/craftsman-apps/ambit/releases |
| `version_tags` | SUGGESTED | **Met** | Every release is a Git tag (v0.9.0, v0.8.3, v0.8.2, and so on). | https://github.com/craftsman-apps/ambit/tags |
| `release_notes` | MUST | **Met** | CHANGELOG.md has a human-readable section for each release (0.9.0 is the newest), and each GitHub release page links the changelog and lists the merged pull requests. | [CHANGELOG.md](https://github.com/craftsman-apps/ambit/blob/main/CHANGELOG.md), https://github.com/craftsman-apps/ambit/releases/tag/v0.9.0 |
| `release_notes_vulns` | MUST | **Met** | Fixed vulnerabilities are published as GitHub security advisories, each with its patched version (22 published). Release notes say when a release has security fixes. No vulnerability had a CVE or an advisory ID when its release was created: advisories are published after the release. | https://github.com/craftsman-apps/ambit/security/advisories, [SECURITY.md](https://github.com/craftsman-apps/ambit/blob/main/SECURITY.md) (Published advisories), [CHANGELOG.md](https://github.com/craftsman-apps/ambit/blob/main/CHANGELOG.md) |

### Reporting

| Criterion | Level | Answer | Why | Evidence |
|---|---|---|---|---|
| `report_process` | MUST | **Met** | CONTRIBUTING.md tells users to open an issue with the version, what they did and what they expected. | [CONTRIBUTING.md](https://github.com/craftsman-apps/ambit/blob/main/CONTRIBUTING.md) (Questions and reports) |
| `report_tracker` | SHOULD | **Met** | The project uses GitHub Issues. | [GitHub Issues](https://github.com/craftsman-apps/ambit/issues) |
| `report_responses` | MUST | **Met** | Every issue of the project (over 500) was opened by the maintainer or by an automation (github-actions); no outside person has reported a bug, so none is unanswered. | [GitHub Issues](https://github.com/craftsman-apps/ambit/issues) |
| `enhancement_responses` | SHOULD | **Met** | No outside person has asked for an enhancement; every issue was opened by the maintainer or an automation. | [GitHub Issues](https://github.com/craftsman-apps/ambit/issues) |
| `report_archive` | MUST | **Met** | GitHub Issues is a public archive of reports and the replies. | [GitHub Issues](https://github.com/craftsman-apps/ambit/issues) |
| `vulnerability_report_process` | MUST | **Met** | SECURITY.md publishes how to report a vulnerability. | [SECURITY.md](https://github.com/craftsman-apps/ambit/blob/main/SECURITY.md) |
| `vulnerability_report_private` | MUST | **Met** | Private vulnerability reporting is on for the repository, and SECURITY.md says to use it. | [SECURITY.md](https://github.com/craftsman-apps/ambit/blob/main/SECURITY.md), https://github.com/craftsman-apps/ambit/security/advisories/new |
| `vulnerability_report_response` | MUST | **N/A** | No vulnerability report from an outside person arrived in the last 6 months. SECURITY.md promises an answer in 3 working days. | [SECURITY.md](https://github.com/craftsman-apps/ambit/blob/main/SECURITY.md) |

### Quality

| Criterion | Level | Answer | Why | Evidence |
|---|---|---|---|---|
| `build` | MUST | **Met** | `make web` and `go build ./...` build the software; `make image` builds the image; the steps are in CONTRIBUTING.md. | [Makefile](https://github.com/craftsman-apps/ambit/blob/main/Makefile), [CONTRIBUTING.md](https://github.com/craftsman-apps/ambit/blob/main/CONTRIBUTING.md) (Build from source) |
| `build_common_tools` | SUGGESTED | **Met** | The build uses Go, make, npm, Docker and Helm. | [Makefile](https://github.com/craftsman-apps/ambit/blob/main/Makefile) |
| `build_floss_tools` | SHOULD | **Met** | Every build tool is open source (Go, make, Node.js, Docker Engine, Helm, kind). | [CONTRIBUTING.md](https://github.com/craftsman-apps/ambit/blob/main/CONTRIBUTING.md) (Requirements) |
| `test` | MUST | **Met** | Go unit and envtest tests, web tests, and end-to-end step scripts run in CI and in the open repository. | [.github/workflows/ci.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/ci.yml), [test](https://github.com/craftsman-apps/ambit/tree/main/test) |
| `test_invocation` | SHOULD | **Met** | `go test ./...` and `make test-go` run the Go tests; `npm test` runs the web tests. | [CONTRIBUTING.md](https://github.com/craftsman-apps/ambit/blob/main/CONTRIBUTING.md) (Run the tests) |
| `test_most` | SUGGESTED | **Met** | The suites cover the Go packages, the console and the whole install on kind. No coverage percentage is published. | [.github/workflows/ci.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/ci.yml) |
| `test_continuous_integration` | SUGGESTED | **Met** | The ci workflow runs build, tests and end-to-end steps on pull requests and in the merge queue (a path filter skips the jobs that a change cannot affect, for example a change to documents only). | [.github/workflows/ci.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/ci.yml) |
| `test_policy` | MUST | **Met** | CONTRIBUTING.md says to add tests with the change, not later. | [CONTRIBUTING.md](https://github.com/craftsman-apps/ambit/blob/main/CONTRIBUTING.md) (Pull requests) |
| `tests_are_added` | MUST | **Met** | Recent pull requests add tests with the change. | [#952](https://github.com/craftsman-apps/ambit/pull/952) (6 test files), [#937](https://github.com/craftsman-apps/ambit/pull/937) (5 test files) |
| `tests_documented_added` | SUGGESTED | **Met** | The policy to add tests is written in CONTRIBUTING.md. | [CONTRIBUTING.md](https://github.com/craftsman-apps/ambit/blob/main/CONTRIBUTING.md) (Pull requests) |
| `warnings` | MUST | **Met** | `go vet ./...` runs in CI together with the Go compiler's checks, and the front end is type-checked in the build. | [.github/workflows/ci.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/ci.yml) |
| `warnings_fixed` | MUST | **Met** | CI fails on a vet finding or a type error, so none stays. | [.github/workflows/ci.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/ci.yml) |
| `warnings_strict` | SUGGESTED | **Unmet** | Only `go vet` runs; there is no staticcheck or golangci-lint. SUGGESTED: not needed for passing. | Optional: add golangci-lint to CI later (maintainer) |

### Security

| Criterion | Level | Answer | Why | Evidence |
|---|---|---|---|---|
| `know_secure_design` | MUST | **Met** | The maintainer attests to knowing secure design (least privilege, input validation, fail closed); the owner answers this on the form. The security reviews of changes are written in the docs. | [docs/oauth.md](https://github.com/craftsman-apps/ambit/blob/main/docs/oauth.md), [docs/compliance.md](https://github.com/craftsman-apps/ambit/blob/main/docs/compliance.md) |
| `know_common_errors` | MUST | **Met** | The maintainer attests to knowing the common errors of this kind of software; the owner answers this on the form. The project has published 22 advisories since 2026-12-07, each with a patched version. | https://github.com/craftsman-apps/ambit/security/advisories |
| `crypto_published` | MUST | **Met** | Ambit uses TLS, AES-GCM, SHA-256 and bcrypt from the Go standard library and golang.org/x/crypto: published and reviewed protocols and algorithms. | [internal/oauth](https://github.com/craftsman-apps/ambit/tree/main/internal/oauth), [internal/console/tlsconfig.go](https://github.com/craftsman-apps/ambit/blob/main/internal/console/tlsconfig.go) |
| `crypto_call` | SHOULD | **Unmet** | All server-side cryptography calls the Go standard library or golang.org/x/crypto (bcrypt). One exception: the console front end has its own SHA-256 code, used only when the page is served over plain HTTP, where the browser has no crypto.subtle. SHOULD criterion: not needed for passing. | [web/src/lib/sha256.ts](https://github.com/craftsman-apps/ambit/blob/main/web/src/lib/sha256.ts), [internal/oauth/seal.go](https://github.com/craftsman-apps/ambit/blob/main/internal/oauth/seal.go) |
| `crypto_floss` | MUST | **Met** | All crypto comes from the open source Go standard library and golang.org/x/crypto. | [go.mod](https://github.com/craftsman-apps/ambit/blob/main/go.mod) |
| `crypto_keylength` | MUST | **Met** | TLS 1.2 or newer with Go's default suites (ECDSA P-256 and RSA 2048 or more); sealed data uses AES-256-GCM. | [internal/console/tlsconfig.go](https://github.com/craftsman-apps/ambit/blob/main/internal/console/tlsconfig.go), [internal/capture/mtls.go](https://github.com/craftsman-apps/ambit/blob/main/internal/capture/mtls.go) |
| `crypto_working` | MUST | **Met** | No broken algorithm (MD5, SHA-1, DES, RC4) is used in the code. | [internal](https://github.com/craftsman-apps/ambit/tree/main/internal) |
| `crypto_weaknesses` | SHOULD | **Met** | No algorithm with known serious weaknesses is used by default. | [internal](https://github.com/craftsman-apps/ambit/tree/main/internal) |
| `crypto_pfs` | SHOULD | **Met** | TLS 1.3 and ECDHE suites (forward secrecy) are the Go defaults and are not disabled. | [internal/console/tlsconfig.go](https://github.com/craftsman-apps/ambit/blob/main/internal/console/tlsconfig.go) |
| `crypto_password_storage` | MUST | **Unmet** | Dex stores only a bcrypt hash of the bootstrap admin password (iterated, salted). But the console also keeps the generated one-time password in plain text in the Kubernetes Secret `ambit-initial-admin` (the installer reads it, and the console compares a typed password with it for the fresh-sign-in step); the Secret is deleted when the bootstrap admin is turned off. A strict reading of this MUST criterion is Unmet. The owner decides before the form: fix first, or accept the argument that this is a one-time install credential that is deleted when the bootstrap admin is turned off. | [internal/console/bootstrap.go](https://github.com/craftsman-apps/ambit/blob/main/internal/console/bootstrap.go) (the Secret is created at line 172; the hash goes to Dex) |
| `crypto_random` | MUST | **Met** | Keys, states and tokens come from `crypto/rand`; `math/rand` is used only for retry jitter. | [internal/console/auth.go](https://github.com/craftsman-apps/ambit/blob/main/internal/console/auth.go) |
| `delivery_mitm` | MUST | **Met** | Releases are delivered over HTTPS (GitHub releases, ghcr.io, npm). Each release has checksums.txt and build attestations; releases since v0.9.0-rc.4 are also immutable and carry Sigstore bundles. | [docs/install.md](https://github.com/craftsman-apps/ambit/blob/main/docs/install.md) (Verify a download), [.github/workflows/release.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/release.yml) |
| `delivery_unsigned` | MUST | **Met** | checksums.txt is fetched over HTTPS from the release, and its authenticity is proven with the release attestation, not with a hash fetched over http. | [docs/install.md](https://github.com/craftsman-apps/ambit/blob/main/docs/install.md) (Verify a download) |
| `vulnerabilities_fixed_60_days` | MUST | **Met** | Every published advisory names a patched release (0.7.0 to 0.8.3); none is open or in draft. GitHub reports no open Dependabot alert, and CI runs govulncheck and Trivy gates on every release. | https://github.com/craftsman-apps/ambit/security/advisories, https://github.com/craftsman-apps/ambit/security/dependabot |
| `vulnerabilities_critical_fixed` | SHOULD | **Met** | The critical advisory (GHSA-gxp4-cchx-qcpx) was fixed in 0.8.0; the high ones in 0.8.0, 0.8.2 and 0.8.3. | [CHANGELOG.md](https://github.com/craftsman-apps/ambit/blob/main/CHANGELOG.md) |
| `no_leaked_credentials` | MUST | **Met** | Secret scanning and push protection are on for the repository; no secret-scanning alert is open (the one earlier alert was a test fixture and is closed). | https://github.com/craftsman-apps/ambit/security/secret-scanning |

### Analysis

| Criterion | Level | Answer | Why | Evidence |
|---|---|---|---|---|
| `static_analysis` | MUST | **Met** | GitHub CodeQL analyses Go and TypeScript. | [.github/workflows/codeql.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/codeql.yml) |
| `static_analysis_common_vulnerabilities` | SUGGESTED | **Met** | CodeQL looks for common vulnerabilities (injection, cookie flags, integer conversion, logging of secrets). | [.github/workflows/codeql.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/codeql.yml) |
| `static_analysis_fixed` | MUST | **Met** | No CodeQL alert is open. The three alerts of December were fixed by pull request #1000 (released in 0.9.0). | https://github.com/craftsman-apps/ambit/security/code-scanning?query=is%3Aopen+tool%3ACodeQL, https://github.com/craftsman-apps/ambit/issues/936 |
| `static_analysis_often` | SUGGESTED | **Met** | CodeQL runs on every pull request, every push to main and every week. | [.github/workflows/codeql.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/codeql.yml) |
| `dynamic_analysis` | SUGGESTED | **Unmet** | The 7 Go fuzz tests run only with their seed inputs in `go test`; no fuzzing run or web scanner is applied before a release. SUGGESTED: not needed for passing. | Optional: run `go test -fuzz` for a few minutes per target in the release checklist (maintainer) |
| `dynamic_analysis_unsafe` | SUGGESTED | **N/A** | Ambit is written in Go and TypeScript, which are memory safe. | [go.mod](https://github.com/craftsman-apps/ambit/blob/main/go.mod) |
| `dynamic_analysis_enable_assertions` | SUGGESTED | **Unmet** | No test configuration turns on extra run-time checks: CI does not run `go test -race`. SUGGESTED: not needed for passing. | Optional: add `-race` to one CI job (maintainer) |
| `dynamic_analysis_fixed` | MUST | **N/A** | No exploitable finding from dynamic analysis is open (none was reported). | - |

## OSPS Baseline, level 1

Controls of OSPS Baseline v2026.08.28 that apply at maturity level 1.

| Control | Topic | Answer | Why | Evidence |
|---|---|---|---|---|
| `OSPS-AC-01.01` | Use MFA for Sensitive Actions | **Unmet** | The organisation does not require two-factor authentication yet (`two_factor_requirement_enabled` is false), and an account's own setting cannot be read from outside. | Owner action: organisation settings, Authentication security, require two-factor authentication. Then Met. |
| `OSPS-AC-02.01` | Restrict Collaborator Permissions | **Met** | The organisation's base permission is read, so a new collaborator starts with the lowest access; write and admin are given by hand. | https://github.com/orgs/craftsman-apps/people (base permission: read) |
| `OSPS-AC-03.01` | Protect the Primary Branch from Accidental Modification | **Met** | The ruleset `main: merge queue` has no bypass actor, so nobody, an admin included, can commit to `main` directly; changes come through a pull request and the queue. | https://github.com/craftsman-apps/ambit/rules, [docs/maintainers/merging.md](https://github.com/craftsman-apps/ambit/blob/main/docs/maintainers/merging.md) |
| `OSPS-AC-03.02` | Protect the Primary Branch from Accidental Modification | **Met** | Branch protection on `main` does not allow deletion. | https://github.com/craftsman-apps/ambit/settings/branches |
| `OSPS-BR-01.01` | Prevent Untrusted Input When Building & Releasing | **Met** | No workflow uses a branch name, an issue title or another text of an outside person in a `run:` script; the few values used are numbers, commit hashes and tag names, and inputs go through `env`. There is no `pull_request_target` trigger. | [.github/workflows/ci.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/ci.yml), [.github/workflows/release.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/release.yml), [.github/workflows/site.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/site.yml) |
| `OSPS-BR-01.02` | Prevent Untrusted Input When Building & Releasing | **N/A** | The control is retired in the baseline version v2026.08.28 (it was replaced by BR-01.01 and BR-01.03). | https://github.com/ossf/security-baseline/pull/443 |
| `OSPS-BR-01.03` | Prevent Untrusted Input When Building & Releasing | **Met** | A pull request from a fork gets no secrets and a read-only token; the deploy job of the site runs only for pull requests from this repository. | [.github/workflows/site.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/site.yml), [.github/workflows/ci.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/ci.yml) |
| `OSPS-BR-03.01` | Use Encrypted Channels for Development & Release Activity | **Met** | The official addresses (the website, the repository, the container registry) use HTTPS. | https://ambitproject.dev, https://github.com/craftsman-apps/ambit |
| `OSPS-BR-03.02` | Use Encrypted Channels for Development & Release Activity | **Met** | Releases are published on GitHub, ghcr.io and npm over HTTPS, with checksums.txt and build attestations to verify a download. | [docs/install.md](https://github.com/craftsman-apps/ambit/blob/main/docs/install.md) (Verify a download), [.github/workflows/release.yml](https://github.com/craftsman-apps/ambit/blob/main/.github/workflows/release.yml) |
| `OSPS-BR-07.01` | Secure Secrets and Credentials | **Met** | Secret scanning and push protection are on (since 2026-12-15). | https://github.com/craftsman-apps/ambit/security/secret-scanning |
| `OSPS-DO-01.01` | Publish User Guides for Basic Functionality | **Met** | The docs have a quick start, an install guide, and guides for each main function. | [docs/quick-start.md](https://github.com/craftsman-apps/ambit/blob/main/docs/quick-start.md), [docs/install.md](https://github.com/craftsman-apps/ambit/blob/main/docs/install.md), https://ambitproject.dev/docs/ |
| `OSPS-DO-02.01` | Provide Mechanisms for Reporting Defects | **Met** | CONTRIBUTING.md says how to report a defect (open an issue with the version, what you did and what you expected). | [CONTRIBUTING.md](https://github.com/craftsman-apps/ambit/blob/main/CONTRIBUTING.md) (Questions and reports) |
| `OSPS-GV-02.01` | Provide Public Discussion Mechanisms | **Met** | Issues and pull requests on GitHub are public. | https://github.com/craftsman-apps/ambit/issues |
| `OSPS-GV-03.01` | Publish Contribution Guide | **Met** | CONTRIBUTING.md explains how to contribute. | [CONTRIBUTING.md](https://github.com/craftsman-apps/ambit/blob/main/CONTRIBUTING.md) |
| `OSPS-LE-02.01` | Ensure Project Licenses are Fully Open Source | **Met** | Apache-2.0 meets the OSI Open Source Definition. | [LICENSE](https://github.com/craftsman-apps/ambit/blob/main/LICENSE) |
| `OSPS-LE-02.02` | Ensure Project Licenses are Fully Open Source | **Met** | The released assets (CLI archives, console image, charts) are Apache-2.0. | [LICENSE](https://github.com/craftsman-apps/ambit/blob/main/LICENSE), [NOTICE](https://github.com/craftsman-apps/ambit/blob/main/NOTICE) |
| `OSPS-LE-03.01` | Maintain and Release Licenses in a Well Known Location | **Met** | The licence is the file LICENSE at the top of the repository. | [LICENSE](https://github.com/craftsman-apps/ambit/blob/main/LICENSE) |
| `OSPS-LE-03.02` | Maintain and Release Licenses in a Well Known Location | **Met** | Every CLI archive has LICENSE and NOTICE, and the source archive of a release holds them. The Helm chart package and the image do not carry the file yet (the source archive does, so the control is met). | [.goreleaser.yaml](https://github.com/craftsman-apps/ambit/blob/main/.goreleaser.yaml), https://github.com/craftsman-apps/ambit/releases/latest. Package AP2 may add LICENSE to the chart package. |
| `OSPS-QA-01.01` | Publish Source Code and Change History | **Met** | The repository is public at a fixed address. | https://github.com/craftsman-apps/ambit |
| `OSPS-QA-01.02` | Publish Source Code and Change History | **Met** | Git history shows every change, its author and its date. | https://github.com/craftsman-apps/ambit/commits/main |
| `OSPS-QA-02.01` | Publish Software Dependencies | **Met** | go.mod and go.sum, web/package-lock.json and site/package-lock.json list the direct dependencies. | [go.mod](https://github.com/craftsman-apps/ambit/blob/main/go.mod), [web/package-lock.json](https://github.com/craftsman-apps/ambit/blob/main/web/package-lock.json), [site/package-lock.json](https://github.com/craftsman-apps/ambit/blob/main/site/package-lock.json) |
| `OSPS-QA-04.01` | Enforce Security Requirements on All Codebases | **N/A** | Ambit is one repository; web/ and site/ are folders of it, covered by the same checks. | https://github.com/craftsman-apps/ambit |
| `OSPS-QA-05.01` | Prevent Executables in the Codebase | **Met** | The repository has no built executable or library; the files that are not text are images. | https://github.com/craftsman-apps/ambit (the Scorecard check Binary-Artifacts finds none) |
| `OSPS-QA-05.02` | Prevent Executables in the Codebase | **Met** | The binary files are images in docs/ and site/, which a person can look at and review, and one test file, a zip of an audit export (internal/console/testdata/audit-export-golden.zip) that holds text files and no program. | https://github.com/craftsman-apps/ambit/tree/main/docs/assets |
| `OSPS-VM-02.01` | Publish Contacts and Process for Reporting Vulnerabilities. | **Met** | SECURITY.md gives the contact: GitHub's private vulnerability reporting, with a link. | [SECURITY.md](https://github.com/craftsman-apps/ambit/blob/main/SECURITY.md) |

## Method and limits

- The answers come from the files named as evidence and from the repository settings read on 2026-12-16 for the Baseline rows and on 2026-12-21 for the Best Practices rows (branch rules, organisation settings, secret scanning, security advisories). Settings can change: read them again before you submit.
- `know_secure_design` and `know_common_errors` are self-certified by a maintainer. The owner answers them on the form.
- Scorecard publishes its own result from `.github/workflows/scorecard.yml`; see [Compliance and audits](../compliance.md#openssf-scorecard). This page does not repeat a score.
