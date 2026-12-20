#!/usr/bin/env bash
# Scan every image/platform target of scan-results/targets.txt with Trivy or Grype.
#
# Targets are lines "image<TAB>platform<TAB>child-manifest-digest". The scanner receives
# repository@<child-digest> for the exact platform manifest (verified by image-digest.py), not
# the multi-platform index. Every target is attempted even when one fails; failures are recorded
# and the script exits non-zero after the loop.
#
# Usage: scan-targets.sh <trivy|grype> <results-dir> <cache-dir> <targets-file>
set -uo pipefail
tool=${1:-}
results=${2:-}
cache=${3:-}
targets_file=${4:-}
[ -n "$tool" ] && [ -n "$results" ] && [ -n "$cache" ] && [ -n "$targets_file" ] || {
  echo "usage: scan-targets.sh <trivy|grype> <results-dir> <cache-dir> <targets-file>" >&2
  exit 2
}
case "$tool" in trivy|grype) ;; *) echo "scan-targets: unknown tool: $tool" >&2; exit 2 ;; esac
[ -s "$targets_file" ] || { echo "::error::no scan targets in $targets_file"; exit 1; }
case "$results" in /*) results_abs=$results ;; *) results_abs="$PWD/$results" ;; esac
case "$cache" in /*) cache_abs=$cache ;; *) cache_abs="$PWD/$cache" ;; esac
mkdir -p "$cache_abs" "$results_abs/trivy" "$results_abs/grype"
chmod 0777 "$cache_abs" "$results_abs/trivy" "$results_abs/grype"

i=0
failures=()
while IFS=$'\t' read -r image platform child; do
  [ -n "$image" ] || continue
  if [ -z "$platform" ] || [ -z "$child" ]; then
    echo "scan-targets: malformed target line: $image $platform $child" >&2
    exit 1
  fi
  i=$((i + 1))
  base=$(printf '%s' "$image" | sed -E 's#^.*/##; s#@sha256:#-#; s#:.*##')
  plat=$(printf '%s' "$platform" | tr '/' '-')
  name=$(printf '%02d-%s-%s' "$i" "$base" "$plat")
  repo=${image%@*}
  scan_ref="${repo}@${child}"
  case "$tool" in
    trivy)
      insecure=()
      case "$image" in localhost:5000/*) insecure=(--insecure) ;; esac
      if ! docker run --rm --network host \
        -v "$results_abs/trivy:/out" \
        -v "$PWD/security:/security:ro" \
        -v "$cache_abs:/cache" \
        aquasec/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36 \
        image ${insecure[@]+"${insecure[@]}"} --quiet --no-progress --platform "$platform" --cache-dir /cache \
        --format json --vex /security/ambit.openvex.json --scanners vuln --show-suppressed \
        --output "/out/$name.json" "$scan_ref"; then
        echo "::error::Trivy failed for $scan_ref ($platform)"
        failures+=("trivy $scan_ref $platform")
      fi
      ;;
    grype)
      envs=(-e GRYPE_DB_CACHE_DIR=/cache -e GRYPE_CHECK_FOR_APP_UPDATE=false)
      case "$image" in
        localhost:5000/*)
          envs+=(-e GRYPE_REGISTRY_INSECURE_USE_HTTP=true -e GRYPE_REGISTRY_INSECURE_SKIP_TLS_VERIFY=true) ;;
      esac
      if ! docker run --rm --network host "${envs[@]}" \
        -v "$results_abs/grype:/out" \
        -v "$cache_abs:/cache" \
        anchore/grype:v0.122.1@sha256:661583704a253c0448ed63998b5ea2cd9d5a76ee71eedc4aed439b8ce3e93a1c \
        -q --platform "$platform" -o json --file "/out/$name.json" "$scan_ref"; then
        echo "::error::Grype failed for $scan_ref ($platform)"
        failures+=("grype $scan_ref $platform")
      fi
      ;;
  esac
done < "$targets_file"

if [ "${#failures[@]}" -gt 0 ]; then
  echo "FAIL scan-targets: $tool failed for ${#failures[@]} target(s):" >&2
  printf '  %s\n' "${failures[@]}" >&2
  exit 1
fi
exit 0
