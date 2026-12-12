package console

import (
	"testing"
	"time"
)

// A value of any text is one safe path segment and comes back as it was; the empty value is "_".
func TestSessionAddressRoundTrip(t *testing.T) {
	at := time.Date(2026, 12, 1, 10, 0, 0, 123456789, time.UTC)
	for _, v := range []string{"", "ana@example.com", "ana+tag@example.com", "a/b", "例え@例.jp", "o'br\"ien\\%\n", "_", "-"} {
		a := SessionAddress("person", v, at)
		seg := a[len("/api/sessions/person/") : len(a)-len("/2026-12-01T10:00:00.123456789Z")]
		got, err := sessionValue(seg)
		if err != nil || got != v {
			t.Errorf("%q: segment %q gives %q (%v)", v, seg, got, err)
		}
		for _, c := range seg {
			if c == '/' || c == '+' || c == '%' || c == '=' {
				t.Errorf("%q: the segment %q has the character %q", v, seg, c)
			}
		}
	}
	if _, err := sessionValue("a"); err == nil { // one base64 character is no text
		t.Error("a bad segment is accepted")
	}
}

func TestSessionsPeriod(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	q := func(kv ...string) map[string][]string {
		m := map[string][]string{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = []string{kv[i+1]}
		}
		return m
	}
	for _, c := range []struct {
		q        map[string][]string
		from, to string
		ok       bool
	}{
		{q(), "2026-12-07T12:00:00Z", "2026-12-08T12:00:00Z", true},
		{q("period", "7d"), "2026-12-01T12:00:00Z", "2026-12-08T12:00:00Z", true},
		{q("from", "2026-12-01", "to", "2026-12-03"), "2026-12-01T00:00:00Z", "2026-12-03T00:00:00Z", true},
		{q("from", "2026-12-01T10:00:00.5Z"), "2026-12-01T10:00:00.5Z", "2026-12-08T12:00:00Z", true},
		{q("to", "2026-12-03"), "2026-12-02T00:00:00Z", "2026-12-03T00:00:00Z", true},
		{q("period", "7d", "to", "2026-12-03"), "", "", false},
		{q("from", "2026-12-03", "to", "2026-12-03"), "", "", false},
		{q("from", "not a time"), "", "", false},
	} {
		from, to, err := sessionsPeriod(c.q, now)
		if (err == nil) != c.ok || (c.ok && (from.Format(time.RFC3339Nano) != c.from || to.Format(time.RFC3339Nano) != c.to)) {
			t.Errorf("%v: %v %v %v", c.q, from, to, err)
		}
	}
}

// A String parameter of the HTTP interface cannot hold a raw newline or tab.
func TestChStringEscapesControlCharacters(t *testing.T) {
	if got := chString("a\\b\nc\td\x00"); got != `a\\b\nc\td\0` {
		t.Errorf("%q", got)
	}
}
