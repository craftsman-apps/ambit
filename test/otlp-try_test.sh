#!/usr/bin/env bash
# Test of otlp_try in test/stepevidence.sh (#853): a `kubectl run` that prints no result line is tried once more under
# another pod name, and when both tries print none, the answer is the raw output. A stub kubectl answers; nothing touches a cluster.
set -uo pipefail
cd "$(dirname "$0")/.."
fails=0
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
# The stub prints the line of answers/<n> for the n-th `kubectl run` (nothing when the file is missing) and records every call.
cat > "$work/kubectl" <<STUB
#!/bin/bash
echo "\$*" >> "$work/calls"
[[ "\$3" == run ]] || exit 0
n=\$(grep -c ' run ' "$work/calls")
[[ -f "$work/answer\$n" ]] && cat "$work/answer\$n"
exit 0
STUB
chmod +x "$work/kubectl"
export PATH=$work:$PATH NS=ambit-system CURL_IMAGE=curl:test
eval "$(sed -n '/^otlp_try() {/,/^}/p' test/stepevidence.sh)"

try() { # name [labels] -> the answer; $work/calls has every kubectl call
  rm -f "$work/calls"; otlp_try "$@"
}
check() { # want got label
  [[ "$2" == "$1" ]] || { echo "FAIL $3: want '$1', got '$2'"; fails=$((fails + 1)); }
}
runs() { grep -c ' run ' "$work/calls"; }

rm -f "$work"/answer*
printf 'R:200 0' > "$work/answer1"
check "R:200 0" "$(try otlp-sender-1 app.kubernetes.io/name=ambit-auth)" "answer on the first try"
check 1 "$(runs)" "one run when the first try answers"

rm -f "$work"/answer*   # the first run prints nothing (the pod was removed before its output was read)
printf 'R:415 0' > "$work/answer2"
check "R:415 0" "$(try otlp-sender-2 app.kubernetes.io/name=ambit-console)" "empty first try, answer on the retry"
calls=$(cat "$work/calls")
[[ "$calls" == *"run otlp-sender-2-1 "* && "$calls" == *"run otlp-sender-2-2 "* ]] || { echo "FAIL the retry must use another pod name: $calls"; fails=$((fails + 1)); }

rm -f "$work"/answer*
printf 'R:000 28' > "$work/answer1"
check "R:000 28" "$(try otlp-outsider)" "the outsider times out (exit 28 is an answer, not a missing one)"
check 1 "$(runs)" "one run for the outsider"

rm -f "$work"/answer*   # both tries fail: the raw output is in the answer
printf 'Error from server: image pull failed' > "$work/answer1"
printf 'pod "x" deleted' > "$work/answer2"
got=$(try otlp-sender-4 app.kubernetes.io/name=ambit-guard)
[[ "$got" == "no result line"*"Error from server: image pull failed"*"pod \"x\" deleted"* ]] || { echo "FAIL raw output: '$got'"; fails=$((fails + 1)); }
check 2 "$(runs)" "two runs when both tries print no result line"

rm -f "$work"/answer*   # nothing at all, twice
[[ "$(try otlp-sender-5 x=y)" == "no result line"* ]] || { echo "FAIL empty output"; fails=$((fails + 1)); }

[[ $fails == 0 ]] && echo "PASS otlp-try_test" || exit 1
