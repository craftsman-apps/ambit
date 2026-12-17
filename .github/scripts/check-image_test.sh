#!/usr/bin/env bash
# Tests of check-image.sh with a stub `docker buildx imagetools` and a stub `cosign`. The stub registry knows one image,
# by digest only; the tag has "moved" to another image. Nothing touches a network.
set -uo pipefail
cd "$(dirname "$0")/../.."
fails=0
W=$(mktemp -d) || exit 1; trap 'rm -rf "$W"' EXIT
mkdir "$W/bin"
GOOD=sha256:$(printf 'a%.0s' {1..64}); MOVED=sha256:$(printf 'b%.0s' {1..64})
REPO=ghcr.io/craftsman-apps/ambit-console
export GOOD MOVED W
# The registry: only $GOOD has records and a signature. Every reference the script uses is logged to $W/refs.
cat > "$W/bin/docker" <<'EOF2'
#!/bin/sh
echo "$4" >> "$W/refs"
[ "$4" = "$REPO@$GOOD" ] || { echo "not found: $4" >&2; exit 1; }
echo '{"linux/amd64":{"SPDX":{}},"linux/arm64":{"SPDX":{}}}'
EOF2
cat > "$W/bin/cosign" <<'EOF2'
#!/bin/sh
echo "$2" >> "$W/refs"
[ "$2" = "$REPO@$GOOD" ] || { echo "no signature for $2" >&2; exit 1; }
EOF2
# gh: only $GOOD has an attestation. The reference is "oci://<repo>@<digest>"; the signer must be the build workflow.
cat > "$W/bin/gh" <<'EOF2'
#!/bin/sh
echo "${3#oci://}" >> "$W/refs"
case "$*" in *"--signer-workflow craftsman-apps/ambit/.github/workflows/release-build.yml"*) ;; *) echo "wrong signer: $*" >&2; exit 1 ;; esac
case "$*" in *"--source-ref refs/tags/v0.9.0"*) ;; *) echo "no source ref: $*" >&2; exit 1 ;; esac
[ "$3" = "oci://$REPO@$GOOD" ] || { echo "no attestation for $3" >&2; exit 1; }
EOF2
# curl: the registry token and the manifest headers. The tag 0.9.0 points to $GOOD; the tag moved-tag to $MOVED.
cat > "$W/bin/curl" <<'EOF2'
#!/bin/sh
case "$*" in
  *"/token?"*) echo '{"token":"t"}' ;;
  *"/manifests/0.9.0") printf 'HTTP/2 200\r\ndocker-content-digest: %s\r\n' "$GOOD" ;;
  *"/manifests/moved-tag") printf 'HTTP/2 200\r\ndocker-content-digest: %s\r\n' "$MOVED" ;;
  *) exit 22 ;;
esac
EOF2
chmod +x "$W/bin"/*
export REPO

run() { : > "$W/refs"; PATH="$W/bin:$PATH" .github/scripts/check-image.sh "$@" > "$W/out" 2>&1; }
want() { # name expected-exit
  local rc=$?
  [ "$rc" = "$2" ] && echo "ok   $1" || { echo "FAIL $1: exit $rc, want $2"; cat "$W/out"; fails=$((fails + 1)); }
}
run "$REPO" "$GOOD" 0.9.0; want "the right digest passes" 0
grep -qv "@$GOOD" "$W/refs" && { echo "FAIL a reference without the digest was used"; fails=$((fails + 1)); }
# The signature is there but the attestation is not: the check fails.
mv "$W/bin/gh" "$W/bin/gh.ok"; printf '#!/bin/sh\necho "no attestation" >&2\nexit 1\n' > "$W/bin/gh"; chmod +x "$W/bin/gh"
run "$REPO" "$GOOD" 0.9.0; want "a missing attestation fails" 1
mv "$W/bin/gh.ok" "$W/bin/gh"
run "$REPO" "$GOOD" 0.9.0; want "the tag that points to the digest passes" 0
run "$REPO" "$GOOD" moved-tag; want "a tag that points to another digest fails" 1
run "$REPO" "$GOOD" no-such-tag; want "a tag that is not in the registry fails" 1
run "$REPO" "$MOVED" 0.9.0; want "another digest (the tag moved) fails" 1
run "$REPO" "" 0.9.0; want "an empty digest fails" 1
[ ! -s "$W/refs" ] || { echo "FAIL an empty digest still called the registry: $(cat "$W/refs")"; fails=$((fails + 1)); }
run "$REPO" "0.8.0"; want "a tag in place of a digest fails" 1
[ ! -s "$W/refs" ] || { echo "FAIL a tag was looked up"; fails=$((fails + 1)); }
run "$REPO"; want "a missing digest argument fails" 1
run "$REPO" "$GOOD"; want "a missing version argument fails" 1
[[ $fails == 0 ]] && echo "PASS check-image_test" || exit 1
