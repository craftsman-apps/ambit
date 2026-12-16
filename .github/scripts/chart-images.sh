#!/usr/bin/env bash
# Print every image that charts/ambit installs or starts at run time, one per line, by
# repository@sha256:<digest>.
#
# Renders the chart with the default values and with test/scan/values-all.yaml (every optional
# component that renders an image). Besides the image: fields of the renders, it adds the images
# the agentgateway controller and the ToolHive operator start at run time, read from the env of
# their rendered Deployments, and the console image of this run (CONSOLE_IMAGE, repo@sha256:...).
# An image without a digest is resolved through the registry (image-digest.py); a reference
# that cannot be resolved to a digest fails the script.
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

console_image=${CONSOLE_IMAGE:-}
[ -n "$console_image" ] || die "CONSOLE_IMAGE is required (repo@sha256:<64 hex>)"
case "$console_image" in
  *@sha256:*) ;;
  *) die "CONSOLE_IMAGE must be repository@sha256:<64 hex>, not a tag: $console_image" ;;
esac
console_repo=${console_image%@*}
console_digest=${console_image#*@}
[[ $console_digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "CONSOLE_IMAGE has no valid sha256 digest: $console_image"
last=${console_repo##*/}
if [[ $last == *:* ]]; then console_repo=${console_repo%:*}; fi
console_ref="$console_repo@$console_digest"

# extract MODE FILE:
#  images   every image: value of a rendered manifest (one per line)
#  runtime  runtime images from the subcharts' Deployment env
#  first    the first image: value (for the console Deployment)
extract() {
  python3 - "$1" "$2" <<'PY'
import re
import sys

mode = sys.argv[1]
text = open(sys.argv[2], encoding="utf-8").read()
image_re = re.compile(r'^[ \t]*(?:-[ \t]+)?image:[ \t]*(.+?)[ \t]*$', re.M)
def clean(value):
    value = value.strip()
    if len(value) >= 2 and value[0] in "\"'" and value[-1] == value[0]:
        value = value[1:-1]
    value = value.split(" #", 1)[0].strip()
    return value
images = []
for match in image_re.finditer(text):
    ref = clean(match.group(1))
    if not ref:
        continue
    if mode == "first":
        print(ref)
        sys.exit(0)
    images.append(ref)

if mode == "images":
    for ref in images:
        print(ref)
    sys.exit(0)

# mode == "runtime": Deployment env names with an image value.
env_re = re.compile(
    r'^[ \t]*-[ \t]+name:[ \t]*"?([A-Z0-9_]+)"?[ \t]*\n[ \t]+value:[ \t]*(?:"([^"\n]*)"|\'([^\'\n]*)\'|([^#\s\n]+))',
    re.M,
)
env = {}
for match in env_re.finditer(text):
    key = match.group(1)
    value = next(g for g in match.groups()[1:] if g is not None)
    env[key] = value.strip()

def repo_tag(ref):
    repo, _, digest = ref.partition("@")
    if digest:
        return repo, None
    last = repo.rsplit("/", 1)[-1]
    if ":" in last:
        repo, tag = repo.rsplit(":", 1)
        return repo, tag
    return repo, None

if env.get("AGW_PROXY_IMAGE_REPOSITORY"):
    registry = env.get("AGW_PROXY_IMAGE_REGISTRY", "")
    repository = env["AGW_PROXY_IMAGE_REPOSITORY"]
    tag = env.get("AGW_PROXY_IMAGE_TAG", "")
    if not registry:
        controller = next((r for r in images if repo_tag(r)[0].rsplit("/", 1)[-1] == "controller"), "")
        first = controller.split("/", 1)[0]
        if "/" in controller and ("." in first or ":" in first):
            registry = first
    if not tag:
        controller = next((r for r in images if repo_tag(r)[0].rsplit("/", 1)[-1] == "controller"), "")
        tag = repo_tag(controller)[1] or ""
    if not tag:
        print("chart-images: cannot determine the agentgateway data plane tag", file=sys.stderr)
        sys.exit(1)
    ref = (registry + "/" if registry else "") + repository + ":" + tag
    print(ref)

for key in ("TOOLHIVE_RUNNER_IMAGE", "VMCP_IMAGE", "TOOLHIVE_REGISTRY_API_IMAGE"):
    if env.get(key):
        print(env[key])
PY
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

if [ -n "${CHART_IMAGES_RENDER_DEFAULT:-}" ] || [ -n "${CHART_IMAGES_RENDER_ALL:-}" ]; then
  [ -n "${CHART_IMAGES_RENDER_DEFAULT:-}" ] && [ -n "${CHART_IMAGES_RENDER_ALL:-}" ] \
    || die "set both CHART_IMAGES_RENDER_DEFAULT and CHART_IMAGES_RENDER_ALL"
  [ -n "${CHART_IMAGES_CONSOLE_RENDERED:-}" ] \
    || die "CHART_IMAGES_CONSOLE_RENDERED is required with recorded renders"
  default_render=$CHART_IMAGES_RENDER_DEFAULT
  all_render=$CHART_IMAGES_RENDER_ALL
  console_rendered=$CHART_IMAGES_CONSOLE_RENDERED
else
  command -v helm >/dev/null || die "helm is required"
  helm template ambit charts/ambit -n ambit-system > "$tmp/default.yaml"
  helm template ambit charts/ambit -n ambit-system -f test/scan/values-all.yaml > "$tmp/all.yaml"
  helm template ambit charts/ambit -n ambit-system --show-only templates/console/deployment.yaml > "$tmp/console.yaml"
  default_render=$tmp/default.yaml
  all_render=$tmp/all.yaml
  console_rendered=$(extract first "$tmp/console.yaml")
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

out=$tmp/images.txt
: > "$out"
for rendered in "$default_render" "$all_render"; do
  while IFS= read -r ref; do
    [ -n "$ref" ] || continue
    ref=${ref#"${ref%%[![:space:]]*}"}
    ref=${ref%"${ref##*[![:space:]]}"}
    # The console image of the run replaces every console image the chart renders.
    ref_repo=${ref%@*}
    ref_last=${ref_repo##*/}
    if [[ $ref_last == *:* ]]; then ref_repo=${ref_repo%:*}; fi
    if [ "$ref" = "$console_rendered" ] || [ "$ref_repo" = "$console_rendered_repo" ]; then
      continue
    fi
    if [[ $ref == *@* ]]; then
      repo=${ref%@*}
      digest=${ref#*@}
      [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "image has no valid sha256 digest: $ref"
      last=${repo##*/}
      if [[ $last == *:* ]]; then repo=${repo%:*}; fi
      printf '%s@%s\n' "$repo" "$digest" >> "$out"
    else
      repo=${ref%:*}
      [ "$repo" != "$ref" ] || die "image has no tag or digest: $ref"
      tag=${ref##*:}
      [ -n "$tag" ] || die "image has an empty tag: $ref"
      digest=$(resolve_digest "$ref")
      printf '%s@%s\n' "$repo" "$digest" >> "$out"
    fi
  done < <(extract images "$rendered")
  while IFS= read -r ref; do
    [ -n "$ref" ] || continue
    if [[ $ref == *@sha256:* ]]; then
      repo=${ref%@*}
      digest=${ref#*@}
      [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "runtime image has no valid sha256 digest: $ref"
      last=${repo##*/}
      if [[ $last == *:* ]]; then repo=${repo%:*}; fi
      printf '%s@%s\n' "$repo" "$digest" >> "$out"
    else
      repo=${ref%:*}
      [ "$repo" != "$ref" ] || die "runtime image has no tag or digest: $ref"
      tag=${ref##*:}
      [ -n "$tag" ] || die "runtime image has an empty tag: $ref"
      digest=$(resolve_digest "$ref")
      printf '%s@%s\n' "$repo" "$digest" >> "$out"
    fi
  done < <(extract runtime "$rendered")
done
printf '%s\n' "$console_ref" >> "$out"

sort -u "$out" > "$tmp/sorted.txt"
while IFS= read -r line; do
  [[ $line =~ ^.+@sha256:[0-9a-f]{64}$ ]] || die "image is not repository@sha256:<64 hex>: $line"
  printf '%s\n' "$line"
done < "$tmp/sorted.txt"
