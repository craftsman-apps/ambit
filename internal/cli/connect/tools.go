package connect

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/craftsman-apps/ambit/internal/cli/out"
)

// Tool names, as the user types them.
const (
	ClaudeCode = "claude-code"
	Codex      = "codex"
	OpenCode   = "opencode"
	Cursor     = "cursor"
	Hermes     = "hermes"
	KiloCode   = "kilocode"
	Pi         = "pi"
	// ClaudeDesktopMCP is Claude Desktop's MCP entry (mcp-remote with a header file), not its models.
	ClaudeDesktopMCP = "claude-desktop-mcp"
)

// Input is what planning a connect needs. The caller reads the file and the environment; planning changes nothing.
type Input struct {
	Path      string // the config file
	File      []byte // its content when Exists
	Exists    bool
	URL       string   // normalised
	Model     string   // the default model: Models[0]
	Models    []string // every model to write into a tool that needs a list (empty: only Model)
	AmbitPath string   // from BinEnv.Path
	GOOS      string
	Force     bool
	Getenv    func(string) string
	Prev      *FileRecord // what an earlier connect of this tool wrote to this file
	Shell     string      // the opencode wrapper: bash, zsh, fish or powershell
	KeyFile   string      // opencode 2 and Kilo Code: the file the provider reads the key from
	MCPURL    string      // hermes, kilocode, pi: the MCP gateway address (normalised), or empty for no MCP entry
}

// ModelIDs are the models a tool that needs a list gets: Models, else the one Model.
func (in Input) ModelIDs() []string {
	if len(in.Models) > 0 {
		return in.Models
	}
	return []string{in.Model}
}

// keepPicked takes out of sets the default-model entry (the key "model", or "defaultModel" in pi's settings) when
// the file already names one of Ambit's models there: the person picked it in the tool, and a new connect keeps the
// pick instead of reporting a conflict. prefix is "ambit/" where the value is provider/model, else "".
func keepPicked(d *Doc, sets []Set, prefix string, ids []string) []Set {
	for i, s := range sets {
		if len(s.Path) != 1 || (s.Path[0] != "model" && s.Path[0] != "defaultModel") {
			continue
		}
		raw, ok := d.Get(s.Path...)
		var cur string
		if !ok || json.Unmarshal([]byte(raw), &cur) != nil || !strings.HasPrefix(cur, prefix) || !slices.Contains(ids, strings.TrimPrefix(cur, prefix)) {
			continue
		}
		return slices.Delete(slices.Clone(sets), i, i+1)
	}
	return sets
}

// dropAmbitModel deletes a current "ambit/<model>" default model that a set is about to replace. It is Ambit's own
// value, not the person's, so Apply must insert the entry fresh: disconnect then removes it instead of restoring it.
func dropAmbitModel(d *Doc, sets []Set) {
	for _, s := range sets {
		if len(s.Path) != 1 || s.Path[0] != "model" {
			continue
		}
		if raw, ok := d.Get("model"); ok && isAmbitModel(raw) && !jsonEqual(raw, s.Value) {
			d.Delete("model")
		}
	}
}

func prevEntries(in Input) []Entry {
	if in.Prev == nil {
		return nil
	}
	return in.Prev.Entries
}

// lostModel returns the earlier record's entry for the default model at ptr when Remove left it in place (the person
// picked another model in the tool). Its Previous is the value from before Ambit, which the new record must keep, or
// disconnect could not give it back.
func lostModel(prev []Entry, left []string, ptr string) *Entry {
	if !slices.Contains(left, ptr) {
		return nil
	}
	for _, e := range prev {
		if e.Pointer == ptr {
			return &e
		}
	}
	return nil
}

// carryModel puts the value from before Ambit (lost.Previous) into the new record of the default model at ptr: into the
// entry Apply wrote, or, when a picked model was kept and nothing was written, into a new entry for the kept value.
func carryModel(entries []Entry, lost *Entry, ptr, kept string) []Entry {
	if lost == nil {
		return entries
	}
	for i := range entries {
		if entries[i].Pointer == ptr {
			entries[i].Previous = lost.Previous
			if lost.Previous != nil {
				entries[i].Inserted = ""
			}
			return entries
		}
	}
	if kept == "" {
		return entries
	}
	return append(entries, Entry{Pointer: ptr, Wrote: kept, Previous: lost.Previous})
}

// isAmbitModel reports whether raw (the JSON text of a current value) is "ambit/<model>": a model of Ambit's own
// provider in opencode and Kilo Code. Replacing it is no conflict.
func isAmbitModel(raw string) bool {
	var v string
	return json.Unmarshal([]byte(raw), &v) == nil && strings.HasPrefix(v, "ambit/")
}

// modelsMap is the JSON object of the models of an opencode-style provider: {"id":{"name":"id"},...}.
func modelsMap(ids []string) string {
	var b strings.Builder
	b.WriteString("{")
	for i, id := range ids {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(marshalString(id) + `:{"name":` + marshalString(id) + `}`)
	}
	return b.String() + "}"
}

// Plan is the result of planning a connect.
type Plan struct {
	After     []byte
	Record    FileRecord
	Conflicts []Conflict
	Warnings  []string
	Already   bool // the file holds Ambit's entries with these values already; After is File
}

// Conflict is an existing entry that Ambit did not write and that would be replaced or would defeat Ambit's.
type Conflict struct {
	What string // "env.ANTHROPIC_BASE_URL is https://other.example.com"
	Why  string
}

// Disconnected is the result of planning a disconnect of one file.
type Disconnected struct {
	After      []byte
	Delete     bool     // connect made the file and nothing else is in it
	RemoveDirs []string // directories connect made, to remove when empty
	Notes      []string // the `!` lines: entries left in place, secrets that were removed
	Left       int      // how many things connect wrote stay because they changed after connect (the record fits the file when 0)
}

func (c Conflict) String() string { return c.What + " — " + c.Why }

func trimSpace(b []byte) []byte   { return []byte(strings.TrimSpace(string(b))) }
func contains(s, sub string) bool { return strings.Contains(s, sub) }

// refuseSecondBackup stops a re-connect that would remove another secret while the backup of an earlier connect is
// the only place that holds a secret. The backup is kept as it is, so the new value would be in no file at all.
func refuseSecondBackup(in Input, removed []string) error {
	if in.Prev == nil || len(in.Prev.RemovedSecrets) == 0 || len(removed) == 0 {
		return nil
	}
	return &out.Error{What: "cannot remove " + dotted(removed[0]) + " from " + in.Path,
		Why:  "the backup " + in.Prev.Backup + " holds an earlier removed value, and ambit keeps one backup per file",
		Next: "copy the value you need out of the file and the backup, remove the entry from " + in.Path + " by hand, then run the command again",
		Code: out.ExitFailed}
}
