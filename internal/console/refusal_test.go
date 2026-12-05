package console

import (
	"context"
	"net/url"
	"strings"
	"testing"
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
	if got[k.Prefix] != a.Name || len(got) != 1 {
		t.Fatalf("prefix %q → %v, want the agent %s", k.Prefix, got, a.Name)
	}
	ev, _ := keyChanges(s)
	for _, e := range ev {
		if e.Action == "agent-stop-key" && (e.KeyName != "k" || e.KeyPrefix != k.Prefix || e.Detail != "agent="+a.Name) {
			t.Errorf("event: %+v", e)
		}
	}
}

// Two agents whose keys share a 10-character prefix (4 random characters: possible) are not told apart, so neither is named.
func TestKeyPrefixSharedByTwoAgentsNamesNone(t *testing.T) {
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
	if got["ambit_ab12"] != "" || got["ambit_cd34"] != "three" || len(got) != 2 {
		t.Fatalf("%v", got)
	}
}

// The refused and failed classes agree for a reason code and for a Budget limit, whatever the status.
func TestRefusalReasonMakesACallRefused(t *testing.T) {
	for _, c := range []struct {
		call Call
		want string
	}{
		{Call{Status: "200", Refusal: "no-rule"}, "Refused by policy"},       // an MCP refusal is a JSON-RPC error inside a 200
		{Call{Status: "404", Refusal: "agent-stopped"}, "Refused by policy"}, // not a failure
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
