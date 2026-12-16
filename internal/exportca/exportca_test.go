package exportca

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// certPEM makes one self-signed certificate (a CA when ca is true) as PEM text.
func certPEM(t *testing.T, cn string, ca bool) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: ca, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// run calls Run with the CA file content (nil: no file) and returns the fragment's ca_pem, the exit code and the log.
func run(t *testing.T, content *string) (caPEM string, code int, log string) {
	t.Helper()
	dir := t.TempDir()
	in := filepath.Join(dir, "secret", "ca.crt")
	if content != nil {
		if err := os.MkdirAll(filepath.Dir(in), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(in, []byte(*content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "out", "ca.yaml")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	code = Run([]string{"--ca-file=" + in, "--exporter=otlphttp/export", "--out=" + out}, &logBuf, &logBuf)
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("no fragment written (exit %d, log %q): %v", code, logBuf.String(), err)
	}
	var frag struct {
		Exporters map[string]struct {
			TLS struct {
				CAPem string `json:"ca_pem"`
			} `json:"tls"`
		} `json:"exporters"`
	}
	if err := yaml.UnmarshalStrict(b, &frag); err != nil {
		t.Fatalf("the fragment is not the expected YAML: %v\n%s", err, b)
	}
	if len(frag.Exporters) != 1 {
		t.Fatalf("the fragment names %d exporters: %s", len(frag.Exporters), b)
	}
	return strings.ReplaceAll(frag.Exporters["otlphttp/export"].TLS.CAPem, "$$", "$"), code, logBuf.String() // the collector reads "$$" as "$"
}

// parses is the rule of the pinned collector's configtls (it calls AppendCertsFromPEM and refuses the text when that is false).
func parses(s string) bool { return x509.NewCertPool().AppendCertsFromPEM([]byte(s)) }

func ptr(s string) *string { return &s }

func TestFragment(t *testing.T) {
	good := certPEM(t, "operator ca", true)
	leaf := certPEM(t, "not a ca", false)
	broken := "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"
	cases := []struct {
		name    string
		content *string
		kept    bool   // the operator's text goes into the fragment unchanged
		reason  string // the log says this when the CA is not used
	}{
		{"a valid CA", ptr(good), true, ""},
		{"a valid CA without a final newline", ptr(strings.TrimSpace(good)), true, ""},
		{"two valid CAs", ptr(good + certPEM(t, "second", true)), true, ""},
		{"a certificate that is not a CA", ptr(leaf), true, ""}, // configtls accepts it too: the same rule
		{"one valid and one broken block", ptr(broken + good), true, ""},
		{"text with ${...} before the certificate", ptr("# ${env:CLICKHOUSE_PASSWORD} ${broken $$ $\n" + good), true, ""},
		{"a broken block and then a valid one", ptr(good + broken), true, ""},
		{"a Secret or a key that does not exist (no file)", nil, false, "no ca.crt"},
		{"empty text", ptr(""), false, "empty"},
		{"blanks only", ptr(" \n\t\n"), false, "empty"},
		{"garbage text", ptr("this is not a PEM file, SECRET-GARBAGE-TEXT\n"), false, "no certificate"},
		{"only a broken block", ptr(broken), false, "no certificate"},
		{"a private key and no certificate", ptr("-----BEGIN PRIVATE KEY-----\nMIGHAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBG0wawIBAQQg\n-----END PRIVATE KEY-----\n"), false, "no certificate"},
		{"binary text", ptr("\x00\x01\x02\xff\xfe"), false, "no certificate"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, code, log := run(t, c.content)
			if code != 0 {
				t.Fatalf("exit %d, want 0 (an input problem never stops the pod): %s", code, log)
			}
			if !parses(got) {
				t.Fatalf("the collector would refuse the fragment's ca_pem: %q", got)
			}
			if c.kept {
				if got != *c.content {
					t.Errorf("the operator's text was changed")
				}
				if strings.Contains(log, "does not trust") {
					t.Errorf("log says the CA is not used: %s", log)
				}
				return
			}
			if c.content != nil && got == *c.content {
				t.Errorf("a text that the collector would refuse was passed on")
			}
			if !strings.Contains(log, c.reason) || !strings.Contains(log, "fails") {
				t.Errorf("log %q does not give the reason %q and say that the export fails", log, c.reason)
			}
			// The CA that is used instead trusts nothing the operator knows: it is a fresh self-signed CA.
			blk, _ := pem.Decode([]byte(got))
			cert, err := x509.ParseCertificate(blk.Bytes)
			if err != nil || !cert.IsCA || cert.Subject.CommonName == "operator ca" {
				t.Errorf("the replacement is not a throwaway CA: %v %v", err, cert)
			}
			if c.content != nil && strings.TrimSpace(*c.content) != "" && strings.Contains(log, strings.TrimSpace(*c.content)) {
				t.Errorf("the log holds the content of the file: %q", log)
			}
		})
	}
}

func TestThrowawayCAIsNew(t *testing.T) {
	a, _, _ := run(t, nil)
	b, _, _ := run(t, nil)
	if a == b {
		t.Fatal("two runs gave the same replacement CA")
	}
}

// The fragment holds the certificate only: the key of the replacement is never written.
func TestNoKeyIsWritten(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "ca.yaml")
	var buf bytes.Buffer
	if code := Run([]string{"--ca-file=" + filepath.Join(dir, "none"), "--exporter=otlp/export", "--out=" + out}, &buf, &buf); code != 0 {
		t.Fatal(code, buf.String())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("files besides the fragment: %v", entries)
	}
	b, _ := os.ReadFile(out)
	if bytes.Contains(b, []byte("PRIVATE")) || strings.Contains(buf.String(), "PRIVATE") {
		t.Fatal("a private key was written")
	}
}

// The only reason for a non-zero exit: the fragment cannot be written. The message is plain and names no certificate text.
func TestWriteFailureExitsNonZero(t *testing.T) {
	var buf bytes.Buffer
	code := Run([]string{"--ca-file=/nonexistent/ca.crt", "--exporter=otlp/export", "--out=/nonexistent/dir/ca.yaml"}, &buf, &buf)
	if code == 0 || !strings.Contains(buf.String(), "cannot write") {
		t.Fatalf("exit %d, log %q", code, buf.String())
	}
}

func TestBadFlags(t *testing.T) {
	var buf bytes.Buffer
	if code := Run([]string{"--exporter=otlp/export"}, &buf, &buf); code != 2 {
		t.Fatalf("exit %d, want 2 for missing flags: %s", code, buf.String())
	}
}

// The collector expands ${...} in configuration values: no "$" of the Secret's text may reach it unescaped.
func TestDollarsAreEscapedInTheFragment(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.yaml")
	text := "# ${env:CLICKHOUSE_PASSWORD} ${file:/etc/passwd} $$\n" + certPEM(t, "operator ca", true)
	if err := os.WriteFile(in, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if code := Run([]string{"--ca-file=" + in, "--exporter=otlp/export", "--out=" + out}, &buf, &buf); code != 0 {
		t.Fatal(code, buf.String())
	}
	b, _ := os.ReadFile(out)
	if bytes.Contains(b, []byte("${")) && !bytes.Contains(b, []byte("$${")) {
		t.Fatalf("an unescaped ${ is in the fragment:\n%s", b)
	}
	for _, line := range strings.Split(string(b), "\n") {
		for i := 0; i < len(line); i++ {
			if line[i] == '$' { // every dollar sign comes in a pair
				if i+1 >= len(line) || line[i+1] != '$' {
					t.Fatalf("a single $ in %q", line)
				}
				i++
			}
		}
	}
}
