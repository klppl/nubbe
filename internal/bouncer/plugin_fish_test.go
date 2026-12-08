package bouncer

import (
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/plugin"
	_ "github.com/klppl/nubbe/plugins/fish"
	"gopkg.in/irc.v4"
)

func readPluginMessage(t *testing.T, conn ircConn, command string) *irc.Message {
	t.Helper()
	for {
		msg, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read while waiting for %s: %v", command, err)
		}
		if msg.Command == command {
			return msg
		}
	}
}

func TestServer_pluginFish(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{Name: "fish"}}, plugin.Options{Logger: srv.Logger})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetPlugins(mgr)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	uc.SetReadDeadline(time.Now().Add(5 * time.Second))
	uc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	registerUpstreamConn(t, uc)
	uc.WriteMessage(&irc.Message{
		Prefix: testServerPrefix, Command: "CAP",
		Params: []string{testUsername, "NEW", "message-tags labeled-response echo-message"},
	})
	if cap := readPluginMessage(t, uc, "CAP"); cap.Params[0] != "REQ" || !strings.Contains(cap.Params[1], "echo-message") {
		t.Fatalf("unexpected capability request: %v", cap)
	}
	uc.WriteMessage(&irc.Message{
		Prefix: testServerPrefix, Command: "CAP",
		Params: []string{testUsername, "ACK", "message-tags labeled-response echo-message"},
	})
	roundtrip(t, uc)

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	dc.SetReadDeadline(time.Now().Add(5 * time.Second))
	dc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	dc.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"REQ", "echo-message"}})
	readPluginMessage(t, dc, "CAP")
	dc.WriteMessage(&irc.Message{Command: "CAP", Params: []string{"END"}})
	registerDownstreamConn(t, dc, network)

	dc.WriteMessage(&irc.Message{
		Command: "PRIVMSG", Params: []string{serviceNick, "fish setkey alice 0123456789abcdef"},
	})
	for {
		msg := readPluginMessage(t, dc, "PRIVMSG")
		if msg.Prefix != nil && msg.Prefix.Name == serviceNick {
			if !strings.Contains(msg.Params[1], "Saved FiSH CBC key") {
				t.Fatalf("setkey did not succeed: %v", msg)
			}
			break
		}
	}

	dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{"alice", "hello upstream"}})
	wire := readPluginMessage(t, uc, "PRIVMSG")
	if wire.Params[0] != "alice" || !strings.HasPrefix(wire.Params[1], "+OK *") {
		t.Fatal("upstream did not receive encrypted message for alice")
	}
	wire.Prefix = &irc.Prefix{Name: testUsername, User: "u", Host: "host"}
	uc.WriteMessage(wire)
	if echo := readPluginMessage(t, dc, "PRIVMSG"); echo.Params[1] != "hello upstream" {
		t.Fatalf("wrong echo plaintext: %v", echo)
	}

	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "alice", User: "u", Host: "host"},
		Command: "PRIVMSG", Params: []string{testUsername, "+OK *MTIzNDU2NziZ+aIvKn82e/di5QHlV5IE"},
	})
	if inbound := readPluginMessage(t, dc, "PRIVMSG"); inbound.Params[1] != "fish test" {
		t.Fatalf("wrong inbound plaintext: %v", inbound)
	}

	// Fragment ordering: send a long multi-chunk message followed immediately by
	// a second message. All fragments of message 1 must reach upstream before
	// message 2 (no interleaving).
	longMsg := strings.Repeat("abcdef0123", 40) // 400 bytes -> splits into multiple encrypted lines
	dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{"alice", longMsg}})
	dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{"alice", "SECOND"}})

	var wireLines []*irc.Message
	for {
		m := readPluginMessage(t, uc, "PRIVMSG")
		wireLines = append(wireLines, m)
		// Echo each encrypted line back through upstream so FiSH decrypts it
		// for us on dc, letting us inspect the exact plaintext order.
		echo := m.Copy()
		echo.Prefix = &irc.Prefix{Name: testUsername, User: "u", Host: "host"}
		uc.WriteMessage(echo)
		plain := readPluginMessage(t, dc, "PRIVMSG")
		if plain.Params[1] == "SECOND" {
			break
		}
		if len(wireLines) > 10 {
			t.Fatalf("too many wire lines waiting for SECOND: %d", len(wireLines))
		}
	}
	if len(wireLines) < 3 {
		t.Fatalf("expected >= 2 fragments plus SECOND, got %d messages", len(wireLines))
	}
	// Verify no extra fragments arrive after SECOND.
	roundtrip(t, uc)
	for _, m := range roundtrip(t, dc) {
		if m.Command == "PRIVMSG" {
			t.Fatalf("fragment arrived out of order after SECOND: %v", m)
		}
	}
}
