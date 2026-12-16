#!/usr/bin/env bash
# Tests the Trivy/OpenVEX gate with recorded JSON (security/testdata): report validation, a
# Critical without a statement fails; not_affected passes with each of the five OpenVEX
# justifications and an impact statement; under_investigation and affected-with-a-tracking-URL
# pass a pull request with a warning and fail a release; affected fails a release unless an
# exact, in-date release exception covers it; unknown statuses fail; statements need the exact
# OCI digest, repository_url and arch; the newest timestamp wins and same-timestamp conflicts
# fail; empty/malformed reports fail while a real zero-finding report passes.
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
release_exc_ok="$tmp/release-exceptions-ok.json"

python3 - "$tmp" "$critical" "$filtered" "$zero" "$not_affected_vex" "$under_vex" "$release_exc_ok" <<'PY'
import copy
import json
import os
import sys

tmp, critical, filtered, zero, not_affected_vex, under_vex, release_exc_ok = sys.argv[1:8]
c = json.load(open(critical))
f = json.load(open(filtered))
not_vex = json.load(open(not_affected_vex))
under_vex = json.load(open(under_vex))


def w(name, value):
    with open(os.path.join(tmp, name), "w") as out:
        json.dump(value, out)


w("empty.json", {})
w("only-ref.json", {"ArtifactName": c["ArtifactName"], "Metadata": c["Metadata"]})
# A real zero-finding report may omit the empty Results field.
no_results = copy.deepcopy(json.load(open(zero)))
no_results.pop("Results")
w("trivy-no-results.json", no_results)
w("vex-no-statements.json", {"@context": "https://openvex.dev/ns/v0.2.0", "timestamp": "2026-12-16T00:00:00Z"})
# arm64 finding, same index digest, arch qualifier in the image PURL
arm = copy.deepcopy(c)
arm["Metadata"]["ImageConfig"]["architecture"] = "arm64"
w("trivy-arm64.json", arm)
arm_vex = copy.deepcopy(not_vex)
arm_vex["statements"][0]["products"][0]["@id"] = arm_vex["statements"][0]["products"][0]["@id"].replace(
    "arch=amd64", "arch=arm64"
)
w("vex-arm64.json", arm_vex)
no_arch_vex = copy.deepcopy(not_vex)
no_arch_vex["statements"][0]["products"][0]["@id"] = no_arch_vex["statements"][0]["products"][0]["@id"].replace(
    "&arch=amd64", ""
)
w("vex-no-arch.json", no_arch_vex)

# Each of the five OpenVEX justifications passes; protected_by_mitigating_control is not OpenVEX.
for justification in (
    "component_not_present",
    "vulnerable_code_not_present",
    "vulnerable_code_not_in_execute_path",
    "vulnerable_code_cannot_be_controlled_by_adversary",
    "inline_mitigations_already_exist",
):
    d = copy.deepcopy(not_vex)
    d["statements"][0]["justification"] = justification
    w(f"justification-{justification}.json", d)
bad_justification = copy.deepcopy(not_vex)
bad_justification["statements"][0]["justification"] = "protected_by_mitigating_control"
w("bad-justification.json", bad_justification)

# malformed / incomplete statements
for name, mutate in {
    "no-justification.json": lambda s: s["statements"][0].pop("justification"),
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
}.items():
    d = copy.deepcopy(not_vex)
    mutate(d)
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
short_issue = copy.deepcopy(issue_vex)
short_issue["statements"][0]["action_statement"] = "See #1234."
w("affected-short-issue.json", short_issue)
no_issue = copy.deepcopy(under_vex)
no_issue["statements"][0]["status"] = "affected"
w("affected.json", no_issue)
fixed_vex = copy.deepcopy(under_vex)
fixed_vex["statements"][0]["status"] = "fixed"
w("fixed.json", fixed_vex)
unknown = copy.deepcopy(under_vex)
unknown["statements"][0]["status"] = "maybe"
w("unknown-status.json", unknown)

# Timestamp precedence and conflicts.
newer_affected = {
    "vulnerability": {"name": "CVE-2026-0001"},
    "products": [{"@id": not_vex["statements"][0]["products"][0]["@id"]}],
    "status": "affected",
    "action_statement": "https://github.com/craftsman-apps/ambit/issues/1234",
    "timestamp": "2026-12-17T00:00:00Z",
}
older_not_affected = copy.deepcopy(not_vex["statements"][0])
older_not_affected["timestamp"] = "2026-12-15T00:00:00Z"
base_vex = copy.deepcopy(not_vex)
base_vex["timestamp"] = "2026-12-16T00:00:00Z"
for order, stmts in (
    ("newer-affected-last", [older_not_affected, newer_affected]),
    ("newer-affected-first", [newer_affected, older_not_affected]),
):
    d = copy.deepcopy(base_vex)
    d["statements"] = stmts
    w(f"timestamps-{order}.json", d)
same_ts_conflict = copy.deepcopy(base_vex)
same_ts_conflict["statements"] = [older_not_affected, copy.deepcopy(newer_affected)]
same_ts_conflict["statements"][1]["timestamp"] = older_not_affected["timestamp"]
w("timestamps-conflict.json", same_ts_conflict)

# Another vulnerability ID on the same product.
other_vuln = copy.deepcopy(c)
other_vuln["Results"][0]["Vulnerabilities"][0]["VulnerabilityID"] = "CVE-2026-9999"
w("trivy-other-vuln.json", other_vuln)

# Child manifest digest report mapped to the parent image index via targets.txt.
child = copy.deepcopy(c)
child_digest = "sha256:" + "c" * 64
child["ArtifactName"] = "ghcr.io/example/test@" + child_digest
child["Metadata"]["RepoDigests"] = ["ghcr.io/example/test@" + child_digest]
child["Metadata"]["ImageConfig"]["architecture"] = "arm64"
w("trivy-child-arm64.json", child)
with open(os.path.join(tmp, "targets.txt"), "w") as out:
    out.write(
        "ghcr.io/example/test@sha256:" + "a" * 64 + "\tlinux/arm64\t" + child_digest + "\n"
    )

# Docker Hub repository normalization: images.txt form example/hydra equals VEX repository_url index.docker.io/example/hydra.
dh = copy.deepcopy(c)
dh["ArtifactName"] = "example/hydra@sha256:" + "a" * 64
dh["Metadata"]["RepoDigests"] = ["example/hydra@sha256:" + "a" * 64]
w("trivy-dockerhub.json", dh)
dh_vex = copy.deepcopy(not_vex)
dh_vex["statements"][0]["products"][0]["@id"] = (
    "pkg:oci/hydra@sha256:" + "a" * 64 + "?repository_url=index.docker.io/example/hydra&arch=amd64"
)
w("vex-dockerhub-not-affected.json", dh_vex)
dh_affected = copy.deepcopy(dh_vex)
dh_affected["statements"][0]["status"] = "affected"
dh_affected["statements"][0]["action_statement"] = "https://github.com/craftsman-apps/ambit/issues/1056"
w("vex-dockerhub-affected.json", dh_affected)

# Release exceptions.
entry = {
    "vulnerability": "CVE-2026-0001",
    "product": {"repository": "ghcr.io/example/test", "digest": "sha256:" + "a" * 64, "arch": "amd64"},
    "issue": "https://github.com/craftsman-apps/ambit/issues/1056",
    "reason": "The upstream fix is not available yet; the owner approved shipping this release.",
    "approved": "2026-12-16",
    "review_by": "2099-01-01",
}
w("release-exceptions-ok.json", [entry])
dh_entry = copy.deepcopy(entry)
dh_entry["product"]["repository"] = "example/hydra"
dh_entry["issue"] = "https://github.com/craftsman-apps/ambit/issues/1056"
w("release-exceptions-dockerhub-images-form.json", [dh_entry])
dh_entry_registry = copy.deepcopy(dh_entry)
dh_entry_registry["product"]["repository"] = "index.docker.io/example/hydra"
w("release-exceptions-dockerhub-vex-form.json", [dh_entry_registry])
other_digest = copy.deepcopy(entry)
other_digest["product"]["digest"] = "sha256:" + "b" * 64
w("release-exceptions-other-digest.json", [other_digest])
other_arch = copy.deepcopy(entry)
other_arch["product"]["arch"] = "arm64"
w("release-exceptions-other-arch.json", [other_arch])
other_vuln_entry = copy.deepcopy(entry)
other_vuln_entry["vulnerability"] = "CVE-2026-9999"
w("release-exceptions-other-vuln.json", [other_vuln_entry])
expired = copy.deepcopy(entry)
expired["review_by"] = "2020-01-01"
expired["approved"] = "2019-01-01"
w("release-exceptions-expired.json", [expired])
w("release-exceptions-empty.json", [])
PY

run() { python3 "$gate" "$@" > "$tmp/out" 2>&1; }
want() { # label expected-exit
  local rc=$?
  if [ "$rc" = "$2" ]; then echo "ok   $1"; else echo "FAIL $1: exit $rc, want $2"; cat "$tmp/out"; fails=$((fails + 1)); fi
}

run --vex "$empty_vex" "$critical"; want "a Critical without a statement fails" 1
run --vex "$empty_vex" "$zero"; want "a valid zero-finding Trivy report passes with an empty VEX" 0
run --vex "$empty_vex" "$tmp/trivy-no-results.json"; want "a valid Trivy report with no Results field passes" 0
for bad in empty.json only-ref.json; do
  run --vex "$empty_vex" "$tmp/$bad"; want "an invalid/empty Trivy report fails ($bad)" 1
done
printf '{not json' > "$tmp/broken.json"
run --vex "$empty_vex" "$tmp/broken.json"; want "broken JSON fails" 1
run --vex "$tmp/missing-vex.json" "$critical"; want "a missing VEX file fails" 1
run --vex "$tmp/vex-no-statements.json" "$critical"; want "a VEX file without statements fails" 1
run --vex "$empty_vex" "$tmp/missing-report.json"; want "a missing report fails" 1

run --vex "$not_affected_vex" "$filtered"; want "a not_affected statement (filtered by Trivy) passes" 0
run --vex "$not_affected_vex" "$critical"; want "a not_affected statement passes even if Trivy left the finding" 0
for justification in component_not_present vulnerable_code_not_present vulnerable_code_not_in_execute_path vulnerable_code_cannot_be_controlled_by_adversary inline_mitigations_already_exist; do
  run --vex "$tmp/justification-$justification.json" "$critical"
  want "OpenVEX justification $justification passes" 0
done
run --vex "$tmp/bad-justification.json" "$critical"; want "non-OpenVEX justification protected_by_mitigating_control fails" 1
for bad in no-justification no-impact empty-impact; do
  run --vex "$tmp/$bad.json" "$critical"; want "not_affected with $bad fails" 1
done
for bad in no-digest no-repo other-digest package-only-product; do
  run --vex "$tmp/$bad.json" "$critical"; want "a statement with $bad does not cover the finding" 1
done
run --vex "$not_affected_vex" "$tmp/trivy-other-vuln.json"; want "a statement for another vulnerability ID does not match" 1

run --vex "$under_vex" "$critical"; want "under_investigation passes a pull request" 0
grep -q "under_investigation" "$tmp/out" || { echo "FAIL an under_investigation warning was not printed"; fails=$((fails + 1)); }
run --vex "$under_vex" --release "$critical"; want "under_investigation fails a release" 1
run --vex "$tmp/affected.json" "$critical"; want "affected without a tracking issue fails a pull request" 1
run --vex "$tmp/affected.json" --release "$critical"; want "affected without a tracking issue fails a release" 1
run --vex "$tmp/affected-issue.json" "$critical"; want "affected with a tracking issue URL passes a pull request with a warning" 0
grep -q "tracks an issue" "$tmp/out" || { echo "FAIL the affected warning was not printed"; fails=$((fails + 1)); }
run --vex "$tmp/affected-issue.json" --release "$critical"; want "affected with a tracking issue URL fails a release" 1
run --vex "$tmp/affected-short-issue.json" "$critical"; want "affected with a #number instead of the full issue URL fails a pull request" 1
run --vex "$tmp/fixed.json" "$filtered"; want "a fixed statement passes" 0
run --vex "$tmp/fixed.json" --release "$filtered"; want "a fixed statement passes a release" 0
run --vex "$tmp/unknown-status.json" "$critical"; want "an unknown VEX status fails a pull request" 1
run --vex "$tmp/unknown-status.json" --release "$critical"; want "an unknown VEX status fails a release" 1

# amd64 statement must not cover an arm64 finding.
cp "$not_affected_vex" "$tmp/vex-amd64-only.json"
run --vex "$tmp/vex-amd64-only.json" "$tmp/trivy-arm64.json"; want "an amd64 statement does not cover an arm64 finding" 1
run --vex "$tmp/vex-arm64.json" "$tmp/trivy-arm64.json"; want "an arm64 statement covers an arm64 finding" 0
run --vex "$tmp/vex-no-arch.json" "$tmp/trivy-arm64.json"; want "a statement without arch covers the same digest on arm64" 0

run --vex "$tmp/timestamps-newer-affected-last.json" "$critical"; want "the newer affected statement wins when it is last in the array" 0
grep -q "tracks an issue" "$tmp/out" || { echo "FAIL the newer affected warning was not the chosen statement (last)"; fails=$((fails + 1)); }
run --vex "$tmp/timestamps-newer-affected-first.json" "$critical"; want "the newer affected statement wins when it is first in the array" 0
grep -q "tracks an issue" "$tmp/out" || { echo "FAIL the newer affected warning was not the chosen statement (first)"; fails=$((fails + 1)); }
run --vex "$tmp/timestamps-newer-affected-last.json" --release "$critical"; want "the newer affected statement fails a release" 1
run --vex "$tmp/timestamps-conflict.json" "$critical"; want "conflicting statements with the same timestamp fail" 1

run --vex "$tmp/affected-issue.json" --release --release-exceptions "$release_exc_ok" "$critical"; want "an exact in-date release exception passes an affected release finding" 0
run --vex "$tmp/affected-issue.json" --release --release-exceptions "$tmp/release-exceptions-other-digest.json" "$critical"; want "a release exception for another digest fails" 1
run --vex "$tmp/affected-issue.json" --release --release-exceptions "$tmp/release-exceptions-other-arch.json" "$critical"; want "a release exception for another arch fails" 1
run --vex "$tmp/affected-issue.json" --release --release-exceptions "$tmp/release-exceptions-other-vuln.json" "$critical"; want "a release exception naming another vulnerability fails" 1
run --vex "$tmp/affected-issue.json" --release --release-exceptions "$tmp/no-such-release-exceptions.json" "$critical"; want "a missing release-exceptions file in a release fails" 1
run --vex "$tmp/affected-issue.json" --release --release-exceptions "$tmp/release-exceptions-expired.json" "$critical"; want "an expired release exception fails" 1
run --vex "$tmp/affected-issue.json" --release --release-exceptions "$tmp/release-exceptions-empty.json" "$critical"; want "an empty release exceptions list fails as before" 1
run --vex "$empty_vex" --release --release-exceptions "$release_exc_ok" "$zero"; want "a stale release exception exits 0" 0
grep -q "stale release exception" "$tmp/out" || { echo "FAIL a stale release exception did not warn"; fails=$((fails + 1)); }

# A report scanned by child digest is bound to its verified parent image and platform.
run --vex "$tmp/vex-dockerhub-not-affected.json" "$tmp/trivy-dockerhub.json"; want "a Docker Hub image matches its index.docker.io VEX repository_url" 0
run --vex "$tmp/vex-dockerhub-affected.json" --release --release-exceptions "$tmp/release-exceptions-dockerhub-images-form.json" "$tmp/trivy-dockerhub.json"; want "a Docker Hub release exception in images.txt form matches the VEX repository_url" 0
run --vex "$tmp/vex-dockerhub-affected.json" --release --release-exceptions "$tmp/release-exceptions-dockerhub-vex-form.json" "$tmp/trivy-dockerhub.json"; want "a Docker Hub release exception in VEX form also matches" 0

run --vex "$tmp/vex-arm64.json" --targets-file "$tmp/targets.txt" "$tmp/trivy-child-arm64.json"; want "a child manifest report maps to its parent index and arm64 statement" 0
run --vex "$not_affected_vex" --targets-file "$tmp/targets.txt" "$tmp/trivy-child-arm64.json"; want "an amd64 parent statement does not cover the arm64 child report" 1
run --vex "$tmp/vex-arm64.json" --targets-file "$tmp/targets.txt" "$critical"; want "a report that is not a verified scan target fails" 1

[[ $fails == 0 ]] && echo "PASS vex-gate_test" || exit 1
