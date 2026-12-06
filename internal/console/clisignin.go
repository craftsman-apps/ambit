package console

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/craftsman-apps/ambit/internal/oauth"
	"github.com/craftsman-apps/ambit/internal/refusal"
	"golang.org/x/time/rate"
)

// Device sign-in for `ambit key create`. The CLI has no console session, so the person confirms in the console, where
// they are signed in already:
//
//  1. POST /auth/cli/start (no session): the CLI sends the key it wants. The answer holds a user code (typed in the
//     console, never put in a link) and a device secret that only the CLI knows.
//  2. The person opens /cli, types the code (POST /api/cli/lookup), sees what will happen, and confirms or denies
//     (POST /api/cli/requests/{id}/confirm or /deny).
//  3. POST /auth/cli/poll (no session): the CLI sends the device secret in the body. After a confirm, the first poll
//     gets a grant: random, valid 5 minutes, used once, accepted only by POST /api/keys, and only for the exact key the
//     person saw.
//
// Everything is in memory, as the session store is (one console replica): a restart ends the open requests, and the CLI
// says "sign-in expired". Codes, secrets and grants are compared in constant time; secrets and grants are kept as hashes.
const (
	cliRequestTTL  = 10 * time.Minute
	cliGrantTTL    = 5 * time.Minute
	cliPollEvery   = 3 * time.Second
	cliMinPollGap  = time.Second
	cliMaxLookups  = 5 // lookups of one code, right or wrong session, before the code is cancelled
	cliWrongWindow = 10 * time.Minute
	cliOpenWindow  = time.Hour
	cliOpenBudget  = 10  // successful lookups one person may make per hour: each first lookup writes a history record
	cliWrongBySess = 5   // wrong codes one person (all their sessions together) may type in the window
	cliWrongTotal  = 200 // wrong codes all people together: a backstop; at 38 bits a code is not guessed by this
	cliMaxName     = 100
	cliMaxOpen     = 1000 // open requests (10 minutes of starts at the limit below); more are refused until some end
	cliStartEvery  = 500 * time.Millisecond
	cliStartBurst  = 20
	// One caller address (an IPv6 address counts as its /64) may have 20 open requests and start one every 3 seconds, with a burst
	// of 5, so that one caller cannot use up the global limit and the cap of everyone else's starts. The address is the one the
	// gateway wrote; a start with none is limited only by the global limit.
	cliAddrOpen    = 20
	cliAddrEvery   = 3 * time.Second
	cliAddrBurst   = 5
	cliAddrIdle    = time.Hour
	cliAddrTracks  = 10000 // addresses kept: the idlest is dropped for a new one beyond this
	cliGrantPrefix = "ambitgrant_"

	// cliCodeAlphabet has no vowels (no words), no 0/O, 1/I/L: a code read aloud or copied by eye is not mistaken.
	cliCodeAlphabet = "BCDFGHJKMNPQRSTVWXZ23456789"
	cliCodeLength   = 8

	errCLIExpired = "Sign-in expired, run the command again."
)

// ErrDeviceSignInOff: apiKeys.deviceSignIn is false; the person makes the key in the console.
var ErrDeviceSignInOff = errors.New("sign-in of commands is switched off on this console; create the key in the console instead")

// cliKeyRequest is the key the CLI asks for, and what the person approves.
type cliKeyRequest struct {
	Name  string `json:"name"`
	Scope Scope  `json:"scope"`
	Days  int    `json:"days"`
}

type cliRequest struct {
	id      string
	code    string // as typed after normalising: letters and digits only
	secret  [32]byte
	want    cliKeyRequest
	machine string
	from    string // the client address of the start, as the gateway wrote it ("" when the request has none)
	fwd     string // X-Forwarded-For of the start, as reported by a proxy (not trusted)
	created time.Time
	expires time.Time
	state   string // pending, approved, denied, delivered
	lookups int
	viewer  string  // session ID that looked the code up; only that session can decide
	sess    Session // the person who approved
	polled  time.Time
}

type cliGrant struct {
	hash    [32]byte
	sess    Session
	want    cliKeyRequest
	expires time.Time
	via     cliInfo // the request the grant came from, for the history
}

// CLISignIn holds the open requests and grants.
type CLISignIn struct {
	now         func() time.Time
	mu          sync.Mutex
	requests    []*cliRequest
	grants      []*cliGrant
	starts      *rate.Limiter
	byAddr      map[string]*addrLimit // start limits by caller address
	addrsPruned time.Time
	wrong       map[string][]time.Time // wrong codes by person (email)
	opens       map[string][]time.Time // successful lookups by person (email)
	wrongAll    []time.Time
}

func NewCLISignIn(now func() time.Time) *CLISignIn {
	return &CLISignIn{now: now, starts: rate.NewLimiter(rate.Every(cliStartEvery), cliStartBurst), byAddr: map[string]*addrLimit{}, wrong: map[string][]time.Time{}, opens: map[string][]time.Time{}}
}

type addrLimit struct {
	lim  *rate.Limiter
	last time.Time
}

// addrKey is the key of a caller address for the start limits: a public IPv4 address, or the /48 of a public IPv6 address (a
// free tunnel gives one person a /48, as the OAuth registration limit counts it). "" when the request has no valid address, and
// for a private, loopback, link-local or shared address: behind a load balancer or a node that replaces the caller's address,
// every caller has the same one, so a limit by it would hold back everyone together; such a start has the global limit only.
func addrKey(from string) string {
	a, err := netip.ParseAddr(from)
	if err != nil || sharedAddr(from) {
		return ""
	}
	a = a.Unmap()
	if a.Is6() {
		p, _ := a.Prefix(oauth.RegistrationKeyBits)
		return p.String()
	}
	return a.String()
}

// allowAddr counts one start of the address key against its limit. Call it holding mu.
func (s *CLISignIn) allowAddr(key string, now time.Time) bool {
	e := s.byAddr[key]
	if e == nil {
		if len(s.byAddr) >= cliAddrTracks {
			idlest, at := "", now
			for k, v := range s.byAddr {
				if idlest == "" || v.last.Before(at) {
					idlest, at = k, v.last
				}
			}
			delete(s.byAddr, idlest)
		}
		e = &addrLimit{lim: rate.NewLimiter(rate.Every(cliAddrEvery), cliAddrBurst)}
		s.byAddr[key] = e
	}
	e.last = now
	return e.lim.AllowN(now, 1)
}

func hash(s string) [32]byte { return sha256.Sum256([]byte(s)) }

func randomToken(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// newCLICode returns a code of cliCodeLength characters from the alphabet, without bias (rejection sampling).
func newCLICode() string {
	out := make([]byte, 0, cliCodeLength)
	const limit = 256 - 256%len(cliCodeAlphabet)
	buf := make([]byte, 16)
	for len(out) < cliCodeLength {
		rand.Read(buf)
		for _, b := range buf {
			if int(b) < limit && len(out) < cliCodeLength {
				out = append(out, cliCodeAlphabet[int(b)%len(cliCodeAlphabet)])
			}
		}
	}
	return string(out)
}

func showCode(code string) string { return code[:cliCodeLength/2] + "-" + code[cliCodeLength/2:] }

// normaliseCode keeps letters and digits, upper case, so "abcd 2345" and "ABCD-2345" are the same code.
func normaliseCode(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// plainText says whether s is shown safely. Names may contain any characters a person types: letters, marks, numbers,
// punctuation, symbols and space separators (a no-break space, an ideographic space). It leaves out control characters,
// line and paragraph separators, bidirectional marks and other format characters (zero-width space, word joiner, byte
// order mark). The zero-width joiner is allowed only inside an emoji sequence (a symbol, then the joiner, then a symbol).
func plainText(s string) bool {
	rs := []rune(s)
	for i, r := range rs {
		switch {
		case unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S, unicode.Zs):
		case r == '\u200d' && i > 0 && i+1 < len(rs) && emojiPart(rs[i-1]) && unicode.Is(unicode.So, rs[i+1]):
		default:
			return false
		}
	}
	return true
}

// emojiPart says whether r can come before the joiner in an emoji sequence: a symbol, or a variation selector or skin tone.
func emojiPart(r rune) bool {
	return unicode.In(r, unicode.So, unicode.Sk) || (r >= 0xfe00 && r <= 0xfe0f)
}

// machineName is what the CLI sends: "cli " and the host name, in the characters a host name has.
var machineName = regexp.MustCompile(`^cli [A-Za-z0-9._-]{1,60}$`)

// keyShapedName matches a key or a token: a name is shown, logged and kept in the history, so it must not hold one.
var keyShapedName = regexp.MustCompile(`(?i)ambit_[0-9A-Za-z]{43}|ambitgrant_|bearer\s|sk-or-v1-`)

// prune drops what is over. Call it holding mu.
func (s *CLISignIn) prune(now time.Time) {
	s.requests = slices.DeleteFunc(s.requests, func(r *cliRequest) bool {
		return !now.Before(r.expires) || r.state == "delivered" || r.state == "cancelled"
	})
	s.grants = slices.DeleteFunc(s.grants, func(g *cliGrant) bool { return !now.Before(g.expires) })
}

// pruneAddrs drops the limits of addresses that were idle for an hour, at most once a minute (a start calls it: a poll with an
// unknown secret must not scan the map). Call it holding mu.
func (s *CLISignIn) pruneAddrs(now time.Time) {
	if now.Sub(s.addrsPruned) < time.Minute {
		return
	}
	s.addrsPruned = now
	for k, v := range s.byAddr {
		if now.Sub(v.last) > cliAddrIdle {
			delete(s.byAddr, k)
		}
	}
}

// Start opens a request; ErrTooFast when too many were opened lately.
func (s *CLISignIn) Start(want cliKeyRequest, machine, from, fwd string) (userCode, secret string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.prune(now)
	s.pruneAddrs(now)
	// Starts need no sign-in. The global limit is high (2 a second) and the open requests are capped, so that one caller needs a
	// steady 2 requests a second to keep every other person's start refused; a caller address has its own, lower limit and cap, so
	// one address cannot do that alone. A refused start uses up neither limit (both are looked at before either is counted).
	key := addrKey(from)
	if len(s.requests) >= cliMaxOpen || s.starts.TokensAt(now) < 1 { // looked at first: a start refused here uses up no address limit
		return "", "", ErrTooFast
	}
	if key != "" {
		open := 0
		for _, o := range s.requests {
			if o.state != "denied" && addrKey(o.from) == key { // a denied request is over, whether or not its command polled again
				open++
			}
		}
		if open >= cliAddrOpen || !s.allowAddr(key, now) {
			return "", "", ErrTooFast
		}
	}
	s.starts.AllowN(now, 1) // cannot fail: the token was there above, under the same lock
	secret = randomToken(32)
	r := &cliRequest{id: randomToken(12), code: newCLICode(), secret: hash(secret), want: want, machine: machine, from: from, fwd: fwd, created: now,
		expires: now.Add(cliRequestTTL), state: "pending"}
	for s.byCode(r.code) != nil { // a clash of two 38-bit codes: draw again
		r.code = newCLICode()
	}
	s.requests = append(s.requests, r)
	return showCode(r.code), secret, nil
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// sharedAddr says whether the address is one that many callers can have in common: private (10/8, 172.16/12, 192.168/16, fc00::/7),
// loopback, link-local, shared address space (100.64/10), unspecified or multicast. "" and text that is no address are not shared.
func sharedAddr(s string) bool {
	a, err := netip.ParseAddr(s)
	if err != nil {
		return false
	}
	a = a.Unmap()
	return a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() || a.IsUnspecified() || cgnat.Contains(a)
}

// byCode finds the request of a code, comparing every code so that the time does not tell which one is close.
func (s *CLISignIn) byCode(code string) *cliRequest {
	var found *cliRequest
	for _, r := range s.requests {
		if subtle.ConstantTimeCompare([]byte(r.code), []byte(code)) == 1 {
			found = r
		}
	}
	return found
}

func (s *CLISignIn) bySecret(secret string) *cliRequest {
	h := hash(secret)
	var found *cliRequest
	for _, r := range s.requests {
		if subtle.ConstantTimeCompare(r.secret[:], h[:]) == 1 {
			found = r
		}
	}
	return found
}

func (s *CLISignIn) byID(id string) *cliRequest {
	var found *cliRequest
	for _, r := range s.requests {
		if subtle.ConstantTimeCompare([]byte(r.id), []byte(id)) == 1 {
			found = r
		}
	}
	return found
}

// recent keeps the times inside the window.
func recent(times []time.Time, now time.Time, window time.Duration) []time.Time {
	return slices.DeleteFunc(times, func(t time.Time) bool { return now.Sub(t) >= window })
}

// cliInfo is what the history records of a request. It holds no code and no secret.
type cliInfo struct {
	ID, Machine, From, Forwarded string
	Want                         cliKeyRequest
	First                        bool // the first successful lookup of the request
	// Refused is set when a lookup, a decision or a poll was refused: why, as a fixed word (see internal/refusal).
	Refused string
}

func (i cliInfo) detail() string {
	b, _ := json.Marshal(map[string]any{"via": "cli", "machine": i.Machine, "name": i.Want.Name, "scope": i.Want.Scope, "days": i.Want.Days,
		"request": i.ID, "from": i.From, "forwardedFor": i.Forwarded})
	return string(b)
}

func (r *cliRequest) info() cliInfo {
	return cliInfo{ID: r.id, Machine: r.machine, From: r.from, Forwarded: r.fwd, Want: r.want}
}

// cliView is what the console page shows of a request. It holds no code and no secret.
type cliView struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Scope   Scope     `json:"scope"`
	Days    int       `json:"days"`
	Machine string    `json:"machine"`
	Asked   time.Time `json:"asked"`
	Expires time.Time `json:"expires"`
	From    string    `json:"from,omitempty"` // the address that started the request, as the gateway saw it
	// FromShared is true when From is a private, loopback, link-local or shared address: inside the cluster or a company
	// network, where a node or a load balancer often replaces the caller's address with its own. The page then says that
	// the address does not show who started the command.
	FromShared bool `json:"fromShared,omitempty"`
}

// Lookup finds the request of a typed code for the session. A wrong code counts against the person (every session of
// the same email shares the budget, so more sessions give no more tries) and against all people together; ErrTooFast
// then. A person may also make only cliOpenBudget successful lookups an hour, so that the history records of the
// first lookups stay as few as key creations. A code that was looked up too often is cancelled.
func (s *CLISignIn) Lookup(sess Session, typed string) (cliView, cliInfo, error) {
	sessionID, who := sess.ID, strings.ToLower(sess.Email)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.prune(now)
	s.wrongAll = recent(s.wrongAll, now, cliWrongWindow)
	if s.wrong[who] = recent(s.wrong[who], now, cliWrongWindow); len(s.wrong[who]) == 0 {
		delete(s.wrong, who)
	}
	if s.opens[who] = recent(s.opens[who], now, cliOpenWindow); len(s.opens[who]) == 0 {
		delete(s.opens, who)
	}
	if len(s.wrong[who]) >= cliWrongBySess {
		return cliView{}, cliInfo{Refused: "locked-out"}, ErrTooFast
	}
	if len(s.wrongAll) >= cliWrongTotal {
		return cliView{}, cliInfo{Refused: "locked-out-all"}, ErrTooFast
	}
	r := s.byCode(normaliseCode(typed))
	reason := "wrong-code"
	if r != nil && r.state == "pending" && (r.viewer == "" || r.viewer == sessionID) {
		first := r.lookups == 0
		if first && len(s.opens[who]) >= cliOpenBudget {
			return cliView{}, cliInfo{Refused: "open-budget"}, ErrTooFast // the budget is for new codes: typing a code again costs nothing
		}
		if r.lookups++; r.lookups <= cliMaxLookups {
			r.viewer = sessionID
			if first {
				s.opens[who] = append(s.opens[who], now)
			}
			info := r.info()
			info.First = first
			return cliView{ID: r.id, Name: r.want.Name, Scope: r.want.Scope, Days: r.want.Days, Machine: r.machine, Asked: r.created, Expires: r.expires, From: r.from, FromShared: sharedAddr(r.from)}, info, nil
		}
		r.state = "cancelled"
		reason = "code-cancelled"
	} else if r != nil {
		reason = "code-not-usable" // used, decided, or looked up by another session
	}
	s.wrong[who] = append(s.wrong[who], now)
	s.wrongAll = append(s.wrongAll, now)
	return cliView{}, cliInfo{Refused: reason}, ErrNotFound
}

// Decide records the person's answer. Only the session that looked the code up may answer, once.
func (s *CLISignIn) Decide(sess Session, id string, approve bool) (cliInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.prune(now)
	r := s.byID(id)
	if r == nil || r.state != "pending" || r.viewer != sess.ID {
		return cliInfo{Refused: "request-not-found"}, ErrNotFound
	}
	if !approve {
		r.state = "denied"
		return r.info(), nil
	}
	r.state, r.sess = "approved", sess
	return r.info(), nil
}

// Poll answers the CLI. "pending" waits; "approved" carries the grant once, and the email of the person who confirmed. Unknown, expired and delivered requests
// are all ErrNotFound, and a denied one is ErrNotAllowed.
func (s *CLISignIn) Poll(secret string) (status, grant, email string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.prune(now)
	r := s.bySecret(secret)
	if r == nil {
		return "", "", "", ErrNotFound
	}
	switch r.state {
	case "denied":
		r.state = "delivered"
		return "", "", "", ErrNotAllowed
	case "approved":
		grant = cliGrantPrefix + randomToken(32)
		s.grants = append(s.grants, &cliGrant{hash: hash(grant), sess: r.sess, want: r.want, expires: now.Add(cliGrantTTL), via: r.info()})
		r.state = "delivered"
		return "approved", grant, r.sess.Email, nil
	}
	if !r.polled.IsZero() && now.Sub(r.polled) < cliMinPollGap {
		return "", "", "", ErrTooFast
	}
	r.polled = now
	return "pending", "", "", nil
}

// Consume takes the grant: it is gone after the first call, whatever the call does next.
func (s *CLISignIn) Consume(grant string) (Session, cliKeyRequest, cliInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prune(s.now())
	h := hash(grant)
	idx := -1
	for i, g := range s.grants {
		if subtle.ConstantTimeCompare(g.hash[:], h[:]) == 1 {
			idx = i
		}
	}
	if idx < 0 {
		return Session{}, cliKeyRequest{}, cliInfo{}, false
	}
	g := s.grants[idx]
	s.grants = slices.Delete(s.grants, idx, idx+1)
	return g.sess, g.want, g.via, true
}

// cliSignIn returns the device sign-in of the catalog.
func (c *Catalog) cliSignIn() *CLISignIn {
	c.cliOnce.Do(func() {
		if c.CLI == nil {
			c.CLI = NewCLISignIn(c.Keys.now)
		}
	})
	return c.CLI
}

// checkKeyRequest is the key service's own rules (keys on, scope, end date, name), so that a request the console would
// refuse fails at the start, with the console's reason.
func (c *Catalog) checkKeyRequest(want cliKeyRequest) error {
	s := c.Keys.Settings
	switch {
	case !s.Enabled:
		return ErrKeysOff
	case s.DeviceSignInOff:
		return ErrDeviceSignInOff
	case want.Name == "" || utf8.RuneCountInString(want.Name) > cliMaxName || !plainText(want.Name):
		return fmt.Errorf("%w: the name must have 1 to %d characters, all printable", ErrBadInput, cliMaxName)
	case keyShapedName.MatchString(want.Name):
		return fmt.Errorf("%w: the name must not look like a key or a token", ErrBadInput)
	case want.Scope != ScopeLLM && want.Scope != ScopeMCP && want.Scope != ScopeBoth:
		return fmt.Errorf("%w: the scope must be llm, mcp or both", ErrBadInput)
	case !slices.Contains([]int{30, 90, 365}, want.Days):
		return fmt.Errorf("%w: the end date must be 30, 90 or 365 days", ErrBadInput)
	case want.Days > s.MaxDays:
		return fmt.Errorf("%w: this console allows keys of at most %d days", ErrBadInput, s.MaxDays)
	}
	return nil
}

func (c *Catalog) registerCLISignIn(mux *http.ServeMux,
	allow func(string, func(http.ResponseWriter, *http.Request, Session), ...string) http.HandlerFunc) {
	decode := func(w http.ResponseWriter, r *http.Request, v any) bool {
		if mt := strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]; strings.TrimSpace(mt) != "application/json" {
			writeErr(w, http.StatusUnsupportedMediaType, "send application/json")
			return false
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if d.Decode(v) != nil {
			writeErr(w, http.StatusBadRequest, "send valid JSON")
			return false
		}
		return true
	}
	noStore := func(w http.ResponseWriter) { w.Header().Set("Cache-Control", "no-store") }

	mux.HandleFunc("POST /auth/cli/start", func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		var in struct {
			cliKeyRequest
			Machine string `json:"machine"`
		}
		if !decode(w, r, &in) {
			return
		}
		in.Name, in.Machine = strings.TrimSpace(in.Name), strings.TrimSpace(in.Machine)
		if !machineName.MatchString(in.Machine) {
			writeErr(w, http.StatusBadRequest, `the machine name must be "cli " and a host name (letters, digits, dot, dash, underscore; at most 60)`)
			return
		}
		if err := c.checkKeyRequest(in.cliKeyRequest); err != nil {
			noteCreateRefusal(r.Context(), refusal.CLISignIn, err)
			keyErr(w, err)
			return
		}
		from, fwd := clientAddress(r)
		code, secret, err := c.cliSignIn().Start(in.cliKeyRequest, in.Machine, from, fwd)
		if err != nil {
			if errors.Is(err, ErrTooFast) {
				noteRefused(r.Context(), refusal.CLISignIn, "start-too-fast", "")
			} else {
				noteCreateRefusal(r.Context(), refusal.CLISignIn, err)
			}
			keyErr(w, err)
			return
		}
		slog.Info("cli sign-in started", "machine", in.Machine, "scope", in.Scope, "days", in.Days, "from", from, "forwardedFor", fwd) // no code, no secret
		writeJSON(w, http.StatusOK, map[string]any{"userCode": code, "deviceSecret": secret,
			"expiresIn": int(cliRequestTTL.Seconds()), "interval": int(cliPollEvery.Seconds())})
	})

	mux.HandleFunc("POST /auth/cli/poll", func(w http.ResponseWriter, r *http.Request) {
		noStore(w)
		var in struct {
			DeviceSecret string `json:"deviceSecret"`
		}
		if !decode(w, r, &in) {
			return
		}
		if c.Keys.Settings.DeviceSignInOff {
			noteCreateRefusal(r.Context(), refusal.CLISignIn, ErrDeviceSignInOff)
			keyErr(w, ErrDeviceSignInOff)
			return
		}
		status, grant, email, err := c.cliSignIn().Poll(in.DeviceSecret)
		switch {
		case err == ErrNotFound:
			noteRefused(r.Context(), refusal.CLISignIn, "poll-expired", "")
			writeErr(w, http.StatusGone, errCLIExpired)
		case err == ErrNotAllowed:
			noteRefused(r.Context(), refusal.CLISignIn, "poll-after-deny", "")
			writeErr(w, http.StatusForbidden, "Sign-in denied.")
		case err == ErrTooFast:
			noteRefused(r.Context(), refusal.CLISignIn, "poll-too-fast", "")
			w.Header().Set("Retry-After", "2")
			writeErr(w, http.StatusTooManyRequests, "poll less often")
		case status == "approved":
			writeJSON(w, http.StatusOK, map[string]any{"status": status, "grant": grant, "email": email, "expiresIn": int(cliGrantTTL.Seconds())})
		default:
			writeJSON(w, http.StatusOK, map[string]any{"status": "pending"})
		}
	})

	mux.HandleFunc("POST /api/cli/lookup", allow("", func(w http.ResponseWriter, r *http.Request, s Session) {
		noStore(w)
		if c.refuseDeviceSignInOff(w, r) {
			return
		}
		var in struct {
			Code string `json:"code"`
		}
		if !decode(w, r, &in) {
			return
		}
		v, info, err := c.cliSignIn().Lookup(s, in.Code)
		switch err {
		case nil:
			if info.First { // one record for each request, however often the person looks again
				c.Keys.Record(context.WithoutCancel(r.Context()), s.Email, "cli-signin-open", info.detail())
			}
			writeJSON(w, http.StatusOK, v)
		case ErrNotFound:
			noteRefused(r.Context(), refusal.CLISignIn, info.Refused, "")
			writeErr(w, http.StatusNotFound, "This code was not found or has expired. Check the code in your terminal, or run the command again.")
		default:
			noteRefused(r.Context(), refusal.CLISignIn, info.Refused, "")
			keyErr(w, err)
		}
	}))
	decide := func(approve bool) http.HandlerFunc {
		return allow("", func(w http.ResponseWriter, r *http.Request, s Session) {
			noStore(w)
			if c.refuseDeviceSignInOff(w, r) {
				return
			}
			if s.SignedIn == 0 { // a session from before the sign-in times: Create would refuse it, so do not let the person approve
				keyErr(w, ErrSignInAgain)
				return
			}
			info, err := c.cliSignIn().Decide(s, r.PathValue("id"), approve)
			if err != nil {
				noteRefused(r.Context(), refusal.CLISignIn, info.Refused, "")
				writeErr(w, http.StatusNotFound, "This request was not found or has expired. Run the command again.")
				return
			}
			action := "cli-signin-deny"
			if approve {
				action = "cli-signin-confirm"
			}
			c.Keys.Record(context.WithoutCancel(r.Context()), s.Email, action, info.detail())
			w.WriteHeader(http.StatusNoContent)
		})
	}
	mux.HandleFunc("POST /api/cli/requests/{id}/confirm", decide(true))
	mux.HandleFunc("POST /api/cli/requests/{id}/deny", decide(false))
}

// refuseDeviceSignInOff answers a request of the /cli page when the device sign-in is switched off.
func (c *Catalog) refuseDeviceSignInOff(w http.ResponseWriter, r *http.Request) bool {
	if !c.Keys.Settings.DeviceSignInOff {
		return false
	}
	noteCreateRefusal(r.Context(), refusal.CLISignIn, ErrDeviceSignInOff)
	keyErr(w, ErrDeviceSignInOff)
	return true
}

// clientAddress is the address of the caller as the gateway wrote it in the oauth.ClientAddrHeader header ("" when there is none:
// r.RemoteAddr is the gateway's, and is not the caller's), and the X-Forwarded-For header as a proxy reported it (not trusted:
// anyone can send it). Both are only for the history, the log and the confirmation page.
func clientAddress(r *http.Request) (from, forwarded string) {
	from = callerAddress(r)
	forwarded = r.Header.Get("X-Forwarded-For")
	if len(forwarded) > 200 {
		forwarded = forwarded[:200]
	}
	if !plainText(forwarded) {
		forwarded = "(not printable)"
	}
	return from, forwarded
}
