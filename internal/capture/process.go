package capture

import (
	"context"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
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
	hashKey  []byte // random per process: msg_hash is stored in clear and must not let a reader test a guessed text
}

type seenKey struct{ window, subject, msg string }

func (p *Processor) init() {
	p.initOnce.Do(func() {
		p.zstd, _ = zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedDefault))
		p.seen = map[seenKey]time.Time{}
		p.hashKey = make([]byte, 32)
		if _, err := rand.Read(p.hashKey); err != nil {
			panic("capture: no random numbers: " + err.Error())
		}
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
	Failed int // texts that were not stored because masking failed
	// Dropped says why nothing was stored for the call at all (Erased, NoSalt); empty when rows were made.
	Dropped string
}

// Process makes the rows of call c for each window it belongs to. It never returns unmasked text, and a text that cannot be masked
// is not stored at all (a row says why).
func (p *Processor) Process(ctx context.Context, c Call, windows []*v1.CaptureWindow) Result {
	p.init()
	now := p.Now()
	var res Result
	salt := p.Keys.Salt()
	if len(salt) < 16 { // without the install salt the hash of an email can be guessed, and erasure markers would not match
		res.Dropped = NoSalt
		return res
	}
	subject := SubjectHash(salt, c.Subject())
	if p.Keys.Erased(subject) {
		res.Dropped = Erased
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
			if f.Cut() && i == len(parts)-1 {
				s = string(trimPartial([]byte(s))) // the gateway cut here: a secret may be cut in two, and half of it matches no pattern
			}
			m, n, err := maskText(ctx, p.Masker, s)
			if err != nil {
				t.failed, t.items = true, nil
				res.Failed++
				break
			}
			body, cut := cutBytes([]byte(m), p.MaxItem)
			if cut {
				body = trimPartial(body)
			}
			it := item{body: body, cut: cut || (f.Cut() && i == len(parts)-1), places: n}
			if f.Part == PartPrompt {
				mac := hmac.New(sha256.New, p.hashKey)
				mac.Write([]byte(m))
				it.hash = hex.EncodeToString(mac.Sum(nil)[:16])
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

// trimPartial removes the unfinished word at the end of a cut text (letters, digits and the characters of tokens, at most 4,096 of
// them): a key cut in the middle is not found by any pattern, so it must not stay.
func trimPartial(b []byte) []byte {
	n := 0
	for n < len(b) && n < 4096 {
		c := b[len(b)-1-n]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("._~+/=-", c) >= 0) {
			break
		}
		n++
	}
	return b[:len(b)-n]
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
		sealed, err := Seal(pub, Where{Window: base.Window, SubjectHash: base.SubjectHash, Step: base.StepID, Part: t.part, Message: it.hash, Seq: uint16(i)}, compressed)
		if err != nil {
			r.Part, r.Note, r.MsgHash, r.PlainBytes = t.part, NoteNoKey, "", 0
			out = append(out, r)
			continue
		}
		r.Sealed = sealed
		out = append(out, r)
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

// Commit records the prompt messages of rows that ClickHouse has taken, so that a later prompt can point to them. A message is known only after
// its row is stored: a failed write leaves nothing for a reference to point to, and a queue that was dropped never made one.
func (p *Processor) Commit(rows []Row) {
	p.init()
	for _, r := range rows {
		if r.Note == "" && r.MsgHash != "" && len(r.Sealed) > 0 {
			p.remember(r.Window, r.SubjectHash, r.MsgHash, r.ExpiresAt)
		}
	}
}
