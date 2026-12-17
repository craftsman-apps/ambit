#!/usr/bin/env bash
# Tests of check-release-files.sh on a fixture folder of release files and a stub `gh` that records each attestation check.
# Nothing touches a network.
set -uo pipefail
cd "$(dirname "$0")/../.."
fails=0
W=$(mktemp -d) || exit 1; trap 'rm -rf "$W"' EXIT
mkdir "$W/bin"
export W GITHUB_REPOSITORY=craftsman-apps/ambit
# gh: logs "<file> online|offline", fails for the file named in $BAD (online, or offline when $BAD_OFFLINE is set), and fails when
# the signer is not release-build.yml or the source ref is not the tag.
cat > "$W/bin/gh" <<'EOF2'
#!/bin/bash
f=$(basename "$3"); mode=online; case "$*" in *--bundle*) mode=offline ;; esac
echo "$f $mode" >> "$W/calls"
case "$*" in *"--signer-workflow craftsman-apps/ambit/.github/workflows/release-build.yml"*) ;; *) echo "wrong signer: $*" >&2; exit 1 ;; esac
case "$*" in *"--source-ref refs/tags/v0.9.0"*) ;; *) echo "wrong source ref: $*" >&2; exit 1 ;; esac
name=$f; [ "$f" = "${SWAPPED:-}" ] && name=other-file.txt
[ "$f" = "${BAD:-}" ] && { [ "$mode" = online ] || [ -n "${BAD_OFFLINE:-}" ]; } && { echo "no attestation for $f" >&2; exit 1; }
printf '[{"verificationResult":{"statement":{"subject":[{"name":"%s","digest":{"sha256":"x"}}]}}}]\n' "$name"
exit 0
EOF2
chmod +x "$W/bin/gh"
V=0.9.0
make_dir() { # make_dir <dir>: a complete release
  local d=$1 a
  rm -rf "$d"; mkdir -p "$d"
  for a in ambit_linux_amd64.tar.gz ambit_linux_arm64.tar.gz ambit_darwin_amd64.tar.gz ambit_darwin_arm64.tar.gz ambit_windows_amd64.zip ambit_windows_arm64.zip; do
    echo "archive $a" > "$d/$a"; echo '{"spdxVersion":"SPDX-2.3"}' > "$d/$a.sbom.json"
  done
  for p in amd64 arm64; do echo '{"spdxVersion":"SPDX-2.3"}' > "$d/ambit-console_${V}_linux_$p.sbom.json"; done
  for f in crds.yaml quickstart.yaml kind-cluster.yaml; do echo "x: $f" > "$d/$f"; done
  (cd "$d" && shasum -a 256 ambit_* > checksums.txt)
  for f in "$d"/*; do cp "$d/checksums.txt" "$f.sigstore.json" 2> /dev/null; done
}
run() { : > "$W/calls"; PATH="$W/bin:$PATH" .github/scripts/check-release-files.sh "$@" > "$W/out" 2>&1; }
want() { # name expected-exit
  local rc=$?
  [ "$rc" = "$2" ] && echo "ok   $1" || { echo "FAIL $1: exit $rc, want $2"; cat "$W/out"; fails=$((fails + 1)); }
}
D=$W/rel
make_dir "$D"; run "$D" v$V; want "a complete release passes" 0
[ "$(wc -l < "$W/calls")" -eq 36 ] || { echo "FAIL expected 18 online and 18 offline checks, got $(wc -l < "$W/calls")"; fails=$((fails + 1)); }
for f in crds.yaml ambit_windows_arm64.zip checksums.txt; do
  grep -q "^$f online$" "$W/calls" && grep -q "^$f offline$" "$W/calls" || { echo "FAIL $f was not checked online and offline"; fails=$((fails + 1)); }
done

make_dir "$D"; rm "$D/ambit_linux_amd64.tar.gz.sigstore.json"; run "$D" v$V; want "a missing .sigstore.json fails" 1
make_dir "$D"; rm "$D/crds.yaml" "$D/crds.yaml.sigstore.json"; run "$D" v$V; want "a missing quick-start file fails" 1
make_dir "$D"; rm "$D/ambit-console_${V}_linux_arm64.sbom.json"; run "$D" v$V; want "a missing image SBOM fails" 1
make_dir "$D"; echo x > "$D/extra.txt"; run "$D" v$V; want "an extra file fails" 1
make_dir "$D"; echo '{}' > "$D/ambit_darwin_arm64.tar.gz.sbom.json"; run "$D" v$V; want "an SBOM that is not SPDX fails" 1
make_dir "$D"; echo tampered > "$D/ambit_linux_arm64.tar.gz"; run "$D" v$V; want "a file that does not match checksums.txt fails" 1
make_dir "$D"; grep -v 'ambit_linux_arm64.tar.gz.sbom.json' "$D/checksums.txt" > "$W/c"; cp "$W/c" "$D/checksums.txt"; run "$D" v$V; want "checksums.txt without the line of an SBOM fails" 1
make_dir "$D"; BAD=quickstart.yaml run "$D" v$V; want "a file with no attestation fails" 1
make_dir "$D"; BAD=ambit_linux_amd64.tar.gz BAD_OFFLINE=1 run "$D" v$V; want "a .sigstore.json that does not verify fails" 1
make_dir "$D"; SWAPPED=crds.yaml run "$D" v$V; want "a file whose attestation names another file fails" 1
make_dir "$D"; run "$D" v0.9.1; want "another tag (the source ref differs) fails" 1
run "$D"; want "a missing tag argument fails" 1
[[ $fails == 0 ]] && echo "PASS check-release-files_test" || exit 1
