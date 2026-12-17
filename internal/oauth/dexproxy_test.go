package oauth

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dexidp/dex/api/v2"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// dexBehind is Dex's gRPC API behind the proxy: it records the headers of the calls that reach it.
type dexBehind struct {
	api.UnimplementedDexServer
	mu  sync.Mutex
	md  []metadata.MD
	hit int
}

func (d *dexBehind) record(ctx context.Context) {
	md, _ := metadata.FromIncomingContext(ctx)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.md = append(d.md, md)
	d.hit++
}

func (d *dexBehind) GetClient(ctx context.Context, r *api.GetClientReq) (*api.GetClientResp, error) {
	d.record(ctx)
	if r.Id == "known" {
		return &api.GetClientResp{Client: &api.Client{Id: "known", Name: "Known"}}, nil
	}
	// the call's trailers carry the status: it must reach the caller unchanged
	return nil, status.Error(codes.NotFound, "no such client")
}

func (d *dexBehind) ListPasswords(ctx context.Context, _ *api.ListPasswordReq) (*api.ListPasswordResp, error) {
	d.record(ctx)
	return &api.ListPasswordResp{}, nil
}

// dexProxyFixture runs a real gRPC server (Dex's API) and the proxy in front of it; the returned address is the proxy's.
func dexProxyFixture(t *testing.T, rv *fakeReview) (*dexBehind, string) {
	t.Helper()
	dex := &dexBehind{}
	gs := grpc.NewServer()
	api.RegisterDexServer(gs, dex)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = gs.Serve(ln) }()
	t.Cleanup(gs.Stop)

	g := ServiceAccountGuard{Review: rv.review, Audience: DexAPIAudience, Subjects: []string{consoleSA}}
	ps := httptest.NewUnstartedServer(DexAPIProxy(ln.Addr().String(), g))
	ps.Config = DexAPIServer("", ps.Config.Handler)
	ps.Start()
	t.Cleanup(ps.Close)
	return dex, strings.TrimPrefix(ps.URL, "http://")
}

func dexClient(t *testing.T, addr, token string) api.DexClient {
	t.Helper()
	opts := []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}
	if token != "" {
		f := filepath.Join(t.TempDir(), "token")
		if err := os.WriteFile(f, []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		opts = append(opts, grpc.WithPerRPCCredentials(DexTokenFile(f)))
	}
	cc, err := grpc.NewClient(addr, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	return api.NewDexClient(cc)
}

func dexReview() *fakeReview {
	rv := newFakeReview()
	type tok = struct {
		user string
		aud  []string
	}
	rv.tokens["dex-console"] = tok{consoleSA, []string{DexAPIAudience}}
	rv.tokens["dex-auth"] = tok{authSA, []string{DexAPIAudience}}
	return rv
}

func TestDexAPIProxy(t *testing.T) {
	cases := []struct {
		name  string
		token string
		want  codes.Code
		why   string // the refusal reason that is counted
	}{
		{"no token", "", codes.Unauthenticated, "no_token"},
		{"unknown token", "garbage", codes.Unauthenticated, "bad_token"},
		{"a token for another audience (the console's Hydra token)", "console-token", codes.Unauthenticated, "bad_token"},
		{"another service account's token", "dex-auth", codes.PermissionDenied, "other_account"},
		{"the console's token", "dex-console", codes.OK, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := testutil.ToFloat64(DexAPIRefused.WithLabelValues(c.why))
			dex, addr := dexProxyFixture(t, dexReview())
			_, err := dexClient(t, addr, c.token).ListPasswords(context.Background(), &api.ListPasswordReq{})
			if got := status.Code(err); got != c.want {
				t.Fatalf("code = %v (%v), want %v", got, err, c.want)
			}
			if c.want != codes.OK {
				if dex.hit != 0 {
					t.Fatalf("a refused call reached Dex")
				}
				if n := testutil.ToFloat64(DexAPIRefused.WithLabelValues(c.why)) - before; n != 1 {
					t.Fatalf("refusals counted for %q: %v, want 1", c.why, n)
				}
			}
		})
	}
}

func TestDexAPIProxyPassesStatusAndHidesToken(t *testing.T) {
	dex, addr := dexProxyFixture(t, dexReview())
	c := dexClient(t, addr, "dex-console")

	r, err := c.GetClient(context.Background(), &api.GetClientReq{Id: "known"})
	if err != nil || r.Client.GetName() != "Known" {
		t.Fatalf("known client: %v, %v", r, err)
	}
	// an upstream NotFound stays NotFound (the console's bootstrap tells "create" from "update" by it)
	_, err = c.GetClient(context.Background(), &api.GetClientReq{Id: "other"})
	if s, _ := status.FromError(err); s.Code() != codes.NotFound || s.Message() != "no such client" {
		t.Fatalf("upstream NotFound came back as %v", err)
	}
	for _, md := range dex.md {
		if v := md.Get("authorization"); len(v) != 0 {
			t.Fatalf("the token reached Dex: %v", v)
		}
	}
	if dex.hit != 2 {
		t.Fatalf("Dex saw %d calls, want 2", dex.hit)
	}
}

// The proxy flushes each message at once: an upstream status that comes without a body (a "trailers-only" answer) must arrive as the
// status every time, not as "closed the stream without sending trailers".
func TestDexAPIProxyStatusEveryTime(t *testing.T) {
	_, addr := dexProxyFixture(t, dexReview())
	c := dexClient(t, addr, "dex-console")
	for i := range 300 {
		if _, err := c.GetClient(context.Background(), &api.GetClientReq{Id: "other"}); status.Code(err) != codes.NotFound {
			t.Fatalf("call %d: %v", i, err)
		}
	}
}

// A call of 300 KiB (more than the 64 KiB that the proxy holds for a call that waits for its check) passes; one over the guard's
// limit of 1 MiB is refused as too large, not as a Dex that does not answer.
func TestDexAPIProxyLargeCalls(t *testing.T) {
	_, addr := dexProxyFixture(t, dexReview())
	c := dexClient(t, addr, "dex-console")
	if _, err := c.GetClient(context.Background(), &api.GetClientReq{Id: strings.Repeat("a", 300<<10)}); status.Code(err) != codes.NotFound {
		t.Fatalf("300 KiB: %v", err)
	}
	_, err := c.GetClient(context.Background(), &api.GetClientReq{Id: strings.Repeat("a", 2<<20)})
	if got := status.Code(err); got != codes.ResourceExhausted {
		t.Fatalf("2 MiB: %v (%v), want ResourceExhausted", got, err)
	}
}

func TestDexAPIProxyCannotCheck(t *testing.T) {
	rv := dexReview()
	rv.err = context.DeadlineExceeded
	_, addr := dexProxyFixture(t, rv)
	_, err := dexClient(t, addr, "dex-console").ListPasswords(context.Background(), &api.ListPasswordReq{})
	if got := status.Code(err); got != codes.Unavailable {
		t.Fatalf("code = %v, want Unavailable", got)
	}
}

func TestDexAPIProxyDexDown(t *testing.T) {
	// a proxy whose upstream is not there answers Unavailable, not an HTTP error that a gRPC client cannot read
	g := ServiceAccountGuard{Review: dexReview().review, Audience: DexAPIAudience, Subjects: []string{consoleSA}}
	ps := httptest.NewUnstartedServer(DexAPIProxy("127.0.0.1:1", g))
	ps.Config = DexAPIServer("", ps.Config.Handler)
	ps.Start()
	defer ps.Close()
	_, err := dexClient(t, strings.TrimPrefix(ps.URL, "http://"), "dex-console").ListPasswords(context.Background(), &api.ListPasswordReq{})
	if got := status.Code(err); got != codes.Unavailable {
		t.Fatalf("code = %v (%v), want Unavailable", got, err)
	}
}

func TestLimitListenLimitsConnections(t *testing.T) {
	ln, err := LimitListen("127.0.0.1:0", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 3)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()
	for range 3 {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	first, second := <-accepted, <-accepted
	select {
	case <-accepted:
		t.Fatal("a third connection was accepted while two were open")
	case <-time.After(200 * time.Millisecond):
	}
	_ = first.Close()
	_ = first.Close() // closing twice frees one place only
	select {
	case c := <-accepted:
		defer c.Close()
	case <-time.After(2 * time.Second):
		t.Fatal("the third connection was not accepted after one ended")
	}
	_ = second.Close()
}

// A refused call ends its connection (GOAWAY), so a caller with no valid token cannot keep a place; a call that passes does not.
func TestDexAPIProxyRefusalEndsConnection(t *testing.T) {
	dex := &dexBehind{}
	gs := grpc.NewServer()
	api.RegisterDexServer(gs, dex)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = gs.Serve(ln) }()
	t.Cleanup(gs.Stop)
	var conns atomic.Int32
	g := ServiceAccountGuard{Review: dexReview().review, Audience: DexAPIAudience, Subjects: []string{consoleSA}}
	ps := httptest.NewUnstartedServer(DexAPIProxy(ln.Addr().String(), g))
	ps.Config = DexAPIServer("", ps.Config.Handler)
	ps.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	ps.Start()
	t.Cleanup(ps.Close)
	addr := strings.TrimPrefix(ps.URL, "http://")

	refused := dexClient(t, addr, "")
	for range 3 {
		if _, err := refused.ListPasswords(context.Background(), &api.ListPasswordReq{}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("%v", err)
		}
	}
	if n := conns.Load(); n != 3 {
		t.Fatalf("3 refused calls used %d connections, want 3 (each refusal ends its connection)", n)
	}
	conns.Store(0)
	ok := dexClient(t, addr, "dex-console")
	for range 3 {
		if _, err := ok.ListPasswords(context.Background(), &api.ListPasswordReq{}); err != nil {
			t.Fatal(err)
		}
	}
	if n := conns.Load(); n != 1 {
		t.Fatalf("3 calls that passed used %d connections, want 1", n)
	}
}

func TestDexTokenFileReadsEachCall(t *testing.T) {
	f := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(f, []byte("one\n"), 0o600)
	c := DexTokenFile(f)
	if c.RequireTransportSecurity() {
		t.Fatal("the hop is plain HTTP/2 inside the cluster")
	}
	m, err := c.GetRequestMetadata(context.Background())
	if err != nil || m["authorization"] != "Bearer one" {
		t.Fatalf("%v, %v", m, err)
	}
	_ = os.WriteFile(f, []byte("two\n"), 0o600) // the kubelet replaces the file
	if m, _ = c.GetRequestMetadata(context.Background()); m["authorization"] != "Bearer two" {
		t.Fatalf("token not read again: %v", m)
	}
	if err := os.Remove(f); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetRequestMetadata(context.Background()); err == nil {
		t.Fatal("a missing token file must fail the call")
	}
}

// http.Server.Close waits for its accept loop: an Accept that waits for a free place must end when the listener is closed, or a proxy at its
// limit does not stop at SIGTERM.
func TestLimitListenCloseEndsAnAcceptThatWaits(t *testing.T) {
	ln, err := LimitListen("127.0.0.1:0", 1)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	held, err := ln.Accept() // the only place
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	done := make(chan error, 1)
	go func() { _, err := ln.Accept(); done <- err }() // waits for a place
	time.Sleep(100 * time.Millisecond)
	_ = ln.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Accept returned a connection from a closed listener")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Accept still waits for a place after Close")
	}
}
