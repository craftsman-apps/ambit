package cli

import "testing"

func TestModuleVersion(t *testing.T) {
	for in, want := range map[string]string{
		"v0.7.1":                               "0.7.1",
		"v0.8.0-rc.1":                          "0.8.0-rc.1",
		"(devel)":                              "dev",
		"":                                     "dev",
		"v0.7.2-0.20261207101530-abcdef123456": "dev",
		"v0.0.0-20261207101530-abcdef123456":   "dev",
		"v0.7.1-0.20261207101530-abcdef123456+dirty": "dev",
		"v0.7.1+dirty":  "dev",
		"not-a-version": "dev",
	} {
		if got := moduleVersion(in); got != want {
			t.Errorf("moduleVersion(%q) = %q, want %q", in, got, want)
		}
	}
}
