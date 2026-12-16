#!/usr/bin/env python3
"""Tests image-digest.py: strict reference validation (no newlines), exact loopback host for
plain HTTP, the manifest body hash checked against Docker-Content-Digest, and --platforms."""

from __future__ import annotations

import hashlib
import http.server
import importlib.util
import json
import os
import subprocess
import sys
import threading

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


good_ref = "ghcr.io/craftsman-apps/ambit-console@sha256:" + "a" * 64
check(mod.validate_reference(good_ref), "a repository@sha256 reference is valid")
check(not mod.validate_reference(good_ref + "\n"), "a trailing newline is invalid")
check(not mod.validate_reference("ghcr.io/craftsman-apps/ambit-console:0.9.0"), "a tag without digest is invalid")
check(mod.is_loopback("localhost:5000"), "localhost:5000 is loopback")
check(mod.is_loopback("127.0.0.1:5000"), "127.0.0.1:5000 is loopback")
check(not mod.is_loopback("localhost.evil.example"), "localhost.evil.example is not loopback")
check(not mod.is_loopback("localhost.evil.example:5000"), "localhost.evil.example:5000 is not loopback")

MANIFEST = json.dumps(
    {
        "schemaVersion": 2,
        "mediaType": "application/vnd.oci.image.index.v1+json",
        "manifests": [
            {"digest": "sha256:" + "1" * 64, "platform": {"os": "linux", "architecture": "amd64"}},
            {"digest": "sha256:" + "2" * 64, "platform": {"os": "linux", "architecture": "arm64"}},
            {"digest": "sha256:" + "3" * 64, "platform": {"os": "unknown", "architecture": "unknown"}},
        ],
    }
).encode()
GOOD = "sha256:" + hashlib.sha256(MANIFEST).hexdigest()


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path.startswith("/v2/test/manifests/") and "bad" not in self.path:
            self.send_response(200)
            self.send_header("Content-Type", "application/vnd.oci.image.index.v1+json")
            self.send_header("Docker-Content-Digest", GOOD)
            self.send_header("Content-Length", str(len(MANIFEST)))
            self.end_headers()
            self.wfile.write(MANIFEST)
        elif self.path.startswith("/v2/test/manifests/bad"):
            self.send_response(200)
            self.send_header("Docker-Content-Digest", "sha256:" + "f" * 64)
            self.send_header("Content-Length", str(len(MANIFEST)))
            self.end_headers()
            self.wfile.write(MANIFEST)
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
check(out.returncode == 0 and out.stdout.strip() == GOOD, "a manifest digest is the sha256 of the manifest body")
out = run(f"{base}:bad")
check(out.returncode == 1 and "advertised digest" in out.stderr, "a Docker-Content-Digest that differs from the body hash fails")
out = run(f"{base}@sha256:{'a' * 64}")
check(out.returncode == 0 and out.stdout.strip() == "sha256:" + "a" * 64, "a digest reference is returned without network")
out = run("--platforms", f"{base}:good")
check(out.returncode == 0 and out.stdout.split() == ["linux/amd64", "linux/arm64"], "--platforms lists known platforms only")

server.shutdown()
if fails:
    print(f"FAIL image-digest_test: {fails}")
    sys.exit(1)
print("PASS image-digest_test")
