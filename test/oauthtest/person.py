#!/usr/bin/env python3
"""End-to-end checks of FX8b on the real console behind ambit-auth (test/stepoauth.sh part 3, checks 22 and 23).

O2: an address that arrives with another account and "same person" resolved: the person's agent keeps working and refreshes;
    the token broker gives the person's app token (the test SaaS of test/connections) only to calls of that person, none
    to a call with another person, and none without the X-Ambit-Person header.
O3: a grant made without ambit_person (as a 0.8 consent) refreshes while the migration window is open and is refused after
    the window end is moved with the console's test hook.

Environment: as gateway.py, plus CONSOLE_BASE (the real console), ALICE_PW (a Dex local password of person180@acme.test),
ADMIN_PW (the bootstrap admin), BROKER_PORT (a port-forward to the console's token broker), HADM_PORT (Hydra's admin API),
STATE_FILE. Modes: o2, o3a, o3b."""
import html, http.client, http.cookiejar, os, re, sys, time, urllib.error, urllib.request
from refusal import token_refusal_line

MODE = sys.argv[1] if len(sys.argv) > 1 else os.environ.get("PERSON_MODE", "")
src = open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "flow.py")).read().split("# 1 · discovery and registration")[0]
sys.argv = sys.argv[:1]
exec(src)

PORTS = [int(p) for p in os.environ["GW_PORTS"].split(",")]
TOOL = os.environ["ONE_TOOL"]
BASE = os.environ["CONSOLE_BASE"]
ALICE_PW = os.environ["ALICE_PW"]
ADMIN_PW = os.environ["ADMIN_PW"]
BROKER_PORT = int(os.environ["BROKER_PORT"])
HADM_PORT = int(os.environ.get("HADM_PORT", "0"))
HADM_PUB_PORT = int(os.environ.get("HADM_PUB_PORT", "0"))
STATE_FILE = os.environ["STATE_FILE"]
PRIVATE_MCP = os.environ.get("PRIVATE_MCP", "")
SAAS_MCP_URL = os.environ.get("SAAS_MCP_URL", "")


def at(port):
    ROUTES[(MCP, 443)] = port


def mcp_post(port, body, token=None):
    at(port)
    h = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
    if token:
        h["Authorization"] = "Bearer " + token
    st, hd, t = Browser().req("POST", f"https://{MCP}/mcp", json.dumps(body).encode(), h)
    data = None
    for line in t.splitlines():
        if line.startswith("data "):
            data = json.loads(line[6:])
            break
    return st, {k.lower(): v for k, v in hd.items()}, data, t


def tools_ok(port, token):
    """True when the consented tool lists on the public Gateway pod."""
    st, hd, _, _ = mcp_post(port, {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-11-25", "capabilities": {}, "clientInfo": {"name": "person.py", "version": "1"}}}, token)
    if st != 200:
        return False
    sid = hd.get("mcp-session-id")
    mcp_post(port, {"jsonrpc": "2.0", "method": "notifications/initialized"}, token)
    b = Browser()
    st, hd, t = b.req("POST", f"https://{MCP}/mcp", json.dumps({"jsonrpc": "2.0", "id": 2, "method": "tools/list"}).encode(),
                      {"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "Authorization": "Bearer " + token, "Mcp-Session-Id": sid or ""})
    return st == 200 and (TOOL in t)


def hook_refused(st, tok):
    """Exactly Hydra's answer when the token hook of ambit-auth refuses."""
    return st == 403 and tok.get("error") == "access_denied" and str(tok.get("error_description", "")).startswith("The token hook target responded with an error.")


def stop(name, detail):
    """A failed check that the rest of the run needs: end here with the FAIL line, not with a crash on the missing token."""
    check(name, False, detail)
    e2efail.report(fails)
    print("FAILED: " + ", ".join(fails), flush=True)
    sys.exit(1)


def connect(user, tick, name, just_decided=False):
    st, _, reg = register(REDIRECT, name)
    cid = reg["client_id"]
    # Right after an admin's decision about a held address: each ambit-auth pod reads the list again every 3 s, so the pod that
    # serves the token hook can still refuse what the pod of the sign-in already allows. "Not yet" means a whole new sign-in (a
    # code can be exchanged only once), at most 5 sign-ins, 3 s apart. A person who stays refused gets no token.
    for left in reversed(range(5 if just_decided else 1)):
        # ambit-auth keeps its last read of the offboarding and held lists for a few seconds: a sign-in right after an admin
        # decision can still see the old list, so try again until it goes through (at most 60 s).
        end = time.time() + 60
        while True:
            kind, res = sign_in(Browser(), cid, user, tick=tick)
            if kind == "code" or time.time() >= end:
                break
            time.sleep(2)
        if kind != "code":
            stop(f"sign-in of {user} for {name}", (kind, res))
        st, tok = exchange(cid, res)
        if not (left and hook_refused(st, tok)):
            break
        time.sleep(3)
    if st != 200:
        stop(f"token of {user} for {name}", (st, tok))
    return cid, tok


# ---- the real console (plain HTTP at CONSOLE_BASE) ----

class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a, **k): return None


def plain_req(op, method, url, data=None, headers=None):
    body = urllib.parse.urlencode(data).encode() if isinstance(data, dict) else data
    h = dict(headers or {})
    if isinstance(data, dict):
        h.setdefault("Content-Type", "application/x-www-form-urlencoded")
    r = urllib.request.Request(url, data=body, method=method, headers=h)
    try:
        resp = op.open(r, timeout=30)
    except urllib.error.HTTPError as e:
        resp = e
    return resp.status, {k.lower(): v for k, v in resp.headers.items()}, resp.read().decode("utf-8", "replace")


def plain_follow(op, method, url, data=None, headers=None, hops=15):
    for _ in range(hops):
        st, h, body = plain_req(op, method, url, data, headers)
        loc = h.get("location")
        if st in (301, 302, 303, 307, 308) and loc:
            url = urllib.parse.urljoin(url, loc)
            method, data, headers = "GET", None, None
            continue
        return st, h, body, url
    raise RuntimeError("too many redirects")


def console_login(email, password):
    jar = http.cookiejar.CookieJar()
    op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar), NoRedirect())
    st, h, body, url = plain_follow(op, "GET", BASE + "/auth/login?connector=local")
    m = re.search(r'action="([^"]*)"', body)
    if not m:
        raise RuntimeError(f"no Dex login form for {email}: {st} {url} {body[:200]}")
    action = urllib.parse.urljoin(url, html.unescape(m.group(1)))
    st, h, body, url = plain_follow(op, "POST", action, {"login": email, "password": password})
    if not any(c.name == "ambit_session" for c in jar):
        raise RuntimeError(f"console sign-in of {email} gave no session: {st} {url} {body[:200]}")
    return op


def console_api(op, method, path, body=None):
    data = json.dumps(body).encode() if body is not None else None
    h = {"Content-Type": "application/json"} if body is not None else {}
    st, hd, text = plain_req(op, method, BASE + path, data, h)
    try:
        j = json.loads(text)
    except Exception:
        j = {}
    return st, j, text


def _mcp_json(text):
    for line in text.splitlines():
        line = line.strip()
        if line.startswith("data:"):
            line = line[5:].strip()
        if line.startswith("{"):
            try:
                return json.loads(line)
            except Exception:
                pass
    return None


def _private_mcp(key, method, params=None, sid=None, notify=False):
    """One MCP request over the private Gateway to the per-user test server, with alice's API key."""
    u = urllib.parse.urlparse(PRIVATE_MCP)
    c = http.client.HTTPConnection(u.hostname, u.port or 80, timeout=30)
    h = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "Authorization": "Bearer " + key}
    if sid:
        h["Mcp-Session-Id"] = sid
    body = {"jsonrpc": "2.0", "method": method}
    if not notify:
        body["id"] = 1
    if params is not None:
        body["params"] = params
    c.request("POST", u.path or "/mcp", json.dumps(body).encode(), h)
    r = c.getresponse()
    raw = r.read().decode("utf-8", "replace")
    hd = {k.lower(): v for k, v in r.getheaders()}
    c.close()
    return r.status, hd, (_mcp_json(raw) or {}), raw


def o2_private_mcp(key, label):
    """A real per-user MCP request through the private Gateway: the gateway names alice and her person to the broker,
    the broker gives her app token, and the saas test app answers with it (never with the API key)."""
    # The end of the hold reaches the private Gateway as a policy update (the offboarded list, pushed by xDS), a moment after the admin's decision:
    # until it arrives the Gateway refuses the person (403). Ask again for up to 30 s, like the checks after the other decisions; the last answer is the failure.
    end = time.time() + 30
    while True:
        st, hd, data, raw = _private_mcp(key, "initialize", {"protocolVersion": "2025-11-25", "capabilities": {}, "clientInfo": {"name": "person.py", "version": "1"}})
        if (st == 200 and "result" in data and hd.get("mcp-session-id")) or time.time() > end:
            break
        time.sleep(1)
    check(f"O2 the real per-user MCP request initializes through the gateway ({label})", st == 200 and "result" in data and hd.get("mcp-session-id"), (st, raw[:200]))
    sid = hd.get("mcp-session-id")
    _private_mcp(key, "notifications/initialized", sid=sid, notify=True)
    names = []
    for _ in range(30):
        st, _, data, raw = _private_mcp(key, "tools/list", sid=sid)
        names = sorted(t.get("name", "") for t in (data.get("result", {}) or {}).get("tools", []))
        if st == 200 and "saas_whoami" in names:
            break
        time.sleep(2)
    check(f"O2 the gateway lists the per-user app server's tool ({label})", st == 200 and "saas_whoami" in names, (st, names, raw[:200]))
    st, _, data, raw = _private_mcp(key, "tools/call", {"name": "saas_whoami", "arguments": {}}, sid=sid)
    text = ""
    if isinstance(data, dict):
        res = data.get("result", {}) or {}
        content = res.get("content") or []
        text = content[0].get("text", "") if content else ""
    check(f"O2 the app received alice's connection token through the broker ({label})", st == 200 and text == "saas-access-alice", (st, text, raw[:200]))


_marker = re.compile(r"p-[a-z2-7]{24}")


def o2():
    # Alice signs in for a platform (binds the address to her person), then adds the test app connection in the console.
    cidA, tokA = connect("person180", ("time",), "AliceSamePerson")
    pA = jwt_claims(tokA.get("access_token", "a.b.c")).get("ambit_person", "")
    check("O2 alice's token carries a person ID", _marker.fullmatch(pA) is not None, pA)
    alice = console_login("person180@acme.test", ALICE_PW)
    st, j, text = console_api(alice, "POST", "/api/keys", {"name": "o2-mcp", "scope": "mcp", "days": 30})
    check("O2 alice creates an MCP key for the real per-user gateway request", st == 201 and bool(j.get("key")), (st, text[:200]))
    O2_KEY = j.get("key", "")
    agentA = jwt_claims(tokA["access_token"]).get("ambit_agent", "")
    st, j, text = console_api(alice, "GET", f"/api/agents/{agentA}")
    version = j.get("version", "")
    check("O2 the OAuth agent is readable for the consented agent call", st == 200 and bool(agentA) and bool(version), (st, text[:200]))
    st, j, text = console_api(alice, "PATCH", f"/api/agents/{agentA}", {"connectionConsent": ["saas"], "scope": ["time", "saas"], "version": version})
    check("O2 alice allows her agent to use her saas connection", st == 200, (st, text[:200]))
    st, j, text = console_api(alice, "POST", f"/api/agents/{agentA}/keys", {"name": "o2-agent-mcp", "days": 30})
    check("O2 alice creates a key for the consented agent", st == 201 and bool(j.get("key")), (st, text[:200]))
    O2_AGENT_KEY = j.get("key", "")
    st, h, body, url = plain_follow(alice, "GET", BASE + "/connections/saas/connect")
    st2, _, text = console_api(alice, "GET", "/api/connections")
    conns = json.loads(text) if text.startswith("[") else []
    state = next((c["state"] for c in conns if c["name"] == "saas"), "")
    check("O2 alice connected the test app through the console", state == "connected" and "connected=saas" in url, (state, url, st2))
    # another account of the same identity provider arrives: refused, address held
    st, _, reg = register(REDIRECT, "AliceNew")
    cidNew = reg["client_id"]
    kind, det = sign_in(Browser(), cidNew, "person180-new")
    check("O2 another account of the address is refused", kind == "error" and det.get("error") == "access_denied", (kind, det))
    admin = console_login("admin@ambit.local", ADMIN_PW)

    def held():
        st, j, _ = console_api(admin, "GET", "/api/people/held")
        return [x["email"] for x in j.get("held", [])]

    check("O2 the address is on the admin's held list", wait(lambda: "person180@acme.test" in held(), 30, 1), held())
    st, j, text = console_api(admin, "POST", "/api/people/password", {"password": ADMIN_PW})
    check("O2 the admin types the password again (step-up)", st == 200, (st, text[:200]))
    st, j, text = console_api(admin, "POST", "/api/people/person180@acme.test/resolve", {"decision": "same-person"})
    check("O2 the admin decides same-person (200)", st == 200 and j.get("done") is True, (st, text[:300]))
    check("O2 the address is no longer held", wait(lambda: "person180@acme.test" not in held(), 30, 1), held())
    # the agent keeps working and refreshes (the Gateway and ambit-auth pick up the end of the hold within seconds)
    at(PORTS[0])
    check("O2 alice's agent still works at the gateway", wait(lambda: tools_ok(PORTS[0], tokA["access_token"]), 60, 1), "")
    end = time.time() + 60
    st, ref = token(cidA, grant_type="refresh_token", refresh_token=tokA["refresh_token"])
    while st != 200 and time.time() < end:
        time.sleep(2)
        st, ref = token(cidA, grant_type="refresh_token", refresh_token=tokA["refresh_token"])
    check("O2 alice's agent refreshes after same-person", st == 200 and ref.get("access_token") and jwt_claims(ref["access_token"]).get("ambit_person") == pA, (st, ref.get("error"), ref.get("error_description")))

    # the token broker: alice's app token only for her person, none for another person, none without the header
    def broker(person):
        c = http.client.HTTPConnection("127.0.0.1", BROKER_PORT, timeout=15)
        h = {"X-Ambit-User": "person180@acme.test", "X-Ambit-Agent": "-"}
        if person is not None:
            h["X-Ambit-Person"] = person
        # the Connection is bound to the per-user server: the destination-checked broker path the gateway uses
        dest = hashlib.sha256(SAAS_MCP_URL.encode()).hexdigest()[:16]
        c.request("GET", f"/v1/connection/saas/server/saas/{dest}", headers=h)
        r = c.getresponse()
        r.read()
        c.close()
        return r.getheader("Authorization"), r.getheader("X-Ambit-Connect")

    auth, why = broker(pA)
    check("O2 broker gives alice's app token to calls of her person", auth == "Bearer saas-access-alice", (auth, why))
    auth, why = broker("p-bbbbbbbbbbbbbbbbbbbbbbbb")
    check("O2 broker gives no token to a call with another person", auth is None and bool(why), (auth, why))
    auth, why = broker(None)
    check("O2 broker fails closed without X-Ambit-Person (the gateway update text)", auth is None and why == "The gateway is being updated. Try again in a minute.", (auth, why))
    o2_private_mcp(O2_KEY, "personal key")
    o2_private_mcp(O2_AGENT_KEY, "consented agent key")


def hydra_continue(browser, redirect_to):
    """Follow Hydra's consent continuation without ambit-auth's signature: request Hydra's public front through its
    port-forward, with the browser's CSRF cookie under Hydra's own name (ambit-auth keeps it per sign-in). Returns the
    Location (the platform redirect with the code)."""
    u = urllib.parse.urlparse(redirect_to)
    q = urllib.parse.parse_qs(u.query, keep_blank_values=True)
    tag = hashlib.sha256((q.get("client_id", [""])[0] + "\n" + q.get("code_challenge", [""])[0]).encode()).hexdigest()[:12]
    # Hydra names its cookie after the client (ory_hydra_consent_csrf_<client>); ambit-auth adds __<tag of this sign-in>.
    ck = next((c for c in browser.jar if c.name.startswith("ory_hydra_consent_csrf") and c.name.endswith("__" + tag)), None)
    c = http.client.HTTPConnection("127.0.0.1", HADM_PUB_PORT, timeout=15)
    h = {"Host": AUTH, "X-Forwarded-Proto": "https"}
    if ck is not None:
        h["Cookie"] = ck.name.split("__", 1)[0] + "=" + ck.value
    c.request("GET", u.path + "?" + u.query, headers=h)
    r = c.getresponse()
    r.read()
    loc = r.getheader("Location")
    c.close()
    return r.status, loc or ""


def hydra_admin(method, path, body=None):
    c = http.client.HTTPConnection("127.0.0.1", HADM_PORT, timeout=15)
    data = json.dumps(body).encode() if body is not None else None
    h = {"Content-Type": "application/json"} if body is not None else {}
    c.request(method, path, body=data, headers=h)
    r = c.getresponse()
    raw = r.read().decode("utf-8", "replace")
    c.close()
    try:
        j = json.loads(raw)
    except Exception:
        j = {}
    if r.status not in (200, 201, 204):
        raise RuntimeError(f"hydra admin {method} {path}: {r.status} {raw[:300]}")
    return j


def o3a():
    # the address is bound to alice-new after O2's same-person decision
    cid, tok = connect("person180-new", ("time",), "LegacyGrant", just_decided=True)
    claims = jwt_claims(tok.get("access_token", "a.b.c"))
    check("O3 a current sign-in has ambit_person and an agent", _marker.fullmatch(claims.get("ambit_person", "")) is not None and claims.get("ambit_agent") and claims.get("ambit_grant"), sorted(claims))
    # A grant as a 0.8 consent had it: a normal dynamic client and sign-in to the consent page, then the consent accepted by
    # Hydra's admin API with the same access token claims but without ambit_person.
    st, _, reg = register(REDIRECT, "LegacyMint")
    cidL = reg["client_id"]
    # O3 starts about a second after O2's same-person decision: a pod of ambit-auth may still have the old held list (it reads it every 3 s)
    # and refuse this sign-in with the sentence of the hold, writing no hold. That is "not yet": sign in again (a fresh browser) for at most 60 s.
    end = time.time() + 60
    while True:
        b = Browser()
        kind, detail = sign_in(b, cidL, "person180-new", consent=False)
        if kind == "consent" or "belonged to another account" not in str(detail) or time.time() >= end:
            break
        time.sleep(2)
    check("O3 the consent page of the legacy sign-in is reached", kind == "consent", (kind, detail if kind != "consent" else ""))
    if kind == "consent":
        stc, body, url, verifier, state = detail
        ch = urllib.parse.parse_qs(urllib.parse.urlparse(url).query).get("consent_challenge", [""])[0]
        cr = hydra_admin("GET", "/admin/oauth2/auth/requests/consent?consent_challenge=" + urllib.parse.quote(ch))
        legacy = {k: v for k, v in claims.items() if k in ("email", "email_verified", "groups") or k.startswith("ambit_")}
        legacy.pop("ambit_person", None)
        o = hydra_admin("PUT", "/admin/oauth2/auth/requests/consent/accept?consent_challenge=" + urllib.parse.quote(ch),
                        {"grant_scope": cr.get("requested_scope", []), "grant_access_token_audience": cr.get("requested_access_token_audience", []), "remember": False, "session": {"access_token": legacy}})
        st, final = hydra_continue(b, o["redirect_to"])
        q = urllib.parse.parse_qs(urllib.parse.urlparse(final).query)
        code = q.get("code", [""])[0]
        check("O3 the legacy consent returns a code", st in (302, 303) and final.startswith(REDIRECT) and bool(code), (st, final[:160]))
        stx, toks = exchange(cidL, {"code": code, "_verifier": verifier, "state": state})
        cl = jwt_claims(toks.get("access_token", "a.b.c"))
        check("O3 the minted grant has no ambit_person and is alice's agent grant", stx == 200 and "ambit_person" not in cl and cl.get("ambit_agent") == claims.get("ambit_agent") and cl.get("ambit_grant") == claims.get("ambit_grant"), (stx, {k: cl.get(k) for k in ("ambit_agent", "ambit_grant", "ambit_person")}))
        st, ref = token(cidL, grant_type="refresh_token", refresh_token=toks.get("refresh_token", ""))
        check("O3 a grant without ambit_person refreshes while the migration window is open", st == 200 and bool(ref.get("access_token")), (st, ref.get("error"), ref.get("error_description")))
        json.dump({"cid": cidL, "refresh": ref.get("refresh_token") or toks.get("refresh_token", ""),
                   "agent": claims.get("ambit_agent", ""), "grant": claims.get("ambit_grant", ""), "person": claims.get("ambit_person", ""),
                   "cidCurrent": cid, "refreshCurrent": tok.get("refresh_token", "")}, open(STATE_FILE, "w"))


def o3b():
    s = json.load(open(STATE_FILE))
    t_before = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() - 1))
    st, ref = token(s["cid"], grant_type="refresh_token", refresh_token=s["refresh"])
    check("O3 the same grant's refresh is refused after the window end is moved", st in (400, 401, 403) and "access_token" not in ref, (st, ref.get("error"), ref.get("error_description")))
    agent, grant = s.get("agent", ""), s.get("grant", "")

    def refused_log():
        logs = kube("logs", "-l", "app.kubernetes.io/name=ambit-auth", "--tail=-1", "--prefix=false", "--since-time=" + t_before)
        return any(token_refusal_line(l, "agent-inactive", agent, grant) for l in logs.splitlines())
    check("O3 the token hook refused that same grant with agent-inactive", wait(refused_log, 20), (agent, grant))
    st, cur = token(s["cidCurrent"], grant_type="refresh_token", refresh_token=s["refreshCurrent"])
    check("O3 the current person's grant still refreshes after the window end", st == 200 and bool(cur.get("access_token")) and jwt_claims(cur["access_token"]).get("ambit_person") == s.get("person"), (st, cur.get("error"), cur.get("error_description")))


mode = MODE
if mode == "o2": o2()
elif mode == "o3a": o3a()
elif mode == "o3b": o3b()
else: raise SystemExit("usage: person.py o2|o3a|o3b")
print()
e2efail.report(fails)
print("FAILED: " + ", ".join(fails) if fails else "all checks passed")
sys.exit(1 if fails else 0)
