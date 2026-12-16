# Security scan files

This directory holds the reviewed files that explain scanner findings. Every statement and every
exception here is a public security claim: a change is reviewed before it is merged. The scans
run on every change and every release (`.github/workflows/scan.yml` and the `build` job of
`.github/workflows/ci.yml`); `docs/compliance.md` describes the tools and where the results are.

## The files

| File | Used by | What it is |
|---|---|---|
| `ambit.openvex.json` | Trivy (`.github/scripts/vex-gate.py`) | An [OpenVEX](https://github.com/openvex/spec) document with one statement per image digest and platform and Critical or High vulnerability ID that Trivy reports. The product is the image (`pkg:oci/...`) by digest. |
| `kubescape-exceptions.json` | Kubescape (`.github/scripts/kubescape-gate.py`) | [Kubescape exceptions](https://github.com/kubescape/kubescape/blob/master/examples/exceptions/README.md) in the `postureExceptionPolicy` format: each entry names the resource (`kind`, `name`, `namespace`), one specific control (`controlID`), the action `disable` and a one-line `reason`. |
| `pod-security-exceptions.json` | Pod Security restricted (`.github/scripts/pod-security-gate.py`) | Pods that the Kubernetes Pod Security `restricted` profile warns about, with the rule and a one-line reason. |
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
qualifier does not cover the finding. A statement is removed when the image moves to a version
that fixes the finding (and the digest changes, so the old statement no longer matches).

The status values and what the gate does with them:

| Status | Meaning | Pull request, push and queue | Release (`workflow_call` with `release: true`) |
|---|---|---|---|
| no statement | A Critical or High finding Trivy reports has not been reviewed | fails | fails |
| `not_affected` | Reviewed: the finding does not affect what Ambit runs. The statement needs an allowed OpenVEX `justification` and a non-empty `impact_statement`. | passes | passes |
| `fixed` | Reviewed: the finding is fixed. | passes | passes |
| `under_investigation` | The finding is being reviewed; the claim is not decided yet. | passes with a warning | fails |
| `affected` | Reviewed: Ambit is affected; `action_statement` names the tracking issue (an `https://github.com/craftsman-apps/ambit/issues/<n>` URL or `#<n>`). | passes with a warning when `action_statement` names the issue; fails without it | fails |

`under_investigation` passes a pull request so a new finding does not block work before its
statement is reviewed, and fails a release so an unexplained finding is never shipped. An
`affected` finding whose upstream fix is tracked in an issue does not block unrelated chart pull
requests; it always fails a release, so no release ships with a known affected Critical or High
finding.

**Never edit a statement's status to `not_affected` without the security review.** The process is:
write `under_investigation` statements for the new findings, send the reviewer what Ambit runs from
each image and the finding list, and apply the reviewer's statements exactly. Only the reviewer
changes a statement to `not_affected` with its justification and impact statement, or to `affected`
with an `action_statement` that names the issue that tracks the update.

Trivy is run with `--vex security/ambit.openvex.json --show-suppressed`; the report keeps the
filtered findings in `ExperimentalModifiedFindings` and the remaining findings in
`Vulnerabilities`. The gate checks both (every Critical or High finding in the image) against the
VEX file itself, so a statement only matches an image PURL with the exact digest, repository and
architecture. Trivy and Grype scan each image on `linux/amd64` and `linux/arm64` (the two
platforms the release publishes).

## Kubescape exceptions

Kubescape is run on the rendered chart with `framework nsa,mitre` and both value sets (default
values and `test/scan/values-all.yaml`). The gate fails on a failed control that has no matching
exception for every framework that reports the control; a framework-scoped exception covers only
that framework. An exception needs:

- `policyType: "postureExceptionPolicy"`, `actions: ["disable"]`
- `resources[].attributes` with `kind`, `name` and `namespace`; values are regular expressions
  matched against the whole value. Use `"namespace": ""` for objects rendered without a namespace
  (the chart's templates omit it; Helm supplies the release namespace at install)
- `posturePolicies` with one specific `controlID` (such as `C-0012`, no wildcard); `controlName`
  or `frameworkName` are optional
- `reason`: one line in plain English that says why Ambit accepts the finding

When a chart change fixes a finding, remove its exception. When a chart change adds a failed
control, the gate fails until the exception is added (after the security review).

## Pod Security exceptions

The Pod Security check labels each namespace with Ambit pods in a server dry run
(`kubectl label --dry-run=server --overwrite ns <ns> pod-security.kubernetes.io/enforce=restricted`)
and the API server returns warnings. Because the API server groups pods with identical warnings
under one pod name, `.github/scripts/pod-security-parse.py` evaluates every Ambit pod with the
Kubernetes Pod Security `restricted` policy evaluator and cross-checks the API server's warnings;
a partial-check warning from the API server, a missing warning file, or a warning for an Ambit pod
that disagrees with the evaluator marks the coverage incomplete and fails the check. The JSON
records `coverage` (`complete`, `podsChecked`, `problems`). `pod-security-exceptions.json`:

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
`rule` is the rule name from the warning. The check runs after the install in e2e part `a` of
`ci.yml`, and the release run (package AP8) calls `.github/scripts/pod-security.sh --output
scan-results/pod-security.json`. Pods that are not Ambit pods (for example the test identity
provider in the e2e namespace) are not part of the result.

## Scan results and `scan-summary.json`

`scan.yml` runs collection steps first (each continues on error so the other scanners still run),
then the policy gates, a report completeness check, the summary, and one final step that fails on
any failed or skipped step, missing report or summary error. `scan-results` artifact:

| Path in `scan-results/` | Written by | Contents |
|---|---|---|
| `govulncheck.json` | `govulncheck -format json ./...` | The govulncheck JSON stream (valid config and SBOM, one JSON object per message). |
| `images.txt` | `.github/scripts/chart-images.sh` | Every scanned image, `repository@sha256:<digest>`, one per line. |
| `targets.txt` | `image-digest.py --platforms` | `image<TAB>platform` for each `linux/amd64` and `linux/arm64` manifest of every image. |
| `trivy/NN-name-linux-<arch>.json` | `trivy image --format json --vex ... --scanners vuln --show-suppressed` | One Trivy JSON report per image and platform. |
| `grype/NN-name-linux-<arch>.json` | `grype -o json` | One Grype JSON report per image and platform (second opinion; not VEX-filtered). |
| `kubescape-default.json`, `kubescape-all.json` | `kubescape scan framework nsa,mitre ... --format json` | Kubescape report for the default values and for `test/scan/values-all.yaml`; both NSA and MITRE frameworks must be present. Each has `summaryDetails.frameworks[].score` and `complianceScore` per framework. |
| `pod-security.json` | `.github/scripts/pod-security.sh` (release run, package AP8) | Pod Security findings with `coverage`, `allowed` and `reason` after the exceptions were applied. |
| `scan-summary.json` | `.github/scripts/scan-summary.py` | The short summary for the release report (package AP10). |

The chart archive is packaged once and the same archive is passed to the image inventory and
Kubescape: in a normal scan `helm package` makes it in the job; in a release the `stage` job makes
`release-chart` and the `publish` job pushes those exact archives. The `build` job of `ci.yml`
also uploads its own `govulncheck` artifact with `govulncheck.json`.

### `scan-summary.json` fields

```
schemaVersion        1
createdAt            UTC time the summary was made
commit               GITHUB_SHA of the run (empty outside GitHub Actions)
release              true when workflow_call with release=true
images               the scanned image references, repository@sha256:<digest>
errors               malformed or invalid reports; not counted as clean (the script exits 1)
toolFailures         scan steps whose workflow outcome was failure/cancelled (not success)
tools                one object per tool:
  govulncheck
    findings             number of finding messages in the JSON stream
    reachable            findings with a call trace into Ambit's code (must be 0)
    moduleOnly           unique vulnerability IDs found only as a required module (reachable IDs excluded)
    packageOnly          unique vulnerability IDs found only as an imported package
    moduleOnlyFindings   the module-only IDs
    packageOnlyFindings  the package-only IDs
    status               "not run" when govulncheck.json is absent
  trivy
    images               number of reports
    platforms            array of {image, platform} for every report
    counts               critical, high, medium, low, unknown: findings before VEX filtering
    remainingCriticalHigh  Critical or High findings not explained by a valid not_affected/fixed statement (0 in a release)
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
    status               "not run" until the release run (package AP8) writes pod-security.json, then "ran"
    profile              restricted
    namespaces           checked namespaces (when ran)
    findings             (pod, rule) findings before exceptions (when ran)
    excepted, unexplained
    explained            array of {namespace, pod, rule, reason}
```

The release run (package AP8) writes `scan-results/pod-security.json` and runs
`.github/scripts/scan-summary.py --results-dir scan-results --vex security/ambit.openvex.json
--exceptions security/kubescape-exceptions.json --out scan-results/scan-summary.json` again so
the summary includes Pod Security, or package AP10 reads `pod-security.json` beside the summary.
Until AP8 adds that producer the summary records `podSecurity.status: "not run"` and does not
fail on its absence.
