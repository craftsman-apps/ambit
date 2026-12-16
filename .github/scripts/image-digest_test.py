#!/usr/bin/env python3
"""Tests image-digest.py: strict reference validation, exact loopback hosts, manifest/child/config
hash verification, --platforms output and --require-platforms."""

from __future__ import annotations

import hashlib
import http.server
import importlib.util
import json
import os
import subprocess
import sys
import threading
import urllib.parse

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPT = os.path.join(HERE, "image-digest.py")
spec = importlib.util.spec_from_file_location("image_digest", SCRIPT)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)

fails = 0


def check(condition, label):
    global fails
    if condition:
        print(f"ok   {label}")
    else:
        print(f"FAIL {label}")
        fails += 1


def digest(body: bytes) -> str:
    return "sha256:" + hashlib.sha256(body).hexdigest()


good_ref = "ghcr.io/craftsman-apps/ambit-console@sha256:" + "a" * 64
check(mod.validate_reference(good_ref), "a repository@sha256 reference is valid")
check(mod.validate_reference("cr.agentgateway.dev/controller:v1.8.1@sha256:" + "a" * 64),
      "a tagged reference pinned by digest is valid")
check(not mod.validate_reference(good_ref + "\n"), "a trailing newline is invalid")
check(not mod.validate_reference("ghcr.io/craftsman-apps/ambit-console:0.9.0"), "a tag without digest is invalid")
check(mod.is_loopback("localhost:5000"), "localhost:5000 is loopback")
check(mod.is_loopback("127.0.0.1:5000"), "127.0.0.1:5000 is loopback")
check(not mod.is_loopback("localhost.evil.example"), "localhost.evil.example is not loopback")
check(not mod.is_loopback("localhost.evil.example:5000"), "localhost.evil.example:5000 is not loopback")

config_amd = json.dumps({"os": "linux", "architecture": "amd64"}).encode()
config_arm = json.dumps({"os": "linux", "architecture": "arm64"}).encode()
CONFIG_AMD = digest(config_amd)
CONFIG_ARM = digest(config_arm)
child_amd = json.dumps({
    "schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json",
    "config": {"digest": CONFIG_AMD}, "layers": [],
}).encode()
child_arm = json.dumps({
    "schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json",
    "config": {"digest": CONFIG_ARM}, "layers": [],
}).encode()
CHILD_AMD = digest(child_amd)
CHILD_ARM = digest(child_arm)
manifest = json.dumps({
    "schemaVersion": 2,
    "mediaType": "application/vnd.oci.image.index.v1+json",
    "manifests": [
        {"digest": CHILD_AMD, "platform": {"os": "linux", "architecture": "amd64"}},
        {"digest": CHILD_ARM, "platform": {"os": "linux", "architecture": "arm64"}},
        {"digest": "sha256:" + "3" * 64, "platform": {"os": "unknown", "architecture": "unknown"}},
    ],
}).encode()
GOOD = digest(manifest)
missing_arm_index = json.dumps({
    "schemaVersion": 2,
    "mediaType": "application/vnd.oci.image.index.v1+json",
    "manifests": [
        {"digest": CHILD_AMD, "platform": {"os": "linux", "architecture": "amd64"}},
        {"digest": "sha256:" + "4" * 64, "platform": {"os": "linux", "architecture": "arm64"}},
    ],
}).encode()
MISSING = digest(missing_arm_index)
single = json.dumps({
    "schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json",
    "config": {"digest": CONFIG_AMD}, "layers": [],
}).encode()
SINGLE = digest(single)
bad_child = json.dumps({
    "schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json",
    "config": {"digest": CONFIG_AMD}, "layers": [],
}).encode()

ROUTES = {
    "/v2/test/manifests/good": (manifest, GOOD),
    f"/v2/test/manifests/{GOOD}": (manifest, GOOD),
    "/v2/test/manifests/missing-arm": (missing_arm_index, MISSING),
    f"/v2/test/manifests/{MISSING}": (missing_arm_index, MISSING),
    "/v2/test/manifests/single": (single, SINGLE),
    f"/v2/test/manifests/{SINGLE}": (single, SINGLE),
    f"/v2/test/manifests/{CHILD_AMD}": (child_amd, CHILD_AMD),
    f"/v2/test/manifests/{CHILD_ARM}": (child_arm, CHILD_ARM),
    "/v2/test/manifests/bad": (manifest, "sha256:" + "f" * 64),
    f"/v2/test/blobs/{CONFIG_AMD}": (config_amd, CONFIG_AMD),
    f"/v2/test/blobs/{CONFIG_ARM}": (config_arm, CONFIG_ARM),
}


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        path = urllib.parse.unquote(self.path.split("?", 1)[0])
        if path in ROUTES:
            body, advertised = ROUTES[path]
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Docker-Content-Digest", advertised)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        else:
            self.send_response(404)
            self.end_headers()

    def log_message(self, *_args):
        pass


server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
threading.Thread(target=server.serve_forever, daemon=True).start()
port = server.server_address[1]
base = f"127.0.0.1:{port}/test"

run = lambda *args: subprocess.run([sys.executable, SCRIPT, *args], capture_output=True, text=True)  # noqa: E731
out = run(f"{base}:good")
check(out.returncode == 0 and out.stdout.strip() == GOOD, "a tag resolves to the sha256 of the manifest body")
out = run(f"{base}:bad")
check(out.returncode == 1 and "advertised digest" in out.stderr, "a Docker-Content-Digest that differs from the body hash fails")
out = run(f"{base}@sha256:{'a' * 64}")
check(out.returncode == 0 and out.stdout.strip() == "sha256:" + "a" * 64, "a digest reference is returned without network")
out = run("--platforms", f"{base}:good")
check(
    out.returncode == 0
    and out.stdout.splitlines() == [f"linux/amd64\t{CHILD_AMD}", f"linux/arm64\t{CHILD_ARM}"],
    "--platforms verifies each child manifest and config and prints platform and child digest",
)
out = run("--platforms", "--require-platforms", "linux/amd64,linux/arm64", f"{base}:good")
check(out.returncode == 0, "--require-platforms accepts an image with both architectures")
out = run("--platforms", "--require-platforms", "linux/amd64,linux/arm64", f"{base}:single")
check(out.returncode == 1 and "missing required platform" in out.stderr,
      "--require-platforms rejects an image missing linux/arm64")
out = run("--platforms", f"{base}:missing-arm")
check(out.returncode == 1, "an index that advertises an arm64 child whose manifest is missing fails")
out = run("--platforms", f"{base}@sha256:{'b' * 64}")
check(out.returncode == 1, "a digest reference whose manifest body does not match fails")

server.shutdown()
if fails:
    print(f"FAIL image-digest_test: {fails}")
    sys.exit(1)
print("PASS image-digest_test")
