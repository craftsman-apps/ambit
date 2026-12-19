#!/usr/bin/env bash
# Tests for e2e-parts.sh: which parts of the e2e matrix a run gets.
set -uo pipefail
cd "$(dirname "$0")"
fails=0
names() { jq -r '[.[].name] | join(" ")' ; }
check() { # check <name> <want names> <parts argument...>
  local name=$1 want=$2; shift 2
  local got; got=$(./e2e-parts.sh "$@" 2>/dev/null | names)
  if [ "$got" = "$want" ]; then echo "ok   $name"; else echo "FAIL $name: want '$want', got '$got'"; fails=$((fails + 1)); fi
}
check "no argument: every part" "a ui b c f d e g1 g2 g3 refusal capture"
check "all: every part" "a ui b c f d e g1 g2 g3 refusal capture" all
check "empty value (a pull request): every part" "a ui b c f d e g1 g2 g3 refusal capture" ""
check "one part" "f" f
check "two parts, in matrix order" "a e" "e a"
check "a repeated part runs once" "f" "f f"
check "the three parts of the OAuth step" "g1 g2 g3" "g3 g1 g2"
# The Playwright specs run as shards (web/e2e, `playwright test --shard=N/M`): every part with "ui":true has one shard, and the shards of
# all of them are exactly 1/M to M/M, so no spec stops running (a missing shard would skip its share of the specs).
shards=$(./e2e-parts.sh | jq -r '[.[] | select(.ui) | .shard // "none"] | sort | join(" ")')
if [ "$shards" = "1/2 2/2" ]; then echo "ok   the UI parts carry the shards 1/2 and 2/2"; else echo "FAIL the shards of the UI parts: want '1/2 2/2', got '$shards'"; fails=$((fails + 1)); fi
if ./e2e-parts.sh | jq -e '[.[] | select(.ui | not) | has("shard")] | any | not' >/dev/null; then echo "ok   only the UI parts carry a shard"; else echo "FAIL a part without UI tests has a shard"; fails=$((fails + 1)); fi
if ./e2e-parts.sh | jq -e '[.[] | select(.ui) | .shard | split("/") | {n: (.[0] | tonumber), m: (.[1] | tonumber)}] | (map(.m) | unique | length) == 1 and ([.[].n] | sort) == [range(1; (.[0].m) + 1)]' >/dev/null; then echo "ok   the shards are 1/M to M/M of one M"; else echo "FAIL the shards are not 1/M to M/M of one M"; fails=$((fails + 1)); fi
if [ "$(./e2e-parts.sh ui | jq -r '.[0].shard')" = "1/2" ] && [ "$(./e2e-parts.sh a | jq -r '.[0].shard')" = "2/2" ]; then echo "ok   part ui is shard 1/2 and part a is shard 2/2"; else echo "FAIL the shard of part ui or a changed"; fails=$((fails + 1)); fi
# the shard of the part reaches Playwright: ci.yml passes it to make test-ui, and the Makefile gives UI_ARGS to playwright test
if grep -q 'make test-ui UI_ARGS="--shard=$PW_SHARD"' ../workflows/ci.yml && grep -q 'PW_SHARD: "${{ matrix.part.shard }}"' ../workflows/ci.yml && grep -q 'npx playwright test \$(UI_ARGS)' ../../Makefile && grep -q "get secret ambit-initial-admin -o jsonpath='{.data.password}')\" \]" ../workflows/ci.yml; then echo "ok   ci.yml gives the shard of the part to playwright test through make test-ui"; else echo "FAIL the shard does not reach playwright test"; fails=$((fails + 1)); fi
# the part "ui" has the step the specs expect (args applies test/mcp/objects.yaml), and part a keeps all of its steps
want_ui=$(./e2e-parts.sh ui | jq -r '.[0].steps'); want_a=$(./e2e-parts.sh a | jq -r '.[0].steps')
if [ "$want_ui" = args ] && [ "$want_a" = "0 1 2 3 3b 3c args" ]; then echo "ok   part ui runs step args; part a keeps its steps"; else echo "FAIL steps of ui '$want_ui' and a '$want_a'"; fails=$((fails + 1)); fi
steps=$(./e2e-parts.sh refusal | jq -r '.[0].steps')
if [ "$steps" = "refusal attack1 attack2" ]; then echo "ok   the refusal part runs refusal, attack1 and attack2"; else echo "FAIL the refusal part steps: want 'refusal attack1 attack2', got '$steps'"; fails=$((fails + 1)); fi
rc=0; ./e2e-parts.sh "z" >/dev/null 2>&1 || rc=$?
if [ "$rc" != 0 ]; then echo "ok   an unknown part is an error"; else echo "FAIL an unknown part gave exit 0"; fails=$((fails + 1)); fi
rc=0; ./e2e-parts.sh "g" >/dev/null 2>&1 || rc=$?
if [ "$rc" != 0 ]; then echo "ok   g is not a part any more (it is g1 to g3)"; else echo "FAIL g gave exit 0"; fails=$((fails + 1)); fi
rc=0; ./e2e-parts.sh "f z" >/dev/null 2>&1 || rc=$?
if [ "$rc" != 0 ]; then echo "ok   one unknown part among known ones is an error"; else echo "FAIL f z gave exit 0"; fails=$((fails + 1)); fi
# ci.yml: step oauth1 runs once (a retry on the same cluster timed out in the Helm upgrade in every failed run, 6 of 6);
# every other e2e step keeps the one retry.
loop=$(sed -n '/for s in \${{ matrix.part.steps }}; do/,/^          done$/p' ../workflows/ci.yml)
if [[ $loop == *'if [ "$s" = oauth1 ]; then'*'make test STEPS="$s" || exit 1'*'else'*'.github/scripts/retry-once.sh "e2e part'* ]]; then
  echo "ok   ci.yml: oauth1 runs without retry-once and the other e2e steps keep it"
else
  echo "FAIL ci.yml: oauth1 retry or the retry of the other e2e steps is missing"; fails=$((fails + 1))
fi
[ "$fails" -eq 0 ] || { echo "$fails failed"; exit 1; }
echo "all passed"
