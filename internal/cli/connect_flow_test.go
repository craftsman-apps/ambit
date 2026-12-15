package cli

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/cli/connect"
)

// gateway is a fake Ambit LLM address: it records the requests and answers the three formats.
type gateway struct {
	*httptest.Server
	mu     sync.Mutex
	paths  []string
	header []http.Header
	status int      // 0: 200
	cut    bool     // 200 that stopped at the token limit before any text
	models []string // GET /v1/models answers these IDs (nil: none)
}

func newGateway(t *testing.T) *gateway {
	g := &gateway{}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.paths = append(g.paths, r.URL.Path)
		g.header = append(g.header, r.Header.Clone())
		status := g.status
		g.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			w.Write([]byte(`{"error":"nope"}`))
			return
		}
		if g.cut {
			switch r.URL.Path {
			case "/v1/messages":
				w.Write([]byte(`{"content":[{"type":"thinking","thinking":"x"}],"stop_reason":"max_tokens"}`))
			case "/v1/responses":
				w.Write([]byte(`{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"reasoning"}]}`))
			default:
				w.Write([]byte(`{"choices":[{"message":{"content":""},"finish_reason":"length"}]}`))
			}
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			g.mu.Lock()
			ids := append([]string(nil), g.models...)
			g.mu.Unlock()
			var data []string
			for _, id := range ids {
				data = append(data, `{"id":"`+id+`","object":"model"}`)
			}
			w.Write([]byte(`{"object":"list","data":[` + strings.Join(data, ",") + `]}`))
		case "/v1/messages":
			w.Write([]byte(`{"content":[{"type":"text","text":"Hello from messages"}]}`))
		case "/v1/responses":
			w.Write([]byte(`{"output":[{"content":[{"type":"output_text","text":"Hello from responses"}]}]}`))
		default:
			w.Write([]byte(`{"choices":[{"message":{"content":"Hello from chat"}}]}`))
		}
	}))
	t.Cleanup(g.Close)
	return g
}

func (g *gateway) requests() int { g.mu.Lock(); defer g.mu.Unlock(); return len(g.paths) }

func (r *connectRig) write(rel, content string) string {
	r.t.Helper()
	p := filepath.Join(r.home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
	return p
}

func (r *connectRig) keyFile() string { return r.write("key.txt", testAmbitKey+"\n") }

func (r *connectRig) readFile(p string) string {
	r.t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

func (r *connectRig) exists(p string) bool { _, err := os.Stat(p); return err == nil }

const seedClaude = "{\n  // my settings\n  \"theme\": \"dark\",\n  \"permissions\": { \"allow\": [\"Bash(ls)\"] }\n}\n"

func TestConnectClaudeCodeThenDisconnect(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	settings := r.write(".claude/settings.json", seedClaude)
	if code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m/free", "--key-file", r.keyFile(), "--console-url", "https://console.example.com", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	got := r.readFile(settings)
	for _, want := range []string{`"apiKeyHelper": "'` + fakeAmbit + `' key print --url '` + g.URL + `'"`, `"ANTHROPIC_BASE_URL": "` + g.URL + `"`, `"ANTHROPIC_MODEL": "m/free"`, "// my settings"} {
		if !strings.Contains(got, want) {
			t.Errorf("settings lack %q:\n%s", want, got)
		}
	}
	if r.kc[g.URL] != testAmbitKey {
		t.Fatalf("the key is not in the keychain: %v", r.kc)
	}
	if !r.exists(settings + ".ambit.bak") {
		t.Error("no backup")
	}
	out := r.stdout.String()
	for _, want := range []string{"+++ ", "key: stored in", "✓ test call: Hello from messages", "Restart Claude Code"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if g.requests() != 1 || g.paths[0] != "/v1/messages" || g.header[0].Get("X-Api-Key") != testAmbitKey {
		t.Fatalf("test call: %v %v", g.paths, g.header)
	}
	st, _ := connect.LoadState(r.statePath)
	if st.Tools["claude-code"].URL != g.URL || st.Keys[g.URL].Store != connect.StoreKeychain || st.Keys[g.URL].ConsoleURL != "https://console.example.com" {
		t.Fatalf("state: %+v", st)
	}

	if code := r.run("disconnect", "claude-code", "--yes"); code != 0 {
		t.Fatalf("disconnect: code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if r.readFile(settings) != seedClaude {
		t.Fatalf("disconnect did not restore the file:\n%s", r.readFile(settings))
	}
	if _, ok := r.kc[g.URL]; ok {
		t.Error("the stored key was not deleted")
	}
	out = r.stdout.String()
	for _, want := range []string{"key for " + g.URL + " deleted", "next: revoke the key in the console: https://console.example.com/keys"} {
		if !strings.Contains(out, want) {
			t.Errorf("disconnect output lacks %q:\n%s", want, out)
		}
	}
	st, _ = connect.LoadState(r.statePath)
	if len(st.Tools) != 0 || len(st.Keys) != 0 {
		t.Fatalf("state after disconnect: %+v", st)
	}
}

func TestConnectNeedsYesWithoutATerminal(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	settings := r.write(".claude/settings.json", seedClaude)
	code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--key-file", r.keyFile())
	if code != 2 || !strings.Contains(r.stdout.String()+r.stderr.String(), "run the command again with --yes") {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if r.readFile(settings) != seedClaude || len(r.kc) != 0 || r.exists(r.statePath) || g.requests() != 0 {
		t.Fatal("something was changed before the person agreed")
	}
}

const seedCodex = "approval_policy = \"on-request\"\n\n[tui]\nnotifications = true\n"
const seedOpenCode = "{\n  // opencode\n  \"theme\": \"tokyonight\",\n}\n"
const seedZsh = "export PATH=\"$HOME/bin:$PATH\"\nalias ll='ls -l'\n"

// Spec 14 items 1 and 2 through the commands: connect every tool, disconnect --all, every file as it was.
func TestConnectAllToolsThenDisconnectAllRestoresEveryFile(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	claude := r.write(".claude/settings.json", seedClaude)
	codex := r.write(".codex/config.toml", seedCodex)
	oc := r.write(".config/opencode/opencode.json", seedOpenCode)
	zsh := r.write(".zshrc", seedZsh)
	kf := r.keyFile()
	for _, tool := range []string{"claude-code", "codex", "opencode"} {
		if code := r.run("connect", tool, "--url", g.URL, "--model", "m/free", "--key-file", kf, "--yes"); code != 0 {
			t.Fatalf("%s: code %d\n%s%s", tool, code, r.stdout.String(), r.stderr.String())
		}
	}
	if !strings.Contains(r.readFile(zsh), "opencode() { AMBIT_API_KEY=") || !strings.Contains(r.readFile(codex), "model_provider = \"ambit\"") {
		t.Fatalf("zsh:\n%s\ncodex:\n%s", r.readFile(zsh), r.readFile(codex))
	}
	if got := strings.Join(g.paths, " "); got != "/v1/messages /v1/responses /v1/chat/completions" {
		t.Fatalf("test calls: %s", got)
	}
	if len(r.kc) != 1 {
		t.Fatalf("one key per address, shared by the tools: %v", r.kc)
	}
	if code := r.run("disconnect", "--all", "--yes"); code != 0 {
		t.Fatalf("disconnect: code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	for p, want := range map[string]string{claude: seedClaude, codex: seedCodex, oc: seedOpenCode, zsh: seedZsh} {
		if got := r.readFile(p); got != want {
			t.Errorf("%s was not restored:\n%s", p, got)
		}
	}
	if len(r.kc) != 0 {
		t.Fatalf("the key is still stored: %v", r.kc)
	}
}

func TestConnectCreatesMissingFilesAndDisconnectRemovesThem(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	kf := r.keyFile()
	for _, tool := range []string{"claude-code", "codex", "opencode"} {
		if code := r.run("connect", tool, "--url", g.URL, "--model", "m", "--key-file", kf, "--yes"); code != 0 {
			t.Fatalf("%s: code %d\n%s%s", tool, code, r.stdout.String(), r.stderr.String())
		}
	}
	if !strings.Contains(r.stdout.String(), "does not exist; ambit creates it") {
		t.Errorf("no note about the missing directory:\n%s", r.stdout.String())
	}
	if code := r.run("disconnect", "--all", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	for _, rel := range []string{".claude", ".codex", ".config/opencode", ".zshrc"} {
		if r.exists(filepath.Join(r.home, filepath.FromSlash(rel))) && rel != ".config/opencode" {
			t.Errorf("%s was left behind", rel)
		}
	}
	if r.exists(filepath.Join(r.home, ".config", "opencode", "opencode.json")) {
		t.Error("opencode.json was left behind")
	}
}

func TestConnectDryRunChangesAndCallsNothing(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	settings := r.write(".claude/settings.json", seedClaude)
	code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--dry-run")
	if code != 0 || !strings.Contains(r.stdout.String(), "+++ ") || !strings.Contains(r.stdout.String(), "dry run: no problems found") {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if r.readFile(settings) != seedClaude || r.exists(settings+".ambit.bak") || len(r.kc) != 0 || len(r.file) != 0 || r.exists(r.statePath) || g.requests() != 0 {
		t.Fatal("a dry run changed or called something")
	}
}

func TestConnectConflictsStopUnlessForced(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	before := "{\n  \"apiKeyHelper\": \"echo sk-ant-api03-SECRET\",\n  \"env\": { \"ANTHROPIC_AUTH_TOKEN\": \"sk-ant-SECRET\" }\n}\n"
	settings := r.write(".claude/settings.json", before)
	args := []string{"connect", "claude-code", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes"}
	for _, extra := range [][]string{nil, {"--dry-run"}} {
		code := r.run(append(args, extra...)...)
		out := r.stdout.String() + r.stderr.String()
		if code != 1 || !strings.Contains(out, "✗ "+settings+": apiKeyHelper is set to another command") || !strings.Contains(out, "next: ambit connect claude-code --url "+g.URL+" --model m --force") || strings.Contains(out, "SECRET") {
			t.Fatalf("%v: code %d\n%s", extra, code, out)
		}
		if r.readFile(settings) != before || len(r.kc) != 0 || r.exists(r.statePath) {
			t.Fatal("a conflict changed something")
		}
	}
	if code := r.run(append(args, "--force")...); code != 0 {
		t.Fatalf("--force: code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if got := r.readFile(settings); strings.Contains(got, "SECRET") || !strings.Contains(got, "key print") {
		t.Fatalf("after --force:\n%s", got)
	}
	if !strings.Contains(r.readFile(settings+".ambit.bak"), "sk-ant-SECRET") {
		t.Error("the removed token must stay in the backup")
	}
	r.run("disconnect", "claude-code", "--yes")
	if !strings.Contains(r.stdout.String(), "env.ANTHROPIC_AUTH_TOKEN was removed at connect; its old value is in "+settings+".ambit.bak") {
		t.Errorf("disconnect does not say where the token is:\n%s", r.stdout.String())
	}
}

func TestConnectKeySources(t *testing.T) {
	g := newGateway(t)
	t.Run("environment", func(t *testing.T) {
		r := newRig(t)
		r.env["AMBIT_API_KEY"] = testAmbitKey
		if code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--yes"); code != 0 || r.kc[g.URL] != testAmbitKey {
			t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
		}
	})
	t.Run("prompt", func(t *testing.T) {
		r := newRig(t)
		r.secret = testAmbitKey
		if code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--yes"); code != 0 || r.kc[g.URL] != testAmbitKey {
			t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
		}
	})
	t.Run("none, no terminal", func(t *testing.T) {
		r := newRig(t)
		code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--yes")
		if code != 2 || !strings.Contains(r.stderr.String()+r.stdout.String(), "AMBIT_API_KEY") {
			t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
		}
	})
	t.Run("not an Ambit key", func(t *testing.T) {
		r := newRig(t)
		r.env["AMBIT_API_KEY"] = "sk-or-v1-0123456789abcdef"
		code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--yes")
		if code != 2 || !strings.Contains(r.stdout.String(), "this is not an Ambit key") || strings.Contains(r.stderr.String()+r.stdout.String(), "0123456789abcdef") {
			t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
		}
	})
	t.Run("stored key is reused, --replace-key asks again", func(t *testing.T) {
		r := newRig(t)
		r.env["AMBIT_API_KEY"] = testAmbitKey
		r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--yes")
		r.env["AMBIT_API_KEY"] = ""
		if code := r.run("connect", "codex", "--url", g.URL, "--model", "m", "--yes"); code != 0 || !strings.Contains(r.stdout.String(), "key: reused") {
			t.Fatalf("reuse: code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
		}
		const other = "ambit_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789abcdefg"
		r.secret = other
		if code := r.run("connect", "codex", "--url", g.URL, "--model", "m2", "--replace-key", "--yes"); code != 0 || r.kc[g.URL] != other {
			t.Fatalf("replace: code %d, key %q\n%s%s", code, r.kc[g.URL], r.stdout.String(), r.stderr.String())
		}
	})
	t.Run("file fallback", func(t *testing.T) {
		r := newRig(t)
		r.env["AMBIT_API_KEY"] = testAmbitKey
		if code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--key-store", "file", "--yes"); code != 0 || r.file[g.URL] != testAmbitKey || len(r.kc) != 0 {
			t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
		}
		st, _ := connect.LoadState(r.statePath)
		if st.Keys[g.URL].Store != connect.StoreFile {
			t.Fatalf("state: %+v", st.Keys)
		}
		r.run("disconnect", "claude-code", "--yes")
		if len(r.file) != 0 {
			t.Error("the key file was not deleted")
		}
	})
}

func TestConnectTestCallFailureKeepsTheConfig(t *testing.T) {
	for _, tt := range []struct {
		status int
		want   string
	}{
		{401, "the key was refused, or no access rule allows m"},
		{403, "the key was refused, or no access rule allows m"},
		{404, "the gateway does not know m"},
		{500, "provider"},
	} {
		g, r := newGateway(t), newRig(t)
		g.status = tt.status
		settings := r.write(".claude/settings.json", seedClaude)
		code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes")
		out := r.stdout.String() + r.stderr.String()
		if code != 1 || !strings.Contains(out, tt.want) || !strings.Contains(out, "to undo: ambit disconnect claude-code") {
			t.Errorf("HTTP %d: code %d\n%s", tt.status, code, out)
		}
		if !strings.Contains(r.readFile(settings), "apiKeyHelper") {
			t.Errorf("HTTP %d: the config must stay", tt.status)
		}
	}
	// A gateway that is not there.
	r := newRig(t)
	// Not a closed port: another test of the package can take a port that was just freed (#840). This listener stays open until the
	// test ends and closes every connection at once, so the call fails and no other server can answer it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	url := "http://" + ln.Addr().String()
	code := r.run("connect", "claude-code", "--url", url, "--model", "m", "--key-file", r.keyFile(), "--yes")
	if code != 1 || !strings.Contains(r.stdout.String(), "cannot reach "+url) {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	// --no-test skips it.
	g, r := newGateway(t), newRig(t)
	if code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes", "--no-test"); code != 0 || g.requests() != 0 {
		t.Fatalf("--no-test: code %d, %d requests", code, g.requests())
	}
}

func TestConnectInvalidFileChangesNothing(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	bad := "{\n  \"env\": {\n    \"A\": \n}\n"
	settings := r.write(".claude/settings.json", bad)
	code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes")
	out := r.stdout.String() + r.stderr.String()
	if code != 1 || !strings.Contains(out, "is not valid JSON") || !strings.Contains(out, "next: fix the file, then run the command again") {
		t.Fatalf("code %d\n%s", code, out)
	}
	if r.readFile(settings) != bad || len(r.kc) != 0 || r.exists(r.statePath) || r.exists(settings+".ambit.bak") {
		t.Fatal("an invalid file changed something")
	}
}

func TestConnectOpenCodeV2IsRefused(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	v2 := "{\"providers\": {\"x\": {}}}\n"
	oc := r.write(".config/opencode/opencode.json", v2)
	for _, extra := range [][]string{nil, {"--dry-run"}} {
		args := append([]string{"connect", "opencode", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes"}, extra...)
		code := r.run(args...)
		if code != 1 || !strings.Contains(r.stderr.String()+r.stdout.String(), "uses the opencode v2 config format") || r.readFile(oc) != v2 || len(r.kc) != 0 {
			t.Fatalf("%v: code %d\n%s%s", extra, code, r.stdout.String(), r.stderr.String())
		}
	}
}

func TestConnectOpenCodeShellNonePrintsTheFunction(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	zsh := r.write(".zshrc", seedZsh)
	code := r.run("connect", "opencode", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes", "--shell", "none")
	if code != 0 || r.readFile(zsh) != seedZsh || !strings.Contains(r.stdout.String(), "opencode() { AMBIT_API_KEY=") {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	// An unknown shell is the same, and a wrong --shell value is a usage error.
	r.env["SHELL"] = "/bin/tcsh"
	if code := r.run("connect", "opencode", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes"); code != 0 || !strings.Contains(r.stdout.String(), "opencode() { AMBIT_API_KEY=") {
		t.Fatalf("tcsh: code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if code := r.run("connect", "opencode", "--url", g.URL, "--model", "m", "--shell", "ksh", "--dry-run"); code != 2 {
		t.Fatalf("--shell ksh: code %d", code)
	}
}

func TestConnectOpenCodePowerShellWarnsWhenProfilesCannotRun(t *testing.T) {
	for _, tt := range []struct {
		policy string
		err    error
		warn   bool
	}{{"Restricted", nil, true}, {"AllSigned", nil, true}, {"RemoteSigned", nil, false}, {"Bypass", nil, false}, {"", errors.New("no shell"), false}} {
		g, r := newGateway(t), newRig(t)
		r.profile = filepath.Join(r.home, "Documents", "WindowsPowerShell", "profile.ps1")
		r.policy = func() (string, error) { return tt.policy, tt.err }
		code := r.run("connect", "opencode", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes", "--shell", "powershell")
		out := r.stdout.String() + r.stderr.String()
		warn := "does not run profile scripts (execution policy " + tt.policy + ")"
		next := "next: Set-ExecutionPolicy -Scope CurrentUser RemoteSigned"
		if code != 0 || !r.exists(r.profile) || strings.Contains(out, warn) != tt.warn || strings.Contains(out, next) != tt.warn {
			t.Fatalf("%q: code %d, profile written %v\n%s", tt.policy, code, r.exists(r.profile), out)
		}
	}
}

func TestConnectAlreadyConnected(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	settings := r.write(".claude/settings.json", seedClaude)
	args := []string{"connect", "claude-code", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes"}
	r.run(args...)
	after := r.readFile(settings)
	os.Remove(settings + ".ambit.bak")
	if code := r.run(args...); code != 0 || !strings.Contains(r.stdout.String(), "✓ claude-code is already connected to "+g.URL) || !strings.Contains(r.stdout.String(), "test call") {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if r.readFile(settings) != after || r.exists(settings+".ambit.bak") {
		t.Fatal("a second identical connect wrote the file")
	}
}

func TestConnectUpdateToANewURLThenDisconnectRestoresTheFirstState(t *testing.T) {
	g, g2, r := newGateway(t), newGateway(t), newRig(t)
	codex := r.write(".codex/config.toml", seedCodex)
	kf := r.keyFile()
	r.run("connect", "codex", "--url", g.URL, "--model", "m1", "--key-file", kf, "--yes")
	if code := r.run("connect", "codex", "--url", g2.URL, "--model", "m2", "--key-file", kf, "--yes"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if got := r.readFile(codex); strings.Contains(got, g.URL) || !strings.Contains(got, g2.URL) {
		t.Fatalf("not updated:\n%s", got)
	}
	r.run("disconnect", "codex", "--yes")
	if r.readFile(codex) != seedCodex {
		t.Fatalf("not restored:\n%s", r.readFile(codex))
	}
	// The key of the first address was deleted at the update, the second one at disconnect.
	if len(r.kc) != 0 {
		t.Fatalf("keys left: %v", r.kc)
	}
}

func TestConnectToANewURLDeletesTheKeyOfTheOldOne(t *testing.T) {
	g, g2, r := newGateway(t), newGateway(t), newRig(t)
	kf := r.keyFile()
	r.run("connect", "codex", "--url", g.URL, "--model", "m1", "--key-file", kf, "--console-url", "https://console.example.com", "--yes")
	r.run("connect", "claude-code", "--url", g.URL, "--model", "m1", "--yes")
	if code := r.run("connect", "codex", "--url", g2.URL, "--model", "m2", "--key-file", kf, "--yes"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if _, ok := r.kc[g.URL]; !ok || strings.Contains(r.stdout.String(), "key for "+g.URL+" deleted") {
		t.Fatalf("the old key was deleted while claude-code uses it: %v\n%s", r.kc, r.stdout.String())
	}
	if code := r.run("connect", "claude-code", "--url", g2.URL, "--model", "m2", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	out := r.stdout.String()
	if _, ok := r.kc[g.URL]; ok || !strings.Contains(out, "key for "+g.URL+" deleted") || !strings.Contains(out, "https://console.example.com/keys") {
		t.Fatalf("the unused old key was not deleted, or no revoke line: %v\n%s", r.kc, out)
	}
	if st, _ := connect.LoadState(r.statePath); len(st.Keys) != 1 {
		t.Fatalf("state keys: %+v", st.Keys)
	}
}

// failingFor is a keychain whose Delete fails for one address.
type failingFor struct {
	memStore
	url string
}

func (f failingFor) Delete(u string) error {
	if u == f.url {
		return errors.New("keyring is locked")
	}
	return f.memStore.Delete(u)
}

func TestDisconnectPrintsTheDeletedKeyWhenALaterDeletionFails(t *testing.T) {
	g, g2, r := newGateway(t), newGateway(t), newRig(t)
	kf := r.keyFile()
	first, second := g.URL, g2.URL
	if first > second {
		first, second = second, first // keys are deleted in address order
	}
	r.run("connect", "codex", "--url", first, "--model", "m", "--key-file", kf, "--yes")
	r.run("connect", "claude-code", "--url", second, "--model", "m", "--key-file", kf, "--yes")
	r.keychain = failingFor{r.kc, second}
	if code := r.run("disconnect", "--all", "--yes"); code != 1 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if !strings.Contains(r.stdout.String(), "key for "+first+" deleted") {
		t.Fatalf("the first deleted key is not reported:\n%s%s", r.stdout.String(), r.stderr.String())
	}
}

func TestDisconnectKeepsTheKeyWhileAnotherToolUsesIt(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	kf := r.keyFile()
	r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--key-file", kf, "--yes")
	r.run("connect", "codex", "--url", g.URL, "--model", "m", "--key-file", kf, "--yes")
	if code := r.run("disconnect", "codex", "--yes"); code != 0 || r.kc[g.URL] == "" || strings.Contains(r.stdout.String(), "revoke") {
		t.Fatalf("code %d, keys %v\n%s", code, r.kc, r.stdout.String())
	}
	// --keep-key keeps it for the last tool too, and prints no revoke line.
	if code := r.run("disconnect", "claude-code", "--keep-key", "--yes"); code != 0 || r.kc[g.URL] == "" || strings.Contains(r.stdout.String(), "revoke") {
		t.Fatalf("--keep-key: code %d, keys %v\n%s", code, r.kc, r.stdout.String())
	}
}

func TestDisconnectRevokeLineWithoutAConsoleURL(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes")
	r.run("disconnect", "claude-code", "--yes")
	want := "next: revoke the key in the console (Settings > Keys); deleting it here does not revoke it"
	if !strings.Contains(r.stdout.String(), want) {
		t.Fatalf("no revoke line:\n%s", r.stdout.String())
	}
	// --console-url at disconnect overrides.
	r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes", "--console-url", "https://old.example.com")
	r.run("disconnect", "claude-code", "--yes", "--console-url", "https://new.example.com/")
	if !strings.Contains(r.stdout.String(), "revoke the key in the console: https://new.example.com/keys") {
		t.Fatalf("override:\n%s", r.stdout.String())
	}
}

func TestDisconnectUsageAndNothingRecorded(t *testing.T) {
	r := newRig(t)
	for _, args := range [][]string{{"disconnect"}, {"disconnect", "codex", "--all"}, {"disconnect", "vim"}, {"disconnect", "codex", "--revoke", "--keep-key"}, {"connect", "vim", "--url", "https://x.example.com", "--model", "m"},
		{"connect", "codex", "--model", "m"}, {"connect", "codex", "--url", "https://x.example.com"}, {"connect", "codex", "--url", "ftp://x", "--model", "m"}, {"connect", "codex", "--url", "https://x.example.com", "--model", "m", "--output", "json"}} {
		if code := r.run(args...); code != 2 {
			t.Errorf("%v: code %d, want 2\n%s%s", args, code, r.stdout.String(), r.stderr.String())
		}
	}
	if code := r.run("disconnect", "codex", "--yes"); code != 0 || !strings.Contains(r.stdout.String(), "✓ codex is not connected (nothing recorded)") {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if code := r.run("disconnect", "--all", "--yes"); code != 0 {
		t.Fatalf("--all with nothing: code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
}

// The markers prove ownership, so a Codex block is removed even when the state file is gone.
func TestDisconnectRemovesMarkedBlocksWithoutTheStateFile(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	codex := r.write(".codex/config.toml", seedCodex)
	r.run("connect", "codex", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes")
	os.Remove(r.statePath)
	if code := r.run("disconnect", "codex", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	got := r.readFile(codex)
	if strings.Contains(got, "ambit") || !strings.Contains(got, "[tui]\nnotifications = true") {
		t.Fatalf("after disconnect:\n%s", got)
	}
}

func TestConnectCursorWritesNothing(t *testing.T) {
	r := newRig(t)
	if code := r.run("connect", "cursor", "--url", "http://llm.localtest.me:8080", "--model", "m"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	out := r.stdout.String()
	for _, want := range []string{"Override OpenAI Base URL: http://llm.localtest.me:8080/v1", "Model name: m", "is not a public HTTPS address"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if len(r.kc) != 0 {
		t.Error("cursor stored a key")
	}
	r.kc["https://llm.example.com"] = testAmbitKey
	r.state("https://llm.example.com", connect.StoreKeychain)
	r.run("connect", "cursor", "--url", "https://llm.example.com")
	if !strings.Contains(r.stdout.String(), "Copy the key with: ambit key print --url https://llm.example.com --reveal") || !strings.Contains(r.stdout.String(), "<model-id>") {
		t.Fatalf("with a stored key:\n%s", r.stdout.String())
	}
	st, _ := connect.LoadState(r.statePath)
	if !st.CursorShown || len(st.Tools) != 0 {
		t.Fatalf("state: %+v", st)
	}
	if code := r.run("disconnect", "--all", "--yes"); code != 0 || !strings.Contains(r.stdout.String(), "Turn off \"Override OpenAI Base URL\"") {
		t.Fatalf("--all reminder: code %d\n%s", code, r.stdout.String())
	}
	if code := r.run("disconnect", "cursor"); code != 0 || !strings.Contains(r.stdout.String(), "Turn off") {
		t.Fatalf("disconnect cursor: code %d\n%s", code, r.stdout.String())
	}
}

// Spec 14 item 9: run with --verbose and a key; the key is in the store only.
func TestConnectNeverPrintsOrWritesTheKey(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	files := []string{r.write(".claude/settings.json", seedClaude), r.write(".codex/config.toml", seedCodex), r.write(".config/opencode/opencode.json", seedOpenCode), r.write(".zshrc", seedZsh)}
	var all strings.Builder
	for _, args := range [][]string{
		{"connect", "claude-code", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes", "--verbose"},
		{"connect", "codex", "--url", g.URL, "--model", "m", "--yes", "--verbose"},
		{"connect", "opencode", "--url", g.URL, "--model", "m", "--yes", "--verbose"},
		{"connect", "claude-code", "--url", g.URL, "--model", "m", "--dry-run", "--verbose"},
		{"disconnect", "--all", "--yes", "--verbose"},
	} {
		r.run(args...)
		all.WriteString(r.stdout.String() + r.stderr.String())
		for _, f := range files {
			if b, err := os.ReadFile(f); err == nil {
				all.Write(b)
			}
			if b, err := os.ReadFile(f + ".ambit.bak"); err == nil {
				all.Write(b)
			}
		}
		if b, err := os.ReadFile(r.statePath); err == nil {
			all.Write(b)
		}
	}
	if strings.Contains(all.String(), testAmbitKey) || strings.Contains(all.String(), "ambit_0123") {
		t.Fatalf("the key leaked:\n%s", all.String())
	}
}

func TestConnectWriteFailureOfTheSecondFileRestoresTheFirst(t *testing.T) {
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("file modes do not stop root, and Windows has no mode bits")
	}
	g, r := newGateway(t), newRig(t)
	oc := r.write(".config/opencode/opencode.json", seedOpenCode)
	zsh := r.write(".zshrc", seedZsh)
	os.Chmod(zsh, 0o400)
	defer os.Chmod(zsh, 0o644)
	code := r.run("connect", "opencode", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes")
	if code != 1 || r.readFile(oc) != seedOpenCode || !strings.Contains(r.stdout.String()+r.stderr.String(), "chmod u+w "+zsh) {
		t.Fatalf("code %d\n%s%s\n%s", code, r.stdout.String(), r.stderr.String(), r.readFile(oc))
	}
}

// A second connect that uses other files (another shell for opencode) must not forget the files of the first.
func TestConnectKeepsTheRecordOfFilesThatAnotherConnectDoesNotUse(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	zsh := r.write(".zshrc", seedZsh)
	bash := r.write(".bashrc", "alias a=b\n")
	oc := r.write(".config/opencode/opencode.json", seedOpenCode)
	kf := r.keyFile()
	r.run("connect", "opencode", "--url", g.URL, "--model", "m", "--key-file", kf, "--yes") // SHELL is zsh
	if code := r.run("connect", "opencode", "--url", g.URL, "--model", "m", "--shell", "bash", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if !strings.Contains(r.readFile(bash), "opencode() {") || !strings.Contains(r.readFile(zsh), "opencode() {") {
		t.Fatal("both shells should have the function now")
	}
	if code := r.run("disconnect", "opencode", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if r.readFile(zsh) != seedZsh || r.readFile(bash) != "alias a=b\n" || r.readFile(oc) != seedOpenCode {
		t.Fatalf("not restored:\nzsh %q\nbash %q\noc %q", r.readFile(zsh), r.readFile(bash), r.readFile(oc))
	}
}

// The key, the files and the state file agree after a failure in between.
func TestConnectWriteFailureStoresNoKeyAndSavesNoState(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	settings := r.write(".claude/settings.json", seedClaude)
	if err := os.Chmod(settings, 0o444); err != nil {
		t.Fatal(err)
	}
	if code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes"); code != 1 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if len(r.kc) != 0 || len(r.file) != 0 {
		t.Errorf("a key is stored for a tool that was not written: %v %v", r.kc, r.file)
	}
	if st, _ := connect.LoadState(r.statePath); len(st.Keys) != 0 || len(st.Tools) != 0 {
		t.Errorf("the state file records what was not written: %+v", st)
	}
}

func TestConnectWriteFailureKeepsAKeyThatWasStoredBefore(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	kf := r.keyFile()
	r.run("connect", "codex", "--url", g.URL, "--model", "m", "--key-file", kf, "--yes")
	settings := r.write(".claude/settings.json", seedClaude)
	os.Chmod(settings, 0o444)
	if code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--yes"); code != 1 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if r.kc[g.URL] != testAmbitKey {
		t.Errorf("the key that codex uses was deleted: %v", r.kc)
	}
}

func TestDisconnectKeyDeletionFailureLeavesAConsistentState(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	settings := r.write(".claude/settings.json", seedClaude)
	r.run("connect", "claude-code", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes")
	r.lockedKC = true
	if code := r.run("disconnect", "claude-code", "--yes"); code != 1 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if r.readFile(settings) != seedClaude || !strings.Contains(r.stdout.String(), "restored") {
		t.Errorf("the file was not restored and reported:\n%s\n%s", r.stdout.String(), r.readFile(settings))
	}
	st, _ := connect.LoadState(r.statePath)
	if len(st.Tools) != 0 || st.Keys[g.URL].Store != connect.StoreKeychain || r.kc[g.URL] == "" {
		t.Fatalf("the state and the stored key disagree: %+v, keys %v", st, r.kc)
	}
	// Once the keychain works, --all deletes the key that no tool uses any more.
	r.lockedKC = false
	if code := r.run("disconnect", "--all", "--yes"); code != 0 || len(r.kc) != 0 || !strings.Contains(r.stdout.String(), "key for "+g.URL+" deleted") {
		t.Fatalf("code %d, keys %v\n%s%s", code, r.kc, r.stdout.String(), r.stderr.String())
	}
	if st, _ := connect.LoadState(r.statePath); len(st.Keys) != 0 {
		t.Fatalf("state: %+v", st)
	}
}

func TestDisconnectAllWithNothingRecordedSaysSo(t *testing.T) {
	r := newRig(t)
	if code := r.run("disconnect", "--all", "--yes"); code != 0 || !strings.Contains(r.stdout.String(), "✓ no tool is connected (nothing recorded)") {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
}

// saveFailure makes the state save that ends a connect (the one without the pending mark) fail or crash.
func (r *connectRig) saveFailure(crash bool) {
	r.saveState = func(st *connect.State, path string) error {
		for _, tr := range st.Tools {
			if !tr.Pending {
				if crash {
					panic("simulated crash after the files were written")
				}
				return errors.New("disk full")
			}
		}
		return st.Save(path)
	}
}

// runCrashing runs a command that may panic; a panic stands for a killed process.
func (r *connectRig) runCrashing(args ...string) (code int, crashed bool) {
	defer func() {
		if recover() != nil {
			crashed = true
		}
	}()
	return r.run(args...), false
}

func TestConnectInterruptedBeforeTheFinalSaveIsUndoneByDisconnect(t *testing.T) {
	for _, crash := range []bool{false, true} {
		for _, tool := range []string{"claude-code", "opencode"} {
			name := tool + "/failed save"
			if crash {
				name = tool + "/crash"
			}
			t.Run(name, func(t *testing.T) {
				g, r := newGateway(t), newRig(t)
				claude := r.write(".claude/settings.json", seedClaude)
				oc := r.write(".config/opencode/opencode.json", seedOpenCode)
				zsh := r.write(".zshrc", seedZsh)
				seeds := map[string]string{claude: seedClaude, oc: seedOpenCode, zsh: seedZsh}
				r.saveFailure(crash)
				code, crashed := r.runCrashing("connect", tool, "--url", g.URL, "--model", "m/free", "--key-file", r.keyFile(), "--yes", "--no-test")
				if crash != crashed || (!crash && code == 0) {
					t.Fatalf("code %d crashed %v\n%s%s", code, crashed, r.stdout.String(), r.stderr.String())
				}
				if r.kc[g.URL] == "" {
					t.Fatal("the key should still be stored, with the state file naming it")
				}
				r.saveState = nil
				if code := r.run("disconnect", tool, "--yes"); code != 0 {
					t.Fatalf("disconnect: code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
				}
				for p, want := range seeds {
					if got := r.readFile(p); got != want {
						t.Errorf("%s is not the seed:\n%s", p, got)
					}
				}
				if len(r.kc) != 0 {
					t.Errorf("the key is still stored: %v", r.kc)
				}
				if st, _ := connect.LoadState(r.statePath); len(st.Tools) != 0 || len(st.Keys) != 0 {
					t.Errorf("state after disconnect: %+v", st)
				}
			})
		}
	}
}

func TestConnectAgainAfterAnInterruptedConnectCompletesIt(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	claude := r.write(".claude/settings.json", seedClaude)
	r.saveFailure(false)
	if code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m/free", "--key-file", r.keyFile(), "--yes", "--no-test"); code == 0 {
		t.Fatal("the failed save should fail connect")
	}
	r.saveState = nil
	if code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m/free", "--key-file", r.keyFile(), "--yes", "--no-test"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if st, _ := connect.LoadState(r.statePath); st.Tools["claude-code"].Pending {
		t.Fatal("the record is still pending")
	}
	if code := r.run("disconnect", "claude-code", "--yes"); code != 0 {
		t.Fatalf("disconnect: code %d", code)
	}
	if got := r.readFile(claude); got != seedClaude {
		t.Fatalf("not the seed:\n%s", got)
	}
}

// slowKeychain stores the key, then reports that it did not answer in time: the key is stored although connect saw an error.
type slowKeychain struct{ memStore }

func (s slowKeychain) Set(u, k string) error {
	s.memStore[u] = k
	return &connect.TimeoutError{After: time.Minute}
}

func TestConnectKeychainTimeoutNamesDisconnectAndLeavesNoUnrecordedKey(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	claude := r.write(".claude/settings.json", seedClaude)
	r.keychain = slowKeychain{r.kc}
	if code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m/free", "--key-file", r.keyFile(), "--yes", "--no-test"); code == 0 {
		t.Fatal("a timed-out Set should fail connect")
	}
	msg := r.stdout.String() + r.stderr.String()
	for _, want := range []string{"may still be stored", "ambit disconnect claude-code"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	if got := r.readFile(claude); got != seedClaude {
		t.Errorf("the file changed:\n%s", got)
	}
	if code := r.run("disconnect", "claude-code", "--yes"); code != 0 {
		t.Fatalf("disconnect: code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if len(r.kc) != 0 {
		t.Fatalf("the key is still stored: %v", r.kc)
	}
}

func TestConnectKeychainRefusalLeavesNoRecord(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	r.write(".claude/settings.json", seedClaude)
	r.keychain = refusingSet{}
	if code := r.run("connect", "claude-code", "--url", g.URL, "--model", "m/free", "--key-file", r.keyFile(), "--yes", "--no-test"); code == 0 {
		t.Fatal("a refused Set should fail connect")
	}
	if st, _ := connect.LoadState(r.statePath); len(st.Tools) != 0 || len(st.Keys) != 0 {
		t.Fatalf("state: %+v", st)
	}
}

type refusingSet struct{ memStore }

func (refusingSet) Set(string, string) error { return errors.New("denied") }

// A reasoning model that uses its whole token limit before any text is a pass with a note, in every format.
func TestConnectTestCallTokenLimitReachedPassesWithANote(t *testing.T) {
	for _, tool := range []string{"claude-code", "codex", "opencode"} {
		g, r := newGateway(t), newRig(t)
		g.cut = true
		if code := r.run("connect", tool, "--url", g.URL, "--model", "m/free", "--key-file", r.keyFile(), "--yes"); code != 0 {
			t.Fatalf("%s: code %d\n%s%s", tool, code, r.stdout.String(), r.stderr.String())
		}
		out := r.stdout.String()
		for _, want := range []string{"✓ test call: the gateway and m/free answered", "note: the model used its whole token budget for reasoning (no text shown)"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: output lacks %q:\n%s", tool, want, out)
			}
		}
	}
}

func TestDisconnectOpenCodeWithoutTheStateFileFindsTheBlockAfterAShellChange(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	zshrc := r.write(".zshrc", "export A=1\n")
	r.run("connect", "opencode", "--url", g.URL, "--model", "m", "--key-file", r.keyFile(), "--yes")
	if !strings.Contains(r.readFile(zshrc), "# >>> ambit") {
		t.Fatalf("no block written:\n%s", r.readFile(zshrc))
	}
	os.Remove(r.statePath)
	r.env["SHELL"] = "/bin/bash" // the person moved to bash after connect
	if code := r.run("disconnect", "opencode", "--yes"); code != 0 {
		t.Fatalf("code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	// Without the record, the blank line that connect put before the block stays.
	if got := r.readFile(zshrc); strings.Contains(got, "ambit") || strings.TrimSpace(got) != "export A=1" {
		t.Fatalf("the block in .zshrc stayed:\n%s", got)
	}
}

// symlink makes link point at target; the test is skipped where links are not allowed (Windows without the right).
func (r *connectRig) symlink(target, link string) {
	r.t.Helper()
	if err := os.Remove(link); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		r.t.Skip("no symbolic links here:", err)
	}
}

// Disconnect never deletes what a link points to (data loss, #567): the file stays where the link says, the link stays,
// and the command says so. This holds for every file that disconnect would delete.
func TestDisconnectNeverDeletesTheTargetOfALink(t *testing.T) {
	outside := t.TempDir() // a folder that is not the tool's, such as a dotfiles repository
	t.Run("codex profile file", func(t *testing.T) {
		g, r := newGateway(t), newRig(t)
		g.models = []string{"a", "b"}
		cfg := r.write(".codex/config.toml", "")
		r.mustRun("connect", "codex", "--url", g.URL, "--key-file", r.keyFile(), "--yes", "--no-test")
		profile := filepath.Join(filepath.Dir(cfg), "b.config.toml")
		moved := filepath.Join(outside, "b.config.toml")
		if err := os.WriteFile(moved, []byte(r.readFile(profile)), 0o644); err != nil {
			t.Fatal(err)
		}
		r.symlink(moved, profile)
		out := r.mustRun("disconnect", "codex", "--yes")
		if r.readFile(moved) == "" || !strings.Contains(out, "is a link to "+moved) || !isLink(profile) {
			t.Fatalf("the target and the link must stay, with a note:\n%s", out)
		}
		if r.exists(filepath.Join(filepath.Dir(cfg), "a.config.toml")) {
			t.Fatal("the other file of Ambit is deleted as usual")
		}
	})
	t.Run("codex profile file of a model that left", func(t *testing.T) {
		g, r := newGateway(t), newRig(t)
		g.models = []string{"a", "b"}
		cfg := r.write(".codex/config.toml", "")
		run := func() string {
			return r.mustRun("connect", "codex", "--url", g.URL, "--key-file", r.keyFile(), "--yes", "--no-test")
		}
		run()
		profile := filepath.Join(filepath.Dir(cfg), "b.config.toml")
		moved := filepath.Join(outside, "b2.config.toml")
		os.WriteFile(moved, []byte(r.readFile(profile)), 0o644)
		r.symlink(moved, profile)
		g.models = []string{"a", "c"}
		out := run()
		if r.readFile(moved) == "" || !strings.Contains(out, "is a link to "+moved) || !isLink(profile) {
			t.Fatalf("the target and the link must stay:\n%s", out)
		}
	})
	t.Run("opencode 2 key file", func(t *testing.T) {
		g, r := newGateway(t), newRig(t)
		r.opencode = "2.2.5"
		r.write(".config/opencode/opencode.json", seedOpenCode)
		r.mustRun("connect", "opencode", "--url", g.URL, "--model", "m/free", "--key-file", r.keyFile(), "--yes", "--no-test")
		key := filepath.Join(r.home, ".config", "ambit", "opencode-key")
		moved := filepath.Join(outside, "opencode-key")
		os.WriteFile(moved, []byte(r.readFile(key)), 0o600)
		r.symlink(moved, key)
		out := r.mustRun("disconnect", "opencode", "--yes")
		if r.readFile(moved) == "" || !strings.Contains(out, "is a link to "+moved) || !isLink(key) {
			t.Fatalf("the target and the link must stay:\n%s", out)
		}
	})
	t.Run("a config file that connect made", func(t *testing.T) {
		g, r := newGateway(t), newRig(t)
		settings := filepath.Join(r.home, ".claude", "settings.json") // does not exist: connect makes it, so disconnect would delete it
		r.mustRun("connect", "claude-code", "--url", g.URL, "--model", "m/free", "--key-file", r.keyFile(), "--yes", "--no-test")
		moved := filepath.Join(outside, "settings.json")
		os.WriteFile(moved, []byte(r.readFile(settings)), 0o644)
		r.symlink(moved, settings)
		before := r.readFile(moved)
		out := r.mustRun("disconnect", "claude-code", "--yes")
		if r.readFile(moved) != before || !strings.Contains(out, "is a link to "+moved) || !isLink(settings) {
			t.Fatalf("the target and the link must stay:\n%s", out)
		}
	})
}

func isLink(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode()&os.ModeSymlink != 0
}

// crashAfterPendingSave stands for a process that is killed right after connect saved its plan as pending: the key is not
// stored and no file is written yet.
func (r *connectRig) crashAfterPendingSave() {
	r.saveState = func(st *connect.State, path string) error {
		err := st.Save(path)
		for _, tr := range st.Tools {
			if tr.Pending {
				panic("simulated crash after the pending save")
			}
		}
		return err
	}
}

// A connect again that is killed before it writes leaves a record of the new content over files that still hold the old
// content. Disconnect, and a new connect, must still know the files as Ambit's: nothing stays behind and no file of the
// person is lost (#567).
func TestConnectAgainInterruptedBeforeTheWriteIsStillUndone(t *testing.T) {
	crashed := func(r *connectRig, args ...string) {
		t.Helper()
		r.crashAfterPendingSave()
		if _, c := r.runCrashing(args...); !c {
			t.Fatalf("the command should have been killed:\n%s%s", r.stdout.String(), r.stderr.String())
		}
		r.saveState = nil
		if !strings.Contains(r.readFile(r.statePath), `"pending": true`) {
			t.Fatal("the state file on disk holds no pending record: the test does not test a crash after the pending save")
		}
	}
	t.Run("claude code: another model", func(t *testing.T) {
		g, r := newGateway(t), newRig(t)
		settings := r.write(".claude/settings.json", seedClaude)
		args := func(m string) []string {
			return []string{"connect", "claude-code", "--url", g.URL, "--model", m, "--key-file", r.keyFile(), "--yes", "--no-test"}
		}
		r.mustRun(args("m/one")...)
		crashed(r, args("m/two")...)
		r.mustRun("disconnect", "claude-code", "--yes")
		if got := r.readFile(settings); got != seedClaude {
			t.Fatalf("not the seed:\n%s", got)
		}
	})
	t.Run("claude code: --force over a secret that stays in the backup", func(t *testing.T) {
		g, r := newGateway(t), newRig(t)
		settings := r.write(".claude/settings.json", `{"env": {"ANTHROPIC_AUTH_TOKEN": "sk-person"}}`+"\n")
		args := func(m string) []string {
			return []string{"connect", "claude-code", "--url", g.URL, "--model", m, "--key-file", r.keyFile(), "--force", "--yes", "--no-test"}
		}
		r.mustRun(args("m/one")...)
		crashed(r, args("m/two")...)
		r.mustRun("disconnect", "claude-code", "--yes")
		if got := r.readFile(settings); strings.Contains(got, "m/one") || strings.Contains(got, "m/two") || strings.Contains(got, g.URL) {
			t.Fatalf("Ambit's entries stay:\n%s", got)
		}
	})
	t.Run("hermes: the key file of a stopped key change, then a connect without --mcp-url", func(t *testing.T) {
		g, r := newGateway(t), newRig(t)
		header := filepath.Join(r.home, ".ambit", "hermes-mcp-headers.txt")
		args := func(key string, withMCP bool) []string {
			a := []string{"connect", "hermes", "--url", g.URL, "--model", "m", "--key-file", key, "--replace-key", "--yes", "--no-test"}
			if withMCP {
				a = append(a, "--mcp-url", mcpAddr)
			}
			return a
		}
		r.mustRun(args(r.keyFile(), true)...)
		crashed(r, args(r.write("key2.txt", "ambit_"+strings.Repeat("B", 43)+"\n"), true)...)
		r.mustRun("connect", "hermes", "--url", g.URL, "--model", "m", "--yes", "--no-test") // keeps the header file record
		r.mustRun("disconnect", "hermes", "--yes")
		if r.exists(header) {
			t.Fatalf("the header file with the key stays: %s", r.readFile(header))
		}
	})
	t.Run("codex: a file name that gets another model", func(t *testing.T) {
		g, r := newGateway(t), newRig(t)
		cfg := r.write(".codex/config.toml", seedCodex)
		run := func(models ...string) []string {
			g.models = models
			return []string{"connect", "codex", "--url", g.URL, "--key-file", r.keyFile(), "--yes", "--no-test"}
		}
		r.mustRun(run("z", "a/b")...)
		crashed(r, run("z", "a-b")...) // a-b.config.toml: the file holds a/b, the record says a-b
		if code := r.run(run("z", "a-b")...); code != 0 {
			t.Fatalf("a new connect completes it, no conflict: code %d\n%s%s", code, r.stdout.String(), r.stderr.String())
		}
		if !strings.Contains(r.readFile(filepath.Join(filepath.Dir(cfg), "a-b.config.toml")), `model = "a-b"`) {
			t.Fatal("the new connect wrote the file")
		}
		if strings.Contains(r.readFile(r.statePath), `"earlier"`) {
			t.Fatal("a finished connect keeps no earlier record")
		}
		crashed(r, run("z", "a/b")...)
		r.mustRun("disconnect", "codex", "--yes")
		if r.exists(filepath.Join(filepath.Dir(cfg), "a-b.config.toml")) || r.exists(filepath.Join(filepath.Dir(cfg), "z.config.toml")) || r.readFile(cfg) != seedCodex {
			t.Fatalf("Ambit's files are not all gone:\n%s", r.readFile(cfg))
		}
	})
	t.Run("opencode 2: another key in the key file", func(t *testing.T) {
		g, r := newGateway(t), newRig(t)
		r.opencode = "2.2.5"
		oc := r.write(".config/opencode/opencode.json", seedOpenCode)
		r.mustRun("connect", "opencode", "--url", g.URL, "--model", "m/free", "--key-file", r.keyFile(), "--yes", "--no-test")
		other := r.write("key2.txt", "ambit_"+strings.Repeat("B", 43)+"\n")
		crashed(r, "connect", "opencode", "--url", g.URL, "--model", "m/free", "--key-file", other, "--replace-key", "--yes", "--no-test")
		r.mustRun("disconnect", "opencode", "--yes")
		keyFile := filepath.Join(r.home, ".config", "ambit", "opencode-key")
		if r.exists(keyFile) || r.readFile(oc) != seedOpenCode {
			t.Fatalf("the key file must be deleted and opencode.json restored:\n%s", r.readFile(oc))
		}
	})
}

// CODEX_HOME that names the same folder through a link is the same folder: a connect again keeps the profile files it
// wrote before, and disconnect through the other name removes them (#567).
func TestCodexHomeThroughALinkIsTheSameFolder(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	g.models = []string{"z", "a/b"}
	home := filepath.Join(r.home, "codex-real")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(r.home, "codex-alias")
	if err := os.Symlink(home, alias); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	connect := func(dir string) {
		t.Helper()
		r.env["CODEX_HOME"] = dir
		r.mustRun("connect", "codex", "--url", g.URL, "--key-file", r.keyFile(), "--yes", "--no-test")
	}
	connect(home)
	connect(alias)
	if strings.Contains(r.stdout.String()+r.stderr.String(), "ambit did not write it") {
		t.Fatalf("a conflict with its own file:\n%s%s", r.stdout.String(), r.stderr.String())
	}
	for _, f := range []string{"z.config.toml", "a-b.config.toml"} {
		if !r.exists(filepath.Join(home, f)) {
			t.Fatalf("%s is gone after a connect through the other name", f)
		}
	}
	if st := r.readFile(r.statePath); strings.Contains(st, alias) {
		t.Fatalf("the state file names the files by the other name, which may point somewhere else later:\n%s", st)
	}
	r.env["CODEX_HOME"] = home
	r.mustRun("disconnect", "codex", "--yes")
	if ents, _ := os.ReadDir(home); len(ents) != 0 {
		t.Fatalf("files stay in %s: %v", home, ents)
	}
}
