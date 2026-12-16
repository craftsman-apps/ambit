"""Shared helpers for the scan workflows and their gate tests.

Only the Python standard library is used: the GitHub runners already have python3 and the
scripts must run without installing packages (chart-images uses PyYAML separately).
"""

from __future__ import annotations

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
    "protected_by_mitigating_control",
}
TRACKING_ISSUE_RE = re.compile(r"github\.com/craftsman-apps/ambit/issues/[0-9]+|(?<![A-Za-z0-9])#[0-9]+")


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


def image_purl_from_trivy(doc):
    """The root product PURL Trivy uses for an image report (pkg/purl parseOCI)."""
    metadata = doc.get("Metadata") or {}
    digests = metadata.get("RepoDigests") or []
    ref = digests[0] if digests else doc.get("ArtifactName", "")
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
    arch = ((metadata.get("ImageConfig") or {}).get("architecture") or "").lower()
    if arch:
        purl += f"&arch={urllib.parse.quote(arch)}"
    return parse_purl(purl)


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


def match_vex_statements(statements, vuln_id, image_purl, pkg_purl):
    """Return the last statement for this vulnerability and product (OpenVEX order)."""
    found = None
    for stmt in statements:
        if statement_matches(stmt, vuln_id, image_purl, pkg_purl):
            found = stmt
    return found


def names_tracking_issue(stmt):
    action = stmt.get("action_statement")
    return isinstance(action, str) and bool(TRACKING_ISSUE_RE.search(action))


def classify_vex_statement(stmt, release):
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
            return "error", "statement is affected in a release"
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
    module_level = set()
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
        if has_symbol and reaches_main:
            reachable.append(finding)
        elif isinstance(first, dict) and (first.get("package") or first.get("function")):
            package_level.add(osv)
        else:
            module_level.add(osv)
    reachable_ids = {f.get("osv") for f in reachable}
    return {
        "findings": len(findings),
        "reachable": reachable,
        "reachableCount": len(reachable),
        "moduleOnly": sorted(module_level - reachable_ids),
        "packageOnly": sorted(package_level - reachable_ids - module_level),
    }


# ---------------------------------------------------------------------------
# Kubescape exceptions (postureExceptionPolicy format)


def _regex_fullmatch(pattern, value):
    try:
        return re.fullmatch(str(pattern), str(value)) is not None
    except re.error:
        return False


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
                    if not isinstance(attrs.get(key), str) or not attrs[key].strip():
                        problems.append(f"{name}: every resource needs a non-empty {key}")
                if "namespace" not in attrs or not isinstance(attrs.get("namespace"), str):
                    problems.append(f"{name}: every resource needs a namespace selector (use \"\" for rendered objects)")
        policies = entry.get("posturePolicies")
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
                elif isinstance(control_name, str) and control_name:
                    if re.search(r"[.*+?^${}()|[\]\\]", control_name):
                        problems.append(f"{name}: controlName must be one specific control")
                else:
                    problems.append(f"{name}: every posturePolicy needs controlID or controlName")
        reason = entry.get("reason")
        if not isinstance(reason, str) or not reason.strip():
            problems.append(f"{name}: reason is required")
        elif "\n" in reason or "\r" in reason:
            problems.append(f"{name}: reason must be one line")
    return problems


def _resource_matches(designator, resource):
    attributes = designator.get("attributes") or {}
    if not attributes:
        return False
    for key, pattern in attributes.items():
        if key == "kind":
            actual = resource.get("kind", "")
        elif key == "name":
            actual = resource.get("name", "")
        elif key == "namespace":
            actual = resource.get("namespace", "")
        else:
            actual = (resource.get("labels") or {}).get(key, "")
        if not _regex_fullmatch(pattern, actual):
            return False
    return True


def _policy_matches_framework(policy, failure, framework):
    control_id = policy.get("controlID")
    control_name = policy.get("controlName")
    framework_name = policy.get("frameworkName")
    if control_id and not _regex_fullmatch(control_id, failure.get("controlID", "")):
        return False
    if control_name and not _regex_fullmatch(control_name, failure.get("controlName", "")):
        return False
    if framework_name and not _regex_fullmatch(framework_name, framework):
        return False
    return True


def kubescape_exception_matches(exception, failure, framework):
    resources = exception.get("resources") or []
    resource = {
        "kind": failure.get("kind", ""),
        "name": failure.get("name", ""),
        "namespace": failure.get("namespace", ""),
        "labels": failure.get("labels") or {},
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


def kubescape_report(doc):
    """Return the failed (control, resource) findings of a Kubescape JSON report."""
    resources = {}
    for entry in doc.get("resources") or []:
        obj = entry.get("object") or {}
        if isinstance(obj.get("metadata"), dict):
            meta = obj["metadata"]
            info = {
                "kind": obj.get("kind") or "",
                "name": meta.get("name") or "",
                "namespace": meta.get("namespace") or "",
                "labels": meta.get("labels") or {},
            }
        else:
            info = {
                "kind": obj.get("kind") or "",
                "name": obj.get("name") or "",
                "namespace": obj.get("namespace") or "",
                "labels": obj.get("labels") or {},
            }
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
        info = resources.get(resource_id) or {"kind": "", "name": "", "namespace": "", "labels": {}}
        for control in result.get("controls") or []:
            status = control.get("status")
            if isinstance(status, dict):
                status = status.get("status")
            if status != "failed":
                continue
            control_id = control.get("controlID") or ""
            rules = [
                r.get("name") or ""
                for r in control.get("rules") or []
                if (r.get("status") if not isinstance(r.get("status"), dict) else r["status"].get("status")) == "failed"
            ]
            failures.append(
                {
                    "controlID": control_id,
                    "controlName": control.get("name") or "",
                    "severity": control.get("severity") or "",
                    "rules": rules,
                    "resourceID": resource_id,
                    "kind": info["kind"],
                    "name": info["name"],
                    "namespace": info["namespace"],
                    "labels": info["labels"],
                    "frameworks": sorted(framework_controls.get(control_id, set())),
                }
            )
    return failures


def validate_kubescape_report(doc):
    problems = []
    if not isinstance(doc, dict):
        return ["not a JSON object"]
    summary = doc.get("summaryDetails")
    if not isinstance(summary, dict):
        return ["summaryDetails must be an object"]
    frameworks = summary.get("frameworks")
    if not isinstance(frameworks, list):
        problems.append("summaryDetails.frameworks must be a list")
    else:
        names = {}
        for fw in frameworks:
            if not isinstance(fw, dict):
                continue
            name = fw.get("name")
            if isinstance(name, str):
                names[name] = fw
                if not isinstance(fw.get("controls"), dict):
                    problems.append(f"framework {name}: controls must be an object")
                if "score" not in fw or "complianceScore" not in fw:
                    problems.append(f"framework {name}: score and complianceScore are required")
        for required in ("NSA", "MITRE"):
            if required not in names:
                problems.append(f"framework {required} is missing")
    if not isinstance(doc.get("results"), list):
        problems.append("results must be a list")
    if not isinstance(doc.get("resources"), list):
        problems.append("resources must be a list")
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
