package bouncer

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/internal/engineproto"
	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/plugin"
)

type testOpsPlugin struct {
	panicOnMsg bool
}

func (p *testOpsPlugin) Name() string { return "test-ops-plugin" }

func (p *testOpsPlugin) OnUpstreamMessage(_ context.Context, _ *plugin.MessageEvent) plugin.Verdict {
	if p.panicOnMsg {
		panic("boom")
	}
	return plugin.Continue
}

func (p *testOpsPlugin) Commands() []plugin.Command {
	return []plugin.Command{
		{
			Name:    "ops ping",
			Desc:    "ping",
			Handler: func(context.Context, *plugin.CommandContext, []string) error { return nil },
		},
	}
}

func TestAdminServiceOps_ServerInfo(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	cfg := *srv.Config()
	cfg.Hostname = "bouncer.example.org"
	cfg.Title = "Example Bouncer"
	cfg.MaxUserNetworks = 7
	cfg.MOTD = "Welcome!"
	cfg.UpstreamInsecure = config.UpstreamInsecureAdminOnly
	cfg.MsgStore = config.MsgStore{Driver: msgstore.DriverFS, Source: "/var/secret/path"}
	srv.SetConfig(&cfg)
	srv.SetListeners([]string{
		"ircs://:6697",
		"http+admin://user:secretpass@127.0.0.1:8080",
	})

	info, err := svc.ServerInfo(ctx)
	if err != nil {
		t.Fatalf("ServerInfo: %v", err)
	}
	if info.Hostname != "bouncer.example.org" {
		t.Errorf("Hostname = %q", info.Hostname)
	}
	if info.Title != "Example Bouncer" {
		t.Errorf("Title = %q", info.Title)
	}
	if info.MaxUserNetworks != 7 {
		t.Errorf("MaxUserNetworks = %d", info.MaxUserNetworks)
	}
	if info.MOTD != "Welcome!" {
		t.Errorf("MOTD = %q", info.MOTD)
	}
	if info.UpstreamTLSPolicy != "admin-only" {
		t.Errorf("UpstreamTLSPolicy = %q", info.UpstreamTLSPolicy)
	}
	if info.DatabaseDriver != "sqlite3" {
		t.Errorf("DatabaseDriver = %q, want sqlite3", info.DatabaseDriver)
	}
	if info.MessageStore != "fs" {
		t.Errorf("MessageStore = %q, want fs (never source path)", info.MessageStore)
	}
	wantListeners := []string{"ircs://:6697", "http+admin://127.0.0.1:8080"}
	if !slices.Equal(info.Listeners, wantListeners) {
		t.Errorf("Listeners = %v, want %v", info.Listeners, wantListeners)
	}
	for _, l := range info.Listeners {
		if strings.Contains(l, "secretpass") {
			t.Errorf("listener leaked password: %q", l)
		}
	}
	if info.Engine != nil {
		t.Errorf("Engine = %+v, want nil when upstream-engine is unset", info.Engine)
	}
}

func TestAdminServiceOps_ServerInfoEngine(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	aliceRec, err := srv.db.GetUser(ctx, "alice")
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	netLibera, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{
		Name:    ptr("Libera"),
		Addr:    ptr("ircs://irc.libera.chat:6697"),
		Enabled: ptr(false),
	})
	if err != nil {
		t.Fatalf("CreateNetwork Libera: %v", err)
	}
	netOFTC, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{
		Name:    ptr("OFTC"),
		Addr:    ptr("ircs://irc.oftc.net:6697"),
		Enabled: ptr(false),
	})
	if err != nil {
		t.Fatalf("CreateNetwork OFTC: %v", err)
	}

	// Unreachable socket reports Engine.Reachable=false without failing ServerInfo.
	missingSock := filepath.Join(t.TempDir(), "missing.sock")
	cfg := *srv.Config()
	cfg.UpstreamEngine = missingSock
	srv.SetConfig(&cfg)

	info, err := svc.ServerInfo(ctx)
	if err != nil {
		t.Fatalf("ServerInfo with missing engine: %v", err)
	}
	if info.Engine == nil || info.Engine.Socket != missingSock || info.Engine.Reachable || info.Engine.Error == "" {
		t.Fatalf("unexpected unreachable engine info: %+v", info.Engine)
	}

	// Start a fake engine Unix socket server answering OpList.
	// Use /tmp so the socket path stays under macOS's 104-byte sun_path limit.
	sockDir, err := os.MkdirTemp("/tmp", "nubbe-eng-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "e.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("net.Listen unix: %v", err)
	}
	t.Cleanup(func() { ln.Close() })

	connAt := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	detachAt := time.Date(2026, 6, 1, 11, 30, 0, 0, time.UTC)
	fakeSessions := []engineproto.SessionInfo{
		{
			Session:     "u999/n999",
			Addr:        "irc.orphan.example:6697",
			Nick:        "ghost",
			Attached:    false,
			ConnectedAt: connAt,
			DetachedAt:  &detachAt,
			Channels:    1,
			Buffered:    5,
		},
		{
			Session:     engineproto.SessionID(aliceRec.ID, netOFTC.ID),
			Addr:        "irc.oftc.net:6697",
			Nick:        "alice_",
			Attached:    false,
			ConnectedAt: connAt,
			DetachedAt:  &detachAt,
			Channels:    2,
			Buffered:    42,
			Gap:         true,
		},
		{
			Session:     engineproto.SessionID(aliceRec.ID, netLibera.ID),
			Addr:        "irc.libera.chat:6697",
			Nick:        "alice",
			Attached:    true,
			ConnectedAt: connAt,
			Channels:    4,
		},
	}

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				req, err := engineproto.ReadRequest(bufio.NewReader(conn))
				if err != nil {
					return
				}
				if req.Op != engineproto.OpList {
					_ = engineproto.WriteReply(conn, &engineproto.Reply{
						OK:    false,
						Code:  engineproto.CodeBadRequest,
						Error: "unexpected op",
					})
					return
				}
				_ = engineproto.WriteReply(conn, &engineproto.Reply{
					OK:       true,
					Sessions: fakeSessions,
				})
			}(c)
		}
	}()

	cfg.UpstreamEngine = sockPath
	srv.SetConfig(&cfg)

	info, err = svc.ServerInfo(ctx)
	if err != nil {
		t.Fatalf("ServerInfo with live engine: %v", err)
	}
	if info.Engine == nil || !info.Engine.Reachable || info.Engine.Error != "" || info.Engine.Socket != sockPath {
		t.Fatalf("unexpected live engine info: %+v", info.Engine)
	}
	if len(info.Engine.Sessions) != 3 {
		t.Fatalf("len(Sessions) = %d, want 3: %+v", len(info.Engine.Sessions), info.Engine.Sessions)
	}

	// Sorted: alice/Libera, alice/OFTC, then unresolved orphan last.
	s0, s1, s2 := info.Engine.Sessions[0], info.Engine.Sessions[1], info.Engine.Sessions[2]
	if s0.Username != "alice" || s0.NetworkID != netLibera.ID || s0.NetworkName != "Libera" ||
		!s0.Attached || s0.Nick != "alice" || s0.Channels != 4 || !s0.DetachedSince.IsZero() {
		t.Errorf("unexpected session 0: %+v", s0)
	}
	if s1.Username != "alice" || s1.NetworkID != netOFTC.ID || s1.NetworkName != "OFTC" ||
		s1.Attached || !s1.DetachedSince.Equal(detachAt) || s1.Buffered != 42 || !s1.Gap {
		t.Errorf("unexpected session 1: %+v", s1)
	}
	if s2.Session != "u999/n999" || s2.Username != "" || s2.NetworkID != 0 || s2.NetworkName != "" || s2.Nick != "ghost" {
		t.Errorf("unexpected orphan session 2: %+v", s2)
	}
}

func TestAdminServiceOps_ListPlugins(t *testing.T) {
	db := createTempSqliteDB(t)
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)

	// Nil plugin manager returns empty slice.
	svc := srv.AdminService()
	plugins, err := svc.ListPlugins(context.Background())
	if err != nil {
		t.Fatalf("ListPlugins(nil): %v", err)
	}
	if len(plugins) != 0 {
		t.Fatalf("expected 0 plugins, got %+v", plugins)
	}

	reg := plugin.NewRegistry()
	reg.Register(func() plugin.Plugin { return &testOpsPlugin{panicOnMsg: true} })
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{Name: "test-ops-plugin"}}, plugin.Options{
		Registry:  reg,
		Logger:    srv.Logger,
		MaxPanics: 1,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	srv.SetPlugins(mgr)

	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(srv.Shutdown)

	plugins, err = svc.ListPlugins(context.Background())
	if err != nil {
		t.Fatalf("ListPlugins: %v", err)
	}
	if len(plugins) != 1 {
		t.Fatalf("len(plugins) = %d, want 1", len(plugins))
	}
	p := plugins[0]
	if p.Name != "test-ops-plugin" || !slices.Equal(p.Hooks, []string{"upstream-message"}) || !slices.Equal(p.Commands, []string{"ops ping"}) || p.Disabled {
		t.Fatalf("unexpected plugin info: %+v", p)
	}

	// Trigger panic to disable plugin.
	mgr.UpstreamMessage(context.Background(), &plugin.MessageEvent{})
	plugins, err = svc.ListPlugins(context.Background())
	if err != nil {
		t.Fatalf("ListPlugins after panic: %v", err)
	}
	if !plugins[0].Disabled {
		t.Errorf("expected plugin to be marked disabled after panic")
	}
}

func TestAdminServiceOps_Traffic(t *testing.T) {
	_, svc := startAdminTestServer(t)
	ctx := context.Background()

	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatalf("CreateUser alice: %v", err)
	}
	if _, err := svc.CreateUser(ctx, "bob", adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatalf("CreateUser bob: %v", err)
	}

	ln, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()

	netAlice, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{
		Name: ptr("testnet"),
		Addr: ptr("irc+insecure://" + ln.Addr().String()),
		Nick: ptr(testUsername),
	})
	if err != nil {
		t.Fatalf("CreateNetwork alice: %v", err)
	}
	netBob, err := svc.CreateNetwork(ctx, "bob", adminapi.NetworkParams{
		Name:    ptr("disablednet"),
		Addr:    ptr("irc+insecure://127.0.0.1:1"),
		Enabled: ptr(false),
	})
	if err != nil {
		t.Fatalf("CreateNetwork bob: %v", err)
	}

	uc := mustAccept(t, ln)
	defer uc.Close()
	registerUpstreamConn(t, uc)

	waitNetwork(t, svc, "alice", netAlice.ID, func(ns *adminapi.NetworkStatus) bool {
		return ns.State == adminapi.Connected
	})

	// Send an extra message from upstream so BytesIn / MessagesIn definitely advance.
	if err := uc.WriteMessage(&irc.Message{
		Prefix:  testServerPrefix,
		Command: "NOTICE",
		Params:  []string{"alice", "traffic check payload"},
	}); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}

	// Poll until upstream read goroutine processes the message.
	var aliceStats adminapi.TrafficStats
	deadline := time.Now().Add(5 * time.Second)
	for {
		all, err := svc.Traffic(ctx, "")
		if err != nil {
			t.Fatalf("Traffic(all): %v", err)
		}
		if len(all) != 2 {
			t.Fatalf("len(Traffic) = %d, want 2", len(all))
		}
		if all[0].Username != "alice" || all[1].Username != "bob" {
			t.Fatalf("unexpected order: %+v", all)
		}
		aliceStats = all[0]
		if aliceStats.BytesIn > 0 && aliceStats.BytesOut > 0 && aliceStats.MessagesIn > 0 && aliceStats.MessagesOut > 0 {
			// Verify disabled network has zero counters and zero Since.
			bobStats := all[1]
			if bobStats.NetworkID != netBob.ID || bobStats.NetworkName != "disablednet" || bobStats.BytesIn != 0 || bobStats.BytesOut != 0 || !bobStats.Since.IsZero() {
				t.Errorf("unexpected disabled network traffic: %+v", bobStats)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for non-zero traffic counters: %+v", aliceStats)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if aliceStats.NetworkID != netAlice.ID || aliceStats.NetworkName != "testnet" || aliceStats.Since.IsZero() {
		t.Errorf("unexpected alice traffic metadata: %+v", aliceStats)
	}

	// Filter to single user.
	filtered, err := svc.Traffic(ctx, "alice")
	if err != nil {
		t.Fatalf("Traffic(alice): %v", err)
	}
	if len(filtered) != 1 || filtered[0].Username != "alice" {
		t.Fatalf("unexpected filtered traffic: %+v", filtered)
	}

	// Unknown user returns ErrNotFound.
	if _, err := svc.Traffic(ctx, "nobody"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("Traffic(nobody): want ErrNotFound, got %v", err)
	}
}

func TestAdminServiceOps_BroadcastAndServiceNotice(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{
		Password: ptr(testPassword),
		Admin:    ptr(true),
	}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	dc.WriteMessage(&irc.Message{Command: "PASS", Params: []string{testPassword}})
	dc.WriteMessage(&irc.Message{Command: "NICK", Params: []string{testUsername}})
	dc.WriteMessage(&irc.Message{Command: "USER", Params: []string{testUsername, "0", "*", testUsername}})
	expectMessage(t, dc, irc.RPL_WELCOME)

	// Drain initial registration messages by sending a PING and waiting for PONG.
	if err := dc.WriteMessage(&irc.Message{Command: "PING", Params: []string{"sync"}}); err != nil {
		t.Fatalf("PING: %v", err)
	}
	for {
		msg, err := dc.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage during sync: %v", err)
		}
		if msg.Command == "PONG" {
			break
		}
	}

	// Validation errors.
	if err := svc.Broadcast(ctx, "   \r\n  "); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("empty broadcast: want ErrInvalid, got %v", err)
	}
	if err := svc.Broadcast(ctx, "bad\x00msg"); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("NUL broadcast: want ErrInvalid, got %v", err)
	}

	// Broadcast via adminapi.Service (multi-line sends two NOTICEs).
	if err := svc.Broadcast(ctx, "Line one\nLine two"); err != nil {
		t.Fatalf("Broadcast: %v", err)
	}

	readNotice := func() string {
		t.Helper()
		for {
			msg, err := dc.ReadMessage()
			if err != nil {
				t.Fatalf("ReadMessage: %v", err)
			}
			if msg.Command == "NOTICE" && msg.Prefix != nil && msg.Prefix.Name == servicePrefix.Name {
				return msg.Trailing()
			}
		}
	}
	if got := readNotice(); got != "Line one" {
		t.Errorf("first broadcast notice = %q, want %q", got, "Line one")
	}
	if got := readNotice(); got != "Line two" {
		t.Errorf("second broadcast notice = %q, want %q", got, "Line two")
	}

	// Broadcast via BouncerServ `server notice` on the user's own goroutine (must not deadlock).
	u := srv.getUser(testUsername)
	out, err := runServiceAs(t, srv, u, `server notice "BouncerServ maintenance"`)
	if err != nil {
		t.Fatalf("runServiceAs server notice: %v", err)
	}
	if len(out) == 0 || !strings.Contains(out[0], "sent to 1/1") {
		t.Errorf("unexpected server notice output: %v", out)
	}
	if got := readNotice(); got != "BouncerServ maintenance" {
		t.Errorf("BouncerServ notice = %q, want %q", got, "BouncerServ maintenance")
	}
}

func TestEngineInfoVersion(t *testing.T) {
	previous := Version
	Version = "0.7.0"
	t.Cleanup(func() { Version = previous })
	dir, err := os.MkdirTemp("/tmp", "nubbe-ver-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	for _, tt := range []struct {
		name, reported, display, note string
	}{
		{name: "legacy", display: "unknown (0.6 or older)"},
		{name: "older", reported: "v0.6.10", display: "v0.6.10", note: "nubbe-engine v0.6.10 is older than nubbed 0.7.0; it keeps working, update it at your next planned engine restart."},
		{name: "equal", reported: "v0.7.0+build", display: "v0.7.0+build"},
		{name: "dev", reported: "dev", display: "dev"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(dir, tt.name+".sock")
			ln, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					req, err := engineproto.ReadRequest(bufio.NewReader(conn))
					if err == nil && req.Op == engineproto.OpList {
						engineproto.WriteReply(conn, &engineproto.Reply{Version: req.Version, OK: true, EngineVersion: tt.reported})
					}
					conn.Close()
				}
			}()
			t.Cleanup(func() { ln.Close(); <-done })
			srv := NewServer(nil)
			var logs bytes.Buffer
			srv.Logger = slog.New(slog.NewTextHandler(&logs, nil))
			svc := &adminService{srv: srv}
			for range 2 {
				info := svc.engineInfo(context.Background(), path)
				if !info.Reachable || info.Version != tt.display || info.VersionNote != tt.note {
					t.Fatalf("unexpected engine info: %+v", info)
				}
			}
			if got := logs.String(); strings.Count(got, "level=INFO") != 1 || !strings.Contains(got, tt.display) || !strings.Contains(got, tt.note) {
				t.Fatalf("unexpected engine log: %s", got)
			}
		})
	}
}
