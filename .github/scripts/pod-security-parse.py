#!/usr/bin/env python3
"""Helpers for pod-security.sh: find namespaces with Ambit pods, evaluate every Ambit pod
against the Kubernetes Pod Security "restricted" policy, and check the API server's coverage.

  pod-security-parse.py discover <pods.json> <namespaces.txt>
  pod-security-parse.py parse <pods.json> <namespaces.txt> <warnings-dir> <raw.json>

The restricted checks match k8s.io/pod-security-admission/policy (Kubernetes 1.37 latest),
including the baseline checks part of the restricted profile, and produce the API server's
ForbiddenReason strings. The API server's `kubectl label --dry-run=server` warnings are still
required: a partial-check warning, a pod-list failure, a missing warning file, or a warning for
an Ambit pod that disagrees with the evaluator marks the coverage incomplete.
"""

from __future__ import annotations

import json
import os
import re
import sys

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
ALLOWED_SYSCTLS = {
    "kernel.shm_rmid_forced",
    "net.ipv4.ip_local_port_range",
    "net.ipv4.tcp_syncookies",
    "net.ipv4.ping_group_range",
    "net.ipv4.ip_unprivileged_port_start",
    "net.ipv4.ip_local_reserved_ports",
    "net.ipv4.tcp_keepalive_time",
    "net.ipv4.tcp_fin_timeout",
    "net.ipv4.tcp_keepalive_intvl",
    "net.ipv4.tcp_keepalive_probes",
    "net.ipv4.tcp_rmem",
    "net.ipv4.tcp_wmem",
    "net.ipv4.tcp_slow_start_after_idle",
    "net.ipv4.tcp_notsent_lowat",
}
ALLOWED_SELINUX_TYPES = {"", "container_t", "container_init_t", "container_kvm_t", "container_engine_t"}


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


def restricted_violations(pod):
    """Return the sorted ForbiddenReason strings that the restricted profile reports for pod."""
    spec = pod.get("spec") or {}
    metadata = pod.get("metadata") or {}
    pod_sc = spec.get("securityContext") or {}
    containers = _containers(pod)
    windows = ((spec.get("os") or {}).get("name")) == "windows"
    host_users = spec.get("hostUsers") is False
    reasons = set()

    # appArmorProfile (baseline)
    bad_values = []
    bad_armor = False
    pod_armor = pod_sc.get("appArmorProfile")
    if isinstance(pod_armor, dict) and pod_armor.get("type") not in ("RuntimeDefault", "Localhost"):
        bad_armor = True
        bad_values.append(pod_armor.get("type"))
    for container in containers:
        armor = (container.get("securityContext") or {}).get("appArmorProfile")
        if isinstance(armor, dict) and armor.get("type") not in ("RuntimeDefault", "Localhost"):
            bad_armor = True
            bad_values.append(armor.get("type"))
    prefix = "container.apparmor.security.beta.kubernetes.io/"
    for key, value in (metadata.get("annotations") or {}).items():
        if key.startswith(prefix) and not (
            value == "" or value == "runtime/default" or str(value).startswith("localhost/")
        ):
            bad_armor = True
            bad_values.append(f"{key}={value}")
    if bad_armor:
        plural = len(bad_values) != 1
        reasons.add("forbidden AppArmor profiles" if plural else "forbidden AppArmor profile")

    # allowPrivilegeEscalation (restricted)
    if not windows:
        if any((c.get("securityContext") or {}).get("allowPrivilegeEscalation") is not False for c in containers):
            reasons.add("allowPrivilegeEscalation != false")

    # capabilities (restricted)
    if not windows:
        bad_caps = False
        for container in containers:
            caps = (container.get("securityContext") or {}).get("capabilities") or {}
            if "ALL" not in (caps.get("drop") or []):
                bad_caps = True
            if any(cap != "NET_BIND_SERVICE" for cap in caps.get("add") or []):
                bad_caps = True
        if bad_caps:
            reasons.add("unrestricted capabilities")

    # hostNamespaces (baseline)
    if spec.get("hostNetwork") or spec.get("hostPID") or spec.get("hostIPC"):
        reasons.add("host namespaces")

    # hostPorts (baseline)
    if any(
        (port.get("hostPort") or 0) != 0
        for container in containers
        for port in container.get("ports") or []
    ):
        reasons.add("hostPort")

    # probe or lifecycle host (baseline, 1.34+)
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
        reasons.add("probe or lifecycle host")

    # privileged (baseline)
    if any((c.get("securityContext") or {}).get("privileged") is True for c in containers):
        reasons.add("privileged")

    # procMount (restricted, unconditional in the restricted profile)
    if any(
        (c.get("securityContext") or {}).get("procMount") not in (None, "", "Default")
        for c in containers
    ):
        reasons.add("procMount")

    # runAsNonRoot (restricted, relaxed only by hostUsers: false)
    if not host_users:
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
            reasons.add("runAsNonRoot != true")

    # runAsUser (restricted, relaxed only by hostUsers: false)
    if not host_users:
        if pod_sc.get("runAsUser") == 0 or any(
            (c.get("securityContext") or {}).get("runAsUser") == 0 for c in containers
        ):
            reasons.add("runAsUser=0")

    # seccompProfile (restricted)
    if not windows:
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
            reasons.add("seccompProfile")

    # seLinuxOptions (baseline)
    bad_selinux = False

    def selinux_bad(options):
        if not isinstance(options, dict):
            return False
        if options.get("type", "") not in ALLOWED_SELINUX_TYPES:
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
        reasons.add("seLinuxOptions")

    # restricted volume types (restricted; replaces hostPath volumes)
    for volume in spec.get("volumes") or []:
        if not isinstance(volume, dict):
            continue
        types = set(volume.keys()) - {"name"}
        if any(t not in ALLOWED_VOLUME_TYPES for t in types):
            reasons.add("restricted volume types")
            break

    # sysctls (baseline, 1.37)
    for sysctl in pod_sc.get("sysctls") or []:
        if isinstance(sysctl, dict) and sysctl.get("name") not in ALLOWED_SYSCTLS:
            reasons.add("forbidden sysctls")
            break

    # windowsHostProcess (baseline)
    win = pod_sc.get("windowsOptions") or {}
    if win.get("hostProcess") is True or any(
        (((c.get("securityContext") or {}).get("windowsOptions") or {}).get("hostProcess") is True)
        for c in containers
    ):
        reasons.add("hostProcess")

    return sorted(reasons)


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
    for pod in pods:
        md = pod.get("metadata") or {}
        ns = md.get("namespace") or ""
        name = md.get("name") or ""
        if is_ambit(md.get("labels")):
            by_ns.setdefault(ns, {})[name] = pod
    with open(namespaces_file, encoding="utf-8") as f:
        namespaces = [line.strip() for line in f if line.strip()]

    findings = {}
    problems = []
    checked = 0
    for ns in namespaces:
        ns_pods = by_ns.get(ns, {})
        evaluated = {}
        for name, pod in sorted(ns_pods.items()):
            checked += 1
            evaluated[name] = restricted_violations(pod)
            for rule in evaluated[name]:
                findings[(ns, name, rule)] = {"namespace": ns, "pod": name, "rule": rule}

        warn_file = os.path.join(warnings_dir, "warnings-" + ns + ".txt")
        if not os.path.exists(warn_file):
            problems.append(f"no API server warning output was captured for namespace {ns}")
            continue
        text = open(warn_file, encoding="utf-8", errors="replace").read()
        for line in text.splitlines():
            line = line.strip()
            match = re.match(r"(?i)^warning:\s*(.*)$", line)
            if not match:
                continue
            message = match.group(1).strip()
            if message.startswith("existing pods in namespace "):
                continue
            if message.startswith("new PodSecurity enforce level only checked against"):
                problems.append(f"{ns}: API server could not check every pod: {message}")
                continue
            if message.startswith("failed to list pods"):
                problems.append(f"{ns}: API server failed to list pods: {message}")
                continue
            split = re.match(r"^(?P<prefix>[^:]+):\s*(?P<reasons>.+)$", message)
            if not split:
                continue
            prefix = split.group("prefix").strip()
            rules = {r.strip() for r in split.group("reasons").split(", ") if r.strip()}
            group = re.match(
                r"^(?P<name>[^()]+?)(?:\s+\(and\s+(?P<count>\d+)\s+other pods?\))?$", prefix
            )
            if not group:
                continue
            base = group.group("name").strip()
            if base in evaluated and evaluated[base] != sorted(rules):
                problems.append(
                    f"{ns}/{base}: API server warned {sorted(rules)} but the evaluator found {evaluated[base]}"
                )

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
    if len(argv) == 6 and argv[1] == "parse":
        parse(argv[2], argv[3], argv[4], argv[5])
        return 0
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))
