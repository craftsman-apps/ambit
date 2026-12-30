#!/usr/bin/env bash
# Which ci.yml jobs a change needs. Reads the changed file names (one per line) on stdin and prints one line per job
# group, `name=true|false`, for $GITHUB_OUTPUT. Safe by default: a file no rule below names runs every job, and so
# does an empty list (a push, or no pull request base). Only files named as unrelated skip a job.
#   build       build (and the image the jobs below download)
#   scan        the reusable scan workflow (trivy, grype, kubescape, govulncheck)
#   cli_unit    cli-unit on three systems
#   interop     cli-helm-interop
#   snapshot    cli-snapshot (GoReleaser, npm and Homebrew packaging)
#   cli_kind    cli-local, cli-partial
#   quickstart  quickstart
#   e2e         e2e (a), e2e (b)
set -euo pipefail

ALL="build scan cli_unit interop snapshot cli_kind quickstart e2e"
IMAGE="build cli_kind quickstart e2e"  # jobs that run the branch image and the charts on kind
on=" "
add() { on+="$* "; }

n=0
while IFS= read -r f; do
  [ -n "$f" ] || continue
  n=$((n + 1))
  case "$f" in
    # Read by Go tests or the CLI's tests, although they look like documentation.
    site/static/install.sh | site/static/install.ps1) add build cli_unit ;;  # internal/installscript
    docs/presets.md) add build ;;                                            # internal/presets test
    # Unrelated to every job here.
    docs/* | site/* | *.md | .gitignore | .bestpractices.json | .github/dependabot.yml) ;;
    .github/workflows/site.yml | .github/workflows/release.yml | .github/workflows/release-build.yml | .github/workflows/codeql.yml) ;;
    .github/workflows/release-proof.yml | .github/actions/proof-setup/*) ;;  # the release run (AP8): it runs only by hand and before a release tag
    .github/scripts/proof-*) ;;  # release-proof.yml and release.yml use them; their tests run in changes-test
    .github/workflows/presets-contract.yml | .github/workflows/ci-cache.yml | .github/workflows/winget-first.yml) ;;
    .github/workflows/versions.yml | .github/workflows/scorecard.yml) ;;
    .github/scripts/highest-tag.sh | .github/scripts/highest-tag_test.sh) ;;  # release.yml; tested in changes-test
    .github/scripts/build-order_test.sh) ;;  # the step order of the build job; run in changes-test
    .github/scripts/release-tools-check.sh | .github/scripts/release-tools-check.py | .github/scripts/release-tools-check_test.sh) ;;  # the release tool versions; run in changes-test
    .github/scripts/crd-versions.sh) add build ;;  # the CRD version check in build; tested in changes-test
    .github/scripts/crd-versions_test.sh) ;;  # tested in changes-test
    .github/scripts/e2e-failures.sh | .github/scripts/e2e-failures_test.sh) ;;  # a report for maintainers; tested in changes-test
    .github/scripts/release-workflow_test.py | .github/scripts/release-workflow_test.sh) ;;  # tested in changes-test
    # The release checks of release.yml and their tests (the tests run in build).
    .github/scripts/check-image.sh | .github/scripts/check-image_test.sh | .github/scripts/check-chart.sh | .github/scripts/check-chart_test.sh | .github/scripts/check-release-files.sh | .github/scripts/check-release-files_test.sh | .github/scripts/draft-release.sh | .github/scripts/draft-release_test.sh | .github/scripts/oci-digest.sh) add build ;;
    .github/scripts/chart-images.sh | .github/scripts/chart-images_test.sh | .github/scripts/chart-images-parse.py | .github/scripts/image-digest.py) add build scan ;;  # tested in build; scan uses them
    .github/scripts/scanlib.py | .github/scripts/vex-gate.py | .github/scripts/vex-gate_test.sh | .github/scripts/kubescape-gate.py | .github/scripts/kubescape-gate_test.sh | .github/scripts/govulncheck-gate.py | .github/scripts/govulncheck-gate_test.sh | .github/scripts/scan-summary.py | .github/scripts/scan-summary_test.sh | .github/scripts/scan-results-check.py | .github/scripts/scan-result.py | .github/scripts/scan-results_test.sh | .github/scripts/scan-targets.sh | .github/scripts/kubescape-scan.sh | .github/scripts/scan-targets_test.sh) add scan ;;  # gate tests in changes-test; scan workflow uses them
    .github/scripts/image-digest_test.py | .github/scripts/image-digest_test.sh) ;;  # tested in changes-test
    .github/scripts/pod-security.sh | .github/scripts/pod-security-parse.py | .github/scripts/pod-security-gate.py | .github/scripts/pod-security-gate_test.sh | .github/scripts/pod-security-parse_test.sh) add build e2e scan ;;  # e2e part a runs the Pod Security check
    .github/workflows/scan.yml) add scan ;;
    security/pod-security-exceptions.json) add build e2e scan ;;  # e2e part a runs the Pod Security gate
    security/* | test/scan/*) add scan ;;
    .claude/settings.json | hack/agent-guard.sh | hack/agent-guard.py | test/agent-guard_test.sh) ;;  # a hook for agents; tested in changes-test
    # Release packaging: GoReleaser puts LICENSE and NOTICE in every archive.
    LICENSE | NOTICE | .goreleaser.yaml) add snapshot ;;
    scripts/npm/* | scripts/homebrew/* | scripts/scoop/* | scripts/winget/*) add build snapshot ;;
    # The console embeds web/; internal/cli/connect's test reads tool-setup.ts.
    web/src/lib/tool-setup.ts) add $IMAGE cli_unit scan ;;
    web/*) add $IMAGE scan ;;
    # internal/cli/checks tests read the charts; the scan renders the chart and lists its images.
    charts/*) add $IMAGE cli_unit scan ;;
    # The release report generator (AP10) and its recorded inputs are tested in build.
    hack/proven-report.py | hack/proven-report_test.py | hack/proven-allowed-not-run.json | hack/testdata/proven/*) add build ;;
    # The versions script and its recorded answers are tested in build.
    hack/queue-pr.sh | hack/queue-pr_test.sh | hack/wait-pr.sh | hack/wait-pr_test.sh) ;;  # the merge helpers of the maintainers; tested in changes-test
    hack/versions.py | hack/versions_test.py | hack/testdata/versions/*) add build ;;
    # The Dockerfile builds the console image the scan scans.
    Dockerfile | .dockerignore) add $IMAGE scan ;;
    Makefile | hack/*) add $IMAGE ;;
    test/cli-local.sh | test/cli-partial.sh | test/cli-install.sh | test/workload-accounts.sh | test/gitops/init-argocd.sh | test/gitops/gitserve.go) add build cli_kind ;;
    test/sa-token-secrets.sh | test/notify-secret.sh) add build cli_kind ;;  # run by cli-partial on a kind cluster without Ambit
    test/quickstart.sh) add build quickstart ;;
    test/lib.sh | test/kindnode.sh) add build quickstart e2e ;;
    test/chart.sh | test/alerts.sh | test/alerts/*) add build ;;
    test/llm/objects.yaml | test/mcp/objects.yaml) add build cli_unit e2e ;;  # internal/validate test
    test/*) add build e2e ;;
    # Go code, and deploy/ and kind/ (embedded in the binaries), run everything. So do ci.yml, this script, and any
    # file not named above.
    *) add $ALL ;;
  esac
done
[ "$n" -gt 0 ] || add $ALL
# The small manual run (e2e-parts.yml): only the image and the e2e parts. ci.yml itself skips the jobs that do not read these lines.
[ -z "${E2E_ONLY:-}" ] || on=" build e2e "

for j in $ALL; do
  case "$on" in *" $j "*) echo "$j=true" ;; *) echo "$j=false" ;; esac
done
