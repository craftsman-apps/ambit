# Security scan files

This directory holds the reviewed files that explain scanner findings. Every statement and every
exception here is a public security claim: a change is reviewed before it is merged. The scans
run on every change and every release (`.github/workflows/scan.yml` and the `build` job of
`.github/workflows/ci.yml`); `docs/compliance.md` describes the tools and where the results are.

## The files

| File | Used by | What it is |
|---|---|---|
| `ambit.openvex.json` | Trivy (`.github/scripts/vex-gate.py`) | An [OpenVEX](https://github.com/openvex/spec) document with one statement per image digest and platform and Critical or High vulnerability ID that Trivy reports. The product is the image (`pkg:oci/...`) by digest and architecture. |
| `release-exceptions.json` | Trivy release gate (`.github/scripts/vex-gate.py`) | Owner-approved exceptions for an `affected` finding with no upstream fix yet (empty until a release PR adds approved entries). |
| `kubescape-exceptions.json` | Kubescape (`.github/scripts/kubescape-gate.py`) | [Kubescape exceptions](https://github.com/kubescape/kubescape/blob/master/examples/exceptions/README.md) in the `postureExceptionPolicy` format: each entry names the resource (`kind`, `name`, `namespace`), one specific control (`controlID`), the RBAC `binding`/`role` or the flagged `paths` where the control needs them, the action `disable` and a one-line `reason`. |
| `pod-security-exceptions.json` | Pod Security restricted (`.github/scripts/pod-security-gate.py`) | Pods that the Kubernetes Pod Security `restricted` profile warns about, with the rule and a one-line reason. The list is currently empty: the chart's own workloads pass `restricted`. |
| `testdata/` | Gate tests in `.github/scripts/*_test.sh` | Recorded JSON used to test the gate logic without network or cluster. |

## OpenVEX statements

`security/ambit.openvex.json` has one statement for each Critical or High finding in each image
and platform (`linux/amd64` and `linux/arm64` when the image has both manifests). A statement's
`products` item is the image PURL with the exact sha256 digest, the exact `repository_url`
qualifier and the `arch` qualifier, for example
`pkg:oci/console@sha256:<digest>?repository_url=ghcr.io/...&arch=amd64`; the statement covers
every package of that vulnerability in that image and platform. The gate requires every accepted
statement product to be an OCI PURL with an exact digest and `repository_url`; a package-only
product, a product without the digest or repository, a different digest, or a different `arch`
qualifier does not cover the finding. A statement without `arch` covers both platforms of its
digest. A statement is removed when the image moves to a version that fixes the finding (and the
digest changes, so the old statement no longer matches).

Statements are ordered by timestamp: a statement's `timestamp`, or the document timestamp when
the statement has none. The newest matching statement wins regardless of its position in the
array; two matching statements with the same effective timestamp that disagree are a conflict
and fail the gate.

The status values and what the gate does with them:

| Status | Meaning | Pull request, push and queue | Release (`workflow_call` with `release: true`, or a `v*` tag) |
|---|---|---|---|
| no statement | A Critical or High finding Trivy reports has not been reviewed | fails | fails |
| `not_affected` | Reviewed: the finding does not affect what Ambit runs. The statement needs one of the five OpenVEX v0.2.0 justifications (`component_not_present`, `vulnerable_code_not_present`, `vulnerable_code_not_in_execute_path`, `vulnerable_code_cannot_be_controlled_by_adversary`, `inline_mitigations_already_exist`) and a non-empty `impact_statement`. | passes | passes |
| `fixed` | Reviewed: this image contains a fix that the scanner's version check does not see (for example a distribution backport); the statement names it in `impact_statement`. | passes | passes |
| `under_investigation` | The finding is being reviewed; the claim is not decided yet. | passes with a warning | fails |
| `affected` | Reviewed: Ambit is affected; `action_statement` names the tracking issue by its full URL `https://github.com/craftsman-apps/ambit/issues/<n>` (the `#<n>` form does not count). | passes with a warning when `action_statement` names that URL; fails without it | passes only when a matching in-date entry in `security/release-exceptions.json` covers the exact vulnerability and product; otherwise fails |

`under_investigation` passes a pull request so a new finding does not block work before its
statement is reviewed, and fails a release so an unexplained finding is never shipped. An
`affected` finding whose upstream fix is tracked in an issue does not block unrelated chart pull
requests. Without an approved release exception it always fails a release, so no release ships
with a known affected Critical or High finding.

**Release exceptions (`security/release-exceptions.json`).** A release may ship an `affected`
finding only when the owner approved an exception for it in the release PR. The file is a JSON
array, empty on `main` until a release PR adds entries; each entry has:

```json
{
  "vulnerability": "CVE-2026-0001",
  "product": {
    "repository": "ghcr.io/craftsman-apps/ambit-console",
    "digest": "sha256:<64 hex>",
    "arch": "amd64"
  },
  "issue": "https://github.com/craftsman-apps/ambit/issues/<n>",
  "reason": "One sentence why the exception is accepted.",
  "approved": "2026-12-16",
  "review_by": "2027-03-16"
}
```

The entry must match the statement's vulnerability ID and exact product (repository, sha256
digest, architecture) and its `review_by` date must not have passed. `product.repository` is
normalized like the VEX `repository_url` (so `oryd/hydra` and `index.docker.io/oryd/hydra` name
the same Docker Hub image; the `images.txt` form `oryd/hydra` is preferred). An entry that is expired,
has another digest or architecture, or has no matching affected statement does not pass the
finding; an entry that matches no statement is reported as a stale warning. Pull request mode
does not use this file. `scan-summary.json` lists every exception used in `releaseExceptions`
(vulnerability, product, issue, reason and review-by date) so the release report shows it.

**Never edit a statement's status to `not_affected` without the security review.** The process is:
write `under_investigation` statements for the new findings, send the reviewer what Ambit runs from
each image and the finding list, and apply the reviewer's statements exactly. Only the reviewer
changes a statement to `not_affected` with its justification and impact statement, or to `affected`
with an `action_statement` that names the issue that tracks the update.

Trivy is run with `--vex security/ambit.openvex.json --show-suppressed`; the report keeps the
filtered findings in `ExperimentalModifiedFindings` and the remaining findings in
`Vulnerabilities`. The gate checks both (every Critical or High finding in the image) against the
VEX file itself. Trivy and Grype scan each image on `linux/amd64` and `linux/arm64` (the two
platforms the release publishes), using the verified child manifest digest for that platform; the
report's child digest is mapped through `targets.txt` to the parent image index digest and
architecture, which is what the VEX product and platform must match. Plain `tag@sha256` references
and every chart image are pinned by digest; the chart-images scanner refuses a tag-only chart
image in release mode.

## Kubescape exceptions

Kubescape is run on the rendered chart with `framework nsa,mitre` and both value sets (default
values and `test/scan/values-all.yaml`). The gate fails on a failed control that has no matching
exception for every framework that reports the control; a framework-scoped exception covers only
that framework. Every report must cover every expected rendered resource (written from the same
rendered manifests into `kubescape-expected-<render>.json`), have non-empty `results` and
`resources`, and both frameworks with non-empty control maps; an empty or malformed report fails.
An exception needs:

- `policyType: "postureExceptionPolicy"`, `actions: ["disable"]`
- `resources[].attributes` with literal (not regular-expression) `kind`, `name` and `namespace`;
  use `"namespace": ""` for objects rendered without a namespace (Helm supplies the release
  namespace at install)
- for RBAC controls (`C-0007`, `C-0015`, `C-0037`, `C-0053`), literal `binding` and `role` names
  too: Kubescape reports one failure per (ServiceAccount, binding, role) triple, so one exception
  covers only that binding and role; a second binding for the same account fails until it has its
  own exception
- for `C-0012` (credentials in configuration), `paths` listing every flagged env or data key
  (`env[NAME]`, `data[KEY]`): a new flagged env variable or data key in the same workload fails
  until it is listed
- `posturePolicies` with one specific `controlID` (such as `C-0012`, no wildcard); `controlName`
  or `frameworkName` are optional
- `reason`: one line in plain English that says why Ambit accepts the finding

When a chart change fixes a finding, remove its exception. When a chart change adds a failed
control, the gate fails until the exception is added (after the security review).

## Pod Security exceptions

The Pod Security check labels each namespace with Ambit pods in a server dry run
(`kubectl label --dry-run=server --overwrite ns <ns> pod-security.kubernetes.io/enforce=restricted`)
and the API server returns warnings. `.github/scripts/pod-security-parse.py` evaluates every pod
in each such namespace with the Kubernetes Pod Security `restricted` policy evaluator at the
namespace's effective policy version (`pod-security.kubernetes.io/enforce-version`, default
`latest`; the evaluator follows Kubernetes 1.37's versioned checks) and reconstructs the API
server's warnings, including grouped warnings whose representative pod may be outside Ambit. The
check is complete only when the API server's warnings and header match that evaluation for every
pod in the namespace and at least one Ambit pod was evaluated. A partial-check warning, a pod-list
failure, a missing warning file when violations exist, an empty warning file despite violations, a
malformed warning line, a warning for a pod the evaluator did not check, a header/version
mismatch, or any disagreement makes coverage incomplete and fails the check. The JSON records
`coverage` (`complete`, `podsChecked`, `problems`). `pod-security-exceptions.json`:

```json
{
  "profile": "restricted",
  "exceptions": [
    {
      "namespace": "ambit-system",
      "pod": "ambit-dex-.*",
      "rule": "seccompProfile",
      "reason": "one line"
    }
  ]
}
```

`pod` and `namespace` (default `.*`) are regular expressions matched against the whole value;
`rule` is the rule name from the warning. The list is currently empty because the chart's
workloads pass `restricted` (the agentgateway controller and gateway pod seccomp profiles are
set by the chart). The check runs once after the default install in e2e part `a` of `ci.yml`, so
it covers the pods of that e2e install (pods that ToolHive starts later in the step scripts, and
the front-door and OAuth pods that are not in part `a` values, are not part of that run). The
release run on a kind cluster (`release-proof.yml`) calls `.github/scripts/pod-security.sh --output
suites/pod-security.json`. Pods that are not Ambit pods (for example the test identity
provider in the e2e namespace) are evaluated only for the API-warning cross-check, not reported
as findings.

## Scan results and `scan-summary.json`

`scan.yml` runs collection steps first (each continues on error so the other scanners still run;
every target or Kubescape render is attempted even when an earlier one fails), then the policy
gates, a report completeness check, the summary, and one final step that fails on any failed or
skipped step, missing report or summary error. `scan-results` artifact:

| Path in `scan-results/` | Written by | Contents |
|---|---|---|
| `govulncheck.json` | `govulncheck -format json ./...` | The govulncheck JSON stream (valid config and SBOM, one JSON object per message). |
| `images.txt` | `.github/scripts/chart-images.sh` | Every scanned image, `repository@sha256:<digest>`, one per line. |
| `targets.txt` | `image-digest.py --platforms` | `image<TAB>platform<TAB>child-manifest-digest` for each `linux/amd64` and `linux/arm64` manifest; the child digest and its config blob are verified against the index and platform. |
| `trivy/NN-name-linux-<arch>.json` | `.github/scripts/scan-targets.sh trivy` (`trivy image --format json --vex ... --scanners vuln --show-suppressed`) | One Trivy JSON report per image and platform, scanned by the child manifest digest. A valid report may omit an empty `Results` field. |
| `grype/NN-name-linux-<arch>.json` | `.github/scripts/scan-targets.sh grype` (`grype -o json`) | One Grype JSON report per image and platform (second opinion; not VEX-filtered). |
| `kubescape-default.json`, `kubescape-all.json` | `.github/scripts/kubescape-scan.sh` (`kubescape scan framework nsa,mitre ... --format json`) | Kubescape report for the default values and for `test/scan/values-all.yaml`; both NSA and MITRE frameworks must be present with non-empty controls. Each has `summaryDetails.frameworks[].score` and `complianceScore` per framework. |
| `kubescape-expected-default.json`, `kubescape-expected-all.json` | `.github/scripts/kubescape-scan.sh` (`chart-images-parse.py resources`) | The rendered resources (Deployment, StatefulSet, DaemonSet, Job, CronJob, Pod, ServiceAccount, ConfigMap, NetworkPolicy, Namespace) each Kubescape report must cover. |
| `pod-security.json` | `.github/scripts/pod-security.sh` (release run, `release-proof.yml`) | Pod Security findings with `coverage`, `allowed` and `reason` after the exceptions were applied. |
| `scan-summary.json` | `.github/scripts/scan-summary.py` | The short summary for the release report (package AP10). |

The chart archive is packaged once and the same archive is passed to the image inventory and
Kubescape: in a normal scan `helm package` makes it in the job; in a release the `stage` job makes
`release-chart` and the `publish` job pushes those exact archives. The `build` job of `ci.yml`
also uploads its own `govulncheck` artifact with `govulncheck.json`. In a release the `stage` job
pushes the console image under a staging tag (`ambit-console:scan-<run-id>-<attempt>`); these
`scan-*` tags are not releases and are never announced or promoted. Only `publish`, after the scan
passes, creates the version tag, signs the digest and creates the GitHub release.

### `scan-summary.json` fields

```
schemaVersion        1
createdAt            UTC time the summary was made
commit               GITHUB_SHA of the run (empty outside GitHub Actions)
release              true in release mode (workflow_call with release=true, or a v* tag)
images               the scanned image references, repository@sha256:<digest>
errors               malformed or invalid reports, VEX conflicts, missing targets; not counted as clean (the script exits 1)
warnings             non-failing warnings: Grype Critical/High IDs Trivy did not report for the same image
                     and platform ({source: "grype", image, platform, vulnerability, severity}), and stale
                     release exceptions in a release
releaseExceptions    every release exception used: {vulnerability, product: {repository, digest, arch},
                     issue, reason, review_by}
toolFailures         scan steps whose workflow outcome was failure/cancelled (not success)
tools                one object per tool:
  govulncheck
    findings             number of finding messages in the JSON stream
    reachable            findings with a call trace into Ambit's code (must be 0)
    moduleOnly           unique vulnerability IDs whose strongest evidence is a required module
    packageOnly          unique vulnerability IDs whose strongest evidence is an imported package
                         (reachable > package > module; a reachable finding is in neither)
    moduleOnlyFindings   the module-only IDs
    packageOnlyFindings  the package-only IDs
    status               "not run" when govulncheck.json is absent
  trivy
    images               number of reports
    platforms            array of {image, platform} for every report (the parent image index)
    counts               critical, high, medium, low, unknown: findings before VEX filtering
    remainingCriticalHigh  Critical or High findings not explained by a valid not_affected/fixed
                         statement or a valid release exception (0 in a release)
    explained            array of {image, platform, vulnerability, severity, status, justification, findings}
                         (findings is the number of package findings covered by that statement)
    status               "not run" when there are no Trivy reports
  grype
    images               number of reports
    platforms            array of {image, platform} for every report
    version              Grype version from the report
    counts               critical, high, medium, low, negligible, unknown
    status               "not run" when there are no Grype reports
  kubescape
    renders.<default|all>.scores.<framework>  score and complianceScore from the report
    renders.<default|all>.failed              failed (control, resource) pairs
    renders.<default|all>.excepted            pairs covered for every framework of the control
    renders.<default|all>.unexplained         pairs not covered (must be 0)
    explained            array of {render, controlID, controlName, severity, resource, reason}
    status               "not run" when there is no Kubescape report
  podSecurity            always present
    status               "not run" without pod-security.json (an error in a release), then "ran"
    profile              restricted
    namespaces           checked namespaces (when ran)
    findings             (pod, rule) findings before exceptions (when ran)
    excepted, unexplained
    explained            array of {namespace, pod, rule, reason}
```

The release run on a kind cluster (`.github/workflows/release-proof.yml`, started before the tag) runs
`.github/scripts/pod-security.sh` on the upgraded candidate and keeps `suites/pod-security.json` in its artifact. The job `proof`
of `release.yml` takes that artifact into the release run, and `scan.yml` (release mode) copies the file to
`scan-results/pod-security.json` before `scan-summary.py` writes the summary. With `--release` the summary fails when the file is
missing, when its coverage is incomplete or when a finding has no reviewed exception; on a pull request and on `main` the
summary records `podSecurity.status: "not run"` and does not fail on its absence.
