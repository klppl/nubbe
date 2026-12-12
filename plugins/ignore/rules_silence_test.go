package ignore

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func TestTimedIgnoresAndExpiry(t *testing.T) {
	var mu sync.Mutex
	cur := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.nowFn = func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return cur
		}
		p.expiryInterval = 20 * time.Millisecond
		return p
	}
	env := plugintest.New(t, factory, nil)
	env.Backend.NetworkNames["alice"] = []string{"libera"}
	env.Connected("alice", "libera", "alice")

	// Positional duration: ignore add troll 24h.
	replies, err := env.Command("alice", "libera", false, "ignore", "add", "troll", "24h")
	if err != nil || !strings.Contains(strings.Join(replies, "\n"), "24h0m0s") {
		t.Fatalf("ignore add troll 24h = %v, %v", replies, err)
	}

	// Dropped while active.
	if got := env.Upstream("alice", "libera", ":troll!t@h PRIVMSG #chat :spam"); got != nil {
		t.Fatalf("expected troll to be dropped before expiry, got %v", got)
	}

	// Listed with remaining time.
	replies, err = env.Command("alice", "libera", false, "ignore", "list")
	if err != nil || !strings.Contains(strings.Join(replies, "\n"), "troll (expires in 1d)") {
		t.Fatalf("ignore list = %v, %v", replies, err)
	}

	// Advance clock past 24h -> allowed through immediately.
	mu.Lock()
	cur = cur.Add(24*time.Hour + time.Minute)
	mu.Unlock()

	if got := env.Upstream("alice", "libera", ":troll!t@h PRIVMSG #chat :back after 24h"); got == nil {
		t.Fatal("expected troll message to pass after expiry")
	}

	// Background expiry loop prunes the expired entry from Store.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := env.Host.Store().Get("alice", "libera", rulesStoreKey); !ok {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for expired ignore rule to be pruned from store")
}

func TestTimedRuleCacheUsesCurrentStoredRules(t *testing.T) {
	env := newEnv(t)
	ctx := context.Background()
	message := func() *irc.Message {
		return env.Upstream("alice", "libera", ":troll!t@h PRIVMSG #chat :spam")
	}
	if _, err := env.Command("alice", "libera", false, "ignore", "add", "troll", "24h"); err != nil {
		t.Fatal(err)
	}
	if message() != nil {
		t.Fatal("expected current rule to match")
	}
	if err := env.Host.Store().Delete(ctx, "alice", "libera", rulesStoreKey); err != nil {
		t.Fatal(err)
	}
	if message() == nil {
		t.Fatal("deleted rule still matched")
	}
}

func TestChannelScopedIgnores(t *testing.T) {
	env := plugintest.New(t, New, nil)
	env.Backend.NetworkNames["alice"] = []string{"libera"}
	env.Connected("alice", "libera", "alice")
	ctx := context.Background()

	replies, err := env.Command("alice", "libera", false, "ignore", "add", "-channel", "#general", "noisy", "7d")
	if err != nil || !strings.Contains(strings.Join(replies, "\n"), "#general") {
		t.Fatalf("channel ignore add = %v, %v", replies, err)
	}

	dispatch := func(line string) *irc.Message {
		ev := &plugin.MessageEvent{
			User:         "alice",
			Network:      "libera",
			Nick:         "alice",
			ChannelTypes: "#&",
			StatusMsg:    "@+",
			Msg:          irc.MustParseMessage(line),
		}
		if env.Manager.UpstreamMessage(ctx, ev) == plugin.Drop {
			return nil
		}
		return ev.Msg
	}

	// Dropped in #general (including statusmsg prefix and INVITE to #general).
	if got := dispatch(":noisy!n@h PRIVMSG #general :hello"); got != nil {
		t.Errorf("PRIVMSG in #general should be dropped: %v", got)
	}
	if got := dispatch(":noisy!n@h NOTICE @#general :hello ops"); got != nil {
		t.Errorf("NOTICE in @#general should be dropped: %v", got)
	}
	if got := dispatch(":noisy!n@h TAGMSG #GENERAL"); got != nil {
		t.Errorf("TAGMSG in #GENERAL should be dropped: %v", got)
	}
	if got := dispatch(":noisy!n@h INVITE alice #general"); got != nil {
		t.Errorf("INVITE to #general should be dropped: %v", got)
	}

	// Allowed in #other and in private messages.
	if got := dispatch(":noisy!n@h PRIVMSG #other :hello elsewhere"); got == nil {
		t.Error("PRIVMSG in #other should not be dropped")
	}
	if got := dispatch(":noisy!n@h PRIVMSG alice :direct pm"); got == nil {
		t.Error("PM from noisy should not be dropped by channel-scoped ignore")
	}
	if got := dispatch(":noisy!n@h INVITE alice #other"); got == nil {
		t.Error("INVITE to #other should not be dropped")
	}

	// Web Admin panel shows channel and expiry and supports removing the rule.
	panels, _, err := env.Manager.PluginUI(ctx, pluginName, plugin.UIRequest{
		Scope:   plugin.ScopeNetwork,
		User:    "alice",
		Network: "libera",
	})
	if err != nil || len(panels) != 1 || len(panels[0].Rows) != 1 {
		t.Fatalf("panels = %+v, err=%v", panels, err)
	}
	row := panels[0].Rows[0]
	if row.Cells[0] != "noisy" || row.Cells[1] != "#general" || row.Cells[2] == "never" {
		t.Fatalf("unexpected channel rule row: %+v", row.Cells)
	}

	// Remove via row action.
	_, err = env.Manager.RunAction(ctx, pluginName, "remove", plugin.UIRequest{
		Scope:   plugin.ScopeNetwork,
		User:    "alice",
		Network: "libera",
		Values:  row.Actions[0].Values,
	})
	if err != nil {
		t.Fatalf("remove action: %v", err)
	}
	if got := dispatch(":noisy!n@h PRIVMSG #general :unignored now"); got == nil {
		t.Error("message in #general should pass after removal")
	}
}

func TestServerSideSilenceSync(t *testing.T) {
	var mu sync.Mutex
	cur := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.nowFn = func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return cur
		}
		p.expiryInterval = 20 * time.Millisecond
		return p
	}
	env := plugintest.New(t, factory, nil)
	env.Backend.NetworkNames["alice"] = []string{"ircnet"}
	env.Connected("alice", "ircnet", "alice")
	ctx := context.Background()

	// Add a network mask, a channel-scoped mask (excluded from SILENCE), and a timed mask.
	if _, err := env.Command("alice", "ircnet", false, "ignore", "add", "troll"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Command("alice", "ircnet", false, "ignore", "add", "-channel", "#ops", "chanonly"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Command("alice", "ircnet", false, "ignore", "add", "tempbot", "1h"); err != nil {
		t.Fatal(err)
	}

	// With use-silence=false (default), advertising SILENCE sends nothing.
	env.Upstream("alice", "ircnet", ":irc.example 005 alice SILENCE=2 :are supported")
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("use-silence=false sent unexpected messages: %+v", sent)
	}

	// Enable use-silence and receive 005 SILENCE=2 -> syncs troll!*@* and tempbot!*@*, skips chanonly.
	if err := env.Host.SetSetting(ctx, "alice", "ircnet", KeyUseSilence, "true"); err != nil {
		t.Fatal(err)
	}
	env.Upstream("alice", "ircnet", ":irc.example 005 alice SILENCE=2 :are supported")
	sent := env.Backend.Sent()
	if len(sent) != 2 {
		t.Fatalf("expected 2 SILENCE + commands, got %d: %+v", len(sent), sent)
	}
	gotParams := []string{sent[0].Msg.Params[0], sent[1].Msg.Params[0]}
	if sent[0].Msg.Command != "SILENCE" || gotParams[0] != "+troll!*@*" || gotParams[1] != "+tempbot!*@*" {
		t.Fatalf("unexpected SILENCE sync: %+v", sent)
	}

	// Adding a third timed mask exceeds SILENCE=2 cap, so no extra SILENCE + is sent until one is removed.
	if _, err := env.Command("alice", "ircnet", false, "ignore", "add", "*!*@spam.example", "2h"); err != nil {
		t.Fatal(err)
	}
	if sent := env.Backend.Sent(); len(sent) != 0 {
		t.Fatalf("exceeding SILENCE=2 cap should not send extra SILENCE: %+v", sent)
	}

	// Removing troll sends SILENCE -troll!*@* and frees a slot for *!*@spam.example.
	if _, err := env.Command("alice", "ircnet", false, "ignore", "del", "troll"); err != nil {
		t.Fatal(err)
	}
	sent = env.Backend.Sent()
	if len(sent) != 2 || sent[0].Msg.Params[0] != "-troll!*@*" || sent[1].Msg.Params[0] != "+*!*@spam.example" {
		t.Fatalf("unexpected SILENCE update on del: %+v", sent)
	}

	// Expiring tempbot automatically sends SILENCE -tempbot!*@*.
	mu.Lock()
	cur = cur.Add(2 * time.Hour)
	mu.Unlock()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range env.Backend.Sent() {
			if s.Msg.Command == "SILENCE" && len(s.Msg.Params) == 1 && s.Msg.Params[0] == "-tempbot!*@*" {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for SILENCE -tempbot!*@* after expiry")
}
