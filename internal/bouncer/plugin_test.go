package bouncer

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	_ "github.com/klppl/nubbe/plugins/highlight"
)

const e2eTestPluginName = "test-e2e-plugin"

var (
	e2ePluginMu   sync.Mutex
	lastE2EPlugin *e2eTestPlugin
)

func init() {
	plugin.Register(func() plugin.Plugin {
		p := &e2eTestPlugin{
			upDiscCh: make(chan struct{}, 4),
			dcDiscCh: make(chan struct{}, 4),
		}
		e2ePluginMu.Lock()
		lastE2EPlugin = p
		e2ePluginMu.Unlock()
		return p
	})
}

type e2eTestPlugin struct {
	upConn   atomic.Int64
	upDisc   atomic.Int64
	dcConn   atomic.Int64
	dcDisc   atomic.Int64
	upDiscCh chan struct{}
	dcDiscCh chan struct{}

	mu           sync.Mutex
	lastConnUser string
	lastConnNet  string
}

var (
	_ plugin.Plugin                = (*e2eTestPlugin)(nil)
	_ plugin.UpstreamMessageHook   = (*e2eTestPlugin)(nil)
	_ plugin.UpstreamSendHook      = (*e2eTestPlugin)(nil)
	_ plugin.DownstreamSendHook    = (*e2eTestPlugin)(nil)
	_ plugin.DownstreamMessageHook = (*e2eTestPlugin)(nil)
	_ plugin.ConnectionHook        = (*e2eTestPlugin)(nil)
	_ plugin.CommandProvider       = (*e2eTestPlugin)(nil)
)

func (p *e2eTestPlugin) Name() string { return e2eTestPluginName }

func (p *e2eTestPlugin) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if ev.Msg.Command == "PRIVMSG" && len(ev.Msg.Params) >= 2 && strings.Contains(ev.Msg.Params[1], "DROPME") {
		return plugin.Drop
	}
	return plugin.Continue
}

func (p *e2eTestPlugin) OnUpstreamSend(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if ev.Msg.Command == "PRIVMSG" && len(ev.Msg.Params) >= 2 && !strings.HasPrefix(ev.Msg.Params[1], "[rewritten] ") {
		m := ev.Mutable()
		m.Params[1] = "[rewritten] " + m.Params[1]
	}
	return plugin.Continue
}

func (p *e2eTestPlugin) OnDownstreamSend(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if ev.Msg.Command == "NOTICE" && len(ev.Msg.Params) >= 2 && strings.Contains(ev.Msg.Params[1], "DROP_DOWN_OUT") {
		return plugin.Drop
	}
	return plugin.Continue
}

func (p *e2eTestPlugin) OnDownstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if ev.Msg.Command == "PRIVMSG" && len(ev.Msg.Params) >= 2 && strings.Contains(ev.Msg.Params[1], "DROP_DOWN_IN") {
		return plugin.Drop
	}
	return plugin.Continue
}

func (p *e2eTestPlugin) OnUpstreamConnected(_ context.Context, ev *plugin.ConnEvent) {
	p.upConn.Add(1)
	p.mu.Lock()
	p.lastConnUser = ev.User
	p.lastConnNet = ev.Network
	p.mu.Unlock()
}

func (p *e2eTestPlugin) OnUpstreamDisconnected(_ context.Context, _ *plugin.ConnEvent) {
	p.upDisc.Add(1)
	select {
	case p.upDiscCh <- struct{}{}:
	default:
	}
}

func (p *e2eTestPlugin) OnDownstreamConnected(_ context.Context, _ *plugin.ConnEvent) {
	p.dcConn.Add(1)
}

func (p *e2eTestPlugin) OnDownstreamDisconnected(_ context.Context, _ *plugin.ConnEvent) {
	p.dcDisc.Add(1)
	select {
	case p.dcDiscCh <- struct{}{}:
	default:
	}
}

func (p *e2eTestPlugin) Commands() []plugin.Command {
	return []plugin.Command{
		{
			Name:  "echo",
			Usage: "<text...>",
			Desc:  "echo arguments back",
			Handler: func(_ context.Context, cmdCtx *plugin.CommandContext, args []string) error {
				cmdCtx.Reply("echo (" + cmdCtx.User + "/" + cmdCtx.Network + "): " + strings.Join(args, " "))
				return nil
			},
		},
		{
			Name:  "send-up",
			Usage: "<target> <text>",
			Desc:  "send a PRIVMSG upstream via Host",
			Handler: func(_ context.Context, cmdCtx *plugin.CommandContext, args []string) error {
				if len(args) < 2 {
					return nil
				}
				return cmdCtx.Host.SendToUpstream(cmdCtx.User, cmdCtx.Network, &irc.Message{
					Command: "PRIVMSG",
					Params:  []string{args[0], strings.Join(args[1:], " ")},
				})
			},
		},
		{
			Name:  "admin-secret",
			Desc:  "admin only command",
			Admin: true,
			Handler: func(_ context.Context, cmdCtx *plugin.CommandContext, _ []string) error {
				cmdCtx.Reply("admin ok")
				return nil
			},
		},
	}
}

func TestServer_pluginEndToEnd(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)

	mgr, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: e2eTestPluginName},
	}, plugin.Options{Logger: srv.Logger.With("component", "plugin")})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	e2ePluginMu.Lock()
	plug := lastE2EPlugin
	e2ePluginMu.Unlock()

	srv.SetPlugins(mgr)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	registerUpstreamConn(t, uc)
	roundtrip(t, uc) // ensures eventUpstreamConnected has been processed

	dc := createTestDownstream(t, srv)
	registerDownstreamConn(t, dc, network)
	roundtrip(t, dc) // ensures eventDownstreamConnected has been processed and drains welcome burst

	// (d) Verify connect event counts and metadata.
	if got := plug.upConn.Load(); got != 1 {
		t.Fatalf("upstreamConnected = %d, want 1", got)
	}
	if got := plug.dcConn.Load(); got != 1 {
		t.Fatalf("downstreamConnected = %d, want 1", got)
	}
	plug.mu.Lock()
	gotUser, gotNet := plug.lastConnUser, plug.lastConnNet
	plug.mu.Unlock()
	if gotUser != testUsername || gotNet != network.Name {
		t.Errorf("ConnEvent = (%q, %q), want (%q, %q)", gotUser, gotNet, testUsername, network.Name)
	}

	// (a) Upstream incoming PRIVMSG containing DROPME is dropped; normal PRIVMSG arrives.
	// Also test DownstreamSend dropping NOTICE containing DROP_DOWN_OUT.
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "alice"},
		Command: "PRIVMSG",
		Params:  []string{testUsername, "please DROPME immediately"},
	})
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "alice"},
		Command: "PRIVMSG",
		Params:  []string{testUsername, "hello normal message"},
	})
	uc.WriteMessage(&irc.Message{
		Prefix:  testServerPrefix,
		Command: "NOTICE",
		Params:  []string{testUsername, "should DROP_DOWN_OUT"},
	})
	roundtrip(t, uc)

	var privmsgs []string
	for _, m := range roundtrip(t, dc) {
		if m.Command == "PRIVMSG" && len(m.Params) >= 2 {
			privmsgs = append(privmsgs, m.Params[1])
		}
		if m.Command == "NOTICE" && len(m.Params) >= 2 && strings.Contains(m.Params[1], "DROP_DOWN_OUT") {
			t.Errorf("downstream received message that should have been dropped by DownstreamSendHook: %v", m)
		}
	}
	if len(privmsgs) != 1 || privmsgs[0] != "hello normal message" {
		t.Errorf("downstream PRIVMSGs = %q, want [\"hello normal message\"]", privmsgs)
	}

	// (b) Outgoing upstream PRIVMSG text is rewritten; DownstreamMessageHook drops DROP_DOWN_IN.
	dc.WriteMessage(&irc.Message{
		Command: "PRIVMSG",
		Params:  []string{"bob", "DROP_DOWN_IN should not reach upstream"},
	})
	dc.WriteMessage(&irc.Message{
		Command: "PRIVMSG",
		Params:  []string{"bob", "original text"},
	})
	roundtrip(t, dc)

	var upMsg *irc.Message
	for {
		msg, err := uc.ReadMessage()
		if err != nil {
			t.Fatalf("failed reading from fake upstream: %v", err)
		}
		if msg.Command == "PRIVMSG" {
			upMsg = msg
			break
		}
	}
	if upMsg.Params[0] != "bob" || upMsg.Params[1] != "[rewritten] original text" {
		t.Errorf("upstream PRIVMSG = %v, want target=bob text=\"[rewritten] original text\"", upMsg)
	}

	// (c) BouncerServ command dispatch, help listing, help <cmd>, and Admin enforcement.
	sendService := func(cmd string) []string {
		dc.WriteMessage(&irc.Message{
			Command: "PRIVMSG",
			Params:  []string{serviceNick, cmd},
		})
		var replies []string
		for _, m := range roundtrip(t, dc) {
			if m.Command == "PRIVMSG" && m.Prefix != nil && m.Prefix.Name == serviceNick && len(m.Params) >= 2 {
				replies = append(replies, m.Params[1])
			}
		}
		return replies
	}

	helpOut := strings.Join(sendService("help"), "\n")
	if !strings.Contains(helpOut, "echo") {
		t.Errorf("help output %q missing plugin command 'echo'", helpOut)
	}
	if strings.Contains(helpOut, "admin-secret") {
		t.Errorf("help output %q should hide admin plugin command from non-admin", helpOut)
	}

	helpEcho := strings.Join(sendService("help echo"), "\n")
	if !strings.Contains(helpEcho, "echo <text...>: echo arguments back") {
		t.Errorf("help echo = %q, want usage and desc", helpEcho)
	}

	echoOut := strings.Join(sendService("echo hello world"), "\n")
	wantEcho := "echo (" + testUsername + "/" + network.Name + "): hello world"
	if echoOut != wantEcho {
		t.Errorf("echo reply = %q, want %q", echoOut, wantEcho)
	}

	adminOut := strings.Join(sendService("admin-secret"), "\n")
	if !strings.Contains(adminOut, "must be an admin") {
		t.Errorf("non-admin invoking admin command got %q, want admin error", adminOut)
	}

	// Verify Host.SendToUpstream delivers an IRC message to fake upstream (also goes through OnUpstreamSend).
	if out := sendService("send-up carol via-host"); len(out) != 0 {
		t.Errorf("unexpected error reply from send-up: %q", out)
	}
	var hostUpMsg *irc.Message
	for {
		msg, err := uc.ReadMessage()
		if err != nil {
			t.Fatalf("failed reading SendToUpstream message: %v", err)
		}
		if msg.Command == "PRIVMSG" {
			hostUpMsg = msg
			break
		}
	}
	if hostUpMsg.Params[0] != "carol" || hostUpMsg.Params[1] != "[rewritten] via-host" {
		t.Errorf("SendToUpstream PRIVMSG = %v, want target=carol text=\"[rewritten] via-host\"", hostUpMsg)
	}

	// Verify admin command succeeds when invoked with admin=true.
	var adminReplies []string
	if err := handleServiceCommand(&serviceContext{
		Context: context.Background(),
		srv:     srv,
		admin:   true,
		print:   func(s string) { adminReplies = append(adminReplies, s) },
	}, []string{"admin-secret"}); err != nil {
		t.Errorf("admin invoking admin-secret failed: %v", err)
	} else if len(adminReplies) != 1 || adminReplies[0] != "admin ok" {
		t.Errorf("admin-secret replies = %q, want [\"admin ok\"]", adminReplies)
	}

	// Verify disconnect hooks fire cleanly.
	dc.Close()
	select {
	case <-plug.dcDiscCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for OnDownstreamDisconnected")
	}
	if got := plug.dcDisc.Load(); got != 1 {
		t.Errorf("downstreamDisconnected = %d, want 1", got)
	}

	uc.Close()
	select {
	case <-plug.upDiscCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for OnUpstreamDisconnected")
	}
	if got := plug.upDisc.Load(); got != 1 {
		t.Errorf("upstreamDisconnected = %d, want 1", got)
	}
}

func TestServer_pluginHighlight(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)

	mgr, err := plugin.NewManager([]plugin.PluginConfig{
		{
			Name:   "highlight",
			Config: map[string][]string{"keyword": {"alert", "production down"}},
		},
	}, plugin.Options{Logger: srv.Logger.With("component", "plugin")})
	if err != nil {
		t.Fatalf("NewManager(highlight): %v", err)
	}
	srv.SetPlugins(mgr)

	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, network)
	roundtrip(t, dc)

	// Send a matching message and a non-matching message.
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "ops", User: "ops", Host: "example.org"},
		Command: "PRIVMSG",
		Params:  []string{testUsername, "Heads up: production down in eu-west"},
	})
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "ops", User: "ops", Host: "example.org"},
		Command: "PRIVMSG",
		Params:  []string{testUsername, "all quiet here"},
	})
	// First roundtrip on uc guarantees both upstream PRIVMSGs have been processed
	// and highlight's eventPluginSend has been enqueued onto u.events.
	// Second roundtrip on dc guarantees eventPluginSend has been flushed to dc.
	roundtrip(t, uc)
	msgs := roundtrip(t, dc)

	var notices []*irc.Message
	for _, m := range msgs {
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == serviceNick {
			notices = append(notices, m)
		}
	}
	if len(notices) != 1 {
		t.Fatalf("got %d BouncerServ NOTICEs (%v), want 1", len(notices), notices)
	}
	if notices[0].Params[0] != testUsername {
		t.Errorf("NOTICE target = %q, want rewritten downstream nick %q", notices[0].Params[0], testUsername)
	}
	if !strings.Contains(notices[0].Params[1], "highlight (production down)") || !strings.Contains(notices[0].Params[1], "ops") {
		t.Errorf("unexpected highlight NOTICE text: %q", notices[0].Params[1])
	}
}

func TestPluginHost_queueFullNonBlocking(t *testing.T) {
	srv := &Server{}
	u := &user{
		events: make(chan event, 1),
		done:   make(chan struct{}),
	}
	u.Username = "alice"
	srv.users = map[string]*user{"alice": u}

	host := &serverPluginHost{srv: srv}
	if host.Logger() == nil {
		t.Fatal("Host.Logger() returned nil")
	}

	msg := &irc.Message{Command: "NOTICE", Params: []string{"*", "hi"}}
	if err := host.SendToDownstreams("alice", "net", msg); err != nil {
		t.Fatalf("first send failed: %v", err)
	}
	err := host.SendToDownstreams("alice", "net", msg)
	if err == nil || !strings.Contains(err.Error(), "event queue full") {
		t.Fatalf("second send error = %v, want 'event queue full'", err)
	}
	if err := host.SendToUpstream("unknown", "net", msg); err == nil {
		t.Fatal("expected error for unknown user")
	}
}
