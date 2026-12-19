#!/usr/bin/env bash
# The release check of a Helm chart in the registry (release.yml, job supply-chain-check): the cosign signature and the
# build-provenance attestation of the chart the build workflow pushed. Usage: check-chart.sh <chart repository> <digest> <version>,
# for example check-chart.sh ghcr.io/craftsman-apps/charts/ambit sha256:<64 hex digits>.
# The chart is found by its digest, never by its tag. An empty or malformed digest fails; there is no fallback to the tag.
# The third argument <version> names the release: the public tag <version> must point to that digest, and the signer must
# be release-build.yml on the tag v<version> of craftsman-apps/ambit, pushed.
set -euo pipefail
repo=${1:?usage: check-chart.sh <chart repository> <digest> <version>}
digest=${2:-}
tag=${3:?usage: <version> missing}
if [[ ! $digest =~ ^sha256:[0-9a-f]{64}$ ]]; then
  echo "::error::the build workflow gave no valid digest for $repo ('$digest'); the chart is not checked by tag"
  exit 1
fi
ref="$repo@$digest"
got=$("$(dirname "$0")/oci-digest.sh" "$repo" "$tag") || exit 1
[ "$got" = "$digest" ] || { echo "::error::$repo:$tag points to $got, not to the verified $digest"; exit 1; }
cosign verify "$ref" \
  --certificate-identity "https://github.com/craftsman-apps/ambit/.github/workflows/release-build.yml@refs/tags/v$tag" \
  --certificate-github-workflow-repository craftsman-apps/ambit --certificate-github-workflow-trigger push \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com > /dev/null \
  || { echo "::error::$ref has no valid cosign signature from the release build workflow"; exit 1; }
gh attestation verify "oci://$ref" --repo "${GITHUB_REPOSITORY:-craftsman-apps/ambit}" \
  --signer-workflow "${GITHUB_REPOSITORY:-craftsman-apps/ambit}/.github/workflows/release-build.yml" \
  --source-ref "refs/tags/v$tag" --bundle-from-oci > /dev/null \
  || { echo "::error::$ref has no build-provenance attestation from the release build workflow"; exit 1; }
echo "ok: $ref has a valid signature and build provenance"
