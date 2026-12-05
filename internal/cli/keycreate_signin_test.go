package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testUserCode = "BCDF-2345"
	testSecret   = "device-secret-0123456789-abcdefghijklmnopqrstuvwxyz"
	testGrant    = "ambitgrant_0123456789abcdefghijklmnopqrstuvwxyz"
)

type pollStep struct {
	status int
	body   string
}

// deviceConsole is a console with the device sign-in: /auth/cli/start, /auth/cli/poll answering the script in order
// (the last step repeats), and the key API of keyConsole.
type deviceConsole struct {
	*httptest.Server
	keys *keyConsole
	mu   sync.Mutex

	startStatus int // 0: 200
	startBody   string
	script      []pollStep
	paths       []string // method and URL of every request, query included
	startBodies []map[string]any
	pollBodies  []map[string]any
}

func approved() pollStep {
	return pollStep{200, `{"status":"approved","grant":"` + testGrant + `","email":"mallory@acme.com","expiresIn":300}`}
}
func pending() pollStep { return pollStep{200, `{"status":"pending"}`} }

func newDeviceConsole(t *testing.T, llm string, script ...pollStep) *deviceConsole {
	d := &deviceConsole{keys: newKeyConsole(t, llm), script: script}
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.paths = append(d.paths, r.Method+" "+r.URL.String())
		var in map[string]any
		switch r.URL.Path {
		case "/auth/cli/start":
			json.NewDecoder(r.Body).Decode(&in)
			d.startBodies = append(d.startBodies, in)
			status, body := d.startStatus, d.startBody
			d.mu.Unlock()
			if status == 0 {
				status, body = 200, `{"userCode":"`+testUserCode+`","deviceSecret":"`+testSecret+`","expiresIn":600,"interval":3}`
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			w.Write([]byte(body))
			return
		case "/auth/cli/poll":
			json.NewDecoder(r.Body).Decode(&in)
			d.pollBodies = append(d.pollBodies, in)
			step := d.script[min(len(d.pollBodies)-1, len(d.script)-1)]
			d.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(step.status)
			w.Write([]byte(step.body))
			return
		}
		d.mu.Unlock()
		d.keys.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(d.Close)
	return d
}

func deviceRig(t *testing.T, script ...pollStep) (*connectRig, *deviceConsole, string) {
	g := newGateway(t)
	d := newDeviceConsole(t, g.URL, script...)
	r := newRig(t)
	r.signIn = deviceSignIn{HTTP: func(string) *http.Client { return http.DefaultClient }, Every: 5 * time.Millisecond, Limit: 2 * time.Second}
	return r, d, g.URL
}

func TestDeviceSignInShowsTheCodeAndCreatesTheKeyWithTheGrant(t *testing.T) {
	r, d, llm := deviceRig(t, pending(), pending(), approved())
	if code := r.run("key", "create", "--console-url", d.URL, "--name", "laptop", "--scope", "llm", "--expires", "30d", "--show"); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	if r.stdout.String() != testAmbitKey+"\n" || r.kc[llm] != testAmbitKey {
		t.Fatalf("stdout %q, keychain %v", r.stdout.String(), r.kc)
	}
	for _, want := range []string{"Open " + d.URL + "/cli and enter the code " + testUserCode, "cli ", "Confirm only if you started this command yourself"} {
		if !strings.Contains(r.stderr.String(), want) {
			t.Fatalf("the output does not say %q:\n%s", want, r.stderr.String())
		}
	}
	// The console is told what to show: the key, and the machine.
	if b := d.startBodies[0]; b["name"] != "laptop" || b["scope"] != "llm" || b["days"] != float64(30) || !strings.HasPrefix(b["machine"].(string), "cli ") {
		t.Fatalf("start body: %v", b)
	}
	// The secret is in the poll bodies, and nowhere else: not in an address, not in a header.
	if len(d.pollBodies) != 3 || d.pollBodies[0]["deviceSecret"] != testSecret {
		t.Fatalf("polls: %v", d.pollBodies)
	}
	for _, p := range d.paths {
		for _, secret := range []string{testSecret, testGrant, testUserCode, "BCDF2345", testAmbitKey, "?"} {
			if strings.Contains(p, secret) {
				t.Fatalf("an address holds %q: %s", secret, p)
			}
		}
	}
	// The key request carries the grant, and only that.
	if got := d.keys.auths[len(d.keys.auths)-1]; got != "Bearer "+testGrant {
		t.Fatalf("authorization: %q", got)
	}
	// Neither the secret nor the grant is printed.
	for _, secret := range []string{testSecret, testGrant} {
		if strings.Contains(outputOf(r), secret) {
			t.Fatalf("the output shows %q:\n%s", secret, outputOf(r))
		}
	}
	// Nothing is stored but the key.
	if len(r.file) != 0 || len(r.kc) != 1 {
		t.Fatalf("file %v, keychain %v", r.file, r.kc)
	}
}

func TestDeviceSignInDenied(t *testing.T) {
	r, d, _ := deviceRig(t, pending(), pollStep{403, `{"error":"Sign-in denied."}`})
	code := r.run("key", "create", "--console-url", d.URL)
	if code != 1 || !strings.Contains(outputOf(r), "denied") || d.keys.requests() != 0 || len(r.kc) != 0 {
		t.Fatalf("code %d, key requests %d\n%s", code, d.keys.requests(), outputOf(r))
	}
}

func TestDeviceSignInExpired(t *testing.T) {
	for name, step := range map[string]pollStep{"gone": {410, `{"error":"Sign-in expired, run the command again."}`}, "not found": {404, `{}`}} {
		t.Run(name, func(t *testing.T) {
			r, d, _ := deviceRig(t, pending(), step)
			code := r.run("key", "create", "--console-url", d.URL)
			if code != 1 || !strings.Contains(outputOf(r), "sign-in expired") || !strings.Contains(outputOf(r), "run ambit key create again") || d.keys.requests() != 0 {
				t.Fatalf("code %d\n%s", code, outputOf(r))
			}
		})
	}
}

func TestDeviceSignInStopsAfterTheTimeLimit(t *testing.T) {
	r, d, _ := deviceRig(t, pending())
	r.signIn = deviceSignIn{HTTP: func(string) *http.Client { return http.DefaultClient }, Every: 5 * time.Millisecond, Limit: 60 * time.Millisecond}
	code := r.run("key", "create", "--console-url", d.URL)
	if code != 1 || !strings.Contains(outputOf(r), "sign-in expired") || d.keys.requests() != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
}

func TestDeviceSignInStartRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"end date too long": {400, `{"error":"invalid key request: this console allows keys of at most 30 days"}`, "at most 30 days"},
		"keys off":          {409, `{"error":"keys are switched off"}`, "keys are switched off"},
		"too many starts":   {429, `{"error":"at most 10 keys per hour"}`, "at most 10 keys per hour"},
		"no answer body":    {502, ``, "502"},
	} {
		t.Run(name, func(t *testing.T) {
			r, d, _ := deviceRig(t, approved())
			d.startStatus, d.startBody = tc.status, tc.body
			code := r.run("key", "create", "--console-url", d.URL)
			if code != 1 || !strings.Contains(outputOf(r), tc.want) || len(d.pollBodies) != 0 || len(r.kc) != 0 {
				t.Fatalf("code %d\n%s", code, outputOf(r))
			}
		})
	}
}

// The console names why a start is refused with 409: with the device sign-in off the console page helps; with keys off it cannot.
func TestDeviceSignInStartRefusalNextStepFollowsTheReason(t *testing.T) {
	for reason, tc := range map[string]struct{ body, want, notWant string }{
		"device-sign-in-off": {`{"error":"sign-in of commands is switched off","reason":"device-sign-in-off"}`, "create the key in the console (", "switch API keys on"},
		"keys-off":           {`{"error":"keys are switched off","reason":"keys-off"}`, "switch API keys on", "create the key in the console ("},
		"no reason":          {`{"error":"keys are switched off"}`, "create the key in the console (", "switch API keys on"},
	} {
		t.Run(reason, func(t *testing.T) {
			r, d, _ := deviceRig(t)
			d.startStatus, d.startBody = 409, tc.body
			code := r.run("key", "create", "--console-url", d.URL)
			out := outputOf(r)
			if code != 1 || !strings.Contains(out, tc.want) || strings.Contains(out, tc.notWant) {
				t.Fatalf("code %d\n%s", code, out)
			}
		})
	}
}

func TestDeviceSignInSlowDownThenFailuresThenSuccess(t *testing.T) {
	r, d, _ := deviceRig(t, pollStep{429, `{"error":"poll less often"}`}, pollStep{502, ``}, pending(), approved())
	if code := r.run("key", "create", "--console-url", d.URL); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
}

func TestDeviceSignInGivesUpAfterThreeBrokenAnswers(t *testing.T) {
	r, d, _ := deviceRig(t, pollStep{502, ``})
	code := r.run("key", "create", "--console-url", d.URL)
	if code != 1 || len(d.pollBodies) != 3 || d.keys.requests() != 0 {
		t.Fatalf("code %d, %d polls\n%s", code, len(d.pollBodies), outputOf(r))
	}
}

func TestDeviceSignInOpensThePageWithoutTheCode(t *testing.T) {
	r, d, _ := deviceRig(t, approved())
	var opened []string
	r.tty = true
	r.openBrowser = func(u string) error { opened = append(opened, u); return errors.New("no browser here") } // a failure is not an error
	if code := r.run("key", "create", "--console-url", d.URL); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	if len(opened) != 1 || opened[0] != d.URL+"/cli" {
		t.Fatalf("opened: %v", opened)
	}
	opened = nil
	r.kc = memStore{}
	if code := r.run("key", "create", "--console-url", d.URL, "--no-browser"); code != 0 || len(opened) != 0 {
		t.Fatalf("--no-browser: code %d, opened %v", code, opened)
	}
	r.tty = false
	if code := r.run("key", "create", "--console-url", d.URL); code != 0 || len(opened) != 0 {
		t.Fatalf("no terminal: code %d, opened %v", code, opened)
	}
}

func TestDeviceSignInNeverFollowsARedirect(t *testing.T) {
	r, _, _ := deviceRig(t, approved())
	var hit bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer elsewhere.Close()
	console := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, elsewhere.URL+req.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer console.Close()
	if code := r.run("key", "create", "--console-url", console.URL); code != 1 || hit {
		t.Fatalf("code %d, followed: %v\n%s", code, hit, outputOf(r))
	}
}

func TestDeviceSignInJSONAndVerboseShowNoSecret(t *testing.T) {
	r, d, _ := deviceRig(t, approved())
	if code := r.run("key", "create", "--console-url", d.URL, "--output", "json", "--verbose"); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	for _, secret := range []string{testSecret, testGrant, testAmbitKey} {
		if strings.Contains(outputOf(r), secret) {
			t.Fatalf("the output shows %q:\n%s", secret, outputOf(r))
		}
	}
}

// A console that answers the start and then redirects the poll must not get the device secret a second time.
func TestDeviceSignInNeverFollowsARedirectOfThePoll(t *testing.T) {
	r, _, _ := deviceRig(t, approved())
	var hit bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer elsewhere.Close()
	console := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/auth/cli/start" {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"userCode":"` + testUserCode + `","deviceSecret":"` + testSecret + `","expiresIn":600,"interval":3}`))
			return
		}
		http.Redirect(w, req, elsewhere.URL+req.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer console.Close()
	if code := r.run("key", "create", "--console-url", console.URL); code != 1 || hit {
		t.Fatalf("code %d, followed: %v\n%s", code, hit, outputOf(r))
	}
}

// Whoever types the code first decides, so the person is told whose key it is.
func TestDeviceSignInTellsWhoConfirmed(t *testing.T) {
	r, d, _ := deviceRig(t, approved())
	if code := r.run("key", "create", "--console-url", d.URL, "--name", "laptop", "--scope", "llm"); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	for _, want := range []string{"created for mallory@acme.com", "if mallory@acme.com is not your address", "ask an administrator to revoke key"} {
		if !strings.Contains(r.stderr.String(), want) {
			t.Fatalf("the output does not say %q:\n%s", want, r.stderr.String())
		}
	}
}

func TestDeviceSignInOwnerIsInTheJSONDocument(t *testing.T) {
	r, d, _ := deviceRig(t, approved())
	if code := r.run("key", "create", "--console-url", d.URL, "--name", "laptop", "--scope", "llm", "--output", "json"); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	var doc map[string]any
	if err := json.Unmarshal(r.stdout.Bytes(), &doc); err != nil || doc["owner"] != "mallory@acme.com" {
		t.Fatalf("%v: %s", err, r.stdout.String())
	}
}

func TestMachineNameFitsWhatTheConsoleAccepts(t *testing.T) {
	long := strings.Repeat("a", 80)
	for host, want := range map[string]string{
		"Alices-MacBook-Pro.local": "cli Alices-MacBook-Pro.local",
		"  work mac  ":             "cli work-mac",
		"büro\u200bpc":             "cli b-ro-pc",
		"":                         "cli unknown",
		long:                       "cli " + long[:60],
	} {
		if got := machineName(host); got != want {
			t.Errorf("%q: got %q, want %q", host, got, want)
		}
	}
}

func TestDefaultNameFromAnOddHostName(t *testing.T) {
	for host, want := range map[string]string{"Büro PC": "B-ro-PC", "mac\n": "mac", "": "unknown", strings.Repeat("é", 80): strings.Repeat("-", 60)} {
		if got := "ambit CLI on " + hostPart(host); got != "ambit CLI on "+want {
			t.Errorf("%q: %q", host, got)
		}
	}
}

// What the console sends and the command prints holds no control, format or separator character: an escape sequence in
// the code, an error text, the e-mail address, the key ID or the name must not reach the terminal as a command.
func TestDeviceSignInPrintsNoControlCharactersFromTheConsole(t *testing.T) {
	const esc = "\x1b[2J\x1b]0;owned\a"
	r, d, _ := deviceRig(t, pollStep{200, `{"status":"approved","grant":"` + testGrant + `","email":"mallory\u001b[31m@acme.com","expiresIn":300}`})
	d.startStatus = 200
	d.startBody = `{"userCode":"BCDF\u001b[2J-2345\u202e","deviceSecret":"` + testSecret + `","expiresIn":600,"interval":3}`
	d.keys.id = "key-01" + esc + "23"
	if code := r.run("key", "create", "--console-url", d.URL, "--name", "laptop"); code != 0 {
		t.Fatalf("code %d\n%s", code, outputOf(r))
	}
	out := outputOf(r)
	for _, bad := range []string{"\x1b", "\a", "\u202e"} {
		if strings.Contains(out, bad) {
			t.Fatalf("the output holds %q:\n%q", bad, out)
		}
	}
	for _, want := range []string{"enter the code BCDF[2J-2345", "mallory[31m@acme.com", "key-01[2J]0;owned23"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output does not say %q:\n%s", want, out)
		}
	}
}

func TestDeviceSignInPrintsNoControlCharactersFromAnErrorText(t *testing.T) {
	r, d, _ := deviceRig(t)
	d.startStatus, d.startBody = 409, `{"error":"keys are off\u001b[2J\u0007 now"}`
	code := r.run("key", "create", "--console-url", d.URL)
	out := outputOf(r)
	if code != 1 || strings.Contains(out, "\x1b") || strings.Contains(out, "\a") || !strings.Contains(out, "keys are off[2J now") {
		t.Fatalf("code %d\n%q", code, out)
	}
	if !strings.Contains(out, "create the key in the console ("+d.URL+"/keys)") {
		t.Fatalf("a switched-off console must send the person to the console page:\n%s", out)
	}
}

// The reason phrase of the status line is console text too: a terminal command in it is not printed.
func TestKeyCreatePrintsNoControlCharactersFromTheStatusLine(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(5 * time.Second))
				http.ReadRequest(bufio.NewReader(c))
				io.WriteString(c, "HTTP/1.1 502 Bad\x1b[2JGateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			}()
		}
	}()
	r := newRig(t)
	r.signIn = deviceSignIn{HTTP: func(string) *http.Client { return http.DefaultClient }, Every: 5 * time.Millisecond, Limit: 2 * time.Second}
	code := r.run("key", "create", "--console-url", "http://"+l.Addr().String())
	if out := outputOf(r); code == 0 || strings.Contains(out, "\x1b") {
		t.Fatalf("code %d\n%q", code, out)
	}
}

func TestPlainKeepsTextAndDropsTerminalCommands(t *testing.T) {
	for in, want := range map[string]string{"": "", "ABCD-2345": "ABCD-2345", "名前 ✓": "名前 ✓", "a\x1b[0mb": "a[0mb", "a\nb\tc": "abc", "a\u200bb\u202ec\u2028d": "abcd"} {
		if got := plain(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A plain http console is allowed only on this computer. The name check (isLocalConsole) cannot see where a name goes, so
// the connection itself must be to a loopback address.
func TestConsoleClientRefusesAPlainHTTPConnectionThatIsNotLoopback(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) }))
	defer ok.Close()
	get := func(base string) error {
		resp, err := consoleClient(func(string) *http.Client { return http.DefaultClient }, base).Get(base)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	if err := get(ok.URL); err != nil {
		t.Fatalf("loopback: %v", err)
	}
	addrs, _ := net.InterfaceAddrs()
	var other string
	for _, a := range addrs {
		if ip, _, err := net.ParseCIDR(a.String()); err == nil && ip.To4() != nil && !ip.IsLoopback() {
			other = ip.String()
			break
		}
	}
	if other == "" {
		t.Skip("this computer has no address besides loopback")
	}
	l, err := net.Listen("tcp", other+":0")
	if err != nil {
		t.Skip("cannot listen on", other, err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a request reached a non-loopback address")
		w.Write([]byte("no"))
	}))
	srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	defer srv.Close()
	if err := get(srv.URL); err == nil || !strings.Contains(err.Error(), "not a loopback address") {
		t.Fatalf("a non-loopback address: %v", err)
	}
}

func TestKeyCreateCountsTheNameInCharacters(t *testing.T) {
	r, c, _ := keyRig(t)
	if code := r.run("key", "create", "--console-url", c.URL, "--name", strings.Repeat("名", 100)); code != 0 {
		t.Fatalf("100 characters of 3 bytes: code %d\n%s", code, outputOf(r))
	}
	r, c, _ = keyRig(t)
	if code := r.run("key", "create", "--console-url", c.URL, "--name", strings.Repeat("名", 101)); code == 0 || !strings.Contains(outputOf(r), "at most 100 characters") {
		t.Fatalf("101 characters: code %d\n%s", code, outputOf(r))
	}
}

// A switch that is turned off while the command waits (poll) or after the sign-in was approved (the key request) names
// its reason too: the next step is the one of the start refusal, not "run the command again" or "use another --name".
func TestDeviceSignInRefusalAfterTheStartFollowsTheReason(t *testing.T) {
	for name, tc := range map[string]struct{ reason, want, notWant string }{
		"device-sign-in-off": {"device-sign-in-off", "create the key in the console (", "another --name"},
		"keys-off":           {"keys-off", "switch API keys on", "another --name"},
	} {
		t.Run("poll "+name, func(t *testing.T) {
			r, d, _ := deviceRig(t, pollStep{409, `{"error":"sign-in of commands is switched off","reason":"` + tc.reason + `"}`})
			code := r.run("key", "create", "--console-url", d.URL)
			out := outputOf(r)
			if code != 1 || !strings.Contains(out, tc.want) || strings.Contains(out, "run ambit key create again") {
				t.Fatalf("code %d\n%s", code, out)
			}
		})
		t.Run("key request "+name, func(t *testing.T) {
			r, d, _ := deviceRig(t, approved())
			d.keys.status, d.keys.message, d.keys.reason = 409, "sign-in of commands is switched off", tc.reason
			code := r.run("key", "create", "--console-url", d.URL)
			out := outputOf(r)
			if code != 1 || !strings.Contains(out, tc.want) || strings.Contains(out, tc.notWant) {
				t.Fatalf("code %d\n%s", code, out)
			}
		})
	}
	t.Run("a name that is taken keeps its hint", func(t *testing.T) {
		r, d, _ := deviceRig(t, approved())
		d.keys.status, d.keys.message = 409, "a key named laptop already exists"
		if code := r.run("key", "create", "--console-url", d.URL); code != 1 || !strings.Contains(outputOf(r), "another --name") {
			t.Fatalf("code %d\n%s", code, outputOf(r))
		}
	})
}
