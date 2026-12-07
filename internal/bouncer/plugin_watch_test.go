package bouncer

import (
	"strings"
	"testing"

	"gopkg.in/irc.v4"

	_ "github.com/klppl/nubbe/plugins/watch"
)

// TestServer_pluginWatch checks join/quit alerts reach clients and that the
// BouncerServ commands answer from the recorded state.
func TestServer_pluginWatch(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv, host := startPluginServer(t, db, "watch", map[string]string{"nicks": "bob"}, network.Name)
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, network)
	roundtrip(t, dc)

	uc.WriteMessage(&irc.Message{Prefix: &irc.Prefix{Name: "carol", User: "c", Host: "host"}, Command: "QUIT", Params: []string{"unwatched"}})
	uc.WriteMessage(&irc.Message{Prefix: &irc.Prefix{Name: "Bob", User: "b", Host: "host"}, Command: "QUIT", Params: []string{"Ping timeout"}})
	roundtrip(t, uc)

	var notices []string
	for _, m := range roundtrip(t, dc) {
		if m.Command == "NOTICE" && m.Prefix != nil && m.Prefix.Name == serviceNick {
			if m.Params[0] != testUsername {
				t.Errorf("notice target = %q", m.Params[0])
			}
			notices = append(notices, m.Params[1])
		}
	}
	if len(notices) != 1 || notices[0] != "watch: Bob quit (Ping timeout)" {
		t.Fatalf("notices = %q", notices)
	}

	sendService := func(cmd string) string {
		dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{serviceNick, cmd}})
		var replies []string
		for _, m := range roundtrip(t, dc) {
			if m.Command == "PRIVMSG" && m.Prefix != nil && m.Prefix.Name == serviceNick && len(m.Params) >= 2 {
				replies = append(replies, m.Params[1])
			}
		}
		return strings.Join(replies, "\n")
	}

	if out := sendService("seen bob"); !strings.Contains(out, "bob was last seen") || !strings.Contains(out, "quitting (Ping timeout)") {
		t.Fatalf("seen bob = %q", out)
	}
	if out := sendService("watch add dave"); !strings.Contains(out, "now watching dave") {
		t.Fatalf("watch add = %q", out)
	}
	if got := host.Setting(testUsername, network.Name, "nicks"); got != "bob\ndave" {
		t.Fatalf("nicks setting = %q", got)
	}
	out := sendService("watch list")
	if !strings.Contains(out, "bob: last seen") || !strings.Contains(out, "dave: never seen") {
		t.Fatalf("watch list = %q", out)
	}
}
