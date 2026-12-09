package flooddetach

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func TestFloodDetachSuppressesAndResumes(t *testing.T) {
	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		// Scale seconds to 20ms so tests run fast and deterministically.
		p.unitFn = func(secs int) time.Duration { return time.Duration(secs) * 20 * time.Millisecond }
		return p
	}
	env := plugintest.New(t, factory, nil)
	env.Backend.NetworkNames["alice"] = []string{"libera"}
	ctx := context.Background()

	// Opt-in: disabled by default.
	if env.Host.Enabled("alice", "libera") {
		t.Fatal("flooddetach should be opt-in")
	}
	_ = env.Host.SetSetting(ctx, "alice", "", plugin.EnabledKey, "true")
	_ = env.Host.SetSetting(ctx, "alice", "libera", KeyLines, "5")
	_ = env.Host.SetSetting(ctx, "alice", "libera", KeyWindow, "5")
	_ = env.Host.SetSetting(ctx, "alice", "libera", KeyDuration, "5")
	_ = env.Host.SetSetting(ctx, "alice", "libera", KeyExclude, "#safe")

	// Excluded channel never triggers flood protection.
	for i := 0; i < 6; i++ {
		env.Upstream("alice", "libera", ":bob!b@h PRIVMSG #safe :burst")
	}
	if got := env.DownstreamSend("alice", "libera", ":bob!b@h PRIVMSG #safe :still delivered"); got == nil {
		t.Fatal("excluded channel should not be suppressed")
	}

	// Send 5 messages in #noisy -> triggers flood pause.
	for i := 0; i < 5; i++ {
		env.Upstream("alice", "libera", ":spam!s@h PRIVMSG #noisy :flood line")
	}
	sent := env.Backend.Sent()
	if len(sent) != 1 || !strings.Contains(sent[0].Msg.Trailing(), "#noisy is flooding") {
		t.Fatalf("expected flood pause notice, got %+v", sent)
	}

	// Live messages to #noisy are dropped on DownstreamSend.
	if got := env.DownstreamSend("alice", "libera", ":spam!s@h PRIVMSG #noisy :suppressed 1"); got != nil {
		t.Fatalf("expected #noisy message to be dropped while paused, got %v", got)
	}
	if got := env.DownstreamSend("alice", "libera", ":spam!s@h NOTICE #noisy :suppressed 2"); got != nil {
		t.Fatalf("expected #noisy notice to be dropped while paused, got %v", got)
	}
	// Other channels, PMs, BouncerServ notices, and chathistory batches pass through.
	if got := env.DownstreamSend("alice", "libera", ":bob!b@h PRIVMSG #other :hello"); got == nil {
		t.Fatal("#other should not be dropped")
	}
	if got := env.DownstreamSend("alice", "libera", "@batch=abc :spam!s@h PRIVMSG #noisy :history line"); got == nil {
		t.Fatal("batch replay should not be dropped")
	}
	if got := env.DownstreamSend("alice", "libera", ":BouncerServ!BouncerServ@BouncerServ NOTICE alice :info"); got == nil {
		t.Fatal("BouncerServ notice should not be dropped")
	}

	// Commands and Web Admin panel reflect the paused channel.
	replies, err := env.Command("alice", "libera", false, "flooddetach", "list")
	if err != nil || len(replies) != 1 || !strings.Contains(replies[0], "suppressed 2") {
		t.Fatalf("flooddetach list = %v, %v", replies, err)
	}
	panels, _, err := env.Manager.PluginUI(ctx, pluginName, plugin.UIRequest{
		Scope:   plugin.ScopeNetwork,
		User:    "alice",
		Network: "libera",
	})
	if err != nil || len(panels) != 1 || len(panels[0].Rows) != 1 || panels[0].Rows[0].Cells[1] != "2" {
		t.Fatalf("unexpected panels: %+v, err=%v", panels, err)
	}

	// Wait for automatic resume once quiet window + pause duration elapse.
	deadline := time.Now().Add(2 * time.Second)
	resumed := false
	for time.Now().Before(deadline) {
		for _, s := range env.Backend.Sent() {
			if !s.Upstream && s.Msg.Command == "NOTICE" && strings.Contains(s.Msg.Trailing(), "resumed #noisy (suppressed 2 messages)") {
				resumed = true
				break
			}
		}
		if resumed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !resumed {
		t.Fatal("timed out waiting for automatic flooddetach resume")
	}
	if got := env.DownstreamSend("alice", "libera", ":bob!b@h PRIVMSG #noisy :normal again"); got == nil {
		t.Fatal("#noisy should be delivered again after resume")
	}
}

func TestFloodDetachManualReattach(t *testing.T) {
	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.unitFn = func(secs int) time.Duration { return time.Duration(secs) * time.Second }
		return p
	}
	env := plugintest.New(t, factory, nil)
	env.Backend.NetworkNames["alice"] = []string{"libera"}
	ctx := context.Background()

	_ = env.Host.SetSetting(ctx, "alice", "", plugin.EnabledKey, "true")
	_ = env.Host.SetSetting(ctx, "alice", "libera", KeyLines, "5")
	_ = env.Host.SetSetting(ctx, "alice", "libera", KeyWindow, "5")
	_ = env.Host.SetSetting(ctx, "alice", "libera", KeyDuration, "60")

	for i := 0; i < 5; i++ {
		env.Upstream("alice", "libera", ":spam!s@h PRIVMSG #noisy :flood")
	}
	_ = env.Backend.Sent()
	if got := env.DownstreamSend("alice", "libera", ":spam!s@h PRIVMSG #noisy :suppressed"); got != nil {
		t.Fatal("expected message to be dropped while paused")
	}

	// Reattach immediately via BouncerServ command.
	replies, err := env.Command("alice", "libera", false, "flooddetach", "reattach", "#noisy")
	if err != nil || !strings.Contains(strings.Join(replies, "\n"), "Resumed #noisy") {
		t.Fatalf("reattach = %v, %v", replies, err)
	}
	if got := env.DownstreamSend("alice", "libera", ":bob!b@h PRIVMSG #noisy :after reattach"); got == nil {
		t.Fatal("message should be delivered immediately after reattach")
	}
}
