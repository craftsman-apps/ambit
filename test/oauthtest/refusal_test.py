#!/usr/bin/env python3
"""Unit test of the exact scope refusal form used by gateway.py (AT-SCOPE-05)."""
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from refusal import token_refusal_line, tool_refusal  # noqa: E402

exact = {"jsonrpc": "2.0", "id": 1, "error": {"code": -32602, "message": "This tool is not available to you, or it does not exist. Ask your Ambit admin for access."}}
assert tool_refusal(200, 400, exact)
assert tool_refusal(200, 200, exact)
assert tool_refusal(200, 403, None)
for name, args in {
    "initialize failed": (500, 400, exact),
    "server error 500": (200, 500, exact),
    "unauthorized 401": (200, 401, exact),
    "no body": (200, 400, None),
    "other error message": (200, 400, {"error": {"code": -32602, "message": "other"}}),
    "other error code": (200, 400, {"error": {"code": -32603, "message": "This tool is not available to you, or it does not exist. Ask your Ambit admin for access."}}),
    "result instead of error": (200, 400, {"result": {"isError": True}}),
    "empty object": (200, 400, {}),
}.items():
    assert not tool_refusal(*args), name

# the log line of a refused token request (O3): a grant ID may end in "-" (this one failed a run of the e2e part g3)
line = 'time=2026-12-18T23:11:40Z level=WARN msg=refused area=oauth-token reason=agent-inactive person=a@acme.test role="" route="" status=403 agent=legacygrant-tut2kd grant=g-tq9kgy-DKiJnlgwlo2- client=c1 source="" suppressed=0'
assert token_refusal_line(line, "agent-inactive", "legacygrant-tut2kd", "g-tq9kgy-DKiJnlgwlo2-")
assert token_refusal_line(line.rstrip() .rsplit(" ", 1)[0] + " grant=g-tq9kgy-DKiJnlgwlo2-", "agent-inactive", "legacygrant-tut2kd", "g-tq9kgy-DKiJnlgwlo2-")  # the value at the end of the line
assert token_refusal_line(line.replace("DKiJnlgwlo2-", "DKiJnlgwlo2x"), "agent-inactive", "legacygrant-tut2kd", "g-tq9kgy-DKiJnlgwlo2x")
json_line = '{"level":"WARN","msg":"refused","area":"oauth-token","reason":"agent-inactive","agent":"legacygrant-tut2kd","grant":"g-tq9kgy-DKiJnlgwlo2-","status":403}'
assert token_refusal_line(json_line, "agent-inactive", "legacygrant-tut2kd", "g-tq9kgy-DKiJnlgwlo2-")
for name, args in {
    "another reason": (line, "address-held", "legacygrant-tut2kd", "g-tq9kgy-DKiJnlgwlo2-"),
    "another agent": (line, "agent-inactive", "legacygrant-other", "g-tq9kgy-DKiJnlgwlo2-"),
    "another grant": (line, "agent-inactive", "legacygrant-tut2kd", "g-tq9kgy-DKiJnlgwlo3-"),
    "a longer grant that starts with this one": (line.replace("DKiJnlgwlo2-", "DKiJnlgwlo2-ab"), "agent-inactive", "legacygrant-tut2kd", "g-tq9kgy-DKiJnlgwlo2-"),
    "a longer agent": (line.replace("legacygrant-tut2kd", "legacygrant-tut2kd-2"), "agent-inactive", "legacygrant-tut2kd", "g-tq9kgy-DKiJnlgwlo2-"),
    "not a refusal line": (line.replace("refused", "allowed"), "agent-inactive", "legacygrant-tut2kd", "g-tq9kgy-DKiJnlgwlo2-"),
    "another area": (line.replace("oauth-token", "oauth-consent"), "agent-inactive", "legacygrant-tut2kd", "g-tq9kgy-DKiJnlgwlo2-"),
    "summary line": ("refused: repeats are not recorded area=oauth-token reason=agent-inactive agent=legacygrant-tut2kd grant=g-tq9kgy-DKiJnlgwlo2-", "agent-inactive", "legacygrant-tut2kd", "g-tq9kgy-DKiJnlgwlo2-"),
}.items():
    assert not token_refusal_line(*args), name
print("PASS refusal_test")
