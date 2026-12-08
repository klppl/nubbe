package bouncer

import (
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/plugin"
)

const lifecyclePluginName = "test-live-lifecycle"

type lifecyclePlugin struct {
	rejectInit bool
}

func init() {
	plugin.Register(func() plugin.Plugin { return &lifecyclePlugin{} })
}

func (*lifecyclePlugin) Name() string { return lifecyclePluginName }

func (p *lifecyclePlugin) Configure(cfg map[string][]string) error {
	if _, bad := cfg["reject"]; bad {
		return errors.New("configuration rejected")
	}
	_, p.rejectInit = cfg["reject-init"]
	return nil
}

func (p *lifecyclePlugin) Init(context.Context, plugin.Host) error {
	if p.rejectInit {
		return errors.New("initialization rejected")
	}
	return nil
}

func TestAdminServiceServerPluginLifecycle(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := t.Context()
	name := lifecyclePluginName
	for _, key := range []string{"reject", "reject-init"} {
		if err := svc.LoadServerPlugin(ctx, name, map[string][]string{key: {"bad"}}); !errors.Is(err, adminapi.ErrInvalid) {
			t.Fatalf("invalid load with %s = %v", key, err)
		}
	}
	if rows, err := srv.db.ListServerPlugins(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("invalid load persisted rows %v, %v", rows, err)
	}
	if err := svc.LoadServerPlugin(ctx, name, nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.LoadServerPlugin(ctx, "highlight", nil); err != nil {
		t.Fatal(err)
	}
	previous := srv.pluginManager()
	if err := svc.UpdateServerPluginConfig(ctx, name, map[string][]string{"reject": {"bad"}}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("invalid update = %v", err)
	}
	if previous != srv.pluginManager() {
		t.Fatal("invalid update replaced the active manager")
	}
	rows, err := srv.db.ListServerPlugins(ctx)
	if err != nil || len(rows) != 2 || rows[0].Name != name || len(rows[0].Config) != 0 {
		t.Fatalf("invalid update changed stored config: %v, %v", rows, err)
	}
	if err := srv.SetFilePlugins(ctx, []plugin.PluginConfig{{Name: "highlight", Config: map[string][]string{"keyword": {"file keyword"}}}}); err != nil {
		t.Fatal(err)
	}
	list, err := svc.ListServerPlugins(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if list[0].Name != "highlight" || list[0].Source != adminapi.PluginSourceConfig ||
		!slices.Equal(list[0].Values["keyword"], []string{"file keyword"}) {
		t.Fatalf("config-file plugin did not take precedence: %+v", list[0])
	}
	if err := svc.UnloadServerPlugin(ctx, "highlight"); !errors.Is(err, adminapi.ErrForbidden) {
		t.Fatalf("unload config-file plugin = %v", err)
	}
	if err := svc.UpdateServerPluginConfig(ctx, "highlight", nil); !errors.Is(err, adminapi.ErrForbidden) {
		t.Fatalf("edit config-file plugin = %v", err)
	}
	if err := srv.SetFilePlugins(ctx, nil); err != nil {
		t.Fatal(err)
	}
	list, err = svc.ListServerPlugins(ctx)
	if err != nil || list[1].Name != "highlight" || list[1].Source != adminapi.PluginSourceAdmin {
		t.Fatalf("admin plugin was not restored in position order: %+v, %v", list, err)
	}
	if err := svc.UnloadServerPlugin(ctx, name); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(srv.pluginManager().Plugins(), name) {
		t.Fatal("unloaded plugin still dispatches")
	}
}

func TestAdminServiceServerPluginLiveIRC(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)
	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, network)
	roundtrip(t, dc)

	send := func(text string) bool {
		t.Helper()
		uc.WriteMessage(&irc.Message{Prefix: &irc.Prefix{Name: "alice"}, Command: "PRIVMSG", Params: []string{testUsername, text}})
		roundtrip(t, uc)
		return slices.ContainsFunc(roundtrip(t, dc), func(m *irc.Message) bool {
			return m.Command == "PRIVMSG" && len(m.Params) == 2 && m.Params[1] == text
		})
	}
	ctx := t.Context()
	dir, err := os.MkdirTemp("", "nulive")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sockPath := filepath.Join(dir, "api.sock")
	listener, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	apiServer := httptest.NewUnstartedServer(httpapi.NewHandler(srv.AdminService(), srv.Logger))
	apiServer.Listener.Close()
	apiServer.Listener = listener
	apiServer.Start()
	defer apiServer.Close()
	svc := httpapi.NewClient(sockPath)
	defer svc.CloseIdleConnections()

	if !send("DROPME before load") {
		t.Fatal("message was dropped before plugin was loaded")
	}
	if err := svc.LoadServerPlugin(ctx, e2eTestPluginName, nil); err != nil {
		t.Fatal(err)
	}
	if send("DROPME while loaded") || !send("normal message") {
		t.Fatal("plugin hook did not filter the running connection")
	}
	data := &database.PluginData{Plugin: e2eTestPluginName, Kind: database.PluginDataKindData, Key: "example", Value: "retained"}
	if err := db.StorePluginData(ctx, user.ID, data); err != nil {
		t.Fatal(err)
	}
	if err := svc.UnloadServerPlugin(ctx, e2eTestPluginName); err != nil {
		t.Fatal(err)
	}
	if !send("DROPME after unload") {
		t.Fatal("unloaded plugin still filters the running connection")
	}
	saved, err := db.ListPluginData(ctx, user.ID)
	if err != nil || !slices.ContainsFunc(saved, func(p database.PluginData) bool { return p.Plugin == data.Plugin && p.Value == data.Value }) {
		t.Fatalf("unloaded plugin lost its data: %+v, %v", saved, err)
	}
}

func TestServiceServerPluginSetPreservesUntypedOptions(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := t.Context()
	if _, err := svc.CreateUser(ctx, "boss", adminapi.UserParams{Password: ptr(testPassword), Admin: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	boss := srv.getUser("boss")

	if err := svc.LoadServerPlugin(ctx, lifecyclePluginName, map[string][]string{"alpha": {"one"}}); err != nil {
		t.Fatalf("LoadServerPlugin: %v", err)
	}
	if _, err := runServiceAs(t, srv, boss, "server plugin set "+lifecyclePluginName+" beta two"); err != nil {
		t.Fatalf("server plugin set beta: %v", err)
	}
	rows, err := srv.db.ListServerPlugins(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListServerPlugins = %+v, %v", rows, err)
	}
	if !slices.Equal(rows[0].Config["alpha"], []string{"one"}) || !slices.Equal(rows[0].Config["beta"], []string{"two"}) {
		t.Fatalf("untyped plugin config = %+v, want alpha=[one] and beta=[two]", rows[0].Config)
	}

	if _, err := runServiceAs(t, srv, boss, "server plugin reset "+lifecyclePluginName+" alpha"); err != nil {
		t.Fatalf("server plugin reset alpha: %v", err)
	}
	rows, err = srv.db.ListServerPlugins(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListServerPlugins after reset = %+v, %v", rows, err)
	}
	if _, exists := rows[0].Config["alpha"]; exists || !slices.Equal(rows[0].Config["beta"], []string{"two"}) {
		t.Fatalf("untyped plugin config after reset = %+v, want only beta=[two]", rows[0].Config)
	}
}
