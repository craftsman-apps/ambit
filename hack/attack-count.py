#!/usr/bin/env python3
"""Read the numbers the homepage and the report show from an attack-results.json (schema ambit.attack-results/v1).

    python3 -I hack/attack-count.py --results FILE [--lines]

For the three OWASP lists it prints one JSON object per list: `tested` (N), `total` (10), `out_of_scope`, `failed`,
`not_run`, `shown` (true only when `failed` and `not_run` are 0 for the list) and the homepage `line`. The counts are
computed from the items of the file and checked against its `summary`; a file whose counts disagree, has not exactly ten
distinct item IDs for a list, or lacks an item ID or status is refused; the IDs must be the ten registered items
of that list in `test/attack/lists.json` (all ten, no replacement).
`--lines` prints the homepage lines of the lists that are shown instead of the JSON object.
Only the standard library.
"""

import argparse
import json
import os
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

LISTS = (
    ("owasp-agentic", "OWASP Agentic"),
    ("owasp-mcp", "OWASP MCP"),
    ("owasp-llm", "OWASP LLM"),
)
STATUSES = ("tested", "out_of_scope", "failed", "not_run")


def registered_ids(lists_path):
    try:
        doc = json.load(open(lists_path, encoding="utf-8"))
    except (OSError, ValueError) as err:
        raise ValueError(f"cannot read the registered lists {lists_path}: {err}")
    out = {}
    for name, _ in LISTS:
        src = ((doc.get("lists") or {}).get(name) or {}).get("items")
        if not isinstance(src, list) or len(src) != 10:
            raise ValueError(f"the registered list {name} does not have ten items")
        ids = [it.get("id") for it in src if isinstance(it, dict)]
        if len(ids) != 10 or len(set(ids)) != 10 or not all(isinstance(x, str) and x for x in ids):
            raise ValueError(f"the registered list {name} has invalid or duplicate item IDs")
        out[name] = set(ids)
    return out


def counts(doc, registered):
    if not isinstance(doc, dict) or doc.get("schema") != "ambit.attack-results/v1":
        raise ValueError("not an ambit.attack-results/v1 file")
    items = doc.get("items")
    summary = doc.get("summary")
    if not isinstance(items, list) or not isinstance(summary, dict):
        raise ValueError("the file has no items or no summary")
    out = {}
    for name, label in LISTS:
        got = {s: 0 for s in STATUSES}
        seen_ids = set()
        total = 0
        for it in items:
            if not isinstance(it, dict) or it.get("list") != name:
                continue
            iid = it.get("id")
            if not isinstance(iid, str) or not iid:
                raise ValueError(f"{name} has an item without an ID")
            if iid in seen_ids:
                raise ValueError(f"{name} names item {iid!r} twice")
            seen_ids.add(iid)
            st = it.get("status")
            if st not in STATUSES:
                raise ValueError(f"item {iid!r} of {name} has an unknown status {st!r}")
            got[st] += 1
            total += 1
        if total != 10 or len(seen_ids) != 10:
            raise ValueError(f"{name} has {total} items with {len(seen_ids)} distinct IDs, want 10")
        want_ids = registered[name]
        if seen_ids != want_ids:
            raise ValueError(f"{name} item IDs do not match the registered items: missing {sorted(want_ids - seen_ids)}, unexpected {sorted(seen_ids - want_ids)}")
        want = summary.get(name)
        if not isinstance(want, dict):
            raise ValueError(f"the summary has no {name}")
        for k in STATUSES + ("total",):
            if not isinstance(want.get(k), int) or isinstance(want.get(k), bool):
                raise ValueError(f"summary.{name}.{k} is missing or not a number")
        if want["total"] != total or any(want[k] != got[k] for k in STATUSES):
            raise ValueError(f"summary.{name} ({want}) does not match its items ({got}, total {total})")
        n, out_n = got["tested"], got["out_of_scope"]
        shown = got["failed"] == 0 and got["not_run"] == 0
        if out_n:
            line = f"{n} of {total} {label} risks tested at the gateway. {out_n} are outside a gateway's reach: why."
        else:
            line = f"{n} of {total} {label} risks tested at the gateway."
        out[name] = {
            "tested": n,
            "total": total,
            "out_of_scope": out_n,
            "failed": got["failed"],
            "not_run": got["not_run"],
            "shown": shown,
            "line": line,
        }
    return out


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--results", required=True)
    p.add_argument("--lists", default=os.path.join(ROOT, "test", "attack", "lists.json"))
    p.add_argument("--lines", action="store_true")
    args = p.parse_args(argv)
    try:
        with open(args.results, encoding="utf-8") as f:
            doc = json.load(f)
        result = counts(doc, registered_ids(args.lists))
    except (OSError, ValueError) as err:
        print(f"attack-count: {err}", file=sys.stderr)
        return 1
    if args.lines:
        for name, _ in LISTS:
            if result[name]["shown"]:
                print(result[name]["line"])
    else:
        json.dump(result, sys.stdout, indent=2)
        sys.stdout.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main())
