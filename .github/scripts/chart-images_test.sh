#!/usr/bin/env bash
# Tests .github/scripts/chart-images.sh: every image of both chart renders (default and
# test/scan/values-all.yaml) and the run-time images of the subcharts are listed by digest, the
# console image of the run replaces the chart's console image, and a tag without a digest fails.
# Needs helm and the chart dependencies (charts/ambit/charts), as in the build job of ci.yml.
set -euo pipefail
cd "$(dirname "$0")/../.."
fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

fail() { echo "FAIL chart-images: $*"; fails=$((fails + 1)); }

cat > "$tmp/digest.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
python3 - "$1" <<'PY'
import hashlib
import sys
print("sha256:" + hashlib.sha256(sys.argv[1].encode()).hexdigest())
PY
EOF
cat > "$tmp/nondigest.sh" <<'EOF'
#!/usr/bin/env bash
echo v1.2.3
EOF
cat > "$tmp/fail.sh" <<'EOF'
#!/usr/bin/env bash
exit 1
EOF
chmod +x "$tmp"/*.sh

console_digest=sha256:$(printf 'a%.0s' {1..64})
console_image="ghcr.io/craftsman-apps/ambit-console@$console_digest"
export CONSOLE_IMAGE="$console_image"

if ! IMAGE_DIGEST_CMD="$tmp/digest.sh" .github/scripts/chart-images.sh > "$tmp/list" 2> "$tmp/err"; then
  fail "chart-images.sh failed: $(cat "$tmp/err")"
fi

# Every line is repository@sha256:<64 hex>, and the console image is present.
while IFS= read -r line; do
  [[ $line =~ ^.+@sha256:[0-9a-f]{64}$ ]] || fail "not name@digest: $line"
done < "$tmp/list"
grep -qxF "$console_image" "$tmp/list" || fail "the console image of the run is missing"
if grep -qF ":v26.2.0@" "$tmp/list"; then fail "a tag stayed beside a digest"; fi

# Independently collect every image of both renders: image: values plus the runtime images from
# the rendered Deployments' env, and compare with the list.
if ! python3 - "$tmp" "$console_image" "$tmp/digest.sh" <<'PY'
import hashlib
import re
import subprocess
import sys

tmp, console_image, digest_cmd = sys.argv[1:4]
console_repo = console_image.split("@")[0]
console_rendered = "ghcr.io/craftsman-apps/ambit-console:0.0.1"

def stub_digest(ref):
    return subprocess.check_output([digest_cmd, ref], text=True).strip()

expected = {console_image}
image_re = re.compile(r'^[ \t]*(?:-[ \t]+)?image:[ \t]*(.+?)[ \t]*$', re.M)
env_re = re.compile(
    r'^[ \t]*-[ \t]+name:[ \t]*"?([A-Z0-9_]+)"?[ \t]*\n[ \t]+value:[ \t]*(?:"([^"\n]*)"|\'([^\'\n]*)\'|([^#\s\n]+))',
    re.M,
)
for name, args in (
    ("default", []),
    ("all", ["-f", "test/scan/values-all.yaml"]),
):
    out = subprocess.check_output(
        ["helm", "template", "ambit", "charts/ambit", "-n", "ambit-system", *args], text=True
    )
    images = []
    for match in image_re.finditer(out):
        ref = match.group(1).strip().strip('"\'')
        images.append(ref)
        repo, _, digest = ref.partition("@")
        if digest:
            last = repo.rsplit("/", 1)[-1]
            if ":" in last:
                repo = repo.rsplit(":", 1)[0]
            expected.add(f"{repo}@{digest}")
        elif ref == console_rendered or repo.split(":", 1)[0] == console_repo:
            continue
        else:
            expected.add(repo.rsplit(":", 1)[0] + "@" + stub_digest(ref))
    env = {}
    for match in env_re.finditer(out):
        key = match.group(1)
        value = next(g for g in match.groups()[1:] if g is not None)
        env[key] = value.strip()
    if env.get("AGW_PROXY_IMAGE_REPOSITORY"):
        registry = env.get("AGW_PROXY_IMAGE_REGISTRY", "")
        tag = env.get("AGW_PROXY_IMAGE_TAG", "")
        if not tag:
            controller = next(r for r in images if r.rsplit("/", 1)[-1].split(":")[0] == "controller")
            tag = controller.rsplit(":", 1)[1]
        ref = registry + "/" + env["AGW_PROXY_IMAGE_REPOSITORY"] + ":" + tag
        expected.add(ref.rsplit(":", 1)[0] + "@" + stub_digest(ref))
    for key in ("TOOLHIVE_RUNNER_IMAGE", "VMCP_IMAGE", "TOOLHIVE_REGISTRY_API_IMAGE"):
        ref = env.get(key)
        if ref:
            expected.add(ref.rsplit(":", 1)[0] + "@" + stub_digest(ref))

got = set(line for line in open(f"{tmp}/list").read().splitlines() if line)
missing = sorted(expected - got)
extra = sorted(got - expected)
if missing or extra:
    print("missing:", missing)
    print("extra:", extra)
    sys.exit(1)
print(f"ok: {len(got)} images")
PY
then
  fail "the image list does not match every image of both renders"
fi
# Runtime images of the two subcharts are in the list.
for repo in \
  cr.agentgateway.dev/agentgateway \
  ghcr.io/stacklok/toolhive/operator \
  ghcr.io/stacklok/toolhive/proxyrunner \
  ghcr.io/stacklok/toolhive/vmcp \
  ghcr.io/stacklok/thv-registry-api; do
  grep -q "^$repo@sha256:" "$tmp/list" || fail "runtime or subchart image missing: $repo"
done

# A render with a tag that does not resolve to a digest fails.
mkdir -p "$tmp/bad"
printf 'apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: bad}\nspec:\n  template:\n    spec:\n      containers:\n        - image: example.invalid/app:latest\n' > "$tmp/bad/render.yaml"
if CHART_IMAGES_RENDER_DEFAULT="$tmp/bad/render.yaml" \
   CHART_IMAGES_RENDER_ALL="$tmp/bad/render.yaml" \
   CHART_IMAGES_CONSOLE_RENDERED="ghcr.io/craftsman-apps/ambit-console:0.0.1" \
   IMAGE_DIGEST_CMD="$tmp/fail.sh" .github/scripts/chart-images.sh > "$tmp/bad.out" 2> "$tmp/bad.err"; then
  fail "a tag that does not resolve to a digest passed"
fi
if CHART_IMAGES_RENDER_DEFAULT="$tmp/bad/render.yaml" \
   CHART_IMAGES_RENDER_ALL="$tmp/bad/render.yaml" \
   CHART_IMAGES_CONSOLE_RENDERED="ghcr.io/craftsman-apps/ambit-console:0.0.1" \
   IMAGE_DIGEST_CMD="$tmp/nondigest.sh" .github/scripts/chart-images.sh > "$tmp/bad.out" 2> "$tmp/bad.err"; then
  fail "a resolver that returned a tag instead of a digest passed"
fi
# A console image given as a tag fails.
if CONSOLE_IMAGE="ghcr.io/craftsman-apps/ambit-console:0.0.1" IMAGE_DIGEST_CMD="$tmp/digest.sh" \
   .github/scripts/chart-images.sh > "$tmp/bad.out" 2> "$tmp/bad.err"; then
  fail "CONSOLE_IMAGE as a tag passed"
fi
# A render image with no tag and no digest fails.
printf 'apiVersion: apps/v1\nkind: Pod\nmetadata: {name: bad}\nspec:\n  containers:\n    - image: example.invalid/app\n' > "$tmp/bad/notag.yaml"
if CHART_IMAGES_RENDER_DEFAULT="$tmp/bad/notag.yaml" \
   CHART_IMAGES_RENDER_ALL="$tmp/bad/notag.yaml" \
   CHART_IMAGES_CONSOLE_RENDERED="ghcr.io/craftsman-apps/ambit-console:0.0.1" \
   IMAGE_DIGEST_CMD="$tmp/digest.sh" .github/scripts/chart-images.sh > "$tmp/bad.out" 2> "$tmp/bad.err"; then
  fail "an image with no tag and no digest passed"
fi

[[ $fails == 0 ]] && echo "PASS chart-images_test" || exit 1
