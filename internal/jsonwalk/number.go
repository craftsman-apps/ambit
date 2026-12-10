package jsonwalk

import (
	"strconv"
	"strings"
)

// maxExpandExponent is the largest exponent expandExponent writes out. A larger one would make a long text for a
// short number, and it cannot hide a card number: a card number is at most 19 digits, and the zeros that a larger
// exponent adds make one digit group of more than 64 digits (or one that starts with 0), which is never a card number.
const maxExpandExponent = 64

// NumberText is the text the masker sees for a number: expandExponent, then without a fraction that is only zeros
// (4111111111111111.0 is 4111111111111111), as a float64 would have been printed. Otherwise a masked card number would
// keep its ".0" next to the placeholder. Zeros in a fraction with other digits stay: they can be digits of a card number.
func NumberText(lit string) string {
	lit = expandExponent(lit)
	if whole, frac, ok := strings.Cut(lit, "."); ok && strings.Trim(frac, "0") == "" && !strings.ContainsAny(lit, "eE") {
		return whole
	}
	return lit
}

// expandExponent writes a number with an exponent (4.111111111111111e15) as plain digits (4111111111111111), as a
// float64 would have been printed, so the masker sees the digits that a reader of the number sees. A number without
// an exponent, or with an exponent beyond maxExpandExponent, is returned as it is.
func expandExponent(lit string) string {
	i := strings.IndexAny(lit, "eE")
	if i < 0 {
		return lit
	}
	exp, err := strconv.Atoi(lit[i+1:])
	if err != nil || exp > maxExpandExponent || exp < -maxExpandExponent {
		return lit
	}
	mant, sign := lit[:i], ""
	if mant[0] == '-' {
		sign, mant = "-", mant[1:]
	}
	whole, frac, _ := strings.Cut(mant, ".")
	digits := whole + frac
	point := len(whole) + exp // where the decimal point stands in digits
	trimmed := strings.TrimLeft(digits, "0")
	point -= len(digits) - len(trimmed)
	digits = trimmed
	switch {
	case digits == "":
		return "0"
	case point <= 0:
		return sign + "0." + strings.Repeat("0", -point) + digits
	case point >= len(digits):
		return sign + digits + strings.Repeat("0", point-len(digits))
	}
	return sign + digits[:point] + "." + digits[point:]
}
