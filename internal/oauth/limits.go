package oauth

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// ClientAddrHeader carries the caller's address from the public Gateway to ambit-auth. The Gateway sets it itself from
// the connection (or the PROXY protocol header), replacing any value the caller sent (policy ambit-auth-public-headers),
// and only the Gateway's pods may reach port 8080 (NetworkPolicy ambit-auth). X-Forwarded-For and the like are never read.
const ClientAddrHeader = "X-Ambit-Client-Address"

// ClientKey is the address that limits count: an IPv4 address as it is, an IPv6 address by its /64 (a customer owns a
// /64, so one more address in it is not a new caller). With no usable header it falls back to the peer's address, which
// is the Gateway pod: the limits then count every caller together, which is safe and loud (the log says so).
func ClientKey(r *http.Request) (key string, fromGateway bool) { return ClientKeyBits(r, 64) }

// RegistrationKeyBits: registrations count IPv6 callers by their /48, the network that a free tunnel gives one person, so that one
// person cannot register 10 clients an hour from each of 65,000 /64 networks (security review N2).
const RegistrationKeyBits = 48

// ClientKeyBits is ClientKey with the prefix length that an IPv6 address counts by.
func ClientKeyBits(r *http.Request, v6bits int) (key string, fromGateway bool) {
	if ip := net.ParseIP(strings.TrimSpace(r.Header.Get(ClientAddrHeader))); ip != nil {
		return prefixKey(ip, v6bits), true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		return prefixKey(ip, v6bits), false
	}
	return "unknown", false
}

func prefixKey(ip net.IP, v6bits int) string {
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.Mask(net.CIDRMask(v6bits, 128)).String() + "/" + itoa(int64(v6bits))
}

// startKey is the key of the caller for BucketSignInStart: a public IPv4 address, or the /48 of a public IPv6 address. It is
// "" (not counted) without the Gateway's header, and for an address that many callers can have in common (SharedAddr): the
// same rule as the per-address limit of the console's CLI sign-in.
func startKey(r *http.Request) string {
	a, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get(ClientAddrHeader)))
	if err != nil || SharedAddr(a) {
		return ""
	}
	if a = a.Unmap(); a.Is6() {
		p, _ := a.Prefix(RegistrationKeyBits)
		return p.String()
	}
	return a.String()
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// SharedAddr says whether an address is one that many callers can have in common: private (10/8, 172.16/12, 192.168/16,
// fc00::/7), loopback, link-local, shared address space (100.64/10), unspecified or multicast.
func SharedAddr(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsMulticast() || a.IsUnspecified() || cgnat.Contains(a)
}

// Limiter counts events in fixed windows. The count is shared by every replica when it lives in Valkey.
type Limiter interface {
	// Allow counts one event for key in bucket and reports whether it is within limit per window.
	Allow(ctx context.Context, bucket, key string, limit int, window time.Duration) (bool, error)
}

// ValkeyLimiter keeps the counters in Valkey (or Redis): INCR on a key made of the bucket, the caller and the window.
type ValkeyLimiter struct {
	C      redis.Cmdable
	Prefix string
	Now    func() time.Time
}

func (l *ValkeyLimiter) Allow(ctx context.Context, bucket, key string, limit int, window time.Duration) (bool, error) {
	now := time.Now
	if l.Now != nil {
		now = l.Now
	}
	slot := now().Unix() / int64(window/time.Second)
	k := l.Prefix + "rl:" + bucket + ":" + key + ":" + itoa(slot)
	pipe := l.C.TxPipeline()
	incr := pipe.Incr(ctx, k)
	pipe.Expire(ctx, k, 2*window)
	if _, err := pipe.Exec(ctx); err != nil {
		return false, err
	}
	return incr.Val() <= int64(limit), nil
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// MemLimiter counts in this process only: tests, and the fallback when Valkey does not answer (then a replica limits
// what it sees itself, so a Valkey outage never removes a limit).
type MemLimiter struct {
	mu  sync.Mutex
	m   map[string]memCount
	Now func() time.Time
}

// memCount is one counter and the second at which its window ends (buckets have windows of different lengths).
type memCount struct {
	n   int
	end int64
}

func (l *MemLimiter) Allow(_ context.Context, bucket, key string, limit int, window time.Duration) (bool, error) {
	now := time.Now
	if l.Now != nil {
		now = l.Now
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string]memCount{}
	}
	secs := int64(window / time.Second)
	t := now().Unix()
	slot := t / secs
	k := bucket + ":" + key + ":" + itoa(slot)
	if _, known := l.m[k]; !known && len(l.m) >= 50000 {
		// A flood of distinct callers must not grow memory without bound, and must not erase the counters that are
		// active: drop the windows that ended; if that frees nothing, a new caller is refused until a window ends.
		for old, c := range l.m {
			if c.end <= t {
				delete(l.m, old)
			}
		}
		if len(l.m) >= 50000 {
			return false, nil
		}
	}
	c := l.m[k]
	c.n++
	c.end = (slot + 1) * secs
	l.m[k] = c
	return c.n <= limit, nil
}

// Limits wraps a shared limiter with the process-local one for when the shared one fails. The bucket defaults are the
// first values of 0.6.0; they are measured and may change (docs/oauth.md, "Limits").
type Limits struct {
	Shared Limiter
	Local  Limiter
	Rates  map[string]Rate
}

// Rate is a limit in one bucket.
type Rate struct {
	Limit  int
	Window time.Duration
}

// Bucket names. Separate buckets, so a flood of one kind never uses up another: sign-in pages, token calls, discovery,
// registration.
const (
	BucketDiscovery = "discovery"
	BucketSignIn    = "signin"
	BucketRegister  = "register"
	// BucketSignInStart counts the first requests of sign-ins (/oauth2/auth without a verifier) per public caller address: each one
	// writes a ticket into Valkey, so they are fewer than the sign-in pages.
	BucketSignInStart = "signin-start"
	// BucketRegisterAll counts the registrations that were accepted, all callers together (key "all"): the cap on how fast the clients can
	// grow, whoever asks. Requests that fail the checks do not count (security review N2).
	BucketRegisterAll = "register-all"
)

// DefaultRates are per caller address.
func DefaultRates() map[string]Rate {
	return map[string]Rate{
		BucketDiscovery: {Limit: 600, Window: time.Minute},
		BucketSignIn:    {Limit: 300, Window: time.Minute},
		// one first request per sign-in: 40 a minute is the number of sign-ins that the sign-in bucket's 300 pages allow
		BucketSignInStart: {Limit: 40, Window: time.Minute},
		BucketRegister:    {Limit: 10, Window: time.Hour},
		// 200 an hour: the windows are fixed clock hours, so 2 of them overlap the 1 hour that a client that was never used stays: at most 400, below the cap of 500
		// (security review S2-1: a lower number is a cheaper way to stop every new registration; a client that is never used goes after an hour instead)
		BucketRegisterAll: {Limit: 200, Window: time.Hour},
	}
}

// Allow reports whether the caller may go on. shared=false means the shared counter failed and the local one answered.
func (l *Limits) Allow(ctx context.Context, bucket, key string) (ok, shared bool) {
	rate := l.Rates[bucket]
	if l.Shared != nil {
		if ok, err := l.Shared.Allow(ctx, bucket, key, rate.Limit, rate.Window); err == nil {
			return ok, true
		}
	}
	ok, _ = l.Local.Allow(ctx, bucket, key, rate.Limit, rate.Window)
	return ok, false
}
