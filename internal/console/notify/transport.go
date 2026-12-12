package notify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

var errAddressNotAllowed = errors.New("address not allowed")

// ParseURL checks the webhook address. It must be https with a host, carry no user name, and not be a link-local, loopback or metadata address.
// An error never repeats the address: the address is a secret (it often holds the token of the channel).
func ParseURL(raw string) (string, error) { return parseURL(raw, false) }

func parseURL(raw string, allowLoopback bool) (string, error) {
	raw = strings.TrimSpace(raw) // a Secret value often ends with a newline
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Scheme != "https" || u.Hostname() == "":
		return "", errors.New("the webhook address must be an https:// address with a host name (plain http is not accepted)")
	case u.User != nil:
		return "", errors.New("the webhook address must not contain a user name or password")
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && blocked(ip, allowLoopback) {
		return "", errors.New("the webhook address points to a link-local, loopback or metadata address, which is not allowed")
	}
	return raw, nil
}

// metadataIPv6 is the address of the instance metadata service of AWS on IPv6 (a unique-local address, not link-local).
var metadataIPv6 = netip.MustParseAddr("fd00:ec2::254")

// alibabaMetadata is the instance metadata service of Alibaba Cloud (a shared-address-space address, not link-local).
var alibabaMetadata = netip.MustParseAddr("100.100.100.200")

// blockedAddress is true for the addresses a webhook may never use: link-local (169.254.0.0/16, fe80::/10, which include most
// cloud metadata services), the metadata addresses outside that range, loopback (the console's own pod), unspecified and
// multicast. Private addresses stay allowed: an in-cluster receiver is normal.
func blockedAddress(a netip.Addr) bool { return blocked(a, false) }

// blocked is blockedAddress; allowLoopback is for tests, which run their receiver on 127.0.0.1.
func blocked(a netip.Addr, allowLoopback bool) bool {
	a = a.Unmap()
	if a.IsLoopback() {
		return !allowLoopback
	}
	return a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() || a.IsUnspecified() || a == metadataIPv6 || a == alibabaMetadata
}

// newClient builds the HTTP client of the sender: no proxy, no redirects, a check of the address at every connection, and
// the timeout for the whole request. lookup and roots are for tests (nil: the system resolver and the system CAs).
func newClient(timeout time.Duration, lookup func(context.Context, string) ([]netip.Addr, error), roots *x509.CertPool, allowLoopback bool) *http.Client {
	if lookup == nil {
		lookup = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	// Control runs on the address the socket really connects to, after any name was resolved: a name that answers differently
	// the next time (DNS rebinding) is caught here, not only at the start.
	d := &net.Dialer{Timeout: timeout, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || blocked(ap.Addr(), allowLoopback) {
			return errAddressNotAllowed
		}
		return nil
	}}
	tr := &http.Transport{
		Proxy: nil, // a proxy would connect for us and skip the address check
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := lookup(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("lookup: %w", err)
			}
			var last error = errors.New("no address")
			for _, ip := range ips {
				c, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return c, nil
				}
				last = err
			}
			return nil, last
		},
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		ForceAttemptHTTP2:     true,
		// One connection for each message: a few messages an hour gain nothing from keeping it, and Go logs the bytes of an answer
		// that comes on an idle connection, which could carry the address of the channel.
		DisableKeepAlives: true,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		// A redirect could lead to an address the customer never chose. It is not followed: the 3xx answer is a failure.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// reasonOf names a failed try in a fixed word. Go's own error text holds the URL, so it is never used.
func reasonOf(err error) string {
	var certErr *tls.CertificateVerificationError
	var unknownCA x509.UnknownAuthorityError
	var dnsErr *net.DNSError
	switch {
	case errors.Is(err, errAddressNotAllowed):
		return "address not allowed"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "stopped"
	case errors.As(err, &certErr), errors.As(err, &unknownCA):
		return "certificate not trusted"
	case errors.As(err, &dnsErr):
		return "name not found"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	return "connection failed"
}
