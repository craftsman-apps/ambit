#!/usr/bin/env python3
"""Resolve an image reference to its registry manifest digest.

Usage: image-digest.py <repo[:tag]|repo@sha256:...>

Reads the OCI/Docker manifest list or manifest with the registry HTTP API v2 (anonymous token
flow for public registries) and prints sha256:<digest>. A reference that already has a digest
is validated and returned without network access. Plain HTTP is used only for localhost
registries (the scan workflow's temporary registry).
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
AUTH_RE = re.compile(
    r'Bearer realm="([^"]+)"(?:,service="([^"]*)")?(?:,scope="([^"]*)")?'
)


def parse_ref(ref):
    digest = None
    if "@" in ref:
        ref, digest = ref.rsplit("@", 1)
    if digest is not None:
        return None, None, None, digest
    tag = "latest"
    last = ref.rsplit("/", 1)[-1]
    if ":" in last:
        ref, tag = ref.rsplit(":", 1)
    if not ref or not tag:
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
    return registry, repo, tag, None


def digest_of(ref):
    registry, repo, tag, digest = parse_ref(ref)
    if digest is not None:
        if not DIGEST_RE.fullmatch(digest):
            raise ValueError(f"invalid digest in {ref}")
        return digest
    scheme = "http" if registry.startswith("localhost") or registry.startswith("127.0.0.1") else "https"
    url = f"{scheme}://{registry}/v2/{repo}/manifests/{urllib.parse.quote(tag, safe='')}"

    def fetch(target, token=None):
        headers = {"Accept": ACCEPT, "User-Agent": "ambit-scan/1"}
        if token:
            headers["Authorization"] = "Bearer " + token
        request = urllib.request.Request(target, headers=headers)
        try:
            return urllib.request.urlopen(request, timeout=60)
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
            token_request = urllib.request.Request(token_url, headers={"User-Agent": "ambit-scan/1"})
            with urllib.request.urlopen(token_request, timeout=60) as response:
                payload = json.load(response)
            token = payload.get("token") or payload.get("access_token")
            if not token:
                raise ValueError(f"registry {registry} returned no token")
            return fetch(target, token)

    with fetch(url) as response:
        header_digest = response.headers.get("Docker-Content-Digest")
        body = response.read()
    digest = header_digest or "sha256:" + hashlib.sha256(body).hexdigest()
    if not DIGEST_RE.fullmatch(digest):
        raise ValueError(f"registry {registry} returned an invalid digest for {repo}:{tag}: {digest}")
    return digest


def main(argv):
    if len(argv) != 2:
        print("usage: image-digest.py <image reference>", file=sys.stderr)
        return 2
    try:
        print(digest_of(argv[1]))
    except Exception as err:  # noqa: BLE001 - print the reason and fail
        print(f"image-digest: {argv[1]}: {err}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
