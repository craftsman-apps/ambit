#!/usr/bin/env bash
# Tests of check-chart.sh with a stub `cosign` and a stub `gh`. The stub registry knows one chart, by digest only;
# the tag has "moved" to another one. Nothing touches a network.
set -uo pipefail
cd "$(dirname "$0")/../.."
fails=0
W=$(mktemp -d) || exit 1; trap 'rm -rf "$W"' EXIT
mkdir "$W/bin"
GOOD=sha256:$(printf 'c%.0s' {1..64}); MOVED=sha256:$(printf 'd%.0s' {1..64})
REPO=ghcr.io/craftsman-apps/charts/ambit
export GOOD MOVED W REPO
# cosign: signed only $GOOD, and only for the identity of release-build.yml. gh: attested only $GOOD, signer release-build.yml.
cat > "$W/bin/cosign" <<'EOF2'
#!/bin/sh
echo "$2" >> "$W/refs"
case "$*" in *"--certificate-identity https://github.com/craftsman-apps/ambit/.github/workflows/release-build.yml@refs/tags/v0.9.0 "*) ;; *) echo "wrong identity: $*" >&2; exit 1 ;; esac
case "$*" in *"--certificate-github-workflow-repository craftsman-apps/ambit"*"--certificate-github-workflow-trigger push"*) ;; *) echo "no repository or trigger check: $*" >&2; exit 1 ;; esac
[ "$2" = "$REPO@$GOOD" ] || { echo "no signature for $2" >&2; exit 1; }
EOF2
cat > "$W/bin/gh" <<'EOF2'
#!/bin/sh
echo "${3#oci://}" >> "$W/refs"
case "$*" in *"--signer-workflow craftsman-apps/ambit/.github/workflows/release-build.yml"*) ;; *) echo "wrong signer: $*" >&2; exit 1 ;; esac
case "$*" in *"--source-ref refs/tags/v0.9.0"*) ;; *) echo "no source ref: $*" >&2; exit 1 ;; esac
[ "$3" = "oci://$REPO@$GOOD" ] || { echo "no attestation for $3" >&2; exit 1; }
EOF2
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

run() { : > "$W/refs"; PATH="$W/bin:$PATH" .github/scripts/check-chart.sh "$@" > "$W/out" 2>&1; }
want() { # name expected-exit
  local rc=$?
  [ "$rc" = "$2" ] && echo "ok   $1" || { echo "FAIL $1: exit $rc, want $2"; cat "$W/out"; fails=$((fails + 1)); }
}
run "$REPO" "$GOOD" 0.9.0; want "the signed and attested digest passes" 0
grep -qv "@$GOOD" "$W/refs" && { echo "FAIL a reference without the digest was used"; fails=$((fails + 1)); }
run "$REPO" "$GOOD" 0.9.0; want "the tag that points to the digest passes" 0
run "$REPO" "$GOOD" moved-tag; want "a tag that points to another digest fails" 1
run "$REPO" "$MOVED" 0.9.0; want "another digest (the tag moved) fails" 1
run "$REPO" "" 0.9.0; want "an empty digest fails" 1
[ ! -s "$W/refs" ] || { echo "FAIL an empty digest still called the registry: $(cat "$W/refs")"; fails=$((fails + 1)); }
run "$REPO" "0.9.0" 0.9.0; want "a tag in place of a digest fails" 1
run "$REPO"; want "a missing digest argument fails" 1
run "$REPO" "$GOOD"; want "a missing version argument fails" 1
# A chart with a signature but no attestation fails.
printf '#!/bin/sh\necho "no attestation" >&2\nexit 1\n' > "$W/bin/gh"
run "$REPO" "$GOOD" 0.9.0; want "a missing attestation fails" 1
[[ $fails == 0 ]] && echo "PASS check-chart_test" || exit 1
