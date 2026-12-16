#!/usr/bin/env python3
"""Resolve an image reference to its registry manifest digest, list image platforms, or validate
a reference.

Usage:
  image-digest.py <repo[:tag]|repo@sha256:...>     print sha256:<digest>
  image-digest.py --platforms <repo@sha256:...|repo[:tag]>   print os/arch per line
  image-digest.py --validate <repo@sha256:...>     exit 0 when it is one strict OCI reference

Reads the OCI/Docker manifest list or manifest with the registry HTTP API v2 (anonymous token
flow for public registries) and hashes the manifest body, checking the registry's advertised
Docker-Content-Digest header against the hash. A reference that already has a digest is
validated and returned without network access. Plain HTTP is used only when the registry host
is exactly a loopback host (localhost, 127.0.0.1, [::1]).
"""

from __future__ import annotations

import hashlib
import json
import re
import sys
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


def validate_reference(ref):
    return isinstance(ref, str) and "\n" not in ref and "\r" not in ref and REF_RE.fullmatch(ref) is not None


def is_loopback(registry):
    host = registry
    if host.startswith("["):
        host = host.split("]", 1)[0] + "]"
    elif ":" in host:
        host = host.rsplit(":", 1)[0]
    return host in ("localhost", "127.0.0.1", "::1", "[::1]")


def parse_ref(ref):
    digest = None
    if "@" in ref:
        ref, digest = ref.rsplit("@", 1)
    tag = None
    if digest is None:
        tag = "latest"
        last = ref.rsplit("/", 1)[-1]
        if ":" in last:
            ref, tag = ref.rsplit(":", 1)
    if not ref or (digest is None and not tag):
        raise ValueError(f"bad image reference: {ref}:{tag}")
    first = ref.split("/", 1)[0]
    if "/" in ref and ("." in first or ":" in first or first == "localhost"):
        registry = first
        repo = ref.split("/", 1)[1]
    else:
        registry = "registry-1.docker.io"
        repo = ref
        if "/" not in repo:
            repo = "library/" + repo
    return registry, repo, tag, digest


def _fetch(registry, repo, path, accept=ACCEPT):
    scheme = "http" if is_loopback(registry) else "https"
    url = f"{scheme}://{registry}/v2/{repo}/{path}"

    def request(target, token=None):
        headers = {"Accept": accept, "User-Agent": "ambit-scan/1"}
        if token:
            headers["Authorization"] = "Bearer " + token
        req = urllib.request.Request(target, headers=headers)
        try:
            return urllib.request.urlopen(req, timeout=60)
        except urllib.error.HTTPError as err:
            if err.code != 401:
                raise
            header = err.headers.get("WWW-Authenticate", "")
            match = AUTH_RE.search(header)
            if not match:
                raise ValueError(f"registry {registry} asked for credentials: {header}") from err
            realm, service, scope = match.groups()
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


def digest_of(ref):
    registry, repo, tag, digest = parse_ref(ref)
    if digest is not None:
        if not validate_reference(ref):
            raise ValueError(f"invalid digest reference: {ref}")
        return digest
    body, headers = _fetch(registry, repo, f"manifests/{urllib.parse.quote(tag, safe='')}")
    computed = "sha256:" + hashlib.sha256(body).hexdigest()
    advertised = headers.get("Docker-Content-Digest")
    if advertised and advertised.strip().lower() != computed:
        raise ValueError(
            f"registry {registry} advertised digest {advertised} but the manifest body hashes to {computed}"
        )
    if not DIGEST_RE.fullmatch(computed):
        raise ValueError(f"invalid digest for {repo}:{tag}: {computed}")
    return computed


def platforms_of(ref):
    registry, repo, tag, digest = parse_ref(ref)
    if digest is None:
        digest = digest_of(ref)
    body, _headers = _fetch(registry, repo, f"manifests/{urllib.parse.quote(digest, safe='')}")
    doc = json.loads(body)
    manifests = doc.get("manifests")
    platforms = set()
    if isinstance(manifests, list):
        for entry in manifests:
            platform = (entry or {}).get("platform") or {}
            os_name, arch = platform.get("os"), platform.get("architecture")
            if os_name and arch and os_name != "unknown" and arch != "unknown":
                platforms.add(f"{os_name}/{arch}")
    if not platforms:
        config_digest = ((doc.get("config") or {}).get("digest")) or ""
        if DIGEST_RE.fullmatch(config_digest):
            cfg_body, _ = _fetch(
                registry, repo, f"blobs/{urllib.parse.quote(config_digest, safe='')}", accept="*/*"
            )
            cfg = json.loads(cfg_body)
            if cfg.get("os") and cfg.get("architecture"):
                platforms.add(f"{cfg['os']}/{cfg['architecture']}")
    if not platforms:
        raise ValueError(f"{ref}: no platform found in the image manifest")
    return sorted(platforms)


def main(argv):
    if len(argv) == 3 and argv[1] == "--validate":
        if not validate_reference(argv[2]):
            print(f"image-digest: not a single-line repository@sha256:<64 hex> reference: {argv[2]!r}", file=sys.stderr)
            return 1
        return 0
    if len(argv) == 3 and argv[1] == "--platforms":
        try:
            for platform in platforms_of(argv[2]):
                print(platform)
        except Exception as err:  # noqa: BLE001
            print(f"image-digest: {argv[2]}: {err}", file=sys.stderr)
            return 1
        return 0
    if len(argv) != 2:
        print(__doc__, file=sys.stderr)
        return 2
    try:
        print(digest_of(argv[1]))
    except Exception as err:  # noqa: BLE001
        print(f"image-digest: {argv[1]}: {err}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
