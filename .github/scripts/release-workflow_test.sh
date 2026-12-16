#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.." || exit 1
python3 .github/scripts/release-workflow_test.py .github/workflows/release.yml
