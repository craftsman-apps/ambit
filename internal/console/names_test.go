package console

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
)

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// testdata/names.json is shared with web/scripts/forms.test.mjs: the form shows the name the console will make.
func TestSlugName(t *testing.T) {
	data, err := os.ReadFile("testdata/names.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Display string `json:"display"`
		Max     int    `json:"max"`
		Slug    string `json:"slug"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		got := slugName(c.Display, c.Max)
		if got != c.Slug {
			t.Errorf("slugName(%q, %d) = %q, want %q", c.Display, c.Max, got, c.Slug)
		}
		if got != "" && !dnsLabel.MatchString(got) {
			t.Errorf("slugName(%q) = %q is not a valid Kubernetes name", c.Display, got)
		}
	}
}

func TestNameCandidates(t *testing.T) {
	sfx := []string{"ab12", "cd34"}
	if got := strings.Join(nameCandidates("z-ai/glm-5.3", 63, "model", sfx), " "); got != "z-ai-glm-5-3 z-ai-glm-5-3-ab12 z-ai-glm-5-3-cd34" {
		t.Errorf("plain name first, then the suffixed ones: %q", got)
	}
	// Nothing usable in the name: the fallback word, always with a suffix.
	if got := strings.Join(nameCandidates("日本語", 63, "model", sfx), " "); got != "model-ab12 model-cd34" {
		t.Errorf("fallback: %q", got)
	}
	// The suffix must fit: a name at the limit is cut to make room, and still ends in a letter or digit.
	long := strings.Repeat("a", 39) + " b"
	for _, c := range nameCandidates(long, 40, "server", sfx) {
		if len(c) > 40 || !dnsLabel.MatchString(c) {
			t.Errorf("candidate %q is not a valid 40-character name", c)
		}
	}
}

func TestPickName(t *testing.T) {
	cands := []string{"a", "a-x1", "a-x2"}
	taken := func(set ...string) func(string) (bool, error) {
		return func(n string) (bool, error) {
			for _, s := range set {
				if s == n {
					return true, nil
				}
			}
			return false, nil
		}
	}
	for _, c := range []struct {
		taken []string
		want  string
	}{{nil, "a"}, {[]string{"a"}, "a-x1"}, {[]string{"a", "a-x1"}, "a-x2"}} {
		if got, err := pickName(cands, taken(c.taken...)); err != nil || got != c.want {
			t.Errorf("taken %v: got %q, %v; want %q", c.taken, got, err, c.want)
		}
	}
	if _, err := pickName(cands, taken("a", "a-x1", "a-x2")); !errors.Is(err, errNoFreeName) {
		t.Errorf("every candidate taken: %v", err)
	}
	boom := errors.New("lookup failed")
	if _, err := pickName(cands, func(string) (bool, error) { return false, boom }); !errors.Is(err, boom) {
		t.Errorf("a failed lookup must stop the search, got %v", err)
	}
}

func TestRandomSuffixes(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range randomSuffixes(20) {
		if len(s) != suffixLen || !regexp.MustCompile(`^[a-z0-9]+$`).MatchString(s) {
			t.Fatalf("bad suffix %q", s)
		}
		seen[s] = true
	}
	if len(seen) < 15 {
		t.Errorf("suffixes are not random: %v", seen)
	}
}

func TestCheckDisplayName(t *testing.T) {
	for _, ok := range []string{"z-ai/glm-5.3", "Zürich team", "日本語 モデル", "  trimmed  ", "Weird ☃ symbols: <>&\"'", strings.Repeat("é", 100)} {
		if got, err := checkDisplayName("name", "name", ok); err != nil || got != strings.TrimSpace(ok) {
			t.Errorf("%q: got %q, %v", ok, got, err)
		}
	}
	for in, want := range map[string]string{
		"":                       "Give a name.",
		"   ":                    "Give a name.",
		"a\nb":                   "line break",
		"a\x00b":                 "control character",
		strings.Repeat("x", 101): "too long: at most 100 characters (you typed 101)",
		"bad \xff text":          "not valid text",
	} {
		_, err := checkDisplayName("name", "name", in)
		if err == nil || err.Field != "name" || !strings.Contains(err.Msg, want) {
			t.Errorf("%q: want error containing %q, got %v", in, want, err)
		}
	}
}
