package console

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"
)

// G5 (#564): after a stop deletes an agent's keys, a call with one of them is an invalid key whose record has only the
// displayed prefix. The stop writes the prefix into the key history, so Audit can name the agent.
func TestStopKeepsTheKeyPrefixToNameTheAgent(t *testing.T) {
	s, _ := newAgentSvc(t)
	ctx := context.Background()
	a := mustAgent(t, s, user01("eng"), AgentInput{DisplayName: "bot"})
	_, k, _ := s.CreateAgentKey(ctx, user01(), a.Name, "k", 30, nil)
	if _, err := s.StopAgent(ctx, user01(), a.Name); err != nil {
		t.Fatal(err)
	}
	got, err := s.AgentKeyPrefixes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got[k.Prefix]) != 1 || got[k.Prefix][0].Agent != a.Name || got[k.Prefix][0].At.IsZero() || len(got) != 1 {
		t.Fatalf("prefix %q → %v, want the agent %s and the time of the stop", k.Prefix, got, a.Name)
	}
	ev, _ := keyChanges(s)
	for _, e := range ev {
		if e.Action == "agent-stop-key" && (e.KeyName != "k" || e.KeyPrefix != k.Prefix || e.Detail != "agent="+a.Name) {
			t.Errorf("event: %+v", e)
		}
	}
}

// The agent is a hint: only a call after the stop, and no later than KeyAgentWindow after it, is named; two agents whose keys share a
// 10-character prefix (4 random characters: possible) and both fit are not told apart, so neither is named (security review of #570, S3).
func TestKeyAgentIsNamedOnlyInTheWindowAfterTheStop(t *testing.T) {
	stop := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	one := DeletedKey{Agent: "one", At: stop}
	two := DeletedKey{Agent: "two", At: stop.Add(24 * time.Hour)}
	for _, c := range []struct {
		name string
		keys []DeletedKey
		at   time.Time
		want string
	}{
		{"after the stop", []DeletedKey{one}, stop.Add(time.Minute), "one"},
		{"before the stop: the key was valid then, so this is another key", []DeletedKey{one}, stop.Add(-time.Minute), ""},
		{"29 days after", []DeletedKey{one}, stop.Add(29 * 24 * time.Hour), "one"},
		{"a month and a day after", []DeletedKey{one}, stop.Add(KeyAgentWindow + 24*time.Hour), ""},
		{"two agents fit", []DeletedKey{one, two}, stop.Add(48 * time.Hour), ""},
		{"two agents, only the first fits", []DeletedKey{one, two}, stop.Add(time.Hour), "one"},
		{"the same agent twice", []DeletedKey{one, {Agent: "one", At: stop.Add(time.Hour)}}, stop.Add(2 * time.Hour), "one"},
		{"no key", nil, stop, ""},
	} {
		if got := NameKeyAgent(c.keys, c.at); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestKeyHistoryKeepsEveryDeletedKeyOfAPrefix(t *testing.T) {
	s, _ := newAgentSvc(t)
	ctx := context.Background()
	s.eventData(ctx, map[string]string{"actor": "a", "action": "agent-stop-key", "keyId": "aaaaaaaaaaaa", "detail": "agent=one", "keyPrefix": "ambit_ab12"})
	s.eventData(ctx, map[string]string{"actor": "a", "action": "agent-stop-key", "keyId": "bbbbbbbbbbbb", "detail": "agent=two", "keyPrefix": "ambit_ab12"})
	s.eventData(ctx, map[string]string{"actor": "a", "action": "agent-stop-key", "keyId": "cccccccccccc", "detail": "agent=three", "keyPrefix": "ambit_cd34"})
	s.eventData(ctx, map[string]string{"actor": "a", "action": "agent-stop-key", "keyId": "dddddddddddd", "detail": "agent=old"}) // before 0.7.0: no prefix
	got, err := s.AgentKeyPrefixes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got["ambit_ab12"]) != 2 || len(got["ambit_cd34"]) != 1 || got["ambit_cd34"][0].Agent != "three" || len(got) != 2 {
		t.Fatalf("%v", got)
	}
	if NameKeyAgent(got["ambit_ab12"], s.now()) != "" {
		t.Fatal("two agents fit the prefix, and one is named")
	}
}

// The refused and failed classes agree for a reason code and for a Budget limit, whatever the status.
func TestRefusalReasonMakesACallRefused(t *testing.T) {
	for _, c := range []struct {
		call Call
		want string
	}{
		{Call{Status: "200", Error: "authorization denied for tool", Refusal: "no-rule"}, "Refused by policy"}, // an MCP refusal is a JSON-RPC error inside a 200
		{Call{Status: "200", Error: "boom", Refusal: "agent-scope"}, "Refused by policy"},
		{Call{Status: "404", Refusal: "agent-stopped"}, "Refused by policy"}, // not a failure
		{Call{Status: "403", Refusal: "invalid-key"}, "Refused by policy"},
		// Just after a rules change the access log still has the old rules: a call the new rules served has a reason but no failed answer (S1).
		{Call{Status: "200", Refusal: "no-rule"}, "OK"},
		{Call{Status: "429", Limit: "group:requests:day"}, "Refused by policy"},
		{Call{Status: "429", Error: "provider busy"}, "Failed"},
		{Call{Status: "200", Limit: "group:requests:day"}, "OK"}, // a limit counts only with a 429
	} {
		if got := callOutcome(c.call); got != c.want {
			t.Errorf("%+v → %q, want %q", c.call, got, c.want)
		}
	}
	for _, want := range []string{"LogAttributes['ambit.refusal'] != ''", "LogAttributes['ambit.limit'] != ''"} {
		if !strings.Contains(policyRefusedSQL, want) {
			t.Errorf("policyRefusedSQL lacks %s", want)
		}
	}
}

// The reason filter takes a code or "any", nothing else (it is a query parameter, and it never holds a key).
func TestRefusalFilter(t *testing.T) {
	for _, ok := range []string{"", "any", "no-rule", "agent-stopped", "unpriced-model", "source-range"} {
		if f, _, err := callFilter(url.Values{"refusal": {ok}}); err != nil || f.Refusal != ok {
			t.Errorf("%q: %+v %v", ok, f, err)
		}
	}
	for _, bad := range []string{"No-Rule", "no_rule", "x' OR 1=1 --", strings.Repeat("a", 40), "a-b-c-d-e", "-a", "made-up"} {
		if _, _, err := callFilter(url.Values{"refusal": {bad}}); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	for _, p := range []string{"{refusal:String}"} {
		if !strings.Contains(callsSQL, p) || !strings.Contains(callsCountSQL, p) {
			t.Errorf("a query does not use %s", p)
		}
	}
}
