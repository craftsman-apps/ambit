package oauth

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
)

// stubConsole is the console's internal API: it counts the requests and the new connections it gets.
func stubConsole(t *testing.T) (srv *httptest.Server, requests, conns *atomic.Int32) {
	t.Helper()
	requests, conns = new(atomic.Int32), new(atomic.Int32)
	srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/internal/oauth/v1/servers":
			_, _ = w.Write([]byte(`{"servers":[{"name":"time","display":"Time"}]}`))
		case "/internal/oauth/v1/agents":
			_, _ = w.Write([]byte(`{"name":"alice-chatgpt"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	return srv, requests, conns
}

func consoleTokenFile(t *testing.T) string {
	t.Helper()
	f := t.TempDir() + "/token"
	if err := os.WriteFile(f, []byte("t"), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// lookupFails is a client whose first n dials fail the way a name lookup that got no DNS answer in time fails; later dials connect.
func lookupFails(n int32) (*http.Client, *atomic.Int32) {
	dials := new(atomic.Int32)
	d := &net.Dialer{}
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if dials.Add(1) <= n {
			return nil, &net.OpError{Op: "dial", Net: network, Err: &net.DNSError{Err: "i/o timeout", Name: "ambit-console", IsTimeout: true}}
		}
		return d.DialContext(ctx, network, addr)
	}}}, dials
}

func TestConsoleCallTriesAgainAfterAFailedLookup(t *testing.T) {
	srv, requests, _ := stubConsole(t)
	hc, dials := lookupFails(1)
	c := &ConsoleBackend{Base: srv.URL, TokenFile: consoleTokenFile(t), HTTP: hc}
	servers, err := c.Servers(context.Background(), "alice@acme.test", []string{"eng"})
	if err != nil || len(servers) != 1 || servers[0].Name != "time" {
		t.Fatalf("one lost DNS answer must not fail the call: %v %v", servers, err)
	}
	// The creation of an agent too: the failed lookup sent nothing, so the console gets the request once.
	hc2, dials2 := lookupFails(1)
	c.HTTP = hc2
	name, err := c.CreateAgent(context.Background(), AgentInput{Owner: "alice@acme.test", Platform: "chatgpt", Scope: []string{"time"}, GrantID: "g-1"})
	if err != nil || name != "alice-chatgpt" {
		t.Fatalf("create agent after one failed lookup: %q %v", name, err)
	}
	if dials.Load() != 2 || dials2.Load() != 2 || requests.Load() != 2 {
		t.Fatalf("dials %d and %d, requests %d: want two dials for each call and one request for each call", dials.Load(), dials2.Load(), requests.Load())
	}
}

func TestConsoleCallTriesOnceMoreOnly(t *testing.T) {
	srv, requests, _ := stubConsole(t)
	hc, dials := lookupFails(100)
	c := &ConsoleBackend{Base: srv.URL, TokenFile: consoleTokenFile(t), HTTP: hc}
	_, err := c.CreateAgent(context.Background(), AgentInput{Owner: "alice@acme.test", Platform: "chatgpt", GrantID: "g-1"})
	var dnsErr *net.DNSError
	if err == nil || !errors.As(err, &dnsErr) {
		t.Fatalf("want the lookup error when the DNS does not answer: %v", err)
	}
	if dials.Load() != 2 || requests.Load() != 0 {
		t.Fatalf("dials %d, requests %d: want exactly one more try, and no request", dials.Load(), requests.Load())
	}
}

func TestConsoleCallDoesNotRepeatOtherErrors(t *testing.T) {
	dials := new(atomic.Int32)
	hc := &http.Client{Transport: &http.Transport{DialContext: func(_ context.Context, network, _ string) (net.Conn, error) {
		dials.Add(1)
		return nil, &net.OpError{Op: "dial", Net: network, Err: errors.New("connection refused")}
	}}}
	c := &ConsoleBackend{Base: "http://ambit-console:8085", TokenFile: consoleTokenFile(t), HTTP: hc}
	if _, err := c.Servers(context.Background(), "alice@acme.test", nil); err == nil || dials.Load() != 1 {
		t.Fatalf("a refused connection is not a lookup error: want one dial and the error, got %d dials, %v", dials.Load(), err)
	}
}

func TestConsoleCallDoesNotTryAgainWhenTheRequestEnded(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	dials := new(atomic.Int32)
	hc := &http.Client{Transport: &http.Transport{DialContext: func(_ context.Context, network, _ string) (net.Conn, error) {
		dials.Add(1)
		cancel() // the person's request ends while the name is looked up
		return nil, &net.OpError{Op: "dial", Net: network, Err: &net.DNSError{Err: "i/o timeout", Name: "ambit-console", IsTimeout: true}}
	}}}
	c := &ConsoleBackend{Base: "http://ambit-console:8085", TokenFile: consoleTokenFile(t), HTTP: hc}
	if _, err := c.Servers(ctx, "alice@acme.test", nil); err == nil || dials.Load() != 1 {
		t.Fatalf("want one dial and the error when the request ended, got %d dials, %v", dials.Load(), err)
	}
}

func TestConsoleCallsShareOneConnection(t *testing.T) {
	srv, requests, conns := stubConsole(t)
	c := &ConsoleBackend{Base: srv.URL, TokenFile: consoleTokenFile(t)} // no HTTP: the shared client of every console call
	for range 3 {
		if _, err := c.Servers(context.Background(), "alice@acme.test", nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.CreateAgent(context.Background(), AgentInput{Owner: "alice@acme.test", Platform: "chatgpt", GrantID: "g-1"}); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 4 || conns.Load() != 1 {
		t.Fatalf("%d requests on %d connections: the calls must share one connection (each new one is a new DNS lookup)", requests.Load(), conns.Load())
	}
}

func TestConsoleCallFollowsNoRedirect(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Redirect(w, r, "http://ambit-console.invalid/internal/oauth/v1/agents", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	c := &ConsoleBackend{Base: srv.URL, TokenFile: consoleTokenFile(t)} // the shared client
	if _, err := c.CreateAgent(context.Background(), AgentInput{Owner: "alice@acme.test", Platform: "chatgpt", GrantID: "g-1"}); err == nil || requests.Load() != 1 {
		t.Fatalf("a redirect must be an error, with one request and no second try: %d requests, %v", requests.Load(), err)
	}
}
