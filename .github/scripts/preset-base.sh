#!/usr/bin/env bash
# The git ref that the "Preset versions bumped" step of ci.yml compares against (`presetcheck lockcheck --base`).
# Reads EVENT_NAME, BASE_REF (pull request: the target branch) and MERGE_GROUP_BASE_SHA (merge queue).
#   pull_request  origin/<base branch>
#   merge_group   the commit the queue entry is built on: main for the first entry, the entry ahead for later ones,
#                 so each entry is checked on top of what is ahead of it (a pull request alone is checked against main)
set -euo pipefail
case "${EVENT_NAME:-}" in
  pull_request) [ -n "${BASE_REF:-}" ] || { echo "preset-base: no BASE_REF" >&2; exit 1; }; echo "origin/$BASE_REF" ;;
  merge_group) [[ ${MERGE_GROUP_BASE_SHA:-} =~ ^[0-9a-f]{40}$ ]] || { echo "preset-base: no merge group base sha" >&2; exit 1; }
    echo "$MERGE_GROUP_BASE_SHA" ;;
  *) echo "preset-base: no base for the event '${EVENT_NAME:-}'" >&2; exit 1 ;;
esac
