#!/usr/bin/env bash
# The digest that a tag of a public GHCR repository points to (anonymous pull). Usage: oci-digest.sh <ghcr.io/owner/name> <tag>.
# The release check uses it to prove that the public version tag is the object that was verified by digest.
set -euo pipefail
ref=${1:?usage: oci-digest.sh <registry/path> <tag>}
tag=${2:?usage: oci-digest.sh <registry/path> <tag>}
host=${ref%%/*}
path=${ref#*/}
token=$(curl -fsS "https://$host/token?scope=repository:$path:pull" | jq -er .token)
accept='application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json'
digest=$(curl -fsSI -H "Authorization: Bearer $token" -H "Accept: $accept" "https://$host/v2/$path/manifests/$tag" \
  | tr -d '\r' | awk -F': ' 'tolower($1) == "docker-content-digest" { print $2 }')
[[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || { echo "::error::$ref:$tag has no digest in the registry ('$digest')" >&2; exit 1; }
echo "$digest"
