package capture

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/tap"
)

// A refused call ends its context at once.
func TestRefusedCallEndsItsContextAtOnce(t *testing.T) {
	srv := &Server{Limits: Limits{Texts: 1000, Rows: 1000, MaxMessage: 1 << 20, MaxExports: 4}, Metrics: NewMetrics(prometheus.NewRegistry())}
	srv.inflight.Store(800) // over three quarters of Texts: tap refuses the export as busy
	var mu sync.Mutex
	var streamCtx context.Context
	g := grpc.NewServer(grpc.InTapHandle(func(ctx context.Context, info *tap.Info) (context.Context, error) {
		mu.Lock()
		streamCtx = ctx
		mu.Unlock()
		return srv.tap(ctx, info)
	}))
	collectortrace.RegisterTraceServiceServer(g, srv)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go g.Serve(lis)
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); g.Stop() })

	rpcCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := collectortrace.NewTraceServiceClient(conn).Export(rpcCtx, &collectortrace.ExportTraceServiceRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("a busy receiver answered %v", err)
	}
	mu.Lock()
	ctx := streamCtx
	mu.Unlock()
	if ctx == nil {
		t.Fatal("tap was not called")
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the refused call kept its context until the deadline")
	}
}
