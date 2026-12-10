package capture

import (
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/klauspost/compress/zstd"
)

type fakeKeys struct {
	priv   map[string]*ecdh.PrivateKey // by window
	salt   []byte
	erased map[string]bool
}

func (k fakeKeys) PublicKey(window, _ string) (*ecdh.PublicKey, bool) {
	p, ok := k.priv[window]
	if !ok {
		return nil, false
	}
	return p.PublicKey(), true
}
func (k fakeKeys) Salt() []byte         { return k.salt }
func (k fakeKeys) Erased(h string) bool { return k.erased[h] }

type masker func(string) (string, int, error)

func (m masker) Mask(_ context.Context, s string) (string, int, error) { return m(s) }

func newProc(t *testing.T, windows ...string) (*Processor, fakeKeys) {
	t.Helper()
	keys := fakeKeys{priv: map[string]*ecdh.PrivateKey{}, salt: []byte("install-salt-0123456789")}
	for _, w := range windows {
		keys.priv[w] = keyPair(t)
	}
	return &Processor{Masker: Both{Personal: masker(func(s string) (string, int, error) {
		return strings.ReplaceAll(s, "user01@acme.com", "<EMAIL>"), strings.Count(s, "user01@acme.com"), nil
	})}, Keys: keys, Now: func() time.Time { return t0 }, MaxItem: 256 * 1024}, keys
}

func win(name string, retention time.Duration) *v1.CaptureWindow {
	w := mwindow(name, v1.CaptureScope{People: []string{"user01@acme.com"}})
	w.Spec.Retention.Duration = retention
	return &w
}

func open(t *testing.T, keys fakeKeys, r Row) string {
	t.Helper()
	plain, err := Open(keys.priv[r.Window], Where{Window: r.Window, SubjectHash: r.SubjectHash, Step: r.StepID, Part: r.Part, Message: r.MsgHash, Seq: r.Seq}, r.Sealed)
	if err != nil {
		t.Fatal(err)
	}
	dec, _ := zstd.NewReader(nil)
	out, err := dec.DecodeAll(plain, nil)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestProcessMasksSealsAndStoresNothingInPlain(t *testing.T) {
	p, keys := newProc(t, "w1")
	c := mcall(nil)
	c.Fields = []Field{{Part: PartAnswer, Text: `"Mail user01@acme.com the key AKIAIOSFODNN7EXAMPLE"`}}
	res := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour)})
	if len(res.Rows) != 1 {
		t.Fatalf("rows = %d", len(res.Rows))
	}
	r := res.Rows[0]
	if strings.Contains(string(r.Sealed), "AKIA") || strings.Contains(r.SubjectHash, "user01") {
		t.Fatal("plain text or the email is in the row")
	}
	if got := open(t, keys, r); got != `"Mail <EMAIL> the key <CLOUD_ACCESS_KEY>"` || r.Masked != 2 {
		t.Fatalf("stored %q, masked %d", got, r.Masked)
	}
	if !r.ExpiresAt.Equal(t0.Add(time.Hour)) || r.Part != PartAnswer || r.StepID != c.SpanID {
		t.Fatalf("row = %+v", r)
	}
}

func TestProcessMaskingFailureStoresNothing(t *testing.T) {
	p, _ := newProc(t, "w1")
	p.Masker = masker(func(string) (string, int, error) { return "", 0, errors.New("presidio timeout") })
	c := mcall(nil)
	c.Fields = []Field{{Part: PartAnswer, Text: `"secret plan"`}, {Part: PartPrompt, Text: `[{"role":"user","content":"hi"}]`}}
	res := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour)})
	if res.Failed != 2 || len(res.Rows) != 2 {
		t.Fatalf("failed %d rows %d", res.Failed, len(res.Rows))
	}
	for _, r := range res.Rows {
		if r.Note != NoteMaskingFailed || len(r.Sealed) != 0 || r.PlainBytes != 0 {
			t.Fatalf("row = %+v", r)
		}
	}
}

func TestProcessNewMessagesOnly(t *testing.T) {
	p, keys := newProc(t, "w1")
	var msgs []string
	for i := 0; i < 40; i++ {
		msgs = append(msgs, fmt.Sprintf(`{"role":"user","content":"message number %d"}`, i))
	}
	prompt := "[" + strings.Join(msgs, ",") + "]"
	var stored, refs int
	var first []Row
	for call := 0; call < 5; call++ {
		c := mcall(func(c *Call) { c.SpanID = fmt.Sprintf("00000000000000%02x", call+1) })
		c.Fields = []Field{{Part: PartPrompt, Text: prompt}}
		res := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour)})
		p.Commit(res.Rows) // as the writer does after ClickHouse took the rows
		if len(res.Rows) != 40 {
			t.Fatalf("call %d: rows = %d", call, len(res.Rows))
		}
		for _, r := range res.Rows {
			if r.Note == NoteReference {
				refs++
				if len(r.Sealed) != 0 || r.MsgHash == "" {
					t.Fatalf("reference = %+v", r)
				}
			} else {
				stored++
			}
		}
		if call == 0 {
			first = res.Rows
		}
	}
	if stored != 40 || refs != 160 {
		t.Fatalf("stored %d, references %d; want 40 and 160", stored, refs)
	}
	if got := open(t, keys, first[7]); got != msgs[7] {
		t.Fatalf("message 7 = %q", got)
	}
}

func TestProcessReferenceNeverOutlivesItsMessage(t *testing.T) {
	p, _ := newProc(t, "w1", "w2")
	c := mcall(nil)
	c.Fields = []Field{{Part: PartPrompt, Text: `[{"role":"user","content":"same"}]`}}
	short := win("w1", time.Hour)
	p.Commit(p.Process(context.Background(), c, []*v1.CaptureWindow{short}).Rows)
	// The same message in the same window, asked to be kept 30 days: the reference ends with the message.
	long := win("w1", 30*24*time.Hour)
	res := p.Process(context.Background(), c, []*v1.CaptureWindow{long})
	if r := res.Rows[0]; r.Note != NoteReference || !r.ExpiresAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("row = %+v", r)
	}
	// After the message expired, the next prompt stores it again.
	p.Now = func() time.Time { return t0.Add(2 * time.Hour) }
	if r := p.Process(context.Background(), c, []*v1.CaptureWindow{short}).Rows[0]; r.Note != "" || len(r.Sealed) == 0 {
		t.Fatalf("row = %+v", r)
	}
	// Another window and another subject do not share messages.
	p.Now = func() time.Time { return t0 }
	if r := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w2", time.Hour)}).Rows[0]; r.Note != "" {
		t.Fatalf("other window: %+v", r)
	}
	other := mcall(func(c *Call) { c.Email = "user02@acme.com" })
	other.Fields = c.Fields
	if r := p.Process(context.Background(), other, []*v1.CaptureWindow{short}).Rows[0]; r.Note != "" {
		t.Fatalf("other subject: %+v", r)
	}
}

// A message is known only after its row was written: a failed write leaves nothing for a reference to point to.
func TestProcessReferencesOnlyWrittenMessages(t *testing.T) {
	p, _ := newProc(t, "w1")
	c := mcall(nil)
	c.Fields = []Field{{Part: PartPrompt, Text: `[{"role":"user","content":"x"}]`}}
	first := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour)}) // not committed: the write failed
	if r := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour)}).Rows[0]; r.Note != "" || len(r.Sealed) == 0 {
		t.Fatalf("a reference to a message that was never written: %+v", r)
	}
	p.Commit(first.Rows)
	if r := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour)}).Rows[0]; r.Note != NoteReference {
		t.Fatalf("row = %+v", r)
	}
	// A row without content (no key, masking failed) is never a source for references.
	p2, _ := newProc(t, "w1")
	p2.Commit([]Row{{Window: "w1", SubjectHash: "aa", MsgHash: "bb", Note: NoteMaskingFailed, ExpiresAt: t0.Add(time.Hour)}})
	if len(p2.seen) != 0 {
		t.Fatal("a row without content became a source")
	}
}

func TestProcessCutsAtMaxItemBytes(t *testing.T) {
	p, keys := newProc(t, "w1")
	for name, c := range map[string]struct {
		text    string
		wantCut bool
		wantLen int
	}{
		"exact":          {`"` + strings.Repeat("a", 256*1024-2) + `"`, false, 256 * 1024},
		"one byte over":  {`"` + strings.Repeat("a", 256*1024-1) + `"`, true, 256 * 1024},
		"multibyte edge": {`"` + strings.Repeat("가", 100000) + `"`, true, 0}, // 3 bytes each: the cut must not split a character
		// Review F7: more bytes than the limit but fewer characters than the limit. The gateway's cut is not reached; ours is.
		"150,000 CJK characters": {`"` + strings.Repeat("你", 150000) + `"`, true, 0},
	} {
		call := mcall(nil)
		call.Fields = []Field{{Part: PartAnswer, Text: c.text}}
		r := p.Process(context.Background(), call, []*v1.CaptureWindow{win("w1", time.Hour)}).Rows[0]
		got := open(t, keys, r)
		// At a cut the unfinished word is removed too (up to 4,096 bytes), so the text may be a little shorter than the limit.
		if r.Cut != c.wantCut || (c.wantLen > 0 && (len(got) > c.wantLen || (c.wantCut && len(got) < c.wantLen-4096) || (!c.wantCut && len(got) != c.wantLen))) || len(got) > 256*1024 || !validUTF8(got) {
			t.Errorf("%s: cut %v, stored %d bytes", name, r.Cut, len(got))
		}
	}
}

func validUTF8(s string) bool {
	return json.Valid([]byte(`"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`))
}

func TestProcessMarksWhatTheGatewayCut(t *testing.T) {
	p, _ := newProc(t, "w1")
	c := mcall(nil)
	c.Fields = []Field{{Part: PartResult, Text: `"abc`, Size: 10485835}}
	if r := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour)}).Rows[0]; !r.Cut {
		t.Fatalf("row = %+v", r)
	}
}

func TestProcessNoKeyStoresNoContent(t *testing.T) {
	p, _ := newProc(t, "w1")
	c := mcall(nil)
	c.Fields = []Field{{Part: PartAnswer, Text: `"x"`}}
	res := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour), win("w9", time.Hour)})
	if len(res.Rows) != 2 || res.Rows[0].Note != "" || res.Rows[1].Note != NoteNoKey || len(res.Rows[1].Sealed) != 0 {
		t.Fatalf("rows = %+v", res.Rows)
	}
}

func TestProcessOneSealedCopyPerWindowEachWithItsOwnKey(t *testing.T) {
	p, keys := newProc(t, "w1", "w2")
	c := mcall(nil)
	c.Fields = []Field{{Part: PartAnswer, Text: `"for both"`}}
	res := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour), win("w2", time.Hour)})
	if len(res.Rows) != 2 || res.Rows[0].Window == res.Rows[1].Window {
		t.Fatalf("rows = %+v", res.Rows)
	}
	for _, r := range res.Rows {
		if open(t, keys, r) != `"for both"` {
			t.Fatal("cannot open")
		}
		other := r
		other.Window = map[string]string{"w1": "w2", "w2": "w1"}[r.Window]
		if _, err := Open(keys.priv[other.Window], Where{Window: r.Window, SubjectHash: r.SubjectHash, Step: r.StepID, Part: r.Part}, r.Sealed); err == nil {
			t.Fatal("a window's key opened another window's text")
		}
	}
}

func TestProcessStoresNothingOfAnErasedSubject(t *testing.T) {
	p, keys := newProc(t, "w1")
	keys.erased = map[string]bool{SubjectHash(keys.salt, "user01@acme.com"): true}
	p.Keys = keys
	c := mcall(nil)
	c.Fields = []Field{{Part: PartAnswer, Text: `"x"`}}
	if res := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour)}); res.Dropped != Erased || len(res.Rows) != 0 {
		t.Fatalf("res = %+v", res)
	}
}

func TestProcessNeedsTheInstallSalt(t *testing.T) {
	p, keys := newProc(t, "w1")
	for _, salt := range [][]byte{nil, []byte("short")} {
		keys.salt = salt
		p.Keys = keys
		c := mcall(nil)
		c.Fields = []Field{{Part: PartAnswer, Text: `"x"`}}
		if res := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour)}); res.Dropped != NoSalt || len(res.Rows) != 0 {
			t.Fatalf("salt %q: res = %+v", salt, res)
		}
	}
}

// The gateway cut the text in the middle of a key: the half that is left matches no pattern, so the unfinished word is removed.
func TestProcessRemovesTheUnfinishedWordAtACut(t *testing.T) {
	p, keys := newProc(t, "w1")
	c := mcall(nil)
	c.Fields = []Field{{Part: PartAnswer, Text: `"token is ambit_9fK2pQ7xLm3Vb8T`, Size: 1 << 20}}
	r := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour)}).Rows[0]
	if got := open(t, keys, r); strings.Contains(got, "ambit_") || got != `"token is ` || !r.Cut {
		t.Fatalf("stored %q", got)
	}
}

func TestProcessSealsTheSequenceNumber(t *testing.T) {
	p, keys := newProc(t, "w1")
	c := mcall(nil)
	c.Fields = []Field{{Part: PartPrompt, Text: `[{"role":"user","content":"a"},{"role":"user","content":"b"}]`}}
	rows := p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour)}).Rows
	moved := rows[1]
	moved.Seq = 0
	if _, err := Open(keys.priv["w1"], Where{Window: moved.Window, SubjectHash: moved.SubjectHash, Step: moved.StepID, Part: moved.Part, Message: moved.MsgHash, Seq: moved.Seq}, moved.Sealed); err == nil {
		t.Fatal("a row with a changed place in the prompt still opens")
	}
}

// Review L2: msg_hash is stored in clear. It is keyed with a random key of the process, so the hash of a known text cannot be computed
// by a reader of the table, and a second process makes another hash for the same text.
func TestMessageHashIsKeyed(t *testing.T) {
	hashOf := func(p *Processor) string {
		c := mcall(nil)
		c.Fields = []Field{{Part: PartPrompt, Text: `[{"role":"system","content":"You are a helpful assistant."}]`}}
		return p.Process(context.Background(), c, []*v1.CaptureWindow{win("w1", time.Hour)}).Rows[0].MsgHash
	}
	p1, _ := newProc(t, "w1")
	p2, _ := newProc(t, "w1")
	a, b := hashOf(p1), hashOf(p2)
	plain := sha256.Sum256([]byte(`{"role":"system","content":"You are a helpful assistant."}`))
	if a == "" || a == b || a == hex.EncodeToString(plain[:16]) {
		t.Fatalf("hashes %q %q", a, b)
	}
	if hashOf(p1) != a {
		t.Error("the same process made two hashes for one text")
	}
}
