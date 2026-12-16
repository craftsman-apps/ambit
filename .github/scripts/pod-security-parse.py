#!/usr/bin/env python3
"""Helpers for pod-security.sh: find namespaces with Ambit pods, evaluate every pod
against the Pod Security "restricted" policy at the namespace's effective policy version,
and check the API server's warnings against that evaluation.

  pod-security-parse.py discover <pods.json> <namespaces.txt>
  pod-security-parse.py parse <pods.json> <namespaces.txt> <warnings-dir> <raw.json> [namespaces.json]

The restricted checks and their versions follow k8s.io/pod-security-admission/policy (Kubernetes
1.37 latest): checks are applied at their minimum policy minor version, and a namespace's
pod-security.kubernetes.io/enforce-version label selects a pinned policy version (default
latest). The API server's `kubectl label --dry-run=server` warnings are required and compared
with the evaluation of every pod in the namespace, including pods outside Ambit: a partial-check
warning, a pod-list failure, a missing or empty warning file when violations exist, a malformed
warning, a warning for an unevaluated pod, or any disagreement makes the coverage incomplete.
"""

from __future__ import annotations

import json
import os
import re
import sys

MAX_POLICY_MINOR = 37

ALLOWED_SYSCTLS_V1_0 = {
    "kernel.shm_rmid_forced",
    "net.ipv4.ip_local_port_range",
    "net.ipv4.tcp_syncookies",
    "net.ipv4.ping_group_range",
    "net.ipv4.ip_unprivileged_port_start",
}
ALLOWED_SYSCTLS_V1_27 = ALLOWED_SYSCTLS_V1_0 | {"net.ipv4.ip_local_reserved_ports"}
ALLOWED_SYSCTLS_V1_29 = ALLOWED_SYSCTLS_V1_27 | {
    "net.ipv4.tcp_keepalive_time",
    "net.ipv4.tcp_fin_timeout",
    "net.ipv4.tcp_keepalive_intvl",
    "net.ipv4.tcp_keepalive_probes",
}
ALLOWED_SYSCTLS_V1_32 = ALLOWED_SYSCTLS_V1_29 | {"net.ipv4.tcp_rmem", "net.ipv4.tcp_wmem"}
ALLOWED_SYSCTLS_V1_37 = ALLOWED_SYSCTLS_V1_32 | {
    "net.ipv4.tcp_slow_start_after_idle",
    "net.ipv4.tcp_notsent_lowat",
}
ALLOWED_VOLUME_TYPES = {
    "configMap",
    "csi",
    "downwardAPI",
    "emptyDir",
    "ephemeral",
    "image",
    "persistentVolumeClaim",
    "projected",
    "secret",
}
ALLOWED_CAPABILITIES_V1_0 = {
    "AUDIT_WRITE",
    "CHOWN",
    "DAC_OVERRIDE",
    "FOWNER",
    "FSETID",
    "KILL",
    "MKNOD",
    "NET_BIND_SERVICE",
    "SETFCAP",
    "SETGID",
    "SETPCAP",
    "SETUID",
    "SYS_CHROOT",
}
ALLOWED_SELINUX_TYPES_V1_0 = {"", "container_t", "container_init_t", "container_kvm_t"}
ALLOWED_SELINUX_TYPES_V1_31 = ALLOWED_SELINUX_TYPES_V1_0 | {"container_engine_t"}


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


def _containers(pod):
    spec = pod.get("spec") or {}
    return (
        list(spec.get("containers") or [])
        + list(spec.get("initContainers") or [])
        + list(spec.get("ephemeralContainers") or [])
    )


def _valid_seccomp(profile):
    return isinstance(profile, dict) and profile.get("type") in ("RuntimeDefault", "Localhost")


def _probe_hosts(probe):
    if not isinstance(probe, dict):
        return []
    hosts = []
    for key in ("httpGet", "tcpSocket"):
        handler = probe.get(key)
        if isinstance(handler, dict) and handler.get("host"):
            hosts.append(handler["host"])
    return hosts


def _capabilities_violation(pod, version):
    """Return (is_violation, forbidden_reason) for the capabilities check at version."""
    windows = ((pod.get("spec") or {}).get("os") or {}).get("name") == "windows"
    containers = _containers(pod)
    if version >= 22:
        if windows and version >= 25:
            return False, "unrestricted capabilities"
        bad = False
        for container in containers:
            caps = (container.get("securityContext") or {}).get("capabilities") or {}
            if "ALL" not in (caps.get("drop") or []):
                bad = True
            if any(cap != "NET_BIND_SERVICE" for cap in caps.get("add") or []):
                bad = True
        return bad, "unrestricted capabilities"
    bad = False
    for container in containers:
        caps = (container.get("securityContext") or {}).get("capabilities") or {}
        if any(cap not in ALLOWED_CAPABILITIES_V1_0 for cap in caps.get("add") or []):
            bad = True
    return bad, "non-default capabilities"


def restricted_violations(pod, version_minor=MAX_POLICY_MINOR):
    """Return the forbidden reason strings in the API server's check order for this policy version."""
    if version_minor is None:
        version_minor = MAX_POLICY_MINOR
    version_minor = max(0, min(int(version_minor), MAX_POLICY_MINOR))
    spec = pod.get("spec") or {}
    metadata = pod.get("metadata") or {}
    pod_sc = spec.get("securityContext") or {}
    containers = _containers(pod)
    windows = ((spec.get("os") or {}).get("name")) == "windows"
    user_namespace_relax = spec.get("hostUsers") is False and version_minor >= 35
    reasons = []

    # Baseline checks (sorted by check ID): appArmorProfile, capabilities_baseline (unless
    # overridden from 1.22), hostNamespaces, hostPathVolumes (always overridden by
    # restrictedVolumes), hostPorts, hostProbesAndHostLifecycle (1.34+), privileged,
    # procMount (unless overridden from 1.35), seLinuxOptions, seccompProfile_baseline
    # (unless overridden from 1.19), sysctls, windowsHostProcess.
    # Then restricted checks (sorted): allowPrivilegeEscalation, capabilities_restricted
    # (1.22+), procMount_restricted (1.35+), restrictedVolumes, runAsNonRoot, runAsUser
    # (1.23+), seccompProfile_restricted (1.19+).

    # appArmorProfile (baseline)
    bad_values = []
    pod_armor = pod_sc.get("appArmorProfile")
    if isinstance(pod_armor, dict) and pod_armor.get("type") not in ("RuntimeDefault", "Localhost"):
        bad_values.append(pod_armor.get("type"))
    for container in containers:
        armor = (container.get("securityContext") or {}).get("appArmorProfile")
        if isinstance(armor, dict) and armor.get("type") not in ("RuntimeDefault", "Localhost"):
            bad_values.append(armor.get("type"))
    prefix = "container.apparmor.security.beta.kubernetes.io/"
    for key, value in (metadata.get("annotations") or {}).items():
        if key.startswith(prefix) and not (
            value == "" or value == "runtime/default" or str(value).startswith("localhost/")
        ):
            bad_values.append(f"{key}={value}")
    if bad_values:
        reasons.append("forbidden AppArmor profiles" if len(bad_values) != 1 else "forbidden AppArmor profile")

    # capabilities baseline only before 1.22
    if version_minor < 22:
        bad, reason = _capabilities_violation(pod, version_minor)
        if bad:
            reasons.append(reason)

    # hostNamespaces
    if spec.get("hostNetwork") or spec.get("hostPID") or spec.get("hostIPC"):
        reasons.append("host namespaces")

    # hostPorts
    if any(
        (port.get("hostPort") or 0) != 0
        for container in containers
        for port in container.get("ports") or []
    ):
        reasons.append("hostPort")

    # hostProbesAndHostLifecycle (baseline 1.34+)
    if version_minor >= 34:
        bad_probe = False
        for container in containers:
            for probe_key in ("livenessProbe", "readinessProbe", "startupProbe"):
                if _probe_hosts(container.get(probe_key)):
                    bad_probe = True
            lifecycle = container.get("lifecycle") or {}
            for hook in ("postStart", "preStop"):
                if _probe_hosts(lifecycle.get(hook)):
                    bad_probe = True
        if bad_probe:
            reasons.append("probe or lifecycle host")

    # privileged
    if any((c.get("securityContext") or {}).get("privileged") is True for c in containers):
        reasons.append("privileged")

    # procMount baseline before 1.35 (restricted override from 1.35 is unconditional too)
    if version_minor < 35:
        if any(
            (c.get("securityContext") or {}).get("procMount") not in (None, "", "Default")
            for c in containers
        ):
            reasons.append("procMount")

    # seLinuxOptions
    bad_selinux = False
    allowed_selinux = ALLOWED_SELINUX_TYPES_V1_31 if version_minor >= 31 else ALLOWED_SELINUX_TYPES_V1_0

    def selinux_bad(options):
        if not isinstance(options, dict):
            return False
        if options.get("type", "") not in allowed_selinux:
            return True
        if options.get("user") or options.get("role"):
            return True
        return False

    if selinux_bad(pod_sc.get("seLinuxOptions")):
        bad_selinux = True
    for container in containers:
        if selinux_bad((container.get("securityContext") or {}).get("seLinuxOptions")):
            bad_selinux = True
    if bad_selinux:
        reasons.append("seLinuxOptions")

    # seccompProfile baseline before 1.19 checks the alpha annotations only
    if version_minor < 19:
        bad_seccomp = False
        for key, value in (metadata.get("annotations") or {}).items():
            if key == "seccomp.security.alpha.kubernetes.io/pod" or key.startswith(
                "container.seccomp.security.alpha.kubernetes.io/"
            ):
                if not (value in ("runtime/default", "docker/default") or str(value).startswith("localhost/")):
                    bad_seccomp = True
        if bad_seccomp:
            reasons.append("seccompProfile")

    # sysctls (allowed set by version)
    for sysctl in pod_sc.get("sysctls") or []:
        if not isinstance(sysctl, dict):
            continue
        allowed_sysctls = (
            ALLOWED_SYSCTLS_V1_0
            if version_minor < 27
            else ALLOWED_SYSCTLS_V1_27
            if version_minor < 29
            else ALLOWED_SYSCTLS_V1_29
            if version_minor < 32
            else ALLOWED_SYSCTLS_V1_32
            if version_minor < 37
            else ALLOWED_SYSCTLS_V1_37
        )
        if sysctl.get("name") not in allowed_sysctls:
            reasons.append("forbidden sysctls")
            break

    # windowsHostProcess
    win = pod_sc.get("windowsOptions") or {}
    if win.get("hostProcess") is True or any(
        (((c.get("securityContext") or {}).get("windowsOptions") or {}).get("hostProcess") is True)
        for c in containers
    ):
        reasons.append("hostProcess")

    # Restricted checks, sorted by check ID.
    # allowPrivilegeEscalation (1.8+, windows exempt from 1.25)
    if not (windows and version_minor >= 25):
        if any((c.get("securityContext") or {}).get("allowPrivilegeEscalation") is not False for c in containers):
            reasons.append("allowPrivilegeEscalation != false")

    # capabilities_restricted (1.22+, windows exempt from 1.25)
    if version_minor >= 22:
        bad, reason = _capabilities_violation(pod, version_minor)
        if bad:
            reasons.append(reason)

    # procMount_restricted (1.35+) overrides baseline procMount and is unconditional
    if version_minor >= 35:
        if any(
            (c.get("securityContext") or {}).get("procMount") not in (None, "", "Default")
            for c in containers
        ):
            reasons.append("procMount")

    # restrictedVolumes (1.0+, overrides hostPathVolumes)
    bad_volume = False
    for volume in spec.get("volumes") or []:
        if not isinstance(volume, dict):
            continue
        types = set(volume.keys()) - {"name"}
        if any(t not in ALLOWED_VOLUME_TYPES for t in types):
            bad_volume = True
            break
    if bad_volume:
        reasons.append("restricted volume types")

    # runAsNonRoot (1.0+; user-namespace relaxation from 1.35)
    if not user_namespace_relax:
        pod_non_root = pod_sc.get("runAsNonRoot") is True
        bad_non_root = pod_sc.get("runAsNonRoot") is False
        for container in containers:
            sc = container.get("securityContext") or {}
            if "runAsNonRoot" in sc and sc.get("runAsNonRoot") is not None:
                if sc.get("runAsNonRoot") is False:
                    bad_non_root = True
            elif not pod_non_root:
                bad_non_root = True
        if bad_non_root:
            reasons.append("runAsNonRoot != true")

    # runAsUser (1.23+; user-namespace relaxation from 1.35)
    if version_minor >= 23 and not user_namespace_relax:
        if pod_sc.get("runAsUser") == 0 or any(
            (c.get("securityContext") or {}).get("runAsUser") == 0 for c in containers
        ):
            reasons.append("runAsUser=0")

    # seccompProfile_restricted (1.19+; windows exempt from 1.25)
    if version_minor >= 19 and not (windows and version_minor >= 25):
        pod_seccomp = pod_sc.get("seccompProfile")
        pod_seccomp_ok = _valid_seccomp(pod_seccomp)
        bad_seccomp = pod_seccomp is not None and not pod_seccomp_ok
        for container in containers:
            container_seccomp = (container.get("securityContext") or {}).get("seccompProfile")
            if container_seccomp is not None:
                if not _valid_seccomp(container_seccomp):
                    bad_seccomp = True
            elif not pod_seccomp_ok:
                bad_seccomp = True
        if bad_seccomp:
            reasons.append("seccompProfile")

    return reasons


def _policy_version(labels):
    """Return (minor version, API display string, problem or None)."""
    labels = labels or {}
    raw = labels.get("pod-security.kubernetes.io/enforce-version")
    if raw is None:
        return MAX_POLICY_MINOR, "latest", None
    if raw == "latest":
        return MAX_POLICY_MINOR, "latest", None
    match = re.fullmatch(r"v1\.([0-9]|[1-9][0-9]*)", str(raw))
    if not match:
        return MAX_POLICY_MINOR, "latest", f"invalid pod-security.kubernetes.io/enforce-version label {raw!r}"
    minor = int(match.group(1))
    return min(minor, MAX_POLICY_MINOR), raw, None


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


def _load_namespace_labels(path):
    if not path or not os.path.exists(path):
        return {}
    doc = json.load(open(path, encoding="utf-8"))
    labels = {}
    for item in doc.get("items") or []:
        meta = item.get("metadata") or {}
        name = meta.get("name") or ""
        if name:
            value = meta.get("labels") or {}
            labels[name] = value if isinstance(value, dict) else {}
    return labels


def _expected_warning_lines(namespace, pods, version_minor, policy_display):
    """Reconstruct the API server's EvaluatePodsInNamespace warning lines for all pods."""
    groups = {}
    for pod in pods:
        metadata = pod.get("metadata") or {}
        name = metadata.get("name") or ""
        reasons = restricted_violations(pod, version_minor)
        if not reasons:
            continue
        warning = ", ".join(reasons)
        group = groups.setdefault(warning, {"name": name, "count": 0})
        group["count"] += 1
        if name < group["name"]:
            group["name"] = name
    if not groups:
        return []
    lines = [f'existing pods in namespace "{namespace}" violate the new PodSecurity enforce level "restricted:{policy_display}"']
    for warning in sorted(groups):
        group = groups[warning]
        count = group["count"]
        if count == 1:
            lines.append(f"{group['name']}: {warning}")
        elif count == 2:
            lines.append(f"{group['name']} (and 1 other pod): {warning}")
        else:
            lines.append(f"{group['name']} (and {count - 1} other pods): {warning}")
    return lines


def parse(pods_file, namespaces_file, warnings_dir, raw_file, namespaces_metadata_file=None):
    doc = json.load(open(pods_file, encoding="utf-8"))
    pods = doc.get("items") or []
    all_by_ns = {}
    ambit_by_ns = {}
    for pod in pods:
        md = pod.get("metadata") or {}
        ns = md.get("namespace") or ""
        name = md.get("name") or ""
        all_by_ns.setdefault(ns, {})[name] = pod
        if is_ambit(md.get("labels")):
            ambit_by_ns.setdefault(ns, {})[name] = pod
    with open(namespaces_file, encoding="utf-8") as f:
        namespaces = [line.strip() for line in f if line.strip()]
    namespace_labels = _load_namespace_labels(namespaces_metadata_file)

    findings = {}
    problems = []
    checked = 0
    if not namespaces:
        problems.append("no namespaces to check")
    for ns in namespaces:
        version_minor, policy_display, version_problem = _policy_version(namespace_labels.get(ns, {}))
        if version_problem:
            problems.append(f"{ns}: {version_problem}")
        ns_all = all_by_ns.get(ns, {})
        ns_ambit = ambit_by_ns.get(ns, {})
        if not ns_all:
            problems.append(f"{ns}: no pods found in the namespace")
        for name, pod in sorted(ns_ambit.items()):
            checked += 1
            for rule in restricted_violations(pod, version_minor):
                findings[(ns, name, rule)] = {"namespace": ns, "pod": name, "rule": rule}

        expected_warnings = _expected_warning_lines(ns, list(ns_all.values()), version_minor, policy_display)
        expected_header = expected_warnings[0] if expected_warnings else None
        expected_pod_warnings = set(expected_warnings[1:])

        warn_file = os.path.join(warnings_dir, "warnings-" + ns + ".txt")
        if not os.path.exists(warn_file):
            problems.append(f"no API server warning output was captured for namespace {ns}")
            continue
        text = open(warn_file, encoding="utf-8", errors="replace").read()
        actual_header = None
        actual_pod_warnings = set()
        for raw_line in text.splitlines():
            line = raw_line.strip()
            if not line:
                continue
            match = re.match(r"(?i)^warning:\s*(.*)$", line)
            if not match:
                if re.match(r"(?i)^warning\s*:", line):
                    problems.append(f"{ns}: cannot parse API server warning line: {line}")
                continue
            message = match.group(1).strip()
            if not message:
                problems.append(f"{ns}: empty API server warning line")
                continue
            if message.startswith("existing pods in namespace "):
                actual_header = message
                continue
            if message.startswith("new PodSecurity enforce level only checked against"):
                problems.append(f"{ns}: API server could not check every pod: {message}")
                continue
            if message.startswith("failed to list pods"):
                problems.append(f"{ns}: API server failed to list pods: {message}")
                continue
            split = re.match(r"^(?P<prefix>[^:]+):\s*(?P<reasons>.+)$", message)
            if not split:
                problems.append(f"{ns}: cannot parse API server warning: {message}")
                continue
            prefix = split.group("prefix").strip()
            group = re.match(
                r"^(?P<name>[^()]+?)(?:\s+\(and\s+(?P<count>\d+)\s+other pods?\))?$", prefix
            )
            if not group:
                problems.append(f"{ns}: cannot parse API server warning pod name: {prefix}")
                continue
            if group.group("name").strip() not in ns_all:
                problems.append(
                    f"{ns}: API server warned for pod {group.group('name').strip()!r} that the evaluator did not check"
                )
            actual_pod_warnings.add(message)

        if expected_header is not None:
            if actual_header is None:
                problems.append(f"{ns}: API server reported no existing-pod warning header for violations")
            elif actual_header != expected_header:
                problems.append(
                    f"{ns}: API server header {actual_header!r} does not match the evaluator {expected_header!r}"
                )
        elif actual_header is not None:
            problems.append(f"{ns}: API server reported violations but the evaluator found none: {actual_header}")
        missing_warnings = sorted(expected_pod_warnings - actual_pod_warnings)
        extra_warnings = sorted(actual_pod_warnings - expected_pod_warnings)
        if missing_warnings or extra_warnings:
            if missing_warnings:
                problems.append(f"{ns}: API server did not warn as expected: {missing_warnings}")
            if extra_warnings:
                problems.append(f"{ns}: API server warned with results the evaluator did not find: {extra_warnings}")

    if checked == 0:
        problems.append("no Ambit pods were evaluated")

    raw = {
        "tool": "pod-security",
        "profile": "restricted",
        "namespaces": namespaces,
        "coverage": {
            "complete": not problems,
            "podsChecked": checked,
            "problems": problems,
        },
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
    if len(argv) in (6, 7) and argv[1] == "parse":
        parse(argv[2], argv[3], argv[4], argv[5], argv[6] if len(argv) == 7 else None)
        return 0
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))
