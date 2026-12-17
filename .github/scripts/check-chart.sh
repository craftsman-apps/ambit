#!/usr/bin/env bash
# The release check of a Helm chart in the registry (release.yml, job supply-chain-check): the cosign signature and the
# build-provenance attestation of the chart the build workflow pushed. Usage: check-chart.sh <chart repository> <digest>,
# for example check-chart.sh ghcr.io/craftsman-apps/charts/ambit sha256:<64 hex digits>.
# The chart is found by its digest, never by its tag. An empty or malformed digest fails; there is no fallback to the tag.
set -euo pipefail
repo=${1:?usage: check-chart.sh <chart repository> <digest>}
digest=${2:-}
if [[ ! $digest =~ ^sha256:[0-9a-f]{64}$ ]]; then
  echo "::error::the build workflow gave no valid digest for $repo ('$digest'); the chart is not checked by tag"
  exit 1
fi
ref="$repo@$digest"
cosign verify "$ref" \
  --certificate-identity-regexp '^https://github.com/craftsman-apps/ambit/\.github/workflows/release-build\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com > /dev/null \
  || { echo "::error::$ref has no valid cosign signature from the release build workflow"; exit 1; }
gh attestation verify "oci://$ref" --repo "${GITHUB_REPOSITORY:-craftsman-apps/ambit}" \
  --signer-workflow "${GITHUB_REPOSITORY:-craftsman-apps/ambit}/.github/workflows/release-build.yml" \
  --bundle-from-oci > /dev/null \
  || { echo "::error::$ref has no build-provenance attestation from the release build workflow"; exit 1; }
echo "ok: $ref has a valid signature and build provenance"
