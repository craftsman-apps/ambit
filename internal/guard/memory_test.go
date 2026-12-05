package guard

import (
	"encoding/json"
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/extmcp"
)

// bigResult is a tools/call result with one text of size bytes and an email at its end.
func bigResult(size int) []byte {
	text := strings.Repeat("customer record line\n", size/21) + "contact: someone@example.com"
	b, _ := json.Marshal(map[string]any{"content": []map[string]any{{"type": "text", "text": text}}})
	return b
}

// peakHeap runs f and returns the most heap in use at any 1 ms sample, minus what was in use before
// (the input the caller holds is part of that baseline).
//
// The garbage collector runs at GOGC=1 while f runs. Garbage that it has not freed yet counts as heap in use, and how
// much that is depends on when a collection starts and how fast it finishes, which varies on a loaded CI runner (the
// peak was 6.4 times the result there and 5.4 times on a quiet machine). The container sets GOMEMLIMIT
// (charts/ambit/templates/protection.yaml), which makes the collector run before the limit, so what must fit is the
// data that is alive at the same time, and that is what the test measures.
func peakHeap(f func()) uint64 {
	defer debug.SetGCPercent(debug.SetGCPercent(1))
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	base := m.HeapInuse
	var peak atomic.Uint64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var s runtime.MemStats
		for {
			runtime.ReadMemStats(&s)
			if s.HeapInuse > peak.Load() {
				peak.Store(s.HeapInuse)
			}
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	var once sync.Once
	stopSampler := func() { once.Do(func() { close(stop); <-done }) }
	defer stopSampler() // also when f ends the test (t.Fatalf)
	f()
	stopSampler()
	return max(peak.Load(), base) - base
}

func checkBig(t testing.TB, g *Guard, in []byte) {
	res, err := g.CheckResponse(t.Context(), &extmcp.McpResponse{ServiceNames: []string{"crm"}, Method: "tools/call", McpResponse: in})
	if err != nil || !strings.Contains(string(res.GetMutated()), "<EMAIL>") {
		t.Fatalf("not masked: %v", err)
	}
}

// BenchmarkMaskResult reports the peak extra heap (as a multiple of the result size) for 10 and 30 MiB results.
func BenchmarkMaskResult(b *testing.B) {
	for _, mib := range []int{10, 30} {
		b.Run(fmt.Sprintf("%dMiB", mib), func(b *testing.B) {
			in := bigResult(mib << 20)
			g := &Guard{Masker: Builtin{}}
			for range b.N {
				p := peakHeap(func() { checkBig(b, g, append([]byte(nil), in...)) })
				b.ReportMetric(float64(p)/float64(len(in)), "peak/size")
				b.ReportMetric(float64(p)/(1<<20), "peakMiB")
			}
		})
	}
}

// A 10 MiB result must not need more than 5 times its size on top of the input (issue 190: before the fix it needed
// 5.8 times counting uncollected garbage, and a 128 MiB container ran out of memory at 12 MiB). With the collector
// at GOGC=1 (see peakHeap) it needs 2.0 to 2.9 times (up to 3.3 on a loaded machine).
func TestMaskResultPeakMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("samples the heap")
	}
	in := bigResult(10 << 20)
	g := &Guard{Masker: Builtin{}}
	p := peakHeap(func() { checkBig(t, g, append([]byte(nil), in...)) })
	runtime.KeepAlive(in) // in is part of the baseline: it must stay alive until the sampler has stopped
	t.Logf("peak extra heap %.1f MiB for a %.1f MiB result (%.1f times)", float64(p)/(1<<20), float64(len(in))/(1<<20), float64(p)/float64(len(in)))
	if p > 5*uint64(len(in)) {
		t.Fatalf("peak extra heap is %d bytes, more than 5 times the result (%d bytes)", p, len(in))
	}
}

// A result with a number of 16 digits or more is decoded with exact numbers (issue 360), which holds a second copy
// of the result. It needs 3.3 times, up to 4.2 on a loaded machine; the limit is 6, as it was before peakHeap ran the
// collector at GOGC=1.
func TestMaskResultPeakMemoryWithLongNumber(t *testing.T) {
	if testing.Short() {
		t.Skip("samples the heap")
	}
	in := bigResult(10 << 20)
	in = append(in[:len(in)-1], []byte(`,"structuredContent":{"id":12345678901234567890}}`)...)
	g := &Guard{Masker: Builtin{}}
	p := peakHeap(func() { checkBig(t, g, append([]byte(nil), in...)) })
	runtime.KeepAlive(in) // in is part of the baseline: it must stay alive until the sampler has stopped
	t.Logf("peak extra heap %.1f MiB for a %.1f MiB result (%.1f times)", float64(p)/(1<<20), float64(len(in))/(1<<20), float64(p)/float64(len(in)))
	if p > 6*uint64(len(in)) {
		t.Fatalf("peak extra heap is %d bytes, more than 6 times the result (%d bytes)", p, len(in))
	}
}
