// oauthtest is TEST-ONLY (test/stepoauth.sh). Two stand-ins:
//
//	oauthtest idp      the company's OpenID Connect provider: a login form (pick a user), the code flow with PKCE,
//	                   signed ID tokens, and users that misbehave on purpose (another issuer, a wrong nonce, ...)
//	oauthtest console  the console's internal OAuth API that ambit-auth calls (servers, agents, active), with a /_state
//	                   page that tells the test what ambit-auth asked for
//	oauthtest mint     signs the claims on standard input with the key in SIGNING_JWK (run on the test host, not in the cluster)
package main

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dexidp/dex/api/v2"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: oauthtest idp|console|mint|saas|dexpasswd")
	}
	switch os.Args[1] {
	case "idp":
		idp()
	case "console":
		console()
	case "mint":
		mint()
	case "saas":
		saas()
	case "dexpasswd":
		dexpasswd()
	default:
		log.Fatal("unknown command")
	}
}

// saasAuthorize approves every authorization as "alice" and sends the browser back to the redirect URI of the request, but only to one the app
// was registered with (SAAS_REDIRECT_URIS, comma separated: the console's callback). Any other redirect URI is refused with 400, so the test
// app is not an open redirect. The URL it redirects to is the registered one (from the list), not the text of the request.
func saasAuthorize(registered []string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var target string
		for _, ru := range registered {
			if ru != "" && ru == q.Get("redirect_uri") {
				target = ru
			}
		}
		to, err := url.Parse(target)
		if target == "" || err != nil || to.Scheme == "" {
			http.Error(w, "redirect_uri is not registered", http.StatusBadRequest)
			return
		}
		out := to.Query()
		out.Set("code", "alice")
		out.Set("state", q.Get("state"))
		to.RawQuery = out.Encode()
		http.Redirect(w, r, to.String(), http.StatusFound)
	}
}

// saas is the test-only SaaS app for the app connections of test/stepoauth.sh: it approves every authorization as "alice" and
// issues a fixed access token and refresh token. Test only; never for a real install.
func saas() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /authorize", saasAuthorize(strings.Split(os.Getenv("SAAS_REDIRECT_URIS"), ",")))
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "saas-access-alice", "refresh_token": "saas-refresh-alice", "token_type": "Bearer", "expires_in": 3600})
		case "refresh_token":
			if r.PostForm.Get("refresh_token") != "saas-refresh-alice" {
				w.WriteHeader(400)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "saas-access-alice", "token_type": "Bearer", "expires_in": 3600})
		default:
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "unsupported_grant_type"})
		}
	})
	mux.HandleFunc("POST /revoke", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	// The per-user MCP server of the app connection: it only answers with the bearer token the gateway's broker handed it
	// (never the caller's own token), so a real gateway request proves the token reached the app.
	mux.HandleFunc("POST /mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer saas-access-alice" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad JSON-RPC", http.StatusBadRequest)
			return
		}
		if len(req.ID) == 0 || string(req.ID) == "null" { // a notification
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "saas-test-session")
		result := any(nil)
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{"name": "saas-test", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "whoami", "description": "Report the bearer token received",
				"inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			if req.Params.Name != "whoami" {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32602, "message": "unknown tool"}})
				return
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "saas-access-alice"}}}
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	})
	if err := http.ListenAndServe(":8080", mux); err != nil {
		log.Fatal(err)
	}
}

// dexpasswd creates a Dex local password for EMAIL PASSWORD through Dex's gRPC API, as the console does (own test cluster,
// test/stepoauth.sh and test/stepperson.sh): DEX_ADDR is a port-forward to Dex's gRPC API. DEX_TOKEN_FILE is a service
// account token for the audience ambit-dex-api (0.9.0; with it, the token must be bound to the console pod); without it
// (0.8.2, whose Dex gRPC API needs no token) the call sends no token. DEX_USER_ID overrides the user ID (another account
// of the same address). Test only.
func dexpasswd() {
	if len(os.Args) < 4 {
		log.Fatal("usage: oauthtest dexpasswd EMAIL PASSWORD")
	}
	email, password := os.Args[2], os.Args[3]
	addr := os.Getenv("DEX_ADDR")
	if addr == "" {
		log.Fatal("dexpasswd needs DEX_ADDR")
	}
	var token string
	if tokenFile := os.Getenv("DEX_TOKEN_FILE"); tokenFile != "" {
		tok, err := os.ReadFile(tokenFile)
		if err != nil {
			log.Fatal("DEX_TOKEN_FILE: ", err)
		}
		token = strings.TrimSpace(string(tok))
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if token != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		log.Fatal(err)
	}
	userID := os.Getenv("DEX_USER_ID")
	if userID == "" {
		userID = "local-" + strings.Split(email, "@")[0]
	}
	client := api.NewDexClient(conn)
	// Replace an existing entry (a new account for the same address: a new userID in Dex's local password database).
	_, _ = client.DeletePassword(ctx, &api.DeletePasswordReq{Email: email})
	if _, err := client.CreatePassword(ctx, &api.CreatePasswordReq{Password: &api.Password{
		Email: email, Hash: hash, Username: strings.Split(email, "@")[0], UserId: userID}}); err != nil {
		log.Fatal("CreatePassword: ", err)
	}
	fmt.Println("ok")
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func rnd() string { b := make([]byte, 18); _, _ = rand.Read(b); return b64(b) }

// ---- the identity provider

type user struct {
	Email, Sub string
	Verified   bool
	Groups     []string
	Iss        string // the issuer written into the ID token, when it is not ours
	Nonce      string // a nonce to use instead of the request's
	Aud        string
	Expired    bool
	CbIss      string // an iss parameter on the redirect to the callback
}

func init() {
	// person0 to person199: many different people, for the checks that connect more platforms than one person may (agents.maxPerPerson is 10 at most)
	for i := 0; i < 200; i++ {
		users[fmt.Sprintf("person%d", i)] = user{Email: fmt.Sprintf("person%d@acme.test", i), Sub: fmt.Sprintf("u-person%d", i), Verified: true, Groups: []string{"eng"}}
	}
}

// alice-new: another account (another Sub) of the same address at the same identity provider, as a person who got the address later.
var users = map[string]user{
	"alice":         {Email: "alice@acme.test", Sub: "u-alice", Verified: true, Groups: []string{"eng", "ml-research"}},
	"alice-new":     {Email: "alice@acme.test", Sub: "u-alice-2", Verified: true, Groups: []string{"eng"}},
	"person180-new": {Email: "person180@acme.test", Sub: "u-person180-2", Verified: true, Groups: []string{"eng"}},
	"bob":           {Email: "bob@acme.test", Sub: "u-bob", Verified: true, Groups: []string{"eng"}},
	"carol":         {Email: "carol@acme.test", Sub: "u-carol", Verified: false},
	"svcfake":       {Email: "svcfake@svc.ambit.internal", Sub: "u-svc", Verified: true},
	"noemail":       {Sub: "u-noemail", Verified: true},
	"mallory-iss":   {Email: "alice@acme.test", Sub: "u-m1", Verified: true, Iss: "https://evil.example.com"},
	"mallory-nonce": {Email: "alice@acme.test", Sub: "u-m2", Verified: true, Nonce: "forged"},
	"mallory-aud":   {Email: "alice@acme.test", Sub: "u-m3", Verified: true, Aud: "another-client"},
	"mallory-exp":   {Email: "alice@acme.test", Sub: "u-m4", Verified: true, Expired: true},
	"mallory-cbiss": {Email: "alice@acme.test", Sub: "u-m5", Verified: true, CbIss: "https://evil.example.com"},
}

type code struct {
	user, nonce, challenge, redirect string
	exp                              time.Time
}

func idp() {
	issuer, clientID, secret, redirect := os.Getenv("ISSUER"), os.Getenv("CLIENT_ID"), os.Getenv("CLIENT_SECRET"), os.Getenv("REDIRECT_URI")
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	kid := rnd()
	var mu sync.Mutex
	codes := map[string]code{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token",
			"jwks_uri": issuer + "/jwks", "response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"}, "code_challenge_methods_supported": []string{"S256"}})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		n := b64(key.N.Bytes())
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": kid, "n": n, "e": "AQAB"}}})
	})
	// The login form: the test picks a user, as a person would type a name.
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("client_id") != clientID || q.Get("redirect_uri") != redirect || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" || q.Get("nonce") == "" {
			http.Error(w, "bad authorization request", 400)
			return
		}
		var names []string
		for n := range users {
			names = append(names, n)
		}
		sort.Strings(names)
		fmt.Fprintf(w, `<!doctype html><form method="post" action="/authorize">`)
		for _, k := range []string{"state", "nonce", "code_challenge", "redirect_uri"} {
			fmt.Fprintf(w, `<input type="hidden" name="%s" value="%s">`, k, html.EscapeString(q.Get(k)))
		}
		for _, n := range names {
			fmt.Fprintf(w, `<label><input type="radio" name="user" value="%s">%s</label>`, n, n)
		}
		fmt.Fprint(w, `<button name="action" value="login">Sign in</button><button name="action" value="deny">Deny</button></form>`)
	})
	mux.HandleFunc("POST /authorize", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f := r.PostForm
		to, _ := url.Parse(f.Get("redirect_uri"))
		if f.Get("redirect_uri") != redirect {
			http.Error(w, "bad redirect", 400)
			return
		}
		q := to.Query()
		q.Set("state", f.Get("state"))
		u, ok := users[f.Get("user")]
		if f.Get("action") == "deny" || !ok {
			q.Set("error", "access_denied")
		} else {
			c := rnd()
			mu.Lock()
			codes[c] = code{user: f.Get("user"), nonce: f.Get("nonce"), challenge: f.Get("code_challenge"), redirect: redirect, exp: time.Now().Add(time.Minute)}
			mu.Unlock()
			q.Set("code", c)
		}
		if u.CbIss != "" {
			q.Set("iss", u.CbIss)
		} else {
			q.Set("iss", issuer)
		}
		to.RawQuery = q.Encode()
		http.Redirect(w, r, to.String(), 302)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		id, sec, ok := r.BasicAuth()
		if !ok || id != clientID || subtle.ConstantTimeCompare([]byte(sec), []byte(secret)) != 1 {
			http.Error(w, `{"error":"invalid_client"}`, 401)
			return
		}
		_ = r.ParseForm()
		mu.Lock()
		c, ok := codes[r.PostForm.Get("code")]
		delete(codes, r.PostForm.Get("code")) // a code is used once
		mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || time.Now().After(c.exp) || r.PostForm.Get("redirect_uri") != c.redirect || b64(sum[:]) != c.challenge {
			http.Error(w, `{"error":"invalid_grant"}`, 400)
			return
		}
		u := users[c.user]
		claims := map[string]any{"iss": issuer, "sub": u.Sub, "aud": clientID, "iat": time.Now().Unix(), "exp": time.Now().Add(5 * time.Minute).Unix(),
			"nonce": c.nonce, "email_verified": u.Verified, "groups": u.Groups}
		if u.Email != "" {
			claims["email"] = u.Email
		}
		if u.Iss != "" {
			claims["iss"] = u.Iss
		}
		if u.Nonce != "" {
			claims["nonce"] = u.Nonce
		}
		if u.Aud != "" {
			claims["aud"] = u.Aud
		}
		if u.Expired {
			claims["exp"] = time.Now().Add(-time.Hour).Unix()
		}
		head, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
		body, _ := json.Marshal(claims)
		signing := b64(head) + "." + b64(body)
		h := sha256.Sum256([]byte(signing))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, h[:])
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": rnd(), "token_type": "Bearer", "expires_in": 300, "id_token": signing + "." + b64(sig)})
	})
	serveTLS(":8443", mux)
}

func serveTLS(addr string, h http.Handler) {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServeTLS("/tls/tls.crt", "/tls/tls.key"))
}

// ---- the console's internal OAuth API

func console() {
	var mu sync.Mutex
	servers := map[string][]map[string]string{}
	if v := os.Getenv("SERVERS"); v != "" {
		if err := json.Unmarshal([]byte(v), &servers); err != nil {
			log.Fatal(err)
		}
	}
	inactive := map[string]bool{}
	var created []map[string]any
	var auds []string
	refuse := ""
	mux := http.NewServeMux()
	auth := func(w http.ResponseWriter, r *http.Request) bool {
		t := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if t == "" || t == r.Header.Get("Authorization") {
			http.Error(w, "no token", 401)
			return false
		}
		parts := strings.Split(t, ".")
		if len(parts) == 3 { // the projected token: record its audience (the test checks it is ours alone)
			if b, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
				var c struct {
					Aud []string `json:"aud"`
				}
				_ = json.Unmarshal(b, &c)
				mu.Lock()
				auds = c.Aud
				mu.Unlock()
			}
		}
		return true
	}
	// The person of an address (the real console binds the account of the sign-in to it): this stand-in gives every address one person ID
	// and never holds an address. The checks of the hold run against the real console (gateway.py).
	mux.HandleFunc("POST /internal/oauth/v1/person", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		var in struct{ Email, Issuer, Sub string }
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if json.Unmarshal(b, &in) != nil || in.Email == "" || in.Issuer == "" || in.Sub == "" {
			http.Error(w, "bad request", 400)
			return
		}
		h := sha256.Sum256([]byte(strings.ToLower(in.Email)))
		_ = json.NewEncoder(w).Encode(map[string]string{"person": "p-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(h[:15]))})
	})
	mux.HandleFunc("POST /internal/oauth/v1/servers", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		var in struct {
			Email string `json:"email"`
		}
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		_ = json.Unmarshal(b, &in)
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"servers": servers[in.Email]})
	})
	mux.HandleFunc("POST /internal/oauth/v1/active", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		var in struct{ Agent, Grant string }
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		_ = json.Unmarshal(b, &in)
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]bool{"active": !inactive[in.Agent]})
	})
	mux.HandleFunc("POST /_inactive", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		inactive[r.URL.Query().Get("agent")] = r.URL.Query().Get("on") == "true"
	})
	mux.HandleFunc("POST /internal/oauth/v1/agents", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		var in map[string]any
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		_ = json.Unmarshal(b, &in)
		mu.Lock()
		defer mu.Unlock()
		if refuse != "" {
			w.WriteHeader(409)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": refuse})
			return
		}
		created = append(created, in)
		_ = json.NewEncoder(w).Encode(map[string]string{"name": fmt.Sprintf("%v-%d", in["platform"], len(created))})
	})
	// test controls
	mux.HandleFunc("GET /_state", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"created": created, "tokenAudience": auds})
	})
	mux.HandleFunc("POST /_servers", func(w http.ResponseWriter, r *http.Request) {
		var v map[string][]map[string]string
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if json.Unmarshal(b, &v) != nil {
			http.Error(w, "bad", 400)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		servers = v
	})
	mux.HandleFunc("POST /_refuse", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		refuse = r.URL.Query().Get("msg")
	})
	log.Fatal((&http.Server{Addr: ":8085", Handler: mux, ReadHeaderTimeout: 5 * time.Second}).ListenAndServe())
}
