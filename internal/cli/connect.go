package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"golang.org/x/term"

	"github.com/craftsman-apps/ambit/internal/cli/connect"
	"github.com/craftsman-apps/ambit/internal/cli/local"
	"github.com/craftsman-apps/ambit/internal/cli/out"
)

// defaultKeychainService is the keychain service name of every real ambit.
const defaultKeychainService = "ambit"

// keyPrintPath is the command path of `ambit key print`.
const keyPrintPath = "ambit key print"

// keyCreatePath is the command path of `ambit key create`: with --show its standard output carries only the key.
const keyCreatePath = "ambit key create"

// connectDeps is where connect, disconnect and key print keep their data. Tests replace it with in-memory stores.
type connectDeps struct {
	Keychain, File  connect.Store
	StatePath       string
	GOOS            string
	Home            string
	Getenv          func(string) string
	Bin             connect.BinEnv                                           // finds the ambit path that tool configs hold
	Profile         func() (string, error)                                   // the PowerShell profile path
	ScriptPolicy    func() (string, error)                                   // the execution policy of that PowerShell; nil: not asked
	HTTP            func(url string) *http.Client                            // for the test call
	CallLimit       time.Duration                                            // how long the test call waits for a 200
	CallEvery       time.Duration                                            // between two tries
	ReadSecret      func(ctx context.Context, prompt string) (string, error) // nil: there is no terminal to ask in
	SaveState       func(st *connect.State, path string) error               // nil: st.Save; tests replace it to interrupt connect
	OpenCodeVersion func() (string, error)                                   // the output of `opencode --version`
	SignIn          consoleSignIn                                            // the console sign-in of ambit key create; nil: none
	OpenBrowser     func(url string) error                                   // nil: the browser is not opened
}

func (d *connectDeps) save(st *connect.State) error {
	if d.SaveState != nil {
		return d.SaveState(st, d.StatePath)
	}
	return st.Save(d.StatePath)
}

func (a *app) connectEnv(service string) (*connectDeps, error) {
	if a.testConnect != nil {
		return a.testConnect, nil
	}
	if service == "" {
		service = defaultKeychainService
	}
	fs, err := connect.DefaultFileStore()
	if err != nil {
		return nil, err
	}
	path, err := connect.DefaultStatePath()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	d := &connectDeps{Keychain: connect.NewKeychain(service), File: fs, StatePath: path, GOOS: runtime.GOOS, Home: home,
		Getenv: os.Getenv, Bin: connect.DefaultBinEnv(), Profile: connect.PowerShellProfile, HTTP: gatewayClient,
		CallLimit: 20 * time.Second, CallEvery: time.Second, OpenCodeVersion: connect.OpenCodeVersion}
	if runtime.GOOS == "windows" {
		d.ScriptPolicy = connect.PowerShellPolicy
	}
	d.SignIn, d.OpenBrowser = deviceSignIn{HTTP: gatewayClient, Every: cliPollEvery, Limit: cliSignInLimit}, openBrowser
	if a.stdinTTY() {
		fd := int(a.in.(*os.File).Fd())
		d.ReadSecret = func(ctx context.Context, prompt string) (string, error) {
			old, err := term.GetState(fd)
			if err != nil {
				return "", err
			}
			return hiddenPrompt(ctx, prompt, func() ([]byte, error) { return term.ReadPassword(fd) }, func() { term.Restore(fd, old) }, a.errw)
		}
	}
	return d, nil
}

// gatewayClient is the HTTP client of the test call. A local install (*.localtest.me) is reached on 127.0.0.1 at the
// port of the address, without DNS; every other address uses the normal client, with the proxy settings.
func gatewayClient(addr string) *http.Client {
	if u, err := url.Parse(addr); err == nil && strings.HasSuffix(u.Hostname(), ".localtest.me") {
		port := 80
		if u.Scheme == "https" {
			port = 443
		}
		if p, err := strconv.Atoi(u.Port()); err == nil {
			port = p
		}
		return local.HTTPClient(port)
	}
	return &http.Client{Timeout: 60 * time.Second}
}

// store returns the store that holds the key of url, as the state file records it, and false when none does.
func (d *connectDeps) store(st *connect.State, url string) (connect.Store, bool) {
	switch st.Keys[url].Store {
	case connect.StoreKeychain:
		return d.Keychain, true
	case connect.StoreFile:
		return d.File, true
	}
	return nil, false
}

func (a *app) keyCmd() *cobra.Command {
	key := &cobra.Command{Use: "key", Short: "Work with the Ambit key that ambit connect stored"}
	var urlFlag, service string
	var reveal bool
	print := &cobra.Command{
		Use:   "print --url <llm address>",
		Short: "Print the stored key (the tools run this to read it)",
		Long: `Prints the stored key for the gateway address to standard output, followed by a newline, and nothing else.
Claude Code, Codex, Hermes Agent, pi and the opencode 1 wrapper run this command to read the key.

It reads the keychain or the key file only: no network, no Kubernetes. On a terminal it refuses unless you pass
--reveal, so the key does not end up in the scrollback by accident. Every program that runs as your user can run
this command: the keychain keeps the key from other users and from config files, not from your own programs.`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			if urlFlag == "" {
				return out.Usage("--url", "is required", "ambit key print --url https://llm.example.com")
			}
			url, err := connect.NormalizeURL(urlFlag)
			if err != nil {
				return out.Usage("--url "+urlFlag, err.Error(), "ambit key print --url https://llm.example.com")
			}
			if a.tty && !reveal {
				return out.Usage("key print", "this is a terminal, and the key would stay in its scrollback", "ambit key print --url "+url+" --reveal")
			}
			d, err := a.connectEnv(service)
			if err != nil {
				return err
			}
			st, err := connect.LoadState(d.StatePath)
			if err != nil {
				return err
			}
			notFound := &out.Error{What: "no Ambit key stored for " + url, Why: "ambit connect has not stored one",
				Next: "ambit connect <tool> --url " + url + " --model <model>", Code: out.ExitFailed}
			s, ok := d.store(st, url)
			if !ok {
				return notFound
			}
			k, err := s.Get(url)
			if err == connect.ErrNotFound {
				return notFound
			}
			if err != nil {
				return &out.Error{What: "read the key of " + url, Why: err.Error(), Next: "unlock your keychain, then run the tool again", Code: out.ExitFailed}
			}
			// The one place that prints a secret as it is: the tool that runs this command needs it.
			fmt.Fprintln(a.out, k)
			return nil
		}),
	}
	print.Flags().StringVar(&urlFlag, "url", "", "LLM gateway address, for example https://llm.example.com")
	print.Flags().BoolVar(&reveal, "reveal", false, "print on a terminal too")
	addKeyringFlag(print, &service)
	key.AddCommand(print, a.keySetCmd(), a.keyCreateCmd())
	return key
}

func (a *app) keySetCmd() *cobra.Command {
	var f connectFlags
	c := &cobra.Command{
		Use:   "set --url <address>",
		Short: "Store a key for an address without connecting a tool",
		Long: `Stores the key in the operating system keychain (or the key file where there is no Secret Service), so that
"ambit key print --url <address>" prints it. Use it for a helper that runs ambit key print, for example the
headersHelper of a managed Claude Desktop. A key already stored for the address is replaced, and so is the key in
the files that ambit connect wrote for that address (the opencode 2 and Kilo Code key files, the claude-desktop-mcp
and hermes header files).

The key comes from --key-file, else AMBIT_API_KEY, else a hidden prompt. It is never printed.
ambit disconnect --all deletes a stored key that no tool uses.`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			return a.runKeySet(cmd.Context(), f)
		}),
	}
	fl := c.Flags()
	fl.StringVar(&f.url, "url", "", "address the key is for, for example https://llm.example.com (required)")
	fl.StringVar(&f.keyFile, "key-file", "", "read the key from this file (else AMBIT_API_KEY, else a hidden prompt)")
	fl.StringVar(&f.keyStore, "key-store", "", "keychain or file (default: keychain; the file only where there is no Secret Service)")
	fl.StringVar(&f.consoleURL, "console-url", "", "console address; disconnect prints the key page of the console from it")
	addKeyringFlag(c, &f.service)
	return c
}

// runKeySet stores the new key, saves the state file, then deletes the old key from the other store, so that the
// state file names the store that holds the key at every step.
func (a *app) runKeySet(ctx context.Context, f connectFlags) error {
	if f.url == "" {
		return out.Usage("--url", "is required", "ambit key set --url https://llm.example.com")
	}
	url, err := connect.NormalizeURL(f.url)
	if err != nil {
		return out.Usage("--url "+f.url, err.Error(), "ambit key set --url https://llm.example.com")
	}
	if f.keyStore != "" && f.keyStore != connect.StoreKeychain && f.keyStore != connect.StoreFile {
		return out.Usage("--key-store "+f.keyStore, "must be keychain or file", "ambit key set --help")
	}
	d, err := a.connectEnv(f.service)
	if err != nil {
		return err
	}
	unlock, err := connect.LockState(d.StatePath)
	if err != nil {
		return &out.Error{What: "cannot change " + d.StatePath, Why: err.Error(), Code: out.ExitFailed}
	}
	defer unlock()
	st, err := connect.LoadState(d.StatePath)
	if err != nil {
		return err
	}
	f.replaceKey = true
	key, _, err := a.resolveKey(ctx, d, st, url, f)
	if err != nil {
		return err
	}
	if stored, err := a.storeKey(d, st, url, key, f.keyStore, f.consoleURL); err != nil {
		if !stored {
			return &out.Error{What: "store the key", Why: err.Error(), Next: "unlock your keychain, or run the command again with --key-store file", Code: out.ExitFailed}
		}
		return err
	}
	return a.renewKeyFiles(d, st, url, key)
}

// storeKey stores the key for url, records the store in the state file (Set: it stays until disconnect --all), and
// deletes the old key from the other store. stored is false when the key reached no store at all.
func (a *app) storeKey(d *connectDeps, st *connect.State, url, key, mode, consoleURL string) (stored bool, err error) {
	p := a.printer()
	old, hadOld := d.store(st, url)
	store, warning, err := connect.Put(d.Keychain, d.File, d.GOOS, mode, url, key)
	if err != nil {
		return false, err
	}
	if warning != "" {
		p.Line("%s %s", p.Mark("warn"), warning)
	}
	kr := st.Keys[url]
	oldStore := kr.Store
	kr.Store, kr.Set = store, true
	if consoleURL != "" {
		kr.ConsoleURL = strings.TrimRight(consoleURL, "/")
	}
	st.SetKey(url, kr)
	if err := d.save(st); err != nil {
		return true, err
	}
	if hadOld && oldStore != store {
		if err := old.Delete(url); err != nil {
			return true, &out.Error{What: "delete the old key of " + url + " from " + storeName(d.GOOS, oldStore, d.File, url), Why: err.Error(),
				Next: "unlock your keychain and delete it there; the new key is stored", Code: out.ExitFailed}
		}
	}
	p.Line("%s key for %s stored in %s", p.Mark("ok"), url, storeName(d.GOOS, store, d.File, url))
	return true, nil
}

// renewKeyFiles writes the new key into the files that hold the key and that connect wrote for url (the opencode 2 and
// Kilo Code key files, the claude-desktop-mcp and hermes header files). A file changed after connect keeps its content, with a warning.
func (a *app) renewKeyFiles(d *connectDeps, st *connect.State, url, key string) error {
	p := a.printer()
	var tools []string
	for name, tr := range st.Tools {
		if tr.URL == url {
			tools = append(tools, name)
		}
	}
	sort.Strings(tools)
	for _, name := range tools {
		tr := st.Tools[name]
		for i, rec := range tr.Files {
			if !rec.Secret {
				continue
			}
			b, exists, err := readConfig(rec.Path)
			if err != nil {
				return err
			}
			if exists && connect.FileSum(b) != rec.SHA256 {
				p.Line("%s %s was changed after connect, so it still holds the old key; run ambit connect %s again", p.Mark("warn"), rec.Path, name)
				continue
			}
			content := connect.SecretFile(name, key)
			if err := connect.WriteSecret(rec.Path, content); err != nil {
				return &out.Error{What: "write the new key to " + rec.Path, Why: err.Error(), Next: "run ambit connect " + name + " again", Code: out.ExitFailed}
			}
			tr.Files[i].SHA256 = connect.FileSum(content)
			if err := d.save(st); err != nil {
				return err
			}
			p.Line("%s wrote the new key to %s", p.Mark("ok"), rec.Path)
			switch name {
			case connect.OpenCode:
				p.Line("If opencode is running, restart its service so that it reads the new key: opencode service restart")
			case connect.KiloCode:
				p.Line("If Kilo Code is running, restart it so that it reads the new key (in VS Code: Developer: Reload Window)")
			case connect.Hermes:
				p.Line("If Hermes is running, restart it (or run /reload-mcp) so that its MCP server reads the new key")
			}
		}
	}
	return nil
}

func (a *app) connectCmd() *cobra.Command {
	var f connectFlags
	c := &cobra.Command{
		Use:   "connect <claude-code|codex|opencode|cursor|claude-desktop-mcp|hermes|kilocode|pi> --url <address> [--model <model id>]...",
		Short: "Point a coding tool at Ambit and store the key in your keychain",
		Long: `Adds Ambit's entries to the tool's user config file, stores the key in the operating system keychain, and ends
with one test call in the tool's own request format. The key is never written to a config file: the tool runs
"ambit key print" to read it.

--model names the model that the tool sends. Repeat it for several models; the first is the default. Without
--model, connect reads the models that the key may use from the gateway (GET /v1/models) and uses all of them.
opencode, Kilo Code and pi get every model in their config file, because they do not read the list themselves.
Claude Code and Hermes Agent get the default model only: they read the list from the gateway. Codex has no model
list for a custom provider, so with several models it gets the default model in config.toml and one profile file
for each model, ~/.codex/<name>.config.toml (Codex 0.134.0 and later; the name is made from the model ID): start it
with codex --profile <name>. Cursor gets one model name step for each model. Run connect again, with the same other flags (for example --mcp-url), to add models or take them
out: the list in the file is replaced (Codex: Ambit's profile files are rewritten or deleted, and a file that you wrote stays).
In opencode, Kilo Code and pi, a model that you picked in the tool among the models of the list stays the default.
--dry-run needs --model.

Only user-level files are changed: ~/.claude/settings.json, ~/.codex/config.toml (and the profile files next to it), ~/.config/opencode/opencode.json
and, for opencode 1, a function in your shell profile; ~/.hermes/config.yaml, ~/.config/kilo/kilo.jsonc, and
~/.pi/agent/models.json and settings.json. Each file is copied to <file>.ambit.bak first. Cursor has no config file
for this: connect prints the steps and writes nothing.

opencode 2 and Kilo Code cannot run a command to read the key, and they call the model from a background process
that does not see your terminal: connect writes the key to a file only you can read (~/.config/ambit/opencode-key,
~/.config/ambit/kilo-key) and the config refers to that file. Hermes Agent and pi run ambit key print.

--mcp-url (hermes, kilocode, pi) also adds the Ambit MCP gateway as the MCP server "ambit", with the same key: the
key needs the scope "LLM and MCP". Hermes reads MCP headers only from its config or the environment, so its entry is
mcp-remote with the header file ~/.ambit/hermes-mcp-headers.txt (mode 0600; Node.js is needed).

claude-desktop-mcp takes the MCP address as --url and no --model. It adds the entry "ambit" (mcp-remote) to
claude_desktop_config.json and writes the key to ~/.ambit/mcp-headers.txt (mode 0600), because mcp-remote reads the
key only from a file or from the config. It makes no test call.

The key comes from the keychain if one is stored for the address, else --key-file, else AMBIT_API_KEY, else a
hidden prompt. ambit disconnect removes exactly what connect added.`,
		Args: cobra.ExactArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			return a.runConnect(cmd.Context(), args[0], f)
		}),
	}
	fl := c.Flags()
	fl.StringVar(&f.url, "url", "", "LLM gateway address, for example https://llm.example.com; the MCP address for claude-desktop-mcp (required)")
	fl.StringArrayVar(&f.models, "model", nil, "model ID that the tool sends; repeat the flag for several models, the first is the default (none: every model the key may use, read from the gateway)")
	fl.StringVar(&f.consoleURL, "console-url", "", "console address; disconnect prints the key page of the console from it")
	fl.StringVar(&f.keyFile, "key-file", "", "read the key from this file (else AMBIT_API_KEY, else a hidden prompt)")
	fl.BoolVar(&f.replaceKey, "replace-key", false, "ask for a new key even if one is stored for this address")
	fl.StringVar(&f.keyStore, "key-store", "", "keychain or file (default: keychain; the file only where there is no Secret Service)")
	fl.StringVar(&f.shell, "shell", "", "opencode 1: bash, zsh, fish, powershell or none (default: detected)")
	fl.StringVar(&f.mcpURL, "mcp-url", "", "hermes, kilocode, pi: also add the MCP gateway at this address, for example https://mcp.example.com/mcp")
	fl.BoolVar(&f.dryRun, "dry-run", false, "print what would change; write, store and call nothing")
	fl.BoolVar(&f.force, "force", false, "replace a conflicting entry that ambit did not write")
	fl.BoolVar(&f.noTest, "no-test", false, "skip the test call")
	addKeyringFlag(c, &f.service)
	return c
}

func (a *app) disconnectCmd() *cobra.Command {
	var f disconnectFlags
	c := &cobra.Command{
		Use:   "disconnect <claude-code|codex|opencode|cursor|claude-desktop-mcp|hermes|kilocode|pi> | --all",
		Short: "Remove what ambit connect added to a tool's config",
		Long: `Removes exactly the entries and blocks that ambit connect added, and keeps everything else in the file. An entry
you changed after connect stays, with a warning. When no other tool uses the key, the stored key is deleted. That
does not revoke it: revoke it in the console, or add --revoke. --revoke sends each key that disconnect deletes to
the console (DELETE /api/keys/self, authorized by the key itself), which revokes it at once.`,
		Args: cobra.MaximumNArgs(1),
		RunE: run(func(cmd *cobra.Command, args []string) error {
			return a.runDisconnect(cmd.Context(), args, f)
		}),
	}
	fl := c.Flags()
	fl.BoolVar(&f.all, "all", false, "every tool recorded by ambit connect")
	fl.StringVar(&f.consoleURL, "console-url", "", "console address for the revoke line (overrides the one saved at connect)")
	fl.BoolVar(&f.keepKey, "keep-key", false, "do not delete the stored key")
	fl.BoolVar(&f.revoke, "revoke", false, "revoke each key it deletes, at the console (needs the console address)")
	fl.BoolVar(&f.dryRun, "dry-run", false, "print what would change; write and delete nothing")
	addKeyringFlag(c, &f.service)
	return c
}
