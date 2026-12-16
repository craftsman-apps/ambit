// Package exportca is the check that runs before the collector starts (the init container export-ca of ambit-otel-collector). The CA
// of evidence.export.otlp.tls.caSecret is read here, and the collector reads the result from its own empty directory
// (/etc/ambit/export-ca/ca.crt, the path that the collector's ca_file has had since 0.8.0).
//
// A collector with a CA file that it cannot parse exits at start, and the path to ClickHouse stops with it (the collector cannot skip one
// failed exporter). So this command writes only certificate blocks that the collector accepts, each one re-encoded as PEM: text around the
// blocks (comments, other characters) is never passed on. When the file is missing, too large, or holds no such certificate, the output is a
// throwaway self-signed CA, made now and never written anywhere except as its certificate: the export then fails with "unknown authority"
// and is counted, and ClickHouse keeps every record. It never falls back to the system roots, which would trust a receiver that the
// operator did not name.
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
)

// MaxInput is the largest ca.crt that is read. A Secret may hold 1 MiB, and ordinary CA bundles are far below this; the limit keeps the
// memory of this container (64Mi) and the size of its empty directory (1Mi) safe for any input.
const MaxInput = 512 << 10

// Accepted returns the certificates of text that the collector would trust, each re-encoded as PEM, and how many there are. The rule is
// the one of x509.CertPool.AppendCertsFromPEM, which the pinned collector's configtls uses: a PEM block of type CERTIFICATE with no
// headers that x509.ParseCertificate reads. Blocks of any other kind and all text around the blocks are dropped. A certificate that is
// not a CA is kept: configtls accepts it too.
func Accepted(text []byte) (string, int) {
	var out []byte
	n := 0
	for len(text) > 0 {
		var blk *pem.Block
		blk, text = pem.Decode(text)
		if blk == nil {
			break
		}
		if blk.Type != "CERTIFICATE" || len(blk.Headers) != 0 {
			continue
		}
		if _, err := x509.ParseCertificate(blk.Bytes); err != nil {
			continue
		}
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: blk.Bytes})...)
		n++
	}
	return string(out), n
}

// Choose returns the text for the CA file and, when the file cannot be used, why (the reason names no content of the file).
func Choose(path string) (caPEM, reason string, err error) {
	b, rerr := readLimited(path)
	switch {
	case errors.Is(rerr, fs.ErrNotExist):
		reason = "no ca.crt file (the Secret or its key ca.crt does not exist)"
	case errors.Is(rerr, errTooLarge):
		reason = fmt.Sprintf("ca.crt is larger than %d KiB", MaxInput>>10)
	case rerr != nil:
		reason = "ca.crt cannot be read"
	case len(strings.TrimSpace(string(b))) == 0:
		reason = "ca.crt is empty"
	default:
		if text, n := Accepted(b); n > 0 {
			return text, "", nil
		}
		reason = "ca.crt holds no certificate that can be read as PEM"
	}
	caPEM, err = throwaway()
	return caPEM, reason, err
}

var errTooLarge = errors.New("too large")

// readLimited reads at most MaxInput bytes, and fails when the file is longer (it never loads a huge file).
func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxInput+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxInput {
		return nil, errTooLarge
	}
	return b, nil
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

// Run is the command: ambit-controller export-ca --ca-file=... --out=.../ca.crt
// It writes the CA file in every case that comes from the operator's input and exits 0. It exits 1 only when the file cannot be written
// (the pod's own empty directory is not writable, or the system cannot make random numbers): the collector could not start without the
// file anyway (it stops, which is closed), and no collector ever starts with a CA that nobody checked.
func Run(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("export-ca", flag.ContinueOnError)
	fl.SetOutput(stderr)
	caFile := fl.String("ca-file", "", "the CA file of the Secret (key ca.crt)")
	out := fl.String("out", "", "the CA file for the collector to write")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if *caFile == "" || *out == "" {
		fmt.Fprintln(stderr, "export-ca: --ca-file and --out are required")
		return 2
	}
	caPEM, reason, err := Choose(*caFile)
	if err == nil {
		err = writeFile(*out, []byte(caPEM))
	}
	if err != nil {
		fmt.Fprintf(stderr, "export-ca: cannot write the CA file %s: %v\n", *out, err)
		return 1
	}
	if reason != "" {
		fmt.Fprintf(stdout, "export-ca: the export gets a CA that trusts nothing, so the export fails (and is counted) until this is fixed: %s. ClickHouse keeps every record. A changed Secret is read at the next restart of the collector\n", reason)
	} else {
		fmt.Fprintln(stdout, "export-ca: using the CA of the Secret")
	}
	return 0
}

// writeFile writes through a temporary file, so the collector never reads half a file.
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
