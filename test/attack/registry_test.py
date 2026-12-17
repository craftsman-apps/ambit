#!/usr/bin/env python3
"""Check the attack-test registry (test/attack/cases.json and test/attack/lists.json): shape, fields, references,
locations and the list items. Every case ID is unique, every list and ATLAS item a case names exists, every case
names a file that exists, and every item has cases or an out-of-scope reason. Nothing touches a cluster."""
import json
import os
import re
import sys

here = os.path.dirname(os.path.abspath(__file__))
root = os.path.dirname(os.path.dirname(here))
cases_path = sys.argv[1] if len(sys.argv) > 1 else os.path.join(here, "cases.json")
lists_path = sys.argv[2] if len(sys.argv) > 2 else os.path.join(here, "lists.json")
root = sys.argv[3] if len(sys.argv) > 3 else root
cases = json.load(open(cases_path, encoding="utf-8"))
lists = json.load(open(lists_path, encoding="utf-8"))
errs = []
GHSA_RE = re.compile(r"^GHSA-[a-z0-9]{4}-[a-z0-9]{4}-[a-z0-9]{4}$")
CHECK_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]*$")
TEST_RE = re.compile(r"^Test[A-Za-z0-9_]+$")


def err(msg):
    errs.append(msg)


def items(name):
    lst = lists.get("lists", {}).get(name)
    if not lst:
        err(f"lists.json lacks list {name}")
        return {}
    for k in ("name", "version", "date", "source"):
        if not isinstance(lst.get(k), str) or not lst.get(k):
            err(f"lists.json list {name} lacks {k}")
    if name in ("owasp-mcp", "mitre-atlas") and (not isinstance(lst.get("commit"), str) or not lst.get("commit")):
        err(f"lists.json list {name} lacks commit")
    out = {}
    for it in lst.get("items", []):
        i = it.get("id")
        if not i or i in out:
            err(f"lists.json list {name} has a missing or duplicate item ID {i!r}")
            continue
        out[i] = it
        if not it.get("title"):
            err(f"item {name}/{i} lacks a title")
        if it.get("reason"):
            if "in_reach" in it or "not_in_reach" in it:
                err(f"out-of-scope item {name}/{i} also has in_reach or not_in_reach")
        elif not it.get("in_reach") or not it.get("not_in_reach"):
            err(f"item {name}/{i} has neither a reason nor in_reach and not_in_reach")
    return out


l = {n: items(n) for n in ("owasp-agentic", "owasp-mcp", "owasp-llm", "mitre-atlas")}
for n, want in (("owasp-agentic", 10), ("owasp-mcp", 10), ("owasp-llm", 10), ("mitre-atlas", 47)):
    got = len(l[n])
    if got != want:
        err(f"{n} has {got} items, want {want}")
for list_name, want in (
    ("owasp-agentic", {"ASI06", "ASI09"}),
    ("owasp-llm", {"LLM04", "LLM05", "LLM07", "LLM08", "LLM09"}),
    ("mitre-atlas", {"AML.T0080", "AML.T0070", "AML.T0071", "AML.T0020", "AML.T0147", "AML.T0024", "AML.T0137", "AML.T0110.001",
                     "AML.T0094", "AML.T0092", "AML.T0100", "AML.T0136", "AML.T0077", "AML.T0062", "AML.T0140", "AML.T0141", "AML.T0008.005"}),
):
    got = {i for i, it in l[list_name].items() if it.get("reason")}
    if got != want:
        err(f"{list_name} out-of-scope items are {sorted(got)}, want {sorted(want)}")


def check_where(cid, w):
    if not isinstance(w, str) or w.count("#") + w.count(":") != 1:
        err(f"case {cid} has a malformed where entry {w!r} (want file#check or file:TestName)")
        return
    if "#" in w:
        f, check = w.split("#", 1)
        if not f.startswith("test/") or not os.path.isfile(os.path.join(root, f)):
            err(f"case {cid} names a where file that does not exist: {f!r}")
        if not CHECK_RE.match(check):
            err(f"case {cid} has a malformed check name {check!r} in {w!r}")
    else:
        f, test = w.split(":", 1)
        if not f.endswith("_test.go") or not os.path.isfile(os.path.join(root, f)):
            err(f"case {cid} names a Go test file that does not exist: {f!r}")
        if not TEST_RE.match(test):
            err(f"case {cid} has a malformed Go test name {test!r} in {w!r}")
        elif os.path.isfile(os.path.join(root, f)) and not re.search(r"(?m)^func " + re.escape(test) + r"\(", open(os.path.join(root, f), encoding="utf-8").read()):
            err(f"case {cid} names Go test {test} which is not declared in {f}")


cs = cases.get("cases")
if not isinstance(cs, list) or not cs:
    err("cases.json has no cases array")
    cs = []
seen = set()
for c in cs:
    cid = c.get("id")
    if not isinstance(cid, str) or not cid or cid in seen:
        err(f"case ID missing or duplicate: {cid!r}")
    seen.add(cid)
    for k in ("id", "title", "lists", "atlas", "kind", "where", "package", "advisories", "after"):
        if k not in c:
            err(f"case {cid} lacks {k}")
    if not isinstance(c.get("title"), str) or not c.get("title"):
        err(f"case {cid} has no title")
    if not isinstance(c.get("package"), str) or not c.get("package"):
        err(f"case {cid} has no package")
    for k in ("lists", "atlas", "where", "advisories"):
        if not isinstance(c.get(k), list):
            err(f"case {cid} field {k} is not a list")
    if c.get("kind") not in ("tag", "new", "go", "new+go"):
        err(f"case {cid} has an unknown kind {c.get('kind')!r}")
    if not isinstance(c.get("where"), list) or not c["where"]:
        err(f"case {cid} has no where entries")
    for w in c.get("where", []):
        check_where(cid, w)
    for item in c.get("lists", []):
        if item not in l["owasp-agentic"] and item not in l["owasp-mcp"] and item not in l["owasp-llm"]:
            err(f"case {cid} names an unknown OWASP item {item}")
    for tech in c.get("atlas", []):
        if tech not in l["mitre-atlas"]:
            err(f"case {cid} names an unknown ATLAS technique {tech}")
    for adv in c.get("advisories", []):
        if not isinstance(adv, str) or not GHSA_RE.match(adv):
            err(f"case {cid} has a malformed advisory {adv!r}")
        elif not isinstance(cid, str) or not (cid == "AT-" + adv or cid.startswith("AT-" + adv + "-")):
            err(f"case {cid} names advisory {adv} but its ID is not AT-{adv}[-N]")
    if isinstance(cid, str) and cid.startswith("AT-GHSA-") and not c.get("advisories"):
        err(f"case {cid} has a GHSA ID but no advisory")
    if isinstance(cid, str) and not cid.startswith("AT-GHSA-") and c.get("advisories"):
        err(f"case {cid} has an advisory but no GHSA ID")
    if c.get("after") is not None and (not isinstance(c["after"], str) or not c["after"]):
        err(f"case {cid} has an invalid after value {c['after']!r}")

if len(cs) != 53:
    err(f"cases: {len(cs)}, want 53 (27 AP6 and 26 AP7)")
if {c.get("package") for c in cs} != {"AP6", "AP7"}:
    err("cases.json has a case outside packages AP6 and AP7")

# Published advisories: every one has a case, and every advisory a case names is published.
adv = []; advisories = []
advisories_path = os.path.join(os.path.dirname(cases_path), "advisories.json")
if not os.path.isfile(advisories_path):
    err("advisories.json is missing next to cases.json")
else:
    advisories = json.load(open(advisories_path, encoding="utf-8")).get("advisories")
    if not isinstance(advisories, list) or not advisories:
        err("advisories.json has no advisories array")
        advisories = []
    adv = advisories
    case_advisories = {a for c in cs for a in c.get("advisories", []) if isinstance(a, str)}
    for a in adv:
        if a not in case_advisories:
            err(f"published advisory {a} has no case")
    for a in case_advisories - set(adv):
        err(f"case names advisory {a} which is not in advisories.json")
    for a in case_advisories:
        if not any(c.get("id") == "AT-" + a or str(c.get("id", "")).startswith("AT-" + a + "-") for c in cs):
            err(f"advisory {a} has no case named AT-{a}")

if errs:
    print("\n".join("FAIL " + e for e in errs))
    sys.exit(1)
print(f"PASS registry_test: {len(cs)} cases (27 AP6, 26 AP7); agentic 10 (2 out of scope), mcp 10, llm 10 (5 out of scope), atlas 47 (17 out of scope); {len(advisories)} published advisories")
