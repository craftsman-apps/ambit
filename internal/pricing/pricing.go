// Package pricing is the one place that decides a model's price and converts dollars to the spend units
// that envoy ratelimit counts ($0.00001; its limits are uint32, so a cap is at most $42,949.67).
package pricing

import (
	"fmt"
	"math/big"
	"regexp"
	"strings"

	v1 "github.com/craftsman-apps/ambit/api/v1alpha1"
)

const UnitsPerDollar = 100000

// ByModel maps the model name clients send to its price. A name that several Models share with different
// prices, or where one of them has no price, has no price: it is never charged from the wrong Model. A
// wildcard name ("gpt-*") has no price either. The two cache prices are optional and not part of that comparison: Models
// that share a name and the input and output prices but differ in the cached-input price have none (those tokens are at the
// input price), and Models that differ in the cache-write price take the highest of theirs, so no write is undercounted.
func ByModel(models []v1.Model) map[string]v1.ModelPrice {
	byName := map[string][]*v1.ModelPrice{}
	for _, m := range models {
		if strings.Contains(m.Spec.Model, "*") {
			continue // a wildcard matches requests for other names, which a price map cannot charge
		}
		byName[m.Spec.Model] = append(byName[m.Spec.Model], m.Spec.Price)
	}
	out := map[string]v1.ModelPrice{}
	for name, ps := range byName {
		same := ps[0] != nil
		cached, written := same, same
		for _, p := range ps[1:] {
			same = same && p != nil && p.InputPerMillionTokens == ps[0].InputPerMillionTokens && p.OutputPerMillionTokens == ps[0].OutputPerMillionTokens
			cached = cached && same && p.CachedInputPerMillionTokens == ps[0].CachedInputPerMillionTokens
			written = written && same && p.CacheWriteInputPerMillionTokens == ps[0].CacheWriteInputPerMillionTokens
		}
		if same {
			price := *ps[0]
			if !cached {
				price.CachedInputPerMillionTokens = ""
			}
			if !written {
				price.CacheWriteInputPerMillionTokens = highestCacheWrite(ps)
			}
			out[name] = price
		}
	}
	return out
}

// highestCacheWrite is the highest price at which one of these Models counts a cache write: its own, else its input price.
func highestCacheWrite(ps []*v1.ModelPrice) (highest string) {
	var top uint64
	for _, p := range ps {
		price := p.CacheWriteInputPerMillionTokens
		if price == "" {
			price = p.InputPerMillionTokens
		}
		if m, err := Micros(price); err == nil && (highest == "" || m > top) {
			highest, top = price, m
		}
	}
	return highest
}

// Units converts a dollar amount ("50", "0.00005") to whole units, exactly.
var dollarRE = regexp.MustCompile(`^[0-9]{1,5}(\.[0-9]{1,5})?$`) // the CRD's pattern

const maxUnits = 4_294_967_000 // $42,949.67

func Units(dollars string) (uint32, error) {
	r, ok := new(big.Rat).SetString(dollars)
	if !ok || r.Sign() <= 0 {
		return 0, fmt.Errorf("%q is not a positive dollar amount", dollars)
	}
	r.Mul(r, big.NewRat(UnitsPerDollar, 1))
	if !r.IsInt() {
		return 0, fmt.Errorf("%q has more than 5 decimals", dollars)
	}
	if r.Num().Cmp(big.NewInt(maxUnits)) > 0 {
		return 0, fmt.Errorf("%q is above the largest cap, 42949.67", dollars)
	}
	if !dollarRE.MatchString(dollars) { // e.g. "1e3" or ".5": not how the Budget writes amounts
		return 0, fmt.Errorf("%q is not a positive dollar amount like 50 or 0.5", dollars)
	}
	return uint32(r.Num().Uint64()), nil
}

// Micros is a price in millionths of a dollar per million tokens, an exact integer: "1.00" -> 1000000. It is
// also units per token times 10^7, so a cost in units is (tokens x Micros) / 10^7, rounded up.
func Micros(perMillion string) (uint64, error) {
	r, ok := new(big.Rat).SetString(perMillion)
	if !ok || strings.ContainsAny(perMillion, "eE/") || r.Sign() < 0 {
		return 0, fmt.Errorf("price %q is not a non-negative decimal", perMillion)
	}
	r.Mul(r, big.NewRat(1_000_000, 1))
	if !r.IsInt() || !r.Num().IsUint64() {
		return 0, fmt.Errorf("price %q has more than 6 decimals or is too large", perMillion)
	}
	return r.Num().Uint64(), nil
}

// PerTokenUnits converts a price in dollars per million tokens to units per token, as a decimal string for
// a CEL double literal: "1.00" -> "0.1".
func PerTokenUnits(perMillion string) (string, error) {
	r, ok := new(big.Rat).SetString(perMillion)
	if !ok || strings.ContainsAny(perMillion, "eE/") || r.Sign() < 0 {
		return "", fmt.Errorf("price %q is not a non-negative decimal", perMillion)
	}
	r.Mul(r, big.NewRat(UnitsPerDollar, 1_000_000))
	s := r.FloatString(8)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "" {
		s = "0"
	}
	return s, nil
}
