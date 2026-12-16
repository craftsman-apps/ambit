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

// run calls Run with the CA file content (nil: no file) and returns the written CA file, the exit code and the log.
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
	out := filepath.Join(dir, "out", "ca.crt")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	code = Run([]string{"--ca-file=" + in, "--out=" + out}, &logBuf, &logBuf)
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("no CA file written (exit %d, log %q): %v", code, logBuf.String(), err)
	}
	return string(b), code, logBuf.String()
}

// parses is the rule of the pinned collector's configtls (it calls AppendCertsFromPEM and refuses the text when that is false).
func parses(s string) bool { return x509.NewCertPool().AppendCertsFromPEM([]byte(s)) }

func ptr(s string) *string { return &s }

// certs returns the DER bytes of every certificate that the collector's rule (AppendCertsFromPEM) adds, in order.
func certs(t *testing.T, s string) []string {
	t.Helper()
	var out []string
	rest := []byte(s)
	for len(rest) > 0 {
		var blk *pem.Block
		blk, rest = pem.Decode(rest)
		if blk == nil {
			break
		}
		if blk.Type == "CERTIFICATE" && len(blk.Headers) == 0 {
			if _, err := x509.ParseCertificate(blk.Bytes); err == nil {
				out = append(out, string(blk.Bytes))
			}
		}
	}
	return out
}

func TestCAFile(t *testing.T) {
	good := certPEM(t, "operator ca", true)
	leaf := certPEM(t, "not a ca", false)
	broken := "-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"
	cases := []struct {
		name    string
		content *string
		kept    bool   // the certificates of the operator's text are in the output, and no other text
		reason  string // the log says this when the CA is not used
	}{
		{"a valid CA", ptr(good), true, ""},
		{"a valid CA without a final newline", ptr(strings.TrimSpace(good)), true, ""},
		{"two valid CAs", ptr(good + certPEM(t, "second", true)), true, ""},
		{"a certificate that is not a CA", ptr(leaf), true, ""}, // configtls accepts it too: the same rule
		{"one valid and one broken block", ptr(broken + good), true, ""},
		{"a broken block and then a valid one", ptr(good + broken), true, ""},
		{"text with ${...} before the certificate", ptr("# ${env:CLICKHOUSE_PASSWORD} ${broken $$ $\n" + good), true, ""},
		{"a valid CA and a DEL character", ptr("# a\x7fb\n" + good), true, ""},
		{"a valid CA and a C1 control character", ptr("# a\u0090b\u0085c\n" + good), true, ""},
		{"a valid CA and U+FFFE", ptr("# a\ufffeb\n" + good), true, ""},
		{"a valid CA and invalid UTF-8", ptr("# a\xff\xfeb\n" + good + "\x00\xc3\x28"), true, ""},
		{"a valid CA and a NUL character", ptr("\x00\n" + good), true, ""},
		{"a valid CA and a private key", ptr(good + "-----BEGIN PRIVATE KEY-----\nMIGHAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBG0wawIBAQQg\n-----END PRIVATE KEY-----\n"), true, ""},
		{"a valid CA with a header line", ptr("-----BEGIN CERTIFICATE-----\nProc-Type: 4,ENCRYPTED\n\n" + strings.SplitN(good, "\n", 2)[1]), false, "no certificate"},
		{"a Secret or a key that does not exist (no file)", nil, false, "no ca.crt"},
		{"empty text", ptr(""), false, "empty"},
		{"blanks only", ptr(" \n\t\n"), false, "empty"},
		{"garbage text", ptr("this is not a PEM file, SECRET-GARBAGE-TEXT\n"), false, "no certificate"},
		{"only a broken block", ptr(broken), false, "no certificate"},
		{"a private key and no certificate", ptr("-----BEGIN PRIVATE KEY-----\nMIGHAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBG0wawIBAQQg\n-----END PRIVATE KEY-----\n"), false, "no certificate"},
		{"binary text", ptr("\x00\x01\x02\xff\xfe"), false, "no certificate"},
		{"a file over the size limit", ptr(strings.Repeat("# filler\n", MaxInput/9+1) + good), false, "larger than 512 KiB"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, code, log := run(t, c.content)
			if code != 0 {
				t.Fatalf("exit %d, want 0 (an input problem never stops the pod): %s", code, log)
			}
			if !parses(got) {
				t.Fatalf("the collector would refuse the CA file: %q", got)
			}
			if c.kept {
				// The output holds the certificates that the collector would trust from the input, and nothing else: no comment, no other
				// character, no key text.
				if want, have := certs(t, *c.content), certs(t, got); strings.Join(want, "|") != strings.Join(have, "|") {
					t.Errorf("the certificates differ: %d in the input, %d in the output", len(want), len(have))
				}
				for _, line := range strings.Split(strings.TrimSpace(got), "\n") {
					if line != "-----BEGIN CERTIFICATE-----" && line != "-----END CERTIFICATE-----" && strings.Trim(line, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=") != "" {
						t.Errorf("the output has a line that is not base64: %q", line)
					}
				}
				if strings.Contains(log, "trusts nothing") {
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
			if c.content != nil && strings.TrimSpace(*c.content) != "" && len(*c.content) < 1000 && strings.Contains(log, strings.TrimSpace(*c.content)) {
				t.Errorf("the log holds the content of the file: %q", log)
			}
		})
	}
}

// A bundle just under the limit is used whole, and the output stays far under the 1Mi of the pod's empty directory.
func TestLargeBundleUnderTheLimit(t *testing.T) {
	var b strings.Builder
	one := certPEM(t, "operator ca", true)
	for b.Len()+len(one) <= MaxInput {
		b.WriteString(one)
	}
	got, code, log := run(t, ptr(b.String()))
	if code != 0 || strings.Contains(log, "trusts nothing") {
		t.Fatalf("exit %d, log %q", code, log)
	}
	if len(got) > MaxInput || len(got) > 1<<20 {
		t.Fatalf("the output has %d bytes", len(got))
	}
	if n := len(certs(t, got)); n < 100 {
		t.Fatalf("only %d certificates in the output", n)
	}
}

// A file of 1 MiB (the largest a Secret can hold) is not used: the throwaway CA is written, and the exit code is 0.
func TestOneMiBFileIsRefusedWithThrowawayCA(t *testing.T) {
	got, code, log := run(t, ptr(strings.Repeat("\x7f\u0090", 512<<10/2)+certPEM(t, "operator ca", true)))
	if code != 0 || !strings.Contains(log, "larger than") {
		t.Fatalf("exit %d, log %q", code, log)
	}
	if len(got) > 2048 || !parses(got) {
		t.Fatalf("the output has %d bytes", len(got))
	}
}

func TestThrowawayCAIsNew(t *testing.T) {
	a, _, _ := run(t, nil)
	b, _, _ := run(t, nil)
	if a == b {
		t.Fatal("two runs gave the same replacement CA")
	}
}

// The output holds the certificate only: the key of the replacement is never written.
func TestNoKeyIsWritten(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "ca.crt")
	var buf bytes.Buffer
	if code := Run([]string{"--ca-file=" + filepath.Join(dir, "none"), "--out=" + out}, &buf, &buf); code != 0 {
		t.Fatal(code, buf.String())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("files besides the CA file: %v", entries)
	}
	b, _ := os.ReadFile(out)
	if bytes.Contains(b, []byte("PRIVATE")) || strings.Contains(buf.String(), "PRIVATE") {
		t.Fatal("a private key was written")
	}
}

// The only reason for a non-zero exit: the fragment cannot be written. The message is plain and names no certificate text.
func TestWriteFailureExitsNonZero(t *testing.T) {
	var buf bytes.Buffer
	code := Run([]string{"--ca-file=/nonexistent/ca.crt", "--out=/nonexistent/dir/ca.crt"}, &buf, &buf)
	if code == 0 || !strings.Contains(buf.String(), "cannot write") {
		t.Fatalf("exit %d, log %q", code, buf.String())
	}
}

func TestBadFlags(t *testing.T) {
	var buf bytes.Buffer
	if code := Run([]string{"--out=/tmp/x"}, &buf, &buf); code != 2 {
		t.Fatalf("exit %d, want 2 for missing flags: %s", code, buf.String())
	}
}
