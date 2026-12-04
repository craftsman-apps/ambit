package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/craftsman-apps/ambit/internal/cli/checks"
	"github.com/craftsman-apps/ambit/internal/cli/helmx"
	"github.com/craftsman-apps/ambit/internal/cli/kube"
	"github.com/craftsman-apps/ambit/internal/cli/local"
	"github.com/craftsman-apps/ambit/internal/cli/out"
)

// addLocalTargetFlags adds --local and its --name, --port and --https-port to a command.
func addLocalTargetFlags(cmd *cobra.Command, f *checkFlags) {
	fl := cmd.Flags()
	fl.BoolVar(&f.local, "local", false, "read the kind cluster that ambit local up made, whatever the current context is")
	fl.StringVar(&f.name, "name", "ambit", "with --local: name of the kind cluster")
	fl.IntVar(&f.httpPort, "port", 8080, "with --local: host port for HTTP")
	fl.IntVar(&f.httpsPort, "https-port", 8443, "with --local: host port for HTTPS")
}

// statusCmd is `ambit status`: `ambit check --summary` (#471), one code path.
func (a *app) statusCmd() *cobra.Command {
	var f checkFlags
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Print what this Ambit is and how it is set: cluster, versions, components, settings, agents",
		Long: `The same as ambit check --summary. A fast, read-only, one-screen summary: it opens no port-forward, runs no
check and changes nothing. Exit code 1 when the cluster cannot be read; 0 otherwise, also when something is wrong
(the last line then points to ambit check). Without Ambit in the current context, it shows the cluster that
ambit local up made, when there is one.`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{jsonAllowed: "true"},
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			f.summary = true
			return a.check(cmd.Context(), f)
		}),
	}
	addLocalTargetFlags(cmd, &f)
	return cmd
}

// localStatusCmd is `ambit local status`: `ambit check --summary --local`, with the local command's --name.
func (a *app) localStatusCmd(f *localFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:         "status",
		Short:       "Print the status of the local Ambit: Docker, the kind cluster, the ports and the summary of ambit status",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{jsonAllowed: "true"},
		RunE: run(func(cmd *cobra.Command, _ []string) error {
			return a.check(cmd.Context(), checkFlags{summary: true, local: true, name: f.name, httpPort: f.httpPort, httpsPort: f.httpsPort})
		}),
	}
	cmd.Flags().IntVar(&f.httpPort, "port", 8080, "host port for HTTP")
	cmd.Flags().IntVar(&f.httpsPort, "https-port", 8443, "host port for HTTPS")
	return cmd
}

// summaryFlagsFit refuses the flags that make no sense for a summary.
func summaryFlagsFit(f checkFlags) error {
	for _, c := range []struct {
		on   bool
		name string
	}{{f.pre, "--pre"}, {f.production, "--production"}, {f.noProduction, "--no-production"}, {f.deep, "--deep"},
		{f.failOnUnknown, "--fail-on-unknown"}, {f.valuesFile != "", "-f"}} {
		if c.on {
			return out.Usage("--summary and "+c.name, "a summary runs no check", "ambit check "+c.name+" (without --summary)")
		}
	}
	return nil
}

// summary is `ambit check --summary`.
func (a *app) summary(ctx context.Context, f checkFlags) error {
	if err := summaryFlagsFit(f); err != nil {
		return err
	}
	p := a.printer()
	kctx := a.g.context
	if f.local {
		if a.g.context != "" {
			return out.Usage("--local and --context", "--local reads the context "+local.KubeContext(f.name), "pass --name to choose another local cluster")
		}
		kctx = local.KubeContext(f.name)
	}
	o, err := a.overview(ctx, kctx, f.local)
	if err != nil {
		return err
	}
	read := o.Cluster.Reachable // the cluster that the user pointed at answered
	// Nothing to show in the default context: a cluster of ambit local up is shown instead of only an error. A
	// context that the user named is never replaced.
	if !f.local && a.g.context == "" && (!o.Cluster.Reachable || !o.Versions.Installed) {
		if le, lerr := a.localEnv(localFlags{name: f.name}); lerr == nil {
			if st, serr := le.Store.Read(f.name); serr == nil && st != nil {
				was := "the current context " + displayContext(o.Cluster.Context)
				if o, err = a.overview(ctx, local.KubeContext(f.name), true); err != nil {
					return err
				}
				f.local = true
				o.Local = a.localInfo(ctx, f, o)
				o.Local.ShownInsteadOf = "no Ambit in " + was
			}
		}
	}
	if f.local && o.Local == nil {
		o.Local = a.localInfo(ctx, f, o)
	}
	if a.g.output == "json" {
		if err := p.JSON(o); err != nil {
			return err
		}
	} else {
		printOverview(p, o)
	}
	// The exit code is about the cluster the user pointed at: a local cluster that is shown instead (and is down)
	// does not turn a successful read of the current context into a failure.
	if !o.Cluster.Reachable && !read {
		return exitCode(out.ExitFailed)
	}
	return nil
}

func displayContext(c string) string {
	if c == "" {
		return "(none)"
	}
	return c
}

// localInfo reads the Docker, kind and port facts of the local cluster. For a cluster that does not answer it
// also replaces the error by what is wrong locally.
func (a *app) localInfo(ctx context.Context, f checkFlags, o checks.Overview) *checks.SummaryLocal {
	le, err := a.localEnv(localFlags{name: f.name})
	if err != nil {
		return &checks.SummaryLocal{Name: f.name, Cluster: "unknown", DockerError: err.Error()}
	}
	// docker and kind calls have no deadline of their own: a stalled Docker ends here, not never.
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	done := make(chan checks.SummaryLocal, 1)
	go func() { done <- local.ReadStatus(ctx, le, f.name, f.httpPort, f.httpsPort) }()
	var l checks.SummaryLocal
	select {
	case l = <-done:
	case <-ctx.Done():
		l = checks.SummaryLocal{Name: f.name, Cluster: "unknown", HTTPPort: f.httpPort, HTTPSPort: f.httpsPort,
			DockerError: "Docker did not answer within 20 seconds", Next: "run docker ps; when it answers, run ambit status --local again"}
	}
	if o.Settings != nil {
		l.ConsoleURL = o.Settings.ConsoleURL
	}
	return &l
}

// overview reads the summary of the context kctx (empty: the current one). A context that is not in the kubeconfig
// is a usage error when the user named it; for a local cluster it is a cluster that is not there (the local lines say why).
func (a *app) overview(ctx context.Context, kctx string, isLocal bool) (checks.Overview, error) {
	logw := a.printer().Verbose()
	c, err := kube.Connect(kube.Target{Kubeconfig: a.g.kubeconfig, Context: kctx, Log: logw})
	if err != nil {
		_, statErr := os.Stat(a.g.kubeconfig)
		if (!isLocal && (a.g.kubeconfig != "" || a.g.context != "")) || (isLocal && a.g.kubeconfig != "" && statErr != nil) {
			return checks.Overview{}, explicitTargetError(a.g.kubeconfig, a.g.context, err)
		}
		return checks.Overview{Cluster: checks.SummaryCluster{Context: kctx, Namespace: a.g.namespace, Error: err.Error()}}, nil
	}
	if a.testKube != nil {
		c.Kube, c.Ctrl = a.testKube.Kube, a.testKube.Ctrl
	}
	h, err := a.newHelm(helmx.Options{Kubeconfig: a.g.kubeconfig, Context: c.Context, Namespace: a.g.namespace, Log: logw})
	if err != nil {
		return checks.Overview{}, err
	}
	return checks.Summarize(ctx, a.checksEnv(c, h, nil), c.Server), nil
}

// printOverview prints the summary as text: one block per part.
func printOverview(p *out.Printer, o checks.Overview) {
	ok, bad := p.Mark("ok"), p.Mark("fail")
	c := o.Cluster
	where := "context " + displayContext(c.Context)
	if c.Server != "" {
		where += " (" + c.Server + ")"
	}
	p.Line("Cluster")
	if l := o.Local; l != nil && l.ShownInsteadOf != "" {
		p.Line("  %s; showing the cluster of ambit local up", l.ShownInsteadOf)
	}
	if !c.Reachable {
		p.Line("  %s: not reachable: %s", where, firstLine(c.Error))
		if o.Local == nil {
			p.Line("  next: kubectl config get-contexts, then pass --context (and --kubeconfig); ambit local up makes a local cluster")
		}
	} else {
		p.Line("  %s, namespace %s: reachable", where, c.Namespace)
	}
	if l := o.Local; l != nil {
		printLocal(p, l)
	}
	p.Line("Versions")
	p.Line("  ambit CLI %s", version)
	v := o.Versions
	switch {
	case !c.Reachable:
	case v.Error != "":
		p.Line("  installed: unknown (cannot read the Helm releases: %s)", v.Error)
	case !v.Installed && v.CRDs == "":
		p.Line("  Ambit is not installed in namespace %s", c.Namespace)
		p.Line("  next: ambit install -f values.yaml (ambit local up for a local try)")
	case !v.Installed:
		p.Line("  Ambit is not installed in namespace %s; only ambit-crds %s is (%s)", c.Namespace, v.CRDs, v.CRDsStatus)
	default:
		crds := ""
		if v.CRDs != "" {
			crds = ", ambit-crds " + v.CRDs
		}
		p.Line("  installed: ambit %s%s (%s)", v.Ambit, crds, v.Status)
		switch {
		case version != "dev" && semverLess(v.Ambit, version):
			cmd := "ambit upgrade"
			if o.Local != nil {
				cmd = "ambit upgrade --local" + nameArg(o.Local.Name)
			}
			p.Line("  the cluster runs an older version than this CLI: run %s", cmd)
		case version != "dev" && semverLess(version, v.Ambit):
			p.Line("  the cluster runs a newer version than this CLI: update the CLI")
		}
	}
	if len(o.Components) > 0 {
		ready := 0
		for _, k := range o.Components {
			if k.Ready {
				ready++
			}
		}
		p.Line("Components: %d of %d ready", ready, len(o.Components))
		for _, k := range o.Components {
			m := ok
			if !k.Ready {
				m = bad
			}
			p.Line("  %s %s %d/%d", m, k.Name, k.Current, k.Want)
		}
	}
	if s := o.Settings; s != nil {
		p.Line("Settings")
		guard := onOff(s.Guard)
		if s.InjectionGuard {
			guard += ", injection guard " + s.InjectionGuardMode
		}
		p.Line("  guard: %s", guard)
		p.Line("  audit: %s", onOff(s.Audit))
		p.Line("  limits: %s", onOff(s.Limits))
		p.Line("  front door: %s", onOff(s.FrontDoor))
		p.Line("  OAuth: %s", onOff(s.OAuth))
		p.Line("  access mode: %s", s.AccessMode)
		if s.ConsoleURL != "" {
			p.Line("  console: %s", s.ConsoleURL)
		}
		if s.PublicURL != "" {
			p.Line("  public: %s", s.PublicURL)
		}
	}
	if x := o.Objects; x != nil {
		p.Line("Objects: %s models, %s servers, %s access rules", count(x.Models), count(x.Servers), count(x.AccessRules))
	}
	if g := o.Agents; g != nil {
		line := fmt.Sprintf("Agents: %d", g.Total)
		if len(g.Stopped) > 0 {
			line += fmt.Sprintf(" (%d stopped: %s)", len(g.Stopped), strings.Join(g.Stopped, ", "))
		}
		if o.Settings != nil && !o.Settings.Agents {
			line += "; agents are switched off"
		}
		p.Line("%s", line)
	}
	if len(o.Problems) > 0 {
		p.Line("%d problem(s) found:", len(o.Problems))
		for _, pr := range o.Problems {
			p.Line("  %s %s", bad, pr)
		}
		p.Line("Run `ambit check` for the details.")
	}
}

func printLocal(p *out.Printer, l *checks.SummaryLocal) {
	if l.Docker {
		p.Line("  Docker: running")
	} else {
		p.Line("  Docker: not running (%s)", firstLine(l.DockerError))
	}
	if l.Cluster != "unknown" || l.Docker {
		line := "  kind cluster " + l.Name + ": " + l.Cluster
		if l.Created {
			line += " (created by ambit local up)"
		}
		p.Line("%s", line)
	}
	if l.Docker {
		state := "free"
		switch {
		case l.PortsByAmbit:
			state = "in use by Ambit"
		case l.PortsInUse:
			state = "in use"
		}
		p.Line("  ports %d and %d: %s", l.HTTPPort, l.HTTPSPort, state)
	}
	if l.ConsoleURL != "" {
		p.Line("  console URL: %s", l.ConsoleURL)
	}
	if l.Next != "" {
		p.Line("  next: %s", l.Next)
	}
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func count(n *int) string {
	if n == nil {
		return "?"
	}
	return fmt.Sprint(*n)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
