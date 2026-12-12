package console

import "testing"

// #774: which mutation commands are age DELETEs of this code, and what their cut-off is.
func TestAgeDeleteCut(t *testing.T) {
	const at = "toDateTime(day + 1, 'UTC')"
	for _, tc := range []struct {
		name, command string
		ok            bool
		cut           int64
	}{
		{"whole table", "DELETE WHERE toUnixTimestamp(toDateTime(toDateTime(day + 1, 'UTC'))) < 1790000000", true, 1790000000},
		{"another spacing", "DELETE  WHERE toUnixTimestamp( toDateTime( toDateTime(day+1,'UTC') ) )<1790000000", true, 1790000000},
		{"in a partition", "DELETE IN PARTITION ID '20261101' WHERE toUnixTimestamp(toDateTime(toDateTime(day + 1, 'UTC'))) < 1790000000", true, 1790000000},
		{"in a partition, short form", "DELETE IN PARTITION '20261101' WHERE toUnixTimestamp(toDateTime(toDateTime(day + 1, 'UTC'))) < 1790000000", true, 1790000000},
		{"parentheses and backticks as ClickHouse may write them", "DELETE WHERE toUnixTimestamp(toDateTime(toDateTime((`day` + 1), 'UTC'))) < 1790000000", true, 1790000000},
		{"another condition", "DELETE WHERE toUnixTimestamp(toDateTime(toDateTime(day + 1, 'UTC'))) < 1790000000 AND email = 'a@b.example'", false, 0},
		{"the erasure of a person", "DELETE WHERE email = 'a@b.example'", false, 0},
		{"another row time", "DELETE WHERE toUnixTimestamp(toDateTime(toDateTime(ts))) < 1790000000", false, 0},
		{"not a delete", "UPDATE x = 1 WHERE toUnixTimestamp(toDateTime(toDateTime(day + 1, 'UTC'))) < 1790000000", false, 0},
		{"a later condition is part of the text", "DELETE WHERE 1 = 1 OR toUnixTimestamp(toDateTime(toDateTime(day + 1, 'UTC'))) < 1790000000", false, 0},
		{"no number", "DELETE WHERE toUnixTimestamp(toDateTime(toDateTime(day + 1, 'UTC'))) < now()", false, 0},
		{"a number that is too long", "DELETE WHERE toUnixTimestamp(toDateTime(toDateTime(day + 1, 'UTC'))) < 1790000000000000", false, 0},
		{"empty", "", false, 0},
	} {
		got, ok := ageDeleteCut(tc.command, at)
		if ok != tc.ok || got != tc.cut {
			t.Errorf("%s: %d %v, want %d %v", tc.name, got, ok, tc.cut, tc.ok)
		}
	}
	// The command that purgeOld writes for each table is one that ageDeleteCut reads back (the two are tied by the same expression).
	for _, target := range []retentionTarget{{stepsTable, "toDateTime(ts)", 30}, {callsTable, utcDay, 30}, {logsTable, "toDateTime(Timestamp)", 30}} {
		cmd := "DELETE WHERE " + "toUnixTimestamp(toDateTime(" + target.at + ")) < 1790000000"
		if got, ok := ageDeleteCut(cmd, target.at); !ok || got != 1790000000 {
			t.Errorf("%s: %d %v", target.table, got, ok)
		}
	}
}
