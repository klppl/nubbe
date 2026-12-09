package bouncer

import (
	"context"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	_ "github.com/klppl/nubbe/plugins/highlight"
)

func TestServer_pluginHighlightRulesAndInbox(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{Name: "highlight"}}, plugin.Options{Logger: srv.Logger})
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

	u := srv.getUser(testUsername)
	if _, err := runServiceAs(t, srv, u, "highlight add -regex INC-[0-9]+"); err != nil {
		t.Fatalf("highlight add: %v", err)
	}
	ctx := context.Background()
	if err := srv.AdminService().SetUserPluginSettings(ctx, testUsername, network.ID, "highlight", map[string]string{
		"include-channels": "#ops",
		"exclude-channels": "#ops-muted",
	}); err != nil {
		t.Fatalf("SetUserPluginSettings: %v", err)
	}

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, network)
	roundtrip(t, dc)

	sender := &irc.Prefix{Name: "bob", User: "b", Host: "example.org"}
	uc.WriteMessage(&irc.Message{Prefix: sender, Command: "PRIVMSG", Params: []string{"#random", "INC-1 ignored"}})
	uc.WriteMessage(&irc.Message{Prefix: sender, Command: "PRIVMSG", Params: []string{"#ops", "INC-99 database down"}})
	roundtrip(t, uc)
	msgs := roundtrip(t, dc)

	foundNotice := false
	for _, m := range msgs {
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == "BouncerServ" && strings.Contains(m.Trailing(), "INC-99") {
			foundNotice = true
		}
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == "BouncerServ" && strings.Contains(m.Trailing(), "INC-1") {
			t.Errorf("unexpected highlight notice for non-included channel: %v", m)
		}
	}
	if !foundNotice {
		t.Fatalf("expected BouncerServ highlight notice for INC-99, got %+v", msgs)
	}

	// Verify BouncerServ highlight list returns the entry.
	out, err := runServiceAs(t, srv, u, "highlight list")
	if err != nil || !strings.Contains(strings.Join(out, "\n"), "INC-99") {
		t.Fatalf("highlight list: %v, %v", out, err)
	}

	// Verify Web Admin / adminapi PluginUI returns the highlight inbox panel.
	ui, err := srv.AdminService().GetPluginUI(ctx, testUsername, 0, "highlight")
	if err != nil {
		t.Fatalf("GetPluginUI: %v", err)
	}
	if len(ui.Panels) != 1 || ui.Panels[0].Key != "inbox" || len(ui.Panels[0].Rows) != 1 {
		t.Fatalf("unexpected highlight UI panels: %+v", ui.Panels)
	}

	// Wait briefly for background persistence and clear via BouncerServ.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rows, err := db.ListPluginData(ctx, user.ID)
		if err == nil {
			for _, r := range rows {
				if r.Plugin == "highlight" && r.Key == "inbox" && strings.Contains(r.Value, "INC-99") {
					goto persisted
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("highlight inbox was not persisted to database")

persisted:
	out, err = runServiceAs(t, srv, u, "highlight clear")
	if err != nil || !strings.Contains(strings.Join(out, "\n"), "cleared 1") {
		t.Fatalf("highlight clear: %v, %v", out, err)
	}
}
