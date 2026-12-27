#!/usr/bin/env python3
"""Join the results of every check of a release into one file, ambit-proven-<version>.json (package AP10).

  python3 -I hack/proven-report.py --version 0.9.0 --commit <40-hex> --date 2027-01-20 \
      --proof-dir release-proof --scan-summary scan-results/scan-summary.json --scan-dir scan-results \
      --versions versions.json --release-dir rel --supply-chain-result success \
      --image-digest sha256:... --chart-digest ambit=sha256:... --chart-digest ambit-crds=sha256:... \
      --scorecard scorecard.json --best-practices best-practices.json --codeql codeql-alerts.json \
      --raw-dir proven-assets --out proven-assets/ambit-proven-0.9.0.json

Every input is optional. A check whose input is missing or unreadable is written with status "not_run" and a reason, and
has no value: the report never shows a value that no check produced. Standard library only. The release workflow
(release.yml, job proven-report) runs this script and attaches the report and the raw files (--raw-dir) to the draft release.

Fields of the report (schema "ambit.proven-report/v1"):
  version, tag, commit, date          the release: version without "v", tag with "v", the commit, the release day (UTC)
  generatedAt                         UTC time the file was made
  summary                             {passed, warned, failed, notRun, info}: counts of the checks below by status
  result                              "failed" when blocking is not empty, "passed with warnings" when a check warns or did not run
                                      with an allowed reason, otherwise "passed"
  blocking[]                          the checks that stop the release: {id, title, kind, reason}. kind is "failed" (a check failed;
                                      an open CodeQL alert of Critical, High or Medium severity fails the CodeQL check) or "not_run"
                                      (a check did not run and is not on the allow list).
                                      Two checks follow the owner's launch fallbacks: Trivy fails only for a hit without a statement
                                      in an image that Ambit builds (hits only in upstream images warn, with the count), and SLSA
                                      warns, and names the file kinds that have Build L3, when it is verified for some kinds only.
  measuredOn                          the machine of the speed numbers of the release run (the load, restart and rollback results name
                                      their own processor in their summary): label, runner, cpu, memory, os image, kind,
                                      kubernetes, run link), or null when runner.json is missing
  checks[]                            one entry per check:
      id, group                       stable id (also the page anchor); group is secure, measured, reliable or current
      title                           name of the check
      status                          pass | warn | fail | not_run | info (info: a score that has no release gate)
      gate                            true when a failed result blocks the release
      value                           the result as a short text, null when status is not_run
      summary                         one or two plain sentences
      reason                          why the check is not_run, warned or failed (empty when it passed)
      allowedReason                   only on a not_run check that is on the allow list (hack/proven-allowed-not-run.json, one
                                      entry per check id with a written reason): the reason why it may stay not run, else absent
      detail                          numbers for the page (differs by check)
      raw                             {file, url} of the raw result attached to the release, or null
  comparison                          the previous release and this one, measured one after the other on the same cluster
                                      (previous, rows[{case, rate, previous{p50_ms,p95_ms,p99_ms}, candidate{...}, p99Reason}],
                                      notComparable[{baseline, rate, cases, reason, previous{p50_ms,p99_ms}, candidate{...}}], rule),
                                      or null. The values are the added time of each release: the case minus the direct baseline of the
                                      same release at the same rate; the raw times stay in the raw file
                                      ambit-proven-<version>-proof-summary.json. Only what is comparable is shown: the rows of a
                                      baseline (llm-direct or mcp-direct) at a rate are in `rows` only when the two releases agree on
                                      that direct baseline (see BASELINE_LIMITS); otherwise they are in `notComparable` with the direct
                                      numbers of both releases and the reason. A 99th percentile is null, with a p99Reason, when the
                                      sender of a measurement was late by more than MAX_SENDER_LAG_P99_MS at its own 99th percentile,
                                      or its lag was not recorded (see lag_problem). `added` rows follow the same p99 rule.
  versions                            rows of hack/versions.py for the parts of other projects, each part once (name, pinned, newest on its
                                      line, newest overall, advisories), or null; Ambit's own parts are left out
  attack                              counts of the four lists (tested, out_of_scope, failed, not_run, total) and the link to
                                      docs/attack-tests.md, or null
  notCovered[]                        {title, text, when}: what the report does not cover yet
  marks[]                             the strip of the homepage: {id, label, value, detail, href}; only marks with a value from a
                                      check that ran, at most 8 (the owner's launch wording; fallbacks in marks())
"""

from __future__ import annotations

import argparse
import datetime
import json
import os
import re
import shutil
import sys

SCHEMA = "ambit.proven-report/v1"
LABEL = "measured on a GitHub-hosted runner"
MAX_MARKS = 8
REPO = "craftsman-apps/ambit"
ATTACK_DOC = "/docs/attack-tests"
# What makes two releases comparable (package BF). The previous release and this one are measured on one cluster, one after the other,
# and each has the direct baselines (llm-direct, mcp-direct: the same requests without Ambit). Ambit is not in that path, so a baseline
# that moved between the two measurements moved because the cluster did, and the added times are not comparable. The comparison of a
# baseline at a rate is shown only when, for the median and the 99th percentile, the larger value is at most `ratio` above the smaller
# or at most `floor_ms` above it (the floor is two steps of the 0.1 ms the tool prints: below it a ratio only counts rounding).
# Evidence (the five release runs 50210385163, 50221393689, 50269774236, 50300586887 and 50345211681, which measured the previous
# release on cluster 1 and the candidate on cluster 2): the 20 baseline pairs (4 baselines x 5 runs) moved by 11 to 48 % at the median
# (1.1 to 1.5 times) and by 2.4 to 4.6 times at the 99th percentile, so all 20 are outside these limits; the spread between the three
# runs of one cell of one release (highest minus lowest, over the median) is 6 % at the median and 15 % at the 99th percentile for half
# of the 40 direct cells, so the limits accept ordinary noise and refuse a cluster that is 2 to 4 times worse.
BASELINE_LIMITS = {"p50_ms": {"ratio": 0.10, "floor_ms": 0.2}, "p99_ms": {"ratio": 0.25, "floor_ms": 0.5}}
# A 99th percentile is claimed only from measurements whose sender (test/load) was late by at most this at its own 99th percentile:
# the load tool measures from the scheduled time of a request, so a late sender adds its lateness to the requests of the tail. The sender
# has a floor: in the two measure-only runs of package BF (50378248743, 50378266927; 48 cells of 3 runs each, on a quiet runner with the
# node at 5 to 24 % CPU) the median of the three runs of every cell had a lag at the 99th percentile of 1.06 to 1.08 ms (single runs 1.0 to
# 1.6 ms), the same for the direct baselines and for the cases. 2 ms is about twice that floor: a late wake-up of a busy node is caught, the
# floor is not, and it is below the 99th percentile of the quietest direct baseline (2.3 ms).
MAX_SENDER_LAG_P99_MS = 2.0
BENCH_PAIRS = (("llm-jwt", "llm-direct"), ("llm-key", "llm-direct"), ("mcp-mask", "mcp-direct"), ("mcp-compress", "mcp-direct"))
LISTS = (
    ("owasp-agentic", "OWASP Top 10 for Agentic Applications"),
    ("owasp-mcp", "OWASP MCP Top 10"),
    ("owasp-llm", "OWASP Top 10 for LLM Applications"),
    ("mitre-atlas", "MITRE ATLAS"),
)
NOT_COVERED = [
    {"title": "Gateway API conformance", "text": "The official Gateway API conformance tests are not run yet.", "when": "Next"},
    {"title": "Independent security audit", "text": "No outside firm has audited Ambit yet.", "when": "Later"},
]


def read_json(path, what="file", expect=(dict,)):
    """(document, problem): the problem is a plain sentence when the file is missing, not JSON, or not a JSON object (or the types in expect)."""
    if not path:
        return None, f"no {what} was available"
    try:
        with open(path, encoding="utf-8") as f:
            doc = json.load(f)
    except FileNotFoundError:
        return None, f"{os.path.basename(path)} is missing"
    except (OSError, ValueError) as err:
        return None, f"{os.path.basename(path)} cannot be read: {err}"
    if not isinstance(doc, expect):
        return None, f"{os.path.basename(path)} is not a JSON {' or '.join('list' if t is list else 'object' for t in expect)}"
    return doc, None


def check(cid, group, title, status, value=None, summary="", reason="", detail=None, gate=True, raw=None):
    return {"id": cid, "group": group, "title": title, "status": status, "gate": gate, "value": value, "summary": summary,
            "reason": reason, "detail": detail or {}, "raw": raw}


def not_run(cid, group, title, reason, gate=True):
    return check(cid, group, title, "not_run", None, "This check did not run for this release.", reason, gate=gate)


class Raw:
    """The raw files of the release: copies them into --raw-dir under ambit-proven-<version>-<name> and says where they are."""

    def __init__(self, version, tag, repo, directory):
        self.prefix, self.base, self.directory = f"ambit-proven-{version}-", f"https://github.com/{repo}/releases/download/{tag}/", directory
        self.files = []

    def add(self, name, source):
        if not source or not os.path.isfile(source):
            return None
        asset = self.prefix + name
        if self.directory:
            os.makedirs(self.directory, exist_ok=True)
            shutil.copyfile(source, os.path.join(self.directory, asset))
        self.files.append(asset)
        return {"file": asset, "url": self.base + asset}


def plural(n, word):
    return word if n == 1 else word + "s"


def stops(n):
    return f"{n} check stops" if n == 1 else f"{n} checks stop"


def num(v, digits=1):
    return f"{v:.{digits}f}"


# ---- Secure ----------------------------------------------------------------------------------------------------------


def scorecard_check(path, raw):
    title = "OpenSSF Scorecard"
    doc, problem = read_json(path, "Scorecard answer")
    if doc is None:
        return not_run("scorecard", "secure", title, problem, gate=False)
    score = doc.get("score")
    if isinstance(score, bool) or not isinstance(score, (int, float)):
        return not_run("scorecard", "secure", title, "the Scorecard answer has no score", gate=False)
    checks = sorted(
        ({"name": c.get("name"), "score": c.get("score")} for c in doc.get("checks") or [] if isinstance(c, dict) and c.get("name")),
        key=lambda c: (c["score"] if isinstance(c["score"], (int, float)) else 99, c["name"]))
    return check("scorecard", "secure", title, "info", f"Score {num(score)} / 10",
                 "About 18 automated checks of the repository, each scored 0 to 10, with one weighted total. Read from scorecard.dev when the report was made.",
                 detail={"score": score, "date": doc.get("date"), "commit": (doc.get("repo") or {}).get("commit"), "lowest": checks[:8]},
                 gate=False, raw=raw.add("scorecard.json", path))


def best_practices_check(path, raw):
    title = "OpenSSF Best Practices badge"
    doc, problem = read_json(path, "Best Practices answer", (dict, list))
    if isinstance(doc, list):  # projects.json?url=... answers a list; the project of this repository is the first
        doc = doc[0] if doc and isinstance(doc[0], dict) else None
        problem = problem or ("bestpractices.dev has no project for this repository" if doc is None else None)
    if doc is None:
        return not_run("bestpractices", "secure", title, problem or "no project found", gate=False)
    level = str(doc.get("badge_level") or "").lower()
    baseline = str(doc.get("baseline_badge_level") or doc.get("baseline_level") or "").lower()
    percent = doc.get("badge_percentage_0")
    parts = []
    if level in ("passing", "silver", "gold"):
        parts.append(level.capitalize())
    if baseline in ("baseline-1", "baseline-2", "baseline-3", "1", "2", "3"):
        parts.append("Baseline " + baseline[-1])
    value = ", ".join(parts) if parts else "No badge yet"
    return check("bestpractices", "secure", title, "info", value,
                 "The project answers each criterion with a reason, and anyone can read the answers on bestpractices.dev.",
                 detail={"level": level or None, "baseline": baseline or None, "passingPercent": percent, "url": doc.get("url")},
                 gate=False, raw=raw.add("best-practices.json", path))


def supply_checks(release_dir, result, image_digest, chart_digests, raw_note):
    """slsa, sigstore and sbom from the draft release's files and the result of the supply-chain-check job."""
    titles = {"slsa": "SLSA Build level 3", "sigstore": "Sigstore signatures", "sbom": "SBOM (software bill of materials)"}
    if not release_dir or not os.path.isdir(release_dir) or result not in ("success", "failure", "cancelled", "skipped"):
        why = "the files of the draft release were not available" if not release_dir or not os.path.isdir(release_dir) else "the result of supply-chain-check was not available"
        return [not_run(k, "secure", t, why) for k, t in titles.items()]
    names = sorted(os.listdir(release_dir))
    archives = [n for n in names if re.match(r"^ambit_(linux|darwin|windows)_(amd64|arm64)\.(tar\.gz|zip)$", n)]
    bundles = [n for n in names if n.endswith(".sigstore.json")]
    sboms = [n for n in names if n.endswith(".sbom.json")]
    kinds = {"cli": bool(archives) and all(a + ".sigstore.json" in names for a in archives),
             "image": bool(image_digest), "charts": all(chart_digests.get(c) for c in ("ambit", "ambit-crds"))}
    passed = result == "success"
    detail = {"kinds": kinds, "files": len([n for n in names if not n.endswith(".sigstore.json")]), "bundles": len(bundles),
              "sboms": len(sboms), "archives": len(archives), "imageDigest": image_digest or None, "chartDigests": chart_digests}
    names_of = {"cli": "CLI files", "image": "image", "charts": "charts"}
    have = [names_of[k] for k, v in kinds.items() if v]
    lacking = [names_of[k] for k, v in kinds.items() if not v]
    # Owner's launch fallback: Build L3 for some file kinds but not all is a warning that names the kinds; it fails only when the
    # verification itself failed or no file kind has verified provenance.
    if not passed:
        reason, level = f"the supply-chain-check job ended with {result}", "fail"
    elif not have:
        reason, level = "no file kind has verified build provenance or signature", "fail"
    elif lacking:
        reason, level = f"Build L3 is verified for {' and '.join(have)}, not yet for {' and '.join(lacking)}", "warn"
    else:
        reason, level = "", "pass"
    status = "pass" if passed else "fail"
    out = []
    out.append(check("slsa", "secure", titles["slsa"], level, "Build L3" if all(kinds.values()) else ("Build L3: " + " and ".join(have) if have else "None"),
                     "Every file kind has build provenance from the reusable release-build.yml workflow, checked with gh attestation verify on this tag.",
                     reason, detail))
    sig_names = {"cli": "CLI", "image": "Image", "charts": "charts"}
    out.append(check("sigstore", "secure", titles["sigstore"], "pass" if passed and have else "fail", ", ".join(sig_names[k] for k in ("image", "cli", "charts") if kinds[k]) or "None",
                     "The image and both charts carry a cosign signature, and every CLI file has a .sigstore.json bundle; supply-chain-check verified them against the digests that the build pushed.",
                     "" if passed and have else reason, detail))
    out.append(check("sbom", "secure", titles["sbom"], status if sboms else "fail", f"{len(sboms)} SBOM {plural(len(sboms), 'file')}",
                     "One SPDX file for each CLI archive and each image platform; the check fails when one is missing or is not SPDX.",
                     reason or ("" if sboms else "the draft has no SBOM file"), detail))
    return out


def codeql_check(path, raw):
    title = "CodeQL"
    doc, problem = read_json(path, "list of CodeQL alerts", (list,))
    if doc is None:
        return not_run("codeql", "secure", title, problem)
    sev = {"critical": 0, "high": 0, "medium": 0, "low": 0, "other": 0}
    # The alerts API lists every code-scanning tool (Scorecard writes its findings there too); only CodeQL's alerts count here.
    doc = [a for a in doc if not ((a or {}).get("tool") or {}).get("name") or a["tool"]["name"] == "CodeQL"]
    for alert in doc:
        rule = (alert or {}).get("rule") or {}
        level = str(rule.get("security_severity_level") or rule.get("severity") or "other").lower()
        sev[level if level in sev else {"error": "high", "warning": "medium", "note": "low"}.get(level, "other")] += 1
    total = len(doc)
    blocking = sev["critical"] + sev["high"] + sev["medium"]
    if blocking:
        status = "fail"
        reason = (f"{sev['critical']} Critical, {sev['high']} High and {sev['medium']} Medium alerts are open: a security follow-up of "
                  "Medium or higher stops the release. Fix it, or dismiss a false positive in GitHub with a reason, before the tag.")
    elif total:
        status, reason = "warn", f"{total} open {plural(total, 'alert')} of Low severity; they do not stop the release"
    else:
        status, reason = "pass", ""
    return check("codeql", "secure", title, status, "0 open alerts" if not total else f"{total} open {plural(total, 'alert')}",
                 "Open code-scanning alerts of the repository when the report was made (Go and TypeScript).", reason,
                 {"open": total, "bySeverity": sev}, raw=raw.add("codeql-alerts.json", path))


def govulncheck_check(scan, raw_scan):
    title = "govulncheck"
    g = ((scan or {}).get("tools") or {}).get("govulncheck")
    if not isinstance(g, dict):
        return not_run("govulncheck", "secure", title, "scan-summary.json has no govulncheck result" if scan else "scan-summary.json is missing")
    reachable = g.get("reachable")
    if not isinstance(reachable, int):
        return not_run("govulncheck", "secure", title, "scan-summary.json has no reachable count")
    return check("govulncheck", "secure", title, "pass" if reachable == 0 else "fail", f"{reachable} reachable",
                 "Go code: no reachable vulnerability in the functions that Ambit calls. Findings in modules or packages that are not called are counted apart.",
                 "" if reachable == 0 else f"{reachable} {'vulnerability is' if reachable == 1 else 'vulnerabilities are'} reachable from Ambit's code",
                 {"reachable": reachable, "findings": g.get("findings"), "packageOnly": g.get("packageOnly"), "moduleOnly": g.get("moduleOnly")}, raw=raw_scan)


def own_image_counts(scan_dir, expected=None):
    """(critical, high) of the console image from the Trivy reports (after the VEX file), or None when a report is missing: expected is the
    number of console image reports that the scan summary lists (one for each platform); None when it lists none."""
    trivy = os.path.join(scan_dir or "", "trivy")
    if not scan_dir or not os.path.isdir(trivy):
        return None
    total = {"CRITICAL": 0, "HIGH": 0}
    found = 0
    for name in sorted(os.listdir(trivy)):
        if "ambit-console" not in name or not name.endswith(".json"):
            continue
        doc, _ = read_json(os.path.join(trivy, name))
        if not isinstance(doc, dict):
            return None
        found += 1
        for res in doc.get("Results") or []:
            for v in res.get("Vulnerabilities") or []:
                if v.get("Severity") in total:
                    total[v["Severity"]] += 1
    return (total["CRITICAL"], total["HIGH"]) if found and found == expected else None


def trivy_check(scan, scan_dir, raw_scan):
    title = "Trivy image scan"
    t = ((scan or {}).get("tools") or {}).get("trivy")
    if not isinstance(t, dict) or not isinstance(t.get("remainingCriticalHigh"), int):
        return not_run("trivy", "secure", title, "scan-summary.json has no Trivy result" if scan else "scan-summary.json is missing")
    # The numbers are the release gate's: .github/scripts/scan-summary.py counts a Critical or High hit as "remaining" with the same
    # rule as .github/scripts/vex-gate.py (scanlib.classify_vex_statement), but only a summary made with --release uses the release rule
    # (an "affected" statement passes only with an approved release exception). A summary of another kind says nothing about the gate.
    if scan.get("release") is not True:
        return not_run("trivy", "secure", title, "scan-summary.json was not made in release mode (scan-summary.py --release), so its numbers are not the ones of the release gate")
    remaining = t["remainingCriticalHigh"]
    problems = list(scan.get("errors") or []) + [str(f) for f in scan.get("toolFailures") or []]
    explained = [e for e in t.get("explained") or [] if isinstance(e, dict)]
    platforms = t.get("platforms")
    own = own_image_counts(scan_dir, sum("ambit-console" in str((p or {}).get("image")) for p in platforms) if isinstance(platforms, list) else None)
    counts = t.get("counts") or {}
    hits = int(counts.get("critical") or 0) + int(counts.get("high") or 0)
    ch = [e for e in explained if str(e.get("severity")).upper() in ("CRITICAL", "HIGH")]  # the counts above are Critical and High only
    explained_hits = sum(int(e.get("findings") or 0) for e in ch)
    distinct = len({e.get("vulnerability") for e in ch if e.get("vulnerability")})
    # An explained hit is "not affected" or fixed, or an affected one that an approved, dated release exception accepts. The affected ones
    # do affect the image: they are listed (by image and vulnerability, with the end date of the exception) and never called "none".
    exceptions = [x for x in (scan.get("releaseExceptions") or []) if isinstance(x, dict)]
    accepted_rows = {}
    for e in ch:
        if e.get("status") in ("not_affected", "fixed"):
            continue
        digest = str(e.get("image")).partition("@")[2]
        arch = str(e.get("platform")).rpartition("/")[2]
        match = next((x for x in exceptions if x.get("vulnerability") == e.get("vulnerability") and (x.get("product") or {}).get("digest") == digest
                      and (x.get("product") or {}).get("arch") == arch), {})
        key = (str(e.get("image")).partition("@")[0], e.get("vulnerability"))
        row = accepted_rows.setdefault(key, {"image": key[0], "vulnerability": key[1], "severity": e.get("severity"), "hits": 0, "platforms": [], "until": None, "issue": None})
        row["hits"] += int(e.get("findings") or 0)
        row["platforms"] = sorted(set(row["platforms"]) | {str(e.get("platform"))})
        if match.get("review_by") and (row["until"] is None or match["review_by"] < row["until"]):
            row["until"] = match["review_by"]
        row["issue"] = row["issue"] or match.get("issue")
    accepted_list = sorted(accepted_rows.values(), key=lambda r: (r["image"], r["vulnerability"]))
    accepted = sum(r["hits"] for r in accepted_list)
    own_accepted = sum(r["hits"] for r in accepted_list if "ambit-console" in r["image"])
    # Owner's launch fallback: a hit without a statement in an image that Ambit builds fails the check; hits in upstream images that have
    # no statement, or that are accepted only through a dated exception, make it a warning with the count. When the own image cannot be
    # told apart (no report of it), hits without a statement count as its own.
    own_hits = None if own is None else own[0] + own[1]
    if problems or (remaining and own_hits != 0):
        status = "fail"
    elif remaining or accepted:
        status = "warn"
    else:
        status = "pass"
    own_clean = own_hits == 0 and own_accepted == 0  # the strip may then say "Ambit's own image: 0 Critical, 0 High"
    until = min((r["until"] for r in accepted_list if r["until"]), default=None)
    hit = f"{remaining} Critical and High {plural(remaining, 'hit')}"
    verb = "has" if remaining == 1 else "have"
    acc = f"{accepted} Critical and High {plural(accepted, 'hit')} in {'upstream images' if not own_accepted else 'images'} {'is' if accepted == 1 else 'are'} accepted" \
          + (f" until {until}" if until else "") + ", each with a dated exception"
    if problems:
        reason = "the scan reported errors"
    elif status == "fail" and own_hits is None:
        reason = f"{hit} {verb} no statement that a release accepts, and the image that Ambit builds has no Trivy report, so the hits count as its own"
    elif status == "fail":
        reason = f"Ambit's own image has {own_hits} Critical or High {plural(own_hits, 'hit')} without a statement that a release accepts ({hit} in all images)"
    elif remaining:
        reason = f"{hit} in upstream images {verb} no statement that a release accepts yet" + (f"; {acc}" if accepted else "")
    elif accepted:
        reason = acc
    else:
        reason = ""
    if status == "pass":
        value = "0 that affect Ambit"
    elif problems:
        value = "The scan reported errors"
    elif status == "fail":
        value = f"{remaining} Critical or High {plural(remaining, 'hit')} without a reviewed statement"
    elif own_clean:
        value = "Ambit's own image: 0 Critical, 0 High"
    else:
        value = f"{accepted + remaining} Critical or High {plural(accepted + remaining, 'hit')} not fixed, with a statement"
    return check("trivy", "secure", title, status, value,
                 "Every Critical and High finding of every image the chart installs should be fixed, or explained in the reviewed VEX file (security/ambit.openvex.json). "
                 "A hit has a statement that a release accepts when it is fixed or not affected, or affected with an approved, dated release exception (security/release-exceptions.json). "
                 "A hit without such a statement in an image that Ambit builds fails this check; in an upstream image it is a warning with the count. "
                 "A hit is one finding in one image report, so one vulnerability that is in several images counts several times.",
                 reason,
                 {"images": t.get("images"), "counts": counts, "hits": hits, "reports": t.get("images"), "remainingCriticalHigh": remaining,
                  "explainedStatements": len(ch), "explainedFindings": explained_hits, "explainedDistinct": distinct, "acceptedAffected": accepted,
                  "accepted": accepted_list, "acceptedUntil": until, "ownClean": own_clean,
                  "ownImage": None if own is None else {"critical": own[0], "high": own[1]},
                  "grypeCounts": (((scan.get("tools") or {}).get("grype") or {}).get("counts")), "problems": problems[:5]}, raw=raw_scan)


def kubescape_check(scan, raw_scan):
    title = "Kubescape: NSA/CISA"
    k = ((scan or {}).get("tools") or {}).get("kubescape")
    if not isinstance(k, dict) or not isinstance(k.get("renders"), dict) or not k["renders"]:
        return not_run("kubescape", "secure", title, "scan-summary.json has no Kubescape result" if scan else "scan-summary.json is missing")
    renders, scores, unexplained = {}, [], 0
    for name, r in sorted(k["renders"].items()):
        s = ((r.get("scores") or {}).get("NSA") or {}).get("complianceScore")
        if isinstance(s, (int, float)):
            scores.append(s)
        unexplained += int(r.get("unexplained") or 0)
        renders[name] = {"nsaScore": s, "failedControls": r.get("failed"), "excepted": r.get("excepted"), "unexplained": r.get("unexplained")}
    if not scores:
        return not_run("kubescape", "secure", title, "Kubescape gave no NSA/CISA score")
    low = round(min(scores))
    return check("kubescape", "secure", title, "pass" if unexplained == 0 else "fail", f"Score {low} %",
                 "The NSA/CISA hardening score of the rendered chart (the lowest of the renders: default values and every optional feature on). Every failed control has a written reason in security/kubescape-exceptions.json.",
                 "" if unexplained == 0 else f"{unexplained} failed {plural(unexplained, 'control')} {'has' if unexplained == 1 else 'have'} no written reason",
                 {"renders": renders, "explainedControls": len(k.get("explained") or [])}, raw=raw_scan)


def pod_security_check(proof_dir, scan, raw):
    title = "Pod Security: restricted"
    path = os.path.join(proof_dir, "suites", "pod-security.json") if proof_dir else None
    doc, problem = read_json(path, "release-proof folder")
    if doc is None:
        return not_run("podsecurity", "secure", title, problem)
    findings = [f for f in doc.get("findings") or [] if not (isinstance(f, dict) and f.get("allowed") is True and f.get("reason"))]
    complete = (doc.get("coverage") or {}).get("complete") is True
    ok = complete and not findings
    return check("podsecurity", "secure", title, "pass" if ok else "fail", f"{(doc.get('coverage') or {}).get('podsChecked', 0)} pods checked",
                 "Every pod in the Ambit namespace on the upgraded release, checked against the restricted Pod Security profile.",
                 "" if ok else (f"{len(findings)} {plural(len(findings), 'finding')} {'has' if len(findings) == 1 else 'have'} no reviewed exception" if complete else "the coverage is incomplete"),
                 {"profile": doc.get("profile"), "podsChecked": (doc.get("coverage") or {}).get("podsChecked"), "findings": len(findings)},
                 raw=raw.add("pod-security.json", path))


def attack_check(proof_dir, raw):
    title = "Attack tests"
    path = os.path.join(proof_dir, "attack-results.json") if proof_dir else None
    doc, problem = read_json(path, "release-proof folder")
    if doc is None:
        return not_run("ai", "secure", title, problem), None
    if doc.get("schema") != "ambit.attack-results/v1" or not isinstance(doc.get("summary"), dict):
        return not_run("ai", "secure", title, "attack-results.json is not in the schema ambit.attack-results/v1"), None
    lists, failed, missing = [], 0, 0
    for lid, name in LISTS:
        s = doc["summary"].get(lid)
        if not isinstance(s, dict):
            continue
        meta = (doc.get("lists") or {}).get(lid) or {}
        lists.append({"id": lid, "name": name, "version": meta.get("version"), "source": meta.get("source"), **{k: s.get(k) for k in ("tested", "out_of_scope", "failed", "not_run", "total")}})
        failed += int(s.get("failed") or 0)
        missing += int(s.get("not_run") or 0)
    if not lists:
        return not_run("ai", "secure", title, "attack-results.json has no counts"), None
    agentic = next((x for x in lists if x["id"] == "owasp-agentic"), None)
    status = "fail" if failed else ("warn" if missing else "pass")
    reason = f"{failed} {plural(failed, 'test')} failed" if failed else (f"{missing} {plural(missing, 'item')} {'was' if missing == 1 else 'were'} not run (owner-approved)" if missing else "")
    attack = {"lists": lists, "docs": ATTACK_DOC, "run": doc.get("run")}
    return check("ai", "secure", title, status, f"{agentic['tested']} of {agentic['total']} Agentic risks tested" if agentic else f"{len(lists)} lists tested",
                 "Attack tests against Ambit's controls, mapped to the OWASP Agentic, MCP and LLM lists and to MITRE ATLAS. An item counts as tested only when a cluster case passes.",
                 reason, {"lists": lists}, raw=raw.add("attack-results.json", path)), attack


# ---- Measured and Reliable -------------------------------------------------------------------------------------------


def runner_info(proof_dir, raw):
    doc, _ = read_json(os.path.join(proof_dir, "runner.json") if proof_dir else None)
    if not isinstance(doc, dict):
        return None
    r, cpu = doc.get("runner") or {}, doc.get("cpu") or {}
    mem = doc.get("memory_kib")
    return {"label": LABEL, "runner": f"{r.get('environment', 'github-hosted')} {doc.get('label', '')}".strip(), "os": f"{r.get('os', '')} {r.get('arch', '')}".strip(),
            "image": (doc.get("image") or {}).get("os"), "imageVersion": (doc.get("image") or {}).get("version"),
            "cpu": f"{cpu.get('count', '?')} vCPU, {cpu.get('model', '')}".strip(", "), "memoryGiB": round(mem / 1048576) if isinstance(mem, int) else None,
            "kind": doc.get("kind_version"), "kubernetes": doc.get("kubernetes_version"), "started": doc.get("started"), "finished": doc.get("finished"),
            "run": (doc.get("run") or {}).get("url"), "raw": raw.add("runner.json", os.path.join(proof_dir, "runner.json"))}


def suite_status(summary, name):
    s = ((summary or {}).get("suites") or {}).get(name)
    return (s.get("status"), s.get("reason") or "") if isinstance(s, dict) else (None, "")


def lag_problem(cells, *keys):
    """Why a 99th percentile cannot be claimed from these cells of one release ("" when it can): the sender lag was not recorded,
    or the sender was late by more than MAX_SENDER_LAG_P99_MS at its 99th percentile in one of them."""
    for key in keys:
        lag = (cells.get(key) or {}).get("lag_p99_ms")
        if lag is None:
            return f"the lateness of the load sender was not recorded for {key}"
        if lag > MAX_SENDER_LAG_P99_MS:
            return f"the load sender was late by {lag:g} ms at the 99th percentile in {key}, more than the {MAX_SENDER_LAG_P99_MS:g} ms that a 99th percentile can bear"
    return ""


def baseline_gap(prev, cand, key):
    """Why the direct baseline `key` (such as llm-direct@10) of the two releases does not agree ("" when it does)."""
    names = {"p50_ms": "median", "p99_ms": "99th percentile"}
    gaps = []
    for m, lim in BASELINE_LIMITS.items():
        lo, hi = sorted((prev[key][m], cand[key][m]))
        if hi - lo > max(lim["ratio"] * lo, lim["floor_ms"]) + 1e-9:  # 1e-9: the limits themselves agree
            gaps.append(f"{names[m]} {num(prev[key][m])} ms against {num(cand[key][m])} ms (more than {round(lim['ratio'] * 100)} % apart)")
    if not gaps:
        return ""
    base, rate = key.split("@")
    return (f"The direct baseline {base} (the same requests without Ambit) is not the same in the two measurements at {rate} requests per second: "
            + "; ".join(gaps) + ". Ambit is not in that path, so the cluster was not in the same state.")


def bench_checks(proof_dir, summary, raw):
    title = "Time Ambit adds"
    if summary is None:
        return not_run("added", "measured", title, "summary.json of the release run is missing"), None
    cand, prev = (summary.get("bench") or {}).get("candidate"), (summary.get("bench") or {}).get("previous")
    if not cand or not prev:
        return not_run("added", "measured", title, "the bench numbers of this release or of the previous one are missing"), None
    st = [suite_status(summary, n) for n in ("bench-candidate", "bench-previous")]
    ok = all(s[0] == "pass" for s in st)
    ordered = sorted(cand, key=lambda k: (k.split("@")[0], int(k.split("@")[1])))
    rows, comp, not_comparable = [], [], {}
    for case, base in BENCH_PAIRS:
        for key in ordered:
            c, rate = key.split("@")
            if c != case or f"{base}@{rate}" not in cand:
                continue
            added = {m: round(cand[key][m] - cand[f"{base}@{rate}"][m], 2) for m in ("p50_ms", "p95_ms", "p99_ms")}
            row = {"case": case, "rate": int(rate), "p50_ms": added["p50_ms"], "p95_ms": added["p95_ms"], "p99_ms": added["p99_ms"]}
            problem = lag_problem(cand, key, f"{base}@{rate}")
            if problem:
                row["p99_ms"], row["p99Reason"] = None, problem
            rows.append(row)
    for case, base in BENCH_PAIRS:
        for key in ordered:
            c, rate = key.split("@")
            direct = f"{base}@{rate}"
            if c != case or key not in prev or direct not in prev or direct not in cand:
                continue
            gap = baseline_gap(prev, cand, direct)
            if gap:
                entry = not_comparable.setdefault(direct, {"baseline": base, "rate": int(rate), "cases": [], "reason": gap,
                                                          "previous": {m: prev[direct][m] for m in ("p50_ms", "p99_ms")},
                                                          "candidate": {m: cand[direct][m] for m in ("p50_ms", "p99_ms")}})
                entry["cases"].append(case)
                continue
            row = {"case": case, "rate": int(rate),
                   "previous": {m: round(prev[key][m] - prev[direct][m], 2) for m in ("p50_ms", "p95_ms", "p99_ms")},
                   "candidate": {m: round(cand[key][m] - cand[direct][m], 2) for m in ("p50_ms", "p95_ms", "p99_ms")}}
            problem = lag_problem(prev, key, direct) or lag_problem(cand, key, direct)
            if problem:
                row["previous"]["p99_ms"] = row["candidate"]["p99_ms"] = None
                row["p99Reason"] = problem
            comp.append(row)
    key = next((r for r in rows if r["case"] == "llm-key" and r["rate"] == max(x["rate"] for x in rows if x["case"] == "llm-key")), None) if rows else None
    value = f"{num(key['p50_ms'])} ms added to a model call (median)" if key else "see the table"
    previous = summary.get("previous")
    out = check("added", "measured", title, "pass" if ok else "fail", value,
                "The same requests with and without Ambit, on the same cluster. Added time is the median of the runs of a case minus the median of its direct baseline. "
                "A 99th percentile is shown only when the load sender was on time (lateness recorded in the raw file).",
                "" if ok else "; ".join(f"{n}: {s[1] or s[0]}" for n, s in zip(("this release", "previous release"), st) if s[0] != "pass"),
                {"added": rows, "maxSenderLagP99Ms": MAX_SENDER_LAG_P99_MS}, raw=raw.add("proof-summary.json", os.path.join(proof_dir, "summary.json")))
    noise = {"senderLagP99Ms": {w: {k: v["lag_p99_ms"] for k, v in sorted(cells.items()) if "lag_p99_ms" in v} for w, cells in (("previous", prev), ("candidate", cand))},
             "nodeCpuMaxPct": {w: {k: v["node_cpu_max_pct"] for k, v in sorted(cells.items()) if "node_cpu_max_pct" in v} for w, cells in (("previous", prev), ("candidate", cand))}}
    out["detail"]["noise"] = noise
    if not comp and not not_comparable:
        return out, None
    rule = (f"Shown only when the direct baselines of the two releases agree: at most {round(BASELINE_LIMITS['p50_ms']['ratio'] * 100)} % apart at the median and "
            f"{round(BASELINE_LIMITS['p99_ms']['ratio'] * 100)} % at the 99th percentile (or {num(BASELINE_LIMITS['p50_ms']['floor_ms'])} and {num(BASELINE_LIMITS['p99_ms']['floor_ms'])} ms), "
            f"and a 99th percentile only when the load sender was late by at most {num(MAX_SENDER_LAG_P99_MS)} ms at its own 99th percentile.")
    return out, {"previous": previous, "rows": comp, "notComparable": sorted(not_comparable.values(), key=lambda e: (e["baseline"], e["rate"])), "rule": rule}


def on_processor(doc):
    """The release run measures its results on several runners: each result says which processor it was measured on."""
    machine = doc.get("machine")
    if not isinstance(machine, dict) or not machine.get("cpu_model"):
        return ""
    cores = f", {machine['cpu_cores']} vCPU" if machine.get("cpu_cores") else ""
    return f" Processor of this result: {machine['cpu_model']}{cores}."


def stress_check(proof_dir, summary, raw):
    title = "Breaking point"
    path = os.path.join(proof_dir, "suites", "stress.json") if proof_dir else None
    doc, problem = read_json(path, "release-proof folder")
    if doc is None:
        return not_run("stress", "measured", title, problem)
    paths = {}
    for name, p in sorted((doc.get("paths") or {}).items()):
        bp = p.get("breaking_point") or {}
        paths[name] = {"lastPassedRate": p.get("last_passed_rate"), "firstFailedRate": p.get("first_failed_rate"), "known": bp.get("known"),
                       "limitedBy": (bp.get("limiting_pod") or {}).get("component"), "reason": (bp.get("limiting_pod") or {}).get("reason")}
    ok = doc.get("pass") is True
    first = next(iter(paths.values()), {})
    value = f"{first.get('lastPassedRate')} requests per second" if first.get("lastPassedRate") is not None else "see the table"
    return check("stress", "measured", title, "pass" if ok else "fail", value,
                 "Load is raised in steps until errors exceed 1 % or the 99th percentile passes 1 second. The last step that passed is the value, with the pod that limited it." + on_processor(doc),
                 "" if ok else str(doc.get("reason") or "the stress suite failed"), {"paths": paths, "rule": doc.get("rule", {}).get("fail_if")},
                 raw=raw.add("stress.json", path))


def restarts_check(proof_dir, raw):
    title = "Pods stopped under load"
    path = os.path.join(proof_dir, "suites", "restarts.json") if proof_dir else None
    doc, problem = read_json(path, "release-proof folder")
    if doc is None:
        return not_run("restarts", "reliable", title, problem)
    raw_stops = [s for s in (doc.get("stops") or []) if isinstance(s, dict)]
    legacy = "allow_duplicates" not in doc and not any("planned" in s for s in raw_stops)
    stops = [{"id": s.get("id"), "method": s.get("method"), "readyAfterSeconds": s.get("ready_after_seconds"), "errors": s.get("errors"),
              "lostRecords": s.get("lost_records"), "notAnswered": s.get("not_answered")} for s in raw_stops]
    if not legacy:
        for out_s, s in zip(stops, raw_stops):
            out_s["planned"] = s.get("planned")
            out_s["gapOk"] = s.get("gap_ok")
            out_s["storeAwayGaps"] = s.get("store_away_gap_records")
            out_s["consoleRecordsLost"] = s.get("console_records_lost")
    ok = doc.get("pass") is True
    lost = [(s["id"], s["lostRecords"]) for s in stops if isinstance(s["lostRecords"], int) and s["lostRecords"] > 0]
    failed_calls = [(s["id"], s["errors"]) for s in stops if isinstance(s["errors"], int) and s["errors"] > 0]
    # Old reports (before 0.10.0) allowed lost records in planned stops and warned about any lost record. A new report
    # fails by itself when a planned stop lost a record or a kill lost a record outside the last 2 s or without its
    # audit-gap record; kill records inside that window are allowed and are not a warning.
    planned_lost = [(s["id"], s["lostRecords"]) for s in stops
                    if not legacy and s.get("planned") is True and isinstance(s["lostRecords"], int) and s["lostRecords"] > 0]
    if not ok:
        status = "fail"
        reason = str(doc.get("reason") or "the restart suite failed")
    elif legacy and lost:
        status = "warn"
        reason = "; ".join(f"{n} audit {plural(n, 'record')} lost while {c} was stopped" for c, n in lost)
    elif planned_lost:
        status = "warn"
        reason = "; ".join(f"{n} audit {plural(n, 'record')} lost while {c} was stopped" for c, n in planned_lost)
    else:
        status = "pass"
        reason = ""
    raw_not = doc.get("not_measured")
    if isinstance(raw_not, list) and raw_not:
        not_measured = [str(x) for x in raw_not]
    elif legacy:
        not_measured = ["duplicate policy: not measured", "kill window and audit-gap record: not measured",
                        "console records: not measured"]
    else:
        not_measured = []
    if legacy:
        pass_rule = ("The suite passes when every stop recorded the time until the pod was ready again and ended without an error, and a quiet run "
                     "(no pod stopped) sent requests, stored every audit record once, and the number of stored records was confirmed. "
                     "It does not fail for failed calls or lost audit records while a pod is stopped. Failed calls while a pod is stopped are shown in the "
                     "table. This check warns for a lost audit record, because Ambit claims that every call is recorded.")
    else:
        pass_rule = ("The suite passes when the quiet run sent requests, stored every audit record once and had a confirmed count; every planned stop "
                     "(gateway, guard, collector, clickhouse, collector+clickhouse, clickhouse:12m, console, controller) lost no gateway audit record, "
                     "gave no audit-gap record (except collector+clickhouse, where store-away records are allowed and counted) and had a confirmed "
                     "count, and no duplicate when ALLOW_DUPLICATES=0; every kill (gateway, collector) lost records only when each lost request, "
                     "including one written with no HTTP answer, was dispatched within 2 s before the container ended (1 s tolerance for whole-second "
                     "times) and exactly one audit-gap record for the part covered every lost record; and a planned console stop stored one record for "
                     "every console action it answered. Failed calls while a stop runs do not fail the suite; they are shown in the table. An upgrade "
                     "from a previous release is not measured by this suite.")
    summary = ("Each component is stopped under steady traffic; the suite counts failed calls and lost audit records, and the time until the pod is ready again.")
    if not_measured:
        summary += " Not measured in this report: " + "; ".join(not_measured) + "."
    detail = {"stops": stops, "totals": doc.get("totals"), "lost": [{"stop": c, "records": n} for c, n in lost],
              "failedCalls": [{"stop": c, "calls": n} for c, n in failed_calls],
              "passRule": pass_rule, "notMeasured": not_measured}
    if not legacy:
        detail.update({"allowDuplicates": doc.get("allow_duplicates"), "duplicateRule": doc.get("duplicate_rule"),
                       "consoleAuditLossMeasured": doc.get("console_audit_loss_measured"),
                       "killWindowSeconds": doc.get("kill_window_seconds"),
                       "killEndToleranceSeconds": doc.get("kill_end_tolerance_seconds"),
                       "storeAwayGapRecords": (doc.get("totals") or {}).get("store_away_gap_records")})
    return check("restarts", "reliable", title, status, f"{len(stops)} stops under load", summary + on_processor(doc), reason, detail,
                 raw=raw.add("restarts.json", path))


def rollback_check(proof_dir, summary, raw):
    title = "Rollback to the previous release"
    path = os.path.join(proof_dir, "suites", "rollback.json") if proof_dir else None
    doc, problem = read_json(path, "release-proof folder")
    if doc is None:
        return not_run("rollback", "reliable", title, problem)
    ok = doc.get("pass") is True
    phases = {k: bool((v or {}).get("passed")) for k, v in (doc.get("phases") or {}).items()}
    raw_ua = doc.get("upgrade_audit")
    if isinstance(raw_ua, dict) and raw_ua.get("measured") is True:
        ua = {"measured": True, "pass": raw_ua.get("pass") is True,
              "previousVersion": raw_ua.get("previous_version"), "candidateVersion": raw_ua.get("candidate_version"),
              "started": raw_ua.get("started"), "ended": raw_ua.get("ended"),
              "sent": raw_ua.get("calls_sent"), "answered": raw_ua.get("answered"),
              "recordsStored": raw_ua.get("records_stored"), "lostRecords": raw_ua.get("lost_records"),
              "lostByPart": raw_ua.get("lost_by_part"), "duplicates": raw_ua.get("duplicate_records"),
              "duplicateRule": raw_ua.get("duplicate_rule"),
              "notRestarted": raw_ua.get("not_restarted") or [],
              "notConnected": raw_ua.get("not_connected_requests"),
              "unanswered": raw_ua.get("unanswered_requests"),
              "unansweredWithoutRecord": raw_ua.get("unanswered_without_record"),
              "noAnswer": (raw_ua.get("not_connected_requests") or 0) + (raw_ua.get("unanswered_requests") or 0),
              "auditGapRecords": raw_ua.get("audit_gap_records"), "auditGapOk": raw_ua.get("audit_gap_ok"),
              "storeAwayGapRecords": raw_ua.get("store_away_gap_records"),
              "reason": raw_ua.get("reason") or ""}
    elif isinstance(raw_ua, dict):
        ua = {"measured": False, "reason": raw_ua.get("reason") or "not measured"}
    else:
        ua = {"measured": False, "reason": "not measured in this report (the report has no upgrade_audit)"}
    lb = ua.get("lostByPart") or {}
    note = ("Upgrade audit: " + f"{ua.get('sent')} requests sent, {ua.get('answered')} answered, {ua.get('recordsStored')} records stored, "
            f"lost: gateway {lb.get('gateway')}, guard {lb.get('guard')}, console {lb.get('console')}; "
            f"{ua.get('duplicates')} duplicates, no answer: {ua.get('notConnected')} not connected, "
            f"{ua.get('unanswered')} written without answer ({ua.get('unansweredWithoutRecord')} without a record), "
            f"audit-gap {ua.get('auditGapOk')} ({ua.get('storeAwayGapRecords')} store-away). "
            + (f"Not restarted by this upgrade: {', '.join(ua['notRestarted'])}. " if ua.get("notRestarted") else "")
            + ("Upgrade audit passed." if ua.get("pass") else "Upgrade audit failed.")) if ua["measured"] else (
            "Upgrade audit: not measured in this report" + (": " + ua["reason"] if ua.get("reason") and "not measured" not in ua["reason"] else "") + ".")
    detail = {"phases": phases, "checks": len(doc.get("checks") or []),
              "previous": (doc.get("previous") or {}).get("chart_version"),
              "upgradeAudit": ua, "notMeasured": ([] if ua["measured"] else ["upgrade audit: not measured"])}
    if not ok:
        status = "fail"
    elif not ua["measured"]:
        status = "warn"
    elif ua.get("pass") is not True:
        status = "fail"
    else:
        status = "pass"
    return check("rollback", "reliable", title, status, "Upgrade and rollback checked" if status == "pass" else ("Upgrade audit not measured" if status == "warn" else "A check failed"),
                 "The previous release is installed, upgraded to this release with ambit upgrade, and rolled back; the same checks run before, after the upgrade and after the rollback. " + note + on_processor(doc),
                 "" if ok and status == "pass" else (str(doc.get("reason") or note if not ok else note)), detail,
                 raw=raw.add("rollback.json", path))


# ---- Current ---------------------------------------------------------------------------------------------------------


def versions_check(path, raw):
    title = "Versions against upstream"
    doc, problem = read_json(path, "versions file")
    if doc is None:
        return not_run("versions", "current", title, problem), None
    if not isinstance(doc.get("parts"), list) or not doc["parts"]:
        return not_run("versions", "current", title, "versions.json has no parts"), None
    rows, behind, waiting, seen, own = [], [], [], set(), 0
    for p in doc["parts"]:
        pid = p.get("id") or p.get("name")
        if pid in seen:  # the same part is listed once for values.yaml and once for the chart archive
            continue
        seen.add(pid)
        if f"/{REPO.split('/')[0]}/" in str(pid):  # Ambit's own parts have no upstream to compare with
            own += 1
            continue
        same, newest = p.get("same_line") or {}, p.get("newest") or {}
        advisories = [{"id": a.get("id"), "severity": a.get("severity"), "fixedVersion": a.get("fixed_version"), "days": a.get("days_since_day0"),
                       "waiting": a.get("waiting_on_upstream_since"), "url": a.get("url")} for a in p.get("advisories") or []]
        known = bool(same.get("version")) and p.get("pinned_version") is not None
        on_line = known and same["version"] == p["pinned_version"]
        if known and not on_line and same["version"].startswith(p["pinned_version"] + "."):
            # A tag that names only a line is a moving tag: what counts is the image behind the pinned digest, by its date.
            on_line = bool(p.get("pinned_date")) and bool(same.get("date")) and str(p["pinned_date"]) >= str(same["date"])
        current = on_line and not advisories
        # On the newest version of its line, with an open advisory that no release fixes: nothing newer exists, so the part is not behind.
        waits = known and on_line and bool(advisories) and all(not a["fixedVersion"] for a in advisories)
        if waits:
            waiting.append(p.get("name"))
        elif known and not current:
            behind.append(p.get("name"))
        rows.append({"name": p.get("name"), "kind": p.get("kind"), "pinned": p.get("pinned"), "line": p.get("line"), "sameLine": same.get("version"),
                     "newest": newest.get("version"), "advisories": advisories,
                     "status": "current" if current else ("waiting_on_upstream" if waits else ("behind" if known else "not_checked"))})
    unchecked = sum(r["status"] == "not_checked" for r in rows)
    if unchecked == len(rows):
        return not_run("versions", "current", title, "no part could be compared with its upstream release"), None
    status = "warn" if behind or waiting else "pass"  # a part waiting on an upstream fix warns, as before
    return check("versions", "current", title, status, f"{sum(r['status'] == 'current' for r in rows)} of {len(rows) - unchecked} checked parts on the newest patch of their line",
                 "Each part of another project that Ambit pins, against the newest upstream release on the same line, and the upstream security fixes that affect the pinned version. "
                 "A part that is pinned by a digest or a name without a version number cannot be compared and is not counted.",
                 "; ".join(x for x in (f"behind: {', '.join(behind)}" if behind else "", f"waiting on an upstream fix: {', '.join(waiting)}" if waiting else "") if x), {"generatedAt": doc.get("generated_at"), "ownPartsLeftOut": own, "notChecked": unchecked}, raw=raw.add("versions.json", path)), rows


# ---- The strip of the homepage ---------------------------------------------------------------------------------------


def marks(by_id, attack):
    """The marks of the homepage strip, in the owner's order (round 5). A mark needs a value from a check that ran and was not
    failed; the Trivy mark has the owner's fallback (the console image) when upstream findings are not all explained."""
    out = []

    def add(mid, label, value, detail, href=None):
        if value:
            out.append({"id": mid, "label": label, "value": value, "detail": detail, "href": href or f"/proven#{mid}"})

    def ok(cid, *states):
        c = by_id.get(cid)
        return c if c and c["status"] in (states or ("pass",)) and c["value"] else None

    if c := ok("scorecard", "info", "pass"):
        add("scorecard", "OpenSSF Scorecard", c["value"], "Live score from scorecard.dev, with each check's score.")
    if (c := ok("bestpractices", "info", "pass")) and c["detail"].get("level") in ("passing", "silver", "gold"):
        add("bestpractices", "OpenSSF Best Practices", c["value"], "Level and baseline as the badge shows them; every answer is public on bestpractices.dev.")
    if c := ok("slsa", "pass", "warn"):
        add("slsa", "SLSA", c["value"], "SLSA Build level 3 provenance for release files.")
    if c := ok("sigstore", "pass", "warn"):
        add("sigstore", "Sigstore signatures", c["value"], "Signed with cosign or carrying a build attestation bundle; checked against the registry.")
    t = by_id.get("trivy")
    if t and t["value"]:
        own = t["detail"].get("ownImage")
        if t["status"] == "pass":
            add("trivy", "Trivy, every image", t["value"], "Every Critical and High finding fixed or explained in a reviewed VEX file.")
        elif t["status"] == "warn" and t["detail"].get("ownClean"):
            add("trivy", "Trivy, every image", "Ambit's own image: 0 Critical, 0 High", "The report page lists the upstream findings.")
    if c := ok("govulncheck"):
        add("govulncheck", "govulncheck", c["value"], "Go code: no reachable vulnerability in the functions Ambit calls.")
    if c := ok("kubescape"):
        add("kubescape", "Kubescape NSA/CISA", c["value"], "NSA/CISA score, with every failed control explained.")
    agentic = next((x for x in (attack or {}).get("lists", []) if x["id"] == "owasp-agentic"), None)
    if agentic and by_id.get("ai", {}).get("status") in ("pass", "warn") and not agentic.get("failed") and not agentic.get("not_run") and isinstance(agentic.get("tested"), int):
        add("owasp-agentic", "OWASP Agentic Top 10", f"{agentic['tested']} of {agentic['total']} tested",
            "OWASP Top 10 for Agentic Applications (2026): risks tested with attack cases.", "/proven#ai")
    return out[:MAX_MARKS]


# ---- What stops the release ------------------------------------------------------------------------------------------


def read_allowed(path):
    """{check id: reason} from the allow list (checks that may stay not run). Every entry needs a written reason; a bad file is a ValueError."""
    if not path or not os.path.isfile(path):
        return {}
    doc, problem = read_json(path)
    if problem or not isinstance(doc, dict):
        raise ValueError(f"the allow list {path} cannot be read: {problem or 'it is not a JSON object'}")
    bad = [k for k, v in doc.items() if not isinstance(v, str) or not v.strip()]
    if bad:
        raise ValueError(f"the allow list {path} has no written reason for: {', '.join(bad)}")
    return doc


def apply_allowed(checks, allowed):
    unknown = sorted(set(allowed) - {c["id"] for c in checks})
    if unknown:
        raise ValueError(f"the allow list names checks that do not exist: {', '.join(unknown)}")
    for c in checks:
        if c["status"] == "not_run" and c["id"] in allowed:
            c["allowedReason"] = allowed[c["id"]].strip()


def blocking_of(checks):
    """The checks that stop the release: failed, or not run without an entry on the allow list. Warnings never stop it."""
    out = []
    for c in checks:
        if c["status"] == "fail":
            out.append({"id": c["id"], "title": c["title"], "kind": "failed", "reason": c["reason"] or "the check failed"})
        elif c["status"] == "not_run" and "allowedReason" not in c:
            out.append({"id": c["id"], "title": c["title"], "kind": "not_run", "reason": c["reason"] or "the check did not run"})
    return out


def summary_markdown(report):
    lines = [f"## Ambit Proven report: {report['tag']}", "", f"Result: **{report['result']}**", ""]
    if report["blocking"]:
        lines += [f"{stops(len(report['blocking']))} the release (the draft stays unpublished):", ""]
        lines += [f"- **{b['title']}** ({'failed' if b['kind'] == 'failed' else 'did not run'}): {b['reason']}" for b in report["blocking"]]
    else:
        lines.append("No check stops the release.")
    held = [c for c in report["checks"] if c["status"] == "warn" or "allowedReason" in c]
    if held:
        lines += ["", "Warnings and allowed gaps (they do not stop the release):", ""]
        lines += [f"- **{c['title']}**: {c.get('allowedReason') or c['reason']}" for c in held]
    return "\n".join(lines) + "\n"


# ---- The report ------------------------------------------------------------------------------------------------------


def build(args, now=None):
    version = args.version.lstrip("v")
    tag = "v" + version
    raw = Raw(version, tag, args.repo, args.raw_dir)
    proof = args.proof_dir
    summary, summary_problem = read_json(os.path.join(proof, "summary.json") if proof else None)
    scan, _ = read_json(args.scan_summary)
    raw_scan = raw.add("scan-summary.json", args.scan_summary)
    chart_digests = dict(x.split("=", 1) for x in args.chart_digest if "=" in x)
    checks = [scorecard_check(args.scorecard, raw), best_practices_check(args.best_practices, raw)]
    checks += supply_checks(args.release_dir, args.supply_chain_result, args.image_digest, chart_digests, raw)
    checks += [codeql_check(args.codeql, raw), govulncheck_check(scan, raw_scan), trivy_check(scan, args.scan_dir, raw_scan), kubescape_check(scan, raw_scan),
               pod_security_check(proof, scan, raw)]
    attack_c, attack = attack_check(proof, raw)
    checks.append(attack_c)
    added, comparison = bench_checks(proof, summary, raw)
    checks += [added, stress_check(proof, summary, raw), restarts_check(proof, raw), rollback_check(proof, summary, raw)]
    versions_c, versions = versions_check(args.versions, raw)
    checks.append(versions_c)
    if summary is None and summary_problem:
        for c in checks:
            if c["status"] == "not_run" and c["group"] in ("measured", "reliable"):
                c["reason"] = c["reason"] or summary_problem
    runner = runner_info(proof, raw)
    for name in ("runner-restarts.json", "runner-rollback.json"):  # the runners of the restart and rollback results
        raw.add(name, os.path.join(proof, name) if proof else None)
    apply_allowed(checks, read_allowed(getattr(args, "allow_not_run", None)))
    count = {s: sum(1 for c in checks if c["status"] == s) for s in ("pass", "warn", "fail", "not_run", "info")}
    blocking = blocking_of(checks)
    result = "failed" if blocking else ("passed with warnings" if count["warn"] or count["not_run"] else "passed")
    by_id = {c["id"]: c for c in checks}
    return {
        "schema": SCHEMA, "version": version, "tag": tag, "commit": args.commit, "date": args.date,
        "generatedAt": (now or datetime.datetime.now(datetime.timezone.utc)).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "result": result, "blocking": blocking, "summary": {"passed": count["pass"], "warned": count["warn"], "failed": count["fail"], "notRun": count["not_run"], "info": count["info"]},
        "measuredOn": runner, "checks": checks, "comparison": comparison, "versions": versions, "attack": attack,
        "notCovered": NOT_COVERED, "marks": marks(by_id, attack),
    }


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--version", required=True)
    p.add_argument("--commit", required=True)
    p.add_argument("--date", required=True, help="release day, YYYY-MM-DD (UTC)")
    p.add_argument("--repo", default=REPO)
    p.add_argument("--proof-dir")
    p.add_argument("--scan-summary")
    p.add_argument("--scan-dir")
    p.add_argument("--versions")
    p.add_argument("--release-dir")
    p.add_argument("--supply-chain-result", help="result of the supply-chain-check job: success, failure, cancelled or skipped")
    p.add_argument("--image-digest")
    p.add_argument("--chart-digest", action="append", default=[], metavar="NAME=DIGEST")
    p.add_argument("--scorecard")
    p.add_argument("--best-practices")
    p.add_argument("--codeql")
    p.add_argument("--allow-not-run", default=os.path.join(os.path.dirname(os.path.abspath(__file__)), "proven-allowed-not-run.json"),
                   help="JSON object {check id: reason}: checks that may stay not run (default: proven-allowed-not-run.json next to this script)")
    p.add_argument("--summary-md", help="append a short Markdown summary here (the job summary of the workflow)")
    p.add_argument("--fail-on-blocking", action="store_true", help="exit 1 after writing the report when a check stops the release")
    p.add_argument("--raw-dir", help="copy the raw result files here, named ambit-proven-<version>-<name>")
    p.add_argument("--out", required=True)
    args = p.parse_args(argv)
    if not re.fullmatch(r"[0-9a-f]{40}", args.commit) or not re.fullmatch(r"\d{4}-\d{2}-\d{2}", args.date) or not re.fullmatch(r"v?\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?", args.version):
        print("error: --version must be like 0.9.0, --commit a full 40-character commit and --date YYYY-MM-DD", file=sys.stderr)
        return 2
    try:
        report = build(args)
    except ValueError as err:
        print(f"error: {err}", file=sys.stderr)
        return 2
    os.makedirs(os.path.dirname(os.path.abspath(args.out)), exist_ok=True)
    with open(args.out, "w", encoding="utf-8") as f:
        json.dump(report, f, indent=2, ensure_ascii=False)
        f.write("\n")
    s = report["summary"]
    print(f"{report['tag']}: {report['result']} ({s['passed']} passed, {s['warned']} warnings, {s['failed']} failed, {s['notRun']} not run, {s['info']} scores); {len(report['marks'])} marks")
    for c in report["checks"]:
        if c["status"] in ("fail", "not_run", "warn"):
            print(f"  {c['status']}: {c['id']}: {c['reason']}" + (f" (allowed: {c['allowedReason']})" if "allowedReason" in c else ""))
    if args.summary_md:
        with open(args.summary_md, "a", encoding="utf-8") as f:
            f.write(summary_markdown(report))
    if args.fail_on_blocking and report["blocking"]:
        print(f"error: {stops(len(report['blocking']))} the release", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
