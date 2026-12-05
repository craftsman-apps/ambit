package cli

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/craftsman-apps/ambit/internal/cli/connect"
)

// #490: several models in one connect. A tool that needs a list gets every model; the first --model is the default.
func TestConnectSeveralModelsWriteAList(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	kilo := r.write(".config/kilo/kilo.jsonc", seedKilo)
	pi := r.write(".pi/agent/models.json", "{}\n")
	piSettings := r.write(".pi/agent/settings.json", "{}\n")
	oc := r.write(".config/opencode/opencode.json", "{}\n")
	r.opencode = "1.18.34"
	r.env["SHELL"] = ""
	models := []string{"--model", "m/a", "--model", "m/b:free", "--model", "m/c"}
	for _, tool := range []string{"kilocode", "pi", "opencode"} {
		r.mustRun(append([]string{"connect", tool, "--url", g.URL, "--key-file", r.keyFile(), "--yes", "--shell", "none"}, models...)...)
	}
	for _, id := range []string{"m/a", "m/b:free", "m/c"} {
		for name, file := range map[string]string{"kilo": kilo, "pi": pi, "opencode": oc} {
			if c := r.readFile(file); !strings.Contains(c, jsonString(id)) {
				t.Errorf("%s lacks the model %s:\n%s", name, id, c)
			}
		}
	}
	if c := r.readFile(kilo); !strings.Contains(c, `"model": "ambit/m/a"`) {
		t.Errorf("kilo default:\n%s", c)
	}
	if c := r.readFile(oc); !strings.Contains(c, `"model": "ambit/m/a"`) {
		t.Errorf("opencode default:\n%s", c)
	}
	if c := r.readFile(piSettings); !strings.Contains(c, `"defaultModel": "m/a"`) {
		t.Errorf("pi default:\n%s", c)
	}
	for _, p := range g.paths { // every model was named: the gateway list is not read
		if p == "/v1/models" {
			t.Fatalf("read the model list although --model was given: %v", g.paths)
		}
	}
}

// No --model: the models come from GET /v1/models with the key, in the gateway's order; the first is the default and
// the test call uses it.
func TestConnectWithoutModelReadsTheGatewayList(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	g.models = []string{"x/first", "y/second"}
	kilo := r.write(".config/kilo/kilo.jsonc", seedKilo)
	out := r.mustRun("connect", "kilocode", "--url", g.URL, "--key-file", r.keyFile(), "--yes")
	c := r.readFile(kilo)
	for _, want := range []string{`"x/first"`, `"y/second"`, `"model": "ambit/x/first"`} {
		if !strings.Contains(c, want) {
			t.Errorf("kilo.jsonc lacks %s:\n%s", want, c)
		}
	}
	if !strings.Contains(out, "the gateway lists 2 model(s) for this key: x/first, y/second") {
		t.Errorf("output:\n%s", out)
	}
	if g.paths[0] != "/v1/models" || g.header[0].Get("Authorization") != "Bearer "+testAmbitKey {
		t.Fatalf("the first request must be the model list with the key: %v %v", g.paths, g.header[0])
	}
}

// A tool that reads the list itself gets no list: only the default model, and Claude Code the switch that turns its
// read on.
func TestConnectLiveToolsWriteOnlyTheDefault(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	g.models = []string{"x/first", "y/second"}
	settings := r.write(".claude/settings.json", "{}\n")
	out := r.mustRun("connect", "claude-code", "--url", g.URL, "--key-file", r.keyFile(), "--yes")
	c := r.readFile(settings)
	for _, want := range []string{`"ANTHROPIC_MODEL": "x/first"`, `"CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY": "1"`} {
		if !strings.Contains(c, want) {
			t.Errorf("settings lack %s:\n%s", want, c)
		}
	}
	if strings.Contains(c, "y/second") || !strings.Contains(out, "Claude Code reads the model list from the gateway itself") {
		t.Errorf("settings:\n%s\noutput:\n%s", c, out)
	}
	hermes := r.write(".hermes/config.yaml", "")
	out = r.mustRun("connect", "hermes", "--url", g.URL, "--yes")
	if c := r.readFile(hermes); !strings.Contains(c, `default: "x/first"`) || strings.Contains(c, "y/second") || !strings.Contains(out, "Hermes Agent reads the model list from the gateway itself") {
		t.Errorf("hermes:\n%s\noutput:\n%s", c, out)
	}
}

// Codex shows no list, so with several models each model gets a profile file next to config.toml
// ($CODEX_HOME/<name>.config.toml, read by codex --profile <name>); config.toml keeps the default model. A repeated
// connect updates Ambit's files and deletes those of models that left; a file the person wrote is never touched.
func TestConnectCodexWritesAProfileFilePerModel(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	g.models = []string{"x/first", "y/second:free", "z"}
	config := r.write(".codex/config.toml", "approval_policy = \"never\"\n")
	dir := filepath.Dir(config)
	own := r.write(".codex/mine.config.toml", "model = \"gpt-5\"\n")
	connectAgain := func() string {
		return r.mustRun("connect", "codex", "--url", g.URL, "--key-file", r.keyFile(), "--yes")
	}
	out := connectAgain()
	if c := r.readFile(config); !strings.Contains(c, `model = "x/first"`) || strings.Contains(c, "profiles") || strings.Contains(c, "y/second") {
		t.Errorf("config.toml has the default model and no profile table:\n%s", c)
	}
	for name, model := range map[string]string{"x-first": "x/first", "y-second-free": "y/second:free", "z": "z"} {
		c := r.readFile(filepath.Join(dir, name+".config.toml"))
		if !strings.Contains(c, "model = "+strconv.Quote(model)) || !strings.Contains(c, `model_provider = "ambit"`) {
			t.Errorf("profile file %s:\n%s", name, c)
		}
		if !strings.Contains(out, "codex --profile "+name) {
			t.Errorf("output lacks the command for %s:\n%s", name, out)
		}
	}
	if !strings.Contains(out, "so there is one profile file for each model") {
		t.Errorf("output lacks the note:\n%s", out)
	}
	// y/second:free is no longer allowed: its file goes, the others stay, and the person's own file is not touched.
	g.models = []string{"x/first", "z"}
	out = connectAgain()
	if r.exists(filepath.Join(dir, "y-second-free.config.toml")) || !r.exists(filepath.Join(dir, "x-first.config.toml")) || !r.exists(filepath.Join(dir, "z.config.toml")) ||
		r.readFile(own) != "model = \"gpt-5\"\n" || !strings.Contains(out, "deleted the Codex profile file") {
		t.Errorf("after y/second:free left:\n%s", out)
	}
	// one model: no profile file at all
	g.models = []string{"x/first"}
	out = connectAgain()
	if r.exists(filepath.Join(dir, "x-first.config.toml")) || r.exists(filepath.Join(dir, "z.config.toml")) || strings.Contains(out, "codex --profile") {
		t.Errorf("one model:\n%s", out)
	}
	// several again, then disconnect removes exactly Ambit's files
	g.models = []string{"x/first", "z"}
	connectAgain()
	r.mustRun("disconnect", "codex", "--yes")
	if r.exists(filepath.Join(dir, "x-first.config.toml")) || r.exists(filepath.Join(dir, "z.config.toml")) || r.readFile(own) != "model = \"gpt-5\"\n" || r.readFile(config) != "approval_policy = \"never\"\n" {
		t.Errorf("after disconnect: %s", r.readFile(config))
	}
}

// A profile file that the person wrote with the same name is a conflict, and --force replaces it (the old file is kept
// in the backup); a file of Ambit's that the person edited stays at disconnect.
func TestConnectCodexProfileFileConflicts(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	g.models = []string{"a", "b"}
	config := r.write(".codex/config.toml", "")
	mine := r.write(".codex/b.config.toml", "model = \"gpt-5\"\n")
	args := []string{"connect", "codex", "--url", g.URL, "--key-file", r.keyFile(), "--yes"}
	if code := r.run(args...); code == 0 || !strings.Contains(r.stdout.String()+r.stderr.String(), "b.config.toml exists and ambit did not write it") {
		t.Fatalf("a conflict was expected, code %d:\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if r.readFile(mine) != "model = \"gpt-5\"\n" || r.readFile(config) != "" || r.exists(filepath.Join(filepath.Dir(config), "a.config.toml")) {
		t.Fatal("a conflict changes nothing")
	}
	r.mustRun(append(args, "--force")...)
	if !strings.Contains(r.readFile(mine), `model = "b"`) || r.readFile(mine+".ambit.bak") != "model = \"gpt-5\"\n" {
		t.Fatalf("--force replaces the file and keeps the old one:\n%s", r.readFile(mine))
	}
	// the person edits Ambit's file; disconnect leaves it
	edited := r.readFile(mine) + "approval_policy = \"never\"\n"
	r.write(".codex/b.config.toml", edited)
	out := r.mustRun("disconnect", "codex", "--yes")
	if r.readFile(mine) != edited || !strings.Contains(out, "was changed after connect; left as it is") || r.exists(filepath.Join(filepath.Dir(config), "a.config.toml")) {
		t.Fatalf("disconnect:\n%s", out)
	}
}

// The backup of a file that --force replaced is the person's original: a later connect that writes the same file again
// keeps it, and a deleted profile file leaves no record that could make disconnect delete a file that the person saves later.
func TestConnectCodexProfileFileBackupAndRecords(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	config := r.write(".codex/config.toml", "")
	dir := filepath.Dir(config)
	personal := "model = \"mine\"\n"
	path := r.write(".codex/a-b.config.toml", personal)
	run := func(force bool, models ...string) {
		g.models = models
		args := []string{"connect", "codex", "--url", g.URL, "--key-file", r.keyFile(), "--yes", "--no-test"}
		if force {
			args = append(args, "--force")
		}
		r.mustRun(args...)
	}
	run(true, "z", "a/b")  // a/b is a-b.config.toml: the person's file is replaced, and kept as the backup
	run(false, "z", "a-b") // the same file again, for another model
	if r.readFile(path+".ambit.bak") != personal || !strings.Contains(r.readFile(path), `model = "a-b"`) {
		t.Fatalf("the backup must stay the person's original:\n%s", r.readFile(path+".ambit.bak"))
	}
	run(false, "z") // one model: the profile files are deleted
	if r.exists(path) || r.exists(filepath.Join(dir, "z.config.toml")) {
		t.Fatal("the files of Ambit are deleted")
	}
	again := "# Written by `ambit connect codex`; `ambit disconnect codex` removes it. Start Codex with it: codex --profile a-b\nmodel = \"a-b\"\nmodel_provider = \"ambit\"\n"
	r.write(".codex/a-b.config.toml", again) // the person saves the same text later
	r.mustRun("disconnect", "codex", "--yes")
	if r.readFile(path) != again {
		t.Fatal("disconnect must not delete a file that the person saved after Ambit deleted its own")
	}
}

// A repeated connect changes the list: models are added and taken out, and the person's own entries stay. It is
// no conflict, also when the person picked another of Ambit's models in the tool.
func TestConnectAgainChangesTheModels(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	conf := r.write(".config/kilo/kilo.jsonc", seedKilo)
	connectKilo := func(models ...string) string {
		args := []string{"connect", "kilocode", "--url", g.URL, "--key-file", r.keyFile(), "--yes", "--no-test"}
		for _, m := range models {
			args = append(args, "--model", m)
		}
		return r.mustRun(args...)
	}
	connectKilo("a")
	connectKilo("a", "b") // adds b
	c := r.readFile(conf)
	if !strings.Contains(c, `"b"`) || !strings.Contains(c, `"model": "ambit/a"`) {
		t.Fatalf("after adding b:\n%s", c)
	}
	// the person picks b in Kilo, which writes "model" into the file
	r.write(".config/kilo/kilo.jsonc", strings.Replace(c, `"model": "ambit/a"`, `"model": "ambit/b"`, 1))
	connectKilo("a", "b", "c") // no conflict; the pick stays
	c = r.readFile(conf)
	if !strings.Contains(c, `"model": "ambit/b"`) || !strings.Contains(c, `"c"`) {
		t.Fatalf("after the pick and adding c:\n%s", c)
	}
	connectKilo("c") // takes a and b out; the pick b is no longer an Ambit model, so ambit does not keep it
	if code := r.run("connect", "kilocode", "--url", g.URL, "--key-file", r.keyFile(), "--yes", "--no-test", "--model", "c"); code != 0 {
		t.Fatalf("second run with c: %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	c = r.readFile(conf)
	t.Logf("after c:\n%s", c)
	if strings.Contains(c, `"a":`) || strings.Contains(c, `"b":`) || !strings.Contains(c, `"c"`) {
		t.Fatalf("after taking a and b out:\n%s", c)
	}
	r.mustRun("disconnect", "kilocode", "--yes")
	if got := r.readFile(conf); strings.Contains(got, "ambit") {
		t.Fatalf("disconnect left Ambit's entries:\n%s", got)
	}
}

func TestConnectModelErrors(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	// --dry-run asks for no key, so it cannot read the list
	if code := r.run("connect", "pi", "--url", g.URL, "--dry-run"); code != 2 || !strings.Contains(r.stderr.String()+r.stdout.String(), "is required with --dry-run") {
		t.Fatalf("dry-run without --model: %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	if code := r.run("connect", "pi", "--url", g.URL, "--model", "", "--key-file", r.keyFile(), "--yes"); code != 2 {
		t.Fatalf("empty --model: %d", code)
	}
	// a key that may use no model: nothing is written
	pi := filepath.Join(r.home, ".pi", "agent", "models.json")
	if code := r.run("connect", "pi", "--url", g.URL, "--key-file", r.keyFile(), "--yes"); code != 1 || !strings.Contains(r.stderr.String()+r.stdout.String(), "the gateway lists no model for this key") || r.exists(pi) {
		t.Fatalf("empty list: %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	// a refused key
	g.status = 403
	if code := r.run("connect", "pi", "--url", g.URL, "--key-file", r.keyFile(), "--yes"); code != 1 || !strings.Contains(r.stderr.String()+r.stdout.String(), "the key was refused") || r.exists(pi) {
		t.Fatalf("refused key: %d\n%s%s", code, r.stdout.String(), r.stderr.String())
	}
	st, _ := connect.LoadState(r.statePath)
	if len(st.Tools) != 0 {
		t.Fatalf("a failed model list changed the state: %+v", st)
	}
}

// Cursor takes no key and writes nothing: each model is a value to type.
func TestConnectCursorSeveralModels(t *testing.T) {
	g, r := newGateway(t), newRig(t)
	out := r.mustRun("connect", "cursor", "--url", g.URL, "--model", "a", "--model", "b")
	if !strings.Contains(out, "Model name: a") || !strings.Contains(out, "Model name: b") {
		t.Fatalf("output:\n%s", out)
	}
}

// The model the person had before Ambit comes back at disconnect, also after the person picked one of Ambit's models
// and a refresh kept it or replaced it (Codex review of #516).
func TestConnectRefreshKeepsTheOriginalModelUndoable(t *testing.T) {
	for _, tc := range []struct {
		name    string
		refresh []string // models of the refresh; the person picked "b"
	}{{"pick kept", []string{"a", "b", "c"}}, {"pick replaced", []string{"c"}}} {
		t.Run(tc.name, func(t *testing.T) {
			g, r := newGateway(t), newRig(t)
			seed := strings.Replace(seedKilo, "\n}", ",\n  \"model\": \"openai/original\"\n}", 1)
			conf := r.write(".config/kilo/kilo.jsonc", seed)
			run := func(models ...string) {
				args := []string{"connect", "kilocode", "--url", g.URL, "--key-file", r.keyFile(), "--yes", "--no-test", "--force"}
				for _, m := range models {
					args = append(args, "--model", m)
				}
				r.mustRun(args...)
			}
			run("a", "b")
			c := r.readFile(conf)
			r.write(".config/kilo/kilo.jsonc", strings.Replace(c, `"model": "ambit/a"`, `"model": "ambit/b"`, 1))
			run(tc.refresh...)
			r.mustRun("disconnect", "kilocode", "--yes")
			if got := r.readFile(conf); !strings.Contains(got, `"model": "openai/original"`) || strings.Contains(got, "ambit/") {
				t.Fatalf("disconnect did not give back the original model:\n%s", got)
			}
		})
	}
}

// The command that the conflict message prints is for the shell the person types in (#547).
func TestModelArgsForTheShell(t *testing.T) {
	for _, c := range []struct {
		sh   connect.Shell
		want string
	}{
		{connect.Zsh, ` --model '=x' --model 'it'\''s'`},
		{connect.Fish, ` --model '=x' --model 'it\'s'`},
		{connect.PowerShell, ` --model '=x' --model 'it''s'`},
	} {
		if got := modelArgs([]string{"=x", "it's"}, false, c.sh); got != c.want {
			t.Errorf("%s: got %s, want %s", c.sh, got, c.want)
		}
	}
}

func TestModelArgsQuoteAndOmitListed(t *testing.T) {
	if got := modelArgs([]string{"google/gemma-4-31b-it:free", "my model; rm x"}, false, connect.Zsh); got != " --model google/gemma-4-31b-it:free --model 'my model; rm x'" {
		t.Errorf("got %q", got)
	}
	if got := modelArgs([]string{"a", "b"}, true, connect.Zsh); got != "" {
		t.Errorf("models read from the gateway must give no flags: %q", got)
	}
}

// The shell of the person: $SHELL when it names bash, zsh or fish (Git Bash on Windows sets it), else PowerShell on Windows.
func TestTypedShell(t *testing.T) {
	for _, c := range []struct {
		goos, shell string
		want        connect.Shell
	}{
		{"linux", "/bin/zsh", connect.Zsh},
		{"darwin", "/opt/homebrew/bin/fish", connect.Fish},
		{"windows", "", connect.PowerShell},
		{"windows", "/usr/bin/bash", connect.Bash},
		{"linux", "", connect.NoShell},
	} {
		d := &connectDeps{GOOS: c.goos, Getenv: func(string) string { return c.shell }}
		if got := typedShell(d); got != c.want {
			t.Errorf("%s %q: got %q, want %q", c.goos, c.shell, got, c.want)
		}
	}
}
