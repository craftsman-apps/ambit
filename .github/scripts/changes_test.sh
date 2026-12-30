#!/usr/bin/env bash
# Tests for changes.sh with real file lists. Each case lists the jobs that must run; all others must not.
set -euo pipefail
cd "$(dirname "$0")"
fails=0

check() {  # check <name> <jobs that run> <file>...
  local name=$1 want=$2 got
  shift 2
  got=$(printf '%s\n' "$@" | ./changes.sh | sed -n 's/=true$//p' | xargs)
  if [ "$got" = "$want" ]; then echo "ok   $name"; else echo "FAIL $name: want '$want', got '$got'"; fails=$((fails + 1)); fi
}

ALL="build scan cli_unit interop snapshot cli_kind quickstart e2e"

# PR #149: site pages, Markdown and .gitignore.
check "PR 149 (site and docs)" "" .gitignore CHANGELOG.md changelog/unreleased/some-branch.md changelog/unreleased/README.md docs/maintainers/release-checklist.md docs/upgrading.md \
  site/package.json site/scripts/changelog-page.mjs site/scripts/changelog-page.test.mjs site/sidebars.ts
# The answers file that bestpractices.dev reads is data for a web site, not for any job.
check "bestpractices.json and its docs" "" .bestpractices.json SECURITY.md docs/maintainers/openssf-best-practices.md
check "PR 146 (Go and a step script)" "$ALL" CHANGELOG.md internal/controller/activation.go \
  internal/controller/activation_envtest_test.go test/stepkeys.sh
check "PR 144 (Go test only)" "$ALL" CHANGELOG.md internal/console/leader_test.go
check "go.mod" "$ALL" go.mod go.sum
check "web only" "build scan cli_kind quickstart e2e" web/src/pages/Models.tsx web/package.json
check "web lockfile only" "build scan cli_kind quickstart e2e" web/package-lock.json
check "web file a CLI test reads" "build scan cli_unit cli_kind quickstart e2e" web/src/lib/tool-setup.ts
check "chart" "build scan cli_unit cli_kind quickstart e2e" charts/ambit/values.yaml charts/ambit/templates/console.yaml
check "Dockerfile" "build scan cli_kind quickstart e2e" Dockerfile
check "scan values" "scan" test/scan/values-all.yaml
check "security VEX file" "scan" security/ambit.openvex.json
check "Kubescape exceptions" "scan" security/kubescape-exceptions.json
check "Pod Security exceptions" "build scan e2e" security/pod-security-exceptions.json
check "scan workflow" "scan" .github/workflows/scan.yml
check "scan gate script" "scan" .github/scripts/vex-gate.py
check "chart images script" "build scan" .github/scripts/chart-images.sh
check "scan target loop" "scan" .github/scripts/scan-targets.sh
check "Kubescape scan loop" "scan" .github/scripts/kubescape-scan.sh
check "scan target loop test" "scan" .github/scripts/scan-targets_test.sh
check "image digest test" "" .github/scripts/image-digest_test.py
check "Pod Security script" "build scan e2e" .github/scripts/pod-security.sh
check "release workflow test" "" .github/scripts/release-workflow_test.py
check "e2e step script" "build e2e" test/step5.sh test/keycloak/values-sso.yaml
check "the agent guard hook, its settings and its test" "" .claude/settings.json hack/agent-guard.sh hack/agent-guard.py test/agent-guard_test.sh
check "the queue and wait helpers and their tests" "" hack/queue-pr.sh hack/queue-pr_test.sh hack/wait-pr.sh hack/wait-pr_test.sh
check "another hack script still runs the image jobs" "build cli_kind quickstart e2e" hack/ci-kind-mirror.sh
check "the failure report script and its test" "" .github/scripts/e2e-failures.sh .github/scripts/e2e-failures_test.sh
check "the CRD version check" "build" .github/scripts/crd-versions.sh
check "the CRD version check test" "" .github/scripts/crd-versions_test.sh
check "the build job step order test" "" .github/scripts/build-order_test.sh
check "the release tool version check and its test" "" .github/scripts/release-tools-check.sh .github/scripts/release-tools-check.py .github/scripts/release-tools-check_test.sh
check "the versions workflow" "" .github/workflows/versions.yml
check "the versions script and its recorded answers" "build" hack/versions.py hack/versions_test.py hack/testdata/versions/toolhive_advisories.json
check "the release report generator, its test and recorded inputs" "build" hack/proven-report.py hack/proven-report_test.py hack/proven-allowed-not-run.json hack/testdata/proven/scorecard.json
check "quickstart script" "build quickstart" test/quickstart.sh
check "cli-local script" "build cli_kind" test/cli-local.sh
check "workload-accounts script" "build cli_kind" test/workload-accounts.sh
check "policy scripts of cli-partial" "build cli_kind" test/sa-token-secrets.sh test/notify-secret.sh
check "alert rules" "build" test/alerts/tests.yaml
check "ci.yml" "$ALL" .github/workflows/ci.yml
check "this script" "$ALL" .github/scripts/changes.sh
check "release.yml" "" .github/workflows/release.yml
check "release-build.yml" "" .github/workflows/release-build.yml
check "release-proof.yml and its action, scripts and tests" "" .github/workflows/release-proof.yml .github/actions/proof-setup/action.yml .github/scripts/proof-upgrade.sh .github/scripts/proof-load.py .github/scripts/proof-plan.sh .github/scripts/proof-plan_test.sh .github/scripts/proof-find.sh .github/scripts/proof-find_test.sh .github/scripts/proof-artifact.sh .github/scripts/proof-artifact_test.sh .github/scripts/proof-runner.py .github/scripts/proof-runner_test.sh .github/scripts/proof-summary.py .github/scripts/proof-cluster.sh .github/scripts/proof-previous.sh .github/scripts/proof-attack-join.sh .github/scripts/proof-attack-join_test.sh .github/scripts/proof-release-gate.py .github/scripts/proof-release-gate_test.sh .github/scripts/proof-wait-terminating.sh .github/scripts/proof-wait-terminating_test.sh
check "release check scripts and their tests" "build" .github/scripts/check-image.sh .github/scripts/check-chart_test.sh .github/scripts/check-release-files.sh .github/scripts/draft-release.sh .github/scripts/oci-digest.sh
check "scorecard.yml" "" .github/workflows/scorecard.yml
check "unknown top-level file" "$ALL" README.md newtool.toml
check "new top-level directory" "$ALL" tools/gen/main.go
check ".gitattributes (line endings on checkout)" "$ALL" .gitattributes
check "install.sh" "build cli_unit" site/static/install.sh
check "install.ps1 with site pages" "build cli_unit" site/static/install.ps1 site/src/pages/index.tsx
check "docs/presets.md" "build" docs/presets.md
check "npm packaging" "build snapshot" scripts/npm/publish.mjs
check "LICENSE" "snapshot" LICENSE
check "empty list" "$ALL"
check "blank lines only" "$ALL" "" ""

# The small manual run (e2e-parts.yml sets E2E_ONLY): the image and e2e, whatever files changed.
E2E_ONLY=e check "small run, no file list" "build e2e" ""
E2E_ONLY=e check "small run, Go and chart files" "build e2e" go.mod charts/ambit/values.yaml
E2E_ONLY=e check "small run, documentation only" "build e2e" docs/upgrading.md
E2E_ONLY="" check "an empty E2E_ONLY changes nothing" "$ALL" go.mod

# The consumers of the image (quickstart, e2e, cli-local and cli-partial) need the `image` job, which runs when
# `build` is true: no file may switch one of them on without `build`.
for f in test/lib.sh test/step5.sh test/cli-local.sh test/quickstart.sh test/llm/objects.yaml web/src/App.tsx charts/ambit/values.yaml \
  Dockerfile Makefile hack/x.sh go.mod internal/a.go .github/workflows/ci.yml newtool.toml; do
  out=$(printf '%s\n' "$f" | ./changes.sh)
  case "$out" in
    *quickstart=true* | *e2e=true* | *cli_kind=true*)
      case "$out" in *build=true*) echo "ok   image consumers imply build: $f" ;; *) echo "FAIL $f runs an image consumer without build"; fails=$((fails + 1)) ;; esac ;;
  esac
done

[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
