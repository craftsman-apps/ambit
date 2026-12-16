"""Shared helpers for the scan workflows and their gate tests.

Only the Python standard library is used: the GitHub runners already have python3 and the
scripts must run without installing packages.
"""

from __future__ import annotations

import json
import re
import urllib.parse

SEVERITIES = ("CRITICAL", "HIGH", "MEDIUM", "LOW", "UNKNOWN")


def load_json(path):
    with open(path, encoding="utf-8") as f:
        return json.load(f)


# ---------------------------------------------------------------------------
# Package URLs (PURLs). Trivy matches OpenVEX statements by PURL; the gate
# uses the same matching rules as Trivy (constraint qualifiers must be present
# in the target, an empty constraint version matches any version).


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
    """True when target satisfies the constraint PURL (Trivy's PackageURL.Match)."""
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
        if not re.fullmatch(r"sha256:[0-9a-f]{64}", digest):
            return None
    else:
        repo, _, tag = ref.rpartition(":")
        if not repo or "/" in tag:
            return None
        digest = ""
    # Drop a tag before @ (repo:tag@sha256:...) so the printed name is repo@digest.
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


def statement_matches(stmt, vuln_id, image_purl, pkg_purl):
    if not isinstance(stmt, dict):
        return False
    if not vuln_matches(stmt.get("vulnerability") or {}, vuln_id):
        return False
    for product in stmt.get("products") or []:
        constraint = parse_purl(product.get("@id"))
        if constraint is None:
            continue
        subs = [parse_purl(s.get("@id")) for s in product.get("subcomponents") or []]
        if purl_constraint_matches(constraint, image_purl):
            if not subs:
                return True
            if pkg_purl is not None and any(purl_constraint_matches(s, pkg_purl) for s in subs if s):
                return True
        if pkg_purl is not None and not subs and purl_constraint_matches(constraint, pkg_purl):
            return True
    return False


def match_vex_statements(statements, vuln_id, image_purl, pkg_purl):
    """Return the last statement for this vulnerability and product (OpenVEX order)."""
    found = None
    for stmt in statements:
        if statement_matches(stmt, vuln_id, image_purl, pkg_purl):
            found = stmt
    return found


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
                if not isinstance(r, dict) or not isinstance(r.get("attributes"), dict) or not r["attributes"]:
                    problems.append(f"{name}: every resource needs an attributes object")
        policies = entry.get("posturePolicies")
        if not isinstance(policies, list) or not policies:
            problems.append(f"{name}: posturePolicies must be a non-empty list")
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


def _policy_matches(policy, failure, frameworks):
    control_id = policy.get("controlID")
    control_name = policy.get("controlName")
    framework_name = policy.get("frameworkName")
    if not control_id and not control_name and not framework_name:
        return False
    if control_id and not _regex_fullmatch(control_id, failure.get("controlID", "")):
        return False
    if control_name and not _regex_fullmatch(control_name, failure.get("controlName", "")):
        return False
    if framework_name:
        if not any(_regex_fullmatch(framework_name, fw) for fw in frameworks):
            return False
    return True


def kubescape_exception_match(exception, failure, frameworks):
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
    return any(isinstance(p, dict) and _policy_matches(p, failure, frameworks) for p in policies)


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
