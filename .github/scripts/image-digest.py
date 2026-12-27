#!/usr/bin/env python3
"""Resolve an image reference to its registry manifest digest, verify image platforms and their
child manifests, or validate a reference.

Usage:
  image-digest.py <repo[:tag]|repo@sha256:...>     print sha256:<digest>
  image-digest.py --platforms [--require-platforms linux/amd64,linux/arm64] <repo[:tag]|repo@sha256:...>
                                                   print platform<TAB>child-manifest-digest per line
  image-digest.py --validate <repo[@sha256:...]>   exit 0 when it is one strict OCI reference

Reads the OCI/Docker manifest list or manifest with the registry HTTP API v2 (anonymous token
flow for public registries), hashes the manifest body and checks the registry's advertised
Docker-Content-Digest header. Every manifest the reference names is checked against its
requested digest, and for an image index each child manifest and its config blob are fetched and
verified against their digests and advertised platform. Plain HTTP is used only when the
registry host is exactly a loopback host (localhost, 127.0.0.1, [::1]).
"""

from __future__ import annotations

import hashlib
import http.client
import json
import os
import re
import signal
import socket
import ssl
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

ACCEPT = ", ".join(
    [
        "application/vnd.oci.image.index.v1+json",
        "application/vnd.docker.distribution.manifest.list.v2+json",
        "application/vnd.docker.distribution.manifest.v2+json",
        "application/vnd.oci.image.manifest.v1+json",
    ]
)
DIGEST_RE = re.compile(r"^sha256:[0-9a-f]{64}$")
REF_RE = re.compile(
    r"(?:[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?(?::[0-9]+)?/)?"
    r"[a-z0-9]+(?:[._-][a-z0-9]+)*(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)*"
    r"(?::[A-Za-z0-9_][A-Za-z0-9._-]*)?@sha256:[0-9a-f]{64}"
)
AUTH_RE = re.compile(r'Bearer realm="([^"]+)"(?:,service="([^"]*)")?(?:,scope="([^"]*)")?')
TARGET_PLATFORMS = ("linux/amd64", "linux/arm64")
NETWORK_TRIES = 3
# seconds for one run in all: the 60 s of a request is for each socket operation, so an answer of one byte at a time never ends
TOTAL_TIMEOUT = 600
# a closed or reset connection (http.client.RemoteDisconnected is a ConnectionResetError) and a time-out
NETWORK_ERRORS = (ConnectionResetError, ConnectionAbortedError, BrokenPipeError, TimeoutError, socket.timeout,
                  ssl.SSLEOFError, http.client.IncompleteRead)


def is_transient_network_error(err):
    """True for a closed or reset connection, a time-out, HTTP 429 and HTTP 5xx, also wrapped in a URLError or as the
    cause of another error. Every other error (401, 403, 404, a wrong digest) is False. The __context__ of an error is not
    read: a token request runs inside the handling of the 401 that asked for it."""
    seen = set()
    while isinstance(err, BaseException) and id(err) not in seen:
        seen.add(id(err))
        if isinstance(err, urllib.error.HTTPError):
            return err.code == 429 or 500 <= err.code < 600
        if isinstance(err, NETWORK_ERRORS):
            return True
        reason = getattr(err, "reason", None)
        err = reason if isinstance(reason, BaseException) else err.__cause__
    return False


def with_network_retry(func, *args):
    """Run func up to NETWORK_TRIES times: again, after a short wait, only after a transient network error."""
    for attempt in range(1, NETWORK_TRIES + 1):
        try:
            return func(*args)
        except Exception as err:  # noqa: BLE001
            if attempt == NETWORK_TRIES or not is_transient_network_error(err):
                raise
            pause = float(os.environ.get("RETRY_PAUSE", "5"))
            print(f"image-digest: transient network error ({err}); try {attempt + 1} of {NETWORK_TRIES} in {pause:g} s",
                  file=sys.stderr)
            time.sleep(pause)


def validate_reference(ref):
    return isinstance(ref, str) and "\n" not in ref and "\r" not in ref and REF_RE.fullmatch(ref) is not None


def is_loopback(registry):
    host = registry
    if host.startswith("["):
        host = host.split("]", 1)[0] + "]"
    elif ":" in host:
        host = host.rsplit(":", 1)[0]
    return host in ("localhost", "127.0.0.1", "::1", "[::1]")


def valid_token_realm(realm, registry):
    """Only https token realms, or plain http for a loopback registry host (never file:, ftp:, ...)."""
    try:
        parsed = urllib.parse.urlparse(realm)
    except ValueError:
        return False
    if not parsed.scheme or not parsed.netloc:
        return False
    if parsed.scheme == "https":
        return True
    if parsed.scheme == "http":
        return (parsed.hostname or "") in ("localhost", "127.0.0.1", "::1")
    return False


def parse_ref(ref):
    digest = None
    ref_part = ref
    if "@" in ref_part:
        ref_part, digest = ref_part.rsplit("@", 1)
        if not DIGEST_RE.fullmatch(digest):
            raise ValueError(f"bad digest in reference: {digest}")
    tag = None
    last = ref_part.rsplit("/", 1)[-1]
    if ":" in last:
        ref_part, tag = ref_part.rsplit(":", 1)
    if digest is None and not tag:
        tag = "latest"
    if not ref_part or (digest is None and not tag):
        raise ValueError(f"bad image reference: {ref}")
    first = ref_part.split("/", 1)[0]
    if "/" in ref_part and ("." in first or ":" in first or first == "localhost"):
        registry = first
        repo = ref_part.split("/", 1)[1]
    else:
        registry = "registry-1.docker.io"
        repo = ref_part
        if "/" not in repo:
            repo = "library/" + repo
    return registry, repo, tag, digest


def _fetch(registry, repo, path, accept=ACCEPT):
    scheme = "http" if is_loopback(registry) else "https"
    url = f"{scheme}://{registry}/v2/{repo}/{path}"

    def request(target, token=None):
        headers = {"Accept": accept, "User-Agent": "ambit-scan/1"}
        req = urllib.request.Request(target, headers=headers)
        if token:
            # Unredirected: a blob GET is redirected to a pre-signed storage URL, which must not get the token.
            req.add_unredirected_header("Authorization", "Bearer " + token)
        try:
            return urllib.request.urlopen(req, timeout=60)
        except urllib.error.HTTPError as err:
            if err.code != 401:
                detail = ""
                try:
                    detail = err.read()[:300].decode("utf-8", "replace")
                except Exception:  # noqa: BLE001
                    pass
                raise ValueError(f"GET {target}: HTTP {err.code} {err.reason}: {detail}") from err
            if token:  # one attempt with a token is enough: asking for another one would repeat without end
                raise ValueError(f"registry {registry} refused the token it gave for {target}") from err
            header = err.headers.get("WWW-Authenticate", "")
            match = AUTH_RE.search(header)
            if not match:
                raise ValueError(f"registry {registry} asked for credentials: {header}") from err
            realm, service, scope = match.groups()
            if not valid_token_realm(realm, registry):
                raise ValueError(f"registry {registry} token realm must be an https URL (or http for a loopback registry): {realm}")
            query = {}
            if service:
                query["service"] = service
            query["scope"] = scope or f"repository:{repo}:pull"
            token_url = realm + ("&" if "?" in realm else "?") + urllib.parse.urlencode(query)
            token_req = urllib.request.Request(token_url, headers={"User-Agent": "ambit-scan/1"})
            with urllib.request.urlopen(token_req, timeout=60) as response:
                payload = json.load(response)
            token = payload.get("token") or payload.get("access_token")
            if not token:
                raise ValueError(f"registry {registry} returned no token")
            return request(target, token)

    with request(url) as response:
        body = response.read()
        headers = response.headers
    return body, headers


def _sha256(body):
    return "sha256:" + hashlib.sha256(body).hexdigest()


def _check_manifest_digest(registry, repo, digest, body, headers, what):
    computed = _sha256(body)
    if computed != digest:
        raise ValueError(f"{what} {digest} body hashes to {computed}")
    advertised = headers.get("Docker-Content-Digest")
    if advertised and advertised.strip().lower() != computed:
        raise ValueError(f"registry {registry} advertised digest {advertised} for {what} but body hashes to {computed}")
    return computed


def _fetch_manifest_verified(registry, repo, digest):
    if not isinstance(digest, str) or not DIGEST_RE.fullmatch(digest):
        raise ValueError(f"invalid manifest digest: {digest!r}")
    body, headers = _fetch(registry, repo, f"manifests/{digest}")
    _check_manifest_digest(registry, repo, digest, body, headers, "manifest")
    try:
        doc = json.loads(body)
    except ValueError as err:
        raise ValueError(f"manifest {digest} is not JSON: {err}") from err
    if not isinstance(doc, dict):
        raise ValueError(f"manifest {digest} is not a JSON object")
    return doc, headers


def _fetch_blob_verified(registry, repo, digest):
    if not isinstance(digest, str) or not DIGEST_RE.fullmatch(digest):
        raise ValueError(f"invalid config digest {digest!r}")
    body, _headers = _fetch(registry, repo, f"blobs/{digest}", accept="*/*")
    computed = _sha256(body)
    if computed != digest:
        raise ValueError(f"config blob {digest} body hashes to {computed}")
    try:
        return json.loads(body)
    except ValueError as err:
        raise ValueError(f"config blob {digest} is not JSON: {err}") from err


def digest_of(ref):
    registry, repo, tag, digest = parse_ref(ref)
    if digest is not None:
        if not validate_reference(ref):
            raise ValueError(f"invalid digest reference: {ref}")
        return digest
    body, headers = _fetch(registry, repo, f"manifests/{urllib.parse.quote(tag, safe='')}")
    computed = _sha256(body)
    advertised = headers.get("Docker-Content-Digest")
    if advertised and advertised.strip().lower() != computed:
        raise ValueError(
            f"registry {registry} advertised digest {advertised} but the manifest body hashes to {computed}"
        )
    if not DIGEST_RE.fullmatch(computed):
        raise ValueError(f"invalid digest for {repo}:{tag}: {computed}")
    return computed


def _verify_child_manifest(registry, repo, platform, child_digest):
    doc, _headers = _fetch_manifest_verified(registry, repo, child_digest)
    if not isinstance(doc.get("config"), dict) or not DIGEST_RE.fullmatch(doc["config"].get("digest", "")):
        raise ValueError(f"manifest {child_digest} has no config digest")
    config = _fetch_blob_verified(registry, repo, doc["config"]["digest"])
    os_name = config.get("os") if isinstance(config, dict) else None
    arch = config.get("architecture") if isinstance(config, dict) else None
    if os_name and arch and f"{os_name}/{arch}" != platform:
        raise ValueError(
            f"manifest {child_digest} config platform is {os_name}/{arch}, index says {platform}"
        )
    if not os_name or not arch:
        raise ValueError(f"manifest {child_digest} config has no os/architecture")
    return child_digest


def resolve_platforms(ref):
    """Verify the image and return [(platform, child manifest digest)] for linux/amd64 and linux/arm64."""
    registry, repo, _tag, digest = parse_ref(ref)
    if digest is None:
        digest = digest_of(ref)
    if not DIGEST_RE.fullmatch(digest or ""):
        raise ValueError(f"invalid manifest digest for {ref}")
    doc, _headers = _fetch_manifest_verified(registry, repo, digest)
    manifests = doc.get("manifests")
    if isinstance(manifests, list):
        entries = {}
        for entry in manifests:
            if not isinstance(entry, dict):
                continue
            platform = (entry or {}).get("platform") or {}
            os_name, arch = platform.get("os"), platform.get("architecture")
            if not os_name or not arch or os_name == "unknown" or arch == "unknown":
                continue
            key = f"{os_name}/{arch}"
            if key in TARGET_PLATFORMS:
                child = entry.get("digest")
                if not isinstance(child, str) or not DIGEST_RE.fullmatch(child):
                    raise ValueError(f"{ref}: {key} entry has no valid child manifest digest")
                if key not in entries:
                    entries[key] = child
        if not entries:
            raise ValueError(f"{ref}: no linux/amd64 or linux/arm64 platform found in the image index")
        result = []
        for platform in sorted(entries):
            child = _verify_child_manifest(registry, repo, platform, entries[platform])
            result.append((platform, child))
        return result
    # A single image manifest: verify its config and return its platform.
    config_doc = doc.get("config")
    if not isinstance(config_doc, dict) or not DIGEST_RE.fullmatch(config_doc.get("digest", "")):
        raise ValueError(f"{ref}: image manifest has no config digest")
    config = _fetch_blob_verified(registry, repo, config_doc["digest"])
    os_name = config.get("os") if isinstance(config, dict) else None
    arch = config.get("architecture") if isinstance(config, dict) else None
    if not os_name or not arch:
        raise ValueError(f"{ref}: image config has no os/architecture")
    return [(f"{os_name}/{arch}", digest)]


def platforms_of(ref):
    return [platform for platform, _digest in resolve_platforms(ref)]


def main(argv):
    if len(argv) == 3 and argv[1] == "--validate":
        if not validate_reference(argv[2]):
            print(f"image-digest: not a single-line repository@sha256:<64 hex> reference: {argv[2]!r}", file=sys.stderr)
            return 1
        return 0
    if len(argv) >= 3 and argv[1] == "--platforms":
        args = list(argv[2:])
        require = set()
        if "--require-platforms" in args:
            idx = args.index("--require-platforms")
            if idx + 1 >= len(args):
                print("image-digest: --require-platforms needs a comma-separated list", file=sys.stderr)
                return 2
            require = {p.strip() for p in args[idx + 1].split(",") if p.strip()}
            del args[idx : idx + 2]
        if len(args) != 1:
            print(__doc__, file=sys.stderr)
            return 2
        try:
            platforms = with_network_retry(resolve_platforms, args[0])
            missing = sorted(require - {platform for platform, _digest in platforms})
            if missing:
                raise ValueError(f"missing required platform(s): {', '.join(missing)}")
            for platform, child in platforms:
                print(f"{platform}\t{child}")
        except Exception as err:  # noqa: BLE001
            print(f"image-digest: {args[0]}: {err}", file=sys.stderr)
            return 1
        return 0
    if len(argv) != 2:
        print(__doc__, file=sys.stderr)
        return 2
    try:
        print(with_network_retry(digest_of, argv[1]))
    except Exception as err:  # noqa: BLE001
        print(f"image-digest: {argv[1]}: {err}", file=sys.stderr)
        return 1
    return 0


def out_of_time(*_):
    # SystemExit is not an Exception: no retry and no error handler above catches it
    raise SystemExit(f"image-digest: no result within {os.environ.get('IMAGE_DIGEST_TIMEOUT', TOTAL_TIMEOUT)} s")


if __name__ == "__main__":
    signal.signal(signal.SIGALRM, out_of_time)
    signal.setitimer(signal.ITIMER_REAL, float(os.environ.get("IMAGE_DIGEST_TIMEOUT", TOTAL_TIMEOUT)))
    sys.exit(main(sys.argv))
