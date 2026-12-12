package bouncer

import (
	"context"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/xirc"
)

// TestWelcomeReadMarkers checks the read markers sent for joined channels
// when a client connects, which are loaded with one query per network.
func TestWelcomeReadMarkers(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	readAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	ctx := context.Background()
	if err := db.StoreReadReceipt(ctx, network.ID, &database.ReadReceipt{Target: "#read", Timestamp: readAt}); err != nil {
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
	for _, ch := range []string{"#read", "#unread"} {
		uc.WriteMessage(&irc.Message{Prefix: &irc.Prefix{Name: testUsername, User: "u", Host: "h"}, Command: "JOIN", Params: []string{ch}})
		uc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: irc.RPL_NAMREPLY, Params: []string{testUsername, "=", ch, testUsername}})
		uc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: irc.RPL_ENDOFNAMES, Params: []string{testUsername, ch, "End of /NAMES list"}})
	}
	roundtrip(t, uc)

	for _, capName := range []string{"draft/read-marker", "soju.im/read"} {
		t.Run(capName, func(t *testing.T) {
			dc := createTestDownstream(t, srv)
			defer dc.Close()
			registerDownstreamConnCaps(t, dc, network, capName)
			want := map[string]string{
				"#read":   "timestamp=" + xirc.FormatServerTime(readAt),
				"#unread": "*",
			}
			cmd := "MARKREAD"
			if capName == "soju.im/read" {
				cmd = "READ"
			}
			got := make(map[string]string)
			for _, msg := range roundtrip(t, dc) {
				if msg.Command == cmd {
					got[msg.Params[0]] = msg.Params[1]
				}
			}
			for ch, v := range want {
				if got[ch] != v {
					t.Errorf("%s %s = %q, want %q", cmd, ch, got[ch], v)
				}
			}
			if len(got) != len(want) {
				t.Errorf("got markers %v, want %v", got, want)
			}
		})
	}
}
