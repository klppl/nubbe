package bouncer

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/plugin"
)

func TestExpandPerformCommand(t *testing.T) {
	u := &user{User: database.User{Username: "alice", Nick: "al", Realname: "Alice Example"}}
	net := &network{
		Network: database.Network{Name: "libera", Username: "al_ident"},
		user:    u,
	}
	uc := &upstreamConn{
		user:    u,
		network: net,
		nick:    "al_live",
	}

	cases := []struct {
		in   string
		want string
	}{
		{"MODE %nick% +i", "MODE al_live +i"},
		{"PRIVMSG AuthServ :AUTH %username% pass", "PRIVMSG AuthServ :AUTH al_ident pass"},
		{"NOTICE #ops :%network% (%realname%) 100%% ready %unknown%", "NOTICE #ops :libera (Alice Example) 100% ready %unknown%"},
		{"MODE %nick% +x", "MODE al_live +x"},
	}
	for _, tc := range cases {
		if got := expandPerformCommand(tc.in, uc); got != tc.want {
			t.Errorf("expandPerformCommand(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Ensure values containing %network% are not double-expanded.
	uc.nick = "%network%"
	if got := expandPerformCommand("MODE %nick% +i", uc); got != "MODE %network% +i" {
		t.Errorf("double expansion occurred: got %q", got)
	}
}

type performAuthHoldPlugin struct {
	mu      sync.Mutex
	release func()
	heldCh  chan struct{}
}

func (p *performAuthHoldPlugin) Name() string { return "test-perform-auth-hold" }
func (p *performAuthHoldPlugin) OnUpstreamConnected(_ context.Context, ev *plugin.ConnEvent) {
	p.mu.Lock()
	p.release = ev.HoldJoins()
	ch := p.heldCh
	p.mu.Unlock()
	select {
	case ch <- struct{}{}:
	default:
	}
}
func (p *performAuthHoldPlugin) OnUpstreamDisconnected(context.Context, *plugin.ConnEvent)   {}
func (p *performAuthHoldPlugin) OnDownstreamConnected(context.Context, *plugin.ConnEvent)    {}
func (p *performAuthHoldPlugin) OnDownstreamDisconnected(context.Context, *plugin.ConnEvent) {}

// performAuthHoldCurrent is the performAuthHoldPlugin the manager last created.
var performAuthHoldCurrent atomic.Pointer[performAuthHoldPlugin]

func TestServer_orderedPerformAndHoldJoins(t *testing.T) {
	origDelay := joinDelay
	joinDelay = 50 * time.Millisecond
	t.Cleanup(func() { joinDelay = origDelay })

	const plugName = "test-perform-auth-hold"
	// Registration happens once per process: store the instance in a package
	// variable so reruns (go test -count>1) see the current one.
	if !slices.Contains(plugin.Registered(), plugName) {
		plugin.Register(func() plugin.Plugin {
			p := &performAuthHoldPlugin{heldCh: make(chan struct{}, 2)}
			performAuthHoldCurrent.Store(p)
			return p
		})
	}

	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	netRec, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	netRec.ConnectCommands = []string{
		"MODE %nick% +i",
		"PRIVMSG AuthServ :AUTH %username% topsecret",
		"MODE %nick% +x",
	}
	if err := db.StoreNetwork(context.Background(), user.ID, netRec); err != nil {
		t.Fatalf("StoreNetwork: %v", err)
	}
	if err := db.StoreChannel(context.Background(), netRec.ID, &database.Channel{Name: "#go"}); err != nil {
		t.Fatalf("StoreChannel: %v", err)
	}

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{Name: plugName}}, plugin.Options{Logger: srv.Logger})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	srv.SetPlugins(mgr)
	if err := srv.Start(); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)

	// Wait until auth plugin holds joins.
	authPlug := performAuthHoldCurrent.Load()
	select {
	case <-authPlug.heldCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for auth plugin HoldJoins")
	}

	// While auth hold is active, neither perform commands nor JOIN #go may be sent.
	for _, m := range roundtrip(t, uc) {
		if m.Command == "MODE" || m.Command == "PRIVMSG" || m.Command == "JOIN" {
			t.Fatalf("unexpected message while auth hold active: %v", m)
		}
	}

	// Simulate nickserv ghost/nick regain before releasing auth hold.
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: testUsername, User: testUsername, Host: "host"},
		Command: "NICK",
		Params:  []string{"regained"},
	})
	roundtrip(t, uc)

	// Release auth hold -> perform commands must run in order with %nick% = regained,
	// followed by JOIN #go strictly after perform commands.
	authPlug.mu.Lock()
	rel := authPlug.release
	authPlug.mu.Unlock()
	rel()

	var seen []string
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range roundtrip(t, uc) {
			switch m.Command {
			case "MODE", "PRIVMSG", "JOIN":
				seen = append(seen, m.String())
			}
		}
		if len(seen) >= 4 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	want := []string{
		"MODE regained +i",
		"PRIVMSG AuthServ :AUTH " + testUsername + " topsecret",
		"MODE regained +x",
		"JOIN #go",
	}
	if !slices.Equal(seen, want) {
		t.Fatalf("upstream sequence =\n  %q\nwant:\n  %q", seen, want)
	}

	// Verify BouncerServ network perform list/add/move/remove/clear and redaction.
	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, netRec)
	roundtrip(t, dc)

	sendSvc := func(cmd string) string {
		dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{serviceNick, cmd}})
		var lines []string
		for _, m := range roundtrip(t, dc) {
			if m.Command == "PRIVMSG" && m.Prefix != nil && m.Prefix.Name == serviceNick && len(m.Params) >= 2 {
				lines = append(lines, m.Params[1])
			}
		}
		return strings.Join(lines, "\n")
	}

	listOut := sendSvc("network perform list")
	if strings.Contains(listOut, "topsecret") {
		t.Fatalf("BouncerServ leaked perform secret: %q", listOut)
	}
	if !strings.Contains(listOut, "1. MODE %nick% +i") ||
		!strings.Contains(listOut, "2. PRIVMSG AuthServ :AUTH <redacted>") ||
		!strings.Contains(listOut, "3. MODE %nick% +x") {
		t.Fatalf("unexpected perform list:\n%s", listOut)
	}

	addOut := sendSvc("network perform add MODE %nick% +R")
	if !strings.Contains(addOut, "4. MODE %nick% +R") {
		t.Fatalf("unexpected perform add output:\n%s", addOut)
	}

	moveOut := sendSvc("network perform move 4 1")
	if !strings.Contains(moveOut, "1. MODE %nick% +R") || !strings.Contains(moveOut, "2. MODE %nick% +i") {
		t.Fatalf("unexpected perform move output:\n%s", moveOut)
	}

	rmOut := sendSvc("network perform remove 1")
	if strings.Contains(rmOut, "+R") || !strings.Contains(rmOut, "1. MODE %nick% +i") {
		t.Fatalf("unexpected perform remove output:\n%s", rmOut)
	}

	clearOut := sendSvc("network perform clear")
	if !strings.Contains(clearOut, "cleared perform commands") {
		t.Fatalf("unexpected perform clear output:\n%s", clearOut)
	}
}
