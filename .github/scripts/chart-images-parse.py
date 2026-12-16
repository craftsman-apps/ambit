#!/usr/bin/env python3
"""Parse rendered Helm manifests structurally (PyYAML) for chart-images.sh and the scan workflow.

  chart-images-parse.py images FILE      every image: value anywhere in the manifests
  chart-images-parse.py runtime FILE     runtime images from the controller/operator containers
  chart-images-parse.py console FILE     the image of the Deployment named ambit-console
  chart-images-parse.py resources FILE   JSON list of resources Kubescape reports on
"""

from __future__ import annotations

import json
import re
import sys

import yaml

# The resource kinds Kubescape includes in its report resources list.
KUBESCAPE_RESOURCE_KINDS = {
    "Deployment",
    "StatefulSet",
    "DaemonSet",
    "Job",
    "CronJob",
    "Pod",
    "ServiceAccount",
    "ConfigMap",
    "NetworkPolicy",
    "Namespace",
}


def load_documents(path):
    with open(path, encoding="utf-8") as f:
        docs = [d for d in yaml.safe_load_all(f) if d is not None]
    if not docs:
        raise ValueError("no YAML documents")
    return docs


def walk_images(node, out):
    if isinstance(node, dict):
        for key, value in node.items():
            if key == "image" and isinstance(value, str) and value.strip():
                out.append(value.strip())
            else:
                walk_images(value, out)
    elif isinstance(node, list):
        for item in node:
            walk_images(item, out)


def collect_images(docs):
    out = []
    for doc in docs:
        walk_images(doc, out)
    return out


def _container_env(container):
    env = {}
    entries = container.get("env")
    if isinstance(entries, list):
        for entry in entries:
            if (
                isinstance(entry, dict)
                and isinstance(entry.get("name"), str)
                and "value" in entry
                and isinstance(entry.get("value"), str)
            ):
                env[entry["name"]] = entry["value"]
    return env


def deployments_with_containers(docs):
    """Yield {name, labels, containers: {container_name: {image, env}}} for each Deployment."""
    for doc in docs:
        if not isinstance(doc, dict) or doc.get("kind") != "Deployment":
            continue
        meta = doc.get("metadata") or {}
        labels = meta.get("labels") or {}
        if not isinstance(labels, dict):
            labels = {}
        spec = doc.get("spec") or {}
        pod_spec = ((spec.get("template") or {}).get("spec")) or {}
        containers = {}
        for container in pod_spec.get("containers") or []:
            if not isinstance(container, dict) or not isinstance(container.get("name"), str):
                continue
            image = container.get("image")
            containers[container["name"]] = {
                "image": image.strip() if isinstance(image, str) else "",
                "env": _container_env(container),
            }
        yield {
            "name": meta.get("name") or "",
            "labels": labels,
            "containers": containers,
        }


def _find_container(deployments, label_name, container_name):
    candidates = []
    for deployment in deployments:
        if deployment["labels"].get("app.kubernetes.io/name") == label_name:
            container = deployment["containers"].get(container_name)
            if container is not None:
                candidates.append(container)
    if len(candidates) != 1:
        return None
    return candidates[0]


def _ref_parts(ref):
    """Return (repository without tag, tag or None) for an image reference, digest allowed."""
    repo_part, _, _digest = ref.partition("@")
    last = repo_part.rsplit("/", 1)[-1]
    if ":" in last:
        repo, tag = repo_part.rsplit(":", 1)
        return repo, tag
    return repo_part, None


def _tag_without_digest(tag):
    if not tag:
        return ""
    return tag.split("@", 1)[0]


def runtime_refs(docs, images):
    deployments = list(deployments_with_containers(docs))
    runtime = []

    controller = _find_container(deployments, "agentgateway", "controller")
    if controller is not None:
        env = controller["env"]
        if env.get("AGW_PROXY_IMAGE_REPOSITORY"):
            registry = env.get("AGW_PROXY_IMAGE_REGISTRY", "")
            repository = env["AGW_PROXY_IMAGE_REPOSITORY"]
            tag = env.get("AGW_PROXY_IMAGE_TAG", "")
            if not registry:
                controller_repo, _ = _ref_parts(controller["image"])
                first = controller_repo.split("/", 1)[0]
                if "/" in controller_repo and ("." in first or ":" in first):
                    registry = first
            if not tag:
                controller_repo, controller_tag = _ref_parts(controller["image"])
                if controller_tag:
                    tag = _tag_without_digest(controller_tag)
                else:
                    for ref in images:
                        repo, ref_tag = _ref_parts(ref)
                        if repo == controller_repo and ref_tag:
                            tag = _tag_without_digest(ref_tag)
                            break
            if not tag:
                print("chart-images-parse: cannot determine the agentgateway data plane tag", file=sys.stderr)
                return None
            runtime.append((registry + "/" if registry else "") + repository + ":" + tag)

    operator = _find_container(deployments, "toolhive-operator", "manager")
    env = operator["env"] if operator is not None else {}
    for key in ("TOOLHIVE_RUNNER_IMAGE", "VMCP_IMAGE", "TOOLHIVE_REGISTRY_API_IMAGE"):
        if env.get(key):
            runtime.append(env[key])

    for ref in runtime:
        if not re.match(r"^\S+$", ref):
            print(f"chart-images-parse: invalid runtime image reference {ref!r}", file=sys.stderr)
            return None
    return runtime


def console_image(docs):
    for doc in docs:
        if not isinstance(doc, dict):
            continue
        if doc.get("kind") == "Deployment" and ((doc.get("metadata") or {}).get("name") == "ambit-console"):
            for container in (((doc.get("spec") or {}).get("template") or {}).get("spec") or {}).get("containers") or []:
                image = container.get("image")
                if isinstance(image, str) and image.strip():
                    return image.strip()
    return None


def resources(docs):
    out = []
    for doc in docs:
        if not isinstance(doc, dict):
            continue
        kind = doc.get("kind")
        if kind not in KUBESCAPE_RESOURCE_KINDS:
            continue
        meta = doc.get("metadata") or {}
        if not isinstance(meta, dict):
            meta = {}
        name = meta.get("name")
        if not isinstance(name, str) or not name:
            continue
        namespace = meta.get("namespace") or ""
        out.append({"kind": kind, "name": name, "namespace": str(namespace)})
    return sorted(out, key=lambda x: (x["kind"], x["namespace"], x["name"]))


def main(argv):
    modes = ("images", "runtime", "console", "resources")
    if len(argv) != 3 or argv[1] not in modes:
        print(__doc__, file=sys.stderr)
        return 2
    mode, path = argv[1], argv[2]
    try:
        docs = load_documents(path)
    except Exception as err:  # noqa: BLE001
        print(f"chart-images-parse: {path}: {err}", file=sys.stderr)
        return 1
    images = collect_images(docs)
    if mode == "images":
        for ref in images:
            print(ref)
        return 0
    if mode == "console":
        ref = console_image(docs)
        if not ref:
            print(f"chart-images-parse: no ambit-console Deployment image in {path}", file=sys.stderr)
            return 1
        print(ref)
        return 0
    if mode == "resources":
        print(json.dumps(resources(docs), indent=2, sort_keys=True))
        return 0
    runtime = runtime_refs(docs, images)
    if runtime is None:
        return 1
    for ref in runtime:
        print(ref)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
