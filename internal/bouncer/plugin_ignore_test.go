package bouncer

import (
	"context"
	"strings"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	_ "github.com/klppl/nubbe/plugins/ignore"
)

func TestServer_pluginIgnore(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{Name: "ignore"}}, plugin.Options{Logger: srv.Logger})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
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

	// Configure the ignore list the way users do: through BouncerServ and
	// the admin service.
	u := srv.getUser(testUsername)
	out, err := runServiceAs(t, srv, u, "ignore add -network "+network.Name+" Troll")
	if err != nil || !strings.Contains(strings.Join(out, "\n"), "now ignoring Troll") {
		t.Fatalf("ignore add: %v, %v", out, err)
	}
	err = srv.AdminService().SetUserPluginSettings(context.Background(), testUsername, 0, "ignore", map[string]string{"global-masks": "*!*@spam.example"})
	if err != nil {
		t.Fatalf("SetUserPluginSettings: %v", err)
	}

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, network)
	roundtrip(t, dc)

	send := func(prefix *irc.Prefix, cmd string, params ...string) {
		uc.WriteMessage(&irc.Message{Prefix: prefix, Command: cmd, Params: params})
	}
	troll := &irc.Prefix{Name: "troll", User: "t", Host: "example.org"}
	spammer := &irc.Prefix{Name: "someone", User: "s", Host: "spam.example"}
	friend := &irc.Prefix{Name: "friend", User: "f", Host: "example.org"}
	send(troll, "PRIVMSG", testUsername, "ignored message")
	send(troll, "NOTICE", testUsername, "ignored notice")
	send(troll, "PRIVMSG", testUsername, "\x01ACTION ignored action\x01")
	send(troll, "INVITE", testUsername, "#trap")
	send(spammer, "PRIVMSG", testUsername, "ignored globally")
	send(testServerPrefix, "NOTICE", testUsername, "server notice")
	send(friend, "PRIVMSG", testUsername, "visible message")
	roundtrip(t, uc)
	msgs := roundtrip(t, dc)

	var got []string
	for _, m := range msgs {
		if m.Command == "PRIVMSG" || m.Command == "NOTICE" || m.Command == "INVITE" {
			got = append(got, m.Prefix.Name+": "+m.Params[len(m.Params)-1])
			if strings.Contains(m.Params[len(m.Params)-1], "ignored") || m.Command == "INVITE" {
				t.Errorf("ignored message delivered: %v", m)
			}
		}
	}
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "friend: visible message") || !strings.Contains(joined, "server notice") {
		t.Fatalf("expected messages missing, got:\n%s", joined)
	}

	// Disabling the plugin on the network lets messages through.
	if _, err := runServiceAs(t, srv, u, "plugin disable ignore -network "+network.Name); err != nil {
		t.Fatalf("plugin disable: %v", err)
	}
	send(troll, "PRIVMSG", testUsername, "now visible")
	roundtrip(t, uc)
	found := false
	for _, m := range roundtrip(t, dc) {
		if m.Command == "PRIVMSG" && m.Params[1] == "now visible" {
			found = true
		}
	}
	if !found {
		t.Fatal("message dropped while the plugin is disabled")
	}
}
