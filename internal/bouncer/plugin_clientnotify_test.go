package bouncer

import (
	"context"
	"net"
	"strings"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/plugin"
	_ "github.com/klppl/nubbe/plugins/clientnotify"
)

type fixedAddrConn struct {
	net.Conn
	remote net.Addr
}

func (c *fixedAddrConn) RemoteAddr() net.Addr {
	return c.remote
}

func createTestDownstreamWithIP(t *testing.T, srv *Server, ip string) ircConn {
	t.Helper()
	c1, c2 := net.Pipe()
	wrapped := &fixedAddrConn{
		Conn:   c1,
		remote: &net.TCPAddr{IP: net.ParseIP(ip), Port: 42424},
	}
	go srv.serveConn(newNetIRCConn(wrapped))
	return newNetIRCConn(c2)
}

func TestServer_pluginClientNotify(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	net1, upstream1 := createTestUpstream(t, db, user)
	defer upstream1.Close()

	ln2, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatalf("listen net2: %v", err)
	}
	defer ln2.Close()
	net2 := database.NewNetwork("irc+insecure://" + ln2.Addr().String())
	net2.Name = "testnet2"
	if err := db.StoreNetwork(context.Background(), user.ID, net2); err != nil {
		t.Fatalf("StoreNetwork(net2): %v", err)
	}

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)

	mgr, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: "clientnotify"},
	}, plugin.Options{Logger: srv.Logger.With("component", "plugin")})
	if err != nil {
		t.Fatalf("NewManager(clientnotify): %v", err)
	}
	srv.SetPlugins(mgr)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	defer srv.Shutdown()

	uc1 := mustAccept(t, upstream1)
	defer uc1.Close()
	registerUpstreamConn(t, uc1)
	roundtrip(t, uc1)

	uc2 := mustAccept(t, ln2)
	defer uc2.Close()
	registerUpstreamConn(t, uc2)
	roundtrip(t, uc2)

	// Client 1 connects to net1 from 203.0.113.10 (only client -> no connect notice).
	dc1 := createTestDownstreamWithIP(t, srv, "203.0.113.10")
	defer dc1.Close()
	registerDownstreamConn(t, dc1, net1)
	for _, m := range roundtrip(t, dc1) {
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == serviceNick && strings.Contains(m.Params[1], "client connected") {
			t.Fatalf("unexpected connect notice on first client: %v", m)
		}
	}

	// Client 2 connects to net2 from a NEW IP 198.51.100.20:
	// Client 1 (on net1) must receive the BouncerServ NOTICE; Client 2 (only client on net2) must not.
	dc2 := createTestDownstreamWithIP(t, srv, "198.51.100.20")
	defer dc2.Close()
	registerDownstreamConn(t, dc2, net2)
	for _, m := range roundtrip(t, dc2) {
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == serviceNick && strings.Contains(m.Params[1], "client connected") {
			t.Fatalf("connecting client on net2 should not receive its own connect notice: %v", m)
		}
	}

	var dc1Notices []string
	for _, m := range roundtrip(t, dc1) {
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == serviceNick && len(m.Params) >= 2 {
			dc1Notices = append(dc1Notices, m.Params[1])
		}
	}
	wantNotice := "client connected from 198.51.100.20 (network testnet2)"
	if len(dc1Notices) != 1 || dc1Notices[0] != wantNotice {
		t.Fatalf("dc1 notices = %q, want [%q]", dc1Notices, wantNotice)
	}

	// Client 3 connects from already-known IP 203.0.113.10: new-ip-only=true -> no notice on dc1.
	dc3 := createTestDownstreamWithIP(t, srv, "203.0.113.10")
	defer dc3.Close()
	registerDownstreamConn(t, dc3, net2)
	roundtrip(t, dc3)
	for _, m := range roundtrip(t, dc1) {
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == serviceNick && strings.Contains(m.Params[1], "client connected") {
			t.Fatalf("unexpected notice for already-known IP: %v", m)
		}
	}

	// Client 4 connects to the SAME network as dc1 (net1) from a brand-new IP:
	// dc1 must receive the notice, and dc4 itself must NOT receive its own connect notice.
	dc4 := createTestDownstreamWithIP(t, srv, "198.51.100.44")
	defer dc4.Close()
	registerDownstreamConn(t, dc4, net1)
	for _, m := range roundtrip(t, dc4) {
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == serviceNick && strings.Contains(m.Params[1], "198.51.100.44") {
			t.Fatalf("newly connected client on same network received its own connect notice: %v", m)
		}
	}
	var dc1SameNetNotices []string
	for _, m := range roundtrip(t, dc1) {
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == serviceNick && len(m.Params) >= 2 && strings.Contains(m.Params[1], "198.51.100.44") {
			dc1SameNetNotices = append(dc1SameNetNotices, m.Params[1])
		}
	}
	wantSameNet := "client connected from 198.51.100.44 (network " + net1.GetName() + ")"
	if len(dc1SameNetNotices) != 1 || dc1SameNetNotices[0] != wantSameNet {
		t.Fatalf("dc1 same-network notices = %q, want [%q]", dc1SameNetNotices, wantSameNet)
	}

	sendService := func(cmd string) string {
		dc1.WriteMessage(&irc.Message{
			Command: "PRIVMSG",
			Params:  []string{serviceNick, cmd},
		})
		var lines []string
		for _, m := range roundtrip(t, dc1) {
			if m.Command == "PRIVMSG" && m.Prefix != nil && m.Prefix.Name == serviceNick && len(m.Params) >= 2 {
				lines = append(lines, m.Params[1])
			}
		}
		return strings.Join(lines, "\n")
	}

	// Verify persistence across DB cache reload and BouncerServ list/clear commands.
	srv.pluginData.invalidate(testUsername)
	listOut := sendService("clientnotify list")
	if !strings.Contains(listOut, "198.51.100.20") || !strings.Contains(listOut, "203.0.113.10") {
		t.Fatalf("clientnotify list after reload = %q, want both IPs", listOut)
	}

	clearOut := sendService("clientnotify clear")
	if !strings.Contains(clearOut, "cleared") {
		t.Fatalf("clientnotify clear = %q", clearOut)
	}
	listAfterClear := sendService("clientnotify list")
	if !strings.Contains(listAfterClear, "no known client IPs") {
		t.Fatalf("clientnotify list after clear = %q", listAfterClear)
	}
}
