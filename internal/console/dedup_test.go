package console

import (
	"errors"
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// The engine check leaves Replicated and Shared tables alone; the setting is read from engine_full, where an absent
// setting means 0.
func TestDedupNoAlterClassification(t *testing.T) {
	if !dedupNoAlter(&clickhouse.Exception{Code: 497, Message: "Not enough privileges"}) {
		t.Error("ACCESS_DENIED (497) was not classified as a missing ALTER right")
	}
	if !dedupNoAlter(errors.New("code: 497, message: Not enough privileges")) {
		t.Error("the string form of code 497 was not classified as a missing right")
	}
	if dedupNoAlter(&clickhouse.Exception{Code: 159, Message: "Timeout exceeded"}) || dedupNoAlter(errors.New("connection reset")) {
		t.Error("a temporary error was classified as a missing right")
	}
}

func TestDedupEngineAndWindowRead(t *testing.T) {
	for engine, want := range map[string]bool{
		"ReplicatedMergeTree": true, "ReplicatedSummingMergeTree": true, "SharedMergeTree": true,
		"MergeTree": false, "SummingMergeTree": false, "ReplacingMergeTree": false,
	} {
		if got := ownDedupEngine(engine); got != want {
			t.Errorf("ownDedupEngine(%q) = %v, want %v", engine, got, want)
		}
	}
	for engineFull, want := range map[string]struct {
		n  int
		ok bool
	}{
		"MergeTree ORDER BY a SETTINGS non_replicated_deduplication_window = 1000, index_granularity = 8192": {1000, true},
		"MergeTree ORDER BY a SETTINGS index_granularity = 8192, non_replicated_deduplication_window = 1000": {1000, true},
		"MergeTree ORDER BY a SETTINGS index_granularity = 8192":                                             {0, false},
		"MergeTree ORDER BY a": {0, false},
	} {
		n, ok := dedupWindowIn(engineFull)
		if n != want.n || ok != want.ok {
			t.Errorf("dedupWindowIn(%q) = %d, %v; want %d, %v", engineFull, n, ok, want.n, want.ok)
		}
	}
}
