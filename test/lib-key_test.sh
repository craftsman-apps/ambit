#!/usr/bin/env bash
# Test of the key rule in test/lib.sh (#924): a local OpenRouter key file is ignored unless OPENROUTER_USE_KEY=1, so a test run
# makes no real model call by accident. Nothing touches a cluster.
set -uo pipefail
cd "$(dirname "$0")/.."
fails=0
keyfile=$(mktemp); trap 'rm -f "$keyfile"' EXIT; echo not-a-key > "$keyfile"   # a file that exists, with no real key
export NS=ambit-system KUBECONFIG=/nonexistent BASE=http://console.localtest.me:38080 AMBIT_ALLOW_DEFAULT_PORT=1
got() { ( source test/lib.sh; FINISHED=1; echo "$OPENROUTER_KEY_FILE" ); }
want() { [[ "$1" == "$2" ]] || { echo "FAIL $3: got '$1', want '$2'"; fails=$((fails + 1)); }; }
want "$(unset OPENROUTER_USE_KEY OPENROUTER_KEY_FILE; got)" "/nonexistent/no-key" "no variable: no key file"
want "$(unset OPENROUTER_USE_KEY; OPENROUTER_KEY_FILE=$keyfile got)" "/nonexistent/no-key" "a key file without OPENROUTER_USE_KEY is ignored"
want "$(OPENROUTER_USE_KEY=0 OPENROUTER_KEY_FILE=$keyfile got)" "/nonexistent/no-key" "OPENROUTER_USE_KEY=0 is ignored too"
want "$(OPENROUTER_USE_KEY=1 OPENROUTER_KEY_FILE=$keyfile got)" "$keyfile" "OPENROUTER_USE_KEY=1 uses the given file"
want "$(unset OPENROUTER_KEY_FILE; OPENROUTER_USE_KEY=1 got)" "$HOME/.config/ambit/openrouter-api-key" "OPENROUTER_USE_KEY=1 without a file uses the default path"
(( fails == 0 )) && echo "PASS lib-key: the local key is used only with OPENROUTER_USE_KEY=1"
exit $((fails > 0))
