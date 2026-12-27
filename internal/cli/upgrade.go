package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/craftsman-apps/ambit/internal/cli/assets"
	"github.com/craftsman-apps/ambit/internal/cli/checks"
	"github.com/craftsman-apps/ambit/internal/cli/helmx"
	"github.com/craftsman-apps/ambit/internal/cli/kube"
	"github.com/craftsman-apps/ambit/internal/cli/local"
	"github.com/craftsman-apps/ambit/internal/cli/out"
)

// pendingMinAge is how old a pending revision must be before --recover-pending marks it failed: longer than the
// default --timeout of 10 minutes, so a normal run by someone else has finished or failed by then (spec D2 6.3).
const pendingMinAge = 15 * time.Minute

// recoverNote is the description --recover-pending writes on the revision it marks failed.
const recoverNote = "marked failed by ambit upgrade --recover-pending"

// upgradeNotes are the sections of docs/upgrading.md and the release that introduced each. `ambit upgrade` names
// the ones between the installed version and its own. TestUpgradeNotesMatchTheDocs keeps them in step.
var upgradeNotes = []struct{ version, heading string }{
	{"0.1.0", "To the release with personal API keys"},
	{"0.2.0", "To the release with audit-only mode"},
	{"0.2.3", "To the release with access rules that name people"},
	{"0.4.0", "To the release with agentgateway v1.7.0"},
	{"0.5.0", "To the release with service accounts (0.5.0)"},
	{"0.6.0", "To the release with agents (0.6.0)"},
	{"0.6.0", "To the release with the public front door (0.6.0)"},
	{"0.6.0", "To the release with OAuth sign-in and the injection guard (0.6.0)"},
	{"0.7.0", "To the release with the exact tool fingerprint (0.7.0)"},
	{"0.7.0", "To the release with refusal reasons (0.7.0)"},
	{"0.7.0", "To the release with the Usage summary (0.7.0)"},
	{"0.7.0", "To the release with the console test buttons (0.7.0)"},
	{"0.7.0", "To the release with the console's port policy (0.7.0)"},
	{"0.7.0", "To the release with the version check of edit forms (0.7.0)"},
	{"0.7.0", "To the release with the approval screen (0.7.0)"},
	{"0.7.0", "To the release with the model and MCP server pages (0.7.0)"},
	{"0.7.0", "To the release with sign-in, network and API changes (0.7.0)"},
	{"0.7.1", "To the release with the stricter local up, the Valkey memory limit and OAuth sign-in steps (0.7.1)"},
	{"0.8.0", "To the release with a tighter namespace policy (0.8.0)"},
	{"0.8.0", "To the release with session fields in the audit record (0.8.0)"},
	{"0.8.0", "To the release where `evidence.retention` reaches every table (0.8.0)"},
	{"0.8.0", "To the release with the Sessions API (0.8.0)"},
	{"0.8.0", "To the release with content capture and its evidence (0.8.0)"},
	{"0.8.2", "To the release with newer versions of the OpenTelemetry Collector and Valkey (0.8.2)"},
	{"0.8.2", "To the release with agentgateway v1.8.1 and Gateway API v1.7.0 (0.8.2)"},
	{"0.8.2", "To the release with ToolHive 0.79.1 (0.8.2)"},
	{"0.8.2", "To the release where ToolHive workloads may not use Ambit's own Secrets (0.8.2)"},
	{"0.8.2", "To the release with the admin proxy of OAuth sign-in (0.8.2)"},
	{"0.8.2", "To the release where the gateway presents a client certificate to the capture receiver (0.8.2)"},
	{"0.8.2", "To the release where a capture window counts 32 bytes for each row (0.8.2)"},
	{"0.8.2", "To the release with a stricter access-log base (0.8.2)"},
	{"0.8.2", "To the release with checks for the OTLP export (0.8.2)"},
	{"0.8.2", "To the release that routes only the sign-in paths Ambit uses (0.8.2)"},
	{"0.8.2", "To the release with a wider token Secret rule and a Pod Security value (0.8.2)"},
	{"0.8.2", "To the release with a network policy for the agentgateway controller (0.8.2)"},
	{"0.8.2", "To the release with network policies in every mode (0.8.2)"},
	{"0.9.0", "To 0.9.0: what to do, in order (0.9.0)"},
	{"0.9.0", "To the release with the Gateway API CRDs v1.7.1 (0.9.0)"},
	{"0.9.0", "To the release with an allow list per creator of workloads (0.9.0)"},
	{"0.9.0", "To the release that binds each email address to one account (0.9.0)"},
	{"0.9.0", "To the release where offboarding, erasure and audit records name the person (0.9.0)"},
	{"0.9.0", "To the release where MCP tasks are not supported yet (0.9.0)"},
	{"0.9.0", "To the release with one answer for MCP names that cannot be used (0.9.0)"},
	{"0.9.0", "To the release where Sessions keeps the token subject and issuer (0.9.0)"},
	{"0.9.0", "To the release with newer Dex, rate limit, ClickHouse and Valkey images (0.9.0)"},
	{"0.9.0", "To the release with a password for the bundled Valkey (0.9.0)"},
	{"0.9.0", "To the release with the audit trail on by default (0.9.0)"},
	{"0.9.0", "To the release where a window stores only while the controller lists it as capturing (0.9.0)"},
	{"0.9.0", "To the release where a wrong export CA does not stop the collector (0.9.0)"},
	{"0.9.0", "To the release where Dex's management API accepts only the console (0.9.0)"},
	{"0.9.0", "To the release where the collector accepts audit records only from Ambit's own senders (0.9.0)"},
	{"0.9.0", "To the release with ToolHive 0.80.0 (0.9.0)"},
	{"0.9.0", "To the release where `ambit check` lists workloads made from ToolHive objects that use Ambit's own Secrets (0.9.0)"},
	{"0.9.0", "To the release where the chart refuses an empty gatewayNamespaces (0.9.0)"},
	{"0.9.0", "To the release where the controller writes the collector target of the access log (0.9.0)"},
	{"0.10.0", "To 0.10.0: what to do, in order (0.10.0)"},
	{"0.10.0", "To the release with cache prices in spending limits (0.10.0)"},
	{"0.10.0", "To the release with deduplicated audit records (0.10.0)"},
	{"0.10.0", "To the release where the bundled Valkey keeps its counters on a volume (0.10.0)"},
	{"0.10.0", "To the release with a temporary folder for MCP servers (0.10.0)"},
	{"0.10.0", "To the release with ToolHive 0.81.0, Valkey 9.2.2-alpine and the updated Go and web libraries (0.10.0)"},
	{"0.10.0", "To the release with two audit collectors (0.10.0)"},
	{"0.10.0", "To the release that keeps only a hash of the first admin password (0.10.0)"},
	{"0.10.0", "To the release where the gateway speaks one MCP version (0.10.0)"},
	{"0.10.0", "To the release where a refused tool has a clear text (0.10.0)"},
	{"0.10.0", "To the release with a page for each person (0.10.0)"},
	{"0.10.0", "To the release where normal users see a catalogue without private fields (0.10.0)"},
	{"0.10.0", "To the release where an erasure also removes kept groups and searched addresses (0.10.0)"},
	{"0.10.0", "To the release where usage and crash reports to makers are off (0.10.0)"},
	{"0.10.0", "To the release that asks servers in MCP 2025-11-25 (0.10.0)"},
	{"0.10.0", "To the release where the guard uses the newest tool list (0.10.0)"},
	{"0.11.0", "To 0.11.0: what to do, in order (0.11.0)"},
	{"0.11.0", "To the release where approve and deny need the request UID (0.11.0)"},
	{"0.11.0", "To the release where the Gateway passes to Dex only what the sign-in uses (0.11.0)"},
	{"0.11.0", "To the release with ClickHouse 26.3.84.3 (0.11.0)"},
	{"0.11.0", "To the release with ToolHive 0.82.0 and the ToolHive registry API v1.10.0 (0.11.0)"},
}

type upgradeFlags struct {
	installFlags
	reuseValues, recoverPending bool
	skipCLI, local              bool
	name                        string
}

func (a *app) upgradeCmd() *cobra.Command {
	var f upgradeFlags
	cmd := &cobra.Command{
		Use:     "upgrade [-f values.yaml] [--reuse-values] [--local]",
		Aliases: []string{"update"},
		Short:   "Update Ambit in one step: this CLI, then the cluster (the dependency CRDs and the Helm releases ambit-crds and ambit), keeping your settings",
		Long: `Looks for a newer release. When there is one, it updates this CLI with the package manager that installed it
(Homebrew, npm, Scoop or winget), or prints the exact command when it cannot (a downloaded file, an npx copy), asks
first, and lets the new CLI do the rest. The cluster step upgrades the Helm releases ambit-crds and ambit (found by
chart name) to the CLI's version and keeps the values stored in the release: your settings. ambit update is the same
command. It shows the target and asks first. A team can mix ambit upgrade and helm upgrade freely.
-f replaces all values with the files; -f with --reuse-values puts the files on top of the stored values, so one value
changes and the rest stays. --local is the cluster that ambit local up made.
When your values do not set evidence.enabled and the release runs without the audit trail, it says before the question that the
upgrade turns the audit trail on (the default since 0.9.0), what it needs, and how to keep it off.
Exit code 3: Ambit is upgraded and healthy, but the production checklist has failures.`,
		Args: cobra.NoArgs,
		RunE: run(func(cmd *cobra.Command, _ []string) error { return a.upgrade(cmd.Context(), f) }),
	}
	fl := cmd.Flags()
	fl.StringArrayVarP(&f.values, "values", "f", nil, "values file; may repeat: later files win, as in Helm. Alone, the files replace all values; with --reuse-values (or alone on top of nothing else) see above")
	fl.BoolVar(&f.reuseValues, "reuse-values", false, "keep the values stored in the release, on top of the new chart's defaults (Helm's --reset-then-reuse-values); the default without -f")
	fl.StringArrayVar(&f.secretFiles, "secret-file", nil, "create or update a Secret that the values name, from a file: <secret>/<key>=<path>; may repeat")
	fl.BoolVar(&f.dryRun, "dry-run", false, "show what would change (the CLI, the cluster) and let the API server validate it; change nothing")
	fl.DurationVar(&f.timeout, "timeout", 10*time.Minute, "how long to wait for the workloads")
	fl.BoolVar(&f.recoverPending, "recover-pending", false, "mark a release left in pending-install or pending-upgrade (15 minutes or older) as failed, then upgrade; asks first")
	fl.BoolVar(&f.skipCLI, "skip-cli", false, "do not look for a newer CLI: upgrade the cluster to the version of this CLI")
	fl.BoolVar(&f.local, "local", false, "upgrade the kind cluster that ambit local up made (the context kind-<name>), whatever the current context is")
	fl.StringVar(&f.name, "name", "ambit", "with --local: name of the kind cluster")
	fl.StringVar(&f.chartRepo, "chart-repo", ChartRepo, "OCI repository of the charts, for a mirror")
	fl.StringVar(&f.registryConfig, "registry-config", "", "Helm registry config for a private registry (default: Helm's)")
	addChartDirFlag(cmd, &f.chartDir)
	return cmd
}

// updateCLI is the first step of ambit upgrade: when a newer release exists, update this CLI, and let the new CLI do
// the cluster step. It returns true when the command is finished (the new CLI ran, the CLI cannot update itself, or
// it was a dry run), false when the cluster step goes on with this CLI.
func (a *app) updateCLI(ctx context.Context, f upgradeFlags) (bool, error) {
	if f.skipCLI || version == "dev" || f.chartDir != "" {
		return false, nil
	}
	p := a.printer()
	u := a.updateEnv()
	lctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	latest, err := u.Latest(lctx)
	cancel()
	if err != nil {
		p.Line("Could not look for a newer release (%s). The cluster is upgraded to the version of this CLI, %s.", firstLine(err.Error()), version)
		return false, nil
	}
	if !semverLess(version, latest) {
		return false, nil // this CLI is the latest (or a newer build)
	}
	exe, err := u.Executable()
	if err != nil {
		exe = ""
	}
	m := detectInstall(exe, u.GOOS, latest)
	p.Line("ambit %s is available (this CLI is %s).", latest, version)
	if len(m.Cmd) == 0 {
		return true, &out.Error{What: "this ambit cannot update itself", Why: "it was installed as: " + m.Name,
			Next: m.Hint + ", then run ambit upgrade again (ambit upgrade --skip-cli upgrades the cluster to the version of this CLI)"}
	}
	lines := []string{"Update the CLI (" + m.Name + "): " + m.CmdLine(),
		"Then the new CLI upgrades the cluster to " + latest + " and keeps your settings."}
	if f.dryRun {
		for _, l := range lines {
			p.Line("%s", l)
		}
		p.Line("(dry run: nothing was changed. Run ambit upgrade --dry-run again after the update to see the changes to the cluster.)")
		return true, nil
	}
	if err := kube.Confirm(p, a.stdin(), a.stdinTTY(), a.g.yes, lines, "Update the CLI?"); err != nil {
		return true, err
	}
	if err := u.Run(ctx, m.Cmd[0], m.Cmd[1:]...); err != nil {
		return true, &out.Error{What: "the CLI was not updated", Why: m.Cmd[0] + ": " + err.Error(), Next: "run " + m.CmdLine() + " yourself, then run ambit upgrade again"}
	}
	// The new binary does the cluster step. It is the PATH entry: the file that runs now may be gone.
	next, err := u.LookPath("ambit")
	if err != nil {
		return true, &out.Error{What: "the CLI was updated, but ambit is not found in PATH", Why: err.Error(), Next: "open a new terminal, then run ambit upgrade"}
	}
	if o, err := u.Output(ctx, next, "--version"); err != nil || reportedVersion(o) != latest {
		return true, &out.Error{What: "the CLI was not updated to " + latest, Why: fmt.Sprintf("%s reports %q", next, strings.TrimSpace(o)),
			Next: "the package manager may not have " + latest + " yet; wait a few minutes, then run ambit upgrade again"}
	}
	args := a.args
	if len(args) == 0 {
		args = []string{"upgrade"}
	}
	p.Line("The CLI is now %s. Upgrading the cluster with it:", latest)
	if err := u.Run(ctx, next, withSkipCLI(args)...); err != nil {
		var ec interface{ ExitCode() int }
		if errors.As(err, &ec) {
			return true, exitCode(ec.ExitCode()) // the new CLI printed its own error
		}
		return true, &out.Error{What: "the new CLI did not run", Why: err.Error(), Next: "run ambit upgrade again"}
	}
	return true, nil
}

func (a *app) upgrade(ctx context.Context, f upgradeFlags) error {
	p := a.printer()
	if done, err := a.updateCLI(ctx, f); done || err != nil {
		return err
	}
	charts, err := chartsFor("ambit upgrade -f values.yaml", f.chartDir, f.chartRepo)
	if err != nil {
		return err
	}
	// Without -f the stored values stay: the settings of the person (the owner's decision for 0.7.0, #462). With -f alone
	// the files replace all values, as before. With both, the files go on top of the stored values.
	reuse := f.reuseValues || len(f.values) == 0
	var vals map[string]any
	if len(f.values) > 0 {
		if vals, err = local.MergeValues(map[string]any{}, f.values); err != nil {
			return out.Usage("-f", err.Error(), "check the values files")
		}
	}
	owned := false // the cluster is one that ambit local up made: nobody else works on its releases
	if f.local {
		if a.g.context != "" {
			return out.Usage("--local and --context", "--local reads the context "+local.KubeContext(f.name), "pass --name to choose another local cluster")
		}
		a.g.context = local.KubeContext(f.name)
		unlock, err := a.proveLocal(ctx, f.name)
		if err != nil {
			return err
		}
		defer unlock() // ambit local up and down for this cluster wait, and the other way round
		owned = true
	}
	c, h, err := a.target(f.registryConfig)
	if err != nil {
		return err
	}
	ns := a.g.namespace

	// Release discovery (spec D2 6.1).
	app, crds, err := findReleases(h, ns)
	if err != nil {
		return err
	}
	if app == nil {
		if err := refuseOtherTool(ctx, c, ns, nil); err != nil {
			return err
		}
		next := "ambit install -f values.yaml (or pass -n <namespace>; helm list -A shows the releases)"
		if le, lerr := a.localEnv(localFlags{name: f.name}); !f.local && lerr == nil {
			if st, _ := le.Store.Read(f.name); st != nil {
				next += "; a cluster of ambit local up exists: ambit upgrade --local" + nameArg(f.name)
			}
		}
		return &out.Error{What: "Ambit is not installed in namespace " + ns, Why: "there is no Helm release of chart ambit there", Next: next}
	}
	names := relNames{crds: "ambit-crds", app: app.Name}
	if crds != nil {
		names.crds = crds.Name
	}
	for _, r := range []*helmx.Release{app, crds} {
		if r != nil && r.Name != r.Chart {
			p.Line("Found the release %s of chart %s", r.Name, r.Chart)
		}
	}
	var overlay map[string]any // what goes on top of the stored values
	var kept []string          // the settings that stay, for the question
	if reuse {
		stored, err := h.Values(app.Name, false)
		if err != nil {
			return &out.Error{What: "the values of the release " + app.Name + " cannot be read", Why: err.Error(), Next: "ask for get on Secrets in " + ns + ", or pass -f values.yaml"}
		}
		kept = valuePaths(stored)
		overlay = vals
		if vals, err = local.MergeValues(stored, f.values); err != nil {
			return out.Usage("-f", err.Error(), "check the values files")
		}
	}
	// -n <namespace>: the two namespace lists follow it, when neither the stored values nor the files set them. With the
	// stored values reused, the filled values go on top of them as well.
	if vals == nil {
		vals = map[string]any{}
	}
	filled := fillNamespaceLists(ns, vals)
	for _, path := range filled {
		if reuse {
			if overlay == nil {
				overlay = map[string]any{}
			}
			set(overlay, path, []any{ns})
		}
	}
	noteFilled(p, ns, filled)
	secrets, err := readSecretFiles(f.secretFiles, vals, p.Redactor())
	if err != nil {
		return err
	}

	// A downgrade is refused: an old CLI would install a chart whose checks it does not know (decision CLI-4). The
	// version that runs is the deployed revision, not a newer one that a stopped upgrade left pending.
	have := app.ChartVersion
	if strings.HasPrefix(app.Status, "pending-") {
		if d, err := h.Deployed(app.Name); err == nil && d != nil {
			have = d.ChartVersion
		}
	}
	if charts.Dir == "" && semverLess(charts.Version, have) {
		return &out.Error{What: "the installed Ambit is newer than this CLI",
			Why:  fmt.Sprintf("ambit %s is installed; this CLI installs %s", have, charts.Version),
			Next: fmt.Sprintf("use an ambit CLI of version %s, or helm rollback %s <revision> -n %s", have, app.Name, ns)}
	}

	// A pending release is refused, or with --recover-pending checked for its age (spec D2 6.3).
	var pending []*helmx.Release
	for _, r := range []*helmx.Release{crds, app} {
		if r == nil || !strings.HasPrefix(r.Status, "pending-") {
			continue
		}
		if owned {
			pending = append(pending, r) // ambit local up does the same: the cluster is the CLI's own
			continue
		}
		if !f.recoverPending {
			return pendingRefusal(&helmx.PendingError{Name: r.Name, Status: r.Status, Revision: r.Revision, Started: r.Updated, Description: r.Description}, ns)
		}
		if age := time.Since(r.Updated); age < pendingMinAge {
			return &out.Error{What: fmt.Sprintf("revision %d of %s started %s ago", r.Revision, r.Name, age.Round(time.Minute)),
				Why:  "a run by someone else may still be working on it; --recover-pending waits until the revision is 15 minutes old",
				Next: fmt.Sprintf("wait until %s UTC, or check with the person who started it", r.Updated.Add(pendingMinAge).UTC().Format("15:04"))}
		}
		pending = append(pending, r)
	}

	// 1. Target and question.
	target := fmt.Sprintf("Upgrade Ambit %s → %s in context %s (%s), namespace %s", app.ChartVersion, chartVersion(charts), c.Context, checks.RedactURL(c.Server), ns)
	if reuse {
		target += "\n" + keptLine(kept)
	}
	if app.ChartVersion == charts.Version {
		p.Line("Ambit %s is installed: the upgrade applies the same version again (a repair)", app.ChartVersion)
	}
	for _, l := range upgradeLinks(app.ChartVersion, charts.Version) {
		p.Line("%s", l)
	}
	if l := restartNote(app.ChartVersion, charts.Version, ns); l != "" {
		p.Line("%s", l)
	}
	a.warnServerNames(ctx, p, c, h)
	a.warnToolHiveWorkloads(ctx, p, c, h)
	a.warnAuditOn(ctx, p, c, h, app, vals)
	a.warnValkeyVolume(ctx, p, c, h, app, vals)
	warnGatewayNamespaces(p, ns, vals)
	warnPinnedConsoleImage(p, vals, charts)
	if f.dryRun {
		p.Line("%s (dry run)", target)
	} else if err := kube.Confirm(p, a.stdin(), a.stdinTTY(), a.g.yes, []string{target}, "Upgrade?"); err != nil {
		return err
	}
	step := stepper(p)

	// 2. Preflight.
	var plan *crdPlan
	if err := step("Preflight", func() error {
		if err := a.preChecks(ctx, p, c, h, vals, secrets); err != nil {
			return err
		}
		if err := renderBoth(ctx, c, h, charts, vals); err != nil {
			return err
		}
		plan, err = planCRDs(ctx, c.Ctrl, assets.CRDBundle())
		return err
	}); err != nil {
		return err
	}
	if f.dryRun {
		return a.dryRun(ctx, p, c, h, charts, vals, plan, secrets, "upgrade")
	}
	for _, r := range pending {
		if owned {
			p.Line("The release %s is %s (revision %d, started %s ago): an earlier ambit local up or upgrade was stopped; it is marked failed and upgraded", r.Name, r.Status, r.Revision, time.Since(r.Updated).Round(time.Minute))
			continue
		}
		p.Line("The release %s is %s: revision %d, started %s (%s ago)", r.Name, r.Status, r.Revision, r.Updated.UTC().Format(time.RFC3339), time.Since(r.Updated).Round(time.Minute))
		if r.Description != "" {
			p.Line("  Helm's note on it: %s", r.Description)
		}
		if err := kube.Confirm(p, a.stdin(), a.stdinTTY(), a.g.yes, nil, fmt.Sprintf("Mark revision %d of %s as failed and upgrade?", r.Revision, r.Name)); err != nil {
			return err
		}
	}
	update, err := a.askCRDUpdates(p, plan)
	if err != nil {
		return err
	}
	if len(secrets) > 0 {
		if err := step("Secrets: "+strings.Join(describeSecretFiles(secrets), "; "), func() error {
			return writeSecretFiles(ctx, c.Kube, ns, secrets, vals)
		}); err != nil {
			return &out.Error{What: "the Secrets were not written", Why: err.Error(), Next: "check that you can create Secrets in " + ns + ", then run ambit upgrade again"}
		}
	}
	opts := helmx.ApplyOptions{ResetThenReuseValues: reuse, RecoverPending: len(pending) > 0, RecoverNote: recoverNote}
	if reuse {
		vals = overlay // the stored values are Helm's to reuse; only the files go on top
	}
	return a.applyAndCheck(ctx, p, c, h, charts, vals, plan, update, f.timeout, "upgraded", "ambit upgrade", names, opts, true)
}

// imageTagVersion is the tag of a console.image.tag value without a digest that follows it ("0.11.0@sha256:..." is 0.11.0).
func imageTagVersion(v string) string {
	if i := strings.Index(v, "@"); i >= 0 {
		return v[:i]
	}
	return v
}

// warnPinnedConsoleImage says, before the question, that console.image.tag in the values that the upgrade applies is not
// the version of the new chart: the Ambit pods would keep that image (#1293). A mirror with the right tag, a tag
// followed by a digest and an image named by digest (repository "...@sha256", tag the hex digits) give no warning.
func warnPinnedConsoleImage(p *out.Printer, vals map[string]any, charts local.Charts) {
	if charts.Version == "dev" || charts.Dir != "" {
		return
	}
	tag, _ := lookup(vals, "console.image.tag").(string)
	// The chart writes repository:tag, so with "@" in the repository the tag is the digest, not a version.
	repo, _ := lookup(vals, "console.image.repository").(string)
	if tag == "" || imageTagVersion(tag) == charts.Version || strings.Contains(repo, "@") {
		return
	}
	p.Line("%s console.image.tag is %s, but this upgrade installs %s: the Ambit pods keep the %s image.", p.Mark("warn"), tag, charts.Version, tag)
	p.Line("  Set console.image.tag to %s in your values file and pass it with -f (add --reuse-values to keep the other stored values), or with Helm: --reset-then-reuse-values --set console.image.tag=%s.", charts.Version, charts.Version)
}

// imageRepoTag splits an image into its repository and tag. digestOnly is true for an image named only by a digest
// (repo@sha256:...), which is accepted as it is.
func imageRepoTag(image string) (repo, tag string, digestOnly bool) {
	base := image
	hasDigest := false
	if i := strings.Index(base, "@"); i >= 0 {
		base, hasDigest = base[:i], true
	}
	slash := strings.LastIndex(base, "/")
	colon := strings.LastIndex(base, ":")
	if colon > slash {
		return base[:colon], base[colon+1:], false
	}
	return base, "", hasDigest
}

// imageVerification is the result of checking the Ambit Deployments against the version of the chart (#1293).
// Problem is a confirmed mismatch; Unchecked says why the images could not be checked. At most one is set.
type imageVerification struct {
	Problem   string
	Unchecked string
}

// consoleImageCheck compares the images of the Ambit Deployments with the version of the chart (#1293). It lists
// only containers whose repository is the console image repository; a digest-only image and the right tag pass. A
// failed read of the values or list of Deployments, or no container from the console repository, is Unchecked: never
// reported as a confirmed pass.
func consoleImageCheck(ctx context.Context, c *kube.Clients, ns string, all map[string]any, allErr error, target string) imageVerification {
	if target == "dev" || target == "" {
		return imageVerification{}
	}
	if allErr != nil {
		return imageVerification{Unchecked: fmt.Sprintf("The images of the Ambit Deployments were not checked: the stored values could not be read (%v)", allErr)}
	}
	repo := "ghcr.io/craftsman-apps/ambit-console"
	if r, ok := lookup(all, "console.image.repository").(string); ok && r != "" {
		repo, _, _ = strings.Cut(r, "@") // "repo@sha256" with the digest as the tag is repo
	}
	deps, err := c.Kube.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return imageVerification{Unchecked: fmt.Sprintf("The images of the Ambit Deployments were not checked: the Deployments could not be listed (%v)", err)}
	}
	var bad []string
	checked := 0
	check := func(deploy string, name, image string) {
		r, tag, digestOnly := imageRepoTag(image)
		if r != repo {
			return
		}
		checked++
		if (tag == "" && digestOnly) || tag == target {
			return
		}
		bad = append(bad, fmt.Sprintf("%s (%s) runs %s", deploy, name, image))
	}
	for _, d := range deps.Items {
		for _, ct := range d.Spec.Template.Spec.InitContainers {
			check(d.Name, ct.Name, ct.Image)
		}
		for _, ct := range d.Spec.Template.Spec.Containers {
			check(d.Name, ct.Name, ct.Image)
		}
	}
	if checked == 0 {
		return imageVerification{Unchecked: fmt.Sprintf("The images of the Ambit Deployments were not checked: no container in namespace %s runs the image from %s", ns, repo)}
	}
	if len(bad) == 0 {
		return imageVerification{}
	}
	sort.Strings(bad)
	return imageVerification{Problem: fmt.Sprintf("The Ambit Deployments do not run the image of %s: %s", target, strings.Join(bad, "; "))}
}

// warnServerNames shows, before the question, the Servers that check H10 names: a Server that runs from an image, speaks
// streamable-http or sse and has a name that ends in -proxy or -headless does not start under Ambit's policies (docs/upgrading.md).
// It says nothing when every name is fine (or there is no Server); a person who may not list Servers sees why the check was skipped.
func (a *app) warnServerNames(ctx context.Context, p *out.Printer, c *kube.Clients, h helmx.Client) {
	r, ok := checks.RunID(ctx, a.checksEnv(c, h, nil), "H10")
	if !ok || r.Status == checks.Pass || r.Status == checks.NA {
		return
	}
	mark := p.Mark("warn")
	if r.Status == checks.Unknown {
		mark = "?"
	}
	p.Line("%s %s %s", mark, r.ID, r.Message)
	switch {
	case r.Status == checks.Fail && r.Next != "":
		p.Line("  Read %s before you upgrade.", r.Next)
	case r.Next != "":
		p.Line("  next: %s", r.Next)
	}
}

// warnToolHiveWorkloads shows, before the question, the Deployments and StatefulSets made from ToolHive objects that use
// Ambit's own Secrets: the same list as check H11. It says nothing when there is none; a person who may not list
// Deployments and StatefulSets sees why the check was skipped.
func (a *app) warnToolHiveWorkloads(ctx context.Context, p *out.Printer, c *kube.Clients, h helmx.Client) {
	r, ok := checks.RunID(ctx, a.checksEnv(c, h, nil), "H11")
	if !ok || r.Status == checks.Pass || r.Status == checks.NA {
		return
	}
	mark := p.Mark("warn")
	switch r.Status {
	case checks.Unknown:
		mark = "?"
	case checks.Fail:
		mark = p.Mark("fail")
	}
	p.Line("%s %s %s", mark, r.ID, r.Message)
	for _, l := range r.Lines {
		lineMark := p.Mark("warn")
		switch l.Status {
		case checks.Unknown:
			lineMark = "?"
		case checks.Fail:
			lineMark = p.Mark("fail")
		}
		p.Line("  %s %s", lineMark, l.Message)
	}
	if r.Next != "" {
		p.Line("  next: %s", r.Next)
	}
}

// auditOnVersion is the first release whose chart turns the audit trail on when the values do not set evidence.enabled.
const auditOnVersion = "0.9.0"

// warnAuditOn says, before the question, that this upgrade turns the audit trail on: the values that the upgrade installs
// (the stored values with the files on top, or the files alone) do not set evidence.enabled, the chart's default is true since
// 0.9.0, and the release runs without the audit trail today. A null counts as set: Helm drops the default of a key that the values
// set to null, so the audit trail stays off. It also says when the cluster has no default StorageClass (a read-only check: R4).
func (a *app) warnAuditOn(ctx context.Context, p *out.Printer, c *kube.Clients, h helmx.Client, rel *helmx.Release, vals map[string]any) {
	if hasPath(vals, "evidence.enabled") {
		return // the person decided: true or false stays as it is
	}
	// Does the release run the audit trail today? The computed values hold the chart's default of that release; a key that is
	// missing there was set to null. When they cannot be read, the default of the release's version decides.
	on := !semverLess(rel.ChartVersion, auditOnVersion)
	if all, err := h.Values(rel.Name, true); err == nil {
		on, _ = lookup(all, "evidence.enabled").(bool)
	}
	if on {
		return
	}
	host, _ := lookup(vals, "evidence.clickhouse.external.host").(string)
	own := host == ""
	p.Line("%s The audit trail turns on with this upgrade: your values do not set evidence.enabled, and its default is true since %s.", p.Mark("warn"), auditOnVersion)
	if own {
		mem, vol := sizeOr(vals, "evidence.clickhouse.resources.limits.memory", "2048Mi"), sizeOr(vals, "evidence.clickhouse.storage", "10 GiB")
		p.Line("  It starts ClickHouse and the collector: about 2 GiB more memory (the ClickHouse limit is %s) and a %s volume of the default StorageClass.", mem, vol)
	} else {
		p.Line("  It sends the audit records to your ClickHouse (evidence.clickhouse.external.host); the collector starts (512Mi memory limit).")
	}
	p.Line("  To keep it off, set evidence.enabled to false: add `evidence: {enabled: false}` to your values file, or write only that line into a new file")
	p.Line("  and run ambit upgrade --reuse-values -f <that file> (helm upgrade: --reuse-values --set evidence.enabled=false).")
	if !own {
		return
	}
	if r, ok := checks.RunID(ctx, a.checksEnv(c, h, vals), "R4"); ok && (r.Status == checks.Fail || r.Status == checks.Unknown) {
		mark := p.Mark("warn")
		if r.Status == checks.Unknown {
			mark = "?"
		}
		p.Line("%s %s %s", mark, r.ID, r.Message)
		if r.Status == checks.Fail {
			p.Line("  The ClickHouse volume would stay pending: mark a StorageClass as default, or keep the audit trail off.")
		}
	}
}

// valkeyVolumeOn is the first release whose bundled Valkey keeps its counters on a volume.
const valkeyVolumeOn = "0.10.0"

// warnValkeyVolume says, before the question, that this upgrade gives the bundled Valkey a volume (and when the cluster has
// no default StorageClass for it, R4), or that it removes the volume it has.
func (a *app) warnValkeyVolume(ctx context.Context, p *out.Printer, c *kube.Clients, h helmx.Client, rel *helmx.Release, vals map[string]any) {
	now := !semverLess(rel.ChartVersion, valkeyVolumeOn)
	if now {
		// Does the release have the volume? Its computed values say; when they cannot be read, nothing is said.
		all, err := h.Values(rel.Name, true)
		now = err == nil && wantsValkeyVolume(all)
	}
	next := wantsValkeyVolume(vals)
	switch {
	case now && !next:
		p.Line("%s This upgrade removes the volume of the bundled Valkey (ambit-valkey-data) and the data on it: the budget counts start again.", p.Mark("warn"))
		return
	case !semverLess(rel.ChartVersion, valkeyVolumeOn) || !next:
		return
	}
	p.Line("%s The bundled Valkey keeps the budget counters on a volume since %s: %s of the default StorageClass. The counts of the current day start again once, at this upgrade.", p.Mark("warn"), valkeyVolumeOn, sizeOr(vals, "limits.valkey.persistence.size", "1Gi"))
	only := map[string]any{"evidence": map[string]any{"enabled": false}, "limits": vals["limits"]} // R4 for this volume alone
	if r, ok := checks.RunID(ctx, a.checksEnv(c, h, only), "R4"); ok && r.Status == checks.Fail {
		p.Line("%s %s %s", p.Mark("warn"), r.ID, r.Message)
		p.Line("  The volume would stay pending: mark a StorageClass as default, or set limits.valkey.persistence.enabled to false.")
	}
}

// wantsValkeyVolume says that the chart makes the volume of the bundled Valkey with these values.
func wantsValkeyVolume(vals map[string]any) bool {
	on, _ := lookup(vals, "limits.enabled").(bool)
	host, _ := lookup(vals, "limits.valkey.external.address").(string)
	return on && host == "" && lookup(vals, "limits.valkey.persistence.enabled") != false
}

// warnGatewayNamespaces says, before the question, that the chart of 0.9.0 refuses these values: agentgateway.rbac.gatewayNamespaces
// is an empty list or null (the agentgateway controller could then write in every namespace), with the agentgateway RBAC and its
// service account on, and agentgateway.rbac.allowAllGatewayNamespaces is not true. A key that the values do not set is not the
// case: the new chart's own list ([ambit-system]) applies first, and -n fills it for another namespace. A plain
// `helm upgrade --reuse-values` is different: it keeps the old computed values, which have no list (docs/upgrading.md).
// It is the same test as the chart's (ambit.agentgateway.writesEverywhere in _agentgateway.tpl): the subchart reads rbac.create and
// serviceAccount.create as truth values, so only false, 0 or an empty value turns them off (the text "false" does not); null counts as on.
func warnGatewayNamespaces(p *out.Printer, ns string, vals map[string]any) {
	const list = "agentgateway.rbac.gatewayNamespaces"
	if !hasPath(vals, list) {
		return
	}
	if l, _ := lookup(vals, list).([]any); len(l) > 0 {
		return
	}
	// The subchart's defaults are true; a value that is present is read as a truth value. A null is counted as on here: with
	// --reuse-values it removes a value that an earlier release stored, and then the subchart's default (true) applies; a warning
	// that turns out to be too much costs less than an upgrade that fails after the CRDs are applied.
	on := func(path string) bool {
		return !hasPath(vals, path) || lookup(vals, path) == nil || checks.Truthy(lookup(vals, path))
	}
	if !on("agentgateway.rbac.create") || !on("agentgateway.serviceAccount.create") {
		return
	}
	if b, _ := lookup(vals, "agentgateway.rbac.allowAllGatewayNamespaces").(bool); b {
		return
	}
	p.Line("%s The chart refuses your values: %s is empty, so the agentgateway controller could write in every namespace.", p.Mark("warn"), list)
	p.Line("  Set it to the namespaces of your gateways (it must include %s): `agentgateway: {rbac: {gatewayNamespaces: [%s]}}` in your values file,", ns, ns)
	p.Line("  or, only if every namespace is what you want, `agentgateway: {rbac: {allowAllGatewayNamespaces: true}}`. docs/upgrading.md has the steps.")
}

// hasPath reports whether the values hold the key at the dotted path, also with a null value.
func hasPath(m map[string]any, path string) bool {
	var cur any = m
	for _, k := range strings.Split(path, ".") {
		mm, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		if cur, ok = mm[k]; !ok {
			return false
		}
	}
	return true
}

// sizeOr is the text of the value at path when the values set one, else the chart's default as it is written in the docs.
func sizeOr(m map[string]any, path, def string) string {
	if s, ok := lookup(m, path).(string); ok && s != "" {
		return s
	}
	return def
}

// upgradeLinks names the sections of docs/upgrading.md for the releases after from, up to to.
func upgradeLinks(from, to string) []string {
	var lines []string
	for _, n := range upgradeNotes {
		if semverLess(from, n.version) && !semverLess(to, n.version) {
			title := n.heading
			if !strings.Contains(title, "("+n.version+")") {
				title += " (" + n.version + ")"
			}
			lines = append(lines, fmt.Sprintf("  %s: https://ambitproject.dev/docs/upgrading#%s", title, anchor(n.heading)))
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return append([]string{"Read these notes of docs/upgrading.md before you upgrade:"}, lines...)
}

// restartNote is the one manual step of 0.10.0: the upgrade does not restart the gateway pods, so an event stream that a
// client opened before it stays open until they do (docs/upgrading.md).
func restartNote(from, to, ns string) string {
	if !semverLess(from, "0.10.0") || semverLess(to, "0.10.0") {
		return ""
	}
	return "After the upgrade, restart the gateway pods once, so that no open event stream stays: kubectl -n " + ns +
		" rollout restart deploy -l 'gateway.networking.k8s.io/gateway-name in (ambit,ambit-public)'"
}

// anchor is the heading's link anchor as the docs site makes it: lower case, spaces to '-', other marks dropped.
func anchor(heading string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(heading) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		case r == ' ':
			b.WriteRune('-')
		}
	}
	return b.String()
}

// valuePaths lists the settings in values as dotted paths ("protection.enabled"), never their values: a value may be
// a name of a Secret or an address. Sorted; lists and empty maps count as one setting.
func valuePaths(v map[string]any) []string {
	var out []string
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, x := range m {
			if sub, ok := x.(map[string]any); ok && len(sub) > 0 {
				walk(prefix+k+".", sub)
				continue
			}
			out = append(out, prefix+k)
		}
	}
	walk("", v)
	slices.Sort(out)
	return out
}

// keptLine is the line of the question that says which settings stay (names only).
func keptLine(paths []string) string {
	if len(paths) == 0 {
		return "Your settings are kept (there are none besides the defaults)."
	}
	const most = 12
	shown := paths
	more := ""
	if len(paths) > most {
		shown, more = paths[:most], fmt.Sprintf(" and %d more", len(paths)-most)
	}
	return fmt.Sprintf("Your %d settings are kept: %s%s.", len(paths), strings.Join(shown, ", "), more)
}

// proveLocal checks that name is a kind cluster that ambit local up created, with Docker running: the same proof as
// ambit local up, ambit local down and ambit status --local. Without it, --local touches nothing.
func (a *app) proveLocal(ctx context.Context, name string) (func(), error) {
	le, err := a.localEnv(localFlags{name: name})
	if err != nil {
		return nil, err
	}
	// The lock of ambit local up: a pending release of this cluster is then not the work of a run that is still going.
	unlock, err := le.Store.Lock(name)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (func(), error) { unlock(); return nil, err }
	if _, err := le.ReadyDocker(); err != nil {
		return fail(err)
	}
	own, err := le.Owner(ctx, name)
	if err != nil {
		return fail(err)
	}
	switch own.Verdict {
	case local.Owned:
		return unlock, nil
	case local.Absent:
		return fail(&out.Error{What: fmt.Sprintf("there is no kind cluster named %q", name), Why: "--local upgrades a cluster that ambit local up created",
			Next: "ambit local up" + nameArg(name)})
	}
	return fail(own.Refusal(name))
}
