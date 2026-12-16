#!/usr/bin/env bash
# Tests the Trivy/OpenVEX gate with recorded JSON (security/testdata): report validation, a
# Critical without a statement fails; not_affected (with justification and impact) passes;
# under_investigation and affected-with-a-tracking-issue pass a pull request with a warning
# and fail a release; affected without an issue fails both; statements need the exact OCI
# digest, repository_url and arch; empty/malformed reports fail while a real zero-finding
# report passes.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
gate=.github/scripts/vex-gate.py
critical=security/testdata/trivy-critical.json
filtered=security/testdata/trivy-critical-not-affected.json
zero=security/testdata/trivy-zero.json
empty_vex=security/testdata/vex-empty.json
not_affected_vex=security/testdata/vex-not-affected.json
under_vex=security/testdata/vex-under-investigation.json

python3 - "$tmp" "$critical" "$filtered" "$zero" "$not_affected_vex" "$under_vex" <<'PY'
import copy
import json
import os
import sys

tmp, critical, filtered, zero, not_affected_vex, under_vex = sys.argv[1:7]
c = json.load(open(critical))
f = json.load(open(filtered))
not_vex = json.load(open(not_affected_vex))
under_vex = json.load(open(under_vex))


def w(name, value):
    with open(os.path.join(tmp, name), "w") as out:
        json.dump(value, out)


w("empty.json", {})
w("only-ref.json", {"ArtifactName": c["ArtifactName"], "Metadata": c["Metadata"]})
# arm64 finding, same index digest, arch qualifier in the image PURL
arm = copy.deepcopy(c)
arm["Metadata"]["ImageConfig"]["architecture"] = "arm64"
w("trivy-arm64.json", arm)
arm_vex = copy.deepcopy(not_vex)
arm_vex["statements"][0]["products"][0]["@id"] = arm_vex["statements"][0]["products"][0]["@id"].replace(
    "arch=amd64", "arch=arm64"
)
w("vex-arm64.json", arm_vex)

# malformed / incomplete statements
for name, mutate in {
    "no-justification.json": lambda s: s["statements"][0].pop("justification"),
    "bad-justification.json": lambda s: s["statements"][0].__setitem__("justification", "trust_me"),
    "no-impact.json": lambda s: s["statements"][0].pop("impact_statement"),
    "empty-impact.json": lambda s: s["statements"][0].__setitem__("impact_statement", "  "),
    "no-digest.json": lambda s: s["statements"][0]["products"][0].__setitem__(
        "@id", "pkg:oci/test?repository_url=ghcr.io/example/test&arch=amd64"
    ),
    "no-repo.json": lambda s: s["statements"][0]["products"][0].__setitem__(
        "@id", "pkg:oci/test@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa?arch=amd64"
    ),
    "other-digest.json": lambda s: s["statements"][0]["products"][0].__setitem__(
        "@id", s["statements"][0]["products"][0]["@id"].replace("a" * 64, "b" * 64)
    ),
    "amd64-only.json": lambda s: s,
}.items():
    d = copy.deepcopy(not_vex)
    mutate(d)
    if name == "amd64-only.json":
        d["statements"][0]["status"] = "under_investigation"
    w(name, d)

pkg = copy.deepcopy(not_vex)
pkg["statements"][0]["products"][0]["@id"] = "pkg:deb/debian/openssl@3.0.0-1?distro=debian-12"
w("package-only-product.json", pkg)

issue_vex = copy.deepcopy(under_vex)
issue_vex["statements"][0]["status"] = "affected"
issue_vex["statements"][0]["action_statement"] = (
    "Fixed by the upstream update tracked in https://github.com/craftsman-apps/ambit/issues/1234."
)
w("affected-issue.json", issue_vex)
no_issue = copy.deepcopy(under_vex)
no_issue["statements"][0]["status"] = "affected"
w("affected.json", no_issue)
fixed_vex = copy.deepcopy(under_vex)
fixed_vex["statements"][0]["status"] = "fixed"
w("fixed.json", fixed_vex)
PY

run() { python3 "$gate" "$@" > "$tmp/out" 2>&1; }
want() { # label expected-exit
  local rc=$?
  if [ "$rc" = "$2" ]; then echo "ok   $1"; else echo "FAIL $1: exit $rc, want $2"; cat "$tmp/out"; fails=$((fails + 1)); fi
}

run --vex "$empty_vex" "$critical"; want "a Critical without a statement fails" 1
run --vex "$empty_vex" "$zero"; want "a valid zero-finding Trivy report passes with an empty VEX" 0
for bad in empty.json only-ref.json; do
  run --vex "$empty_vex" "$tmp/$bad"; want "an invalid/empty Trivy report fails ($bad)" 1
done
printf '{not json' > "$tmp/broken.json"
run --vex "$empty_vex" "$tmp/broken.json"; want "broken JSON fails" 1

run --vex "$not_affected_vex" "$filtered"; want "a not_affected statement (filtered by Trivy) passes" 0
run --vex "$not_affected_vex" "$critical"; want "a not_affected statement passes even if Trivy left the finding" 0
for bad in no-justification bad-justification no-impact empty-impact; do
  run --vex "$tmp/$bad.json" "$critical"; want "not_affected with $bad fails" 1
done
for bad in no-digest no-repo other-digest package-only-product; do
  run --vex "$tmp/$bad.json" "$critical"; want "a statement with $bad does not cover the finding" 1
done

run --vex "$under_vex" "$critical"; want "under_investigation passes a pull request" 0
grep -q "under_investigation" "$tmp/out" || { echo "FAIL an under_investigation warning was not printed"; fails=$((fails + 1)); }
run --vex "$under_vex" --release "$critical"; want "under_investigation fails a release" 1
run --vex "$tmp/affected.json" "$critical"; want "affected without a tracking issue fails a pull request" 1
run --vex "$tmp/affected.json" --release "$critical"; want "affected without a tracking issue fails a release" 1
run --vex "$tmp/affected-issue.json" "$critical"; want "affected with a tracking issue passes a pull request with a warning" 0
grep -q "tracks an issue" "$tmp/out" || { echo "FAIL the affected warning was not printed"; fails=$((fails + 1)); }
run --vex "$tmp/affected-issue.json" --release "$critical"; want "affected with a tracking issue fails a release" 1
run --vex "$tmp/fixed.json" "$filtered"; want "a fixed statement passes" 0

run --vex "$tmp/amd64-only.json" "$tmp/trivy-arm64.json"; want "an amd64 statement does not cover an arm64 finding" 1
run --vex "$tmp/vex-arm64.json" "$tmp/trivy-arm64.json"; want "an arm64 statement covers an arm64 finding" 0

[[ $fails == 0 ]] && echo "PASS vex-gate_test" || exit 1
