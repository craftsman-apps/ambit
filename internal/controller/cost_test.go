package controller

import (
	"fmt"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/ext"
)

// evalCost runs the cost expression the way agentgateway does: llm.* are unsigned token counts.
func evalCost(t *testing.T, prices map[string]v1.ModelPrice, model string, in, out uint64) uint64 {
	t.Helper()
	return evalUnits(t, prices, map[string]any{"inputTokens": in, "outputTokens": out, "requestModel": model})
}

// evalUnits is the cost of one answer with these llm.* fields. A field the gateway has no value for is absent.
func evalUnits(t *testing.T, prices map[string]v1.ModelPrice, llm map[string]any) uint64 {
	t.Helper()
	env, err := cel.NewEnv(cel.Variable("llm", cel.MapType(cel.StringType, cel.DynType)), ext.Math())
	if err != nil {
		t.Fatal(err)
	}
	ast, iss := env.Compile(costCEL(prices))
	if iss.Err() != nil {
		t.Fatal(iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	v, _, err := prg.Eval(map[string]any{"llm": llm})
	if err != nil {
		t.Fatalf("%s: %v", costCEL(prices), err)
	}
	u, ok := v.Value().(uint64)
	if !ok {
		t.Fatalf("cost is %T, want uint", v.Value())
	}
	return u
}

// One unit is $0.00001. The cost is exact and rounded up: floating point once made 2 x 0.1 + 7 x 0.4 =
// 3.0000000000000004 and charged 4 units.
func TestCostIsExactAndRoundsUp(t *testing.T) {
	p := map[string]v1.ModelPrice{
		"mock/echo": {InputPerMillionTokens: "1.00", OutputPerMillionTokens: "4.00"},       // 0.1 and 0.4 units a token
		"tiny":      {InputPerMillionTokens: "0.000001", OutputPerMillionTokens: "0"},      // 0.0000001 units a token
		"big":       {InputPerMillionTokens: "999999.999999", OutputPerMillionTokens: "0"}, // the CRD's largest price
		"free":      {InputPerMillionTokens: "0", OutputPerMillionTokens: "0"},
	}
	for _, c := range []struct {
		model   string
		in, out uint64
		want    uint64
	}{
		{"mock/echo", 2, 7, 3},     // 0.2 + 2.8 = 3 exactly, not 4
		{"mock/echo", 4, 24, 10},   // 0.4 + 9.6 = 10 exactly, not 11
		{"mock/echo", 7, 1, 2},     // 0.7 + 0.4 = 1.1 -> 2
		{"mock/echo", 20, 5, 4},    // 2 + 2 = 4 exactly
		{"mock/echo", 0, 0, 0},     // nothing used, nothing charged
		{"tiny", 1, 0, 1},          // any positive cost is at least one unit
		{"tiny", 10_000_000, 0, 1}, // exactly 1
		{"tiny", 10_000_001, 0, 2}, // just over 1
		{"free", 1_000_000, 1_000_000, 0},
		{"big", 1_000_000, 0, 100_000_000_000}, // $999,999.999999 = 99,999,999,999.9 units, rounded up
	} {
		if got := evalCost(t, p, c.model, c.in, c.out); got != c.want {
			t.Errorf("%s in=%d out=%d: cost %d units, want %d", c.model, c.in, c.out, got, c.want)
		}
	}
}

// Issue 1193: cache reads and cache writes are part of the input tokens and have their own prices, when the Model has them.
func TestCostWithCachePrices(t *testing.T) {
	p := map[string]v1.ModelPrice{ // 0.2 input, 1 output, 0.01 cache read, 0.25 cache write units a token
		"both":  {InputPerMillionTokens: "2", OutputPerMillionTokens: "10", CachedInputPerMillionTokens: "0.1", CacheWriteInputPerMillionTokens: "2.5"},
		"read":  {InputPerMillionTokens: "2", OutputPerMillionTokens: "10", CachedInputPerMillionTokens: "0.1"},
		"write": {InputPerMillionTokens: "2", OutputPerMillionTokens: "10", CacheWriteInputPerMillionTokens: "2.5"},
		"plain": {InputPerMillionTokens: "2", OutputPerMillionTokens: "10"},
		"zero":  {InputPerMillionTokens: "2", OutputPerMillionTokens: "10", CachedInputPerMillionTokens: "0", CacheWriteInputPerMillionTokens: "0"},
	}
	// 10000 input tokens, of them 6000 cache reads and 3000 cache writes, and 100 output tokens (100 units).
	for model, want := range map[string]uint64{
		"both":  200 + 60 + 750 + 100, // 1000 plain, 6000 read, 3000 write
		"read":  800 + 60 + 100,       // the writes are at the input price
		"write": 1400 + 750 + 100,     // the reads are at the input price
		"plain": 2000 + 100,           // as before this change
		"zero":  200 + 100,            // a price of 0 is a price
	} {
		llm := map[string]any{"requestModel": model, "inputTokens": uint64(10000), "outputTokens": uint64(100),
			"cachedInputTokens": uint64(6000), "cacheCreationInputTokens": uint64(3000)}
		if got := evalUnits(t, p, llm); got != want {
			t.Errorf("%s: %d units, want %d", model, got, want)
		}
	}
	// More cache tokens than input tokens never makes a part negative: reads are cut to the input, writes to the rest.
	for _, c := range []struct {
		in, read, write, want uint64
	}{
		{1000, 5000, 0, 10},    // all read
		{1000, 600, 5000, 106}, // 600 read (6), 400 write (100)
		{0, 100, 100, 0},
	} {
		llm := map[string]any{"requestModel": "both", "inputTokens": c.in, "outputTokens": uint64(0),
			"cachedInputTokens": c.read, "cacheCreationInputTokens": c.write}
		if got := evalUnits(t, p, llm); got != c.want {
			t.Errorf("in=%d read=%d write=%d: %d units, want %d", c.in, c.read, c.write, got, c.want)
		}
	}
	// Only one of the two counts is reported.
	llm := map[string]any{"requestModel": "both", "inputTokens": uint64(10000), "outputTokens": uint64(0), "cachedInputTokens": uint64(6000)}
	if got := evalUnits(t, p, llm); got != 800+60 {
		t.Errorf("reads only: %d units", got)
	}
	llm = map[string]any{"requestModel": "both", "inputTokens": uint64(10000), "outputTokens": uint64(0), "cacheCreationInputTokens": uint64(3000)}
	if got := evalUnits(t, p, llm); got != 1400+750 {
		t.Errorf("writes only: %d units", got)
	}
}

// The policy's cost field takes at most 16384 characters (agentgateway CRD). A model without cache prices must not take
// more of them than it did before cache prices, so an install with many models keeps its spending limits.
func TestCostCELLength(t *testing.T) {
	p := map[string]v1.ModelPrice{}
	for i := range 200 {
		p[fmt.Sprintf("provider/model-name-of-thirty-%03d", i)] = v1.ModelPrice{InputPerMillionTokens: "3.00", OutputPerMillionTokens: "15.00",
			CachedInputPerMillionTokens: "0.30", CacheWriteInputPerMillionTokens: "3.75"}
	}
	if n := len(costCEL(p)); n > 16384 {
		t.Errorf("200 models: %d characters", n)
	}
	// 350 models with short names and no cache prices took 13413 characters before cache prices.
	plain := map[string]v1.ModelPrice{}
	for i := range 350 {
		plain[fmt.Sprintf("m-%03d", i)] = v1.ModelPrice{InputPerMillionTokens: "3.00", OutputPerMillionTokens: "15.00"}
	}
	if n := len(costCEL(plain)); n > 13413 {
		t.Errorf("350 models without cache prices: %d characters", n)
	}
}
