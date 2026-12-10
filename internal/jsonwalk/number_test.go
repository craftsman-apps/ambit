package jsonwalk

import "testing"

func TestExpandExponent(t *testing.T) {
	for in, want := range map[string]string{
		"12.5":                 "12.5",
		"4111111111111111e0":   "4111111111111111",
		"4.111111111111111e15": "4111111111111111",
		"4.111E+3":             "4111",
		"4.1111e3":             "4111.1",
		"1.5e3":                "1500",
		"-1.5e3":               "-1500",
		"15e-1":                "1.5",
		"1.5e-3":               "0.0015",
		"0.5e1":                "5",
		"0e5":                  "0",
		"1e400":                "1e400", // too far to write out: kept as it is
		"1e-400":               "1e-400",
	} {
		if got := expandExponent(in); got != want {
			t.Errorf("expandExponent(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestNumberText(t *testing.T) {
	for in, want := range map[string]string{
		"4111111111111111.0":   "4111111111111111",
		"4111111111111111.000": "4111111111111111",
		"12.50":                "12.50", // other digits in the fraction: the zero stays
		"100":                  "100",   // no point: the zeros are digits
		"100.0":                "100",
		"-1.0":                 "-1",
		"0.0":                  "0",
		"0.10":                 "0.10",
		"1.50e400":             "1.50e400", // not written out: kept as it is
		"4.0e15":               "4000000000000000",
	} {
		if got := NumberText(in); got != want {
			t.Errorf("NumberText(%s) = %s, want %s", in, got, want)
		}
	}
}
