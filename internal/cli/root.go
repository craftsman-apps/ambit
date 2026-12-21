// Package cli is the ambit command tree. cmd/ambit/main.go calls Main.
package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
	utilversion "k8s.io/apimachinery/pkg/util/version"

	"github.com/craftsman-apps/ambit/internal/cli/checks"
	"github.com/craftsman-apps/ambit/internal/cli/helmx"
	"github.com/craftsman-apps/ambit/internal/cli/kube"
	"github.com/craftsman-apps/ambit/internal/cli/local"
	"github.com/craftsman-apps/ambit/internal/cli/out"
)

// version is the CLI version, set by GoReleaser: -ldflags "-X github.com/craftsman-apps/ambit/internal/cli.version=0.2.0".
var version = "dev"

var pseudoVersion = regexp.MustCompile(`-(\d+\.)?\d{14}-[0-9a-f]{12}$`)

func init() {
	if version != "dev" {
		return
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		version = moduleVersion(bi.Main.Version)
	}
}

// moduleVersion is the CLI version of a `go install ...@vX.Y.Z` build: the tag without its "v". "(devel)", an empty
// string, a pseudo-version (a build of an untagged commit) and a version with a "+dirty" suffix stay "dev".
func moduleVersion(v string) string {
	if !strings.HasPrefix(v, "v") || strings.Contains(v, "+") {
		return "dev"
	}
	if _, err := utilversion.ParseSemantic(v); err != nil || pseudoVersion.MatchString(v) {
		return "dev"
	}
	return strings.TrimPrefix(v, "v")
}

// ChartRepo is where the CLI pulls the charts of its own version from (spec 5).
const ChartRepo = local.DefaultChartRepo

type globals struct {
	kubeconfig, context, namespace, output string
	yes, noColor, verbose                  bool
}

type app struct {
	g       globals
	in      io.Reader
	out     io.Writer
	errw    io.Writer
	tty     bool
	p       *out.Printer
	newHelm func(helmx.Options) (helmx.Client, error)
	// testLocalEnv replaces the Docker- and kind-backed environment of the local commands in tests.
	testLocalEnv *local.Env
	// testConnect replaces the key stores and the state file of connect, disconnect and key print in tests.
	testConnect *connectDeps
	// cmd is the path of the command that runs, e.g. "ambit key print". Known from before its flags are checked.
	cmd string
	// testKube replaces the Kubernetes clients of install, upgrade and uninstall in tests (the kubeconfig still
	// names the target). testChecks replaces the check catalogue there. testTTY makes standard input a terminal.
	testKube   *kube.Clients
	testChecks func(groups map[string]bool) []checks.Result
	testTTY    bool
	stdinBuf   *bufio.Reader
	// testPrompter answers the questions of ambit init in tests.
	testPrompter prompter
	// testUpdate replaces the release lookup and the package manager of ambit upgrade in tests. args are the arguments
	// of the process, which the CLI passes on to the new binary after it updated itself.
	testUpdate *updateEnv
	// testAdminSynced replaces the wait until the console has applied a new admin password (no console runs in tests).
	testAdminSynced func(hash []byte) error
	args            []string
}

// stdin is standard input as one buffered reader for every question of a command.
func (a *app) stdin() *bufio.Reader {
	if a.stdinBuf == nil {
		a.stdinBuf = bufio.NewReader(a.in)
	}
	return a.stdinBuf
}

// exitCode ends a command with a code after it printed its own result (e.g. check with a failed check).
type exitCode int

func (e exitCode) Error() string { return fmt.Sprintf("exit %d", int(e)) }

// Main runs the CLI and returns the process exit code.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	a := &app{in: stdin, out: stdout, errw: stderr, newHelm: helmx.New, args: args}
	if f, ok := stdout.(*os.File); ok {
		a.tty = term.IsTerminal(int(f.Fd()))
	}
	root := a.root()
	root.SetArgs(args)
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	return a.exit(root.Execute())
}

func (a *app) printer() *out.Printer {
	if a.p == nil {
		w := a.out
		if a.cmd == keyPrintPath || (a.cmd == keyCreatePath && a.g.output != "json") {
			w = a.errw // standard output carries only the key, so a tool that reads it never gets an error text
		}
		a.p = out.New(out.Options{Out: w, Err: a.errw, TTY: a.tty, NoColor: a.g.noColor,
			JSON: a.g.output == "json", Verbose: a.g.verbose}, &out.Redactor{})
	}
	return a.p
}

func (a *app) exit(err error) int {
	if err == nil {
		return out.ExitOK
	}
	var code exitCode
	if errors.As(err, &code) {
		return int(code)
	}
	var e *out.Error
	if !errors.As(err, &e) {
		// cobra's own errors: unknown command, bad arguments.
		e = out.Usage("usage", err.Error(), "ambit --help")
	}
	n := e.Code
	if n == 0 {
		n = out.ExitFailed
	}
	p := a.printer()
	p.Fail(e) // in JSON mode on standard error
	if a.g.output == "json" {
		// Every JSON command: standard output carries one JSON document, also for a failure (#107).
		p.JSON(map[string]any{"error": map[string]any{"what": e.What, "why": e.Why, "next": e.Next, "code": n}})
	}
	return n
}

// run adapts a command function: errors that are not an *out.Error or exitCode become a failed step (exit 1).
func run(f func(cmd *cobra.Command, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		err := f(cmd, args)
		var e *out.Error
		var c exitCode
		if err == nil || errors.As(err, &e) || errors.As(err, &c) {
			return err
		}
		return &out.Error{What: cmd.CommandPath(), Why: err.Error(), Code: out.ExitFailed}
	}
}

const jsonAllowed = "json-output"

func (a *app) root() *cobra.Command {
	root := &cobra.Command{
		Use:           "ambit",
		Short:         "Install, check and validate Ambit",
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       version,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			a.cmd = cmd.CommandPath()
			switch a.g.output {
			case "text":
			case "json":
				if cmd.Annotations[jsonAllowed] != "true" {
					return out.Usage("--output json", "only `ambit check`, `ambit status`, `ambit version` and `ambit key create` print JSON", cmd.CommandPath()+" --output text")
				}
			default:
				return out.Usage("--output "+a.g.output, "must be text or json", cmd.CommandPath()+" --output text")
			}
			return nil
		},
	}
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		a.cmd = cmd.CommandPath()
		return out.Usage("usage", err.Error(), cmd.CommandPath()+" --help")
	})
	f := root.PersistentFlags()
	f.StringVar(&a.g.kubeconfig, "kubeconfig", "", "path to the kubeconfig file (default: $KUBECONFIG or ~/.kube/config)")
	f.StringVar(&a.g.context, "context", "", "kubeconfig context (default: the current context)")
	f.StringVarP(&a.g.namespace, "namespace", "n", "ambit-system", "namespace of the Ambit releases")
	f.BoolVar(&a.g.yes, "yes", false, "do not ask for confirmation (required without a terminal)")
	f.StringVar(&a.g.output, "output", "text", "output format: text or json (check, status and version only)")
	f.BoolVar(&a.g.noColor, "no-color", false, "no colour in the output")
	f.BoolVar(&a.g.verbose, "verbose", false, "print library logs (secrets are redacted)")
	root.AddCommand(a.validateCmd(), a.lintCmd(), a.versionCmd(), a.localCmd(), a.checkCmd(), a.statusCmd(), a.keyCmd(), a.connectCmd(), a.disconnectCmd(),
		a.initCmd(), a.installCmd(), a.upgradeCmd(), a.uninstallCmd(), a.oauthCmd(), a.adminCmd())
	return root
}
