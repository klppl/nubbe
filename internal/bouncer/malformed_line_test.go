package bouncer

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

// A line made only of tags used to panic irc.ParseMessage on the network
// goroutine and crash the whole process. nubbed must drop that connection
// and keep running.
func TestUpstreamTagOnlyLine(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	_, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()

	c, err := upstream.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	registerUpstreamConn(t, newNetIRCConn(c))
	if _, err := io.WriteString(c, "@a \r\n"); err != nil {
		t.Fatal(err)
	}

	// nubbed closes the connection on the malformed line.
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.Copy(io.Discard, c); err != nil {
		t.Fatalf("upstream connection not closed: %v", err)
	}
}

// network quote parses user input with the same parser: a tag-only line is
// an error, not a panic in the user goroutine.
func TestServiceNetworkQuoteTagOnly(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	n, err := svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{
		Name: ptr("testnet"),
		Addr: ptr("irc+insecure://" + ln.Addr().String()),
	})
	if err != nil {
		t.Fatal(err)
	}
	uc := mustAccept(t, ln)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	waitNetwork(t, svc, testUsername, n.ID, func(ns *adminapi.NetworkStatus) bool {
		return ns.State == adminapi.Connected
	})

	_, err = runServiceAs(t, srv, srv.getUser(testUsername), `network quote testnet "@a "`)
	if err == nil || !strings.Contains(err.Error(), "failed to parse command") {
		t.Fatalf("network quote of a tag-only line: err = %v", err)
	}
	// The user goroutine is still alive.
	if _, err := runServiceAs(t, srv, srv.getUser(testUsername), "network status"); err != nil {
		t.Fatalf("network status after quote: %v", err)
	}
}
