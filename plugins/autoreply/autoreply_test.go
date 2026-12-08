package autoreply

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func TestRegisteredAndMetadata(t *testing.T) {
	if !slices.Contains(plugin.Registered(), "autoreply") {
		t.Fatalf("autoreply not registered: %v", plugin.Registered())
	}
	p := New().(*Plugin)
	if p.Name() != "autoreply" {
		t.Fatalf("Name() = %q", p.Name())
	}
	if p.Description() == "" {
		t.Fatal("Description() is empty")
	}
	if len(p.Settings()) != 3 {
		t.Fatalf("len(Settings()) = %d, want 3", len(p.Settings()))
	}
}

func TestAutoReplyBasicAndFallback(t *testing.T) {
	env := plugintest.New(t, New, nil)
	ctx := context.Background()

	env.Connected("alice", "libera", "alice")
	env.Connected("alice", "oftc", "alice")

	// No message configured -> off.
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG alice :hello?")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("expected no reply when message empty, got %d", len(sent))
	}

	// Set user-wide default-message fallback, plus per-network override on oftc.
	if err := env.Host.SetSetting(ctx, "alice", "", "default-message", "I'm away right now."); err != nil {
		t.Fatalf("set default-message: %v", err)
	}
	if err := env.Host.SetSetting(ctx, "alice", "oftc", "message", "Away on OFTC."); err != nil {
		t.Fatalf("set network message: %v", err)
	}

	// Libera uses fallback; sent as NOTICE, once per sender.
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG alice :ping 1")
	env.Upstream("alice", "libera", ":BOB!b@host PRIVMSG alice :ping 2")
	sent := env.Backend.Sent()
	if len(sent) != 1 {
		t.Fatalf("got %d replies on libera, want 1", len(sent))
	}
	if !sent[0].Upstream || sent[0].Network != "libera" {
		t.Fatalf("unexpected target: %+v", sent[0])
	}
	if sent[0].Msg.Command != "NOTICE" {
		t.Fatalf("command = %q, want NOTICE", sent[0].Msg.Command)
	}
	if sent[0].Msg.Params[0] != "bob" || sent[0].Msg.Params[1] != "I'm away right now." {
		t.Fatalf("unexpected NOTICE params: %v", sent[0].Msg.Params)
	}

	// OFTC uses network override.
	env.Upstream("alice", "oftc", ":bob!b@host PRIVMSG alice :hey on oftc")
	sent = env.Backend.Sent()
	if len(sent) != 1 || sent[0].Msg.Params[1] != "Away on OFTC." {
		t.Fatalf("unexpected OFTC reply: %+v", sent)
	}

	// Second distinct sender on libera gets a reply.
	env.Upstream("alice", "libera", ":carol!c@host PRIVMSG alice :hi")
	sent = env.Backend.Sent()
	if len(sent) != 1 || sent[0].Msg.Params[0] != "carol" {
		t.Fatalf("expected reply to carol, got %+v", sent)
	}
}

func TestAutoReplyResetsOnDownstreamConnect(t *testing.T) {
	env := plugintest.New(t, New, nil)
	ctx := context.Background()

	_ = env.Host.SetSetting(ctx, "alice", "libera", "message", "BRB")
	_ = env.Host.SetSetting(ctx, "alice", "oftc", "message", "BRB")
	env.Connected("alice", "libera", "alice")
	env.Connected("alice", "oftc", "alice")

	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG alice :first")
	env.Upstream("alice", "oftc", ":bob!b@host PRIVMSG alice :first")
	if sent := env.Backend.Sent(); len(sent) != 2 {
		t.Fatalf("got %d initial replies, want 2", len(sent))
	}

	// Connecting a client to libera resets libera only, not oftc.
	env.Manager.DownstreamConnected(ctx, &plugin.ConnEvent{User: "alice", Network: "libera", RemoteIP: "1.2.3.4"})

	// While client is attached to libera, no reply (only-detached default true).
	env.Backend.ClientCounts["alice/libera"] = 1
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG alice :while attached")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("replied while client attached: %+v", sent)
	}

	// Client disconnects from libera -> bob gets a fresh reply on libera, still suppressed on oftc.
	env.Backend.ClientCounts["alice/libera"] = 0
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG alice :after disconnect")
	env.Upstream("alice", "oftc", ":bob!b@host PRIVMSG alice :still away on oftc")
	sent := env.Backend.Sent()
	if len(sent) != 1 || sent[0].Network != "libera" {
		t.Fatalf("expected 1 reply on libera only, got %+v", sent)
	}

	// With only-detached=false, replies even when attached (for new senders).
	_ = env.Host.SetSetting(ctx, "alice", "", "only-detached", "false")
	env.Backend.ClientCounts["alice/libera"] = 1
	env.Upstream("alice", "libera", ":carol!c@host PRIVMSG alice :even attached")
	sent = env.Backend.Sent()
	if len(sent) != 1 || sent[0].Msg.Params[0] != "carol" {
		t.Fatalf("expected reply with only-detached=false, got %+v", sent)
	}
}

func TestAutoReplyIgnoresAndNickTracking(t *testing.T) {
	env := plugintest.New(t, New, nil)
	ctx := context.Background()

	_ = env.Host.SetSetting(ctx, "alice", "libera", "message", "Away")
	env.Connected("alice", "libera", "alice")

	ignored := []string{
		// Channel message
		":bob!b@host PRIVMSG #general :alice hi",
		// Incoming NOTICE (loop prevention)
		":bob!b@host NOTICE alice :hi",
		// Own nick (self-echo)
		":alice!a@host PRIVMSG alice :note to self",
		// CTCP
		":bob!b@host PRIVMSG alice :\x01VERSION\x01",
		":bob!b@host PRIVMSG alice :\x01PING 12345\x01",
		":bob!b@host PRIVMSG alice :\x01ACTION pokes\x01",
		// Services and servers
		":NickServ!NickServ@services.libera.chat PRIVMSG alice :identify",
		":ChanServ!ChanServ@services.libera.chat PRIVMSG alice :access",
		":Q!TheQBot@CServe.quakenet.org PRIVMSG alice :auth",
		":BouncerServ!BouncerServ@BouncerServ PRIVMSG alice :info",
		":*status!znc@znc.in PRIVMSG alice :hello",
		":irc.libera.chat PRIVMSG alice :notice",
	}
	for _, line := range ignored {
		env.Upstream("alice", "libera", line)
	}
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("expected 0 replies for ignored messages, got %+v", sent)
	}

	// Track NICK change.
	env.Upstream("alice", "libera", ":alice!a@host NICK :alice_away")
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG alice :old nick")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("replied to old nick after NICK change: %+v", sent)
	}
	env.Upstream("alice", "libera", ":bob!b@host PRIVMSG alice_away :new nick")
	sent := env.Backend.Sent()
	if len(sent) != 1 || sent[0].Msg.Params[0] != "bob" {
		t.Fatalf("expected reply after NICK change, got %+v", sent)
	}
}

func TestAutoReplyGlobalPerNetworkRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.rateLimit = 3
		p.rateWindow = time.Minute
		p.nowFn = func() time.Time { return now }
		return p
	}
	env := plugintest.New(t, factory, nil)
	ctx := context.Background()

	_ = env.Host.SetSetting(ctx, "alice", "", "default-message", "Away")
	env.Connected("alice", "libera", "alice")
	env.Connected("alice", "oftc", "alice")

	// 5 distinct senders on libera -> capped at 3.
	for i := 1; i <= 5; i++ {
		env.Upstream("alice", "libera", fmt.Sprintf(":user%d!u@host PRIVMSG alice :hi", i))
	}
	if sent := env.Backend.Sent(); len(sent) != 3 {
		t.Fatalf("got %d replies on libera, want 3 (rate limit)", len(sent))
	}

	// Separate network (oftc) has its own rate limit bucket.
	env.Upstream("alice", "oftc", ":user1!u@host PRIVMSG alice :hi")
	if sent := env.Backend.Sent(); len(sent) != 1 || sent[0].Network != "oftc" {
		t.Fatalf("expected reply on oftc despite libera rate limit, got %+v", sent)
	}

	// Advance clock past window -> libera can reply again.
	now = now.Add(61 * time.Second)
	env.Upstream("alice", "libera", ":user4!u@host PRIVMSG alice :hi again")
	if sent := env.Backend.Sent(); len(sent) != 1 || sent[0].Msg.Params[0] != "user4" {
		t.Fatalf("expected reply to user4 after window elapsed, got %+v", sent)
	}
}

func TestPanelsAndActions(t *testing.T) {
	now := time.Date(2026, 12, 7, 18, 0, 0, 0, time.UTC)
	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.nowFn = func() time.Time { return now }
		return p
	}
	env := plugintest.New(t, factory, nil)
	ctx := context.Background()
	netReq := plugin.UIRequest{Scope: plugin.ScopeNetwork, User: "alice", Network: "libera"}

	// Non-network scope returns no panels or actions.
	if panels, actions, err := env.Manager.PluginUI(ctx, pluginName, plugin.UIRequest{Scope: plugin.ScopeUser, User: "alice"}); err != nil || len(panels) != 0 || len(actions) != 0 {
		t.Fatalf("user UI = %v, %v, %v", panels, actions, err)
	}

	// Empty initially.
	panels, actions, err := env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil || len(panels) != 1 || panels[0].Title != "Replied this away period" || len(panels[0].Rows) != 0 || len(actions) != 1 || actions[0].Key != "reset" {
		t.Fatalf("empty UI = %+v, %+v, %v", panels, actions, err)
	}

	_ = env.Host.SetSetting(ctx, "alice", "libera", "message", "Away")
	env.Connected("alice", "libera", "alice")
	env.Upstream("alice", "libera", ":Bob!b@host PRIVMSG alice :hi")
	now = now.Add(time.Minute)
	env.Upstream("alice", "libera", ":Carol!c@host PRIVMSG alice :hey")
	env.Backend.Sent()

	// Panel lists most recent first.
	panels, _, err = env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil || len(panels[0].Rows) != 2 {
		t.Fatalf("panels = %+v, %v", panels, err)
	}
	if !slices.Equal(panels[0].Rows[0].Cells, []string{"Carol", "2026-12-07T18:01:00Z"}) {
		t.Fatalf("row 0 = %v", panels[0].Rows[0].Cells)
	}
	if !slices.Equal(panels[0].Rows[1].Cells, []string{"Bob", "2026-12-07T18:00:00Z"}) {
		t.Fatalf("row 1 = %v", panels[0].Rows[1].Cells)
	}

	// Reset action clears the list and allows replying to Bob again.
	if _, err := env.Manager.RunAction(ctx, pluginName, "reset", netReq); err != nil {
		t.Fatalf("reset action: %v", err)
	}
	panels, _, err = env.Manager.PluginUI(ctx, pluginName, netReq)
	if err != nil || len(panels[0].Rows) != 0 {
		t.Fatalf("after reset = %+v, %v", panels, err)
	}
	env.Upstream("alice", "libera", ":Bob!b@host PRIVMSG alice :again")
	if sent := env.Backend.Sent(); len(sent) != 1 || sent[0].Msg.Params[0] != "Bob" {
		t.Fatalf("expected fresh reply to Bob after reset, got %+v", sent)
	}

	// Unknown action fails.
	if _, err := env.Manager.RunAction(ctx, pluginName, "bogus", netReq); err == nil {
		t.Fatal("unknown action succeeded")
	}
}

func TestLiveLoadedWithoutReconnect(t *testing.T) {
	env := plugintest.New(t, New, nil)
	ctx := context.Background()
	_ = env.Host.SetSetting(ctx, "alice", "", "default-message", "Away right now")

	// Intentionally no env.Connected call: simulate plugin loaded/enabled while connected.
	env.Manager.UpstreamMessage(ctx, &plugin.MessageEvent{
		User:    "alice",
		Network: "libera",
		Nick:    "alice",
		Msg:     irc.MustParseMessage(":alice!a@host PRIVMSG alice :self echo"),
	})
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("replied to self-echo: %+v", sent)
	}

	env.Manager.UpstreamMessage(ctx, &plugin.MessageEvent{
		User:    "alice",
		Network: "libera",
		Nick:    "alice",
		Msg:     irc.MustParseMessage(":bob!b@host PRIVMSG alice :are you there?"),
	})
	sent := env.Backend.Sent()
	if len(sent) != 1 || sent[0].Msg.Command != "NOTICE" || sent[0].Msg.Params[0] != "bob" {
		t.Fatalf("expected auto-reply via ev.Nick, got %+v", sent)
	}

	// Also works via Host.UpstreamNick when ev.Nick is empty.
	env.Backend.UpstreamNicks["alice/oftc"] = "alice2"
	env.Upstream("alice", "oftc", ":carol!c@host PRIVMSG alice2 :ping")
	sent = env.Backend.Sent()
	if len(sent) != 1 || sent[0].Network != "oftc" || sent[0].Msg.Params[0] != "carol" {
		t.Fatalf("expected auto-reply via Host.UpstreamNick, got %+v", sent)
	}
}

func TestDedupCapEvictsOldestAndStillDeduplicatesNewSenders(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	var inst *Plugin
	env := plugintest.New(t, func() plugin.Plugin {
		inst = New().(*Plugin)
		inst.rateLimit = 100
		inst.maxReplied = 3
		inst.nowFn = func() time.Time { return now }
		return inst
	}, nil)
	ctx := context.Background()
	_ = env.Host.SetSetting(ctx, "alice", "libera", "message", "Away")
	env.Connected("alice", "libera", "alice")

	// Fill cap with s1, s2, s3.
	for _, s := range []string{"s1", "s2", "s3"} {
		now = now.Add(time.Second)
		env.Upstream("alice", "libera", ":"+s+"!u@host PRIVMSG alice :hi")
	}
	if sent := env.Backend.Sent(); len(sent) != 3 {
		t.Fatalf("initial replies = %d, want 3", len(sent))
	}

	// Fourth distinct sender s4 evicts oldest (s1) and IS inserted into seen,
	// so a second PM from s4 does NOT trigger another auto-reply.
	now = now.Add(time.Second)
	env.Upstream("alice", "libera", ":s4!u@host PRIVMSG alice :first")
	if sent := env.Backend.Sent(); len(sent) != 1 {
		t.Fatalf("first PM from s4 got %d replies, want 1", len(sent))
	}
	now = now.Add(time.Second)
	env.Upstream("alice", "libera", ":s4!u@host PRIVMSG alice :second")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("second PM from s4 was not deduplicated: %+v", sent)
	}

	inst.mu.Lock()
	seen := inst.replied[userNet{"alice", "libera"}]
	_, hasS1 := seen["s1"]
	_, hasS4 := seen["s4"]
	size := len(seen)
	inst.mu.Unlock()
	if size != 3 || hasS1 || !hasS4 {
		t.Fatalf("seen map after eviction: size=%d hasS1=%v hasS4=%v", size, hasS1, hasS4)
	}

	// Disconnecting clears nicks, replied, AND sentAt.
	env.Manager.UpstreamDisconnected(ctx, &plugin.ConnEvent{User: "alice", Network: "libera"})
	inst.mu.Lock()
	_, hasSentAt := inst.sentAt[userNet{"alice", "libera"}]
	_, hasReplied := inst.replied[userNet{"alice", "libera"}]
	_, hasNick := inst.nicks[userNet{"alice", "libera"}]
	inst.mu.Unlock()
	if hasSentAt || hasReplied || hasNick {
		t.Fatalf("disconnect leaked state: sentAt=%v replied=%v nicks=%v", hasSentAt, hasReplied, hasNick)
	}
}
