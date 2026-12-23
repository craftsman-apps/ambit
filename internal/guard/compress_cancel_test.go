package guard

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"
)

// stopAfter is a context that is done after n looks at it (Err): a deadline counted in the compressors' own looks at their
// context, not in time. A compressor looks at it once in a while as it works (poll), so n looks are a point in its work, and the
// test does not depend on how fast or how busy the machine is (issue 641: a limit in milliseconds failed on a loaded runner).
type stopAfter struct {
	context.Context
	n, looks int
}

func (s *stopAfter) Err() error {
	s.looks++
	if s.looks > s.n {
		return context.DeadlineExceeded
	}
	return nil
}

// Every compressor stops at the first look at its context after the context is done, reports no result, and does no more work
// after that look. The 4 MB inputs are the largest text that the guard hands to a compressor (maxCompressBytes).
func TestCompressorsStopAtTheDeadline(t *testing.T) {
	size := 4 << 20
	for _, tc := range []struct {
		name string
		text string
		// minLooks is about 70 % of the looks that the compressor makes in a whole run on this input (the input is the same every time).
		// A pass of a compressor that stops looking at its context makes the count drop below it, and the cuts below would then
		// all fall in the passes that still look.
		minLooks int
		run      func(ctx context.Context, text string) bool
	}{
		{"json", sized(queryRows, size), 2000, func(c context.Context, s string) bool { _, ok := compressJSON(c, s, true); return ok }},
		{"logs-lossless", sized(func(n int) string { return serviceLog(n, n/250) }, size), 450, func(c context.Context, s string) bool { _, _, ok := compressLogs(c, s, false); return ok }},
		{"logs-shorten", sized(func(n int) string { return serviceLog(n, n/250) }, size), 900, func(c context.Context, s string) bool { _, _, ok := compressLogs(c, s, true); return ok }},
		{"test-shorten", sized(func(n int) string { return goTestVerbose(n, 2) }, size), 400, func(c context.Context, s string) bool { _, _, ok := compressTestOutput(c, s, true); return ok }},
		{"csv", sized(csvExport, size), 200, func(c context.Context, s string) bool { _, ok := compressTable(c, s); return ok }},
		{"markdown", sized(markdownTable, size), 250, func(c context.Context, s string) bool { _, ok := compressTable(c, s); return ok }},
		{"yaml-shorten", sized(podYAML, size), 1200, func(c context.Context, s string) bool { _, _, ok := compressYAML(c, s, true); return ok }},
		{"detect", sized(podYAML, size), 1800, func(c context.Context, s string) bool {
			_, typ, _ := detect(c, s, true, false)
			return typ != "unknown"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			whole := &stopAfter{Context: t.Context(), n: math.MaxInt}
			if !tc.run(whole, tc.text) { // the input is one the compressor accepts when it has time
				t.Fatal("the input is not accepted without a deadline")
			}
			if whole.looks < tc.minLooks {
				t.Fatalf("the compressor looked at its context %d times in a whole run, want at least %d: a pass of it does not look often enough", whole.looks, tc.minLooks)
			}
			for _, n := range []int{0, whole.looks / 10, whole.looks / 2} {
				c := &stopAfter{Context: t.Context(), n: n}
				if tc.run(c, tc.text) {
					t.Errorf("done after %d looks: a compressor that ran past its deadline reported a result", n)
				}
				// After the look that found the context done there is no more work; detect looks once more between compressors.
				if c.looks > n+3 {
					t.Errorf("done after %d looks: the compressor looked %d times, it went on after the deadline", n, c.looks)
				}
			}
		})
	}
}

// A compressor that passes its deadline frees its slot, so the next calls are not skipped as busy.
func TestSlotIsFreeAfterTimeout(t *testing.T) {
	big := sized(queryRows, 4<<20)
	begin := time.Now()
	detect(t.Context(), big, true, false)
	// The poll below returns at once when the slot is free, so a generous limit costs time only when the test fails.
	slotFreeWithin := max(2*time.Second, time.Since(begin))
	var wg sync.WaitGroup
	for range maxCompressing {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
			defer cancel()
			if _, _, _, outcome := compressText(ctx, big, ModeShorten, false); outcome != outTimeout {
				t.Errorf("outcome %q; want %q", outcome, outTimeout)
			}
		}()
	}
	wg.Wait()
	small := serviceLog(300, 1)
	deadline := time.Now().Add(slotFreeWithin)
	for {
		_, _, _, outcome := compressText(t.Context(), small, ModeShorten, false)
		if outcome != outBusy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("both slots still busy %v after the timeout", slotFreeWithin)
		}
		time.Sleep(time.Millisecond)
	}
}

// Compressors that are cut at different points run at the same time (go test -race).
func TestCompressTextCancelRace(t *testing.T) {
	texts := []string{sized(queryRows, 1<<20), sized(csvExport, 1<<20), sized(podYAML, 1<<20), serviceLog(20000, 40)}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(t.Context(), time.Duration(i)*200*time.Microsecond)
			defer cancel()
			compressText(ctx, texts[i%len(texts)], ModeShorten, false)
		}()
	}
	wg.Wait()
	for len(compressing) > 0 { // the cut compressors still hold their slots for a moment: the next test needs them
		time.Sleep(time.Millisecond)
	}
}
