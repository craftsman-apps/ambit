package connect

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// The same table is in web/scripts/tool-setup.test.mjs: the console and connect must name a profile alike.
var codexSlugCases = []struct{ id, name string }{
	{"gpt-5", "gpt-5"},
	{"nvidia/nemotron-3-super-120b-a12b:free", "nvidia-nemotron-3-super-120b-a12b-free"},
	{"GPT-4o Mini", "gpt-4o-mini"},
	{"z-ai/glm-5.3", "z-ai-glm-5-3"},
	{`we"ird\id # x`, "we-ird-id-x"},
	{"=eq", "eq"},
	{"é日本", "model"},
	{"a_b", "a-b"},
	{"NUL", "nul-profile"}, // Windows keeps these file names for devices
	{"com1", "com1-profile"},
	{"console", "console"},
	{strings.Repeat("abcdefghij", 6), strings.Repeat("abcdefghij", 4) + "abcdefgh"},
	{strings.Repeat("abcdefg-", 8), "abcdefg-abcdefg-abcdefg-abcdefg-abcdefg-abcdefg"},
}

func TestCodexProfileNames(t *testing.T) {
	plain := regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`) // a plain name: Codex refuses a dot, a slash and a colon
	for _, c := range codexSlugCases {
		ps := CodexProfiles([]string{c.id, "zz-other"})
		if len(ps) != 2 || ps[0].Name != c.name || ps[0].Model != c.id || !plain.MatchString(ps[0].Name) {
			t.Errorf("%q: got %+v, want name %q", c.id, ps, c.name)
		}
	}
}

func TestCodexProfilesOnlyForSeveralModels(t *testing.T) {
	if CodexProfiles(nil) != nil || CodexProfiles([]string{"a"}) != nil || CodexProfiles([]string{"a", "a"}) != nil {
		t.Fatal("one model is the default at the top level and needs no profile")
	}
	ps := CodexProfiles([]string{"b", "a", "b"})
	if len(ps) != 2 || ps[0].Model != "b" || ps[1].Model != "a" {
		t.Fatalf("the order of the models is kept, and a model twice gives one profile: %+v", ps)
	}
}

// Two models with the same name get -2, -3: in sorted order of the IDs, so that the same models always give the
// same names, whatever their order.
func TestCodexProfileNamesDoNotCollide(t *testing.T) {
	want := map[string]string{"a-b": "a-b", "a-b-2": "a-b-2", "a.b": "a-b-3", "a/b": "a-b-4"}
	ids := []string{"a/b", "a-b", "a-b-2", "a.b"}
	for _, order := range [][]string{ids, {"a.b", "a-b-2", "a-b", "a/b"}} {
		got := map[string]string{}
		seen := map[string]bool{}
		for _, p := range CodexProfiles(order) {
			got[p.Model] = p.Name
			if seen[p.Name] {
				t.Errorf("name %s twice", p.Name)
			}
			seen[p.Name] = true
		}
		for id, name := range want {
			if got[id] != name {
				t.Errorf("order %v: %q is %q, want %q", order, id, got[id], name)
			}
		}
	}
}

func TestCodexProfilePath(t *testing.T) {
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if got := CodexProfilePath(get(nil), "/home/a", "fast"); got != filepath.FromSlash("/home/a/.codex/fast.config.toml") {
		t.Fatal(got)
	}
	if got := CodexProfilePath(get(map[string]string{"CODEX_HOME": "/cx"}), "/home/a", "fast"); got != filepath.FromSlash("/cx/fast.config.toml") {
		t.Fatal(got)
	}
}

func profileInput(file string, exists bool, prev *FileRecord, force bool) Input {
	return Input{Path: "/home/a/.codex/fast.config.toml", File: []byte(file), Exists: exists, Model: "x/fast", Force: force, Prev: prev}
}

func TestPlanCodexProfileNewFile(t *testing.T) {
	p, err := PlanCodexProfile(profileInput("", false, nil, false), "fast")
	if err != nil || len(p.Conflicts) > 0 || p.Already {
		t.Fatalf("%v %+v", err, p)
	}
	want := "# Written by `ambit connect codex`; `ambit disconnect codex` removes it. Start Codex with it: codex --profile fast\nmodel = \"x/fast\"\nmodel_provider = \"ambit\"\n"
	if string(p.After) != want {
		t.Fatalf("got %q", p.After)
	}
	if !p.Record.Owned || p.Record.Path != "/home/a/.codex/fast.config.toml" || p.Record.SHA256 != FileSum([]byte(want)) || !p.Record.Created {
		t.Fatalf("%+v", p.Record)
	}
	var m map[string]string
	if _, err := toml.Decode(string(p.After), &m); err != nil || m["model"] != "x/fast" || m["model_provider"] != "ambit" {
		t.Fatalf("%v %v", err, m)
	}
}

// Model IDs are data: a quote, a backslash, a newline, a tab and a raw DEL are escaped, and the file reads back as the ID.
func TestPlanCodexProfileEscapesTheModelID(t *testing.T) {
	for _, id := range []string{`we"ird\id # x`, "tab\tid\nnew", "\u007f", "é日本", "[x]"} {
		in := profileInput("", false, nil, false)
		in.Model = id
		p, err := PlanCodexProfile(in, "fast")
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]string
		if _, err := toml.Decode(string(p.After), &m); err != nil || m["model"] != id {
			t.Errorf("%q: %v %q\n%s", id, err, m["model"], p.After)
		}
	}
}

func TestPlanCodexProfileOursIsUpdatedWithoutAConflict(t *testing.T) {
	first, _ := PlanCodexProfile(profileInput("", false, nil, false), "fast")
	// the same file again: nothing to do
	again, err := PlanCodexProfile(profileInput(string(first.After), true, &first.Record, false), "fast")
	if err != nil || !again.Already || len(again.Conflicts) > 0 {
		t.Fatalf("%v %+v", err, again)
	}
	// another model for the same name: Ambit's own file is replaced
	in := profileInput(string(first.After), true, &first.Record, false)
	in.Model = "y/other"
	p, err := PlanCodexProfile(in, "fast")
	if err != nil || len(p.Conflicts) > 0 || !strings.Contains(string(p.After), `model = "y/other"`) {
		t.Fatalf("%v %+v", err, p)
	}
}

func TestPlanCodexProfileAFileThatIsNotOursIsAConflict(t *testing.T) {
	mine := "model = \"gpt-5\"\nmodel_provider = \"openai\"\n"
	p, err := PlanCodexProfile(profileInput(mine, true, nil, false), "fast")
	if err != nil || len(p.Conflicts) != 1 {
		t.Fatalf("%v %+v", err, p)
	}
	c := p.Conflicts[0].String()
	if !strings.Contains(c, "fast.config.toml exists and ambit did not write it") || strings.Contains(c, "gpt-5") {
		t.Fatalf("the conflict names the file and never a value: %s", c)
	}
	// --force replaces it; the old file is kept in the backup that WriteAll makes
	f, err := PlanCodexProfile(profileInput(mine, true, nil, true), "fast")
	if err != nil || !strings.Contains(string(f.After), `model = "x/fast"`) || f.Record.Created {
		t.Fatalf("%v %+v", err, f)
	}
	// a file of ours that the person edited since is theirs now
	first, _ := PlanCodexProfile(profileInput("", false, nil, false), "fast")
	// a file with the same bytes that the person saved is theirs too: a disconnect must not delete it
	same, err := PlanCodexProfile(profileInput(string(first.After), true, nil, false), "fast")
	if err != nil || len(same.Conflicts) != 1 || same.Already {
		t.Fatalf("%v %+v", err, same)
	}
	edited := string(first.After) + "approval_policy = \"never\"\n"
	e, err := PlanCodexProfile(profileInput(edited, true, &first.Record, false), "fast")
	if err != nil || len(e.Conflicts) != 1 {
		t.Fatalf("%v %+v", err, e)
	}
}

func TestUnplanOwnedFile(t *testing.T) {
	first, _ := PlanCodexProfile(profileInput("", false, nil, false), "fast")
	rec := first.Record
	rec.Dirs = []string{"/home/a/.codex"}
	d := UnplanOwnedFile(rec, first.After, true)
	if !d.Delete || len(d.Notes) != 0 || !slices.Equal(d.RemoveDirs, rec.Dirs) {
		t.Fatalf("an unchanged file of ours goes: %+v", d)
	}
	d = UnplanOwnedFile(rec, append(slices.Clone(first.After), "x = 1\n"...), true)
	if d.Delete || len(d.Notes) != 1 || !strings.Contains(d.Notes[0], "was changed after connect; left as it is") {
		t.Fatalf("a file the person changed stays, with a note: %+v", d)
	}
	if d := UnplanOwnedFile(rec, nil, false); d.Delete || len(d.Notes) != 0 {
		t.Fatalf("a file that is gone is no error: %+v", d)
	}
	rec.Backup = rec.Path + ".ambit.bak"
	if d := UnplanOwnedFile(rec, first.After, true); !d.Delete || len(d.Notes) != 1 || !strings.Contains(d.Notes[0], rec.Backup) {
		t.Fatalf("a replaced file is in the backup: %+v", d)
	}
}

// Codex 0.134.0 and later refuses codex --profile <name> while config.toml has [profiles.<name>]: connect says so.
func TestPlanCodexWarnsAboutAnOldProfileTableWithTheName(t *testing.T) {
	in := Input{Path: "/h/.codex/config.toml", File: []byte("[profiles.fast]\nmodel = \"x\"\n[profiles.other]\nmodel = \"y\"\n"), Exists: true, URL: "https://llm.example.com",
		Model: "fast", Models: []string{"fast", "slow"}, AmbitPath: "/bin/ambit", Getenv: func(string) string { return "" }}
	p, err := PlanCodex(in)
	if err != nil || len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "[profiles.fast]") || !strings.Contains(p.Warnings[0], "fast.config.toml") {
		t.Fatalf("%v %+v", err, p)
	}
	in.Models = []string{"fast"} // one model: no profile file, so no clash
	if p, _ := PlanCodex(in); len(p.Warnings) != 0 {
		t.Fatalf("%+v", p.Warnings)
	}
}

func TestCodexModelIDIsEscapedInConfigToml(t *testing.T) {
	for _, id := range []string{`we"ird\id # x`, "tab\tid\nnew", "\u007f"} {
		p, err := PlanCodex(Input{Path: "/h/.codex/config.toml", URL: "https://llm.example.com", Model: id, AmbitPath: "/bin/ambit", Getenv: func(string) string { return "" }})
		if err != nil {
			t.Fatal(err)
		}
		var m struct{ Model string }
		if _, err := toml.Decode(string(p.After), &m); err != nil || m.Model != id {
			t.Errorf("%q: %v %q\n%s", id, err, m.Model, p.After)
		}
	}
}

// The console's Codex tab (web/src/lib/tool-setup.ts) says the same as connect about the profiles, so the two cannot
// drift: the note, the file text, the name rule and the command.
func TestCodexTextsMatchTheConsole(t *testing.T) {
	b, err := os.ReadFile("../../../web/src/lib/tool-setup.ts")
	if err != nil {
		t.Skip("web/src/lib/tool-setup.ts is not here:", err)
	}
	src := string(b)
	note := strings.ReplaceAll(CodexProfilesNote("MODEL"), "MODEL", "${m}")
	if !strings.Contains(src, note) {
		t.Errorf("the note is not in tool-setup.ts: %s", note)
	}
	file := string(CodexProfileFile("NAME", "ID"))
	header, rest, _ := strings.Cut(file, "\n")
	if prefix, _, _ := strings.Cut(header, "NAME"); !strings.Contains(src, `"`+prefix+`"`) {
		t.Errorf("the file header is not in tool-setup.ts: %s", prefix)
	}
	for _, line := range strings.Split(strings.TrimSpace(rest), "\n") {
		if line = strings.Replace(line, `"ID"`, "${quotedStr(id)}", 1); !strings.Contains(src, line) {
			t.Errorf("tool-setup.ts does not have the file line %s", line)
		}
	}
	if !strings.Contains(src, "codex --profile ${name}") || CodexProfileCommand("NAME") != "codex --profile NAME" {
		t.Error("the command differs")
	}
}
