package bouncer

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/plugin"
)

const (
	userPluginsTestName  = "test-userplugins"
	userPluginsOptInName = "test-userplugins-optin"
)

type userPluginsTestPlugin struct{ name string }

func init() {
	plugin.Register(func() plugin.Plugin { return &userPluginsTestPlugin{name: userPluginsTestName} })
	plugin.Register(func() plugin.Plugin { return &userPluginsTestPlugin{name: userPluginsOptInName} })
}

func (p *userPluginsTestPlugin) Name() string        { return p.name }
func (p *userPluginsTestPlugin) Description() string { return "settings of every type" }
func (p *userPluginsTestPlugin) OptIn() bool         { return p.name == userPluginsOptInName }

func (p *userPluginsTestPlugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{Key: "greeting", Label: "Greeting", Type: plugin.SettingText, Default: "hi"},
		{Key: "count", Type: plugin.SettingNumber, Default: "3"},
		{Key: "loud", Type: plugin.SettingBool},
		{Key: "color", Type: plugin.SettingSelect, Options: []string{"red", "blue"}},
		{Key: "password", Type: plugin.SettingSecret},
		{Key: "masks", Type: plugin.SettingList, Scope: plugin.ScopeNetwork},
		{Key: "net-secret", Type: plugin.SettingSecret, Scope: plugin.ScopeNetwork},
	}
}

func (p *userPluginsTestPlugin) Commands() []plugin.Command {
	if p.name != userPluginsTestName {
		return nil
	}
	return []plugin.Command{{
		Name: "userplugins-test-ping",
		Handler: func(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
			cmdCtx.Reply("pong")
			return nil
		},
	}}
}

// startUserPluginsTestServer starts a server with the test plugins loaded,
// a user and a disabled network.
func startUserPluginsTestServer(t *testing.T) (*Server, adminapi.Service, *plugin.Manager, int64) {
	t.Helper()
	db := createTempSqliteDB(t)
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{Name: userPluginsTestName}, {Name: userPluginsOptInName}}, plugin.Options{Logger: srv.Logger})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	srv.SetPlugins(mgr)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	t.Cleanup(srv.Shutdown)
	svc := srv.AdminService()
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatal(err)
	}
	n, err := svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{Name: ptr("net"), Addr: ptr("ircs://irc.example.org"), Enabled: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	return srv, svc, mgr, n.ID
}

func findPlugin(t *testing.T, plugins []adminapi.UserPlugin, name string) adminapi.UserPlugin {
	t.Helper()
	for _, p := range plugins {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("plugin %q not listed in %+v", name, plugins)
	return adminapi.UserPlugin{}
}

func findSetting(t *testing.T, p adminapi.UserPlugin, key string) adminapi.UserPluginSetting {
	t.Helper()
	for _, st := range p.Settings {
		if st.Key == key {
			return st
		}
	}
	t.Fatalf("setting %q not listed in %+v", key, p.Settings)
	return adminapi.UserPluginSetting{}
}

func listPlugin(t *testing.T, svc adminapi.Service, user string, networkID int64, name string) adminapi.UserPlugin {
	t.Helper()
	plugins, err := svc.ListUserPlugins(context.Background(), user, networkID)
	if err != nil {
		t.Fatalf("ListUserPlugins(%q, %d): %v", user, networkID, err)
	}
	return findPlugin(t, plugins, name)
}

func TestAdminService_userPluginsNoPlugins(t *testing.T) {
	_, svc := startAdminTestServer(t)
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ListUserPlugins(ctx, testUsername, 0); !errors.Is(err, adminapi.ErrInvalid) || !strings.Contains(err.Error(), "no plugins") {
		t.Fatalf("ListUserPlugins without plugins: %v", err)
	}
	if err := svc.SetUserPluginEnabled(ctx, testUsername, 0, "x", nil); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("SetUserPluginEnabled without plugins: %v", err)
	}
	if err := svc.SetUserPluginSettings(ctx, testUsername, 0, "x", map[string]string{"a": "b"}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("SetUserPluginSettings without plugins: %v", err)
	}
}

func TestAdminService_userPluginsEnabled(t *testing.T) {
	_, svc, mgr, netID := startUserPluginsTestServer(t)
	ctx := context.Background()
	host := mgr.HostFor(userPluginsTestName)

	p := listPlugin(t, svc, testUsername, 0, userPluginsTestName)
	if !p.Enabled || p.EnabledOverride != nil || p.OptIn || p.Description != "settings of every type" {
		t.Fatalf("default plugin = %+v", p)
	}
	if p := listPlugin(t, svc, testUsername, 0, userPluginsOptInName); p.Enabled || !p.OptIn {
		t.Fatalf("opt-in plugin = %+v", p)
	}

	// User-wide override, inherited by the network.
	if err := svc.SetUserPluginEnabled(ctx, testUsername, 0, userPluginsTestName, ptr(false)); err != nil {
		t.Fatal(err)
	}
	if p := listPlugin(t, svc, testUsername, 0, userPluginsTestName); p.Enabled || p.EnabledOverride == nil || *p.EnabledOverride {
		t.Fatalf("after user-wide disable: %+v", p)
	}
	if p := listPlugin(t, svc, testUsername, netID, userPluginsTestName); p.Enabled || p.EnabledOverride != nil {
		t.Fatalf("network after user-wide disable: %+v", p)
	}
	if host.Enabled(testUsername, "net") {
		t.Fatal("host reports enabled")
	}

	// Network override wins.
	if err := svc.SetUserPluginEnabled(ctx, testUsername, netID, userPluginsTestName, ptr(true)); err != nil {
		t.Fatal(err)
	}
	if p := listPlugin(t, svc, testUsername, netID, userPluginsTestName); !p.Enabled || p.EnabledOverride == nil || !*p.EnabledOverride {
		t.Fatalf("network after network enable: %+v", p)
	}
	if !host.Enabled(testUsername, "net") || host.Enabled(testUsername, "") {
		t.Fatal("host state mismatch after network enable")
	}

	// Inherit removes overrides.
	for _, id := range []int64{netID, 0} {
		if err := svc.SetUserPluginEnabled(ctx, testUsername, id, userPluginsTestName, nil); err != nil {
			t.Fatal(err)
		}
	}
	if p := listPlugin(t, svc, testUsername, netID, userPluginsTestName); !p.Enabled || p.EnabledOverride != nil {
		t.Fatalf("network after inherit: %+v", p)
	}

	for _, tc := range []struct {
		user   string
		id     int64
		plugin string
	}{
		{"nobody", 0, userPluginsTestName},
		{testUsername, netID + 100, userPluginsTestName},
		{testUsername, -1, userPluginsTestName},
		{testUsername, 0, "nope"},
	} {
		if err := svc.SetUserPluginEnabled(ctx, tc.user, tc.id, tc.plugin, ptr(true)); !errors.Is(err, adminapi.ErrNotFound) {
			t.Errorf("SetUserPluginEnabled(%+v): want not found, got %v", tc, err)
		}
	}
	if _, err := svc.ListUserPlugins(ctx, "nobody", 0); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("ListUserPlugins(nobody): %v", err)
	}
	if _, err := svc.ListUserPlugins(ctx, testUsername, netID+100); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("ListUserPlugins(unknown network): %v", err)
	}
}

func TestAdminService_userPluginSettings(t *testing.T) {
	_, svc, mgr, netID := startUserPluginsTestServer(t)
	ctx := context.Background()
	host := mgr.HostFor(userPluginsTestName)

	p := listPlugin(t, svc, testUsername, 0, userPluginsTestName)
	if len(p.Settings) != 5 {
		t.Fatalf("user-wide settings = %+v", p.Settings)
	}
	if st := findSetting(t, p, "greeting"); st.IsSet || st.Value != "" || st.Default != "hi" || st.Label != "Greeting" || st.Type != "text" || st.Scope != "user" {
		t.Fatalf("greeting = %+v", st)
	}
	if st := findSetting(t, p, "color"); len(st.Options) != 2 {
		t.Fatalf("color = %+v", st)
	}

	err := svc.SetUserPluginSettings(ctx, testUsername, 0, userPluginsTestName, map[string]string{
		"greeting": "hello",
		"count":    " 42 ",
		"loud":     "1",
		"color":    "blue",
		"password": "test-secret-value",
	})
	if err != nil {
		t.Fatalf("SetUserPluginSettings: %v", err)
	}
	p = listPlugin(t, svc, testUsername, 0, userPluginsTestName)
	for key, want := range map[string]string{"greeting": "hello", "count": "42", "loud": "true", "color": "blue", "password": ""} {
		if st := findSetting(t, p, key); !st.IsSet || st.Value != want {
			t.Errorf("%s = %+v, want %q", key, st, want)
		}
	}
	if got := host.Setting(testUsername, "", "password"); got != "test-secret-value" {
		t.Fatalf("host secret = %q", got)
	}

	// All or nothing.
	err = svc.SetUserPluginSettings(ctx, testUsername, 0, userPluginsTestName, map[string]string{"greeting": "changed", "count": "many"})
	if !errors.Is(err, adminapi.ErrInvalid) || !strings.Contains(err.Error(), "count") {
		t.Fatalf("invalid number: %v", err)
	}
	if got := host.Setting(testUsername, "", "greeting"); got != "hello" {
		t.Fatalf("greeting written despite invalid batch: %q", got)
	}
	for _, values := range []map[string]string{
		{"color": "green"},
		{"loud": "maybe"},
		{"greeting": "two\nlines"},
		{"nope": "x"},
		{plugin.EnabledKey: "true"},
		{"masks": "a"}, // network setting at user scope
	} {
		if err := svc.SetUserPluginSettings(ctx, testUsername, 0, userPluginsTestName, values); !errors.Is(err, adminapi.ErrInvalid) {
			t.Errorf("SetUserPluginSettings(%v): want invalid, got %v", values, err)
		}
	}
	if err := svc.SetUserPluginSettings(ctx, testUsername, netID, userPluginsTestName, map[string]string{"greeting": "x"}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Errorf("user setting at network scope: %v", err)
	}
	if err := svc.SetUserPluginSettings(ctx, testUsername, 0, "nope", map[string]string{"a": "b"}); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("unknown plugin: %v", err)
	}

	// Reset.
	if err := svc.SetUserPluginSettings(ctx, testUsername, 0, userPluginsTestName, map[string]string{"greeting": "", "password": ""}); err != nil {
		t.Fatal(err)
	}
	p = listPlugin(t, svc, testUsername, 0, userPluginsTestName)
	if st := findSetting(t, p, "greeting"); st.IsSet {
		t.Fatalf("greeting after reset = %+v", st)
	}
	if st := findSetting(t, p, "password"); st.IsSet {
		t.Fatalf("password after reset = %+v", st)
	}
	if got := host.Setting(testUsername, "", "greeting"); got != "hi" {
		t.Fatalf("greeting after reset = %q", got)
	}

	// Network settings.
	if err := svc.SetUserPluginSettings(ctx, testUsername, netID, userPluginsTestName, map[string]string{"masks": "a\r\n\n b \n", "net-secret": "test-network-secret"}); err != nil {
		t.Fatal(err)
	}
	np := listPlugin(t, svc, testUsername, netID, userPluginsTestName)
	if len(np.Settings) != 2 {
		t.Fatalf("network settings = %+v", np.Settings)
	}
	if st := findSetting(t, np, "masks"); st.Value != "a\nb" {
		t.Fatalf("masks = %+v", st)
	}
	if st := findSetting(t, np, "net-secret"); !st.IsSet || st.Value != "" {
		t.Fatalf("net-secret = %+v", st)
	}
	if got := host.Setting(testUsername, "net", "masks"); got != "a\nb" {
		t.Fatalf("host masks = %q", got)
	}
}

func TestAdminService_userPluginsOfflineUser(t *testing.T) {
	srv, svc, _, _ := startUserPluginsTestServer(t)
	ctx := context.Background()
	// A user stored in the database but not loaded by the server.
	record := &database.User{Username: "offline"}
	if err := srv.db.StoreUser(ctx, record); err != nil {
		t.Fatal(err)
	}
	net := database.NewNetwork("ircs://irc.example.org")
	net.Name = "elsewhere"
	if err := srv.db.StoreNetwork(ctx, record.ID, net); err != nil {
		t.Fatal(err)
	}
	if srv.getUser("offline") != nil {
		t.Fatal("offline user is running")
	}
	if err := svc.SetUserPluginSettings(ctx, "offline", net.ID, userPluginsTestName, map[string]string{"masks": "x"}); err != nil {
		t.Fatalf("SetUserPluginSettings offline: %v", err)
	}
	if st := findSetting(t, listPlugin(t, svc, "offline", net.ID, userPluginsTestName), "masks"); st.Value != "x" {
		t.Fatalf("masks = %+v", st)
	}
}

func TestService_plugin(t *testing.T) {
	srv, _, mgr, _ := startUserPluginsTestServer(t)
	u := srv.getUser(testUsername)
	host := mgr.HostFor(userPluginsTestName)
	run := func(line string) string {
		t.Helper()
		out, err := runServiceAs(t, srv, u, line)
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		return strings.Join(out, "\n")
	}

	out := run("plugin list")
	if !strings.Contains(out, userPluginsTestName+" [enabled]") || !strings.Contains(out, userPluginsOptInName+" [disabled, opt-in]") {
		t.Fatalf("plugin list = %q", out)
	}
	run("plugin enable " + userPluginsOptInName)
	run("plugin disable " + userPluginsTestName + " -network net")
	if host.Enabled(testUsername, "net") || !host.Enabled(testUsername, "") {
		t.Fatal("disable -network not applied")
	}
	if out := run("plugin list -network net"); !strings.Contains(out, userPluginsTestName+" [disabled, set here]") {
		t.Fatalf("plugin list -network = %q", out)
	}
	run("plugin inherit " + userPluginsTestName + " -network=net")
	if !host.Enabled(testUsername, "net") {
		t.Fatal("inherit not applied")
	}

	run("plugin set " + userPluginsTestName + " greeting hello there")
	run("plugin set " + userPluginsTestName + " password test-secret-value")
	run("plugin set " + userPluginsTestName + " masks -network net a 'b c'")
	if got := host.Setting(testUsername, "", "greeting"); got != "hello there" {
		t.Fatalf("greeting = %q", got)
	}
	if got := host.Setting(testUsername, "net", "masks"); got != "a\nb c" {
		t.Fatalf("masks = %q", got)
	}

	out = run("plugin show " + userPluginsTestName + " -network net")
	if strings.Contains(out, "test-secret-value") {
		t.Fatal("secret leaked by plugin show")
	}
	for _, want := range []string{"greeting (text): hello there", "password (secret): (set)", "count (number): (default: 3)", "masks (list, per network): a, b c", "on network net"} {
		if !strings.Contains(out, want) {
			t.Errorf("plugin show missing %q:\n%s", want, out)
		}
	}

	run("plugin reset " + userPluginsTestName + " greeting")
	if got := host.Setting(testUsername, "", "greeting"); got != "hi" {
		t.Fatalf("greeting after reset = %q", got)
	}

	// Plugin commands still dispatch.
	if out := run("userplugins-test-ping"); out != "pong" {
		t.Fatalf("plugin command = %q", out)
	}

	for _, line := range []string{
		"plugin enable nope",
		"plugin enable " + userPluginsTestName + " -network nope",
		"plugin set " + userPluginsTestName + " count many",
		"plugin set " + userPluginsTestName + " nope x",
		"plugin set " + userPluginsTestName + " masks x", // per network, no network selected
		"plugin set " + userPluginsTestName + " greeting",
		"plugin reset " + userPluginsTestName,
		"plugin show",
		"plugin list extra",
		"plugin list -network",
	} {
		if _, err := runServiceAs(t, srv, u, line); err == nil {
			t.Errorf("%q: expected an error", line)
		}
	}
}

func TestServerOnlyPluginOmittedAndAdminCommandNotBlocked(t *testing.T) {
	db := createTempSqliteDB(t)
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	mgr, err := plugin.NewManager([]plugin.PluginConfig{
		{Name: "fail2ban"},
		{Name: userPluginsTestName},
	}, plugin.Options{Logger: srv.Logger})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	srv.SetPlugins(mgr)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	t.Cleanup(srv.Shutdown)

	svc := srv.AdminService()
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, "boss", adminapi.UserParams{Password: ptr(testPassword), Admin: ptr(true)}); err != nil {
		t.Fatal(err)
	}

	// fail2ban is server-only and must not appear on per-user plugin lists.
	plugins, err := svc.ListUserPlugins(ctx, "boss", 0)
	if err != nil {
		t.Fatalf("ListUserPlugins: %v", err)
	}
	for _, p := range plugins {
		if p.Name == "fail2ban" {
			t.Fatalf("server-only plugin fail2ban appeared in ListUserPlugins: %+v", plugins)
		}
	}
	if err := svc.SetUserPluginEnabled(ctx, "boss", 0, "fail2ban", ptr(false)); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("SetUserPluginEnabled(fail2ban) = %v, want ErrInvalid", err)
	}

	// Even if a stale per-user enabled=false row exists in storage, admin
	// commands on fail2ban must still execute.
	if err := srv.pluginData.set(ctx, "fail2ban", plugin.KindSetting, "boss", "", plugin.EnabledKey, "false"); err != nil {
		t.Fatalf("pluginData.set: %v", err)
	}
	boss := srv.getUser("boss")
	out, err := runServiceAs(t, srv, boss, "fail2ban list")
	if err != nil {
		t.Fatalf("fail2ban list failed when disabled per-user: %v", err)
	}
	if len(out) == 0 {
		t.Fatal("expected output from fail2ban list")
	}
}
