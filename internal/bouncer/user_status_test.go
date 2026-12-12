package bouncer

import (
	"context"
	"net"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
)

// TestAdminService_statusWhileUserBusy checks that status pages read the
// published snapshot instead of waiting for a blocked user goroutine, and
// that the snapshot follows channel joins.
func TestAdminService_statusWhileUserBusy(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatalf("failed to create TCP listener: %v", err)
	}
	defer ln.Close()
	n, err := svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{
		Name: ptr("testnet"),
		Addr: ptr("irc+insecure://" + ln.Addr().String()),
	})
	if err != nil {
		t.Fatalf("CreateNetwork: %v", err)
	}
	uc := mustAccept(t, ln)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	waitNetwork(t, svc, testUsername, n.ID, func(ns *adminapi.NetworkStatus) bool {
		return ns.State == adminapi.Connected
	})

	// A JOIN echoed by the upstream is an upstream message: the snapshot
	// must pick up the new channel count.
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: testUsername, User: "u", Host: "h"},
		Command: "JOIN",
		Params:  []string{"#test"},
	})
	waitNetwork(t, svc, testUsername, n.ID, func(ns *adminapi.NetworkStatus) bool {
		return ns.Channels == 1
	})

	// Block the user goroutine.
	u := srv.getUser(testUsername)
	release := make(chan struct{})
	blocked := make(chan struct{})
	go callUser(ctx, u, func(ctx context.Context, u *user) (struct{}, error) {
		close(blocked)
		<-release
		return struct{}{}, nil
	})
	<-blocked
	defer close(release)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	users, err := svc.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers while busy: %v", err)
	}
	if len(users) != 1 || len(users[0].Networks) != 1 {
		t.Fatalf("ListUsers = %+v", users)
	}
	if ns := users[0].Networks[0]; ns.State != adminapi.Connected || ns.Channels != 1 {
		t.Errorf("network status while busy = %v with %d channels, want connected with 1", ns.State, ns.Channels)
	}
	st, err := svc.ServerStatus(ctx)
	if err != nil {
		t.Fatalf("ServerStatus while busy: %v", err)
	}
	if st.Upstreams != 1 {
		t.Errorf("Upstreams while busy = %d, want 1", st.Upstreams)
	}

	// Returned statuses are copies.
	users[0].Networks[0].Name = "changed"
	if again, err := svc.ListUsers(ctx); err != nil || again[0].Networks[0].Name != "testnet" {
		t.Errorf("snapshot was modified through a returned status: %+v, %v", again, err)
	}
}
