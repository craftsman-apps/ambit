#!/usr/bin/env bash
# Run release-tools-check.py with a Python that has PyYAML (python3, or uv as in chart-images.sh).
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
if python3 -c 'import yaml' >/dev/null 2>&1; then
  exec python3 "$here/release-tools-check.py" "$@"
elif command -v uv >/dev/null 2>&1; then
  exec uv run --no-project --with pyyaml==6.0.3 python "$here/release-tools-check.py" "$@"
fi
echo "release-tools-check: PyYAML is required (python3 with yaml, or uv)" >&2
exit 2
