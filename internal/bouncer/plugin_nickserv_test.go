package bouncer

import (
	"context"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugins/nickserv"
	"github.com/klppl/nubbe/plugins/qauth"
)

func TestPluginRenamedSettings(t *testing.T) {
	ctx := context.Background()
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()
	srv := NewServer(db)
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{Name: "nickserv"}, {Name: "qauth"}}, plugin.Options{})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetPlugins(mgr)
	svc := srv.AdminService()
	for _, tt := range []struct{ name, key, legacy string }{
		{"nickserv", nickserv.KeyKeepNick, "keepnick"},
		{"qauth", qauth.KeyHideHost, "hidehost"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := db.StorePluginData(ctx, user.ID, &database.PluginData{
				Plugin: tt.name, NetworkID: network.ID, Kind: plugin.KindSetting, Key: tt.legacy, Value: "false",
			}); err != nil {
				t.Fatal(err)
			}
			srv.pluginData.invalidate(user.Username)
			host := mgr.HostFor(tt.name)
			if host.SettingBool(user.Username, network.GetName(), tt.key) {
				t.Fatal("canonical name ignored existing legacy value")
			}
			plugins, err := svc.ListUserPlugins(ctx, user.Username, network.ID)
			if err != nil {
				t.Fatal(err)
			}
			st := findSetting(t, findPlugin(t, plugins, tt.name), tt.key)
			if !st.IsSet || st.Value != "false" || st.LegacyKey != tt.legacy {
				t.Fatalf("listed setting = %+v", st)
			}
			if err := svc.SetUserPluginSettings(ctx, user.Username, network.ID, tt.name, map[string]string{tt.legacy: "true"}); err != nil {
				t.Fatal(err)
			}
			if !host.SettingBool(user.Username, network.GetName(), tt.key) {
				t.Fatal("legacy name failed to update canonical setting")
			}
			if err := host.SetSetting(ctx, user.Username, network.GetName(), tt.key, "false"); err != nil {
				t.Fatal(err)
			}
			if host.SettingBool(user.Username, network.GetName(), tt.legacy) {
				t.Fatal("legacy name failed to read update through canonical spelling")
			}
			infos := mgr.PluginInfos()
			if configSettingMayBeSecret(infos, tt.name, tt.legacy) {
				t.Fatal("legacy spelling incorrectly classified as secret on export")
			}
			for _, key := range []string{tt.key, tt.legacy} {
				rows, err := configImportSettings(mgr, infos, network.GetName(), []adminapi.AccountConfigSetting{
					{Plugin: tt.name, Key: key, Value: "false"},
				}, false)
				if err != nil || len(rows) != 1 || rows[0].Key != tt.legacy {
					t.Fatalf("import of %q returned %+v, %v", key, rows, err)
				}
			}
		})
	}
}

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
