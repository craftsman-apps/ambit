package cli

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/cli/checks"
	"github.com/craftsman-apps/ambit/internal/cli/helmx"
	"github.com/craftsman-apps/ambit/internal/cli/local"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func installed(version, status string, updated time.Time) []helmx.Release {
	return []helmx.Release{
		{Name: "ambit", Namespace: "ambit-system", Chart: "ambit", ChartVersion: version, Status: status, Revision: 8, Updated: updated},
		{Name: "ambit-crds", Namespace: "ambit-system", Chart: "ambit-crds", ChartVersion: version, Status: "deployed", Revision: 3, Updated: updated},
	}
}

func TestUpgradeHappyPath(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.4.0", "deployed", time.Now().Add(-time.Hour))
	r.tty, r.stdin = true, "y\n"
	code, s := r.run("upgrade", "-f", r.path("values.yaml"))
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	for _, want := range []string{
		"Upgrade Ambit 0.4.0 → 0.5.0 in context prod-eu (https://1.2.3.4:6443), namespace ambit-system\nUpgrade? [y/N]",
		"To the release with agentgateway v1.7.0 (0.4.0)", // not: 0.4.0 is installed
		"✓ Chart ambit 0.5.0", "✓ Ambit 0.5.0 is upgraded in context prod-eu",
	} {
		if want == "To the release with agentgateway v1.7.0 (0.4.0)" {
			if strings.Contains(s, want) {
				t.Errorf("a note of the installed release is listed:\n%s", s)
			}
			continue
		}
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	if len(r.helm.applyOpts) != 2 || r.helm.applyOpts[1].ResetThenReuseValues || r.helm.applyOpts[1].RecoverPending {
		t.Fatalf("apply options = %+v", r.helm.applyOpts)
	}
}

// Owner decision (#462): without -f the stored values stay. -f alone replaces them. -f with --reuse-values layers.
func TestUpgradeValuesRules(t *testing.T) {
	stored := map[string]map[string]any{"ambit/user": {"protection": map[string]any{"enabled": true}, "limits": map[string]any{"enabled": true}}}
	r := newInstallRig(t)
	r.helm.list, r.helm.values = installed("0.5.0", "deployed", time.Now()), stored
	code, s := r.run("upgrade", "--yes")
	if code != 0 || !strings.Contains(s, "Your 2 settings are kept: limits.enabled, protection.enabled.") {
		t.Fatalf("no flags: exit %d\n%s", code, s)
	}
	if o := r.helm.applyOpts[1]; !o.ResetThenReuseValues || r.helm.applyVals[1] != nil {
		t.Fatalf("no flags: apply = %+v %+v", o, r.helm.applyVals[1])
	}

	// -f alone: the file replaces all values, as before.
	r = newInstallRig(t)
	r.helm.list, r.helm.values = installed("0.5.0", "deployed", time.Now()), stored
	if code, s := r.run("upgrade", "-f", r.path("values.yaml"), "--yes"); code != 0 || strings.Contains(s, "settings are kept") {
		t.Fatalf("-f: exit %d\n%s", code, s)
	}
	if o := r.helm.applyOpts[1]; o.ResetThenReuseValues || r.helm.applyVals[1] == nil {
		t.Fatalf("-f: apply = %+v %+v", o, r.helm.applyVals[1])
	}

	// -f with --reuse-values: the stored values stay and the file goes on top (a usage error before 0.7.0).
	r = newInstallRig(t)
	r.helm.list, r.helm.values = installed("0.5.0", "deployed", time.Now()), stored
	os.WriteFile(r.path("one.yaml"), []byte("protection:\n  enabled: false\n"), 0o600)
	if code, s := r.run("upgrade", "-f", r.path("one.yaml"), "--reuse-values", "--yes"); code != 0 {
		t.Fatalf("-f --reuse-values: exit %d\n%s", code, s)
	}
	o, v := r.helm.applyOpts[1], r.helm.applyVals[1]
	if !o.ResetThenReuseValues || v["protection"].(map[string]any)["enabled"] != false || v["limits"] != nil {
		t.Fatalf("-f --reuse-values: apply = %+v, only the file must go on top: %+v", o, v)
	}
}

// 0.9.0 (RP1): the audit trail is on when the values do not set it. The upgrade says so before the question, unless the
// release runs it already or the values say true or false.
func TestUpgradeWarnsThatTheAuditTrailTurnsOn(t *testing.T) {
	const turnsOn = "The audit trail turns on with this upgrade"
	ev := func(on bool) map[string]any { return map[string]any{"evidence": map[string]any{"enabled": on}} }
	other := map[string]any{"limits": map[string]any{"enabled": true}}
	def := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "standard", Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"}}}
	fileOff := "evidence:\n  enabled: false\n"
	for _, tc := range []struct {
		name   string
		values map[string]map[string]any
		file   string // -f with this content ("" = no -f)
		ctrl   []client.Object
		warn   bool // the audit warning
		stor   bool // the StorageClass warning
	}{
		{name: "stored values without the key", values: map[string]map[string]any{"ambit/user": other}, warn: true, stor: true},
		{name: "stored values without the key, a default StorageClass", values: map[string]map[string]any{"ambit/user": other}, ctrl: []client.Object{def}, warn: true},
		{name: "nothing stored", warn: true, stor: true},
		{name: "stored false", values: map[string]map[string]any{"ambit/user": ev(false)}},
		{name: "stored true", values: map[string]map[string]any{"ambit/user": ev(true)}},
		// limits.enabled: the bundled Valkey gets a volume at this upgrade, so it needs the StorageClass.
		{name: "the release runs it already", values: map[string]map[string]any{"ambit/user": other, "ambit/all": ev(true)}, stor: true},
		{name: "-f without the key", values: map[string]map[string]any{"ambit/user": ev(false)}, file: "limits:\n  enabled: true\n", warn: true, stor: true},
		{name: "-f with false", values: map[string]map[string]any{"ambit/user": other}, file: fileOff},
		{name: "stored null (Helm drops the default: it stays off)", values: map[string]map[string]any{"ambit/user": {"evidence": map[string]any{"enabled": nil}}}},
		{name: "-f with true", values: map[string]map[string]any{"ambit/user": other}, file: "evidence:\n  enabled: true\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newInstallRig(t)
			r.helm.list, r.helm.values = installed("0.4.0", "deployed", time.Now()), tc.values
			r.ctrl = fakeCtrl(nil, tc.ctrl...)
			args := []string{"upgrade", "--yes"}
			if tc.file != "" {
				os.WriteFile(r.path("f.yaml"), []byte(tc.file), 0o600)
				args = append(args, "-f", r.path("f.yaml"))
			}
			code, s := r.run(args...)
			if code != 0 {
				t.Fatalf("exit %d\n%s", code, s)
			}
			if got := strings.Contains(s, turnsOn); got != tc.warn {
				t.Errorf("audit warning = %v, want %v\n%s", got, tc.warn, s)
			}
			if got := strings.Contains(s, "no default StorageClass"); got != tc.stor {
				t.Errorf("StorageClass warning = %v, want %v\n%s", got, tc.stor, s)
			}
			if tc.warn {
				for _, want := range []string{"2 GiB more memory", "10 GiB volume", "evidence: {enabled: false}", "ambit upgrade --reuse-values -f <that file>"} {
					if !strings.Contains(s, want) {
						t.Errorf("missing %q in\n%s", want, s)
					}
				}
				if i, j := strings.Index(s, turnsOn), strings.Index(s, "Upgrade Ambit"); i > j {
					t.Errorf("the warning comes after the question:\n%s", s)
				}
			}
		})
	}
}

// A memory limit or a volume that the values set is named in the warning, not the default.
func TestUpgradeAuditWarningNamesTheSizesOfTheValues(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.4.0", "deployed", time.Now())
	r.helm.values = map[string]map[string]any{"ambit/user": {"evidence": map[string]any{
		"clickhouse": map[string]any{"storage": "40Gi", "resources": map[string]any{"limits": map[string]any{"memory": "4096Mi"}}}}}}
	code, s := r.run("upgrade", "--yes")
	if code != 0 || !strings.Contains(s, "the ClickHouse limit is 4096Mi) and a 40Gi volume") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// An own ClickHouse (evidence.clickhouse.external.host): no memory or volume text and no StorageClass check.
func TestUpgradeAuditWarningWithAnExternalClickHouse(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.4.0", "deployed", time.Now())
	r.helm.values = map[string]map[string]any{"ambit/user": {"evidence": map[string]any{"clickhouse": map[string]any{"external": map[string]any{"host": "ch.example.com"}}}}}
	code, s := r.run("upgrade", "--yes")
	if code != 0 || !strings.Contains(s, "The audit trail turns on with this upgrade") || !strings.Contains(s, "the collector starts (512Mi memory limit)") ||
		strings.Contains(s, "2 GiB") || strings.Contains(s, "StorageClass") {
		t.Fatalf("exit %d\n%s", code, s)
	}
	if strings.Contains(s, "ch.example.com") {
		t.Fatalf("the host is printed:\n%s", s)
	}
}

// ambit update is the same command as ambit upgrade.
func TestUpdateIsUpgrade(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.4.0", "deployed", time.Now())
	if code, s := r.run("update", "--yes"); code != 0 || !strings.Contains(s, "✓ Ambit 0.5.0 is upgraded") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// A local try has no production checklist (the rule of ambit check): the upgrade is green without exit 3.
func TestUpgradeSkipsTheProductionChecklistOnALocalInstall(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.4.0", "deployed", time.Now())
	r.helm.values = map[string]map[string]any{"ambit/all": {"console": map[string]any{"url": "http://console.localtest.me:8080"}}}
	r.results[checks.GroupProduction] = []checks.Result{{ID: "P2", Status: checks.Fail, Message: "bootstrap admin is on"}}
	code, s := r.run("upgrade", "--yes")
	if code != 0 || !strings.Contains(s, "Production checklist: skipped") || strings.Contains(s, "P2") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// The host must be localtest.me or under it: a production name that only contains it still gets the checklist.
func TestUpgradeKeepsTheProductionChecklistForANameThatContainsLocaltest(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.4.0", "deployed", time.Now())
	r.helm.values = map[string]map[string]any{"ambit/all": {"console": map[string]any{"url": "http://console.localtest.me.example.com"}}}
	r.results[checks.GroupProduction] = []checks.Result{{ID: "P2", Status: checks.Fail, Message: "bootstrap admin is on"}}
	code, s := r.run("upgrade", "--yes")
	if code != 3 || strings.Contains(s, "Production checklist: skipped") || !strings.Contains(s, "P2") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// --reuse-values: the stored values decide (Helm's --reset-then-reuse-values); the Secret names come from them.
func TestUpgradeReuseValues(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.5.0", "deployed", time.Now())
	r.helm.values = map[string]map[string]any{"ambit/user": {"gateway": map[string]any{"tls": map[string]any{"certificateSecret": "stored-tls"}}}}
	os.WriteFile(r.path("crt"), []byte("CERTIFICATE-1234567890"), 0o600)
	code, s := r.run("upgrade", "--reuse-values", "--yes", "--secret-file", "stored-tls/tls.crt="+r.path("crt"))
	if code != 0 || !strings.Contains(s, "applies the same version again (a repair)") {
		t.Fatalf("exit %d\n%s", code, s)
	}
	if !r.helm.applyOpts[1].ResetThenReuseValues || r.helm.applyVals[1] != nil {
		t.Fatalf("apply = %+v %+v", r.helm.applyOpts, r.helm.applyVals)
	}
}

// 3.3 downgrade: installed 0.6.0, CLI 0.5.0 → exit 1, no write.
func TestUpgradeRefusesDowngrade(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.6.0", "deployed", time.Now())
	code, s := r.run("upgrade", "-f", r.path("values.yaml"), "--yes")
	if code != 1 || !strings.Contains(s, "use an ambit CLI of version 0.6.0, or helm rollback ambit <revision>") || r.wrote() {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// A stopped upgrade left revision 8 (0.8.0) pending; revision 7 (0.4.0) is deployed. With a CLI of 0.5.0 that is an
// upgrade, not a downgrade: the pending revision must not be read as the installed version.
func TestUpgradeComparesWithTheDeployedRevisionNotAPendingOne(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.8.0", "pending-upgrade", time.Now().Add(-20*time.Minute))
	r.helm.deployed = map[string]*helmx.Release{"ambit": {Name: "ambit", Chart: "ambit", ChartVersion: "0.4.0", Status: "deployed", Revision: 7}}
	r.tty, r.stdin = true, "y\ny\n"
	code, s := r.run("upgrade", "-f", r.path("values.yaml"), "--recover-pending")
	if strings.Contains(s, "newer than this CLI") || code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// Not installed: "use ambit install"; installed by Argo CD: refused.
func TestUpgradeNotInstalled(t *testing.T) {
	r := newInstallRig(t)
	if code, s := r.run("upgrade", "-f", r.path("values.yaml"), "--yes"); code != 1 || !strings.Contains(s, "ambit install -f values.yaml") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// 6.3 pending: refused without --recover-pending; with it, 3 minutes old → refused with the wait time; 20 minutes
// old → asked, then marked failed with the note and upgraded.
func TestUpgradePendingRelease(t *testing.T) {
	r := newInstallRig(t)
	started := time.Now().Add(-3 * time.Minute)
	r.helm.list = installed("0.4.0", "pending-upgrade", started)
	code, s := r.run("upgrade", "-f", r.path("values.yaml"), "--yes")
	if code != 1 || !strings.Contains(s, "the release ambit is pending-upgrade since") || !strings.Contains(s, "ambit upgrade --recover-pending") || r.wrote() {
		t.Fatalf("no flag: exit %d\n%s", code, s)
	}
	code, s = r.run("upgrade", "-f", r.path("values.yaml"), "--yes", "--recover-pending")
	wait := started.Add(15 * time.Minute).UTC().Format("15:04")
	if code != 1 || !strings.Contains(s, "revision 8 of ambit started 3m0s ago") || !strings.Contains(s, "wait until "+wait+" UTC") || r.wrote() {
		t.Fatalf("3 minutes: exit %d\n%s", code, s)
	}
	r.helm.list = installed("0.4.0", "pending-upgrade", time.Now().Add(-20*time.Minute))
	r.tty, r.stdin = true, "y\nn\n"
	code, s = r.run("upgrade", "-f", r.path("values.yaml"), "--recover-pending")
	if code != 1 || !strings.Contains(s, "Mark revision 8 of ambit as failed and upgrade? [y/N]") || r.wrote() {
		t.Fatalf("20 minutes, answer n: exit %d\n%s", code, s)
	}
	r.stdin = "y\ny\n"
	code, s = r.run("upgrade", "-f", r.path("values.yaml"), "--recover-pending")
	if code != 0 || !r.helm.applyOpts[1].RecoverPending || r.helm.applyOpts[1].RecoverNote != recoverNote {
		t.Fatalf("20 minutes, answer y: exit %d %+v\n%s", code, r.helm.applyOpts, s)
	}
}

// 6.1 discovery: an install made by hand with other release names is upgraded under those names.
// 5.3: the target is printed also with --yes (no question).
func TestUpgradePrintsTargetWithYes(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.4.0", "deployed", time.Now())
	code, s := r.run("upgrade", "-f", r.path("values.yaml"), "--yes")
	if code != 0 || !strings.Contains(s, "Upgrade Ambit 0.4.0 → 0.5.0 in context prod-eu (https://1.2.3.4:6443), namespace ambit-system\n") || strings.Contains(s, "[y/N]") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

func TestUpgradeUsesDiscoveredNames(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = []helmx.Release{{Name: "gw", Chart: "ambit", ChartVersion: "0.4.0", Status: "deployed", Namespace: "ambit-system"},
		{Name: "gw-crds", Chart: "ambit-crds", ChartVersion: "0.4.0", Status: "deployed", Namespace: "ambit-system"}}
	code, s := r.run("upgrade", "-f", r.path("values.yaml"), "--yes")
	if code != 0 || !strings.Contains(s, "Found the release gw of chart ambit") ||
		strings.Join(r.helm.applied, ",") != "gw-crds oci://ghcr.io/craftsman-apps/charts/ambit-crds 0.5.0,gw oci://ghcr.io/craftsman-apps/charts/ambit 0.5.0" {
		t.Fatalf("exit %d, applied %v\n%s", code, r.helm.applied, s)
	}
}

func TestUpgradeDryRun(t *testing.T) {
	r := newInstallRig(t)
	r.helm.list = installed("0.4.0", "deployed", time.Now())
	applied := 0
	r.ctrl = fakeCtrl(&applied)
	code, s := r.run("upgrade", "-f", r.path("values.yaml"), "--dry-run")
	if code != 0 || !strings.Contains(s, "Would upgrade ambit-crds 0.5.0") || strings.Contains(s, "[y/N]") || r.wrote() || applied != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// The notes table names headings that exist in docs/upgrading.md, in release order.
func TestUpgradeNotesMatchTheDocs(t *testing.T) {
	b, err := os.ReadFile("../../docs/upgrading.md")
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range upgradeNotes {
		if !strings.Contains(string(b), "\n## "+n.heading+"\n") {
			t.Errorf("docs/upgrading.md has no heading %q", n.heading)
		}
		if i > 0 && semverLess(n.version, upgradeNotes[i-1].version) {
			t.Errorf("upgradeNotes is not in release order at %s", n.version)
		}
	}
	// From 0.10.0 on every section with a release in its heading has a line, so that `ambit upgrade` names it.
	listed := map[string]bool{}
	for _, n := range upgradeNotes {
		listed[n.heading] = true
	}
	for _, m := range regexp.MustCompile(`(?m)^## (.*\((\d+\.\d+\.\d+)\))$`).FindAllStringSubmatch(string(b), -1) {
		if !semverLess(m[2], "0.10.0") && !listed[m[1]] {
			t.Errorf("upgradeNotes has no line for the section %q of docs/upgrading.md", m[1])
		}
	}
	if got := upgradeLinks("0.2.0", "0.4.0"); len(got) != 3 || !strings.Contains(got[1], "#to-the-release-with-access-rules-that-name-people") ||
		!strings.Contains(got[2], "#to-the-release-with-agentgateway-v170") {
		t.Fatalf("links = %q", got)
	}
}

func TestUpgradeLinksFrom050To060NameTheThreeSections(t *testing.T) {
	got := upgradeLinks("0.5.0", "0.6.0")
	want := []string{"#to-the-release-with-agents-060", "#to-the-release-with-the-public-front-door-060",
		"#to-the-release-with-oauth-sign-in-and-the-injection-guard-060"}
	if len(got) != 4 {
		t.Fatalf("links = %q", got)
	}
	for i, w := range want {
		if !strings.HasSuffix(got[i+1], w) {
			t.Errorf("line %d = %q, want suffix %q", i+1, got[i+1], w)
		}
	}
}

func TestUpgradeLinksFrom060To070NameTheNineSections(t *testing.T) {
	got := upgradeLinks("0.6.0", "0.7.0")
	want := []string{"#to-the-release-with-the-exact-tool-fingerprint-070", "#to-the-release-with-refusal-reasons-070",
		"#to-the-release-with-the-usage-summary-070", "#to-the-release-with-the-console-test-buttons-070",
		"#to-the-release-with-the-consoles-port-policy-070", "#to-the-release-with-the-version-check-of-edit-forms-070",
		"#to-the-release-with-the-approval-screen-070", "#to-the-release-with-the-model-and-mcp-server-pages-070",
		"#to-the-release-with-sign-in-network-and-api-changes-070"}
	if len(got) != len(want)+1 {
		t.Fatalf("links = %q", got)
	}
	for i, w := range want {
		if !strings.HasSuffix(got[i+1], w) {
			t.Errorf("line %d = %q, want suffix %q", i+1, got[i+1], w)
		}
	}
}

func TestUpgradeLinksFrom070To071NameTheSection(t *testing.T) {
	got := upgradeLinks("0.7.0", "0.7.1")
	want := "#to-the-release-with-the-stricter-local-up-the-valkey-memory-limit-and-oauth-sign-in-steps-071"
	if len(got) != 2 || !strings.HasSuffix(got[1], want) {
		t.Fatalf("links = %q", got)
	}
}

// The 0.8.0 notes are printed when upgrading from 0.7.1, the capture note among them, with the anchor the docs site makes.
func TestUpgradeLinksFrom071To080NameTheSections(t *testing.T) {
	got := upgradeLinks("0.7.1", "0.8.0")
	if len(got) != 6 { // the line that introduces them, and the five sections of 0.8.0
		t.Fatalf("links = %q", got)
	}
	want := "To the release with content capture and its evidence (0.8.0): https://ambitproject.dev/docs/upgrading#to-the-release-with-content-capture-and-its-evidence-080"
	if !strings.HasSuffix(got[5], want) {
		t.Errorf("last link = %q, want it to end with %q", got[5], want)
	}
	if len(upgradeLinks("0.8.0", "0.8.0")) != 0 {
		t.Errorf("a cluster that is on 0.8.0 already gets 0.8.0 notes: %q", upgradeLinks("0.8.0", "0.8.0"))
	}
}

// The 0.8.2 notes are printed when upgrading from 0.8.0, the agentgateway note among them, with the anchor the docs site makes.
func TestUpgradeLinksFrom080To081NameTheSections(t *testing.T) {
	got := upgradeLinks("0.8.0", "0.8.2")
	if len(got) != 14 { // the line that introduces them, and the thirteen sections of 0.8.2
		t.Fatalf("links = %q", got)
	}
	want := "To the release with agentgateway v1.8.1 and Gateway API v1.7.0 (0.8.2): https://ambitproject.dev/docs/upgrading#to-the-release-with-agentgateway-v181-and-gateway-api-v170-082"
	if !strings.HasSuffix(got[2], want) {
		t.Errorf("second link = %q, want it to end with %q", got[2], want)
	}
	if len(upgradeLinks("0.8.2", "0.8.2")) != 0 {
		t.Errorf("a cluster that is on 0.8.2 already gets 0.8.2 notes: %q", upgradeLinks("0.8.2", "0.8.2"))
	}
	if len(upgradeLinks("0.7.1", "0.8.0")) != 6 {
		t.Errorf("a target of 0.8.0 gets 0.8.2 notes: %q", upgradeLinks("0.7.1", "0.8.0"))
	}
}

// The 0.9.0 notes are printed for an upgrade from 0.8.2 or 0.8.3: the short list first, then every section of 0.9.0 that docs/upgrading.md has.
func TestUpgradeLinksTo090NameTheShortListAndEverySection(t *testing.T) {
	b, err := os.ReadFile("../../docs/upgrading.md")
	if err != nil {
		t.Fatal(err)
	}
	var headings []string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "## ") && strings.HasSuffix(l, "(0.9.0)") {
			headings = append(headings, strings.TrimPrefix(l, "## "))
		}
	}
	for _, from := range []string{"0.8.2", "0.8.3"} {
		got := upgradeLinks(from, "0.9.0")
		if len(got) != len(headings)+1 { // the line that introduces them, and each section of 0.9.0
			t.Fatalf("from %s: %d links, want %d (one for each (0.9.0) heading of docs/upgrading.md): %q", from, len(got), len(headings)+1, got)
		}
		if want := "To 0.9.0: what to do, in order (0.9.0): https://ambitproject.dev/docs/upgrading#to-090-what-to-do-in-order-090"; !strings.HasSuffix(got[1], want) {
			t.Errorf("from %s: first link = %q, want it to end with %q", from, got[1], want)
		}
		for _, h := range headings {
			found := false
			for _, l := range got {
				found = found || strings.Contains(l, h+": https://ambitproject.dev/docs/upgrading#"+anchor(h))
			}
			if !found {
				t.Errorf("from %s: no link for the section %q", from, h)
			}
		}
	}
	if got := upgradeLinks("0.9.0", "0.9.0"); len(got) != 0 {
		t.Errorf("a cluster that is on 0.9.0 already gets 0.9.0 notes: %q", got)
	}
	if got := upgradeLinks("0.8.2", "0.8.3"); len(got) != 0 {
		t.Errorf("a target of 0.8.3 gets 0.9.0 notes: %q", got)
	}
}

// An upgrade from before 0.10.0 does not restart the gateway pods, so an event stream that is open stays open: the CLI
// names the restart command, in the release's namespace.
func TestUpgradeNamesTheGatewayRestartFor0100(t *testing.T) {
	const cmd = "kubectl -n team-ambit rollout restart deploy -l 'gateway.networking.k8s.io/gateway-name in (ambit,ambit-public)'"
	if got := restartNote("0.9.0", "0.10.0", "team-ambit"); !strings.Contains(got, cmd) {
		t.Errorf("0.9.0 to 0.10.0: %q, want the command %q", got, cmd)
	}
	for _, v := range [][2]string{{"0.10.0", "0.10.0"}, {"0.10.0", "0.11.0"}, {"0.8.2", "0.9.0"}} {
		if got := restartNote(v[0], v[1], "team-ambit"); got != "" {
			t.Errorf("%s to %s: %q, want nothing", v[0], v[1], got)
		}
	}
}

func TestUpgradeLinksNameEachVersionOnce(t *testing.T) {
	got := upgradeLinks("0.4.0", "0.5.0")
	if len(got) != 2 || !strings.HasSuffix(got[1], "service accounts (0.5.0): https://ambitproject.dev/docs/upgrading#to-the-release-with-service-accounts-050") {
		t.Fatalf("links = %q", got)
	}
}

// fakeUpdate is the release lookup and the package manager of ambit upgrade: it records every command it was asked to run.
type fakeUpdate struct {
	latest     string
	latestErr  error
	exe        string
	goos       string
	lookups    int
	runs       []string         // "name arg arg": each command run, the package manager and the new ambit
	runErr     map[string]error // by command name
	versionOut string           // what the new ambit prints for --version
	noPath     bool             // ambit is not in PATH
}

func (f *fakeUpdate) env() *updateEnv {
	return &updateEnv{
		Latest: func(context.Context) (string, error) { f.lookups++; return f.latest, f.latestErr },
		Executable: func() (string, error) {
			if f.exe == "" {
				return "/opt/homebrew/Cellar/ambit/0.5.0/bin/ambit", nil
			}
			return f.exe, nil
		},
		LookPath: func(string) (string, error) {
			if f.noPath {
				return "", errors.New("not found")
			}
			return "/opt/homebrew/bin/ambit", nil
		},
		Run: func(_ context.Context, name string, args ...string) error {
			f.runs = append(f.runs, strings.Join(append([]string{name}, args...), " "))
			return f.runErr[name]
		},
		Output: func(_ context.Context, name string, args ...string) (string, error) {
			f.runs = append(f.runs, strings.Join(append([]string{name}, args...), " "))
			return f.versionOut, nil
		},
		GOOS: func() string {
			if f.goos == "" {
				return "darwin"
			}
			return f.goos
		}(),
	}
}

type exitErr int

func (e exitErr) Error() string { return "exit status" }
func (e exitErr) ExitCode() int { return int(e) }

func updateRig(t *testing.T, latest string) *installRig {
	r := newInstallRig(t) // the CLI is 0.5.0
	r.helm.list = installed("0.5.0", "deployed", time.Now())
	r.update = &fakeUpdate{latest: latest, versionOut: "ambit version " + latest + "\n"}
	r.tty, r.stdin = true, "y\n"
	return r
}

// The CLI is old and was installed with Homebrew: it asks, runs brew, and the new CLI does the cluster step with the
// same arguments. This process writes nothing to the cluster.
func TestUpgradeUpdatesTheCLIThenTheNewCLIDoesTheCluster(t *testing.T) {
	r := updateRig(t, "0.6.0")
	r.args = []string{"update", "--context", "prod-eu", "-n", "ambit-system"}
	code, s := r.run("upgrade")
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	for _, want := range []string{"ambit 0.6.0 is available (this CLI is 0.5.0).", "Update the CLI (Homebrew): brew upgrade craftsman-apps/tap/ambit",
		"Then the new CLI upgrades the cluster to 0.6.0 and keeps your settings.", "Update the CLI? [y/N]", "The CLI is now 0.6.0."} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in\n%s", want, s)
		}
	}
	want := []string{"brew upgrade craftsman-apps/tap/ambit", "/opt/homebrew/bin/ambit --version",
		"/opt/homebrew/bin/ambit update --context prod-eu -n ambit-system --skip-cli"}
	if strings.Join(r.update.runs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("commands run:\n%s\nwant:\n%s", strings.Join(r.update.runs, "\n"), strings.Join(want, "\n"))
	}
	if r.wrote() {
		t.Fatal("the old CLI wrote to the cluster")
	}
}

// What the new CLI exits with is what the command exits with (its own error text was already printed).
func TestUpgradeCLIUpdateKeepsTheExitCodeOfTheNewCLI(t *testing.T) {
	r := updateRig(t, "0.6.0")
	r.update.runErr = map[string]error{"/opt/homebrew/bin/ambit": exitErr(3)}
	if code, _ := r.run("upgrade"); code != 3 {
		t.Fatalf("exit %d, want 3", code)
	}
}

// The binary that takes over must report exactly the new version: 0.7.0-rc.1 is not 0.7.0.
func TestUpgradeCLIUpdateRefusesAnotherVersionOfTheNewCLI(t *testing.T) {
	r := updateRig(t, "0.7.0")
	r.update.versionOut = "ambit version 0.7.0-rc.1\n"
	code, s := r.run("upgrade")
	if code != 1 || !strings.Contains(s, "the CLI was not updated to 0.7.0") || len(r.update.runs) != 2 || r.wrote() {
		t.Fatalf("exit %d, commands %v\n%s", code, r.update.runs, s)
	}
}

// A "--" at the end of the arguments: --skip-cli goes before it, or the new CLI reads it as an argument.
func TestUpgradeCLIUpdateKeepsSkipCLIBeforeDashDash(t *testing.T) {
	r := updateRig(t, "0.6.0")
	r.args = []string{"update", "--context", "prod-eu", "--"}
	if code, s := r.run("upgrade"); code != 0 {
		t.Fatalf("exit %d\n%s", code, s)
	}
	if got := r.update.runs[len(r.update.runs)-1]; got != "/opt/homebrew/bin/ambit update --context prod-eu --skip-cli --" {
		t.Fatalf("the new CLI ran %q", got)
	}
}

// Nothing runs until the person says yes.
func TestUpgradeCLIUpdateDeclined(t *testing.T) {
	r := updateRig(t, "0.6.0")
	r.stdin = "n\n"
	code, s := r.run("upgrade")
	if code == 0 || len(r.update.runs) != 0 || r.wrote() {
		t.Fatalf("exit %d, commands %v\n%s", code, r.update.runs, s)
	}
	r = updateRig(t, "0.6.0")
	r.tty, r.stdin = false, ""
	if code, s := r.run("upgrade"); code != 2 || len(r.update.runs) != 0 {
		t.Fatalf("without a terminal and without --yes: exit %d, commands %v\n%s", code, r.update.runs, s)
	}
}

// A CLI that cannot update itself prints the exact command and stops with exit 1; the cluster is not touched.
func TestUpgradeCLIThatCannotUpdateItself(t *testing.T) {
	r := updateRig(t, "0.6.0")
	r.update.exe, r.update.goos = "/home/a/.local/bin/ambit", "linux"
	code, s := r.run("upgrade", "--yes")
	if code != 1 || !strings.Contains(s, "this ambit cannot update itself") || !strings.Contains(s, "curl -fsSL https://ambitproject.dev/install.sh | sh") ||
		!strings.Contains(s, "ambit upgrade --skip-cli") || len(r.update.runs) != 0 || r.wrote() {
		t.Fatalf("exit %d, commands %v\n%s", code, r.update.runs, s)
	}
}

// The package manager does not have the release yet: the cluster is not upgraded to the old version in its name.
func TestUpgradeCLIUpdateThatDidNotUpdate(t *testing.T) {
	r := updateRig(t, "0.6.0")
	r.update.versionOut = "ambit version 0.5.0\n"
	code, s := r.run("upgrade", "--yes")
	if code != 1 || !strings.Contains(s, "the CLI was not updated to 0.6.0") || len(r.update.runs) != 2 || r.wrote() {
		t.Fatalf("exit %d, commands %v\n%s", code, r.update.runs, s)
	}
	r = updateRig(t, "0.6.0")
	r.update.runErr = map[string]error{"brew": errors.New("exit status 1")}
	if code, s := r.run("upgrade", "--yes"); code != 1 || !strings.Contains(s, "the CLI was not updated") || len(r.update.runs) != 1 {
		t.Fatalf("brew failed: exit %d, commands %v\n%s", code, r.update.runs, s)
	}
	r = updateRig(t, "0.6.0")
	r.update.noPath = true
	if code, s := r.run("upgrade", "--yes"); code != 1 || !strings.Contains(s, "ambit is not found in PATH") {
		t.Fatalf("no ambit in PATH: exit %d\n%s", code, s)
	}
}

// A dry run shows the CLI and the cluster plan and runs nothing.
func TestUpgradeCLIUpdateDryRun(t *testing.T) {
	r := updateRig(t, "0.6.0")
	code, s := r.run("upgrade", "--dry-run")
	if code != 0 || len(r.update.runs) != 0 || r.wrote() || !strings.Contains(s, "brew upgrade craftsman-apps/tap/ambit") || !strings.Contains(s, "dry run") {
		t.Fatalf("exit %d, commands %v\n%s", code, r.update.runs, s)
	}
}

// No newer release, no answer, --skip-cli and a development build: the cluster is upgraded to this CLI's version.
func TestUpgradeWithoutACLIUpdate(t *testing.T) {
	for name, c := range map[string]struct {
		latest  string
		err     error
		args    []string
		lookups int
		note    string
	}{
		"latest":   {latest: "0.5.0", lookups: 1},
		"newer":    {latest: "0.4.0", lookups: 1},
		"offline":  {err: errors.New("dial tcp: no route to host"), lookups: 1, note: "Could not look for a newer release (dial tcp: no route to host)"},
		"skip-cli": {latest: "0.6.0", args: []string{"--skip-cli"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := updateRig(t, c.latest)
			r.update.latestErr = c.err
			code, s := r.run(append([]string{"upgrade", "--yes"}, c.args...)...)
			if code != 0 || r.update.lookups != c.lookups || len(r.update.runs) != 0 || !strings.Contains(s, "✓ Ambit 0.5.0 is upgraded") || !strings.Contains(s, c.note) {
				t.Fatalf("exit %d, lookups %d, commands %v\n%s", code, r.update.lookups, r.update.runs, s)
			}
		})
	}
}

// localUpgradeRig is a rig whose kubeconfig has the context kind-ambit, with a local environment of fakes.
func localUpgradeRig(t *testing.T) (*installRig, *statusKind) {
	r := newInstallRig(t)
	os.WriteFile(r.kc, []byte(localKubeconfig), 0o600)
	k := &statusKind{exists: true}
	store := local.Store{Dir: t.TempDir()}
	store.Write(local.State{Name: "ambit", Status: "ready", ContainerID: "abc"})
	r.local = &local.Env{Store: store, Kind: k, ContainerID: func(string) (string, error) { return "abc", nil },
		OpenOps: func(_, _ string) (local.Ops, error) { return labelOps{}, nil },
		Docker: func() local.DockerInfo {
			return local.ParseDockerInfo([]byte(`{"ServerVersion":"29.1.0","OperatingSystem":"Docker Desktop","MemTotal":8217030656}`))
		}}
	r.helm.list = installed("0.4.0", "deployed", time.Now())
	return r, k
}

func TestUpgradeLocal(t *testing.T) {
	r, _ := localUpgradeRig(t)
	code, s := r.run("upgrade", "--local", "--yes")
	if code != 0 || !strings.Contains(s, "in context kind-ambit (https://127.0.0.1:50123)") || !strings.Contains(s, "✓ Ambit 0.5.0 is upgraded in context kind-ambit") {
		t.Fatalf("exit %d\n%s", code, s)
	}
	if len(r.helm.applied) != 2 {
		t.Fatalf("applied %v", r.helm.applied)
	}
}

// --local touches nothing unless both marks of ambit local up are there.
func TestUpgradeLocalNeedsAClusterOfLocalUp(t *testing.T) {
	r, k := localUpgradeRig(t)
	k.exists = false
	if code, s := r.run("upgrade", "--local", "--yes"); code != 1 || !strings.Contains(s, `there is no kind cluster named "ambit"`) || !strings.Contains(s, "next: ambit local up") || r.wrote() {
		t.Fatalf("absent: exit %d\n%s", code, s)
	}
	r, _ = localUpgradeRig(t)
	r.local.OpenOps = func(_, _ string) (local.Ops, error) { return noLabelOps{}, nil } // no ownership label on the node
	if code, s := r.run("upgrade", "--local", "--yes"); code != 1 || !strings.Contains(s, "was not created by ambit local up") || r.wrote() {
		t.Fatalf("not owned: exit %d\n%s", code, s)
	}
	r, _ = localUpgradeRig(t)
	r.local.Docker = func() local.DockerInfo { return local.DockerInfo{Err: "Cannot connect to the Docker daemon"} }
	if code, s := r.run("upgrade", "--local", "--yes"); code != 1 || !strings.Contains(s, "Docker is not running") || r.wrote() {
		t.Fatalf("Docker stopped: exit %d\n%s", code, s)
	}
	r, _ = localUpgradeRig(t)
	if code, s := r.run("upgrade", "--local", "--context", "prod-eu", "--yes"); code != 2 || !strings.Contains(s, "--local and --context") {
		t.Fatalf("--context: exit %d\n%s", code, s)
	}
}

// ambit local up and down take the lock of the cluster; --local takes it too, so a second run does not mark the pending
// revision of the first one as failed.
func TestUpgradeLocalWaitsForTheLockOfLocalUp(t *testing.T) {
	r, _ := localUpgradeRig(t)
	unlock, err := r.local.Store.Lock("ambit")
	if err != nil {
		t.Fatal(err)
	}
	r.helm.list = installed("0.4.0", "pending-upgrade", time.Now())
	code, s := r.run("upgrade", "--local", "--yes")
	if code != 1 || !strings.Contains(s, "is running") || r.wrote() {
		t.Fatalf("exit %d\n%s", code, s)
	}
	unlock()
	if code, s := r.run("upgrade", "--local", "--yes"); code != 0 {
		t.Fatalf("after the lock is free: exit %d\n%s", code, s)
	}
}

// #107 item 3: a release left pending is recovered on its own only on a cluster that ambit local up made (proof of
// ownership). On any other cluster it is refused, or with --recover-pending marked failed after the age guard and a question.
func TestUpgradePendingRecoveryIsLimitedToLocalClusters(t *testing.T) {
	r, _ := localUpgradeRig(t)
	r.helm.list = installed("0.4.0", "pending-upgrade", time.Now().Add(-time.Minute)) // one minute old: no age guard on a local cluster
	if code, s := r.run("upgrade", "--local", "--yes"); code != 0 || !r.helm.applyOpts[0].RecoverPending || !strings.Contains(s, "it is marked failed and upgraded") {
		t.Fatalf("local: exit %d, options %+v\n%s", code, r.helm.applyOpts, s)
	}
	r = newInstallRig(t)
	r.helm.list = installed("0.4.0", "pending-upgrade", time.Now().Add(-time.Minute))
	if code, s := r.run("upgrade", "--yes"); code != 1 || !strings.Contains(s, "pending-upgrade") || r.wrote() {
		t.Fatalf("other cluster: exit %d\n%s", code, s)
	}
	if code, s := r.run("upgrade", "--recover-pending", "--yes"); code != 1 || !strings.Contains(s, "wait until") || r.wrote() { // younger than 15 minutes
		t.Fatalf("other cluster, --recover-pending, too young: exit %d\n%s", code, s)
	}
}

// Ambit is not in the current context but a cluster of ambit local up exists: the error names --local.
func TestUpgradeNotInstalledPointsToLocal(t *testing.T) {
	r, _ := localUpgradeRig(t)
	r.helm.list = nil
	code, s := r.run("upgrade", "--yes")
	if code != 1 || !strings.Contains(s, "a cluster of ambit local up exists: ambit upgrade --local") {
		t.Fatalf("exit %d\n%s", code, s)
	}
}

// labelOps without the label: the node is not one of ambit local up.
type noLabelOps struct{ local.Ops }

func (noLabelOps) NodeLabels(context.Context) (map[string]map[string]string, error) {
	return map[string]map[string]string{"ambit-control-plane": {}}, nil
}

// 0.9.0 (#934): the chart refuses an empty agentgateway.rbac.gatewayNamespaces. The upgrade says so before the question when the
// values that it installs set the list to empty or null; an unset key is the new chart's own list.
func TestUpgradeWarnsThatTheChartRefusesAnEmptyGatewayNamespaces(t *testing.T) {
	const refused = "The chart refuses your values: agentgateway.rbac.gatewayNamespaces is empty"
	agw := func(rbac, sa map[string]any) map[string]any {
		a := map[string]any{}
		if rbac != nil {
			a["rbac"] = rbac
		}
		if sa != nil {
			a["serviceAccount"] = sa
		}
		return map[string]any{"agentgateway": a}
	}
	for _, tc := range []struct {
		name string
		user map[string]any
		file string
		warn bool
	}{
		{name: "an empty list", user: agw(map[string]any{"gatewayNamespaces": []any{}}, nil), warn: true},
		{name: "null", user: agw(map[string]any{"gatewayNamespaces": nil}, nil), warn: true},
		{name: "the string false is a truth value for the subchart", user: agw(map[string]any{"gatewayNamespaces": []any{}, "create": "false"}, nil), warn: true},
		{name: "a list", user: agw(map[string]any{"gatewayNamespaces": []any{"ambit-system", "gw2"}}, nil)},
		{name: "not set: the new chart's list applies", user: map[string]any{"limits": map[string]any{"enabled": true}}},
		{name: "RBAC off", user: agw(map[string]any{"gatewayNamespaces": []any{}, "create": false}, nil)},
		{name: "RBAC create null: with --reuse-values the subchart default can apply again", user: agw(map[string]any{"gatewayNamespaces": []any{}, "create": nil}, nil), warn: true},
		{name: "service account create null: the same", user: agw(map[string]any{"gatewayNamespaces": []any{}}, map[string]any{"create": nil}), warn: true},
		{name: "allowAll as the text false is not an opt-in", user: agw(map[string]any{"gatewayNamespaces": []any{}, "allowAllGatewayNamespaces": "false"}, nil), warn: true},
		{name: "no service account", user: agw(map[string]any{"gatewayNamespaces": []any{}}, map[string]any{"create": false})},
		{name: "every namespace on purpose", user: agw(map[string]any{"gatewayNamespaces": []any{}, "allowAllGatewayNamespaces": true}, nil)},
		{name: "the file sets the empty list", user: map[string]any{}, file: "agentgateway:\n  rbac:\n    gatewayNamespaces: []\n", warn: true},
		{name: "the file replaces the stored empty list", user: agw(map[string]any{"gatewayNamespaces": []any{}}, nil), file: "agentgateway:\n  rbac:\n    gatewayNamespaces: [ambit-system]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newInstallRig(t)
			r.helm.list, r.helm.values = installed("0.4.0", "deployed", time.Now()), map[string]map[string]any{"ambit/user": tc.user}
			args := []string{"upgrade", "--yes"}
			if tc.file != "" {
				os.WriteFile(r.path("f.yaml"), []byte(tc.file), 0o600)
				args = append(args, "-f", r.path("f.yaml"), "--reuse-values")
			}
			code, s := r.run(args...)
			if code != 0 {
				t.Fatalf("exit %d\n%s", code, s)
			}
			if got := strings.Contains(s, refused); got != tc.warn {
				t.Fatalf("warning = %v, want %v\n%s", got, tc.warn, s)
			}
			if tc.warn {
				for _, want := range []string{"gatewayNamespaces: [ambit-system]", "allowAllGatewayNamespaces: true", "docs/upgrading.md"} {
					if !strings.Contains(s, want) {
						t.Errorf("missing %q in\n%s", want, s)
					}
				}
				if i, j := strings.Index(s, refused), strings.Index(s, "Upgrade Ambit"); i > j {
					t.Errorf("the warning comes after the question:\n%s", s)
				}
			}
		})
	}
}

// 0.10.0: the bundled Valkey gets a volume. The upgrade says so before the question, unless it has one already or needs none.
func TestUpgradeWarnsAboutTheValkeyVolume(t *testing.T) {
	const gets = "keeps the budget counters on a volume since 0.10.0"
	limits := func(valkey map[string]any) map[string]any {
		return map[string]any{"evidence": map[string]any{"enabled": false}, "limits": map[string]any{"enabled": true, "valkey": valkey}}
	}
	for _, tc := range []struct {
		name, from string
		values     map[string]any
		warn       bool
	}{
		{"from 0.9.0 with limits", "0.9.0", limits(nil), true},
		{"from 0.10.0", "0.10.0", limits(nil), false},
		{"limits off", "0.9.0", map[string]any{"evidence": map[string]any{"enabled": false}}, false},
		{"external Valkey", "0.9.0", limits(map[string]any{"external": map[string]any{"address": "vk:6379"}}), false},
		{"volume off", "0.9.0", limits(map[string]any{"persistence": map[string]any{"enabled": false}}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newInstallRig(t)
			version = "0.10.0" // the CLI, and so the chart it installs; the rig puts the old value back
			setConsoleImage(t, r, "ghcr.io/craftsman-apps/ambit-console:0.10.0")
			r.helm.list, r.helm.values = installed(tc.from, "deployed", time.Now()), map[string]map[string]any{"ambit/user": tc.values}
			r.ctrl = fakeCtrl(nil)
			code, s := r.run("upgrade", "--yes")
			if got := strings.Contains(s, gets); code != 0 || got != tc.warn || strings.Contains(s, "no default StorageClass") != tc.warn || strings.Contains(s, "removes the volume") {
				t.Errorf("exit %d, warning = %v, want %v\n%s", code, got, tc.warn, s)
			}
		})
	}
}

// An upgrade that turns the volume off says that its data goes.
func TestUpgradeWarnsThatTheValkeyVolumeIsRemoved(t *testing.T) {
	limits := func(valkey map[string]any) map[string]any {
		return map[string]any{"evidence": map[string]any{"enabled": false}, "limits": map[string]any{"enabled": true, "valkey": valkey}}
	}
	for name, tc := range map[string]struct {
		file string
		warn bool
	}{
		"volume off":      {"evidence: {enabled: false}\nlimits: {enabled: true, valkey: {persistence: {enabled: false}}}\n", true},
		"limits off":      {"evidence: {enabled: false}\nlimits: {enabled: false}\n", true},
		"external Valkey": {"evidence: {enabled: false}\nlimits: {enabled: true, valkey: {external: {address: \"vk:6379\"}}}\n", true},
		"volume kept":     {"evidence: {enabled: false}\nlimits: {enabled: true}\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newInstallRig(t)
			version = "0.10.0"
			setConsoleImage(t, r, "ghcr.io/craftsman-apps/ambit-console:0.10.0")
			r.helm.list, r.helm.values = installed("0.10.0", "deployed", time.Now()), map[string]map[string]any{"ambit/user": limits(nil), "ambit/all": limits(nil)}
			os.WriteFile(r.path("f.yaml"), []byte(tc.file), 0o600)
			code, s := r.run("upgrade", "--yes", "-f", r.path("f.yaml"))
			if got := strings.Contains(s, "removes the volume of the bundled Valkey"); code != 0 || got != tc.warn {
				t.Errorf("exit %d, warning = %v, want %v\n%s", code, got, tc.warn, s)
			}
		})
	}
}

// From 0.10.0 on: the sections of a release stand together under one short list, and an upgrade from the release before
// names the list first and then every one of them.
func TestUpgradeLinksNameTheShortListAndEverySection(t *testing.T) {
	for _, v := range []struct{ from, to, anchor, also string }{
		{"0.9.0", "0.10.0", "#to-0100-what-to-do-in-order-0100", "To the release that keeps only a hash of the first admin password (0.10.0)"},
		{"0.10.0", "0.11.0", "#to-0110-what-to-do-in-order-0110", "To the release where approve and deny need the request UID (0.11.0)"},
	} {
		t.Run(v.to, func(t *testing.T) { shortListAndEverySection(t, v.from, v.to, v.anchor, v.also) })
	}
}

func shortListAndEverySection(t *testing.T, from, to, wantAnchor, also string) {
	b, err := os.ReadFile("../../docs/upgrading.md")
	if err != nil {
		t.Fatal(err)
	}
	var headings []string
	start, ended := -1, false
	for i, l := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(l, "## ") {
			continue
		}
		if !strings.HasSuffix(l, "("+to+")") {
			ended = start >= 0
			continue
		}
		if ended {
			t.Errorf("line %d: %q stands apart from the other %s sections", i+1, l, to)
		}
		if start < 0 {
			start = i
		}
		headings = append(headings, strings.TrimPrefix(l, "## "))
	}
	first := "To " + to + ": what to do, in order (" + to + ")"
	if len(headings) == 0 || headings[0] != first {
		t.Fatalf("the first %s section is not the short list: %q", to, headings)
	}
	got := upgradeLinks(from, to)
	if len(got) != len(headings)+1 { // the line that introduces them, and each section of 0.10.0
		t.Fatalf("%d links, want %d (one for each (%s) heading of docs/upgrading.md): %q", len(got), len(headings)+1, to, got)
	}
	if want := first + ": https://ambitproject.dev/docs/upgrading" + wantAnchor; !strings.HasSuffix(got[1], want) {
		t.Errorf("first link = %q, want it to end with %q", got[1], want)
	}
	all := strings.Join(got, "\n") + "\n"
	for _, h := range append(headings, also) {
		if !strings.Contains(all, h+": https://ambitproject.dev/docs/upgrading#"+anchor(h)+"\n") {
			t.Errorf("no link for the section %q", h)
		}
	}
}
