#!/usr/bin/env bash
# Tests the Kubescape exceptions gate with recorded JSON (security/testdata): a failed control
# not in the exceptions file fails; a matching exception needs kind, name, namespace, one
# specific control and a one-line reason; framework-scoped exceptions cover only their
# framework; malformed reports fail.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
gate=.github/scripts/kubescape-gate.py
report=security/testdata/kubescape-failed.json
exc=security/testdata/kubescape-exception.json

run() { python3 "$gate" "$@" > "$tmp/out" 2>&1; }
want() { # label expected-exit
  local rc=$?
  if [ "$rc" = "$2" ]; then echo "ok   $1"; else echo "FAIL $1: exit $rc, want $2"; cat "$tmp/out"; fails=$((fails + 1)); fi
}

printf '[]\n' > "$tmp/empty.json"
printf '{}\n' > "$tmp/empty-report.json"
printf '{not json\n' > "$tmp/broken.json"
run --exceptions "$tmp/empty.json" "$report"; want "a failed control not in the file fails" 1
run --exceptions "$exc" "$report"; want "a matching exception with a reason passes" 0
run --exceptions "$exc" "$tmp/empty-report.json"; want "an empty Kubescape report fails" 1
run --exceptions "$exc" "$tmp/broken.json"; want "malformed Kubescape JSON fails" 1

python3 - "$tmp" "$report" "$exc" <<'PY'
import copy
import json
import sys

tmp, report_path, exc_path = sys.argv[1:4]
report = json.load(open(report_path))
base = json.load(open(exc_path))


def write(name, mutate):
    d = copy.deepcopy(base)
    mutate(d)
    json.dump(d, open(tmp + "/" + name, "w"))


def write_report(name, mutate):
    d = copy.deepcopy(report)
    mutate(d)
    json.dump(d, open(tmp + "/" + name, "w"))


write("another-resource.json", lambda d: d[0]["resources"][0]["attributes"].__setitem__("name", "ambit-controller"))
write("another-control.json", lambda d: d[0]["posturePolicies"][0].__setitem__("controlID", "C-0013"))
write("no-reason.json", lambda d: d[0].pop("reason"))
write("multiline-reason.json", lambda d: d[0].__setitem__("reason", "line one\nline two"))
write("alert-only.json", lambda d: d[0].__setitem__("actions", ["alertOnly"]))
write("wrong-framework.json", lambda d: d[0]["posturePolicies"][0].__setitem__("frameworkName", "CIS"))
write("framework-nsa.json", lambda d: d[0]["posturePolicies"][0].__setitem__("frameworkName", "NSA"))
write("regex-resource.json", lambda d: d[0]["resources"][0]["attributes"].__setitem__("name", "ambit-.*"))
write("namespace-system.json", lambda d: d[0]["resources"][0]["attributes"].__setitem__("namespace", "ambit-system"))
write("no-kind.json", lambda d: d[0]["resources"][0]["attributes"].pop("kind"))
write("no-name.json", lambda d: d[0]["resources"][0]["attributes"].pop("name"))
write("no-namespace.json", lambda d: d[0]["resources"][0]["attributes"].pop("namespace"))
write("wildcard-control.json", lambda d: d[0]["posturePolicies"][0].__setitem__("controlID", "C-.*"))
write("empty-namespace-selector.json", lambda d: d[0]["resources"][0]["attributes"].__setitem__("namespace", ""))

# A control in both NSA and MITRE: an NSA-only exception leaves MITRE uncovered.
def nsa_and_mitre_exceptions(d):
    first = copy.deepcopy(d[0])
    first["name"] = "nsa"
    first["posturePolicies"][0]["frameworkName"] = "NSA"
    second = copy.deepcopy(d[0])
    second["name"] = "mitre"
    second["posturePolicies"][0]["frameworkName"] = "MITRE"
    d[:] = [first, second]


write("both-frameworks.json", nsa_and_mitre_exceptions)
write_report("no-mitre.json", lambda d: d["summaryDetails"]["frameworks"].pop())
write_report("no-resources.json", lambda d: d.pop("resources"))
PY

run --exceptions "$tmp/another-resource.json" "$report"; want "an exception for another resource does not cover the failure" 1
run --exceptions "$tmp/another-control.json" "$report"; want "an exception for another control does not cover the failure" 1
run --exceptions "$tmp/no-reason.json" "$report"; want "an exception without a reason fails" 1
run --exceptions "$tmp/multiline-reason.json" "$report"; want "a reason must be one line" 1
run --exceptions "$tmp/alert-only.json" "$report"; want "alertOnly does not accept the finding" 1
run --exceptions "$tmp/wrong-framework.json" "$report"; want "a framework that does not have the control does not match" 1
run --exceptions "$tmp/regex-resource.json" "$report"; want "a regex resource selector matches" 0
run --exceptions "$tmp/namespace-system.json" "$report"; want "a namespace that does not match the empty rendered namespace fails" 1
run --exceptions "$tmp/empty-namespace-selector.json" "$report"; want "namespace \"\" explicitly matches a rendered object" 0
for bad in no-kind no-name no-namespace wildcard-control; do
  run --exceptions "$tmp/$bad.json" "$report"; want "an exception with $bad fails validation" 1
done
run --exceptions "$tmp/framework-nsa.json" "$report"; want "an NSA-only exception does not cover a control shared with MITRE" 1
run --exceptions "$tmp/both-frameworks.json" "$report"; want "matching exceptions for NSA and MITRE cover the shared control" 0
for bad in no-mitre no-resources; do
  run --exceptions "$exc" "$tmp/$bad.json"; want "a Kubescape report with $bad fails" 1
done

[[ $fails == 0 ]] && echo "PASS kubescape-gate_test" || exit 1
