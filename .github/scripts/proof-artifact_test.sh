#!/usr/bin/env bash
# Tests proof-artifact.sh with recorded artifact lists and zip files (a fake gh in PATH): the newest non-expired artifact
# of the name is taken (a re-run's later attempt, not an earlier attempt's files), and a missing artifact stops the release.
set -euo pipefail
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin" "$tmp/zips"
cat > "$tmp/bin/gh" <<'GH'
#!/usr/bin/env bash
if [[ "$1 $2" == "api repos/o/r/actions/runs/42/artifacts?per_page=100" ]]; then
  [[ "$3 $4" == "--paginate --jq" && -n "$5" ]] || { echo "unexpected gh call: $*" >&2; exit 9; }
  jq -r "$5" "$GH_ARTIFACTS"
elif [[ "$1 $2" == "api repos/o/r/actions/artifacts/"*"/zip" ]]; then
  id=${2#repos/o/r/actions/artifacts/}; id=${id%/zip}
  cat "$GH_ZIPS/$id.zip"
else
  echo "unexpected gh call: $*" >&2; exit 9
fi
GH
chmod +x "$tmp/bin/gh"
export PATH="$tmp/bin:$PATH" GITHUB_REPOSITORY=o/r GH_ARTIFACTS="$tmp/artifacts.json" GH_ZIPS="$tmp/zips"
python3 - "$GH_ZIPS" <<'PY'
import json, sys, zipfile
z = sys.argv[1]
for n, text in (("11", "old attempt"), ("13", "new attempt"), ("14", "expired")):
    with zipfile.ZipFile(f"{z}/{n}.zip", "w") as f:
        f.write(__import__("pathlib").Path("/dev/null"), "placeholder") if False else f.writestr("summary.json", text)
json.dump({"total_count": 4, "artifacts": [
    {"id": 11, "name": "ambit-proven-AAAA", "expired": False, "created_at": "2026-12-17T08:00:00Z"},
    {"id": 12, "name": "other", "expired": False, "created_at": "2026-12-17T09:00:00Z"},
    {"id": 13, "name": "ambit-proven-AAAA", "expired": False, "created_at": "2026-12-17T12:00:00Z"},
    {"id": 14, "name": "ambit-proven-AAAA", "expired": True, "created_at": "2026-12-17T13:00:00Z"},
]}, open(sys.argv[1] + "/../artifacts.json", "w"))
PY
out=$(.github/scripts/proof-artifact.sh 42 ambit-proven-AAAA "$tmp/out")
[[ "$(cat "$tmp/out/summary.json")" == "new attempt" ]] || { echo "FAIL: took the wrong artifact: $(cat "$tmp/out/summary.json")"; exit 1; }
[[ "$out" == *"id 13"* && "$out" == *"created 2026-12-17T12:00:00Z"* ]] || { echo "FAIL: output: $out"; exit 1; }
echo "ok   the newest non-expired artifact of the name is downloaded (a re-run's latest attempt, not an earlier one)"

if err=$(.github/scripts/proof-artifact.sh 42 ambit-proven-BBBB "$tmp/out2" 2>&1); then echo "FAIL: a missing artifact must fail"; exit 1; fi
[[ "$err" == *"run 42 has no artifact named ambit-proven-BBBB"* && ! -e "$tmp/out2" ]] || { echo "FAIL: message: $err"; exit 1; }
echo "ok   a missing artifact stops the release and names the run and the artifact"
echo "PASS proof-artifact_test"
