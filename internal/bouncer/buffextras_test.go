package bouncer

import (
	"context"
	"strings"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/msgstore"
)

func TestFormatBuffextrasMessage(t *testing.T) {
	cases := []struct {
		raw      string
		wantText string
	}{
		{"@time=2026-12-08T10:00:00.000Z :bob!b@h JOIN #go", "bob (b@h) joined"},
		{"@time=2026-12-08T10:01:00.000Z :bob!b@h PART #go :leaving", "bob (b@h) parted: leaving"},
		{"@time=2026-12-08T10:02:00.000Z :bob!b@h PART #go", "bob (b@h) parted"},
		{"@time=2026-12-08T10:03:00.000Z :bob!b@h QUIT :Ping timeout", "bob (b@h) quit: Ping timeout"},
		{"@time=2026-12-08T10:04:00.000Z :op!o@h KICK #go mallory :spam", "op kicked mallory: spam"},
		{"@time=2026-12-08T10:05:00.000Z :op!o@h TOPIC #go :Welcome!", "op changed the topic to: Welcome!"},
		{"@time=2026-12-08T10:06:00.000Z :op!o@h TOPIC #go :", "op cleared the topic"},
		{"@time=2026-12-08T10:07:00.000Z :op!o@h MODE #go +o bob", "op set mode: +o bob"},
		{"@time=2026-12-08T10:08:00.000Z :bob!b@h NICK bob2", "bob is now known as bob2"},
	}

	for _, tc := range cases {
		orig := irc.MustParseMessage(tc.raw)
		got := formatBuffextrasMessage("#go", orig)
		if got == nil {
			t.Fatalf("formatBuffextrasMessage(%q) = nil", tc.raw)
		}
		if got.Command != "NOTICE" || got.Prefix == nil || got.Prefix.Name != "*buffextras" {
			t.Fatalf("unexpected header for %q: %v", tc.raw, got)
		}
		if len(got.Params) != 2 || got.Params[0] != "#go" || got.Params[1] != tc.wantText {
			t.Fatalf("for %q: params = %q, want [#go %q]", tc.raw, got.Params, tc.wantText)
		}
		if got.Tags["time"] != orig.Tags["time"] {
			t.Fatalf("for %q: @time = %q, want %q", tc.raw, got.Tags["time"], orig.Tags["time"])
		}
	}

	if got := formatBuffextrasMessage("#go", irc.MustParseMessage(":bob!b@h TAGMSG #go")); got != nil {
		t.Fatalf("expected nil for TAGMSG, got %v", got)
	}
}

func TestServer_buffextrasPlayback(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	user.Buffextras = true
	if err := db.StoreUser(context.Background(), user); err != nil {
		t.Fatalf("StoreUser: %v", err)
	}

	netRec, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()
	if err := db.StoreChannel(context.Background(), netRec.ID, &database.Channel{Name: "#go"}); err != nil {
		t.Fatalf("StoreChannel: %v", err)
	}

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	cfg := srv.Config()
	cfg.MsgStore = config.MsgStore{Driver: msgstore.DriverDB}
	srv.SetConfig(cfg)
	if err := srv.Start(); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	var sawJoin bool
	for _, m := range roundtrip(t, uc) {
		if m.Command == "JOIN" && len(m.Params) > 0 && m.Params[0] == "#go" {
			sawJoin = true
		}
	}
	if !sawJoin {
		t.Fatal("upstream did not send JOIN #go")
	}

	// Complete upstream channel join with existing members carol & mallory.
	uc.WriteMessage(irc.MustParseMessage(":" + testUsername + "!u@h JOIN #go"))
	uc.WriteMessage(irc.MustParseMessage(":srv 353 " + testUsername + " = #go :" + testUsername + " carol mallory"))
	uc.WriteMessage(irc.MustParseMessage(":srv 366 " + testUsername + " #go :End of /NAMES"))
	roundtrip(t, uc)

	// Connect legacy client 1 (with server-time, without chathistory/event-playback)
	// so delivery cursor is initialized for #go, then disconnect.
	dc1 := createTestDownstream(t, srv)
	dc1.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"REQ", "server-time"}})
	expectMessage(t, dc1, "CAP")
	dc1.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"END"}})
	registerDownstreamConn(t, dc1, netRec)
	roundtrip(t, dc1)

	// Live message while attached -> acknowledge its delivery cursor PING.
	uc.WriteMessage(irc.MustParseMessage(":carol!c@h PRIVMSG #go :before detach"))
	roundtrip(t, uc)
	for _, m := range roundtrip(t, dc1) {
		if m.Command == "PING" && len(m.Params) > 0 {
			dc1.WriteMessage(&irc.Message{Command: "PONG", Params: m.Params})
		}
	}
	roundtrip(t, dc1)
	dc1.Close()
	roundtrip(t, uc)

	// While detached, upstream sends all 7 channel events + a PRIVMSG.
	uc.WriteMessage(irc.MustParseMessage(":bob!b@host JOIN #go"))
	uc.WriteMessage(irc.MustParseMessage(":bob!b@host PRIVMSG #go :while away"))
	uc.WriteMessage(irc.MustParseMessage(":bob!b@host TOPIC #go :Release day"))
	uc.WriteMessage(irc.MustParseMessage(":bob!b@host MODE #go +m"))
	uc.WriteMessage(irc.MustParseMessage(":bob!b@host NICK bob2"))
	uc.WriteMessage(irc.MustParseMessage(":bob2!b@host KICK #go mallory :bye"))
	uc.WriteMessage(irc.MustParseMessage(":carol!c@host PART #go :lunch"))
	uc.WriteMessage(irc.MustParseMessage(":bob2!b@host QUIT :Ping timeout"))
	roundtrip(t, uc)

	// 1) Legacy client reconnects (server-time, no chathistory, no event-playback):
	// must receive *buffextras NOTICEs with @time for all 7 events plus the PRIVMSG.
	dcLegacy := createTestDownstream(t, srv)
	defer dcLegacy.Close()
	dcLegacy.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"REQ", "server-time"}})
	expectMessage(t, dcLegacy, "CAP")
	dcLegacy.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"END"}})
	dcLegacy.WriteMessage(&irc.Message{Command: "PASS", Params: []string{testPassword}})
	dcLegacy.WriteMessage(&irc.Message{Command: "NICK", Params: []string{testUsername}})
	dcLegacy.WriteMessage(&irc.Message{Command: "USER", Params: []string{testUsername + "/" + netRec.GetName(), "0", "*", testUsername}})

	var legacyExtras []string
	var sawPrivmsg bool
	for _, m := range roundtrip(t, dcLegacy) {
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == "*buffextras" && len(m.Params) == 2 && m.Params[0] == "#go" {
			if m.Tags["time"] == "" {
				t.Errorf("buffextras NOTICE missing @time tag: %v", m)
			}
			legacyExtras = append(legacyExtras, m.Params[1])
		}
		if m.Command == "PRIVMSG" && len(m.Params) == 2 && m.Params[0] == "#go" && m.Params[1] == "while away" {
			sawPrivmsg = true
		}
	}
	if !sawPrivmsg {
		t.Fatal("legacy client did not receive PRIVMSG in backlog")
	}
	wantSubstrings := []string{
		"bob (b@host) joined",
		"bob changed the topic to: Release day",
		"bob set mode: +m",
		"bob is now known as bob2",
		"bob2 kicked mallory: bye",
		"carol (c@host) parted: lunch",
		"bob2 (b@host) quit: Ping timeout",
	}
	joined := strings.Join(legacyExtras, "\n")
	for _, want := range wantSubstrings {
		if !strings.Contains(joined, want) {
			t.Errorf("legacy buffextras missing %q; got:\n%s", want, joined)
		}
	}

	// 2) CHATHISTORY client WITHOUT draft/event-playback gets *buffextras NOTICEs.
	dcCH := createTestDownstream(t, srv)
	defer dcCH.Close()
	dcCH.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"REQ", "server-time batch draft/chathistory"}})
	expectMessage(t, dcCH, "CAP")
	dcCH.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"END"}})
	registerDownstreamConn(t, dcCH, netRec)
	roundtrip(t, dcCH)

	dcCH.WriteMessage(&irc.Message{Command: "CHATHISTORY", Params: []string{"LATEST", "#go", "*", "50"}})
	var chExtras []string
	for _, m := range roundtrip(t, dcCH) {
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == "*buffextras" && len(m.Params) == 2 {
			chExtras = append(chExtras, m.Params[1])
		}
	}
	chJoined := strings.Join(chExtras, "\n")
	for _, want := range wantSubstrings {
		if !strings.Contains(chJoined, want) {
			t.Errorf("CHATHISTORY buffextras missing %q; got:\n%s", want, chJoined)
		}
	}

	// 3) CHATHISTORY client WITH draft/event-playback gets native events, NO *buffextras NOTICEs.
	dcEP := createTestDownstream(t, srv)
	defer dcEP.Close()
	dcEP.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"REQ", "server-time batch draft/chathistory cap-notify"}})
	capAck := expectMessage(t, dcEP, "CAP")
	if len(capAck.Params) < 2 || capAck.Params[1] != "ACK" {
		t.Fatalf("dcEP CAP REQ failed: %v", capAck)
	}
	dcEP.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"END"}})
	dcEP.WriteMessage(&irc.Message{Command: "PASS", Params: []string{testPassword}})
	dcEP.WriteMessage(&irc.Message{Command: "NICK", Params: []string{testUsername}})
	dcEP.WriteMessage(&irc.Message{Command: "USER", Params: []string{testUsername + "/" + netRec.GetName(), "0", "*", testUsername}})
	roundtrip(t, dcEP)

	// draft/event-playback becomes available after registration (once bound to a network with ChatHistoryStore).
	dcEP.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"REQ", "draft/event-playback"}})
	var epAcked bool
	for _, m := range roundtrip(t, dcEP) {
		if m.Command == "CAP" && len(m.Params) >= 3 && m.Params[1] == "ACK" && strings.Contains(m.Params[2], "draft/event-playback") {
			epAcked = true
		}
	}
	if !epAcked {
		t.Fatal("dcEP did not receive CAP ACK for draft/event-playback")
	}

	dcEP.WriteMessage(&irc.Message{Command: "CHATHISTORY", Params: []string{"LATEST", "#go", "*", "50"}})
	var sawNativeTopic bool
	for _, m := range roundtrip(t, dcEP) {
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == "*buffextras" {
			t.Fatalf("event-playback client unexpectedly received *buffextras NOTICE: %v", m)
		}
		if m.Command == "TOPIC" && len(m.Params) >= 2 && m.Params[1] == "Release day" {
			sawNativeTopic = true
		}
	}
	if !sawNativeTopic {
		t.Fatal("event-playback client did not receive native TOPIC event")
	}

	// 4) Per-network override -buffextras false disables buffextras even when user has it enabled.
	dcCH.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{serviceNick, "network update -buffextras false"}})
	roundtrip(t, dcCH)
	// Wait for network reconnect on upstream.
	uc2 := mustAccept(t, upstream)
	defer uc2.Close()
	registerUpstreamConn(t, uc2)
	roundtrip(t, uc2)

	dcCH.WriteMessage(&irc.Message{Command: "CHATHISTORY", Params: []string{"LATEST", "#go", "*", "50"}})
	for _, m := range roundtrip(t, dcCH) {
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == "*buffextras" {
			t.Fatalf("buffextras still active after per-network override false: %v", m)
		}
	}
}
