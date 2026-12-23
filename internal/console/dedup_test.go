package console

import "testing"

// The engine check leaves Replicated and Shared tables alone; the setting is read from engine_full, where an absent
// setting means 0.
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
