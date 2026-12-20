#!/usr/bin/env bash
# Render the chart archive with the default values and test/scan/values-all.yaml, write the
# expected rendered resources for the Kubescape report check, and scan both renders with
# Kubescape (NSA and MITRE). Every render is attempted even when one fails; failures are
# recorded and the script exits non-zero after the loop.
#
# Usage: kubescape-scan.sh <chart-archive> <results-dir> <cache-dir> <work-dir>
set -uo pipefail
chart_path=${1:-}
results=${2:-}
cache=${3:-}
work=${4:-}
[ -n "$chart_path" ] && [ -n "$results" ] && [ -n "$cache" ] && [ -n "$work" ] || {
  echo "usage: kubescape-scan.sh <chart-archive> <results-dir> <cache-dir> <work-dir>" >&2
  exit 2
}
[ -f "$chart_path" ] || { echo "::error::chart archive is missing: $chart_path" >&2; exit 1; }
if python3 -c 'import yaml' >/dev/null 2>&1; then
  yaml_python=(python3)
elif command -v uv >/dev/null 2>&1; then
  yaml_python=(uv run --no-project --with pyyaml==6.0.3 python)
else
  echo "::error::PyYAML is required (python3 with yaml or uv)" >&2
  exit 1
fi

case "$results" in /*) results_abs=$results ;; *) results_abs="$PWD/$results" ;; esac
case "$work" in /*) work_abs=$work ;; *) work_abs="$PWD/$work" ;; esac
renders="$work_abs/kubescape-renders"
mkdir -p "$renders/chart" "$renders/default" "$renders/all" "$cache" "$results_abs"
chmod 0777 "$cache" "$results_abs"
tar -xzf "$chart_path" -C "$renders/chart" || { echo "::error::cannot extract chart archive $chart_path" >&2; exit 1; }
chart_dir="$renders/chart/ambit"
[ -d "$chart_dir" ] || { echo "::error::chart archive has no ambit directory" >&2; exit 1; }
helm template ambit "$chart_dir" -n ambit-system > "$renders/default/manifest.yaml" \
  || { echo "::error::helm template (default) failed" >&2; exit 1; }
helm template ambit "$chart_dir" -n ambit-system -f test/scan/values-all.yaml > "$renders/all/manifest.yaml" \
  || { echo "::error::helm template (values-all) failed" >&2; exit 1; }

failures=()
for values in default all; do
  if ! "${yaml_python[@]}" .github/scripts/chart-images-parse.py resources \
      "$renders/$values/manifest.yaml" > "$results_abs/kubescape-expected-$values.json"; then
    echo "::error::cannot list expected resources for $values render"
    failures+=("expected $values")
    continue
  fi
  # Run as the runner user: Kubescape writes its JSON with mode 0600, and the
  # artifact upload runs as the runner user.
  if ! docker run --rm --network host --user "$(id -u):$(id -g)" -e HOME=/tmp \
    -v "$renders/$values:/scan:ro" \
    -v "$results_abs:/out" \
    -v "$cache:/cache" \
    quay.io/kubescape/kubescape-cli:v4.0.21@sha256:d10c4ead8317bba10834e42cbbb40d1939c55359846eafc95d0bc2cb1ca7fb2e \
    scan framework nsa,mitre /scan --format json --output "/out/kubescape-$values.json" \
    --cache-dir /cache; then
    echo "::error::Kubescape failed for the $values render"
    failures+=("kubescape $values")
  fi
done
if [ "${#failures[@]}" -gt 0 ]; then
  echo "FAIL kubescape-scan: ${#failures[@]} failure(s): ${failures[*]}" >&2
  exit 1
fi
exit 0
