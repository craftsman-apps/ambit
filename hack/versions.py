"""Versions table and upstream security fixes for every part Ambit pins.

Usage:
  python3 hack/versions.py [--json versions.json] [--markdown versions.md]
                           [--root .] [--today YYYY-MM-DD]

Reads the pins in charts/ambit/values.yaml, charts/ambit/Chart.yaml (and the
chart archives under charts/ambit/charts/ for the images those subcharts
install), the Makefile, go.mod and Dockerfile. It also reads the security
advisories that the project of every direct Go module publishes on GitHub (some
never reach a global database): one `gh api` call per project, and the releases
only of a project with an advisory for our pin. For each part it asks the
upstream project for releases and security advisories (GitHub releases and
security advisories through `gh api`, Docker Hub tags, OSV for Go stdlib,
and the Go release page), then writes one JSON file and one Markdown table.
Requires `gh` (authenticated through GH_TOKEN or `gh auth`) and network
access. Tests use recorded API answers and no network.

JSON schema (stable; package AP3 reads advisories for the VEX file, AP10 reads
the whole file for the release report):

  {
    "schema": 1,
    "generated_at": "2026-12-16T05:00:00Z",   // UTC time the report was made
    "today": "2026-12-16",                    // UTC day used for day counts
    "day_zero": "the day upstream publishes a release that contains the fix",
    "parts": [                                // one entry per pinned part
      {
        "id": "image:docker.io/oryd/hydra",   // stable key: kind + name
        "name": "Ory Hydra",                  // display name
        "kind": "image",                      // image | chart | crds | toolchain | base-image | go-module
        "source": "charts/ambit/values.yaml:283",  // file:line or chart archive member
        "pinned": "v26.2.0",                  // pinned tag/version (for the console image with an empty tag: chart appVersion)
        "pinned_version": "26.2.0",           // normalised version, or null for a non-version tag
        "not_version_tag": false,             // true: tag is a commit, "nonroot", etc. (shows "not a version tag")
        "variant": null,                      // image tag variant such as "alpine", else null
        "line": "26.2",                       // major.minor line (or major only, or null)
        "pinned_date": "2026-03-20",          // release date of the pinned version, or image date for a non-version tag; null if unknown
        "image_date": "2026-03-20",           // image tag date when fetched (always fetched for non-version tags and base images; null if unknown)
        "upstream": {                         // upstream identifiers, null when not applicable
          "github": "ory/hydra",              // owner/repo for releases and GitHub advisories
          "registry": "docker.io",            // image registry (or null for charts, CRDs, toolchain)
          "repository": "oryd/hydra"          // image repository (with library/ for Docker Hub official images), or null
        },
        "same_line": {                        // newest stable upstream release on the pinned line; null if none
          "version": "26.2.0",                // normalised version (no leading v, no -lts/-stable)
          "tag": "v26.2.0",                   // upstream release tag
          "date": "2026-03-20",               // release day, or null when the source has no dates
          "url": "https://github.com/..."     // release page, or null
        },
        "newest": { ... same fields ... },    // newest stable upstream release overall; null if none
        "advisories": [                       // security advisories affecting the pinned version, oldest first
          {
            "id": "GHSA-334m-3rf4-h39h",      // GHSA or OSV (GO-...) identifier
            "aliases": ["CVE-..."],           // other identifiers
            "source": "github",               // github | osv
            "summary": "short text",
            "severity": "high",               // critical | high | medium | low | unknown
            "published": "2026-12-14",        // advisory publish date (YYYY-MM-DD)
            "url": "https://github.com/...",
            "fixed_version": "0.80.0",        // first fixed version from the advisory, or null
            "fixed_release": "v0.80.0",       // upstream release tag containing the fix, or null while waiting
            "day0": "2026-12-14",             // date of the first upstream release containing the fix, or null
            "days_since_day0": 2,             // today - day0 in whole days, or null
            "waiting_on_upstream_since": null, // published date when no fixed upstream release is published yet
            "please_look": "text"             // only when the script cannot decide (unclear fixed version, pin or
                                              // release): a maintainer reads it; it is never counted as fixed
          }
        ]
      }
    ],
    "go_modules": {                           // direct Go modules without an entry in "parts"
      "no_advisory": ["github.com/..."],      // read: no advisory of the project is for the pinned version
      "not_read": { "golang.org/x/net": "reason" }
    }
  }

"days_since_day0" and "waiting_on_upstream_since" are exclusive: an advisory
with a published fixed upstream release has day0 and days_since_day0, one
without has waiting_on_upstream_since (the day the advisory was published).
This file never records Ambit's assessment of whether a fix applies; that is
the maintainers' review.
"""

from __future__ import annotations

import argparse
import dataclasses
import datetime
import html
import json
import os
import re
import subprocess
import sys
import tarfile
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Any, Iterable

SCHEMA = 1
MAX_RELEASE_PAGES = 12
PRERELEASE_WORDS = (
    "alpha", "beta", "rc", "pre", "preview", "dev", "nightly", "snapshot",
    "canary", "next", "test", "unstable",
)


# ---------------------------------------------------------------------------
# Versions

@dataclasses.dataclass(frozen=True)
class ParsedVersion:
    nums: tuple[int, ...]
    prerelease: str | None = None
    channel: str | None = None

    def key(self) -> tuple:
        nums = self.nums + (0,) * (4 - len(self.nums))
        return (nums, 0 if self.prerelease else 1, self.prerelease or "")

    def display(self) -> str:
        return ".".join(str(n) for n in self.nums)

    def line(self) -> tuple[int, ...]:
        if len(self.nums) >= 2:
            return self.nums[:2]
        return self.nums[:1]


def parse_version(text: str | None, allow_major_only: bool = False) -> ParsedVersion | None:
    if text is None:
        return None
    s = text.strip().strip("\"'")
    if not s:
        return None
    if s.startswith(("go", "Go")) and len(s) > 2 and s[2].isdigit():
        s = s[2:]
    if s.startswith("v") and len(s) > 1 and s[1].isdigit():
        s = s[1:]
    base_re = r"\d+" if allow_major_only else r"\d+(?:\.\d+){1,3}"
    if allow_major_only:
        base_re = r"\d+(?:\.\d+){0,3}"
    m = re.match(
        rf"^(?P<base>{base_re})(?:-(?P<suffix>[0-9A-Za-z]+(?:\.[0-9A-Za-z]+)*))?(?:\+[0-9A-Za-z.-]+)?$",
        s,
    )
    if not m:
        return None
    suffix = m.group("suffix")
    channel = None
    prerelease = None
    if suffix:
        low = suffix.lower()
        if low in ("lts", "stable"):
            channel = low
        elif re.match(r"^(?:" + "|".join(PRERELEASE_WORDS) + r")(?:$|[.\d])", low) or re.match(r"^\d+(?:\.\d+)*$", low):
            prerelease = suffix
        else:
            return None
    nums = tuple(int(x) for x in m.group("base").split("."))
    return ParsedVersion(nums, prerelease, channel)


def same_line(pin: ParsedVersion, candidate: ParsedVersion) -> bool:
    if len(pin.nums) == 1:
        return candidate.nums[0] == pin.nums[0]
    return candidate.nums[:2] == pin.nums[:2]


def compare(a: ParsedVersion, b: ParsedVersion) -> int:
    ka, kb = a.key(), b.key()
    return (ka > kb) - (ka < kb)


@dataclasses.dataclass
class ImageRef:
    raw: str
    registry: str
    repository: str
    tag: str | None
    digest: str | None
    variant: str | None = None
    parsed: ParsedVersion | None = None
    not_version_tag: bool = False


def split_image_name(name: str) -> tuple[str, str]:
    name = name.strip().strip("\"'")
    first, sep, rest = name.partition("/")
    if sep and ("." in first or ":" in first or first == "localhost"):
        return first, rest
    if not sep:
        return "docker.io", "library/" + name
    return "docker.io", name


def parse_image_tag(tag: str | None) -> tuple[ParsedVersion | None, str | None, bool]:
    if not tag:
        return None, None, True
    pv = parse_version(tag, allow_major_only=True)
    if pv is not None:
        return pv, None, pv.prerelease is not None
    m = re.match(r"^v?(\d+(?:\.\d+){0,2})-([A-Za-z][A-Za-z0-9.]*)$", tag)
    if m:
        variant = m.group(2)
        if variant.lower() in PRERELEASE_WORDS:
            return None, None, True
        pv = parse_version(m.group(1), allow_major_only=True)
        if pv is not None:
            return pv, variant, pv.prerelease is not None
    return None, None, True


def parse_image_ref(text: str, default_tag: str | None = None) -> ImageRef:
    raw = text.strip().strip("\"'")
    digest = None
    if "@" in raw:
        raw, digest = raw.split("@", 1)
    tag = None
    last_slash = raw.rfind("/")
    last_colon = raw.rfind(":")
    if last_colon > last_slash:
        raw, tag = raw[:last_colon], raw[last_colon + 1:]
    if tag is None and default_tag is not None:
        tag = default_tag or None
    registry, repository = split_image_name(raw)
    if tag is None or tag == "":
        parsed, variant, not_ver = parse_image_tag(tag)
        display = raw if tag is not None else raw
    else:
        parsed, variant, not_ver = parse_image_tag(tag)
        display = f"{raw}:{tag}"
    return ImageRef(display, registry, repository, tag, digest, variant, parsed, not_ver)


def image_ref_from_parts(registry: str, repository: str, tag: str | None, digest: str | None = None) -> ImageRef:
    repository = repository.strip().strip("\"'")
    if not repository:
        raise ValueError("empty image repository")
    if re.match(r"^[^/]+\.[^/]+/", repository) or repository.startswith("localhost:"):
        ref = repository
        if tag:
            ref = f"{ref}:{tag}"
    elif registry:
        ref = f"{registry}/{repository}"
        if tag:
            ref = f"{ref}:{tag}"
    else:
        ref = repository
        if tag:
            ref = f"{ref}:{tag}"
    if digest:
        ref = f"{ref}@{digest}"
    return parse_image_ref(ref)


# ---------------------------------------------------------------------------
# Small YAML / file readers (standard library only)

def strip_yaml_scalar(value: str | None) -> str:
    if value is None:
        return ""
    s = value.strip()
    if not s:
        return ""
    out: list[str] = []
    quote = None
    i = 0
    while i < len(s):
        c = s[i]
        if quote:
            out.append(c)
            if c == "\\" and quote == '"' and i + 1 < len(s):
                out.append(s[i + 1])
                i += 2
                continue
            if c == quote:
                quote = None
        else:
            if c in "\"'":
                quote = c
                out.append(c)
            elif c == "#" and (i == 0 or s[i - 1].isspace()):
                break
            else:
                out.append(c)
        i += 1
    t = "".join(out).strip()
    if len(t) >= 2 and t[0] == t[-1] and t[0] in "\"'":
        if t[0] == '"':
            try:
                return json.loads(t)
            except Exception:
                return t[1:-1]
        return t[1:-1]
    return t


@dataclasses.dataclass
class ScalarEntry:
    path: tuple[str, ...]
    key: str
    value: str
    line: int
    indent: int


def scan_scalars(text: str) -> list[ScalarEntry]:
    entries: list[ScalarEntry] = []
    stack: list[tuple[int, str]] = []
    for lineno, raw in enumerate(text.splitlines(), 1):
        stripped = raw.strip()
        if not stripped or stripped.startswith("#") or stripped in ("---", "..."):
            continue
        indent = len(raw) - len(raw.lstrip(" "))
        body = raw.lstrip(" ")
        if body.startswith("-"):
            continue
        m = re.match(r"^([A-Za-z0-9_.-]+):(?:\s+(.*))?$", body)
        if not m:
            continue
        key, raw_val = m.group(1), m.group(2)
        while stack and stack[-1][0] >= indent:
            stack.pop()
        path = tuple(k for _, k in stack) + (key,)
        value = strip_yaml_scalar(raw_val)
        entries.append(ScalarEntry(path, key, value, lineno, indent))
        if raw_val is None or value == "":
            stack.append((indent, key))
    return entries


def parse_chart_meta(text: str) -> dict[str, str]:
    meta: dict[str, str] = {}
    for line in text.splitlines():
        m = re.match(r"^([A-Za-z][A-Za-z0-9]*):\s*(.*)$", line)
        if m:
            meta[m.group(1)] = strip_yaml_scalar(m.group(2))
    return meta


def parse_chart_dependencies(text: str) -> list[dict[str, Any]]:
    deps: list[dict[str, Any]] = []
    in_deps = False
    cur: dict[str, Any] | None = None

    def finish() -> None:
        nonlocal cur
        if cur and cur.get("name") and cur.get("version"):
            deps.append(cur)
        cur = None

    for lineno, line in enumerate(text.splitlines(), 1):
        if re.match(r"^dependencies:\s*$", line):
            in_deps = True
            continue
        if not in_deps:
            continue
        if line and not line[0].isspace():
            break
        s = line.strip()
        if not s or s.startswith("#"):
            continue
        if s.startswith("-"):
            finish()
            cur = {"_line": lineno}
            rest = s[1:].strip()
            if ":" in rest:
                k, v = rest.split(":", 1)
                cur[k.strip()] = strip_yaml_scalar(v)
            continue
        if cur is not None and ":" in s:
            k, v = s.split(":", 1)
            cur[k.strip()] = strip_yaml_scalar(v)
    finish()
    return deps


def parse_makefile_vars(text: str) -> dict[str, tuple[str, int]]:
    out: dict[str, tuple[str, int]] = {}
    for lineno, line in enumerate(text.splitlines(), 1):
        m = re.match(r"^([A-Z][A-Z0-9_]*)\s*(?:\?=|=|:=)\s*(.*)$", line)
        if m:
            out[m.group(1)] = (strip_yaml_scalar(m.group(2)), lineno)
    return out


def parse_go_mod(text: str) -> tuple[str, int] | None:
    for lineno, line in enumerate(text.splitlines(), 1):
        m = re.match(r"^go\s+(\S+)", line)
        if m:
            return m.group(1), lineno
    return None


def parse_go_requires(text: str) -> list[tuple[str, str, int]]:
    """The direct requirements of go.mod as (module, version, line)."""
    out: list[tuple[str, str, int]] = []
    in_require = False
    for lineno, line in enumerate(text.splitlines(), 1):
        if line.startswith("require ("):
            in_require = True
        elif line.startswith(")"):
            in_require = False
        # A line with "// indirect" does not end after the version.
        m = re.match(r"^(require\s+|\s+)(\S+)\s+(v\S+)\s*$", line)
        if m and (in_require or m.group(1).startswith("require")):
            out.append((m.group(2), m.group(3), lineno))
    return out


# Module paths that do not start with github.com/ and keep their code on GitHub (and every sigs.k8s.io/ module).
GO_VANITY_REPOS = {
    "google.golang.org/grpc": "grpc/grpc-go",
    "google.golang.org/protobuf": "protocolbuffers/protobuf-go",
    "helm.sh/helm/v4": "helm/helm",
    "go.opentelemetry.io/proto/otlp": "open-telemetry/opentelemetry-proto-go",
    "k8s.io/klog/v2": "kubernetes/klog",
    "k8s.io/utils": "kubernetes/utils",
}


def go_module_repo(module: str) -> str | None:
    """owner/repo on GitHub where the module's project publishes its advisories, or None."""
    if module in GO_VANITY_REPOS:
        return GO_VANITY_REPOS[module]
    if module.startswith("github.com/"):
        return "/".join(module.split("/")[1:3])
    if module.startswith("sigs.k8s.io/"):
        return "kubernetes-sigs/" + module.split("/")[1]
    return None


def go_module_not_read(module: str) -> str | None:
    """Why a module without a repository is not read, for the paths that are known."""
    if module.startswith("golang.org/x/"):
        return "the Go project publishes in the Go vulnerability database, which govulncheck reads in CI"
    if module.startswith("k8s.io/") and module not in GO_VANITY_REPOS:
        return "a publishing copy of kubernetes/kubernetes, which announces its advisories itself"
    return None


# The ecosystem is typed by hand: only a clear other one rules an entry out.
OTHER_ECOSYSTEMS = ("actions", "composer", "erlang", "maven", "npm", "nuget", "pip", "pub", "rubygems", "rust", "swift")


def go_vulnerability_names_module(vuln: dict, module: str, repo: str) -> bool:
    package = vuln.get("package") or {}
    if str(package.get("ecosystem") or "").lower() in OTHER_ECOSYSTEMS:
        return False
    name = str(package.get("name") or "").strip().lower()
    name = name.removeprefix("https://").removeprefix("pkg.go.dev/").rstrip("/")
    full = module.lower()
    base = re.sub(r"/v\d+$", "", full)
    # A module below the root of its repository has its own version numbers: only an advisory that names it counts.
    nested = base.count("/") > 2 if base.startswith("github.com/") else base.startswith("go.opentelemetry.io/proto/")
    if name == full or name.startswith(full + "/") or name == base:
        return True
    if nested:
        return False
    for path in (base, f"github.com/{repo}".lower()):
        if name == path or name.startswith(path + "/"):
            return not re.match(r"/v\d+(/|$)", name[len(path):])  # another major version
    # No name, or a short one ("helm", "grpc-go"): the project itself. A different module path: not this module.
    return "." not in name.split("/")[0]


# ---------------------------------------------------------------------------
# Sources (network; tests replace this class)

class Sources:
    def __init__(self) -> None:
        self._cache: dict[Any, Any] = {}

    def _http(self, url: str, data: bytes | None = None, headers: dict[str, str] | None = None) -> bytes:
        req = urllib.request.Request(url, data=data, headers={"User-Agent": "ambit-versions/1", **(headers or {})})
        with urllib.request.urlopen(req, timeout=60) as r:
            return r.read()

    def http_json(self, url: str, payload: dict | None = None) -> Any:
        data = None
        headers = {}
        if payload is not None:
            data = json.dumps(payload).encode()
            headers["Content-Type"] = "application/json"
        return json.loads(self._http(url, data, headers).decode())

    def gh_api(self, path: str) -> Any:
        kwargs = {}
        env = os.environ.copy()
        if "GH_TOKEN" not in env and "GITHUB_TOKEN" in env:
            env["GH_TOKEN"] = env["GITHUB_TOKEN"]
        p = subprocess.run(["gh", "api", path], capture_output=True, text=True, env=env)
        if p.returncode != 0:
            raise RuntimeError(f"gh api {path} failed: {p.stderr.strip() or p.stdout.strip()}")
        return json.loads(p.stdout) if p.stdout.strip() else None

    def gh_api_optional(self, path: str) -> Any:
        p = subprocess.run(["gh", "api", path], capture_output=True, text=True)
        if p.returncode != 0:
            return None
        try:
            return json.loads(p.stdout) if p.stdout.strip() else None
        except json.JSONDecodeError:
            return None

    def github_releases(self, repo: str) -> list[dict]:
        out: list[dict] = []
        for page in range(1, MAX_RELEASE_PAGES + 1):
            try:
                data = self.gh_api(f"repos/{repo}/releases?per_page=100&page={page}")
            except RuntimeError:
                if page == 1:
                    raise
                break
            if not data:
                break
            out.extend(data)
            if len(data) < 100:
                break
        return out

    def github_release_by_tag(self, repo: str, tag: str) -> dict | None:
        return self.gh_api_optional(f"repos/{repo}/releases/tags/{urllib.parse.quote(tag, safe='')}")

    def github_advisories(self, repo: str) -> list[dict]:
        out: list[dict] = []
        for page in range(1, 10):
            data = self.gh_api(f"repos/{repo}/security-advisories?per_page=100&state=published&page={page}")
            if not data:
                break
            out.extend(data)
            if len(data) < 100:
                break
        return out

    def docker_tag(self, repo: str, tag: str) -> dict:
        return self.http_json(f"https://hub.docker.com/v2/repositories/{repo}/tags/{urllib.parse.quote(tag, safe='')}")

    def osv_query(self, ecosystem: str, package: str, version: str) -> dict:
        key = ("osv", ecosystem, package, version)
        if key not in self._cache:
            self._cache[key] = self.http_json(
                "https://api.osv.dev/v1/query",
                {"package": {"name": package, "ecosystem": ecosystem}, "version": version},
            )
        return self._cache[key]

    def go_releases_html(self) -> str:
        return self._http("https://go.dev/doc/devel/release").decode("utf-8", "replace")

    def oci_tags(self, registry: str, repository: str) -> list[str]:
        data = self._oci(registry, repository, "tags/list?n=10000")
        if isinstance(data, dict):
            return list(data.get("tags") or [])
        return list(data or [])

    def oci_image_created(self, registry: str, repository: str, ref: str) -> str | None:
        manifest = self._oci(registry, repository, f"manifests/{ref}", accept="application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json")
        if not isinstance(manifest, dict):
            return None
        if "manifests" in manifest:
            chosen = None
            for m in manifest.get("manifests", []):
                plat = m.get("platform") or {}
                if plat.get("os") == "linux" and plat.get("architecture") == "amd64":
                    chosen = m
                    break
            if chosen is None and manifest.get("manifests"):
                chosen = manifest["manifests"][0]
            if chosen is None:
                return None
            manifest = self._oci(registry, repository, f"manifests/{chosen['digest']}", accept="application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json")
        config_digest = ((manifest or {}).get("config") or {}).get("digest")
        if not config_digest:
            return None
        blob = self._oci(registry, repository, f"blobs/{config_digest}")
        created = (blob or {}).get("created") if isinstance(blob, dict) else None
        if not created or str(created).startswith("1970-01-01"):
            return None
        return str(created)[:10]

    def _oci_token(self, registry: str, repository: str, challenge: str) -> str | None:
        m = re.search(r'Bearer realm="([^"]+)"(?:,service="([^"]*)")?(?:,scope="([^"]*)")?', challenge)
        if not m:
            return None
        realm, service, scope = m.group(1), m.group(2), m.group(3)
        params = {}
        if service:
            params["service"] = service
        params["scope"] = scope or f"repository:{repository}:pull"
        url = realm + ("&" if "?" in realm else "?") + urllib.parse.urlencode(params)
        try:
            data = self.http_json(url)
            return data.get("token") or data.get("access_token")
        except Exception:
            return None

    def _oci(self, registry: str, repository: str, path: str, accept: str | None = None) -> Any:
        url = f"https://{registry}/v2/{repository}/{path}"
        headers: dict[str, str] = {}
        if accept:
            headers["Accept"] = accept
        token = None
        for _ in range(2):
            req_headers = dict(headers)
            if token:
                req_headers["Authorization"] = f"Bearer {token}"
            req = urllib.request.Request(url, headers={"User-Agent": "ambit-versions/1", **req_headers})
            try:
                with urllib.request.urlopen(req, timeout=60) as r:
                    body = r.read()
                    return json.loads(body.decode())
            except urllib.error.HTTPError as e:
                if e.code == 401 and token is None:
                    token = self._oci_token(registry, repository, e.headers.get("WWW-Authenticate", ""))
                    if token:
                        continue
                if path == "tags/list" and e.code == 404:
                    return []
                raise
        raise RuntimeError(f"OCI request failed: {url}")


# ---------------------------------------------------------------------------
# Releases and advisories

@dataclasses.dataclass
class Release:
    tag: str
    version: str
    parsed: ParsedVersion
    date: str | None
    url: str | None = None


def normalize_release(tag: str, date: str | None, url: str | None) -> Release | None:
    pv = parse_version(tag)
    if pv is None or pv.prerelease:
        return None
    return Release(tag=tag, version=pv.display(), parsed=pv, date=(date or "")[:10] or None, url=url)


def normalize_github_releases(raw: Iterable[dict]) -> list[Release]:
    out: list[Release] = []
    for r in raw:
        if r.get("draft") or r.get("prerelease"):
            continue
        rel = normalize_release(str(r.get("tag_name") or ""), r.get("published_at"), r.get("html_url"))
        if rel:
            out.append(rel)
    return out


def normalize_oci_tags(tags: Iterable[str]) -> list[Release]:
    out: list[Release] = []
    for t in tags:
        rel = normalize_release(t, None, None)
        if rel:
            out.append(rel)
    return out


def normalize_go_releases(html_text: str) -> list[Release]:
    plain = html.unescape(re.sub(r"\s+", " ", re.sub(r"<[^>]+>", " ", html_text)))
    seen: set[str] = set()
    out: list[Release] = []
    for m in re.finditer(r"\bgo(\d+\.\d+(?:\.\d+)?)\s*\(released\s+(\d{4}-\d{2}-\d{2})\)", plain):
        ver, date = m.group(1), m.group(2)
        if ver in seen or ver.count(".") < 2:
            continue
        seen.add(ver)
        pv = parse_version(ver)
        if pv is None or pv.prerelease:
            continue
        out.append(Release(tag="go" + ver, version=pv.display(), parsed=pv, date=date, url="https://go.dev/doc/devel/release"))
    return out


def select_same_line(releases: list[Release], pin: ParsedVersion) -> Release | None:
    candidates = [r for r in releases if same_line(pin, r.parsed)]
    return max(candidates, key=lambda r: r.parsed.key()) if candidates else None


def select_newest(releases: list[Release]) -> Release | None:
    return max(releases, key=lambda r: r.parsed.key()) if releases else None


def select_fix_release(releases: list[Release], fixed: ParsedVersion, pin: ParsedVersion) -> Release | None:
    exact = [r for r in releases if r.parsed.nums == fixed.nums]
    if exact:
        return min(exact, key=lambda r: (r.date or "9999-99-99", r.tag))
    above = [r for r in releases if compare(r.parsed, fixed) > 0]
    if not above:
        return None
    return min(above, key=lambda r: (r.parsed.key(), r.date or "9999-99-99"))


def _parse_range_clause(part: str) -> tuple[str, str] | None:
    s = part.strip()
    if not s:
        return None
    m = re.match(r"^(.*?)\s+and\s+(below|above)$", s, re.IGNORECASE)
    if m:
        version = m.group(1).strip()
        op = "<=" if m.group(2).lower() == "below" else ">="
        return op, version
    m = re.match(r"^(>=|<=|==|>|<|=|\^|~>|~)?\s*(.+)$", s)
    if not m:
        return None
    return (m.group(1) or "=").replace("==", "="), m.group(2)


def parse_version_range(text: str | None) -> list[tuple[str, ParsedVersion]] | None:
    if not text or not text.strip():
        return None
    text = text.strip().replace("=>", ">=")
    constraints: list[tuple[str, ParsedVersion]] = []
    for part in text.split(","):
        parsed = _parse_range_clause(part)
        if parsed is None:
            return None
        op, raw_version = parsed
        pv = parse_version(raw_version, allow_major_only=True)
        if pv is None:
            return None
        constraints.append((op, pv))
    return constraints or None


def _constraint_holds(pv: ParsedVersion, op: str, bound: ParsedVersion) -> bool:
    c = compare(pv, bound)
    if op == ">=":
        return c >= 0
    if op == ">":
        return c > 0
    if op == "<=":
        return c <= 0
    if op == "<":
        return c < 0
    if op == "=":
        return c == 0
    if op in ("^", "~>", "~"):
        return c >= 0
    return False


def version_in_range(pv: ParsedVersion, constraints: list[tuple[str, ParsedVersion]]) -> bool:
    if not constraints:
        return True
    if len(constraints) == 1:
        op, bound = constraints[0]
        return _constraint_holds(pv, op, bound)
    lower_ops = {">", ">=", "=", "^", "~>", "~"}
    upper_ops = {"<", "<="}
    ops = {op for op, _ in constraints}
    if ops & upper_ops and ops & lower_ops:
        return all(_constraint_holds(pv, op, bound) for op, bound in constraints)
    if ops <= upper_ops:
        return any(_constraint_holds(pv, op, bound) for op, bound in constraints)
    if ops <= lower_ops:
        return all(_constraint_holds(pv, op, bound) for op, bound in constraints)
    if ops == {"<", "<="}:
        return any(_constraint_holds(pv, op, bound) for op, bound in constraints)
    return all(_constraint_holds(pv, op, bound) for op, bound in constraints)


def parse_patched_versions(text: str | None) -> list[ParsedVersion]:
    """The fixed versions of an advisory. Empty when any part of the text cannot be read: unclear is never "fixed"."""
    text = (text or "").strip(" ,")
    if not text:
        return []
    # "1.2.0 1.1.3", "1.2.0, 1.1.3" and "v1.7.1+" (that version or later).
    listed = [parse_version(word.removesuffix("+"), allow_major_only=True) for word in re.split(r"[\s,]+", text)]
    if all(listed):
        return listed
    out: list[ParsedVersion] = []
    for part in text.split(","):
        op, raw_version = _parse_range_clause(part) or ("=", part.strip())
        if op in ("<", "<="):
            continue
        bare = re.sub(r"^(>=|<=|==|>|<|=|\^|~>|~)\s*", "", raw_version.strip()).removesuffix("+")
        # ">1.2.0" says only that the fix is later than 1.2.0.
        pv = None if op == ">" else parse_version(bare, allow_major_only=True)
        if pv is None:
            return []
        out.append(pv)
    return out


def _normalize_severity(value: str | None) -> str:
    if not value:
        return "unknown"
    v = value.strip().lower()
    if v == "moderate":
        return "medium"
    if v in ("critical", "high", "medium", "low"):
        return v
    return "unknown"


def github_advisory_matches(raw: dict, pin: ParsedVersion, project: str | None = None) -> tuple[bool, ParsedVersion | None]:
    matched_fixed: list[ParsedVersion] = []
    affected = False
    for vuln in raw.get("vulnerabilities") or []:
        if project:
            pkg_name = str(((vuln.get("package") or {}).get("name")) or "").lower()
            if pkg_name and project.lower() not in pkg_name:
                continue
        range_text = vuln.get("vulnerable_version_range") or ""
        constraints = parse_version_range(range_text)
        fixed_all = parse_patched_versions(vuln.get("patched_versions"))
        if not fixed_all and constraints:
            fixed_all = [pv for op, pv in constraints if op == "<"]
        fixed: ParsedVersion | None = None
        if fixed_all:
            same = [f for f in fixed_all if same_line(pin, f)]
            if same:
                above = [f for f in same if compare(f, pin) > 0]
                if not above:
                    continue
                fixed = min(above, key=lambda p: p.key())
            else:
                above = [f for f in fixed_all if compare(f, pin) > 0]
                if not above:
                    continue
                if constraints is not None and not version_in_range(pin, constraints):
                    continue
                fixed = min(above, key=lambda p: p.key())
        else:
            if constraints is not None and not version_in_range(pin, constraints):
                continue
        affected = True
        if fixed is not None:
            matched_fixed.append(fixed)
    if not affected:
        return False, None
    if matched_fixed:
        same = [f for f in matched_fixed if same_line(pin, f)]
        chosen = min(same or matched_fixed, key=lambda p: p.key())
        return True, chosen
    return True, None


def advisory_from_github(raw: dict, pin: ParsedVersion, project: str | None = None) -> dict | None:
    if raw.get("state") not in (None, "published"):
        return None
    affected, fixed = github_advisory_matches(raw, pin, project)
    if not affected:
        return None
    adv = _github_advisory(raw, fixed)
    texts = (str(v.get("patched_versions") or "").strip() for v in raw.get("vulnerabilities") or [])
    unclear = [t for t in texts if t and not parse_patched_versions(t)]
    if fixed is None and unclear:
        adv["please_look"] = f'fixed version given as "{unclear[0]}": please look'
    return adv


def _github_advisory(raw: dict, fixed: ParsedVersion | None) -> dict:
    aliases: list[str] = []
    if raw.get("cve_id"):
        aliases.append(str(raw["cve_id"]))
    for ident in raw.get("identifiers") or []:
        if ident.get("type") not in ("GHSA", None) and ident.get("value"):
            if ident["value"] not in aliases:
                aliases.append(str(ident["value"]))
    return {
        "id": raw.get("ghsa_id") or raw.get("url") or "unknown",
        "aliases": aliases,
        "source": "github",
        "summary": raw.get("summary") or "",
        "severity": _normalize_severity(raw.get("severity")),
        "published": (raw.get("published_at") or "")[:10],
        "url": raw.get("html_url"),
        "fixed_version": fixed.display() if fixed else None,
        "fixed_release": None,
        "day0": None,
        "days_since_day0": None,
        "waiting_on_upstream_since": None,
    }


def _osv_version(value: str | None) -> ParsedVersion | None:
    if value in (None, "", "0"):
        return ParsedVersion((0,), None, None)
    return parse_version(str(value), allow_major_only=True)


def osv_advisory_matches(raw: dict, package_name: str, ecosystem: str, pin: ParsedVersion) -> tuple[bool, ParsedVersion | None]:
    affected_pkg = False
    for a in raw.get("affected") or []:
        pkg = a.get("package") or {}
        if pkg.get("name") != package_name:
            continue
        if pkg.get("ecosystem") and pkg.get("ecosystem").lower() != ecosystem.lower():
            continue
        affected_pkg = True
        for rng in a.get("ranges") or []:
            active = False
            for ev in rng.get("events") or []:
                if "introduced" in ev:
                    iv = _osv_version(ev.get("introduced"))
                    active = iv is not None and compare(pin, iv) >= 0
                elif "fixed" in ev:
                    fv = parse_version(str(ev.get("fixed")), allow_major_only=True)
                    if active and fv is not None:
                        if compare(pin, fv) < 0:
                            return True, fv
                        active = False
                    elif active and fv is None:
                        return True, None
            if active:
                return True, None
    return False, None


def osv_advisories_for_pin(raw: dict, package_name: str, ecosystem: str, pin: ParsedVersion) -> list[dict]:
    out: list[dict] = []
    for v in raw.get("vulns") or []:
        affected, fixed = osv_advisory_matches(v, package_name, ecosystem, pin)
        if not affected:
            continue
        sev = _normalize_severity((v.get("database_specific") or {}).get("severity"))
        aliases = [str(a) for a in (v.get("aliases") or []) if a]
        out.append({
            "id": v.get("id") or "unknown",
            "aliases": aliases,
            "source": "osv",
            "summary": v.get("summary") or "",
            "severity": sev,
            "published": (v.get("published") or "")[:10],
            "url": f"https://osv.dev/vulnerability/{v.get('id')}" if v.get("id") else None,
            "fixed_version": fixed.display() if fixed else None,
            "fixed_release": None,
            "day0": None,
            "days_since_day0": None,
            "waiting_on_upstream_since": None,
        })
    return out


# ---------------------------------------------------------------------------
# Parts discovery

@dataclasses.dataclass
class Part:
    id: str
    name: str
    kind: str
    source: str
    pinned: str
    registry: str | None = None
    repository: str | None = None
    tag: str | None = None
    digest: str | None = None
    pinned_version: ParsedVersion | None = None
    not_version_tag: bool = False
    variant: str | None = None
    github: str | None = None
    release_source: str = "github"
    osv_package: tuple[str, str] | None = None
    is_own: bool = False
    pinned_date: str | None = None
    image_date: str | None = None
    same_line: dict | None = None
    newest: dict | None = None
    advisories: list[dict] = dataclasses.field(default_factory=list)
    not_read: str | None = None  # Go modules only: why the project's advisories were not read

    def to_json(self) -> dict:
        return {
            "id": self.id,
            "name": self.name,
            "kind": self.kind,
            "source": self.source,
            "pinned": self.pinned,
            "pinned_version": self.pinned_version.display() if self.pinned_version else None,
            "not_version_tag": self.not_version_tag,
            "variant": self.variant,
            "line": ".".join(str(n) for n in self.pinned_version.line()) if self.pinned_version else None,
            "pinned_date": self.pinned_date,
            "image_date": self.image_date,
            "upstream": {
                "github": self.github,
                "registry": self.registry,
                "repository": self.repository,
            },
            "same_line": self.same_line,
            "newest": self.newest,
            "advisories": self.advisories,
        }


IMAGE_UPSTREAMS: dict[tuple[str, str], dict[str, Any]] = {
    ("docker.io", "oryd/hydra"): {"name": "Ory Hydra", "github": "ory/hydra"},
    ("docker.io", "clickhouse/clickhouse-server"): {"name": "ClickHouse server", "github": "ClickHouse/ClickHouse"},
    ("docker.io", "otel/opentelemetry-collector-contrib"): {"name": "OpenTelemetry Collector Contrib", "github": "open-telemetry/opentelemetry-collector-contrib"},
    ("docker.io", "envoyproxy/ratelimit"): {"name": "Envoy rate limit service", "github": "envoyproxy/ratelimit"},
    ("docker.io", "valkey/valkey"): {"name": "Valkey", "github": "valkey-io/valkey"},
    ("ghcr.io", "dexidp/dex"): {"name": "Dex", "github": "dexidp/dex"},
    ("ghcr.io", "craftsman-apps/ambit-console"): {"name": "Ambit console", "github": "craftsman-apps/ambit", "own": True},
    ("ghcr.io", "stacklok/toolhive/operator"): {"name": "ToolHive operator", "github": "stacklok/toolhive"},
    ("ghcr.io", "stacklok/toolhive/proxyrunner"): {"name": "ToolHive proxy runner", "github": "stacklok/toolhive"},
    ("ghcr.io", "stacklok/toolhive/vmcp"): {"name": "ToolHive vMCP", "github": "stacklok/toolhive"},
    ("ghcr.io", "stacklok/thv-registry-api"): {"name": "ToolHive registry API", "github": "stacklok/toolhive-registry-server"},
    ("cr.agentgateway.dev", "controller"): {"name": "agentgateway controller", "github": "agentgateway/agentgateway"},
    ("cr.agentgateway.dev", "agentgateway"): {"name": "agentgateway proxy", "github": "agentgateway/agentgateway"},
    ("gcr.io", "distroless/static-debian13"): {"name": "distroless static (nonroot)", "github": None, "release_source": "none"},
    ("docker.io", "library/node"): {"name": "Node.js base image", "github": "nodejs/node"},
    ("docker.io", "library/golang"): {"name": "Go base image", "github": None, "release_source": "go"},
}


def part_from_image(ref: ImageRef, kind: str, source: str, name: str | None = None, pinned_override: str | None = None) -> Part:
    key = (ref.registry, ref.repository)
    meta = IMAGE_UPSTREAMS.get(key, {})
    github = meta.get("github")
    release_source = meta.get("release_source", "github" if github else ("oci" if ref.registry != "docker.io" else "none"))
    own = bool(meta.get("own"))
    if ref.tag is None or not ref.parsed:
        pinned_value = pinned_override if pinned_override is not None else (ref.tag or "")
    else:
        pinned_value = ref.tag
    if pinned_override is not None:
        pinned_value = pinned_override
    return Part(
        id=f"{kind}:{ref.registry}/{ref.repository}",
        name=name or meta.get("name") or ref.repository,
        kind=kind,
        source=source,
        pinned=pinned_value,
        registry=ref.registry,
        repository=ref.repository,
        tag=ref.tag,
        digest=ref.digest,
        pinned_version=ref.parsed,
        not_version_tag=ref.not_version_tag or ref.parsed is None,
        variant=ref.variant,
        github=github,
        release_source=release_source,
        is_own=own,
    )


def value_images(text: str, source_path: str, app_version: str | None) -> list[Part]:
    entries = scan_scalars(text)
    by_path = {e.path: e for e in entries}
    parts: list[Part] = []
    seen: set[str] = set()

    def add(ref: ImageRef, source: str, pinned_override: str | None = None) -> None:
        part = part_from_image(ref, "image", source, pinned_override=pinned_override)
        if part.id not in seen:
            seen.add(part.id)
            parts.append(part)

    for e in entries:
        # Direct form: image: name:tag@sha256:digest
        if e.key == "image" and e.value:
            if "${" in e.value or e.value.startswith("{") or e.value.startswith("["):
                continue
            add(parse_image_ref(e.value), f"{source_path}:{e.line}")
        # Block form: image: { repository: ..., tag: ... }
        if len(e.path) >= 2 and e.path[-1] == "repository" and e.path[-2] == "image" and e.value:
            base = e.path[:-1]
            tag_entry = by_path.get(base + ("tag",))
            tag = tag_entry.value if tag_entry else ""
            repo_value = e.value
            registry_entry = by_path.get(base + ("registry",))
            registry = registry_entry.value if registry_entry and registry_entry.value else ""
            if not registry and ("image", "registry") in by_path:
                registry = by_path[("image", "registry")].value
            if not tag and ("image", "tag") in by_path:
                tag = by_path[("image", "tag")].value
            effective_tag = tag or app_version or None
            if re.match(r"^[^/]+\.[^/]+/", repo_value) or repo_value.startswith("localhost:"):
                ref = parse_image_ref(f"{repo_value}:{effective_tag}" if effective_tag else repo_value)
            else:
                ref = image_ref_from_parts(registry, repo_value, effective_tag)
            add(ref, f"{source_path}:{e.line}", pinned_override=(effective_tag if not tag and app_version else None))
    return parts


def subchart_images(chart_meta_text: str, values_text: str, archive_label: str) -> list[Part]:
    meta = parse_chart_meta(chart_meta_text)
    app_version = meta.get("appVersion") or None
    entries = scan_scalars(values_text)
    by_path = {e.path: e for e in entries}
    parts: list[Part] = []
    seen: set[str] = set()

    def add(ref: ImageRef, source: str, pinned_override: str | None = None) -> None:
        part = part_from_image(ref, "image", source, pinned_override=pinned_override)
        if part.id not in seen:
            seen.add(part.id)
            parts.append(part)

    for e in entries:
        if e.value and ("image" in e.key.lower() or e.key.lower().endswith("image")):
            if "${" in e.value or e.value.startswith("{") or e.value.startswith("[") or "{{" in e.value:
                continue
            if ":" in e.value and " " not in e.value and e.key.lower() != "pullpolicy":
                try:
                    ref = parse_image_ref(e.value)
                except Exception:
                    continue
                if ref.tag:
                    add(ref, f"{archive_label}:{e.line}")
        if len(e.path) >= 2 and e.path[-1] == "repository" and e.path[-2] == "image" and e.value:
            base = e.path[:-1]
            tag_entry = by_path.get(base + ("tag",))
            tag = tag_entry.value if tag_entry else ""
            repo_value = e.value
            registry_entry = by_path.get(base + ("registry",))
            registry = registry_entry.value if registry_entry and registry_entry.value else ""
            if not registry and ("image", "registry") in by_path:
                registry = by_path[("image", "registry")].value
            if not tag and ("image", "tag") in by_path:
                tag = by_path[("image", "tag")].value
            effective_tag = tag or app_version
            if re.match(r"^[^/]+\.[^/]+/", repo_value) or repo_value.startswith("localhost:"):
                ref = parse_image_ref(f"{repo_value}:{effective_tag}" if effective_tag else repo_value)
            else:
                ref = image_ref_from_parts(registry, repo_value, effective_tag)
            add(ref, f"{archive_label}:{e.line}", pinned_override=(effective_tag if not tag and app_version else None))
    return parts


def _chart_archive_parts(root: Path, dep: dict) -> list[Part]:
    name, version = dep["name"], dep["version"]
    charts_dir = root / "charts" / "ambit" / "charts"
    candidates = sorted(charts_dir.glob(f"{name}-*.tgz"))
    exact = charts_dir / f"{name}-{version}.tgz"
    archive = exact if exact.exists() else None
    if archive is None:
        for c in candidates:
            if c.name.startswith(f"{name}-{version}"):
                archive = c
                break
    if archive is None:
        raise RuntimeError(
            f"missing chart archive for {name} {version} in charts/ambit/charts; run `make deps` (helm dependency build charts/ambit)"
        )
    members: dict[str, str] = {}
    with tarfile.open(archive, "r:gz") as tf:
        for m in tf.getmembers():
            if not m.isfile():
                continue
            if m.name == "Chart.yaml" or m.name.endswith("/Chart.yaml"):
                if "/" not in m.name or m.name.count("/") == 1:
                    f = tf.extractfile(m)
                    if f:
                        members["Chart.yaml"] = f.read().decode("utf-8", "replace")
            if m.name == "values.yaml" or m.name.endswith("/values.yaml"):
                if "/" not in m.name or m.name.count("/") == 1:
                    f = tf.extractfile(m)
                    if f:
                        members["values.yaml"] = f.read().decode("utf-8", "replace")
    if "values.yaml" not in members:
        raise RuntimeError(f"chart archive {archive.name} has no values.yaml")
    return subchart_images(members.get("Chart.yaml", ""), members["values.yaml"], f"charts/ambit/charts/{archive.name}")


def discover_parts(root: Path, chart_files: dict[str, tuple[str, str]] | None = None) -> list[Part]:
    parts: list[Part] = []
    values_path = root / "charts/ambit/values.yaml"
    chart_path = root / "charts/ambit/Chart.yaml"
    chart_text = chart_path.read_text()
    chart_meta = parse_chart_meta(chart_text)
    app_version = chart_meta.get("appVersion") or None
    parts.extend(value_images(values_path.read_text(), "charts/ambit/values.yaml", app_version))

    deps = parse_chart_dependencies(chart_text)
    for dep in deps:
        name, version = dep["name"], dep["version"]
        pv = parse_version(version)
        line = dep.get("_line")
        part = Part(
            id=f"chart:{name}",
            name=f"{name} chart",
            kind="chart",
            source=f"charts/ambit/Chart.yaml:{line}",
            pinned=version,
            pinned_version=pv,
            not_version_tag=pv is None,
            github="agentgateway/agentgateway" if name == "agentgateway" else ("stacklok/toolhive" if name == "toolhive-operator" else None),
            release_source="github",
        )
        parts.append(part)
        if chart_files and name in chart_files:
            ctext, vtext = chart_files[name]
            parts.extend(subchart_images(ctext, vtext, f"{name}-{version}.tgz"))
        else:
            parts.extend(_chart_archive_parts(root, dep))

    makefile_path = root / "Makefile"
    makefile = parse_makefile_vars(makefile_path.read_text()) if makefile_path.exists() else {}
    make_parts = [
        ("GATEWAY_API_VERSION", "crds:gateway-api", "Gateway API CRDs", "kubernetes-sigs/gateway-api"),
        ("AGENTGATEWAY_VERSION", "crds:agentgateway", "agentgateway CRDs", "agentgateway/agentgateway"),
        ("TOOLHIVE_VERSION", "crds:toolhive", "ToolHive CRDs", "stacklok/toolhive"),
    ]
    for var, pid, pname, github in make_parts:
        if var not in makefile:
            continue
        value, line = makefile[var]
        pv = parse_version(value)
        parts.append(Part(
            id=pid, name=pname, kind="crds", source=f"Makefile:{line}", pinned=value,
            pinned_version=pv, not_version_tag=pv is None, github=github, release_source="github",
        ))

    gomod_path = root / "go.mod"
    if gomod_path.exists():
        gomod = parse_go_mod(gomod_path.read_text())
        if gomod:
            value, line = gomod
            pv = parse_version(value)
            parts.append(Part(
                id="toolchain:go", name="Go toolchain", kind="toolchain", source=f"go.mod:{line}",
                pinned=value, pinned_version=pv, not_version_tag=pv is None, github=None,
                release_source="go", osv_package=("Go", "stdlib"),
            ))

    dockerfile_path = root / "Dockerfile"
    if dockerfile_path.exists():
        seen: set[str] = set()
        for lineno, line in enumerate(dockerfile_path.read_text().splitlines(), 1):
            m = re.match(r"^FROM\s+(?:--platform=\S+\s+)?(\S+)", line)
            if not m:
                continue
            raw = m.group(1)
            if "$" in raw or raw.startswith("scratch"):
                continue
            try:
                ref = parse_image_ref(raw)
            except Exception:
                continue
            part = part_from_image(ref, "base-image", f"Dockerfile:{lineno}")
            if part.id not in seen:
                seen.add(part.id)
                parts.append(part)

    # One entry per pinned part: the first source wins. values.yaml comes before the subchart archives, so an image
    # that Ambit overrides in its own values (toolhive-operator.operator.* and registryAPI.image) is shown with the
    # value that is really installed, not with the upstream chart default.
    unique: list[Part] = []
    seen_ids: set[str] = set()
    for part in parts:
        if part.id in seen_ids:
            continue
        seen_ids.add(part.id)
        unique.append(part)
    return unique


# ---------------------------------------------------------------------------
# Enrichment

def _image_date(part: Part, sources: Sources, cache: dict) -> str | None:
    if not part.tag or not part.registry or not part.repository:
        return None
    key = ("image_date", part.registry, part.repository, part.tag)
    if key in cache:
        return cache[key]
    date = None
    try:
        if part.registry == "docker.io":
            info = sources.docker_tag(part.repository, part.tag)
            date = (info.get("last_updated") or info.get("tag_last_pushed") or "")[:10] or None
        else:
            date = sources.oci_image_created(part.registry, part.repository, part.tag)
    except Exception:
        date = None
    cache[key] = date
    return date


def _releases_for(part: Part, sources: Sources, cache: dict) -> list[Release]:
    source = part.release_source
    if source == "github" and part.github:
        key = ("releases", "github", part.github)
        if key not in cache:
            cache[key] = normalize_github_releases(sources.github_releases(part.github))
        return cache[key]
    if source == "go":
        key = ("releases", "go")
        if key not in cache:
            cache[key] = normalize_go_releases(sources.go_releases_html())
        return cache[key]
    if source == "oci" and part.registry and part.repository:
        key = ("releases", "oci", part.registry, part.repository)
        if key not in cache:
            cache[key] = normalize_oci_tags(sources.oci_tags(part.registry, part.repository))
        return cache[key]
    return []


def _pinned_date(part: Part, releases: list[Release], pin: ParsedVersion, sources: Sources, cache: dict) -> str | None:
    exact = [r for r in releases if r.parsed.nums == pin.nums]
    if exact:
        return min(exact, key=lambda r: (r.date or "9999-99-99", r.tag)).date
    if part.release_source == "github" and part.github and not part.is_own and len(pin.nums) >= 3:
        repo_name = part.github.split("/")[-1].lower()
        suffixes = ["-lts", "-stable", ""] if repo_name == "clickhouse" else [""]
        for suffix in suffixes:
            for prefix in ("v", ""):
                tag = f"{prefix}{pin.display()}{suffix}"
                raw = sources.github_release_by_tag(part.github, tag)
                if raw and not raw.get("draft") and not raw.get("prerelease"):
                    rel = normalize_release(str(raw.get("tag_name") or tag), raw.get("published_at"), raw.get("html_url"))
                    if rel:
                        return rel.date
    return None


def _release_summary(rel: Release | None) -> dict | None:
    if rel is None:
        return None
    return {"version": rel.version, "tag": rel.tag, "date": rel.date, "url": rel.url}


def _advisories_for(part: Part, pin: ParsedVersion, sources: Sources, cache: dict) -> list[dict]:
    out: list[dict] = []
    seen: set[tuple[str, str]] = set()
    if not part.is_own and part.github:
        key = ("advisories", "github", part.github)
        if key not in cache:
            cache[key] = sources.github_advisories(part.github)
        project = part.github.split("/")[-1] if part.github else None
        for raw in cache[key]:
            if part.kind == "go-module":
                adv = _go_module_advisory(raw, part, pin)
            else:
                adv = advisory_from_github(raw, pin, project)
            if adv and (adv["id"], adv["source"]) not in seen:
                seen.add((adv["id"], adv["source"]))
                out.append(adv)
    if part.osv_package:
        ecosystem, package = part.osv_package
        key = ("osv_query", ecosystem, package, pin.display())
        if key not in cache:
            cache[key] = sources.osv_query(ecosystem, package, pin.display())
        for adv in osv_advisories_for_pin(cache[key], package, ecosystem, pin):
            if (adv["id"], adv["source"]) not in seen:
                seen.add((adv["id"], adv["source"]))
                out.append(adv)
    out.sort(key=lambda a: (a.get("published") or "", a.get("id") or ""))
    return out


def _go_module_advisory(raw: dict, part: Part, pin: ParsedVersion | None) -> dict | None:
    named = [v for v in raw.get("vulnerabilities") or [] if go_vulnerability_names_module(v, part.name, part.github)]
    if not named or raw.get("state") not in (None, "published"):
        return None
    if pin is None:
        adv = _github_advisory(raw, None)
        adv["please_look"] = f"the pin {part.pinned} cannot be compared with the advisory: please look"
        return adv
    return advisory_from_github({**raw, "vulnerabilities": named}, pin)


def _set_fix_dates(advisories: list[dict], releases: list[Release], pin: ParsedVersion | None, today: datetime.date) -> None:
    for adv in advisories:
        fixed = parse_version(adv.get("fixed_version"))
        rel = select_fix_release(releases, fixed, pin) if fixed else None
        if rel and rel.date:
            adv["fixed_release"] = rel.tag
            adv["day0"] = rel.date
            adv["days_since_day0"] = max(0, (today - datetime.date.fromisoformat(rel.date)).days)
        else:
            adv["waiting_on_upstream_since"] = adv["published"]


def go_module_parts(root: Path) -> list[Part]:
    gomod_path = root / "go.mod"
    if not gomod_path.exists():
        return []
    parts = []
    for module, version, line in parse_go_requires(gomod_path.read_text()):
        pv = parse_version(version)
        repo = go_module_repo(module)
        parts.append(Part(
            id=f"go-module:{module}", name=module, kind="go-module", source=f"go.mod:{line}", pinned=version,
            pinned_version=pv, not_version_tag=pv is None, github=repo,
            not_read=None if repo else go_module_not_read(module) or "no GitHub repository is known for this module path",
        ))
    return parts


def enrich_go_module(part: Part, sources: Sources, today: datetime.date, cache: dict) -> None:
    """Advisories first: a module without one costs one API call and no release list."""
    if part.not_read:
        return
    pin = part.pinned_version
    try:
        advisories = _advisories_for(part, pin, sources, cache)
    except (RuntimeError, OSError, ValueError):
        part.not_read = f"the advisories of {part.github} could not be read"
        return
    if not advisories:
        return
    try:
        releases = _releases_for(part, sources, cache)
    except (RuntimeError, OSError, ValueError):
        releases = []
    if pin:
        part.same_line = _release_summary(select_same_line(releases, pin))
        part.newest = _release_summary(select_newest(releases))
    _set_fix_dates(advisories, releases, pin, today)
    for adv in advisories:
        if adv["fixed_version"] and not adv["day0"]:
            adv["please_look"] = f"fixed in {adv['fixed_version']}, no GitHub release of that version found: please look"
    part.advisories = advisories


def enrich_part(part: Part, sources: Sources, today: datetime.date, cache: dict | None = None) -> Part:
    if cache is None:
        cache = {}
    if part.pinned_version is None or part.not_version_tag:
        part.not_version_tag = True
        if part.registry:
            part.image_date = _image_date(part, sources, cache)
        part.pinned_date = part.image_date
        part.same_line = None
        part.newest = None
        part.advisories = []
        return part
    pin = part.pinned_version
    releases = _releases_for(part, sources, cache)
    part.same_line = _release_summary(select_same_line(releases, pin))
    part.newest = _release_summary(select_newest(releases))
    part.pinned_date = _pinned_date(part, releases, pin, sources, cache)
    if part.pinned_date is None and (part.kind == "base-image" or part.registry == "docker.io"):
        part.image_date = _image_date(part, sources, cache)
        part.pinned_date = part.image_date
    elif part.kind == "base-image":
        part.image_date = _image_date(part, sources, cache)
    advisories = _advisories_for(part, pin, sources, cache)
    if part.pinned_date:
        # "published since the pinned version": an advisory with no fixed version that was
        # published before the pinned release is not a fix since the pin.
        advisories = [
            a for a in advisories
            if a.get("fixed_version") or not a.get("published") or a["published"] >= part.pinned_date
        ]
    _set_fix_dates(advisories, releases, pin, today)
    part.advisories = advisories
    return part


def build_report(root: Path, sources: Sources, today: datetime.date, chart_files: dict[str, tuple[str, str]] | None = None) -> list[Part]:
    parts = discover_parts(root, chart_files=chart_files)
    cache: dict = {}
    for part in parts:
        enrich_part(part, sources, today, cache)
    for part in go_module_parts(root):
        enrich_go_module(part, sources, today, cache)
        parts.append(part)
    return parts


# ---------------------------------------------------------------------------
# Rendering

def _md_escape(text: str) -> str:
    return text.replace("|", "\\|").replace("\n", " ")


def _has_row(part: Part) -> bool:
    """A direct Go module without an advisory is named in one list, not in a row of its own."""
    return part.kind != "go-module" or bool(part.advisories)


def _go_modules_without_row(parts: list[Part]) -> tuple[list[str], dict[str, str]]:
    quiet = [p for p in parts if not _has_row(p)]
    return [p.name for p in quiet if not p.not_read], {p.name: p.not_read for p in quiet if p.not_read}


def _fix_cell(adv: dict) -> str:
    label = f"[{adv['id']}]({adv['url']})" if adv.get("url") else adv["id"]
    details = f"{adv['severity']}, published {adv['published']}"
    if adv.get("please_look"):
        details += f", {_md_escape(adv['please_look'])}"
    elif adv.get("fixed_version"):
        if adv.get("day0"):
            details += (
                f", fixed in {adv['fixed_version']}, release {adv['fixed_release']} on {adv['day0']}"
                f": {adv['days_since_day0']} days since day 0"
            )
        else:
            details += f", fixed version {adv['fixed_version']}, waiting on upstream since {adv['waiting_on_upstream_since']}"
    else:
        details += f", waiting on upstream since {adv['waiting_on_upstream_since']}"
    return f"{label} ({details})"


def render_markdown(parts: list[Part], today: datetime.date) -> str:
    lines = [
        "# Ambit versions and upstream security fixes",
        "",
        f"Generated: {today.isoformat()}.",
        "Day 0 is the day upstream publishes a release that contains the fix.",
        "Maintainers review each upstream fix separately.",
        "",
        "| Part | Source | Pinned | Newest on this line | Newest overall | Security fixes since the pin |",
        "| --- | --- | --- | --- | --- | --- |",
    ]

    def ver_cell(rel: dict | None) -> str:
        if not rel:
            return "—"
        date = f" ({rel['date']})" if rel.get("date") else ""
        return f"`{rel['version']}`{date}"

    for p in filter(_has_row, parts):
        if p.not_version_tag and p.kind != "go-module":
            date = p.image_date or p.pinned_date
            pinned = f"not a version tag ({'image date ' + date if date else 'image date unknown'})"
            same = "—"
            newest = "—"
        else:
            date = f" ({p.pinned_date})" if p.pinned_date else ""
            pinned = f"`{p.pinned}`{date}"
            same = ver_cell(p.same_line)
            newest = ver_cell(p.newest)
        if p.advisories:
            fixes = "<br>".join(_fix_cell(a) for a in p.advisories)
        else:
            fixes = "none"
        lines.append(
            f"| {_md_escape(p.name)} | `{_md_escape(p.source)}` | {pinned} | {same} | {newest} | {fixes} |"
        )
    quiet, unread = _go_modules_without_row(parts)
    if quiet or unread:
        lines += ["", "Direct Go modules without a row above (the advisories that each project publishes on GitHub):", ""]
        if quiet:
            lines.append(f"- no advisory for the pinned version: {', '.join(quiet)}")
        for reason in dict.fromkeys(unread.values()):
            lines.append(f"- not read: {', '.join(m for m, r in unread.items() if r == reason)} ({reason})")
    return "\n".join(lines) + "\n"


def render_json(parts: list[Part], today: datetime.date, generated_at: str | None = None) -> dict:
    data = {
        "schema": SCHEMA,
        "generated_at": generated_at or datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "today": today.isoformat(),
        "day_zero": "the day upstream publishes a release that contains the fix",
        "parts": [p.to_json() for p in parts if _has_row(p)],
    }
    if any(p.kind == "go-module" for p in parts):
        quiet, unread = _go_modules_without_row(parts)
        data["go_modules"] = {"no_advisory": quiet, "not_read": unread}
    return data


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Versions table and upstream security fixes")
    ap.add_argument("--json", default="versions.json", help="path of the JSON output")
    ap.add_argument("--markdown", default="versions.md", help="path of the Markdown output")
    ap.add_argument("--root", default=str(Path(__file__).resolve().parent.parent), help="repository root")
    ap.add_argument("--today", default=None, help="UTC day for day counts (YYYY-MM-DD), default today")
    args = ap.parse_args(argv)
    today = datetime.date.fromisoformat(args.today) if args.today else datetime.datetime.now(datetime.timezone.utc).date()
    root = Path(args.root).resolve()
    parts = build_report(root, Sources(), today)
    data = render_json(parts, today)
    md = render_markdown(parts, today)
    Path(args.json).write_text(json.dumps(data, indent=2, ensure_ascii=False) + "\n")
    Path(args.markdown).write_text(md)
    fixes = sum(len(p.advisories) for p in parts)
    quiet, unread = _go_modules_without_row(parts)
    print(f"{len(data['parts'])} parts, {fixes} advisories, {len(quiet)} Go modules without one, {len(unread)} not read; "
          f"wrote {args.json} and {args.markdown}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
