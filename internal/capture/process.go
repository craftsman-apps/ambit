package capture

import (
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

// Keys gives the public keys that content is sealed to. ambit-capture holds public keys only.
type Keys interface {
	// PublicKey is the key for the content of one subject in one window. ok is false when there is none yet.
	PublicKey(window, subjectHash string) (key *ecdh.PublicKey, ok bool)
	// Salt makes the subject hash. The table then holds no email.
	Salt() []byte
	// Erased says that the person with this subject hash was erased: nothing of them is stored again (an in-flight call, a restart).
	Erased(subjectHash string) bool
}

// SubjectHash is the first 16 bytes of SHA-256(salt, subject), hex-encoded.
func SubjectHash(salt []byte, subject string) string {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte{0})
	h.Write([]byte(subject))
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// Processor turns a call into rows: mask, new messages only, cut, compress, seal. Unmasked text lives only in the memory of this call.
type Processor struct {
	Masker   Masker
	Keys     Keys
	Now      func() time.Time
	MaxItem  int // bytes of one text after masking
	zstd     *zstd.Encoder
	mu       sync.Mutex
	seen     map[seenKey]time.Time // a stored message and when its row expires
	MaxSeen  int
	initOnce sync.Once
}

type seenKey struct{ window, subject, msg string }

func (p *Processor) init() {
	p.initOnce.Do(func() {
		p.zstd, _ = zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedDefault))
		p.seen = map[seenKey]time.Time{}
		if p.Now == nil {
			p.Now = time.Now
		}
		if p.MaxSeen == 0 {
			p.MaxSeen = 200_000
		}
	})
}

// Result is what one call became.
type Result struct {
	Rows   []Row
	Failed int  // texts that were not stored because masking failed
	Erased bool // the subject was erased: nothing is stored
}

// Process makes the rows of call c for each window it belongs to. It never returns unmasked text, and a text that cannot be masked
// is not stored at all (a row says why).
func (p *Processor) Process(ctx context.Context, c Call, windows []*v1.CaptureWindow) Result {
	p.init()
	now := p.Now()
	var res Result
	subject := SubjectHash(p.Keys.Salt(), c.Subject())
	if p.Keys.Erased(subject) {
		res.Erased = true
		return res
	}
	masked := p.maskFields(ctx, c, &res) // once per call, whatever the number of windows
	for _, w := range windows {
		expires := now.Add(w.Spec.Retention.Duration)
		base := Row{TS: c.Start, Window: w.Name, SubjectHash: subject, StepID: c.SpanID, CallID: c.CallID, ExpiresAt: expires}
		pub, ok := p.Keys.PublicKey(w.Name, subject)
		if !ok {
			r := base
			r.Note = NoteNoKey
			res.Rows = append(res.Rows, r)
			continue
		}
		for _, m := range masked {
			res.Rows = append(res.Rows, p.rows(base, pub, m, expires)...)
		}
	}
	return res
}

// text is one masked text of a call, ready to be sealed for each window.
type text struct {
	part   string
	items  []item // a prompt has one item per message; the other parts have one
	failed bool
}

type item struct {
	body   []byte // masked and cut
	hash   string // of the masked message (prompt messages only)
	cut    bool
	places int
}

func (p *Processor) maskFields(ctx context.Context, c Call, res *Result) []text {
	var out []text
	for _, f := range c.Fields {
		t := text{part: f.Part}
		parts := []string{f.Text}
		if f.Part == PartPrompt {
			parts = splitMessages(f.Text)
		}
		for i, s := range parts {
			m, n, err := p.Masker.Mask(ctx, s)
			if err != nil {
				t.failed, t.items = true, nil
				res.Failed++
				break
			}
			body, cut := cutBytes([]byte(m), p.MaxItem)
			it := item{body: body, cut: cut || (f.Cut() && i == len(parts)-1), places: n}
			if f.Part == PartPrompt {
				sum := sha256.Sum256([]byte(m))
				it.hash = hex.EncodeToString(sum[:16])
			}
			t.items = append(t.items, it)
		}
		out = append(out, t)
	}
	return out
}

// splitMessages splits a prompt (a JSON list of messages) into its messages. A prompt that is not a complete list (the gateway cut it)
// is one text.
func splitMessages(s string) []string {
	var list []json.RawMessage
	if json.Unmarshal([]byte(s), &list) != nil || len(list) == 0 {
		return []string{s}
	}
	out := make([]string, len(list))
	for i, m := range list {
		out[i] = string(m)
	}
	return out
}

// cutBytes cuts at max bytes without splitting a UTF-8 character.
func cutBytes(b []byte, max int) ([]byte, bool) {
	if max <= 0 || len(b) <= max {
		return b, false
	}
	b = b[:max]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return b, true
}

func (p *Processor) rows(base Row, pub *ecdh.PublicKey, t text, expires time.Time) []Row {
	if t.failed {
		r := base
		r.Part, r.Note = t.part, NoteMaskingFailed
		return []Row{r}
	}
	var out []Row
	for i, it := range t.items {
		r := base
		r.Part, r.Seq, r.MsgHash = t.part, uint16(i), it.hash
		r.Cut, r.PlainBytes, r.Masked = it.cut, uint32(len(it.body)), uint16(it.places)
		if it.hash != "" {
			if until, ok := p.reference(base.Window, base.SubjectHash, it.hash, expires); ok {
				// The message is stored already for this window and subject: a reference, which lives as long as that message.
				r.Note, r.ExpiresAt = NoteReference, until
				out = append(out, r)
				continue
			}
		}
		compressed := p.zstd.EncodeAll(it.body, nil)
		sealed, err := Seal(pub, Where{Window: base.Window, SubjectHash: base.SubjectHash, Step: base.StepID, Part: t.part, Message: it.hash}, compressed)
		if err != nil {
			r.Part, r.Note, r.MsgHash, r.PlainBytes = t.part, NoteNoKey, "", 0
			out = append(out, r)
			continue
		}
		r.Sealed = sealed
		out = append(out, r)
		if it.hash != "" {
			p.remember(base.Window, base.SubjectHash, it.hash, expires)
		}
	}
	return out
}

// reference says whether a message is stored already; until is when that row expires (a reference never outlives it).
func (p *Processor) reference(window, subject, msg string, expires time.Time) (until time.Time, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	t, found := p.seen[seenKey{window, subject, msg}]
	if !found || !t.After(p.Now()) {
		return time.Time{}, false
	}
	if expires.Before(t) {
		t = expires
	}
	return t, true
}

func (p *Processor) remember(window, subject, msg string, expires time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.seen) >= p.MaxSeen {
		now := p.Now()
		for k, t := range p.seen {
			if !t.After(now) {
				delete(p.seen, k)
			}
		}
		if len(p.seen) >= p.MaxSeen { // full of live messages: forget all; the next prompts are stored again, which is safe
			p.seen = map[seenKey]time.Time{}
		}
	}
	p.seen[seenKey{window, subject, msg}] = expires
}

// Invalidate forgets the messages that are known to be stored. The server calls it when a write failed, so that no reference points to
// a message that never arrived.
func (p *Processor) Invalidate() {
	p.init()
	p.mu.Lock()
	p.seen = map[seenKey]time.Time{}
	p.mu.Unlock()
}
