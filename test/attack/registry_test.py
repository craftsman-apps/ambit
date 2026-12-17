#!/usr/bin/env python3
"""Check the attack-test registry (test/attack/cases.json and test/attack/lists.json): shape, references and the
list items. Every case ID is unique, every list and ATLAS item a case names exists, and every item has cases or an
out-of-scope reason. Nothing touches a cluster."""
import json
import os
import sys

here = os.path.dirname(os.path.abspath(__file__))
cases = json.load(open(os.path.join(here, "cases.json"), encoding="utf-8"))
lists = json.load(open(os.path.join(here, "lists.json"), encoding="utf-8"))
errs = []


def err(msg):
    errs.append(msg)


def items(name):
    lst = lists.get("lists", {}).get(name)
    if not lst:
        err(f"lists.json lacks list {name}")
        return {}
    for k in ("name", "version", "source"):
        if not lst.get(k):
            err(f"lists.json list {name} lacks {k}")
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

cs = cases.get("cases")
if not isinstance(cs, list) or not cs:
    err("cases.json has no cases array")
    cs = []
seen = set()
for c in cs:
    cid = c.get("id")
    if not cid or cid in seen:
        err(f"case ID missing or duplicate: {cid!r}")
    seen.add(cid)
    for k in ("title", "lists", "atlas", "kind", "where", "package"):
        if k not in c:
            err(f"case {cid} lacks {k}")
    if c.get("kind") not in ("tag", "new", "go", "new+go"):
        err(f"case {cid} has an unknown kind {c.get('kind')!r}")
    if not isinstance(c.get("where"), list) or not c["where"]:
        err(f"case {cid} has no where entries")
    for item in c.get("lists", []):
        if item not in l["owasp-agentic"] and item not in l["owasp-mcp"] and item not in l["owasp-llm"]:
            err(f"case {cid} names an unknown OWASP item {item}")
    for tech in c.get("atlas", []):
        if tech not in l["mitre-atlas"]:
            err(f"case {cid} names an unknown ATLAS technique {tech}")
    for adv in c.get("advisories", []):
        if not adv.startswith("GHSA-"):
            err(f"case {cid} has a non-GHSA advisory {adv}")
    if cid.startswith("AT-GHSA-") and not c.get("advisories"):
        err(f"case {cid} has a GHSA ID but no advisory")
    if not cid.startswith("AT-GHSA-") and c.get("advisories"):
        err(f"case {cid} has an advisory but no GHSA ID")
    if c.get("after") is not None and not isinstance(c["after"], str):
        err(f"case {cid} has a non-text after")

if len(cs) != 27:
    err(f"AP6 cases: {len(cs)}, want 27")
if {c.get("package") for c in cs} != {"AP6"}:
    err("cases.json has a case outside package AP6")

if errs:
    print("\n".join("FAIL " + e for e in errs))
    sys.exit(1)
print(f"PASS registry_test: {len(cs)} cases; agentic 10 (2 out of scope), mcp 10, llm 10 (5 out of scope), atlas 47 (17 out of scope)")
