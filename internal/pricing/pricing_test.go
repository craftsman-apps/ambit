package pricing

import (
	"strings"
	"testing"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

func TestByModel(t *testing.T) {
	price := func(in string) *v1.ModelPrice {
		return &v1.ModelPrice{InputPerMillionTokens: in, OutputPerMillionTokens: "1"}
	}
	model := func(name string, p *v1.ModelPrice) v1.Model {
		return v1.Model{Spec: v1.ModelSpec{Model: name, Price: p}}
	}
	got := ByModel([]v1.Model{
		model("gpt-small", price("0.15")),
		model("llama", price("0.10")), model("llama", price("0.20")),
		model("qwen", price("0.30")), model("qwen", nil),
		model("mistral", price("0.40")), model("mistral", price("0.40")),
		model("local", nil),
		model("free", price("0")),
	})
	if len(got) != 3 || got["gpt-small"].InputPerMillionTokens != "0.15" || got["mistral"].InputPerMillionTokens != "0.40" || got["free"].InputPerMillionTokens != "0" {
		t.Fatalf("%+v", got)
	}
}

func TestUnits(t *testing.T) {
	for in, want := range map[string]uint32{"50": 5_000_000, "0.00001": 1, "0.00005": 5, "42949.67": 4_294_967_000, "1.5": 150_000} {
		if got, err := Units(in); err != nil || got != want {
			t.Errorf("%s: %d %v, want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"0", "0.000001", "42949.68", "42949.67001", "100000", "-1", "1e3", ".5", "abc", ""} {
		if _, err := Units(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestPerTokenUnits(t *testing.T) {
	for in, want := range map[string]string{"1.00": "0.1", "4": "0.4", "0.15": "0.015", "0": "0", "123456.654321": "12345.6654321"} {
		if got, err := PerTokenUnits(in); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", in, got, err, want)
		}
	}
	if _, err := PerTokenUnits("x"); err == nil || !strings.Contains(err.Error(), "x") {
		t.Error("bad price accepted")
	}
}

// The error says what is wrong, so the console can tell the person.
func TestUnitsErrorsNameTheProblem(t *testing.T) {
	for in, want := range map[string]string{"1.000001": "decimals", "42949.67001": "largest", "1.0000001": "decimals", "100000": "largest", "42949.68": "largest", "0": "positive", "abc": "positive"} {
		if _, err := Units(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want an error about %q", in, err, want)
		}
	}
}

// A wildcard model name ("gpt-*") matches requests for other names, which the cost map cannot price: it
// counts as unpriced, so capped groups are refused rather than served for free.
func TestWildcardModelNamesAreUnpriced(t *testing.T) {
	p := &v1.ModelPrice{InputPerMillionTokens: "1", OutputPerMillionTokens: "1"}
	got := ByModel([]v1.Model{{Spec: v1.ModelSpec{Model: "gpt-*", Price: p}}, {Spec: v1.ModelSpec{Model: "gpt-4.1", Price: p}}})
	if _, ok := got["gpt-*"]; ok || len(got) != 1 {
		t.Fatalf("%v", got)
	}
}

func TestMicros(t *testing.T) {
	for in, want := range map[string]uint64{"1.00": 1_000_000, "0.15": 150_000, "0": 0, "0.000001": 1, "999999.999999": 999_999_999_999} {
		if got, err := Micros(in); err != nil || got != want {
			t.Errorf("Micros(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"x", "-1", "0.0000001", "1e3", "1/2"} {
		if _, err := Micros(in); err == nil {
			t.Errorf("Micros(%q) accepted", in)
		}
	}
}

// #523: the cached-input price is optional. Models that share a name and the main prices stay priced; the cached price
// is kept only when they all agree on it.
func TestByModelCachedInputPrice(t *testing.T) {
	price := func(cached string) *v1.ModelPrice {
		return &v1.ModelPrice{InputPerMillionTokens: "3", OutputPerMillionTokens: "15", CachedInputPerMillionTokens: cached}
	}
	model := func(name string, p *v1.ModelPrice) v1.Model {
		return v1.Model{Spec: v1.ModelSpec{Model: name, Price: p}}
	}
	got := ByModel([]v1.Model{
		model("one", price("0.3")),
		model("agree", price("0.3")), model("agree", price("0.3")),
		model("differ", price("0.3")), model("differ", price("")),
		model("conflict", price("0.3")), model("conflict", &v1.ModelPrice{InputPerMillionTokens: "4", OutputPerMillionTokens: "15", CachedInputPerMillionTokens: "0.3"}),
	})
	if got["one"].CachedInputPerMillionTokens != "0.3" || got["agree"].CachedInputPerMillionTokens != "0.3" {
		t.Errorf("a cached price all Models agree on is lost: %+v", got)
	}
	if p, ok := got["differ"]; !ok || p.InputPerMillionTokens != "3" || p.CachedInputPerMillionTokens != "" {
		t.Errorf("Models that differ only in the cached price must stay priced, with none: %+v %v", p, ok)
	}
	if _, ok := got["conflict"]; ok {
		t.Error("Models with different input prices must have no price")
	}
}

// Issue 1193: the cache-write price is optional, like the cached-input price, and each is kept on its own. When the Models of
// one name disagree, reads are counted at the input price and writes at the highest of their prices, so neither is undercounted.
func TestByModelCacheWritePrice(t *testing.T) {
	model := func(name, read, write string) v1.Model {
		return v1.Model{Spec: v1.ModelSpec{Model: name, Price: &v1.ModelPrice{InputPerMillionTokens: "3", OutputPerMillionTokens: "15",
			CachedInputPerMillionTokens: read, CacheWriteInputPerMillionTokens: write}}}
	}
	got := ByModel([]v1.Model{
		model("agree", "0.3", "3.75"), model("agree", "0.3", "3.75"),
		model("write-differs", "0.3", "3.75"), model("write-differs", "0.3", ""),
		model("read-differs", "0.3", "3.75"), model("read-differs", "0.5", "3.75"),
		model("write-two", "0.3", "3.75"), model("write-two", "0.3", "6"),
		model("write-below-input", "0.3", "1"), model("write-below-input", "0.3", ""),
	})
	for name, want := range map[string][2]string{"agree": {"0.3", "3.75"}, "write-differs": {"0.3", "3.75"}, "read-differs": {"", "3.75"},
		"write-two": {"0.3", "6"}, "write-below-input": {"0.3", "3"}} {
		p, ok := got[name]
		if !ok || p.CachedInputPerMillionTokens != want[0] || p.CacheWriteInputPerMillionTokens != want[1] {
			t.Errorf("%s: %+v %v, want cache prices %v", name, p, ok, want)
		}
	}
}

// A month cap counts in units of $0.0001, so that it can be larger than a day cap.
func TestMonthUnits(t *testing.T) {
	for in, want := range map[string]uint32{"5000": 50_000_000, "0.0001": 1, "429496.72": 4_294_967_200, "1.5": 15_000} {
		if got, err := MonthUnits(in); err != nil || got != want {
			t.Errorf("%s: %d %v, want %d", in, got, err, want)
		}
	}
	for in, want := range map[string]string{"0": "positive", "0.00001": "4 decimals", "429496.73": "largest", "429496.7201": "largest", "1000000": "largest", "-1": "positive", "1e3": "like"} {
		if _, err := MonthUnits(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want an error about %q", in, err, want)
		}
	}
}
