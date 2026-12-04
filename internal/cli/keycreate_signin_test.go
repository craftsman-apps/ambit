package cli

import (
	"encoding/json"
	"errors"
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
