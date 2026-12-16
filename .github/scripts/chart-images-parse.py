#!/usr/bin/env python3
"""Parse rendered Helm manifests structurally (PyYAML) for chart-images.sh.

  chart-images-parse.py images FILE    every image: value anywhere in the manifests
  chart-images-parse.py runtime FILE   runtime images from container env (agentgateway, ToolHive)
  chart-images-parse.py console FILE   the image of the Deployment named ambit-console
"""

from __future__ import annotations

import re
import sys

import yaml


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


def collect_env(docs):
    env = {}

    def walk(node):
        if isinstance(node, dict):
            entries = node.get("env")
            if isinstance(entries, list):
                for entry in entries:
                    if isinstance(entry, dict) and isinstance(entry.get("name"), str) and "value" in entry and isinstance(entry.get("value"), str):
                        env[entry["name"]] = entry["value"]
            for value in node.values():
                walk(value)
        elif isinstance(node, list):
            for item in node:
                walk(item)

    for doc in docs:
        walk(doc)
    return env


def repo_tag(ref):
    repo, _, digest = ref.partition("@")
    if digest:
        return repo, None
    last = repo.rsplit("/", 1)[-1]
    if ":" in last:
        repo, tag = repo.rsplit(":", 1)
        return repo, tag
    return repo, None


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


def main(argv):
    if len(argv) != 3 or argv[1] not in ("images", "runtime", "console"):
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

    env = collect_env(docs)
    runtime = []
    if env.get("AGW_PROXY_IMAGE_REPOSITORY"):
        registry = env.get("AGW_PROXY_IMAGE_REGISTRY", "")
        repository = env["AGW_PROXY_IMAGE_REPOSITORY"]
        tag = env.get("AGW_PROXY_IMAGE_TAG", "")
        controller = next((r for r in images if repo_tag(r)[0].rsplit("/", 1)[-1] == "controller"), "")
        if not registry:
            first = controller.split("/", 1)[0]
            if "/" in controller and ("." in first or ":" in first):
                registry = first
        if not tag and controller:
            tag = repo_tag(controller)[1] or ""
        if not tag:
            print("chart-images-parse: cannot determine the agentgateway data plane tag", file=sys.stderr)
            return 1
        runtime.append((registry + "/" if registry else "") + repository + ":" + tag)
    for key in ("TOOLHIVE_RUNNER_IMAGE", "VMCP_IMAGE", "TOOLHIVE_REGISTRY_API_IMAGE"):
        if env.get(key):
            runtime.append(env[key])
    for ref in runtime:
        if not re.match(r"^\S+$", ref):
            print(f"chart-images-parse: invalid runtime image reference {ref!r}", file=sys.stderr)
            return 1
        print(ref)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
