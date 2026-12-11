package console

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// Every Helm value of capture that a document names (`capture.something`) exists in values.yaml, so a renamed or removed value does not
// stay in the text that an auditor reads.
func TestDocsNameOnlyCaptureValuesThatExist(t *testing.T) {
	raw, err := os.ReadFile("../../charts/ambit/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]any
	if err := yaml.Unmarshal(raw, &values); err != nil {
		t.Fatal(err)
	}
	exists := func(path string) bool {
		var cur any = values
		for _, part := range strings.Split(path, ".") {
			m, ok := cur.(map[string]any)
			if !ok {
				return false
			}
			if cur, ok = m[part]; !ok {
				return false
			}
		}
		return true
	}
	name := regexp.MustCompile("`(capture(?:\\.[A-Za-z]+)+)`")
	for _, doc := range []string{"compliance.md", "audit.md", "offboarding.md", "concepts.md", "install.md", "upgrading.md", "notifications.md"} {
		b, err := os.ReadFile("../../docs/" + doc)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range name.FindAllStringSubmatch(string(b), -1) {
			if !exists(m[1]) {
				t.Errorf("docs/%s names the value %s, which is not in values.yaml", doc, m[1])
			}
		}
	}
}
