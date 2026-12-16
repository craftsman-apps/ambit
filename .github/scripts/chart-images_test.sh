#!/usr/bin/env bash
# Tests .github/scripts/chart-images.sh: every image of both chart renders (default and
# test/scan/values-all.yaml, parsed structurally) and the run-time images of the subcharts are
# listed by digest, the console image of the run replaces the chart's console image, flow-style
# YAML is parsed, a failed runtime extractor fails the script, a packaged chart archive renders
# the same list, and a tag without a digest fails. Needs helm, PyYAML (python3 or uv) and the
# chart dependencies (charts/ambit/charts), as in the build job of ci.yml.
set -euo pipefail
cd "$(dirname "$0")/../.." || exit 1
fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

fail() { echo "FAIL chart-images: $*"; fails=$((fails + 1)); }

if python3 -c 'import yaml' >/dev/null 2>&1; then yaml_python=(python3); else yaml_python=(uv run --no-project --with pyyaml python); fi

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

while IFS= read -r line; do
  [[ $line =~ ^.+@sha256:[0-9a-f]{64}$ ]] || fail "not name@digest: $line"
done < "$tmp/list"
grep -qxF "$console_image" "$tmp/list" || fail "the console image of the run is missing"
if grep -qF ":v26.2.0@" "$tmp/list"; then fail "a tag stayed beside a digest"; fi

# Independently parse both renders with PyYAML: image: values plus runtime images from env.
if ! "${yaml_python[@]}" - "$tmp" "$console_image" "$tmp/digest.sh" <<'PY'
import hashlib
import re
import subprocess
import sys

import yaml

tmp, console_image, digest_cmd = sys.argv[1:4]
console_repo = console_image.split("@")[0]


def stub_digest(ref):
    return subprocess.check_output([digest_cmd, ref], text=True).strip()


def walk_images(node, out):
    if isinstance(node, dict):
        for key, value in node.items():
            if key == "image" and isinstance(value, str) and value.strip():
                out.append(value.strip())
            else:
                walk_images(value, out)
    elif isinstance(node, list):
        for item in node:
            walk_images(item, out)


def walk_env(node, out):
    if isinstance(node, dict):
        entries = node.get("env")
        if isinstance(entries, list):
            for entry in entries:
                if isinstance(entry, dict) and isinstance(entry.get("name"), str) and isinstance(entry.get("value"), str):
                    out[entry["name"]] = entry["value"]
        for value in node.values():
            walk_env(value, out)
    elif isinstance(node, list):
        for item in node:
            walk_env(item, out)


expected = {console_image}
for name, args in (
    ("default", []),
    ("all", ["-f", "test/scan/values-all.yaml"]),
):
    out = subprocess.check_output(
        ["helm", "template", "ambit", "charts/ambit", "-n", "ambit-system", *args], text=True
    )
    docs = [d for d in yaml.safe_load_all(out) if d is not None]
    images = []
    for doc in docs:
        walk_images(doc, images)
    for ref in images:
        repo, _, digest = ref.partition("@")
        if digest:
            last = repo.rsplit("/", 1)[-1]
            if ":" in last:
                repo = repo.rsplit(":", 1)[0]
            expected.add(f"{repo}@{digest}")
        elif ref.startswith("ghcr.io/craftsman-apps/ambit-console:") or repo.split(":", 1)[0] == console_repo:
            continue
        else:
            expected.add(repo.rsplit(":", 1)[0] + "@" + stub_digest(ref))
    env = {}
    for doc in docs:
        walk_env(doc, env)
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

for repo in \
  cr.agentgateway.dev/agentgateway \
  ghcr.io/stacklok/toolhive/operator \
  ghcr.io/stacklok/toolhive/proxyrunner \
  ghcr.io/stacklok/toolhive/vmcp \
  ghcr.io/stacklok/thv-registry-api; do
  grep -q "^$repo@sha256:" "$tmp/list" || fail "runtime or subchart image missing: $repo"
done

# The same list from a packaged chart archive (release calls chart-images.sh with CHART_PATH).
if helm package charts/ambit -d "$tmp/chart-dist" >/dev/null 2>&1; then
  archive=$(find "$tmp/chart-dist" -maxdepth 1 -name 'ambit-*.tgz' | head -1)
  if ! CHART_PATH="$archive" IMAGE_DIGEST_CMD="$tmp/digest.sh" .github/scripts/chart-images.sh > "$tmp/list-archive" 2> "$tmp/err"; then
    fail "chart-images.sh failed on a chart archive: $(cat "$tmp/err")"
  elif ! diff -u "$tmp/list" "$tmp/list-archive" >/dev/null; then
    fail "a packaged chart archive rendered a different image list"
  fi
else
  fail "helm package charts/ambit failed"
fi

# Flow-style YAML: the image is found structurally.
mkdir -p "$tmp/flow" "$tmp/bad"
cat > "$tmp/flow/render.yaml" <<'EOF'
apiVersion: apps/v1
kind: Deployment
metadata: {name: flow}
spec: {template: {spec: {containers: [{name: app, image: "example.com/flow:v1"}]}}}
EOF
if ! CONSOLE_IMAGE="$console_image" \
   CHART_IMAGES_RENDER_DEFAULT="$tmp/flow/render.yaml" \
   CHART_IMAGES_RENDER_ALL="$tmp/flow/render.yaml" \
   CHART_IMAGES_CONSOLE_RENDERED="ghcr.io/craftsman-apps/ambit-console:0.0.1" \
   IMAGE_DIGEST_CMD="$tmp/digest.sh" .github/scripts/chart-images.sh > "$tmp/flow.out" 2> "$tmp/flow.err"; then
  fail "flow-style YAML render failed: $(cat "$tmp/flow.err")"
else
  grep -q '^example.com/flow@sha256:' "$tmp/flow.out" || fail "flow-style YAML image missing from the list"
fi

# A runtime extractor that fails (no controller image to take the data plane tag from) fails
# the script rather than being lost in a process substitution.
cat > "$tmp/flow/runtime-fail.yaml" <<'EOF'
apiVersion: apps/v1
kind: Deployment
metadata: {name: controller}
spec: {template: {spec: {containers: [{name: c, image: "example.com/only:v1", env: [{name: AGW_PROXY_IMAGE_REPOSITORY, value: agentgateway}]}]}}}
EOF
if CONSOLE_IMAGE="$console_image" \
   CHART_IMAGES_RENDER_DEFAULT="$tmp/flow/runtime-fail.yaml" \
   CHART_IMAGES_RENDER_ALL="$tmp/flow/runtime-fail.yaml" \
   CHART_IMAGES_CONSOLE_RENDERED="ghcr.io/craftsman-apps/ambit-console:0.0.1" \
   IMAGE_DIGEST_CMD="$tmp/digest.sh" .github/scripts/chart-images.sh > "$tmp/bad.out" 2> "$tmp/bad.err"; then
  fail "a failing runtime extractor was ignored"
fi

# A render with a tag that does not resolve to a digest fails.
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
if CONSOLE_IMAGE="ghcr.io/craftsman-apps/ambit-console:0.0.1" IMAGE_DIGEST_CMD="$tmp/digest.sh" \
   .github/scripts/chart-images.sh > "$tmp/bad.out" 2> "$tmp/bad.err"; then
  fail "CONSOLE_IMAGE as a tag passed"
fi
printf 'apiVersion: apps/v1\nkind: Pod\nmetadata: {name: bad}\nspec:\n  containers:\n    - image: example.invalid/app\n' > "$tmp/bad/notag.yaml"
if CHART_IMAGES_RENDER_DEFAULT="$tmp/bad/notag.yaml" \
   CHART_IMAGES_RENDER_ALL="$tmp/bad/notag.yaml" \
   CHART_IMAGES_CONSOLE_RENDERED="ghcr.io/craftsman-apps/ambit-console:0.0.1" \
   IMAGE_DIGEST_CMD="$tmp/digest.sh" .github/scripts/chart-images.sh > "$tmp/bad.out" 2> "$tmp/bad.err"; then
  fail "an image with no tag and no digest passed"
fi

[[ $fails == 0 ]] && echo "PASS chart-images_test" || exit 1
