#!/usr/bin/env bash
# Step oauth, part 2 of 3 (CI runs the parts as the e2e parts g1 to g3). test/stepoauth.sh says which checks are in which part.
OAUTH_PART=2 exec "$(dirname "$0")/stepoauth.sh" "$@"
