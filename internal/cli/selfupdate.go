package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/craftsman-apps/ambit/internal/cli/checks"
)

// releasesURL is where the latest release is read, as install.sh reads it. AMBIT_DOWNLOAD_BASE replaces it (a mirror).
const releasesURL = "https://github.com/craftsman-apps/ambit/releases"

// installMethod is how this ambit was installed and what updates it. Cmd is what `ambit upgrade` runs after it asked;
// when it is empty, the CLI cannot update itself (a downloaded file, an npx copy, go install) and prints Hint.
type installMethod struct {
	Name string
	Cmd  []string
	Hint string
}

// CmdLine is the command as the person would type it.
func (m installMethod) CmdLine() string {
	if len(m.Cmd) > 0 {
		return strings.Join(m.Cmd, " ")
	}
	return m.Hint
}

// detectInstall tells from the path of the running binary how it was installed. A guess from the path is all the
// CLI has; a wrong guess runs the wrong package manager, which says it knows no such package and changes nothing.
func detectInstall(exe, goos, latest string) installMethod {
	p := strings.ToLower(strings.ReplaceAll(exe, `\`, "/"))
	switch {
	case strings.Contains(p, "/_npx/"):
		return installMethod{Name: "npx", Hint: "npx @craftsman-apps/ambit@latest upgrade"}
	case strings.Contains(p, "node_modules/@craftsman-apps/ambit"):
		return installMethod{Name: "npm", Cmd: []string{"npm", "install", "-g", "@craftsman-apps/ambit@" + latest}}
	case strings.Contains(p, "/cellar/ambit/") || strings.Contains(p, "/homebrew/") || strings.Contains(p, "/linuxbrew/"):
		return installMethod{Name: "Homebrew", Cmd: []string{"brew", "upgrade", "craftsman-apps/tap/ambit"}}
	case strings.Contains(p, "/scoop/apps/ambit/"):
		return installMethod{Name: "Scoop", Cmd: []string{"scoop", "update", "ambit"}}
	case strings.Contains(p, "/winget/") && strings.Contains(p, "craftsmanapps.ambit"):
		return installMethod{Name: "winget", Cmd: []string{"winget", "upgrade", "CraftsmanApps.Ambit"}}
	case strings.Contains(p, "/go/bin/"):
		return installMethod{Name: "go install", Hint: "go install github.com/craftsman-apps/ambit/cmd/ambit@v" + latest}
	case goos == "windows":
		return installMethod{Name: "install script or download", Hint: "irm https://ambitproject.dev/install.ps1 | iex"}
	}
	return installMethod{Name: "install script or download", Hint: "curl -fsSL https://ambitproject.dev/install.sh | sh"}
}

var tagPattern = regexp.MustCompile(`/tag/v(\d+\.\d+\.\d+)$`)

// latestRelease reads the version of the latest release (not a pre-release) from the redirect of <base>/latest.
func latestRelease(ctx context.Context, base string) (string, error) {
	hc := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, strings.TrimSuffix(base, "/")+"/latest", nil)
	if err != nil {
		return "", err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	loc, err := resp.Location()
	if err != nil {
		return "", fmt.Errorf("%s answered %d without a release", checks.RedactURL(base), resp.StatusCode)
	}
	m := tagPattern.FindStringSubmatch(path.Clean(loc.Path))
	if m == nil {
		return "", fmt.Errorf("%s points to %s, which is not a release tag", checks.RedactURL(base), (&url.URL{Path: loc.Path}).String())
	}
	return m[1], nil
}

// updateEnv is what the CLI update touches outside the process, so tests can replace it.
type updateEnv struct {
	Latest     func(ctx context.Context) (string, error)
	Executable func() (string, error)
	LookPath   func(string) (string, error)
	// Run runs a command with the terminal of ambit; Output runs it and returns its standard output.
	Run    func(ctx context.Context, name string, args ...string) error
	Output func(ctx context.Context, name string, args ...string) (string, error)
	GOOS   string
}

func (a *app) updateEnv() *updateEnv {
	if a.testUpdate != nil {
		return a.testUpdate
	}
	base := os.Getenv("AMBIT_DOWNLOAD_BASE")
	if base == "" {
		base = releasesURL
	}
	return &updateEnv{
		Latest:     func(ctx context.Context) (string, error) { return latestRelease(ctx, base) },
		Executable: os.Executable, LookPath: exec.LookPath, GOOS: runtime.GOOS,
		Run: func(ctx context.Context, name string, args ...string) error {
			c := exec.CommandContext(ctx, name, args...)
			c.Stdin, c.Stdout, c.Stderr = a.in, a.out, a.errw
			return c.Run()
		},
		Output: func(ctx context.Context, name string, args ...string) (string, error) {
			b, err := exec.CommandContext(ctx, name, args...).Output()
			return string(b), err
		},
	}
}

var versionOutput = regexp.MustCompile(`(?m)^ambit version (\S+)\s*$`)

// reportedVersion is the version in the output of `ambit --version`; empty when the output is not that.
func reportedVersion(o string) string {
	if m := versionOutput.FindStringSubmatch(o); m != nil {
		return m[1]
	}
	return ""
}

// withSkipCLI adds --skip-cli to args, before a "--" that ends the flags (after it the flag would be an argument).
func withSkipCLI(args []string) []string {
	out := append([]string{}, args...)
	for i, a := range out {
		if a == "--" {
			return append(out[:i], append([]string{"--skip-cli"}, out[i:]...)...)
		}
	}
	return append(out, "--skip-cli")
}

// isLocaltestURL is true for a URL whose host is localtest.me or a name under it (not a name that only contains it).
func isLocaltestURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "localtest.me" || strings.HasSuffix(h, ".localtest.me")
}
