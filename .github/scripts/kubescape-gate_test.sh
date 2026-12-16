#!/usr/bin/env bash
# Tests the Kubescape exceptions gate with recorded JSON (security/testdata): a failed control
# not in the exceptions file fails; a matching exception needs literal kind, name, namespace,
# one specific control and a one-line reason; RBAC exceptions need binding and role and fail for
# a second binding of the same account; C-0012 exceptions need every flagged path; framework
# scoping; report validation and expected rendered resource coverage.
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
    support = d[0]["resources"][0]["attributes"].get("binding")
    support2 = d[0]["resources"][0]["attributes"].get("role")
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
def add_binding(d):
    d[0]["resources"][0]["attributes"]["binding"] = "some-binding"
write("binding-without-role-c0270.json", add_binding)
# A C-0270 failure whose resource object carries a bound RoleBinding/Role.
bound = copy.deepcopy(report)
bound["resources"][0]["object"]["relatedObjects"] = [
    {"kind": "RoleBinding", "metadata": {"name": "binding-x"}, "roleRef": {"kind": "Role", "name": "role-x"}},
    {"kind": "Role", "metadata": {"name": "role-x"}},
]
json.dump(bound, open(tmp + "/bound-c0270-report.json", "w"))
bound_exc = copy.deepcopy(base)
bound_exc[0]["resources"][0]["attributes"]["binding"] = "binding-x"
bound_exc[0]["resources"][0]["attributes"]["role"] = "role-x"
json.dump(bound_exc, open(tmp + "/bound-c0270-exception.json", "w"))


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
write_report("empty-results.json", lambda d: d.__setitem__("results", []))
write_report("empty-resources.json", lambda d: d.__setitem__("resources", []))
write_report("empty-controls.json", lambda d: d["summaryDetails"]["frameworks"][0].__setitem__("controls", {}))
write_report("bad-status.json", lambda d: d["results"][0]["controls"][0].__setitem__("status", {"status": "weird"}))
write_report("bad-rule.json", lambda d: d["results"][0]["controls"][0]["rules"][0].__setitem__("name", ""))

# RBAC: one ServiceAccount with two RoleBindings for one control.
rbac_report = {
    "summaryDetails": {
        "frameworks": [
            {"name": "NSA", "score": 50, "complianceScore": 50, "controls": {"C-0007": {"controlID": "C-0007"}}},
            {"name": "MITRE", "score": 50, "complianceScore": 50, "controls": {"C-0007": {"controlID": "C-0007"}}},
        ]
    },
    "resources": [],
    "results": [],
}
for binding, role in (("binding-one", "role-one"), ("binding-two", "role-two")):
    rid = f"/ambit-system/ServiceAccount/ambit-test/RoleBinding/{binding}/Role/{role}"
    rbac_report["resources"].append({
        "resourceID": rid,
        "object": {
            "kind": "ServiceAccount", "name": "ambit-test", "namespace": "ambit-system",
            "relatedObjects": [
                {"kind": "RoleBinding", "metadata": {"name": binding}, "roleRef": {"kind": "Role", "name": role}},
                {"kind": "Role", "metadata": {"name": role}},
            ],
        },
    })
    rbac_report["results"].append({
        "resourceID": rid,
        "controls": [{
            "controlID": "C-0007", "name": "Roles with delete capabilities",
            "status": {"status": "failed"}, "severity": "Medium",
            "rules": [{"name": "rule-excessive-delete-rights-v1", "status": "failed"}],
        }],
    })
json.dump(rbac_report, open(tmp + "/rbac-two-bindings.json", "w"))
rbac_exc = [{
    "name": "rbac-one-binding", "policyType": "postureExceptionPolicy", "actions": ["disable"],
    "reason": "The test account deletes one object in the release namespace.",
    "resources": [{"designatorType": "Attributes", "attributes": {
        "kind": "ServiceAccount", "name": "ambit-test", "namespace": "ambit-system",
        "binding": "binding-one", "role": "role-one",
    }}],
    "posturePolicies": [{"controlID": "C-0007"}],
}]
json.dump(rbac_exc, open(tmp + "/rbac-one-binding.json", "w"))
rbac_two_exc = copy.deepcopy(rbac_exc) + [copy.deepcopy(rbac_exc[0])]
rbac_two_exc[1]["name"] = "rbac-second-binding"
rbac_two_exc[1]["resources"][0]["attributes"]["binding"] = "binding-two"
rbac_two_exc[1]["resources"][0]["attributes"]["role"] = "role-two"
json.dump(rbac_two_exc, open(tmp + "/rbac-two-exceptions.json", "w"))
rbac_missing_binding = copy.deepcopy(rbac_exc)
rbac_missing_binding[0]["resources"][0]["attributes"].pop("binding")
json.dump(rbac_missing_binding, open(tmp + "/rbac-no-binding.json", "w"))

# C-0012: flagged env names must all be listed in the exception.
def c0012_report(extra_env):
    values = ["AMBIT_KEYS_ENABLED"] + ([extra_env] if extra_env else [])
    paths = []
    evidence = []
    for i, value in enumerate(values):
        base_path = f"spec.template.spec.containers[0].env[{i}]"
        paths.append({"deletePath": base_path + ".name", "fixPath": {"path": "", "value": ""}})
        paths.append({"deletePath": base_path + ".value", "fixPath": {"path": "", "value": ""}})
        evidence.append({"path": base_path + ".name", "value": value})
    return {
        "summaryDetails": {
            "frameworks": [
                {"name": "NSA", "score": 50, "complianceScore": 50, "controls": {"C-0012": {"controlID": "C-0012"}}},
                {"name": "MITRE", "score": 50, "complianceScore": 50, "controls": {"C-0012": {"controlID": "C-0012"}}},
            ]
        },
        "resources": [{
            "resourceID": "Deployment/ambit-console",
            "object": {"kind": "Deployment", "metadata": {"name": "ambit-console"}},
        }],
        "results": [{
            "resourceID": "Deployment/ambit-console",
            "controls": [{
                "controlID": "C-0012", "name": "Applications credentials in configuration files",
                "status": {"status": "failed"}, "severity": "High",
                "rules": [{"name": "rule-credentials-in-env-var", "status": "failed", "paths": paths}],
                "evidence": evidence,
            }],
        }],
    }


json.dump(c0012_report(""), open(tmp + "/c0012-report.json", "w"))
json.dump(c0012_report("AMBIT_NEW_SECRET"), open(tmp + "/c0012-new-path.json", "w"))
c0012_exc = [{
    "name": "deployment-console-c-0012", "policyType": "postureExceptionPolicy", "actions": ["disable"],
    "reason": "The flagged variable is a boolean flag; no credential value is in the chart.",
    "resources": [{"designatorType": "Attributes", "attributes": {
        "kind": "Deployment", "name": "ambit-console", "namespace": "",
        "paths": ["env[AMBIT_KEYS_ENABLED]"],
    }}],
    "posturePolicies": [{"controlID": "C-0012"}],
}]
json.dump(c0012_exc, open(tmp + "/c0012-exception.json", "w"))
c0012_no_paths = copy.deepcopy(c0012_exc)
c0012_no_paths[0]["resources"][0]["attributes"].pop("paths")
json.dump(c0012_no_paths, open(tmp + "/c0012-no-paths.json", "w"))
PY

run --exceptions "$tmp/another-resource.json" "$report"; want "an exception for another resource does not cover the failure" 1
run --exceptions "$tmp/another-control.json" "$report"; want "an exception for another control does not cover the failure" 1
run --exceptions "$tmp/no-reason.json" "$report"; want "an exception without a reason fails" 1
run --exceptions "$tmp/multiline-reason.json" "$report"; want "a reason must be one line" 1
run --exceptions "$tmp/alert-only.json" "$report"; want "alertOnly does not accept the finding" 1
run --exceptions "$tmp/wrong-framework.json" "$report"; want "a framework that does not have the control does not match" 1
run --exceptions "$tmp/regex-resource.json" "$report"; want "a regex resource selector fails validation" 1
run --exceptions "$tmp/namespace-system.json" "$report"; want "a namespace that does not match the empty rendered namespace fails" 1
run --exceptions "$tmp/empty-namespace-selector.json" "$report"; want "namespace \"\" explicitly matches a rendered object" 0
run --exceptions "$tmp/binding-without-role-c0270.json" "$report"; want "binding without role fails validation" 1
run --exceptions "$exc" "$tmp/bound-c0270-report.json"; want "a failure with a binding outside the RBAC controls is not covered without binding and role" 1
run --exceptions "$tmp/bound-c0270-exception.json" "$tmp/bound-c0270-report.json"; want "an exception naming the binding and role covers that failure" 0
for bad in no-kind no-name no-namespace wildcard-control; do
  run --exceptions "$tmp/$bad.json" "$report"; want "an exception with $bad fails validation" 1
done
run --exceptions "$tmp/framework-nsa.json" "$report"; want "an NSA-only exception does not cover a control shared with MITRE" 1
run --exceptions "$tmp/both-frameworks.json" "$report"; want "matching exceptions for NSA and MITRE cover the shared control" 0
for bad in no-mitre no-resources empty-results empty-resources empty-controls bad-status bad-rule; do
  run --exceptions "$exc" "$tmp/$bad.json"; want "a Kubescape report with $bad fails" 1
done

run --exceptions "$tmp/rbac-one-binding.json" "$tmp/rbac-two-bindings.json"; want "a second binding for the same account is not covered by the first exception" 1
run --exceptions "$tmp/rbac-two-exceptions.json" "$tmp/rbac-two-bindings.json"; want "exceptions naming both bindings and roles cover both failures" 0
run --exceptions "$tmp/rbac-no-binding.json" "$tmp/rbac-two-bindings.json"; want "an RBAC exception without binding/role fails validation" 1
run --exceptions "$tmp/c0012-exception.json" "$tmp/c0012-report.json"; want "a C-0012 exception listing its flagged env name passes" 0
run --exceptions "$tmp/c0012-exception.json" "$tmp/c0012-new-path.json"; want "a new flagged env var not listed in the C-0012 exception fails" 1
run --exceptions "$tmp/c0012-no-paths.json" "$tmp/c0012-report.json"; want "a C-0012 exception without the flagged paths list fails validation" 1

mkdir -p "$tmp/expected-ok" "$tmp/expected-missing"
printf '[{"kind":"Deployment","name":"ambit-console","namespace":""}]\n' > "$tmp/expected-ok/kubescape-expected-failed.json"
printf '[{"kind":"Deployment","name":"ambit-console","namespace":""},{"kind":"Deployment","name":"ambit-missing","namespace":""}]\n' > "$tmp/expected-missing/kubescape-expected-failed.json"
run --exceptions "$exc" --expected-dir "$tmp/expected-ok" "$report"; want "a report covering every expected rendered resource passes" 0
run --exceptions "$exc" --expected-dir "$tmp/expected-missing" "$report"; want "a report missing an expected rendered resource fails" 1

[[ $fails == 0 ]] && echo "PASS kubescape-gate_test" || exit 1
