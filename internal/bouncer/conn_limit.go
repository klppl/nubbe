package bouncer

import (
	"net"
	"net/netip"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// connLimiter enforces per-IP limits on downstream connections before they
// authenticate: how many may be open at once, and how many may be opened per
// minute. IPv6 addresses are grouped by /64, which one host usually holds.
type connLimiter struct {
	mu        sync.Mutex
	entries   map[netip.Addr]*connLimitEntry
	lastSweep time.Time
	now       func() time.Time // for tests
}

type connLimitEntry struct {
	unauth  int // open connections that have not registered yet
	perMin  int // rate the limiter was built for
	limiter *rate.Limiter
}

func newConnLimiter() *connLimiter {
	return &connLimiter{entries: make(map[netip.Addr]*connLimitEntry), now: time.Now}
}

// connLimitKey returns the address limits apply to: the IPv4 address, or the
// /64 of an IPv6 address. It returns false for addresses that are not IP
// (Unix sockets), which are not limited.
func connLimitKey(addr net.Addr) (netip.Addr, bool) {
	var ip netip.Addr
	switch addr := addr.(type) {
	case *net.TCPAddr:
		ip, _ = netip.AddrFromSlice(addr.IP)
	default:
		host, _, err := net.SplitHostPort(addr.String())
		if err != nil {
			return netip.Addr{}, false
		}
		ip, err = netip.ParseAddr(host)
		if err != nil {
			return netip.Addr{}, false
		}
	}
	if !ip.IsValid() {
		return netip.Addr{}, false
	}
	ip = ip.Unmap().WithZone("")
	if ip.Is6() {
		return netip.PrefixFrom(ip, 64).Masked().Addr(), true
	}
	return ip, true
}

// acquire admits a new unauthenticated connection from addr, given the
// limits (0 disables one). On success, release must be called once the
// connection has registered or closed.
func (l *connLimiter) acquire(addr net.Addr, maxUnauth, perMin int) (release func(), ok bool) {
	key, limited := connLimitKey(addr)
	if !limited || (maxUnauth <= 0 && perMin <= 0) {
		return func() {}, true
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	l.sweepLocked(now)

	e := l.entries[key]
	if e == nil {
		e = &connLimitEntry{}
		l.entries[key] = e
	}
	if maxUnauth > 0 && e.unauth >= maxUnauth {
		return nil, false
	}
	if perMin > 0 {
		if e.limiter == nil || e.perMin != perMin {
			e.limiter = rate.NewLimiter(rate.Every(time.Minute/time.Duration(perMin)), perMin)
			e.perMin = perMin
		}
		if !e.limiter.AllowN(now, 1) {
			return nil, false
		}
	}

	e.unauth++
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			e.unauth--
			l.mu.Unlock()
		})
	}, true
}

// sweepLocked drops, at most once a minute, the entries with no open
// unauthenticated connection whose rate limit has fully recovered.
func (l *connLimiter) sweepLocked(now time.Time) {
	if now.Sub(l.lastSweep) < time.Minute {
		return
	}
	l.lastSweep = now
	for key, e := range l.entries {
		if e.unauth > 0 {
			continue
		}
		if e.limiter != nil && e.limiter.TokensAt(now) < float64(e.limiter.Burst()) {
			continue
		}
		delete(l.entries, key)
	}
}
