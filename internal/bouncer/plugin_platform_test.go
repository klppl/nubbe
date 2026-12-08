package bouncer

import (
	"context"
	"sync"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/plugin"
)

const joinHoldTestPluginName = "test-join-hold"

// joinHoldTestPlugin holds channel joins until the upstream sends a PRIVMSG
// with the text "release", and records what it stores.
type joinHoldTestPlugin struct {
	mu      sync.Mutex
	release func()
	host    plugin.Host
}

func init() {
	plugin.Register(func() plugin.Plugin { return &joinHoldTestPlugin{} })
}

func (p *joinHoldTestPlugin) Name() string { return joinHoldTestPluginName }

func (p *joinHoldTestPlugin) Settings() []plugin.Setting {
	return []plugin.Setting{{Key: "greeting", Type: plugin.SettingText, Default: "hi"}}
}

func (p *joinHoldTestPlugin) OnUpstreamConnected(ctx context.Context, ev *plugin.ConnEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.release = ev.HoldJoins()
	p.host = ev.Host
}

func (p *joinHoldTestPlugin) OnUpstreamDisconnected(context.Context, *plugin.ConnEvent)   {}
func (p *joinHoldTestPlugin) OnDownstreamConnected(context.Context, *plugin.ConnEvent)    {}
func (p *joinHoldTestPlugin) OnDownstreamDisconnected(context.Context, *plugin.ConnEvent) {}

func (p *joinHoldTestPlugin) OnUpstreamMessage(ctx context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if ev.Msg.Command == "PRIVMSG" && len(ev.Msg.Params) == 2 && ev.Msg.Params[1] == "release" {
		p.mu.Lock()
		release := p.release
		p.mu.Unlock()
		if release != nil {
			release()
		}
		if err := ev.Host.Store().Set(ctx, ev.User, ev.Network, "released", "yes"); err != nil {
			panic(err)
		}
		return plugin.Drop
	}
	return plugin.Continue
}

func TestServer_pluginHoldJoins(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()
	if err := db.StoreChannel(context.Background(), network.ID, &database.Channel{Name: "#held"}); err != nil {
		t.Fatalf("StoreChannel: %v", err)
	}

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{Name: joinHoldTestPluginName}}, plugin.Options{Logger: srv.Logger})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	srv.SetPlugins(mgr)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)

	// Two roundtrips: the first one may race with the user goroutine
	// handling the connected event.
	for _, msg := range append(roundtrip(t, uc), roundtrip(t, uc)...) {
		if msg.Command == "JOIN" {
			t.Fatalf("JOIN sent while held: %v", msg)
		}
	}

	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: "Q", User: "TheQBot", Host: "CServe.quakenet.org"},
		Command: "PRIVMSG",
		Params:  []string{testUsername, "release"},
	})

	deadline := time.After(5 * time.Second)
	for {
		msg, err := uc.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage: %v", err)
		}
		if msg.Command == "JOIN" {
			if msg.Params[0] != "#held" {
				t.Fatalf("unexpected JOIN: %v", msg)
			}
			break
		}
		select {
		case <-deadline:
			t.Fatal("timed out waiting for JOIN")
		default:
		}
	}

	host := mgr.HostFor(joinHoldTestPluginName)
	if v, ok := host.Store().Get(testUsername, network.Name, "released"); !ok || v != "yes" {
		t.Fatalf("Store().Get = %q, %v; want yes, true", v, ok)
	}
	if got := host.Setting(testUsername, "", "greeting"); got != "hi" {
		t.Fatalf("default setting = %q, want hi", got)
	}
	if err := host.SetSetting(context.Background(), testUsername, "", "greeting", "hello"); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}

	// Values survive a cache reload from the database.
	srv.pluginData.invalidate(testUsername)
	if got := host.Setting(testUsername, "", "greeting"); got != "hello" {
		t.Fatalf("setting after reload = %q, want hello", got)
	}
	if v, ok := host.Store().Get(testUsername, network.Name, "released"); !ok || v != "yes" {
		t.Fatalf("Store().Get after reload = %q, %v", v, ok)
	}

	// Disabling the plugin for the user stops its hooks.
	if err := host.SetSetting(context.Background(), testUsername, "", plugin.EnabledKey, "false"); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if host.Enabled(testUsername, network.Name) {
		t.Fatal("plugin still enabled after disabling it")
	}
}

func TestPluginDataCache(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, ln := createTestUpstream(t, db, user)
	ln.Close()
	ctx := context.Background()

	c := newPluginDataCache(db)
	if err := c.set(ctx, "p", plugin.KindData, testUsername, "", "a", "1"); err != nil {
		t.Fatalf("set user-wide: %v", err)
	}
	if err := c.set(ctx, "p", plugin.KindData, testUsername, network.Name, "a", "2"); err != nil {
		t.Fatalf("set network: %v", err)
	}
	if err := c.set(ctx, "p", plugin.KindData, testUsername, "nope", "a", "3"); err == nil {
		t.Fatal("set on unknown network succeeded")
	}
	if v, _ := c.get("p", plugin.KindData, testUsername, "", "a"); v != "1" {
		t.Fatalf("user-wide value = %q", v)
	}
	if v, _ := c.get("p", plugin.KindData, testUsername, network.Name, "a"); v != "2" {
		t.Fatalf("network value = %q", v)
	}
	if _, ok := c.get("other", plugin.KindData, testUsername, "", "a"); ok {
		t.Fatal("value leaked to another plugin")
	}
	if got := c.list("p", plugin.KindData, testUsername, network.Name, ""); len(got) != 1 || got["a"] != "2" {
		t.Fatalf("list = %v", got)
	}
	if err := c.delete(ctx, "p", plugin.KindData, testUsername, "", "a"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	// Deleting the network deletes its plugin data.
	if err := db.DeleteNetwork(ctx, network.ID); err != nil {
		t.Fatalf("DeleteNetwork: %v", err)
	}
	rows, err := db.ListPluginData(ctx, user.ID)
	if err != nil {
		t.Fatalf("ListPluginData: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows left after deletes: %v", rows)
	}
}

func TestServer_pluginUpstreamNickAndLiveLoad(t *testing.T) {
	db := createTempSqliteDB(t)
	user := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, user)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)
	roundtrip(t, uc)
	roundtrip(t, uc)

	// Live-load a plugin after the upstream network is already connected.
	admin := srv.AdminService()
	if err := admin.LoadServerPlugin(context.Background(), joinHoldTestPluginName, nil); err != nil {
		t.Fatalf("LoadServerPlugin: %v", err)
	}
	host := srv.pluginManager().HostFor(joinHoldTestPluginName)
	if host == nil {
		t.Fatal("HostFor returned nil after live load")
	}

	nick, ok := host.UpstreamNick(testUsername, network.Name)
	if !ok || nick != testUsername {
		t.Fatalf("UpstreamNick after live load = (%q, %v), want (%q, true)", nick, ok, testUsername)
	}

	// Upstream NICK change updates UpstreamNick.
	uc.WriteMessage(&irc.Message{
		Prefix:  &irc.Prefix{Name: testUsername, User: "u", Host: "host"},
		Command: "NICK",
		Params:  []string{"new_nick"},
	})
	roundtrip(t, uc)

	nick, ok = host.UpstreamNick(testUsername, network.Name)
	if !ok || nick != "new_nick" {
		t.Fatalf("UpstreamNick after NICK = (%q, %v), want (\"new_nick\", true)", nick, ok)
	}

	// Closing upstream clears UpstreamNick.
	uc.Close()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := host.UpstreamNick(testUsername, network.Name); !ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("UpstreamNick still reported connected after upstream disconnect")
}
