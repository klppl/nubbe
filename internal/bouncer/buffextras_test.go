package bouncer

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/xirc"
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
	// The join can be queued after the server answers an upstream PING.
	readUntil(t, uc, "JOIN #go", func(msg *irc.Message) bool {
		return msg.Command == "JOIN" && len(msg.Params) > 0 && msg.Params[0] == "#go"
	}, nil)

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

func TestServer_buffextrasWithMultilineAndPlayback(t *testing.T) {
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
	cfg := *srv.Config()
	cfg.MsgStore = config.MsgStore{Driver: msgstore.DriverDB}
	srv.SetConfig(&cfg)
	if err := srv.Start(); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConnCaps(t, uc, "message-tags", "server-time", "batch", "echo-message", "draft/multiline=max-bytes=4096,max-lines=10")
	// Channels are joined from another goroutine after registration, so the
	// JOIN can arrive after the first round trip on a slow machine.
	var sawJoin bool
	for deadline := time.Now().Add(10 * time.Second); !sawJoin && time.Now().Before(deadline); {
		for _, m := range roundtrip(t, uc) {
			if m.Command == "JOIN" && len(m.Params) > 0 && m.Params[0] == "#go" {
				sawJoin = true
			}
		}
		if !sawJoin {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !sawJoin {
		t.Fatal("upstream did not send JOIN #go")
	}

	base := time.Now().Add(-2 * time.Minute).Truncate(time.Second)
	ts := func(sec int) string {
		return xirc.FormatServerTime(base.Add(time.Duration(sec) * time.Second))
	}

	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"time": ts(0)}, Prefix: &irc.Prefix{Name: testUsername, User: "u", Host: "h"}, Command: "JOIN", Params: []string{"#go"}})
	uc.WriteMessage(irc.MustParseMessage(":srv 353 " + testUsername + " = #go :" + testUsername))
	uc.WriteMessage(irc.MustParseMessage(":srv 366 " + testUsername + " #go :End of /NAMES"))
	roundtrip(t, uc)

	// While detached, upstream emits interleaved channel events and draft/multiline batches.
	bob := &irc.Prefix{Name: "bob", User: "b", Host: "host"}

	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"time": ts(1)}, Prefix: bob, Command: "JOIN", Params: []string{"#go"}})

	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"msgid": "ml-a", "time": ts(2)}, Prefix: bob, Command: "BATCH", Params: []string{"+b1", "draft/multiline", "#go"}})
	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"batch": "b1"}, Prefix: bob, Command: "PRIVMSG", Params: []string{"#go", "line1"}})
	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"batch": "b1"}, Prefix: bob, Command: "PRIVMSG", Params: []string{"#go", ""}})
	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"batch": "b1", multilineConcatTag: ""}, Prefix: bob, Command: "PRIVMSG", Params: []string{"#go", "line2"}})
	uc.WriteMessage(&irc.Message{Command: "BATCH", Params: []string{"-b1"}})

	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"time": ts(3)}, Prefix: bob, Command: "TOPIC", Params: []string{"#go", "Multiline topic"}})

	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"msgid": "ml-b", "time": ts(4)}, Prefix: bob, Command: "BATCH", Params: []string{"+b2", "draft/multiline", "#go"}})
	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"batch": "b2"}, Prefix: bob, Command: "PRIVMSG", Params: []string{"#go", "second1"}})
	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"batch": "b2"}, Prefix: bob, Command: "PRIVMSG", Params: []string{"#go", "second2"}})
	uc.WriteMessage(&irc.Message{Command: "BATCH", Params: []string{"-b2"}})

	uc.WriteMessage(&irc.Message{Tags: irc.Tags{"time": ts(5)}, Prefix: bob, Command: "PART", Params: []string{"#go", "bye"}})
	roundtrip(t, uc)

	// Helper to summarize replayed chathistory/playback events in order.
	summarize := func(t *testing.T, msgs []*irc.Message) []string {
		t.Helper()
		var out []string
		for _, m := range msgs {
			if _, ok := m.Tags[multilineGroupTag]; ok {
				t.Errorf("internal multiline tag leaked: %v", m)
			}
			switch {
			case m.Command == "BATCH" && len(m.Params) >= 2 && strings.HasPrefix(m.Params[0], "+"):
				out = append(out, "BATCH+"+m.Params[1])
			case m.Command == "BATCH" && len(m.Params) == 1 && strings.HasPrefix(m.Params[0], "-"):
				out = append(out, "BATCH-")
			case m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == "*buffextras" && len(m.Params) == 2:
				if m.Tags["time"] == "" {
					t.Errorf("*buffextras NOTICE missing @time: %v", m)
				}
				out = append(out, "BUFFEXTRAS:"+m.Params[1])
			case m.Command == "PRIVMSG" && m.Prefix != nil && m.Prefix.Name == "bob" && len(m.Params) == 2:
				out = append(out, "PRIVMSG:"+m.Params[1])
			}
		}
		return out
	}

	wantGrouped := []string{
		"BATCH+chathistory",
		"BUFFEXTRAS:" + testUsername + " (u@h) joined",
		"BUFFEXTRAS:bob (b@host) joined",
		"BATCH+draft/multiline",
		"PRIVMSG:line1",
		"PRIVMSG:",
		"PRIVMSG:line2",
		"BATCH-",
		"BUFFEXTRAS:bob changed the topic to: Multiline topic",
		"BATCH+draft/multiline",
		"PRIVMSG:second1",
		"PRIVMSG:second2",
		"BATCH-",
		"BUFFEXTRAS:bob (b@host) parted: bye",
		"BATCH-",
	}

	// 1) CHATHISTORY client with draft/multiline (no draft/event-playback):
	// must regroup multiline batches AND render buffextras NOTICEs in order.
	dcCH := createTestDownstream(t, srv)
	defer dcCH.Close()
	registerDownstreamConnCaps(t, dcCH, netRec, "message-tags", "server-time", "batch", "draft/multiline", "draft/chathistory")
	roundtrip(t, dcCH)

	dcCH.WriteMessage(&irc.Message{Command: "CHATHISTORY", Params: []string{"LATEST", "#go", "*", "50"}})
	if got := summarize(t, roundtrip(t, dcCH)); !reflect.DeepEqual(got, wantGrouped) {
		t.Errorf("CHATHISTORY+multiline+buffextras =\n%q\nwant:\n%q", got, wantGrouped)
	}

	// 2) znc.in/playback client WITHOUT draft/multiline:
	// *playback LIST includes #go and PLAY #go 0 replays buffextras NOTICEs + fallback lines.
	dcPB := createTestDownstream(t, srv)
	defer dcPB.Close()
	registerDownstreamConnCaps(t, dcPB, netRec, "znc.in/playback", "server-time", "batch")
	roundtrip(t, dcPB)

	dcPB.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{"*playback", "LIST"}})
	var sawListGo bool
	for _, m := range roundtrip(t, dcPB) {
		if m.Command == "PRIVMSG" && m.Prefix != nil && m.Prefix.Name == "*playback" && len(m.Params) >= 2 && strings.HasPrefix(m.Params[1], "#go ") {
			sawListGo = true
		}
	}
	if !sawListGo {
		t.Fatal("*playback LIST did not include #go")
	}

	dcPB.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{"*playback", "PLAY #go 0"}})
	wantFallback := []string{
		"BATCH+chathistory",
		"BUFFEXTRAS:" + testUsername + " (u@h) joined",
		"BUFFEXTRAS:bob (b@host) joined",
		"PRIVMSG:line1",
		"PRIVMSG:line2",
		"BUFFEXTRAS:bob changed the topic to: Multiline topic",
		"PRIVMSG:second1",
		"PRIVMSG:second2",
		"BUFFEXTRAS:bob (b@host) parted: bye",
		"BATCH-",
	}
	if got := summarize(t, roundtrip(t, dcPB)); !reflect.DeepEqual(got, wantFallback) {
		t.Errorf("*playback+buffextras (no multiline) =\n%q\nwant:\n%q", got, wantFallback)
	}

	// 3) znc.in/playback client WITH draft/multiline:
	// *playback PLAY #go 0 regroups multiline batches AND renders buffextras NOTICEs.
	dcPBML := createTestDownstream(t, srv)
	defer dcPBML.Close()
	registerDownstreamConnCaps(t, dcPBML, netRec, "znc.in/playback", "message-tags", "server-time", "batch", "draft/multiline")
	roundtrip(t, dcPBML)

	dcPBML.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{"*playback", "PLAY #go 0"}})
	if got := summarize(t, roundtrip(t, dcPBML)); !reflect.DeepEqual(got, wantGrouped) {
		t.Errorf("*playback+multiline+buffextras =\n%q\nwant:\n%q", got, wantGrouped)
	}
}
