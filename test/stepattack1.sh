#!/usr/bin/env bash
# Attack tests part 1 (0.9.0): sign-in, scope, tool changes after approval, MCP sessions across routes.
# This skeleton lands with the plumbing first; the checks are added with the cases of package AP6.
set -euo pipefail
NS=${1:-ambit-system}
cd "$(dirname "$0")/.."
source test/lib.sh
trap 'rc=$?; on_exit "$rc"' EXIT
done_step attack1
