package checks

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

const gib = 1 << 30

// disk builds ClickHouse's answer: the volume and the size of the partitions of the days before 2026-12-10 (age 0 is today).
func disk(total, free float64, perDay map[int]float64) string {
	var b strings.Builder
	fmt.Fprintf(&b, "disk\t%.0f\t%.0f\ntoday\t20261210\t0\n", total, free)
	base := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	for age, n := range perDay {
		fmt.Fprintf(&b, "day\t%s\t%.0f\n", base.AddDate(0, 0, -age).Format("20060102"), n)
	}
	return b.String()
}

// days gives every age from..to the same size.
func days(from, to int, n float64) map[int]float64 {
	m := map[int]float64{}
	for a := from; a <= to; a++ {
		m[a] = n
	}
	return m
}

func h9(t *testing.T, retention string, execOut string, execErr error) Result {
	t.Helper()
	ev := map[string]any{"enabled": true, "retention": retention}
	return one(t, "H9", fx{helm: &fakeHelm{all: map[string]any{"evidence": ev}},
		exec: func(string, []string) (string, error) { return execOut, execErr }})
}

func TestH9Projection(t *testing.T) {
	// A young store with fast growth: 10 GiB, 3 GiB used after 3 days of 1 GiB, retention 365 days: full in 7 days.
	r := h9(t, "8760h", disk(10*gib, 7*gib, days(0, 3, 1*gib)), nil)
	want(t, r, Warn, "the disk fills in 7 days; retention is 365 days")
	if !strings.Contains(r.Next, "evidence.clickhouse.storage") || !strings.Contains(r.Next, "evidence.retention") {
		t.Errorf("next = %q", r.Next)
	}
	// It fits: 10 MiB a day for 365 days is 3.6 GiB.
	want(t, h9(t, "8760h", disk(10*gib, 9*gib, days(0, 3, 10<<20)), nil), Pass, "does not fill within the retention of 365 days")
	// Retention shorter than the fill time: 1 GiB a day fills in 7 days, retention is 5 days: silent.
	want(t, h9(t, "120h", disk(10*gib, 7*gib, days(0, 3, 1*gib)), nil), Pass, "within the retention of 5 days")
	// Mature store, full of old data close to expiry: 9 GiB used, 30 days of 0.3 GiB, but new data is 0.01 GiB a day.
	m := days(31, 59, 0.3*gib)
	for a := 0; a <= 30; a++ {
		m[a] = 0.01 * gib
	}
	want(t, h9(t, "1440h", disk(10*gib, 0.5*gib, m), nil), Pass, "does not fill") // 60 days of retention; old days leave first
	// The same disk with new data twice as large as the old data does warn.
	for a := 0; a <= 30; a++ {
		m[a] = 0.6 * gib
	}
	want(t, h9(t, "1440h", disk(10*gib, 0.5*gib, m), nil), Warn, "the disk fills in")
	// Already full, also on a new install with no history.
	want(t, h9(t, "8760h", disk(10*gib, 0, days(0, 3, 1*gib)), nil), Warn, "the disk is full")
	want(t, h9(t, "8760h", disk(10*gib, 0, nil), nil), Warn, "the disk is full")
	// A table that keeps 30 days although the values say 365 (the collector sets the TTL once): the table counts.
	r = h9(t, "8760h", "ttl\t30\t0\n"+disk(10*gib, 7*gib, days(0, 3, 1*gib)), nil)
	want(t, r, Warn, "retention is 30 days")
	if !strings.Contains(r.Message, "evidence.retention says 365") {
		t.Errorf("%q", r.Message)
	}
	want(t, h9(t, "720h", "ttl\t5\t0\n"+disk(10*gib, 7*gib, days(0, 3, 1*gib)), nil), Pass, "within the retention of 5 days")
	// Huge numbers do not overflow or loop for long.
	want(t, h9(t, "876000h", disk(1e18, 9e17, days(0, 5, 1e15)), nil), Warn, "fills in")
}

func TestH9NotEnoughData(t *testing.T) {
	for name, perDay := range map[string]map[int]float64{
		"a new install": {},
		"today only":    {0: 5 * gib},
		"one full day":  {0: 1 * gib, 1: 1 * gib},
		"zero growth":   days(0, 5, 0),
		"only old days": {40: 1 * gib, 41: 1 * gib},
	} {
		t.Run(name, func(t *testing.T) {
			r := h9(t, "8760h", disk(10*gib, 5*gib, perDay), nil)
			if r.Status == Warn || r.Status == Fail {
				t.Errorf("%s: %s %q", name, r.Status, r.Message)
			}
			if r.Status != NA && name != "only old days" {
				t.Errorf("%s: %s, want n/a", name, r.Status)
			}
		})
	}
	want(t, h9(t, "8760h", disk(10*gib, 5*gib, days(0, 5, 0)), nil), NA, "cannot be estimated")
	want(t, h9(t, "8760h", disk(10*gib, 5*gib, days(0, 1, 1*gib)), nil), NA, "not enough audit data")
}

func TestH9CannotRead(t *testing.T) {
	for name, c := range map[string]struct {
		r    Result
		want string
	}{
		"disk size 0":     {h9(t, "8760h", disk(0, 0, days(0, 5, gib)), nil), "disk reports 0 bytes"},
		"free over total": {h9(t, "8760h", disk(gib, 2*gib, days(0, 5, gib)), nil), "2147483648 free"},
		"garbage":         {h9(t, "8760h", "not a table", nil), "cannot read"},
		"exec error":      {h9(t, "8760h", "", errors.New("connection refused")), "did not answer"},
		"bad retention":   {h9(t, "forever", disk(gib, gib, days(0, 5, 1)), nil), "not a duration"},
	} {
		want(t, c.r, Unknown, c.want)
		if name == "" {
			t.Fail()
		}
	}
	// Without pods/exec the check is not checked (n/a), never unknown: --fail-on-unknown keeps passing.
	den := h9(t, "8760h", "", forbidden)
	want(t, den, NA, "needs pods/exec")
	if ExitCode([]Result{den}, true) != 0 {
		t.Error("a missing pods/exec must not fail --fail-on-unknown")
	}
	// The other skips: audit off, external ClickHouse, no way to run a query, Helm values unreadable.
	one2 := func(f fx) Result { return one(t, "H9", f) }
	want(t, one2(fx{helm: &fakeHelm{all: map[string]any{"evidence": map[string]any{"enabled": false}}}}), NA, "evidence.enabled is false")
	want(t, one2(fx{helm: &fakeHelm{all: map[string]any{"evidence": map[string]any{"enabled": true, "retention": "8760h",
		"clickhouse": map[string]any{"external": map[string]any{"host": "ch.example.com"}}}}}}), NA, "external ClickHouse ch.example.com")
	want(t, one2(fx{helm: &fakeHelm{all: map[string]any{"evidence": map[string]any{"enabled": true, "retention": "8760h"}}}}), Unknown, "cannot run a query")
	want(t, one2(fx{helm: &fakeHelm{err: forbidden}}), Unknown, "cannot get secrets")
}

// A warning never fails the command; an unknown fails it only with --fail-on-unknown; the JSON has the stable ID.
func TestH9ExitCodeAndJSON(t *testing.T) {
	warn := h9(t, "8760h", disk(10*gib, 7*gib, days(0, 3, 1*gib)), nil)
	unk := h9(t, "8760h", "", errors.New("down"))
	if warn.Status != Warn || unk.Status != Unknown {
		t.Fatalf("%s %s", warn.Status, unk.Status)
	}
	if ExitCode([]Result{warn}, false) != 0 || ExitCode([]Result{warn}, true) != 0 {
		t.Error("a warning must not fail the command")
	}
	if ExitCode([]Result{unk}, false) != 0 || ExitCode([]Result{unk}, true) != 1 {
		t.Error("an unknown fails only with --fail-on-unknown")
	}
	b, _ := json.Marshal(warn)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["id"] != "H9" || m["group"] != "health" || m["status"] != "warn" {
		t.Errorf("json = %s", b)
	}
}

// The text of an error from the pod and the values never reach the output.
func TestH9NoSecrets(t *testing.T) {
	const planted = "hunter2-planted-password"
	ev := map[string]any{"enabled": true, "retention": "8760h", "clickhouse": map[string]any{"external": map[string]any{"password": planted}}}
	f := fx{helm: &fakeHelm{all: map[string]any{"evidence": ev}},
		exec: func(string, []string) (string, error) {
			return "clickhouse://ambit:" + planted + "@ch:9000 " + planted, errors.New("Authentication failed: password " + planted)
		}}
	r := one(t, "H9", f)
	if r.Status != Unknown || strings.Contains(fmt.Sprint(r), planted) {
		t.Errorf("%s %+v", r.Status, r)
	}
	f.exec = func(string, []string) (string, error) { return "disk\t" + planted + "\t1\n", nil }
	if r := one(t, "H9", f); r.Status != Unknown || strings.Contains(fmt.Sprint(r), planted) {
		t.Errorf("garbage output: %+v", r)
	}
}
