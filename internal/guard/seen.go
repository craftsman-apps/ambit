package guard

import (
	"log/slog"
	"sync"

	"google.golang.org/protobuf/types/known/structpb"
)

// maxSeenPersonal is how many refusals the guard remembers for single persons (per-person servers). Above it, a new one is
// remembered for the tool as a whole, so no refusal is dropped and no entry pushes out another.
const maxSeenPersonal = 10000

// seenKey is one tool of one server; person is "" when the entry holds for everyone.
type seenKey struct{ server, person, tool string }

type seenEntry struct {
	fingerprint string // of the definition a list showed; "" when no approval can match it (two definitions of one name)
	kept        bool   // made from one person's list but holds for everyone: another person's list does not remove it
}

// seenTools remembers the tools that a tool list showed with a definition other than the approved one, so that the guard
// uses the newest tool list when it decides on a call. It is in memory only. Only tools
// that the Server's status names are remembered, so the entries that hold for everyone are bounded by the Servers.
type seenTools struct {
	mu       sync.Mutex
	entries  map[seenKey]seenEntry
	personal int // entries with a person
	max      int // of personal entries; 0 is maxSeenPersonal
}

// hide remembers a definition that a list showed. perPerson says that the server can send each person other definitions.
func (s *seenTools) hide(server, person, tool, fingerprint string, perPerson bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = map[seenKey]seenEntry{}
	}
	if !perPerson {
		person = ""
	}
	k := seenKey{server, person, tool}
	if person != "" {
		if _, ok := s.entries[k]; !ok {
			max := s.max
			if max == 0 {
				max = maxSeenPersonal
			}
			if s.personal < max {
				s.personal++
			} else {
				slog.Warn("guard: too many changed tools to remember per person; the tool is refused for everyone", "server", server, "tool", tool)
				k.person = ""
			}
		}
	}
	e := seenEntry{fingerprint: fingerprint, kept: perPerson && k.person == ""}
	if old, ok := s.entries[k]; ok && e.kept && old.fingerprint != fingerprint {
		e.fingerprint = "" // two persons saw two definitions: approving one does not clear the other
	}
	s.entries[k] = e
}

// shown forgets the entry of a tool that a list showed with its approved definition.
func (s *seenTools) shown(server, person, tool string, perPerson bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !perPerson {
		person = ""
	}
	k := seenKey{server, person, tool}
	if e, ok := s.entries[k]; ok && !e.kept {
		s.remove(k)
	}
}

// refuses reports whether a list showed this person a definition other than the approved one. An entry whose definition
// is approved by now is removed.
func (s *seenTools) refuses(server, person, tool, approved string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	refuse := false
	for _, k := range []seenKey{{server, person, tool}, {server, "", tool}} {
		e, ok := s.entries[k]
		switch {
		case !ok:
		case e.fingerprint != "" && e.fingerprint == approved:
			s.remove(k)
		default:
			refuse = true
		}
	}
	return refuse
}

func (s *seenTools) remove(k seenKey) {
	if _, ok := s.entries[k]; !ok {
		return
	}
	delete(s.entries, k)
	if k.person != "" {
		s.personal--
	}
}

// metadataPerson is who the gateway says the caller is, as it chooses the caller's connection: "person" (the email, or
// the token's subject without one). A policy without it (mid-upgrade) still sends "email".
func metadataPerson(ctx *structpb.Struct) string {
	if p := ctx.GetFields()["person"].GetStringValue(); p != "" {
		return p
	}
	email, _ := metadataEmail(ctx)
	return email
}
