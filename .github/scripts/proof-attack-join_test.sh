#!/usr/bin/env bash
# Tests proof-attack-join.sh with stand-ins for hack/attack-go.sh and hack/attack-report.py (the real ones are package AP7):
# the records of every job and of the contracts run are collected into one folder, the Go step and the report run in that order
# on that folder, the result lands in the output folder, and a run without any record fails.
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/hack" "$tmp/test/attack" "$tmp/.github/scripts" "$tmp/rec/attack-e2e-a" "$tmp/rec/attack-release-contracts" "$tmp/rec/attack-cli-install"
echo '{"cases":[]}' > "$tmp/test/attack/cases.json"
cp "$root/.github/scripts/proof-attack-join.sh" "$tmp/.github/scripts/"
cat > "$tmp/hack/attack-go.sh" <<'X'
#!/usr/bin/env bash
echo "go" >> "$ORDER_LOG"; echo '{"id":"AT-GO","result":"pass"}' > "$AMBIT_ATTACK_DIR/go.jsonl"
X
cat > "$tmp/hack/attack-report.py" <<'X'
import argparse, glob, json, os
p = argparse.ArgumentParser(); p.add_argument("--records"); p.add_argument("--out"); a = p.parse_args()
open(os.environ["ORDER_LOG"], "a").write("report\n")
n = sum(1 for f in glob.glob(a.records + "/*.jsonl") for _ in open(f))
json.dump({"records": n}, open(a.out, "w"))
X
chmod +x "$tmp/hack/attack-go.sh"
echo '{"id":"AT-A","result":"pass"}' > "$tmp/rec/attack-e2e-a/e2e-a.jsonl"
echo '{"id":"AT-C8","result":"pass"}' > "$tmp/rec/attack-release-contracts/contracts.jsonl"
echo '{"id":"AT-I","result":"pass"}' > "$tmp/rec/attack-cli-install/cli-install.jsonl"
# the same file name in two artifacts must not overwrite each other
echo '{"id":"AT-B","result":"pass"}' > "$tmp/rec/attack-cli-install/e2e-a.jsonl"

(cd "$tmp" && ORDER_LOG="$tmp/order.log" .github/scripts/proof-attack-join.sh rec out > join.log)
python3 -I -c 'import json,sys; assert json.load(open(sys.argv[1])) == {"records": 5}, open(sys.argv[1]).read()' "$tmp/out/attack-results.json"
[[ "$(tr '\n' ' ' < "$tmp/order.log")" == "go report " ]] || { echo "FAIL: order: $(cat "$tmp/order.log")"; exit 1; }
echo "ok   the records of every job, of the contracts run and of the Go tests are joined into attack-results.json, in that order"

# records of the contracts run alone: the call of ci.yml uploaded nothing
rm -rf "$tmp/rec/attack-e2e-a" "$tmp/rec/attack-cli-install"
if err=$(cd "$tmp" && .github/scripts/proof-attack-join.sh rec out 2>&1); then echo "FAIL: records of one artifact only must fail"; exit 1; fi
[[ "$err" == *"the call of ci.yml wrote no attack-"* ]] || { echo "FAIL: message: $err"; exit 1; }
echo "ok   records of the contracts run alone (nothing from the call of ci.yml) fail the join"
# records of the call of ci.yml alone (the contracts artifact missing or empty): two job artifacts are not enough
mkdir -p "$tmp/rec/attack-e2e-a" "$tmp/rec/attack-cli-install"
echo '{"id":"AT-A","result":"pass"}' > "$tmp/rec/attack-e2e-a/e2e-a.jsonl"
echo '{"id":"AT-I","result":"pass"}' > "$tmp/rec/attack-cli-install/cli-install.jsonl"
rm -rf "$tmp/rec/attack-release-contracts"
if err=$(cd "$tmp" && .github/scripts/proof-attack-join.sh rec out 2>&1); then echo "FAIL: missing contracts records must fail"; exit 1; fi
[[ "$err" == *"the contracts run on the upgraded cluster wrote no attack-"* ]] || { echo "FAIL: message: $err"; exit 1; }
mkdir -p "$tmp/rec/attack-release-contracts"
if err=$(cd "$tmp" && .github/scripts/proof-attack-join.sh rec out 2>&1); then echo "FAIL: an empty contracts artifact must fail"; exit 1; fi
echo "ok   missing or empty records of the contracts run fail the join, also when job artifacts exist"
rm -rf "$tmp/rec" "$tmp/out"; mkdir -p "$tmp/rec"
if (cd "$tmp" && .github/scripts/proof-attack-join.sh rec out >/dev/null 2>&1); then echo "FAIL: no record must fail"; exit 1; fi
echo "ok   no record of any job fails the join"
rm -f "$tmp/hack/attack-report.py"
mkdir -p "$tmp/rec/attack-release-contracts" "$tmp/rec/attack-e2e-a"
echo '{"id":"AT-C8","result":"pass"}' > "$tmp/rec/attack-release-contracts/contracts.jsonl"
echo '{"id":"AT-A","result":"pass"}' > "$tmp/rec/attack-e2e-a/e2e-a.jsonl"
if (cd "$tmp" && .github/scripts/proof-attack-join.sh rec out >/dev/null 2>&1); then echo "FAIL: a missing report script must fail"; exit 1; fi
echo "ok   a missing hack/attack-report.py fails the join"
rm -f "$tmp/test/attack/cases.json"
printf 'pass\n' > "$tmp/hack/attack-report.py"
if (cd "$tmp" && .github/scripts/proof-attack-join.sh rec out >/dev/null 2>&1); then echo "FAIL: a missing case registry must fail"; exit 1; fi
echo "ok   a missing test/attack/cases.json fails the join"
echo "PASS proof-attack-join_test"
