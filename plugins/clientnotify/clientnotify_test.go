package clientnotify

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func TestRegisteredAndMetadata(t *testing.T) {
	if !slices.Contains(plugin.Registered(), "clientnotify") {
		t.Fatalf("clientnotify not registered: %v", plugin.Registered())
	}
	p := New().(*Plugin)
	if p.Name() != "clientnotify" {
		t.Fatalf("Name() = %q", p.Name())
	}
	if p.Description() == "" {
		t.Fatal("Description() is empty")
	}
	if len(p.Settings()) != 2 {
		t.Fatalf("len(Settings()) = %d, want 2", len(p.Settings()))
	}
}

func TestConnectNotifications(t *testing.T) {
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.nowFn = func() time.Time { return now }
		return p
	}
	env := plugintest.New(t, factory, nil)
	ctx := context.Background()

	env.Backend.NetworkNames["alice"] = []string{"libera", "oftc"}

	// First client connects alone -> IP recorded, no other clients so no notice.
	env.Backend.ClientCounts["alice/"] = 1
	env.Backend.ClientCounts["alice/libera"] = 1
	env.Manager.DownstreamConnected(ctx, &plugin.ConnEvent{
		User:     "alice",
		Network:  "libera",
		RemoteIP: "203.0.113.10",
	})
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("expected no notice when only 1 client is connected, got %+v", sent)
	}

	// Second client connects from the SAME IP (IPv4-mapped IPv6) on oftc -> known IP, new-ip-only=true -> no notice.
	now = now.Add(time.Minute)
	env.Backend.ClientCounts["alice/"] = 2
	env.Backend.ClientCounts["alice/oftc"] = 1
	env.Manager.DownstreamConnected(ctx, &plugin.ConnEvent{
		User:     "alice",
		Network:  "oftc",
		RemoteIP: "::ffff:203.0.113.10",
	})
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("expected no notice for known IP with new-ip-only=true, got %+v", sent)
	}

	// Third client connects from a NEW IP on oftc (while libera has 1 client, oftc now has 1 client):
	// only libera should receive the notice (not oftc, whose only client is the new one).
	now = now.Add(time.Minute)
	env.Backend.ClientCounts["alice/"] = 2
	env.Backend.ClientCounts["alice/libera"] = 1
	env.Backend.ClientCounts["alice/oftc"] = 1
	env.Manager.DownstreamConnected(ctx, &plugin.ConnEvent{
		User:     "alice",
		Network:  "oftc",
		RemoteIP: "198.51.100.20",
	})
	sent := env.Backend.Sent()
	if len(sent) != 1 {
		t.Fatalf("got %d notices, want 1 (only other network)", len(sent))
	}
	if sent[0].Upstream || sent[0].Network != "libera" {
		t.Fatalf("unexpected delivery target: %+v", sent[0])
	}
	if sent[0].Msg.Command != "NOTICE" || sent[0].Msg.Prefix == nil || sent[0].Msg.Prefix.Name != "BouncerServ" {
		t.Fatalf("unexpected message: %v", sent[0].Msg)
	}
	wantText := "client connected from 198.51.100.20 (network oftc)"
	if sent[0].Msg.Params[0] != "*" || sent[0].Msg.Params[1] != wantText {
		t.Fatalf("params = %v, want [* %q]", sent[0].Msg.Params, wantText)
	}

	// With new-ip-only=false, connecting from a known IP DOES notify other clients (including unbound clients).
	if err := env.Host.SetSetting(ctx, "alice", "", "new-ip-only", "false"); err != nil {
		t.Fatalf("set new-ip-only: %v", err)
	}
	env.Backend.ClientCounts["alice/"] = 2 // 1 on libera + 1 unbound
	env.Backend.ClientCounts["alice/libera"] = 1
	env.Backend.ClientCounts["alice/oftc"] = 0
	env.Manager.DownstreamConnected(ctx, &plugin.ConnEvent{
		User:     "alice",
		Network:  "libera",
		RemoteIP: "203.0.113.10",
		ClientID: 42,
	})
	sent = env.Backend.Sent()
	if len(sent) != 1 || sent[0].Network != "" || sent[0].ExcludeClientID != 42 {
		t.Fatalf("expected 1 notice to unbound client excluding 42, got %+v", sent)
	}
	if !strings.Contains(sent[0].Msg.Params[1], "203.0.113.10") {
		t.Fatalf("unexpected notice text: %q", sent[0].Msg.Params[1])
	}

	// Two clients on the SAME network: notice targets that network while excluding the connecting client ID.
	env.Backend.ClientCounts["alice/"] = 2
	env.Backend.ClientCounts["alice/libera"] = 2
	env.Manager.DownstreamConnected(ctx, &plugin.ConnEvent{
		User:     "alice",
		Network:  "libera",
		RemoteIP: "203.0.113.10",
		ClientID: 99,
	})
	sent = env.Backend.Sent()
	if len(sent) != 1 || sent[0].Network != "libera" || sent[0].ExcludeClientID != 99 {
		t.Fatalf("expected 1 notice on libera excluding client 99, got %+v", sent)
	}
}

func TestDisconnectNotification(t *testing.T) {
	env := plugintest.New(t, New, nil)
	ctx := context.Background()
	env.Backend.NetworkNames["alice"] = []string{"libera"}

	// Default notify-disconnect=false -> no notice.
	env.Backend.ClientCounts["alice/"] = 1
	env.Backend.ClientCounts["alice/libera"] = 1
	env.Manager.DownstreamDisconnected(ctx, &plugin.ConnEvent{
		User:     "alice",
		Network:  "libera",
		RemoteIP: "203.0.113.10",
	})
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("expected no disconnect notice by default, got %+v", sent)
	}

	// Enable notify-disconnect -> notifies remaining connected client.
	if err := env.Host.SetSetting(ctx, "alice", "", "notify-disconnect", "true"); err != nil {
		t.Fatalf("set notify-disconnect: %v", err)
	}
	env.Manager.DownstreamDisconnected(ctx, &plugin.ConnEvent{
		User:     "alice",
		Network:  "libera",
		RemoteIP: "203.0.113.10",
	})
	sent := env.Backend.Sent()
	if len(sent) != 1 || sent[0].Network != "libera" {
		t.Fatalf("expected 1 disconnect notice on libera, got %+v", sent)
	}
	want := "client disconnected from 203.0.113.10 (network libera)"
	if sent[0].Msg.Params[1] != want {
		t.Fatalf("disconnect notice = %q, want %q", sent[0].Msg.Params[1], want)
	}

	// No remaining clients -> no notice.
	env.Backend.ClientCounts["alice/"] = 0
	env.Backend.ClientCounts["alice/libera"] = 0
	env.Manager.DownstreamDisconnected(ctx, &plugin.ConnEvent{
		User:     "alice",
		Network:  "libera",
		RemoteIP: "203.0.113.10",
	})
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("expected no disconnect notice when 0 clients remain, got %+v", sent)
	}
}

func TestKnownIPsLimit50AndCommands(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	var inst *Plugin
	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.nowFn = func() time.Time { return now }
		inst = p
		return p
	}
	env := plugintest.New(t, factory, nil)
	ctx := context.Background()

	// Empty list initially.
	replies, err := env.Command("alice", "", false, "clientnotify", "list")
	if err != nil {
		t.Fatalf("list err: %v", err)
	}
	if strings.Join(replies, "\n") != "no known client IPs" {
		t.Fatalf("unexpected empty list reply: %v", replies)
	}

	// Missing/unknown subcommand returns usage error.
	if _, err := env.Command("alice", "", false, "clientnotify"); err == nil {
		t.Fatal("expected usage error with no subcommand")
	}
	if _, err := env.Command("alice", "", false, "clientnotify", "bogus"); err == nil {
		t.Fatal("expected usage error with unknown subcommand")
	}

	// Connect from 55 distinct IPs, advancing time each step.
	env.Backend.ClientCounts["alice/"] = 1
	for i := 1; i <= 55; i++ {
		now = now.Add(time.Second)
		env.Manager.DownstreamConnected(ctx, &plugin.ConnEvent{
			User:     "alice",
			Network:  "libera",
			RemoteIP: fmt.Sprintf("198.51.100.%d", i),
		})
	}

	// Verify only 50 most recent IPs are kept (6..55), including in storage.
	inst.flushDirty(ctx, env.Host)
	ips := loadKnownIPs(env.Host.Store(), "alice")
	if len(ips) != 50 {
		t.Fatalf("len(knownIPs) = %d, want 50", len(ips))
	}
	if ips[0].IP != "198.51.100.55" {
		t.Fatalf("most recent IP = %q, want 198.51.100.55", ips[0].IP)
	}
	if ips[49].IP != "198.51.100.6" {
		t.Fatalf("oldest retained IP = %q, want 198.51.100.6", ips[49].IP)
	}

	// List command outputs count and IPs.
	replies, err = env.Command("alice", "", false, "clientnotify", "list")
	if err != nil {
		t.Fatalf("list err: %v", err)
	}
	if len(replies) != 51 || !strings.Contains(replies[0], "(50)") || !strings.Contains(replies[1], "198.51.100.55") {
		t.Fatalf("unexpected list output (len=%d): %v", len(replies), replies[:min(3, len(replies))])
	}

	// Clear command wipes stored IPs.
	replies, err = env.Command("alice", "", false, "clientnotify", "clear")
	if err != nil {
		t.Fatalf("clear err: %v", err)
	}
	if !strings.Contains(strings.Join(replies, "\n"), "cleared") {
		t.Fatalf("unexpected clear reply: %v", replies)
	}
	if ips := loadKnownIPs(env.Host.Store(), "alice"); len(ips) != 0 {
		t.Fatalf("expected 0 IPs after clear, got %d", len(ips))
	}
}

func TestPanelsAndActions(t *testing.T) {
	now := time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)
	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.nowFn = func() time.Time { return now }
		return p
	}
	env := plugintest.New(t, factory, nil)
	ctx := context.Background()
	userReq := plugin.UIRequest{Scope: plugin.ScopeUser, User: "alice"}

	// Network scope has no panels/actions.
	if panels, actions, err := env.Manager.PluginUI(ctx, pluginName, plugin.UIRequest{Scope: plugin.ScopeNetwork, User: "alice", Network: "libera"}); err != nil || len(panels) != 0 || len(actions) != 0 {
		t.Fatalf("network UI = %v, %v, %v", panels, actions, err)
	}

	// Initially empty, verify Forget all is Danger with Confirm.
	panels, actions, err := env.Manager.PluginUI(ctx, pluginName, userReq)
	if err != nil || len(panels) != 1 || panels[0].Title != "Known client IPs" || len(panels[0].Rows) != 0 || len(actions) != 2 {
		t.Fatalf("empty UI = %+v, %+v, %v", panels, actions, err)
	}
	var forgetAll *plugin.Action
	for i := range actions {
		if actions[i].Key == "forget-all" {
			forgetAll = &actions[i]
		}
	}
	if forgetAll == nil || !forgetAll.Danger || forgetAll.Confirm == "" {
		t.Fatalf("forget-all action = %+v, want Danger + Confirm", forgetAll)
	}

	// Record two client connections.
	env.Backend.ClientCounts["alice/"] = 1
	env.Manager.DownstreamConnected(ctx, &plugin.ConnEvent{User: "alice", Network: "libera", RemoteIP: "203.0.113.10"})
	now = now.Add(time.Minute)
	env.Manager.DownstreamConnected(ctx, &plugin.ConnEvent{User: "alice", Network: "libera", RemoteIP: "198.51.100.20"})

	panels, _, err = env.Manager.PluginUI(ctx, pluginName, userReq)
	if err != nil || len(panels[0].Rows) != 2 {
		t.Fatalf("panels = %+v, %v", panels, err)
	}
	if panels[0].Rows[0].Cells[0] != "198.51.100.20" || panels[0].Rows[0].Cells[1] != "2026-12-07T16:01:00Z" {
		t.Fatalf("row 0 = %+v", panels[0].Rows[0])
	}
	if len(panels[0].Rows[0].Actions) != 1 || panels[0].Rows[0].Actions[0].Action != "forget" || panels[0].Rows[0].Actions[0].Label != "Forget" {
		t.Fatalf("row 0 actions = %+v", panels[0].Rows[0].Actions)
	}

	// Forget one IP via row action.
	forgetAct := panels[0].Rows[0].Actions[0]
	if _, err := env.Manager.RunAction(ctx, pluginName, forgetAct.Action, plugin.UIRequest{
		Scope: plugin.ScopeUser, User: "alice", Values: forgetAct.Values,
	}); err != nil {
		t.Fatalf("forget action: %v", err)
	}
	panels, _, err = env.Manager.PluginUI(ctx, pluginName, userReq)
	if err != nil || len(panels[0].Rows) != 1 || panels[0].Rows[0].Cells[0] != "203.0.113.10" {
		t.Fatalf("after forget = %+v, %v", panels, err)
	}

	// Error paths for forget.
	for _, ip := range []string{"", "198.51.100.99"} {
		if _, err := env.Manager.RunAction(ctx, pluginName, "forget", plugin.UIRequest{
			Scope: plugin.ScopeUser, User: "alice", Values: map[string]string{"ip": ip},
		}); err == nil {
			t.Errorf("forget(%q) succeeded, want error", ip)
		}
	}

	// Forget all.
	if _, err := env.Manager.RunAction(ctx, pluginName, "forget-all", userReq); err != nil {
		t.Fatalf("forget-all: %v", err)
	}
	panels, _, err = env.Manager.PluginUI(ctx, pluginName, userReq)
	if err != nil || len(panels[0].Rows) != 0 {
		t.Fatalf("after forget-all = %+v, %v", panels, err)
	}
}

type blockingSetBackend struct {
	*plugintest.Backend
	entered chan struct{}
	unblock chan struct{}
}

func (b *blockingSetBackend) SetPluginValue(ctx context.Context, pluginName, kind, user, network, key, value string) error {
	if kind == plugin.KindData && key == storeKeyIPs && user == "alice" {
		select {
		case b.entered <- struct{}{}:
		default:
		}
		select {
		case <-b.unblock:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return b.Backend.SetPluginValue(ctx, pluginName, kind, user, network, key, value)
}

func TestConnectDoesNotBlockOnSlowStore(t *testing.T) {
	base := plugintest.NewBackend()
	backend := &blockingSetBackend{
		Backend: base,
		entered: make(chan struct{}, 1),
		unblock: make(chan struct{}),
	}
	reg := plugin.NewRegistry()
	var inst *Plugin
	reg.Register(func() plugin.Plugin {
		inst = New().(*Plugin)
		return inst
	})
	mgr, err := plugin.NewManager([]plugin.PluginConfig{{Name: pluginName}}, plugin.Options{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	mgr.SetBackend(backend)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := mgr.Init(ctx); err != nil {
		t.Fatal(err)
	}

	// OnDownstreamConnected for alice must return immediately even though
	// SetPluginValue blocks indefinitely.
	done := make(chan struct{})
	go func() {
		mgr.DownstreamConnected(ctx, &plugin.ConnEvent{
			User:     "alice",
			Network:  "libera",
			RemoteIP: "203.0.113.10",
		})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("OnDownstreamConnected blocked on slow Store.Set")
	}

	// Wait until the background writer is actually blocked inside Store.Set.
	select {
	case <-backend.entered:
	case <-time.After(time.Second):
		t.Fatal("background writer did not attempt Store.Set")
	}

	// While alice's Store.Set is stalled, another user's connect and Panels
	// must NOT block on a global mutex.
	otherDone := make(chan struct{})
	go func() {
		mgr.DownstreamConnected(ctx, &plugin.ConnEvent{
			User:     "bob",
			Network:  "libera",
			RemoteIP: "198.51.100.20",
		})
		panels, _, err := mgr.PluginUI(ctx, pluginName, plugin.UIRequest{Scope: plugin.ScopeUser, User: "bob"})
		if err != nil || len(panels) != 1 || len(panels[0].Rows) != 1 {
			t.Errorf("bob Panels during alice slow store = %+v, %v", panels, err)
		}
		close(otherDone)
	}()
	select {
	case <-otherDone:
	case <-time.After(time.Second):
		t.Fatal("bob was blocked by alice's slow Store.Set")
	}

	close(backend.unblock)
	inst.flushDirty(ctx, mgr.HostFor(pluginName))
	if ips := loadKnownIPs(mgr.HostFor(pluginName).Store(), "alice"); len(ips) != 1 || ips[0].IP != "203.0.113.10" {
		t.Fatalf("alice persisted IPs = %+v, want [203.0.113.10]", ips)
	}
}
