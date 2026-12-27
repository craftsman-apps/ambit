#!/usr/bin/env python3
"""Unit test of connect() in person.py: after a refused exchange the whole sign-in starts again, a few times and only for the
refusal of the token hook right after an admin's decision; a person who stays refused gets no token."""
import ast
import contextlib
import io
import os
import sys
import types

src = open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "person.py")).read()
funcs = [n for n in ast.parse(src).body if isinstance(n, ast.FunctionDef) and n.name in ("hook_refused", "stop", "connect")]
code = compile(ast.Module(body=funcs, type_ignores=[]), "person.py", "exec")

OK = (200, {"access_token": "token"})
REFUSED = (403, {"error": "access_denied", "error_description": "The token hook target responded with an error. Refused."})


def run(answers, just_decided=True, kind="code"):
    """connect() against a sign-in server that answers the exchanges with answers in order (the last one repeats).
    Returns (exchanges, token or None when the run ended, failed checks)."""
    codes, used, fails, now = [], [], [], [0.0]

    def sign_in(browser, client_id, user, tick):
        codes.append(len(codes))
        return kind, {"code": codes[-1]}

    def exchange(client_id, res):
        assert res["code"] not in used, "the same code was exchanged twice"
        used.append(res["code"])
        return answers[min(len(used), len(answers)) - 1]

    ns = {"register": lambda redirect, name: (201, {}, {"client_id": "c"}), "REDIRECT": "r", "Browser": lambda: None,
          "sign_in": sign_in, "exchange": exchange, "sys": sys, "fails": fails,
          "check": lambda name, cond, detail="": cond or fails.append(name), "e2efail": types.SimpleNamespace(report=lambda f: None),
          "time": types.SimpleNamespace(time=lambda: now[0], sleep=lambda s: now.__setitem__(0, now[0] + s))}
    exec(code, ns)
    with contextlib.redirect_stdout(io.StringIO()):  # no FAILED line of a case that is expected to fail in the job log
        try:
            tok = ns["connect"]("u", ("time",), "n", just_decided=just_decided)[1]
        except SystemExit as e:
            assert e.code == 1, e.code
            tok = None
    return len(used), tok, fails


failed = ["token of u for n"]
assert run([OK]) == (1, OK[1], [])
assert run([REFUSED, REFUSED, OK]) == (3, OK[1], []), "refused while the decision spreads, then a token"
assert run([REFUSED]) == (5, None, failed), "a person who stays refused gets no token, after a fixed number of sign-ins"
assert run([REFUSED], just_decided=False) == (1, None, failed), "without a new decision a refusal fails at once"
assert run([(400, {"error": "invalid_grant"}), OK]) == (1, None, failed), "another error fails at once"
assert run([(403, {"error": "access_denied", "error_description": "other"}), OK]) == (1, None, failed), "another refusal fails at once"
assert run([REFUSED, (500, {}), OK]) == (2, None, failed), "another error after a refusal fails at once"
assert run([OK], kind="page") == (0, None, ["sign-in of u for n"]), "no code: the run ends, without an exchange"
print("PASS person_test")
