#!/usr/bin/env python3
"""Tests image-digest.py: strict reference validation, exact loopback hosts, manifest/child/config
hash verification, --platforms output and --require-platforms."""

from __future__ import annotations

import hashlib
import http.server
import importlib.util
import json
import os
import socket
import struct
import subprocess
import sys
import threading
import time
import urllib.error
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
check(mod.valid_token_realm("https://auth.example.invalid/token", "ghcr.io"), "an https token realm is accepted")
check(not mod.valid_token_realm("http://auth.example.invalid/token", "ghcr.io"), "a plain http token realm for a remote registry is rejected")
check(mod.valid_token_realm("http://127.0.0.1:5000/token", "127.0.0.1:5000"), "plain http token realm is accepted only for a loopback registry")
check(not mod.valid_token_realm("file:///tmp/token", "127.0.0.1:5000"), "a file: token realm is rejected")
check(not mod.valid_token_realm("ftp://127.0.0.1/token", "127.0.0.1:5000"), "an ftp: token realm is rejected")

# Network retry: up to 3 tries after a closed or reset connection, a time-out, HTTP 429 or 5xx; one try for everything else.
os.environ["RETRY_PAUSE"] = "0"


class Flaky(http.server.BaseHTTPRequestHandler):
    """Answers each request with the next entry of `plan` (the last one repeats): "close" closes the connection without a
    response, a number is that status."""

    plan: list = []
    requests = 0

    def do_GET(self):  # noqa: N802
        cls = type(self)
        step = cls.plan[min(cls.requests, len(cls.plan) - 1)]
        cls.requests += 1
        if step == "close":
            self.close_connection = True
            return
        self.send_response(step)
        self.send_header("Content-Length", "2")
        self.end_headers()
        self.wfile.write(b"ok")

    def log_message(self, *args):
        pass


flaky = http.server.HTTPServer(("127.0.0.1", 0), Flaky)
threading.Thread(target=flaky.serve_forever, daemon=True).start()


def fetched(*plan):
    """(the body or the error's text, the number of requests) of a fetch with retry from a server that answers `plan`."""
    Flaky.plan, Flaky.requests = list(plan), 0
    try:
        body = mod.with_network_retry(mod._fetch, f"127.0.0.1:{flaky.server_port}", "repo", "manifests/x")[0]
    except Exception as err:  # noqa: BLE001
        return str(err), Flaky.requests
    return body, Flaky.requests


for first in ("close", 429, 500, 502, 503, 504):
    check(fetched(first, 200) == (b"ok", 2), f"{first} once: the second try passes")
check(fetched("close", 503, 200) == (b"ok", 3), "two failures: the third try passes")
for always in ("close", 503):
    body, tries = fetched(always)
    check(body != b"ok" and tries == 3, f"{always} every time: it fails after the third try ({tries} requests)")
for status in (400, 403, 404):
    body, tries = fetched(status, 200)
    check(f"HTTP {status}" in str(body) and tries == 1, f"HTTP {status} is not tried again ({tries} requests)")
body, tries = fetched(401, 200)
check(body != b"ok" and tries == 1, f"401 without a token realm is not tried again ({tries} requests)")
flaky.shutdown()


class Stubborn(http.server.BaseHTTPRequestHandler):
    """"/v2/refuse/..." asks for a token and refuses it too; "/v2/drip/..." sends one byte at a time and never ends."""

    requests: list = []

    def do_GET(self):  # noqa: N802
        self.requests.append(self.path.split("?")[0])
        if self.path.startswith("/token"):
            body = b'{"token":"x"}'
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        elif self.path.startswith("/v2/refuse/"):
            self.send_response(401)
            self.send_header("WWW-Authenticate", f'Bearer realm="http://127.0.0.1:{self.server.server_port}/token"')
            self.send_header("Content-Length", "0")
            self.end_headers()
        else:
            self.send_response(200)
            self.send_header("Content-Length", "100000")
            self.end_headers()
            try:
                while True:
                    self.wfile.write(b" ")
                    self.wfile.flush()
                    time.sleep(0.2)
            except OSError:
                pass

    def log_message(self, *args):
        pass


stubborn = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Stubborn)
stubborn.daemon_threads = True
threading.Thread(target=stubborn.serve_forever, daemon=True).start()
body, _ = None, None
try:
    mod.with_network_retry(mod._fetch, f"127.0.0.1:{stubborn.server_port}", "refuse", "manifests/x")
    said = "no error"
except Exception as err:  # noqa: BLE001
    said = str(err)
check("refused the token" in said and Stubborn.requests == ["/v2/refuse/manifests/x", "/token", "/v2/refuse/manifests/x"],
      f"a 401 with the token too fails after one token request: {said[:200]} {len(Stubborn.requests)} requests")
for args in ([f"127.0.0.1:{stubborn.server_port}/drip:1"], ["--platforms", f"127.0.0.1:{stubborn.server_port}/drip@sha256:" + "a" * 64]):
    try:
        p = subprocess.run([sys.executable, SCRIPT, *args], capture_output=True, text=True, timeout=20,
                           env=dict(os.environ, IMAGE_DIGEST_TIMEOUT="1"))
        got = (p.returncode, p.stdout, p.stderr)
    except subprocess.TimeoutExpired:
        got = (None, "", "still running after 20 s")
    check(got[0] == 1 and got[1] == "" and "no result within 1 s" in got[2],
          f"the total time limit fails the run and prints no result ({args[0][:2]}): {got}")
stubborn.shutdown()

check(mod.is_transient_network_error(TimeoutError("timed out")), "a time-out is transient")
check(mod.is_transient_network_error(urllib.error.URLError(socket.timeout("timed out"))), "a URLError that wraps a time-out is transient")
check(mod.is_transient_network_error(urllib.error.URLError(ConnectionResetError(54, "Connection reset by peer"))),
      "a URLError that wraps a connection reset is transient")
for code, want in ((401, False), (403, False), (404, False), (429, True), (503, True)):
    token_error = urllib.error.HTTPError("https://registry.example/token", code, "x", {}, None)
    check(mod.is_transient_network_error(token_error) is want, f"HTTP {code} of a token request: tried again is {want}")
check(not mod.is_transient_network_error(urllib.error.URLError(ConnectionRefusedError(61, "Connection refused"))),
      "a refused connection is not tried again")
wrong = []


def wrong_digest():
    wrong.append(1)
    mod._check_manifest_digest("registry.example", "repo", "sha256:" + "0" * 64, b"{}", {}, "manifest")


try:
    mod.with_network_retry(wrong_digest)
    refused = False
except ValueError as err:
    refused = "hashes to" in str(err)
check(refused and len(wrong) == 1, "a wrong digest fails at once")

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

config_says_amd = json.dumps({"os": "linux", "architecture": "amd64"}).encode()
CONFIG_SAYS_AMD = digest(config_says_amd)
bad_child_body = json.dumps({
    "schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json",
    "config": {"digest": CONFIG_AMD}, "layers": [{"digest": "sha256:" + "9" * 64}],
}).encode()
badconfig_child = json.dumps({
    "schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json",
    "config": {"digest": CONFIG_AMD}, "layers": [],
}).encode()
BADCONFIG_CHILD = digest(badconfig_child)
badconfig_index = json.dumps({
    "schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json",
    "manifests": [{"digest": BADCONFIG_CHILD, "platform": {"os": "linux", "architecture": "amd64"}}],
}).encode()
BADCONFIG_INDEX = digest(badconfig_index)
badchild_index = json.dumps({
    "schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json",
    "manifests": [{"digest": CHILD_AMD, "platform": {"os": "linux", "architecture": "amd64"}}],
}).encode()
BADCHILD_INDEX = digest(badchild_index)
badplatform_child = json.dumps({
    "schemaVersion": 2, "mediaType": "application/vnd.oci.image.manifest.v1+json",
    "config": {"digest": CONFIG_SAYS_AMD}, "layers": [],
}).encode()
BADPLATFORM_CHILD = digest(badplatform_child)
badplatform_index = json.dumps({
    "schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json",
    "manifests": [{"digest": BADPLATFORM_CHILD, "platform": {"os": "linux", "architecture": "arm64"}}],
}).encode()
BADPLATFORM_INDEX = digest(badplatform_index)
badchilddigest_index = json.dumps({
    "schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json",
    "manifests": [{"digest": "sha256:../x", "platform": {"os": "linux", "architecture": "amd64"}}],
}).encode()
BADCHILDDIGEST_INDEX = digest(badchilddigest_index)
wrong_config_body = json.dumps({"os": "linux", "architecture": "ppc64le"}).encode()

ROUTES = {
    "/v2/test/manifests/good": (manifest, GOOD),
    f"/v2/test/manifests/{GOOD}": (manifest, GOOD),
    "/v2/test/manifests/flaky-reset": (manifest, GOOD),
    "/v2/test/manifests/flaky-404": (manifest, GOOD),
    "/v2/test/manifests/missing-arm": (missing_arm_index, MISSING),
    f"/v2/test/manifests/{MISSING}": (missing_arm_index, MISSING),
    "/v2/test/manifests/single": (single, SINGLE),
    f"/v2/test/manifests/{SINGLE}": (single, SINGLE),
    f"/v2/test/manifests/{CHILD_AMD}": (child_amd, CHILD_AMD),
    f"/v2/test/manifests/{CHILD_ARM}": (child_arm, CHILD_ARM),
    "/v2/test/manifests/bad": (manifest, "sha256:" + "f" * 64),
    f"/v2/test/blobs/{CONFIG_AMD}": (config_amd, CONFIG_AMD),
    f"/v2/test/blobs/{CONFIG_ARM}": (config_arm, CONFIG_ARM),
    "/v2/badchild/manifests/index": (badchild_index, BADCHILD_INDEX),
    f"/v2/badchild/manifests/{BADCHILD_INDEX}": (badchild_index, BADCHILD_INDEX),
    f"/v2/badchild/manifests/{CHILD_AMD}": (bad_child_body, CHILD_AMD),
    "/v2/badconfig/manifests/index": (badconfig_index, BADCONFIG_INDEX),
    f"/v2/badconfig/manifests/{BADCONFIG_INDEX}": (badconfig_index, BADCONFIG_INDEX),
    f"/v2/badconfig/manifests/{BADCONFIG_CHILD}": (badconfig_child, BADCONFIG_CHILD),
    f"/v2/badconfig/blobs/{CONFIG_AMD}": (wrong_config_body, CONFIG_AMD),
    "/v2/badplatform/manifests/index": (badplatform_index, BADPLATFORM_INDEX),
    f"/v2/badplatform/manifests/{BADPLATFORM_INDEX}": (badplatform_index, BADPLATFORM_INDEX),
    f"/v2/badplatform/manifests/{BADPLATFORM_CHILD}": (badplatform_child, BADPLATFORM_CHILD),
    f"/v2/badplatform/blobs/{CONFIG_SAYS_AMD}": (config_says_amd, CONFIG_SAYS_AMD),
    "/v2/badchilddigest/manifests/index": (badchilddigest_index, BADCHILDDIGEST_INDEX),
    f"/v2/badchilddigest/manifests/{BADCHILDDIGEST_INDEX}": (badchilddigest_index, BADCHILDDIGEST_INDEX),
}
AUTH_BAD = "/v2/anonauth/manifests/ghttp"
FLAKY_HITS = {}


class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        path = urllib.parse.unquote(self.path.split("?", 1)[0])
        FLAKY_HITS[path] = FLAKY_HITS.get(path, 0) + 1
        if path == "/v2/test/manifests/flaky-reset" and FLAKY_HITS[path] == 1:
            # Reset the connection (SO_LINGER with a zero timeout) instead of answering.
            self.connection.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
            self.connection.close()
            return
        if path == "/v2/test/manifests/flaky-404" and FLAKY_HITS[path] == 1:
            self.send_response(404)
            self.end_headers()
            return
        if path == AUTH_BAD:
            self.send_response(401)
            self.send_header("WWW-Authenticate", 'Bearer realm="http://auth.example.invalid/realm",service="test",scope="repository:anonauth:pull"')
            self.end_headers()
            return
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
retry_env = dict(os.environ, RETRY_PAUSE="0")
out = subprocess.run([sys.executable, SCRIPT, f"{base}:flaky-reset"], capture_output=True, text=True, env=retry_env)
check(out.returncode == 0 and out.stdout.strip() == GOOD, "a connection reset is retried once and the digest is returned")
check(FLAKY_HITS.get("/v2/test/manifests/flaky-reset") == 2 and "transient network error" in out.stderr,
      "the connection reset took exactly two requests and the retry is named on stderr")
out = subprocess.run([sys.executable, SCRIPT, f"{base}:flaky-404"], capture_output=True, text=True, env=retry_env)
check(out.returncode == 1 and "HTTP 404" in out.stderr, "an HTTP 404 fails the command")
check(FLAKY_HITS.get("/v2/test/manifests/flaky-404") == 1, "an HTTP 404 is not retried")
FLAKY_HITS.pop("/v2/test/manifests/flaky-reset", None)
out = subprocess.run([sys.executable, SCRIPT, "--platforms", f"{base}:flaky-reset"], capture_output=True, text=True, env=retry_env)
check(out.returncode == 0 and out.stdout.splitlines() == [f"linux/amd64\t{CHILD_AMD}", f"linux/arm64\t{CHILD_ARM}"],
      "--platforms retries a connection reset once too")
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
host = f"127.0.0.1:{port}"
out = run("--platforms", f"{host}/badchild:index")
check(out.returncode == 1 and "body hashes to" in out.stderr, "a child manifest whose body does not match its digest fails")
out = run("--platforms", f"{host}/badconfig:index")
check(out.returncode == 1 and "config blob" in out.stderr, "a config blob whose body does not match its digest fails")
out = run("--platforms", f"{host}/badplatform:index")
check(out.returncode == 1 and "config platform" in out.stderr, "a child config platform that differs from the index platform fails")
out = run("--platforms", f"{host}/badchilddigest:index")
check(out.returncode == 1 and "child manifest digest" in out.stderr, "a child digest that is not a sha256 digest fails")
out = run(f"{host}/anonauth:ghttp")
check(out.returncode == 1 and "https URL" in out.stderr, "a non-loopback http token realm is rejected")

# Registry token with a blob redirect: the token goes to the registry only, never to the redirect target.
BLOB = b"blob-behind-a-redirect"
storage_seen = []
registry_seen = []


class Storage(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        storage_seen.append(self.headers.get("Authorization"))
        self.send_response(200)
        self.send_header("Content-Length", str(len(BLOB)))
        self.end_headers()
        self.wfile.write(BLOB)

    def log_message(self, *_args):
        pass


storage = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Storage)
threading.Thread(target=storage.serve_forever, daemon=True).start()


class Registry(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path.startswith("/token"):
            body = b'{"token": "secret-token"}'
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        auth = self.headers.get("Authorization")
        registry_seen.append(auth)
        if auth != "Bearer secret-token":
            self.send_response(401)
            self.send_header("WWW-Authenticate", f'Bearer realm="http://127.0.0.1:{registry.server_address[1]}/token",service="test"')
            self.end_headers()
            return
        self.send_response(307)
        self.send_header("Location", f"http://127.0.0.1:{storage.server_address[1]}/signed-blob")
        self.end_headers()

    def log_message(self, *_args):
        pass


registry = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Registry)
threading.Thread(target=registry.serve_forever, daemon=True).start()
body, _headers = mod._fetch(f"127.0.0.1:{registry.server_address[1]}", "redir", "blobs/" + digest(BLOB), accept="*/*")
check(body == BLOB, "a blob behind a redirect is read")
check(registry_seen == [None, "Bearer secret-token"], "the registry request carries the token after the 401 challenge")
check(storage_seen == [None], "the redirect target gets no Authorization header")
registry.shutdown()
storage.shutdown()

server.shutdown()
if fails:
    print(f"FAIL image-digest_test: {fails}")
    sys.exit(1)
print("PASS image-digest_test")
