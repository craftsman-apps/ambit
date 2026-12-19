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
check "no argument: every part" "a b c f d e g1 g2 g3 refusal capture"
check "all: every part" "a b c f d e g1 g2 g3 refusal capture" all
check "empty value (a pull request): every part" "a b c f d e g1 g2 g3 refusal capture" ""
check "one part" "f" f
check "two parts, in matrix order" "a e" "e a"
check "a repeated part runs once" "f" "f f"
check "the three parts of the OAuth step" "g1 g2 g3" "g3 g1 g2"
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
