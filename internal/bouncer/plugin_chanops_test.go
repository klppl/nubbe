package bouncer

import (
	"context"
	"strings"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	_ "github.com/klppl/nubbe/plugins/autoop"
	_ "github.com/klppl/nubbe/plugins/flooddetach"
	_ "github.com/klppl/nubbe/plugins/kickrejoin"
)

func TestServer_pluginAutoOpAndFloodDetach(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	mgr, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: "autoop"},
		{Name: "flooddetach"},
		{Name: "kickrejoin"},
	}, plugin.Options{Logger: srv.Logger})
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

	ctx := context.Background()
	u := srv.getUser(testUsername)
	if _, err := runServiceAs(t, srv, u, "autoop add -network "+network.Name+" *!friend@trusted.example.net #ops op"); err != nil {
		t.Fatalf("autoop add: %v", err)
	}
	if _, err := runServiceAs(t, srv, u, "plugin enable flooddetach -network "+network.Name); err != nil {
		t.Fatalf("enable flooddetach: %v", err)
	}
	if err := srv.AdminService().SetUserPluginSettings(ctx, testUsername, network.ID, "flooddetach", map[string]string{
		"lines":    "5",
		"window":   "5",
		"duration": "60",
	}); err != nil {
		t.Fatalf("SetUserPluginSettings flooddetach: %v", err)
	}

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, network)
	roundtrip(t, dc)

	// Simulate joining #ops as op and receiving a trusted friend JOIN -> expects MODE #ops +o friend.
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: testUsername, User: "u", Host: "h"},
		Command: "JOIN",
		Params:  []string{"#ops"},
	})
	uc.WriteMessage(&irc.Message{
		Prefix:  testServerPrefix,
		Command: "353",
		Params:  []string{testUsername, "=", "#ops", "@" + testUsername},
	})
	uc.WriteMessage(&irc.Message{
		Prefix:  testServerPrefix,
		Command: "366",
		Params:  []string{testUsername, "#ops", "End of /NAMES list."},
	})
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "friend", User: "friend", Host: "trusted.example.net"},
		Command: "JOIN",
		Params:  []string{"#ops"},
	})
	upMsgs := append(roundtrip(t, uc), roundtrip(t, uc)...)
	foundMode := false
	for _, m := range upMsgs {
		if m.Command == "MODE" && strings.Join(m.Params, " ") == "#ops +o friend" {
			foundMode = true
		}
	}
	if !foundMode {
		t.Fatalf("expected MODE #ops +o friend upstream, got %+v", upMsgs)
	}
	_ = roundtrip(t, dc)

	// Trigger flooddetach in #ops: 5 burst lines + 1 follow-up line.
	spammer := &irc.Prefix{Name: "flooder", User: "f", Host: "spam.example"}
	for i := 0; i < 6; i++ {
		uc.WriteMessage(&irc.Message{Prefix: spammer, Command: "PRIVMSG", Params: []string{"#ops", "flood line"}})
	}
	roundtrip(t, uc)
	downMsgs := roundtrip(t, dc)
	var deliveredFlood int
	foundPauseNotice := false
	for _, m := range downMsgs {
		if m.Command == "PRIVMSG" && len(m.Params) >= 2 && m.Params[0] == "#ops" && m.Params[1] == "flood line" {
			deliveredFlood++
		}
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == "BouncerServ" && strings.Contains(m.Trailing(), "#ops is flooding") {
			foundPauseNotice = true
		}
	}
	if !foundPauseNotice {
		t.Fatalf("expected flooddetach pause notice, got %+v", downMsgs)
	}
	if deliveredFlood >= 6 {
		t.Fatalf("expected flooddetach to suppress messages after threshold, but all %d were delivered", deliveredFlood)
	}
}
