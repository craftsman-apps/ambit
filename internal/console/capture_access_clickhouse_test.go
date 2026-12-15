package console

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/capture"
)

// The capture side of the Sessions pages and the access store on a real ClickHouse (skipped unless AMBIT_TEST_CLICKHOUSE_ADDR is set).

func TestCaptureAccessStoreOnClickHouse(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	st := ClickHouseCaptureStore{DB: a.DB}
	now := time.Now().UTC().Truncate(time.Second)
	// the records: a start, two views of one step, a download
	for _, r := range []CaptureAccess{
		{Time: now, Actor: "sec.lead@corp.example", Roles: "admin", Action: "start", Window: "cw-1", Case: "Case 1", Detail: `{"scope":{"kind":"people"}}`},
		{Time: now.Add(time.Second), Actor: "a1@corp.example", Roles: "admin", Action: "view", Window: "cw-1", Steps: []string{"aaaa000000000001"}, Case: "Case 1", Items: 1, Bytes: 12, Subjects: 1, SubjectHash: strings.Repeat("ab", 16)},
		{Time: now.Add(2 * time.Second), Actor: "a2@corp.example", Roles: "admin", Action: "view", Window: "cw-1", Steps: []string{"aaaa000000000001"}, Case: "Case 1", Items: 1},
		{Time: now.Add(3 * time.Second), Actor: "a1@corp.example", Roles: "admin,bootstrap", Action: "download", Window: "cw-1", Case: "Case 1", Items: 2, Downloads: 1, FileSHA256: strings.Repeat("c", 64), AuthTime: now},
	} {
		if err := st.InsertAccess(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	stats, err := st.WindowStats(ctx)
	if err != nil || stats["cw-1"].Views != 2 || stats["cw-1"].Downloads != 1 || stats["cw-1"].RowsDeleted {
		t.Fatalf("%+v %v", stats, err)
	}
	views, err := st.StepViews(ctx, "cw-1", "aaaa000000000001", 5)
	if err != nil || len(views) != 2 || views[0].By != "a2@corp.example" {
		t.Fatalf("%+v %v", views, err)
	}
	// the content: sealed bytes survive, an expired row is not read, a reference is found by subject and message hash
	subj, msg := strings.Repeat("0a", 16), strings.Repeat("1b", 16)
	ins := func(step, part, note, sealed string, plain int, expires string) {
		q := "INSERT INTO " + capture.CaptureTable + " (ts, `window`, subject_hash, step_id, call_id, part, seq, msg_hash, note, sealed, plain_bytes, cut, masked_places, expires_at) VALUES (?, 'cw-1', unhex(?), ?, 'c', ?, 0, unhex(?), ?, ?, ?, 0, 2, " + expires + ")"
		m := strings.Repeat("0", 32)
		if part == "prompt-message" {
			m = msg
		}
		if _, err := a.DB.ExecContext(ctx, q, now, subj, step, part, m, note, sealed, plain); err != nil {
			t.Fatal(err)
		}
	}
	binary := "\x01\x00\xff\xfe sealed \x80"
	ins("aaaa000000000001", "prompt-message", "", binary, 10, "now() + 3600")
	ins("aaaa000000000002", "prompt-message", capture.NoteReference, "", 10, "now() + 3600")
	ins("aaaa000000000003", "answer", "", "old", 3, "now() - 10")
	c, err := st.Count(ctx, "cw-1", nil, now)
	if err != nil || c.Steps != 2 || c.Items != 2 || c.PlainBytes != 20 || c.Subjects != 1 || c.LastExpiry.Before(now) {
		t.Fatalf("%+v %v", c, err)
	}
	rows, err := st.Rows(ctx, "cw-1", []string{"aaaa000000000001"}, now)
	if err != nil || len(rows) != 1 || string(rows[0].Sealed) != binary || rows[0].SubjectHash != subj || rows[0].MsgHash != msg || rows[0].Masked != 2 || rows[0].Part != "prompt-message" {
		t.Fatalf("%+v %v", rows, err)
	}
	if rows, _ := st.Rows(ctx, "cw-1", nil, now); len(rows) != 2 {
		t.Fatalf("the expired row was read: %d rows", len(rows))
	}
	// The retention is measured at the time the caller gives, not at the clock of the database: an hour earlier the old row is still there, two hours
	// later nothing is.
	if rows, _ := st.Rows(ctx, "cw-1", nil, now.Add(-time.Hour)); len(rows) != 3 {
		t.Fatalf("at an earlier time the row is not yet past its retention: %d rows", len(rows))
	}
	if rows, _ := st.Rows(ctx, "cw-1", nil, now.Add(2*time.Hour)); len(rows) != 0 {
		t.Fatalf("at a later time every row is past its retention: %d rows", len(rows))
	}
	if ids, err := st.StepIDs(ctx, "cw-1", nil, now); err != nil || len(ids) != 2 || ids[0] != "aaaa000000000001" || ids[1] != "aaaa000000000002" {
		t.Fatalf("the steps, not expired: %v %v", ids, err)
	}
	if ids, _ := st.StepIDs(ctx, "cw-1", []string{"a' OR 1=1 --"}, now); len(ids) != 0 {
		t.Fatalf("a step ID is a value: %v", ids)
	}
	refs, err := st.References(ctx, "cw-1", []CaptureRef{{subj, msg}, {subj, "not hex"}}, now)
	if err != nil || len(refs) != 1 || refs[0].StepID != "aaaa000000000001" {
		t.Fatalf("%+v %v", refs, err)
	}
	if rows, _ := st.Rows(ctx, "cw-1", []string{"a' OR 1=1 --"}, now); len(rows) != 0 {
		t.Fatalf("a step ID is a value: %+v", rows)
	}
}

func TestSessionsShowWhereContentIsCapturedOnClickHouse(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	if err := EnsureCaptureTables(ctx, a.DB, 30); err != nil {
		t.Fatal(err)
	}
	mux := stepsMux(a)
	mcpStep(t, a, stepsT0, "dana@example.com", "github", "list", rec{"span.id": "aaaa000000000001", "ambit.session.client": "k1"})
	mcpStep(t, a, stepsT0.Add(time.Minute), "dana@example.com", "github", "list", rec{"span.id": "aaaa000000000002", "ambit.session.client": "k1"})
	mcpStep(t, a, stepsT0, "erin@example.com", "github", "list", rec{"span.id": "bbbb000000000001", "ambit.session.client": "k2"})
	mcpStep(t, a, stepsT0, "fay@example.com", "github", "list", rec{"span.id": "cccc000000000001", "ambit.session.client": "k3"}) // its content has expired
	put := func(span, expires string) {
		if _, err := a.DB.ExecContext(ctx, "INSERT INTO "+capture.CaptureTable+" (ts, `window`, subject_hash, step_id, part, sealed, expires_at) VALUES (?, 'cw-9', unhex('0102030405060708090a0b0c0d0e0f10'), ?, 'result', 'x', "+expires+")", stepsT0, span); err != nil {
			t.Fatal(err)
		}
	}
	put("aaaa000000000002", "toDateTime('2099-01-01 00:00:00')")
	put("cccc000000000001", "toDateTime('2020-01-01 00:00:00')")
	list := getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&by=person&limit=200", 200)
	got := map[string]bool{}
	var dana SessionRow
	for _, r := range list.Sessions {
		got[r.Value] = r.Captured
		if r.Value == "dana@example.com" {
			dana = r
		}
	}
	if !got["dana@example.com"] || got["erin@example.com"] || got["fay@example.com"] {
		t.Fatalf("captured flags: %v", got)
	}
	// the replay marks the step, and names its window
	ans := getJSON[SessionAnswer](t, mux, dana.Address+"?"+stepsDay, 200)
	var marked int
	for _, s := range ans.Steps {
		if s.Captured {
			marked++
			if s.SpanID != "aaaa000000000002" || s.CaptureWindow != "cw-9" {
				t.Errorf("%+v", s)
			}
		}
	}
	if marked != 1 || len(ans.Steps) != 2 {
		t.Fatalf("%d marked of %d", marked, len(ans.Steps))
	}
	// the list of an install that never made the capture table answers as before
	if _, err := a.DB.ExecContext(ctx, "DROP TABLE "+capture.CaptureTable+" SYNC"); err != nil {
		t.Fatal(err)
	}
	a.capChecked = time.Time{}
	list = getJSON[SessionsAnswer](t, mux, "/api/sessions?"+stepsDay+"&by=person&limit=200", 200)
	for _, r := range list.Sessions {
		if r.Captured || list.CardFieldsMissing {
			t.Fatalf("without the table: %+v", r)
		}
	}
	_ = httptest.NewRecorder
}

func TestReachOfAScopeOnClickHouse(t *testing.T) {
	a := stepsDB(t)
	ctx := context.Background()
	for _, ddl := range callsDDL(30) {
		if _, err := a.DB.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		mcpStep(t, a, now.Add(-time.Duration(i)*time.Hour), "dana@example.com", "github", "list", rec{"jwt.groups": `["staff"]`})
	}
	mcpStep(t, a, now, "erin@example.com", "github", "list", nil)
	mcpStep(t, a, now, "erin@example.com", "wiki", "search", rec{"ambit.agent": "wiki-bot"})
	mcpStep(t, a, now.AddDate(0, 0, -10), "dana@example.com", "github", "list", nil) // outside the 7 days
	r := AuditSteps{A: a}
	for name, tc := range map[string]struct {
		scope         v1.CaptureScope
		people, calls int64
	}{
		"person":      {v1.CaptureScope{People: []string{"Dana@Example.com"}}, 1, 3},
		"server":      {v1.CaptureScope{Servers: []string{"github"}}, 2, 4},
		"agent":       {v1.CaptureScope{Agents: []string{"wiki-bot"}}, 1, 1},
		"group":       {v1.CaptureScope{Groups: []string{"staff"}}, 1, 3},
		"nobody":      {v1.CaptureScope{People: []string{"nobody@example.com"}}, 0, 0},
		"a quote":     {v1.CaptureScope{People: []string{"a'b@example.com"}}, 0, 0},
		"two persons": {v1.CaptureScope{People: []string{"dana@example.com", "erin@example.com"}}, 2, 5},
	} {
		p, c, err := r.Reach(ctx, tc.scope, nil)
		if err != nil || p != tc.people || c != tc.calls {
			t.Errorf("%s: %d people, %d calls, %v; want %d, %d", name, p, c, err, tc.people, tc.calls)
		}
	}
}
