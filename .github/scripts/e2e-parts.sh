#!/usr/bin/env bash
# The e2e matrix of ci.yml as a JSON array: e2e-parts.sh [PARTS]. PARTS is "all" (the default, also for an empty value)
# or a space-separated list of part names such as "f" or "a e". Pull requests and merge groups always pass "all".
# An unknown part name is an error, so a typo never runs an empty matrix. This list is the one place where the parts
# are defined; .github/scripts/merge-gate_test.sh compares it with the legs the gate expects. g1 to g3 are the three
# parts of step oauth, which took 33 minutes as one part (test/stepoauth.sh says which checks are in which part).
# The Playwright specs (web/e2e) take 19 minutes on one runner, so they run as two shards of `playwright test --shard`: "ui" is
# shard 1/2 and part a (after its steps) is shard 2/2. "ui" needs only step args: it applies the MCP servers of test/mcp/objects.yaml
# that the specs expect (and sets up Keycloak and the LLM route through ensure_llm_setup). A part with "ui":true has a "shard"
# "N/M"; e2e-parts_test.sh checks that the shards together are 1/M to M/M, so no spec stops running.
# Measured in queue run 50481577497 (2026-12-19, minutes of the job: about 3 of setup, then the steps): d 31.6 was the longest part
# (steps 12 5.6, ext 1.8, savings 6.1, guardrec 0.8, evidence 8.3, collectorcreds 5.6). Step evidence (8.3) runs last in part refusal
# (7.5 -> 21.6: its Go build is cold there, +3.5 min) and step collectorcreds (5.6) runs last in part f (11.8 -> 21.5), so that no part is
# over about 25 minutes. Manual runs 2026-12-19: d 25.9 without evidence, 19.5 without evidence and collectorcreds. The longest part is
# now c (24.5). e2e-parts_test.sh checks that no step is lost or runs twice.
set -euo pipefail
parts=${1:-all}; [ -n "${parts// /}" ] || parts=all
all='[
  {"name":"a","steps":"0 1 2 3 3b 3c args","ui":true,"shard":"2/2"},
  {"name":"ui","steps":"args","ui":true,"shard":"1/2"},
  {"name":"b","steps":"8 fallback","ui":false},
  {"name":"c","steps":"10 keys 9 c8 compress sa","ui":false},
  {"name":"f","steps":"agents agentconn stderr collectorcreds","ui":false},
  {"name":"d","steps":"12 ext savings guardrec","ui":false},
  {"name":"e","steps":"4a 4b 4c 4d 5 6 7 guard fd platforms rotate","ui":false},
  {"name":"g1","steps":"oauth1","ui":false},
  {"name":"g2","steps":"oauth2","ui":false},
  {"name":"g3","steps":"oauth3","ui":false},
  {"name":"refusal","steps":"refusal attack1 attack2 evidence","ui":false},
  {"name":"capture","steps":"capture","ui":false}
]'
if [ "$parts" = all ]; then jq -c . <<<"$all"; exit 0; fi
# shellcheck disable=SC2086
jq -c --arg want "$parts" '
  ($want | split(" ") | map(select(. != ""))) as $w
  | ([.[].name] | . as $known | $w | map(select(. as $p | $known | index($p) | not))) as $bad
  | if ($bad | length) > 0 then error("unknown e2e part: \($bad | join(" ")); known: \([.[].name] | join(" "))")
    else map(select(.name as $n | $w | index($n))) end' <<<"$all"
