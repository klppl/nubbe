package kickrejoin

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func TestKickRejoinDelayAndMaxAttempts(t *testing.T) {
	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.delayUnitFn = func(secs int) time.Duration { return time.Duration(secs) * 15 * time.Millisecond }
		return p
	}
	env := plugintest.New(t, factory, nil)
	ctx := context.Background()

	// Opt-in: disabled by default until user enables it.
	if env.Host.Enabled("alice", "libera") {
		t.Fatal("kickrejoin should be opt-in (disabled by default)")
	}
	if err := env.Host.SetSetting(ctx, "alice", "", plugin.EnabledKey, "true"); err != nil {
		t.Fatal(err)
	}
	if err := env.Host.SetSetting(ctx, "alice", "libera", KeyDelay, "1"); err != nil {
		t.Fatal(err)
	}
	if err := env.Host.SetSetting(ctx, "alice", "libera", KeyMaxAttempts, "2"); err != nil {
		t.Fatal(err)
	}
	env.Connected("alice", "libera", "alice")

	// Kick of another user does nothing.
	env.Upstream("alice", "libera", ":op!o@h KICK #dev bob :bye")
	time.Sleep(40 * time.Millisecond)
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("kick of other user triggered rejoin: %+v", sent)
	}

	waitJoin := func(wantChan string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			for _, s := range env.Backend.Sent() {
				if s.Upstream && s.Msg.Command == "JOIN" && len(s.Msg.Params) >= 1 && s.Msg.Params[0] == wantChan {
					return
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for JOIN %s", wantChan)
	}

	// Attempt 1 -> sends JOIN #dev after delay.
	env.Upstream("alice", "libera", ":op!o@h KICK #dev alice :first")
	waitJoin("#dev")

	// Attempt 2 -> sends JOIN #dev after delay.
	env.Upstream("alice", "libera", ":op!o@h KICK #dev alice :second")
	waitJoin("#dev")

	// Attempt 3 exceeds max-attempts=2 -> gives up and notifies downstreams, no JOIN sent.
	env.Upstream("alice", "libera", ":op!o@h KICK #dev alice :third")
	time.Sleep(40 * time.Millisecond)
	sent := env.Backend.Sent()
	foundNotice := false
	for _, s := range sent {
		if s.Upstream && s.Msg.Command == "JOIN" {
			t.Fatalf("unexpected JOIN after max-attempts exceeded: %+v", s)
		}
		if !s.Upstream && s.Msg.Command == "NOTICE" && strings.Contains(s.Msg.Trailing(), "gave up rejoining #dev") {
			foundNotice = true
		}
	}
	if !foundNotice {
		t.Fatalf("expected BouncerServ gave-up notice, got %+v", sent)
	}

	// Panel shows gave up state.
	panels, _, err := env.Manager.PluginUI(ctx, pluginName, plugin.UIRequest{
		Scope:   plugin.ScopeNetwork,
		User:    "alice",
		Network: "libera",
	})
	if err != nil || len(panels) != 1 || len(panels[0].Rows) != 1 || panels[0].Rows[0].Cells[2] != "gave up" {
		t.Fatalf("unexpected panels: %+v, err=%v", panels, err)
	}

	// Successful JOIN resets attempt counter and clears status.
	env.Upstream("alice", "libera", ":alice!a@h JOIN #dev")
	env.Upstream("alice", "libera", ":op!o@h KICK #dev alice :fresh")
	waitJoin("#dev")
}

func TestKickRejoinChannelFilter(t *testing.T) {
	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.delayUnitFn = func(secs int) time.Duration { return time.Duration(secs) * 10 * time.Millisecond }
		return p
	}
	env := plugintest.New(t, factory, nil)
	ctx := context.Background()

	_ = env.Host.SetSetting(ctx, "alice", "", plugin.EnabledKey, "true")
	_ = env.Host.SetSetting(ctx, "alice", "libera", KeyDelay, "1")
	_ = env.Host.SetSetting(ctx, "alice", "libera", KeyChannels, "#ops\n#prod-*")
	env.Connected("alice", "libera", "alice")

	// Non-matching channel is ignored.
	env.Upstream("alice", "libera", ":op!o@h KICK #random alice :no")
	time.Sleep(40 * time.Millisecond)
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("non-filtered channel triggered rejoin: %+v", sent)
	}

	// Matching glob channel rejoins.
	env.Upstream("alice", "libera", ":op!o@h KICK #prod-eu alice :yes")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range env.Backend.Sent() {
			if s.Upstream && s.Msg.Command == "JOIN" && s.Msg.Params[0] == "#prod-eu" {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for JOIN #prod-eu")
}
