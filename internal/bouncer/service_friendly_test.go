package bouncer

import (
	"strings"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/plugin"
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
	if out := send("*nubbe", "watch"); !strings.Contains(out, "watch [enabled") || !strings.Contains(out, "turn it on or off: plugin watch on|off") ||
		!strings.Contains(out, "to change a setting, type: plugin watch set nicks <value>   (short: watch nicks <value>)") {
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
	if out := send("*nubbe", "plugin watch bogus"); !strings.Contains(out, `watch has no setting or command "bogus"`) || !strings.Contains(out, "settings: nicks, notify") {
		t.Fatalf("bogus = %q", out)
	}

	// The plugin name first works for settings, verbs and help, too.
	if out := send("*nubbe", "watch nicks dave"); !strings.Contains(out, "updated watch nicks on network "+network.Name) {
		t.Fatalf("watch nicks = %q", out)
	}
	if got := host.Setting(testUsername, network.Name, "nicks"); got != "dave" {
		t.Fatalf("nicks after shortcut = %q", got)
	}
	if out := send("*nubbe", "watch nicks"); !strings.Contains(out, `give a value: "plugin watch set nicks <value>"`) {
		t.Fatalf("watch nicks without value = %q", out)
	}
	if out := send("*nubbe", "watch on"); !strings.Contains(out, `enabled plugin "watch"`) {
		t.Fatalf("watch on = %q", out)
	}
	if out := send("*nubbe", "watch help"); !strings.Contains(out, "watch list") {
		t.Fatalf("watch help = %q", out)
	}
	if out := send("*nubbe", "watch bogus"); !strings.Contains(out, `watch has no setting or command "bogus"`) || strings.Contains(out, "did you mean") {
		t.Fatalf("watch bogus = %q", out)
	}
	// The plugin's own multi-word commands still win.
	if out := send("*nubbe", "watch list"); strings.Contains(out, "error") {
		t.Fatalf("watch list = %q", out)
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

// TestServer_pluginSettingShortcut covers "qauth username alx" next to
// qauth's own "qauth set <username> <password>" command.
func TestServer_pluginSettingShortcut(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv, host := startPluginServer(t, db, "qauth", nil, network.Name)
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

	if out := send("qauth username alx"); !strings.Contains(out, "updated qauth username on network "+network.Name) {
		t.Fatalf("qauth username = %q", out)
	}
	if got := host.Setting(testUsername, network.Name, "username"); got != "alx" {
		t.Fatalf("username = %q", got)
	}
	// qauth's own command keeps its meaning: username and password.
	send("qauth set bob hunter2")
	if got := host.Setting(testUsername, network.Name, "username"); got != "bob" {
		t.Fatalf("username after qauth set = %q", got)
	}
	if out := send("qauth"); !strings.Contains(out, "to change a setting, type: plugin qauth set username <value>   (short: qauth username <value>)") {
		t.Fatalf("qauth = %q", out)
	}
	if out := send("qauth help"); !strings.Contains(out, "qauth set") || strings.Contains(out, "not found") {
		t.Fatalf("qauth help = %q", out)
	}
}

func TestService_helpPluginUsageAndAdminCommandVisibility(t *testing.T) {
	db := createTempSqliteDB(t)
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	mgr, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: "qauth"},
		{Name: "fail2ban"},
	}, plugin.Options{Logger: srv.Logger})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	srv.SetPlugins(mgr)
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(srv.Shutdown)

	svc := srv.AdminService()
	ctx := t.Context()
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateUser(ctx, "boss", adminapi.UserParams{Password: ptr(testPassword), Admin: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	alice := srv.getUser("alice")
	boss := srv.getUser("boss")

	// Describing qauth suggests a full command name, and "help qauth" prints
	// subcommand usages instead of looping back to the overview card.
	descLines, err := runServiceAs(t, srv, alice, "qauth")
	if err != nil {
		t.Fatalf("qauth: %v", err)
	}
	desc := strings.Join(descLines, "\n")
	if !strings.Contains(desc, `type "help qauth status" for usage`) {
		t.Fatalf("qauth describe hint = %q", desc)
	}
	helpLines, err := runServiceAs(t, srv, alice, "help qauth")
	if err != nil {
		t.Fatalf("help qauth: %v", err)
	}
	helpOut := strings.Join(helpLines, "\n")
	if !strings.Contains(helpOut, "qauth set") || !strings.Contains(helpOut, "qauth status") || strings.Contains(helpOut, "turn it on or off:") {
		t.Fatalf("help qauth looped or missed usage:\n%s", helpOut)
	}

	// Non-admins must not see admin-only fail2ban commands in help or errors.
	if out, err := runServiceAs(t, srv, alice, "help fail2ban"); err == nil {
		t.Fatalf("non-admin help fail2ban succeeded: %v", out)
	} else if strings.Contains(err.Error(), "commands:") {
		t.Fatalf("non-admin error leaked admin commands: %v", err)
	}
	if _, err := runServiceAs(t, srv, alice, "fail2ban bogus"); err == nil {
		t.Fatal("non-admin fail2ban bogus succeeded")
	} else if strings.Contains(err.Error(), "commands:") {
		t.Fatalf("non-admin unknownPluginWord leaked admin commands: %v", err)
	}

	// Admins do see fail2ban command usage via "help fail2ban".
	adminHelp, err := runServiceAs(t, srv, boss, "help fail2ban")
	if err != nil {
		t.Fatalf("admin help fail2ban: %v", err)
	}
	if got := strings.Join(adminHelp, "\n"); !strings.Contains(got, "fail2ban") || !strings.Contains(got, "unban") {
		t.Fatalf("admin help fail2ban = %q", got)
	}
}
