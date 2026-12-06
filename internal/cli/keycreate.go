package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/craftsman-apps/ambit/internal/cli/connect"
	"github.com/craftsman-apps/ambit/internal/cli/out"
)

// signInRequest is the key the person is asked to approve, and the ways to talk to them.
type signInRequest struct {
	Name, Scope, Machine string
	Days                 int
	Say                  func(format string, a ...any) // tells the person what to do next
	Hide                 func(secret string)           // registers a secret, so that no output shows it
	OpenBrowser          func(url string) error        // nil: do not open a browser
	Who                  func(email string)            // the person who confirmed the request, as the console reports it; may be nil
}

// consoleSignIn is how the CLI signs in to a console. Authorize puts the credential of the signed-in person on a
// request to the console's key API. It returns errSignInExpired when the person did not finish the sign-in in time.
// The credential is held in memory for this one request: nothing is stored on the machine.
type consoleSignIn interface {
	Authorize(ctx context.Context, console string, want signInRequest, req *http.Request) error
}

var errSignInExpired = errors.New("sign-in expired")

const (
	defaultKeyDays = 90 // the console form's default
	maxKeyName     = 100
	keyAnswerLimit = 64 << 10
)

type keyCreateFlags struct {
	console, name, expires, url, keyStore, service string
	scope                                          []string
	show, noBrowser, nameSet                       bool
}

// keyCreated is the console's answer to POST /api/keys; Key is the only time the console shows the key.
type keyCreated struct {
	Key   string `json:"key"`
	Owner string `json:"-"` // who confirmed the request, as the console reported it
	View  struct {
		ID      string    `json:"id"`
		Name    string    `json:"name"`
		Scope   string    `json:"scope"`
		Expires time.Time `json:"expires"`
		Until   time.Time `json:"until"`
	} `json:"view"`
	URLs struct {
		LLM string `json:"llm"`
		MCP string `json:"mcp"`
	} `json:"urls"`
}

func (a *app) keyCreateCmd() *cobra.Command {
	var f keyCreateFlags
	c := &cobra.Command{
		Use:   "create --console-url <console address>",
		Short: "Create a personal key from the terminal and store it in your keychain",
		Long: `Creates a personal key for you through the console, with the same choices as Keys > Create key, and stores it
the way "ambit key set" does (keychain, or the key file where there is no Secret Service). You can use it at once:
"ambit key print --url <address>" prints it, and "ambit connect" reuses it.

The key is shown only with --show, once, on standard output. Without --show it is not printed anywhere: not on the
screen, not in --output json, not in --verbose output. If the key cannot be stored, the command says so and prints the
key ID, so that you can revoke the key in the console.

The command signs you in to the console first. The sign-in lasts for this command only; nothing is saved.
The console may allow a shorter end date than 90 days; it refuses a longer one.`,
		Example: `  ambit key create --console-url https://console.example.com
  ambit key create --console-url http://console.localtest.me:8080 --name "work laptop" --scope llm --expires 30d`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{jsonAllowed: "true"},
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			f.nameSet = cmd.Flags().Changed("name")
			return a.runKeyCreate(cmd.Context(), f)
		}),
	}
	fl := c.Flags()
	fl.StringVar(&f.console, "console-url", "", "console address, for example https://console.example.com (required)")
	fl.StringVar(&f.name, "name", "", `name of the key (default: "ambit CLI on <this computer>")`)
	fl.StringSliceVar(&f.scope, "scope", nil, "what the key opens: llm, mcp or both; repeat or separate with commas (default: both)")
	fl.StringVar(&f.expires, "expires", "", "end date: 30d, 90d or 365d from now; the console may allow fewer (default: 90d)")
	fl.BoolVar(&f.show, "show", false, "print the key once, on standard output (otherwise it is not printed)")
	fl.BoolVar(&f.noBrowser, "no-browser", false, "do not open the console in a browser; only print its address and the code")
	fl.StringVar(&f.url, "url", "", "address to store the key for (default: the LLM address the console reports; the MCP address for --scope mcp)")
	fl.StringVar(&f.keyStore, "key-store", "", "keychain or file (default: keychain; the file only where there is no Secret Service)")
	addKeyringFlag(c, &f.service)
	return c
}

// parseKeyScope turns --scope values into the console's scope: llm, mcp or both.
func parseKeyScope(values []string) (string, error) {
	bad := out.Usage("--scope", "must be llm, mcp or both (repeat it, or separate with commas, for llm and mcp)", "ambit key create --console-url <address> --scope llm,mcp")
	if len(values) == 0 {
		return "both", nil
	}
	var llm, mcp bool
	for _, v := range values {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "llm":
			llm = true
		case "mcp":
			mcp = true
		case "both":
			llm, mcp = true, true
		default:
			return "", bad
		}
	}
	switch {
	case llm && mcp:
		return "both", nil
	case llm:
		return "llm", nil
	}
	return "mcp", nil
}

// parseKeyDays accepts what the console form offers: 30, 90 or 365 days, written 30d or 30.
func parseKeyDays(s string) (int, error) {
	if s == "" {
		return defaultKeyDays, nil
	}
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(s), "d"))
	if err != nil || !slices.Contains([]int{30, 90, 365}, n) {
		return 0, out.Usage("--expires "+s, "must be 30d, 90d or 365d", "ambit key create --console-url <address> --expires 30d")
	}
	return n, nil
}

// isLocalConsole says whether a plain http console address is safe: it does not leave this computer.
func isLocalConsole(host string) bool {
	host = strings.ToLower(host)
	return host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "localtest.me" || strings.HasSuffix(host, ".localtest.me") || strings.HasSuffix(host, ".localhost")
}

// secretPatternIn says whether s holds an Ambit key or another token that the CLI would redact.
func secretPatternIn(s string) bool {
	return ambitKeyAnywhere.MatchString(s) || strings.Contains(strings.ToLower(s), "bearer ") || strings.Contains(s, "sk-or-v1-")
}

var ambitKeyAnywhere = regexp.MustCompile(`ambit_[0-9A-Za-z]{43}`)

func (a *app) runKeyCreate(ctx context.Context, f keyCreateFlags) error {
	const example = "ambit key create --console-url https://console.example.com"
	if f.console == "" {
		return out.Usage("--console-url", "is required", example)
	}
	console, err := connect.NormalizeURL(f.console)
	if err != nil {
		return out.Usage("--console-url "+f.console, err.Error(), example)
	}
	if u, _ := url.Parse(console); u.Scheme != "https" && !isLocalConsole(u.Hostname()) {
		return out.Usage("--console-url "+f.console, "must start with https:// (the key would cross the network unencrypted); http:// is allowed only for localhost and localtest.me", example)
	}
	scope, err := parseKeyScope(f.scope)
	if err != nil {
		return err
	}
	days, err := parseKeyDays(f.expires)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(f.name)
	switch {
	case !f.nameSet:
		host, _ := os.Hostname()
		name = "ambit CLI on " + hostPart(host)
	case name == "":
		return out.Usage("--name", "must not be empty", example+` --name "work laptop"`)
	case utf8.RuneCountInString(name) > maxKeyName:
		return out.Usage("--name", fmt.Sprintf("must have at most %d characters", maxKeyName), example)
	case secretPatternIn(name):
		return out.Usage("--name", "looks like a key or a token; the name is shown and kept in the console's history", example+` --name "work laptop"`)
	}
	var addr string
	if f.url != "" {
		if addr, err = connect.NormalizeURL(f.url); err != nil {
			return out.Usage("--url "+f.url, err.Error(), example+" --url https://llm.example.com")
		}
	}
	if f.keyStore != "" && f.keyStore != connect.StoreKeychain && f.keyStore != connect.StoreFile {
		return out.Usage("--key-store "+f.keyStore, "must be keychain or file", "ambit key create --help")
	}
	d, err := a.connectEnv(f.service)
	if err != nil {
		return err
	}
	if d.SignIn == nil {
		return &out.Error{What: "sign in to the console", Why: "cannot sign in to the console from this build", Next: "create the key in the console (" + console + "/keys), then run ambit key set --url <llm address>", Code: out.ExitFailed}
	}
	host, _ := os.Hostname()
	var owner string
	want := signInRequest{Name: name, Scope: scope, Days: days, Machine: machineName(host), Say: func(format string, a2 ...any) {
		a.printer().Line(format, a2...)
	}, Hide: a.printer().Redactor().Add, Who: func(email string) { owner = email }}
	if a.tty && !f.noBrowser {
		want.OpenBrowser = d.OpenBrowser
	}
	created, err := a.requestKey(ctx, d, console, want)
	if err != nil {
		return err
	}
	created.Owner = owner
	return a.keepKey(d, f, console, scope, addr, created)
}

// hostPart is the host name in the characters the console accepts for a computer name (letters, digits, dot, dash,
// underscore; at most 60). Other characters become a dash, so that an odd host name cannot make the request fail.
func hostPart(host string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(host) {
		if b.Len() == 60 {
			break
		}
		if r < 128 && (r == '.' || r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

// machineName is what the console shows as the computer: "cli " and the host name.
func machineName(host string) string { return "cli " + hostPart(host) }

// requestKey signs in and sends POST /api/keys. The key is in the answer only; it never goes into a URL, and the
// request is not sent on to another address.
func (a *app) requestKey(ctx context.Context, d *connectDeps, console string, want signInRequest) (*keyCreated, error) {
	fail := func(why, next string) error {
		return &out.Error{What: "create the key", Why: why, Next: next, Code: out.ExitFailed}
	}
	body, _ := json.Marshal(map[string]any{"name": want.Name, "scope": want.Scope, "days": want.Days})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, console+"/api/keys", bytes.NewReader(body))
	if err != nil {
		return nil, fail(err.Error(), "")
	}
	req.Header.Set("Content-Type", "application/json")
	if err := d.SignIn.Authorize(ctx, console, want, req); err != nil {
		var oe *out.Error
		if errors.As(err, &oe) {
			return nil, oe
		}
		if errors.Is(err, errSignInExpired) {
			return nil, &out.Error{What: "sign in to the console", Why: "sign-in expired: it was not finished in time", Next: "run ambit key create again", Code: out.ExitFailed}
		}
		return nil, &out.Error{What: "sign in to the console", Why: err.Error(), Next: "run ambit key create again", Code: out.ExitFailed}
	}
	resp, err := consoleClient(d.HTTP, console).Do(req)
	if err != nil {
		return nil, fail(err.Error(), "check --console-url "+console)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, keyAnswerLimit))
	if resp.StatusCode == http.StatusCreated {
		var c keyCreated
		if json.Unmarshal(raw, &c) != nil || !ambitKeyFormat.MatchString(c.Key) {
			return nil, fail("the console answered without a valid key", "check --console-url "+console+"; look for the new key in "+console+"/keys and revoke it")
		}
		c.View.ID, c.View.Name, c.View.Scope = plain(c.View.ID), plain(c.View.Name), plain(c.View.Scope) // printed: no terminal commands
		a.printer().Redactor().Add(c.Key)
		return &c, nil
	}
	var e struct {
		Error  string `json:"error"`
		Reason string `json:"reason"`
	}
	json.Unmarshal(raw, &e)
	msg := plain(e.Error)
	if msg == "" {
		msg = "the console answered " + plain(resp.Status)
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return nil, fail(msg+"; your console sign-in expired", "run ambit key create again")
	case http.StatusBadRequest:
		return nil, fail(msg+" (the console may allow a shorter end date than "+strconv.Itoa(want.Days)+" days)", "check --scope and --name, or try --expires 30d")
	case http.StatusConflict:
		if r := plain(e.Reason); r == "keys-off" || r == "device-sign-in-off" { // switched off after the sign-in was approved
			return nil, fail(msg, switchedOffNext(console, r))
		}
		return nil, fail(msg, "if the name is the problem, use another --name")
	case http.StatusTooManyRequests:
		return nil, fail(msg, "try again later, or revoke keys you do not use in the console: "+console+"/keys")
	case http.StatusForbidden, http.StatusServiceUnavailable:
		return nil, fail(msg, "")
	}
	return nil, fail(msg+" ("+plain(resp.Status)+")", "")
}

// keepKey stores the new key like ambit key set, and prints the result (progress on standard error, so that with --show standard output carries the key alone). The key exists in the console now: whatever
// goes wrong from here, the error names its ID, and with --show the key is printed first, so it is never lost silently.
func (a *app) keepKey(d *connectDeps, f keyCreateFlags, console, scope, addr string, c *keyCreated) error {
	p := a.printer()
	shown := false
	var showErr error // standard output could not take the key
	show := func() {
		if f.show && !shown {
			shown = true
			if a.g.output == "json" { // the failure path only: standard output is for the one JSON document
				fmt.Fprintf(a.errw, "key: %s\n", c.Key)
			} else if _, err := fmt.Fprintln(a.out, c.Key); err != nil {
				showErr = err
			}
		}
	}
	lost := func(what, why, next string) error {
		show()
		state := "it is not stored"
		if f.show {
			state = "it is shown above, but not stored"
		}
		return &out.Error{What: what, Why: fmt.Sprintf("%s; the key (ID %s) was created in the console and %s", why, c.View.ID, state),
			Next: next + " To start again, revoke the key in the console (" + console + "/keys) and run ambit key create again.", Code: out.ExitFailed}
	}
	if addr == "" {
		addr = c.URLs.LLM
		if scope == "mcp" {
			addr = c.URLs.MCP
		}
	}
	if addr == "" {
		return lost("find the address to store the key for", "the console reports none", "Or run it again with --url <address>.")
	}
	url, err := connect.NormalizeURL(addr)
	if err != nil {
		return lost("store the key", "the address of the console is not usable: "+err.Error(), "Or run it again with --url <address>.")
	}
	unlock, err := connect.LockState(d.StatePath)
	if err != nil {
		return lost("store the key", "cannot change "+d.StatePath+": "+err.Error(), "")
	}
	defer unlock()
	st, err := connect.LoadState(d.StatePath)
	if err != nil {
		return lost("store the key", err.Error(), "")
	}
	line := fmt.Sprintf("key %q created (ID %s, scope %s, ends %s)", c.View.Name, c.View.ID, c.View.Scope, c.View.Expires.UTC().Format("2006-01-02"))
	if c.Owner != "" {
		line = fmt.Sprintf("key %q created for %s (ID %s, scope %s, ends %s)", c.View.Name, c.Owner, c.View.ID, c.View.Scope, c.View.Expires.UTC().Format("2006-01-02"))
	}
	if c.View.Until.Before(c.View.Expires) && !c.View.Until.IsZero() {
		line += fmt.Sprintf("; stops %s without a console sign-in", c.View.Until.UTC().Format("2006-01-02"))
	}
	p.Line("%s %s", p.Mark("ok"), line)
	if c.Owner != "" {
		p.Line("if %s is not your address, someone else confirmed your request: do not use this key, ask an administrator to revoke key %s, and run ambit key create again", c.Owner, c.View.ID)
	}
	stored, err := a.storeKey(d, st, url, c.Key, f.keyStore, console)
	if err != nil {
		if !stored {
			return lost("store the key", err.Error(), "Or run it again with --key-store file.")
		}
		show()
		return err
	}
	if a.g.output != "json" {
		if f.show {
			p.Line("the key follows on standard output; it is shown only once")
		}
		show()
		if showErr != nil {
			return &out.Error{What: "print the key", Why: showErr.Error() + "; the key (ID " + c.View.ID + ") is stored, but was not delivered to standard output", Next: "run ambit key print --url " + url + " --reveal", Code: out.ExitFailed}
		}
	}
	if err := a.renewKeyFiles(d, st, url, c.Key); err != nil {
		return err
	}
	if a.g.output == "json" { // after the last step that can fail: one document on standard output
		doc := map[string]any{"id": c.View.ID, "name": c.View.Name, "scope": c.View.Scope, "url": url, "store": st.Keys[url].Store,
			"expires": c.View.Expires.UTC(), "until": c.View.Until.UTC()}
		if c.Owner != "" {
			doc["owner"] = c.Owner
		}
		if f.show {
			doc["key"] = c.Key
		}
		enc := json.NewEncoder(a.out)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	return nil
}
