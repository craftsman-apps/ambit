// Package exportca is the check that runs before the collector starts (the init container export-ca of ambit-otel-collector). The CA
// of evidence.export.otlp.tls.caSecret is read here, and the collector gets it as a second configuration file with tls.ca_pem.
//
// A collector with a CA that it cannot parse exits at start, and the path to ClickHouse stops with it (the collector cannot skip one
// failed exporter). So this command never passes on a text that the collector would refuse. When the file is missing, or holds no
// certificate, the fragment holds a throwaway self-signed CA instead, made now and never written anywhere except as its certificate: the
// export then fails with "unknown authority" and is counted, and ClickHouse keeps every record. It never falls back to the system
// roots, which would trust a receiver that the operator did not name.
package exportca

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

// Usable says whether the collector accepts text as the CA of an exporter. It is the check of the pinned collector's configtls
// (x509.CertPool.AppendCertsFromPEM must add at least one certificate), so the two never disagree. A block that is not a certificate
// is skipped, and a certificate that is not a CA is accepted: configtls does both too.
func Usable(text []byte) bool { return x509.NewCertPool().AppendCertsFromPEM(text) }

// Choose returns the text for tls.ca_pem and, when the file cannot be used, why (the reason names no content of the file).
func Choose(path string) (caPEM, reason string, err error) {
	b, rerr := os.ReadFile(path)
	switch {
	case errors.Is(rerr, fs.ErrNotExist):
		reason = "no ca.crt file (the Secret or its key ca.crt does not exist)"
	case rerr != nil:
		reason = "ca.crt cannot be read"
	case len(strings.TrimSpace(string(b))) == 0:
		reason = "ca.crt is empty"
	case !Usable(b):
		reason = "ca.crt holds no certificate that can be read as PEM"
	default:
		return string(b), "", nil
	}
	caPEM, err = throwaway()
	return caPEM, reason, err
}

// throwaway makes a self-signed CA and returns its certificate. Its private key is not kept: it goes out of scope here.
func throwaway() (string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 63))
	if err != nil {
		return "", err
	}
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "ambit export CA unavailable"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(10 * 365 * 24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), nil
}

// Run is the command: ambit-controller export-ca --ca-file=... --exporter=otlphttp/export --out=.../ca.yaml
// It writes the fragment in every case that comes from the operator's input and exits 0. It exits 1 only when the fragment cannot be
// written (the pod's own empty directory is not writable): the collector could not start without the file anyway, and no collector
// ever starts with a CA that nobody checked.
func Run(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("export-ca", flag.ContinueOnError)
	fl.SetOutput(stderr)
	caFile := fl.String("ca-file", "", "the CA file of the Secret (key ca.crt)")
	exporter := fl.String("exporter", "", "the id of the export exporter in the collector's configuration")
	out := fl.String("out", "", "the configuration fragment to write")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if *caFile == "" || *exporter == "" || *out == "" {
		fmt.Fprintln(stderr, "export-ca: --ca-file, --exporter and --out are required")
		return 2
	}
	caPEM, reason, err := Choose(*caFile)
	if err == nil {
		var frag []byte
		// The collector expands ${...} in every value of its configuration, and a text that is not a certificate (a comment before the
		// block, which AppendCertsFromPEM skips) may hold one: "$$" is its way to write a literal "$", so the collector reads the text as it is.
		frag, err = yaml.Marshal(map[string]any{"exporters": map[string]any{*exporter: map[string]any{"tls": map[string]any{"ca_pem": strings.ReplaceAll(caPEM, "$", "$$")}}}})
		if err == nil {
			err = writeFile(*out, frag)
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "export-ca: cannot write the configuration fragment %s: %v\n", *out, err)
		return 1
	}
	if reason != "" {
		fmt.Fprintf(stdout, "export-ca: the export gets a CA that trusts nothing, so the export fails (and is counted) until this is fixed: %s. ClickHouse keeps every record. A changed Secret is read at the next restart of the collector\n", reason)
	} else {
		fmt.Fprintln(stdout, "export-ca: using the CA of the Secret")
	}
	return 0
}

// writeFile writes through a temporary file, so the collector never reads half a fragment.
func writeFile(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".export-ca-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// A CA is public, and the collector runs as another user than this command.
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
