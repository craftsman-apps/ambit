package guard

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/types"
)

// The guard remembers the tools that a tool list showed with a definition other than the approved one, so that it uses
// the newest tool list when it decides on a call. It is in memory only. A refusal is never dropped to make room.
//
// A shared server (no connection): an entry of an approved tool holds until the controller has read the server's tools
// after the guard saw the definition and, after that, a tool list shows the approved definition. An entry of a tool that
// is not approved ends with that read: the pins refuse it then.
// A per-person server: the controller cannot read for each person, so an entry holds for one person until that person's
// own list shows the approved definition, a minute or more later.
// Both: an approval of exactly the remembered definition removes the entry.
const (
	// maxSeenPersonal is how many entries for single persons the guard keeps. Above it, a new one holds for every person.
	maxSeenPersonal = 10000
	// maxSeenServer is how many entries one server has. Above it, every call to the server is refused, and only an approved tool still gets an entry.
	maxSeenServer = 10000
	// clockMargin is how much later than the guard saw a definition a read must have begun, by the controller's clock,
	// to count as a later read: the two can run on different nodes.
	clockMargin = time.Minute
)

var seenFull = promauto.NewCounter(prometheus.CounterOpts{Name: "ambit_guard_changed_tools_full_total",
	Help: "Changed tools that did not fit in the guard's memory, so a tool or a server is refused for every person."})

type seenServer struct {
	uid        types.UID
	connection string
}

// seenKey is one tool; person is "" when the entry holds for everyone.
type seenKey struct{ person, tool string }

type seenEntry struct {
	fingerprint string // of the definition a list showed; "" when no approval can match it (two definitions of one name)
	at          time.Time
}

type serverSeen struct {
	name      string
	entries   map[seenKey]seenEntry
	blockedAt time.Time // when an entry did not fit in this server's maximum (zero: none)
}

type seenTools struct {
	mu           sync.Mutex
	servers      map[seenServer]*serverSeen
	personal     int // entries with a person, over all servers
	maxPersonal  int // 0: maxSeenPersonal
	maxPerServer int // 0: maxSeenServer
	now          func() time.Time
	lastLog      time.Time
}

func (s *seenTools) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func key(p ServerPins) seenServer { return seenServer{p.UID, p.Connection} }

// server returns the memory of the server, made when create is set; nil otherwise. The lock is held.
func (s *seenTools) server(name string, p ServerPins, create bool) *serverSeen {
	m := s.servers[key(p)]
	if m == nil && create {
		if s.servers == nil {
			s.servers = map[seenServer]*serverSeen{}
		}
		m = &serverSeen{name: name, entries: map[seenKey]seenEntry{}}
		s.servers[key(p)] = m
	}
	return m
}

// readSince reports that the controller read the tools of a shared server after at.
func readSince(p ServerPins, at time.Time) bool {
	return p.Connection == "" && !p.ReadAt.IsZero() && p.ReadAt.After(at.Add(clockMargin))
}

// short bounds what one entry takes: a longer name is kept as its hash.
func short(tool string) string {
	if len(tool) <= 256 {
		return tool
	}
	h := sha256.Sum256([]byte(tool))
	return "sha256:" + hex.EncodeToString(h[:])
}

// hide remembers a definition that a list showed.
func (s *seenTools) hide(name string, p ServerPins, person, tool, fingerprint string) {
	s.mu.Lock()
	full, log := s.add(name, p, person, tool, fingerprint)
	s.mu.Unlock()
	if !full {
		return
	}
	seenFull.Inc()
	if log {
		slog.Warn("guard: too many changed tools to remember each; more is refused for everyone", "server", name, "tool", tool)
	}
}

// add stores one entry. full says that it did not fit; log that the minute since the last log line is over.
func (s *seenTools) add(name string, p ServerPins, person, tool, fingerprint string) (full, log bool) {
	m := s.server(name, p, true)
	now := s.clock()
	if p.Connection == "" {
		person = ""
	} else if person == "" {
		return false, false // a call without a person is refused anyway
	}
	overflow := func() {
		full = true
		if now.Sub(s.lastLog) >= time.Minute {
			s.lastLog, log = now, true
		}
	}
	k := seenKey{person, short(tool)}
	old, ok := m.entries[k]
	if !ok && person != "" {
		maximum := s.maxPersonal
		if maximum == 0 {
			maximum = maxSeenPersonal
		}
		if s.personal >= maximum {
			overflow()
			k.person = ""
			old, ok = m.entries[k]
		}
	}
	if ok {
		if old.fingerprint != fingerprint {
			fingerprint = "" // two definitions were seen: an approval of one does not remove the entry
		}
		m.entries[k] = seenEntry{fingerprint, now}
		return full, log
	}
	maximum := s.maxPerServer
	if maximum == 0 {
		maximum = maxSeenServer
	}
	if len(m.entries) >= maximum && (m.blockedAt.IsZero() || readSince(p, m.blockedAt)) {
		s.expire(m, p)
	}
	// The entry of an approved tool always fits: the Server object bounds how many there are.
	if _, approved := p.Approved[tool]; !approved && len(m.entries) >= maximum {
		overflow()
		m.blockedAt = now
		return full, log
	}
	m.entries[k] = seenEntry{fingerprint, now}
	if k.person != "" {
		s.personal++
	}
	return full, log
}

// expire removes what a later read of a shared server has overtaken. The lock is held.
func (s *seenTools) expire(m *serverSeen, p ServerPins) {
	approved := map[string]bool{}
	for t := range p.Approved {
		approved[short(t)] = true
	}
	for k, e := range m.entries {
		if !approved[k.tool] && readSince(p, e.at) { // an approved tool also needs a list that shows it
			s.remove(m, k)
		}
	}
	if !m.blockedAt.IsZero() && readSince(p, m.blockedAt) {
		m.blockedAt = time.Time{}
	}
}

// shown is told that a list showed a tool once, with its approved definition. A shared server: that removes the entry
// after a later read. A per-person server: that person's list does, a minute later (another page, an older list).
func (s *seenTools) shown(p ServerPins, person, tool string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.server("", p, false)
	if m == nil || (p.Connection != "" && person == "") {
		return
	}
	if p.Connection == "" {
		person = ""
	}
	k := seenKey{person, short(tool)}
	e, ok := m.entries[k]
	if ok && (readSince(p, e.at) || (p.Connection != "" && s.clock().Sub(e.at) > clockMargin)) {
		s.remove(m, k)
	}
}

// refuses reports whether what tool lists showed refuses this person's call. Entries that a later read or an approval
// has settled are removed.
func (s *seenTools) refuses(p ServerPins, person, tool string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.server("", p, false)
	if m == nil {
		return false
	}
	s.expire(m, p)
	refuse := !m.blockedAt.IsZero()
	approved := p.Approved[tool]
	for _, k := range []seenKey{{person, short(tool)}, {"", short(tool)}} {
		e, ok := m.entries[k]
		switch {
		case !ok:
		case e.fingerprint != "" && e.fingerprint == approved:
			s.remove(m, k)
		default:
			refuse = true
		}
	}
	return refuse
}

// serverChanged applies a change of a Server: entries whose definition is approved now, or whose tool was approved and
// is not any more, are removed. A change of the Server or of a tool's approval also removes what holds for every person
// of a per-person server, so that a full memory has a way back. p is the Server as it is now.
func (s *seenTools) serverChanged(p ServerPins, before map[string]string, specChanged bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.server("", p, false)
	if m == nil {
		return
	}
	approvalChanged := false
	for t, fp := range p.Approved {
		approvalChanged = approvalChanged || before[t] != fp
	}
	for t := range before {
		_, ok := p.Approved[t]
		approvalChanged = approvalChanged || !ok
	}
	now, was := map[string]string{}, map[string]string{}
	for t, fp := range p.Approved {
		now[short(t)] = fp
	}
	for t, fp := range before {
		was[short(t)] = fp
	}
	for k, e := range m.entries {
		fp, ok := now[k.tool]
		old, had := was[k.tool]
		settled := (had && !ok) || (ok && e.fingerprint == fp)
		if p.Connection != "" && k.person == "" {
			settled = settled || specChanged || fp != old
		}
		if settled {
			s.remove(m, k)
		}
	}
	if p.Connection != "" && (specChanged || approvalChanged) {
		m.blockedAt = time.Time{}
	}
	s.expire(m, p)
}

// forget removes what is remembered of a Server, but not of the one in keep.
func (s *seenTools) forget(uid types.UID, keep seenServer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, m := range s.servers {
		if k.uid != uid || k == keep {
			continue
		}
		for e := range m.entries {
			s.remove(m, e)
		}
		delete(s.servers, k)
	}
}

func (s *seenTools) remove(m *serverSeen, k seenKey) {
	if _, ok := m.entries[k]; !ok {
		return
	}
	delete(m.entries, k)
	if k.person != "" {
		s.personal--
	}
}

// externalPerson is what the gateway sends as the person for a token of an issuer other than Ambit's sign-in.
const externalPerson = "external"

// metadataPerson is who the gateway verified the caller to be, as it tells the token broker: the person ID of an Ambit
// key or sign-in. A token of another issuer has none, so its subject (the email, or the token's subject without one)
// tells its holders apart. "" when the gateway could not tell.
func metadataPerson(ctx *structpb.Struct) string {
	p := ctx.GetFields()["person"].GetStringValue()
	if p == externalPerson {
		subject := ctx.GetFields()["subject"].GetStringValue()
		if subject == "" {
			return ""
		}
		return externalPerson + ":" + subject
	}
	return p
}
