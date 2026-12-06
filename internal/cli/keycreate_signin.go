package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/craftsman-apps/ambit/internal/cli/out"
)

const (
	cliPollEvery    = 3 * time.Second
	cliSignInLimit  = 10 * time.Minute // the console ends an open request after the same time
	maxPollFailures = 3
)

// deviceSignIn signs in with the console's device flow: the console gives a code, the person types it on the console's
// own page (where they are signed in already) and confirms, and the CLI polls with a secret that only it knows. The
// secret and the grant travel in request bodies and headers, never in a URL, and nothing is stored on this machine.
type deviceSignIn struct {
	HTTP  func(url string) *http.Client
	Every time.Duration // between two polls
	Limit time.Duration // in total, at most (the console's own time is shorter or equal)
}

type startAnswer struct {
	UserCode     string `json:"userCode"`
	DeviceSecret string `json:"deviceSecret"`
	ExpiresIn    int    `json:"expiresIn"`
	Interval     int    `json:"interval"`
}

func (d deviceSignIn) Authorize(ctx context.Context, console string, want signInRequest, req *http.Request) error {
	hc := *consoleClient(d.HTTP, console)
	var st startAnswer
	code, msg, reason, err := postJSON(ctx, &hc, console+"/auth/cli/start",
		map[string]any{"name": want.Name, "scope": want.Scope, "days": want.Days, "machine": want.Machine}, &st)
	if err != nil {
		return &out.Error{What: "start the sign-in", Why: err.Error(), Next: "check --console-url " + console, Code: out.ExitFailed}
	}
	st.UserCode = plain(st.UserCode)
	if code != http.StatusOK || st.UserCode == "" || st.DeviceSecret == "" {
		next := "run ambit key create again"
		if code == http.StatusBadRequest {
			next = "check --scope, --name and --expires (the console may allow a shorter end date)"
		}
		if code == http.StatusConflict { // keys or the device sign-in are switched off: the console says which, in "reason"
			next = switchedOffNext(console, reason)
		}
		return &out.Error{What: "start the sign-in", Why: orStatus(msg, code), Next: next, Code: out.ExitFailed}
	}
	want.Hide(st.DeviceSecret)
	page := console + "/cli"
	want.Say("Open %s and enter the code %s", page, st.UserCode)
	want.Say("The page shows this request as %q. Confirm only if you started this command yourself, just now.", want.Machine)
	want.Say("If the console asks you to sign in first, sign in, then open %s again.", page)
	if want.OpenBrowser != nil {
		want.OpenBrowser(page) // the page address holds no code; a failure only means the person opens it themselves
	}
	want.Say("Waiting for your answer (up to %d minutes)...", int(min(time.Duration(st.ExpiresIn)*time.Second, d.Limit).Minutes()))

	every := d.Every
	deadline := time.Now().Add(min(time.Duration(st.ExpiresIn)*time.Second, d.Limit))
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
		if !time.Now().Before(deadline) {
			return errSignInExpired
		}
		var ans struct {
			Status string `json:"status"`
			Grant  string `json:"grant"`
			Email  string `json:"email"`
		}
		code, msg, reason, err := postJSON(ctx, &hc, console+"/auth/cli/poll", map[string]any{"deviceSecret": st.DeviceSecret}, &ans)
		switch {
		case err != nil || code >= 500:
			if failures++; failures >= maxPollFailures {
				return &out.Error{What: "wait for the sign-in", Why: orStatus(errText(err, msg), code), Next: "run ambit key create again", Code: out.ExitFailed}
			}
		case code == http.StatusOK && ans.Status == "approved" && ans.Grant != "":
			want.Hide(ans.Grant)
			if want.Who != nil {
				want.Who(plain(ans.Email))
			}
			req.Header.Set("Authorization", "Bearer "+ans.Grant)
			return nil
		case code == http.StatusOK:
			failures = 0
		case code == http.StatusTooManyRequests:
			every *= 2 // the console asked for fewer polls
		case code == http.StatusConflict: // an administrator switched keys or the device sign-in off while this command waited
			return &out.Error{What: "wait for the sign-in", Why: orStatus(msg, code), Next: switchedOffNext(console, reason), Code: out.ExitFailed}
		case code == http.StatusForbidden:
			return &out.Error{What: "sign in to the console", Why: "you denied the request in the console", Next: "run ambit key create again to try again", Code: out.ExitFailed}
		case code == http.StatusGone || code == http.StatusNotFound:
			return errSignInExpired
		default:
			return &out.Error{What: "wait for the sign-in", Why: orStatus(msg, code), Next: "run ambit key create again", Code: out.ExitFailed}
		}
	}
}

func errText(err error, msg string) string {
	if err != nil {
		return err.Error()
	}
	return msg
}

func orStatus(msg string, code int) string {
	if msg != "" {
		return msg
	}
	return fmt.Sprintf("the console answered %d %s", code, http.StatusText(code))
}

// switchedOffNext says what to do when the console refused with a 409 because keys or the device sign-in are switched off.
func switchedOffNext(console, reason string) string {
	if reason == "keys-off" { // the console makes no key at all: the console page cannot help
		return "ask an administrator of the console to switch API keys on (apiKeys.enabled); no key can be made until then"
	}
	return "create the key in the console (" + console + "/keys), then run ambit key set --url <llm address>"
}

// postJSON sends body as JSON and decodes the answer into v. msg is the console's error text of a failure, and reason its short
// code for the cause (as "keys-off") when it names one.
func postJSON(ctx context.Context, hc *http.Client, url string, body, v any) (status int, msg, reason string, err error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return 0, "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return 0, "", "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, keyAnswerLimit))
	if resp.StatusCode == http.StatusOK {
		return resp.StatusCode, "", "", json.Unmarshal(raw, v)
	}
	var e struct {
		Error  string `json:"error"`
		Reason string `json:"reason"`
	}
	json.Unmarshal(raw, &e)
	return resp.StatusCode, plain(e.Error), plain(e.Reason), nil
}

// plain removes the characters that a terminal reads as commands or that change how text is laid out: control
// characters (an escape sequence), format characters (bidirectional marks, zero-width characters) and line and
// paragraph separators. Every string that the console sends and the command prints goes through it.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return -1
		}
		return r
	}, s)
}

// consoleClient is the client for the console's sign-in and key requests: it never follows a redirect, and with a plain
// http address it connects only to a loopback address (see loopbackOnly).
func consoleClient(httpFor func(string) *http.Client, console string) *http.Client {
	hc := *httpFor(console)
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if u, err := url.Parse(console); err == nil && u.Scheme == "http" {
		return loopbackOnly(&hc)
	}
	return &hc
}

// loopbackOnly returns a client that connects only to a loopback address, never through a proxy. A plain http console is
// allowed only on this computer (isLocalConsole checks the name); this checks the address that the connection really
// goes to, so a name that resolves elsewhere cannot make the key leave the computer. The check runs before the connection
// is made (and again on the open connection, for a transport that has its own dialer), before anything is sent.
func loopbackOnly(c *http.Client) *http.Client {
	tr, ok := c.Transport.(*http.Transport)
	own := ok && tr.DialContext != nil // a transport with its own dialer (the local install's) keeps it
	if c.Transport == nil || !ok {
		tr, _ = http.DefaultTransport.(*http.Transport)
	}
	tr = tr.Clone()
	tr.Proxy = nil
	dial := tr.DialContext
	if !own {
		// Control runs for each address before the connection is made: an address that is not loopback is never connected to.
		dial = (&net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
			if host, _, err := net.SplitHostPort(address); err != nil || !net.ParseIP(host).IsLoopback() {
				return fmt.Errorf("%s is not a loopback address: a plain http console is allowed only on this computer", address)
			}
			return nil
		}}).DialContext
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		if ta, ok := conn.RemoteAddr().(*net.TCPAddr); !ok || !ta.IP.IsLoopback() {
			conn.Close()
			return nil, fmt.Errorf("%s is not a loopback address: a plain http console is allowed only on this computer", addr)
		}
		return conn, nil
	}
	out := *c
	out.Transport = tr
	return &out
}

// openBrowser opens the page in the person's browser. It is best effort.
func openBrowser(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	}
	if _, err := exec.LookPath("xdg-open"); err != nil {
		return errors.New("no browser opener")
	}
	return exec.Command("xdg-open", url).Start()
}
