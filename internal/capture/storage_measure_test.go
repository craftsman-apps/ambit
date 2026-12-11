package capture

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	mrand "math/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

// Measures how many bytes ambit_capture_v1 takes on disk for 1,000 captured calls, for the sizing row in docs/performance.md. Off by default:
//
//	AMBIT_CAPTURE_STORAGE_MEASURE=1 AMBIT_TEST_CLICKHOUSE_ADDR=127.0.0.1:<http port> AMBIT_TEST_CLICKHOUSE_USER=... AMBIT_TEST_CLICKHOUSE_PASSWORD=... \
//	go test ./internal/capture -run TestCaptureStorageMeasure -v -timeout 30m
//
// It builds the rows as the receiver does (zstd at the default level, then Seal to a window key, one row for each text, a reference row for
// each prompt message that was stored before) and writes them with ClickHouse.Insert into a table made by CaptureDDL. The texts are
// slices of this repository's documents and Go files (English prose, code), of sizes that the shape below says. The sealed bytes are
// random, so the disk size is the sealed size plus the other columns: it does not depend on the corpus except through the zstd ratio.
// AMBIT_CAPTURE_MEASURE_CALLS (default 50,000) sets the number of captured calls.
func TestCaptureStorageMeasure(t *testing.T) {
	if os.Getenv("AMBIT_CAPTURE_STORAGE_MEASURE") != "1" {
		t.Skip("AMBIT_CAPTURE_STORAGE_MEASURE is not 1")
	}
	addr, user, pass := os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR"), os.Getenv("AMBIT_TEST_CLICKHOUSE_USER"), os.Getenv("AMBIT_TEST_CLICKHOUSE_PASSWORD")
	if addr == "" {
		t.Fatal("AMBIT_TEST_CLICKHOUSE_ADDR is not set")
	}
	n := 50_000
	if v := os.Getenv("AMBIT_CAPTURE_MEASURE_CALLS"); v != "" {
		fmt.Sscan(v, &n)
	}
	exec := func(q string) string {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/?"+url.Values{"default_format": {"TSV"}}.Encode(), strings.NewReader(q))
		req.SetBasicAuth(user, pass)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", q, resp.StatusCode, b)
		}
		return strings.TrimSpace(string(b))
	}
	const db = "capture_measure"
	exec("DROP DATABASE IF EXISTS " + db)
	exec("CREATE DATABASE " + db)
	t.Cleanup(func() { exec("DROP DATABASE IF EXISTS " + db) })
	exec(strings.Replace(CaptureDDL(), "IF NOT EXISTS ", "IF NOT EXISTS "+db+".", 1))

	prose, code := corpus(t)
	rng := mrand.New(mrand.NewSource(1))
	// size draws a length between lo and hi bytes, spread evenly on a log scale (many short texts, a few long ones).
	size := func(lo, hi int) int {
		return int(math.Exp(math.Log(float64(lo)) + rng.Float64()*(math.Log(float64(hi))-math.Log(float64(lo)))))
	}
	piece := func(src []byte, n int) []byte {
		if n >= len(src) {
			return src
		}
		off := rng.Intn(len(src) - n)
		for off > 0 && src[off-1] != '\n' { // start at a line
			off--
		}
		return src[off:min(off+n, len(src))]
	}
	msg := func(role string, body []byte) []byte {
		b, _ := json.Marshal(map[string]string{"role": role, "content": string(body)})
		return b
	}

	priv, _ := ecdh.X25519().GenerateKey(rand.Reader)
	zw, _ := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedDefault))
	ch := &ClickHouse{Addr: addr, User: user, Password: pass, Database: db}
	window := "cw-measure"
	start := time.Now().UTC().Truncate(24 * time.Hour).Add(-36 * time.Hour)
	expires := time.Now().Add(7 * 24 * time.Hour)

	var batch []Row
	var plain, sealedSum, textRows, refRows int
	flush := func() {
		if len(batch) == 0 {
			return
		}
		if err := ch.Insert(context.Background(), batch); err != nil {
			t.Fatal(err)
		}
		batch = batch[:0]
	}
	subjects := make([]string, 300)
	for i := range subjects {
		h := make([]byte, 16)
		rng.Read(h)
		subjects[i] = hex.EncodeToString(h)
	}
	hashOf := func() string { h := make([]byte, 16); rng.Read(h); return hex.EncodeToString(h) }
	var clock time.Time
	// add stores one text as a row: compressed, sealed, with the row's own columns.
	add := func(call, subject, part string, seq int, msgHash string, body []byte) {
		compressed := zw.EncodeAll(body, nil)
		step := fmt.Sprintf("%016x", rng.Uint64())
		sealed, err := Seal(priv.PublicKey(), Where{Window: window, SubjectHash: subject, Step: step, Part: part, Message: msgHash, Seq: uint16(seq)}, compressed)
		if err != nil {
			t.Fatal(err)
		}
		plain += len(body)
		sealedSum += len(sealed)
		textRows++
		batch = append(batch, Row{TS: clock, Window: window, SubjectHash: subject, StepID: step, CallID: call, Part: part, Seq: uint16(seq), MsgHash: msgHash,
			Sealed: sealed, PlainBytes: uint32(len(body)), ExpiresAt: expires})
	}
	ref := func(call, subject string, seq int, msgHash string) {
		refRows++
		batch = append(batch, Row{TS: clock, Window: window, SubjectHash: subject, StepID: fmt.Sprintf("%016x", rng.Uint64()), CallID: call, Part: PartPrompt, Seq: uint16(seq),
			MsgHash: msgHash, Note: NoteReference, ExpiresAt: expires})
	}

	// The shape of the calls (the numbers are in docs/performance.md): 55 % are model calls and 45 % are tool calls. A model call belongs
	// to a conversation of 10 calls: the prompt holds the whole conversation so far, and only the messages that are new since the earlier
	// call are stored (the system message once, then the last answer and the new user message); every other message is a reference row.
	// An answer is 0.5 to 5 KB, a user message 0.2 to 3 KB, a system message 3 KB; 30 % of the answers call a tool (150 to 500 B).
	// A tool call is its arguments (100 to 600 B) and its result (0.5 to 12 KB, half code and half text).
	calls := 0
	for calls < n {
		clock = start.Add(time.Duration(calls) * 3 * time.Second)
		subject := subjects[rng.Intn(len(subjects))]
		if rng.Float64() < 0.45 { // a tool call
			call := fmt.Sprintf("t-%d", calls)
			add(call, subject, PartArguments, 0, "", piece(code, size(100, 600)))
			src := prose
			if rng.Intn(2) == 0 {
				src = code
			}
			add(call, subject, PartResult, 0, "", piece(src, size(500, 12000)))
			calls++
			continue
		}
		var convo [][]byte // the messages of the conversation, as stored
		var hashes []string
		for turn := 0; turn < 10 && calls < n; turn++ {
			clock = start.Add(time.Duration(calls) * 3 * time.Second)
			call := fmt.Sprintf("m-%d", calls)
			first := len(convo) == 0
			if first {
				convo, hashes = append(convo, msg("system", piece(prose, 3000))), append(hashes, hashOf())
			}
			convo, hashes = append(convo, msg("user", piece(prose, size(200, 3000)))), append(hashes, hashOf())
			newFrom := len(convo) - 2 // the last answer and the new user message
			if first {
				newFrom = 0 // the system message and the first user message
			}
			for i := range convo {
				if i < newFrom {
					ref(call, subject, i, hashes[i])
				} else {
					add(call, subject, PartPrompt, i, hashes[i], convo[i])
				}
			}
			answer := piece(prose, size(500, 5000))
			add(call, subject, PartAnswer, 0, "", answer)
			if rng.Float64() < 0.3 {
				add(call, subject, PartToolCalls, 0, "", piece(code, size(150, 500)))
			}
			convo, hashes = append(convo, msg("assistant", answer)), append(hashes, hashOf())
			calls++
		}
		if len(batch) >= 5000 {
			flush()
		}
	}
	flush()

	exec("OPTIMIZE TABLE " + db + "." + CaptureTable + " FINAL")
	var rows, onDisk, raw, parts int
	fmt.Sscan(strings.ReplaceAll(exec("SELECT count(), sum(rows), sum(bytes_on_disk), sum(data_uncompressed_bytes) FROM system.parts WHERE active AND database = '"+db+"' AND table = '"+CaptureTable+"'"), "\t", " "), &parts, &rows, &onDisk, &raw)
	if rows != textRows+refRows {
		t.Fatalf("ClickHouse has %d rows, %d were written", rows, textRows+refRows)
	}
	per1000 := func(v int) float64 { return float64(v) / float64(calls) * 1000 }
	t.Logf("ClickHouse %s, %s", exec("SELECT version()"), time.Now().UTC().Format("2006-01-02"))
	t.Logf("%d captured calls: %d rows (%d with text, %d references), %d parts (a part for each window and day)", calls, rows, textRows, refRows, parts)
	t.Logf("plain text %d B, sealed %d B (%.1f %% of plain: zstd, and the seal's 61 B for each row)", plain, sealedSum, 100*float64(sealedSum)/float64(plain))
	t.Logf("ON DISK %d B = %.0f B/call = %.2f MB per 1,000 calls (uncompressed %d B = %.2f MB per 1,000 calls)", onDisk, float64(onDisk)/float64(calls), per1000(onDisk)/1e6, raw, per1000(raw)/1e6)
	t.Logf("rows per call %.2f; on disk beyond the sealed bytes: %.0f B per row (the receiver counts RowCost = %d B per row)", float64(rows)/float64(calls), float64(onDisk-sealedSum)/float64(rows), RowCost)
	for l := range strings.SplitSeq(exec("SELECT column, sum(column_data_compressed_bytes) FROM system.parts_columns WHERE active AND database = '"+db+"' AND table = '"+CaptureTable+"' GROUP BY column ORDER BY 2 DESC"), "\n") {
		t.Logf("COLUMN %s", strings.ReplaceAll(l, "\t", " B  "))
	}
}

// corpus is the documents (prose) and the Go files (code) of this repository, as one text each.
func corpus(t *testing.T) (prose, code []byte) {
	t.Helper()
	root := filepath.Join("..", "..")
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == ".worktrees" || d.Name() == "node_modules" || d.Name() == "vendor") {
			return filepath.SkipDir
		}
		switch {
		case strings.HasSuffix(p, ".md") && strings.Contains(p, "docs"):
			b, _ := os.ReadFile(p)
			prose = append(prose, b...)
		case strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go"):
			b, _ := os.ReadFile(p)
			code = append(code, b...)
		}
		return nil
	})
	if len(prose) < 1<<20 || len(code) < 1<<20 {
		t.Fatalf("corpus too small: %d B of prose, %d B of code", len(prose), len(code))
	}
	return prose, code
}
