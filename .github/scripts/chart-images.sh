#!/usr/bin/env bash
# Print every image that charts/ambit installs or starts at run time, one per line, by
# repository@sha256:<digest>.
#
# Renders the chart (CHART_PATH, default charts/ambit; a chart archive or directory) with the
# default values and with test/scan/values-all.yaml (every optional component that renders an
# image). Besides the image: fields of the renders, it adds the images the agentgateway
# controller and the ToolHive operator start at run time, read from the env of their rendered
# Deployments, and the console image of this run (CONSOLE_IMAGE, repo@sha256:...). An image
# without a digest is resolved through the registry (image-digest.py); a reference that cannot
# be resolved to a digest fails the script. The rendered manifests are parsed structurally
# (PyYAML via chart-images-parse.py), so flow-style and block-style YAML are both read.
#
#   CONSOLE_IMAGE=ghcr.io/craftsman-apps/ambit-console@sha256:<digest> .github/scripts/chart-images.sh
#
# For the unit test, CHART_IMAGES_RENDER_DEFAULT and CHART_IMAGES_RENDER_ALL can point at
# recorded helm template output and CHART_IMAGES_CONSOLE_RENDERED at the console image in it;
# IMAGE_DIGEST_CMD can override the digest resolver.
set -euo pipefail
cd "$(dirname "$0")/../.."
root=$PWD

die() { echo "chart-images: $*" >&2; exit 1; }

require_digests=0
case "${CHART_RELEASE:-}" in true|1|yes) require_digests=1 ;; esac
while [ $# -gt 0 ]; do
  case "$1" in
    --require-digests) require_digests=1; shift ;;
    *) die "unknown argument: $1" ;;
  esac
done
console_image=${CONSOLE_IMAGE:-}
[ -n "$console_image" ] || die "CONSOLE_IMAGE is required (repo@sha256:<64 hex>)"
case "$console_image" in
  *@sha256:*) ;;
  *) die "CONSOLE_IMAGE must be repository@sha256:<64 hex>, not a tag: $console_image" ;;
esac
python3 "$root/.github/scripts/image-digest.py" --validate "$console_image" \
  || die "CONSOLE_IMAGE must be a single-line repository@sha256:<64 hex> reference: $console_image"
console_repo=${console_image%@*}
console_digest=${console_image#*@}
[[ $console_digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "CONSOLE_IMAGE has no valid sha256 digest: $console_image"
last=${console_repo##*/}
if [[ $last == *:* ]]; then console_repo=${console_repo%:*}; fi
console_ref="$console_repo@$console_digest"

if python3 -c 'import yaml' >/dev/null 2>&1; then
  yaml_python=(python3)
elif command -v uv >/dev/null 2>&1; then
  yaml_python=(uv run --no-project --with pyyaml==6.0.3 python)
else
  die "PyYAML is required (python3 with yaml or uv)"
fi

# extract MODE FILE: parse the rendered manifests structurally; a failure exits non-zero.
extract() {
  "${yaml_python[@]}" "$root/.github/scripts/chart-images-parse.py" "$1" "$2"
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
chart=${CHART_PATH:-charts/ambit}

if [ -n "${CHART_IMAGES_RENDER_DEFAULT:-}" ] || [ -n "${CHART_IMAGES_RENDER_ALL:-}" ]; then
  [ -n "${CHART_IMAGES_RENDER_DEFAULT:-}" ] && [ -n "${CHART_IMAGES_RENDER_ALL:-}" ] \
    || die "set both CHART_IMAGES_RENDER_DEFAULT and CHART_IMAGES_RENDER_ALL"
  default_render=$CHART_IMAGES_RENDER_DEFAULT
  all_render=$CHART_IMAGES_RENDER_ALL
else
  command -v helm >/dev/null || die "helm is required"
  helm template ambit "$chart" -n ambit-system > "$tmp/default.yaml"
  helm template ambit "$chart" -n ambit-system -f test/scan/values-all.yaml > "$tmp/all.yaml"
  default_render=$tmp/default.yaml
  all_render=$tmp/all.yaml
fi
if [ -n "${CHART_IMAGES_CONSOLE_RENDERED:-}" ]; then
  console_rendered=$CHART_IMAGES_CONSOLE_RENDERED
else
  if ! console_rendered=$(extract console "$default_render"); then
    die "cannot read the console image from $default_render"
  fi
fi
[ -n "$console_rendered" ] || die "the console image of the render is empty"
console_rendered_repo=${console_rendered%@*}
last=${console_rendered_repo##*/}
if [[ $last == *:* ]]; then console_rendered_repo=${console_rendered_repo%:*}; fi

resolve_digest() {
  local digest
  if [ -n "${IMAGE_DIGEST_CMD:-}" ]; then
    digest=$("$IMAGE_DIGEST_CMD" "$1") || die "cannot resolve $1 to a digest"
  else
    digest=$(python3 "$root/.github/scripts/image-digest.py" "$1") || die "cannot resolve $1 to a digest"
  fi
  [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "$1 resolved to '$digest', not a sha256 digest"
  printf '%s\n' "$digest"
}

normalize_ref() {
  local ref=$1 repo digest last
  if [[ $ref == *@* ]]; then
    repo=${ref%@*}
    digest=${ref#*@}
    [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "image has no valid sha256 digest: $ref"
    last=${repo##*/}
    if [[ $last == *:* ]]; then repo=${repo%:*}; fi
    printf '%s@%s\n' "$repo" "$digest"
  else
    repo=${ref%:*}
    [ "$repo" != "$ref" ] || die "image has no tag or digest: $ref"
    [ -n "${ref##*:}" ] || die "image has an empty tag: $ref"
    if [ "$require_digests" = 1 ]; then
      die "release mode requires every chart image to be pinned by digest; found tag-only image: $ref"
    fi
    digest=$(resolve_digest "$ref")
    printf '%s@%s\n' "$repo" "$digest"
  fi
}

out=$tmp/images.txt
: > "$out"
for rendered in "$default_render" "$all_render"; do
  if ! extract images "$rendered" > "$tmp/images.refs"; then
    die "cannot extract images from $rendered"
  fi
  while IFS= read -r ref; do
    [ -n "$ref" ] || continue
    ref_repo=${ref%@*}
    ref_last=${ref_repo##*/}
    if [[ $ref_last == *:* ]]; then ref_repo=${ref_repo%:*}; fi
    if [ "$ref" = "$console_rendered" ] || [ "$ref_repo" = "$console_rendered_repo" ]; then
      continue
    fi
    normalize_ref "$ref" >> "$out"
  done < "$tmp/images.refs"

  if ! extract runtime "$rendered" > "$tmp/runtime.refs"; then
    die "cannot extract runtime images from $rendered"
  fi
  while IFS= read -r ref; do
    [ -n "$ref" ] || continue
    normalize_ref "$ref" >> "$out"
  done < "$tmp/runtime.refs"
done
printf '%s\n' "$console_ref" >> "$out"

sort -u "$out" > "$tmp/sorted.txt"
while IFS= read -r line; do
  [[ $line =~ ^.+@sha256:[0-9a-f]{64}$ ]] || die "image is not repository@sha256:<64 hex>: $line"
  printf '%s\n' "$line"
done < "$tmp/sorted.txt"
