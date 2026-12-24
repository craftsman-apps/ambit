package controller

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
	"github.com/craftsman-apps/ambit/internal/pricing"
	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/ext"
)

// evalCost runs the cost expression the way agentgateway does: llm.* are unsigned token counts.
func evalCost(t *testing.T, prices map[string]v1.ModelPrice, model string, in, out uint64) uint64 {
	t.Helper()
	return evalUnits(t, prices, map[string]any{"inputTokens": in, "outputTokens": out, "requestModel": model})
}

// evalUnits is the cost of one answer with these llm.* fields, for an answer that is not streamed. A field the gateway has
// no value for is absent.
func evalUnits(t *testing.T, prices map[string]v1.ModelPrice, llm map[string]any) uint64 {
	t.Helper()
	u, err := evalCharge(t, prices, llm, map[string]any{"code": 200}, map[string]any{})
	if err != nil {
		t.Fatalf("%s: %v", costCEL(prices), err)
	}
	return u
}

// evalCharge runs the cost expression on what the gateway gives it: llm.*, response.* (empty when the charge is made on the
// stream path, which has no response) and the request's metadata. An error means that nothing is charged.
func evalCharge(t *testing.T, prices map[string]v1.ModelPrice, llm, response, metadata map[string]any) (uint64, error) {
	t.Helper()
	return evalExpression(t, costCEL(prices), llm, response, metadata)
}

func evalExpression(t *testing.T, expression string, llm, response, metadata map[string]any) (uint64, error) {
	t.Helper()
	dyn := cel.MapType(cel.StringType, cel.DynType)
	env, err := cel.NewEnv(cel.Variable("llm", dyn), cel.Variable("response", dyn), cel.Variable("metadata", dyn), ext.Math())
	if err != nil {
		t.Fatal(err)
	}
	ast, iss := env.Compile(expression)
	if iss.Err() != nil {
		t.Fatal(iss.Err())
	}
	prg, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	full := map[string]any{"streaming": false, "params": map[string]any{}}
	for k, v := range llm {
		full[k] = v
	}
	v, _, err := prg.Eval(map[string]any{"llm": full, "response": response, "metadata": metadata})
	if err != nil {
		return 0, err
	}
	u, ok := v.Value().(uint64)
	if !ok {
		t.Fatalf("cost is %T, want uint", v.Value())
	}
	return u, nil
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

// The policy's cost field takes at most 16384 characters (agentgateway CRD). An install must be able to price no fewer models
// than in 0.9.0, whose expression named each model twice: about 410 short names, or about 170 names of thirty characters.
func TestCostCELLength(t *testing.T) {
	for _, c := range []struct {
		name  string
		n     int
		price v1.ModelPrice
	}{
		{"m-%03d", 430, v1.ModelPrice{InputPerMillionTokens: "3.00", OutputPerMillionTokens: "15.00"}},
		{"provider/model-name-of-thirty-%03d", 180, v1.ModelPrice{InputPerMillionTokens: "3.00", OutputPerMillionTokens: "15.00",
			CachedInputPerMillionTokens: "0.30", CacheWriteInputPerMillionTokens: "3.75"}},
	} {
		p := map[string]v1.ModelPrice{}
		for i := range c.n {
			p[fmt.Sprintf(c.name, i)] = c.price
		}
		if n := len(costIn(p, pricing.MonthUnitsPerDollar)); n > 16384 { // the longest of the windows
			t.Errorf("%d models like %s: %d characters", c.n, c.name, n)
		}
	}
}

// 1 unit an input token and 10 units an output token, so a charge reads as input + 10 x output.
var streamPrices = map[string]v1.ModelPrice{"m": {InputPerMillionTokens: "10", OutputPerMillionTokens: "100"}}

// streamed is the charge of a streamed 2xx answer: the stream path has no response, and the request's length is what the
// gateway's transformation copied from Content-Length. more holds the other request metadata.
func streamed(t *testing.T, llm map[string]any, length any, more ...map[string]any) uint64 {
	t.Helper()
	full := map[string]any{"requestModel": "m", "streaming": true}
	for k, v := range llm {
		full[k] = v
	}
	metadata := map[string]any{}
	if length != nil {
		metadata["ambit_content_length"] = length
	}
	for _, m := range more {
		maps.Copy(metadata, m)
	}
	u, err := evalCharge(t, streamPrices, full, map[string]any{}, metadata)
	if err != nil {
		t.Fatalf("%v, length %v: %v", llm, length, err)
	}
	return u
}

// A streamed answer is complete when it has both counts and a finish reason. Without one of them it is charged an estimate.
func TestCostOfAStreamedAnswer(t *testing.T) {
	done := []any{"stop"}
	for _, c := range []struct {
		name string
		llm  map[string]any
		want uint64
	}{
		{"complete: the real counts, not the estimate",
			map[string]any{"inputTokens": uint64(50), "outputTokens": uint64(7), "finishReasons": done}, 50 + 70},
		{"complete with a real count of zero output",
			map[string]any{"inputTokens": uint64(50), "outputTokens": uint64(0), "finishReasons": done}, 50},
		{"ends before any count (chat completions, responses, translated messages)", map[string]any{}, 1000 + 81920},
		{"the finish chunk was sent, the usage chunk was not", map[string]any{"finishReasons": done}, 1000 + 81920},
		{"Anthropic messages: the counts of message_start, no finish reason",
			map[string]any{"inputTokens": uint64(50), "outputTokens": uint64(1)}, 50 + 81920},
		{"no finish reason and more output reported than the maximum",
			map[string]any{"inputTokens": uint64(50), "outputTokens": uint64(9000)}, 50 + 90000},
		{"a finish reason, and a usage object with no counts in it (both read as 0)",
			map[string]any{"inputTokens": uint64(0), "outputTokens": uint64(0), "finishReasons": done}, 1000 + 81920},
		{"only the input count", map[string]any{"inputTokens": uint64(50), "finishReasons": done}, 50 + 81920},
		{"only the output count: the input is estimated", map[string]any{"outputTokens": uint64(3), "finishReasons": done}, 1000 + 81920},
	} {
		if got := streamed(t, c.llm, "4000"); got != c.want {
			t.Errorf("%s: %d units, want %d", c.name, got, c.want)
		}
	}
}

// The output estimate is the request's maximum when it is a plain positive integer up to 8192, else 8192.
func TestCostEstimateOfTheOutput(t *testing.T) {
	for _, c := range []struct {
		max  any // nil: the request names none
		want uint64
	}{
		{nil, 8192}, {uint64(100), 100}, {uint64(1), 1}, {uint64(8192), 8192}, {uint64(8193), 8192}, {uint64(200_000), 8192},
		{uint64(0), 8192}, {int64(-5), 8192}, {1.5, 8192}, {1e30, 8192}, {uint64(1 << 63), 8192}, {^uint64(0), 8192}, {"100 tokens", 8192},
	} {
		params := map[string]any{}
		if c.max != nil {
			params["max_tokens"] = c.max
		}
		if got := streamed(t, map[string]any{"params": params}, "0"); got != 10*c.want {
			t.Errorf("maximum %v: %d units, want %d", c.max, got, 10*c.want)
		}
	}
}

// An answer that reached its maximum has that length, though its counts are missing (the gateway keeps none for a Responses
// stream that ends with response.incomplete): the estimate then goes up to 131072 tokens.
func TestCostEstimateOfAnAnswerThatReachedItsMaximum(t *testing.T) {
	for _, c := range []struct {
		reason string
		max    any
		want   uint64
	}{
		{"max_output_tokens", uint64(100_000), 100_000},
		{"length", uint64(100_000), 100_000},
		{"max_output_tokens", uint64(100_000_000_000_000_000), 131072},
		{"length", uint64(100), 100},
		{"length", nil, 8192},
		{"content_filter", uint64(100_000), 8192},
		{"stop", uint64(100_000), 8192},
		{"", uint64(100_000), 8192}, // no finish reason
	} {
		llm := map[string]any{"params": map[string]any{}}
		if c.max != nil {
			llm["params"] = map[string]any{"max_tokens": c.max}
		}
		if c.reason != "" {
			llm["finishReasons"] = []any{c.reason}
		}
		if got := streamed(t, llm, "0"); got != 10*c.want {
			t.Errorf("reason %q, maximum %v: %d units, want %d", c.reason, c.max, got, 10*c.want)
		}
	}
}

// n answers count n times the larger of the two maximum fields, up to the same limit as one. A value that is missing or not
// a positive whole number changes nothing.
func TestCostEstimateCountsSeveralAnswersAndTheSecondMaximum(t *testing.T) {
	for _, c := range []struct {
		name, n, second string
		max             any
		want            uint64
	}{
		{name: "four answers", n: "4", max: uint64(100), want: 400},
		{name: "the product stops at the limit", n: "128", max: uint64(64), want: 8192},
		{name: "several answers, no maximum", n: "4", want: 8192},
		{name: "one answer", n: "1", max: uint64(100), want: 100},
		{name: "n is zero", n: "0", max: uint64(100), want: 100},
		{name: "n is negative", n: "-4", max: uint64(100), want: 100},
		{name: "n is a fraction", n: "2.5", max: uint64(100), want: 100},
		{name: "n is text", n: "many", max: uint64(100), want: 100},
		{name: "very large n and maximum", n: "999999999999999999", max: uint64(999_999_999_999_999_999), want: 8192},
		{name: "the second maximum is larger", second: "500", max: uint64(1), want: 500},
		{name: "the second maximum is smaller", second: "50", max: uint64(100), want: 100},
		{name: "only the second maximum", second: "300", want: 300},
		{name: "the second maximum is above the limit", second: "100000", max: uint64(1), want: 8192},
		{name: "the second maximum is not a number", second: "abc", max: uint64(100), want: 100},
		{name: "both, several answers", n: "3", second: "200", max: uint64(100), want: 600},
	} {
		params, md := map[string]any{}, map[string]any{}
		if c.max != nil {
			params["max_tokens"] = c.max
		}
		if c.n != "" {
			md["ambit_n"] = c.n
		}
		if c.second != "" {
			md["ambit_max_tokens"] = c.second
		}
		if got := streamed(t, map[string]any{"params": params}, "0", md); got != 10*c.want {
			t.Errorf("%s: %d units, want %d", c.name, got, 10*c.want)
		}
	}
}

// A request that refers to stored input, files or addresses is longer than its body says: at least the default estimate.
func TestCostEstimateOfStoredInput(t *testing.T) {
	const out = 81920
	for _, c := range []struct {
		name, mark string
		length     any
		want       uint64
	}{
		{"marked, short body", "1", "400", 131072},
		{"marked, long body", "1", "4000000", 1_000_000},
		{"marked, very long body", "1", "999999999999", 1048576},
		{"marked, no length", "1", nil, 131072},
		{"not marked", "", "400", 100},
		{"another value", "0", "400", 100},
	} {
		if got := streamed(t, map[string]any{}, c.length, map[string]any{"ambit_stored_input": c.mark}); got != c.want+out {
			t.Errorf("%s: %d units, want %d", c.name, got, c.want+out)
		}
	}
	// A count from the provider wins over the mark.
	if got := streamed(t, map[string]any{"inputTokens": uint64(50)}, "400", map[string]any{"ambit_stored_input": "1"}); got != 50+out {
		t.Errorf("marked with a reported input: %d", got)
	}
}

// The input estimate is Content-Length / 4; 131072 tokens when there is no usable length. It never fails and never gives 0
// for a whole charge.
func TestCostEstimateOfTheInput(t *testing.T) {
	const out = 81920
	for _, c := range []struct {
		name   string
		length any // nil: the metadata has no value
		want   uint64
	}{
		{"normal", "40000", 10000},
		{"rounded down", "7", 1},
		{"zero", "0", 0},
		{"missing", nil, 131072},
		{"empty: the request had a Content-Encoding", "", 131072},
		{"negative", "-5", 131072},
		{"text", "many", 131072},
		{"not a whole number", "4.5", 131072},
		{"a list of two values", "40000, 40000", 131072},
		{"above the highest estimate", "999999999999", 1048576},
		{"larger than a uint", "999999999999999999999999", 131072},
		{"a number, not a string", uint64(40000), 10000},
	} {
		if got := streamed(t, map[string]any{}, c.length); got != c.want+out {
			t.Errorf("%s: %d units, want %d", c.name, got, c.want+out)
		}
	}
	// The largest price the CRD takes and the largest estimate still fit.
	big := map[string]v1.ModelPrice{"m": {InputPerMillionTokens: "999999.999999", OutputPerMillionTokens: "999999.999999"}}
	u, err := evalCharge(t, big, map[string]any{"requestModel": "m", "streaming": true}, map[string]any{},
		map[string]any{"ambit_content_length": "999999999999999999"})
	if err != nil || u < 100_000_000_000 {
		t.Errorf("largest price: %d, %v", u, err)
	}
	// The estimate is priced like any input: cache counts that were reported are cut to it.
	p := map[string]v1.ModelPrice{"m": {InputPerMillionTokens: "10", OutputPerMillionTokens: "100", CachedInputPerMillionTokens: "1"}}
	u, err = evalCharge(t, p, map[string]any{"requestModel": "m", "streaming": true, "cachedInputTokens": uint64(5000)}, map[string]any{},
		map[string]any{"ambit_content_length": "4000"})
	if err != nil || u != 100+81920 {
		t.Errorf("cache read on an estimate: %d, %v", u, err)
	}
}

// Nothing changes for what was not charged before: a failed request, embeddings and a buffered answer without counts.
func TestCostIsNotEstimatedForOtherAnswers(t *testing.T) {
	for name, c := range map[string]struct{ llm, response map[string]any }{
		"a streamed request the provider refused":  {map[string]any{"streaming": true}, map[string]any{"code": 429}},
		"a streamed request with a provider error": {map[string]any{"streaming": true}, map[string]any{"code": 500}},
		"not streamed, without counts":             {map[string]any{}, map[string]any{"code": 200}},
		"embeddings (input count only)":            {map[string]any{"inputTokens": uint64(9)}, map[string]any{"code": 200}},
	} {
		llm := map[string]any{"requestModel": "m"}
		for k, v := range c.llm {
			llm[k] = v
		}
		u, err := evalCharge(t, streamPrices, llm, c.response, map[string]any{"ambit_content_length": "4000"})
		if err == nil {
			t.Errorf("%s: charged %d units", name, u)
		}
	}
}

// The expression never reads a body: the gateway would keep it, and show it in its debug trace.
func TestCostReadsNoBody(t *testing.T) {
	if e := costCEL(streamPrices); strings.Contains(e, "body") || strings.Contains(e, "request.") {
		t.Errorf("the cost reads the request: %s", e)
	}
}
