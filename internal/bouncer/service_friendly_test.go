package bouncer

import (
	"strings"
	"testing"

	"gopkg.in/irc.v4"
)

func TestClosestWord(t *testing.T) {
	candidates := []string{"network", "plugin", "channel", "server", "fish"}
	for word, want := range map[string]string{
		"plugn":   "plugin",
		"netwrok": "network",
		"sever":   "server",
		"fsh":     "fish",
		"zzzzzz":  "",
		"x":       "",
	} {
		if got := closestWord(word, candidates); got != want {
			t.Errorf("closestWord(%q) = %q, want %q", word, got, want)
		}
	}
}

// TestServer_friendlyService checks the *nubbe alias, plugin-first commands,
// suggestions and server administration from IRC.
func TestServer_friendlyService(t *testing.T) {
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

	send := func(to, cmd string) string {
		t.Helper()
		dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{to, cmd}})
		var replies []string
		for _, m := range roundtrip(t, dc) {
			if m.Command != "PRIVMSG" || m.Prefix == nil || len(m.Params) < 2 {
				continue
			}
			if m.Prefix.Name != to {
				t.Errorf("reply to %q came from %q", to, m.Prefix.Name)
			}
			replies = append(replies, m.Params[1])
		}
		return strings.Join(replies, "\n")
	}

	if out := send("*nubbe", "help"); !strings.Contains(out, `Type "help <topic>"`) || !strings.Contains(out, "plugin") {
		t.Fatalf("help = %q", out)
	}
	if out := send("*status", "plugn"); !strings.Contains(out, `did you mean "plugin"`) {
		t.Fatalf("typo = %q", out)
	}
	if out := send("*nubbe", "plugins"); !strings.Contains(out, "watch [enabled]") {
		t.Fatalf("plugins = %q", out)
	}
	if out := send("*nubbe", "watch"); !strings.Contains(out, "watch [enabled") || !strings.Contains(out, "try: plugin watch on|off") {
		t.Fatalf("watch = %q", out)
	}
	if out := send("*nubbe", "plugin watch seen bob"); !strings.Contains(out, "bob") {
		t.Fatalf("plugin watch seen = %q", out)
	}
	if out := send("*nubbe", "plugin watch set nicks carol"); !strings.Contains(out, "updated watch nicks on network "+network.Name) {
		t.Fatalf("set = %q", out)
	}
	if got := host.Setting(testUsername, network.Name, "nicks"); got != "carol" {
		t.Fatalf("nicks = %q", got)
	}
	if out := send(serviceNick, "plugin watch off"); !strings.Contains(out, `disabled plugin "watch"`) {
		t.Fatalf("off = %q", out)
	}
	if host.Enabled(testUsername, network.Name) {
		t.Fatal("watch still enabled")
	}
	if out := send("*nubbe", "plugin watch bogus"); !strings.Contains(out, `plugin watch has no command "bogus"`) {
		t.Fatalf("bogus = %q", out)
	}
	if out := send("*nubbe", "server settings"); !strings.Contains(out, "must be an admin") {
		t.Fatalf("non-admin server settings = %q", out)
	}
}

// TestServer_serviceServerSettings changes a server setting from IRC.
func TestServer_serviceServerSettings(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	user.Admin = true
	if err := db.StoreUser(t.Context(), user); err != nil {
		t.Fatal(err)
	}
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv, _ := startPluginServer(t, db, "watch", nil, network.Name)
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, network)
	roundtrip(t, dc)

	send := func(cmd string) string {
		t.Helper()
		dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{"*nubbe", cmd}})
		var replies []string
		for _, m := range roundtrip(t, dc) {
			if m.Command == "PRIVMSG" && len(m.Params) >= 2 {
				replies = append(replies, m.Params[1])
			}
		}
		return strings.Join(replies, "\n")
	}

	if out := send("server set title My bouncer"); out != "updated title" {
		t.Fatalf("server set = %q", out)
	}
	if got := srv.Config().Title; got != "My bouncer" {
		t.Fatalf("title = %q", got)
	}
	if out := send("server settings"); !strings.Contains(out, "title: My bouncer [set here]") {
		t.Fatalf("server settings = %q", out)
	}
	if out := send("server reset title"); !strings.Contains(out, "back to the config file value") {
		t.Fatalf("server reset = %q", out)
	}
	if out := send("server set colour blue"); !strings.Contains(out, `unknown setting "colour"`) {
		t.Fatalf("unknown setting = %q", out)
	}
	if out := send("server plugin list"); !strings.Contains(out, "loaded:") || !strings.Contains(out, "watch") {
		t.Fatalf("server plugin list = %q", out)
	}
}
