package capture

import (
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEncodeRowsRowBinary(t *testing.T) {
	r := Row{TS: t0, Window: "w1", SubjectHash: "0102030405060708090a0b0c0d0e0f10", StepID: "ab", CallID: "c", Part: PartAnswer, Seq: 3,
		MsgHash: "", Note: "", Sealed: []byte{0, 255, 7}, PlainBytes: 9, Cut: true, Masked: 2, ExpiresAt: t0.Add(time.Hour)}
	b, err := EncodeRows([]Row{r})
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint64(b) != uint64(t0.UnixNano()) {
		t.Fatal("ts")
	}
	b = b[8:]
	if b[0] != 2 || string(b[1:3]) != "w1" {
		t.Fatal("window")
	}
	b = b[3:]
	if b[0] != 1 || b[15] != 16 {
		t.Fatal("subject hash")
	}
	// ... the rest: step, call, part (length-prefixed), seq, msg_hash (16 zero bytes), note, sealed with binary bytes, sizes, flags.
	rest := b[16:]
	want := []byte{2, 'a', 'b', 1, 'c', 6, 'a', 'n', 's', 'w', 'e', 'r', 3, 0}
	want = append(want, make([]byte, 16)...)
	want = append(want, 0, 3, 0, 255, 7)
	if string(rest[:len(want)]) != string(want) {
		t.Fatalf("got %v, want %v", rest[:len(want)], want)
	}
	tail := rest[len(want):]
	if binary.LittleEndian.Uint32(tail) != 9 || tail[4] != 1 || binary.LittleEndian.Uint16(tail[5:]) != 2 ||
		binary.LittleEndian.Uint32(tail[7:]) != uint32(t0.Add(time.Hour).Unix()) || len(tail) != 11 {
		t.Fatalf("tail = %v", tail)
	}
}

func TestEncodeRowsRefusesABadHash(t *testing.T) {
	if _, err := EncodeRows([]Row{{SubjectHash: "xyz"}}); err == nil {
		t.Fatal("a bad hash was encoded")
	}
}

func TestClickHouseInsertIsOneInsertStatement(t *testing.T) {
	var query, user, pass, async, wait string
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query().Get("query")
		async, wait = r.URL.Query().Get("async_insert"), r.URL.Query().Get("wait_end_of_query")
		user, pass, _ = r.BasicAuth()
		body, _ := io.ReadAll(r.Body)
		n = len(body)
	}))
	defer srv.Close()
	ch := &ClickHouse{Addr: strings.TrimPrefix(srv.URL, "http://"), User: ReceiverUser, Password: "pw", Database: "otel"}
	row := Row{TS: t0, Window: "w1", SubjectHash: "0102030405060708090a0b0c0d0e0f10", ExpiresAt: t0}
	if err := ch.Insert(context.Background(), []Row{row}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(query, "INSERT INTO ambit_capture_v1 (") || !strings.HasSuffix(query, "FORMAT RowBinary") || user != ReceiverUser || pass != "pw" || n == 0 || async != "0" || wait != "1" {
		t.Fatalf("query %q user %q body %d", query, user, n)
	}
}

func TestClickHouseInsertReportsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Code: 497. DB::Exception: user: Not enough privileges. To execute this query, it's necessary to have the grant INSERT ON x (ACCESS_DENIED) row 'jane@acme.com'", http.StatusForbidden)
	}))
	defer srv.Close()
	ch := &ClickHouse{Addr: strings.TrimPrefix(srv.URL, "http://"), User: "x", Database: "otel"}
	err := ch.Insert(context.Background(), []Row{{SubjectHash: "0102030405060708090a0b0c0d0e0f10"}})
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "code 497 ACCESS_DENIED") || strings.Contains(err.Error(), "jane@") {
		t.Fatalf("err = %v", err)
	}
}
