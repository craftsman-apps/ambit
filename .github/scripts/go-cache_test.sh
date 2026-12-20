#!/usr/bin/env bash
# Test for the Go cache rules (.github/actions/go/action.yml): a pull request or a merge queue run only restores the Linux Go
# cache, and only ci-cache.yml on main saves it. macOS and Windows use none. Without this, every go.sum change made each pull
# request and each queue run save its own ~1.8 GB copy (Linux, Windows, macOS), and the 10 GB repository limit evicted the
# caches that matter. The checks run on a root directory, so the mutations below can check changed copies of the files (each must fail).
set -uo pipefail
cd "$(dirname "$0")/../.."
check_tree() {
python3 -I - "$1" <<'PY'
import glob, re, sys
root = sys.argv[1]
def read(p): return open(f"{root}/{p}").read()
bad = []
def need(cond, msg):
    if not cond: bad.append(msg)

act = read(".github/actions/go/action.yml")
need(re.search(r"uses: actions/setup-go@[0-9a-f]{40} # v\S+\n\s+with: \{[^}]*cache: false[^}]*\}", act), "the action runs setup-go with cache: false")
need(len(re.findall(r"actions/setup-go@", act)) == 1, "the action has one setup-go step")
steps = re.split(r"\n    - ", act)
restore = [s for s in steps if "actions/cache/restore@" in s]
full = [s for s in steps if re.search(r"actions/cache@", s)]
need(len(restore) == 1 and len(full) == 1, "the action has one restore-only step and one restore-and-save step")
for s in restore + full:
    need("runner.os == 'Linux'" in s, "a cache step runs on Linux only")
need(restore and "inputs.save != 'true'" in restore[0], "the restore-only step runs unless save is true")
need(full and "inputs.save == 'true'" in full[0], "the saving step runs only when save is true")
need(re.search(r"inputs:\n  save:\n    description: [^\n]*\n    default: \"false\"", act), "save defaults to false")

# Both cache steps use the same directories and keys.
if len(restore) == 1 and len(full) == 1:
    for field in ("path", "key", "restore-keys"):
        a = re.search(rf"(?ms)^ +{field}: (.*?)(?=^ +[a-z-]+:|\Z)", restore[0]); b = re.search(rf"(?ms)^ +{field}: (.*?)(?=^ +[a-z-]+:|\Z)", full[0])
        need(a and b and a.group(1).strip() == b.group(1).strip(), f"the restore and the saving step have the same {field}")
# No workflow has a setup-go step with its own cache; the action is the only one (release workflows set cache: false).
for p in sorted(glob.glob(f"{root}/.github/workflows/*.yml")):
    for m in re.finditer(r"actions/setup-go@[^\n]*\n(?:\s+if: [^\n]*\n)?\s+with: ([^\n]*)", open(p).read()):
        need("cache: false" in m.group(1), p.split("/")[-1] + " has a setup-go step that saves a cache")
    need(len(re.findall(r"actions/setup-go@", open(p).read())) == len(re.findall(r"actions/setup-go@[^\n]*\n(?:\s+if: [^\n]*\n)?\s+with: ", open(p).read())), p.split("/")[-1] + " has a setup-go step without a with: line")
need(len(re.findall(r"uses: \./\.github/actions/go\n", read(".github/workflows/ci.yml"))) >= 14, "ci.yml jobs use the Go action (14 at the time of writing)")
# Every workflow that runs for pull requests or the merge queue goes through the action.
for name in ("ci.yml", "codeql.yml"):
    t = read(f".github/workflows/{name}")
    need("actions/setup-go@" not in t, f"{name} has no setup-go step of its own (it would save a cache on pull requests)")
    need("uses: ./.github/actions/go" in t, f"{name} uses the Go action")
ci = read(".github/workflows/ci.yml")
# No other cache step in ci.yml stores Go's directories.
for m in re.finditer(r"uses: actions/cache(?:/save)?@[^\n]*\n(?:\s+[^\n]*\n)*?\s+path: ([^\n]*(?:\n\s+[^\n-][^\n]*)*)", ci):
    need(not re.search(r"go-build|pkg/mod|GOCACHE|GOMODCACHE|/go/", m.group(1)), "ci.yml saves no Go directory itself")
# Nothing in ci.yml or codeql.yml asks the action to save.
for name in ("ci.yml", "codeql.yml"):
    need(not re.search(r"save:\s*[\"']?true", read(f".github/workflows/{name}")), f"{name} never sets save: true")
# ci-cache.yml saves, on main only.
cc = read(".github/workflows/ci-cache.yml")
need(re.search(r"on:\n  push:\n    branches: \[main\]\n    paths: \[[^\]]*\bgo\.mod\b[^\]]*\bgo\.sum\b[^\]]*\]", cc), "ci-cache.yml runs on pushes to main that change go.mod or go.sum")
need(re.search(r"- uses: \./\.github/actions/go\n\s+with: \{ save: \"true\" \}", cc), "ci-cache.yml's go job saves")
need("pull_request" not in cc and "merge_group" not in cc, "ci-cache.yml runs for no pull request and no merge queue run")
# Only ci-cache.yml may set save: true.
for p in sorted(glob.glob(f"{root}/.github/workflows/*.yml")):
    if not p.endswith("/ci-cache.yml"):
        need(not re.search(r"save:\s*[\"']?true", open(p).read()), p.split("/")[-1] + " does not save the Go cache")
print("\n".join("FAIL " + b for b in bad))
sys.exit(1 if bad else 0)
PY
}
fails=0
if check_tree .; then echo "ok   the Go cache is saved on main only"; else fails=$((fails + 1)); fi

# Mutations: each must be caught.
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
mutate() { # name file old new
  rm -rf "$tmp/t"; mkdir -p "$tmp/t/.github"; cp -R .github/actions .github/workflows "$tmp/t/.github/"
  python3 -I - "$tmp/t/$2" "$3" "$4" <<'PY' || { echo "FAIL mutation $1: pattern not found"; fails=$((fails + 1)); return; }
import sys
p, old, new = sys.argv[1:]
t = open(p).read()
if old not in t: sys.exit(1)
open(p, "w").write(t.replace(old, new, 1))
PY
  if check_tree "$tmp/t" >/dev/null; then echo "FAIL mutation $1 was not caught"; fails=$((fails + 1)); else echo "ok   caught: $1"; fi
}
mutate "setup-go caches again" .github/actions/go/action.yml "cache: false" "cache: true"
mutate "the restore step saves" .github/actions/go/action.yml "actions/cache/restore@" "actions/cache@"
mutate "the saving step runs on every ref" .github/actions/go/action.yml "inputs.save == 'true'" "inputs.save != 'false'"
mutate "macOS and Windows get the cache" .github/actions/go/action.yml "runner.os == 'Linux' && inputs.save == 'true'" "inputs.save == 'true'"
mutate "save defaults to true" .github/actions/go/action.yml 'default: "false"' 'default: "true"'
mutate "a job in ci.yml uses setup-go itself" .github/workflows/ci.yml "uses: ./.github/actions/go" "uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5"
mutate "codeql.yml uses setup-go itself" .github/workflows/codeql.yml "uses: ./.github/actions/go" "uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5"
mutate "the restore step has another key" .github/actions/go/action.yml "restore-keys: go-" "restore-keys: gx-"
mutate "scan.yml caches Go" .github/workflows/scan.yml "go-version-file: go.mod, cache: false" "go-version-file: go.mod"
mutate "a ci.yml job loses the action" .github/workflows/ci.yml $'- uses: ./.github/actions/go\n' $'- run: true\n'
mutate "ci.yml asks to save" .github/workflows/ci.yml "uses: ./.github/actions/go" $'uses: ./.github/actions/go\n        with: { save: "true" }'
mutate "ci-cache.yml runs for pull requests" .github/workflows/ci-cache.yml "workflow_dispatch:" $'workflow_dispatch:\n  pull_request:'
mutate "ci-cache.yml does not watch go.sum" .github/workflows/ci-cache.yml "go.mod, go.sum, " ""
mutate "ci-cache.yml does not save" .github/workflows/ci-cache.yml 'with: { save: "true" }' 'with: { save: "false" }'
[ "$fails" -eq 0 ] && echo "PASS go-cache_test" || { echo "FAIL go-cache_test ($fails)"; exit 1; }
