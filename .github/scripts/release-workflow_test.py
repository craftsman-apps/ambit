#!/usr/bin/env python3
"""Test the release workflows.

release.yml calls release-build.yml (the reusable workflow that builds, signs and attests everything, SLSA Build level 3),
checks its result, and publishes the GitHub release last (Immutable releases: every file is uploaded to a draft first).
This test checks:
  - the release builds, signs and attests only inside release-build.yml, and release.yml only calls, checks and publishes;
  - no workflow grants a write permission at the top, every action is pinned by commit SHA, and the jobs that build
    have no `id-token` (nothing that runs build steps can sign);
  - the image is staged and the chart packaged once, the scan runs on them, and every job that publishes, signs, uploads
    or checks waits for a passing scan (a failed scan stops them; a job-level `if: always()` is caught);
  - the draft is the only job that creates the release, publish-release is the only job that publishes it, and
    nothing is uploaded after it.
"""

from __future__ import annotations

import re
import sys


def jobs_of(text):
    """The job blocks of a workflow: the text after the top-level `jobs:` line, cut at each 2-space key."""
    lines = text.splitlines()
    start = next((i for i, line in enumerate(lines) if line == "jobs:"), len(lines))
    jobs = {}
    current = None
    for line in lines[start + 1:]:
        match = re.match(r"^  ([A-Za-z0-9_-]+):\s*$", line)
        if match:
            current = match.group(1)
            jobs[current] = []
            continue
        if current is not None:
            jobs[current].append(line)
    return text, {name: "\n".join(lines) for name, lines in jobs.items()}


def needs_of(block):
    match = re.search(r"^\s{4}needs:\s*(.+)$", block, re.M)
    if not match:
        return set()
    value = match.group(1).strip()
    if value.startswith("["):
        return {x.strip().strip("'\"") for x in value.strip("[]").split(",") if x.strip()}
    return {value.strip("'\"")}


def if_of(block):
    match = re.search(r"^\s{4}if:\s*(.+)$", block, re.M)
    if not match:
        return None
    value = match.group(1).strip()
    if value.startswith("${{") and value.endswith("}}"):
        value = value[3:-2].strip()
    return value


def evaluate_condition(condition, outcomes, outputs):
    if condition is None:
        return True
    expr = condition
    expr = re.sub(r"!\s*contains\(github\.ref_name,\s*'-'\)", "True", expr)
    expr = re.sub(r"contains\(github\.ref_name,\s*'-'\)", "False", expr)
    expr = re.sub(r"always\(\)", "True", expr)
    expr = re.sub(r"cancelled\(\)", "False", expr)
    expr = re.sub(r"!\s*cancelled\(\)", "True", expr)
    expr = re.sub(r"failure\(\)", "True" if "failure" in outcomes.values() else "False", expr)
    expr = re.sub(
        r"needs\.([A-Za-z0-9_-]+)\.outputs\.([A-Za-z0-9_-]+)\s*==\s*'true'",
        lambda m: "True" if outputs.get(m.group(1), {}).get(m.group(2)) == "true" else "False",
        expr,
    )
    expr = re.sub(
        r"needs\.([A-Za-z0-9_-]+)\.outputs\.([A-Za-z0-9_-]+)\s*!=\s*'true'",
        lambda m: "False" if outputs.get(m.group(1), {}).get(m.group(2)) == "true" else "True",
        expr,
    )
    expr = re.sub(
        r"needs\.([A-Za-z0-9_-]+)\.result\s*==\s*'(success|skipped)'",
        lambda m: "True" if outcomes.get(m.group(1)) == m.group(2) else "False",
        expr,
    )
    # The workflow conditions use && and || over booleans; evaluate them safely without eval.
    tokens = re.findall(r"True|False|&&|\|\||!|\(|\)", expr)
    if not tokens:
        return False
    position = 0

    def parse_or():
        nonlocal position
        value = parse_and()
        while position < len(tokens) and tokens[position] == "||":
            position += 1
            right = parse_and()
            value = value or right
        return value

    def parse_and():
        nonlocal position
        value = parse_primary()
        while position < len(tokens) and tokens[position] == "&&":
            position += 1
            right = parse_primary()
            value = value and right
        return value

    def parse_primary():
        nonlocal position
        if position >= len(tokens):
            return False
        token = tokens[position]
        if token == "!":
            position += 1
            return not parse_primary()
        if token == "(":
            position += 1
            value = parse_or()
            if position < len(tokens) and tokens[position] == ")":
                position += 1
            return value
        position += 1
        return token == "True"

    result = parse_or()
    return bool(result)


def ancestors(jobs, name, seen=None):
    """Every job above `name` in the chain of `needs`."""
    seen = set() if seen is None else seen
    for dep in needs_of(jobs[name]):
        if dep in jobs and dep not in seen:
            seen.add(dep)
            ancestors(jobs, dep, seen)
    return seen


def simulate(text, forced, outputs=None):
    """Which jobs run, when the jobs in `forced` (name -> outcome) end that way and every other job that runs succeeds.

    A job without a status function in its `if` runs only when EVERY job above it in the chain of `needs` succeeded, not only the jobs
    it names: GitHub skips it when an ancestor was skipped, also when the job directly above it ran (checked on a real run, 2026-12-21)."""
    _text, jobs = jobs_of(text)
    outputs = outputs or {}
    outcomes = dict(forced)
    pending = set(jobs) - set(forced)
    while pending:
        progressed = False
        for name in sorted(pending):
            needs = needs_of(jobs[name])
            if any(dep in pending for dep in needs):
                continue
            pending.remove(name)
            progressed = True
            needs_ok = all(outcomes.get(dep) == "success" for dep in ancestors(jobs, name))
            condition = if_of(jobs[name])
            if condition is None:
                runs = needs_ok
            else:
                # A job-level `if` without a status function is also gated by success() of its needs.
                has_status = re.search(r"always\(\)|cancelled\(\)|failure\(\)", condition) is not None
                runs = evaluate_condition(condition, outcomes, outputs) and (needs_ok or has_status)
            outcomes[name] = "success" if runs else "skipped"
        if not progressed:
            for name in pending:
                outcomes[name] = "skipped"
            break
    return {name for name, outcome in outcomes.items() if outcome == "success"}


def inject_always(text, job):
    """The workflow with `if: ${{ always() }}` on one job (a job-level status override)."""
    def repl(match):
        block = match.group(0)
        if re.search(r"^    if:", block, re.M):
            return re.sub(r"^    if:.*$", "    if: ${{ always() }}", block, count=1, flags=re.M)
        return re.sub(r"^(    (?:runs-on|uses):.*)$", r"\1\n    if: ${{ always() }}", block, count=1, flags=re.M)

    return re.sub(rf"(?ms)^  {job}:\n.*?(?=^  [A-Za-z0-9_-]+:|\Z)", repl, text, count=1)


def permissions_of(block):
    """The job-level permissions as a dict (flow mapping on one line), or None."""
    match = re.search(r"^    permissions:\s*(\{.*\})\s*(?:#.*)?$", block, re.M)
    if not match:
        return None
    body = match.group(1).strip("{} ")
    return dict(x.strip().split(": ") for x in body.split(",") if x.strip())


def main():
    path = sys.argv[1] if len(sys.argv) > 1 else ".github/workflows/release.yml"
    build_path = path.replace("release.yml", "release-build.yml")
    release = open(path, encoding="utf-8").read()
    build = open(build_path, encoding="utf-8").read()
    _t, rj = jobs_of(release)
    _t, bj = jobs_of(build)
    fails = []

    def check(condition, message):
        if not condition:
            fails.append(message)

    # ---- both files: permissions and pinned actions
    for name, text in (("release.yml", release), ("release-build.yml", build)):
        check(re.search(r"^permissions: \{\}\s*$", text, re.M) is not None, f"{name}: workflow-level permissions must be {{}}")
        for uses in re.findall(r"^\s+(?:-\s+)?uses:\s*(\S+)", text, re.M):
            if uses.startswith("./"):
                continue
            check(re.search(r"@[0-9a-f]{40}$", uses) is not None, f"{name}: action not pinned by commit SHA: {uses}")
        for forbidden in ("gh release upload", "--clobber", "--draft=false", "gh release edit"):
            check(forbidden not in text, f"{name}: must not use `{forbidden}` (a published release is immutable)")

    # ---- release.yml only calls, checks and publishes
    for job in ("kind", "codeql-gate", "proof", "build", "highest", "supply-chain-check", "proven-report", "publish-release", "cli-channels", "cli-windows"):
        check(job in rj, f"release.yml: missing job {job}")
    check("uses: ./.github/workflows/release-build.yml" in rj.get("build", ""), "release.yml: build must call release-build.yml")
    # nothing is built before a successful release run on a GitHub-hosted runner exists for this commit (package AP8), except for a patch
    # release: Ambit Proven runs only for a minor or major release, and one script (release-kind.sh) decides which this tag is
    kind = rj.get("kind", "")
    check(needs_of(rj.get("build", "")) == {"kind", "proof"}, "release.yml: build must need kind and proof, and nothing else")
    check(needs_of(kind) == set() and permissions_of(kind) == {"contents": "read"}, "release.yml: kind must need nothing and have only contents read")
    check('out=$(.github/scripts/release-kind.sh "$GITHUB_REF_NAME" "$GITHUB_SHA")' in kind and "| tee -a \"$GITHUB_OUTPUT\"" in kind,
          "release.yml: kind must run release-kind.sh on the tag and the commit into a variable before it writes the output (a pipe from the script would hide a refused tag)")
    check(re.search(r"(?m)^    timeout-minutes: 10\s*$", kind) is not None, "release.yml: kind must have timeout-minutes: 10 (a hung gh call must not wait for 6 hours)")
    check("fetch-depth: 0" in kind and "sparse-checkout: .github/scripts" in kind and "persist-credentials: false" in kind,
          "release.yml: kind checks out the full history (is the commit on main?) but only .github/scripts, without a token")
    check(re.search(r"(?m)^\s+env: \{ GH_TOKEN: .*\}$", kind) is not None and not re.search(r"(?m)^    env:", kind),
          "release.yml: kind sets GH_TOKEN on the step that calls the script, not on the job")
    scan_text = open(path.replace("release.yml", "scan.yml"), encoding="utf-8").read()
    check(release.count('release-kind.sh "$GITHUB_REF_NAME"') == 1 and "release-kind.sh" not in re.sub(r"(?m)^\s*#.*$", "", scan_text),
          "the tag kind is decided once, by release-kind.sh in release.yml's job kind; scan.yml and release-build.yml do not run it again")
    check(re.search(r"=~|BASH_REMATCH|startsWith\(github\.ref_name", release) is None, "release.yml must not decide the tag kind with its own pattern")
    # the answer of kind goes to scan.yml as an input, through release-build.yml
    check('patch: "${{ needs.kind.outputs.patch }}"' in rj.get("build", "") and 'notes: "${{ needs.kind.outputs.notes }}"' in rj.get("build", ""),
          "release.yml: build must pass the answer of kind (patch and notes) to release-build.yml")
    check(re.search(r"(?m)^      patch:\n(?:        .*\n)*?        type: string\n        default: \"false\"", build) is not None
          and "patch_release: ${{ inputs.patch }}" in bj.get("scan", ""),
          "release-build.yml: the patch input is an optional string that defaults to false, and the scan job passes it to scan.yml as patch_release")
    # scan.yml: a patch release without a release run has no Pod Security result, and ONLY that release may go without it
    check(scan_text.count("--no-release-proof") == 1
          and 'if [ "$INPUT_RELEASE" = "true" ] && [ "$PATCH_RELEASE" = "true" ]; then release_flag+=(--no-release-proof); fi' in scan_text
          and "PATCH_RELEASE: ${{ inputs.patch_release }}" in scan_text,
          "scan.yml: --no-release-proof must be passed only in release mode and only when the input patch_release is 'true'")
    check("if: ${{ env.INPUT_RELEASE == 'true' && inputs.patch_release != 'true' }}" in scan_text
          and re.search(r"(?m)^      patch_release:\n(?:        .*\n)*?        type: string\n        default: \"false\"", scan_text) is not None,
          "scan.yml: the release-proof download is skipped only when patch_release is 'true' (an optional string that defaults to false)")
    scan_on = scan_text.split("\non:\n", 1)[1].split("\npermissions:", 1)[0]
    check(re.search(r"paths-ignore:\n(?:\s+- \"[^\n]+\"\n){5}(?=  schedule:)", scan_on) is not None
          and all(f'- "{g}"' in scan_on.split("paths-ignore:", 1)[1].split("schedule:", 1)[0]
                  for g in ("site/**", "docs/**", "README.md", "*.md", ".github/ISSUE_TEMPLATE/**"))
          and scan_on.count("paths-ignore:") == 1,
          "scan.yml: the push trigger must ignore exactly site/**, docs/**, README.md, *.md and .github/ISSUE_TEMPLATE/**, and nothing else may have paths-ignore")
    # NO JOB IS SKIPPED: only cli-channels and cli-windows (as before this change) have a job-level condition. proof and proven-report skip their
    # STEPS for a patch release, so no job below them is skipped by a skipped job above it (a job with no `if` is skipped when any job above it was).
    for name, block in rj.items():
        if name not in ("cli-channels", "cli-windows"):
            check(if_of(block) is None, f"release.yml: job {name} must have no job-level condition (a skipped job would skip every job below it)")
    check(needs_of(rj.get("proof", "")) == {"kind"} and {"kind", "proof", "build", "supply-chain-check"} <= needs_of(rj.get("proven-report", "")),
          "release.yml: proof must need kind; proven-report must need kind, proof, build and supply-chain-check")
    for name in ("proof", "proven-report"):
        block = rj.get(name, "")
        steps = re.split(r"(?m)^      - ", block.split("    steps:\n", 1)[1])[1:]
        for step in steps:
            title = step.splitlines()[0]
            gated = "        if: ${{ needs.kind.outputs.patch != 'true' }}\n" in step
            own = "steps.report.outcome == 'failure'" in step  # the last step of proven-report fails the job when its report step failed
            check(gated or own, f"release.yml: every step of {name} must be skipped for a patch release (if: needs.kind.outputs.patch != 'true'): {title}")
    check("steps.report.outcome == 'failure'" in rj.get("proven-report", ""), "release.yml: proven-report must keep its step that fails the job when the report step failed")
    check({"build", "highest", "supply-chain-check", "codeql-gate", "proven-report"} <= needs_of(rj.get("publish-release", "")),
          "release.yml: publish-release must need build, highest, supply-chain-check, codeql-gate and proven-report")
    check('PROVEN: "${{ needs.proven-report.outputs.files }}"' in rj.get("publish-release", ""),
          "release.yml: publish-release must pass the hash of the ambit-proven-* files of proven-report (empty for a patch release: draft-release.sh then refuses a draft that has any)")
    gate = rj.get("codeql-gate", "")
    check(needs_of(gate) == {"supply-chain-check"}
          and permissions_of(gate) == {"contents": "read", "security-events": "read"}
          and 'codeql-gate.py codeql-alerts.json codeql-analyses.json "$GITHUB_SHA"' in gate
          and "code-scanning/analyses?tool_name=CodeQL&ref=refs/heads/main&per_page=100\" > codeql-analyses.json" in gate and "&sha=" not in gate
          and re.search(r"(?m)^        shell: bash\s*$", gate) is not None,
          "release.yml: codeql-gate must come after supply-chain-check, read only security events, give codeql-gate.py the alerts, the analyses of main (the API ignores sha=) and the commit, and use shell: bash (pipefail)")
    proof = rj.get("proof", "")
    check(permissions_of(proof) == {"contents": "read", "actions": "read"}, "release.yml: proof must have only contents read and actions read")
    check(".github/scripts/proof-find.sh \"$GITHUB_SHA\" \"$GITHUB_REF_NAME\"" in proof, "release.yml: proof must look for the release-proof run of GITHUB_SHA on main or the release branch of the tag's line")
    check("name: release-proof" in proof and ".github/scripts/proof-artifact.sh \"$RUN\" \"ambit-proven-$GITHUB_SHA\" release-proof" in proof,
          "release.yml: proof must take the newest artifact of the run into this run as release-proof")
    check("workflow_dispatch" not in release and "inputs." not in release,
          "release.yml: must stay push-only (no workflow_dispatch input; releases are tag pushes with push provenance)")
    check("proof-release-gate.py --dir release-proof --commit \"$GITHUB_SHA\"" in proof
          and "--approved" not in proof
          and "if [ -f test/attack/cases.json ]; then attack=(--attack-cases-present); else attack=(); fi" in proof
          and "| tee -a \"$GITHUB_STEP_SUMMARY\"" in proof,
          "release.yml: proof must run the attack release gate and print its output to the log and the step summary")
    check("test/attack" in proof.split("sparse-checkout:", 1)[1].split("persist-credentials", 1)[0] if "sparse-checkout:" in proof else False,
          "release.yml: proof checkout must include test/attack to know whether the tagged commit has the attack cases")
    gate_steps = [s for s in re.split(r"(?m)^      - ", proof)[1:] if "proof-release-gate.py" in s]
    check(len(gate_steps) == 1, "release.yml: proof must have exactly one proof-release-gate.py step")
    if gate_steps:
        gate_step = gate_steps[0]
        if re.search(r"\|[ \t]*(?:tee|grep|head)\b", gate_step):
            check(re.search(r"(?m)^        shell: bash\s*$", gate_step) is not None,
                  "release.yml: the proof gate step pipes into another command and must set shell: bash (GitHub's default bash -e has no pipefail)")
    for forbidden in ("docker/build-push-action", "goreleaser", "attest-build-provenance", "cosign sign", "helm push",
                      "helm package", "gh release create", "imagetools create"):
        check(forbidden not in release, f"release.yml must not build, sign or attest: {forbidden}")
    check(needs_of(rj.get("supply-chain-check", "")) == {"build"}, "supply-chain-check must need build")
    check({"build", "supply-chain-check"} <= needs_of(rj.get("publish-release", "")),
          "publish-release must need build and supply-chain-check")
    check("draft-release.sh publish" in rj.get("publish-release", ""), "publish-release must publish the draft with draft-release.sh")
    # The Ambit Proven report (package AP10) is uploaded to the draft after the supply-chain check and before the release is
    # published, and publish-release publishes only a draft whose ambit-proven-* files are the ones that were uploaded.
    proven = rj.get("proven-report", "")
    check({"proof", "build", "supply-chain-check"} <= needs_of(proven), "proven-report must need proof, build and supply-chain-check")
    check("proven-report" in needs_of(rj.get("publish-release", "")), "publish-release must need proven-report (nothing is uploaded after it)")
    check('"$FILES" "$PROVEN"' in rj.get("publish-release", "") and "needs.proven-report.outputs.files" in rj.get("publish-release", ""),
          "publish-release must pass the hash of the uploaded ambit-proven-* files to draft-release.sh publish")
    check(permissions_of(proven) == {"contents": "write", "security-events": "read"}, "proven-report must have only contents write and security-events read")
    check(re.search(r"(?m)^    env:.*GH_TOKEN", proven) is None and proven.count("GH_TOKEN") >= 3,
          "proven-report must set GH_TOKEN on the steps that call gh, not on the job")
    for needle in ("name: release-proof", "name: scan-results", "hack/versions.py", "hack/proven-report.py", "draft-release.sh download", "draft-release.sh upload", "draft-release.sh hash"):
        check(needle in proven, f"proven-report must use {needle}")
    check("attest-build-provenance" not in proven and "gh release" not in proven,
          "proven-report must not build, attest or create a release")
    check("tool_name=CodeQL" in proven, "proven-report must ask only for the alerts of CodeQL (Scorecard writes its findings to the same list)")
    # A check that blocks stops the release: the generator exits 1 (--fail-on-blocking), the report is still uploaded, then the job fails.
    check("--fail-on-blocking" in proven and "--summary-md" in proven, "proven-report must run the generator with --fail-on-blocking and --summary-md")
    check(re.search(r"id: report\n\s+# [^\n]*\n\s+continue-on-error: true", proven) is not None, "the generator step of proven-report must have continue-on-error")
    check(proven.count("continue-on-error") == 1, "proven-report must have continue-on-error on one step only")
    stop = proven.split("- name: Stop the release when a check blocks it", 1)
    check(len(stop) == 2 and "steps.report.outcome == 'failure'" in stop[1] and "exit 1" in stop[1] and proven.index("draft-release.sh upload") < proven.index("Stop the release when a check blocks it"),
          "proven-report must fail in its last step, after the upload, when the generator step failed")
    check({"supply-chain-check", "publish-release"} <= needs_of(rj.get("cli-channels", "")),
          "cli-channels must need supply-chain-check and publish-release")
    check("cli-channels" in needs_of(rj.get("cli-windows", "")), "cli-windows must need cli-channels")
    chk = rj.get("supply-chain-check", "")
    for needle in ("draft-release.sh download", "check-release-files.sh", "check-image.sh", "check-chart.sh"):
        check(needle in chk, f"supply-chain-check must run {needle}")
    check("chart-ambit-digest" in chk and "chart-crds-digest" in chk, "supply-chain-check must check both charts by digest")
    check(permissions_of(rj.get("build", "")) == {"contents": "write", "packages": "write", "id-token": "write", "attestations": "write"},
          "the build call must grant exactly what the jobs of release-build.yml ask for")
    for name, block in rj.items():
        p = permissions_of(block)
        if name != "build":
            check(p is not None, f"release.yml: job {name} has no permissions")
            check(p is None or "attestations" not in p, f"release.yml: job {name} must not attest")
    check(re.search(r"signer-workflow\s+\S*/release\.yml", release) is None,
          "no attestation may be verified against release.yml: the signer is release-build.yml")
    check(len(re.findall(r"signer-workflow\s+\S*/release-build\.yml", release)) >= 2,
          "cli-channels and cli-windows must verify against release-build.yml")

    # ---- release-build.yml
    for job in ("stage", "scan", "files", "attest", "publish-oci", "draft"):
        check(job in bj, f"release-build.yml: missing job {job}")
    stage = bj.get("stage", "")
    check("go run ./cmd/presetcheck gate" in stage, "stage must run the preset gate")
    check(stage.index("go run ./cmd/presetcheck gate") < stage.index("docker/build-push-action@") if "go run ./cmd/presetcheck gate" in stage and "docker/build-push-action@" in stage else False,
          "the preset gate must run before the image is built")
    check("uses: docker/build-push-action@" in stage, "stage must build the image")
    check("platforms: linux/amd64,linux/arm64" in stage, "stage must build the console for both architectures")
    check("push: true" in stage, "stage must push the staged image")
    check(":scan-${{ github.run_id }}-${{ github.run_attempt }}" in stage, "stage must use a scan staging tag")
    check("helm package" in stage, "stage must package the chart once")
    check("name: release-chart" in stage, "stage must upload the release-chart artifact")
    for forbidden in ("gh release create", "helm push", "cosign sign", "docker buildx imagetools create", "attest-build-provenance"):
        check(forbidden not in stage, f"stage must not do release action: {forbidden}")

    scan = bj.get("scan", "")
    check("needs: stage" in scan, "scan must need stage")
    check("uses: ./.github/workflows/scan.yml" in scan, "scan must call the reusable scan workflow")
    check("release: true" in scan, "scan must run in release mode")
    check("console_image: ghcr.io/${{ github.repository_owner }}/ambit-console@${{ needs.stage.outputs.digest }}" in scan,
          "scan must receive the staged image digest")
    check("chart_version: ${{ needs.stage.outputs.version }}" in scan, "scan must receive the packaged chart version")

    files = bj.get("files", "")
    check("--skip=publish" in files and "goreleaser" in files, "files must run GoReleaser without publishing")
    check("id-token" not in (permissions_of(files) or {}), "files runs build steps and must not have id-token")
    check(len(re.findall(r"^\s+(?:-\s+)?uses: [^\n]*sbom-action/download-syft@", files, re.M)) == 1, "files must install syft once")
    attest = bj.get("attest", "")
    check("subject-path: \"release-files/*\"" in attest, "attest must attest every release file")
    check(".sigstore.json" in attest and "bundle-path" in attest, "attest must write one .sigstore.json per file from the bundle")
    check("actions/checkout" not in attest and "run: go " not in attest and "goreleaser" not in attest,
          "attest must run no code from the repository")
    check(permissions_of(attest) == {"contents": "read", "id-token": "write", "attestations": "write"},
          "attest must have only contents read, id-token and attestations")

    oci = bj.get("publish-oci", "")
    check(needs_of(oci) == {"stage", "scan", "attest"}, "publish-oci must need stage, scan and attest")
    check("docker buildx imagetools create" in oci, "publish-oci must promote the scanned digest")
    check('helm push "release-chart/' in oci, "publish-oci must push the scanned chart archive")
    check(len(re.findall(r"cosign sign --yes", oci)) == 3, "publish-oci must sign the image and both charts")
    check(len(re.findall(r"uses: actions/attest-build-provenance@", oci)) == 3, "publish-oci must attest the image and both charts")
    check(oci.count("push-to-registry: true") == 3, "every OCI attestation must be pushed to the registry")
    check("artifacthub.io" in oci and "application/vnd.cncf.artifacthub.repository-metadata.layer.v1.yaml" in oci,
          "publish-oci must push the Artifact Hub metadata with its media type")
    for forbidden in ("uses: docker/build-push-action@", "helm package", "goreleaser"):
        check(forbidden not in oci, f"publish-oci must not rebuild: {forbidden}")
    check("cosign sign --yes" in oci and oci.index("cosign sign --yes") < oci.index("docker buildx imagetools create"),
          "publish-oci must sign the image before it gets the release tag")
    check("needs.stage.outputs.charts" in oci and "needs.stage.outputs.charts" not in stage and "steps.pack.outputs.charts" in stage,
          "publish-oci must check that the chart archives have the hash that stage packaged and scanned")

    draft = bj.get("draft", "")
    check({"stage", "attest", "publish-oci"} <= needs_of(draft), "draft must need stage, attest and publish-oci")
    # the notes of a patch release are data: an input read through the environment, put in front of the generated notes
    check(re.search(r"(?m)^    inputs:\n      notes:\n(?:        .*\n)*?        type: string\n        default: \"\"", build) is not None,
          "release-build.yml: the notes input must be an optional string that defaults to empty")
    check(len(re.findall(r"\$\{\{\s*inputs\.notes\s*\}\}", build)) == 1 and 'NOTES: "${{ inputs.notes }}"' in draft,
          "release-build.yml: inputs.notes must be read once, through the environment of the draft job")
    check('lead=(); if [ -n "$NOTES" ]; then lead=(--notes "$NOTES"); fi' in draft and '--generate-notes "${lead[@]}"' in draft,
          "release-build.yml: the draft must put a non-empty NOTES in front of the generated notes (--notes with --generate-notes)")
    check("gh release create" in draft and "--draft" in draft, "draft must create the release as a draft")
    check("--latest=false" in draft, "the draft must not be the latest release")
    check("release-bundles/*" in draft and "release-files/*" in draft, "draft must upload every file and every bundle")
    check(sum("gh release create" in block for block in bj.values()) == 1, "only the draft job creates the release")

    # ---- only a tag push in craftsman-apps/ambit may run release-build.yml (it is reusable and public: other repositories can call it)
    steps = re.split(r"(?m)^      - ", stage)[1:]
    guard = steps[0] if steps else ""
    check("name: Only a tag push in craftsman-apps/ambit may run this workflow" in guard
          and '[ "$REPO" = craftsman-apps/ambit ]' in guard and '[ "$EVENT" = push ]' in guard and "[[ $REF == refs/tags/v* ]]" in guard
          and "github.repository }}" in guard and "github.event_name }}" in guard and "github.ref }}" in guard and "exit 1" in guard,
          "the first step of stage must fail unless the repository is craftsman-apps/ambit, the event is push and the ref is refs/tags/v*")
    check("${{" not in re.sub(r"env: \{[^\n]*\}", "", guard), "the guard must read the github context through env, not inline in the script")
    check("name: The tagged commit is on main or on the release branch of its line" in stage
          and 'git merge-base --is-ancestor "$GITHUB_SHA" origin/main' in stage
          and 'git merge-base --is-ancestor "$GITHUB_SHA" "origin/$line"' in stage
          and 'line="release-$(printf \'%s\' "${GITHUB_REF_NAME#v}" | cut -d. -f1,2)"' in stage
          and "origin/release-" not in stage,
          "stage must fail unless the tagged commit is on main or on the release branch of the tag's own line (release-<major>.<minor>), and on no other branch")

    def closure(job, seen=None):
        seen = set() if seen is None else seen
        for dep in needs_of(bj.get(job, "")):
            if dep not in seen:
                seen.add(dep)
                closure(dep, seen)
        return seen

    for job in ("files", "attest", "publish-oci", "draft"):
        check("stage" in closure(job), f"{job} must depend on stage (the guard), directly or through other jobs")

    # ---- no build cache that another job can write (SLSA Build L3: isolated builds)
    check("actions/cache" not in build and "cache-from" not in build and "cache-to" not in build,
          "release-build.yml must not use actions/cache or a build cache")
    setups = re.findall(r"uses: actions/setup-go@\S+[^\n]*\n\s+with: ([^\n]*)", build)
    check(len(setups) >= 2 and all("cache: false" in w for w in setups), "every setup-go step of release-build.yml must set cache: false")
    check(len(re.findall(r"uses: actions/setup-go@", build)) == len(setups), "every setup-go step of release-build.yml needs a with: line with cache: false")
    for name, text in (("release-build.yml", build), ("scan.yml", open(path.replace("release.yml", "scan.yml"), encoding="utf-8").read())):
        helm = re.findall(r"uses: azure/setup-helm@\S+[^\n]*\n\s+with: ([^\n]*)", text)
        check(len(helm) == len(re.findall(r"uses: azure/setup-helm@", text)) and all(re.search(r"version: v\d+\.\d+\.\d+\b", w) for w in helm),
              f"{name}: every setup-helm step must pin an exact Helm version")

    # ---- the supply-chain-check token is only on the steps that call gh
    check(re.search(r"(?m)^    env:.*GH_TOKEN", chk) is None, "supply-chain-check must not set GH_TOKEN for the whole job")
    check(chk.count("GH_TOKEN") >= 4, "the steps of supply-chain-check that call gh must set GH_TOKEN themselves")

    # ---- every verify command checks the source: cosign (repository, trigger, exact identity), gh (--source-ref)
    root = path.rsplit(".github/workflows/", 1)[0] or "./"
    sources = ["docs/compliance.md", "docs/install.md", ".github/scripts/check-image.sh", ".github/scripts/check-chart.sh",
               ".github/scripts/check-release-files.sh", ".github/workflows/release.yml", ".github/workflows/winget-first.yml"]
    for rel in sources:
        lines = open(root + rel, encoding="utf-8").read().splitlines()
        for i, line in enumerate(lines):
            m = re.search(r"(?:^|[\s{(])(cosign verify|gh attestation verify) ", line)
            if not m or line.lstrip().startswith("#") or "`" in line:
                continue
            command = line
            j = i
            while lines[j].rstrip().endswith("\\") and j + 1 < len(lines):
                j += 1
                command += " " + lines[j]
            if m.group(1) == "cosign verify":
                check("--certificate-github-workflow-repository craftsman-apps/ambit" in command and "--certificate-github-workflow-trigger push" in command,
                      f"{rel}:{i + 1}: cosign verify must check the source repository and the push trigger")
                check("--certificate-identity " in command and "identity-regexp" not in command,
                      f"{rel}:{i + 1}: cosign verify must use the exact identity, not a regexp")
            else:
                check("--source-ref" in command, f"{rel}:{i + 1}: gh attestation verify must check --source-ref")
                check("--repo" in command, f"{rel}:{i + 1}: gh attestation verify must check --repo")

    # ---- Artifact Hub metadata: only repositoryID
    check("may hold only repositoryID" in oci and "repositoryID: " in oci, "publish-oci must fail on an artifacthub-repo.yml with any key but repositoryID")

    # The files themselves: one repositoryID line (a UUID) and nothing else, for each chart.
    for chart in ("ambit", "ambit-crds"):
        rel = f"charts/{chart}/artifacthub-repo.yml"
        content = open(root + rel, encoding="utf-8").read()
        check(re.fullmatch(r"repositoryID: [0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\n", content) is not None,
              f"{rel} must hold only one line, repositoryID: <UUID>")

    # ---- a failed scan stops everything after it
    after_scan = simulate(build, {"scan": "failure"}, {})
    check(after_scan == {"stage"}, f"jobs of release-build.yml that run after a failed scan: {sorted(after_scan - {'stage'})}")
    ok = simulate(build, {}, {})
    check(ok == set(bj), f"with a passing scan every job of release-build.yml must run, but {sorted(set(bj) - ok)} do not")
    # The caller: `build` fails when a job in it fails; nothing that checks, publishes or announces may run.
    after_build = simulate(release, {"build": "failure"}, {"highest": {"highest": "true"}})
    free = {"kind"}
    check(after_build <= free | {"proof"}, f"jobs of release.yml that run after a failed build: {sorted(after_build - free - {'proof'})}")
    minor = {"kind": {"patch": "false"}, "highest": {"highest": "true"}}
    patch = {"kind": {"patch": "true"}, "highest": {"highest": "true"}}
    # No successful release-proof run: nothing at all runs after the proof job (nothing is built, staged, signed or published).
    after_proof = simulate(release, {"proof": "failure"}, minor)
    check(after_proof == free, f"jobs of release.yml that run after a failed proof: {sorted(after_proof - free)}")
    # A tag that release-kind.sh refuses (kind fails) runs nothing: no proof, no build, no publish.
    after_kind = simulate(release, {"kind": "failure"}, {"highest": {"highest": "true"}})
    check(after_kind == set(), f"jobs of release.yml that run after a failed kind: {sorted(after_kind)}")
    # A failed CodeQL gate stops every release, patch releases too.
    for name, answers in (("minor", minor), ("patch", patch)):
        after = simulate(release, {"codeql-gate": "failure"}, answers)
        check(not (after & {"publish-release", "cli-channels", "cli-windows"}), f"a {name} release publishes after a failed codeql-gate: {sorted(after)}")
    # A proof or proven-report that FAILED (not skipped) opens nothing, whatever kind says.
    for name, answers in (("minor", minor), ("patch", patch)):
        check("build" not in simulate(release, {"proof": "failure"}, answers), f"a {name} release builds after a failed proof")
        check("publish-release" not in simulate(release, {"proven-report": "failure"}, answers), f"a {name} release publishes after a failed proven-report")
    # A minor or major release runs every job, proof and proven-report included.
    ok = simulate(release, {}, minor)
    check(ok == set(rj), f"with a passing build every job of release.yml must run, but {sorted(set(rj) - ok)} do not")
    # A patch release runs every job too (no job is skipped; proof and proven-report skip their steps): a skipped job would skip the jobs below it.
    ok_patch = simulate(release, {}, patch)
    check(ok_patch == set(rj), f"with patch=true every job of release.yml must still run, but {sorted(set(rj) - ok_patch)} do not")
    # ... and the checks still stop it: a failed build, supply-chain-check or highest publishes nothing, also for a patch release.
    for failed in ("build", "supply-chain-check", "highest"):
        after = simulate(release, {failed: "failure"}, patch)
        check(not (after & {"publish-release", "cli-channels", "cli-windows"}), f"a patch release publishes after a failed {failed}: {sorted(after)}")
    # A job of the chain that did not run (skipped) publishes nothing: a skipped proof, proven-report or codeql-gate opens no release.
    for skipped in ("proof", "proven-report", "codeql-gate"):
        after = simulate(release, {skipped: "skipped"}, minor)
        check(not (after & {"publish-release", "cli-channels", "cli-windows"}) and ("build" not in after or skipped != "proof"),
              f"a minor release goes on after a skipped {skipped}: {sorted(after)}")
    # An unknown kind answer (no output) is not patch=true.
    unknown = simulate(release, {}, {"highest": {"highest": "true"}})
    check(unknown == set(rj), f"without a patch=true answer every job must run, but {sorted(set(rj) - unknown)} do not")
    # The check stops the release: a failed supply-chain-check keeps the draft unpublished and the channels untouched.
    after_check = simulate(release, {"supply-chain-check": "failure"}, {"highest": {"highest": "true"}})
    check(not (after_check & {"proven-report", "publish-release", "cli-channels", "cli-windows"}),
          f"jobs that run after a failed supply-chain-check: {sorted(after_check & {'proven-report', 'publish-release', 'cli-channels', 'cli-windows'})}")
    # A failed proven-report keeps the draft unpublished and the channels untouched.
    after_report = simulate(release, {"proven-report": "failure"}, {"highest": {"highest": "true"}})
    check(not (after_report & {"publish-release", "cli-channels", "cli-windows"}),
          f"jobs that run after a failed proven-report: {sorted(after_report & {'publish-release', 'cli-channels', 'cli-windows'})}")

    # The regression: a job-level `if: always()` on a job after the scan must be caught by the simulation above.
    for job in ("files", "attest", "publish-oci", "draft"):
        tampered = inject_always(build, job)
        if tampered == build:
            check(False, f"could not inject an always() override into {job}")
        else:
            check(len(simulate(tampered, {"scan": "failure"}, {}) - {"stage"}) > 0, f"failed-scan regression missed an always() override on {job}")
    tampered = inject_always(release, "build")
    check(tampered != release and "build" in simulate(tampered, {"proof": "failure"}, {"highest": {"highest": "true"}}),
          "failed-proof regression missed an always() override on build")
    for job in ("supply-chain-check", "proven-report", "publish-release", "cli-channels"):
        tampered = inject_always(release, job)
        if tampered == release:
            check(False, f"could not inject an always() override into {job}")
        else:
            runs = simulate(tampered, {"build": "failure"}, {"highest": {"highest": "true"}})
            check(job in runs, f"failed-build regression missed an always() override on {job}")

    if fails:
        for fail in fails:
            print(f"FAIL release-workflow: {fail}")
        return 1
    print("PASS release-workflow_test")
    return 0


if __name__ == "__main__":
    sys.exit(main())
