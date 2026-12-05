package connect

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Codex reads a profile as the file $CODEX_HOME/<name>.config.toml, layered on top of config.toml: `codex --profile
// <name>` (Codex 0.134.0 and later; the [profiles] tables of older Codex are refused by new Codex). The name must be a
// plain name, so a model ID becomes a short name. Each profile file is Ambit's whole file: it is recorded with the hash of
// what connect wrote (FileRecord.Owned), and disconnect deletes it only while it is unchanged.

// CodexProfile is one profile: its name and its model.
type CodexProfile struct{ Name, Model string }

const codexProfileMaxName = 48

// codexProfileName is a plain name made from a model ID: lowercase letters and digits, joined by single dashes.
// ASCII only, so the console (tool-setup.ts, profileName) makes the same name.
func codexProfileName(id string) string {
	var b strings.Builder
	dash := true // no leading dash
	for i := 0; i < len(id); i++ {
		switch c := id[i]; {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteByte(c)
			dash = false
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c + 'a' - 'A')
			dash = false
		case !dash:
			b.WriteByte('-')
			dash = true
		}
	}
	name := b.String()
	if len(name) > codexProfileMaxName {
		name = name[:codexProfileMaxName]
	}
	if name = strings.TrimRight(name, "-"); name == "" {
		return "model"
	}
	if windowsReserved.MatchString(name) { // the file would be <name>.config.toml, which Windows cannot create for these
		return name + "-profile"
	}
	return name
}

// windowsReserved are the file names that Windows keeps for devices, also with an extension.
var windowsReserved = regexp.MustCompile(`^(con|prn|aux|nul|com[1-9]|lpt[1-9])$`)

// CodexProfiles are the profiles of the models: one for each model when there are several (the default too, so that
// every model starts the same way), none for one model, which config.toml already sets. A model twice counts once.
// Models with the same name get -2, -3, ... in the order of their IDs, so the same models always get the same names.
func CodexProfiles(models []string) []CodexProfile {
	var ids []string
	for _, id := range models {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) < 2 {
		return nil
	}
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	names := map[string]string{}
	taken := map[string]bool{}
	for _, id := range sorted {
		name := codexProfileName(id)
		for n := 2; taken[name]; n++ {
			name = fmt.Sprintf("%s-%d", codexProfileName(id), n)
		}
		taken[name], names[id] = true, name
	}
	out := make([]CodexProfile, len(ids))
	for i, id := range ids {
		out[i] = CodexProfile{names[id], id}
	}
	return out
}

// CodexProfilePath is $CODEX_HOME/<name>.config.toml, next to config.toml.
func CodexProfilePath(getenv func(string) string, home, name string) string {
	return filepath.Join(filepath.Dir(CodexConfigPath(getenv, home)), name+".config.toml")
}

// CodexProfileCommand starts Codex with the profile. A name is plain, so it needs no quoting.
func CodexProfileCommand(name string) string { return "codex --profile " + name }

// CodexProfileFile is the content of a profile file. The comment has only the name, never the model ID: an ID is data.
func CodexProfileFile(name, model string) []byte {
	return []byte("# Written by `ambit connect codex`; `ambit disconnect codex` removes it. Start Codex with it: " + CodexProfileCommand(name) +
		"\nmodel = " + quotedString(model) + "\nmodel_provider = \"ambit\"\n")
}

// CodexProfilesNote says how a person uses another model with Codex. The console's Codex tab has the same text (the
// test TestCodexTextsMatchTheConsole compares them).
func CodexProfilesNote(defaultModel string) string {
	return "Codex shows no model list for a custom provider, so there is one profile file for each model. To use another model, start Codex with its profile: codex --profile <profile name>. Plain codex uses the default model " + defaultModel + "."
}

// PlanCodexProfile plans the profile file in.Path for the model in.Model. A file that exists and that Ambit did not
// write, or that the person changed after connect, is a conflict; --force replaces it (the caller keeps the old file in
// <file>.ambit.bak).
func PlanCodexProfile(in Input, name string) (*Plan, error) {
	want := CodexProfileFile(name, in.Model)
	p := &Plan{Record: FileRecord{Path: in.Path, Owned: true, Created: !in.Exists, SHA256: FileSum(want)}}
	if in.Prev != nil {
		p.Record.Created, p.Record.Dirs, p.Record.Backup = in.Prev.Created, in.Prev.Dirs, in.Prev.Backup
	}
	switch {
	case !in.Exists:
	case in.Prev != nil && in.Prev.Owned && FileSum(in.File) == in.Prev.SHA256: // Ambit's own file, unchanged since
		p.Already = string(in.File) == string(want)
	default: // also a file with the same bytes: the person saved it, and a disconnect must not delete it
		why := "--force replaces it (the old file is kept in " + in.Path + ".ambit.bak)"
		p.Conflicts = append(p.Conflicts, Conflict{What: filepath.Base(in.Path) + " exists and ambit did not write it", Why: why})
		if !in.Force {
			return p, nil
		}
		p.Record.Created, p.Record.Dirs = false, nil
	}
	p.After = want
	return p, nil
}

// UnplanOwnedFile plans the disconnect of a profile file (rec.Owned): it is deleted only while it holds exactly what
// connect wrote; a file the person changed stays, with a note.
func UnplanOwnedFile(rec FileRecord, current []byte, exists bool) *Disconnected {
	r := &Disconnected{After: current}
	if !exists {
		return r
	}
	if FileSum(current) != rec.SHA256 {
		r.Notes, r.Left = append(r.Notes, rec.Path+" was changed after connect; left as it is"), 1
		return r
	}
	r.Delete, r.RemoveDirs = true, rec.Dirs
	if rec.Backup != "" {
		r.Notes = append(r.Notes, "the file that "+rec.Path+" replaced at connect is in "+rec.Backup)
	}
	return r
}
