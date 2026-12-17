package main

import (
	"testing"

	"k8s.io/client-go/rest"

	"github.com/craftsman-apps/ambit/internal/console"
)

func TestKeySettingsFromEnv(t *testing.T) {
	for name, c := range map[string]struct {
		days, max string
		want      console.KeySettings
		fail      bool
	}{
		"defaults":      {"", "", console.KeySettings{Enabled: true, InactivityDays: 30, MaxDays: 365}, false},
		"valid":         {"1", "90", console.KeySettings{Enabled: true, InactivityDays: 1, MaxDays: 90}, false},
		"upper bound":   {"365", "30", console.KeySettings{Enabled: true, InactivityDays: 365, MaxDays: 30}, false},
		"text defaults": {"abc", "xyz", console.KeySettings{Enabled: true, InactivityDays: 30, MaxDays: 365}, false},
		"zero days":     {"0", "", console.KeySettings{}, true},
		"negative days": {"-30", "", console.KeySettings{}, true},
		"days too big":  {"366", "", console.KeySettings{}, true},
		"max 60":        {"", "60", console.KeySettings{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AMBIT_KEYS_INACTIVITY_DAYS", c.days)
			t.Setenv("AMBIT_KEYS_MAX_DAYS", c.max)
			got, err := keySettingsFromEnv()
			if (err != nil) != c.fail || (!c.fail && got != c.want) {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestServiceSettingsFromEnv(t *testing.T) {
	for name, c := range map[string]struct {
		enabled, max, exposure string
		want                   console.ServiceSettings
		fail                   bool
	}{
		"defaults":          {"", "", "", console.ServiceSettings{Enabled: true, MaxDays: 90, ExposureDays: 7}, false},
		"off":               {"false", "365", "0", console.ServiceSettings{Enabled: false, MaxDays: 365, ExposureDays: 0}, false},
		"upper bound":       {"true", "30", "30", console.ServiceSettings{Enabled: true, MaxDays: 30, ExposureDays: 30}, false},
		"max 60":            {"", "60", "", console.ServiceSettings{}, true},
		"exposure 31":       {"", "", "31", console.ServiceSettings{}, true},
		"negative exposure": {"", "", "-1", console.ServiceSettings{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AMBIT_SA_ENABLED", c.enabled)
			t.Setenv("AMBIT_SA_MAX_DAYS", c.max)
			t.Setenv("AMBIT_SA_EXPOSURE_DAYS", c.exposure)
			got, err := serviceSettingsFromEnv()
			if (err != nil) != c.fail || (!c.fail && got != c.want) {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

// capture.maxItemBytes reaches the console as AMBIT_CAPTURE_MAX_ITEM_BYTES (bytes, from the chart); it is 1 KiB to 8 MiB, default 256 KiB.
func TestCaptureMaxItemBytesFromEnv(t *testing.T) {
	for name, c := range map[string]struct {
		value string
		want  int64
		fail  bool
	}{
		"default":    {"", 256 << 10, false},
		"1Ki":        {"1024", 1 << 10, false},
		"256Ki":      {"262144", 256 << 10, false},
		"8Mi":        {"8388608", 8 << 20, false},
		"below 1Ki":  {"1023", 0, true},
		"above 8Mi":  {"8388609", 0, true},
		"not number": {"256Ki", 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AMBIT_CAPTURE_MAX_ITEM_BYTES", c.value)
			got, err := captureSettingsFromEnv()
			if (err != nil) != c.fail || (!c.fail && got.MaxItemBytes != c.want) {
				t.Fatalf("got %d, %v", got.MaxItemBytes, err)
			}
		})
	}
}

func TestReviewConfigAllowsMoreThanTheGuardsLimitForOneAddress(t *testing.T) {
	base := &rest.Config{Host: "https://kube.example", QPS: 5, Burst: 10}
	rc := reviewConfig(base)
	if rc.QPS != 50 || rc.Burst != 100 || rc.Host != base.Host {
		t.Fatalf("QPS %v, burst %v, host %q; want 50, 100, %q", rc.QPS, rc.Burst, rc.Host, base.Host)
	}
	if base.QPS != 5 || base.Burst != 10 {
		t.Fatalf("the shared configuration changed: QPS %v, burst %v (the other clients keep the default)", base.QPS, base.Burst)
	}
}
