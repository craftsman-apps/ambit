package console

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	chproto "github.com/ClickHouse/ch-go/proto"
	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/column"
	"github.com/ClickHouse/clickhouse-go/v2/lib/proto"
)

// A fake ClickHouse HTTP interface for the memory tests (#1123). It sends ClickHouse native blocks of the calls query,
// honouring the request's max_block_size setting (default 65409, ClickHouse's default). The console's memory with a
// real ClickHouse grew with this block size, not with the number of rows. The database/sql fake in evidence_test.go
// returns one row at a time and cannot show it. All response blocks are encoded before the test measures the heap.
type nativeCH struct {
	rows int64
	wide int // bytes in the two long text columns (error and path); 0: short values

	mu         sync.Mutex
	blocks     map[int][]byte // rows in the block → encoded native block
	fixed      map[string][]byte
	helloBlock []byte
	engine     []byte
	blockSize  int // the max_block_size of the last calls query; 0 when it was not set
}

const nativeCHDefaultBlockSize = 65409

// The 40 columns that evidenceCallsSQL returns, in the order writeCalls scans them.
func callBlockColumnTypes() []string {
	types := []string{"DateTime64(9)"}
	for i := 2; i <= 40; i++ {
		switch i {
		case 10, 11:
			types = append(types, "Int64")
		case 33:
			types = append(types, "Bool")
		default:
			types = append(types, "String")
		}
	}
	return types
}

func callBlockColumnNames() []string {
	out := make([]string, 40)
	for i := range out {
		out[i] = fmt.Sprintf("c%d", i+1)
	}
	return out
}

// callBlockRow is one gateway record in the columns of evidenceCallsSQL: the fields a busy day's calls have.
func callBlockRow(i, wide int) []any {
	errText, path := "", "/v1/chat/completions"
	if wide > 0 {
		errText, path = strings.Repeat("e", wide), strings.Repeat("p", wide)
	}
	return []any{
		evT0.Add(time.Duration(i) * time.Millisecond), "ana@example.com", "ambit-system/ambit-llm", "tools/call", "github", "list_issues",
		"gpt-5", "200", errText, int64(12), int64(3), "", "", "", "k1", "jwt", "sub-ana", "enforce", "", "3f9a1c0e2b7d", "n/a",
		path, "", "", fmt.Sprintf("call-%d", i), "grok-y", "person", "ana@example.com", "grok", "", "", "private",
		i%9 == 4, "", "", "", "", "ab12cd34ef56ab12", "", "p-aaaaaaaaaaaaaaaaaaaaaaaa",
	}
}

func encodeNativeBlock(rows [][]any, cols, types []string) []byte {
	b := proto.NewBlock()
	for i, name := range cols {
		if err := b.AddColumn(name, column.Type(types[i])); err != nil {
			panic(err)
		}
	}
	for _, r := range rows {
		if err := b.Append(r...); err != nil {
			panic(err)
		}
	}
	var buf chproto.Buffer
	if err := b.Encode(&buf, uint64(clickhouse.ClientTCPProtocolVersion)); err != nil {
		panic(err)
	}
	return append([]byte(nil), buf.Buf...)
}

func emptyNativeBlock(cols int) []byte {
	names, types := make([]string, cols), make([]string, cols)
	for i := range names {
		names[i], types[i] = fmt.Sprintf("c%d", i), "String"
	}
	return encodeNativeBlock(nil, names, types)
}

func (f *nativeCH) callsBlock(n int) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.blocks == nil {
		f.blocks = map[int][]byte{}
	}
	if b, ok := f.blocks[n]; ok {
		return b
	}
	rows := make([][]any, n)
	for i := range rows {
		rows[i] = callBlockRow(i, f.wide)
	}
	b := encodeNativeBlock(rows, callBlockColumnNames(), callBlockColumnTypes())
	f.blocks[n] = b
	return b
}

func (f *nativeCH) hello() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.helloBlock == nil {
		f.helloBlock = encodeNativeBlock([][]any{{"test", "26.9.1.1", uint32(clickhouse.ClientTCPProtocolVersion), "UTC", uint8(0)}},
			[]string{"displayName()", "version()", "revision()", "serverTimezone()", "toUInt8(getSetting('readonly'))"},
			[]string{"String", "String", "UInt32", "String", "UInt8"})
	}
	return f.helloBlock
}

func (f *nativeCH) fixedBlock(q string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fixed == nil {
		f.fixed = map[string][]byte{}
	}
	if b, ok := f.fixed[q]; ok {
		return b, true
	}
	var b []byte
	switch q {
	case captureTableSQL:
		b = encodeNativeBlock([][]any{{uint64(0)}}, []string{"count()"}, []string{"UInt64"})
	case oldestRecordSQL:
		b = encodeNativeBlock([][]any{{uint64(f.rows), evT0.AddDate(0, -3, 0)}}, []string{"count()", "min(Timestamp)"}, []string{"UInt64", "DateTime64(9)"})
	case evidenceCountSQL:
		b = encodeNativeBlock([][]any{{uint64(f.rows)}}, []string{"count()"}, []string{"UInt64"})
	case evidenceAppSQL:
		b = emptyNativeBlock(13)
	case evidenceRefusalsSQL:
		b = emptyNativeBlock(12)
	case evidenceCompressionSQL:
		b = emptyNativeBlock(13)
	case evidenceGuardRecordsSQL:
		b = emptyNativeBlock(11)
	case auditGapsSQL:
		b = emptyNativeBlock(4)
	case evidenceInjectionSQL:
		b = emptyNativeBlock(9)
	default:
		return nil, false
	}
	f.fixed[q] = b
	return b, true
}

func (f *nativeCH) engineBlock() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.engine == nil {
		f.engine = encodeNativeBlock([][]any{{"MergeTree ORDER BY Timestamp"}}, []string{"engine_full"}, []string{"String"})
	}
	return f.engine
}

// prewarm encodes every block the fake serves before the test reads the heap baseline, so the server's own memory is
// not counted as the console's growth.
func (f *nativeCH) prewarm(blockSizes ...int) {
	_ = f.hello()
	_ = f.engineBlock()
	for _, q := range []string{captureTableSQL, oldestRecordSQL, evidenceCountSQL, evidenceAppSQL, evidenceRefusalsSQL, evidenceCompressionSQL, evidenceGuardRecordsSQL, evidenceInjectionSQL, auditGapsSQL} {
		_, _ = f.fixedBlock(q)
	}
	for _, n := range blockSizes {
		if n > 0 {
			_ = f.callsBlock(n)
		}
	}
}

func (f *nativeCH) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	q := string(body)
	if strings.Contains(q, "displayName()") {
		_, _ = w.Write(f.hello())
		return
	}
	if q == evidenceCallsSQL {
		size := nativeCHDefaultBlockSize
		if v := r.URL.Query().Get("max_block_size"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				http.Error(w, "max_block_size: "+v, http.StatusBadRequest)
				return
			}
			size = n
		}
		f.mu.Lock()
		f.blockSize = size
		f.mu.Unlock()
		for left := f.rows; left > 0; left -= int64(size) {
			n := size
			if int64(n) > left {
				n = int(left)
			}
			_, _ = w.Write(f.callsBlock(n))
		}
		return
	}
	if b, ok := f.fixedBlock(q); ok {
		_, _ = w.Write(b)
		return
	}
	if strings.Contains(q, "system.tables") {
		_, _ = w.Write(f.engineBlock())
		return
	}
	http.Error(w, "fake ClickHouse: unexpected query: "+q, http.StatusInternalServerError)
}

// TestAuditExportMemoryWithManyRows exports gateway records of one day from a fake ClickHouse that sends native
// blocks, and checks that the console's heap does not grow with the number of rows (#1123). With ClickHouse's
// default block size and the client's default two-block buffer the old code grew by hundreds of MiB; with the export's
// block settings the live heap grows by 4 to 15 MiB (measured on this test; the sampler collects before it reads the heap, so garbage that has not been freed yet does not count: with HeapInuse the growth was 69 and 75 MiB on a CI runner, #1155). The wide rows put 8 KiB in each of the two
// long text columns (error and path) of every record.
func TestAuditExportMemoryWithManyRows(t *testing.T) {
	const maxGrowth = 64 << 20
	cases := []struct {
		name string
		rows int64
		wide int
	}{
		{"200000 rows", 200_000, 0},
		{"1000000 rows", 1_000_000, 0},
		{"wide rows", int64(4*exportBlockRows + 1), 8 << 10},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &nativeCH{rows: tc.rows, wide: tc.wide}
			// The blocks the console will request (its block size and the remaining rows of the last block), and the
			// default block size of an old console, are encoded before the baseline.
			sizes := []int{exportBlockRows, int(tc.rows % int64(exportBlockRows))}
			if tc.wide == 0 {
				sizes = append(sizes, nativeCHDefaultBlockSize, int(tc.rows%int64(nativeCHDefaultBlockSize)))
			}
			f.prewarm(sizes...)
			srv := httptest.NewServer(f)
			t.Cleanup(srv.Close)
			db := clickhouse.OpenDB(clickhouseOptions(ClickHouse{Addr: strings.TrimPrefix(srv.URL, "http://"), User: "ambit", Database: "otel"}))
			t.Cleanup(func() { _ = db.Close() })

			e := newEvidenceFixture(t, nil)
			e.cat.Audit = &Audit{DB: db}
			e.cat.Evidence.MaxRows = tc.rows

			runtime.GC()
			var base runtime.MemStats
			runtime.ReadMemStats(&base)
			var peak uint64
			stop := make(chan struct{})
			done := make(chan struct{})
			go func() {
				defer close(done)
				var m runtime.MemStats
				for {
					select {
					case <-stop:
						return
					case <-time.After(50 * time.Millisecond):
						// The live heap after a collection: HeapInuse also counts garbage that the collector has not freed
						// yet, which grew the number by 10 to 25 MiB on a loaded CI runner (#1155).
						runtime.GC()
						runtime.ReadMemStats(&m)
						if m.HeapAlloc > peak {
							peak = m.HeapAlloc
						}
					}
				}
			}()

			req, _ := http.NewRequestWithContext(t.Context(), "GET", e.srv.URL+"/api/evidence/audit.zip?from=2026-10-01&to=2026-10-01", nil)
			req.AddCookie(e.admin)
			t0 := time.Now()
			resp, err := e.srv.Client().Do(req)
			if err != nil {
				close(stop)
				<-done
				t.Fatal(err)
			}
			size, err := io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			close(stop)
			<-done
			if err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("export: status %d, %d bytes, %v", resp.StatusCode, size, err)
			}
			hist := e.history(t)
			if len(hist) != 2 || hist[1].Result != "complete" || hist[1].Rows != tc.rows {
				t.Fatalf("history %+v", hist)
			}
			f.mu.Lock()
			block := f.blockSize
			f.mu.Unlock()
			growth := int64(peak) - int64(base.HeapAlloc)
			t.Logf("exported %d rows (wide %d) in %v (ZIP %d MiB), max_block_size %d; live Go heap: %d MiB before, peak %d MiB, growth %d MiB",
				tc.rows, tc.wide, time.Since(t0).Round(time.Millisecond), size>>20, block, base.HeapAlloc>>20, peak>>20, growth>>20)
			if growth >= maxGrowth {
				t.Errorf("heap grew by %d MiB, want under %d MiB (max_block_size %d)", growth>>20, maxGrowth>>20, block)
			}
		})
	}
}
