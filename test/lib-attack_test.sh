#!/usr/bin/env bash
# Test of at_case, pass and fail with attack case IDs in test/lib.sh: the next pass or fail prints [ID ...] and writes
# one JSON-Lines record per ID to $AMBIT_ATTACK_DIR/<AMBIT_ATTACK_JOB>.jsonl; without AMBIT_ATTACK_DIR nothing is
# written; the IDs clear after that line and do not change the E2E-FAIL line. Nothing touches a cluster.
set -uo pipefail
cd "$(dirname "$0")/.."
fails=0
dir=$(mktemp -d) || exit 1; trap 'rm -rf "$dir"' EXIT
export NS=ambit-system KUBECONFIG=$dir/none BASE=http://console.localtest.me:38080 AMBIT_ALLOW_DEFAULT_PORT=1
unset AMBIT_ATTACK_DIR AMBIT_ATTACK_JOB

run() { # run SHELL: source test/lib.sh and run SHELL in a subshell; stdout and stderr in $dir/out, exit code in $dir/rc
  ( source test/lib.sh; FINISHED=1; eval "$1" ) > "$dir/out" 2>&1
  echo $? > "$dir/rc"
}
want() { # label want-substring
  grep -qF -- "$2" "$dir/out" || { echo "FAIL $1: output lacks '$2': $(tr '\n' '|' < "$dir/out")"; fails=$((fails + 1)); }
}
lacks() {
  ! grep -qF -- "$2" "$dir/out" || { echo "FAIL $1: output has '$2': $(tr '\n' '|' < "$dir/out")"; fails=$((fails + 1)); }
}
want_rc() { [[ $(cat "$dir/rc") == "$2" ]] || { echo "FAIL $1: exit $(cat "$dir/rc"), want $2"; fails=$((fails + 1)); }; }

# 1 · without AMBIT_ATTACK_DIR the ID is printed and nothing is written
run 'at_case AT-SIGNIN-01 AT-SIGNIN-02; pass "2 a made-up key"'
want "no dir: suffix on PASS" 'PASS 2 a made-up key [AT-SIGNIN-01 AT-SIGNIN-02]'
want_rc "no dir: exit 0" 0
[[ -z "$(find "$dir" -name '*.jsonl')" ]] || { echo "FAIL no dir: a record was written without AMBIT_ATTACK_DIR"; fails=$((fails + 1)); }

# 2 · an empty value counts as not set too
run 'AMBIT_ATTACK_DIR=; at_case AT-A; pass "1 one"'
want "empty dir: suffix" 'PASS 1 one [AT-A]'
[[ -z "$(find "$dir" -name '*.jsonl')" ]] || { echo "FAIL empty dir: a record was written with an empty AMBIT_ATTACK_DIR"; fails=$((fails + 1)); }

# 3 · the next line is tagged and the IDs clear; a later pass has no suffix and no record
run 'unset AMBIT_ATTACK_DIR; at_case AT-A; pass "1 one"; pass "2 two"'
want "cleared: tagged line" 'PASS 1 one [AT-A]'
want "cleared: later line" 'PASS 2 two'
lacks "cleared: later line has no suffix" 'PASS 2 two ['

# 4 · with AMBIT_ATTACK_DIR and AMBIT_ATTACK_JOB: one JSONL record per ID in <job>.jsonl
export AMBIT_ATTACK_DIR=$dir/records AMBIT_ATTACK_JOB=e2e-c
run 'at_case AT-SCOPE-01 AT-SCOPE-04; pass "10 key + JWT"'
want "records: suffix" 'PASS 10 key + JWT [AT-SCOPE-01 AT-SCOPE-04]'
want_rc "records: exit 0" 0
[[ -f "$AMBIT_ATTACK_DIR/e2e-c.jsonl" ]] || { echo "FAIL records: $AMBIT_ATTACK_DIR/e2e-c.jsonl was not written"; fails=$((fails + 1)); }
if [[ -f "$AMBIT_ATTACK_DIR/e2e-c.jsonl" ]]; then
  got=$(python3 - "$AMBIT_ATTACK_DIR/e2e-c.jsonl" <<'PY'
import json, sys
rows = [json.loads(line) for line in open(sys.argv[1])]
ids = [r["id"] for r in rows]
assert ids == ["AT-SCOPE-01", "AT-SCOPE-04"], ids
assert all(r["result"] == "pass" and r["job"] == "e2e-c" for r in rows), rows
assert all(r["where"].endswith("#10") and r["where"].startswith("test/") for r in rows), rows
print(" ".join(sorted(r["where"] for r in rows)))
PY
  ) || { echo "FAIL records: the JSONL records are wrong: $(cat "$AMBIT_ATTACK_DIR/e2e-c.jsonl" 2>/dev/null)"; fails=$((fails + 1)); }
  [[ -n "${got:-}" ]] || true
fi

# 5 · fail prints the suffix on both lines and writes result fail, then exits 1
rm -f "$AMBIT_ATTACK_DIR/failjob.jsonl"
AMBIT_ATTACK_JOB=failjob run 'at_case AT-C; fail "3b a changed tool"'
want_rc "fail: exit 1" 1
want "fail: stdout line" 'FAIL 3b a changed tool [AT-C]'
want "fail: E2E-FAIL line is unchanged" "E2E-FAIL step=lib-attack_test check=3b"
[[ -f "$AMBIT_ATTACK_DIR/failjob.jsonl" ]] || { echo "FAIL fail: failjob.jsonl was not written"; fails=$((fails + 1)); }
if [[ -f "$AMBIT_ATTACK_DIR/failjob.jsonl" ]]; then
  python3 - "$AMBIT_ATTACK_DIR/failjob.jsonl" <<'PY' || { echo "FAIL fail: the record is wrong: $(cat "$AMBIT_ATTACK_DIR/failjob.jsonl")"; fails=$((fails + 1)); }
import json, sys
rows = [json.loads(line) for line in open(sys.argv[1])]
assert len(rows) == 1 and rows[0]["id"] == "AT-C" and rows[0]["result"] == "fail" and rows[0]["job"] == "failjob" and rows[0]["where"].endswith("#3b"), rows
PY
fi

# 6 · the default job name is local; the file name and job field follow AMBIT_ATTACK_JOB
unset AMBIT_ATTACK_JOB
run 'at_case AT-B; pass "1b one"'
[[ -f "$AMBIT_ATTACK_DIR/local.jsonl" ]] || { echo "FAIL default job: local.jsonl was not written"; fails=$((fails + 1)); }

# 7 · a check whose message has a colon ("stderr: ...") gets the name before the colon as its check
rm -f "$AMBIT_ATTACK_DIR/stderrjob.jsonl"
AMBIT_ATTACK_JOB=stderrjob run 'at_case AT-GHSA-gjh7-vwc6-fh2q-2; pass "stderr: four lines"'
python3 - "$AMBIT_ATTACK_DIR/stderrjob.jsonl" <<'PY' || { echo "FAIL stderr check: $(cat "$AMBIT_ATTACK_DIR/stderrjob.jsonl" 2>/dev/null)"; fails=$((fails + 1)); }
import json, sys
r = json.loads(open(sys.argv[1]).readline())
assert r["id"] == "AT-GHSA-gjh7-vwc6-fh2q-2" and r["where"].endswith("#stderr"), r
PY

# 8 · an invalid job name is refused as a file name component: no record is written and pass fails
rm -rf "$dir/bad"; mkdir -p "$dir/bad"
AMBIT_ATTACK_DIR=$dir/bad AMBIT_ATTACK_JOB='../escape' run 'at_case AT-X; pass "1 one"'
[[ $(cat "$dir/rc") != 0 ]] || { echo "FAIL invalid job: pass exited 0 with AMBIT_ATTACK_JOB=../escape"; fails=$((fails + 1)); }
want "invalid job: error message" "invalid AMBIT_ATTACK_JOB"
[[ -z "$(find "$dir/bad" -type f)" && ! -e "$dir/escape.jsonl" ]] || { echo "FAIL invalid job: a record was written outside or inside the directory"; fails=$((fails + 1)); }
AMBIT_ATTACK_DIR=$dir/bad AMBIT_ATTACK_JOB='a/b' run 'at_case AT-X; pass "1 one"'
[[ $(cat "$dir/rc") != 0 && -z "$(find "$dir/bad" -type f)" ]] || { echo "FAIL invalid job a/b: accepted or wrote a record"; fails=$((fails + 1)); }
# JSON encoding: an ID or check text with a quote stays one valid JSON object (the encoder, not printf, builds the line)
rm -rf "$dir/quote"; mkdir -p "$dir/quote"
AMBIT_ATTACK_DIR=$dir/quote AMBIT_ATTACK_JOB=quote run 'at_case "AT-X\"Y"; pass "1 a \"quoted\" check"'
python3 - "$dir/quote/quote.jsonl" <<'PY' || { echo "FAIL quote: the JSONL line is not valid JSON"; fails=$((fails + 1)); }
import json, sys
rows = [json.loads(l) for l in open(sys.argv[1])]
assert len(rows) == 1 and rows[0]["id"] == 'AT-X"Y' and rows[0]["where"].endswith('#1') and rows[0]["result"] == "pass", rows
PY

# 9 · at_case_where names the record's check explicitly (a check line whose first word is not the registry name)
rm -rf "$dir/where"; mkdir -p "$dir/where"
AMBIT_ATTACK_DIR=$dir/where AMBIT_ATTACK_JOB=wherejob run 'at_case_where 7a-7f AT-W; pass "1 after the upgrade 7: a check line with another first word"'
[[ -f "$dir/where/wherejob.jsonl" ]] || { echo "FAIL at_case_where: wherejob.jsonl was not written"; fails=$((fails + 1)); }
if [[ -f "$dir/where/wherejob.jsonl" ]]; then
  python3 - "$dir/where/wherejob.jsonl" <<'PY' || { echo "FAIL at_case_where: the record is wrong: $(cat "$dir/where/wherejob.jsonl")"; fails=$((fails + 1)); }
import json, sys
rows = [json.loads(l) for l in open(sys.argv[1])]
assert len(rows) == 1 and rows[0]["id"] == "AT-W" and rows[0]["where"].endswith("#7a-7f") and rows[0]["result"] == "pass", rows
PY
fi

# 10 · helper failure while a case is pending: at_case_where keeps the explicit file and check, so a fail() inside a
# helper records the case at its registered location (never #no or another file), and clears the pending IDs
rm -rf "$dir/helper"; mkdir -p "$dir/helper"
AMBIT_ATTACK_DIR=$dir/helper AMBIT_ATTACK_JOB=helperjob run 'hfail() { fail "no MCP session: helper failed"; }; at_case_where 1b AT-W2; hfail'
want_rc "helper fail: exit 1" 1
if [[ -f "$dir/helper/helperjob.jsonl" ]]; then
  python3 - "$dir/helper/helperjob.jsonl" <<'PY2' || { echo "FAIL helper fail: the record is wrong: $(cat "$dir/helper/helperjob.jsonl")"; fails=$((fails + 1)); }
import json, sys
rows = [json.loads(l) for l in open(sys.argv[1])]
assert len(rows) == 1 and rows[0]["id"] == "AT-W2" and rows[0]["where"].endswith("#1b") and rows[0]["where"].startswith("test/") and rows[0]["result"] == "fail", rows
PY2
else
  echo "FAIL helper fail: helperjob.jsonl was not written"; fails=$((fails + 1))
fi
# without an explicit check, the failure of a helper after at_case is not left pending; a later pass still consumes nothing
rm -rf "$dir/helper2"; mkdir -p "$dir/helper2"
AMBIT_ATTACK_DIR=$dir/helper2 AMBIT_ATTACK_JOB=helperjob2 run 'at_case_where 1b AT-W3; echo "intermediate status"; pass "1b after helper"'
if [[ -f "$dir/helper2/helperjob2.jsonl" ]]; then
  python3 - "$dir/helper2/helperjob2.jsonl" <<'PY2' || { echo "FAIL intermediate: the record is wrong: $(cat "$dir/helper2/helperjob2.jsonl")"; fails=$((fails + 1)); }
import json, sys
rows = [json.loads(l) for l in open(sys.argv[1])]
assert len(rows) == 1 and rows[0]["id"] == "AT-W3" and rows[0]["where"].endswith("#1b") and rows[0]["result"] == "pass", rows
PY2
fi

if (( fails == 0 )); then echo "PASS lib-attack: at_case prints IDs on PASS and FAIL and writes one JSONL record per ID"; else echo "$fails failed"; exit 1; fi
