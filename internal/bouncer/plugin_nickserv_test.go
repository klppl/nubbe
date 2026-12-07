package bouncer

import (
	"context"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
	_ "github.com/klppl/nubbe/plugins/nickserv"
)

// TestServer_pluginNickServ registers on a fallback nick: the plugin must
// identify before channels are joined, ghost the desired nick and take it
// back.
func TestServer_pluginNickServ(t *testing.T) {
	const password = "hunter2secret"
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()
	if err := db.StoreChannel(context.Background(), network.ID, &database.Channel{Name: "#held"}); err != nil {
		t.Fatalf("StoreChannel: %v", err)
	}

	srv, _ := startPluginServer(t, db, "nickserv", map[string]string{"password": password, "nick": testUsername}, network.Name)
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()

	// Registration, with the desired nick taken.
	expectMessage(t, uc, "CAP")
	expectMessage(t, uc, "NICK")
	expectMessage(t, uc, "USER")
	uc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: irc.ERR_NICKNAMEINUSE, Params: []string{"*", testUsername, "Nickname is already in use"}})
	fallback := expectMessage(t, uc, "NICK").Params[0]
	if fallback == testUsername {
		t.Fatalf("no fallback nick: %q", fallback)
	}
	for _, m := range []*irc.Message{
		{Prefix: testServerPrefix, Command: irc.RPL_WELCOME, Params: []string{fallback, "Welcome!"}},
		{Prefix: testServerPrefix, Command: irc.RPL_YOURHOST, Params: []string{fallback, "Your host is nubbe-test-server"}},
		{Prefix: testServerPrefix, Command: irc.RPL_CREATED, Params: []string{fallback, "Who cares?"}},
		{Prefix: testServerPrefix, Command: irc.RPL_MYINFO, Params: []string{fallback, testServerPrefix.Name, "nubbe", "aiwroO", "OovaimnqpsrtklbeI"}},
		{Prefix: testServerPrefix, Command: irc.ERR_NOMOTD, Params: []string{fallback, "No MOTD"}},
	} {
		uc.WriteMessage(m)
	}

	msg := readUntil(t, uc, "IDENTIFY", func(m *irc.Message) bool {
		return m.Command == "PRIVMSG" && m.Params[0] == "NickServ"
	}, isJoin)
	if want := "IDENTIFY " + testUsername + " " + password; msg.Params[1] != want {
		t.Fatalf("got %q, want %q", msg.Params[1], want)
	}
	msg = readUntil(t, uc, "GHOST", func(m *irc.Message) bool {
		return m.Command == "PRIVMSG" && m.Params[0] == "NickServ"
	}, isJoin)
	if want := "GHOST " + testUsername + " " + password; msg.Params[1] != want {
		t.Fatalf("got %q, want %q", msg.Params[1], want)
	}
	for _, m := range roundtrip(t, uc) {
		if isJoin(m) {
			t.Fatalf("JOIN before identification: %v", m)
		}
	}

	nsPrefix := &irc.Prefix{Name: "NickServ", User: "NickServ", Host: "services."}
	uc.WriteMessage(&irc.Message{Prefix: nsPrefix, Command: "NOTICE", Params: []string{fallback, testUsername + " has been ghosted."}})
	readUntil(t, uc, "NICK", func(m *irc.Message) bool {
		return m.Command == "NICK" && m.Params[0] == testUsername
	}, isJoin)

	uc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: "900", Params: []string{fallback, fallback + "!u@host", testUsername, "You are now logged in as " + testUsername}})
	join := readUntil(t, uc, "JOIN", isJoin, nil)
	if join.Params[0] != "#held" {
		t.Fatalf("unexpected JOIN: %v", join)
	}
}
