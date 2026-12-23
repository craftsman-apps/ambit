package console

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// The gateway records the path and the query of each request, so an address that was in a URL is in url.path or url.query.
// The printed statements empty both fields of such a row and keep the row. They run here on the collector's own table.
func TestEraseStatementsEmptyAnAddressInASearchedURL(t *testing.T) {
	addr := os.Getenv("AMBIT_TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Skip("set AMBIT_TEST_CLICKHOUSE_ADDR=host:port to run the erase statements against a ClickHouse")
	}
	ctx := context.Background()
	name := fmt.Sprintf("ambit_test_%d", time.Now().UnixNano())
	db := clickhouse.OpenDB(&clickhouse.Options{Protocol: clickhouse.HTTP, Addr: []string{addr}, Auth: clickhouse.Auth{Database: "default", Username: "default"}})
	defer db.Close()
	exec := func(ctx context.Context, q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(ctx, "CREATE DATABASE "+name)
	defer db.ExecContext(ctx, "DROP DATABASE "+name)
	ddl, err := os.ReadFile("testdata/otel_logs.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(ctx, strings.ReplaceAll(string(ddl), "otel.otel_logs", name+".otel_logs"))

	const email = "ann+ops@acme.com"
	seg := func(v string) string { return base64.RawURLEncoding.EncodeToString([]byte(v)) }
	type row struct {
		id, path, query string
		emptied         bool
	}
	rows := []row{
		{"path as written", "/api/people/ann+ops@acme.com/resolve", "", true},
		{"path percent-encoded", "/api/people/ann%2Bops%40acme.com/resolve", "", true},
		{"path partly encoded, other case", "/api/people/Ann+Ops%40ACME.com/resolve", "", true},
		{"query as written", "/api/audit", "email=ann+ops@acme.com&from=2026-10-01", true},
		{"query percent-encoded, small hex, not first", "/api/usage", "from=2026-10-01&email=ann%2bops%40acme.com", true},
		{"console page query", "/settings/offboarding", "held=ANN%2BOPS%40acme.com", true},
		{"sessions segment", "/api/sessions/email/" + seg("Ann+Ops@acme.com") + "/1790000000", "all=0", true},
		{"sessions page segment", "/sessions/email/" + seg(email) + "/1790000000", "", true},
		// The console's own sign-in link: the address is in a URL that is a value of the query.
		{"in a URL inside the query", "/auth/login", "stepup=1&return=%2Fsettings%2Foffboarding%3Fheld%3Dann%252Bops%2540acme.com", true},
		{"sessions segment with an escape", "/api/sessions/email/" + fmt.Sprintf("%%%02X", seg(email)[0]) + seg(email)[1:], "", true},
		{"a percent sign of the address", "/api/audit", "email=ann%41@x.com", true},
		{"capital Greek, encoded", "/api/audit", "email=%CE%9F%CE%A3%40x.com", true},
		{"capital Greek as written", "/api/people/ΟΣ@x.com/resolve", "", true},
		// The lookup of an identity provider has the address between quotation marks.
		{"quoted in a filter, spaces as %20", "/scim/v2/Users", "filter=userName%20eq%20%22ann+ops@acme.com%22", true},
		{"quoted in a filter, spaces as plus signs", "/scim/v2/Users", "filter=userName+eq+%22ann%2Bops%40acme.com%22", true},
		{"another address quoted in a filter", "/scim/v2/Users", "filter=userName+eq+%22joann%2Bops%40acme.com%22", false},
		{"another in a URL inside the query", "/auth/login", "return=%2Fsettings%2Foffboarding%3Fheld%3Djoann%252Bops%2540acme.com", false},
		{"not UTF-8 once decoded", "/api/x/_w", "a=%FF", false},
		{"a longer name before", "/api/people/joann+ops@acme.com/resolve", "email=joann%2Bops%40acme.com", false},
		{"a longer name after", "/api/audit", "email=ann+ops@acme.com.au", false},
		{"part of a value", "/api/sessions", "q=mail+ann+ops@acme.com", false},
		{"sessions segment of another address", "/api/sessions/email/" + seg("joann+ops@acme.com") + "/1790000000", "", false},
		{"not base64 and not the address", "/v1/chat/completions", "a=%zz", false},
	}
	at := time.Now().UTC().Add(-time.Hour).Format("2006-01-02 15:04:05")
	for _, r := range rows {
		attrs := "'test.row':" + sq(r.id) + ",'ambit.identity':'jwt','url.path':" + sq(r.path)
		if r.query != "" {
			attrs += ",'url.query':" + sq(r.query)
		}
		exec(ctx, "INSERT INTO "+name+".otel_logs (Timestamp, LogAttributes) VALUES ('"+at+"', {"+attrs+"})")
	}
	exec(ctx, "INSERT INTO "+name+".otel_logs (Timestamp, LogAttributes) VALUES ('"+at+"', {'test.row':'no address fields','ambit.identity':'jwt'})")
	rows = append(rows, row{id: "no address fields"})

	// The addresses as the console holds them: in lower case.
	for _, erased := range []string{email, "ann%41@x.com", "οσ@x.com"} {
		var statement string
		for _, st := range eraseStatements(name, erased, nil) {
			if strings.Contains(st, "url.path") {
				statement = strings.TrimSuffix(st, ";")
			}
		}
		// ClickHouse runs an UPDATE later unless it is told to wait: the operator must be able to take "done" for done.
		if !strings.HasSuffix(statement, " SETTINGS mutations_sync = 2") {
			t.Fatalf("no statement that empties url.path and url.query and waits for it: %q", statement)
		}
		exec(ctx, statement)
	}

	for _, r := range rows {
		var path, query, identity string
		var keys uint64
		err := db.QueryRowContext(ctx, "SELECT LogAttributes['url.path'], LogAttributes['url.query'], LogAttributes['ambit.identity'], length(mapKeys(LogAttributes)) FROM "+
			name+".otel_logs WHERE LogAttributes['test.row'] = "+sq(r.id)).Scan(&path, &query, &identity, &keys)
		if err == sql.ErrNoRows {
			t.Errorf("%s: the row was deleted", r.id)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		wantPath, wantQuery := r.path, r.query
		if r.emptied {
			wantPath, wantQuery = "", ""
		}
		// The statement empties fields; it adds none and takes none away.
		wantKeys := uint64(2)
		if r.path != "" {
			wantKeys++
		}
		if r.query != "" {
			wantKeys++
		}
		if path != wantPath || query != wantQuery || identity != "jwt" || keys != wantKeys {
			t.Errorf("%s: path %q query %q identity %q keys %d, want %q %q jwt %d", r.id, path, query, identity, keys, wantPath, wantQuery, wantKeys)
		}
	}
}

// The statement in docs/offboarding.md is the one the console prints.
func TestOffboardingDocsHoldThePrintedURLStatement(t *testing.T) {
	docs, err := os.ReadFile("../../docs/offboarding.md")
	if err != nil {
		t.Fatal(err)
	}
	if want := eraseURLStatement("otel", "person@example.com") + ";"; !strings.Contains(string(docs), "\n"+want+"\n") {
		t.Errorf("docs/offboarding.md does not hold this line:\n%s", want)
	}
}
