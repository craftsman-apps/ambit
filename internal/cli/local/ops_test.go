package local

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/cli/helmx"
)

type recordingHelm struct{ opts []helmx.ApplyOptions }

func (h *recordingHelm) Apply(_ context.Context, _, _, _ string, _ map[string]any, o helmx.ApplyOptions) (helmx.Release, error) {
	h.opts = append(h.opts, o)
	return helmx.Release{}, errors.New("stop here")
}
func (h *recordingHelm) Get(string) (*helmx.Release, error)          { return nil, nil }
func (h *recordingHelm) Deployed(string) (*helmx.Release, error)     { return nil, nil }
func (h *recordingHelm) Values(string, bool) (map[string]any, error) { return nil, nil }
func (h *recordingHelm) List(bool) ([]helmx.Release, error)          { return nil, nil }
func (h *recordingHelm) Uninstall(string) (helmx.Release, error)     { return helmx.Release{}, nil }
func (h *recordingHelm) Render(context.Context, string, string, string, map[string]any, string) (string, error) {
	return "", nil
}

// #107: local up still recovers a pending release without asking: it installs only into a cluster it owns.
func TestLocalUpRecoversPendingReleases(t *testing.T) {
	h := &recordingHelm{}
	o := &clusterOps{h: h}
	if err := o.InstallCharts(context.Background(), Charts{Dir: "charts"}, nil, time.Second, func(string) {}); err == nil {
		t.Fatal("want the recorded error")
	}
	if len(h.opts) != 1 || !h.opts[0].RecoverPending {
		t.Fatalf("Apply options = %+v, want RecoverPending", h.opts)
	}
}

// pendingHelm holds a deployed revision 1 (chart 0.6.0) and a newer pending revision 2 (chart 0.7.0), or nothing deployed.
type pendingHelm struct {
	recordingHelm
	deployed *helmx.Release
}

func (h *pendingHelm) Get(string) (*helmx.Release, error) {
	return &helmx.Release{Revision: 2, Status: "pending-upgrade", ChartVersion: "0.7.0"}, nil
}
func (h *pendingHelm) Deployed(string) (*helmx.Release, error) { return h.deployed, nil }

// #710: the version check reads the deployed revision, not a newer pending one.
func TestInstalledVersionIsTheDeployedRevision(t *testing.T) {
	o := &clusterOps{h: &pendingHelm{deployed: &helmx.Release{Revision: 1, Status: "deployed", ChartVersion: "0.6.0"}}}
	if v, err := o.InstalledVersion(context.Background()); err != nil || v != "0.6.0" {
		t.Fatalf("InstalledVersion = %q, %v; want 0.6.0", v, err)
	}
	o = &clusterOps{h: &pendingHelm{}} // nothing deployed: the last revision is the only one there is
	if v, err := o.InstalledVersion(context.Background()); err != nil || v != "0.7.0" {
		t.Fatalf("InstalledVersion without a deployed revision = %q, %v; want 0.7.0", v, err)
	}
}

func TestChartsDepsBuilt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ambit[dev]") // brackets are not a pattern
	c := Charts{Dir: dir}
	deps := filepath.Join(dir, "ambit", "charts")
	os.MkdirAll(deps, 0o755)
	os.WriteFile(filepath.Join(dir, "ambit", "Chart.yaml"), []byte("name: ambit\ndependencies:\n  - name: agentgateway\n  - name: toolhive-operator\n"), 0o644)
	if c.DepsBuilt() {
		t.Fatal("an empty dependency folder is not built")
	}
	os.WriteFile(filepath.Join(deps, "toolhive-operator-0.51.4.tgz"), []byte("x"), 0o644)
	if c.DepsBuilt() {
		t.Fatal("one of two dependencies is not built")
	}
	os.WriteFile(filepath.Join(deps, "agentgateway-v1.7.0.tgz"), []byte("x"), 0o644)
	if !c.DepsBuilt() {
		t.Fatal("both packed dependencies were not found")
	}
	os.Remove(filepath.Join(deps, "agentgateway-v1.7.0.tgz"))
	os.Mkdir(filepath.Join(deps, "agentgateway"), 0o755) // an unpacked chart is as good
	if !c.DepsBuilt() {
		t.Fatal("an unpacked dependency was not found")
	}
}
