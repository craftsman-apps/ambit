"""Shared helpers for the scan workflows and their gate tests.

Only the Python standard library is used: the GitHub runners already have python3 and the
scripts must run without installing packages (chart-images uses PyYAML separately).
"""

from __future__ import annotations

import datetime
import json
import re
import urllib.parse

SEVERITIES = ("CRITICAL", "HIGH", "MEDIUM", "LOW", "UNKNOWN")
IMAGE_REF_RE = re.compile(r"^[^@\s]+@sha256:[0-9a-f]{64}$")
DIGEST_RE = re.compile(r"^sha256:[0-9a-f]{64}$")
JUSTIFICATIONS = {
    "component_not_present",
    "vulnerable_code_not_present",
    "vulnerable_code_not_in_execute_path",
    "vulnerable_code_cannot_be_controlled_by_adversary",
    "inline_mitigations_already_exist",
}
ISSUE_URL_RE = re.compile(r"^https://github\.com/craftsman-apps/ambit/issues/[0-9]+$")
TRACKING_ISSUE_RE = re.compile(r"https://github\.com/craftsman-apps/ambit/issues/[0-9]+(?![0-9])")
RELEASE_ARCHES = ("amd64", "arm64")


def load_json(path):
    with open(path, encoding="utf-8") as f:
        return json.load(f)


# ---------------------------------------------------------------------------
# Package URLs (PURLs). Trivy matches OpenVEX statements by PURL; the gate
# uses the same matching rules, and requires an OCI product with the exact
# digest and repository URL (and any arch qualifier must match as well).


def parse_purl(value):
    if not isinstance(value, str) or not value.startswith("pkg:"):
        return None
    rest = value[4:].split("#", 1)[0]
    qualifiers = {}
    if "?" in rest:
        rest, query = rest.split("?", 1)
        for item in query.split("&"):
            if not item:
                continue
            if "=" in item:
                key, val = item.split("=", 1)
            else:
                key, val = item, ""
            qualifiers[urllib.parse.unquote(key).lower()] = urllib.parse.unquote(val)
    version = None
    if "@" in rest:
        rest, version = rest.rsplit("@", 1)
        version = urllib.parse.unquote(version)
    if "/" not in rest:
        return None
    ptype, rest = rest.split("/", 1)
    if "/" in rest:
        namespace, name = rest.rsplit("/", 1)
    else:
        namespace, name = "", rest
    return {
        "type": ptype.lower(),
        "namespace": urllib.parse.unquote(namespace).lower(),
        "name": urllib.parse.unquote(name).lower(),
        "version": version,
        "qualifiers": qualifiers,
    }


def purl_constraint_matches(constraint, target):
    """True when target satisfies the constraint PURL."""
    if constraint is None or target is None:
        return False
    if constraint["type"] != target["type"]:
        return False
    if constraint["namespace"] != target["namespace"]:
        return False
    if constraint["name"] != target["name"]:
        return False
    if constraint["version"] and constraint["version"] != target["version"]:
        return False
    for key, value in constraint["qualifiers"].items():
        if target["qualifiers"].get(key) != value:
            return False
    return True


def image_purl_from_reference(ref, arch=""):
    """The root product PURL for a repository@sha256:<digest> image reference and architecture."""
    if "@" not in ref:
        return None
    repo, digest = ref.rsplit("@", 1)
    if not DIGEST_RE.fullmatch(digest) or not IMAGE_REF_RE.fullmatch(ref):
        return None
    repo = repo.lower()
    first, _, remainder = repo.partition("/")
    if "/" in repo and ("." in first or ":" in first or first == "localhost"):
        registry = first
        path = remainder
    else:
        registry = "index.docker.io"
        path = repo
        if "/" not in path:
            path = "library/" + path
    name = path.rsplit("/", 1)[-1]
    repo_url = f"{registry}/{path}"
    purl = f"pkg:oci/{name}@{digest}?repository_url={urllib.parse.quote(repo_url, safe='')}"
    arch = (arch or "").lower()
    if arch:
        purl += f"&arch={urllib.parse.quote(arch)}"
    return parse_purl(purl)


def canonical_repository(repository):
    """Canonical VEX repository_url form for a repository written as images.txt writes it or with its registry."""
    repo = str(repository or "").strip().lower()
    if not repo:
        return ""
    purl = image_purl_from_reference(f"{repo}@sha256:{'0' * 64}")
    if purl is not None:
        return purl["qualifiers"].get("repository_url", repo)
    return repo


def image_purl_from_trivy(doc):
    """The root product PURL Trivy uses for an image report (pkg/purl parseOCI)."""
    metadata = doc.get("Metadata") or {}
    digests = metadata.get("RepoDigests") or []
    ref = digests[0] if digests else doc.get("ArtifactName", "")
    arch = ((metadata.get("ImageConfig") or {}).get("architecture") or "").lower()
    return image_purl_from_reference(ref, arch)


def load_scan_targets(path):
    """Read targets.txt: one image<TAB>platform<TAB>child manifest digest per line."""
    targets = []
    with open(path, encoding="utf-8") as f:
        for number, raw in enumerate(f, 1):
            line = raw.rstrip("\n")
            if not line.strip():
                continue
            parts = line.split("\t")
            if len(parts) != 3:
                raise ValueError(f"{path}:{number}: expected image<TAB>platform<TAB>child digest")
            image, platform, child_digest = parts
            parsed = parse_image_repo_digest(image)
            if parsed is None:
                raise ValueError(f"{path}:{number}: invalid image reference {image!r}")
            if platform not in ("linux/amd64", "linux/arm64"):
                raise ValueError(f"{path}:{number}: unsupported platform {platform!r}")
            if not DIGEST_RE.fullmatch(child_digest):
                raise ValueError(f"{path}:{number}: invalid child manifest digest {child_digest!r}")
            repo = image.rsplit("@", 1)[0]
            targets.append(
                {
                    "image": image,
                    "repository": parsed[0],
                    "digest": parsed[1],
                    "platform": platform,
                    "arch": platform.split("/", 1)[1],
                    "child_digest": child_digest,
                    "child_ref": f"{repo}@{child_digest}",
                }
            )
    return targets


def target_for_report(targets, report_ref, platform):
    for target in targets or []:
        if target["child_ref"] == report_ref and target["platform"] == platform:
            return target
    return None


def release_product_for_target(target):
    """The exact product (repository, digest, arch) a release exception names."""
    return {
        "repository": target["repository"],
        "digest": target["digest"],
        "arch": target["arch"],
    }


def normalize_image_ref(ref):
    """Return repo@sha256:<64 hex>, keeping the repository name as written."""
    if not isinstance(ref, str):
        return None
    ref = ref.strip()
    if "@" in ref:
        repo, digest = ref.rsplit("@", 1)
        if not DIGEST_RE.fullmatch(digest):
            return None
    else:
        repo, _, tag = ref.rpartition(":")
        if not repo or "/" in tag:
            return None
        digest = ""
    last = repo.rsplit("/", 1)[-1]
    if ":" in last:
        repo = repo[: repo.rfind(":")]
    return f"{repo}@{digest}" if digest else None


# ---------------------------------------------------------------------------
# OpenVEX


def load_vex(path):
    doc = load_json(path)
    stmts = doc.get("statements")
    if not isinstance(stmts, list):
        raise ValueError(f"{path}: no statements array")
    return doc


def vuln_matches(vex_vuln, vuln_id):
    if not isinstance(vex_vuln, dict):
        return False
    names = [vex_vuln.get("name"), vex_vuln.get("@id")]
    names.extend(vex_vuln.get("aliases") or [])
    return vuln_id in [n for n in names if isinstance(n, str)]


def valid_statement_product(constraint):
    """An accepted statement product is an OCI package with an exact digest and repository URL."""
    if constraint is None:
        return False
    if constraint["type"] != "oci":
        return False
    if not DIGEST_RE.fullmatch(constraint.get("version") or ""):
        return False
    repo = constraint["qualifiers"].get("repository_url")
    if not isinstance(repo, str) or not repo.strip():
        return False
    return True


def statement_matches(stmt, vuln_id, image_purl, pkg_purl):
    if not isinstance(stmt, dict):
        return False
    if not vuln_matches(stmt.get("vulnerability") or {}, vuln_id):
        return False
    for product in stmt.get("products") or []:
        if not isinstance(product, dict):
            continue
        constraint = parse_purl(product.get("@id"))
        if not valid_statement_product(constraint):
            continue
        if not purl_constraint_matches(constraint, image_purl):
            continue
        subs = [parse_purl(s.get("@id")) for s in product.get("subcomponents") or []]
        if subs:
            if pkg_purl is not None and any(s and purl_constraint_matches(s, pkg_purl) for s in subs):
                return True
            continue
        return True
    return False


def parse_vex_timestamp(value):
    """Parse an RFC 3339 OpenVEX timestamp; return an aware UTC datetime or None."""
    if not isinstance(value, str) or not value.strip():
        return None
    text = value.strip()
    if text.endswith(("Z", "z")):
        text = text[:-1] + "+00:00"
    try:
        parsed = datetime.datetime.fromisoformat(text)
    except ValueError:
        return None
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=datetime.timezone.utc)
    return parsed.astimezone(datetime.timezone.utc)


def _statement_signature(stmt):
    return (
        stmt.get("status"),
        stmt.get("justification"),
        stmt.get("impact_statement"),
        stmt.get("action_statement"),
    )


def match_vex_statements(statements, vuln_id, image_purl, pkg_purl, document_timestamp=None):
    """Return the newest matching statement for this vulnerability and product.

    OpenVEX statements are ordered by their timestamp; a statement without one uses the
    document timestamp. Two matches with the same effective timestamp that disagree are a
    conflict and raise ValueError.
    """
    matched = []
    for stmt in statements:
        if not statement_matches(stmt, vuln_id, image_purl, pkg_purl):
            continue
        raw_timestamp = stmt.get("timestamp") if isinstance(stmt, dict) and stmt.get("timestamp") else document_timestamp
        timestamp = parse_vex_timestamp(raw_timestamp)
        if raw_timestamp is not None and timestamp is None:
            raise ValueError(f"invalid VEX timestamp {raw_timestamp!r}")
        matched.append((timestamp, stmt))
    if not matched:
        return None
    newest = max((ts for ts, _stmt in matched if ts is not None), default=None)
    if newest is None:
        top = [stmt for _ts, stmt in matched]
    else:
        top = [stmt for ts, stmt in matched if ts == newest]
    signatures = {_statement_signature(stmt) for stmt in top}
    if len(signatures) > 1:
        raise ValueError("conflicting VEX statements for the same vulnerability and product share the same timestamp")
    return top[0]


def names_tracking_issue(stmt):
    action = stmt.get("action_statement")
    return isinstance(action, str) and bool(TRACKING_ISSUE_RE.search(action))


def parse_image_repo_digest(ref):
    """Split one repository@sha256:<digest> reference into (lowercase repository, digest)."""
    if not isinstance(ref, str) or not IMAGE_REF_RE.fullmatch(ref):
        return None
    repo, digest = ref.rsplit("@", 1)
    return repo.lower(), digest


def validate_release_exceptions(entries):
    """Return problems with security/release-exceptions.json; an empty list is valid."""
    problems = []
    if not isinstance(entries, list):
        return ["release exceptions must be a JSON array"]
    for index, entry in enumerate(entries):
        where = f"release exception[{index}]"
        if not isinstance(entry, dict):
            problems.append(f"{where}: not an object")
            continue
        vuln = entry.get("vulnerability")
        if not isinstance(vuln, str) or not vuln.strip():
            problems.append(f"{where}: vulnerability is required")
        product = entry.get("product")
        if not isinstance(product, dict):
            problems.append(f"{where}: product must be an object with repository, digest and arch")
        else:
            repo = product.get("repository")
            if not isinstance(repo, str) or not repo.strip() or any(c.isspace() for c in repo) or "@" in repo:
                problems.append(f"{where}: product.repository must be a repository name")
            digest = product.get("digest")
            if not isinstance(digest, str) or not DIGEST_RE.fullmatch(digest):
                problems.append(f"{where}: product.digest must be sha256:<64 hex>")
            arch = product.get("arch")
            if arch not in RELEASE_ARCHES:
                problems.append(f"{where}: product.arch must be amd64 or arm64")
        issue = entry.get("issue")
        if not isinstance(issue, str) or not ISSUE_URL_RE.fullmatch(issue):
            problems.append(f"{where}: issue must be a https://github.com/craftsman-apps/ambit/issues/<n> URL")
        reason = entry.get("reason")
        if not isinstance(reason, str) or not reason.strip():
            problems.append(f"{where}: reason is required")
        elif "\n" in reason or "\r" in reason:
            problems.append(f"{where}: reason must be one line")
        dates = {}
        for key in ("approved", "review_by"):
            value = entry.get(key)
            if not isinstance(value, str):
                problems.append(f"{where}: {key} must be a date (YYYY-MM-DD)")
                continue
            try:
                dates[key] = datetime.date.fromisoformat(value)
            except ValueError:
                problems.append(f"{where}: {key} must be a date (YYYY-MM-DD)")
        if len(dates) == 2 and dates["review_by"] < dates["approved"]:
            problems.append(f"{where}: review_by must not be before approved")
    return problems


def load_release_exceptions(path):
    try:
        entries = load_json(path)
    except Exception as err:  # noqa: BLE001
        raise ValueError(f"cannot read {path}: {err}") from err
    problems = validate_release_exceptions(entries)
    if problems:
        raise ValueError(f"{path}: {'; '.join(problems)}")
    return entries


def release_exception_matches(entry, vuln_id, product, today=None):
    """True when entry names this vulnerability and exact product and is still in date."""
    if not isinstance(entry, dict) or not isinstance(product, dict):
        return False
    if entry.get("vulnerability") != vuln_id:
        return False
    entry_product = entry.get("product") or {}
    if not isinstance(entry_product, dict):
        return False
    if canonical_repository(entry_product.get("repository")) != canonical_repository((product or {}).get("repository")):
        return False
    if entry_product.get("digest") != product.get("digest"):
        return False
    if entry_product.get("arch") != product.get("arch"):
        return False
    review_by = entry.get("review_by")
    try:
        review_date = datetime.date.fromisoformat(review_by)
    except (TypeError, ValueError):
        return False
    today = today or datetime.datetime.now(datetime.timezone.utc).date()
    return review_date >= today



def release_exception_for_statement(entries, stmt, product):
    """The release exception entry whose vulnerability and product match this affected statement, if any."""
    if not isinstance(stmt, dict):
        return None
    vuln_obj = stmt.get("vulnerability") or {}
    for entry in entries or []:
        if not isinstance(entry, dict):
            continue
        entry_vuln = entry.get("vulnerability")
        entry_product = entry.get("product") if isinstance(entry.get("product"), dict) else {}
        if not isinstance(entry_vuln, str) or not vuln_matches(vuln_obj, entry_vuln):
            continue
        if (
            canonical_repository(entry_product.get("repository")) == canonical_repository((product or {}).get("repository"))
            and entry_product.get("digest") == (product or {}).get("digest")
            and entry_product.get("arch") == (product or {}).get("arch")
        ):
            return entry
    return None

def classify_vex_statement(stmt, release, release_exceptions=None, product=None, today=None):
    """Return ('pass'|'warn'|'error', message) for a finding's matching statement."""
    if stmt is None:
        return "error", "no statement"
    status = stmt.get("status")
    if status == "not_affected":
        justification = stmt.get("justification")
        impact = stmt.get("impact_statement")
        if justification not in JUSTIFICATIONS:
            return "error", (
                f"not_affected statement needs an allowed OpenVEX justification (got {justification!r})"
            )
        if not isinstance(impact, str) or not impact.strip():
            return "error", "not_affected statement needs a non-empty impact_statement"
        return "pass", "not_affected"
    if status == "fixed":
        return "pass", "fixed"
    if status == "under_investigation":
        if release:
            return "error", "statement is under_investigation in a release"
        return "warn", "statement is under_investigation (a release fails on this)"
    if status == "affected":
        if release:
            vuln_obj = stmt.get("vulnerability") or {}
            for entry in release_exceptions or []:
                if not isinstance(entry, dict):
                    continue
                entry_vuln = entry.get("vulnerability")
                entry_product = entry.get("product") if isinstance(entry.get("product"), dict) else {}
                if not vuln_matches(vuln_obj, entry_vuln):
                    continue
                if (
                    canonical_repository(entry_product.get("repository")) != canonical_repository((product or {}).get("repository"))
                    or entry_product.get("digest") != (product or {}).get("digest")
                    or entry_product.get("arch") != (product or {}).get("arch")
                ):
                    continue
                if release_exception_matches(entry, entry_vuln, product, today=today):
                    return "pass", "affected covered by an approved release exception"
                return "error", (
                    f"statement is affected and its release exception expired on {entry.get('review_by')}"
                )
            return "error", "statement is affected in a release without a matching approved release exception"
        if names_tracking_issue(stmt):
            return "warn", "statement is affected and tracks an issue (a release fails on this)"
        return "error", "affected statement does not name its tracking issue in action_statement"
    return "error", f"unknown VEX status {status!r}"


def _finding_from_vuln(vuln, result):
    return {
        "vulnerability": vuln.get("VulnerabilityID") or vuln.get("VulnerabilityId") or "",
        "severity": (vuln.get("Severity") or "UNKNOWN").upper(),
        "package": vuln.get("PkgName") or "",
        "installed": vuln.get("InstalledVersion") or "",
        "fixed": vuln.get("FixedVersion") or "",
        "purl": ((vuln.get("PkgIdentifier") or {}).get("PURL") or ""),
        "target": result.get("Target") or "",
        "title": vuln.get("Title") or "",
    }


def validate_trivy_report(doc):
    """Problems that make a Trivy report unusable; an empty list means valid, including zero findings."""
    problems = []
    if not isinstance(doc, dict):
        return ["not a JSON object"]
    if doc.get("SchemaVersion") != 2:
        problems.append("SchemaVersion must be 2")
    artifact = doc.get("ArtifactName")
    if not isinstance(artifact, str) or not IMAGE_REF_RE.fullmatch(artifact):
        problems.append("ArtifactName must be repository@sha256:<64 hex>")
    metadata = doc.get("Metadata")
    if not isinstance(metadata, dict):
        return problems + ["Metadata must be an object"]
    digests = metadata.get("RepoDigests")
    if not isinstance(digests, list) or not digests or not all(
        isinstance(d, str) and IMAGE_REF_RE.fullmatch(d) for d in digests
    ):
        problems.append("Metadata.RepoDigests must list image references with sha256 digests")
    config = metadata.get("ImageConfig")
    if not isinstance(config, dict):
        problems.append("Metadata.ImageConfig must be an object")
    else:
        for key in ("architecture", "os"):
            if not isinstance(config.get(key), str) or not config[key]:
                problems.append(f"Metadata.ImageConfig.{key} is missing")
    results = doc.get("Results")
    if results is None:
        results = []
    if not isinstance(results, list):
        problems.append("Results must be a list")
        return problems
    for index, result in enumerate(results):
        if not isinstance(result, dict):
            problems.append(f"Results[{index}] is not an object")
            continue
        for key in ("Vulnerabilities", "ExperimentalModifiedFindings"):
            if key in result and not isinstance(result[key], list):
                problems.append(f"Results[{index}].{key} must be a list")
    return problems


def validate_grype_report(doc):
    problems = []
    if not isinstance(doc, dict):
        return ["not a JSON object"]
    descriptor = doc.get("descriptor")
    if not isinstance(descriptor, dict) or descriptor.get("name") != "grype":
        problems.append("descriptor.name must be grype")
    elif not isinstance(descriptor.get("version"), str) or not descriptor["version"]:
        problems.append("descriptor.version is missing")
    source = doc.get("source")
    target = source.get("target") if isinstance(source, dict) else None
    if not isinstance(source, dict) or source.get("type") != "image" or not isinstance(target, dict):
        problems.append("source must be an image report with a target object")
    else:
        refs = target.get("repoDigests")
        user = target.get("userInput")
        ok_ref = isinstance(user, str) and IMAGE_REF_RE.fullmatch(user)
        ok_ref = ok_ref or (
            isinstance(refs, list) and bool(refs) and all(isinstance(r, str) and IMAGE_REF_RE.fullmatch(r) for r in refs)
        )
        if not ok_ref:
            problems.append("source.target has no image reference with a sha256 digest")
        for key in ("architecture", "os"):
            if not isinstance(target.get(key), str) or not target[key]:
                problems.append(f"source.target.{key} is missing")
    if not isinstance(doc.get("matches"), list):
        problems.append("matches must be a list")
    return problems


def trivy_report(doc):
    """Split a Trivy JSON report (with --vex and --show-suppressed) into findings.

    remaining: findings not filtered by VEX (Vulnerabilities).
    explained: findings filtered by VEX (ExperimentalModifiedFindings) with their status.
    """
    remaining = []
    explained = []
    for result in doc.get("Results") or []:
        for vuln in result.get("Vulnerabilities") or []:
            item = _finding_from_vuln(vuln, result)
            remaining.append(item)
        for modified in result.get("ExperimentalModifiedFindings") or []:
            finding = modified.get("Finding") or {}
            item = _finding_from_vuln(finding, result)
            item["status"] = modified.get("Status") or ""
            item["justification"] = modified.get("Statement") or ""
            explained.append(item)
    return remaining, explained


def count_severities(findings):
    counts = {s.lower(): 0 for s in SEVERITIES}
    for finding in findings:
        sev = (finding.get("severity") or "UNKNOWN").upper()
        key = sev.lower() if sev in SEVERITIES else "unknown"
        counts[key] += 1
    return counts


# ---------------------------------------------------------------------------
# govulncheck JSON stream


MAIN_MODULE = "github.com/craftsman-apps/ambit"


def load_json_stream(path):
    with open(path, encoding="utf-8") as f:
        text = f.read()
    decoder = json.JSONDecoder()
    objects = []
    index = 0
    while True:
        while index < len(text) and text[index].isspace():
            index += 1
        if index >= len(text):
            break
        obj, index = decoder.raw_decode(text, index)
        objects.append(obj)
    return objects


def validate_govulncheck_stream(objects):
    problems = []
    configs = [o["config"] for o in objects if isinstance(o, dict) and isinstance(o.get("config"), dict)]
    if not configs:
        return ["no config message"]
    config = configs[0]
    if not isinstance(config.get("protocol_version"), str) or not config["protocol_version"]:
        problems.append("config.protocol_version is missing")
    if config.get("scanner_name") != "govulncheck":
        problems.append("config.scanner_name must be govulncheck")
    if not isinstance(config.get("scanner_version"), str) or not config["scanner_version"]:
        problems.append("config.scanner_version is missing")
    for key in ("scan_level", "scan_mode"):
        if not isinstance(config.get(key), str) or not config[key]:
            problems.append(f"config.{key} is missing")
    sboms = [o for o in objects if isinstance(o, dict) and isinstance(o.get("SBOM"), dict)]
    if not sboms:
        problems.append("no SBOM message")
    else:
        sbom = sboms[0]["SBOM"]
        if not isinstance(sbom.get("modules"), list) or not sbom["modules"]:
            problems.append("SBOM.modules is missing")
        if not isinstance(sbom.get("roots"), list) or not sbom["roots"]:
            problems.append("SBOM.roots is missing")
    return problems


def govulncheck_report(path, main_module=MAIN_MODULE):
    """Parse and classify a govulncheck -format json stream. Raises ValueError when invalid."""
    try:
        objects = load_json_stream(path)
    except Exception as err:  # noqa: BLE001
        raise ValueError(f"cannot parse JSON stream: {err}") from err
    problems = validate_govulncheck_stream(objects)
    if problems:
        raise ValueError("; ".join(problems))
    findings = [obj["finding"] for obj in objects if isinstance(obj, dict) and "finding" in obj]
    reachable = []
    all_ids = set()
    package_level = set()
    for finding in findings:
        if not isinstance(finding, dict):
            continue
        frames = finding.get("trace") or []
        first = frames[0] if frames else {}
        has_symbol = isinstance(first, dict) and bool(first.get("function"))
        reaches_main = any(
            isinstance(frame, dict) and frame.get("module") == main_module and bool(frame.get("function"))
            for frame in frames
        )
        osv = finding.get("osv") or ""
        all_ids.add(osv)
        if has_symbol and reaches_main:
            reachable.append(finding)
        elif isinstance(first, dict) and (first.get("package") or first.get("function")):
            package_level.add(osv)
    reachable_ids = {f.get("osv") for f in reachable}
    # Strongest evidence wins for an advisory: reachable, then package, then module.
    package_only = package_level - reachable_ids
    module_only = all_ids - reachable_ids - package_level
    return {
        "findings": len(findings),
        "reachable": reachable,
        "reachableCount": len(reachable),
        "moduleOnly": sorted(module_only),
        "packageOnly": sorted(package_only),
    }


# ---------------------------------------------------------------------------
# Kubescape exceptions (postureExceptionPolicy format)

RBAC_CONTROL_IDS = {"C-0007", "C-0015", "C-0037", "C-0053"}
CREDENTIALS_CONTROL_ID = "C-0012"
_REGEX_META = re.compile(r"[.*+?^${}()|[\]\\]")
_VALID_CONTROL_STATUSES = {"passed", "failed", "skipped", "excluded"}


def _regex_fullmatch(pattern, value):
    try:
        return re.fullmatch(str(pattern), str(value)) is not None
    except re.error:
        return False


def _literal(value):
    return (
        isinstance(value, str)
        and bool(value.strip())
        and not _REGEX_META.search(value)
        and "\n" not in value
        and "\r" not in value
    )


def validate_kubescape_exceptions(entries):
    """Return a list of problems; an empty list means the file is valid."""
    problems = []
    if not isinstance(entries, list):
        return ["exceptions must be a JSON array"]
    if not entries:
        problems.append("exceptions array is empty")
    for index, entry in enumerate(entries):
        where = f"exception[{index}]"
        if not isinstance(entry, dict):
            problems.append(f"{where}: not an object")
            continue
        name = entry.get("name") or where
        if entry.get("policyType") != "postureExceptionPolicy":
            problems.append(f"{name}: policyType must be postureExceptionPolicy")
        actions = entry.get("actions")
        if not isinstance(actions, list) or "disable" not in actions:
            problems.append(f"{name}: actions must include disable")
        policies = entry.get("posturePolicies")
        control_ids = set()
        if not isinstance(policies, list) or not policies:
            problems.append(f"{name}: posturePolicies must be a non-empty list")
        else:
            for policy in policies:
                if not isinstance(policy, dict):
                    problems.append(f"{name}: every posturePolicy must be an object")
                    continue
                control_id = policy.get("controlID")
                control_name = policy.get("controlName")
                if isinstance(control_id, str) and control_id:
                    if not re.fullmatch(r"[cC]-[0-9]+", control_id):
                        problems.append(f"{name}: controlID must be one specific control such as C-0012")
                    else:
                        control_ids.add(control_id.upper())
                elif isinstance(control_name, str) and control_name:
                    if re.search(r"[.*+?^${}()|[\]\\]", control_name):
                        problems.append(f"{name}: controlName must be one specific control")
                else:
                    problems.append(f"{name}: every posturePolicy needs controlID or controlName")
        is_rbac = bool(control_ids & RBAC_CONTROL_IDS)
        is_credentials = CREDENTIALS_CONTROL_ID in control_ids
        resources = entry.get("resources")
        if not isinstance(resources, list) or not resources:
            problems.append(f"{name}: resources must be a non-empty list")
        else:
            for r in resources:
                attrs = r.get("attributes") if isinstance(r, dict) else None
                if not isinstance(attrs, dict) or not attrs:
                    problems.append(f"{name}: every resource needs an attributes object")
                    continue
                for key in ("kind", "name"):
                    if not _literal(attrs.get(key)):
                        problems.append(f"{name}: every resource needs a literal {key}")
                if "namespace" not in attrs or not isinstance(attrs.get("namespace"), str):
                    problems.append(f"{name}: every resource needs a namespace selector (use \"\" for rendered objects)")
                elif attrs.get("namespace") and not _literal(attrs.get("namespace")):
                    problems.append(f"{name}: namespace must be a literal value")
                has_binding = "binding" in attrs
                has_role = "role" in attrs
                if is_rbac or has_binding or has_role:
                    if not _literal(attrs.get("binding")):
                        problems.append(f"{name}: exceptions covering a binding need a literal binding name")
                    if not _literal(attrs.get("role")):
                        problems.append(f"{name}: exceptions covering a binding need a literal role name")
                if is_credentials:
                    paths = attrs.get("paths")
                    if not isinstance(paths, list) or not paths:
                        problems.append(f"{name}: C-0012 exceptions need the flagged paths list")
                    else:
                        for path in paths:
                            if not isinstance(path, str) or not re.fullmatch(r"(?:env|data)\[[^\]]+\]", path):
                                problems.append(f"{name}: flagged path must look like env[NAME] or data[KEY] (got {path!r})")
        reason = entry.get("reason")
        if not isinstance(reason, str) or not reason.strip():
            problems.append(f"{name}: reason is required")
        elif "\n" in reason or "\r" in reason:
            problems.append(f"{name}: reason must be one line")
    return problems


def _resource_matches(designator, resource):
    attributes = designator.get("attributes") or {}
    if not isinstance(attributes, dict) or not attributes:
        return False
    known = {"kind", "name", "namespace", "binding", "role", "paths"}
    for key in ("kind", "name", "namespace", "binding", "role"):
        if key in attributes:
            if str(attributes[key]) != str(resource.get(key, "")):
                return False
    if resource.get("binding") or resource.get("role"):
        if "binding" not in attributes or "role" not in attributes:
            return False
    for key, value in attributes.items():
        if key in known:
            continue
        actual = (resource.get("labels") or {}).get(key, "")
        if str(value) != str(actual):
            return False
    failure_paths = resource.get("paths") or []
    if "paths" in attributes:
        listed = attributes.get("paths")
        if not isinstance(listed, list) or not failure_paths or not set(failure_paths) <= set(listed):
            return False
    elif failure_paths:
        return False
    return True


def _policy_matches_framework(policy, failure, framework):
    control_id = policy.get("controlID")
    control_name = policy.get("controlName")
    framework_name = policy.get("frameworkName")
    if control_id and str(control_id) != str(failure.get("controlID", "")):
        return False
    if control_name and str(control_name) != str(failure.get("controlName", "")):
        return False
    if framework_name and str(framework_name) != str(framework):
        return False
    return True


def kubescape_exception_matches(exception, failure, framework):
    resources = exception.get("resources") or []
    resource = {
        "kind": failure.get("kind", ""),
        "name": failure.get("name", ""),
        "namespace": failure.get("namespace", ""),
        "labels": failure.get("labels") or {},
        "binding": failure.get("binding", ""),
        "role": failure.get("role", ""),
        "paths": failure.get("paths") or [],
    }
    if not any(isinstance(r, dict) and _resource_matches(r, resource) for r in resources):
        return False
    policies = exception.get("posturePolicies") or []
    return any(isinstance(p, dict) and _policy_matches_framework(p, failure, framework) for p in policies)


def kubescape_framework_coverage(exceptions, failure):
    """Return (missing_frameworks, matched_exceptions) per framework of the failure."""
    frameworks = failure.get("frameworks") or []
    if not frameworks:
        return ["(no framework)"], []
    missing = []
    matched = []
    for framework in frameworks:
        found = None
        for exception in exceptions:
            if kubescape_exception_matches(exception, failure, framework):
                found = exception
                break
        if found is None:
            missing.append(framework)
        else:
            matched.append((framework, found))
    return missing, matched


def _resource_info(obj):
    obj = obj if isinstance(obj, dict) else {}
    meta = obj.get("metadata") if isinstance(obj.get("metadata"), dict) else {}
    kind = obj.get("kind") or meta.get("kind") or ""
    name = meta.get("name") or obj.get("name") or ""
    namespace = meta.get("namespace") or obj.get("namespace") or ""
    labels = meta.get("labels") or obj.get("labels") or {}
    if not isinstance(labels, dict):
        labels = {}
    return {
        "kind": str(kind),
        "name": str(name),
        "namespace": str(namespace),
        "labels": labels,
    }


def _related_binding_role(obj, resource_id):
    binding = ""
    role = ""
    related = obj.get("relatedObjects") if isinstance(obj, dict) else None
    if isinstance(related, list):
        for item in related:
            if not isinstance(item, dict):
                continue
            kind = item.get("kind") or ""
            meta = item.get("metadata") if isinstance(item.get("metadata"), dict) else {}
            name = meta.get("name") or item.get("name") or ""
            if kind in ("RoleBinding", "ClusterRoleBinding") and name:
                binding = str(name)
            elif kind in ("Role", "ClusterRole") and name:
                role = str(name)
    if (not binding or not role) and isinstance(resource_id, str):
        match = re.search(r"(?:^|/)(ClusterRoleBinding|RoleBinding)/([^/]+)", resource_id)
        if match and not binding:
            binding = match.group(2)
        match = re.search(r"(?:^|/)(ClusterRole|Role)/([^/]+)", resource_id)
        if match and not role:
            role = match.group(2)
    return binding, role


def _credential_paths(control, failed_rules):
    """Flagged env names or data keys of a C-0012 failed control."""
    evidence = []
    for source in [control] + list(failed_rules or []) + list(control.get("rules") or []):
        if isinstance(source, dict) and isinstance(source.get("evidence"), list):
            evidence.extend(e for e in source["evidence"] if isinstance(e, dict))
    paths = set()
    for rule in failed_rules or []:
        for path_item in rule.get("paths") or []:
            if not isinstance(path_item, dict):
                continue
            delete_path = path_item.get("deletePath") or ""
            if not isinstance(delete_path, str) or not delete_path:
                continue
            if delete_path.endswith(".name") and ".env[" in delete_path:
                name = None
                for item in evidence:
                    if item.get("path") == delete_path and item.get("value"):
                        name = item["value"]
                        break
                    if isinstance(item.get("value"), str) and item.get("path") == delete_path:
                        name = item.get("value")
                        break
                if name:
                    paths.add(f"env[{name}]")
                else:
                    match = re.search(r"\.env\[(\d+)\]\.name$", delete_path)
                    if match:
                        paths.add(f"env[{match.group(1)}]")
            elif delete_path.startswith("data[") and delete_path.endswith("]"):
                paths.add(delete_path)
            else:
                match = re.search(r"data\[([^\]]+)\]", delete_path)
                if match:
                    paths.add(f"data[{match.group(1)}]")
    return sorted(paths)


def _control_status(control):
    status = control.get("status")
    if isinstance(status, dict):
        status = status.get("status")
    return status


def _rule_status(rule):
    status = rule.get("status")
    if isinstance(status, dict):
        status = status.get("status")
    return status


def kubescape_report(doc):
    """Return the failed (control, resource) findings of a Kubescape JSON report."""
    resources = {}
    for entry in doc.get("resources") or []:
        if not isinstance(entry, dict):
            continue
        obj = entry.get("object") or {}
        info = _resource_info(obj)
        binding, role = _related_binding_role(obj, entry.get("resourceID"))
        info["binding"] = binding
        info["role"] = role
        resources[entry.get("resourceID")] = info
    framework_controls = {}
    summary = doc.get("summaryDetails") or {}
    for fw in summary.get("frameworks") or []:
        name = fw.get("name") or ""
        for control_id in (fw.get("controls") or {}).keys():
            framework_controls.setdefault(control_id, set()).add(name)
    failures = []
    for result in doc.get("results") or []:
        resource_id = result.get("resourceID") or ""
        info = resources.get(resource_id) or {
            "kind": "",
            "name": "",
            "namespace": "",
            "labels": {},
            "binding": "",
            "role": "",
        }
        for control in result.get("controls") or []:
            if _control_status(control) != "failed":
                continue
            control_id = control.get("controlID") or ""
            failed_rules = [
                r for r in control.get("rules") or [] if isinstance(r, dict) and _rule_status(r) == "failed"
            ]
            rules = [r.get("name") or "" for r in failed_rules]
            failures.append(
                {
                    "controlID": control_id,
                    "controlName": control.get("name") or "",
                    "severity": control.get("severity") or "",
                    "rules": rules,
                    "paths": _credential_paths(control, failed_rules),
                    "resourceID": resource_id,
                    "kind": info["kind"],
                    "name": info["name"],
                    "namespace": info["namespace"],
                    "labels": info["labels"],
                    "binding": info.get("binding", ""),
                    "role": info.get("role", ""),
                    "frameworks": sorted(framework_controls.get(control_id, set())),
                }
            )
    return failures


def kubescape_report_resource_keys(doc):
    keys = set()
    for entry in doc.get("resources") or []:
        if not isinstance(entry, dict):
            continue
        info = _resource_info(entry.get("object") or {})
        keys.add((info["kind"], info["name"], info["namespace"]))
    return keys


def validate_kubescape_report(doc, expected_resources=None):
    problems = []
    if not isinstance(doc, dict):
        return ["not a JSON object"]
    summary = doc.get("summaryDetails")
    if not isinstance(summary, dict):
        return ["summaryDetails must be an object"]
    frameworks = summary.get("frameworks")
    framework_controls = {}
    if not isinstance(frameworks, list):
        problems.append("summaryDetails.frameworks must be a list")
    else:
        names = {}
        for fw in frameworks:
            if not isinstance(fw, dict):
                problems.append("framework entry must be an object")
                continue
            name = fw.get("name")
            if not isinstance(name, str) or not name:
                problems.append("framework name is required")
                continue
            if name in names:
                problems.append(f"framework {name} appears twice")
            names[name] = fw
            controls = fw.get("controls")
            if not isinstance(controls, dict):
                problems.append(f"framework {name}: controls must be an object")
            elif not controls:
                problems.append(f"framework {name}: controls must not be empty")
            else:
                framework_controls[name] = set(controls.keys())
            if "score" not in fw or "complianceScore" not in fw:
                problems.append(f"framework {name}: score and complianceScore are required")
        for required in ("NSA", "MITRE"):
            if required not in names:
                problems.append(f"framework {required} is missing")

    resources = doc.get("resources")
    resource_ids = set()
    resource_keys = set()
    if not isinstance(resources, list):
        problems.append("resources must be a list")
    elif not resources:
        problems.append("resources must not be empty")
    else:
        for index, entry in enumerate(resources):
            if not isinstance(entry, dict):
                problems.append(f"resources[{index}] is not an object")
                continue
            rid = entry.get("resourceID")
            if not isinstance(rid, str) or not rid:
                problems.append(f"resources[{index}].resourceID is missing")
                continue
            if rid in resource_ids:
                problems.append(f"resources contains duplicate resourceID {rid}")
            resource_ids.add(rid)
            obj = entry.get("object")
            if not isinstance(obj, dict):
                problems.append(f"resources[{index}].object is not an object")
                continue
            info = _resource_info(obj)
            if not info["kind"] or not info["name"]:
                problems.append(f"resources[{index}].object needs kind and name")
            resource_keys.add((info["kind"], info["name"], info["namespace"]))

    results = doc.get("results")
    if not isinstance(results, list):
        problems.append("results must be a list")
    elif not results:
        problems.append("results must not be empty")
    else:
        all_framework_controls = set().union(*framework_controls.values()) if framework_controls else set()
        for index, result in enumerate(results):
            if not isinstance(result, dict):
                problems.append(f"results[{index}] is not an object")
                continue
            rid = result.get("resourceID")
            if not isinstance(rid, str) or rid not in resource_ids:
                problems.append(f"results[{index}].resourceID is not in resources")
            controls = result.get("controls")
            if not isinstance(controls, list) or not controls:
                problems.append(f"results[{index}].controls must be a non-empty list")
                continue
            for control in controls:
                if not isinstance(control, dict):
                    problems.append(f"results[{index}] has a control that is not an object")
                    continue
                control_id = control.get("controlID")
                if not isinstance(control_id, str) or not control_id:
                    problems.append(f"results[{index}] has a control without controlID")
                    continue
                status = _control_status(control)
                if status not in _VALID_CONTROL_STATUSES:
                    problems.append(f"results[{index}] control {control_id} has malformed status {status!r}")
                    continue
                rules = control.get("rules")
                if not isinstance(rules, list):
                    problems.append(f"results[{index}] control {control_id}: rules must be a list")
                    continue
                for rule in rules:
                    if not isinstance(rule, dict) or not isinstance(rule.get("name"), str) or not rule.get("name"):
                        problems.append(f"results[{index}] control {control_id} has a malformed rule")
                        continue
                    if _rule_status(rule) not in _VALID_CONTROL_STATUSES:
                        problems.append(f"results[{index}] control {control_id} has a rule with malformed status")
                failed_rules = [
                    r for r in rules if isinstance(r, dict) and _rule_status(r) == "failed"
                ]
                if status == "failed":
                    if not failed_rules:
                        problems.append(f"results[{index}] control {control_id}: failed control has no failed rule")
                    if all_framework_controls and control_id not in all_framework_controls:
                        problems.append(f"results[{index}] control {control_id}: failed control is not in any framework")

    if expected_resources is not None:
        if not isinstance(expected_resources, list):
            problems.append("expected resources must be a list")
        else:
            expected_keys = set()
            for index, item in enumerate(expected_resources):
                if not isinstance(item, dict):
                    problems.append(f"expected resource[{index}] is not an object")
                    continue
                kind = item.get("kind")
                name = item.get("name")
                namespace = item.get("namespace", "")
                if not isinstance(kind, str) or not kind or not isinstance(name, str) or not name:
                    problems.append(f"expected resource[{index}] needs kind and name")
                    continue
                expected_keys.add((kind, name, str(namespace or "")))
            for key in sorted(expected_keys - resource_keys):
                problems.append(f"report does not cover rendered resource {key[0]}/{key[1]}/{key[2]}")
    return problems


def summarize_kubescape_scores(doc):
    summary = (doc.get("summaryDetails") or {})
    scores = {}
    for fw in summary.get("frameworks") or []:
        name = fw.get("name") or ""
        scores[name] = {
            "score": fw.get("score"),
            "complianceScore": fw.get("complianceScore"),
            "status": fw.get("status"),
        }
    return scores
