#!/usr/bin/env bash
# The release check of the console image (release.yml, job supply-chain-check): the SBOM, the build provenance, the
# GitHub attestation and the cosign signature of the image the build workflow pushed. Usage: check-image.sh <image repository> <digest> [<tag>].
# The image is found by its digest, never by its tag: a tag can move after the release, and a re-run of the check must
# look at the image that this release built. An empty or malformed digest fails; there is no fallback to the tag.
# With a third argument, <tag>, the public tag must also point to that digest (customers pull the tag).
set -euo pipefail
repo=${1:?usage: check-image.sh <image repository> <digest> [<tag>]}
digest=${2:-}
tag=${3:-}
if [[ ! $digest =~ ^sha256:[0-9a-f]{64}$ ]]; then
  echo "::error::the build workflow gave no valid image digest ('$digest'); the image is not checked by tag"
  exit 1
fi
img="$repo@$digest"
if [ -n "$tag" ]; then
  got=$("$(dirname "$0")/oci-digest.sh" "$repo" "$tag") || exit 1
  [ "$got" = "$digest" ] || { echo "::error::$repo:$tag points to $got, not to the verified $digest"; exit 1; }
fi
for k in SBOM Provenance; do
  docker buildx imagetools inspect "$img" --format "{{ json .$k }}" | jq -e '(."linux/amd64" | length > 0) and (."linux/arm64" | length > 0)' > /dev/null \
    || { echo "::error::$img has no $k for both platforms"; exit 1; }
done
cosign verify "$img" \
  --certificate-identity-regexp '^https://github.com/craftsman-apps/ambit/\.github/workflows/release-build\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com > /dev/null \
  || { echo "::error::$img has no valid cosign signature from the release build workflow"; exit 1; }
gh attestation verify "oci://$img" --repo "${GITHUB_REPOSITORY:-craftsman-apps/ambit}" \
  --signer-workflow "${GITHUB_REPOSITORY:-craftsman-apps/ambit}/.github/workflows/release-build.yml" \
  --bundle-from-oci > /dev/null \
  || { echo "::error::$img has no build-provenance attestation from the release build workflow"; exit 1; }
echo "ok: $img has an SBOM and provenance for both platforms, a valid signature and an attestation"
