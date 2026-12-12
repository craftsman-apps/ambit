package capture

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// Against a real ClickHouse (skipped unless AMBIT_TEST_CLICKHOUSE_ADDR is set; the user must be allowed to create databases and users):
// the tables are made by the DDL, the receiver's user can insert into the content table and cannot read it, cannot write the audit
// table, and the sealed bytes come back as they went in.
func TestReceiverUserCanOnlyInsert(t *testing.T) {
	addr := os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Skip("AMBIT_TEST_CLICKHOUSE_ADDR is not set")
	}
	adminUser, adminPass := os.Getenv("AMBIT_TEST_CLICKHOUSE_USER"), os.Getenv("AMBIT_TEST_CLICKHOUSE_PASSWORD")
	exec := func(user, pass, q string) (string, error) {
		req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/?"+url.Values{"default_format": {"TSV"}}.Encode(), strings.NewReader(q))
		req.SetBasicAuth(user, pass)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			return "", fmt.Errorf("%d: %s", resp.StatusCode, b)
		}
		return strings.TrimSpace(string(b)), nil
	}
	admin := func(q string) string {
		t.Helper()
		out, err := exec(adminUser, adminPass, q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return out
	}
	db := "capture_live_test"
	admin("DROP DATABASE IF EXISTS " + db)
	admin("CREATE DATABASE " + db)
	t.Cleanup(func() { admin("DROP DATABASE IF EXISTS " + db); admin("DROP USER IF EXISTS " + ReceiverUser + "_t") })
	admin("USE " + db) // each statement is its own request: qualify the table names instead
	for _, ddl := range []string{CaptureDDL(), AuditDDL(30)} {
		admin(strings.Replace(ddl, "IF NOT EXISTS ", "IF NOT EXISTS "+db+".", 1))
	}
	user := ReceiverUser + "_t"
	admin("DROP USER IF EXISTS " + user)
	admin("CREATE USER " + user + " IDENTIFIED BY 'recv-pw'")
	admin("GRANT INSERT ON " + db + "." + CaptureTable + " TO " + user)

	ch := &ClickHouse{Addr: addr, User: user, Password: "recv-pw", Database: db}
	sealed := []byte{0, 1, 2, 255, 254, '\'', '\\', '\n', 0}
	rows := []Row{
		{TS: time.Now(), Window: "w1", SubjectHash: "0102030405060708090a0b0c0d0e0f10", StepID: "00f067aa0ba902b7", CallID: "c-1", Part: PartAnswer, Sealed: sealed,
			PlainBytes: 42, Cut: true, Masked: 3, ExpiresAt: time.Now().Add(time.Hour)},
		{TS: time.Now(), Window: "w1", SubjectHash: "0102030405060708090a0b0c0d0e0f10", StepID: "00f067aa0ba902b8", Part: PartPrompt, Seq: 4,
			MsgHash: "ffffffffffffffffffffffffffffffff", Note: NoteReference, ExpiresAt: time.Now().Add(time.Hour)},
	}
	if err := ch.Insert(context.Background(), rows); err != nil {
		t.Fatalf("the receiver's user cannot insert: %v", err)
	}
	want := "2\t9\t000102FFFE275C0A00\t4\tFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF\t0102030405060708090A0B0C0D0E0F10"
	if got := admin("SELECT count(), sum(length(sealed)), hex(anyIf(sealed, part = 'answer')), anyIf(seq, note = 'reference'), anyIf(hex(msg_hash), note = 'reference'), any(hex(subject_hash)) FROM " + db + "." + CaptureTable); got != want {
		t.Fatalf("stored = %q, want %q", got, want)
	}
	if _, err := exec(user, "recv-pw", "SELECT count() FROM "+db+"."+CaptureTable); err == nil || !strings.Contains(err.Error(), "ACCESS_DENIED") && !strings.Contains(err.Error(), "Not enough privileges") {
		t.Fatalf("the receiver's user can read the table: %v", err)
	}
	if _, err := exec(user, "recv-pw", "INSERT INTO "+db+"."+AuditTable+" (time) VALUES (now())"); err == nil {
		t.Fatal("the receiver's user can write the audit table")
	}
	if _, err := exec(user, "recv-pw", "ALTER TABLE "+db+"."+CaptureTable+" DELETE WHERE 1"); err == nil {
		t.Fatal("the receiver's user can delete")
	}
}
