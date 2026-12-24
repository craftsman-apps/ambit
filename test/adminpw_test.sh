#!/usr/bin/env bash
# test/adminpw.sh with a fake kubectl and a fake ambit: the first call sets a password, later calls print the same one,
# a changed hash (a new install) sets a new one, and the shared cluster kind-ambit is refused outside CI.
set -euo pipefail
cd "$(dirname "$0")/.."
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
mkdir -p "$T/bin"
cat > "$T/bin/kubectl" <<'SH'
#!/usr/bin/env bash
# kubectl config current-context / kubectl ... get secret ... jsonpath='{.data.hash}': the hash is the content of $FAKE_HASH
if [[ "$1" == config ]]; then echo kind-test; exit 0; fi
[[ -s "$FAKE_HASH" ]] && cat "$FAKE_HASH" || exit 1
SH
cat > "$T/ambit" <<'SH'
#!/usr/bin/env bash
# the fake CLI: a new password and a new hash on every call; counts its calls
echo x >> "$FAKE_CALLS"
pw=$(echo "Abcdefghijkmnpqrstuvwxy$(wc -l < "$FAKE_CALLS" | tr -d ' ')" | cut -c1-24)
# the Secret holds the bcrypt hash of the password, base64 as kubectl prints it (cost 4: quick)
if command -v htpasswd >/dev/null 2>&1; then htpasswd -nbBC 4 x "$pw" | cut -d: -f2- | tr -d '\n' | base64 | tr -d '\n' > "$FAKE_HASH"; else echo "$RANDOM$RANDOM" > "$FAKE_HASH"; fi
echo "Setting a new password for admin@ambit.local in context kind-test"; echo "$pw"
SH
chmod +x "$T/bin/kubectl" "$T/ambit"
export PATH="$T/bin:$PATH" FAKE_HASH=$T/hash FAKE_CALLS=$T/calls AMBIT=$T/ambit AMBIT_TEST_PW_DIR=$T/pw CI=true
: > "$FAKE_CALLS"
fails=0
check() { if [[ "$2" == "$3" ]]; then echo "ok   $1"; else echo "FAIL $1: got '$2', want '$3'"; fails=$((fails + 1)); fi; }
p1=$(test/adminpw.sh ambit-system); p2=$(test/adminpw.sh ambit-system)
check "the first call sets a password of 24 characters" "${#p1}" 24
check "a second call prints the same password" "$p2" "$p1"
check "the CLI ran once" "$(wc -l < "$FAKE_CALLS" | tr -d ' ')" 1
echo "another-hash" > "$FAKE_HASH"
p3=$(test/adminpw.sh ambit-system)
check "a changed hash (a new install) sets a new password" "$([[ "$p3" != "$p1" ]] && echo new || echo same)" new
check "the CLI ran twice" "$(wc -l < "$FAKE_CALLS" | tr -d ' ')" 2
check "the password file is private" "$(stat -c %a "$AMBIT_TEST_PW_DIR" 2>/dev/null || stat -f %Lp "$AMBIT_TEST_PW_DIR")" 700
if out=$(CI= test/adminpw.sh ambit-system kind-ambit 2>&1); then check "kind-ambit is refused outside CI" "accepted" refused; else check "kind-ambit is refused outside CI" "$(grep -c refusing <<<"$out")" 1; fi
exit $((fails > 0))
