# Security scan files

This directory holds the reviewed files that explain scanner findings. Every statement and every
exception here is a public security claim: a change is reviewed before it is merged. The scans
run on every change and every release (`.github/workflows/scan.yml` and the `build` job of
`.github/workflows/ci.yml`); `docs/compliance.md` describes the tools and where the results are.

## The files

| File | Used by | What it is |
|---|---|---|
| `ambit.openvex.json` | Trivy (`.github/scripts/vex-gate.py`) | An [OpenVEX](https://github.com/openvex/spec) document with one statement per image and Critical or High vulnerability ID that Trivy reports. The product is the image (`pkg:oci/...`), pinned by digest. |
| `kubescape-exceptions.json` | Kubescape (`.github/scripts/kubescape-gate.py`) | [Kubescape exceptions](https://github.com/kubescape/kubescape/blob/master/examples/exceptions/README.md) in the `postureExceptionPolicy` format: each entry names the resource (`kind`, `name`, optional `namespace`), the control (`controlID`), the action `disable` and a one-line `reason`. |
| `pod-security-exceptions.json` | Pod Security restricted (`.github/scripts/pod-security-gate.py`) | Pods that the Kubernetes Pod Security `restricted` profile warns about, with the rule and a one-line reason. |
| `testdata/` | Gate tests in `.github/scripts/*_test.sh` | Recorded JSON used to test the gate logic without network or cluster. |

## OpenVEX statements

`security/ambit.openvex.json` has one statement for each Critical or High finding in each chart
image. A statement's `products` item is the image PURL with the digest and architecture the scan
uses, for example
`pkg:oci/console@sha256:<digest>?repository_url=...&arch=amd64`; the statement covers every
package of that vulnerability in that image. A statement is removed when the image moves to a
version that fixes the finding (and the digest changes, so the old statement no longer matches).

The status values and what the gate does with them:

| Status | Meaning | Pull request and push | Release (`workflow_call`) |
|---|---|---|---|
| no statement | A Critical or High finding Trivy reports has not been reviewed | fails | fails |
| `not_affected` | Reviewed: the finding does not affect what Ambit runs. The statement carries a `justification` from the OpenVEX list and an `impact_statement`. | passes | passes |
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
VEX file itself, so the statement's `products` PURL must match the image PURL: a statement for
another image value or for a different digest does not cover the finding.

## Kubescape exceptions

Kubescape is run on the rendered chart with `framework nsa,mitre` and both value sets (default
values and `test/scan/values-all.yaml`). The gate fails on a failed control that has no matching
exception. An exception needs:

- `policyType: "postureExceptionPolicy"`, `actions: ["disable"]`
- `resources[].attributes` with `kind` and `name` (and `namespace` when the failure names one);
  values are regular expressions matched against the whole value
- `posturePolicies` with `controlID` (or `controlName`; optional `frameworkName`)
- `reason`: one line in plain English that says why Ambit accepts the finding

When a chart change fixes a finding, remove its exception. When a chart change adds a failed
control, the gate fails until the exception is added (after the security review).

## Pod Security exceptions

The Pod Security check labels each namespace with Ambit pods in a server dry run
(`kubectl label --dry-run=server --overwrite ns <ns> pod-security.kubernetes.io/enforce=restricted`)
and records the API server's warnings. Each warning gives the pod and the violated rule (for
example `seccompProfile`). `pod-security-exceptions.json`:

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

`scan.yml` keeps one JSON file per tool and run in the `scan-results` artifact:

| Path in `scan-results/` | Written by | Contents |
|---|---|---|
| `govulncheck.json` | `govulncheck -format json ./...` | The govulncheck JSON stream (one JSON object per message). |
| `trivy/*.json` | `trivy image --format json --vex ... --scanners vuln --show-suppressed` | One Trivy JSON report per image. |
| `grype/*.json` | `grype -o json` | One Grype JSON report per image (second opinion; not VEX-filtered). |
| `kubescape-default.json`, `kubescape-all.json` | `kubescape scan framework nsa,mitre ... --format json` | Kubescape report for the default values and for `test/scan/values-all.yaml`. Each has `summaryDetails.frameworks[].score` and `complianceScore` per framework. |
| `pod-security.json` | `.github/scripts/pod-security.sh` (release run, package AP8) | Pod Security findings with `allowed` and `reason` after the exceptions were applied. |
| `images.txt` | `.github/scripts/chart-images.sh` | Every scanned image, `repository@sha256:<digest>`, one per line. |
| `scan-summary.json` | `.github/scripts/scan-summary.py` | The short summary for the release report (package AP10). |

The `build` job of `ci.yml` also uploads its own `govulncheck` artifact with `govulncheck.json`.

### `scan-summary.json` fields

```
schemaVersion        1
createdAt            UTC time the summary was made
commit               GITHUB_SHA of the run (empty outside GitHub Actions)
release              true when workflow_call (the release run)
images               the scanned image references, repository@sha256:<digest>
tools                one object per tool that ran:
  govulncheck
    findings             number of finding messages in the JSON stream
    reachable            findings with a call trace into Ambit's code (must be 0)
    moduleOnly           unique vulnerability IDs found only as a required module
    packageOnly          unique vulnerability IDs found only as an imported package
    moduleOnlyFindings   the module-only IDs
    packageOnlyFindings  the package-only IDs
  trivy
    images               number of reports
    counts               critical, high, medium, low, unknown: findings before VEX filtering
    remainingCriticalHigh  Critical or High findings not explained by a not_affected/fixed statement (0 in a release)
    explained            array of {image, vulnerability, severity, status, justification, findings}
                         (findings is the number of package findings covered by that statement)
  grype
    images               number of reports
    version              Grype version from the report
    counts               critical, high, medium, low, negligible, unknown
  kubescape
    renders.<default|all>.scores.<framework>  score and complianceScore from the report
    renders.<default|all>.failed              failed (control, resource) pairs
    renders.<default|all>.excepted            pairs matching an exception
    renders.<default|all>.unexplained         pairs not matching an exception (must be 0)
    explained            array of {render, controlID, controlName, severity, resource, reason}
  podSecurity            present when scan-results/pod-security.json exists
    profile              restricted
    namespaces           checked namespaces
    findings             (pod, rule) findings before exceptions
    excepted, unexplained
    explained            array of {namespace, pod, rule, reason}
```

The release run (package AP8) writes `scan-results/pod-security.json` and runs
`.github/scripts/scan-summary.py --results-dir scan-results --vex security/ambit.openvex.json
--exceptions security/kubescape-exceptions.json --out scan-results/scan-summary.json` again so
the summary includes Pod Security, or package AP10 reads `pod-security.json` beside the summary.
