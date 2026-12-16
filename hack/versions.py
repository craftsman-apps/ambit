#!/usr/bin/env python3
"""Ambit pinned versions, upstream releases and security advisories.

Usage:
  python3 hack/versions.py [--root DIR] [--json FILE] [--markdown FILE] [--date YYYY-MM-DD]
                           [--fixtures FILE]

Writes a JSON report and a Markdown table for every pinned part of Ambit: the images in
charts/ambit/values.yaml (both `name:tag@sha256:digest` and `repository` + `tag`), the images
of the chart dependencies (charts/ambit/Chart.yaml: agentgateway and toolhive-operator), the
versions in the Makefile, the Go version in go.mod and the base images in the Dockerfile.

The script uses only the Python standard library. GitHub releases and security advisories are
read with `gh api`; OSC packages use https://api.osv.dev; chart dependencies are pulled with
`helm`; image dates come from the registry API.

JSON output (schema "ambit-versions/1"), fields kept stable for package AP3 (scanners and the
VEX file) and AP10 (the release report):

  schema                 string, "ambit-versions/1".
  generated_at           RFC 3339 UTC time of the run.
  report_date            YYYY-MM-DD date used for the day counts (also --date).
  parts                  list of part objects, one per pin (see below).

Part object:
  id                     stable identifier, e.g. "image:oauth.hydra.image" or
                         "chart:agentgateway" or "makefile:GATEWAY_API_VERSION".
  name                   short human-readable name (image repository or project).
  kind                   "image", "base_image", "chart", "subchart_image",
                         "makefile_version" or "go_version".
  source                 file (or repository path) of the pin.
  field                  key, path or line of the pin in that source.
  pinned                 the pinned tag or version string as written (empty tag uses the
                         chart appVersion; `pinned_note` says so).
  pinned_version         normalized version string, or null when the tag is not a version.
  pinned_digest          image digest with the sha256: prefix, or null.
  line                   the upstream line followed: major.minor (or the project's LTS
                         line for ClickHouse; major only when the pin has one number).
  tag_note               "not a version tag" when pinned_version is null, else null.
  image_date             YYYY-MM-DD of the image build (registry config), or null.
  upstream_repo          GitHub repository (owner/name) of the upstream project, or null.
  newest_same_line       newest stable upstream release on `line`:
                         {"version", "tag", "published_at"} or null.
  newest_overall         newest stable upstream release overall, same object or null.
  update_available       true when newest_same_line is newer than pinned_version.
  advisories             list of security advisory objects published for the upstream project
                         that affect the pinned version (empty when there are none).
  error                  null, or a message when the upstream could not be checked.

Advisory object:
  id                     GHSA id (GitHub source) or OSV id (OSV source).
  aliases                list of other ids (CVE, GHSA, ...).
  source                 "github" (repository security advisory through gh api) or "osv".
  summary                advisory title.
  severity               "critical", "high", "medium", "low" or "unknown".
  published_at           RFC 3339 publish date of the advisory, or null.
  fixed_version          first fixed version known for the pinned line, or null when no fix
                         is known (or the fix cannot be mapped to a version).
  fixed_release          upstream release tag that first contains the fix, or null.
  fixed_release_date     YYYY-MM-DD of that release (day 0), or null.
  day_zero               same value as fixed_release_date (kept as an explicit name).
  status                 "fixed" when an upstream release with the fix exists,
                         "waiting_on_upstream" otherwise.
  waiting_since          YYYY-MM-DD of the advisory publication when status is
                         "waiting_on_upstream", else null.
  days_since_day_zero    whole days from day 0 to report_date when status is "fixed", else null.
  days_waiting           whole days from waiting_since to report_date when waiting, else null.
  url                    advisory URL, or null.

No assessment ("applies" or "does not apply") is in this report: that is the maintainers'
review (docs/maintainers/upstream-updates.md).
"""
import argparse
import dataclasses
import datetime as dt
import functools
import json
import os
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import urllib.error
import urllib.parse
import urllib.request

SCHEMA = "ambit-versions/1"
DEFAULT_JSON = "versions.json"
DEFAULT_MARKDOWN = "versions.md"

# Upstream projects by canonical image repository (docker.io/... for Docker Hub).
IMAGE_UPSTREAM = {
    "docker.io/oryd/hydra": {"repo": "ory/hydra"},
    "docker.io/clickhouse/clickhouse-server": {"repo": "ClickHouse/ClickHouse", "line": "26.3"},
    "docker.io/otel/opentelemetry-collector-contrib": {
        "repo": "open-telemetry/opentelemetry-collector-contrib"
    },
    "docker.io/envoyproxy/ratelimit": {"repo": "envoyproxy/ratelimit"},
    "docker.io/valkey/valkey": {"repo": "valkey-io/valkey"},
    "ghcr.io/dexidp/dex": {"repo": "dexidp/dex"},
    "ghcr.io/craftsman-apps/ambit-console": {"repo": "craftsman-apps/ambit"},
    "cr.agentgateway.dev/controller": {"repo": "agentgateway/agentgateway"},
    "cr.agentgateway.dev/agentgateway": {"repo": "agentgateway/agentgateway"},
    "ghcr.io/stacklok/toolhive/operator": {"repo": "stacklok/toolhive"},
    "ghcr.io/stacklok/toolhive/proxyrunner": {"repo": "stacklok/toolhive"},
    "ghcr.io/stacklok/toolhive/vmcp": {"repo": "stacklok/toolhive"},
    "ghcr.io/stacklok/thv-registry-api": {"repo": "stacklok/toolhive-registry-server"},
    "docker.io/library/node": {"repo": "nodejs/node"},
    "docker.io/library/golang": {
        "repo": "golang/go",
        "release_source": "go",
        "advisory_sources": ["osv"],
        "osv": {"package": "stdlib", "ecosystem": "Go"},
    },
    "gcr.io/distroless/static-debian13": {"repo": "GoogleContainerTools/distroless"},
}

CHART_UPSTREAM = {
    "agentgateway": {"repo": "agentgateway/agentgateway"},
    "toolhive-operator": {"repo": "stacklok/toolhive"},
}

MAKEFILE_VERSIONS = {
    "GATEWAY_API_VERSION": {"name": "Gateway API CRDs", "repo": "kubernetes-sigs/gateway-api"},
    "AGENTGATEWAY_VERSION": {"name": "agentgateway CRDs", "repo": "agentgateway/agentgateway"},
    "TOOLHIVE_VERSION": {"name": "ToolHive CRDs", "repo": "stacklok/toolhive"},
}


# --------------------------------------------------------------------------- versions

_VERSION_RE = re.compile(r"^(?:go)?[vV]?(\d+(?:\.\d+)*)(?:-([0-9A-Za-z][0-9A-Za-z.-]*))?(?:\+.*)?$")
_PRE_WORDS = ("alpha", "beta", "rc", "pre", "preview", "dev", "snapshot")


@functools.total_ordering
@dataclasses.dataclass(frozen=True)
class Version:
    nums: tuple
    pre: tuple = ()

    def is_prerelease(self):
        return bool(self.pre)

    def normalized(self):
        s = ".".join(str(n) for n in self.nums)
        if self.pre:
            s += "-" + ".".join(self.pre)
        return s

    def _key(self):
        nums = self.nums + (0,) * (8 - len(self.nums))
        # A release sorts after its pre-releases.
        pre = (1,) if not self.pre else (0,) + tuple(
            (0, int(p)) if p.isdigit() else (1, p) for p in self.pre
        )
        return nums, pre

    def __eq__(self, other):
        return isinstance(other, Version) and self._key() == other._key()

    def __lt__(self, other):
        return self._key() < other._key()

    def __hash__(self):
        return hash(self._key())


def parse_version(text, allow_variant=False):
    """Parse a tag or version. Returns None when it is not a version (e.g. a commit id)."""
    if not isinstance(text, str):
        return None
    s = text.strip().strip("\"'")
    m = _VERSION_RE.match(s)
    if not m:
        return None
    nums = tuple(int(x) for x in m.group(1).split("."))
    suffix = m.group(2)
    pre = ()
    if suffix:
        low = suffix.lower()
        if low in ("lts", "stable"):
            pre = ()
        elif allow_variant and not low.startswith(_PRE_WORDS):
            # Image variants such as node:26-alpine: the number is the version, the suffix names
            # the variant, not a pre-release.
            pre = ()
        else:
            pre = tuple(suffix.split("."))
    return Version(nums, pre)


def parse_fixed_version(text):
    if not isinstance(text, str):
        return None
    s = text.strip().strip("\"'")
    if not s or s.lower() == "none":
        return None
    s = re.sub(r"\s+(and above|and later|or later|and below|and earlier|or earlier)\s*$", "", s, flags=re.I)
    s = re.sub(r"^(>=|<=|==|=|>|<|\^|~)\s*", "", s)
    return parse_version(s)


def line_of(version):
    if version is None:
        return None
    n = min(2, len(version.nums))
    return ".".join(str(x) for x in version.nums[:n])


def line_matches(version, line):
    if version is None or not line:
        return False
    parts = tuple(int(x) for x in line.split("."))
    if len(version.nums) < len(parts):
        return False
    return version.nums[: len(parts)] == parts


def split_csv(text):
    return [x.strip() for x in (text or "").split(",") if x.strip()]


def parse_range_clause(clause):
    s = clause.strip()
    s = re.sub(r"^[vV](?=[<>=])", "", s)
    # GitHub's human writing: "1.2.3 and below" / "1.2.3 and above".
    if re.match(r"^(.+?)\s+(and below|and earlier|or earlier)$", s, re.I):
        s = "<= " + re.sub(r"\s+(and below|and earlier|or earlier)$", "", s, flags=re.I)
    elif re.match(r"^(.+?)\s+(and above|and later|or later)$", s, re.I):
        s = ">= " + re.sub(r"\s+(and above|and later|or later)$", "", s, flags=re.I)
    m = re.match(r"^(<=|>=|==|<|>|=)?\s*(.+)$", s)
    if not m:
        return None
    op = m.group(1) or "="
    v = parse_version(m.group(2).strip())
    if v is None:
        return None
    return op, v


def _clause_matches(pinned, op, v):
    if op in ("=", "=="):
        return pinned == v
    if op == "<":
        return pinned < v
    if op == "<=":
        return pinned <= v
    if op == ">":
        return pinned > v
    if op == ">=":
        return pinned >= v
    return False


def range_matches(pinned, range_text):
    raw = split_csv(range_text)
    if not raw:
        return True
    clauses = [parse_range_clause(c) for c in raw]
    if any(c is None for c in clauses):
        return True  # do not drop an advisory whose range uses a syntax we do not know
    ops = {c[0] for c in clauses}
    # GitHub writes a range with a lower and an upper bound as AND (">= a, < b"), and a list of
    # upper bounds for several release lines as OR ("<= a, <= b"). Use the same reading.
    has_lower = bool(ops & {">", ">="})
    has_upper = bool(ops & {"<", "<=", "=", "=="})
    if has_lower and has_upper:
        return all(_clause_matches(pinned, op, v) for op, v in clauses)
    return any(_clause_matches(pinned, op, v) for op, v in clauses)


# --------------------------------------------------------------------------- YAML-ish readers

def strip_comment(value):
    value = value.strip()
    if not value:
        return ""
    out = []
    quote = None
    for i, ch in enumerate(value):
        if quote:
            out.append(ch)
            if ch == quote:
                quote = None
        elif ch in ("'", '"'):
            quote = ch
            out.append(ch)
        elif ch == "#" and (i == 0 or value[i - 1].isspace()):
            break
        else:
            out.append(ch)
    return "".join(out).strip()


def unquote(value):
    value = value.strip()
    if len(value) >= 2 and value[0] == value[-1] and value[0] in ("'", '"'):
        return value[1:-1]
    return value


@dataclasses.dataclass
class YamlEntry:
    path: str
    value: str
    line: int
    indent: int
    is_map: bool


def parse_yaml_entries(text):
    """Read the scalar keys of a block-style YAML file with their dotted paths and line numbers.

    This handles the values files of this repository without PyYAML (the script uses only the
    standard library): mappings with spaces, scalar strings, quotes and comments. Lists are
    ignored (their entries are not image pins). A key with no value is treated as a map.
    """
    entries = []
    stack = []  # (indent, key)
    for ln, raw in enumerate(text.splitlines(), 1):
        if not raw.strip() or raw.lstrip().startswith("#"):
            continue
        if "\t" in raw[: len(raw) - len(raw.lstrip())]:
            continue
        indent = len(raw) - len(raw.lstrip(" "))
        body = raw.strip()
        if body.startswith("- "):
            # A list item. A mapping inside a list does not occur in the files read here.
            continue
        m = re.match(r"^([A-Za-z0-9_.\-/]+):(?:\s*(.*))?$", body)
        if not m:
            continue
        key = m.group(1)
        value = strip_comment(m.group(2) or "")
        while stack and indent <= stack[-1][0]:
            stack.pop()
        path = ".".join([k for _, k in stack] + [key])
        entries.append(YamlEntry(path, unquote(value), ln, indent, value == ""))
        if value == "":
            stack.append((indent, key))
    return entries


def parse_entries_map(entries):
    return {e.path: e.value for e in entries if not e.is_map}


def parse_image_ref(text):
    """Split an image reference into repository, tag, digest and normalized canonical repo."""
    s = text.strip().strip("\"'")
    digest = None
    if "@" in s:
        s, digest = s.split("@", 1)
    tag = None
    last_slash = s.rfind("/")
    last_colon = s.rfind(":")
    if last_colon > last_slash:
        tag = s[last_colon + 1 :]
        repo = s[:last_colon]
    else:
        repo = s
    if digest is not None and not digest.startswith("sha256:"):
        digest = digest
    # A registry host is the first path segment when it has a dot or a port.
    parts = repo.split("/")
    if len(parts) > 1 and ("." in parts[0] or ":" in parts[0] or parts[0] == "localhost"):
        registry = parts[0]
        name = "/".join(parts[1:])
    else:
        registry = "docker.io"
        name = repo
        if "/" not in name:
            name = "library/" + name
    canonical = f"{registry}/{name}"
    return {
        "repository": repo,
        "tag": tag or "",
        "digest": digest,
        "canonical": canonical,
        "registry": registry,
        "registry_repo": name,
    }


def _image_part_from_parts(path, source, field, ref, line_numbers, extra=None):
    parsed = parse_image_ref(ref)
    d = {
        "id": f"image:{path}",
        "name": parsed["repository"],
        "kind": "image",
        "source": source,
        "field": field,
        "pinned": parsed["tag"],
        "pinned_version": None,
        "pinned_digest": parsed["digest"],
        "line": None,
        "tag_note": None,
        "image_date": None,
        "upstream_repo": None,
        "newest_same_line": None,
        "newest_overall": None,
        "update_available": False,
        "advisories": [],
        "error": None,
        "_canonical": parsed["canonical"],
        "_registry": parsed["registry"],
        "_registry_repo": parsed["registry_repo"],
        "_image_ref": ref,
        "_source_lines": line_numbers,
    }
    if extra:
        d.update(extra)
    return d


def parse_values_images(text, source="charts/ambit/values.yaml", app_version=None):
    entries = parse_yaml_entries(text)
    by_path = {e.path: e for e in entries}
    parts = []
    for e in entries:
        if e.path.split(".")[-1] != "image":
            continue
        prefix = e.path + "."
        children = {c.path[len(prefix) :]: c for c in entries if c.path.startswith(prefix)}
        if not e.is_map:
            lines = [e.line]
            part = _image_part_from_parts(e.path, source, e.path, e.value, lines)
            parts.append(part)
            continue
        repo_e = children.get("repository")
        tag_e = children.get("tag")
        reg_e = children.get("registry")
        if repo_e is None and tag_e is None:
            continue
        repo = repo_e.value if repo_e else ""
        if reg_e and reg_e.value and "." not in repo.split("/")[0]:
            repo = reg_e.value.rstrip("/") + "/" + repo
        tag = tag_e.value if tag_e else ""
        lines = [x.line for x in (e, repo_e, tag_e) if x is not None]
        if tag == "" and app_version:
            ref = f"{repo}:{app_version}"
            extra = {
                "pinned": app_version,
                "pinned_note": "tag is empty; uses the chart appVersion",
                "_resolved_tag": app_version,
                "_repo_only": repo,
            }
        else:
            ref = f"{repo}:{tag}" if tag else repo
            extra = None
        part = _image_part_from_parts(e.path, source, e.path, ref, lines, extra)
        part["_repo_only"] = repo
        if extra is None or "_resolved_tag" not in extra:
            part["_resolved_tag"] = tag
        parts.append(part)
    return parts


def parse_chart_dependencies(text):
    deps = []
    in_deps = False
    cur = None
    for raw in text.splitlines():
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        if re.match(r"^dependencies:\s*$", line):
            in_deps = True
            continue
        if in_deps and re.match(r"^[A-Za-z0-9_.\-]+:\s*", line) and not line.startswith("-"):
            # Another top-level key ends the dependencies list; nested keys (version,
            # repository) fall through to the parser below.
            if raw == raw.lstrip():
                in_deps = False
                cur = None
                continue
        if not in_deps:
            continue
        m = re.match(r"^-\s*name:\s*([^\s#]+)", line)
        if m:
            if cur:
                deps.append(cur)
            cur = {"name": unquote(m.group(1))}
            continue
        if cur is None:
            continue
        m = re.match(r"^(version|repository):\s*(.*)$", line)
        if m:
            cur[m.group(1)] = unquote(strip_comment(m.group(2)))
    if cur:
        deps.append(cur)
    return deps


def parse_chart_app_version(text):
    m = re.search(r"^appVersion:\s*(.+)$", text, re.M)
    return unquote(strip_comment(m.group(1))) if m else None


def parse_makefile_versions(text):
    out = {}
    for raw in text.splitlines():
        m = re.match(r"^([A-Z_]+_VERSION)\s*[?]?=\s*(\S+)", raw.strip())
        if m and m.group(1) in MAKEFILE_VERSIONS:
            out[m.group(1)] = m.group(2)
    return out


def parse_gomod_go(text):
    m = re.search(r"^go\s+(\S+)", text, re.M)
    return m.group(1) if m else None


def parse_dockerfile_images(text, source="Dockerfile"):
    seen = set()
    parts = []
    for ln, raw in enumerate(text.splitlines(), 1):
        m = re.match(r"^\s*FROM\s+(?:--platform=\S+\s+)?(\S+)", raw)
        if not m:
            continue
        ref = m.group(1)
        if ref in seen:
            continue
        seen.add(ref)
        parsed = parse_image_ref(ref)
        part = _image_part_from_parts(
            f"dockerfile:{parsed['canonical']}",
            source,
            f"FROM line {ln}",
            ref,
            [ln],
        )
        part["kind"] = "base_image"
        part["name"] = parsed["repository"]
        parts.append(part)
    return parts


def parse_subchart_images(name, values_text, chart_yaml_text):
    """Images the given subchart installs, from its values.yaml and Chart.yaml."""
    entries = parse_yaml_entries(values_text)
    vals = parse_entries_map(entries)
    app_version = parse_chart_app_version(chart_yaml_text or "")
    images = []
    if name == "agentgateway":
        registry_default = vals.get("image.registry", "")
        tag_default = vals.get("image.tag", "") or app_version or ""
        for component, default_repo in (("controller", "controller"), ("proxy", "agentgateway")):
            reg = vals.get(f"{component}.image.registry", "") or registry_default
            repo = vals.get(f"{component}.image.repository", "") or default_repo
            tag = vals.get(f"{component}.image.tag", "") or tag_default
            ref = f"{reg.rstrip('/')}/{repo}:{tag}" if reg else f"{repo}:{tag}"
            field = f"{component}.image"
            part = _image_part_from_parts(
                f"subchart:agentgateway/{component}",
                f"chart dependency agentgateway",
                field,
                ref,
                [],
            )
            part["kind"] = "subchart_image"
            part["_chart"] = "agentgateway"
            images.append(part)
        return images
    if name == "toolhive-operator":
        image_keys = [p for p, v in vals.items() if p.split(".")[-1].lower().endswith("image") and v]
        for path in image_keys:
            value = vals[path]
            if "/" not in value or ":" not in value:
                continue
            part = _image_part_from_parts(
                f"subchart:toolhive-operator/{path}",
                "chart dependency toolhive-operator",
                path,
                value,
                [],
            )
            part["kind"] = "subchart_image"
            part["_chart"] = "toolhive-operator"
            images.append(part)
        return images
    # A new subchart: read every string key named image that looks like an image reference.
    for path, value in vals.items():
        if path.split(".")[-1].lower() == "image" and "/" in value and ":" in value:
            part = _image_part_from_parts(
                f"subchart:{name}/{path}",
                f"chart dependency {name}",
                path,
                value,
                [],
            )
            part["kind"] = "subchart_image"
            part["_chart"] = name
            images.append(part)
    return images


# --------------------------------------------------------------------------- sources

class RealSource:
    """Network and CLI access. Tests replace this with FixtureSource."""

    def __init__(self):
        self._cache = {}
        self._advisory_cache = {}

    def _run(self, args, retries=3):
        last = None
        for attempt in range(retries):
            p = subprocess.run(args, capture_output=True, text=True)
            if p.returncode == 0:
                return p.stdout
            last = (p.stderr or p.stdout).strip()
            if attempt + 1 < retries:
                time_sleep(2 * (attempt + 1))
        raise RuntimeError(f"{' '.join(args)}: {last}")

    def _get_json(self, url, data=None, headers=None, retries=3):
        last = None
        for attempt in range(retries):
            req = urllib.request.Request(url, data=data, headers=headers or {})
            req.add_header("User-Agent", "ambit-versions")
            try:
                with urllib.request.urlopen(req, timeout=60) as r:
                    return json.load(r)
            except Exception as e:  # noqa: BLE001 - retried, then reported
                last = e
                if attempt + 1 < retries:
                    time_sleep(2 * (attempt + 1))
        raise RuntimeError(f"GET {url}: {last}")

    def github_releases(self, repo, page=1):
        key = ("releases", repo, page)
        if key in self._cache:
            return self._cache[key]
        out = self._run(
            [
                "gh",
                "api",
                f"repos/{repo}/releases?per_page=100&page={page}",
                "--jq",
                "[.[] | {tag_name, published_at, prerelease, draft}]",
            ]
        )
        data = json.loads(out)
        self._cache[key] = data
        return data

    def go_releases(self):
        if ("go_releases",) in self._cache:
            return self._cache[("go_releases",)]
        data = self._get_json("https://go.dev/dl/?mode=json&include=all")
        out = []
        for e in data:
            version = e.get("version", "")
            out.append(
                {
                    "tag_name": version,
                    "published_at": None,
                    "prerelease": not bool(e.get("stable")),
                    "draft": False,
                }
            )
        self._cache[("go_releases",)] = out
        return out

    def github_advisories(self, repo):
        key = ("advisories", repo)
        if key in self._cache:
            return self._cache[key]
        out = self._run(
            [
                "gh",
                "api",
                "--paginate",
                "--slurp",
                f"repos/{repo}/security-advisories?per_page=100",
            ]
        )
        pages = json.loads(out)
        flat = []
        for page in pages:
            if isinstance(page, list):
                flat.extend(page)
        keep = (
            "ghsa_id",
            "cve_id",
            "severity",
            "summary",
            "state",
            "withdrawn_at",
            "published_at",
            "html_url",
            "identifiers",
            "vulnerabilities",
        )
        data = [{k: x.get(k) for k in keep} for x in flat if isinstance(x, dict)]
        self._cache[key] = data
        return data

    def github_release_by_tag(self, repo, tag):
        key = ("release_by_tag", repo, tag)
        if key in self._cache:
            return self._cache[key]
        quoted = urllib.parse.quote(tag, safe="")
        p = subprocess.run(
            [
                "gh",
                "api",
                f"repos/{repo}/releases/tags/{quoted}",
                "--jq",
                "{tag_name, published_at, prerelease, draft}",
            ],
            capture_output=True,
            text=True,
        )
        if p.returncode != 0:
            self._cache[key] = None
            return None
        data = json.loads(p.stdout)
        self._cache[key] = data
        return data

    def github_commit_date(self, repo, ref):
        key = ("commit_date", repo, ref)
        if key in self._cache:
            return self._cache[key]
        quoted = urllib.parse.quote(ref, safe="")
        out = self._run(
            [
                "gh",
                "api",
                f"repos/{repo}/commits/{quoted}",
                "--jq",
                ".commit.committer.date",
            ]
        )
        data = out.strip()
        self._cache[key] = data
        return data

    def github_global_advisory(self, ghsa):
        if ghsa in self._advisory_cache:
            return self._advisory_cache[ghsa]
        p = subprocess.run(
            ["gh", "api", f"advisories/{ghsa}", "--jq", "{ghsa_id, severity, published_at}"],
            capture_output=True,
            text=True,
        )
        data = json.loads(p.stdout) if p.returncode == 0 and p.stdout.strip() else None
        self._advisory_cache[ghsa] = data
        return data

    def release_date(self, repo, tag):
        if repo == "golang/go":
            return self.github_commit_date(repo, tag)
        rel = self.github_release_by_tag(repo, tag)
        return rel.get("published_at") if rel else None

    def osv_query(self, package, ecosystem, version):
        key = ("osv", package, ecosystem, version)
        if key in self._cache:
            return self._cache[key]
        body = json.dumps(
            {"package": {"name": package, "ecosystem": ecosystem}, "version": version}
        ).encode()
        data = self._get_json(
            "https://api.osv.dev/v1/query",
            data=body,
            headers={"Content-Type": "application/json"},
        )
        self._cache[key] = data
        return data

    def subchart(self, name, version, repository):
        key = ("subchart", name, version)
        if key in self._cache:
            return self._cache[key]
        tmp = tempfile.mkdtemp(prefix="ambit-versions-")
        try:
            ref = f"{repository.rstrip('/')}/{name}"
            self._run(["helm", "pull", ref, "--version", version, "-d", tmp])
            tarballs = [f for f in os.listdir(tmp) if f.endswith(".tgz")]
            if not tarballs:
                raise RuntimeError(f"helm pull {ref} --version {version} wrote no chart archive")
            path = os.path.join(tmp, tarballs[0])
            values, chart = "", ""
            with tarfile.open(path, "r:gz") as tf:
                for member in tf.getmembers():
                    base = member.name.split("/")[-1]
                    if not member.isfile():
                        continue
                    if base == "values.yaml" and member.name.count("/") == 1:
                        values = tf.extractfile(member).read().decode()
                    elif base == "Chart.yaml" and member.name.count("/") == 1:
                        chart = tf.extractfile(member).read().decode()
            data = {"values": values, "chart_yaml": chart}
            self._cache[key] = data
            return data
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    # Registry API for an image's build date.
    def _registry_get(self, registry, repo, path, accept, token=None):
        host = "registry-1.docker.io" if registry == "docker.io" else registry
        url = f"https://{host}/v2/{repo}/{path}"
        headers = {"Accept": accept, "User-Agent": "ambit-versions"}
        if token:
            headers["Authorization"] = "Bearer " + token
        req = urllib.request.Request(url, headers=headers)
        try:
            return urllib.request.urlopen(req, timeout=60)
        except urllib.error.HTTPError as e:
            if e.code != 401:
                raise
            www = e.headers.get("WWW-Authenticate", "")
            m = re.match(r"Bearer\s+(.*)", www)
            if not m:
                raise
            params = dict(re.findall(r'(\w+)="([^"]*)"', m.group(1)))
            params["scope"] = f"repository:{repo}:pull"
            realm = params.pop("realm")
            token_url = realm + "?" + urllib.parse.urlencode(params)
            tok_req = urllib.request.Request(token_url, headers={"User-Agent": "ambit-versions"})
            if registry == "docker.io" and "auth.docker.io" in realm:
                pass
            with urllib.request.urlopen(tok_req, timeout=60) as tr:
                tok_body = json.load(tr)
                tok = tok_body.get("token") or tok_body.get("access_token")
            headers["Authorization"] = "Bearer " + tok
            req = urllib.request.Request(url, headers=headers)
            return urllib.request.urlopen(req, timeout=60)

    def image_date(self, registry, repo, reference):
        try:
            accept = (
                "application/vnd.oci.image.manifest.v1+json,"
                "application/vnd.docker.distribution.manifest.v2+json,"
                "application/vnd.oci.image.index.v1+json,"
                "application/vnd.docker.distribution.manifest.list.v2+json"
            )
            r = self._registry_get(registry, repo, f"manifests/{reference}", accept)
            manifest = json.load(r)
            if "manifests" in manifest:
                chosen = None
                for m in manifest["manifests"]:
                    plat = m.get("platform", {})
                    if plat.get("architecture") == "amd64" and plat.get("os") == "linux":
                        chosen = m
                        break
                if chosen is None:
                    chosen = manifest["manifests"][0]
                r = self._registry_get(
                    registry,
                    repo,
                    f"manifests/{chosen['digest']}",
                    "application/vnd.oci.image.manifest.v1+json,"
                    "application/vnd.docker.distribution.manifest.v2+json",
                )
                manifest = json.load(r)
            cfg_digest = manifest.get("config", {}).get("digest")
            if not cfg_digest:
                return None
            cfg = json.load(self._registry_get(registry, repo, f"blobs/{cfg_digest}", "*/*"))
            labels = (cfg.get("config") or {}).get("Labels") or {}
            created = labels.get("org.opencontainers.image.created") or cfg.get("created")
            if not created or str(created).startswith("1970-"):
                return None
            return str(created)[:10]
        except Exception:  # noqa: BLE001 - image date is optional metadata
            return None


def time_sleep(seconds):
    import time as _time

    _time.sleep(seconds)


class FixtureSource:
    """Offline answers recorded in a JSON fixture file (hack/testdata/versions/answers.json).

    Keys:
      releases:<repo>                    list of {tag_name, published_at, prerelease, draft}
      advisory:<repo>                    list of GitHub advisory objects
      release_by_tag:<repo>:<tag>        release object or null
      global_advisory:<ghsa>             {ghsa_id, severity, published_at}
      osv:<ecosystem>:<package>:<version> OSV query response
      subchart:<name>:<version>          {values, chart_yaml}
      image:<registry>/<repo>:<ref>      YYYY-MM-DD or null
    """

    def __init__(self, answers):
        self.answers = answers
        self.calls = []

    _MISSING = object()

    def _get(self, key, default=_MISSING):
        self.calls.append(key)
        if key in self.answers:
            return self.answers[key]
        if default is not self._MISSING:
            return default
        raise KeyError(f"no recorded answer for {key}")

    def github_releases(self, repo, page=1):
        if page != 1:
            return []
        return self._get(f"releases:{repo}")

    def go_releases(self):
        return self._get("go_releases")

    def github_advisories(self, repo):
        return self._get(f"advisory:{repo}", [])

    def github_release_by_tag(self, repo, tag):
        return self._get(f"release_by_tag:{repo}:{tag}", None)

    def github_commit_date(self, repo, ref):
        return self._get(f"commit_date:{repo}:{ref}", None)

    def github_global_advisory(self, ghsa):
        return self._get(f"global_advisory:{ghsa}", None)

    def release_date(self, repo, tag):
        d = self._get(f"release_date:{repo}:{tag}", None)
        if d:
            return d
        if repo == "golang/go":
            return self.github_commit_date(repo, tag)
        rel = self.github_release_by_tag(repo, tag)
        return rel.get("published_at") if rel else None

    def osv_query(self, package, ecosystem, version):
        return self._get(f"osv:{ecosystem}:{package}:{version}", {})

    def subchart(self, name, version, repository):
        return self._get(f"subchart:{name}:{version}")

    def image_date(self, registry, repo, reference):
        return self._get(f"image:{registry}/{repo}:{reference}", None)


# --------------------------------------------------------------------------- discovery

def discover_parts(root, app_version):
    parts = []
    values_path = os.path.join(root, "charts/ambit/values.yaml")
    with open(values_path, encoding="utf-8") as f:
        parts.extend(parse_values_images(f.read(), app_version=app_version))

    chart_path = os.path.join(root, "charts/ambit/Chart.yaml")
    with open(chart_path, encoding="utf-8") as f:
        deps = parse_chart_dependencies(f.read())
    for dep in deps:
        name = dep.get("name")
        version = dep.get("version")
        if not name or version is None:
            continue
        p = {
            "id": f"chart:{name}",
            "name": f"{name} chart",
            "kind": "chart",
            "source": "charts/ambit/Chart.yaml",
            "field": f"dependencies.{name}.version",
            "pinned": version,
            "pinned_version": None,
            "pinned_digest": None,
            "line": None,
            "tag_note": None,
            "image_date": None,
            "upstream_repo": None,
            "newest_same_line": None,
            "newest_overall": None,
            "update_available": False,
            "advisories": [],
            "error": None,
            "_chart_dep": dep,
            "_upstream_override": CHART_UPSTREAM.get(name, {}),
        }
        parts.append(p)

    make_path = os.path.join(root, "Makefile")
    with open(make_path, encoding="utf-8") as f:
        mk = parse_makefile_versions(f.read())
    for key in MAKEFILE_VERSIONS:
        if key not in mk:
            continue
        p = {
            "id": f"makefile:{key}",
            "name": MAKEFILE_VERSIONS[key]["name"],
            "kind": "makefile_version",
            "source": "Makefile",
            "field": key,
            "pinned": mk[key],
            "pinned_version": None,
            "pinned_digest": None,
            "line": None,
            "tag_note": None,
            "image_date": None,
            "upstream_repo": None,
            "newest_same_line": None,
            "newest_overall": None,
            "update_available": False,
            "advisories": [],
            "error": None,
            "_upstream_override": {"repo": MAKEFILE_VERSIONS[key]["repo"]},
        }
        parts.append(p)

    gomod_path = os.path.join(root, "go.mod")
    with open(gomod_path, encoding="utf-8") as f:
        go_ver = parse_gomod_go(f.read())
    if go_ver:
        parts.append(
            {
                "id": "go:toolchain",
                "name": "Go toolchain",
                "kind": "go_version",
                "source": "go.mod",
                "field": "go",
                "pinned": go_ver,
                "pinned_version": None,
                "pinned_digest": None,
                "line": None,
                "tag_note": None,
                "image_date": None,
                "upstream_repo": None,
                "newest_same_line": None,
                "newest_overall": None,
                "update_available": False,
                "advisories": [],
                "error": None,
                "_upstream_override": {
                    "repo": "golang/go",
                    "release_source": "go",
                    "advisory_sources": ["osv"],
                    "osv": {"package": "stdlib", "ecosystem": "Go"},
                },
            }
        )

    docker_path = os.path.join(root, "Dockerfile")
    with open(docker_path, encoding="utf-8") as f:
        parts.extend(parse_dockerfile_images(f.read()))

    for p in parts:
        if p.get("kind") != "chart":
            continue
        # Chart dependency images are added once per dependency below.
        pass
    return parts


def attach_subchart_images(parts, source):
    out = []
    for p in parts:
        out.append(p)
        if p.get("kind") != "chart":
            continue
        dep = p.get("_chart_dep") or {}
        name = p["id"].split(":", 1)[1]
        version = p["pinned"]
        repository = dep.get("repository", "")
        if not repository:
            continue
        try:
            chart = source.subchart(name, version, repository)
            images = parse_subchart_images(
                name, chart.get("values", ""), chart.get("chart_yaml", "")
            )
            for im in images:
                im["_source_chart"] = name
                out.append(im)
        except Exception as e:  # noqa: BLE001
            out.append(
                {
                    "id": f"subchart:{name}",
                    "name": f"{name} subchart images",
                    "kind": "subchart_image",
                    "source": "charts/ambit/Chart.yaml",
                    "field": f"dependencies.{name} images",
                    "pinned": version,
                    "pinned_version": None,
                    "pinned_digest": None,
                    "line": None,
                    "tag_note": None,
                    "image_date": None,
                    "upstream_repo": None,
                    "newest_same_line": None,
                    "newest_overall": None,
                    "update_available": False,
                    "advisories": [],
                    "error": f"subchart images of {name}: {e}",
                }
            )
    return out


# --------------------------------------------------------------------------- assessment

def release_public(rel):
    if not rel:
        return None
    return {
        "version": rel["version"].normalized(),
        "tag": rel.get("tag_name") or rel.get("tag"),
        "published_at": rel.get("published_at"),
    }


def stable_release_list(releases):
    out = []
    for r in releases:
        if r.get("draft") or r.get("prerelease"):
            continue
        v = parse_version(r.get("tag_name", ""))
        if v is None or v.is_prerelease():
            continue
        out.append(
            {
                "tag_name": r.get("tag_name"),
                "version": v,
                "published_at": r.get("published_at"),
                "raw": r,
            }
        )
    return out


def resolve_release_date(source, repo, rel):
    if not rel:
        return None
    date = rel.get("published_at")
    if not date and rel.get("tag_name"):
        date = source.release_date(repo, rel["tag_name"])
    if not date:
        return None
    return str(date)


def select_newest(releases, pinned, line):
    rs = stable_release_list(releases)
    if not rs:
        return None, None
    overall = max(rs, key=lambda r: r["version"])
    matching = [r for r in rs if line_matches(r["version"], line)]
    same = max(matching, key=lambda r: r["version"]) if matching else None
    return same, overall


def matches_line_or_fallback(version, line):
    return line_matches(version, line)


def normalize_severity(text):
    s = (text or "").strip().lower()
    if s == "moderate":
        return "medium"
    if s == "important":
        return "high"
    if s in ("critical", "high", "medium", "low"):
        return s
    return "unknown"


def _version_sort_key(v):
    return v


def _choose_fixed_from_list(pinned, versions):
    """Return (affected, fixed_version or None)."""
    same_line = [p for p in versions if line_of(p) == line_of(pinned)]
    greater_same = [p for p in same_line if p > pinned]
    if greater_same:
        return True, min(greater_same)
    if same_line:
        # This line already has its fix at or before the pin.
        return False, None
    return False, None


def evaluate_github_vulnerability(pinned, vuln):
    patched = []
    for p in split_csv(vuln.get("patched_versions")):
        v = parse_fixed_version(p)
        if v is not None:
            patched.append(v)
    same_line = [p for p in patched if line_of(p) == line_of(pinned)]
    greater_same = [p for p in same_line if p > pinned]
    if greater_same:
        return True, min(greater_same)
    if same_line:
        return False, None
    range_text = vuln.get("vulnerable_version_range") or ""
    if not range_matches(pinned, range_text):
        return False, None
    higher = [p for p in patched if p > pinned]
    if higher:
        return True, min(higher)
    if patched:
        return False, None
    return True, None


def _package_belongs(pkg_name, repo):
    if not pkg_name:
        return True
    # Some GitHub advisories name the package with its version instead of its name.
    if parse_version(pkg_name) is not None:
        return True
    token = re.sub(r"[^a-z0-9]", "", repo.split("/")[-1].lower())
    name = re.sub(r"[^a-z0-9]", "", pkg_name.lower())
    if not token:
        return True
    return token in name or (len(token) >= 4 and name in token)


def github_advisory_candidates(advs, repo, pinned, source, cache):
    out = []
    for adv in advs:
        if not isinstance(adv, dict):
            continue
        state = adv.get("state")
        if state and state != "published":
            continue
        if adv.get("withdrawn_at"):
            continue
        published = adv.get("published_at")
        if not published:
            continue
        fixed = []
        affected = False
        for vuln in adv.get("vulnerabilities") or []:
            pkg_name = (vuln.get("package") or {}).get("name") or ""
            if not _package_belongs(pkg_name, repo):
                continue
            ok, fv = evaluate_github_vulnerability(pinned, vuln)
            if ok:
                affected = True
                if fv is not None:
                    fixed.append(fv)
        if not affected:
            continue
        fixed_version = None
        if fixed:
            same = [v for v in fixed if line_of(v) == line_of(pinned)]
            fixed_version = min(same) if same else min(fixed)
        aliases = []
        if adv.get("cve_id"):
            aliases.append(adv["cve_id"])
        for ident in adv.get("identifiers") or []:
            if isinstance(ident, dict) and ident.get("value"):
                if ident["value"] not in aliases and ident["value"] != adv.get("ghsa_id"):
                    aliases.append(ident["value"])
        url = adv.get("html_url")
        if not url and adv.get("ghsa_id"):
            url = f"https://github.com/advisories/{adv['ghsa_id']}"
        out.append(
            {
                "id": adv.get("ghsa_id") or adv.get("id"),
                "aliases": aliases,
                "source": "github",
                "summary": adv.get("summary") or "",
                "severity": normalize_severity(adv.get("severity")),
                "published_at": published,
                "fixed_version": fixed_version.normalized() if fixed_version else None,
                "_fixed_obj": fixed_version,
                "url": url,
            }
        )
    return out


def osv_advisory_candidates(data, package, pinned, source, cache):
    """Turn the OSV query answer (already filtered to the pinned version) into candidates."""
    out = []
    for v in (data or {}).get("vulns", []) or []:
        fixed = []
        for aff in v.get("affected") or []:
            pkg = aff.get("package") or {}
            if package and pkg.get("name") not in (None, package):
                continue
            for rng in aff.get("ranges") or []:
                active = False
                for ev in rng.get("events") or []:
                    if "introduced" in ev:
                        active = True
                    elif "fixed" in ev and active:
                        fv = parse_version(ev["fixed"])
                        if fv is not None:
                            fixed.append(fv)
                        active = False
                    elif "last_affected" in ev:
                        active = False
        higher = [f for f in fixed if f > pinned]
        fixed_version = None
        if higher:
            same = [f for f in higher if line_of(f) == line_of(pinned)]
            fixed_version = min(same) if same else min(higher)
        elif fixed:
            # Every fixed event is at or before the pin: this vulnerability no longer affects it.
            continue
        severity = normalize_severity(
            v.get("database_specific", {}).get("severity")
            or v.get("ecosystem_specific", {}).get("severity")
        )
        aliases = [a for a in (v.get("aliases") or []) if isinstance(a, str)]
        if severity == "unknown":
            ghsa = next((a for a in aliases if a.startswith("GHSA-")), None)
            if ghsa:
                if ghsa not in cache:
                    cache[ghsa] = source.github_global_advisory(ghsa)
                info = cache[ghsa]
                if info and info.get("severity"):
                    severity = normalize_severity(info.get("severity"))
        url = None
        for ref in v.get("references") or []:
            if ref.get("type") == "ADVISORY" and ref.get("url"):
                url = ref["url"]
                break
        if not url:
            url = v.get("database_specific", {}).get("url")
        out.append(
            {
                "id": v.get("id"),
                "aliases": aliases,
                "source": "osv",
                "summary": v.get("summary") or (v.get("details") or "").splitlines()[0],
                "severity": severity,
                "published_at": v.get("published"),
                "fixed_version": fixed_version.normalized() if fixed_version else None,
                "_fixed_obj": fixed_version,
                "url": url,
            }
        )
    return out

def candidate_tags(fixed_version):
    v = fixed_version.normalized()
    tags = []
    for t in (
        v,
        "v" + v,
        "go" + v,
        v + "-lts",
        "v" + v + "-lts",
        v + "-stable",
        "v" + v + "-stable",
    ):
        if t not in tags:
            tags.append(t)
    return tags


def find_fixed_release(repo, fixed_version, source, releases, line):
    if fixed_version is None:
        return None
    rs = stable_release_list(releases)
    exact = [r for r in rs if r["version"] == fixed_version]
    if exact:
        exact.sort(key=lambda r: (resolve_release_date(source, repo, r) or "9999"))
        rel = dict(exact[0])
        rel["published_at"] = resolve_release_date(source, repo, rel["raw"])
        return rel
    same_line = [
        r
        for r in rs
        if line_of(r["version"]) == line_of(fixed_version)
        and r["version"] >= fixed_version
    ]
    higher = same_line or [r for r in rs if r["version"] >= fixed_version]
    if higher:
        rel = dict(min(higher, key=lambda r: r["version"]))
        rel["published_at"] = resolve_release_date(source, repo, rel["raw"])
        if rel.get("published_at"):
            return rel
    # The release list may not contain older pages (ClickHouse). Ask GitHub by tag.
    for tag in candidate_tags(fixed_version):
        rel = source.github_release_by_tag(repo, tag)
        if rel:
            v = parse_version(rel.get("tag_name", ""))
            if v is not None and v == fixed_version:
                rel = dict(rel)
                rel["version"] = v
                rel["tag_name"] = rel.get("tag_name") or tag
                return rel
    return None


def _advisory_dates(advisory, source, repo, releases, pinned_line, report_date):
    fixed_obj = advisory.pop("_fixed_obj", None)
    published_at = advisory.get("published_at")
    waiting_since = str(published_at)[:10] if published_at else None
    fixed_release = None
    fixed_date = None
    if fixed_obj is not None:
        rel = find_fixed_release(repo, fixed_obj, source, releases, pinned_line)
        if rel and resolve_release_date(source, repo, rel):
            fixed_release = rel.get("tag_name") or rel.get("tag")
            fixed_date = resolve_release_date(source, repo, rel)[:10]
    advisory["fixed_release"] = fixed_release
    advisory["fixed_release_date"] = fixed_date
    advisory["day_zero"] = fixed_date
    if fixed_date:
        advisory["status"] = "fixed"
        advisory["waiting_since"] = None
        advisory["days_since_day_zero"] = max(
            0, (report_date - dt.date.fromisoformat(fixed_date)).days
        )
        advisory["days_waiting"] = None
    else:
        advisory["status"] = "waiting_on_upstream"
        advisory["waiting_since"] = waiting_since
        advisory["days_since_day_zero"] = None
        advisory["days_waiting"] = (
            max(0, (report_date - dt.date.fromisoformat(waiting_since)).days)
            if waiting_since
            else None
        )
    return advisory


def _dedupe_advisories(items):
    seen = set()
    out = []
    for a in items:
        ids = {a.get("id")} | set(a.get("aliases") or [])
        if seen & ids:
            continue
        seen |= ids
        out.append(a)
    return out


SEVERITY_ORDER = {"critical": 0, "high": 1, "medium": 2, "low": 3, "unknown": 4}


def assess_part(part, source, report_date, source_cache=None):
    source_cache = source_cache if source_cache is not None else {}
    part = dict(part)
    part.setdefault("error", None)
    if part.get("error"):
        return _public_part(part)
    pinned_tag = part.get("_resolved_tag") or part.get("pinned") or ""
    pinned_version = parse_version(pinned_tag, allow_variant=True)
    part["pinned_version"] = pinned_version.normalized() if pinned_version else None

    # Upstream configuration.
    if part.get("_upstream_override") is not None:
        cfg = dict(part["_upstream_override"])
    elif part.get("_canonical") in IMAGE_UPSTREAM:
        cfg = dict(IMAGE_UPSTREAM[part["_canonical"]])
    elif part.get("_chart") in CHART_UPSTREAM:
        cfg = dict(CHART_UPSTREAM[part["_chart"]])
    else:
        cfg = {}
    repo = cfg.get("repo")
    part["upstream_repo"] = repo

    # Image build date (required for a non-version tag; useful otherwise).
    if part.get("kind") in ("image", "base_image", "subchart_image"):
        digest = part.get("pinned_digest")
        tag = part.get("_resolved_tag") or part.get("pinned")
        reference = digest or tag
        if reference and part.get("_registry") and part.get("_registry_repo"):
            part["image_date"] = source.image_date(
                part["_registry"], part["_registry_repo"], reference
            )

    if pinned_version is None:
        part["tag_note"] = "not a version tag"
        part["line"] = None
        part.pop("_fixed_obj", None)
        return _public_part(part)

    line = cfg.get("line") or line_of(pinned_version)
    part["line"] = line

    if not repo:
        part["error"] = "no upstream project mapping for this part"
        return _public_part(part)

    try:
        release_source = cfg.get("release_source", "github")
        cache_key = ("releases", repo)
        if cache_key in source_cache:
            releases = source_cache[cache_key]
        else:
            releases = source.go_releases() if release_source == "go" else source.github_releases(repo)
            source_cache[cache_key] = releases
        # If the pinned line does not appear on the first page (an old line), try more pages.
        same, overall = select_newest(releases, pinned_version, line)
        page = 1
        while same is None and release_source == "github" and len(releases) >= 100 and page < 5:
            page += 1
            more = source.github_releases(repo, page=page)
            if not more:
                break
            releases = releases + more
            source_cache[cache_key] = releases
            same, overall = select_newest(releases, pinned_version, line)
        if same:
            rel = dict(same)
            rel["published_at"] = resolve_release_date(source, repo, same["raw"])
            same = rel
        if overall:
            rel = dict(overall)
            rel["published_at"] = resolve_release_date(source, repo, overall["raw"])
            overall = rel
        part["newest_same_line"] = release_public(same)
        part["newest_overall"] = release_public(overall)
        if same and same["version"] > pinned_version:
            part["update_available"] = True

        candidates = []
        if "github" in cfg.get("advisory_sources", ["github"]):
            advs = source.github_advisories(repo)
            candidates.extend(
                github_advisory_candidates(advs, repo, pinned_version, source, source_cache)
            )
        osv_cfg = cfg.get("osv")
        if osv_cfg:
            query_version = cfg.get("osv_version", pinned_version.normalized())
            data = source.osv_query(osv_cfg["package"], osv_cfg["ecosystem"], query_version)
            candidates.extend(
                osv_advisory_candidates(
                    data, osv_cfg["package"], pinned_version, source, source_cache
                )
            )
        candidates = _dedupe_advisories(candidates)
        final = []
        for adv in candidates:
            # Drop internal-only fields before publishing.
            for k in list(adv):
                if k.startswith("_") and k != "_fixed_obj":
                    adv.pop(k)
            adv = _advisory_dates(adv, source, repo, releases, line, report_date)
            final.append(adv)
        final.sort(
            key=lambda a: (
                SEVERITY_ORDER.get(a.get("severity"), 9),
                a.get("fixed_release_date") or "9999",
                a.get("id") or "",
            )
        )
        part["advisories"] = final
    except Exception as e:  # noqa: BLE001 - shown in the report and checked by main
        part["error"] = str(e)
    return _public_part(part)


def _public_part(part):
    out = {}
    for k, v in part.items():
        if k.startswith("_"):
            continue
        out[k] = v
    return out


# --------------------------------------------------------------------------- output

def _md_escape(text):
    return str(text).replace("|", "\\|").replace("\n", " ")


def _release_cell(rel):
    if not rel:
        return "-"
    date = str(rel.get("published_at") or "")[:10]
    if date:
        return f"`{rel['tag']}` ({rel['version']}, {date})"
    return f"`{rel['tag']}` ({rel['version']})"


def _advisory_cell(advisories):
    if not advisories:
        return "none"
    lines = []
    for a in advisories:
        severity = a.get("severity") or "unknown"
        if a.get("status") == "fixed":
            n = a.get("days_since_day_zero")
            unit = "day" if n == 1 else "days"
            lines.append(
                f"{a['id']} ({severity}): fixed in {a.get('fixed_version') or '?'} "
                f"(day 0 {a.get('fixed_release_date')}, {n} {unit} since day 0)"
            )
        else:
            waiting = a.get("waiting_since") or "unknown"
            lines.append(
                f"{a['id']} ({severity}): waiting on upstream since {waiting}"
            )
    return "<br>".join(_md_escape(x) for x in lines)


def render_markdown(report):
    lines = [
        "# Ambit upstream versions and security fixes",
        "",
        f"Updated {report['generated_at']} by `hack/versions.py` (daily workflow "
        "`.github/workflows/versions.yml`). The upstream fix rule and how to review an update "
        "are in `docs/maintainers/upstream-updates.md`.",
        "",
        "| Part | Pinned | Newest on line | Newest overall | Security fixes since pin |",
        "|---|---|---|---|---|",
    ]
    for p in report["parts"]:
        part_cell = f"{p['name']} (`{p['kind']}`)"
        if p.get("tag_note"):
            pinned = f"`{p.get('pinned') or ''}` — {p['tag_note']}"
            image_date = p.get("image_date")
            pinned += f"; image date {image_date}" if image_date else "; image date unknown"
        else:
            pinned = f"`{p.get('pinned') or ''}`"
            if p.get("pinned_version") and p["pinned_version"] != p.get("pinned"):
                pinned += f" ({p['pinned_version']})"
            if p.get("pinned_note"):
                pinned += f" — {p['pinned_note']}"
        if p.get("error"):
            fixes = f"error: {_md_escape(p['error'])}"
        else:
            fixes = _advisory_cell(p.get("advisories") or [])
        lines.append(
            "| "
            + " | ".join(
                [
                    _md_escape(part_cell),
                    _md_escape(pinned),
                    _md_escape(_release_cell(p.get("newest_same_line"))),
                    _md_escape(_release_cell(p.get("newest_overall"))),
                    fixes,
                ]
            )
            + " |"
        )
    lines.append("")
    lines.append(
        "This table states facts only. The maintainers review security fixes "
        "(`docs/maintainers/upstream-updates.md`)."
    )
    lines.append("")
    return "\n".join(lines)


def build_report(root, source, report_date, generated_at):
    values_path = os.path.join(root, "charts/ambit/values.yaml")
    chart_path = os.path.join(root, "charts/ambit/Chart.yaml")
    with open(chart_path, encoding="utf-8") as f:
        app_version = parse_chart_app_version(f.read())
    parts = discover_parts(root, app_version)
    parts = attach_subchart_images(parts, source)
    cache = {}
    assessed = [assess_part(p, source, report_date, cache) for p in parts]
    return {
        "schema": SCHEMA,
        "generated_at": generated_at,
        "report_date": report_date.isoformat(),
        "parts": assessed,
    }


def main(argv=None):
    here = os.path.dirname(os.path.abspath(__file__))
    default_root = os.path.dirname(here)
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--root", default=default_root, help="repository root (default: the repo)")
    ap.add_argument("--json", default=DEFAULT_JSON, help="JSON output file")
    ap.add_argument("--markdown", default=DEFAULT_MARKDOWN, help="Markdown output file")
    ap.add_argument("--date", default=None, help="report date YYYY-MM-DD (default: today UTC)")
    ap.add_argument("--fixtures", default=None, help="offline fixture answers JSON (tests)")
    args = ap.parse_args(argv)

    now = dt.datetime.now(dt.timezone.utc).replace(microsecond=0)
    report_date = (
        dt.date.fromisoformat(args.date) if args.date else now.date()
    )
    generated_at = now.isoformat().replace("+00:00", "Z")
    if args.fixtures:
        with open(args.fixtures, encoding="utf-8") as f:
            source = FixtureSource(json.load(f))
    else:
        source = RealSource()
    report = build_report(args.root, source, report_date, generated_at)
    with open(args.json, "w", encoding="utf-8") as f:
        json.dump(report, f, indent=2, sort_keys=False)
        f.write("\n")
    markdown = render_markdown(report)
    with open(args.markdown, "w", encoding="utf-8") as f:
        f.write(markdown)
    errors = [p for p in report["parts"] if p.get("error")]
    for p in errors:
        print(f"error: {p['id']}: {p['error']}", file=sys.stderr)
    print(f"{len(report['parts'])} parts, {sum(len(p['advisories']) for p in report['parts'])} advisories, "
          f"{len(errors)} errors -> {args.json}, {args.markdown}")
    return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
