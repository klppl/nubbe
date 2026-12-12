package highlight_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
	"github.com/klppl/nubbe/plugins/highlight"
)

func waitForStoreMatch(t *testing.T, env *plugintest.Env, user, key string, match func(string) bool) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		if v, ok := env.Host.Store().Get(user, "", key); ok {
			last = v
			if match(v) {
				return v
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for store key %q for user %q; last value: %s", key, user, last)
	return ""
}

func TestPerUserKeywordsRegexAndChannels(t *testing.T) {
	env := plugintest.New(t, highlight.New, nil)
	env.Backend.NetworkNames["alice"] = []string{"libera"}
	env.Backend.UpstreamNicks["alice/libera"] = "alice"
	ctx := context.Background()

	if err := env.Host.SetSetting(ctx, "alice", "", highlight.KeyKeywords, "deploy\nincident"); err != nil {
		t.Fatal(err)
	}
	if err := env.Host.SetSetting(ctx, "alice", "", highlight.KeyRegex, "SEV-[0-9]+\n(?-i)CRITICAL"); err != nil {
		t.Fatal(err)
	}
	if err := env.Host.SetSetting(ctx, "alice", "libera", highlight.KeyIncludeChannels, "#ops\n#prod-*"); err != nil {
		t.Fatal(err)
	}
	if err := env.Host.SetSetting(ctx, "alice", "libera", highlight.KeyExcludeChannels, "#prod-noisy"); err != nil {
		t.Fatal(err)
	}

	dispatch := func(line string) {
		ev := &plugin.MessageEvent{
			User:         "alice",
			Network:      "libera",
			Nick:         "alice",
			ChannelTypes: "#&",
			StatusMsg:    "@+",
			Msg:          irc.MustParseMessage(line),
		}
		env.Manager.UpstreamMessage(ctx, ev)
	}

	// Non-matching word boundary ("deployed" must not match "deploy").
	dispatch(":bob!b@h PRIVMSG #ops :we deployed it")
	// Excluded channel overrides include glob.
	dispatch(":bob!b@h PRIVMSG #prod-noisy :deploy now SEV-1")
	// Channel not in include list.
	dispatch(":bob!b@h PRIVMSG #random :deploy now")
	// Case-sensitive (?-i)CRITICAL should not match lowercase.
	dispatch(":bob!b@h PRIVMSG #ops :critical issue")
	if got := env.Backend.Sent(); len(got) != 0 {
		t.Fatalf("expected 0 notices for non-matching cases, got %d: %+v", len(got), got)
	}

	// Word-boundary keyword match with mIRC formatting codes.
	dispatch(":bob!b@h PRIVMSG #ops :time to \x02deploy\x02 v2")
	// Regex match in glob-included channel with statusmsg prefix.
	dispatch(":carol!c@h PRIVMSG @#prod-eu :opened sev-2 ticket")
	// Case-sensitive regex match.
	dispatch(":dave!d@h PRIVMSG #ops :CRITICAL disk full")

	sent := env.Backend.Sent()
	if len(sent) != 3 {
		t.Fatalf("expected 3 notices, got %d: %+v", len(sent), sent)
	}
	if !strings.Contains(sent[0].Msg.Trailing(), "(deploy)") {
		t.Errorf("notice[0] = %q, want (deploy)", sent[0].Msg.Trailing())
	}
	if !strings.Contains(sent[1].Msg.Trailing(), "(/SEV-[0-9]+/)") {
		t.Errorf("notice[1] = %q, want (/SEV-[0-9]+/)", sent[1].Msg.Trailing())
	}
	if !strings.Contains(sent[2].Msg.Trailing(), "(/(?-i)CRITICAL/)") {
		t.Errorf("notice[2] = %q, want (/(?-i)CRITICAL/)", sent[2].Msg.Trailing())
	}
	if err := env.Host.SetSetting(ctx, "alice", "libera", highlight.KeyIncludeChannels, "#other"); err != nil {
		t.Fatal(err)
	}
	if err := env.Host.SetSetting(ctx, "alice", "", highlight.KeyRegex, "SEV: [0-9]+"); err != nil {
		t.Fatal(err)
	}
	dispatch(":bob!b@h PRIVMSG #ops :deploy now")
	dispatch(":bob!b@h PRIVMSG #other :sev-2 ticket")
	dispatch(":bob!b@h PRIVMSG #other :sev: 2 ticket")
	if got := env.Backend.Sent(); len(got) != 1 || !strings.Contains(got[0].Msg.Trailing(), "(/SEV: [0-9]+/)") {
		t.Fatalf("expected only the updated regex and channel to match, got %+v", got)
	}
}

func TestNickAndNickOnlyOptions(t *testing.T) {
	env := plugintest.New(t, highlight.New, map[string][]string{"keyword": {"serverkw"}})
	env.Backend.UpstreamNicks["alice/libera"] = "alice"
	ctx := context.Background()

	if err := env.Host.SetSetting(ctx, "alice", "", highlight.KeyKeywords, "mykw"); err != nil {
		t.Fatal(err)
	}
	if err := env.Host.SetSetting(ctx, "alice", "", highlight.KeyNick, "true"); err != nil {
		t.Fatal(err)
	}

	dispatch := func(line string) {
		ev := &plugin.MessageEvent{
			User:    "alice",
			Network: "libera",
			Nick:    "alice",
			Msg:     irc.MustParseMessage(line),
		}
		env.Manager.UpstreamMessage(ctx, ev)
	}

	dispatch(":bob!b@h PRIVMSG #dev :hey alice, look at this")
	dispatch(":bob!b@h PRIVMSG #dev :alicefoo is not a word match")
	dispatch(":bob!b@h PRIVMSG #dev :serverkw alert")
	dispatch(":bob!b@h PRIVMSG #dev :mykw alert")

	sent := env.Backend.Sent()
	if len(sent) != 3 {
		t.Fatalf("expected 3 notices (nick, serverkw, mykw), got %d", len(sent))
	}

	// Enable nick-only: server keywords, personal keywords, and regexes must be ignored.
	if err := env.Host.SetSetting(ctx, "alice", "", highlight.KeyNickOnly, "true"); err != nil {
		t.Fatal(err)
	}
	dispatch(":bob!b@h PRIVMSG #dev :serverkw alert")
	dispatch(":bob!b@h PRIVMSG #dev :mykw alert")
	dispatch(":bob!b@h PRIVMSG #dev :pinging ALICE now")

	sent = env.Backend.Sent()
	if len(sent) != 1 || !strings.Contains(sent[0].Msg.Trailing(), "(alice)") {
		t.Fatalf("nick-only expected 1 nick notice, got %+v", sent)
	}
}

func TestHighlightInboxCommandsPanelsAndPersistence(t *testing.T) {
	env := plugintest.New(t, highlight.New, nil)
	env.Backend.NetworkNames["alice"] = []string{"libera", "oftc"}
	ctx := context.Background()

	// Add rules via BouncerServ command and verify invalid regex is rejected.
	if _, err := env.Command("alice", "libera", false, "highlight", "add", "-regex", "[invalid"); err == nil {
		t.Fatal("expected error for invalid regex")
	}
	replies, err := env.Command("alice", "libera", false, "highlight", "add", "deploy")
	if err != nil || !strings.Contains(strings.Join(replies, "\n"), "added highlight keyword") {
		t.Fatalf("highlight add keyword: %v, %v", replies, err)
	}
	replies, err = env.Command("alice", "libera", false, "highlight", "add", "-regex", `INC-[0-9]+`)
	if err != nil || !strings.Contains(strings.Join(replies, "\n"), "added highlight regex") {
		t.Fatalf("highlight add regex: %v, %v", replies, err)
	}

	// Disable notices and cap inbox at 2 entries.
	if err := env.Host.SetSetting(ctx, "alice", "", highlight.KeyNotice, "false"); err != nil {
		t.Fatal(err)
	}
	if err := env.Host.SetSetting(ctx, "alice", "", highlight.KeyInboxLimit, "2"); err != nil {
		t.Fatal(err)
	}

	env.Upstream("alice", "libera", ":bob!b@h PRIVMSG #ops :first deploy")
	env.Upstream("alice", "oftc", ":carol!c@h PRIVMSG #dev :INC-42 happened")
	env.Upstream("alice", "libera", ":dave!d@h PRIVMSG #ops :\x01ACTION starts deploy\x01")

	if got := env.Backend.Sent(); len(got) != 0 {
		t.Fatalf("notice=false still sent %d notices", len(got))
	}

	// Wait for background inbox persistence to include the latest entry.
	raw := waitForStoreMatch(t, env, "alice", "inbox", func(v string) bool {
		return strings.Contains(v, "starts deploy")
	})
	if !strings.Contains(raw, "INC-42") || !strings.Contains(raw, "starts deploy") || strings.Contains(raw, "first deploy") {
		t.Fatalf("persisted inbox did not cap to newest 2 entries: %s", raw)
	}

	// BouncerServ list (all and per-network).
	replies, err = env.Command("alice", "libera", false, "highlight", "list")
	if err != nil || len(replies) != 2 {
		t.Fatalf("highlight list = %v, %v", replies, err)
	}
	if !strings.Contains(replies[0], "starts deploy") || !strings.Contains(replies[1], "INC-42") {
		t.Fatalf("unexpected inbox order: %v", replies)
	}

	replies, err = env.Command("alice", "libera", false, "highlight", "list", "-network", "oftc")
	if err != nil || len(replies) != 1 || !strings.Contains(replies[0], "INC-42") {
		t.Fatalf("highlight list -network oftc = %v, %v", replies, err)
	}

	// Web Admin panel reflects inbox entries and supports row dismiss & clear.
	panels, actions, err := env.Manager.PluginUI(ctx, "highlight", plugin.UIRequest{
		Scope: plugin.ScopeUser,
		User:  "alice",
	})
	if err != nil {
		t.Fatalf("PluginUI: %v", err)
	}
	if len(panels) != 1 || panels[0].Key != "inbox" || len(panels[0].Rows) != 2 {
		t.Fatalf("unexpected panels: %+v", panels)
	}
	if len(actions) != 3 {
		t.Fatalf("expected 3 actions, got %d", len(actions))
	}

	// Dismiss top entry via RunAction.
	dismissID := panels[0].Rows[0].Actions[0].Values["id"]
	res, err := env.Manager.RunAction(ctx, "highlight", "dismiss", plugin.UIRequest{
		Scope:  plugin.ScopeUser,
		User:   "alice",
		Values: map[string]string{"id": dismissID},
	})
	if err != nil || !strings.Contains(res.Message, "Dismissed") {
		t.Fatalf("dismiss action: %v, %v", res, err)
	}

	// Verify persistence across a fresh plugin instance sharing the same backend.
	reg := plugin.NewRegistry()
	reg.Register(highlight.New)
	m2, err := plugin.NewManager([]plugin.PluginConfig{{Name: "highlight"}}, plugin.Options{Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	m2.SetBackend(env.Backend)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	if err := m2.Init(ctx2); err != nil {
		t.Fatal(err)
	}
	panels2, _, err := m2.PluginUI(ctx2, "highlight", plugin.UIRequest{
		Scope: plugin.ScopeUser,
		User:  "alice",
	})
	if err != nil || len(panels2) != 1 || len(panels2[0].Rows) != 1 || !strings.Contains(panels2[0].Rows[0].Cells[5], "INC-42") {
		t.Fatalf("reloaded inbox unexpected: %+v, err=%v", panels2, err)
	}

	// Clear inbox via BouncerServ command.
	replies, err = env.Command("alice", "libera", false, "highlight", "clear")
	if err != nil || !strings.Contains(strings.Join(replies, "\n"), "cleared 1") {
		t.Fatalf("highlight clear: %v, %v", replies, err)
	}
	replies, err = env.Command("alice", "libera", false, "highlight", "list")
	if err != nil || !strings.Contains(strings.Join(replies, "\n"), "empty") {
		t.Fatalf("highlight list after clear: %v, %v", replies, err)
	}

	// Remove rule via BouncerServ command.
	replies, err = env.Command("alice", "libera", false, "highlight", "del", "deploy")
	if err != nil || !strings.Contains(strings.Join(replies, "\n"), "removed highlight keyword") {
		t.Fatalf("highlight del: %v, %v", replies, err)
	}
}
