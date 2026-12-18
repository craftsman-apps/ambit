#!/usr/bin/env python3
"""Unit test of the exact scope refusal form used by gateway.py (AT-SCOPE-05)."""
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from refusal import unknown_resource_refusal  # noqa: E402

exact = {"jsonrpc": "2.0", "id": 1, "error": {"code": -32602, "message": "unknown resource"}}
assert unknown_resource_refusal(200, 400, exact)
assert unknown_resource_refusal(200, 200, exact)
assert unknown_resource_refusal(200, 403, None)
for name, args in {
    "initialize failed": (500, 400, exact),
    "server error 500": (200, 500, exact),
    "unauthorized 401": (200, 401, exact),
    "no body": (200, 400, None),
    "other error message": (200, 400, {"error": {"code": -32602, "message": "other"}}),
    "other error code": (200, 400, {"error": {"code": -32603, "message": "unknown resource"}}),
    "result instead of error": (200, 400, {"result": {"isError": True}}),
    "empty object": (200, 400, {}),
}.items():
    assert not unknown_resource_refusal(*args), name
print("PASS refusal_test")
