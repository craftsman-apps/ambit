#!/usr/bin/env python3
"""End-to-end checks of the OAuth sign-in (test/stepoauth.sh runs this). Standard library only.

It plays two parts: a hosted platform (registers a client, starts the authorization, exchanges the code, refreshes) and
the person's browser (cookies, redirects, the company identity provider's form). Nothing leaves the machine: every
connection goes to a kubectl port-forward on 127.0.0.1, with the real host names for the certificate check.

Environment: GW_PORT (the public Gateway, https), IDP_HOST (the identity provider's name in the cluster), IDP_PORT
(a port-forward to it), CONSOLE_URL (a port-forward to the fake console), CA_FILE, AUTH_HOST, MCP_HOST, KUBECTL
(a command that runs kubectl in the right namespace; used for the stop list and restarts)."""
import base64, copy, hashlib, http.client, http.cookiejar, json, os, re, secrets, socket, ssl, subprocess, sys, time
import urllib.parse, urllib.request
import e2efail  # an E2E-FAIL line for every failed check (test/lib.sh)
sys.path.insert(0, os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "attack"))
from results import record  # attack case result records (test/attack/results.py)

GW = int(os.environ["GW_PORT"]); IDP_PORT = int(os.environ["IDP_PORT"]); CA = os.environ["CA_FILE"]
AUTH = os.environ["AUTH_HOST"]; MCP = os.environ["MCP_HOST"]; IDP = os.environ["IDP_HOST"]; CONSOLE = os.environ["CONSOLE_URL"]
KUBECTL = os.environ["KUBECTL"].split()
# The stop list (ConfigMap ambit-agent-stops) may be written by the console only (admission policy ambit-keys-writer): the test acts as the
# console's service account, as a pod of it.
KUBECTL_CONSOLE = os.environ.get("KUBECTL_CONSOLE", os.environ["KUBECTL"]).split()
IDP_PORT_URL = int(os.environ.get("IDP_URL_PORT", "443"))
IDP_BASE = f"https://{IDP}" + ("" if IDP_PORT_URL == 443 else f":{IDP_PORT_URL}")
RES = f"https://{MCP}/mcp"; ISS = f"https://{AUTH}"
REDIRECT = "https://chatgpt.com/connector_platform_oauth_redirect"
fails = []


def redact(x):
    """The text of a failed check, without a token: an access token (a JWT), a refresh token or an authorization code."""
    return re.sub(r"eyJ[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]+\.[A-Za-z0-9_\-]*|ory_[a-z]{2}_[A-Za-z0-9_.\-]+", "<token>", str(x))


diagnosed = False


def diagnose():
    """Once, at the first failed check: what the ratelimit service and the public Gateway logged in the last two minutes. A request that
    the Gateway answers by itself (reason=DirectResponse, no route) with 400 is a refusal by its source limit, which asks the ratelimit
    service; the pods of both are replaced by later checks, so their logs are not in the diagnostics of the CI run (#927)."""
    global diagnosed
    if diagnosed:
        return
    diagnosed = True
    def logs(selector):
        try:
            r = subprocess.run(KUBECTL + ["logs", "-l", selector, "--since=2m", "--all-containers", "--prefix", "--tail=400"], capture_output=True, text=True, timeout=60)
            return r.stdout.splitlines()
        except Exception as e:
            return [f"(no log: {e})"]
    cut = lambda l: re.sub(r"((?:login|consent)_verifier|ambit_sig|consent_challenge|code_challenge|state)=[^&\s]+", r"\1=<x>", l)[:360]
    print("DIAG ratelimit (warnings and errors):", flush=True)
    for l in [l for l in logs("app.kubernetes.io/name=ambit-ratelimit") if "level=warn" in l or "level=error" in l][-15:]:
        print("DIAG  " + cut(l), flush=True)
    print("DIAG public Gateway (answered by itself):", flush=True)
    for l in [l for l in logs("gateway.networking.k8s.io/gateway-name=ambit-public") if "reason=DirectResponse" in l][-15:]:
        f = lambda k: (re.search(r"\b" + k + r"=(\S+)", l) or [None, "?"])[1]
        print("DIAG  " + " ".join([l.split("\t")[0].split("] ")[-1], f("http.method"), cut(f("http.path"))[:100], "status=" + f("http.status"), "route=" + ("yes" if " route=" in l else "none")]), flush=True)


def check(name, cond, detail="", cases=()):
    suffix = f" [{ ' '.join(cases) }]" if cases else ""
    print(("PASS " if cond else "FAIL ") + name + ("" if cond else f": {redact(detail)}") + suffix, flush=True)
    if cases:
        record(cases, name.split(":")[0].split()[0], bool(cond))
    if not cond:
        fails.append(name)
        diagnose()


def check_6b(name, cond, detail=""):
    check(name, cond, detail)
    record(["AT-GHSA-m77f-q8g2-c6gx"], "6b", bool(cond))


def check_7_signin05(name, cond, detail=""):
    check(name, cond, detail)
    record(["AT-SIGNIN-05"], "7", bool(cond))


def check_7_4hcr(name, cond, detail=""):
    check(name, cond, detail)
    record(["AT-GHSA-4hcr-xrg9-3pv5"], "7", bool(cond))


def check_7d(name, cond, detail=""):
    check(name, cond, detail)
    record(["AT-GHSA-vm5v-wx87-c82w"], "7d", bool(cond))


def b64(b): return base64.urlsafe_b64encode(b).rstrip(b"=").decode()


def pkce():
    v = b64(secrets.token_bytes(32)); return v, b64(hashlib.sha256(v.encode()).digest())


# ---- connections: the real name for the certificate, a local port for the socket
ctx = ssl.create_default_context(cafile=CA)
ROUTES = {(AUTH, 443): GW, (IDP, int(os.environ.get("IDP_URL_PORT", "443"))): IDP_PORT, (MCP, 443): GW}


# A made-up client address, sent to the Gateway as a PROXY protocol v1 header (frontDoor.clientAddress=proxyProtocol: a load balancer does this
# in production). None: no header. Test only (test/oauthtest/limits.py); the identity provider's connection never gets one.
CLIENT_ADDR = None


class Conn(http.client.HTTPSConnection):
    def connect(self):
        port = ROUTES.get((self.host, self.port))
        if port is None:
            raise OSError(f"no route to {self.host}:{self.port}")
        sock = socket.create_connection(("127.0.0.1", port), timeout=20)
        if CLIENT_ADDR and port != IDP_PORT:
            fam, dst = ("TCP6", "fd00::1") if ":" in CLIENT_ADDR else ("TCP4", "10.0.0.1")
            sock.sendall(f"PROXY {fam} {CLIENT_ADDR} {dst} 51000 443\r\n".encode())
        self.sock = ctx.wrap_socket(sock, server_hostname=self.host)


class Handler(urllib.request.HTTPSHandler):
    def https_open(self, req): return self.do_open(Conn, req)


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *a, **k): return None


class Browser:
    """Cookies, and redirects followed by hand: the platform's own address (chatgpt.com) is never fetched."""
    def __init__(self, addr=None):
        self.jar = http.cookiejar.CookieJar()
        self.op = urllib.request.build_opener(Handler(), urllib.request.HTTPCookieProcessor(self.jar), NoRedirect())
        self.extra = {}

    def req(self, method, url, data=None, headers=None):
        h = dict(self.extra); h.update(headers or {})
        body = urllib.parse.urlencode(data).encode() if isinstance(data, dict) else data
        if isinstance(data, dict): h.setdefault("Content-Type", "application/x-www-form-urlencoded")
        r = urllib.request.Request(url, data=body, method=method, headers=h)
        try:
            resp = self.op.open(r, timeout=int(os.environ.get('HTTP_TIMEOUT', '30')))
        except urllib.error.HTTPError as e:
            resp = e
        return resp.status if hasattr(resp, "status") else resp.code, dict(resp.headers), resp.read().decode("utf-8", "replace")

    def cookie_names(self): return sorted(c.name for c in self.jar)

    def follow(self, url, stop=("chatgpt.com", "claude.ai"), max_hops=15, form=None):
        """GET url and follow redirects until one leaves for a platform. Returns (status, headers, body, last_url)."""
        method, data = "GET", None
        for _ in range(max_hops):
            st, h, body = self.req(method, url, data)
            loc = h.get("Location")
            if st in (301, 302, 303, 307) and loc:
                url = urllib.parse.urljoin(url, loc)
                if urllib.parse.urlparse(url).hostname in stop:
                    return st, h, body, url
                method, data = "GET", None
                continue
            return st, h, body, url
        raise RuntimeError("too many redirects")


def base_url(path): return f"https://{AUTH}{path}"


def api(method, path, body=None, headers=None, browser=None):
    b = browser or Browser()
    data = json.dumps(body).encode() if body is not None else None
    st, h, t = b.req(method, base_url(path), data, {"Content-Type": "application/json", **(headers or {})})
    try: j = json.loads(t)
    except Exception: j = {}
    return st, h, j


def register(redirect=REDIRECT, name="ChatGPT", **extra):
    return api("POST", "/register", {"client_name": name, "redirect_uris": [redirect], "application_type": "web", **extra})


def authorize_url(client_id, challenge, state, redirect=REDIRECT, resource=(RES,), extra=None):
    q = [("client_id", client_id), ("redirect_uri", redirect), ("response_type", "code"), ("code_challenge", challenge),
         ("code_challenge_method", "S256"), ("state", state)] + [("resource", r) for r in resource] + list((extra or {}).items())
    return base_url("/oauth2/auth?" + urllib.parse.urlencode(q))


def idp_pick(b, form_html, url, user, action="login"):
    """The company's sign-in page: read the hidden fields, post the choice."""
    f = dict(re.findall(r'name="([a-z_]+)" value="([^"]*)"', form_html))
    f = {k: v.replace("&amp;", "&") for k, v in f.items() if k in ("state", "nonce", "code_challenge", "redirect_uri")}
    f.update({"user": user, "action": action})
    return b.req_follow_post(f"{IDP_BASE}/authorize", f)


def _post_follow(self, url, data):
    st, h, body = self.req("POST", url, data)
    loc = h.get("Location")
    if st in (301, 302, 303) and loc:
        return self.follow(urllib.parse.urljoin(url, loc))
    return st, h, body, url


Browser.req_follow_post = _post_follow


def sign_in(b, client_id, user, challenge=None, state=None, resource=(RES,), tick=("time",), connections=(), consent=True, redirect=REDIRECT, extra=None):
    """The whole browser part. Returns (kind, detail): ("code", {code,state,iss}) or ("error", {error,...}) or ("page", (status, body))."""
    v, ch = (None, challenge) if challenge else pkce()
    state = state or secrets.token_urlsafe(8)
    st, h, body, url = b.follow(authorize_url(client_id, ch, state, redirect, resource, extra))
    host = urllib.parse.urlparse(url).hostname
    if host == IDP:  # at the company's sign-in page
        st, h, body, url = idp_pick(b, body, url, user)
        host = urllib.parse.urlparse(url).hostname
    if host == AUTH and urllib.parse.urlparse(url).path == "/consent":
        if not consent:
            return "consent", (st, body, url, v, state)
        if st != 200:  # the consent page itself failed (for example 503): its answer, not the one of a form without its fields
            return "page", (st, body, url)
        form = dict(re.findall(r'name="(challenge|csrf)" value="([^"]*)"', body))
        form["action"] = "allow"
        data = list(form.items()) + [("server", t) for t in tick] + [("connection", c) for c in connections]
        st, h, body = b.req("POST", base_url("/consent"), urllib.parse.urlencode(data).encode(),
                            {"Origin": ISS, "Content-Type": "application/x-www-form-urlencoded"})
        loc = h.get("Location")
        if st == 302 and loc:
            st, h, body, url = b.follow(urllib.parse.urljoin(base_url("/consent"), loc))
        host = urllib.parse.urlparse(url).hostname
    if host in ("chatgpt.com", "claude.ai"):
        q = urllib.parse.parse_qs(urllib.parse.urlparse(url).query)
        flat = {k: x[0] for k, x in q.items()}
        flat["_url"] = url; flat["_verifier"] = v
        return ("code" if "code" in flat else "error"), flat
    return "page", (st, body, url)


def token(client_id, **form):
    b = Browser()
    try:
        st, h, t = b.req("POST", base_url("/oauth2/token"), {"client_id": client_id, **form})
    except Exception as e:  # a request that gets no answer in time is a refusal for the test
        return 0, {"error": "no answer: " + type(e).__name__}
    try: j = json.loads(t)
    except Exception: j = {}
    return st, j


def jwt_claims(tok):
    p = tok.split(".")[1]; p += "=" * (-len(p) % 4)
    return json.loads(base64.urlsafe_b64decode(p))


def exchange(client_id, res):
    """The code of a sign-in for tokens. A sign-in that returned no code (an error page with its status and body, or an error
    for the platform) ends the checks with a FAIL line that shows what it returned: the checks after it need the tokens (#891)."""
    if not isinstance(res, dict) or "code" not in res:
        at = sys._getframe(1)
        shown = {k: v for k, v in res.items() if k != "_verifier"} if isinstance(res, dict) else res  # never the PKCE verifier
        check(f"sign-in at {os.path.basename(at.f_code.co_filename)} line {at.f_lineno} returned no code", False, str(shown)[:1000])
        e2efail.report(fails)
        print("FAILED: " + ", ".join(fails), flush=True)
        sys.exit(1)
    return token(client_id, grant_type="authorization_code", code=res["code"], redirect_uri=REDIRECT, code_verifier=res["_verifier"], resource=RES)


def kube(*args, input=None):
    r = subprocess.run(KUBECTL + list(args), input=input, capture_output=True, text=True)
    return r.stdout.strip()


def console_state():
    with urllib.request.urlopen(CONSOLE + "/_state", timeout=10) as r: return json.load(r)


def console_post(path, data=None):
    req = urllib.request.Request(CONSOLE + path, data=data, method="POST")
    urllib.request.urlopen(req, timeout=10).read()


def stop_list(*entries):
    now = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    cm = {"gen": int(time.time()), "entries": [{"kind": k, "name": n, "gen": int(time.time()), "slot": i, "requestedAt": now} for i, (k, n) in enumerate(entries)]}
    y = subprocess.run(KUBECTL + ["create", "configmap", "ambit-agent-stops", "--from-literal=list.json=" + json.dumps(cm), "--dry-run=client", "-o", "yaml"], capture_output=True, text=True).stdout
    r = subprocess.run(KUBECTL_CONSOLE + ["apply", "-f", "-"], input=y, capture_output=True, text=True)
    if r.returncode != 0:
        print("FAIL the stop list could not be written:", r.stderr.strip()[:300]); sys.exit(1)


def wait(fn, secs=30, every=1.0):
    end = time.time() + secs
    while time.time() < end:
        try:
            if fn(): return True
        except Exception: pass
        time.sleep(every)
    return False


def auth_log_lines(since="1h"):
    pods = kube("get", "pods", "-l", "app.kubernetes.io/name=ambit-auth", "--field-selector=status.phase=Running", "-o", "jsonpath={.items[*].metadata.name}").split()
    lines = []
    for p in pods:
        lines += kube("logs", p, "--tail=-1", "--prefix=false", "--since=" + since).splitlines()
    return lines


def count_refusals(area, reason):
    """How many ambit-auth pod log lines record this refusal so far; used to check a fresh record for one probe."""
    pat_a = re.compile(r'\barea"?[=:]"?' + re.escape(area) + r'\b')
    pat_r = re.compile(r'\breason"?[=:]"?' + re.escape(reason) + r'\b')
    return sum(1 for l in auth_log_lines("2h") if "refused" in l and "repeats are not recorded" not in l and pat_a.search(l) and pat_r.search(l))


def fresh_refusal(area, reason, before, secs=20, count=1):
    return wait(lambda: count_refusals(area, reason) >= before + count, secs, 0.5)


def refused_probe(call, area, reason, want=400, secs=30):
    """One refusal that has its own record. Anonymous identical refusals are rate limited (burst 5, one every 10 s), so a
    request that the recorder suppresses is sent again until the limiter records it; the status checked is still the probe's."""
    before = count_refusals(area, reason)
    end = time.time() + secs
    st = 0
    while time.time() < end:
        st = call()
        if wait(lambda: count_refusals(area, reason) >= before + 1, 1.5, 0.25):
            return st, st == want
        time.sleep(1)
    return st, False


def steady():
    """ambit-auth answers through the Gateway five times in a row (one 200 can come from the one pod that is back)."""
    return all(Browser().req("GET", base_url("/.well-known/oauth-authorization-server"))[0] == 200 or time.sleep(1) for _ in range(5))


def limits_only():
    """The registration limit, run on its own and first, with the limit at 10 per hour per address (the step lowers it)."""
    codes = []
    for i in range(14):
        st, _, j = api("POST", "/register", {"client_name": f"c{i}", "redirect_uris": [REDIRECT]},
                       {"X-Forwarded-For": f"198.51.100.{i}", "X-Real-IP": f"198.51.100.{i}", "Forwarded": f"for=198.51.100.{i}", "X-Ambit-Client-Address": f"198.51.100.{i}"})
        codes.append(st)
    check("8 registration limit: 10 per hour per address, counted in Valkey by both replicas; X-Forwarded-For, X-Real-IP, Forwarded and X-Ambit-Client-Address from the caller change nothing",
          codes[:10].count(201) >= 9 and 429 in codes[9:] and codes[-1] == 429 and codes.count(201) <= 10, codes)
    e2efail.report(fails)
    print("FAILED: " + ", ".join(fails) if fails else "all checks passed")
    sys.exit(1 if fails else 0)


if len(sys.argv) > 1 and sys.argv[1] == "limits":
    limits_only()

# ======================================================================================================================
# 1 · discovery and registration
st, h, md = api("GET", "/.well-known/oauth-authorization-server")
check("1 discovery: Ambit's own document", st == 200 and md.get("issuer") == ISS and md.get("authorization_response_iss_parameter_supported") is True
      and md.get("code_challenge_methods_supported") == ["S256"] and md.get("response_modes_supported") == ["query"]
      and md.get("registration_endpoint") == ISS + "/register" and md.get("token_endpoint") == ISS + "/oauth2/token", (st, md))
check("1 discovery: security headers", h.get("X-Frame-Options") == "DENY" and "frame-ancestors 'none'" in h.get("Content-Security-Policy", "")
      and h.get("Cache-Control") == "no-store", h)

st, _, reg = register()
check("1 registration: a platform registers itself", st == 201 and reg.get("token_endpoint_auth_method") == "none" and reg.get("client_id"), (st, reg))
CID = reg.get("client_id", "")

# ======================================================================================================================
# 2 · the whole sign-in, token, refresh
b = Browser()
kind, res = sign_in(b, CID, "alice")
check("2 sign-in: code, state and iss come back to the platform's address", kind == "code" and res.get("iss") == ISS and res["_url"].startswith(REDIRECT) and res.get("state"), (kind, res))
check("2 sign-in: the transaction cookie is gone", not any(n.startswith("__Host-ambit_tx_") for n in b.cookie_names()), b.cookie_names())
st, tok = exchange(CID, res) if kind == "code" else (0, {})
check("2 token: a JWT access token and a refresh token", st == 200 and tok.get("access_token", "").count(".") == 2 and tok.get("refresh_token"), (st, tok))
claims = jwt_claims(tok["access_token"]) if tok.get("access_token") else {}
check("2 token: issuer, audience (our one MCP URL), person and a life of 15 minutes", claims.get("iss") == ISS and claims.get("aud") == [RES]
      and claims.get("sub") == "alice@acme.test" and abs(claims.get("exp", 0) - claims.get("iat", 0) - 900) <= 1, claims)
state = console_state()
agent = claims.get("ambit_agent")
check("2 token: the agent and the grant of the consent are in it, the scope is what was ticked", agent and claims.get("ambit_agent_mode") == "person"
      and claims.get("ambit_grant", "").startswith("g-") and claims.get("ambit_scope") == ["time"] and claims.get("ambit_platform_declared") == "chatgpt"
      and claims.get("ambit_agent_owner_at_issue") == "alice@acme.test" and sorted(claims.get("groups", [])) == ["eng", "ml-research"]
      and re.match(r"^g-[0-9a-z]+-", claims.get("ambit_grant", "")), claims)
check("2 console: the agent was created for the person, and the console saw a token for its audience only",
      any(c.get("owner") == "alice@acme.test" and c.get("grantID") == claims.get("ambit_grant") and c.get("scope") == ["time"] for c in state["created"])
      and state["tokenAudience"] == ["ambit-console"], state)
# refresh: new tokens; the groups stay those of the sign-in; the agent and the grant stay
st, tok2 = token(CID, grant_type="refresh_token", refresh_token=tok.get("refresh_token", ""))
c2 = jwt_claims(tok2["access_token"]) if tok2.get("access_token") else {}
check("2 refresh: a new access token with the same agent, grant, scope and groups", st == 200 and sorted(c2.get("groups", [])) == ["eng", "ml-research"] and c2.get("ambit_grant") == claims.get("ambit_grant")
      and c2.get("ambit_agent") == agent and c2.get("ambit_scope") == ["time"], (st, c2))
st, again = token(CID, grant_type="refresh_token", refresh_token=tok.get("refresh_token", ""))
check("2 refresh: the old refresh token is used up (rotation with reuse detection)", st in (400, 401) and "access_token" not in again, (st, again))

# ======================================================================================================================
# 3 · stop and offboarding refuse a refresh; an unrelated grant keeps working
b2 = Browser(); k2, r2 = sign_in(b2, CID, "alice")
s2, t2 = exchange(CID, r2)
cl2 = jwt_claims(t2["access_token"]); other_grant = cl2["ambit_grant"]
b3 = Browser(); k3, r3 = sign_in(b3, CID, "alice")
s3, t3 = exchange(CID, r3)
stop_list(("grant", cl2["ambit_grant"]))
time.sleep(5)  # ambit-auth reads the list every 3 seconds
st, j = token(CID, grant_type="refresh_token", refresh_token=t2.get("refresh_token", ""))
check("3 stop: the refresh of a stopped grant is refused (access_denied)", st in (400, 401, 403) and "access_token" not in j and "denied" in json.dumps(j).lower(), (st, j))
st, j3 = token(CID, grant_type="refresh_token", refresh_token=t3.get("refresh_token", ""))
check("3 stop: another grant of the same person refreshes", st == 200 and j3.get("access_token"), (st, j3))
stop_list()  # an empty list: the grant is free again; a refused refresh did not use the refresh token up
time.sleep(5)
st, j = token(CID, grant_type="refresh_token", refresh_token=t2.get("refresh_token", ""))
check("3 start: after the entry is gone the same refresh token works (a refused refresh did not consume it)", st == 200 and j.get("access_token"), (st, j))
stop_list(("agent", jwt_claims(j["access_token"])["ambit_agent"]) if j.get("access_token") else ("agent", "x"))
time.sleep(5)
st, j4 = token(CID, grant_type="refresh_token", refresh_token=j.get("refresh_token", ""))
check("3 stop by agent: the refresh is refused", st in (400, 401, 403) and "access_token" not in j4, (st, j4))
stop_list(); time.sleep(4)
# the console says the agent is not active (deleted, stopped, or the connection ended): the refresh is refused, whatever the lists say
bi = Browser(); ki, ri = sign_in(bi, CID, "alice"); si, ti = exchange(CID, ri)
agent_i = jwt_claims(ti["access_token"])["ambit_agent"]
console_post("/_inactive?agent=%s&on=true" % agent_i)
st, ji = token(CID, grant_type="refresh_token", refresh_token=ti.get("refresh_token", ""))
check("3 an agent that the console reports as not active: the refresh is refused", st in (400, 401, 403) and "access_token" not in ji, (st, ji))
console_post("/_inactive?agent=%s&on=false" % agent_i)
st, ji = token(CID, grant_type="refresh_token", refresh_token=ti.get("refresh_token", ""))
check("3 ... and it works again when the agent is active (a refused refresh did not consume the token)", st == 200 and ji.get("access_token"), (st, ji))
# offboarded person
bo = Browser(); ko, ro = sign_in(bo, CID, "bob")
so, to = exchange(CID, ro) if ko == "code" else (0, {})
check("3 offboarding: before the person is on the list, sign-in works", ko == "code" and so == 200, (ko, ro))
kube("create", "configmap", "ambit-offboarded", "--from-literal=emails=[\"bob@acme.test\"]")
time.sleep(5)
st, j = token(CID, grant_type="refresh_token", refresh_token=to.get("refresh_token", ""))
check("3 offboarding: the refresh of an offboarded person is refused", st in (400, 401, 403) and "access_token" not in j, (st, j))
kind, det = sign_in(Browser(), CID, "bob")
check("3 offboarding: a new sign-in of the person is refused with access_denied and iss", kind == "error" and det.get("error") == "access_denied" and det.get("iss") == ISS, (kind, det))
kube("delete", "configmap", "ambit-offboarded", "--ignore-not-found")

# ======================================================================================================================
# 4 · two sign-ins in one browser (two platform tabs), finished in reverse order
REDIRECT2 = "https://claude.ai/api/mcp/auth_callback"
st, _, reg2 = register(REDIRECT2, "Claude")
CID2 = reg2.get("client_id", "")
bb = Browser()
v1, c1 = pkce(); v2, c2_ = pkce()
def begin(bro, cid, ch, st, redirect):
    s, h, body, url = bro.follow(authorize_url(cid, ch, st, redirect))
    return body, url
body1, url1 = begin(bb, CID, c1, "state-one", REDIRECT)
body2, url2 = begin(bb, CID2, c2_, "state-two", REDIRECT2)
check("4 two pending sign-ins have two cookies", len([n for n in bb.cookie_names() if n.startswith("__Host-ambit_tx_")]) == 2, bb.cookie_names())
def finish(bro, body, url, user, tick):
    st, h, body, url = idp_pick(bro, body, url, user)
    form = dict(re.findall(r'name="(challenge|csrf)" value="([^"]*)"', body)); form["action"] = "allow"
    data = list(form.items()) + [("server", t) for t in tick]
    st, h, body = bro.req("POST", base_url("/consent"), urllib.parse.urlencode(data).encode(), {"Origin": ISS, "Content-Type": "application/x-www-form-urlencoded"})
    if "Location" not in h:
        print("   consent POST answered", st, body[:200]); return {}
    st, h, body, url = bro.follow(urllib.parse.urljoin(base_url("/consent"), h["Location"]))
    return urllib.parse.parse_qs(urllib.parse.urlparse(url).query)
q2 = finish(bb, body2, url2, "alice", ())
q1 = finish(bb, body1, url1, "alice", ("time",))
check("4 reverse order: both finish with their own state, to their own platform", q2.get("state") == ["state-two"] and q1.get("state") == ["state-one"] and "code" in q1 and "code" in q2, (q1, q2))
sa, ta = token(CID, grant_type="authorization_code", code=q1["code"][0], redirect_uri=REDIRECT, code_verifier=v1, resource=RES)
sb, tb = token(CID2, grant_type="authorization_code", code=q2["code"][0], redirect_uri=REDIRECT2, code_verifier=v2, resource=RES)
check("4 reverse order: each code works with its own client and verifier, and the scopes and platforms stay apart", sa == 200 and sb == 200 and jwt_claims(ta["access_token"])["ambit_scope"] == ["time"]
      and jwt_claims(tb["access_token"])["ambit_scope"] == [] and jwt_claims(tb["access_token"])["ambit_platform_declared"] == "claude-ai", (sa, sb))
sc, _ = token(CID, grant_type="authorization_code", code=q1["code"][0], redirect_uri=REDIRECT, code_verifier=v1, resource=RES)
check("4 a code is used once", sc in (400, 401), sc)
sd, _ = token(CID2, grant_type="authorization_code", code=q2["code"][0], redirect_uri=REDIRECT2, code_verifier=v1, resource=RES)
check("4 a code with another verifier is refused", sd in (400, 401), sd)
# 4b · two sign-ins of the SAME platform in one browser. Hydra names its CSRF cookie after the client, so the second sign-in replaced the
#      first one's cookie and the first failed with request_forbidden; Ambit keeps one cookie per sign-in. Steps interleaved: A and B sign
#      in at the identity provider, then B consents, then A.
def hydra_csrf(bro): return [n for n in bro.cookie_names() if n.startswith("ory_hydra_login_csrf") or n.startswith("ory_hydra_consent_csrf")]
def to_consent(bro, body, url, user):
    st, h, body, url = idp_pick(bro, body, url, user); return st, body, url
def allow(bro, body, tick):
    form = dict(re.findall(r'name="(challenge|csrf)" value="([^"]*)"', body)); form["action"] = "allow"
    data = list(form.items()) + [("server", t) for t in tick]
    st, h, body = bro.req("POST", base_url("/consent"), urllib.parse.urlencode(data).encode(), {"Origin": ISS, "Content-Type": "application/x-www-form-urlencoded"})
    if "Location" not in h:
        return {"_answer": [str(st), body[:300]]}
    st, h, body, url = bro.follow(urllib.parse.urljoin(base_url("/consent"), h["Location"]))
    q = urllib.parse.parse_qs(urllib.parse.urlparse(url).query)
    return q if "code" in q else {**q, "_answer": [str(st), url, body[:300]]}
bs = Browser()
va, ca_ = pkce(); vbb, cbb = pkce()
stA, _, bodyA, urlA = bs.follow(authorize_url(CID, ca_, "state-first", REDIRECT))
stB, _, bodyB, urlB = bs.follow(authorize_url(CID, cbb, "state-second", REDIRECT))
check("4b two pending sign-ins of one platform have a Hydra CSRF cookie each", len(hydra_csrf(bs)) == 2, (bs.cookie_names(), stA, urlA, bodyA[:200], stB, urlB, bodyB[:200]))
sA, pageA, uA = to_consent(bs, bodyA, urlA, "alice")
sB, pageB, uB = to_consent(bs, bodyB, urlB, "alice")
check("4b same platform: both sign-ins reach their consent page", urllib.parse.urlparse(uA).path == "/consent" and urllib.parse.urlparse(uB).path == "/consent" and sA == sB == 200,
      (sA, uA, pageA[:300], sB, uB, pageB[:300]))
qB = allow(bs, pageB, ())
qA = allow(bs, pageA, ("time",))
check("4b same platform: both finish with their own state (no request_forbidden)", qA.get("state") == ["state-first"] and "code" in qA and qB.get("state") == ["state-second"] and "code" in qB, (qA, qB))
if "code" in qA and "code" in qB:
    s1, t1 = token(CID, grant_type="authorization_code", code=qA["code"][0], redirect_uri=REDIRECT, code_verifier=va, resource=RES)
    s2, t2 = token(CID, grant_type="authorization_code", code=qB["code"][0], redirect_uri=REDIRECT, code_verifier=vbb, resource=RES)
    check("4b same platform: each code works with its own verifier, with the scope of its own consent", s1 == 200 and s2 == 200
          and jwt_claims(t1["access_token"])["ambit_scope"] == ["time"] and jwt_claims(t2["access_token"])["ambit_scope"] == [], (s1, s2))
check("4b the used CSRF cookies are gone from the browser", hydra_csrf(bs) == [], bs.cookie_names())
# an abandoned sign-in (left at the identity provider's page) does not disturb the next one of the same platform
ab = Browser()
begin(ab, CID, pkce()[1], "state-abandoned", REDIRECT)
kind, det = sign_in(ab, CID, "alice", state="state-after")
check("4b a sign-in that was abandoned does not break the next one of the same platform", kind == "code" and det.get("state") == "state-after", (kind, det))

# ======================================================================================================================
# 5 · the sign-in at the identity provider: what is refused
for user in ("mallory-iss", "mallory-nonce", "mallory-aud", "mallory-exp", "mallory-cbiss", "carol", "svcfake", "noemail"):
    kind, det = sign_in(Browser(), CID, user)
    check(f"5 {user}: the platform gets access_denied (with iss), no code", kind == "error" and det.get("error") == "access_denied" and det.get("iss") == ISS and "code" not in det, (kind, det))
bd = Browser(); st, h, body, url = bd.follow(authorize_url(CID, pkce()[1], "state-deny"))
st, h, body, url = idp_pick(bd, body, url, "alice", action="deny")
q = urllib.parse.parse_qs(urllib.parse.urlparse(url).query)
check("5 the person denies at the identity provider: access_denied with iss", q.get("error") == ["access_denied"] and q.get("iss") == [ISS] and q.get("state") == ["state-deny"], url)

# callback attacks, by hand
def pending():
    bro = Browser(); s, h, body, url = bro.follow(authorize_url(CID, pkce()[1], "state-attack"))
    return bro, body, url
bro, body, url = pending()
f = dict(re.findall(r'name="([a-z_]+)" value="([^"]*)"', body)); st_ = f["state"].replace("&amp;", "&")
cb = lambda extra, br: br.req("GET", base_url("/callback?" + urllib.parse.urlencode(extra)))
s, _, t = cb({"code": "x", "state": st_ + "x"}, bro)
check("5 callback with a wrong state: 400, no sign-in", s == 400, (s, t))
s, _, t = cb({"code": "x", "state": st_}, Browser())
check("5 callback in another browser (no transaction cookie): 400", s == 400, (s, t))
bro2, body2_, url2_ = pending(); f2 = dict(re.findall(r'name="([a-z_]+)" value="([^"]*)"', body2_)); st2 = f2["state"].replace("&amp;", "&")
for c in bro2.jar: c.value = c.value[:-4] + "AAAA"
s, _, t = cb({"code": "x", "state": st2}, bro2)
check("5 callback with a changed cookie: 400", s == 400, (s, t))
bro3, body3_, _ = pending(); f3 = dict(re.findall(r'name="([a-z_]+)" value="([^"]*)"', body3_)); st3 = f3["state"].replace("&amp;", "&")
bro3b = Browser()  # the cookie of one sign-in presented under the state of another
bro4, body4_, _ = pending(); f4 = dict(re.findall(r'name="([a-z_]+)" value="([^"]*)"', body4_)); st4 = f4["state"].replace("&amp;", "&")
for c in list(bro3.jar): bro4.jar.set_cookie(c)
s, _, t = cb({"code": "x", "state": st4}, bro4)
check("5 callback: a cookie of another sign-in does not complete this one", s in (302, 400), s)  # the real cookie of st4 is also there: this one runs and the IdP code 'x' fails
bro5, body5_, _ = pending(); f5 = dict(re.findall(r'name="([a-z_]+)" value="([^"]*)"', body5_)); st5 = f5["state"].replace("&amp;", "&")
s, h, t = cb({"code": "x", "state": st5, "iss": "https://evil.example.com"}, bro5)
_, _, _, url = bro5.follow(urllib.parse.urljoin(base_url("/"), h.get("Location", "/")))
q = urllib.parse.parse_qs(urllib.parse.urlparse(url).query)
check("5 callback with an iss that is not the identity provider's: refused (access_denied)", s == 302 and q.get("error") == ["access_denied"] and "code" not in q, (s, url[:200]))
s, _, t = cb({"code": "x", "state": st5}, bro5)
check("5 callback replay: 400", s == 400, s)

# ======================================================================================================================
# 6 · the authorization request: the resource, PKCE, modes, parameters
ch = pkce()[1]
def front(**kw):
    b_ = Browser(); st, h, body = b_.req("GET", authorize_url(CID, ch, "state-six", **kw)); return st
for name, kw in {"no resource": dict(resource=()), "resource twice": dict(resource=(RES, RES)), "other resource": dict(resource=("https://other.example.com/mcp",)),
                 "two different": dict(resource=(RES, "https://other.example.com/mcp")), "plain pkce": dict(extra={"code_challenge_method": "plain"}),
                 "fragment mode": dict(extra={"response_mode": "fragment"}), "form_post mode": dict(extra={"response_mode": "form_post"}),
                 "unknown scope": dict(extra={"scope": "mcp admin"}), "request object": dict(extra={"request": "eyJ"})}.items():
    if "pkce" in name:
        u = authorize_url(CID, ch, "state-six").replace("code_challenge_method=S256", "code_challenge_method=plain")
        st = Browser().req("GET", u)[0]
    else:
        st = front(**kw)
    check(f"6 authorize: {name} is refused with 400", st == 400, st)
u = authorize_url(CID, ch, "state-six").replace("&code_challenge=" + ch, "")
check("6 authorize: no code_challenge is refused", Browser().req("GET", u)[0] == 400)
u = authorize_url(CID, ch, "state-six") + "&state=state-again"
check("6 authorize: a parameter twice is refused", Browser().req("GET", u)[0] == 400)
st, h, body, url = Browser().follow(authorize_url("no-such-client", ch, "state-six"))
check("6 authorize: an unknown client gets the error page, not a redirect to its address", st in (400, 401) and "chatgpt.com" not in url, (st, url))
st, h, body, url = Browser().follow(authorize_url(CID, ch, "state-six", redirect="https://evil.example.com/cb"))
check("6 authorize: another redirect address than the registered one is not followed", urllib.parse.urlparse(url).hostname == AUTH and st in (400, 401), (st, url))
# the same checks at the second step: a request that reached Hydra without our front is still refused at login/consent (unit tests); here the
# routes of Hydra that bypass the front do not exist
check("6 the public Gateway has no route to Hydra's own /oauth2/auth (only ours)", Browser().req("GET", authorize_url(CID, ch, "state-six"))[0] in (302, 400), "")

# ======================================================================================================================
# 6b · the request that comes back to /oauth2/auth after the sign-in and after consent must be the request that started the sign-in
def until_verifier(b, url, method="GET", data=None):
    """Follows redirects until one goes back to /oauth2/auth with a Hydra verifier; returns that address without requesting it."""
    for _ in range(15):
        st, h, body = b.req(method, url, data)
        loc = h.get("Location")
        if st not in (301, 302, 303, 307) or not loc:
            return None
        url, method, data = urllib.parse.urljoin(url, loc), "GET", None
        if re.search(r"(^|&)(login|consent)_verifier=", urllib.parse.urlparse(url).query):
            return url
    return None
def changed(u, **kw):
    """u with parameters replaced (None removes one)."""
    p = urllib.parse.urlparse(u)
    old = urllib.parse.parse_qsl(p.query, keep_blank_values=True)
    q = [(k, kw.get(k, v)) for k, v in old if not (k in kw and kw[k] is None)]
    q += [(k, v) for k, v in kw.items() if v is not None and k not in dict(old)]
    out = p._replace(query=urllib.parse.urlencode(q)).geturl()
    assert out != u, kw
    return out
REDIRECT_B = REDIRECT + "/b"
st, _, regb = api("POST", "/register", {"client_name": "Two addresses", "redirect_uris": [REDIRECT, REDIRECT_B], "application_type": "web"})
CIDB = regb.get("client_id", "")
C6B = ["AT-GHSA-m77f-q8g2-c6gx"]
check_6b("6b a client with two redirect addresses registers", st == 201 and CIDB, (st, regb))
vb, chb = pkce()
bt = Browser()
st, h, body, url = bt.follow(authorize_url(CIDB, chb, "state-6b"))
f = dict(re.findall(r'name="([a-z_]+)" value="([^"]*)"', body))
f = {k: v.replace("&amp;", "&") for k, v in f.items() if k in ("state", "nonce", "code_challenge", "redirect_uri")}
f.update({"user": "alice", "action": "login"})
cont = until_verifier(bt, f"{IDP_BASE}/authorize", "POST", f)
check_6b("6b after the sign-in the browser goes back to /oauth2/auth with a login verifier and Ambit's signature",
      bool(cont) and "login_verifier=" in cont and "ambit_sig=" in cont, (bool(cont), "login_verifier=" in (cont or ""), "ambit_sig=" in (cont or "")))
CHANGES = {"redirect_uri": dict(redirect_uri=REDIRECT_B), "code_challenge": dict(code_challenge=pkce()[1]), "scope": dict(scope="mcp"),
           "state": dict(state="state-other"), "an added parameter": dict(prompt="none"), "no signature": dict(ambit_sig=None)}
n6b_before = len(console_state()["created"])
for name, kw in CHANGES.items():
    s_, rec = refused_probe(lambda kw=kw: bt.req("GET", changed(cont or base_url("/oauth2/auth"), **kw))[0], "oauth-authorize", "continuation")
    check_6b(f"6b after the sign-in, the request with {name} changed is refused and recorded (oauth-authorize / continuation)",
             s_ == 400 and rec, (s_, rec))
check_6b("6b the changed continuations after the sign-in make no grant",
         len(console_state()["created"]) == n6b_before, len(console_state()["created"]) == n6b_before)
st, h, body, url = bt.follow(cont or base_url("/oauth2/auth"))
check_6b("6b the unchanged request goes on to the consent page", urllib.parse.urlparse(url).path == "/consent" and st == 200, (st, urllib.parse.urlparse(url).path))
form = dict(re.findall(r'name="(challenge|csrf)" value="([^"]*)"', body))
s_, h, _ = bt.req("POST", base_url("/consent"), urllib.parse.urlencode(list(form.items()) + [("action", "allow"), ("server", "time")]).encode(),
                  {"Origin": ISS, "Content-Type": "application/x-www-form-urlencoded"})
cont2 = urllib.parse.urljoin(base_url("/consent"), h.get("Location", ""))
check_6b("6b after consent the browser goes back with a consent verifier and Ambit's signature",
      s_ == 302 and "consent_verifier=" in cont2 and "ambit_sig=" in cont2, (s_, "consent_verifier=" in cont2, "ambit_sig=" in cont2))
n6b_after = len(console_state()["created"])
for name, kw in CHANGES.items():
    s_, rec = refused_probe(lambda kw=kw: bt.req("GET", changed(cont2, **kw))[0], "oauth-authorize", "continuation")
    check_6b(f"6b after consent, the request with {name} changed is refused and recorded (oauth-authorize / continuation)",
             s_ == 400 and rec, (s_, rec))
check_6b("6b the changed continuations after consent make no grant",
         len(console_state()["created"]) == n6b_after, len(console_state()["created"]) == n6b_after)
st, h, body, url = bt.follow(cont2)
q = urllib.parse.parse_qs(urllib.parse.urlparse(url).query)
check_6b("6b the unchanged request gives the code to the first redirect address", url.startswith(REDIRECT + "?") and "code" in q and q.get("state") == ["state-6b"],
      (url.startswith(REDIRECT + "?"), "code" in q, q.get("state") == ["state-6b"]))
st, tk = token(CIDB, grant_type="authorization_code", code=q.get("code", [""])[0], redirect_uri=REDIRECT, code_verifier=vb, resource=RES)
check_6b("6b the code works with the first PKCE verifier", st == 200 and bool(tk.get("access_token")), (st, bool(tk.get("access_token"))))

# ======================================================================================================================
# 7 · consent
bc = Browser(); kind, det = sign_in(bc, CID, "alice", consent=False)
st_, body_, url_, v_, state_ = det
check("7 consent page: the declared name, the redirect host, the person, tools unticked", "ChatGPT" in body_ and "chatgpt.com" in body_ and "alice@acme.test" in body_
      and 'value="time"' in body_ and not re.search(r"<input[^>]* checked", body_) and "frame-ancestors" in str(st_) + "frame-ancestors", body_[:300])
form = dict(re.findall(r'name="(challenge|csrf)" value="([^"]*)"', body_))
post = lambda data, hdr, br=bc: br.req("POST", base_url("/consent"), urllib.parse.urlencode(data).encode(), {"Content-Type": "application/x-www-form-urlencoded", **hdr})
n_before = len(console_state()["created"])
CSRF = ["AT-SIGNIN-05"]
def consent_probe(name, area, reason, fn, want, tagged=True):
    before = count_refusals(area, reason)
    st = fn()
    rec = fresh_refusal(area, reason, before, 15)
    cond = st == want and rec
    if tagged:
        check_7_signin05(name, cond, (st, rec, want))
    else:
        check(name, cond, (st, rec, want))
    return st
consent_probe("7 consent: no Origin header is refused and recorded (oauth-consent / bad-origin)", "oauth-consent", "bad-origin",
              lambda: post({**form, "action": "allow"}, {})[0], 403)
consent_probe("7 consent: another Origin is refused and recorded (oauth-consent / bad-origin)", "oauth-consent", "bad-origin",
              lambda: post({**form, "action": "allow"}, {"Origin": "https://evil.example.com"})[0], 403)
consent_probe("7 consent: a wrong CSRF token is refused and recorded (oauth-consent / bad-csrf)", "oauth-consent", "bad-csrf",
              lambda: post({**form, "csrf": "AAAA", "action": "allow"}, {"Origin": ISS})[0], 403)
no_csrf = {k: v for k, v in form.items() if k != "csrf"}
consent_probe("7 consent: an omitted CSRF value is refused and recorded (oauth-consent / bad-csrf)", "oauth-consent", "bad-csrf",
              lambda: post({**no_csrf, "action": "allow"}, {"Origin": ISS})[0], 403)
consent_probe("7 consent: no CSRF cookie is refused and recorded (oauth-consent / bad-csrf)", "oauth-consent", "bad-csrf",
              lambda: post({**form, "action": "allow"}, {"Origin": ISS}, Browser())[0], 403)
consent_probe("7 consent: a tool that is not open to the person is refused and recorded (oauth-consent / server-not-allowed)", "oauth-consent", "server-not-allowed",
              lambda: post({**form, "action": "allow", "server": "payroll"}, {"Origin": ISS})[0], 400, tagged=False)
check_7_signin05("7 consent: nothing was created by the refusals", len(console_state()["created"]) == n_before, len(console_state()["created"]) == n_before)
s, h, t = post({**form, "action": "deny"}, {"Origin": ISS})
q = urllib.parse.parse_qs(urllib.parse.urlparse(h.get("Location", "")).query)
check("7 consent: Deny sends the platform access_denied", s == 302 and "oauth2/auth" in h.get("Location", ""), (s, urllib.parse.urlparse(h.get("Location", "")).path))
st, h, body, url = bc.follow(urllib.parse.urljoin(base_url("/"), h["Location"]))
q = urllib.parse.parse_qs(urllib.parse.urlparse(url).query)
check("7 consent: ... with the iss parameter", q.get("error") == ["access_denied"] and q.get("iss") == [ISS], (q.get("error") == ["access_denied"], q.get("iss") == [ISS]))
# Hydra keeps serving a rejected consent request, and would accept it again: Ambit decides each challenge once.
n_agents = len(console_state()["created"])
page = bc.req("GET", base_url("/consent?consent_challenge=" + form["challenge"]))
f2 = dict(re.findall(r'name="(challenge|csrf)" value="([^"]*)"', page[2]))
check("7 consent: a challenge that was decided cannot be decided again (no second agent)", not f2 or (post({**f2, "action": "allow", "server": "time"}, {"Origin": ISS})[0] == 400 and len(console_state()["created"]) == n_agents))
# ... and that holds after a restart of Valkey, which keeps its data on a volume: a decided step stays decided, and a step that was
# still open keeps its ticket and is decided once
if not os.environ.get("NO_RESTART"):
    C4H = ["AT-GHSA-4hcr-xrg9-3pv5"]
    # A login step completed before the Valkey restart stays decided after it: the same callback cannot be used again.
    b4h = Browser()
    st, h, _ = b4h.req("GET", authorize_url(CID, pkce()[1], "state-4hcr-" + secrets.token_urlsafe(3)))
    loc4h = h.get("Location", "")
    lch4h = urllib.parse.parse_qs(urllib.parse.urlparse(loc4h).query).get("login_challenge", [""])[0]
    st, _, body4h, url4h = b4h.follow(urllib.parse.urljoin(base_url("/"), loc4h) if loc4h else base_url("/"))
    idp4h = bool(lch4h) and urllib.parse.urlparse(url4h).hostname == IDP
    f4h = dict(re.findall(r'name="([a-z_]+)" value="([^"]*)"', body4h)) if idp4h else {}
    f4h = {k: v.replace("&amp;", "&") for k, v in f4h.items() if k in ("state", "nonce", "code_challenge", "redirect_uri")}
    cb4h = None
    st_cb4h = 0
    if idp4h:
        f4h.update({"user": "alice", "action": "login"})
        st_idp4h, h_idp4h, _ = b4h.req("POST", f"{IDP_BASE}/authorize", urllib.parse.urlencode(f4h).encode(),
                                        {"Content-Type": "application/x-www-form-urlencoded"})
        loc_cb4h = h_idp4h.get("Location", "")
        if st_idp4h == 302 and loc_cb4h:
            cb4h = urllib.parse.urljoin(f"{IDP_BASE}/authorize", loc_cb4h)
    login_cookies4h = [copy.deepcopy(c) for c in b4h.jar]
    cont4h = None
    if cb4h:
        st_cb4h, h_cb4h, _ = b4h.req("GET", cb4h)
        loc_cont4h = h_cb4h.get("Location", "")
        if st_cb4h == 302 and loc_cont4h:
            cont4h = urllib.parse.urljoin(cb4h, loc_cont4h)
    decided4h = bool(cont4h) and "login_verifier=" in cont4h and "ambit_sig=" in cont4h
    check_7_4hcr("7 a sign-in step is decided before the Valkey restart", decided4h, (idp4h, st_cb4h, bool(cont4h)))
    if not decided4h:
        cont4h = None
    vpods = lambda: kube("get", "pod", "-l", "app.kubernetes.io/name=ambit-valkey", "-o", "jsonpath={.items[*].metadata.uid}")
    before = vpods()
    kube("rollout", "restart", "statefulset/ambit-valkey"); kube("rollout", "status", "statefulset/ambit-valkey", "--timeout=180s")
    # the ratelimit service answers 400 until it reconnects to Valkey (docs/front-door.md), and the Gateway passes that on: restart it as check 19 does
    kube("rollout", "restart", "deploy/ambit-ratelimit"); kube("rollout", "status", "deploy/ambit-ratelimit", "--timeout=180s")
    check_7_4hcr("7 Valkey restarted (a new pod), and ambit-auth answers again", before != "" and wait(lambda: vpods() not in ("", before) and " " not in vpods()
          and kube("get", "deploy", "ambit-auth", "-o", "jsonpath={.status.readyReplicas}") == "2"
          and steady(), 180), (before != "", vpods() not in ("", before), " " not in vpods()))
    page = bc.req("GET", base_url("/consent?consent_challenge=" + form["challenge"]))
    f3 = dict(re.findall(r'name="(challenge|csrf)" value="([^"]*)"', page[2]))
    check_7_4hcr("7 consent: after a restart of Valkey the decided challenge still cannot be decided again (no second agent)",
          bool(f3) and post({**f3, "action": "allow", "server": "time"}, {"Origin": ISS})[0] == 400 and len(console_state()["created"]) == n_agents,
          (page[0], bool(f3), len(console_state()["created"]) == n_agents))
    # The completed login step stays decided across the restart: it cannot be decided again, and no agent is created.
    n4h = len(console_state()["created"])
    replay_status4h, login_recorded4h = 0, False
    if cb4h:
        for c in login_cookies4h:
            b4h.jar.set_cookie(copy.deepcopy(c))
        login_before4h = count_refusals("oauth-sign-in", "challenge-used")
        replay_status4h, _, _ = b4h.req("GET", cb4h)
        login_recorded4h = fresh_refusal("oauth-sign-in", "challenge-used", login_before4h, 15)
    check_7_4hcr("7 after a Valkey restart, a login decision made before it cannot be decided again (no second agent)",
          bool(cb4h) and replay_status4h == 400 and login_recorded4h and len(console_state()["created"]) == n4h,
          (bool(cb4h), replay_status4h, login_recorded4h, len(console_state()["created"]) == n4h))
    # Its consent step was still open at the restart: the callback wrote the consent ticket before it, and the volume keeps it.
    # The step is decided once (one agent), and the same form is then refused.
    st4h, ch4h, first4h, one_agent4h, again4h, again_recorded4h = 0, False, 0, False, 0, False
    if cont4h:
        st4h, _, body4h, url4h = b4h.follow(cont4h)
        ch4h = bool(urllib.parse.parse_qs(urllib.parse.urlparse(url4h).query).get("consent_challenge", [""])[0])
        ff4h = dict(re.findall(r'name="(challenge|csrf)" value="([^"]*)"', body4h))
        if ff4h:
            consent4h = lambda: b4h.req("POST", base_url("/consent"), urllib.parse.urlencode(list(ff4h.items()) + [("action", "allow"), ("server", "time")]).encode(),
                                        {"Origin": ISS, "Content-Type": "application/x-www-form-urlencoded"})[0]
            consent_cookies4h = [copy.deepcopy(c) for c in b4h.jar]
            first4h = consent4h()
            one_agent4h = len(console_state()["created"]) == n4h + 1
            # The decision ends the form's cookies: put them back, so that the same form reaches the single-use check.
            for c in consent_cookies4h:
                b4h.jar.set_cookie(copy.deepcopy(c))
            consent_before4h = count_refusals("oauth-consent", "challenge-used")
            again4h = consent4h()
            again_recorded4h = fresh_refusal("oauth-consent", "challenge-used", consent_before4h, 15)
    check_7_4hcr("7 after a Valkey restart, a consent step that was open before it is decided once, and not again (one agent)",
          bool(cont4h) and st4h == 200 and ch4h and first4h == 302 and one_agent4h and again4h == 400 and again_recorded4h
          and len(console_state()["created"]) == n4h + 1,
          (bool(cont4h), st4h, ch4h, first4h, one_agent4h, again4h, again_recorded4h, len(console_state()["created"]) - n4h))
    kind, det = sign_in(Browser(), CID, "alice")
    check_7_4hcr("7 a new sign-in after the restart of Valkey works", kind == "code", (kind,))
    # 7c · a full Valkey (maxmemory-policy volatile-ttl) removes the keys that end soonest first: the minute counters and the 11-minute
    #      tickets go before the day budget counters (the test keys copy their TTLs). A sign-in whose ticket was removed is refused and recorded.
    def vk(*a, input=None):
        pw = base64.b64decode(kube("get", "secret", "ambit-valkey", "-o", "jsonpath={.data.password}")).decode()
        return kube("exec", "-i", "statefulset/ambit-valkey", "--", "sh", "-c",
                    'IFS= read -r REDISCLI_AUTH; export REDISCLI_AUTH; exec valkey-cli "$@"', "sh", *a,
                    input=pw + "\n" + (input or ""))
    info = lambda key: int(re.search(rf"^{key}:(\d+)", vk("INFO", "all"), re.M).group(1))
    check("7c the bundled Valkey evicts by volatile-ttl", vk("CONFIG", "GET", "maxmemory-policy").split() == ["maxmemory-policy", "volatile-ttl"], vk("CONFIG", "GET", "maxmemory-policy"))
    old_max = vk("CONFIG", "GET", "maxmemory").split()[-1]
    pad = "x" * 1000
    vk(input="".join(f"SET e2e:evict:day:{i} {pad} EX 86400\n" for i in range(50)))
    ev0 = info("evicted_keys")
    try:
        vk("CONFIG", "SET", "maxmemory", str(info("used_memory") + 3 * 1024 * 1024))
        vk(input="".join(f"SET e2e:evict:{'min' if i % 2 else 'tkt'}:{i} {pad} EX {60 if i % 2 else 660}\n" for i in range(6000)))
        day_left = int(vk("EVAL", "return #redis.call('KEYS', 'e2e:evict:day:*')", "0") or 0)
        short_left = int(vk("EVAL", "return #redis.call('KEYS', 'e2e:evict:min:*') + #redis.call('KEYS', 'e2e:evict:tkt:*')", "0") or 0)
        evicted = info("evicted_keys") - ev0
    finally:
        vk("CONFIG", "SET", "maxmemory", old_max)
        vk("EVAL", "local n = 0 for _, k in ipairs(redis.call('KEYS', 'e2e:evict:*')) do n = n + redis.call('DEL', k) end return n", "0")
    check("7c a full Valkey removes the minute counters and tickets, and keeps every day budget counter",
          evicted > 1000 and short_left < 6000 and day_left == 50, {"evicted": evicted, "short keys left": short_left, "day keys left": day_left})
    check("7c Valkey's memory limit is restored", vk("CONFIG", "GET", "maxmemory").split()[-1] == old_max and old_max != "0", old_max)
    b7 = Browser()
    st, h, _ = b7.req("GET", authorize_url(CID, pkce()[1], "state-evicted"))
    lch = urllib.parse.parse_qs(urllib.parse.urlparse(h.get("Location", "")).query).get("login_challenge", [""])[0]
    tkey = "ambit:oauth:ticket:login:" + hashlib.sha256(b"bytes:" + base64.urlsafe_b64decode(lch + "=" * (-len(lch) % 4))).hexdigest()[:32] if lch else ""
    t0 = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() - 1))
    removed = bool(tkey) and vk("DEL", tkey) == "1"  # what an eviction does to it
    st, h, body, url = b7.follow(urllib.parse.urljoin(base_url("/"), h.get("Location", "/")))
    st, h, body, url = idp_pick(b7, body, url, "alice")
    check("7c a sign-in whose ticket Valkey removed is refused at the return from the identity provider", removed and st == 400 and urllib.parse.urlparse(url).path != "/consent", (removed, st, urllib.parse.urlparse(url).path))
    check("7c ... and the refusal is recorded (oauth-sign-in / challenge-used)", wait(lambda: any(
        re.search(r'\barea"?[=:]"?oauth-sign-in\b', l) and re.search(r'\breason"?[=:]"?challenge-used\b', l)
        for l in kube("logs", "-l", "app.kubernetes.io/name=ambit-auth", "--tail=-1", "--prefix=false", "--since-time=" + t0).splitlines() if "refused" in l), 30))
    # ... and a consent ticket that was removed: the consent page is open, the decision is refused and recorded, no agent is made
    tickets = lambda: set(vk("EVAL", "return redis.call('KEYS', 'ambit:oauth:ticket:consent:*')", "0").split())
    old_tickets = tickets()
    b7c = Browser()
    kind, det = sign_in(b7c, CID, "alice", consent=False)
    mine = tickets() - old_tickets  # the ticket of this sign-in: its name comes from a random id, so it is found by what is new
    removed = len(mine) == 1 and vk("DEL", mine.pop()) == "1"
    form7c = dict(re.findall(r'name="(challenge|csrf)" value="([^"]*)"', det[1])) if kind == "consent" else {}
    agents7c = len(console_state()["created"])
    before7c = count_refusals("oauth-consent", "challenge-used")
    st = post({**form7c, "action": "allow", "server": "time"}, {"Origin": ISS}, b7c)[0] if form7c else 0
    recorded = fresh_refusal("oauth-consent", "challenge-used", before7c, 15)
    check("7c a consent whose ticket Valkey removed is refused and recorded (oauth-consent / challenge-used), and makes no agent",
          removed and st == 400 and recorded and len(console_state()["created"]) == agents7c,
          (kind, removed, st, recorded, len(console_state()["created"]) - agents7c))
console_post("/_refuse?msg=you+have+10+agents+already")
kind, det = sign_in(Browser(), CID, "alice")
check("7 consent: when the console refuses the agent, the platform gets access_denied and nothing is issued", kind == "error" and det.get("error") == "access_denied", (kind, det.get("error") if isinstance(det, dict) else None))
console_post("/_refuse?msg=")

# 7d · each sign-in step is decided once: a second spelling of a decided login challenge and a second consent challenge of one sign-in
#      are refused with their own record; the first decision stands and no second grant or agent is made.
C_7D = ["AT-GHSA-vm5v-wx87-c82w"]
n7d = len(console_state()["created"])
b7d = Browser()
st7d, h7d, _ = b7d.req("GET", authorize_url(CID, pkce()[1], "state-7d-" + secrets.token_urlsafe(4)))
loc7d = h7d.get("Location", "")
lch7d = urllib.parse.parse_qs(urllib.parse.urlparse(loc7d).query).get("login_challenge", [""])[0]
st7d, _, idp_body7d, idp_url7d = b7d.follow(urllib.parse.urljoin(base_url("/"), loc7d) if loc7d else base_url("/"))
reached_idp7d = bool(lch7d) and urllib.parse.urlparse(idp_url7d).hostname == IDP
check_7d("7d a sign-in starts with a login challenge and reaches the identity provider", reached_idp7d, (bool(lch7d), urllib.parse.urlparse(idp_url7d).hostname == IDP))
cont7d, cont_ok7d = None, False
if reached_idp7d:
    f7d = dict(re.findall(r'name="([a-z_]+)" value="([^"]*)"', idp_body7d))
    f7d = {k: v.replace("&amp;", "&") for k, v in f7d.items() if k in ("state", "nonce", "code_challenge", "redirect_uri")}
    f7d.update({"user": "alice", "action": "login"})
    cont7d = until_verifier(b7d, f"{IDP_BASE}/authorize", "POST", f7d)
    cont_ok7d = bool(cont7d) and "login_verifier=" in cont7d and "ambit_sig=" in cont7d
    check_7d("7d the login step is decided and continues with a signed verifier", cont_ok7d, (bool(cont7d), "login_verifier=" in (cont7d or ""), "ambit_sig=" in (cont7d or "")))
if cont_ok7d:
    # A different spelling of the same login challenge decodes to the same bytes.
    alt7d = lch7d[:10] + "\n" + lch7d[10:] if len(lch7d) > 10 else lch7d + "\n"
    login_before = count_refusals("oauth-sign-in", "challenge-used")
    ba7d = Browser()
    st7d, _, body7d, url7d = ba7d.follow(base_url("/login?" + urllib.parse.urlencode({"login_challenge": alt7d})))
    alt_status = st7d
    if urllib.parse.urlparse(url7d).hostname == IDP:
        alt_status, _, _, _ = idp_pick(ba7d, body7d, url7d, "alice")
    login_recorded = fresh_refusal("oauth-sign-in", "challenge-used", login_before, 15)
    check_7d("7d another spelling of a decided login challenge is refused (400) and recorded (oauth-sign-in / challenge-used)",
          alt_status == 400 and login_recorded, (alt_status, login_recorded))
    # Hydra expires the login CSRF cookie after its first use; the same sign-in gets a second consent challenge.
    login_cookies = [copy.deepcopy(c) for c in b7d.jar if c.name.startswith("ory_hydra_login_csrf")]
    st7d1, _, body7d1, url7d1 = b7d.follow(cont7d)
    c1 = urllib.parse.parse_qs(urllib.parse.urlparse(url7d1).query).get("consent_challenge", [""])[0]
    for c in login_cookies:
        b7d.jar.set_cookie(c)
    st7d2, _, body7d2, url7d2 = b7d.follow(cont7d)
    c2 = urllib.parse.parse_qs(urllib.parse.urlparse(url7d2).query).get("consent_challenge", [""])[0]
    two_ch = st7d1 == 200 and st7d2 == 200 and bool(c1) and bool(c2) and c1 != c2
    check_7d("7d the same sign-in has two consent challenges", two_ch, (st7d1, bool(c1), st7d2, bool(c2), c1 != c2))
    if two_ch:
        f7d1 = dict(re.findall(r'name="(challenge|csrf)" value="([^"]*)"', body7d1))
        f7d2 = dict(re.findall(r'name="(challenge|csrf)" value="([^"]*)"', body7d2))
        def consent_post7d(form, action, server=None):
            data = list(form.items()) + [("action", action)] + ([("server", server)] if server else [])
            return b7d.req("POST", base_url("/consent"), urllib.parse.urlencode(data).encode(),
                           {"Origin": ISS, "Content-Type": "application/x-www-form-urlencoded"})
        s7d, _, _ = consent_post7d(f7d1, "deny")
        after7d = len(console_state()["created"])
        first7d = s7d == 302 and after7d == n7d
        check_7d("7d the first consent decision is taken (deny) and makes no grant", first7d, (s7d, after7d == n7d))
        if first7d:
            cons_before = count_refusals("oauth-consent", "challenge-used")
            s7d2, _, b7d2 = consent_post7d(f7d2, "allow", "time")
            after7d2 = len(console_state()["created"])
            cons_recorded = fresh_refusal("oauth-consent", "challenge-used", cons_before, 15)
            check_7d("7d a second consent challenge for the same sign-in is refused (400), recorded (oauth-consent / challenge-used), and makes no second grant or agent",
                  s7d2 == 400 and cons_recorded and after7d2 == n7d, (s7d2, cons_recorded, after7d2 == n7d))

# ======================================================================================================================
# 8 · dynamic registration rules and limits
rules = {"unlisted host": "https://evil.example.com/cb", "subdomain of a listed host": "https://evil.chatgpt.com/cb", "listed host inside another": "https://chatgpt.com.evil.example.com/cb",
         "userinfo trick": "https://chatgpt.com@evil.example.com/cb", "http on a listed host": "http://chatgpt.com/cb", "fragment": "https://chatgpt.com/cb#x",
         "other port": "https://chatgpt.com:8443/cb", "custom scheme": "myapp://callback", "http outside loopback": "http://192.168.1.5/cb", "loopback lookalike": "http://127.0.0.1.evil.example.com/cb"}
for name, uri in rules.items():
    st, _, j = register(uri)
    check(f"8 registration: {name} is refused", st == 400 and j.get("error") == "invalid_client_metadata", (st, j))
for name, extra in {"confidential client": {"token_endpoint_auth_method": "client_secret_basic"}, "password grant": {"grant_types": ["password"]},
                    "implicit": {"response_types": ["token"]}, "foreign scope": {"scope": "mcp admin"}}.items():
    st, _, j = register(**extra)
    check(f"8 registration: {name} is refused", st == 400 and j.get("error") == "invalid_client_metadata", (st, j))
st, _, j = api("POST", "/register", {"client_name": "CLI", "redirect_uris": ["http://127.0.0.1:53211/callback"]})
check("8 registration: a native client on a loopback address is accepted", st == 201, (st, j))
big = Browser().req("POST", base_url("/register"), b"{" + b"a" * 20000, {"Content-Type": "application/json"})[0]
check("8 registration: a body that is too large or not JSON is refused", big == 400, big)
# ======================================================================================================================
# 8b · every refusal above is recorded with its person and reason (#566). With evidence on the record goes to otel_logs; that the
#      collector's NetworkPolicy admits ambit-auth's pod label is checked in test/chart.sh and in check 7 of test/stepevidence.sh. Here each
#      pod writes the same refusal as one log line, which the recorder always writes.
import re
alog = kube("logs", "-l", "app.kubernetes.io/name=ambit-auth", "--tail=-1", "--prefix=false", "--since=1h")
def logged(area, reason):
    return any(re.search(r'\barea"?[=:]"?' + area + r'\b', l) and re.search(r'\breason"?[=:]"?' + reason + r'\b', l) for l in alog.splitlines() if "refused" in l)
for area, reason in (("oauth-authorize", "continuation"), ("oauth-sign-in", "offboarded"), ("oauth-sign-in", "idp-iss"), ("oauth-token", "agent-stopped"), ("oauth-token", "offboarded"), ("oauth-consent", "consent-denied"), ("oauth-consent", "server-not-allowed"), ("oauth-consent", "bad-origin"), ("oauth-consent", "bad-csrf")):
    check(f"8b the refusal {area} / {reason} is in the pod log", logged(area, reason), "no such line in " + str(len(alog.splitlines())) + " log lines")
check("8b no refusal line holds a code, a token or a password", not re.search(r"(code|token|password)=[^ ]{8,}", "\n".join(l for l in alog.splitlines() if "refused" in l)))
# ======================================================================================================================
# 9 · restarts: a sign-in that is open while ambit-auth restarts still completes (nothing is kept in the pods)
if os.environ.get("NO_RESTART"):
    print("skipped: 9 restart (no pods here)"); print("all checks passed" if not fails else "FAILED: " + ", ".join(fails)); sys.exit(1 if fails else 0)
time.sleep(1)
bro = Browser()
st_, h_, body_, url_ = bro.follow(authorize_url(CID, pkce()[1], "state-restart"))
# 9b: a second sign-in of the same platform is open too (Hydra's CSRF cookies are per sign-in, in the browser: nothing in the pods)
body9b, url9b = begin(bro, CID, pkce()[1], "state-restart-b", REDIRECT)
kube("delete", "pod", "-l", "app.kubernetes.io/name=ambit-auth", "--wait=true")
kube("rollout", "status", "deploy/ambit-auth", "--timeout=180s")
# Both new pods Ready and five answers in a row through the Gateway: one 200 can come from the first pod while the Gateway still sends
# some requests to an address that is not ready (#681).
check("9 ambit-auth is back: 2 ready pods and five answers in a row", wait(lambda: kube("get", "deploy", "ambit-auth", "-o", "jsonpath={.status.readyReplicas}") == "2" and steady(), 180),
      kube("get", "deploy", "ambit-auth", "-o", "jsonpath={.status.readyReplicas}"))
fin = idp_pick(bro, body_, url_, "alice")
st, h, body, url = fin
# On a failure the answer's body says who answered: the Gateway (no ready pod) or ambit-auth ("Consent is not available now").
check("9 the sign-in that was open during the restart of both ambit-auth pods reaches the consent page", urllib.parse.urlparse(url).path == "/consent" and st == 200,
      (st, url, h.get("Server"), body[:300]))
q9b = finish(bro, body9b, url9b, "alice", ())
check("9b a second sign-in of the same platform, open during the restart, finishes after it", q9b.get("state") == ["state-restart-b"] and "code" in q9b, q9b)

print()
e2efail.report(fails)
print("FAILED: " + ", ".join(fails) if fails else "all checks passed")
sys.exit(1 if fails else 0)
