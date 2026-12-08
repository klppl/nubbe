package bouncer

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/internal/engineproto"
	"github.com/klppl/nubbe/internal/upstreamproxy/proxytest"
)

// The proxy is set, shown redacted, kept when the redacted value comes back,
// and cleared, the same way from the admin API and BouncerServ.
func TestAdminService_networkProxy(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatal(err)
	}
	u := srv.getUser(testUsername)

	n, err := svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{
		Name:    ptr("onion"),
		Addr:    ptr("ircs://irc.example.onion"),
		Proxy:   ptr("socks5h://tor:s3cret@127.0.0.1:9050"),
		Enabled: ptr(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(n.Proxy, "s3cret") || n.Proxy != "socks5://tor:xxxxx@127.0.0.1:9050" {
		t.Errorf("returned proxy = %q, want it normalized and redacted", n.Proxy)
	}
	stored := func() string {
		t.Helper()
		v, err := callUser(ctx, u, func(ctx context.Context, u *user) (string, error) {
			return u.getNetworkByID(n.ID).Proxy, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := stored(); got != "socks5://tor:s3cret@127.0.0.1:9050" {
		t.Errorf("stored proxy = %q", got)
	}

	// Sending the redacted value back keeps the password
	if err := svc.UpdateNetwork(ctx, testUsername, n.ID, adminapi.NetworkParams{Proxy: &n.Proxy, Nick: ptr("x")}); err != nil {
		t.Fatal(err)
	}
	if got := stored(); got != "socks5://tor:s3cret@127.0.0.1:9050" {
		t.Errorf("stored proxy after round trip = %q", got)
	}

	// BouncerServ: set, show in status, clear
	if _, err := runServiceAs(t, srv, u, "network update onion -proxy socks5://127.0.0.1:1080"); err != nil {
		t.Fatal(err)
	}
	if got := stored(); got != "socks5://127.0.0.1:1080" {
		t.Errorf("stored proxy = %q", got)
	}
	out, err := runServiceAs(t, srv, u, "network status")
	if err != nil || len(out) != 1 || !strings.Contains(out[0], "via proxy 127.0.0.1:1080") {
		t.Errorf("network status = %q, %v", out, err)
	}
	if _, err := runServiceAs(t, srv, u, `network update onion -proxy ""`); err != nil {
		t.Fatal(err)
	}
	if got := stored(); got != "" {
		t.Errorf("proxy not cleared: %q", got)
	}

	// Invalid values are refused with the same error everywhere
	for _, tc := range []struct {
		params adminapi.NetworkParams
		cmd    string
	}{
		{adminapi.NetworkParams{Proxy: ptr("http://127.0.0.1:8080")}, "network update onion -proxy http://127.0.0.1:8080"},
		{adminapi.NetworkParams{Addr: ptr("irc+unix:///run/irc.sock"), Proxy: ptr("socks5://127.0.0.1:1080")}, "network update onion -addr irc+unix:///run/irc.sock -proxy socks5://127.0.0.1:1080"},
	} {
		svcErr := svc.UpdateNetwork(ctx, testUsername, n.ID, tc.params)
		_, bsErr := runServiceAs(t, srv, u, tc.cmd)
		if !errors.Is(svcErr, adminapi.ErrInvalid) || bsErr == nil || svcErr.Error() != bsErr.Error() {
			t.Errorf("%v: admin API %v, BouncerServ %v", tc.cmd, svcErr, bsErr)
		}
	}
}

// A network with a proxy connects through it, and the proxy resolves the
// server name.
func TestUpstreamProxy_direct(t *testing.T) {
	db := createTempSqliteDB(t)
	dbUser := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, dbUser)
	defer upstream.Close()

	proxy := proxytest.New(t, "tor", "pw")
	proxy.Route("irc.example.onion:6667", upstream.Addr().String())
	network.Addr = "irc+insecure://irc.example.onion:6667"
	network.Proxy = "socks5://tor:pw@" + proxy.Addr
	if err := db.StoreNetwork(context.Background(), dbUser.ID, network); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)
	if got := proxy.Requests(); len(got) != 1 || got[0] != "irc.example.onion:6667" {
		t.Errorf("proxy requests = %v", got)
	}
}

// Through nubbe-engine, the proxy is passed in the dial options (with
// protocol version 2) and upstream-user-ip does not apply.
func TestUpstreamProxy_engine(t *testing.T) {
	env := newEngineTestEnv(t, func(env *engineTestEnv) {
		env.network.Proxy = "socks5://127.0.0.1:9050"
		if err := env.db.StoreNetwork(context.Background(), env.user.ID, env.network); err != nil {
			t.Fatal(err)
		}
	}, nil)
	defer env.srv.Shutdown()

	req := env.engine.next(t, engineproto.OpConnect)
	if req.Version != 2 || req.Dial == nil || req.Dial.Proxy != "socks5://127.0.0.1:9050" || req.Dial.LocalAddr != "" {
		t.Errorf("request = v%d %+v, want v2 with the proxy", req.Version, req.Dial)
	}
	uc := req.reply(t, &engineproto.Reply{Version: 2, OK: true})
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)
}
