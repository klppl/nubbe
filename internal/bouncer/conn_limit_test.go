package bouncer

import (
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"
)

func tcpAddr(s string) net.Addr {
	return &net.TCPAddr{IP: net.ParseIP(s), Port: 1234}
}

func TestConnLimiterUnauth(t *testing.T) {
	l := newConnLimiter()
	a := tcpAddr("192.0.2.1")

	r1, ok1 := l.acquire(a, 2, 0)
	_, ok2 := l.acquire(a, 2, 0)
	if !ok1 || !ok2 {
		t.Fatal("first two connections refused")
	}
	if _, ok := l.acquire(a, 2, 0); ok {
		t.Fatal("third concurrent connection admitted")
	}
	if _, ok := l.acquire(tcpAddr("192.0.2.2"), 2, 0); !ok {
		t.Fatal("another address refused")
	}
	r1()
	r1() // idempotent
	if _, ok := l.acquire(a, 2, 0); !ok {
		t.Fatal("connection refused after a release")
	}
	if _, ok := l.acquire(a, 2, 0); ok {
		t.Fatal("double release freed two slots")
	}
	if _, ok := l.acquire(a, 0, 0); !ok {
		t.Fatal("refused with limits disabled")
	}
}

func TestConnLimiterIPv6Prefix(t *testing.T) {
	l := newConnLimiter()
	if _, ok := l.acquire(tcpAddr("2001:db8:1:2::1"), 1, 0); !ok {
		t.Fatal("first connection refused")
	}
	if _, ok := l.acquire(tcpAddr("2001:db8:1:2:ffff::9"), 1, 0); ok {
		t.Fatal("same /64 admitted past the limit")
	}
	if _, ok := l.acquire(tcpAddr("2001:db8:1:3::1"), 1, 0); !ok {
		t.Fatal("other /64 refused")
	}
	// IPv4-mapped addresses count as IPv4
	if _, ok := l.acquire(tcpAddr("::ffff:192.0.2.7"), 1, 0); !ok {
		t.Fatal("mapped IPv4 refused")
	}
	if _, ok := l.acquire(tcpAddr("192.0.2.7"), 1, 0); ok {
		t.Fatal("IPv4 and its mapped form counted apart")
	}
	// Not IP: not limited
	for i := 0; i < 3; i++ {
		if _, ok := l.acquire(&net.UnixAddr{Name: "/run/x", Net: "unix"}, 1, 1); !ok {
			t.Fatal("Unix socket connection refused")
		}
	}
}

func TestConnLimiterRate(t *testing.T) {
	l := newConnLimiter()
	now := time.Unix(1_000_000, 0)
	l.now = func() time.Time { return now }
	a := tcpAddr("198.51.100.1")

	for i := 0; i < 3; i++ {
		release, ok := l.acquire(a, 0, 3)
		if !ok {
			t.Fatalf("connection %d refused within the burst", i)
		}
		release() // registered: the rate still counts it
	}
	if _, ok := l.acquire(a, 0, 3); ok {
		t.Fatal("fourth connection in a minute admitted")
	}
	now = now.Add(20 * time.Second) // one token back at 3/min
	release, ok := l.acquire(a, 0, 3)
	if !ok {
		t.Fatal("refused after the rate recovered")
	}
	release()

	// Idle entries are swept once fully recovered
	now = now.Add(10 * time.Minute)
	l.acquire(tcpAddr("198.51.100.2"), 0, 3)
	if _, ok := l.entries[mustKey(t, a)]; ok {
		t.Error("idle entry not swept")
	}
}

func mustKey(t *testing.T, a net.Addr) netip.Addr {
	t.Helper()
	k, ok := connLimitKey(a)
	if !ok {
		t.Fatal("no key")
	}
	return k
}

// addrConn reports a fixed remote address, as a TCP client would.
type addrConn struct {
	net.Conn
	addr net.Addr
}

func (c addrConn) RemoteAddr() net.Addr { return c.addr }

func dialFrom(srv *Server, addr string) ircConn {
	c1, c2 := net.Pipe()
	go srv.serveConn(newNetIRCConn(addrConn{c1, tcpAddr(addr)}))
	return newNetIRCConn(c2)
}

// Clients from one address are refused past max-unauth-conns-per-ip until
// one of them registers.
func TestServeConnUnauthLimit(t *testing.T) {
	db := createTempSqliteDB(t)
	record := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, record)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	cfg := *srv.Config()
	cfg.MaxUnauthConnsPerIP = 2
	cfg.MaxConnRatePerIP = 0
	srv.SetConfig(&cfg)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	defer srv.Shutdown()

	const ip = "203.0.113.5"
	var conns []ircConn
	for i := 0; i < 2; i++ {
		c := dialFrom(srv, ip)
		defer c.Close()
		conns = append(conns, c)
	}
	// Make sure both are being served before the third arrives
	for _, c := range conns {
		c.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"LS", "302"}})
		expectMessage(t, c, "CAP")
	}

	refused := dialFrom(srv, ip)
	defer refused.Close()
	refused.SetReadDeadline(time.Now().Add(5 * time.Second))
	msg := expectMessage(t, refused, "ERROR")
	if len(msg.Params) == 0 || !strings.Contains(msg.Params[0], "Too many connections") {
		t.Errorf("want a too many connections ERROR, got: %v", msg)
	}

	other := dialFrom(srv, "203.0.113.6")
	defer other.Close()
	registerDownstreamConn(t, other, network)

	// Registering frees the slot
	c := conns[0]
	c.WriteMessage(&irc.Message{Command: "PASS", Params: []string{testPassword}})
	c.WriteMessage(&irc.Message{Command: "NICK", Params: []string{testUsername}})
	c.WriteMessage(&irc.Message{Command: "USER", Params: []string{testUsername + "/" + network.Name, "0", "*", testUsername}})
	c.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"END"}})
	readAllUntil(t, c, "001", func(msg *irc.Message) bool { return msg.Command == irc.RPL_WELCOME })
	again := dialFrom(srv, ip)
	defer again.Close()
	registerDownstreamConn(t, again, network)
}
