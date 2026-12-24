#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.." || exit 1
python3 .github/scripts/release-workflow_test.py .github/workflows/release.yml
# The tag kind (patch release, or minor and major release) that the workflows ask for: run here, in changes-test, with the workflow test.
.github/scripts/release-kind_test.sh
# The CodeQL gate of every release (a patch release has no Ambit Proven report job): run here, in changes-test.
.github/scripts/codeql-gate_test.sh
