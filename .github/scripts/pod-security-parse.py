#!/usr/bin/env python3
"""Helpers for pod-security.sh: find namespaces with Ambit pods and parse the API server's
Pod Security warnings from `kubectl label --dry-run=server`.

  pod-security-parse.py discover <pods.json> <namespaces.txt>
  pod-security-parse.py parse <pods.json> <namespaces.txt> <warnings-dir> <raw.json>
"""

from __future__ import annotations

import json
import os
import re
import sys


def is_ambit(labels):
    labels = labels or {}
    name = labels.get("app.kubernetes.io/name", "")
    return bool(
        name.startswith("ambit-")
        or name
        in {
            "agentgateway",
            "dex",
            "toolhive-operator",
            "mcpserver",
            "mcpremoteproxy",
            "virtualmcpserver",
        }
        or "gateway.networking.k8s.io/gateway-name" in labels
        or labels.get("toolhive") == "true"
        or labels.get("app.kubernetes.io/part-of") == "ambit"
    )


def container_specs(pod):
    spec = pod.get("spec") or {}
    return (
        (spec.get("initContainers") or [])
        + (spec.get("containers") or [])
        + (spec.get("ephemeralContainers") or [])
    )


def likely_violates(pod, rules):
    """Best-effort evaluation of the common restricted rules, used only to expand a grouped
    API server warning to pods of other workloads in the same namespace."""
    spec = pod.get("spec") or {}
    pod_sc = spec.get("securityContext") or {}

    def has_seccomp(sc):
        return ((sc or {}).get("seccompProfile") or {}).get("type") in ("RuntimeDefault", "Localhost")

    for rule in rules:
        if rule == "seccompProfile":
            if has_seccomp(pod_sc) or all(has_seccomp(c.get("securityContext")) for c in container_specs(pod)):
                return False
        elif rule == "allowPrivilegeEscalation != false":
            if all((c.get("securityContext") or {}).get("allowPrivilegeEscalation") is False for c in container_specs(pod)):
                return False
        elif rule == "unrestricted capabilities":
            for c in container_specs(pod):
                caps = (c.get("securityContext") or {}).get("capabilities") or {}
                if "ALL" not in (caps.get("drop") or []):
                    break
            else:
                return False
        elif rule == "runAsNonRoot != true":
            if pod_sc.get("runAsNonRoot") is True or (
                container_specs(pod)
                and all((c.get("securityContext") or {}).get("runAsNonRoot") is True for c in container_specs(pod))
            ):
                return False
        elif rule == "runAsUser=0":
            if pod_sc.get("runAsUser", 1) != 0 and all(
                (c.get("securityContext") or {}).get("runAsUser", 1) != 0 for c in container_specs(pod)
            ):
                return False
        elif rule == "hostNetwork":
            if not spec.get("hostNetwork"):
                return False
        elif rule == "hostPort":
            if not any((p.get("hostPort") or 0) for c in container_specs(pod) for p in (c.get("ports") or [])):
                return False
        elif rule == "hostPath volumes":
            if not any("hostPath" in (v or {}) for v in spec.get("volumes") or []):
                return False
        elif rule == "privileged containers":
            if not any((c.get("securityContext") or {}).get("privileged") is True for c in container_specs(pod)):
                return False
        else:
            continue
    return True


def discover(pods_file, namespaces_file):
    doc = json.load(open(pods_file, encoding="utf-8"))
    namespaces = sorted(
        {
            (p.get("metadata") or {}).get("namespace") or ""
            for p in doc.get("items") or []
            if is_ambit((p.get("metadata") or {}).get("labels"))
        }
    )
    namespaces = [n for n in namespaces if n]
    with open(namespaces_file, "w", encoding="utf-8") as f:
        f.write("\n".join(namespaces) + ("\n" if namespaces else ""))
    return namespaces


def parse(pods_file, namespaces_file, warnings_dir, raw_file):
    doc = json.load(open(pods_file, encoding="utf-8"))
    pods = doc.get("items") or []
    by_ns = {}
    all_by_ns = {}
    for pod in pods:
        md = pod.get("metadata") or {}
        ns = md.get("namespace") or ""
        name = md.get("name") or ""
        all_by_ns.setdefault(ns, {})[name] = pod
        if is_ambit(md.get("labels")):
            by_ns.setdefault(ns, {})[name] = pod
    with open(namespaces_file, encoding="utf-8") as f:
        namespaces = [line.strip() for line in f if line.strip()]

    findings = {}
    for ns in namespaces:
        warn_file = os.path.join(warnings_dir, "warnings-" + ns + ".txt")
        if not os.path.exists(warn_file):
            continue
        text = open(warn_file, encoding="utf-8", errors="replace").read()
        ns_pods = by_ns.get(ns, {})
        all_ns_pods = all_by_ns.get(ns, {})
        named = set()
        for line in text.splitlines():
            line = line.strip()
            match = re.match(r"(?i)^warning:\s*(.*)$", line)
            if not match:
                continue
            message = match.group(1).strip()
            if message.startswith("existing pods in namespace "):
                continue
            if message.startswith("new PodSecurity enforce level only checked against"):
                continue
            split = re.match(r"^(?P<prefix>[^:]+):\s*(?P<reasons>.+)$", message)
            if not split:
                continue
            prefix = split.group("prefix").strip()
            rules = [r.strip() for r in split.group("reasons").split(", ") if r.strip()]
            group = re.match(
                r"^(?P<name>[^()]+?)(?:\s+\(and\s+(?P<count>\d+)\s+other pods?\))?$", prefix
            )
            if not group:
                continue
            base = group.group("name").strip()
            other = int(group.group("count") or 0)
            if base not in all_ns_pods:
                continue
            chosen = [base]
            if other > 0:
                owner = None
                refs = (all_ns_pods[base].get("metadata") or {}).get("ownerReferences") or []
                if refs:
                    owner = (refs[0].get("kind"), refs[0].get("name"), refs[0].get("uid"))
                siblings = []
                if owner is not None:
                    for name in sorted(all_ns_pods):
                        refs = (all_ns_pods[name].get("metadata") or {}).get("ownerReferences") or []
                        if refs and (refs[0].get("kind"), refs[0].get("name"), refs[0].get("uid")) == owner:
                            siblings.append(name)
                chosen = siblings[: other + 1] if base in siblings else [base] + siblings[:other]
                chosen = chosen[: other + 1]
                if len(chosen) < other + 1:
                    for name in sorted(ns_pods):
                        if len(chosen) >= other + 1:
                            break
                        if name in chosen or name in named:
                            continue
                        if likely_violates(ns_pods[name], rules):
                            chosen.append(name)
                if len(chosen) < other + 1:
                    print(
                        f"pod-security: warning groups {base} with {other} other pod(s) "
                        f"({', '.join(rules)}), but {len(chosen) - 1} were identified",
                        file=sys.stderr,
                    )
            for name in chosen:
                if name not in ns_pods:
                    continue  # a pod of another workload in the same namespace
                named.add(name)
                for rule in rules:
                    findings[(ns, name, rule)] = {"namespace": ns, "pod": name, "rule": rule}

    raw = {
        "tool": "pod-security",
        "profile": "restricted",
        "namespaces": namespaces,
        "findings": sorted(findings.values(), key=lambda f: (f["namespace"], f["pod"], f["rule"])),
    }
    with open(raw_file, "w", encoding="utf-8") as f:
        json.dump(raw, f, indent=2, sort_keys=True)
        f.write("\n")


def main(argv):
    if len(argv) == 4 and argv[1] == "discover":
        namespaces = discover(argv[2], argv[3])
        if not namespaces:
            print("FAIL pod-security: no Ambit pods found in any namespace", file=sys.stderr)
            return 1
        return 0
    if len(argv) == 6 and argv[1] == "parse":
        parse(argv[2], argv[3], argv[4], argv[5])
        return 0
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))
