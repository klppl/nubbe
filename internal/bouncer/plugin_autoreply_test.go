package bouncer

import (
	"context"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	_ "github.com/klppl/nubbe/plugins/autoreply"
)

func TestServer_pluginAutoReply(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)

	mgr, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: "autoreply"},
	}, plugin.Options{Logger: srv.Logger.With("component", "plugin")})
	if err != nil {
		t.Fatalf("NewManager(autoreply): %v", err)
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

	host := mgr.HostFor("autoreply")
	if err := host.SetSetting(context.Background(), testUsername, "", "default-message", "I am away right now."); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}

	// Detached: two PMs from bob + one from NickServ -> exactly one NOTICE to bob.
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "bob", User: "bob", Host: "example.org"},
		Command: "PRIVMSG",
		Params:  []string{testUsername, "hey, are you there?"},
	})
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "bob", User: "bob", Host: "example.org"},
		Command: "PRIVMSG",
		Params:  []string{testUsername, "second ping"},
	})
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "NickServ", User: "NickServ", Host: "services.example.org"},
		Command: "PRIVMSG",
		Params:  []string{testUsername, "service msg"},
	})

	// Two roundtrips ensure SendToUpstream (queued via u.events) is flushed to uc.
	msgs := append(roundtrip(t, uc), roundtrip(t, uc)...)
	var notices []*irc.Message
	for _, m := range msgs {
		if m.Command == "NOTICE" {
			notices = append(notices, m)
		}
		if m.Command == "PRIVMSG" {
			t.Fatalf("autoreply must never send PRIVMSG, got %v", m)
		}
	}
	if len(notices) != 1 {
		t.Fatalf("got %d upstream NOTICEs (%v), want 1", len(notices), notices)
	}
	if notices[0].Params[0] != "bob" || notices[0].Params[1] != "I am away right now." {
		t.Fatalf("unexpected NOTICE: %v", notices[0])
	}

	// Attach a downstream client: resets replied set and suppresses replies while attached.
	dc := createTestDownstream(t, srv)
	registerDownstreamConn(t, dc, network)
	roundtrip(t, dc)

	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "carol", User: "carol", Host: "example.org"},
		Command: "PRIVMSG",
		Params:  []string{testUsername, "hi while attached"},
	})
	for _, m := range append(roundtrip(t, uc), roundtrip(t, uc)...) {
		if m.Command == "NOTICE" {
			t.Fatalf("unexpected autoreply NOTICE while client attached: %v", m)
		}
	}

	// Detach client and wait for ClientCount to drop to 0.
	dc.Close()
	deadline := time.Now().Add(3 * time.Second)
	for host.ClientCount(testUsername, network.Name) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for ClientCount to reach 0")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Now bob messages again: replied set was reset on connect, so bob gets a fresh NOTICE.
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "bob", User: "bob", Host: "example.org"},
		Command: "PRIVMSG",
		Params:  []string{testUsername, "back again?"},
	})
	notices = nil
	for _, m := range append(roundtrip(t, uc), roundtrip(t, uc)...) {
		if m.Command == "NOTICE" {
			notices = append(notices, m)
		}
	}
	if len(notices) != 1 || notices[0].Params[0] != "bob" {
		t.Fatalf("expected 1 fresh NOTICE to bob after reconnect cycle, got %v", notices)
	}
}
