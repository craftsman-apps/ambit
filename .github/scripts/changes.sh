#!/usr/bin/env bash
# Which ci.yml jobs a change needs. Reads the changed file names (one per line) on stdin and prints one line per job
# group, `name=true|false`, for $GITHUB_OUTPUT. Safe by default: a file no rule below names runs every job, and so
# does an empty list (a push, or no pull request base). Only files named as unrelated skip a job.
#   build       build (and the image the jobs below download)
#   cli_unit    cli-unit on three systems
#   interop     cli-helm-interop
#   snapshot    cli-snapshot (GoReleaser, npm and Homebrew packaging)
#   cli_kind    cli-local, cli-partial
#   quickstart  quickstart
#   e2e         e2e (a), e2e (b)
set -euo pipefail

ALL="build cli_unit interop snapshot cli_kind quickstart e2e"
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
    docs/* | site/* | *.md | .gitignore | .github/dependabot.yml) ;;
    .github/workflows/site.yml | .github/workflows/release.yml | .github/workflows/codeql.yml) ;;
    .github/workflows/presets-contract.yml | .github/workflows/ci-cache.yml | .github/workflows/winget-first.yml) ;;
    .github/workflows/versions.yml | .github/workflows/scorecard.yml) ;;
    .github/scripts/highest-tag.sh | .github/scripts/highest-tag_test.sh) ;;  # release.yml; tested in changes-test
    .github/scripts/crd-versions.sh) add build ;;  # the CRD version check in build; tested in changes-test
    .github/scripts/crd-versions_test.sh) ;;  # tested in changes-test
    .github/scripts/e2e-failures.sh | .github/scripts/e2e-failures_test.sh) ;;  # a report for maintainers; tested in changes-test
    .claude/settings.json | hack/agent-guard.sh | hack/agent-guard.py | test/agent-guard_test.sh) ;;  # a hook for agents; tested in changes-test
    # Release packaging: GoReleaser puts LICENSE and NOTICE in every archive.
    LICENSE | NOTICE | .goreleaser.yaml) add snapshot ;;
    scripts/npm/* | scripts/homebrew/* | scripts/scoop/* | scripts/winget/*) add build snapshot ;;
    # The console embeds web/; internal/cli/connect's test reads tool-setup.ts.
    web/src/lib/tool-setup.ts) add $IMAGE cli_unit ;;
    web/*) add $IMAGE ;;
    # internal/cli/checks tests read the charts.
    charts/*) add $IMAGE cli_unit ;;
    # The versions script and its recorded answers are tested in build.
    hack/versions.py | hack/versions_test.py | hack/testdata/versions/*) add build ;;
    Dockerfile | .dockerignore | Makefile | hack/*) add $IMAGE ;;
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

for j in $ALL; do
  case "$on" in *" $j "*) echo "$j=true" ;; *) echo "$j=false" ;; esac
done
