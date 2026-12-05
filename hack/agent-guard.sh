#!/usr/bin/env bash
# Claude Code PreToolUse hook: refuse a tool call that would reach the maintainer's own Ambit cluster (kind cluster
# `ambit`, console on port 8080 or 8443). Off unless the marker file exists, so it has no effect for other people.
# Reads the hook JSON on stdin; exit 2 with a reason on stderr refuses the call. See docs/maintainers/agent-guard.md.
set -uo pipefail
[ -e "${AMBIT_AGENT_GUARD_MARKER:-$HOME/.ambit-agent-guard}" ] || exit 0
command -v python3 >/dev/null || { echo "agent-guard: python3 is missing, so the guard cannot check this call; refused." >&2; exit 2; }
exec python3 -I "$(dirname "$0")/agent-guard.py"
