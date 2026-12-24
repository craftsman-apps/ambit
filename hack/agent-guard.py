"""Decides whether a tool call may run. Reads the PreToolUse JSON on stdin; exit 2 plus a reason refuses it.

It reads the command text only (it never runs anything), so it is a guard against mistakes by agents, not a sandbox.
It follows quotes (a separator inside quotes is text), heredocs (the body is text unless a shell reads it), simple
variables (host=localhost; port=8080; curl $host:$port), `env -i` / `env -u`, and numeric addresses (2130706433).
A target built any other way (a command substitution, a file the command reads) is not seen.
"""
import json
import os
import re
import shlex
import sys

# Hosts: localhost, 127.x, 0.0.0.0, *.localtest.me, any IPv6 literal (::1, ::ffff:127.0.0.1, ...), each with an
# optional trailing dot. Ports: 8080 and 8443 (leading zeros allowed).
HOST = (r"(?:(?:[a-z0-9-]+\.)*localtest\.me|localhost|127(?:\.\d+){1,3}|(?:0x0*7f|0+177)(?:\.(?:0x[0-9a-f]+|\d+)){1,3}"
        r"|0\.0\.0\.0|\[[0-9a-f:.]+\])\.?")
ADDRESS = re.compile(r"(?:(?<=//)|(?<![a-z0-9./-]))" + HOST + r"(?::|\s+)0*(?:8080|8443)(?!\d)")  # `nc localhost 8080` too
# An address written as one number: 2130706433, 0x7f000001, 017700000001 (all 127.0.0.1), and any other 127.x.x.x.
NUMERIC = re.compile(r"(?:(?<=//)|(?<![a-z0-9./-]))(0x[0-9a-f]{1,8}|0[0-7]{1,11}|[1-9]\d{9})\.?(?::|\s+)0*(?:8080|8443)(?!\d)")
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
CLUSTER_SCRIPT = re.compile(r"(?:^|/)test/[a-z0-9-]+\.sh$")  # every script in test/ (not the *_test.sh unit tests)
HEREDOC = re.compile(r"<<(-?)\s*(['\"]?)([A-Za-z_][\w-]*)\2")
SHELL_WORD = re.compile(r"(?:^|[\s|;&(`])(?:sh|bash|zsh|dash|eval|source)(?:\s|$)")  # a heredoc on such a line is run
UNSET_KUBECONFIG = re.compile(r"\bunset\s+(?:-\w+\s+)*KUBECONFIG\b")
ASSIGN = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*=")
OWN_KUBECONFIG = re.compile(r"""\bexport\s+KUBECONFIG=(["']?)([^\s"';&|]+)""")


REQUEST_REASON = ("it may send a request to localhost, 127.0.0.1 or *.localtest.me on port 8080 or 8443, "
                  "the address of the maintainer's own Ambit")


class Refuse(Exception):
    pass


def own_kubeconfig_value(value):
    """True when a KUBECONFIG value is set and no path in it is the default file, ~/.kube/config."""
    home = os.path.expanduser("~")
    default = os.path.join(home, ".kube", "config")
    parts = [os.path.normpath(re.sub(r"^(?:~|\$HOME|\$\{HOME\})(?=/|$)", home, p)) for p in value.split(":") if p]
    return bool(parts) and default not in parts


def has_address(text):
    """True when the (lower-case) text names the maintainer's console: a host and port 8080 or 8443."""
    if ADDRESS.search(text):
        return True
    for m in NUMERIC.finditer(text):
        w = m.group(1)
        try:
            n = int(w, 16) if w.startswith("0x") else int(w, 8) if w.startswith("0") else int(w)
        except ValueError:
            continue
        if 127 << 24 <= n < 128 << 24:
            return True
    return False


def expand(word, known):
    """Replace $name and ${name} by the value that an earlier part of the command gave it."""
    for _ in range(3):
        new = re.sub(r"\$\{(\w+)\}|\$(\w+)", lambda m: known.get(m.group(1) or m.group(2), m.group(0)), word)
        if new == word:
            break
        word = new
    return word


def split_command(command):
    """Split a command line at ; & | newline ( ) ` $( outside quotes. Returns (segments, heredocs): each heredoc is
    (the line that starts it, its body, first, end): the segments first..end-1 are the ones on that line from the `<<` on. A double quote still splits at $( and `, because those run."""
    segs, heredocs, buf, stack, pending = [], [], [], ["top"], []
    n, i, line_start = len(command), 0, 0

    def emit():
        segs.append("".join(buf))
        buf.clear()

    while i < n:
        c, mode = command[i], stack[-1]
        if mode == "sq":
            buf.append(c)
            if c == "'":
                stack.pop()
        elif c == "\\" and i + 1 < n:
            buf.append(command[i:i + 2])
            i += 1
        elif mode == "dq":
            if c == "$" and command[i + 1:i + 2] == "(":
                emit()
                stack.append("sub")
                i += 1
            elif c == "`":
                emit()
            else:
                buf.append(c)
                if c == '"':
                    stack.pop()
        elif c == "'":
            buf.append(c)
            stack.append("sq")
        elif c == '"':
            buf.append(c)
            stack.append("dq")
        elif c == "$" and command[i + 1:i + 2] == "(":
            emit()
            stack.append("sub")
            i += 1
        elif c in "`(;&|":
            emit()
        elif c == ")":
            emit()
            if mode == "sub":
                stack.pop()
        elif c == "\n":
            emit()
            if pending:
                line, pos = command[line_start:i], i + 1
                for word, strip, first in pending:
                    body = []
                    while pos < n:
                        eol = command.find("\n", pos)
                        eol = n if eol < 0 else eol
                        text = command[pos:eol]
                        pos = eol + 1
                        if (text.lstrip("\t") if strip else text) == word:
                            break
                        body.append(text)
                    heredocs.append((line, "\n".join(body), first, len(segs)))
                pending.clear()
                i = pos - 1
            line_start = i + 1
        elif c == "<" and command.startswith("<<", i) and not command.startswith("<<<", i) and (m := HEREDOC.match(command, i)):
            pending.append((m.group(3), m.group(1) == "-", len(segs)))
            i = m.end() - 1
        else:
            buf.append(c)
        i += 1
    emit()
    return segs, heredocs


def check_segment(seg, full, depth, known, inherit=None, shells=None):
    """`inherit` is (env, clean, unset) of a shell that runs this segment: `KUBECONFIG=f bash -c 'kubectl ...'`.
    `shells` collects (env, clean, unset) of each shell this segment starts, for a heredoc that it reads."""
    try:
        words = shlex.split(seg, comments=False, posix=True)
    except ValueError:
        words = seg.split()
    words = [expand(w, known) for w in words]
    env, clean, unset = ({}, False, set()) if inherit is None else (dict(inherit[0]), inherit[1], set(inherit[2]))
    # clean: `env -i`, the command does not inherit the environment. unset: `env -u NAME`.
    while words and ASSIGN.match(words[0]):
        k, _, v = words.pop(0).partition("=")
        env[k] = v
        unset.discard(k)
    while words and re.match(r"^\d*[<>]", words[0]):  # a leading redirection: `>/dev/null kubectl ...`
        redirect = words.pop(0)
        if re.fullmatch(r"\d*(?:>>?|<)", redirect) and words:
            words.pop(0)
    # Wrappers: skip them (and their own arguments) to find the real command.
    while words and os.path.basename(words[0]) in WRAPPERS:
        w = os.path.basename(words.pop(0))
        while words and (words[0].startswith("-") or ASSIGN.match(words[0])):
            a = words.pop(0)
            if ASSIGN.match(a):
                k, _, v = a.partition("=")
                env[k] = v
                unset.discard(k)
            elif w == "env":
                if a in ("-i", "--ignore-environment", "-"):
                    env.clear()
                    clean = True
                elif a in ("-u", "--unset") and words:
                    unset.add(words.pop(0))
                elif a.startswith("--unset="):
                    unset.add(a.partition("=")[2])
                elif a in ("-C", "--chdir") and words:
                    words.pop(0)
                elif a in ("-S", "--split-string") and words:  # the value is a command line
                    words[0:1] = [expand(x, known) for x in shlex.split(words[0])]
            elif a in ("-k", "-s", "-u", "-n", "-t", "-w") and w in ("timeout", "sudo", "nice", "flock"):
                words and words.pop(0)  # the value of an option
            elif w == "lockf" and re.fullmatch(r"-[knsw]*(?:t.*)?", a):
                # lockf's flags -k, -n, -s and -w take no value; -t takes the timeout (the next word when it stands alone)
                if a.endswith("t") and words:
                    words.pop(0)
        if w in ("timeout", "lockf", "flock") and words:
            words.pop(0)  # the duration or the lock file
    for k in unset:
        env.pop(k, None)
    env_text = " ".join(f"{k}={v}" for k, v in env.items()).lower()
    if not words:
        if has_address(env_text):  # `BASE=http://localhost:8080` for a later curl
            raise Refuse(REQUEST_REASON)
        known.update(env)  # `host=localhost`: a later `curl $host:8080` is checked with the value
        return
    cmd = os.path.basename(words[0])
    args = words[1:]
    text = " ".join(words)
    if cmd in ("export", "declare", "typeset", "readonly", "local"):
        known.update(a.partition("=")[::2] for a in args if ASSIGN.match(a))

    if cmd in SHELLS:
        if depth < 4:
            script = next((args[i + 1] for i, a in enumerate(args[:-1]) if re.fullmatch(r"-[a-z]*c[a-z]*", a)), None)
            if cmd == "eval":
                script = " ".join(args)
            if script is None:  # `bash test/step5.sh`, `source file`: the name is checked as a command
                at = seg.find(words[0])
                script = re.sub(r"""["']""", ";", seg[at + len(words[0]):] if at >= 0 else seg)
            if shells is not None:
                shells.append((dict(env), clean, set(unset)))
            check_command(script, full, depth + 1, known, shell_env((env, clean, unset), script))
        return
    if cmd not in TEXT_ONLY and re.search(r"kind-ambit(?![\w-])", (text + " " + env_text).lower()):
        raise Refuse("it uses the context kind-ambit, the maintainer's own cluster")
    if cmd == "find" and ("-exec" in args or "-execdir" in args):
        i = max(args.index(a) for a in ("-exec", "-execdir") if a in args)
        check_segment(" ".join(shlex.quote(a) for a in args[i + 1:] if a not in (";", "+", "{}")), full, depth + 1, known)
        return
    if cmd not in TEXT_ONLY and has_address(text.lower() + " " + env_text):
        raise Refuse(REQUEST_REASON)
    if cmd == "make":
        targets = {a for a in args if not a.startswith("-") and "=" not in a}
        if targets & MAKE_CLUSTER:
            need_own_kubeconfig(cmd, args, env, full, clean, unset)
            own = [a.split("=", 1)[1] for a in args if a.startswith("KIND_CLUSTER=")] + [env.get("KIND_CLUSTER", "")]
            own += [m.group(1) for m in re.finditer(r"\bKIND_CLUSTER=([^\s\"';&|]+)", full)]
            if not any(o and o != "ambit" for o in own):
                raise Refuse(f"`make {' '.join(sorted(targets))}` uses the kind cluster ambit unless KIND_CLUSTER is set "
                             "to another name")
        return
    if CLUSTER_SCRIPT.search(words[0]):  # `bash test/step5.sh` reaches here through the SHELLS branch
        need_own_kubeconfig(cmd, args, env, full, clean, unset)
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
        if args in (["--help"], ["-h"]):
            return
        need_own_kubeconfig(cmd, args, env, full, clean, unset)
        return
    if cmd in ("docker", "podman", "nerdctl"):
        if re.search(r"\bambit-(?:control-plane|worker\d*)\b", text) and any(
                a in ("exec", "stop", "rm", "kill", "restart", "pause", "unpause", "cp", "update", "rename") for a in args):
            raise Refuse("it changes or enters a node container of the maintainer's own cluster (ambit-control-plane)")
        return


def need_own_kubeconfig(cmd, args, env, full, clean=False, unset=()):
    flag = next((a.split("=", 1)[1] for a in args if a.startswith("--kubeconfig=")), None)
    if flag is None and "--kubeconfig" in args:
        i = args.index("--kubeconfig")
        flag = args[i + 1] if i + 1 < len(args) else ""
    # An explicit value (the flag, then the variable in the command) decides alone: it may name the default file.
    exports = list(OWN_KUBECONFIG.finditer(full))
    unsets = list(UNSET_KUBECONFIG.finditer(full))
    if unsets and (not exports or unsets[-1].start() > exports[-1].start()):  # `unset KUBECONFIG; kubectl ...`
        exports, inherited = [], None
    else:
        inherited = os.environ.get("KUBECONFIG")
    if clean or "KUBECONFIG" in unset:  # `env -i kubectl ...`, `env -u KUBECONFIG kubectl ...`: nothing is inherited
        exports, inherited = [], None
    chosen = flag if flag is not None else env.get("KUBECONFIG", exports[-1].group(2) if exports else inherited)
    if chosen and own_kubeconfig_value(chosen):
        return
    raise Refuse(f"`{cmd}` has no KUBECONFIG of its own, so it would use the default kubeconfig, which can point "
                 "to the maintainer's cluster. Set KUBECONFIG=<your own file> (or pass --kubeconfig)")


def shell_env(run, script):
    """The (env, clean, unset) that a shell passes to its script. A script that names KUBECONFIG (`unset KUBECONFIG`,
    `export KUBECONFIG=...`) decides on its own."""
    env, clean, unset = run
    return ({k: v for k, v in env.items() if k != "KUBECONFIG"} if "KUBECONFIG" in script else env, clean, unset)


def check_command(command, full=None, depth=0, known=None, inherit=None):
    full = command if full is None else full
    known = {} if known is None else known
    segs, heredocs = split_command(command)
    shells = [[] for _ in segs]  # per segment: the (env, clean, unset) of each shell it starts
    for i, seg in enumerate(segs):
        seg = seg.strip()
        if seg:
            check_segment(seg, full, depth, known, inherit, shells[i])
    for line, body, first, end in heredocs:  # a heredoc is text, unless a shell reads it: `bash <<EOF`, `cat <<EOF | bash`
        if depth < 4 and SHELL_WORD.search(line):
            # The body runs with the env prefix of the shell that reads it (#734): `KUBECONFIG=f bash <<EOF`, `env -i bash <<EOF`.
            # The readers are the shells in the segments of that line from the `<<` on; with several, the body must pass for each.
            # No shell there (`bash x; cat <<EOF`): the body is checked as before, with no prefix.
            runs = [r for sh in shells[first:end] for r in sh] or [inherit]
            for r in runs:
                check_command(body, full, depth + 1, known, r and shell_env(r, body))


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
        elif has_address(blob := json.dumps({k: v for k, v in inp.items() if k != "prompt"}).lower()) \
                or re.search(r"kind-ambit(?![\w-])", blob):
            raise Refuse(f"the {tool} call targets the maintainer's own Ambit (port 8080 or 8443, or kind-ambit)")
    except Exception as e:
        if not isinstance(e, Refuse):
            e = Refuse(f"the guard failed on this call ({type(e).__name__}) and refuses what it cannot read")

        print(f"agent-guard: refused, because {e}. Workers must use their own kind cluster with their own "
              "KUBECONFIG and never the owner's cluster `ambit`. See docs/maintainers/agent-guard.md.", file=sys.stderr)
        sys.exit(2)


if __name__ == "__main__":
    main()
