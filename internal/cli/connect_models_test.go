package cli

import (
	"path/filepath"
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
// read on. Codex shows no list at all.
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
	codex := r.write(".codex/config.toml", "")
	out = r.mustRun("connect", "codex", "--url", g.URL, "--yes")
	if c := r.readFile(codex); !strings.Contains(c, `model = "x/first"`) || strings.Contains(c, "y/second") || !strings.Contains(out, "codex -m <model ID>") {
		t.Errorf("codex:\n%s\noutput:\n%s", c, out)
	}
	hermes := r.write(".hermes/config.yaml", "")
	out = r.mustRun("connect", "hermes", "--url", g.URL, "--yes")
	if c := r.readFile(hermes); !strings.Contains(c, `default: "x/first"`) || strings.Contains(c, "y/second") || !strings.Contains(out, "Hermes Agent reads the model list from the gateway itself") {
		t.Errorf("hermes:\n%s\noutput:\n%s", c, out)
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

func TestModelArgsQuoteAndOmitListed(t *testing.T) {
	if got := modelArgs([]string{"google/gemma-4-31b-it:free", "my model; rm x"}, false); got != " --model google/gemma-4-31b-it:free --model 'my model; rm x'" {
		t.Errorf("got %q", got)
	}
	if got := modelArgs([]string{"a", "b"}, true); got != "" {
		t.Errorf("models read from the gateway must give no flags: %q", got)
	}
}
