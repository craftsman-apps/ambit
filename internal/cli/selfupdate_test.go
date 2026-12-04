package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDetectInstall(t *testing.T) {
	for _, c := range []struct {
		name, exe, goos string
		wantName        string
		wantCmd         string // the command ambit runs; "" when it only prints one
		wantHint        string
	}{
		{"Homebrew on an Apple silicon Mac", "/opt/homebrew/Cellar/ambit/0.6.0/bin/ambit", "darwin", "Homebrew", "brew upgrade craftsman-apps/tap/ambit", ""},
		{"Homebrew on Linux", "/home/linuxbrew/.linuxbrew/Cellar/ambit/0.6.0/bin/ambit", "linux", "Homebrew", "brew upgrade craftsman-apps/tap/ambit", ""},
		{"Homebrew through its symlink", "/opt/homebrew/bin/ambit", "darwin", "Homebrew", "brew upgrade craftsman-apps/tap/ambit", ""},
		{"npm, global", "/usr/local/lib/node_modules/@craftsman-apps/ambit-darwin-arm64/bin/ambit", "darwin", "npm", "npm install -g @craftsman-apps/ambit@0.7.0", ""},
		{"npm, Windows", `C:\Users\A B\AppData\Roaming\npm\node_modules\@craftsman-apps\ambit-win32-x64\bin\ambit.exe`, "windows", "npm", "npm install -g @craftsman-apps/ambit@0.7.0", ""},
		{"npm under a Homebrew prefix", "/opt/homebrew/lib/node_modules/@craftsman-apps/ambit-darwin-arm64/bin/ambit", "darwin", "npm", "npm install -g @craftsman-apps/ambit@0.7.0", ""},
		{"npx copy", "/Users/a/.npm/_npx/abc123/node_modules/@craftsman-apps/ambit-darwin-arm64/bin/ambit", "darwin", "npx", "", "npx @craftsman-apps/ambit@latest upgrade"},
		{"Scoop", `C:\Users\a\scoop\apps\ambit\current\ambit.exe`, "windows", "Scoop", "scoop update ambit", ""},
		{"winget", `C:\Users\a\AppData\Local\Microsoft\WinGet\Packages\CraftsmanApps.Ambit_Microsoft.Winget.Source_8wekyb3d8bbwe\ambit.exe`, "windows", "winget", "winget upgrade CraftsmanApps.Ambit", ""},
		{"go install", "/home/a/go/bin/ambit", "linux", "go install", "", "go install github.com/craftsman-apps/ambit/cmd/ambit@v0.7.0"},
		{"install script", "/home/a/.local/bin/ambit", "linux", "install script or download", "", "curl -fsSL https://ambitproject.dev/install.sh | sh"},
		{"PowerShell script", `C:\Users\a\AppData\Local\Programs\ambit\ambit.exe`, "windows", "install script or download", "", "irm https://ambitproject.dev/install.ps1 | iex"},
	} {
		m := detectInstall(c.exe, c.goos, "0.7.0")
		if m.Name != c.wantName || strings.Join(m.Cmd, " ") != c.wantCmd || (c.wantHint != "" && m.Hint != c.wantHint) {
			t.Errorf("%s: %+v, want name %q, command %q, hint %q", c.name, m, c.wantName, c.wantCmd, c.wantHint)
		}
	}
}

// The latest release is read as install.sh reads it: the redirect of releases/latest, which skips pre-releases.
func TestLatestRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			http.Redirect(w, r, "/releases/tag/v0.7.0", http.StatusFound)
		case "/none/latest":
			http.NotFound(w, r)
		case "/odd/latest":
			http.Redirect(w, r, "/releases/tag/nightly", http.StatusFound)
		}
	}))
	defer srv.Close()
	if v, err := latestRelease(context.Background(), srv.URL+"/releases"); err != nil || v != "0.7.0" {
		t.Fatalf("latest = %q, %v", v, err)
	}
	for _, base := range []string{"/none", "/odd"} {
		if v, err := latestRelease(context.Background(), srv.URL+base); err == nil {
			t.Errorf("%s: got %q, want an error", base, v)
		}
	}
	if _, err := latestRelease(context.Background(), "http://127.0.0.1:1/releases"); err == nil {
		t.Error("an address that does not answer must be an error")
	}
}

func TestReportedVersion(t *testing.T) {
	for in, want := range map[string]string{
		"ambit version 0.7.0\n":       "0.7.0",
		"ambit version 0.7.0-rc.1\n":  "0.7.0-rc.1",
		"ambit 0.7.0\n":               "",
		"garbage ambit version 0.7.0": "",
		"":                            "",
	} {
		if got := reportedVersion(in); got != want {
			t.Errorf("reportedVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWithSkipCLI(t *testing.T) {
	for in, want := range map[string]string{
		"upgrade --yes":               "upgrade --yes --skip-cli",
		"update --context prod-eu --": "update --context prod-eu --skip-cli --",
		"":                            "--skip-cli",
	} {
		if got := strings.Join(withSkipCLI(strings.Fields(in)), " "); got != want {
			t.Errorf("withSkipCLI(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsLocaltestURL(t *testing.T) {
	for in, want := range map[string]bool{
		"http://console.localtest.me:8080":        true,
		"http://localtest.me":                     true,
		"http://CONSOLE.LocalTest.me":             true,
		"http://console.localtest.me.example.com": false,
		"https://example.com/localtest.me":        false,
		"https://notlocaltest.me":                 false,
		"":                                        false,
	} {
		if got := isLocaltestURL(in); got != want {
			t.Errorf("isLocaltestURL(%q) = %v, want %v", in, got, want)
		}
	}
}

// A mirror with credentials in its address: an error never prints the password.
func TestLatestReleaseErrorsDoNotPrintCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer srv.Close()
	base := strings.Replace(srv.URL, "http://", "http://user:pw-1234@", 1) + "/releases"
	_, err := latestRelease(context.Background(), base)
	if err == nil || strings.Contains(err.Error(), "pw-1234") {
		t.Fatalf("err = %v; want an error without the password", err)
	}
}
