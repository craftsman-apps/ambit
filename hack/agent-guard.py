"""Decides whether a tool call may run. Reads the PreToolUse JSON on stdin; exit 2 plus a reason refuses it.

It reads the command text only (it never runs anything), so it is a guard against mistakes by agents, not a sandbox:
a command that builds its target at run time (host=local; port=8080; curl $host:$port) is not seen.
"""
import json
import os
import re
import shlex
import sys

# Hosts: localhost, 127.x, 0.0.0.0, *.localtest.me, any IPv6 literal (::1, ::ffff:127.0.0.1, ...), each with an
# optional trailing dot. Ports: 8080 and 8443 (leading zeros allowed).
HOST = r"(?:(?:[a-z0-9-]+\.)*localtest\.me|localhost|127(?:\.\d+){3}|0\.0\.0\.0|\[[0-9a-f:.]+\])\.?"
ADDRESS = re.compile(r"(?:(?<=//)|(?<![a-z0-9./-]))" + HOST + r":0*(?:8080|8443)(?!\d)")
CLUSTER_CLIENTS = {"kubectl", "helm", "k9s", "stern", "ambit"}
# Subcommands that never contact a cluster.
OFFLINE = {
    "kubectl": {"config", "help", "completion", "kustomize", "options", "plugin"},
    "helm": {"template", "lint", "package", "create", "version", "repo", "dependency", "dep", "pull", "show", "push",
             "registry", "plugin", "env", "completion", "help", "verify", "search"},
    "ambit": {"help", "version", "completion"},
}
# First words that only read or write files and text, so an address in their arguments is only text.
TEXT_ONLY = {"grep", "egrep", "fgrep", "rg", "cat", "head", "tail", "sed", "awk", "less", "more", "ls", "find", "wc",
             "diff", "echo", "printf", "git", "gh", "jq", "yq", "sort", "uniq", "cut", "tr", "tee", "cp", "mv", "rm",
             "mkdir", "touch", "test", "[", "[[", "cd", "true", "false", "which", "type", "man", "tar", "stat", "file",
             "ag", "bat", "codex", "claude", "orca", "unset", "read", "sleep", "date", "pwd", "basename", "dirname", "realpath", "sha256sum", "shasum", "md5", "comm"}
WRAPPERS = {"sudo", "env", "time", "command", "exec", "nohup", "xargs", "timeout", "nice", "lockf", "flock", "builtin"}
SHELLS = {"sh", "bash", "zsh", "dash", "eval", "source", "."}
MAKE_CLUSTER = {"install", "image", "kind-up", "kind-down", "test", "test-ui", "uninstall", "verify-upgrade",
                "restore-pins", "install-crds", "preset-live", "contracts", "argocd", "metrics-server"}
CLUSTER_SCRIPT = re.compile(r"(?:^|/)test/(?:step[0-9a-z]*|quickstart|cli-[a-z]+|bench|chart|alerts|contracts|keys-scale)\.sh$")
SPLIT = re.compile(r"\n|;|&&|\|\||\||&|\(|\)|`|\$\(")
OWN_KUBECONFIG = re.compile(r"""KUBECONFIG=(["']?)([^\s"';&|]+)""")


REQUEST_REASON = ("it may send a request to localhost, 127.0.0.1 or *.localtest.me on port 8080 or 8443, "
                  "the address of the maintainer's own Ambit")


class Refuse(Exception):
    pass


def own_kubeconfig_value(value):
    """True when a KUBECONFIG value is set and no path in it is the default ~/.kube/config."""
    parts = [p for p in value.split(":") if p]
    return bool(parts) and not any(p.rstrip("/").endswith(".kube/config") for p in parts)


def check_segment(seg, full, depth):
    try:
        words = shlex.split(seg, comments=False, posix=True)
    except ValueError:
        words = seg.split()
    env = {}
    while words and re.match(r"^[A-Za-z_][A-Za-z0-9_]*=", words[0]):
        k, _, v = words.pop(0).partition("=")
        env[k] = v
    # Wrappers: skip them (and their own arguments) to find the real command.
    while words and os.path.basename(words[0]) in WRAPPERS:
        w = os.path.basename(words.pop(0))
        while words and (words[0].startswith("-") or re.match(r"^[A-Za-z_][A-Za-z0-9_]*=", words[0])):
            words.pop(0)
        if w in ("timeout", "lockf", "flock") and words:
            words.pop(0)  # the duration or the lock file
    env_text = " ".join(f"{k}={v}" for k, v in env.items()).lower()
    if not words:
        if ADDRESS.search(env_text):  # `BASE=http://localhost:8080` for a later curl
            raise Refuse(REQUEST_REASON)
        return
    cmd = os.path.basename(words[0])
    args = words[1:]
    text = " ".join(words)

    if cmd in SHELLS:
        if depth < 4:
            inner = re.sub(r"""["']""", ";", seg[seg.index(words[0]) + len(words[0]):])
            check_command(inner, full, depth + 1)
        return
    if cmd not in TEXT_ONLY and "kind-ambit" in (text + " " + env_text).lower():
        raise Refuse("it uses the context kind-ambit, the maintainer's own cluster")
    if cmd == "make":
        targets = {a for a in args if not a.startswith("-") and "=" not in a}
        if targets & MAKE_CLUSTER:
            need_own_kubeconfig(cmd, args, env, full)
        return
    if CLUSTER_SCRIPT.search(words[0]):  # `bash test/step5.sh` reaches here through the SHELLS branch
        need_own_kubeconfig(cmd, args, env, full)
        return
    if cmd == "kind":
        if re.search(r"(?:--name[= ]|-n[= ]?)\s*ambit(?![\w-])", " ".join(args)):
            raise Refuse("it names the kind cluster ambit, the maintainer's own cluster")
        return
    if cmd in CLUSTER_CLIENTS:
        sub = next((a for a in args if not a.startswith("-")), "")
        if sub in OFFLINE.get(cmd, set()):
            return
        if cmd == "kubectl" and sub == "version" and "--client" in args:
            return
        if any(a in ("--help", "-h") for a in args):
            return
        need_own_kubeconfig(cmd, args, env, full)
        return
    if cmd in ("docker", "podman", "nerdctl"):
        if re.search(r"\bambit-(?:control-plane|worker\d*)\b", text) and any(
                a in ("exec", "stop", "rm", "kill", "restart", "pause", "cp", "update", "rename") for a in args):
            raise Refuse("it changes or enters a node container of the maintainer's own cluster (ambit-control-plane)")
        return
    if cmd not in TEXT_ONLY and ADDRESS.search(text.lower() + " " + env_text):
        raise Refuse(REQUEST_REASON)


def need_own_kubeconfig(cmd, args, env, full):
    flag = next((a.split("=", 1)[1] for a in args if a.startswith("--kubeconfig=")), None)
    if flag is None and "--kubeconfig" in args:
        i = args.index("--kubeconfig")
        flag = args[i + 1] if i + 1 < len(args) else ""
    candidates = [flag, env.get("KUBECONFIG"), os.environ.get("KUBECONFIG")]
    candidates += [m.group(2) for m in OWN_KUBECONFIG.finditer(full)]
    if any(c and own_kubeconfig_value(c) for c in candidates):
        return
    raise Refuse(f"`{cmd}` has no KUBECONFIG of its own, so it would use the default kubeconfig, which can point "
                 "to the maintainer's cluster. Set KUBECONFIG=<your own file> (or pass --kubeconfig)")


def check_command(command, full=None, depth=0):
    full = command if full is None else full
    for seg in SPLIT.split(command):
        seg = seg.strip()
        if seg:
            check_segment(seg, full, depth)


def main():
    try:
        data = json.load(sys.stdin)
    except ValueError:
        print("agent-guard: cannot read the hook input; refused.", file=sys.stderr)
        sys.exit(2)
    tool = data.get("tool_name", "")
    inp = data.get("tool_input") or {}
    try:
        if tool == "Bash":
            check_command(inp.get("command", ""))
        elif ADDRESS.search(json.dumps(inp).lower()) or re.search(r"kind-ambit", json.dumps(inp).lower()):
            raise Refuse(f"the {tool} call targets the maintainer's own Ambit (port 8080 or 8443, or kind-ambit)")
    except Refuse as e:
        print(f"agent-guard: refused, because {e}. Workers must use their own kind cluster with their own "
              "KUBECONFIG and never the owner's cluster `ambit`. See docs/maintainers/agent-guard.md.", file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
