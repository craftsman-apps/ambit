package main

import "testing"

func TestMaxItemBytes(t *testing.T) {
	for _, c := range []struct {
		in   string
		want int
		fail bool
	}{
		{in: "1024", want: 1024},
		{in: "1Ki", want: 1024},
		{in: "256Ki", want: 256 << 10},
		{in: "8388608", want: 8 << 20},
		{in: "8Mi", want: 8 << 20},
		{in: "8388609", fail: true},
		{in: "1023", fail: true},
		{in: "0", fail: true},
		{in: "-1", fail: true},
		{in: "9223372036854775807", fail: true},
		{in: "abc", fail: true},
		{in: "", fail: true},
	} {
		got, err := maxItemBytes(c.in)
		if c.fail {
			if err == nil {
				t.Errorf("%q: want an error, got %d", c.in, got)
			} else if err.Error() == "" {
				t.Errorf("%q: the error has no message", c.in)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%q: got %d, %v; want %d", c.in, got, err, c.want)
		}
	}
}
