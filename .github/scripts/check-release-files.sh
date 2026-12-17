#!/usr/bin/env bash
# The release check of the files of a release (release.yml, job supply-chain-check). Usage: check-release-files.sh <dir> <tag>.
# <dir> holds the files of the draft release. It fails unless the folder has exactly the 18 release files and one
# <file>.sigstore.json for each, every SBOM is an SPDX document, checksums.txt lists and matches the CLI archives and
# their SBOMs, and each file has build provenance signed by release-build.yml on this tag: online (GitHub's attestation store) and
# from the uploaded .sigstore.json (--bundle).
set -euo pipefail
dir=${1:?usage: check-release-files.sh <dir> <tag>}
tag=${2:?usage: check-release-files.sh <dir> <tag>}
v=${tag#v}
repo=${GITHUB_REPOSITORY:-craftsman-apps/ambit}
signer="$repo/.github/workflows/release-build.yml"

archives=(ambit_linux_amd64.tar.gz ambit_linux_arm64.tar.gz ambit_darwin_amd64.tar.gz ambit_darwin_arm64.tar.gz ambit_windows_amd64.zip ambit_windows_arm64.zip)
files=("${archives[@]}")
for a in "${archives[@]}"; do files+=("$a.sbom.json"); done
files+=(checksums.txt "ambit-console_${v}_linux_amd64.sbom.json" "ambit-console_${v}_linux_arm64.sbom.json" crds.yaml quickstart.yaml kind-cluster.yaml)
want=$(for f in "${files[@]}"; do printf '%s\n%s\n' "$f" "$f.sigstore.json"; done | LC_ALL=C sort)
have=$(cd "$dir" && find . -type f | sed 's|^\./||' | LC_ALL=C sort)
if [ "$want" != "$have" ]; then
  echo "::error::the release files are not the expected 18 files with one .sigstore.json each"
  diff <(echo "$want") <(echo "$have") || true
  exit 1
fi

for f in "${files[@]}"; do
  case "$f" in *.sbom.json) jq -e '.spdxVersion' "$dir/$f" > /dev/null || { echo "::error::$f is not an SPDX document"; exit 1; } ;; esac
done
for a in "${archives[@]}"; do
  if ! { grep -q " $a$" "$dir/checksums.txt" && grep -q " $a.sbom.json$" "$dir/checksums.txt"; }; then
    echo "::error::checksums.txt has no line for $a or its SBOM"; exit 1
  fi
done
if command -v sha256sum > /dev/null; then sum=(sha256sum --check --strict); else sum=(shasum -a 256 --check --strict); fi
(cd "$dir" && "${sum[@]}" checksums.txt > /dev/null) || { echo "::error::a file does not match checksums.txt"; exit 1; }

# verify <file> [more gh arguments]: the attestation verifies AND one of its subjects has the name of the file, so a file
# cannot pass under another file's name (one attestation covers all files).
verify() {
  local f=$1 out; shift
  out=$(gh attestation verify "$dir/$f" "$@" --repo "$repo" --signer-workflow "$signer" --source-ref "refs/tags/$tag" --format json) || return 1
  printf '%s' "$out" | jq -e --arg n "$f" 'any(.[]; any((.verificationResult.statement.subject // [])[]; .name == $n))' > /dev/null
}
for f in "${files[@]}"; do
  verify "$f" || { echo "::error::$f has no build provenance from $signer on $tag, or the attestation names another file"; exit 1; }
  verify "$f" --bundle "$dir/$f.sigstore.json" || { echo "::error::$f.sigstore.json does not verify $f against $signer on $tag"; exit 1; }
done
echo "ok: ${#files[@]} files, each with an SBOM where needed, a verified .sigstore.json and build provenance from $signer on $tag"
