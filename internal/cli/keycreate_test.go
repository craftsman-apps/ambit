package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/craftsman-apps/ambit/internal/cli/connect"
)

// fakeSignIn is the console sign-in: it puts a grant on the request, or fails.
type fakeSignIn struct {
	err error
}

func (f fakeSignIn) Authorize(_ context.Context, _ string, _ signInRequest, req *http.Request) error {
	if f.err != nil {
		return f.err
	}
	req.Header.Set("X-Test-Grant", "grant-1")
	return nil
}

// keyConsole answers POST /api/keys like the console does, and records what it was sent.
type keyConsole struct {
	*httptest.Server
	mu      sync.Mutex
	urls    []string
	grants  []string
	auths   []string // the Authorization header of each request
	bodies  []map[string]any
	status  int    // 0: 201 with a key
	message string // the error text of a failure
	reason  string // the short reason of a failure, when the console names one
	llm     string // the llm address in the answer
	mcp     string
	key     string // the key in the answer
	id      string
}

func newKeyConsole(t *testing.T, llm string) *keyConsole {
	c := &keyConsole{llm: llm, mcp: llm + "/mcp", key: testAmbitKey, id: "key-0123abcd"}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.urls = append(c.urls, r.Method+" "+r.URL.String())
		c.grants = append(c.grants, r.Header.Get("X-Test-Grant"))
		c.auths = append(c.auths, r.Header.Get("Authorization"))
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		c.bodies = append(c.bodies, in)
		w.Header().Set("Content-Type", "application/json")
		if c.status != 0 {
			w.WriteHeader(c.status)
			json.NewEncoder(w).Encode(map[string]string{"error": c.message, "reason": c.reason})
			return
		}
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"key": c.key,
			"view": map[string]any{"id": c.id, "name": in["name"], "prefix": "ambit_0123", "scope": in["scope"],
				"expires": "2027-03-04T10:00:00Z", "until": "2027-01-03T10:00:00Z"},
			"urls": map[string]string{"llm": c.llm, "mcp": c.mcp}})
	}))
	t.Cleanup(c.Close)
	return c
}

func (c *keyConsole) requests() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.urls) }

func keyRig(t *testing.T) (*connectRig, *keyConsole, string) {
	g := newGateway(t)
	r := newRig(t)
	r.signIn = fakeSignIn{}
	return r, newKeyConsole(t, g.URL), g.URL
}

// outputOf is everything the command printed, on both streams.
func outputOf(r *connectRig) string { return r.stdout.String() + r.stderr.String() }

func TestKeyCreateStoresTheKeyAndPrintsNothingSecret(t *testing.T) {
	r, c, llm := keyRig(t)
	if code := r.run("key", "create", "--console-url", c.URL+"/", "--name", "laptop"); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	if r.kc[llm] != testAmbitKey {
		t.Fatalf("keychain: %v", r.kc)
	}
	st, err := connect.LoadState(r.statePath)
	if err != nil {
		t.Fatal(err)
	}
	if kr := st.Keys[llm]; kr.Store != connect.StoreKeychain || kr.ConsoleURL != c.URL || !kr.Set {
		t.Fatalf("state: %+v", st.Keys)
	}
	r.noKey(outputOf(r))
	for _, want := range []string{"key-0123abcd", "laptop", "stored in", "2027-03-04"} {
		if !strings.Contains(outputOf(r), want) {
			t.Fatalf("the output does not say %q:\n%s", want, outputOf(r))
		}
	}
	// The request: the console's own defaults (LLM and MCP, 90 days), the grant, and nothing in the address.
	if c.urls[0] != "POST /api/keys" || c.grants[0] != "grant-1" {
		t.Fatalf("request: %v grants %v", c.urls, c.grants)
	}
	if b := c.bodies[0]; b["name"] != "laptop" || b["scope"] != "both" || b["days"] != float64(90) {
		t.Fatalf("body: %v", b)
	}
	// The key works with the commands that read it.
	if code := r.run("key", "print", "--url", llm); code != 0 || r.stdout.String() != testAmbitKey+"\n" {
		t.Fatalf("key print: code %d %q", code, r.stdout.String())
	}
	if code := r.run("connect", "claude-code", "--url", llm, "--model", "m", "--yes"); code != 0 || !strings.Contains(r.stdout.String(), "key: reused") {
		t.Fatalf("connect: code %d\n%s", code, outputOf(r))
	}
}

func TestKeyCreateShowPrintsTheKeyOnceOnStandardOutput(t *testing.T) {
	r, c, llm := keyRig(t)
	if code := r.run("key", "create", "--console-url", c.URL, "--show"); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	if r.stdout.String() != testAmbitKey+"\n" || strings.Contains(r.stderr.String(), testAmbitKey) {
		t.Fatalf("standard output must carry the key alone.\nstdout:\n%s\nstderr:\n%s", r.stdout.String(), r.stderr.String())
	}
	if r.kc[llm] != testAmbitKey {
		t.Fatalf("--show must also store the key: %v", r.kc)
	}
}

func TestKeyCreateJSON(t *testing.T) {
	r, c, llm := keyRig(t)
	if code := r.run("key", "create", "--console-url", c.URL, "--name", "ci", "--output", "json"); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	r.noKey(outputOf(r))
	var doc map[string]any
	if err := json.Unmarshal(r.stdout.Bytes(), &doc); err != nil {
		t.Fatalf("standard output is not one JSON document: %v\n%s", err, r.stdout.String())
	}
	if doc["id"] != "key-0123abcd" || doc["name"] != "ci" || doc["scope"] != "both" || doc["url"] != llm || doc["store"] != "keychain" {
		t.Fatalf("json: %v", doc)
	}
	if _, has := doc["key"]; has {
		t.Fatal("the JSON holds a key without --show")
	}
	r.kc = memStore{}
	if code := r.run("key", "create", "--console-url", c.URL, "--output", "json", "--show"); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	if err := json.Unmarshal(r.stdout.Bytes(), &doc); err != nil || doc["key"] != testAmbitKey {
		t.Fatalf("--show: %v\n%s", err, r.stdout.String())
	}
	if strings.Contains(r.stderr.String(), testAmbitKey) {
		t.Fatalf("stderr shows the key:\n%s", r.stderr.String())
	}
}

func TestKeyCreateScopeAndEndDate(t *testing.T) {
	for name, tc := range map[string]struct {
		args  []string
		scope string
		days  float64
	}{
		"llm":                {[]string{"--scope", "llm"}, "llm", 90},
		"mcp":                {[]string{"--scope", "mcp"}, "mcp", 90},
		"comma separated":    {[]string{"--scope", "llm,mcp"}, "both", 90},
		"repeated":           {[]string{"--scope", "mcp", "--scope", "llm"}, "both", 90},
		"both":               {[]string{"--scope", "both"}, "both", 90},
		"30 days":            {[]string{"--expires", "30d"}, "both", 30},
		"365 days, no unit":  {[]string{"--expires", "365"}, "both", 365},
		"90 days, with unit": {[]string{"--expires", "90d"}, "both", 90},
	} {
		t.Run(name, func(t *testing.T) {
			r, c, _ := keyRig(t)
			if code := r.run(append([]string{"key", "create", "--console-url", c.URL}, tc.args...)...); code != 0 {
				t.Fatalf("code %d\n%s", code, outputOf(r))
			}
			if b := c.bodies[0]; b["scope"] != tc.scope || b["days"] != tc.days {
				t.Fatalf("body: %v", b)
			}
		})
	}
}

func TestKeyCreateScopeOfMCPOnlyKeyIsStoredForTheMCPAddress(t *testing.T) {
	r, c, llm := keyRig(t)
	if code := r.run("key", "create", "--console-url", c.URL, "--scope", "mcp"); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	if r.kc[llm+"/mcp"] != testAmbitKey || len(r.kc) != 1 {
		t.Fatalf("keychain: %v", r.kc)
	}
}

func TestKeyCreateRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"no console":       {[]string{"key", "create"}, "--console-url"},
		"bad console":      {[]string{"key", "create", "--console-url", "console.example.com"}, "must start with http"},
		"console query":    {[]string{"key", "create", "--console-url", "https://console.example.com/?a=b"}, "query"},
		"unknown scope":    {[]string{"key", "create", "--console-url", "https://c.example.com", "--scope", "admin"}, "llm, mcp or both"},
		"unknown end date": {[]string{"key", "create", "--console-url", "https://c.example.com", "--expires", "45d"}, "30d, 90d or 365d"},
		"end date text":    {[]string{"key", "create", "--console-url", "https://c.example.com", "--expires", "soon"}, "30d, 90d or 365d"},
		"bad key store":    {[]string{"key", "create", "--console-url", "https://c.example.com", "--key-store", "vault"}, "must be keychain or file"},
		"empty name":       {[]string{"key", "create", "--console-url", "https://c.example.com", "--name", "  "}, "--name"},
		"long name":        {[]string{"key", "create", "--console-url", "https://c.example.com", "--name", strings.Repeat("a", 101)}, "100"},
		"positional":       {[]string{"key", "create", "https://c.example.com"}, ""},
		"plain http":       {[]string{"key", "create", "--console-url", "http://console.example.com"}, "https://"},
		"empty name flag":  {[]string{"key", "create", "--console-url", "https://c.example.com", "--name", ""}, "--name"},
		"key as the name":  {[]string{"key", "create", "--console-url", "https://c.example.com", "--name", testAmbitKey}, "looks like a key"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.signIn = fakeSignIn{}
			code := r.run(tc.args...)
			if code != 2 || !strings.Contains(outputOf(r), tc.want) {
				t.Fatalf("code %d\n%s", code, outputOf(r))
			}
			if len(r.kc)+len(r.file) != 0 || r.exists(r.statePath) {
				t.Fatalf("something was stored: %v %v", r.kc, r.file)
			}
		})
	}
}

func TestKeyCreateConsoleRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		status  int
		message string
		want    []string
	}{
		"name clash":      {http.StatusConflict, "a key with this name exists", []string{"a key with this name exists", "--name"}},
		"signed in again": {http.StatusUnauthorized, "Sign in again to create keys", []string{"sign-in", "ambit key create"}},
		"not allowed":     {http.StatusForbidden, "this person is offboarded", []string{"this person is offboarded"}},
		"bad date":        {http.StatusBadRequest, "invalid key request", []string{"invalid key request", "--expires 30d"}},
		"too many keys":   {http.StatusTooManyRequests, "a person may have at most 20 keys", []string{"at most 20 keys", "console"}},
		"keys are off":    {http.StatusConflict, "keys are switched off", []string{"keys are switched off"}},
		"server error":    {http.StatusInternalServerError, "internal error", []string{"500"}},
	} {
		t.Run(name, func(t *testing.T) {
			r, c, _ := keyRig(t)
			c.status, c.message = tc.status, tc.message
			code := r.run("key", "create", "--console-url", c.URL, "--show")
			if code != 1 {
				t.Fatalf("code %d\n%s", code, outputOf(r))
			}
			for _, want := range tc.want {
				if !strings.Contains(outputOf(r), want) {
					t.Fatalf("the output does not say %q:\n%s", want, outputOf(r))
				}
			}
			r.noKey(outputOf(r))
			if len(r.kc)+len(r.file) != 0 || r.exists(r.statePath) {
				t.Fatalf("something was stored: %v %v", r.kc, r.file)
			}
		})
	}
}

func TestKeyCreateSignInFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		signIn consoleSignIn
		want   string
	}{
		"expired":      {fakeSignIn{err: errSignInExpired}, "sign-in expired"},
		"other error":  {fakeSignIn{err: errors.New("the console is down")}, "the console is down"},
		"not possible": {nil, "cannot sign in"},
	} {
		t.Run(name, func(t *testing.T) {
			r, c, _ := keyRig(t)
			r.signIn = tc.signIn
			code := r.run("key", "create", "--console-url", c.URL)
			if code != 1 || !strings.Contains(outputOf(r), tc.want) {
				t.Fatalf("code %d\n%s", code, outputOf(r))
			}
			if c.requests() != 0 || len(r.kc)+len(r.file) != 0 {
				t.Fatalf("a key was asked for or stored: %d requests, %v %v", c.requests(), r.kc, r.file)
			}
		})
	}
}

func TestKeyCreateFileStore(t *testing.T) {
	r, c, llm := keyRig(t)
	if code := r.run("key", "create", "--console-url", c.URL, "--key-store", "file"); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	if r.file[llm] != testAmbitKey || len(r.kc) != 0 {
		t.Fatalf("file %v, keychain %v", r.file, r.kc)
	}
	if st, _ := connect.LoadState(r.statePath); st.Keys[llm].Store != connect.StoreFile {
		t.Fatalf("state: %+v", st.Keys)
	}
	r.noKey(outputOf(r))
	if code := r.run("key", "print", "--url", llm); code != 0 || r.stdout.String() != testAmbitKey+"\n" {
		t.Fatalf("key print: code %d %q", code, r.stdout.String())
	}
}

// failingSet is a keychain whose Set fails with the given error.
type failingSet struct {
	memStore
	err error
}

func (f failingSet) Set(string, string) error { return f.err }

func TestKeyCreateUsesTheFileWhereThereIsNoSecretService(t *testing.T) {
	r, c, llm := keyRig(t)
	r.keychain = failingSet{memStore{}, errors.New(`The name org.freedesktop.secrets was not provided by any .service files`)}
	if code := r.run("key", "create", "--console-url", c.URL); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	if r.file[llm] != testAmbitKey {
		t.Fatalf("file %v\n%s", r.file, outputOf(r))
	}
	r.noKey(outputOf(r))
}

func TestKeyCreateKeychainRefusesWithoutShowLosesNoKeySilently(t *testing.T) {
	r, c, llm := keyRig(t)
	r.keychain = failingSet{memStore{}, errors.New("User canceled the operation")}
	code := r.run("key", "create", "--console-url", c.URL, "--name", "laptop")
	out := outputOf(r)
	if code != 1 {
		t.Fatalf("code %d\n%s", code, out)
	}
	r.noKey(out)
	for _, want := range []string{"key-0123abcd", "not stored", "revoke", c.URL + "/keys", "--key-store file"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the output does not say %q:\n%s", want, out)
		}
	}
	if len(r.file) != 0 || r.exists(r.statePath) {
		t.Fatalf("something was stored: %v %v", r.file, llm)
	}
}

func TestKeyCreateKeychainRefusesWithShowPrintsTheKeySoItIsNotLost(t *testing.T) {
	r, c, _ := keyRig(t)
	r.keychain = failingSet{memStore{}, errors.New("User canceled the operation")}
	code := r.run("key", "create", "--console-url", c.URL, "--show")
	if code != 1 || r.stdout.String() != testAmbitKey+"\n" || strings.Contains(r.stderr.String(), testAmbitKey) {
		t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s", code, r.stdout.String(), r.stderr.String())
	}
	if !strings.Contains(r.stderr.String(), "key-0123abcd") {
		t.Fatalf("the error does not name the key ID:\n%s", r.stderr.String())
	}
}

func TestKeyCreateReplacesTheStoredKeyOfTheAddress(t *testing.T) {
	r, c, llm := keyRig(t)
	r.file[llm] = otherAmbitKey
	r.state(llm, connect.StoreFile)
	if code := r.run("key", "create", "--console-url", c.URL); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	if r.kc[llm] != testAmbitKey || len(r.file) != 0 {
		t.Fatalf("file %v, keychain %v", r.file, r.kc)
	}
}

func TestKeyCreateWritesTheNewKeyIntoTheKeyFilesOfTools(t *testing.T) {
	r, c, llm := keyRig(t)
	r.opencode = "opencode v2.2.5"
	r.write(".config/opencode/opencode.json", seedOpenCode)
	r.env["AMBIT_API_KEY"] = otherAmbitKey
	if code := r.run("connect", "opencode", "--url", llm, "--model", "m", "--yes"); code != 0 {
		t.Fatalf("connect: code %d\n%s", code, outputOf(r))
	}
	if code := r.run("key", "create", "--console-url", c.URL); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	if got := r.readFile(r.openCodeKeyPath()); !strings.Contains(got, testAmbitKey) || strings.Contains(got, otherAmbitKey) {
		t.Fatalf("the opencode key file: %q", got)
	}
	r.noKey(outputOf(r))
}

func TestKeyCreateNeverFollowsARedirect(t *testing.T) {
	r, _, _ := keyRig(t)
	var hit bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer elsewhere.Close()
	console := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, elsewhere.URL+"/api/keys", http.StatusTemporaryRedirect)
	}))
	defer console.Close()
	code := r.run("key", "create", "--console-url", console.URL)
	if code != 1 || hit || len(r.kc) != 0 {
		t.Fatalf("code %d, the grant was sent on: %v\n%s", code, hit, outputOf(r))
	}
}

func TestKeyCreateRejectsAnAnswerWithoutAKey(t *testing.T) {
	for name, key := range map[string]string{"empty": "", "not an Ambit key": "sk-or-v1-0123456789abcdef0123"} {
		t.Run(name, func(t *testing.T) {
			r, c, _ := keyRig(t)
			c.key = key
			code := r.run("key", "create", "--console-url", c.URL, "--show")
			if code != 1 || len(r.kc)+len(r.file) != 0 || strings.Contains(outputOf(r), "0123456789abcdef0123") {
				t.Fatalf("code %d\n%s", code, outputOf(r))
			}
		})
	}
}

func TestKeyCreateNeedsAnAddressWhenTheConsoleReportsNone(t *testing.T) {
	r, c, _ := keyRig(t)
	c.llm, c.mcp = "", ""
	code := r.run("key", "create", "--console-url", c.URL)
	out := outputOf(r)
	if code != 1 || !strings.Contains(out, "--url") || !strings.Contains(out, "key-0123abcd") {
		t.Fatalf("code %d\n%s", code, out)
	}
	r.noKey(out)
	if code := r.run("key", "create", "--console-url", c.URL, "--url", "https://llm.example.com/v1"); code != 0 || r.kc["https://llm.example.com"] != testAmbitKey {
		t.Fatalf("code %d, keychain %v\n%s", code, r.kc, outputOf(r))
	}
}

func TestKeyCreateVerboseShowsNoKey(t *testing.T) {
	r, c, _ := keyRig(t)
	if code := r.run("key", "create", "--console-url", c.URL, "--verbose"); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	r.noKey(outputOf(r))
}

func TestKeyCreateDefaultNameNamesTheMachine(t *testing.T) {
	r, c, _ := keyRig(t)
	if code := r.run("key", "create", "--console-url", c.URL); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	if name, _ := c.bodies[0]["name"].(string); !strings.HasPrefix(name, "ambit CLI") || len(name) > 100 {
		t.Fatalf("name: %q", name)
	}
}

func TestKeyCreateAllowsPlainHTTPOnlyForThisComputer(t *testing.T) {
	for host, want := range map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true, "console.localtest.me": true, "x.localhost": true,
		"console.example.com": false, "10.0.0.5": false, "evil-localtest.me": false, "localtest.me.evil.com": false} {
		if got := isLocalConsole(host); got != want {
			t.Errorf("%s: %v", host, got)
		}
	}
}

func TestKeyCreateJSONIsOneDocumentWhenAKeyFileCannotBeWritten(t *testing.T) {
	if os.Getuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("a read-only folder stops only other users")
	}
	r, c, llm := keyRig(t)
	r.opencode = "opencode v2.2.5"
	r.write(".config/opencode/opencode.json", seedOpenCode)
	r.env["AMBIT_API_KEY"] = otherAmbitKey
	if code := r.run("connect", "opencode", "--url", llm, "--model", "m", "--yes"); code != 0 {
		t.Fatalf("connect: code %d\n%s", code, outputOf(r))
	}
	dir := filepath.Dir(r.openCodeKeyPath())
	os.Chmod(dir, 0o500)
	defer os.Chmod(dir, 0o700)
	code := r.run("key", "create", "--console-url", c.URL, "--output", "json", "--show")
	var doc map[string]any
	if code != 1 || json.Unmarshal(r.stdout.Bytes(), &doc) != nil || doc["error"] == nil || doc["key"] != nil || strings.Contains(r.stdout.String(), testAmbitKey) {
		t.Fatalf("code %d, stdout must be one JSON error document:\n%s", code, r.stdout.String())
	}
}
