package bouncer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
)

func ptr[T any](v T) *T { return &v }

func startAdminTestServer(t *testing.T) (*Server, adminapi.Service) {
	t.Helper()
	db := createTempSqliteDB(t)
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	t.Cleanup(srv.Shutdown)
	return srv, srv.AdminService()
}

// waitNetwork polls the network status until cond returns true.
func waitNetwork(t *testing.T, svc adminapi.Service, username string, id int64, cond func(*adminapi.NetworkStatus) bool) *adminapi.NetworkStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		ns, err := svc.GetNetwork(context.Background(), username, id)
		if err != nil {
			t.Fatalf("GetNetwork: %v", err)
		}
		if cond(ns) {
			return ns
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for network condition, last status: %+v", ns)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAdminService_lifecycle(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	u, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if !u.Enabled || u.Admin || u.MaxNetworks != -1 {
		t.Errorf("unexpected defaults: %+v", u)
	}
	if u.CreatedAt.IsZero() {
		t.Errorf("CreatedAt not set")
	}
	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr("x")}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("duplicate CreateUser: want ErrInvalid, got %v", err)
	}
	if _, err := svc.CreateUser(ctx, "bad/name", adminapi.UserParams{Password: ptr("x")}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("invalid username: want ErrInvalid, got %v", err)
	}
	if _, err := svc.CreateUser(ctx, "nopass", adminapi.UserParams{}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("missing password: want ErrInvalid, got %v", err)
	}

	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatalf("failed to create TCP listener: %v", err)
	}
	defer ln.Close()

	n, err := svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{
		Name:            ptr("testnet"),
		Addr:            ptr("irc+insecure://" + ln.Addr().String()),
		ConnectCommands: ptr([]string{"PRIVMSG NickServ :IDENTIFY x", "  "}),
	})
	if err != nil {
		t.Fatalf("CreateNetwork: %v", err)
	}
	if n.ID == 0 || n.Name != "testnet" || !n.Enabled || !n.AutoAway || !n.HasConnectCommands {
		t.Errorf("unexpected network: %+v", n)
	}

	uc := mustAccept(t, ln)
	registerUpstreamConn(t, uc)
	expectMessage(t, uc, "AWAY")    // auto-away on connect with no clients
	expectMessage(t, uc, "PRIVMSG") // connect command

	ns := waitNetwork(t, svc, testUsername, n.ID, func(ns *adminapi.NetworkStatus) bool {
		return ns.State == adminapi.Connected
	})
	if ns.ConnectedSince.IsZero() {
		t.Errorf("ConnectedSince not set")
	}

	st, err := svc.ServerStatus(ctx)
	if err != nil {
		t.Fatalf("ServerStatus: %v", err)
	}
	if st.Users != 1 || st.Upstreams != 1 || st.Version == "" || st.StartedAt.IsZero() {
		t.Errorf("unexpected server status: %+v", st)
	}

	// Rename: the bouncer reconnects
	if err := svc.UpdateNetwork(ctx, testUsername, n.ID, adminapi.NetworkParams{Name: ptr("renamed")}); err != nil {
		t.Fatalf("UpdateNetwork: %v", err)
	}
	uc.Close()
	uc = mustAccept(t, ln)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	ns = waitNetwork(t, svc, testUsername, n.ID, func(ns *adminapi.NetworkStatus) bool {
		return ns.State == adminapi.Connected
	})
	if ns.Name != "renamed" || !ns.HasConnectCommands {
		t.Errorf("unexpected network after update: %+v", ns)
	}

	// Disable
	if err := svc.UpdateNetwork(ctx, testUsername, n.ID, adminapi.NetworkParams{Enabled: ptr(false)}); err != nil {
		t.Fatalf("UpdateNetwork: %v", err)
	}
	waitNetwork(t, svc, testUsername, n.ID, func(ns *adminapi.NetworkStatus) bool {
		return ns.State == adminapi.Disabled
	})

	if err := svc.UpdateNetwork(ctx, testUsername, 12345, adminapi.NetworkParams{}); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("UpdateNetwork unknown ID: want ErrNotFound, got %v", err)
	}
	if err := svc.UpdateNetwork(ctx, testUsername, n.ID, adminapi.NetworkParams{Addr: ptr("bogus://x")}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("UpdateNetwork bad addr: want ErrInvalid, got %v", err)
	}

	// Max networks: one enabled network allowed, the existing one is disabled
	if err := svc.UpdateUser(ctx, testUsername, adminapi.UserParams{MaxNetworks: ptr(1)}); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	if err := svc.UpdateNetwork(ctx, testUsername, n.ID, adminapi.NetworkParams{Enabled: ptr(true)}); err != nil {
		t.Fatalf("re-enabling network: %v", err)
	}
	_, err = svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{Name: ptr("second"), Addr: ptr("ircs://irc.example.invalid")})
	if !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("CreateNetwork past limit: want ErrInvalid, got %v", err)
	}

	// Upstream insecure policy
	cfg := *srv.Config()
	cfg.UpstreamInsecure = config.UpstreamInsecureDeny
	srv.SetConfig(&cfg)
	_, err = svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{
		Name:    ptr("plain"),
		Addr:    ptr("irc+insecure://irc.example.invalid"),
		Enabled: ptr(false),
	})
	if !errors.Is(err, adminapi.ErrForbidden) {
		t.Errorf("CreateNetwork against policy: want ErrForbidden, got %v", err)
	}

	if err := svc.DeleteNetwork(ctx, testUsername, n.ID); err != nil {
		t.Fatalf("DeleteNetwork: %v", err)
	}
	if _, err := svc.GetNetwork(ctx, testUsername, n.ID); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("GetNetwork after delete: want ErrNotFound, got %v", err)
	}
	if err := svc.DeleteNetwork(ctx, testUsername, n.ID); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("DeleteNetwork twice: want ErrNotFound, got %v", err)
	}
	nets, err := svc.ListNetworks(ctx, testUsername)
	if err != nil || len(nets) != 0 {
		t.Errorf("ListNetworks after delete: %v, %v", nets, err)
	}

	if err := svc.DeleteUser(ctx, testUsername); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, err := svc.GetUser(ctx, testUsername); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("GetUser after delete: want ErrNotFound, got %v", err)
	}
	if err := svc.DeleteUser(ctx, testUsername); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("DeleteUser twice: want ErrNotFound, got %v", err)
	}
}

func TestAdminService_downstreamCount(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, &database.Network{})

	deadline := time.Now().Add(5 * time.Second)
	for {
		us, err := svc.GetUser(ctx, testUsername)
		if err != nil {
			t.Fatalf("GetUser: %v", err)
		}
		if us.DownstreamCount == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("want 1 downstream, got %v", us.DownstreamCount)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAdminService_authenticate(t *testing.T) {
	_, svc := startAdminTestServer(t)
	ctx := context.Background()

	if _, err := svc.CreateUser(ctx, "admin", adminapi.UserParams{Password: ptr("secret"), Admin: ptr(true)}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	// A second admin, so disabling "admin" below isn't refused as the last one.
	if _, err := svc.CreateUser(ctx, "admin2", adminapi.UserParams{Password: ptr("secret2"), Admin: ptr(true)}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	u, err := svc.Authenticate(ctx, "admin", "secret")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if u.Username != "admin" || !u.Admin {
		t.Errorf("unexpected user: %+v", u)
	}

	for _, tc := range []struct{ name, username, password string }{
		{"wrong password", "admin", "wrong"},
		{"unknown user", "nobody", "secret"},
		{"empty password", "admin", ""},
	} {
		if _, err := svc.Authenticate(ctx, tc.username, tc.password); err != adminapi.ErrUnauthorized {
			t.Errorf("%v: want ErrUnauthorized, got %v", tc.name, err)
		}
	}

	if err := svc.UpdateUser(ctx, "admin", adminapi.UserParams{Enabled: ptr(false)}); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	if _, err := svc.Authenticate(ctx, "admin", "secret"); err != adminapi.ErrUnauthorized {
		t.Errorf("disabled user: want ErrUnauthorized, got %v", err)
	}

	// Password change applies immediately
	if err := svc.UpdateUser(ctx, "admin", adminapi.UserParams{Enabled: ptr(true), Password: ptr("new")}); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	if _, err := svc.Authenticate(ctx, "admin", "secret"); err != adminapi.ErrUnauthorized {
		t.Errorf("old password: want ErrUnauthorized, got %v", err)
	}
	if _, err := svc.Authenticate(ctx, "admin", "new"); err != nil {
		t.Errorf("new password: %v", err)
	}
}

func TestAdminService_dbOnlyUser(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	// Stored after Start: exists in the DB but isn't loaded by the bouncer
	record := database.NewUser("offline")
	record.Enabled = false
	if err := record.SetPassword("pw"); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.StoreUser(ctx, record); err != nil {
		t.Fatal(err)
	}
	netRecord := database.NewNetwork("ircs://irc.example.invalid")
	if err := srv.db.StoreNetwork(ctx, record.ID, netRecord); err != nil {
		t.Fatal(err)
	}

	us, err := svc.GetUser(ctx, "offline")
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if us.Enabled || len(us.Networks) != 1 || us.Networks[0].State != adminapi.Disabled {
		t.Errorf("unexpected status: %+v", us)
	}

	users, err := svc.ListUsers(ctx)
	if err != nil || len(users) != 1 {
		t.Fatalf("ListUsers: %v, %v", users, err)
	}

	if err := svc.UpdateUser(ctx, "offline", adminapi.UserParams{Nick: ptr("nick")}); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	if us, _ := svc.GetUser(ctx, "offline"); us.Nick != "nick" {
		t.Errorf("nick not updated: %+v", us)
	}

	if _, err := svc.CreateNetwork(ctx, "offline", adminapi.NetworkParams{Addr: ptr("ircs://x.invalid")}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("CreateNetwork on offline user: want ErrInvalid, got %v", err)
	}
	if _, err := svc.Authenticate(ctx, "offline", "pw"); err != adminapi.ErrUnauthorized {
		t.Errorf("disabled user login: want ErrUnauthorized, got %v", err)
	}

	if err := svc.DeleteUser(ctx, "offline"); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, err := svc.GetUser(ctx, "offline"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
}

func TestAdminService_concurrentListUsers(t *testing.T) {
	_, svc := startAdminTestServer(t)
	ctx := context.Background()

	const numUsers = 4
	for i := 0; i < numUsers; i++ {
		name := fmt.Sprintf("user%d", i)
		if _, err := svc.CreateUser(ctx, name, adminapi.UserParams{Password: ptr("pw")}); err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				users, err := svc.ListUsers(ctx)
				if err != nil {
					errCh <- err
					return
				}
				if len(users) < numUsers {
					errCh <- fmt.Errorf("want at least %v users, got %v", numUsers, len(users))
					return
				}
			}
		}()
	}
	// Mutate users concurrently
	for i := 0; i < numUsers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("user%d", i)
			for j := 0; j < 10; j++ {
				if err := svc.UpdateUser(ctx, name, adminapi.UserParams{Realname: ptr(fmt.Sprintf("r%d", j))}); err != nil {
					errCh <- err
					return
				}
				n, err := svc.CreateNetwork(ctx, name, adminapi.NetworkParams{
					Name:    ptr(fmt.Sprintf("net%d", j)),
					Addr:    ptr("ircs://irc.example.invalid"),
					Enabled: ptr(false),
				})
				if err != nil {
					errCh <- err
					return
				}
				if err := svc.DeleteNetwork(ctx, name, n.ID); err != nil {
					errCh <- err
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
}

func TestAdminService_recentLogs(t *testing.T) {
	_, svc := startAdminTestServer(t)
	recs, err := svc.RecentLogs(context.Background(), 10, 0)
	if err != nil || recs == nil {
		t.Errorf("RecentLogs without logging pipeline: %v, %v", recs, err)
	}
}

func TestCallUser_stoppedUser(t *testing.T) {
	srv, _ := startAdminTestServer(t)
	ctx := context.Background()

	u, err := srv.createUser(ctx, database.NewUser("gone"))
	if err != nil {
		t.Fatal(err)
	}
	if err := u.stop(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = callUser(ctx, u, func(ctx context.Context, u *user) (int, error) { return 1, nil })
	if !errors.Is(err, errUserNotRunning) {
		t.Errorf("want errUserNotRunning, got %v", err)
	}
}

func TestAdminService_lastAdmin(t *testing.T) {
	_, svc := startAdminTestServer(t)
	ctx := context.Background()

	if _, err := svc.CreateUser(ctx, "root", adminapi.UserParams{Password: ptr("secret"), Admin: ptr(true)}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := svc.CreateUser(ctx, "bob", adminapi.UserParams{Password: ptr("secret")}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	for name, fn := range map[string]func() error{
		"demote":  func() error { return svc.UpdateUser(ctx, "root", adminapi.UserParams{Admin: ptr(false)}) },
		"disable": func() error { return svc.UpdateUser(ctx, "root", adminapi.UserParams{Enabled: ptr(false)}) },
		"delete":  func() error { return svc.DeleteUser(ctx, "root") },
	} {
		if err := fn(); !errors.Is(err, adminapi.ErrInvalid) {
			t.Errorf("%v last admin: want ErrInvalid, got %v", name, err)
		}
	}

	// Non-admins are unaffected.
	if err := svc.UpdateUser(ctx, "bob", adminapi.UserParams{Enabled: ptr(false)}); err != nil {
		t.Errorf("disable non-admin: %v", err)
	}

	// With a second admin, the first one can be demoted.
	if err := svc.UpdateUser(ctx, "bob", adminapi.UserParams{Admin: ptr(true), Enabled: ptr(true)}); err != nil {
		t.Fatalf("promote bob: %v", err)
	}
	if err := svc.UpdateUser(ctx, "root", adminapi.UserParams{Admin: ptr(false)}); err != nil {
		t.Errorf("demote with another admin: %v", err)
	}
}

func TestAdminServiceConcurrentLastAdminRemovals(t *testing.T) {
	for _, action := range []string{"demote", "disable", "delete"} {
		t.Run(action, func(t *testing.T) {
			srv, svc := startAdminTestServer(t)
			ctx := context.Background()
			for _, name := range []string{"alice", "bob"} {
				if _, err := svc.CreateUser(ctx, name, adminapi.UserParams{DisablePassword: true, Admin: ptr(true)}); err != nil {
					t.Fatal(err)
				}
			}

			// Pause Alice's actor so the first operation reaches its queued
			// mutation or stop request while Bob's actor remains available.
			alice := srv.getUser("alice")
			entered := make(chan struct{})
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			alice.events <- eventUserCall{fn: func(context.Context, *user) {
				close(entered)
				<-release
			}}
			<-entered
			first := make(chan error, 1)
			go func() {
				switch action {
				case "demote":
					first <- svc.UpdateUser(ctx, "alice", adminapi.UserParams{Admin: ptr(false)})
				case "disable":
					first <- svc.UpdateUser(ctx, "alice", adminapi.UserParams{Enabled: ptr(false)})
				case "delete":
					first <- svc.DeleteUser(ctx, "alice")
				}
			}()
			deadline := time.Now().Add(2 * time.Second)
			for len(alice.events) == 0 {
				if time.Now().After(deadline) {
					t.Fatal("Alice's operation did not reach her actor")
				}
				time.Sleep(time.Millisecond)
			}
			secondErr := svc.UpdateUser(ctx, "bob", adminapi.UserParams{Admin: ptr(false)})
			unblock()
			firstErr := <-first
			if !((firstErr == nil && errors.Is(secondErr, adminapi.ErrInvalid)) ||
				(secondErr == nil && errors.Is(firstErr, adminapi.ErrInvalid))) {
				t.Fatalf("want one successful removal and one guard failure, got %v and %v", firstErr, secondErr)
			}
			users, err := srv.db.ListUsers(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var admins int
			for _, u := range users {
				if u.Admin && u.Enabled {
					admins++
				}
			}
			if admins != 1 {
				t.Fatalf("enabled administrators = %d, want 1", admins)
			}
		})
	}
}

// A network that is still registering must not count as a connected upstream.
func TestAdminService_upstreamsExcludeConnecting(t *testing.T) {
	_, svc := startAdminTestServer(t)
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
		Name: ptr("slow"),
		Addr: ptr("irc+insecure://" + ln.Addr().String()),
	})
	if err != nil {
		t.Fatalf("CreateNetwork: %v", err)
	}

	// Accept the TCP connection but never complete IRC registration.
	uc := mustAccept(t, ln)
	defer uc.Close()

	ns, err := svc.GetNetwork(ctx, testUsername, n.ID)
	if err != nil {
		t.Fatalf("GetNetwork: %v", err)
	}
	if ns.State != adminapi.Connecting {
		t.Fatalf("state = %v, want connecting", ns.State)
	}
	st, err := svc.ServerStatus(ctx)
	if err != nil {
		t.Fatalf("ServerStatus: %v", err)
	}
	if st.Upstreams != 0 {
		t.Errorf("Upstreams = %d, want 0 while registering", st.Upstreams)
	}
}

func TestUserUpdatesPreservePasswordReset(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := t.Context()
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: ptr("old")}); err != nil {
		t.Fatal(err)
	}
	record, err := srv.db.GetUser(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := record.SetPassword("new"); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.StoreUser(ctx, record); err != nil {
		t.Fatal(err)
	}
	u := srv.getUser("alice")
	if _, err := adminCall(ctx, &adminService{srv: srv}, u, func(ctx context.Context, u *user) (struct{}, error) {
		u.bumpDownstreamInteractionTime(ctx)
		return struct{}{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		got, err := srv.db.GetUser(ctx, "alice")
		if err != nil {
			t.Fatal(err)
		}
		if got.Password != record.Password || got.DownstreamInteractedAt.IsZero() {
			t.Fatal("account update lost the reset password or interaction timestamp")
		}
	}
	check()
	if err := svc.UpdateUser(ctx, "alice", adminapi.UserParams{Nick: ptr("new-nick")}); err != nil {
		t.Fatal(err)
	}
	check()
}
