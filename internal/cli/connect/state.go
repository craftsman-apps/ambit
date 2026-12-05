package connect

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// State is the file connect.json: what Ambit wrote, so disconnect removes exactly that. It never holds a secret.
type State struct {
	Version     int                   `json:"version"`
	CursorShown bool                  `json:"cursorShown"`
	Keys        map[string]KeyRecord  `json:"keys"`
	Tools       map[string]ToolRecord `json:"tools"`
}

// KeyRecord says where the key of a gateway address is stored, and where to revoke it.
type KeyRecord struct {
	Store      string `json:"store"` // StoreKeychain or StoreFile
	ConsoleURL string `json:"consoleURL,omitempty"`
	// Set means ambit key set stored the key for a helper: only disconnect --all deletes it, not the last tool.
	Set bool `json:"set,omitempty"`
}

type ToolRecord struct {
	URL   string       `json:"url"`
	Files []FileRecord `json:"files"`
	// Pending means connect saved the plan before it stored the key and wrote the files, and did not finish. The
	// files and the key may or may not exist; disconnect removes whatever is there.
	Pending bool `json:"pending,omitempty"`
}

// FileRecord is one config file a tool's connect wrote. Entries is for JSON files, Blocks for text files.
type FileRecord struct {
	Path    string        `json:"path"`
	Created bool          `json:"created,omitempty"` // connect made the file (and Dirs lists the directories it made)
	Dirs    []string      `json:"dirs,omitempty"`
	Backup  string        `json:"backup,omitempty"`
	Entries []Entry       `json:"entries,omitempty"`
	Blocks  []BlockRecord `json:"blocks,omitempty"`
	Wrote   []string      `json:"wrote,omitempty"` // the body of each block as connect wrote it, same order as Blocks
	// Seed is what a file held that existed but was empty (white space only): disconnect writes it back.
	Seed *string `json:"seed,omitempty"`
	// RemovedSecrets are JSON pointers connect removed with --force because they held a secret. The value is
	// not recorded (the state file never holds a secret); it stays in the backup only.
	RemovedSecrets []string `json:"removedSecrets,omitempty"`
	// Secret marks a file that holds the key (the Claude Desktop header file). Its content is never recorded or
	// printed; SHA256 is the hash of what connect wrote, so disconnect deletes only that.
	Secret bool   `json:"secret,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	// Owned marks a whole file that only Ambit wrote and that holds no secret (a Codex profile file). SHA256 is the
	// hash of what connect wrote, so disconnect deletes the file only while it is unchanged.
	Owned bool `json:"owned,omitempty"`
	// Earlier is the record this one replaced. Only a pending record has it: if connect stopped before it wrote the
	// file, the file still matches Earlier and disconnect (or the next connect) works from that.
	Earlier *FileRecord `json:"earlier,omitempty"`
}

// Entry is one JSON member Ambit wrote. Wrote and Previous are JSON texts; Previous nil means the member did not
// exist. Inserted is the exact bytes added to the file, which lets disconnect restore the original bytes.
type Entry struct {
	Pointer          string  `json:"pointer"`
	Wrote            string  `json:"wrote"`
	Previous         *string `json:"previous"`
	CreatedContainer bool    `json:"createdContainer,omitempty"`
	Inserted         string  `json:"inserted,omitempty"`
}

func NewState() *State {
	return &State{Version: 1, Keys: map[string]KeyRecord{}, Tools: map[string]ToolRecord{}}
}

func (s *State) SetKey(url string, k KeyRecord) { s.Keys[url] = k }

// UsesURL reports whether a tool other than except is connected to url.
func (s *State) UsesURL(url, except string) bool {
	for name, t := range s.Tools {
		if name != except && t.URL == url {
			return true
		}
	}
	return false
}

// DefaultStatePath is <os.UserConfigDir>/ambit/connect.json.
func DefaultStatePath() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "ambit", "connect.json"), nil
}

// LoadState reads the state file; a missing file is an empty state.
func LoadState(path string) (*State, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return NewState(), nil
	}
	if err != nil {
		return nil, err
	}
	s := NewState()
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	if s.Version > 1 {
		return nil, fmt.Errorf("%s was written by a newer ambit (version %d)", path, s.Version)
	}
	if s.Keys == nil {
		s.Keys = map[string]KeyRecord{}
	}
	if s.Tools == nil {
		s.Tools = map[string]ToolRecord{}
	}
	return s, nil
}

// Save writes the file atomically, readable by the current user only.
func (s *State) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(path, append(b, '\n'), 0o600)
}

// LockWait is how long LockState waits for another ambit.
var LockWait = 10 * time.Second

// LockState locks <path>.lock, so that two connect, disconnect or key set runs do not both load the state file and
// one of them overwrite the other's record. It waits up to LockWait. The lock is the operating system's (flock,
// LockFileEx): it ends with the process, also after Ctrl-C or a crash. The returned function releases it.
func LockState(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(LockWait)
	for {
		ok, err := TryLock(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if ok {
			return func() { f.Close() }, nil // closing the file releases the lock
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, fmt.Errorf("another ambit connect, disconnect or key set is running (it holds %s.lock); wait for it to finish", path)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
